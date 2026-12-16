package manifest

import (
	"encoding/json"
	"fmt"
	"regexp"
	"runtime/debug"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/Masterminds/semver/v3"
)

// HostCapabilityProfile is what a host declares about itself before it
// attempts to install a preset or an addon: the kernel version it runs, the
// SDK version it exposes to addon code, and the set of named runtime
// capabilities it has actually wired up (e.g. "wasm-runtime",
// "native-service", "webhooks", "connectors"). It carries no reference to any
// specific host implementation (no hub/ops/link concept) — it is a plain
// value type any host builds and passes to EvaluateCompatibility.
type HostCapabilityProfile struct {
	// KernelVersion is the running kernel's semver (see manifest.APIVersion
	// for the version this package implements).
	KernelVersion string
	// SDKVersion is the semver of the addon SDK surface the host exposes.
	// Empty means the host cannot prove SDK compatibility. A manifest with an
	// SDK constraint therefore fails closed; kernel and SDK releases are
	// independent contracts and must never be substituted for one another.
	SDKVersion string
	// RuntimeVersion is the metacore-kernel Go module release the host is
	// built with (e.g. "0.154.1"; see HostRuntimeVersion). Empty means the
	// host cannot prove it: a manifest with a Runtime range fails closed.
	RuntimeVersion string
	// Capabilities is the set of named host capabilities available. Order
	// and duplicates are insignificant — lookups are by membership.
	Capabilities []string
}

// hasCapability reports whether name is present in the profile's capability
// set (exact match).
func (p HostCapabilityProfile) hasCapability(name string) bool {
	return slices.Contains(p.Capabilities, name)
}

// CompatibilityIssueKind classifies a single CompatibilityIssue so callers
// can branch on the reason without parsing Detail strings.
type CompatibilityIssueKind string

const (
	// IssueKernelRange: the profile's KernelVersion does not satisfy the
	// manifest's Kernel semver range.
	IssueKernelRange CompatibilityIssueKind = "kernel_range"
	// IssueSDKRange: the profile's SDKVersion does not satisfy the manifest's
	// SDK semver range.
	IssueSDKRange CompatibilityIssueKind = "sdk_range"
	// IssueRuntimeRange: the profile's RuntimeVersion (host metacore-kernel
	// release) does not satisfy the manifest's Runtime range, or the host
	// does not report it.
	IssueRuntimeRange CompatibilityIssueKind = "runtime_range"
	// IssueMissingCapability: the manifest declares a HostCapabilities entry
	// the profile does not have.
	IssueMissingCapability CompatibilityIssueKind = "missing_capability"
	// IssueInvalidRange: the manifest's Kernel/SDK field is not a parseable
	// semver constraint, or the profile's corresponding version is not
	// parseable semver. Distinguished from a real mismatch so callers don't
	// conflate "addon manifest is malformed" with "host is too old".
	IssueInvalidRange CompatibilityIssueKind = "invalid_range"
)

// CompatibilityIssue is one structured reason a manifest is not installable
// against a given HostCapabilityProfile.
type CompatibilityIssue struct {
	Kind CompatibilityIssueKind
	// Field names the manifest field the issue is about ("kernel", "sdk",
	// "frontend.sdk", "runtime" or "host_capabilities").
	Field string
	// Capability is set only for IssueMissingCapability: the missing name.
	Capability string
	// Detail is a human-readable explanation, safe to surface directly.
	Detail string
}

// CompatibilityResult is the deterministic outcome of evaluating a manifest
// against a HostCapabilityProfile. Compatible is true iff Issues is empty.
type CompatibilityResult struct {
	Compatible bool
	Issues     []CompatibilityIssue
}

// Reasons returns each issue's Detail, in evaluation order, for callers that
// just want human-readable strings (e.g. to render as install-blocking
// messages).
func (r CompatibilityResult) Reasons() []string {
	out := make([]string, 0, len(r.Issues))
	for _, iss := range r.Issues {
		out = append(out, iss.Detail)
	}
	return out
}

