// Package bundle reads and writes the portable addon distribution format.
//
// A bundle is a tar.gz containing:
//
//   manifest.json              (required — parsed into manifest.Manifest)
//   migrations/0001_init.sql   (optional — applied via dynamic.Apply)
//   migrations/0002_*.sql
//   frontend/remoteEntry.js    (optional — federated UI)
//   frontend/assets/*          (optional — static assets)
//   templates/*.html           (optional — printable documents)
//   defaults/**                (optional — kind:Preset defaults files)
//   assets/**                  (optional — kind:Preset brand assets)
//   README.md                  (optional)
//
// Bundles are self-describing and may be hosted by any marketplace, or even
// side-loaded by an admin via upload.
package bundle

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"path"
	"sort"
	"strings"
	"time"

	"github.com/asteby/metacore-kernel/dynamic"
	"github.com/asteby/metacore-kernel/manifest"
	v3 "github.com/asteby/metacore-kernel/manifest/v3"
	"github.com/asteby/metacore-kernel/preset"
)

// parseManifest ingests a raw manifest.json into the legacy manifest.Manifest
// shape, dual-reading both the legacy (v2) and the Module Contract v3 formats.
//
// It peeks the raw JSON for an `apiVersion` field — the legacy struct has no
// such field, while every v3 manifest sets "apiVersion": "asteby.com/v3". When
// present the bytes are validated against the v3 contract via v3.Parse and then
// mapped into the legacy shape via manifest.FromV3, so all existing consumers
// (which are deeply coupled to manifest.Manifest) keep working unchanged.
// Otherwise the legacy unmarshal path is preserved verbatim.
func parseManifest(data []byte, dst *manifest.Manifest) error {
	_, err := parseManifestWith(data, dst, v3.Options{Strict: true}, "")
	return err
}

// parseManifestWith is parseManifest with a validation strictness and the
// legacy-tolerated warnings it produced.
//
// When the document fails validation and its compatibility.requires
// "metacore-kernel" range excludes the host release (hostRuntime, default
// manifest.HostRuntimeVersion()), the failure is reported as that
// incompatibility (*manifest.RuntimeIncompatibleError) instead of the raw
// schema dump: a manifest written for a newer kernel is rejected by an older
// schema with "additional properties 'X' not allowed", which hides the real
// cause. Valid manifests are untouched (CheckRuntime still runs later).
func parseManifestWith(data []byte, dst *manifest.Manifest, opts v3.Options, hostRuntime string) ([]string, error) {
	var probe struct {
		APIVersion string `json:"apiVersion"`
	}
	if err := json.Unmarshal(data, &probe); err != nil {
		return nil, err
	}
	if probe.APIVersion != "" {
		m, warnings, err := v3.ParseWithOptions(data, opts)
		if err != nil {
			if hostRuntime == "" {
				hostRuntime = manifest.HostRuntimeVersion()
			}
			if rerr := manifest.RuntimeIncompatibility(data, hostRuntime); rerr != nil {
				return warnings, rerr
			}
			return warnings, err
		}
		*dst = manifest.FromV3(m)
		return warnings, nil
	}
	return nil, json.Unmarshal(data, dst)
}

