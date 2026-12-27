package manifest

import (
	"errors"
	"fmt"
	"github.com/asteby/metacore-kernel/capability"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/Masterminds/semver/v3"
	"github.com/asteby/metacore-kernel/manifest/computeexpr"
	v3 "github.com/asteby/metacore-kernel/manifest/v3"
)

var (
	keyRe    = regexp.MustCompile(`^[a-z][a-z0-9_]{1,63}$`)
	modelRe  = regexp.MustCompile(`^[a-z][a-z0-9_]{0,63}$`)
	columnRe = regexp.MustCompile(`^[a-z][a-z0-9_]{0,62}$`)
	// modelKeyRe matches a model REFERENCE — a relation's `through`/`pivot` or
	// any cross-addon model handle. Unlike modelRe (snake_case table names) it
	// accepts PascalCase model keys ("Vehicle", "PurchaseOrder") because that is
	// how authors reference models everywhere else (dynamic_select `ref`,
	// foreign_keys.references.model), and a relation's target is RESOLVED AT
	// RUNTIME against the global model registry — it is NOT required to be a
	// local table. Case-insensitive first char so both "vehicles" and "Vehicle"
	// validate.
	modelKeyRe = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_.]{0,63}$`)
	// customValidatorRe matches "<namespace>.<symbol>" identifiers used by
	// ValidationRule.Custom — keeps it injection-safe for log lines and
	// future router lookups. As of v0.9.0 the same field also accepts
	// `$org.<key>` references that the metadata service swaps for the
	// org-configured validator at request time, so the regex below is
	// matched against the *unprefixed* tail when the value starts with
	// "$org.". This keeps fiscal/regional rules out of core: kernel and
	// SDK only know how to apply a validator the org config picks.
	customValidatorRe = regexp.MustCompile(`^[a-z][a-z0-9_]*(\.[a-z][a-z0-9_]*)+$`)
	// orgRefRe matches the `$org.<key>` form that defers validator
	// resolution to org config. The key alphabet matches columnRe (snake
	// identifiers) so it stays grep-friendly across audits.
	orgRefRe = regexp.MustCompile(`^\$org\.[a-z][a-z0-9_]*$`)

	// optionsSourceRe matches a dynamic options-provider key on
	// ColumnDef.OptionsSource. Deliberately the SAME pattern as the v3 schema's
	// Column.options_source so the strict (jsonschema) and legacy validation
	// planes accept exactly the same keys. Open enum: format only — the actual
	// provider registry lives in the host.
	optionsSourceRe = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)
	// validVisibility is the closed set of ColumnDef.Visibility values.
	// Empty string is also accepted at the call site as the legacy default.
	validVisibility = map[string]struct{}{
		"all":   {},
		"table": {},
		"modal": {},
		"list":  {},
	}
	// validRelationKinds lists the shapes RelationDef supports today.
	// New cardinalities (one_to_one, polymorphic) extend this map without
	// touching the surrounding loop — the discriminator stays stable.
	//
	// belongs_to lands in v0.9.0 to power ColumnDef.Ref auto-derivation:
	// a belongs_to declaration says "this model carries the FK column
	// `ForeignKey` pointing at `Through.References`", so the column with
	// that name reports Ref=Through automatically without per-column
	// wiring. Validation enforces Pivot-empty for belongs_to (same shape
	// as one_to_many in that regard).
	validRelationKinds = map[string]struct{}{
		"one_to_many":  {},
		"many_to_many": {},
		"belongs_to":   {},
	}
	// validTriggerTypes lists the dispatch shapes ActionTrigger supports.
	// The set is closed: addon authors that need a custom dispatcher pick
	// "wasm" (and ship the implementation as an exported function) rather
	// than minting a new type.
	validTriggerTypes = map[string]struct{}{
		"wasm":       {},
		"webhook":    {},
		"noop":       {},
		"connector":  {},
		"native":     {},
		"capability": {},
		"set_fields": {},
	}
	// validLifecycleHookEvents enumerates the manifest.LifecycleHooks map
	// keys the kernel knows how to fire. "install"/"uninstall"/"enable"/
	// "disable"/"upgrade" come from the installer; the "before_*"/"after_*"
	// family runs from dynamic.Service around model mutations.
	//
	// Authors who declare an event outside this set hit a validation error
	// at install time — manifests stay self-documenting and a typo never
	// silently turns into a hook that never fires.
	validLifecycleHookEvents = map[string]struct{}{
		"install":       {},
		"uninstall":     {},
		"enable":        {},
		"disable":       {},
		"upgrade":       {},
		"before_create": {},
		"after_create":  {},
		"before_update": {},
		"after_update":  {},
		"before_delete": {},
		"after_delete":  {},
	}
	// validLifecycleHookTargets enumerates the HookTarget.Type values an
	// addon can declare. The runner ships dispatchers for "wasm" and
	// "webhook"; "prompt" is reserved for a future LLM dispatcher and
	// validates but runs as a no-op until a host wires one in.
	validLifecycleHookTargets = map[string]struct{}{
		"wasm":     {},
		"compiled": {},
		"webhook":  {},
		"prompt":   {},
	}
	// lifecycleBeforeEvents lists the events that semantically veto the
	// operation on error. Used to reject `async: true` combined with a
	// before-hook — the runner needs to block on the result to honour the
	// veto, so async would silently degrade the contract.
	lifecycleBeforeEvents = map[string]struct{}{
		"install":       {},
		"uninstall":     {},
		"enable":        {},
		"disable":       {},
		"upgrade":       {},
		"before_create": {},
		"before_update": {},
		"before_delete": {},
	}
	// validFrontendLayouts is the closed set of FrontendSpec.Layout values.
	// Empty string is accepted at the call site and treated as "shell" for
	// backwards compatibility with manifests authored before the field
	// landed. "immersive" opts the addon into a full-viewport takeover
	// (POS terminals, kitchen-display screens, customer-facing kiosks).
	validFrontendLayouts = map[string]struct{}{
		"shell":     {},
		"immersive": {},
	}
	// validFrontendLoads is the closed set of FrontendSpec.Load values.
	// Empty string = host default (action). "idle" is accepted for forward
	// compat but hosts should not idle-prefetch remotes (shell TTI regression).
	validFrontendLoads = map[string]struct{}{
		"eager":  {},
		"route":  {},
		"action": {},
		"idle":   {},
	}
	// triggerExportRe matches a wasm export symbol. Same alphabet as a Go
	// identifier (lower/upper letters, digits, underscore) so the validator
	// can be used identically against TinyGo, Rust and AssemblyScript
	// outputs. Re-declared (instead of reusing columnRe) because export
	// names commonly start with uppercase or are CamelCase.
	triggerExportRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,127}$`)
	// relationNameRe and pivotRe match the same alphabet as columnRe /
	// modelRe respectively. Re-declared as aliases so the relation
	// validator reads cleanly and a future tweak to the relation alphabet
	// does not silently widen unrelated identifiers.
	relationNameRe = columnRe
	pivotRe        = modelKeyRe
	// validWidgets enumerates the widget slugs the UI knows how to render.
	// Kept as a map so adding entries is cheap; addons that need a custom
	// widget can ship it via a federated module and pick a slug we extend
	// this list with — it is not meant to gate addon innovation, just to
	// catch typos and reject undefined values at install time.
	validWidgets = map[string]struct{}{
		"text":         {},
		"textarea":     {},
		"select":       {},
		"multi_select": {},
		"search":       {},
		"number":       {},
		"date":         {},
		"datetime":     {},
		"email":        {},
		"url":          {},
		"boolean":      {},
		"image":        {},
		"file":         {},
		"richtext":     {},
		"json":         {},
		"relation":     {},
		"password":     {},
		"slider":       {},
		"rating":       {},
		// "icon": lucide-name-or-image picker (runtime-react IconPickerField,
		// SDK 28.2.0). Value is a lucide slug or an uploaded image path.
		"icon": {},
		// "upload": file picker that POSTs to the host upload endpoint and
		// stores the returned path (runtime-react UploadField). Documented in
		// the v3 schema since day one; the whitelist just never caught up.
		"upload": {},
		// "color": hex color picker (runtime-react ColorPickerField). Value is
		// a "#rrggbb" string — brand kits, theme tokens, stage colors.
		"color": {},
	}
	// defaultRe allows only safe DDL DEFAULT expressions:
	//   numeric literal:   42 | 42.5 | -3
	//   quoted string:     'pending' (no embedded quotes or semicolons)
	//   builtin function:  now() | gen_random_uuid() | uuid_generate_v4() | true | false | null
	defaultRe = regexp.MustCompile(
		`^(` +
			`-?\d+(\.\d+)?` + // numeric
			`|'[^'";\\]*'` + // simple quoted string
			`|now\(\)|gen_random_uuid\(\)|uuid_generate_v4\(\)|current_timestamp` +
			`|true|false|null` +
			`)$`)
)

// ValidateAdvisory performs the same structural + semantic check as Validate
// and additionally returns a list of advisory warnings. Warnings are
// non-fatal — they communicate deprecated fields, reserved-but-not-yet
// implemented runtime values, and field-cross-check mismatches that an
// addon author should fix but do not break installation.
//
// Returned warnings are stable strings of the form
// `manifest.<path>: <message>` so consumers can grep them. The function
// keeps the same fail-fast semantics as Validate for errors: the first
// error short-circuits the rest of the walk. Warnings emitted before the
// error are still returned alongside it.
//
// Hosts that want to surface the warnings into operator logs should call
// ValidateAdvisory; everything else can keep calling Validate.
func (m *Manifest) ValidateAdvisory(kernelVersion string) ([]string, error) {
	if m == nil {
		return nil, fmt.Errorf("manifest: nil")
	}
	var warnings []string
	warnings = append(warnings, v3.RoleMissingWarnings(m.RoleFacts())...)
	_, roleWarns := m.CheckRoles(nil)
	warnings = append(warnings, roleWarns...)
	warnings = append(warnings, m.UnknownCapabilityWarnings(nil)...)
	// Events at the manifest root were the v0.x mechanism to declare the
	// event names an addon could emit. As of v0.11.0 the gate is the set
	// of `event:emit` capabilities the addon requests — manifest.events
	// is read-only documentation and will be derived from capabilities in
	// v2. Emit a warning when both are present and the rooted Events slice
	// declares names the capabilities do not cover, so authors notice the
	// drift before the schema-level deprecation lands. See
	// docs/wasm-abi.md "Reserved / advisory fields".
	if len(m.Events) > 0 {
		emit := make(map[string]struct{}, len(m.Capabilities))
		for _, c := range m.Capabilities {
			if c.Kind == "event:emit" {
				emit[c.Target] = struct{}{}
			}
		}
		for _, ev := range m.Events {
			if _, ok := emit[ev]; ok {
				continue
			}
			warnings = append(warnings, fmt.Sprintf(
				"manifest.events: %q has no matching capability[event:emit] — "+
					"manifest.events is deprecated (derived from capabilities in v2); "+
					"declare a capability {kind:\"event:emit\", target:%q} instead",
				ev, ev))
		}
	}
	// Backend.Runtime=="binary" was reserved in the ABI v1.0 freeze for a
	// future native side-car runtime. The manifest validates but the kernel
	// has no installer or invoker for it — emit a warning so addon authors
	// know the field is accepted at authoring time but the addon will fail
	// at install/invoke time. host.LoadWASMFromBundle surfaces the install
	// error with code "runtime_not_implemented".
	if m.Backend != nil && m.Backend.Runtime == "binary" {
		warnings = append(warnings, "manifest.backend.runtime: \"binary\" "+
			"is reserved for a future native side-car runtime; the manifest "+
			"is accepted but installation will fail with "+
			"runtime_not_implemented")
	}
	warnings = append(warnings, readPermissionOracleWarnings(m.ModelDefinitions)...)
	if err := m.validateStrict(kernelVersion); err != nil {
		return warnings, err
	}
	return warnings, nil
}

// readPermissionOracleWarnings flags guards that let a writer infer a column
// gated by read_permission by trial: a constraint whose expression reads it
// (the write is accepted or refused depending on the hidden value) and a
// unique column (a duplicate answer says the value exists). They stay valid —
// "price >= cost, ask for approval" is the motivating POS case — but the
// author should not give write access on the model to roles without the
// permission. See docs/access-policies.md "Oráculos residuales".
func readPermissionOracleWarnings(defs []ModelDefinition) []string {
	var out []string
	for _, md := range defs {
		gated := map[string]string{}
		for _, c := range md.Columns {
			if c.ReadPermission != "" {
				gated[c.Name] = c.ReadPermission
			}
		}
		if len(gated) == 0 {
			continue
		}
		for _, c := range md.Columns {
			if c.Unique && gated[c.Name] != "" {
				out = append(out, fmt.Sprintf("model_definitions[%s].columns[%s]: unique on a column gated by read_permission %q lets a writer probe whether a value exists", md.ModelKey, c.Name, gated[c.Name]))
			}
			for _, con := range c.Constraints {
				for _, id := range constraintIdents(con.Expr) {
					if p := gated[id]; p != "" {
						out = append(out, fmt.Sprintf("model_definitions[%s].columns[%s].constraints[%s]: the guard reads %q (read_permission %q); a writer without the permission can infer it from accept/refuse", md.ModelKey, c.Name, con.ErrorKey, id, p))
					}
				}
			}
		}
	}
	return out
}