// EvaluateCompatibility runs a deterministic, side-effect-free check of the
// manifest's Kernel range, SDK range and HostCapabilities against profile.
// It never mutates the manifest and performs no I/O — hosts call it before
// preset resolution / InstallAddonFunc dispatch and before installer.Install,
// so an incompatible addon is rejected with structured reasons instead of
// failing mid-install.
//
// Evaluation order is fixed (kernel, sdk, frontend.sdk, runtime, then the
// missing host capabilities sorted by name — declared ones plus those implied
// by the manifest's UI surfaces, see RequiredHostCapabilities) so Issues is
// stable across runs for the same inputs — callers can diff results or assert
// on them without sorting.
func (m *Manifest) EvaluateCompatibility(profile HostCapabilityProfile) CompatibilityResult {
	var issues []CompatibilityIssue

	if iss := checkSemverField("kernel", m.Kernel, profile.KernelVersion, IssueKernelRange); iss != nil {
		issues = append(issues, *iss)
	}

	if m.SDK != "" {
		if iss := checkSemverField("sdk", m.SDK, profile.SDKVersion, IssueSDKRange); iss != nil {
			issues = append(issues, *iss)
		}
	}

	if m.Frontend != nil && m.Frontend.SDK != "" {
		if iss := checkFrontendSDK(m.Frontend.SDK, profile.SDKVersion); iss != nil {
			issues = append(issues, *iss)
		}
	}

	if m.Runtime != "" {
		if strings.TrimSpace(profile.RuntimeVersion) == "" {
			issues = append(issues, CompatibilityIssue{
				Kind:   IssueRuntimeRange,
				Field:  "runtime",
				Detail: fmt.Sprintf("manifest.runtime: addon requires metacore-kernel %s but the host does not report its kernel release", m.Runtime),
			})
		} else if iss := checkSemverField("runtime", m.Runtime, profile.RuntimeVersion, IssueRuntimeRange); iss != nil {
			if iss.Kind == IssueRuntimeRange {
				iss.Detail = fmt.Sprintf("manifest.runtime: addon requires metacore-kernel %s; this host runs %s — upgrade the host first", m.Runtime, profile.RuntimeVersion)
			}
			issues = append(issues, *iss)
		}
	}

	// Declared capabilities plus the ones implied by the manifest's content
	// (declarative views, detail panels, frontend pages and their shares).
	declared := make(map[string]struct{}, len(m.HostCapabilities))
	for _, name := range m.HostCapabilities {
		declared[name] = struct{}{}
	}
	implied := m.impliedHostCapabilities()
	missing := make([]string, 0, len(m.HostCapabilities)+len(implied))
	for _, name := range m.RequiredHostCapabilities() {
		if !profile.hasCapability(name) {
			missing = append(missing, name)
		}
	}
	sort.Strings(missing)
	for _, name := range missing {
		detail := fmt.Sprintf("manifest.host_capabilities: host is missing required capability %q", name)
		if _, ok := declared[name]; !ok {
			detail = fmt.Sprintf("manifest uses %s, which needs host capability %q; this host does not provide it — upgrade the host first", implied[name], name)
		}
		issues = append(issues, CompatibilityIssue{
			Kind:       IssueMissingCapability,
			Field:      "host_capabilities",
			Capability: name,
			Detail:     detail,
		})
	}

	return CompatibilityResult{
		Compatible: len(issues) == 0,
		Issues:     issues,
	}
}

// checkSemverField evaluates one semver-range field ("kernel" or "sdk")
// against a version string, returning nil when it's empty (no constraint) or
// satisfied, and a structured issue otherwise.
func checkSemverField(field, rangeExpr, version string, kind CompatibilityIssueKind) *CompatibilityIssue {
	if rangeExpr == "" {
		return nil
	}
	constraint, err := semver.NewConstraint(rangeExpr)
	if err != nil {
		return &CompatibilityIssue{
			Kind:   IssueInvalidRange,
			Field:  field,
			Detail: fmt.Sprintf("manifest.%s: invalid range %q: %v", field, rangeExpr, err),
		}
	}
	v, err := semver.NewVersion(version)
	if err != nil {
		return &CompatibilityIssue{
			Kind:   IssueInvalidRange,
			Field:  field,
			Detail: fmt.Sprintf("host %s version %q is not semver: %v", field, version, err),
		}
	}
	if !constraint.Check(v) {
		return &CompatibilityIssue{
			Kind:   kind,
			Field:  field,
			Detail: fmt.Sprintf("manifest.%s: host %s %s does not satisfy %s", field, field, version, rangeExpr),
		}
	}
	return nil
}