// Bundle is the in-memory representation after reading a .tar.gz.
type Bundle struct {
	Manifest   manifest.Manifest
	// RawManifest holds the verbatim manifest.json bytes as they appeared in
	// the archive, BEFORE the dual-read v2/v3 normalisation that produces the
	// legacy Manifest above. It is the only place the original v3 document
	// survives — manifest.FromV3 intentionally drops kind:Preset / kind:Theme
	// blocks (the legacy Manifest has no field for them). Consumers that need
	// the v3-only surface (e.g. preset.Resolve to read preset.addons[]) parse
	// these bytes with v3.Parse. Empty for in-memory bundles built via Write.
	RawManifest []byte
	// ValidationWarnings are findings of legacy-tolerated validation rules
	// (see manifest/v3 compat.go) that ReadWithOptions downgraded because the
	// bundle was read non-strictly. Always empty for Read (strict).
	ValidationWarnings []string
	Migrations []dynamic.File
	// Frontend holds static files keyed by bundle-relative path
	// (e.g. "frontend/remoteEntry.js"). Callers persist them where needed.
	Frontend map[string][]byte
	// Backend holds server-side artifacts keyed by bundle-relative path
	// (e.g. "backend/backend.wasm"). Populated when manifest.backend.runtime
	// selects an in-process runtime like "wasm".
	Backend map[string][]byte
	// Locales holds the raw, unflattened locale JSON files keyed by bundle-
	// relative path (e.g. "locales/es-MX.json"). The v3 manifest's `i18n.bundles`
	// declares which paths to look for; Read inlines their bytes here AND
	// flattens their (possibly nested) JSON into `Manifest.I18n[<locale>]` so
	// `/v1/addons/{key}/i18n/{lang}.json` can serve them to host frontends
	// without re-reading the archive on every request.
	Locales map[string][]byte
	// Templates holds printable HTML files keyed by bundle-relative path
	// (e.g. "templates/cash-cut-80mm.html"). Hosts persist these next to
	// the manifest so org-level Plantillas overlays have a default to read.
	Templates map[string][]byte
	// PresetFiles holds every defaults/** and assets/** file keyed by
	// bundle-relative path (e.g. "defaults/branding.json", "assets/logo.svg"):
	// the files a kind:Preset manifest's "*_file" defaults and brand kit
	// reference. preset.ResolveWithFiles / FlattenWithFiles take this map.
	PresetFiles map[string][]byte
	// Readme is the raw README.md content, if any.
	Readme string
	// RawSize is the total decompressed byte count (useful for quotas).
	RawSize int64
	// Raw holds the ORIGINAL compressed tar.gz bytes consumed by Read. It is
	// captured so signature verifiers can recompute the publish-time SHA-256
	// digest without re-reading the source. Zero-cost for callers that ignore
	// it; populated transparently by Read via a tee buffer. Empty when the
	// Bundle was constructed in-memory (e.g. tests calling Write).
	Raw []byte
	// EntryDigests maps each regular entry path inside the tarball to its
	// hex-encoded SHA-256 digest, computed over the decompressed bytes as the
	// archive is read. It is the per-file granularity that the global Ed25519
	// signature does NOT provide — the security package compares this against
	// manifest.Signature.Checksums to detect tampering of individual entries.
	// Keys match the in-archive path verbatim (e.g. "manifest.json",
	// "migrations/0001_init.sql", "frontend/remoteEntry.js"). Empty when the
	// Bundle was constructed in-memory.
	EntryDigests map[string]string
}

// Read decompresses a bundle stream and returns its parsed representation.
// It enforces a max decompressed size to defend against zip-bomb inputs.
//
// Read validates the manifest STRICTLY (every rule is an error): it is the
// publish-time contract. Hosts that install or upgrade an already-published
// bundle should use ReadWithOptions with Strict=false so a validation rule
// added after the bundle was published degrades to Bundle.ValidationWarnings
// instead of blocking the install.
func Read(r io.Reader, maxBytes int64) (*Bundle, error) {
	return ReadWithOptions(r, maxBytes, ReadOptions{Strict: true})
}

// ReadOptions configures ReadWithOptions.
type ReadOptions struct {
	// Strict validates the manifest with every rule as a hard error (publish).
	// When false, legacy-tolerated rules become warnings (install / upgrade).
	Strict bool
	// HostRuntimeVersion is the host's metacore-kernel release used to explain
	// a manifest that fails validation because it targets a newer kernel.
	// Empty = manifest.HostRuntimeVersion().
	HostRuntimeVersion string
}