// constraintIdents returns the column identifiers of a guard expression
// ("price >= cost * 1.1" → price, cost), deduplicated.
func constraintIdents(expr string) []string {
	seen := map[string]bool{}
	var out []string
	for _, tok := range constraintIdentRe.FindAllString(expr, -1) {
		if !seen[tok] {
			seen[tok] = true
			out = append(out, tok)
		}
	}
	return out
}

var constraintIdentRe = regexp.MustCompile(`[A-Za-z_][A-Za-z0-9_]*`)

// Validate performs a full structural + semantic check of the manifest.
// It is cheap and side-effect free; callers should run it before install.
//
// Validate is the legacy entry-point and intentionally returns only the
// first hard error. Use ValidateAdvisory to surface non-fatal warnings
// alongside the error (deprecated fields, reserved runtimes, etc.).
func (m *Manifest) Validate(kernelVersion string) error {
	if m == nil {
		return fmt.Errorf("manifest: nil")
	}
	return m.validateStrict(kernelVersion)
}

// validateStrict is the structural / semantic check shared by Validate and
// ValidateAdvisory. Splitting it out keeps the advisory warnings from
// affecting either call's error contract.
func (m *Manifest) validateStrict(kernelVersion string) error {
	if m == nil {
		return fmt.Errorf("manifest: nil")
	}
	if !keyRe.MatchString(m.Key) {
		return fmt.Errorf("manifest: invalid key %q", m.Key)
	}
	if strings.TrimSpace(m.Name) == "" {
		return fmt.Errorf("manifest: name required")
	}
	if _, err := semver.NewVersion(m.Version); err != nil {
		return fmt.Errorf("manifest: version %q is not semver: %w", m.Version, err)
	}
	for i, st := range m.Settings {
		if st.Scope != "" && st.Scope != SettingScopeOrg && st.Scope != SettingScopeBranch && st.Scope != SettingScopeMarket && st.Scope != SettingScopeEntity {
			return fmt.Errorf("manifest: settings[%d].scope %q is not one of org|branch|market|entity", i, st.Scope)
		}
	}
	if err := m.checkKernelRange(kernelVersion); err != nil {
		return err
	}
	if errs, _ := m.CheckRoles(nil); len(errs) > 0 {
		return fmt.Errorf("manifest: %s", errs[0])
	}
	// Index every model's declared columns by model KEY so the compute-engine
	// cross-field checks (rollup target on the parent, rollup from on the
	// child, formula identifiers on the model) can resolve columns across
	// models. Mirrors the v3 validator so a manifest fails identically on both
	// the v3 and the legacy/install surfaces ("dual validation gotcha").
	colsByModel := make(map[string]map[string]struct{}, len(m.ModelDefinitions))
	for _, md := range m.ModelDefinitions {
		set := make(map[string]struct{}, len(md.Columns))
		for _, c := range md.Columns {
			set[c.Name] = struct{}{}
		}
		colsByModel[md.ModelKey] = set
	}

	for i, md := range m.ModelDefinitions {
		if !modelRe.MatchString(md.TableName) {
			return fmt.Errorf("manifest.model_definitions[%d]: invalid table_name %q", i, md.TableName)
		}
		if md.ModelKey == "" {
			return fmt.Errorf("manifest.model_definitions[%d]: model_key required", i)
		}
		if len(md.Columns) == 0 {
			return fmt.Errorf("manifest.model_definitions[%d]: columns required", i)
		}
		for j, col := range md.Columns {
			// Block SQL injection via column name — the DDL generator uses
			// %q which does not escape embedded quotes per Postgres rules.
			if !columnRe.MatchString(col.Name) {
				return fmt.Errorf("manifest.model_definitions[%d].columns[%d]: invalid name %q", i, j, col.Name)
			}
			// Default goes raw into `DEFAULT <expr>` — whitelist literals
			// across the union type (string | number | bool | nil).
			if _, ok := DefaultLiteral(col.Default); !ok {
				return fmt.Errorf("manifest.model_definitions[%d].columns[%d].default: %v not allowed (use numeric, 'quoted' literal, now(), gen_random_uuid(), true, false, null)", i, j, col.Default)
			}
			if err := validateColumnExtensions(col, m.Key); err != nil {
				return fmt.Errorf("manifest.model_definitions[%d].columns[%d]: %w", i, j, err)
			}
		}
		if err := validateRecordPresentation(md); err != nil {
			return fmt.Errorf("manifest.model_definitions[%d]: %w", i, err)
		}
		if err := validateRelations(md.Relations); err != nil {
			return fmt.Errorf("manifest.model_definitions[%d].%w", i, err)
		}
		if err := validateDerivedReadPermissions(md, m.ModelDefinitions); err != nil {
			return fmt.Errorf("manifest.model_definitions[%d].%w", i, err)
		}
		if err := validateSeed(md.Seed, md.Columns); err != nil {
			return fmt.Errorf("manifest.model_definitions[%d].%w", i, err)
		}
		if err := validateComputeFormulas(md.Formulas, colsByModel[md.ModelKey]); err != nil {
			return fmt.Errorf("manifest.model_definitions[%d].%w", i, err)
		}
		if err := validateGeneratedColumns(md.Columns, colsByModel[md.ModelKey]); err != nil {
			return fmt.Errorf("manifest.model_definitions[%d].%w", i, err)
		}
		if err := validateComputeRollups(md.Relations, colsByModel[md.ModelKey], colsByModel); err != nil {
			return fmt.Errorf("manifest.model_definitions[%d].%w", i, err)
		}
		if err := validateInlineRelations(md.Relations, colsByModel); err != nil {
			return fmt.Errorf("manifest.model_definitions[%d].%w", i, err)
		}
		if err := validateStageMachine(md); err != nil {
			return fmt.Errorf("manifest.model_definitions[%d].%w", i, err)
		}
		if err := validateConstraints(md, colsByModel[md.ModelKey]); err != nil {
			return fmt.Errorf("manifest.model_definitions[%d].%w", i, err)
		}
		if err := validateDocumentForms(md.DocumentForms, colsByModel[md.ModelKey]); err != nil {
			return fmt.Errorf("manifest.model_definitions[%d].%w", i, err)
		}
		for ri, r := range md.Rules {
			if r.Kind == "unique" {
				if err := v3.ValidateUniqueRule(r.ErrorKey, r.Columns, r.Field, r.Where, r.Ref, r.Parent, r.Require, r.Sum, r.Max, r.OnMissingParent, r.Enforce, colsByModel[md.ModelKey]); err != nil {
					return fmt.Errorf("manifest.model_definitions[%d].rules[%d]: %w", i, ri, err)
				}
				continue
			}
			if err := v3.ValidateCrossRule(r.Kind, r.ErrorKey, r.Ref, r.Parent, r.Require, r.Sum, r.Max, r.Where, colsByModel[md.ModelKey]); err != nil {
				return fmt.Errorf("manifest.model_definitions[%d].rules[%d]: %w", i, ri, err)
			}
			if err := v3.ValidateOnMissingParent(r.OnMissingParent); err != nil {
				return fmt.Errorf("manifest.model_definitions[%d].rules[%d]: %w", i, ri, err)
			}
		}
		if err := validateSequences(md); err != nil {
			return fmt.Errorf("manifest.model_definitions[%d].%w", i, err)
		}
	}
	if err := m.validatePipelineRuntime(); err != nil {
		return err
	}
	if err := m.validateSetup(); err != nil {
		return err
	}
	if err := m.validateDocuments(); err != nil {
		return err
	}
	if err := m.validatePublicRoutes(); err != nil {
		return err
	}
	for i, c := range m.Capabilities {
		if !strings.Contains(c.Kind, ":") {
			return fmt.Errorf("manifest.capabilities[%d]: kind must be namespaced (e.g. db:read)", i)
		}
		if c.Target == "" {
			return fmt.Errorf("manifest.capabilities[%d]: target required", i)
		}
		// Bare `*` would grant access to everything — including link-local
		// metadata addresses (169.254.169.254), loopback, and private
		// ranges. Require a concrete host segment for egress permissions.
		if (c.Kind == "http:fetch" || c.Kind == "smtp:send") && strings.HasPrefix(c.Target, "connector:") {
			// Host resolved at runtime from the org's connector credential
			// (security.ConnectorHostRef), e.g. "connector:woocommerce.store_url".
			conn, cred, ok := strings.Cut(strings.TrimPrefix(c.Target, "connector:"), ".")
			if !ok || conn == "" || cred == "" || strings.ContainsAny(conn+cred, "*/: .") {
				return fmt.Errorf("manifest.capabilities[%d].target: %q must be \"connector:<connector>.<credential>\"", i, c.Target)
			}
			for _, cd := range m.Connectors {
				if cd.Key != conn {
					continue
				}
				declared := false
				for _, cr := range cd.Credentials {
					declared = declared || cr.Key == cred
				}
				if !declared {
					return fmt.Errorf("manifest.capabilities[%d].target: %q references undeclared credential %q on connector %q", i, c.Target, cred, conn)
				}
			}
			continue
		}
		if c.Kind == "http:fetch" || c.Kind == "smtp:send" {
			if c.Target == "*" || c.Target == "*.*" || strings.HasPrefix(c.Target, "*.") && !strings.Contains(strings.TrimPrefix(c.Target, "*."), ".") {
				return fmt.Errorf("manifest.capabilities[%d].target: %q is too broad for http:fetch (require a concrete TLD like api.example.com or *.example.com)", i, c.Target)
			}
		}
		if c.Target == "*" && (c.Kind == "db:read" || c.Kind == "db:write") {
			return fmt.Errorf("manifest.capabilities[%d].target: wildcard %q not allowed for %s — declare explicit model names", i, c.Target, c.Kind)
		}
	}
	if err := m.validateBackend(); err != nil {
		return err
	}
	if m.NativeService != nil {
		if err := m.NativeService.Validate(); err != nil {
			return fmt.Errorf("manifest.native_service: %w", err)
		}
	}
	if err := m.validateActionTriggers(); err != nil {
		return err
	}
	if err := m.validateActionFields(); err != nil {
		return err
	}
	if err := m.validateActionIdempotency(); err != nil {
		return err
	}
	if err := m.validateActionPresentation(); err != nil {
		return err
	}
	if err := m.validateIngestDefs(); err != nil {
		return err
	}
	if err := m.validateLifecycleHooks(); err != nil {
		return err
	}
	if m.Frontend != nil {
		switch m.Frontend.Format {
		case "federation", "script", "":
			// ok
		default:
			return fmt.Errorf("manifest.frontend.format: unknown %q", m.Frontend.Format)
		}
		if m.Frontend.Layout != "" {
			if _, ok := validFrontendLayouts[m.Frontend.Layout]; !ok {
				return fmt.Errorf("manifest.frontend.layout: unknown %q (want shell|immersive)", m.Frontend.Layout)
			}
		}
		if m.Frontend.Load != "" {
			if _, ok := validFrontendLoads[m.Frontend.Load]; !ok {
				return fmt.Errorf("manifest.frontend.load: unknown %q (want eager|route|action|idle)", m.Frontend.Load)
			}
		}
		if errs := v3.ValidateFrontendUI(m.Frontend.Format, m.Frontend.Expose, m.Frontend.SDK, m.Frontend.Pages); len(errs) > 0 {
			return fmt.Errorf("manifest.%s", strings.Join(errs, "; manifest."))
		}
	}
	return m.validateUIViews()
}

// validateUIViews applies the structural rules of declarative views (nav
// view_type + view) and detail panels to the legacy carrier. Column and
// relation existence is checked by the v3 validator, which knows the declared
// columns; here only shape is enforced so a v2 manifest cannot smuggle an
// inconsistent view past install.
func (m *Manifest) validateUIViews() error {
	var errs []string
	var walk func(items []NavItem, path string)
	walk = func(items []NavItem, path string) {
		for i, it := range items {
			where := fmt.Sprintf("%s[%d]", path, i)
			errs = append(errs, v3.ValidateNavView(where, it.Model, it.ViewType, it.View)...)
			if len(it.Items) > 0 {
				walk(it.Items, where+".items")
			}
		}
	}
	for gi, g := range m.Navigation {
		walk(g.Items, fmt.Sprintf("navigation[%d].items", gi))
	}
	federated := m.Frontend != nil && m.Frontend.Format == "federation"
	for di, d := range m.ModelDefinitions {
		if d.Detail != nil {
			errs = append(errs, v3.ValidateModelDetail(fmt.Sprintf("model_definitions[%d].detail", di), d.ModelKey, d.Detail, federated)...)
		}
	}
	if len(errs) > 0 {
		return fmt.Errorf("manifest.%s", strings.Join(errs, "; manifest."))
	}
	return nil
}