// checkFrontendSDK evaluates frontend.sdk (the @asteby/metacore-sdk range the
// UI bundle was built against) against the SDK the host exposes to remotes.
// Like the top-level SDK range it fails closed when the host does not report
// its SDK version.
func checkFrontendSDK(rangeExpr, version string) *CompatibilityIssue {
	const field = "frontend.sdk"
	constraint, err := semver.NewConstraint(rangeExpr)
	if err != nil {
		return &CompatibilityIssue{Kind: IssueInvalidRange, Field: field,
			Detail: fmt.Sprintf("manifest.frontend.sdk: invalid range %q: %v", rangeExpr, err)}
	}
	if strings.TrimSpace(version) == "" {
		return &CompatibilityIssue{Kind: IssueInvalidRange, Field: field,
			Detail: fmt.Sprintf("manifest.frontend.sdk: the addon UI was built against @asteby/metacore-sdk %s but the host does not report its SDK version", rangeExpr)}
	}
	v, err := semver.NewVersion(version)
	if err != nil {
		return &CompatibilityIssue{Kind: IssueInvalidRange, Field: field,
			Detail: fmt.Sprintf("host sdk version %q is not semver: %v", version, err)}
	}
	if !constraint.Check(v) {
		return &CompatibilityIssue{Kind: IssueSDKRange, Field: field,
			Detail: fmt.Sprintf("manifest.frontend.sdk: the addon UI needs @asteby/metacore-sdk %s; this host exposes %s — upgrade the host first", rangeExpr, version)}
	}
	return nil
}

// kernelModulePath is the Go module whose release HostRuntimeVersion reports.
const kernelModulePath = "github.com/asteby/metacore-kernel"

// HostRuntimeVersion returns the metacore-kernel release the running binary
// was built with ("0.154.1", without the "v"), read from the Go build info.
// "" when it cannot be determined (a `replace` to a local path, or tests),
// which EvaluateCompatibility treats as "cannot prove" for Runtime ranges.
func HostRuntimeVersion() string {
	bi, ok := debug.ReadBuildInfo()
	if !ok {
		return ""
	}
	for _, d := range bi.Deps {
		if d.Path != kernelModulePath {
			continue
		}
		return kernelVersionOf(d)
	}
	return ""
}

// kernelVersionOf picks the release a kernel dependency stands for. A `replace`
// to a released version wins; a replace to a local path keeps the required
// release, which is what the code was written against. Go records a local-path
// replace as "(devel)": that is "no version", not an answer, so it must not
// hide the required release.
func kernelVersionOf(d *debug.Module) string {
	if d.Replace != nil {
		if v := normalizeModuleVersion(d.Replace.Version); v != "" {
			return v
		}
	}
	return normalizeModuleVersion(d.Version)
}

// normalizeModuleVersion strips the "v", rejects devel versions ("(devel)",
// "") and maps a Go pseudo-version to the release it is built on top of, so a
// host pinned to an untagged kernel commit still satisfies ">=x" ranges.
//
// Go pseudo-versions come in three shapes (go.dev/ref/mod#pseudo-versions):
//
//	vX.Y.(Z+1)-0.yyyymmddhhmmss-abcdef123456   commit after release vX.Y.Z
//	vX.Y.Z-pre.0.yyyymmddhhmmss-abcdef123456   commit after prerelease vX.Y.Z-pre
//	vX.0.0-yyyymmddhhmmss-abcdef123456         no tag reachable
//
// Semver orders all of them as prereleases of their core version, which fails
// every ">=" range. The first shape is reported as vX.Y.Z (the base release:
// the code contains it and more); the second as its base prerelease; the
// third has no release to report and returns "".
func normalizeModuleVersion(v string) string {
	v = strings.TrimPrefix(strings.TrimSpace(v), "v")
	if v == "" || strings.HasPrefix(v, "(") {
		return ""
	}
	m := pseudoVersionRe.FindStringSubmatch(v)
	if m == nil {
		return v
	}
	core, pre := m[1], m[2]
	switch {
	case pre == "" && m[3] == "":
		// vX.0.0-<ts>-<hash>: no tagged ancestor.
		return ""
	case pre != "":
		// vX.Y.Z-pre.0.<ts>-<hash>: built on prerelease vX.Y.Z-pre.
		return core + "-" + pre
	}
	// vX.Y.(Z+1)-0.<ts>-<hash>: built on release vX.Y.Z.
	parts := strings.Split(core, ".")
	patch, err := strconv.Atoi(parts[2])
	if err != nil || patch == 0 {
		return ""
	}
	return parts[0] + "." + parts[1] + "." + strconv.Itoa(patch-1)
}