// ReadWithOptions is Read with a configurable validation strictness.
func ReadWithOptions(r io.Reader, maxBytes int64, ropts ReadOptions) (*Bundle, error) {
	if maxBytes <= 0 {
		maxBytes = 64 << 20 // 64 MiB default
	}
	// Tee the compressed input into a buffer so signature verifiers can hash
	// the byte-exact tarball after Read returns. The buffer cap matches the
	// per-bundle decompression budget; gzip itself is bounded by its own
	// stream, so the compressed side is always strictly smaller.
	var raw bytes.Buffer
	tee := io.TeeReader(r, &raw)
	gz, err := gzip.NewReader(tee)
	if err != nil {
		return nil, fmt.Errorf("bundle: gzip: %w", err)
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	b := &Bundle{
		Frontend:     map[string][]byte{},
		Backend:      map[string][]byte{},
		Locales:      map[string][]byte{},
		Templates:    map[string][]byte{},
		PresetFiles:  map[string][]byte{},
		EntryDigests: map[string]string{},
	}
	var total int64
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("bundle: tar: %w", err)
		}
		if h.Typeflag != tar.TypeReg {
			continue
		}
		// Reject absolute paths and any `..` component. substring-only check
		// would miss `foo/../bar` and accept `/etc/passwd` — widen both.
		if strings.HasPrefix(h.Name, "/") {
			return nil, fmt.Errorf("bundle: absolute path %q", h.Name)
		}
		for _, part := range strings.Split(h.Name, "/") {
			if part == ".." {
				return nil, fmt.Errorf("bundle: path traversal in %q", h.Name)
			}
		}
		// A backslash is a separator on Windows (appliance): reject it so a
		// host materializing files cannot be walked out of its directory.
		if strings.Contains(h.Name, "\\") {
			return nil, fmt.Errorf("bundle: backslash in path %q", h.Name)
		}
		// Size is enforced against bytes ACTUALLY READ, not the self-reported
		// header (which a crafted tar can lie about). Cap each entry to the
		// remaining budget so a single bomb cannot saturate RAM.
		remaining := maxBytes - total
		if remaining <= 0 {
			return nil, fmt.Errorf("bundle: decompressed size exceeds %d bytes", maxBytes)
		}
		data, err := io.ReadAll(io.LimitReader(tr, remaining+1))
		if err != nil {
			return nil, err
		}
		total += int64(len(data))
		if total > maxBytes {
			return nil, fmt.Errorf("bundle: decompressed size exceeds %d bytes", maxBytes)
		}
		// Hash every regular entry (not just the ones we route into typed
		// fields below) so the security package can spot extra files inserted
		// post-signing as well as tampered known files.
		sum := sha256.Sum256(data)
		b.EntryDigests[h.Name] = hex.EncodeToString(sum[:])
		switch {
		case h.Name == "manifest.json":
			warns, err := parseManifestWith(data, &b.Manifest, v3.Options{Strict: ropts.Strict}, ropts.HostRuntimeVersion)
			if err != nil {
				return nil, fmt.Errorf("bundle: manifest.json: %w", err)
			}
			b.ValidationWarnings = warns
			// Preserve the verbatim bytes so v3-only consumers (preset/theme
			// resolution) can re-parse the original document the legacy
			// Manifest drops. Copy because `data` aliases a reused buffer.
			b.RawManifest = append([]byte(nil), data...)
		case strings.HasPrefix(h.Name, "migrations/") && strings.HasSuffix(h.Name, ".sql"):
			name := strings.TrimSuffix(path.Base(h.Name), ".sql")
			b.Migrations = append(b.Migrations, dynamic.File{Version: name, SQL: string(data)})
		case strings.HasPrefix(h.Name, "frontend/"):
			b.Frontend[h.Name] = data
		case strings.HasPrefix(h.Name, "backend/"):
			b.Backend[h.Name] = data
		case strings.HasPrefix(h.Name, "locales/") && strings.HasSuffix(h.Name, ".json"):
			// Captured for v3 i18n bundle resolution below. Keep the verbatim
			// bytes so a later step can flatten the (possibly nested) JSON into
			// the legacy `Manifest.I18n[locale]` map without re-streaming the
			// archive. Non-JSON files under locales/ are ignored on purpose
			// (e.g. README, .gitkeep) so an extra doc never crashes Read.
			b.Locales[h.Name] = data
		case strings.HasPrefix(h.Name, "templates/") && strings.HasSuffix(h.Name, ".html"):
			// Printable document defaults (POS tickets, cash cuts, POs). Copy
			// because `data` aliases a reused read buffer.
			b.Templates[h.Name] = append([]byte(nil), data...)
		case strings.HasPrefix(h.Name, "defaults/") || strings.HasPrefix(h.Name, "assets/"):
			if !preset.ValidFilePath(h.Name) {
				return nil, fmt.Errorf("bundle: invalid preset file path %q", h.Name)
			}
			b.PresetFiles[h.Name] = append([]byte(nil), data...)
		case h.Name == "README.md":
			b.Readme = string(data)
		}
	}
	b.RawSize = total
	// Drain any trailing bytes (gzip footer, tar padding) so Raw matches the
	// full input stream exactly. tar.Reader stops at the end-of-archive marker
	// without consuming the gzip footer, which would otherwise leave Raw a few
	// bytes short and break sha256 reproducibility.
	if _, err := io.Copy(io.Discard, tee); err != nil {
		return nil, fmt.Errorf("bundle: drain: %w", err)
	}
	b.Raw = raw.Bytes()
	if b.Manifest.Key == "" {
		return nil, fmt.Errorf("bundle: manifest.json missing or empty")
	}
	// Apply migrations in deterministic lexicographic order.
	sort.Slice(b.Migrations, func(i, j int) bool {
		return b.Migrations[i].Version < b.Migrations[j].Version
	})
	// v3 i18n bundle inlining. FromV3.mapI18n only emits empty inner maps
	// because the manifest carries paths, not content — load the actual files
	// from the archive here so consumers reading `Manifest.I18n[locale]` get
	// the translations without a second pass over the bundle. Best effort: a
	// missing or malformed locale file degrades to an empty map for that locale
	// instead of failing the whole bundle read.
	if len(b.Locales) > 0 && len(b.RawManifest) > 0 {
		hydrateManifestI18n(&b.Manifest, b.RawManifest, b.Locales)
	}
	problems, warnings := presetBundleProblems(b.RawManifest, b.PresetFiles)
	b.ValidationWarnings = append(b.ValidationWarnings, warnings...)
	if len(problems) > 0 {
		if ropts.Strict {
			return nil, fmt.Errorf("bundle: preset: %s", strings.Join(problems, "; "))
		}
		b.ValidationWarnings = append(b.ValidationWarnings, problems...)
	}
	return b, nil
}