// validateBackend enforces the runtime whitelist and — for wasm — that each
// dispatchable hook resolves to an exported function name. Keeping the check
// here (not in the wasm runtime) means validation stays side-effect free and
// catches misconfigured manifests before we even load any bytes.
func (m *Manifest) validateBackend() error {
	if m.Backend == nil {
		return nil
	}
	switch m.Backend.Runtime {
	case "webhook", "wasm", "binary":
		// ok
	default:
		return fmt.Errorf("manifest.backend.runtime: unknown %q (want webhook|wasm|binary)", m.Backend.Runtime)
	}
	if c := m.Backend.Concurrency; c < 0 || c > MaxConcurrency {
		return fmt.Errorf("manifest.backend.concurrency: %d out of range (0..%d)", c, MaxConcurrency)
	}
	if m.Backend.Runtime == "wasm" {
		if strings.TrimSpace(m.Backend.Entry) == "" {
			return fmt.Errorf("manifest.backend.entry: required when runtime=wasm")
		}
		exports := make(map[string]struct{}, len(m.Backend.Exports))
		for _, e := range m.Backend.Exports {
			exports[e] = struct{}{}
		}
		for hookKey := range m.Hooks {
			// hookKey format: "<model>::<action>" — the action half must be
			// exported so the wasm host can resolve it at dispatch time.
			parts := strings.SplitN(hookKey, "::", 2)
			if len(parts) != 2 {
				continue
			}
			action := parts[1]
			if _, ok := exports[action]; !ok {
				return fmt.Errorf("manifest.hooks[%q]: action %q is not listed in backend.exports", hookKey, action)
			}
		}
	}
	return nil
}

// validateActionTriggers walks every ActionDef carried by the manifest
// (the Actions map keyed by model and the Actions slice on each
// ModelExtension) and enforces ActionTrigger.validate against the exports
// declared by Backend.Exports. The Backend exports set is hoisted once so the
// per-trigger checks stay O(triggers) instead of O(triggers * exports). When
// no Backend.Exports list is declared (v3 manifests, whose wasm handlers are
// the export surface) the membership cross-check is skipped — symbol shape is
// still validated. Manifests without any Trigger field set are a no-op so the
// legacy authoring style keeps validating.
func (m *Manifest) validateActionTriggers() error {
	exports := m.backendExportSet()
	for model, defs := range m.Actions {
		for i := range defs {
			if err := validateActionTrigger(defs[i].Trigger, exports); err != nil {
				return fmt.Errorf("manifest.actions[%q][%d].%w", model, i, err)
			}
		}
	}
	for i, ext := range m.Extensions {
		for j := range ext.Actions {
			if err := validateActionTrigger(ext.Actions[j].Trigger, exports); err != nil {
				return fmt.Errorf("manifest.extensions[%d].actions[%d].%w", i, j, err)
			}
		}
	}
	// Tools and subscriptions share the exact same ActionTrigger shape (Fase D:
	// one invoker, one validation path — see handlerToTrigger in from_v3.go).
	for i := range m.Tools {
		if err := validateActionTrigger(m.Tools[i].Trigger, exports); err != nil {
			return fmt.Errorf("manifest.tools[%d].%w", i, err)
		}
	}
	for i := range m.Subscriptions {
		if err := validateActionTrigger(m.Subscriptions[i].Trigger, exports); err != nil {
			return fmt.Errorf("manifest.subscriptions[%d].%w", i, err)
		}
	}
	return nil
}

// validateActionIdempotency enforces that any ActionDef declaring an
// idempotency block names a non-empty key field. This mirrors the lenient
// v3.Validate check so a manifest that passes one plane passes the other (the
// "double validation" contract). Actions without idempotency are a no-op.
func (m *Manifest) validateActionIdempotency() error {
	check := func(where string, def *ActionDef) error {
		if def.Idempotency != nil && strings.TrimSpace(def.Idempotency.KeyField) == "" {
			return fmt.Errorf("%s.idempotency requires a non-empty keyField", where)
		}
		// Wizard steps mirror the lenient v3 check: steps ⊕ fields is
		// ambiguous, and every page needs a title + at least one field.
		if len(def.Steps) > 0 && len(def.Fields) > 0 {
			return fmt.Errorf("%s declares both steps and fields — declare one or the other", where)
		}
		for si, st := range def.Steps {
			if strings.TrimSpace(st.Title) == "" {
				return fmt.Errorf("%s.steps[%d]: title required", where, si)
			}
			if len(st.Fields) == 0 {
				return fmt.Errorf("%s.steps[%d]: fields required (a wizard page must render something)", where, si)
			}
		}
		return nil
	}
	for model, defs := range m.Actions {
		for i := range defs {
			if err := check(fmt.Sprintf("manifest.actions[%q][%d]", model, i), &defs[i]); err != nil {
				return err
			}
		}
	}
	for i, ext := range m.Extensions {
		for j := range ext.Actions {
			if err := check(fmt.Sprintf("manifest.extensions[%d].actions[%d]", i, j), &ext.Actions[j]); err != nil {
				return err
			}
		}
	}
	return nil
}

// validateActionPresentation is the legacy twin of the v3 confirm_typed / tone
// rules that can be checked without the target model: a named field and a
// closed tone enum. (Whether the field is a column of the model is the v3
// plane's job.)
func (m *Manifest) validateActionPresentation() error {
	check := func(where string, def *ActionDef) error {
		if def.ConfirmTyped != nil && strings.TrimSpace(def.ConfirmTyped.Field) == "" {
			return fmt.Errorf("%s.confirmTyped requires a non-empty field", where)
		}
		switch def.Tone {
		case "", "default", "danger":
		default:
			return fmt.Errorf("%s.tone %q is not one of default|danger", where, def.Tone)
		}
		if def.Priority != "" {
			if _, ok := v3.ActionPriorities[def.Priority]; !ok {
				return fmt.Errorf("%s.priority %q is not one of primary|secondary|overflow", where, def.Priority)
			}
		}
		return nil
	}
	for model, defs := range m.Actions {
		for i := range defs {
			if err := check(fmt.Sprintf("manifest.actions[%q][%d]", model, i), &defs[i]); err != nil {
				return err
			}
		}
	}
	for i, ext := range m.Extensions {
		for j := range ext.Actions {
			if err := check(fmt.Sprintf("manifest.extensions[%d].actions[%d]", i, j), &ext.Actions[j]); err != nil {
				return err
			}
		}
	}
	return nil
}

// validateIngestDefs is the legacy twin of the v3 Model.ingest structural rules
// (key size, enum and range checks). Index/column coverage needs the model and
// is the v3 plane's job.
func (m *Manifest) validateIngestDefs() error {
	for i, d := range m.ModelDefinitions {
		ig := d.Ingest
		if ig == nil {
			continue
		}
		where := fmt.Sprintf("model_definitions[%d] (%s).ingest", i, d.ModelKey)
		if n := len(ig.Key); n < 1 || n > 4 {
			return fmt.Errorf("%s.key needs 1 to 4 columns, got %d", where, n)
		}
		switch ig.OnDelete {
		case "", "soft", "ignore":
		default:
			return fmt.Errorf("%s.on_delete %q is not one of soft|ignore", where, ig.OnDelete)
		}
		if ig.MaxBatch != 0 && (ig.MaxBatch < 1 || ig.MaxBatch > 1000) {
			return fmt.Errorf("%s.max_batch %d must be between 1 and 1000", where, ig.MaxBatch)
		}
	}
	return nil
}

// validateActionFields walks every action FieldDef the manifest carries (the
// Actions map keyed by model and the Actions slice on each ModelExtension,
// recursing into item_fields line-item groups) and enforces the FORMAT of any
// options_source key with the SAME alphabet as the v3 schema pattern
// (^[a-z][a-z0-9_]*$). This mirrors validateColumnExtensions for columns so a
// manifest that passes v3.Validate never fails the strict legacy validation —
// the "double validation" planes stay in agreement. Fields without an
// options_source are a no-op, so legacy action forms keep validating.
func (m *Manifest) validateActionFields() error {
	for model, defs := range m.Actions {
		for i := range defs {
			if err := validateFieldOptionsSource(defs[i].Fields); err != nil {
				return fmt.Errorf("manifest.actions[%q][%d].%w", model, i, err)
			}
		}
	}
	for i, ext := range m.Extensions {
		for j := range ext.Actions {
			if err := validateFieldOptionsSource(ext.Actions[j].Fields); err != nil {
				return fmt.Errorf("manifest.extensions[%d].actions[%d].%w", i, j, err)
			}
		}
	}
	return nil
}

// validateFieldOptionsSource enforces the options_source key format on a list
// of action fields, recursing into each field's item_fields (line-items).
func validateFieldOptionsSource(fields []FieldDef) error {
	for i := range fields {
		f := fields[i]
		if f.OptionsSource != "" && !optionsSourceRe.MatchString(f.OptionsSource) {
			return fmt.Errorf("fields[%d].options_source %q must match %s", i, f.OptionsSource, optionsSourceRe)
		}
		if err := validateOptionWhen(f.DependsOn, f.Options); err != nil {
			return fmt.Errorf("fields[%d].%w", i, err)
		}
		if len(f.ItemFields) > 0 {
			if err := validateFieldOptionsSource(f.ItemFields); err != nil {
				return fmt.Errorf("fields[%d].%w", i, err)
			}
		}
	}
	return nil
}

// backendExportSet hoists Backend.Exports into a lookup-friendly map. A nil
// Backend or empty Exports list both yield an empty (non-nil) map so callers
// can probe with a single membership check.
func (m *Manifest) backendExportSet() map[string]struct{} {
	if m.Backend == nil || len(m.Backend.Exports) == 0 {
		return map[string]struct{}{}
	}
	out := make(map[string]struct{}, len(m.Backend.Exports))
	for _, e := range m.Backend.Exports {
		out[e] = struct{}{}
	}
	return out
}

// validateActionTrigger enforces the ActionTrigger contract. The exports
// argument is the Backend.Exports lookup hoisted by the caller so wasm
// triggers can be cross-checked without re-walking the slice. A nil trigger
// is a no-op (legacy ActionDefs validate exactly as before).
func validateActionTrigger(t *ActionTrigger, exports map[string]struct{}) error {
	if t == nil {
		return nil
	}
	if _, ok := validTriggerTypes[t.Type]; !ok {
		return fmt.Errorf("trigger.type: unknown %q (want wasm|webhook|noop|connector|native|capability|set_fields)", t.Type)
	}
	if t.Type != "capability" && (t.Capability != "" || len(t.Input) > 0) {
		return fmt.Errorf("trigger: capability/input are only allowed when type=capability")
	}
	if t.Type != "webhook" && triggerHasWebhookConfig(t) {
		return fmt.Errorf("trigger: url/url_ref/url_setting/path/method/signing/send_record/timeout_ms/retries/on_success are only allowed when type=webhook")
	}
	if t.Type != "set_fields" && t.Set != nil {
		return fmt.Errorf("trigger.set: only allowed when type=set_fields")
	}
	switch t.Type {
	case "wasm":
		if strings.TrimSpace(t.Export) == "" {
			return fmt.Errorf("trigger.export: required when type=wasm")
		}
		if !triggerExportRe.MatchString(t.Export) {
			return fmt.Errorf("trigger.export: invalid symbol %q", t.Export)
		}
		// Cross-check against Backend.Exports only when an export list was
		// actually declared — the same lenient rule validateLifecycleHooks
		// already applies. A v3 manifest carries no separate backend block:
		// the wasm handler functions ARE the export surface, so an empty set
		// means "nothing authoritative to cross-check" rather than "the
		// backend exports nothing". Legacy manifests that ship an explicit
		// Backend.Exports keep strict typo enforcement.
		if len(exports) > 0 {
			if _, ok := exports[t.Export]; !ok {
				return fmt.Errorf("trigger.export: %q not declared in backend.exports", t.Export)
			}
		}
	case "connector":
		// Cross-addon connector dispatch: the export lives in the
		// connector-owning addon, NOT this addon, so it is deliberately NOT
		// cross-checked against this manifest's exports. Both the connector key
		// and the export symbol are required and must be well-formed.
		if strings.TrimSpace(t.Connector) == "" {
			return fmt.Errorf("trigger.connector: required when type=connector")
		}
		if strings.TrimSpace(t.Export) == "" {
			return fmt.Errorf("trigger.export: required when type=connector")
		}
		if !triggerExportRe.MatchString(t.Export) {
			return fmt.Errorf("trigger.export: invalid symbol %q", t.Export)
		}
	case "capability":
		if !capability.ValidKey(t.Capability) {
			return fmt.Errorf("trigger.capability: valid capability key is required when type=capability")
		}
		if t.Export != "" || t.Connector != "" || t.Operation != "" || t.RunInTx {
			return fmt.Errorf("trigger: capability cannot declare export, connector, operation, or run_in_tx")
		}
		var contract *capability.Contract
		if c, known := capability.Lookup(t.Capability); known {
			contract = &c
		}
		if errs := capability.ValidateInput(t.Input, contract); len(errs) > 0 {
			return fmt.Errorf("trigger.%s", errs[0])
		}
	case "native":
		if !triggerExportRe.MatchString(t.Operation) {
			return fmt.Errorf("trigger.operation: valid operation is required when type=native")
		}
		if t.Export != "" || t.Connector != "" || t.RunInTx {
			return fmt.Errorf("trigger: native cannot declare export, connector, or run_in_tx")
		}
	case "webhook":
		// Webhook triggers cannot honour RunInTx — the network hop escapes
		// the request transaction, so the kernel would silently drop the
		// guarantee. Reject the combination at authoring time.
		if t.Export != "" {
			return fmt.Errorf("trigger.export: not allowed when type=webhook")
		}
		if t.RunInTx {
			return fmt.Errorf("trigger.run_in_tx: not allowed when type=webhook")
		}
		if err := validateWebhookTriggerConfig(t); err != nil {
			return err
		}
	case "set_fields":
		if t.Export != "" || t.Connector != "" || t.Operation != "" || t.RunInTx {
			return fmt.Errorf("trigger: set_fields cannot declare export, connector, operation or run_in_tx")
		}
		if len(t.Set) == 0 {
			return fmt.Errorf("trigger.set: required (at least one column) when type=set_fields")
		}
		if err := validateTriggerSet("trigger.set", t.Set); err != nil {
			return err
		}
	case "noop":
		// noop is a UI-only marker; addon code does not run, so neither
		// Export nor RunInTx make sense.
		if t.Export != "" {
			return fmt.Errorf("trigger.export: not allowed when type=noop")
		}
		if t.RunInTx {
			return fmt.Errorf("trigger.run_in_tx: not allowed when type=noop")
		}
	}
	return nil
}