// pseudoVersionRe captures (core, prerelease-before-".0.", "0." marker) of a Go
// pseudo-version whose timestamp is 14 digits and hash 12 hex characters.
var pseudoVersionRe = regexp.MustCompile(`^(\d+\.\d+\.\d+)-(?:([0-9A-Za-z.-]+?)\.0\.|(0\.))?\d{14}-[0-9a-f]{12}$`)

// CheckRuntime returns an install-blocking error when the manifest declares a
// Runtime range (compatibility.requires "metacore-kernel") the host release
// does not satisfy — or the host cannot report one. nil when there is no
// range or it is satisfied. Installers call it on install AND upgrade.
func (m *Manifest) CheckRuntime(hostRuntimeVersion string) error {
	if m.Runtime == "" {
		return nil
	}
	r := m.EvaluateCompatibility(HostCapabilityProfile{
		KernelVersion:  "",
		RuntimeVersion: hostRuntimeVersion,
	})
	for _, iss := range r.Issues {
		if iss.Field == "runtime" {
			return fmt.Errorf("%s", iss.Detail)
		}
	}
	return nil
}

// RuntimeIncompatibleError reports that an addon release targets a newer
// metacore-kernel than the host runs. Raised BEFORE schema validation of the
// manifest, whose older embedded schema would otherwise reject the unknown
// properties with an opaque jsonschema dump.
type RuntimeIncompatibleError struct {
	Addon   string
	Version string
	Range   string // compatibility.requires[metacore-kernel]
	Host    string // host kernel release
}

func (e *RuntimeIncompatibleError) Error() string {
	return fmt.Sprintf("%s %s requiere kernel %s; este host tiene %s — actualiza el host (kernel) antes de actualizar el addon",
		e.Addon, e.Version, e.Range, e.Host)
}

// RuntimeIncompatibility peeks the raw manifest.json for its metacore-kernel
// requirement and returns a *RuntimeIncompatibleError when hostRuntime does
// not satisfy it. nil when there is no range, the host version is unknown or
// unparseable, the range is unparseable, or it is satisfied.
func RuntimeIncompatibility(raw []byte, hostRuntime string) error {
	hostRuntime = strings.TrimSpace(hostRuntime)
	if hostRuntime == "" {
		return nil
	}
	var m struct {
		Metadata struct {
			Key     string `json:"key"`
			Version string `json:"version"`
		} `json:"metadata"`
		Key           string `json:"key"`
		Version       string `json:"version"`
		Compatibility struct {
			Requires []struct {
				Key     string `json:"key"`
				Version string `json:"version"`
			} `json:"requires"`
		} `json:"compatibility"`
	}
	if json.Unmarshal(raw, &m) != nil {
		return nil
	}
	for _, r := range m.Compatibility.Requires {
		if _, ok := runtimeRequirementKeys[r.Key]; !ok || strings.TrimSpace(r.Version) == "" {
			continue
		}
		// Only a real mismatch is reported; unparseable ranges/versions fall
		// through to the regular validation.
		c, err := semver.NewConstraint(strings.TrimSpace(r.Version))
		if err != nil {
			return nil
		}
		v, err := semver.NewVersion(hostRuntime)
		if err != nil || c.Check(v) {
			return nil
		}
		addon, ver := m.Key, m.Version
		if addon == "" {
			addon, ver = m.Metadata.Key, m.Metadata.Version
		}
		return &RuntimeIncompatibleError{Addon: addon, Version: ver, Range: strings.TrimSpace(r.Version), Host: hostRuntime}
	}
	return nil
}