// ReadPresetFile returns a PresetFiles entry by bundle path; a leading "./"
// is accepted ("./assets/logo.svg"). A missing path is fs.ErrNotExist.
func (b *Bundle) ReadPresetFile(p string) ([]byte, error) {
	return preset.ReadFileFrom(b.PresetFiles)(p)
}

// presetBundleProblems checks what manifest validation cannot see for a
// standalone or overlay kind:Preset: every "*_file" default resolves to a
// JSON file under defaults/ or assets/, the (inlined) branding is valid, every
// "./assets/..." any default references is a clean path present in the
// bundle, and every assets/**.svg passes preset.ValidateSVG. warnings are
// non-fatal (preset.DefaultsWarnings). Non-presets return nothing.
func presetBundleProblems(rawManifest []byte, files map[string][]byte) (problems, warnings []string) {
	if len(rawManifest) == 0 {
		return nil, nil
	}
	m, _, err := v3.ParseWithOptions(rawManifest, v3.Options{})
	if err != nil || m == nil || m.Kind != v3.KindPreset || m.Preset == nil {
		return nil, nil
	}
	defaults, missing := preset.InlineFiles(m.Preset.Defaults, preset.ReadFileFrom(files))
	for _, k := range missing {
		problems = append(problems, fmt.Sprintf("preset.defaults.%s %v is not a JSON file in the bundle", k, m.Preset.Defaults[k]))
	}
	_, brand := preset.Resolved{Defaults: defaults}.Branding()
	problems = append(problems, brand...)
	for _, p := range preset.AssetRefs(defaults) {
		if _, ok := files[p]; !ok {
			problems = append(problems, fmt.Sprintf("preset.defaults references ./%s, which is not in the bundle", p))
		}
	}
	for _, ref := range preset.UncleanAssetRefs(defaults) {
		problems = append(problems, fmt.Sprintf("preset.defaults has %q, which is not a valid ./assets/ path", ref))
	}
	svgs := make([]string, 0)
	for p := range files {
		if strings.HasPrefix(p, "assets/") && strings.EqualFold(path.Ext(p), ".svg") {
			svgs = append(svgs, p)
		}
	}
	sort.Strings(svgs)
	for _, p := range svgs {
		if err := preset.ValidateSVG(files[p]); err != nil {
			problems = append(problems, fmt.Sprintf("%s: %v", p, err))
		}
	}
	return problems, preset.DefaultsWarnings(m)
}