// triggerHasWebhookConfig reports whether any webhook-only dispatch field is set.
func triggerHasWebhookConfig(t *ActionTrigger) bool {
	return t.URL != "" || t.URLRef != "" || t.URLSetting != "" || t.Path != "" || t.Method != "" ||
		t.Signing != nil || len(t.SendRecord) > 0 || t.TimeoutMS != 0 || t.Retries != nil || t.OnSuccess != nil
}

var triggerConnectorRefRe = regexp.MustCompile(`^[a-z][a-z0-9_]*\.[a-z][a-z0-9_]*$`)

// validateWebhookTriggerConfig is the legacy/install twin of the v3 webhook
// handler rules that can never have held for a manifest published before the
// fields existed: exclusive URL sources, a coherent signing block, method and
// budget ranges, a well-formed on_success.set. The rules that merely tighten
// (signing required, https only, a destination at all) are v3's tolerated
// rules and are NOT enforced here: a v3 manifest that passes v3.Validate must
// never fail this plane (the "double validation" contract).
func validateWebhookTriggerConfig(t *ActionTrigger) error {
	sources := 0
	for _, u := range []string{t.URL, t.URLRef, t.URLSetting} {
		if u != "" {
			sources++
		}
	}
	if sources > 1 {
		return fmt.Errorf("trigger: url, url_ref and url_setting are mutually exclusive")
	}
	if t.URLRef != "" && !triggerConnectorRefRe.MatchString(t.URLRef) {
		return fmt.Errorf("trigger.url_ref %q must be \"<connector>.<credential>\"", t.URLRef)
	}
	if t.Path != "" && (t.URL != "" || (t.URLRef == "" && t.URLSetting == "")) {
		return fmt.Errorf("trigger.path needs url_ref or url_setting as its base (a literal url is already complete)")
	}
	switch t.Method {
	case "", "POST", "PUT", "PATCH", "DELETE":
	default:
		return fmt.Errorf("trigger.method %q is not one of POST|PUT|PATCH|DELETE", t.Method)
	}
	if t.Signing != nil {
		switch t.Signing.Scheme {
		case "metacore-hmac-v1":
			if !triggerConnectorRefRe.MatchString(t.Signing.SecretRef) {
				return fmt.Errorf("trigger.signing.secret_ref is required with metacore-hmac-v1 and must be \"<connector>.<credential>\"")
			}
		case "instance-ed25519-v1":
			if t.Signing.SecretRef != "" {
				return fmt.Errorf("trigger.signing.secret_ref is not allowed with instance-ed25519-v1")
			}
		default:
			return fmt.Errorf("trigger.signing.scheme %q is not one of metacore-hmac-v1|instance-ed25519-v1", t.Signing.Scheme)
		}
	}
	if t.TimeoutMS != 0 && (t.TimeoutMS < 1000 || t.TimeoutMS > 30000) {
		return fmt.Errorf("trigger.timeout_ms %d must be between 1000 and 30000", t.TimeoutMS)
	}
	if t.Retries != nil && (*t.Retries < 0 || *t.Retries > 3) {
		return fmt.Errorf("trigger.retries %d must be between 0 and 3", *t.Retries)
	}
	if t.OnSuccess != nil {
		if len(t.OnSuccess.Set) == 0 {
			return fmt.Errorf("trigger.on_success.set: required (at least one column) when on_success is declared")
		}
		if err := validateTriggerSet("trigger.on_success.set", t.OnSuccess.Set); err != nil {
			return err
		}
	}
	return nil
}

// validateTriggerSet checks every value of a set map is a scalar, null or a
// well-formed token (v3.ParseSetValue) and that no key is a kernel-managed
// column. Column existence needs the model and is checked by the v3 plane.
func validateTriggerSet(where string, set map[string]any) error {
	keys := make([]string, 0, len(set))
	for k := range set {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if v3.ManagedColumn(k) {
			return fmt.Errorf("%s.%s: column is managed by the kernel", where, k)
		}
		if _, err := v3.ParseSetValue(set[k]); err != nil {
			return fmt.Errorf("%s.%s: %w", where, k, err)
		}
	}
	return nil
}

// addonWidgetNameRe is the local part of an addon field widget (`<addon>.<name>`).
var addonWidgetNameRe = regexp.MustCompile(`^[a-z][a-z0-9_]{0,63}$`)

// IsAddonFieldWidget reports whether widget names a FORM widget that the addon
// `addonKey` itself registers in the host (runtime-react registerFieldWidget):
// `<addonKey>.<name>`. The built-in set stays closed (a typo there still
// fails); an addon widget is namespaced by its own key, so it can neither
// shadow a built-in nor another addon's widget. A host without the widget
// registered falls back to the column's storage-type input
// (dynamic.DeriveFormFields keeps that type for addon widgets).
func IsAddonFieldWidget(widget, addonKey string) bool {
	if addonKey == "" || !strings.HasPrefix(widget, addonKey+".") {
		return false
	}
	return addonWidgetNameRe.MatchString(strings.TrimPrefix(widget, addonKey+"."))
}

// IsNamespacedWidget: an addon field widget (`<addon>.<name>`); the built-in
// widgets never carry a dot. Lets code without the addon key (form derivation)
// tell the two apart.
func IsNamespacedWidget(widget string) bool { return strings.Contains(widget, ".") }

// validateColumnExtensions enforces the optional metadata fields on
// ColumnDef (Visibility, Searchable, Validation, Widget). The function is a
// no-op for zero-valued columns so legacy manifests keep validating.
func validateColumnExtensions(col ColumnDef, addonKey string) error {
	if col.Visibility != "" {
		if _, ok := validVisibility[col.Visibility]; !ok {
			return fmt.Errorf("visibility %q not allowed (want table|modal|list|all)", col.Visibility)
		}
	}
	if col.CardRole != "" {
		if _, ok := v3.CardRoles[col.CardRole]; !ok {
			return fmt.Errorf("card_role %q not allowed (want title|subtitle|metric|status|hidden)", col.CardRole)
		}
	}
	if col.Widget != "" {
		if _, ok := validWidgets[col.Widget]; !ok && !IsAddonFieldWidget(col.Widget, addonKey) {
			return fmt.Errorf("widget %q not allowed (built-in, or %q for a widget this addon registers)", col.Widget, addonKey+".<name>")
		}
	}
	// OptionsSource is an OPEN enum (providers are host-registered, so the
	// kernel cannot whitelist them); only the key FORMAT is enforced, with the
	// same alphabet as the v3 schema pattern (^[a-z][a-z0-9_]*$) so a manifest
	// that passes v3.Validate never fails here — the "double validation"
	// planes stay in agreement.
	if col.OptionsSource != "" && !optionsSourceRe.MatchString(col.OptionsSource) {
		return fmt.Errorf("options_source %q must match %s", col.OptionsSource, optionsSourceRe)
	}
	// ReadPermission: the same dotted key shape the v3 schema enforces.
	if col.ReadPermission != "" && !v3.PermissionKeyRe.MatchString(col.ReadPermission) {
		return fmt.Errorf("read_permission %q must match %s", col.ReadPermission, v3.PermissionKeyRe)
	}
	if col.WritePermission != "" {
		if !v3.PermissionKeyRe.MatchString(col.WritePermission) {
			return fmt.Errorf("write_permission %q must match %s", col.WritePermission, v3.PermissionKeyRe)
		}
		if col.Protected {
			return fmt.Errorf("write_permission conflicts with protected")
		}
		if col.Generated != "" {
			return fmt.Errorf("write_permission is meaningless on a generated column")
		}
	}
	if col.Validation != nil {
		if err := col.Validation.validate(); err != nil {
			return fmt.Errorf("validation: %w", err)
		}
	}
	if err := validateOptionWhen(col.DependsOn, col.Options); err != nil {
		return err
	}
	return nil
}

// validateOptionWhen enforces the static-option cascade guard contract on the
// strict plane (mirrors manifest/v3.validateOptionWhen): an option's `when`
// must resolve a governing sibling field (its own `field` or the container's
// `depends_on`) and scope the value with a non-empty `in` or `not_in`. Options
// without a `when` block are unaffected (retro-compatible).
func validateOptionWhen(containerDependsOn string, opts []Option) error {
	for i := range opts {
		w := opts[i].When
		if w == nil {
			continue
		}
		if w.Field == "" && containerDependsOn == "" {
			return fmt.Errorf("options[%d].when requires `field`, or the container's `depends_on`, to name the governing sibling field", i)
		}
		if len(w.In) == 0 && len(w.NotIn) == 0 {
			return fmt.Errorf("options[%d].when requires a non-empty `in` or `not_in`", i)
		}
	}
	return nil
}

// validateRelations enforces the RelationDef contract on a model. The slice
// is optional — an empty / nil input is a no-op so manifests authored before
// the relation field landed keep validating. Errors are returned with a
// `relations[i]` prefix the caller stitches onto the model index for a
// fully-qualified path the operator can grep.
func validateRelations(rels []RelationDef) error {
	if len(rels) == 0 {
		return nil
	}
	seen := make(map[string]int, len(rels))
	for i, r := range rels {
		if !relationNameRe.MatchString(r.Name) {
			return fmt.Errorf("relations[%d]: invalid name %q", i, r.Name)
		}
		if prev, dup := seen[r.Name]; dup {
			return fmt.Errorf("relations[%d]: duplicate name %q (also at relations[%d])", i, r.Name, prev)
		}
		seen[r.Name] = i
		if _, ok := validRelationKinds[r.Kind]; !ok {
			return fmt.Errorf("relations[%d]: unknown kind %q (want one_to_many|many_to_many)", i, r.Kind)
		}
		if !modelKeyRe.MatchString(r.Through) {
			return fmt.Errorf("relations[%d]: invalid through %q", i, r.Through)
		}
		if !columnRe.MatchString(r.ForeignKey) {
			return fmt.Errorf("relations[%d]: invalid foreign_key %q", i, r.ForeignKey)
		}
		if r.References != "" && !columnRe.MatchString(r.References) {
			return fmt.Errorf("relations[%d]: invalid references %q", i, r.References)
		}
		switch r.Kind {
		case "one_to_many":
			if r.Pivot != "" {
				return fmt.Errorf("relations[%d]: pivot %q not allowed for one_to_many", i, r.Pivot)
			}
		case "belongs_to":
			if r.Pivot != "" {
				return fmt.Errorf("relations[%d]: pivot %q not allowed for belongs_to", i, r.Pivot)
			}
		case "many_to_many":
			if !pivotRe.MatchString(r.Pivot) {
				return fmt.Errorf("relations[%d]: many_to_many requires a valid pivot, got %q", i, r.Pivot)
			}
		}
	}
	return nil
}

// validateSeed checks a model's seed block: the natural key must be non-empty
// and name a declared column on the model, there must be at least one row, and
// every row must be a non-empty object. Mirrors the lenient v3 validator so a
// manifest with seeds passes both the v3 and the legacy/install paths. A nil
// seed (the common case) is accepted unconditionally.
func validateSeed(seed *SeedDef, cols []ColumnDef) error {
	if seed == nil {
		return nil
	}
	if seed.Key == "" {
		return fmt.Errorf("seed.key required")
	}
	known := false
	for _, c := range cols {
		if c.Name == seed.Key {
			known = true
			break
		}
	}
	if !known {
		return fmt.Errorf("seed.key %q is not a declared column on the model", seed.Key)
	}
	if len(seed.Rows) == 0 {
		return fmt.Errorf("seed.rows required")
	}
	for i, row := range seed.Rows {
		if len(row) == 0 {
			return fmt.Errorf("seed.rows[%d]: empty object", i)
		}
	}
	return nil
}

// validFns is the rollup aggregate-function allowlist (mirrors v3.validFns and
// the schema enum). count ignores from/expr.
var validFns = map[string]struct{}{
	"sum": {}, "count": {}, "avg": {}, "min": {}, "max": {},
}

// validHookPrefixes mirrors v3.validHookPrefixes: the TransitionHook.Do dispatch
// targets the dynamic engine knows how to route.
var validHookPrefixes = map[string]struct{}{
	"wasm": {}, "webhook": {}, "compiled": {},
}

// validateStageMachine is the legacy/install-surface twin of v3.validateStageMachine:
// stage_field must name a declared column, stage keys must be unique, transitions
// must reference declared stages, and each on_transition hook must match declared
// stages (or "*") with a wasm:/webhook:/compiled: `do`. An empty stage machine
// (no StageField/Stages/Transitions/OnTransition) is accepted unconditionally so
// flat models pass unchanged. Mirrors the v3 validator so a manifest fails
// identically on both the v3 and the legacy/install surfaces ("dual validation").
func validateStageMachine(md ModelDefinition) error {
	if len(md.Stages) == 0 && md.StageField == "" && len(md.Transitions) == 0 && len(md.OnTransition) == 0 {
		return nil
	}
	if md.StageField == "" {
		return fmt.Errorf("stage machine declared without stage_field")
	}
	known := false
	for _, c := range md.Columns {
		if c.Name == md.StageField {
			known = true
			break
		}
	}
	if !known {
		return fmt.Errorf("stage_field %q is not a declared column on the model", md.StageField)
	}
	if len(md.Stages) == 0 {
		return fmt.Errorf("stage_field %q declared but no stages", md.StageField)
	}
	stageKeys := make(map[string]struct{}, len(md.Stages))
	for i, st := range md.Stages {
		if st.Key == "" {
			return fmt.Errorf("stages[%d].key required", i)
		}
		if _, dup := stageKeys[st.Key]; dup {
			return fmt.Errorf("stages[%d].key %q duplicated", i, st.Key)
		}
		stageKeys[st.Key] = struct{}{}
	}
	for i, t := range md.Transitions {
		if _, ok := stageKeys[t.From]; !ok {
			return fmt.Errorf("transitions[%d].from %q is not a declared stage key", i, t.From)
		}
		if _, ok := stageKeys[t.To]; !ok {
			return fmt.Errorf("transitions[%d].to %q is not a declared stage key", i, t.To)
		}
	}
	ownCols := make(map[string]struct{}, len(md.Columns))
	for _, c := range md.Columns {
		ownCols[c.Name] = struct{}{}
	}
	for i, t := range md.Transitions {
		if g := strings.TrimSpace(t.Guard); g != "" {
			if err := validateConstraintExprStrict(g, ownCols); err != nil {
				return fmt.Errorf("transitions[%d].guard %q: %v", i, t.Guard, err)
			}
		}
		for _, f := range t.RequiresFields {
			if _, ok := ownCols[f]; !ok {
				return fmt.Errorf("transitions[%d].requiresFields %q is not a declared column on the model", i, f)
			}
		}
		if t.Approval != nil && len(t.Approval.Roles) == 0 {
			return fmt.Errorf("transitions[%d].approval.roles is empty (declare at least one approver role)", i)
		}
	}
	for i, st := range md.Stages {
		if len(st.EditableWhenLocked) > 0 && !st.Locked {
			return fmt.Errorf("stages[%d].editableWhenLocked requires locked", i)
		}
		for _, c := range st.EditableWhenLocked {
			if _, ok := ownCols[c]; !ok {
				return fmt.Errorf("stages[%d].editableWhenLocked %q is not a declared column on the model", i, c)
			}
		}
	}
	colNames := make(map[string]struct{}, len(md.Columns))
	for _, c := range md.Columns {
		colNames[c.Name] = struct{}{}
	}
	for i, h := range md.OnTransition {
		if h.From != "*" && h.From != "" {
			if _, ok := stageKeys[h.From]; !ok {
				return fmt.Errorf("onTransition[%d].from %q is not a declared stage key (or \"*\")", i, h.From)
			}
		}
		if h.To != "*" {
			if _, ok := stageKeys[h.To]; !ok {
				return fmt.Errorf("onTransition[%d].to %q is not a declared stage key (or \"*\")", i, h.To)
			}
		}
		if h.Do == "" && len(h.Set) == 0 {
			return fmt.Errorf("onTransition[%d] must declare `set`, `do`, or both", i)
		}
		for col := range h.Set {
			if _, ok := colNames[col]; !ok {
				return fmt.Errorf("onTransition[%d].set key %q is not a declared column on the model", i, col)
			}
		}
		if h.Do != "" {
			prefix, _, found := strings.Cut(h.Do, ":")
			if !found {
				return fmt.Errorf("onTransition[%d].do %q must be wasm:<export> | webhook:<key> | compiled:<fn>", i, h.Do)
			}
			if _, ok := validHookPrefixes[prefix]; !ok {
				return fmt.Errorf("onTransition[%d].do %q has an unknown prefix (want wasm|webhook|compiled)", i, prefix)
			}
		}
	}
	return nil
}

// validateWebhookDoRef validates an inbound webhook's `do`: the shared prefixes
// plus "upsert:<Model>" (RFC-04), which must name a model of this manifest with
// an ingest block and needs a kernel-side verify (not "addon").
func validateWebhookDoRef(w InboundWebhookDef, defs []ModelDefinition) error {
	prefix, rest, found := strings.Cut(w.Do, ":")
	if !found || prefix != "upsert" {
		return validateDoRef(w.Do)
	}
	if rest == "" {
		return fmt.Errorf("%q must be upsert:<Model>", w.Do)
	}
	var target *ModelDefinition
	for i := range defs {
		if defs[i].ModelKey == rest {
			target = &defs[i]
			break
		}
	}
	switch {
	case target == nil:
		return fmt.Errorf("%q targets %q, which is not a model of this manifest", w.Do, rest)
	case target.Ingest == nil:
		return fmt.Errorf("%q targets model %q, which has no ingest block", w.Do, rest)
	case w.Verify == "" || w.Verify == "addon":
		return fmt.Errorf("%q needs verify (hmac-sha256, bearer or metacore-hmac-v1): the kernel verifies the request", w.Do)
	}
	return nil
}

// validateDoRef is the legacy/install twin of v3.validateDoRef: a Schedule /
// InboundWebhook `do` must carry a known wasm:/webhook:/compiled: prefix.
func validateDoRef(do string) error {
	prefix, _, found := strings.Cut(do, ":")
	if !found {
		return fmt.Errorf("%q must be wasm:<export> | webhook:<key> | compiled:<fn>", do)
	}
	if _, ok := validHookPrefixes[prefix]; !ok {
		return fmt.Errorf("%q has an unknown prefix (want wasm|webhook|compiled)", do)
	}
	return nil
}

// validateDocuments is the legacy/install-surface twin of
// v3.validateDocuments: printable-document keys are unique, each binds to a
// model the addon owns (ModelDefinitions) or extends (Extensions.TargetModel),
// the paper size is in the enum and the template is a non-empty .html path.
// Empty Documents passes unchanged. Mirrors the v3 validator so a manifest
// fails identically on both surfaces ("dual validation").
func (m *Manifest) validateDocuments() error {
	if len(m.Documents) == 0 {
		return nil
	}
	known := make(map[string]struct{}, len(m.ModelDefinitions)+len(m.Extensions))
	for _, md := range m.ModelDefinitions {
		known[md.ModelKey] = struct{}{}
	}
	for _, ext := range m.Extensions {
		if ext.Model != "" {
			known[ext.Model] = struct{}{}
		}
	}
	seen := make(map[string]struct{}, len(m.Documents))
	for i, d := range m.Documents {
		if d.Key == "" {
			return fmt.Errorf("documents[%d].key required", i)
		}
		if _, dup := seen[d.Key]; dup {
			return fmt.Errorf("documents[%d].key %q duplicated", i, d.Key)
		}
		seen[d.Key] = struct{}{}
		if d.Model == "" {
			return fmt.Errorf("documents[%d].model required", i)
		}
		if _, ok := known[d.Model]; !ok {
			return fmt.Errorf("documents[%d].model %q is not a model of this addon (nor a model it extends)", i, d.Model)
		}
		// template/blocks exclusivity, paths and the additive fields: the same
		// rules as the v3 validator, shared instead of copied.
		if problems := (v3.DocumentDef{
			Template: d.Template, Blocks: d.Blocks, Context: d.Context, Channel: d.Channel,
			Variables: d.Variables, Locales: d.Locales, Storefront: d.Storefront,
		}).FileProblems(fmt.Sprintf("documents[%d]", i)); len(problems) > 0 {
			return errors.New(problems[0])
		}
		switch d.Paper {
		case "A4", "letter", "ticket80":
		case "":
			return fmt.Errorf("documents[%d].paper required", i)
		default:
			return fmt.Errorf("documents[%d].paper %q is not one of A4|letter|ticket80", i, d.Paper)
		}
	}
	return nil
}

// validatePublicRoutes is the legacy/install-surface twin of
// v3.validatePublicRoutes: route keys unique, each binds a model the addon
// owns (ModelDefinitions) or extends (Extensions), token_column present and
// text-typed on an own model, kind in the enum, document (required for kind
// document) resolves to a Documents[] entry bound to the same model, columns
// never include the token, enabled_when parses. Empty PublicRoutes passes
// unchanged. Mirrors the v3 validator so a manifest fails identically on both
// surfaces ("dual validation").
func (m *Manifest) validatePublicRoutes() error {
	if len(m.PublicRoutes) == 0 {
		return nil
	}
	own := make(map[string]map[string]string, len(m.ModelDefinitions))
	for _, md := range m.ModelDefinitions {
		cols := make(map[string]string, len(md.Columns))
		for _, c := range md.Columns {
			cols[c.Name] = c.Type
		}
		own[md.ModelKey] = cols
	}
	extended := make(map[string]struct{}, len(m.Extensions))
	for _, ext := range m.Extensions {
		if ext.Model != "" {
			extended[ext.Model] = struct{}{}
		}
	}
	docs := make(map[string]string, len(m.Documents))
	for _, d := range m.Documents {
		docs[d.Key] = d.Model
	}
	seen := make(map[string]struct{}, len(m.PublicRoutes))
	for i, r := range m.PublicRoutes {
		if r.Key == "" {
			return fmt.Errorf("public_routes[%d].key required", i)
		}
		if _, dup := seen[r.Key]; dup {
			return fmt.Errorf("public_routes[%d].key %q duplicated", i, r.Key)
		}
		seen[r.Key] = struct{}{}
		if r.Model == "" {
			return fmt.Errorf("public_routes[%d].model required", i)
		}
		cols, isOwn := own[r.Model]
		if _, isExt := extended[r.Model]; !isOwn && !isExt {
			return fmt.Errorf("public_routes[%d].model %q is not a model of this addon (nor a model it extends)", i, r.Model)
		}
		if r.TokenColumn == "" {
			return fmt.Errorf("public_routes[%d].token_column required", i)
		}
		if isOwn {
			typ, ok := cols[r.TokenColumn]
			if !ok {
				return fmt.Errorf("public_routes[%d].token_column %q is not a column of model %q", i, r.TokenColumn, r.Model)
			}
			switch strings.ToLower(typ) {
			case "text", "string":
			default:
				if !strings.HasPrefix(strings.ToLower(typ), "varchar(") {
					return fmt.Errorf("public_routes[%d].token_column %q must be a text column (got %q)", i, r.TokenColumn, typ)
				}
			}
		}
		switch r.Kind {
		case "document", "json", "html":
		case "":
			return fmt.Errorf("public_routes[%d].kind required", i)
		default:
			return fmt.Errorf("public_routes[%d].kind %q is not one of document|json|html", i, r.Kind)
		}
		if r.Document == "" {
			if r.Kind == "document" {
				return fmt.Errorf("public_routes[%d].document required when kind is document", i)
			}
		} else if docModel, ok := docs[r.Document]; !ok {
			return fmt.Errorf("public_routes[%d].document %q is not a documents[] key of this addon", i, r.Document)
		} else if docModel != r.Model {
			return fmt.Errorf("public_routes[%d].document %q binds model %q, not %q", i, r.Document, docModel, r.Model)
		}
		if r.Kind == "json" && len(r.Columns) == 0 {
			return fmt.Errorf("public_routes[%d].columns must list at least one column for kind json", i)
		}
		if r.Kind == "html" && len(r.Columns) == 0 && r.Document == "" {
			return fmt.Errorf("public_routes[%d].columns must list at least one column for kind html (or set document)", i)
		}
		for _, c := range r.Columns {
			if c == r.TokenColumn {
				return fmt.Errorf("public_routes[%d].columns must not expose the token column %q", i, c)
			}
			if isOwn {
				if _, ok := cols[c]; !ok {
					return fmt.Errorf("public_routes[%d].columns[%s] is not a column of model %q", i, c, r.Model)
				}
			}
		}
		if strings.TrimSpace(r.EnabledWhen) != "" {
			if _, err := v3.ParseRecordExpr(r.EnabledWhen); err != nil {
				return fmt.Errorf("public_routes[%d].enabled_when: %w", i, err)
			}
		}
	}
	return nil
}