// hydrateManifestI18n loads the locale JSON files referenced by a v3 manifest's
// `i18n.bundles` block into `m.I18n[locale]` as a flat dotted-key map. Nested
// JSON objects (e.g. {"accounting": {"nav": {"group": "Contabilidad"}}}) are
// flattened into {"accounting.nav.group": "Contabilidad"} so the hub's
// `/v1/addons/{key}/i18n/{lang}.json` endpoint can serve the bundle directly,
// and host i18next instances can register it without a custom transform.
//
// Behaviour:
//   - The exact bundle locale (e.g. "es-MX") is loaded as-is.
//   - The base language (e.g. "es") is mirrored when not already present, so a
//     host requesting "es" still resolves an "es-MX"-only bundle.
//   - Non-string leaves (numbers, booleans, arrays) are dropped — i18next only
//     consumes string values for `t()`.
//   - Errors on individual files keep the map populated for everything else.
//
// The legacy manifest is mutated in place. RawManifest is parsed inline because
// `manifest.Manifest` (the v2 shape) drops the `i18n.bundles` block during
// FromV3 — only the file PATHS know which locale maps to which file.
func hydrateManifestI18n(m *manifest.Manifest, rawManifest []byte, locales map[string][]byte) {
	// Non-strict: the document already passed Read's own validation; a
	// legacy-tolerated finding must not silently drop the i18n catalog.
	parsed, _, err := v3.ParseWithOptions(rawManifest, v3.Options{})
	if err != nil || parsed == nil || parsed.I18n == nil || len(parsed.I18n.Bundles) == 0 {
		return
	}
	if m.I18n == nil {
		m.I18n = map[string]map[string]string{}
	}
	for _, bndl := range parsed.I18n.Bundles {
		if bndl.Locale == "" || bndl.Path == "" {
			continue
		}
		raw, ok := locales[bndl.Path]
		if !ok {
			continue
		}
		var doc map[string]any
		if err := json.Unmarshal(raw, &doc); err != nil {
			continue
		}
		flat := map[string]string{}
		flattenLocale("", doc, flat)
		if len(flat) == 0 {
			continue
		}
		m.I18n[bndl.Locale] = flat
		// Mirror to the base language tag (e.g. "es" from "es-MX") so callers
		// asking for the bare language still resolve. Only when not already
		// populated by an explicit bundle entry for the base tag.
		if dash := strings.IndexByte(bndl.Locale, '-'); dash > 0 {
			base := bndl.Locale[:dash]
			if _, exists := m.I18n[base]; !exists {
				m.I18n[base] = flat
			}
		}
	}
}

// flattenLocale walks a nested locale object and emits flat dotted keys for
// every string leaf into `out`. Non-string leaves are skipped — i18next only
// uses string values for translations; arrays/numbers/booleans in a locale
// bundle are addon-specific extensions that don't belong in the host's t()
// lookup table.
func flattenLocale(prefix string, in any, out map[string]string) {
	switch v := in.(type) {
	case map[string]any:
		for k, child := range v {
			key := k
			if prefix != "" {
				key = prefix + "." + k
			}
			flattenLocale(key, child, out)
		}
	case string:
		if prefix != "" {
			out[prefix] = v
		}
	}
}

// epoch is the fixed modification time stamped into every bundle entry so
// that builds are byte-for-byte reproducible.
var epoch = time.Unix(0, 0).UTC()