// validatePipelineRuntime is the legacy/install-surface twin of
// v3.validatePipelineRuntime: connector keys unique; a schedule's `every` parses
// as a positive Go duration and its `do` carries a known prefix; a webhook's
// `do` carries a known prefix and, when it declares a `verify`, its `secret_ref`
// resolves to a declared connector credential; an edge device declares a
// non-empty, deduped `capabilities` list and a `transport` from the closed v1
// set, and its events/commands carry non-empty, unique types (an event's
// `do` is validated like a webhook's). `kind` is optional legacy/UI metadata
// and is not validated against a closed set.
// Empty blocks pass unchanged so addons without runtime primitives are
// unaffected. Mirrors the v3 validator so a manifest fails identically on both
// surfaces ("dual validation").
func (m *Manifest) validatePipelineRuntime() error {
	if len(m.Connectors) == 0 && len(m.Schedules) == 0 && len(m.Webhooks) == 0 && len(m.EdgeDevices) == 0 {
		return nil
	}
	connectorCreds := make(map[string]map[string]struct{}, len(m.Connectors))
	seenConn := make(map[string]struct{}, len(m.Connectors))
	for ci, c := range m.Connectors {
		if c.Key == "" {
			return fmt.Errorf("connectors[%d].key required", ci)
		}
		if _, dup := seenConn[c.Key]; dup {
			return fmt.Errorf("connectors[%d].key %q duplicated", ci, c.Key)
		}
		seenConn[c.Key] = struct{}{}
		creds := make(map[string]struct{}, len(c.Credentials))
		for _, cr := range c.Credentials {
			creds[cr.Key] = struct{}{}
		}
		connectorCreds[c.Key] = creds
	}
	seenSched := make(map[string]struct{}, len(m.Schedules))
	for si, s := range m.Schedules {
		if s.Key == "" {
			return fmt.Errorf("schedules[%d].key required", si)
		}
		if _, dup := seenSched[s.Key]; dup {
			return fmt.Errorf("schedules[%d].key %q duplicated", si, s.Key)
		}
		seenSched[s.Key] = struct{}{}
		if d, err := time.ParseDuration(s.Every); err != nil || d <= 0 {
			return fmt.Errorf("schedules[%d].every %q is not a positive Go duration", si, s.Every)
		}
		if err := validateDoRef(s.Do); err != nil {
			return fmt.Errorf("schedules[%d].do %w", si, err)
		}
	}
	seenHook := make(map[string]struct{}, len(m.Webhooks))
	seenPath := make(map[string]struct{}, len(m.Webhooks))
	for wi, w := range m.Webhooks {
		if w.Key == "" {
			return fmt.Errorf("webhooks[%d].key required", wi)
		}
		if _, dup := seenHook[w.Key]; dup {
			return fmt.Errorf("webhooks[%d].key %q duplicated", wi, w.Key)
		}
		seenHook[w.Key] = struct{}{}
		if w.Path == "" {
			return fmt.Errorf("webhooks[%d].path required", wi)
		}
		if _, dup := seenPath[w.Path]; dup {
			return fmt.Errorf("webhooks[%d].path %q duplicated", wi, w.Path)
		}
		seenPath[w.Path] = struct{}{}
		if err := validateWebhookDoRef(w, m.ModelDefinitions); err != nil {
			return fmt.Errorf("webhooks[%d].do %w", wi, err)
		}
		for hi, h := range w.Headers {
			if msg := v3.WebhookHeaderProblem(h); msg != "" {
				return fmt.Errorf("webhooks[%d].headers[%d] %q %s", wi, hi, h, msg)
			}
		}
		if w.Verify != "" && !(w.Verify == "addon" && w.SecretRef == "") {
			if w.SecretRef == "" {
				return fmt.Errorf("webhooks[%d] declares verify=%q but no secret_ref", wi, w.Verify)
			}
			conn, cred, ok := strings.Cut(w.SecretRef, ".")
			if !ok {
				return fmt.Errorf("webhooks[%d].secret_ref %q must be \"<connector>.<credential>\"", wi, w.SecretRef)
			}
			creds, ok := connectorCreds[conn]
			if !ok {
				return fmt.Errorf("webhooks[%d].secret_ref %q references undeclared connector %q", wi, w.SecretRef, conn)
			}
			if _, ok := creds[cred]; !ok {
				return fmt.Errorf("webhooks[%d].secret_ref %q references undeclared credential %q on connector %q", wi, w.SecretRef, cred, conn)
			}
		}
	}
	// Connector setup blocks: same rules as the v3 validator (shared function).
	for ci, c := range m.Connectors {
		if errs := v3.ValidateConnectorBlocks(fmt.Sprintf("connectors[%d]", ci), c.FormLayout, seenHook); len(errs) > 0 {
			return fmt.Errorf("%s", errs[0])
		}
	}
	seenDevice := make(map[string]struct{}, len(m.EdgeDevices))
	for di, d := range m.EdgeDevices {
		if d.Key == "" {
			return fmt.Errorf("edge_devices[%d].key required", di)
		}
		if v3.FormLayoutHasBlocks(d.FormLayout) {
			return fmt.Errorf("edge_devices[%d].form_layout: blocks are only supported in connectors[].form_layout", di)
		}
		if _, dup := seenDevice[d.Key]; dup {
			return fmt.Errorf("edge_devices[%d].key %q duplicated", di, d.Key)
		}
		seenDevice[d.Key] = struct{}{}
		if len(d.Capabilities) == 0 {
			return fmt.Errorf("edge_devices[%d].capabilities is empty: at least one capability is required", di)
		}
		seenCap := make(map[string]struct{}, len(d.Capabilities))
		for ci, cap := range d.Capabilities {
			if cap == "" {
				return fmt.Errorf("edge_devices[%d].capabilities[%d] is empty", di, ci)
			}
			if _, dup := seenCap[cap]; dup {
				return fmt.Errorf("edge_devices[%d].capabilities[%d] %q duplicated", di, ci, cap)
			}
			seenCap[cap] = struct{}{}
		}
		if _, ok := edgeDeviceTransports[d.Transport]; !ok {
			return fmt.Errorf("edge_devices[%d].transport %q is not one of: ws", di, d.Transport)
		}
		seenEvent := make(map[string]struct{}, len(d.Events))
		for ei, ev := range d.Events {
			if ev.Type == "" {
				return fmt.Errorf("edge_devices[%d].events[%d].type required", di, ei)
			}
			if _, dup := seenEvent[ev.Type]; dup {
				return fmt.Errorf("edge_devices[%d].events[%d].type %q duplicated", di, ei, ev.Type)
			}
			seenEvent[ev.Type] = struct{}{}
			if err := validateDoRef(ev.Do); err != nil {
				return fmt.Errorf("edge_devices[%d].events[%d].do %w", di, ei, err)
			}
		}
		seenCommand := make(map[string]struct{}, len(d.Commands))
		for ci, cmd := range d.Commands {
			if cmd.Type == "" {
				return fmt.Errorf("edge_devices[%d].commands[%d].type required", di, ci)
			}
			if _, dup := seenCommand[cmd.Type]; dup {
				return fmt.Errorf("edge_devices[%d].commands[%d].type %q duplicated", di, ci, cmd.Type)
			}
			seenCommand[cmd.Type] = struct{}{}
		}
	}
	return nil
}

// edgeDeviceKinds / edgeDeviceTransports mirror the v3 closed sets
// (manifest/v3.edgeDeviceKinds / edgeDeviceTransports) on the legacy/
// install surface so a manifest fails identically on both (the "dual
// validation" invariant this file's other checks already follow).
var edgeDeviceKinds = map[string]struct{}{
	"cash_recycler":   {},
	"card_terminal":   {},
	"scale":           {},
	"fiscal_printer":  {},
	"receipt_printer": {},
}

var edgeDeviceTransports = map[string]struct{}{
	"ws": {},
}

// validateComputeFormulas mirrors the v3 Tier-2 check on the legacy/install
// surface: every formula's target + expr identifiers must be columns on the
// owning model, and expr must pass the strict arithmetic allowlist. A nil/empty
// slice is accepted (the common case). ownCols is the owning model's column set.
func validateComputeFormulas(formulas []Formula, ownCols map[string]struct{}) error {
	for i, f := range formulas {
		if f.Target == "" {
			return fmt.Errorf("formulas[%d]: target required", i)
		}
		if _, ok := ownCols[f.Target]; !ok {
			return fmt.Errorf("formulas[%d]: target %q is not a declared column on the model", i, f.Target)
		}
		switch f.Tier {
		case 0, 2: // arithmetic Tier-2 (the default)
			if f.Handler != "" {
				return fmt.Errorf("formulas[%d]: handler is only allowed when tier is 3", i)
			}
			if strings.TrimSpace(f.Expr) == "" {
				return fmt.Errorf("formulas[%d]: expr required", i)
			}
			if err := computeexpr.Validate(f.Expr, ownCols); err != nil {
				return fmt.Errorf("formulas[%d]: expr %q: %w", i, f.Expr, err)
			}
		case 3: // wasm-backed Tier-3
			if strings.TrimSpace(f.Expr) != "" {
				return fmt.Errorf("formulas[%d]: expr must be empty when tier is 3", i)
			}
			if !v3.ValidFormulaHandler(f.Handler) {
				return fmt.Errorf("formulas[%d]: handler %q must be \"wasm:<export>\" or \"compiled:<fn>\" when tier is 3", i, f.Handler)
			}
		default:
			return fmt.Errorf("formulas[%d]: tier %d is not one of 2|3", i, f.Tier)
		}
	}
	return nil
}

// validateGeneratedColumns checks every column carrying a Generated expression:
// the expression must pass the strict arithmetic allowlist over the model's own
// columns, must NOT reference itself (a STORED generated column cannot depend on
// its own value), and cannot be combined with a Default or NotNull/Required — a
// Postgres generated column rejects both DEFAULT and NOT NULL in its DDL. A
// column with an empty Generated is an ordinary column and is skipped. ownCols
// is the owning model's column set.
func validateGeneratedColumns(cols []ColumnDef, ownCols map[string]struct{}) error {
	for i, c := range cols {
		if strings.TrimSpace(c.Generated) == "" {
			continue
		}
		if _, ok := DefaultLiteral(c.Default); ok && c.Default != nil {
			return fmt.Errorf("columns[%d]: generated column %q cannot also declare a default (a STORED generated column rejects DEFAULT)", i, c.Name)
		}
		if c.Required {
			return fmt.Errorf("columns[%d]: generated column %q cannot be required/not-null (a STORED generated column is never declared NOT NULL)", i, c.Name)
		}
		if err := computeexpr.Validate(c.Generated, ownCols); err != nil {
			return fmt.Errorf("columns[%d]: generated expr %q: %w", i, c.Generated, err)
		}
		// A generated STORED column may not reference its own value.
		if referencesIdent(c.Generated, c.Name) {
			return fmt.Errorf("columns[%d]: generated column %q may not reference itself", i, c.Name)
		}
	}
	return nil
}

// referencesIdent reports whether the arithmetic expression src mentions the
// bare identifier name (whole-token match, so "reserved" does not match
// "reserved_at"). Used to reject a self-referencing generated column.
func referencesIdent(src, name string) bool {
	for _, tok := range identTokenRe.FindAllString(src, -1) {
		if tok == name {
			return true
		}
	}
	return false
}

// identTokenRe extracts bare identifiers from an arithmetic expression (the same
// identifier shape computeexpr accepts).
var identTokenRe = regexp.MustCompile(`[A-Za-z_][A-Za-z0-9_]*`)

// constraintComparisonOps mirrors dynamic.constraintOps + the v3 validator so
// all three planes agree on the guard grammar (longest-match first).
var constraintComparisonOps = []string{">=", "<=", "!=", "==", ">", "<", "="}

// seqPlaceholderRe mirrors dynamic.seqPlaceholderRe + the v3 validator so all
// three planes agree on the folio placeholder grammar.
var seqPlaceholderRe = regexp.MustCompile(`\{seq(?::0(\d+))?\}`)

// validateSequences mirrors the v3 folio check on the legacy/install surface:
// unique keys, scope enum, a format with exactly one {seq}/{seq:0N} placeholder,
// and every Column.Sequence binding referencing a declared key.
func validateSequences(md ModelDefinition) error {
	keys := make(map[string]struct{}, len(md.Sequences))
	for i, sq := range md.Sequences {
		where := fmt.Sprintf("sequences[%d]", i)
		if strings.TrimSpace(sq.Key) == "" {
			return fmt.Errorf("%s: key required", where)
		}
		if _, dup := keys[sq.Key]; dup {
			return fmt.Errorf("%s: key %q duplicated on the model", where, sq.Key)
		}
		keys[sq.Key] = struct{}{}
		if sq.Scope != "" && sq.Scope != "org" && sq.Scope != "branch" && sq.Scope != "column" {
			return fmt.Errorf(`%s: scope %q is not one of ""|"org"|"branch"|"column"`, where, sq.Scope)
		}
		{
			cols := make(map[string]struct{}, len(md.Columns))
			for _, c := range md.Columns {
				cols[c.Name] = struct{}{}
			}
			stages := make(map[string]struct{}, len(md.Stages))
			for _, st := range md.Stages {
				stages[st.Key] = struct{}{}
			}
			if msgs := v3.ValidateSequenceShape(sq.Scope, sq.ScopeColumn, sq.Period, sq.AssignOn, sq.Format, cols, stages); len(msgs) > 0 {
				return fmt.Errorf("%s.%s", where, msgs[0])
			}
		}
		if strings.TrimSpace(sq.Format) == "" {
			return fmt.Errorf("%s: format required", where)
		}
		if n := len(seqPlaceholderRe.FindAllString(sq.Format, -1)); n != 1 {
			return fmt.Errorf("%s: format %q must contain exactly one {seq}/{seq:0N} placeholder (found %d)", where, sq.Format, n)
		}
	}
	for j, col := range md.Columns {
		if col.Sequence == "" {
			continue
		}
		if _, ok := keys[col.Sequence]; !ok {
			return fmt.Errorf("columns[%d]: sequence %q is not a declared sequence key on the model", j, col.Sequence)
		}
	}
	return nil
}

// validateConstraints mirrors the v3 guard check on the legacy/install surface:
// the model's Locking must be ""|"row", and every column Constraint must carry a
// non-empty error_key and an expr of the shape `<arith> <op> <arith>` whose both
// sides pass the strict arithmetic allowlist against the model's columns.
func validateConstraints(md ModelDefinition, ownCols map[string]struct{}) error {
	if md.Locking != "" && md.Locking != "row" {
		return fmt.Errorf(`locking %q is not one of ""|"row"`, md.Locking)
	}
	if rr := md.ReasonRequired; rr != nil {
		if !rr.Delete && len(rr.Actions) == 0 {
			return fmt.Errorf("reason_required requires delete=true and/or a non-empty actions list")
		}
		if rr.MinLength < 0 {
			return fmt.Errorf("reason_required.min_length must be >= 1")
		}
	}
	if md.AppendOnly && (md.StageField != "" || len(md.Stages) > 0 || len(md.Transitions) > 0 || len(md.OnTransition) > 0) {
		return fmt.Errorf("append_only cannot be combined with a stage machine (stage_field/stages/transitions/on_transition)")
	}
	for gi, g := range md.RuleGuards {
		if g.EnabledSetting != "" && g.AddonKey == "" {
			return fmt.Errorf("ruleGuards[%d]: enabledSetting %q requires addonKey (the addon that owns the setting)", gi, g.EnabledSetting)
		}
	}
	for j, col := range md.Columns {
		for k, con := range col.Constraints {
			where := fmt.Sprintf("columns[%d].constraints[%d]", j, k)
			if strings.TrimSpace(con.ErrorKey) == "" {
				return fmt.Errorf("%s: error_key required", where)
			}
			if strings.TrimSpace(con.Expr) == "" {
				return fmt.Errorf("%s: expr required", where)
			}
			if err := validateConstraintExprStrict(con.Expr, ownCols); err != nil {
				return fmt.Errorf("%s: expr %q: %w", where, con.Expr, err)
			}
			// Approval contract (mirrors v3 validateConstraintApproval).
			switch con.OnViolation {
			case "", "reject":
				if con.Approval != nil {
					return fmt.Errorf("%s: approval is set but onViolation is not \"request_approval\"", where)
				}
			case "request_approval":
				if con.Approval == nil || len(con.Approval.Roles) == 0 {
					return fmt.Errorf("%s: onViolation=request_approval requires approval.roles", where)
				}
			default:
				return fmt.Errorf(`%s: onViolation %q is not one of "reject"|"request_approval"`, where, con.OnViolation)
			}
			if con.Approval != nil && strings.TrimSpace(con.Approval.When) != "" {
				return fmt.Errorf("%s: approval.when is only valid on actions", where)
			}
		}
	}
	return nil
}

// validateConstraintExprStrict checks a guard predicate splits into two
// arithmetic operands around a single comparison operator, each passing the
// allowlist. Mirrors v3.validateConstraintExpr.
func validateConstraintExprStrict(expr string, cols map[string]struct{}) error {
	op, idx := "", -1
	for i := 0; i < len(expr) && op == ""; i++ {
		c := expr[i]
		if c != '>' && c != '<' && c != '=' && c != '!' {
			continue
		}
		for _, o := range constraintComparisonOps {
			if strings.HasPrefix(expr[i:], o) {
				op, idx = o, i
				break
			}
		}
	}
	if op == "" {
		return fmt.Errorf("must contain a comparison operator (>= <= > < == !=)")
	}
	lhs := strings.TrimSpace(expr[:idx])
	rhs := strings.TrimSpace(expr[idx+len(op):])
	if lhs == "" || rhs == "" {
		return fmt.Errorf("comparison is missing an operand")
	}
	if err := computeexpr.Validate(lhs, cols); err != nil {
		return fmt.Errorf("left side %q: %w", lhs, err)
	}
	if err := computeexpr.Validate(rhs, cols); err != nil {
		return fmt.Errorf("right side %q: %w", rhs, err)
	}
	return nil
}

// validateComputeRollups mirrors the v3 Tier-1 check on the legacy/install
// surface: for each relation's rollups, target must be a column on the PARENT
// (ownCols), from (if present) must be a column on the CHILD (relation.Through,
// resolved via colsByModel), fn must be in the enum, exactly one of from/expr
// (count may omit both), and expr must pass the strict arithmetic allowlist
// against the child's columns. Nil/empty rollups are accepted.
func validateComputeRollups(rels []RelationDef, ownCols map[string]struct{}, colsByModel map[string]map[string]struct{}) error {
	for ri, rel := range rels {
		if len(rel.Rollups) == 0 {
			continue
		}
		childCols := colsByModel[rel.Through]
		for ki, r := range rel.Rollups {
			where := fmt.Sprintf("relations[%d].rollups[%d]", ri, ki)
			if r.Target == "" {
				return fmt.Errorf("%s: target required", where)
			}
			if _, ok := ownCols[r.Target]; !ok {
				return fmt.Errorf("%s: target %q is not a declared column on the parent model", where, r.Target)
			}
			fn := strings.ToLower(strings.TrimSpace(r.Fn))
			if fn == "" {
				fn = "sum"
			}
			if _, ok := validFns[fn]; !ok {
				return fmt.Errorf("%s: fn %q is not one of sum|count|avg|min|max", where, r.Fn)
			}
			hasFrom := strings.TrimSpace(r.From) != ""
			hasExpr := strings.TrimSpace(r.Expr) != ""
			if hasFrom && hasExpr {
				return fmt.Errorf("%s: declares both from and expr (use exactly one)", where)
			}
			if fn != "count" && !hasFrom && !hasExpr {
				return fmt.Errorf("%s: fn=%s requires either from or expr", where, fn)
			}
			if hasFrom {
				if !computeexpr.IdentRe.MatchString(r.From) {
					return fmt.Errorf("%s: from %q is not a valid column identifier", where, r.From)
				}
				if _, ok := childCols[r.From]; !ok {
					return fmt.Errorf("%s: from %q is not a declared column on the child model", where, r.From)
				}
			}
			if hasExpr {
				if err := computeexpr.Validate(r.Expr, childCols); err != nil {
					return fmt.Errorf("%s: expr %q: %w", where, r.Expr, err)
				}
			}
		}
	}
	return nil
}

// validate checks a ValidationRule's internal consistency. The kernel does
// NOT execute the rule here — that happens at write time — it only catches
// authoring mistakes (bad regex, swapped bounds, malformed custom symbol).
func (v *ValidationRule) validate() error {
	if v == nil {
		return nil
	}
	if v.Regex != "" {
		if _, err := regexp.Compile(v.Regex); err != nil {
			return fmt.Errorf("regex %q does not compile: %w", v.Regex, err)
		}
	}
	if v.Min != nil && v.Max != nil && *v.Min > *v.Max {
		return fmt.Errorf("min %g greater than max %g", *v.Min, *v.Max)
	}
	if v.Custom != "" && !customValidatorRe.MatchString(v.Custom) && !orgRefRe.MatchString(v.Custom) {
		return fmt.Errorf("custom %q must be a dotted identifier (e.g. \"email.basic\") or an org reference (e.g. \"$org.tax_id_validator\")", v.Custom)
	}
	return nil
}

// validateLifecycleHooks walks `m.LifecycleHooks` and enforces the closed
// event/target sets plus the per-shape contract (wasm exports listed,
// webhook URL present, async forbidden on before-events). A nil map is a
// no-op so manifests that don't declare hooks validate exactly as before.
func (m *Manifest) validateLifecycleHooks() error {
	if len(m.LifecycleHooks) == 0 {
		return nil
	}
	exports := m.backendExportSet()
	for event, defs := range m.LifecycleHooks {
		if _, ok := validLifecycleHookEvents[event]; !ok {
			return fmt.Errorf("manifest.lifecycle_hooks[%q]: unknown event (want install|uninstall|enable|disable|upgrade|before_create|after_create|before_update|after_update|before_delete|after_delete)", event)
		}
		_, isBefore := lifecycleBeforeEvents[event]
		for i, h := range defs {
			if h.Event != "" && h.Event != event {
				// Event is keyed by the map already; the optional field
				// must match when set so the manifest stays self-consistent.
				return fmt.Errorf("manifest.lifecycle_hooks[%q][%d]: event %q does not match map key", event, i, h.Event)
			}
			if _, ok := validLifecycleHookTargets[h.Target.Type]; !ok {
				return fmt.Errorf("manifest.lifecycle_hooks[%q][%d].target.type: unknown %q (want wasm|compiled|webhook|prompt)", event, i, h.Target.Type)
			}
			switch h.Target.Type {
			case "wasm":
				if strings.TrimSpace(h.Target.Function) == "" {
					return fmt.Errorf("manifest.lifecycle_hooks[%q][%d].target.function: required when type=wasm", event, i)
				}
				if !triggerExportRe.MatchString(h.Target.Function) {
					return fmt.Errorf("manifest.lifecycle_hooks[%q][%d].target.function: invalid symbol %q", event, i, h.Target.Function)
				}
				// Cross-check against Backend.Exports so a typo is caught
				// at install time rather than at first dispatch.
				if len(exports) > 0 {
					if _, ok := exports[h.Target.Function]; !ok {
						return fmt.Errorf("manifest.lifecycle_hooks[%q][%d].target.function: %q not declared in backend.exports", event, i, h.Target.Function)
					}
				}
			case "compiled":
				// A Go export of a compiled-in module: dispatched through the same
				// seam as a wasm export, so it is NOT cross-checked against
				// Backend.Exports (a pure compiled module has no wasm backend).
				if strings.TrimSpace(h.Target.Function) == "" {
					return fmt.Errorf("manifest.lifecycle_hooks[%q][%d].target.function: required when type=compiled", event, i)
				}
				if !triggerExportRe.MatchString(h.Target.Function) {
					return fmt.Errorf("manifest.lifecycle_hooks[%q][%d].target.function: invalid symbol %q", event, i, h.Target.Function)
				}
			case "webhook":
				if strings.TrimSpace(h.Target.URL) == "" {
					return fmt.Errorf("manifest.lifecycle_hooks[%q][%d].target.url: required when type=webhook", event, i)
				}
			case "prompt":
				if strings.TrimSpace(h.Target.Prompt) == "" {
					return fmt.Errorf("manifest.lifecycle_hooks[%q][%d].target.prompt: required when type=prompt", event, i)
				}
			}
			if h.Async && isBefore {
				// Before-hooks veto the operation on error; async would
				// silently drop the veto. Forbid the combination at
				// authoring time rather than at dispatch.
				return fmt.Errorf("manifest.lifecycle_hooks[%q][%d].async: not allowed on before/lifecycle events (the runner must block on the result to honour a veto)", event, i)
			}
		}
	}
	return nil
}

func (m *Manifest) checkKernelRange(kernelVersion string) error {
	if m.Kernel == "" {
		return nil // legacy addon, no constraint
	}
	constraint, err := semver.NewConstraint(m.Kernel)
	if err != nil {
		return fmt.Errorf("manifest.kernel: invalid range %q: %w", m.Kernel, err)
	}
	kv, err := semver.NewVersion(kernelVersion)
	if err != nil {
		return fmt.Errorf("kernel version %q is not semver: %w", kernelVersion, err)
	}
	if !constraint.Check(kv) {
		return fmt.Errorf("manifest.kernel: host %s does not satisfy %s", kernelVersion, m.Kernel)
	}
	return nil
}