// Write serializes a Bundle into a deterministic tar.gz stream.
//
// Entries are emitted in a stable order: manifest.json, migrations/* (sorted
// by Version), frontend/*, backend/*, locales/*, templates/*, defaults/* and
// assets/* (PresetFiles), README.md.
// All entries use a fixed mtime (unix 0) so identical inputs produce
// byte-identical outputs.
func Write(w io.Writer, b *Bundle) error {
	if b == nil {
		return fmt.Errorf("bundle: nil")
	}
	gz := gzip.NewWriter(w)
	// Clear gzip header fields that vary (mtime, OS, name) for reproducibility.
	gz.ModTime = epoch
	tw := tar.NewWriter(gz)

	write := func(name string, data []byte) error {
		if strings.Contains(name, "..") {
			return fmt.Errorf("bundle: path traversal in %q", name)
		}
		h := &tar.Header{
			Name:     name,
			Mode:     0o644,
			Size:     int64(len(data)),
			ModTime:  epoch,
			Typeflag: tar.TypeReg,
			Format:   tar.FormatPAX,
		}
		if err := tw.WriteHeader(h); err != nil {
			return err
		}
		_, err := tw.Write(data)
		return err
	}

	// 1. manifest.json
	mb, err := json.MarshalIndent(&b.Manifest, "", "  ")
	if err != nil {
		return fmt.Errorf("bundle: marshal manifest: %w", err)
	}
	if err := write("manifest.json", mb); err != nil {
		return err
	}

	// 2. migrations — sorted by Version for deterministic output.
	migs := make([]dynamic.File, len(b.Migrations))
	copy(migs, b.Migrations)
	sort.Slice(migs, func(i, j int) bool { return migs[i].Version < migs[j].Version })
	for _, m := range migs {
		name := path.Join("migrations", m.Version+".sql")
		if err := write(name, []byte(m.SQL)); err != nil {
			return err
		}
	}

	// 3. frontend — sorted by path.
	fkeys := make([]string, 0, len(b.Frontend))
	for k := range b.Frontend {
		fkeys = append(fkeys, k)
	}
	sort.Strings(fkeys)
	for _, k := range fkeys {
		name := k
		if !strings.HasPrefix(name, "frontend/") {
			name = path.Join("frontend", k)
		}
		if err := write(name, b.Frontend[k]); err != nil {
			return err
		}
	}

	// 4. backend — sorted by path. Carries in-process artifacts like .wasm.
	bkeys := make([]string, 0, len(b.Backend))
	for k := range b.Backend {
		bkeys = append(bkeys, k)
	}
	sort.Strings(bkeys)
	for _, k := range bkeys {
		name := k
		if !strings.HasPrefix(name, "backend/") {
			name = path.Join("backend", k)
		}
		if err := write(name, b.Backend[k]); err != nil {
			return err
		}
	}

	// 5. locales — sorted by path so Write is byte-deterministic. Callers can
	// build a bundle in-memory with locale files and round-trip it through
	// Read without losing the i18n payload.
	lkeys := make([]string, 0, len(b.Locales))
	for k := range b.Locales {
		lkeys = append(lkeys, k)
	}
	sort.Strings(lkeys)
	for _, k := range lkeys {
		name := k
		if !strings.HasPrefix(name, "locales/") {
			name = path.Join("locales", k)
		}
		if err := write(name, b.Locales[k]); err != nil {
			return err
		}
	}

	// 6. templates — printable HTML, sorted by path.
	tkeys := make([]string, 0, len(b.Templates))
	for k := range b.Templates {
		tkeys = append(tkeys, k)
	}
	sort.Strings(tkeys)
	for _, k := range tkeys {
		name := k
		if !strings.HasPrefix(name, "templates/") {
			name = path.Join("templates", k)
		}
		if err := write(name, b.Templates[k]); err != nil {
			return err
		}
	}

	// 7. preset files — defaults/** and assets/**, sorted by path.
	pkeys := make([]string, 0, len(b.PresetFiles))
	for k := range b.PresetFiles {
		pkeys = append(pkeys, k)
	}
	sort.Strings(pkeys)
	for _, k := range pkeys {
		if !preset.ValidFilePath(k) {
			return fmt.Errorf("bundle: preset file %q must be a clean path under defaults/ or assets/", k)
		}
		if err := write(k, b.PresetFiles[k]); err != nil {
			return err
		}
	}

	// 8. README.md
	if b.Readme != "" {
		if err := write("README.md", []byte(b.Readme)); err != nil {
			return err
		}
	}

	if err := tw.Close(); err != nil {
		return err
	}
	return gz.Close()
}