// validateDocumentForms enforces the structural contract of a model's guided
// document create flow on the legacy plane (the v3 validator is richer; this
// guards manifests that reach the host through v2): at least one type, unique
// snake_case keys, a label per type, unique header-field keys, and a type_field
// that names a column of the model. Nil is a no-op.
func validateDocumentForms(df *DocumentFormsDef, cols map[string]struct{}) error {
	if df == nil {
		return nil
	}
	if df.TypeField != "" {
		if _, ok := cols[df.TypeField]; !ok {
			return fmt.Errorf("document_forms.type_field %q is not a column of the model", df.TypeField)
		}
	}
	if len(df.Types) == 0 {
		return fmt.Errorf("document_forms.types is empty")
	}
	seen := map[string]struct{}{}
	for ti, t := range df.Types {
		if !columnRe.MatchString(t.Key) {
			return fmt.Errorf("document_forms.types[%d].key %q is invalid", ti, t.Key)
		}
		if _, dup := seen[t.Key]; dup {
			return fmt.Errorf("document_forms.types[%d].key %q is duplicated", ti, t.Key)
		}
		seen[t.Key] = struct{}{}
		if t.Label == "" {
			return fmt.Errorf("document_forms.types[%d].label is empty", ti)
		}
		fk := map[string]struct{}{}
		for fi, f := range t.Fields {
			key := f.Key
			if key == "" {
				key = f.Name
			}
			if key == "" {
				return fmt.Errorf("document_forms.types[%d].fields[%d].key is empty", ti, fi)
			}
			if _, dup := fk[key]; dup {
				return fmt.Errorf("document_forms.types[%d].fields[%d].key %q is duplicated", ti, fi, key)
			}
			fk[key] = struct{}{}
		}
		if t.Lines != nil && t.Lines.PriceSource != "" && t.Lines.PriceSource != "sale" && t.Lines.PriceSource != "cost" {
			return fmt.Errorf("document_forms.types[%d].lines.price_source %q is not one of sale|cost", ti, t.Lines.PriceSource)
		}
		if t.CreateModel != "" && (len(t.Fields) > 0 || t.Lines != nil || t.Endpoint != "" || t.SubmitAction != "") {
			return fmt.Errorf("document_forms.types[%d].create_model %q delegates the create: fields/lines/endpoint/submit_action are not allowed", ti, t.CreateModel)
		}
	}
	return nil
}

// validateDerivedReadPermissions is the legacy-plane twin of the v3 rule
// (v3.DerivedReadPermissionError): a formula/generated/rollup/snapshot target
// must declare the same read_permission as every gated column it reads.
func validateDerivedReadPermissions(md ModelDefinition, all []ModelDefinition) error {
	perms := func(d ModelDefinition) map[string]string {
		out := make(map[string]string, len(d.Columns))
		for _, c := range d.Columns {
			out[c.Name] = c.ReadPermission
		}
		return out
	}
	own := perms(md)
	byKey := map[string]map[string]string{}
	for _, d := range all {
		p := perms(d)
		byKey[d.ModelKey], byKey[d.TableName] = p, p
	}
	srcs := func(ids []string, p map[string]string) map[string]string {
		out := make(map[string]string, len(ids))
		for _, id := range ids {
			out[id] = p[id]
		}
		return out
	}
	for j, c := range md.Columns {
		if strings.TrimSpace(c.Generated) == "" {
			continue
		}
		if ids, err := computeexpr.Idents(c.Generated); err == nil {
			if msg := v3.DerivedReadPermissionError(c.Name, c.ReadPermission, srcs(ids, own)); msg != "" {
				return fmt.Errorf("columns[%d].generated: %s", j, msg)
			}
		}
	}
	for j, f := range md.Formulas {
		if f.Tier == 3 || strings.TrimSpace(f.Expr) == "" {
			continue
		}
		if ids, err := computeexpr.Idents(f.Expr); err == nil {
			if msg := v3.DerivedReadPermissionError(f.Target, own[f.Target], srcs(ids, own)); msg != "" {
				return fmt.Errorf("formulas[%d]: %s", j, msg)
			}
		}
	}
	for ri, r := range md.Relations {
		child := byKey[r.Through]
		for ki, rl := range r.Rollups {
			var ids []string
			if rl.From != "" {
				ids = []string{rl.From}
			} else if rl.Expr != "" {
				ids, _ = computeexpr.Idents(rl.Expr)
			}
			if msg := v3.DerivedReadPermissionError(rl.Target, own[rl.Target], srcs(ids, child)); msg != "" {
				return fmt.Errorf("relations[%d].rollups[%d]: %s", ri, ki, msg)
			}
		}
	}
	refOf := map[string]string{}
	for _, c := range md.Columns {
		refOf[c.Name] = c.Ref
	}
	for si, sn := range md.Snapshots {
		ref := refOf[sn.From]
		if i := strings.LastIndex(ref, "."); i >= 0 {
			ref = ref[i+1:]
		}
		src := byKey[ref]
		if src == nil {
			continue
		}
		for from, to := range sn.Fields {
			if msg := v3.DerivedReadPermissionError(to, own[to], map[string]string{from: src[from]}); msg != "" {
				return fmt.Errorf("snapshots[%d]: %s", si, msg)
			}
		}
	}
	return nil
}

// validateSetup applies the same cross-reference rules as the v3 plane to the
// projected contributions.setup / contributions.health and to the settings'
// visible_when / write_only, so a manifest the hub or ops receives converted
// fails exactly like it fails manifestcheck ("dual validation"). RBAC and slots
// are not projected onto the legacy carrier, so the own-permission declaration
// and custom.slot existence checks are v3-only.
func (m *Manifest) validateSetup() error {
	var errs []string
	if len(m.Setup) > 0 || m.Health != nil {
		refs := v3.SetupRefs{
			AddonKey:         m.Key,
			Settings:         map[string]struct{}{},
			Connectors:       map[string]struct{}{},
			Actions:          map[string]struct{}{},
			HasNativeService: m.NativeService != nil,
			Exports:          m.backendExportSet(),
		}
		for _, s := range m.Settings {
			refs.Settings[s.Key] = struct{}{}
		}
		for _, c := range m.Connectors {
			refs.Connectors[c.Key] = struct{}{}
		}
		for _, acts := range m.Actions {
			for _, a := range acts {
				refs.Actions[a.Key] = struct{}{}
			}
		}
		errs = append(errs, v3.ValidateSetup(m.Setup, m.Health, refs)...)
	}
	settings := make([]v3.Setting, 0, len(m.Settings))
	for _, s := range m.Settings {
		settings = append(settings, v3.Setting{Key: s.Key, Type: s.Type, Default: s.DefaultValue, VisibleWhen: s.VisibleWhen, WriteOnly: s.WriteOnly})
	}
	errs = append(errs, v3.ValidateSettingExtras("settings", settings)...)
	for ci, c := range m.Connectors {
		creds := make([]v3.Setting, 0, len(c.Credentials))
		for _, cr := range c.Credentials {
			typ := ""
			if cr.Secret {
				typ = "secret"
			}
			creds = append(creds, v3.Setting{Key: cr.Key, Type: typ, Default: cr.Default, VisibleWhen: cr.VisibleWhen, WriteOnly: cr.WriteOnly, Auto: cr.Auto})
		}
		errs = append(errs, v3.ValidateSettingExtras(fmt.Sprintf("connectors[%d].credentials", ci), creds)...)
	}
	if len(errs) > 0 {
		return fmt.Errorf("manifest.%s", strings.Join(errs, "; manifest."))
	}
	return nil
}

// validateRecordPresentation is the legacy twin of the v3 check of display_for,
// title_field and subtitle_field: they must resolve against the model's own
// columns, and display_for must name a column that carries a ref. Models that
// declare none of them pass unchanged.
func validateRecordPresentation(md ModelDefinition) error {
	byName := make(map[string]ColumnDef, len(md.Columns))
	for _, c := range md.Columns {
		byName[c.Name] = c
	}
	for _, c := range md.Columns {
		if c.DisplayFor == "" {
			continue
		}
		target, ok := byName[c.DisplayFor]
		switch {
		case c.DisplayFor == c.Name:
			return fmt.Errorf("columns[%s].display_for %q cannot point at the column itself", c.Name, c.DisplayFor)
		case !ok:
			return fmt.Errorf("columns[%s].display_for %q is not a declared column of the model", c.Name, c.DisplayFor)
		case target.Ref == "":
			return fmt.Errorf("columns[%s].display_for %q must name a column that declares a ref", c.Name, c.DisplayFor)
		}
	}
	for field, v := range map[string]string{"title_field": md.TitleField, "subtitle_field": md.SubtitleField} {
		if v == "" {
			continue
		}
		if _, ok := byName[v]; !ok {
			return fmt.Errorf("%s %q is not a declared column of the model", field, v)
		}
	}
	return nil
}

// RoleFacts projects the host manifest for the role rules (see v3.CheckRoles).
func (m *Manifest) RoleFacts() v3.RoleFacts {
	f := v3.RoleFacts{
		Key:          m.Key,
		Role:         m.Role,
		Contracts:    m.Contracts,
		Implements:   m.Implements,
		ExtendsAddon: m.ExtendsAddon,
		Replaces:     m.Replaces,
	}
	for _, r := range m.AddonRequires {
		f.Requires = append(f.Requires, v3.RoleRequire{Key: r.Key, Optional: r.Optional})
	}
	for _, c := range m.Capabilities {
		if c.Kind == "db:write" {
			f.DBWrites = append(f.DBWrites, c.Target)
		}
	}
	for _, md := range m.ModelDefinitions {
		f.OwnModelKeys = append(f.OwnModelKeys, md.ModelKey)
		f.OwnTables = append(f.OwnTables, md.TableName)
	}
	for _, p := range m.ProvidesCapabilities {
		f.ProvidedCapabilities = append(f.ProvidedCapabilities, p.Key)
	}
	f.NavigationGroups = len(m.Navigation)
	for _, g := range m.Navigation {
		if len(g.Items) == 0 {
			f.OwnNavItems++
			continue
		}
		for _, it := range g.Items {
			if it.AttachTo == "" {
				f.OwnNavItems++
			}
		}
	}
	return f
}

// CheckRoles applies the base + successors role rules (R-A..R-D, structure of
// contracts / implements / extends_addon) to the host manifest. The same
// function the v3 validator uses, so both reject the same manifests. cat is
// optional: nil skips the rules that need other addons (R-A, R-B against a
// contract). Only a declared metadata.role is enforced; an inferred one warns.
func (m *Manifest) CheckRoles(cat v3.RoleCatalog) (errs, warns []string) {
	return v3.CheckRoles(m.RoleFacts(), cat)
}

// CapabilityUses lists the capability keys the host manifest mentions:
// provides_capabilities[] and every action / subscription trigger of type
// capability.
func (m *Manifest) CapabilityUses() []v3.CapabilityUse {
	var out []v3.CapabilityUse
	for i, pc := range m.ProvidesCapabilities {
		out = append(out, v3.CapabilityUse{Key: pc.Key, Where: fmt.Sprintf("provides_capabilities[%d]", i)})
	}
	models := make([]string, 0, len(m.Actions))
	for k := range m.Actions {
		models = append(models, k)
	}
	sort.Strings(models)
	for _, model := range models {
		for _, a := range m.Actions[model] {
			if a.Trigger != nil && a.Trigger.Type == "capability" {
				out = append(out, v3.CapabilityUse{Key: a.Trigger.Capability, Where: fmt.Sprintf("actions[%s].%s.trigger", model, a.Key)})
			}
		}
	}
	for i, sub := range m.Subscriptions {
		if sub.Trigger != nil && sub.Trigger.Type == "capability" {
			out = append(out, v3.CapabilityUse{Key: sub.Trigger.Capability, Where: fmt.Sprintf("subscriptions[%d].trigger", i)})
		}
	}
	return out
}

// DeclaredContracts projects contracts[] onto the capability registry's view.
func (m *Manifest) DeclaredContracts() []capability.Declared {
	return (&v3.Manifest{Contracts: m.Contracts}).DeclaredContracts()
}

// UnknownCapabilityWarnings is the closed-registry check (rule
// capability_key_unknown, warning-only in this release) over the host manifest.
// cat is optional (nil-safe).
func (m *Manifest) UnknownCapabilityWarnings(cat v3.CapabilityCatalog) []string {
	return v3.UnknownCapabilityWarnings(m.CapabilityUses(), m.DeclaredContracts(), cat)
}

// DeclaredImplements projects implements[] onto the capability registry's view.
func (m *Manifest) DeclaredImplements() []capability.Implemented {
	return (&v3.Manifest{Implements: m.Implements}).DeclaredImplements()
}

// RegisterDeclaredContracts records, in reg (the registry of ONE scope, an
// organization's installs), the contracts this addon owns and the ones it
// implements. Both calls are ALWAYS made: an upgrade that drops contracts[] or
// implements[] must clear the owner's previous entries (an empty list replaces
// them), otherwise a provider that no longer implements a contract would keep
// showing up in Implementers until the next restart. A nil reg is a no-op.
func (m *Manifest) RegisterDeclaredContracts(reg *capability.Registry) error {
	if reg == nil {
		return nil
	}
	if err := reg.Register(m.Key, m.DeclaredContracts()...); err != nil {
		return err
	}
	return reg.RegisterImplements(m.Key, m.DeclaredImplements()...)
}
