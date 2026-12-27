package manifest

import (
	"strings"

	v3 "github.com/asteby/metacore-kernel/manifest/v3"
	"github.com/asteby/metacore-kernel/runtime/native"
)

// APIVersion is the kernel contract version this package implements.
// Addons declare `kernel: ">=X.Y <Z"` to opt into a compatibility window.
//
// Bumped to 3.0.0 once the bundle ingestion path learned to dual-read the
// Module Contract v3 manifest (see bundle.parseManifest + manifest.FromV3):
// the kernel now satisfies v3 addons' `kernel: ">=3.0.0 <4.0.0"` requirement.
// Legacy v2 addons declare no range (checkKernelRange skips them) so they are
// unaffected.
//
// 3.1.0 adds kind:Preset overlays (preset.extends) and metadata.visibility. A
// manifest using them must require kernel >=3.1.0 (v3.OverlayMinKernel), so a
// 3.0.x host rejects it at compatibility time instead of installing half of it.
const APIVersion = "3.1.0"

// Manifest describes everything an addon provides: metadata, extension points,
// data model, navigation, permissions and distribution info.
type Manifest struct {
	Key         string `json:"key"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Version     string `json:"version"`
	Category    string `json:"category"`
	// Icon legacy-compat single string (PascalCase lucide or simple-icons
	// slug). Prefer the explicit triplet below for richer rendering.
	Icon string `json:"icon,omitempty"`
	// IconType: "brand" (simple-icons slug), "lucide" (PascalCase icon
	// name), "url" (absolute URL) or "svg" (IconSlug is a relative path to an
	// SVG asset bundled inside the addon, served by the hub). Mirrors the host
	// MarketplaceIntegration shape so frontends consume them identically.
	IconType  string `json:"icon_type,omitempty"`
	IconSlug  string `json:"icon_slug,omitempty"`
	IconColor string `json:"icon_color,omitempty"`

	// Kernel is a semver range the host kernel must satisfy. Empty = legacy.
	Kernel string `json:"kernel,omitempty"`
	// SDK is a semver range the host's addon SDK version must satisfy. Empty
	// = no constraint (the addon does not depend on SDK-surface behaviour
	// beyond what Kernel already implies). Distinct from Kernel because a
	// host can ship a newer SDK (client-facing helpers/types) on an older
	// kernel minor, or vice versa — see HostCapabilityProfile.
	SDK string `json:"sdk,omitempty"`
	// Runtime is a semver range the HOST's metacore-kernel Go module version
	// (e.g. 0.154.1) must satisfy, declared under the reserved
	// compatibility.requires[] key "metacore-kernel". Distinct from Kernel,
	// which is the manifest CONTRACT major every v3 addon targets (">=3.0.0
	// <4.0.0") and says nothing about which kernel release the host runs. An
	// addon that relies on a host behaviour shipped in a specific kernel
	// release (a new primitive, a fixed dispatch path) declares it here, so an
	// older host refuses the install / upgrade instead of breaking at runtime.
	// Empty = no constraint.
	Runtime string `json:"runtime,omitempty"`
	// HostCapabilities lists named host runtime capabilities the addon
	// requires to be present (e.g. "wasm-runtime", "native-service",
	// "webhooks"). Unlike Capabilities (scoped permissions the runtime
	// enforces) and RequiresCapabilities on NavItem (RBAC gating), these
	// describe host BUILD/FEATURE presence checked once before install —
	// see HostCapabilityProfile.EvaluateCompatibility.
	HostCapabilities []string `json:"host_capabilities,omitempty"`
	Requires         []Module `json:"requires,omitempty"`
	// AddonRequires are the peer-addon dependencies projected from v3
	// compatibility.requires (every key that is not the reserved kernel / sdk /
	// runtime range). The installer resolves them (installer.CheckInstallable,
	// ResolveOrder); a key ending in "?" or Optional=true is a soft dependency.
	AddonRequires []AddonRequirement `json:"addon_requires,omitempty"`
	// ContractRequires are the v3 compatibility.requires[].contract entries:
	// dependencies on a capability contract, resolved by the installer to the
	// contract's owner (installer.PlanContractInstall). Empty for a manifest
	// that depends on addons only.
	ContractRequires []ContractRequirement `json:"contract_requires,omitempty"`
	// NavAnchors is the projection of v3 extension_points.nav_anchors: the
	// domain screens this addon owns (see navigation.Resolve).
	NavAnchors []v3.NavAnchor `json:"nav_anchors,omitempty"`

	Models []Module `json:"models,omitempty"`
	// Provides lists other addon keys this package satisfies for install /
	// marketplace coverage (e.g. full "hr" provides "hr_lite"). Empty = none.
	Provides []string `json:"provides,omitempty"`

	// TenantIsolation declares how the addon's data is isolated across orgs.
	//
	//   "shared"            — single schema addon_<key>, organization_id column
	//                         + Postgres RLS. The default for most addons.
	//   "schema-per-tenant" — one schema per installation
	//                         (addon_<key>_<orgshort>) created at install and
	//                         dropped on uninstall. Use for regulated data.
	//   "database-per-tenant" — reserved for future use.
	//
	// Empty value is treated as "shared" for backwards compatibility.
	TenantIsolation string `json:"tenant_isolation,omitempty"`

	SharedDatasets []v3.SharedDataset `json:"shared_datasets,omitempty"`
	AddonSharing   *v3.AddonSharing   `json:"addon_sharing,omitempty"`

	Navigation []NavGroup             `json:"navigation,omitempty"`
	Extensions []ModelExtension       `json:"extensions,omitempty"`
	Settings   []SettingDef           `json:"settings,omitempty"`
	Hooks      map[string]string      `json:"hooks,omitempty"`
	Actions    map[string][]ActionDef `json:"actions,omitempty"`
	// Tools are LLM-facing actions. Conversational hosts sync these into
	// their agent-tool registry on install so an AI can trigger them from a
	// user message. Unlike Actions (UI-triggered record operations) Tools
	// are semantic and carry extraction hints for parameter inference.
	Tools []ToolDef `json:"tools,omitempty"`
	// Subscriptions are the addon's declarative event handlers (v3
	// contributions.subscriptions[]), carried over to the host's dispatch
	// plane. Fase D (asteby-platform-continuation-2026-09-10.md §6): a
	// wasm/native Trigger here is invoked by the SAME
	// NativeOperationInvoker/wasm export runtime actions already use — the
	// host matches Event against its canonical bus name
	// (`<addonKey>.<event.type>`) for every INSTALLED addon with an effective
	// grant and dispatches Trigger exactly like an ActionDef.Trigger.
	Subscriptions []SubscriptionDef `json:"subscriptions,omitempty"`
	// Routes are the addon's entries in the host's declarative routing tables
	// (which named handler wins for a record, per decision domain). See
	// RouteDef and the routing package.
	Routes           []RouteDef        `json:"routes,omitempty"`
	ModelDefinitions []ModelDefinition `json:"model_definitions,omitempty"`
	// Events lists the event names the addon may emit. It predates the
	// capability-based gate (`{kind:"event:emit", target:"<name>"}`) and is
	// kept on the type for backwards compatibility with v0.x manifests.
	//
	// @deprecated — Will be derived from Capabilities[event:emit] in v2 and
	// removed. The runtime gate is already the capability set; declaring
	// names here is documentation only. ValidateAdvisory emits a warning
	// when an Events entry has no matching `event:emit` capability so the
	// drift surfaces at install time. New manifests should declare event
	// names via Capabilities exclusively.
	Events []string `json:"events,omitempty"`
	// LifecycleHooks maps a hook event ("install" | "uninstall" | "enable"
	// | "disable" | "upgrade" | "before_create" | "after_create" |
	// "before_update" | "after_update" | "before_delete" | "after_delete")
	// to one or more HookDef entries the kernel dispatches when the event
	// fires. Lifecycle transitions run from the installer; CRUD events
	// fire from dynamic.Service. See [docs/lifecycle-hooks.md] for the
	// full contract (timeouts, error semantics, payload shape).
	LifecycleHooks map[string][]HookDef         `json:"lifecycle_hooks,omitempty"`
	I18n           map[string]map[string]string `json:"i18n,omitempty"`

	// Frontend describes the federated UI bundle.
	Frontend *FrontendSpec `json:"frontend,omitempty"`

	// Backend selects the execution model for addon-authored code. When nil
	// the legacy "webhook" behaviour applies (Hooks map dispatches HTTP
	// calls). Set Runtime to "wasm" to run a compiled module in-process.
	Backend *BackendSpec `json:"backend,omitempty"`

	// NativeService is independent of the request-scoped Backend. An addon may
	// combine WASM handlers with one supervised long-lived sidecar.
	NativeService *native.Spec `json:"native_service,omitempty"`

	// Capabilities are the scoped permissions the addon requests. The host
	// prompts the admin for approval and the runtime enforces them.
	Capabilities []Capability `json:"capabilities,omitempty"`

	// Permissions is legacy declarative model/scope access. Prefer Capabilities.
	Permissions []Permission `json:"permissions,omitempty"`

	Signature *Signature `json:"signature,omitempty"`

	Author      string   `json:"author,omitempty"`
	Website     string   `json:"website,omitempty"`
	License     string   `json:"license,omitempty"`
	Readme      string   `json:"readme,omitempty"`
	Screenshots []string `json:"screenshots,omitempty"`
	Features    []string `json:"features,omitempty"`
	Price       string   `json:"price,omitempty"`
	// Countries scopes the addon to ISO 3166-1 alpha-2 markets (e.g. ["MX"]).
	// Empty/omitted = global. The hub uses it to filter the catalog by the
	// browsing user's country so region-specific (fiscal) addons don't surface
	// where they don't apply.
	Countries []string `json:"countries,omitempty"`
	// MetadataI18n carries marketplace catalog localizations keyed by locale
	// ("es", "en"). Populated by FromV3 from v3 metadata.i18n. The hub stores
	// and serves these so the catalog renders in the browsed locale; the flat
	// Name/Description/Features above stay the default/fallback copy. Tagged
	// "metadata_i18n" because the top-level Manifest.I18n (app-UI string
	// bundles) already owns the "i18n" JSON key.
	MetadataI18n map[string]MetadataLocale `json:"metadata_i18n,omitempty"`

	// Role is v3 metadata.role (base + successors pattern); Deprecated is
	// metadata.deprecated. Contracts / Implements / ExtendsAddon / Replaces are
	// the root v3 blocks of the same names, carried verbatim so the legacy
	// validator and hosts apply the same role rules (v3.CheckRoles). All
	// optional: empty for an addon that declares none.
	Role         string           `json:"role,omitempty"`
	Deprecated   *v3.Deprecation  `json:"deprecated,omitempty"`
	Contracts    []v3.Contract    `json:"contracts,omitempty"`
	Implements   []v3.Implements  `json:"implements,omitempty"`
	ExtendsAddon *v3.ExtendsAddon `json:"extends_addon,omitempty"`
	Replaces     []string         `json:"replaces,omitempty"`

	// Connectors / Schedules / Webhooks are the host projection of the v3
	// pipeline-runtime primitives (see manifest/v3.Connector/Schedule/
	// InboundWebhook). Connectors enumerate the per-org credential providers the
	// host stores and the connectors runtime resolves; Schedules are the cron
	// jobs the kernel scheduler fires per org; Webhooks are the inbound routes
	// the host mounts and the kernel webhookin receiver routes. All optional —
	// empty slices leave the addon with no runtime primitives (back-compat).
	Connectors []ConnectorDef      `json:"connectors,omitempty"`
	Schedules  []ScheduleDef       `json:"schedules,omitempty"`
	Webhooks   []InboundWebhookDef `json:"webhooks,omitempty"`

	// EdgeDevices is the host projection of v3 edge_devices[]: local-network
	// hardware (a cash recycler, a card terminal) the addon integrates with
	// through a persistent channel a store-local agent maintains. The host's
	// edge gateway (outside this package) owns pairing, the session table and
	// the actual WebSocket transport; this projection only carries the
	// contract — which events dispatch to which wasm export, which commands
	// the addon may send. Empty = the addon drives no edge hardware.
	EdgeDevices []EdgeDeviceDef `json:"edge_devices,omitempty"`

	// DesktopClients is the host projection of v3 desktop_clients[]: per-user
	// desktop/mobile agents (Tauri/Electron) that authenticate as Ops users.
	// Hub and Ops surface download CTAs from this list. Empty = none.
	DesktopClients []DesktopClientDef `json:"desktop_clients,omitempty"`

	// ProvidesOptions is the host projection of the v3 provides_options block:
	// the models this addon publishes as reusable option catalogs. The host's
	// generic dynamic-options provider reads these off every installed addon
	// and resolves any consumer's options_source key against them, so a new
	// catalog never requires host code. See OptionCatalogDef.
	ProvidesOptions []OptionCatalogDef `json:"provides_options,omitempty"`

	// OptionMetrics is the host projection of v3 option_metrics[]: computed
	// values this addon contributes to another model's options, with the
	// aggregated model (and a scope's through model) resolved to its table.
	// The host serves them to dynamic.Service (Config.OptionDisplayResolver)
	// only while this addon is enabled for the org. See OptionMetricDef.
	OptionMetrics []OptionMetricDef `json:"option_metrics,omitempty"`

	// ProvidesCapabilities is the host projection of v3
	// provides_capabilities[]: the capability contracts this addon implements.
	ProvidesCapabilities []CapabilityProviderDef `json:"provides_capabilities,omitempty"`

	// Backfills is the host projection of the v3 Backfills block: one-shot
	// materialization sweeps the host runs at install/upgrade, dispatching
	// Do once per distinct source key. See v3.Backfill.
	Backfills []BackfillDef `json:"backfills,omitempty"`

	// Documents is the host projection of v3 contributions.documents[]: the
	// printable-document templates the addon binds to its models. The host
	// render engine reads these off the installed manifest to serve per-record
	// PDFs. Empty = the addon prints nothing (back-compat default).
	Documents []DocumentDef `json:"documents,omitempty"`

	// AgentCapabilities is the host projection of v3
	// contributions.agent_capabilities[]: the discoverable AI capabilities
	// (guided walkthroughs, actions) the host copilot surfaces to users. Pure
	// declarative UI metadata consumed verbatim by the frontend guidance
	// engine, so the v3 type passes through unchanged rather than being
	// re-projected. Empty = the addon exposes nothing to the copilot.
	AgentCapabilities []v3.AgentCapability `json:"agent_capabilities,omitempty"`

	// PublicRoutes is the host projection of v3 contributions.public_routes[]:
	// the org-scoped, token-addressed public views (shareable quote, order
	// tracking, statement) the host serves without a login. Pure declarative
	// metadata the host runtime consumes verbatim (route resolution, allowlist
	// projection, expiry/enabled_when gates), so the v3 type passes through
	// unchanged. Empty = the addon exposes nothing publicly.
	PublicRoutes []v3.PublicRoute `json:"public_routes,omitempty"`

	// APIRoutes is the host projection of v3 contributions.api[]: the HTTP API
	// routes the host registers in the kernel runtime/apiroute gateway (see
	// apiroute.RoutesFromManifest). The v3 type passes through unchanged.
	// Empty = the addon exposes no API.
	APIRoutes []v3.APIRoute `json:"api_routes,omitempty"`

	// Setup is the host projection of v3 contributions.setup[]: the addon's
	// guided, resumable setup flows. Projected verbatim (same JSON tags); the
	// host persists progress and the SDK renders it. Empty = no setup surface.
	Setup []v3.SetupFlow `json:"setup,omitempty"`

	// Health is the host projection of v3 contributions.health: the periodic
	// health handler. Nil = the addon reports no health.
	Health *v3.HealthProbe `json:"health,omitempty"`
}

// DocumentDef is the host/runtime projection of a v3 DocumentDef: a printable
// document template bound to a model. Template is a bundle-relative path to an
// HTML file the host render engine hydrates (with {{record.*}},
// {{org.branding.*}}, {{line_items}}, {{now}} tokens) and converts to PDF.
// Paper is A4|letter|ticket80; Filename is an optional download-name template.
type DocumentDef struct {
	Key      string `json:"key"`
	Model    string `json:"model"`
	Template string `json:"template,omitempty"`
	Paper    string `json:"paper"`
	Filename string `json:"filename,omitempty"`
	Label    string `json:"label,omitempty"`
	// RequiresState gates the print action on the target record's lifecycle
	// column (`status`, or `state` when status is empty): the host only
	// surfaces the document (and Render rejects deep links) when that value
	// is one of these. Empty/omitted means always available. Projected
	// verbatim from v3.DocumentDef.RequiresState.
	RequiresState []string `json:"requires_state,omitempty"`
	// Condition is an optional field gate on the target record (e.g.
	// fiscal_uuid must be set before printing a CFDI), evaluated by the host
	// against the row being printed. Projected verbatim from
	// v3.DocumentDef.Condition.
	Condition *v3.RecordFieldCondition `json:"condition,omitempty"`
	// Kind is the document's semantic kind (documents.enrich doc_kind).
	// Projected verbatim from v3.DocumentDef.Kind.
	Kind string `json:"kind,omitempty"`
	// Blocks is the bundle-relative path to an asteby-doc/v2 document, the
	// alternative to Template (exactly one is set). Projected verbatim from
	// v3.DocumentDef.Blocks.
	Blocks string `json:"blocks,omitempty"`
	// Context, Channel, Variables, Locales and Storefront are projected
	// verbatim from the v3.DocumentDef fields of the same name.
	Context    string                `json:"context,omitempty"`
	Channel    string                `json:"channel,omitempty"`
	Variables  []v3.DocumentVariable `json:"variables,omitempty"`
	Locales    []string              `json:"locales,omitempty"`
	Storefront bool                  `json:"storefront,omitempty"`
}

// ConnectorDef is the host/runtime projection of a v3 Connector: a third-party
// credential provider whose Credentials the host stores per org (encrypted) and
// the connectors runtime resolves for wasm handlers and webhook secrets.
type ConnectorDef struct {
	Key         string          `json:"key"`
	Label       string          `json:"label,omitempty"`
	Auth        string          `json:"auth,omitempty"`
	Credentials []CredentialDef `json:"credentials,omitempty"`
	// FormLayout groups the credentials into sections/a wizard for the config UI
	// (projected verbatim from the v3 Connector; nil = flat form).
	FormLayout *v3.FormLayout `json:"form_layout,omitempty"`
	// TestExport names the WASM export the host invokes to validate the
	// credentials (config UI "test connection"); "" = no health-check.
	TestExport string `json:"test_export,omitempty"`
}

// CredentialDef is one field of a ConnectorDef the org supplies. Secret==true
// (derived from a "secret" credential type) signals the host to store it
// encrypted. Mirrors the v3 Setting fields used by connector credentials.
type CredentialDef struct {
	Key  string `json:"key"`
	Type string `json:"type,omitempty"`
	// Label, Description and Options are what the connect form renders: i18n
	// keys for the field and its help, and the choices of a static "select"
	// (e.g. environment = Sandbox / Producción). Dropping them left the SAT
	// wizard with humanized keys ("Razon Social") and a free-text environment.
	Label       string      `json:"label,omitempty"`
	Description string      `json:"description,omitempty"`
	Options     []Option    `json:"options,omitempty"`
	Default     interface{} `json:"default,omitempty"`
	Required    bool        `json:"required,omitempty"`
	Validation  string      `json:"validation,omitempty"`
	Secret      bool        `json:"secret,omitempty"`
	// OptionsSource names the WASM export the host invokes to fetch this
	// credential's options at config time (type "dynamic_select"); "" = a plain
	// input or a static "select".
	OptionsSource string `json:"options_source,omitempty"`
	// Section binds the credential to a ConnectorDef.FormLayout section/step.
	Section string `json:"section,omitempty"`
	// VisibleWhen / WriteOnly project v3 Setting.visible_when / write_only.
	VisibleWhen *v3.VisibleWhen `json:"visible_when,omitempty"`
	WriteOnly   bool            `json:"write_only,omitempty"`
	// Auto projects v3 Setting.auto: the host generates the secret (see
	// v3.SettingAutoStorefrontBearer) instead of asking for it.
	Auto string `json:"auto,omitempty"`
}

// ScheduleDef is the host/runtime projection of a v3 Schedule: a cron job the
// kernel scheduler fires per org. Every is a Go duration string; Do is the
// dispatchable handler reference ("wasm:"/"webhook:"/"compiled:").
type ScheduleDef struct {
	Key   string `json:"key"`
	Every string `json:"every"`
	Do    string `json:"do"`
}

// BackfillDef is the host/runtime projection of a v3 Backfill. The host
// enumerates Source once per (org, addon) at install/upgrade and dispatches Do
// per key — one invocation each, so no single call has to finish the whole
// sweep. Handlers must be idempotent: dispatch is at-least-once.
type BackfillDef struct {
	Key    string            `json:"key"`
	On     []string          `json:"on,omitempty"`
	Source BackfillSourceDef `json:"source"`
	Do     string            `json:"do"`
	Arg    string            `json:"arg,omitempty"`
	With   map[string]any    `json:"with,omitempty"`
}

// OptionCatalogDef is the host/runtime projection of a v3 OptionCatalog: one
// model published as a named, reusable {value,label} option list. Unlike the
// v3 shape it carries the resolved physical Table alongside the Model key —
// the projection is the only place that still sees models[], so resolving it
// here spares the host from re-deriving it on every metadata request.
//
// The host serves a catalog ONLY while its owning addon is installed and
// enabled for the requesting org, always scopes the query to that org, skips
// soft-deleted rows and caps the row count. Key collisions across addons are
// broken by the host (compiled provider > declared catalog; then the
// alphabetically first owning addon key).
type OptionCatalogDef struct {
	Key     string         `json:"key"`
	Model   string         `json:"model"`
	Table   string         `json:"table"`
	Value   string         `json:"value"`
	Label   string         `json:"label"`
	Where   map[string]any `json:"where,omitempty"`
	OrderBy string         `json:"order_by,omitempty"`
	Extras  []string       `json:"extras,omitempty"`
}

// OptionMetricDef is the host projection of one v3.OptionMetric: the
// declaration verbatim plus the physical tables of the aggregated model and of
// every scope's through model (index-aligned with Metric.Scope; "" when the
// scope has no through), resolved from the manifest's own models[] so the host
// never re-derives them.
type OptionMetricDef struct {
	v3.OptionMetric
	Table         string   `json:"table"`
	ThroughTables []string `json:"through_tables,omitempty"`
}

// BackfillSourceDef is the host projection of v3.BackfillSource.
type BackfillSourceDef struct {
	Table    string         `json:"table"`
	Distinct string         `json:"distinct"`
	Where    map[string]any `json:"where,omitempty"`
}

// Triggers reports whether this backfill fires at the given transition
// ("install" | "upgrade"). An empty On means both — an addon that declares a
// sweep wants its projection complete after either transition, and defaulting
// to "install only" would leave every already-installed org stale forever,
// which is the exact failure the primitive exists to fix.
func (b BackfillDef) Triggers(event string) bool {
	if len(b.On) == 0 {
		return true
	}
	for _, on := range b.On {
		if on == event {
			return true
		}
	}
	return false
}

// ArgKey is the payload field the enumerated value is passed as, applying the
// "id" default.
func (b BackfillDef) ArgKey() string {
	if b.Arg == "" {
		return "id"
	}
	return b.Arg
}

// InboundWebhookDef is the host/runtime projection of a v3 InboundWebhook: a
// route the host mounts and the kernel webhookin receiver routes after
// verifying the signature (Verify) against the secret resolved from SecretRef.
type InboundWebhookDef struct {
	Key       string   `json:"key"`
	Path      string   `json:"path"`
	Verify    string   `json:"verify,omitempty"`
	SecretRef string   `json:"secret_ref,omitempty"`
	Do        string   `json:"do"`
	Headers   []string `json:"headers,omitempty"`
}

// EdgeDeviceDef is the host/runtime projection of a v3 EdgeDevice: one class
// of local hardware the addon drives through a persistent channel a
// store-local agent maintains outside the addon's own wasm code.
type EdgeDeviceDef struct {
	Key                      string                 `json:"key"`
	Label                    string                 `json:"label,omitempty"`
	Kind                     string                 `json:"kind,omitempty"`
	Capabilities             []string               `json:"capabilities"`
	Transport                string                 `json:"transport"`
	PairingCredentials       []CredentialDef        `json:"pairing_credentials,omitempty"`
	FormLayout               *v3.FormLayout         `json:"form_layout,omitempty"`
	Events                   []EdgeDeviceEventDef   `json:"events,omitempty"`
	Commands                 []EdgeDeviceCommandDef `json:"commands,omitempty"`
	HeartbeatIntervalSeconds int                    `json:"heartbeat_interval_seconds,omitempty"`
}

// DesktopClientDef is the host projection of a v3 DesktopClient: a per-user
// desktop/mobile agent installer authenticated as an Ops user (not edge
// pairing). Hub/Ops read DownloadURL to render download CTAs.
type DesktopClientDef struct {
	Key         string                 `json:"key"`
	Label       string                 `json:"label,omitempty"`
	Auth        string                 `json:"auth"`
	DownloadURL string                 `json:"download_url"`
	ListOnHub   bool                   `json:"list_on_hub,omitempty"`
	Brand       string                 `json:"brand,omitempty"`
	Logo        string                 `json:"logo,omitempty"`
	Files       *DesktopClientFilesDef `json:"files,omitempty"`
}

// DesktopClientFilesDef names optional installer filenames under DownloadURL.
type DesktopClientFilesDef struct {
	Mac     string `json:"mac,omitempty"`
	Windows string `json:"windows,omitempty"`
	Linux   string `json:"linux,omitempty"`
}

// EdgeDeviceEventDef is one inbound event type an EdgeDeviceDef's paired
// device can push. Do is the dispatchable handler reference ("wasm:"/
// "webhook:"/"compiled:") the host routes the validated payload to.
type EdgeDeviceEventDef struct {
	Type       string `json:"type"`
	Do         string `json:"do"`
	Idempotent bool   `json:"idempotent,omitempty"`
}

// EdgeDeviceCommandDef is one outbound operation the addon can request
// against a paired device. TimeoutSeconds bounds the agent ack, not the
// physical operation — its result arrives later as a correlated event.
type EdgeDeviceCommandDef struct {
	Type           string `json:"type"`
	TimeoutSeconds int    `json:"timeout_seconds,omitempty"`
}

// MetadataLocale is one locale's catalog copy (name/description/features).
// Any field may be empty — consumers fall back to the default Manifest copy.
type MetadataLocale struct {
	Name        string   `json:"name,omitempty"`
	Description string   `json:"description,omitempty"`
	Features    []string `json:"features,omitempty"`
}

// Module is a named reference with a translatable label.
type Module struct {
	Key   string `json:"key"`
	Label string `json:"label"`
}

// NavGroup is a sidebar group contributed by the addon. Target merges into an
// existing core group (e.g. "sidebar.sales"); empty groups live under "Addons".
type NavGroup struct {
	Title  string    `json:"title"`
	Icon   string    `json:"icon"`
	Target string    `json:"target,omitempty"`
	Items  []NavItem `json:"items"`
	// Key / Section / Order are the projection of v3 NavGroup.key/section/
	// order (closed sidebar sections; see v3.NavSections). Empty for legacy
	// manifests.
	Key     string `json:"key,omitempty"`
	Section string `json:"section,omitempty"`
	Order   *int   `json:"order,omitempty"`
	// Condition is the host projection of the v3 contribution condition: the
	// group is only served to orgs satisfying it. See ConditionDef.
	Condition *ConditionDef `json:"condition,omitempty"`
}

// NavItem is a single sidebar entry. Model, if set, binds to a dynamic CRUD page.
type NavItem struct {
	// Key / AttachTo / As / Fallback / Order are the projection of the v3
	// NavItem anchor fields (see v3.NavItem). Empty for legacy manifests.
	Key      string `json:"key,omitempty"`
	AttachTo string `json:"attach_to,omitempty"`
	As       string `json:"as,omitempty"`
	Fallback string `json:"fallback,omitempty"`
	Order    *int   `json:"order,omitempty"`
	// Page is the projection of v3 NavItem.page, carried ONLY on attached
	// items (AttachTo set) so the served navigation of a legacy manifest stays
	// byte-identical (FromV3 never projected page before).
	Page string `json:"page,omitempty"`

	Title      string    `json:"title"`
	URL        string    `json:"url,omitempty"`
	Icon       string    `json:"icon,omitempty"`
	Model      string    `json:"model,omitempty"`
	Permission string    `json:"permission,omitempty"`
	Items      []NavItem `json:"items,omitempty"`
	// Filter is a static column→value filter the host applies when rendering
	// this entry's list view (e.g. {"status":"reception"}), so an addon can
	// publish one nav entry per status. Empty/omitted means no filter.
	// When LockedScope is true, Filter is also a server-enforced authorization
	// predicate gated by Permission.
	Filter map[string]string `json:"filter,omitempty"`
	// LockedScope marks Filter as security view scope (not a cosmetic deep-link).
	LockedScope bool `json:"locked_scope,omitempty"`

	// ViewType / GroupBy are the host projection of the v3 NavItem kanban hint:
	// ViewType "kanban" makes the SDK render a board grouped by GroupBy (else the
	// default DynamicTable). Empty ViewType = table. See manifest/v3.NavItem.
	ViewType string `json:"viewType,omitempty"`
	GroupBy  string `json:"groupBy,omitempty"`
	// View is the host projection of v3 NavItem.view: the configuration of a
	// declarative ViewType (map|timeline|calendar|chart|split). The host serves
	// it with the model's table metadata (on demand); Lite drops it.
	View *v3.NavView `json:"view,omitempty"`

	// RequiresCapabilities is the host projection of v3 NavItem.requires_capabilities:
	// API capabilities implied by granting Acceder to this screen. See v3.NavItem.
	RequiresCapabilities []string `json:"requires_capabilities,omitempty"`

	// Columns / Actions are the host projection of v3 NavItem.columns/actions:
	// an allowlist restricting which columns/actions the SDK renders for THIS
	// entry's model, instead of the model's full set. Omitted = unchanged
	// (every column, every action). See v3.NavItem.
	Columns []string `json:"columns,omitempty"`
	Actions []string `json:"actions,omitempty"`

	// Condition is the host projection of the v3 contribution condition: the
	// entry is only served to orgs satisfying it. See ConditionDef.
	Condition *ConditionDef `json:"condition,omitempty"`
}

// FrontendSpec describes the federated module the host loads at runtime.
type FrontendSpec struct {
	// Entry is the URL (or relative path) of the remoteEntry.js / bundle.
	Entry string `json:"entry"`
	// Format: "federation" | "script" (legacy window.__addon registration).
	Format string `json:"format"`
	// Expose is the federation module name to import (e.g. "./plugin").
	Expose string `json:"expose,omitempty"`
	// Integrity SRI hash, optional but recommended.
	Integrity string `json:"integrity,omitempty"`
	// Container is the global name the remoteEntry.js assigns itself to on
	// `window`. When empty the SDK derives it deterministically from the
	// manifest key as `metacore_<key>`. The build-time `name` option of
	// `@originjs/vite-plugin-federation` MUST match this value for the host
	// to locate the container after injecting the script tag.
	Container string `json:"container,omitempty"`

	// Layout selects how the host frames the addon UI on screen.
	//
	//	""          — legacy / unset: treated as "shell" for retro-compat
	//	              with every manifest published before this field landed.
	//	"shell"     — default chrome: sidebar + topbar + content slot. The
	//	              host renders navigation around the addon and the
	//	              federated module only owns the content viewport.
	//	"immersive" — full-page takeover. The addon owns the entire viewport
	//	              (no sidebar, no topbar) and is responsible for any
	//	              navigation back to the shell. Use for point-of-sale
	//	              terminals, kitchen-display screens, customer-facing
	//	              waiting-room displays and other kiosk-style UIs where
	//	              the surrounding ERP chrome is noise.
	//
	// Validate rejects any value outside this closed set so addon authors
	// catch typos at install time rather than at first paint.
	Layout string `json:"layout,omitempty"`

	// Load tells the host WHEN to mount the federated remoteEntry.
	//
	//	"" / omitted — host default (typically "action": mount on first
	//	               federated action / ensureAddonRemote).
	//	"eager"      — mount as soon as manifests arrive (shell tax; rare).
	//	"route"      — mount when navigating to a surface that needs it
	//	               (immersive routes, model pages with custom UI).
	//	"action"     — mount only on hover/click of a federated action.
	//	"idle"       — reserved; hosts MAY treat as "action" (no idle-prefetch
	//	               of remotes — that regresses cold TTI with large fleets).
	//
	// Closed set validated at install time. See ops addon-load-policy +
	// PLAN-ESCALA shell-fino for host behaviour.
	Load string `json:"load,omitempty"`

	// SDK is the semver range of @asteby/metacore-sdk the bundle was built
	// against (v3 frontend.sdk). EvaluateCompatibility checks it against
	// HostCapabilityProfile.SDKVersion. Empty = no constraint.
	SDK string `json:"sdk,omitempty"`

	// Pages are the remote's federated pages (v3 frontend.pages[]): one
	// expose, path, layout and permission each. The host uses them (they ride
	// in the lite manifest) to route a nav "addon://<key>/<path>" link to the
	// embedded (/a/…) or full-screen (/addons/…) mount BEFORE downloading the
	// remote. Empty = runtime registerRoute only, as before.
	Pages []v3.FrontendPage `json:"pages,omitempty"`
}

// Page returns the frontend page mounted at path ("control-tower"), or nil.
func (f *FrontendSpec) Page(path string) *v3.FrontendPage {
	if f == nil {
		return nil
	}
	path = strings.Trim(path, "/")
	for i := range f.Pages {
		if f.Pages[i].Path == path {
			return &f.Pages[i]
		}
	}
	return nil
}

// BackendSpec declares how the addon's backend code is executed.
//
//	Runtime = "webhook" — legacy remote HTTP dispatch (no Entry needed).
//	Runtime = "wasm"    — sandboxed in-process module at Entry. Exports
//	                      enumerates the function symbols each hook can
//	                      dispatch to; kernel/runtime/wasm enforces it.
//	Runtime = "binary"  — RESERVED for a future native side-car runtime.
//	                      The manifest validates (so addon authors can
//	                      declare it ahead of time) but the kernel has no
//	                      installer / invoker for it yet. ValidateAdvisory
//	                      emits a warning and host.LoadWASMFromBundle
//	                      surfaces a runtime_not_implemented error at
//	                      install time. See docs/wasm-abi.md
//	                      "Reserved / advisory fields".
type BackendSpec struct {
	Runtime       string   `json:"runtime"`                   // "webhook" | "wasm" | "binary"
	Entry         string   `json:"entry,omitempty"`           // e.g. "backend/backend.wasm"
	URL           string   `json:"url,omitempty"`             // webhook base URL (alt to hooks map)
	Exports       []string `json:"exports,omitempty"`         // function names the module exports
	MemoryLimitMB int      `json:"memory_limit_mb,omitempty"` // default 64
	TimeoutMs     int      `json:"timeout_ms,omitempty"`      // default 10000
	// Concurrency is the maximum number of parallel wasm instances per
	// installation (organization): 1..MaxConcurrency. 0 = host default (1,
	// serialised calls). Instances do not share guest state; the host may cap
	// it by memory and an operator may override it. See docs/wasm-abi.md § 22.2.
	Concurrency int `json:"concurrency,omitempty"`
}

const (
	// MaxConcurrency is the largest accepted BackendSpec.Concurrency (the
	// runtime's own pool ceiling).
	MaxConcurrency = 64
	// DefaultAPIConcurrency is the concurrency a v3 addon with
	// contributions.api gets when it declares none: its routes serve a store's
	// shoppers in parallel, and one serialised instance turns a page's
	// Promise.all into a queue.
	DefaultAPIConcurrency = 4
)

// Capability is a scoped permission request. The runtime enforces these by
// injecting an AddonContext with only the declared access.
//
// Examples:
//
//	{ "kind": "db:read",   "target": "orders"                  }
//	{ "kind": "db:write",  "target": "addon_tickets.*"         }
//	{ "kind": "http:fetch","target": "https://api.stripe.com/*"}
//	{ "kind": "event:emit","target": "sale.created"            }
//	{ "kind": "event:subscribe", "target": "invoice.stamped"   }
type Capability struct {
	Kind   string `json:"kind"`
	Target string `json:"target"`
	Reason string `json:"reason,omitempty"`
}

// Permission is the legacy model/scope declaration.
type Permission struct {
	Model  string `json:"model"`
	Scope  string `json:"scope"`
	Reason string `json:"reason,omitempty"`
}

// SettingDef is a per-installation configurable value.
type SettingDef struct {
	Key          string      `json:"key"`
	Label        string      `json:"label"`
	Type         string      `json:"type"`
	DefaultValue interface{} `json:"default_value,omitempty"`
	Options      []Option    `json:"options,omitempty"`
	Secret       bool        `json:"secret,omitempty"`
	// Scope is "org" (default, "" = org), "entity" (each entity / razón social
	// may override the org value), "branch" (each branch may override the org
	// value, inheriting its entity's) or "market" (each market, e.g. "mx"/"us",
	// may override it). See ResolveSettingScopedEntity for the precedence.
	Scope string `json:"scope,omitempty"`
	// Description projects v3 Setting.description: help text under the field
	// (an i18n key or literal; the SDK resolves it against the addon bundle).
	Description string `json:"description,omitempty"`
	// OptionsSource projects v3 Setting.options_source (type "dynamic_select"):
	// the WASM export that returns the options at config time.
	OptionsSource string `json:"options_source,omitempty"`
	// Ref projects v3 Setting.ref (type "dynamic_select"): the model key whose
	// rows are the options, resolved declaratively (same primitive as a
	// column's ref) and bounded to the tenant. Alternative to OptionsSource.
	Ref string `json:"ref,omitempty"`
	// VisibleWhen / WriteOnly project v3 Setting.visible_when / write_only:
	// conditional visibility among sibling settings, and a value the host
	// never serves back. A "secret" is always write-only.
	VisibleWhen *v3.VisibleWhen `json:"visible_when,omitempty"`
	WriteOnly   bool            `json:"write_only,omitempty"`
}

// ReasonRequiredDef is the legacy projection of v3 ReasonRequired.
type ReasonRequiredDef struct {
	Delete    bool     `json:"delete,omitempty"`
	Actions   []string `json:"actions,omitempty"`
	MinLength int      `json:"min_length,omitempty"`
}

// DefaultReasonMinLength is the trimmed length a reason must reach when the
// policy declares no min_length.
const DefaultReasonMinLength = 3

// Min returns the effective minimum reason length.
func (r *ReasonRequiredDef) Min() int {
	if r == nil || r.MinLength <= 0 {
		return DefaultReasonMinLength
	}
	return r.MinLength
}

// RequiresAction reports whether the action key demands a reason.
func (r *ReasonRequiredDef) RequiresAction(key string) bool {
	if r == nil {
		return false
	}
	for _, a := range r.Actions {
		if a == key {
			return true
		}
	}
	return false
}

// Setting scopes.
const (
	SettingScopeOrg    = "org"
	SettingScopeBranch = "branch"
	SettingScopeMarket = "market"
	// SettingScopeEntity: each entity (razón social, RFC 0001) may override the
	// org value. A "branch"-scoped key also INHERITS the entity override, so an
	// entity can set one value for all of its branches and a branch can still
	// override it.
	SettingScopeEntity = "entity"
)

// ResolveSetting returns the effective value of one setting for a branch:
// the branch override when the setting is branch-scoped and the branch has
// one, else the org value, else the manifest default. branchValues may be nil
// (no branch context — the org value applies). A nil/absent override never
// shadows the org value, so clearing an override means deleting the key.
//
// It is ResolveSettingScoped without a market; kept with its original
// signature for existing callers.
func ResolveSetting(def SettingDef, orgValues, branchValues map[string]any) any {
	return ResolveSettingScoped(def, orgValues, branchValues, nil)
}

// ResolveSettingScoped resolves one setting with the full precedence
//
//	market override > branch override > org value > manifest default
//
// A layer only participates when the setting's Scope names it: a
// "market"-scoped setting reads marketValues, a "branch"-scoped one reads
// branchValues, an org-scoped one (or "") reads neither, so values stored in a
// layer the manifest does not declare are ignored. A setting has a single
// scope; when both maps are supplied only the declared one is consulted.
// Either map may be nil (no market / branch context: the org value applies —
// exactly the behaviour before markets existed). A nil/absent override never
// shadows a lower layer; clearing an override means deleting the key.
func ResolveSettingScoped(def SettingDef, orgValues, branchValues, marketValues map[string]any) any {
	return ResolveSettingScopedEntity(def, orgValues, nil, branchValues, marketValues)
}

// ResolveSettingScopedEntity is ResolveSettingScoped with the entity layer
// (RFC 0001): the full precedence is
//
//	market override > branch override > entity override > org value > manifest default
//
// A layer only participates when the setting's Scope allows it:
//
//   - "market": market, then org (entity is not consulted);
//   - "branch": branch, then ENTITY (inherited: the entity's value is the
//     default for all of its branches), then org;
//   - "entity": entity, then org;
//   - "org" / "": org only.
//
// A nil entityValues map (no entity context) reproduces ResolveSettingScoped
// exactly, so callers that never set an entity see no change.
func ResolveSettingScopedEntity(def SettingDef, orgValues, entityValues, branchValues, marketValues map[string]any) any {
	if def.Scope == SettingScopeMarket {
		if v, ok := marketValues[def.Key]; ok && v != nil {
			return v
		}
	}
	if def.Scope == SettingScopeBranch {
		if v, ok := branchValues[def.Key]; ok && v != nil {
			return v
		}
	}
	if def.Scope == SettingScopeBranch || def.Scope == SettingScopeEntity {
		if v, ok := entityValues[def.Key]; ok && v != nil {
			return v
		}
	}
	if v, ok := orgValues[def.Key]; ok && v != nil {
		return v
	}
	return def.DefaultValue
}

// Option is a select-field choice.
//
// Icon/Color/Image are OPTIONAL visual hints forwarded verbatim from
// manifest/v3 FieldOption so a STATIC option list can render richly (a coloured
// status dot, a brand icon, a thumbnail). They ride the legacy Option as a
// carrier so they survive the v3 → host conversion and land on the served
// modelbase.OptionDef. All optional; the runtime ignores them.
type Option struct {
	Value string `json:"value"`
	Label string `json:"label"`
	Icon  string `json:"icon,omitempty"`
	Color string `json:"color,omitempty"`
	Image string `json:"image,omitempty"`
	// When is the OPTIONAL static cascade guard forwarded verbatim from
	// manifest/v3 FieldOption.When so it survives the v3 → host conversion
	// and lands on the served modelbase.OptionDef.When. Nil = always applies.
	When *OptionCondition `json:"when,omitempty"`
}

// OptionCondition is the legacy carrier for the static option cascade guard —
// it forwards manifest/v3 OptionCondition through the host conversion onto the
// served modelbase.OptionCondition. Field names the sibling enum field (falls
// back to the container's DependsOn when empty); In / NotIn scope the value.
type OptionCondition struct {
	Field string   `json:"field,omitempty"`
	In    []string `json:"in,omitempty"`
	NotIn []string `json:"not_in,omitempty"`
}

// ToolDef is an LLM-callable function the addon exposes. Hosts with
// conversational AI register these into their agent-tool registry so a
// user message can trigger them. The endpoint receives an HMAC-signed
// webhook produced by kernel/security.WebhookDispatcher.
type ToolDef struct {
	ID          string           `json:"id"` // unique within the addon
	Name        string           `json:"name"`
	Description string           `json:"description"`        // shown to the LLM — be specific
	Category    string           `json:"category,omitempty"` // communication | query | action | integration
	InputSchema []ToolInputParam `json:"input_schema,omitempty"`
	// Schema is the v3 tool input_schema as declared (full JSON Schema: enum,
	// items, nested objects), which InputSchema above flattens lossily. Hosts
	// hand it to the LLM as-is (agent.ToolDefinition.Schema).
	Schema           map[string]any `json:"schema,omitempty"`
	TriggerKeywords  []string       `json:"trigger_keywords,omitempty"`
	TriggerIntents   []string       `json:"trigger_intents,omitempty"`
	Endpoint         string         `json:"endpoint"`                     // relative or absolute URL
	Method           string         `json:"method,omitempty"`             // defaults to POST
	AutoCreateRecord string         `json:"auto_create_record,omitempty"` // host-specific record type
	Settings         map[string]any `json:"settings,omitempty"`
	Timeout          int            `json:"timeout,omitempty"` // seconds
	CacheTTL         int            `json:"cache_ttl,omitempty"`
	Priority         int            `json:"priority,omitempty"`
	// Trigger is the v3 → legacy projection of the tool's handler when it is
	// wasm/connector/native (mirrors ActionDef.Trigger). Nil for a plain
	// webhook tool (Endpoint/Method above already cover that case). A native
	// trigger here reuses the EXACT same NativeOperationInvoker contract the
	// host wires for actions (metacore-kernel#344/asteby-hq/ops#1433) — no
	// second dispatch mechanism.
	Trigger *ActionTrigger `json:"trigger,omitempty"`
}

// ToolInputParam describes a single LLM-extractable argument for a tool.
type ToolInputParam struct {
	Name           string `json:"name"`
	Type           string `json:"type"` // string | number | date | boolean | email | phone
	Description    string `json:"description"`
	Required       bool   `json:"required,omitempty"`
	Example        string `json:"example,omitempty"`
	ExtractionHint string `json:"extraction_hint,omitempty"`
	DefaultValue   string `json:"default_value,omitempty"`
	Validation     string `json:"validation,omitempty"`
	Normalize      string `json:"normalize,omitempty"`
	FormatPattern  string `json:"format_pattern,omitempty"`
}

// ActionDef is a declarative action the UI can invoke on a model row.
type ActionDef struct {
	Key           string     `json:"key"`
	Name          string     `json:"name"`
	Label         string     `json:"label"`
	Icon          string     `json:"icon,omitempty"`
	Fields        []FieldDef `json:"fields,omitempty"`
	RequiresState []string   `json:"requiresState,omitempty"`
	// SupervisorPolicy is the projection of v3 Action.supervisor_policy: the
	// action needs a supervisor authorization of that policy (capability
	// `general.approve_<policy>` or a single-use PIN grant id in
	// payload.approval_id). See dynamic.ConsumePINGrant.
	SupervisorPolicy string `json:"supervisorPolicy,omitempty"`
	// Ingest is the projection of v3 Action.ingest: the action may be run by an
	// inbound event (inbound `record.action`). Closed by default.
	Ingest bool `json:"ingest,omitempty"`
	// StageAuthority is the projection of v3 Action.stage_authority: the exact
	// "from->to" stage transitions this action is the authority for (they skip
	// the transition's roles/approval while the action runs). Nil = none.
	StageAuthority *StageAuthorityDef `json:"stageAuthority,omitempty"`
	Confirm        bool               `json:"confirm,omitempty"`
	ConfirmMessage string             `json:"confirmMessage,omitempty"`
	// ConfirmTyped is the projection of v3 Action.confirm_typed: the user types
	// the current value of Field to confirm; the server verifies payload.confirm_text.
	ConfirmTyped *v3.ConfirmTyped `json:"confirmTyped,omitempty"`
	// Tone is the projection of v3 Action.tone ("default" | "danger"); pure UI.
	Tone  string `json:"tone,omitempty"`
	Modal string `json:"modal,omitempty"` // slot name for a custom modal
	// Steps is the host/runtime projection of a v3 Action.steps wizard: one
	// page per step, per-step validation, single submit with the union of all
	// steps' values. Mutually exclusive with Fields. See manifest/v3.ActionStep.
	Steps      []ActionStepDef `json:"steps,omitempty"`
	Placement  string          `json:"placement,omitempty"`  // "row" (default), "table", or "create" — see v3.Action.Placement
	Priority   string          `json:"priority,omitempty"`   // "primary", "secondary", "overflow" or "" (auto) — see v3.Action.Priority
	ModalWidth string          `json:"modalWidth,omitempty"` // explicit modal width (CSS length / px); SDK reads action.modalWidth

	// Destructive is the projection of v3 Action.destructive: the action undoes
	// or releases something irreversibly; pure UI (destructive variant,
	// separated placement, destructive confirmation).
	Destructive bool `json:"destructive,omitempty"`

	// Trigger declares how the action dispatches when invoked. Optional —
	// when nil the legacy behaviour applies (the host resolves the action via
	// the implicit Hooks map / webhook URL). See ActionTrigger for the per-
	// type contract; consumers (bridge/actions.go, runtime/wasm) pick the
	// new field up incrementally in follow-up PRs.
	Trigger *ActionTrigger `json:"trigger,omitempty"`

	// Idempotency is the host/runtime projection of a v3 Action.idempotency
	// block. When non-nil the kernel's ExecAction keys a stored response by
	// (org, model, action, <payload[KeyField]>) and replays it on repeats,
	// skipping the dispatch. Nil = the action is not replay-guarded. See
	// manifest/v3.ActionIdempotency and dynamic.Service.ExecAction.
	Idempotency *IdempotencyDef `json:"idempotency,omitempty"`

	// Approval is the host/runtime projection of a v3 Action.approval block: a
	// SUPERVISED action. When non-nil (and When is empty or evaluates true), the
	// kernel's ExecAction parks the invocation as a pending ApprovalRequest and
	// answers `approval_required` instead of dispatching; an approver holding
	// one of Roles later triggers the real dispatch. Nil = ordinary action. See
	// manifest/v3.ApprovalPolicy and dynamic approvals.
	Approval *ApprovalDef `json:"approval,omitempty"`

	// Condition is the host projection of the v3 contribution condition: the
	// action is only served to orgs satisfying it. See ConditionDef.
	Condition *ConditionDef `json:"condition,omitempty"`
}

// ActionStepDef is the host/runtime projection of a v3 ActionStep: one wizard
// page (title + optional description + the fields rendered on that page).
type ActionStepDef struct {
	Title       string     `json:"title"`
	Description string     `json:"description,omitempty"`
	Fields      []FieldDef `json:"fields"`
}

// IdempotencyDef is the host/runtime projection of a v3 ActionIdempotency: the
// payload field whose value is the idempotency key. See manifest/v3 for the
// full contract.
type IdempotencyDef struct {
	KeyField string `json:"keyField"`
}

// ActionTrigger declares how an ActionDef is dispatched when invoked from
// the UI. It is union-discriminated by Type and intentionally minimal — the
// goal of this revision is to land the contract so addon authors can declare
// triggers ahead of the kernel learning to honour them.
//
//	Type = "wasm"    — invoke an exported function on the addon's wasm module.
//	                   Export is required and MUST appear in Backend.Exports
//	                   so the wasm host can resolve it at dispatch time. Use
//	                   this for in-process actions that should reuse the
//	                   addon's compiled module (and, when RunInTx=true, the
//	                   request's open DB transaction).
//
//	Type = "webhook" — dispatch via the legacy HTTP webhook (Backend.URL or
//	                   the implicit Hooks map). Export MUST be empty (the
//	                   webhook target is encoded in the URL, not by symbol)
//	                   and RunInTx MUST be false because the network hop
//	                   escapes the request transaction.
//
//	Type = "noop"    — UI-only action. The kernel records the click for
//	                   observability and bridge-side hooks can react to it,
//	                   but no addon code runs and Export / RunInTx must
//	                   stay empty / false.
//
// RunInTx is honoured only by Type=wasm and instructs the kernel to invoke
// the export inside the same DB transaction as the row-level mutation that
// prompted the action. This is what unlocks "stamp this invoice and write
// the linked log entry atomically" without leaking partially-applied state.
type ActionTrigger struct {
	Type    string `json:"type"`             // "wasm" | "webhook" | "noop" | "connector" | "native" | "capability" | "set_fields"
	Export  string `json:"export,omitempty"` // wasm export name; required when Type=wasm or connector
	RunInTx bool   `json:"run_in_tx,omitempty"`
	// Operation is required for native triggers and is dispatched over the
	// authenticated metacore.native/v1 local channel.
	Operation string `json:"operation,omitempty"`
	// Connector names the connector (declared by any installed addon) whose
	// Export the host invokes when Type=="connector" — a cross-addon dispatch:
	// the export runs in the connector-owning addon, org-scoped, so an action can
	// drive a connector it does not own without duplicating its client.
	Connector string `json:"connector,omitempty"`
	// Capability + Input (Type=="capability") require a provider-neutral
	// capability contract instead of a named connector; the host dispatches to
	// the addon installed in the org that provides it. Input maps contract
	// fields to record.<col> | payload.<field> | const:<literal>.
	Capability string            `json:"capability,omitempty"`
	Input      map[string]string `json:"input,omitempty"`

	// ---- Type=="webhook" dispatch config (v3 Handler fields, RFC-01). The tags
	// match modelbase.ActionTrigger so the manifest→host JSON round-trip keeps
	// them. These are DISPATCH config: hosts must not serve them to the browser
	// (modelbase.ActionTrigger.Served keeps only the type).

	// URL is the literal https destination; URLRef ("<connector>.<credential>")
	// and URLSetting (a settings[] key) read the base URL from the org config.
	URL        string `json:"url,omitempty"`
	URLRef     string `json:"url_ref,omitempty"`
	URLSetting string `json:"url_setting,omitempty"`
	// Path is appended to the URLRef/URLSetting base; {record.<col>} and
	// {payload.<field>} placeholders are path-escaped at dispatch.
	Path   string `json:"path,omitempty"`
	Method string `json:"method,omitempty"` // POST (default) | PUT | PATCH | DELETE
	// Signing: metacore-hmac-v1 (secret_ref) or instance-ed25519-v1.
	Signing *v3.HandlerSigning `json:"signing,omitempty"`
	// SendRecord lists the record columns that travel in the body (default: id).
	SendRecord []string `json:"send_record,omitempty"`
	// TimeoutMS is the total budget incl. retries (1000..30000, default 10000);
	// Retries is 0..3 (nil = default 2).
	TimeoutMS int  `json:"timeout_ms,omitempty"`
	Retries   *int `json:"retries,omitempty"`
	// OnSuccess.Set is applied only on a 2xx answer (same contract as Set).
	OnSuccess *v3.HandlerOnSuccess `json:"on_success,omitempty"`

	// Set (Type=="set_fields", RFC-02) maps column -> scalar | null | token
	// ($now, $actor.id, $payload.<f>, $record.<col>). Dispatch config, not served.
	Set map[string]any `json:"set,omitempty"`
}

// CapabilityProviderDef is the host projection of one v3
// provides_capabilities[] entry: the contract key, the provider's own trigger
// (wasm or native) and the provider-side input mapping.
type CapabilityProviderDef struct {
	Key     string            `json:"key"`
	Label   string            `json:"label,omitempty"`
	Trigger *ActionTrigger    `json:"trigger"`
	Input   map[string]string `json:"input,omitempty"`
	// Countries the provider serves (ISO 3166-1 alpha-2); empty = any.
	// Hosts copy it to capability.Provider.Countries.
	Countries []string `json:"countries,omitempty"`
}

// SubscriptionDef is the legacy/host projection of a v3
// contributions.subscriptions[] entry: an event name plus an ActionTrigger
// reused verbatim so the host dispatches wasm/native/connector subscription
// handlers through the exact same invoker as actions (Fase D,
// asteby-platform-continuation-2026-09-10.md §6). Trigger.Type=="webhook" is
// carried for completeness (legacy inbound-webhook subscriptions) but the
// host has no generic outbound-webhook subscription dispatcher today; only
// wasm/native/connector are actually invoked by the reference host (ops).
type SubscriptionDef struct {
	Event   string         `json:"event"`
	Trigger *ActionTrigger `json:"trigger,omitempty"`
	Filter  string         `json:"filter,omitempty"`
}

// FieldDef is an input field used by action forms and model definitions.
type FieldDef struct {
	Name     string      `json:"name"`
	Label    string      `json:"label"`
	Type     string      `json:"type"`
	Required bool        `json:"required,omitempty"`
	Default  interface{} `json:"default,omitempty"`
	Options  []Option    `json:"options,omitempty"`
	Size     int         `json:"size,omitempty"`

	// Key carries the field identifier with the SAME json tag the host
	// (modelbase.FieldDef) and the SDK read. Name (json:"name") is kept for
	// legacy consumers, but the host JSON round-trip keys off "key" — without
	// this the field key arrived empty at the renderer.
	Key string `json:"key,omitempty"`

	// Rich action-field properties forwarded verbatim from manifest/v3
	// ActionField so the declarative modal renders fully (searchable pickers,
	// multi-column line-items with totals/balance) instead of collapsing every
	// field to a plain input. The legacy flat FieldDef intentionally had no slot
	// for these; the SDK reads them off the host-served action metadata, so they
	// must survive the v3 → host conversion. JSON tags match modelbase.FieldDef.
	Widget string `json:"widget,omitempty"`
	Ref    string `json:"ref,omitempty"`
	// Multiple opts a Ref field into the multi-select picker (SDK
	// DynamicMultiSelectField) instead of the default single-value
	// dynamic_select. JSON tag matches modelbase.FieldDef.Multiple.
	Multiple       bool              `json:"multiple,omitempty"`
	Placeholder    string            `json:"placeholder,omitempty"`
	SearchEndpoint string            `json:"searchEndpoint,omitempty"`
	ItemFields     []FieldDef        `json:"item_fields,omitempty"`
	LockRows       bool              `json:"lock_rows,omitempty"`
	Readonly       bool              `json:"readonly,omitempty"`
	Total          bool              `json:"total,omitempty"`
	Balance        *FieldBalanceRule `json:"balance,omitempty"`

	// DependsOn and OptionsConfig forward the v3 dependent-picker declaration
	// (ActionField.depends_on + the `options` object form). DependsOn names the
	// sibling field whose value supplies the cascade filter_value; OptionsConfig
	// carries the dynamic source declaration (source/filter_by/value/label_ref/
	// description) the host projects onto modelbase.FieldDef so the served action
	// spec reaches the SDK and the host's OptionsConfigResolver. JSON tags match
	// modelbase.FieldDef so they survive the host round-trip. Nil/empty = none.
	DependsOn     string             `json:"depends_on,omitempty"`
	OptionsConfig *DynamicOptionsDef `json:"optionsConfig,omitempty"`
	// Scan opts this field/column into camera barcode scan-to-fill (see
	// modelbase.FieldDef.Scan). Forwarded through the host round-trip.
	Scan bool `json:"scan,omitempty"`
	// Searchable forces (true) or disables (false) the searchable combobox of a
	// select field; nil lets the renderer decide by option count (see
	// modelbase.FieldDef.Searchable). Forwarded through the host round-trip.
	Searchable *bool `json:"searchable,omitempty"`

	// OptionsSource forwards the v3 ActionField.options_source (a host-registered
	// dynamic options provider key, e.g. "connector_repos"). It rides the matching
	// modelbase.FieldDef json tag so the key survives the v3 → host conversion and
	// lands on the served action metadata; the host then materialises the
	// value/label list from its provider registry. Empty = static/no options.
	OptionsSource string `json:"options_source,omitempty"`

	// Upload-field properties forwarded verbatim from manifest/v3 ActionField
	// for a field with type "upload". Accept is the file-picker allow-list,
	// MaxSize the byte cap and StoragePath the logical storage prefix. The SDK
	// reads them off the host-served action metadata; matching JSON tags keep
	// them intact through the v3 → host conversion. Ignored on non-upload fields.
	Accept      string `json:"accept,omitempty"`
	MaxSize     int64  `json:"max_size,omitempty"`
	StoragePath string `json:"storage_path,omitempty"`

	// LabelImage/LabelIcon/LabelColor name a column on the REMOTE model a
	// dynamic_select resolves against whose value the SDK renders as a visual
	// beside each option's label (a product thumbnail, a brand icon, a status
	// colour). Forwarded verbatim from manifest/v3 ActionField with matching
	// JSON tags so they survive the v3 → host conversion and reach the SDK off
	// the served action metadata. Ignored on non-reference fields.
	LabelImage string `json:"label_image,omitempty"`
	LabelIcon  string `json:"label_icon,omitempty"`
	LabelColor string `json:"label_color,omitempty"`

	// VisibleWhen carries the v3 conditional-visibility predicate onto the served
	// action FieldDef so the SDK's action-modal renderer shows/hides the field
	// against the live form values. Nil = always visible. Pure UI metadata.
	VisibleWhen *VisibleWhenDef `json:"visible_when,omitempty"`

	// Validation is the structured write-time constraint the kernel enforces
	// on action payloads (and the SDK pre-flights). JSON tag matches the v3
	// ActionField / served modelbase field so regex/min/max/custom survive the
	// host round-trip. Nil = no extra rules (required still applies).
	Validation *ValidationRule `json:"validation,omitempty"`

	// OptionFilter forwards the v3 ActionField.option_filter so the SDK hides
	// ineligible options of this field's relation / dynamic picker. JSON tag
	// matches modelbase.FieldDef.OptionFilter. Empty = every option is listed.
	OptionFilter v3.OptionFilter `json:"option_filter,omitempty"`
	// OptionFitment forwards the v3 ActionField.option_fitment (see Column).
	OptionFitment *v3.OptionFitment `json:"option_fitment,omitempty"`

	// DefaultFromRecord forwards the v3 ActionField.default_from_record (a
	// column name, or a list whose first non-empty value wins) so the SDK seeds
	// the field from the record the action was opened on. JSON tag matches
	// modelbase.FieldDef.DefaultFromRecord. Nil = no record seeding.
	DefaultFromRecord any `json:"default_from_record,omitempty"`
}

// FieldBalanceRule mirrors manifest/v3 FieldBalanceRule with identical JSON
// tags so it round-trips through the host's action metadata untouched.
type FieldBalanceRule struct {
	DebitColumn    string `json:"debit_column"`
	CreditColumn   string `json:"credit_column"`
	Message        string `json:"message,omitempty"`
	RequireNonzero *bool  `json:"require_nonzero,omitempty"`
}

// DynamicOptionsDef is the legacy carrier for the v3 `options` OBJECT form (a
// dependent-picker source declaration). It rides ColumnDef/FieldDef so the
// {source, filter_by, value, label_ref, description} block survives the v3 →
// host conversion and lands on the served modelbase.FieldOptionsConfig the host
// reads to build the kernel's OptionsConfigResolver entry. JSON tags match both
// modelbase.FieldOptionsConfig and the v3 contract so it round-trips intact.
type DynamicOptionsDef struct {
	// Type is always "dynamic" for this carrier (the object form is the dynamic
	// source declaration). It rides so the JSON round-trip onto
	// modelbase.FieldOptionsConfig.Type lands "dynamic" and the kernel's
	// Service.Options takes the query branch without the host re-stamping it.
	Type        string `json:"type,omitempty"`
	Source      string `json:"source,omitempty"`
	FilterBy    string `json:"filter_by,omitempty"`
	Value       string `json:"value,omitempty"`
	Label       string `json:"label,omitempty"`
	LabelRef    string `json:"label_ref,omitempty"`
	Description string `json:"description,omitempty"`
	// ExtraColumns are additional Source columns /options returns on every
	// option (sibling keys of id/value/label) for the field's option_filter.
	// Lands on modelbase.FieldOptionsConfig.ExtraColumns.
	ExtraColumns []string `json:"extra_columns,omitempty"`
}

// HookDef is one declared lifecycle hook entry. The kernel dispatches
// every entry under a given LifecycleHooks key in Priority-ascending order
// when the matching event fires.
//
//   - Event mirrors the map key for self-documenting manifests. When set
//     it MUST match the key (Validate rejects mismatches); when empty the
//     map key is authoritative.
//   - Target is the dispatch destination (wasm export, webhook URL, or
//     reserved prompt). Required.
//   - Priority orders multiple hooks bound to the same event — lower
//     numbers fire first. Default 0.
//   - Async detaches the dispatch onto a goroutine. Allowed only on
//     after_*-family events because before-events and lifecycle
//     transitions must block on the result to honour a veto.
type HookDef struct {
	Event    string     `json:"event"`
	Target   HookTarget `json:"target"`
	Priority int        `json:"priority,omitempty"`
	Async    bool       `json:"async,omitempty"`
}

// HookTarget describes where a lifecycle hook dispatches to.
//
//	Type = "wasm"    — invoke the exported function `Function` on the
//	                   addon's compiled wasm module. The function MUST
//	                   appear in Backend.Exports.
//	Type = "compiled" — invoke the Go export `Function` of a compiled-in module
//	                   (Host.LoadNative); same seam as "wasm", but no wasm
//	                   backend and no Backend.Exports entry is required.
//	Type = "webhook" — POST the event payload to URL (HMAC-signed via
//	                   the host's webhook dispatcher).
//	Type = "prompt"  — reserved for a future LLM dispatcher; validates
//	                   but currently runs as a no-op unless the host
//	                   registers a custom prompt dispatcher.
type HookTarget struct {
	Type     string `json:"type"`
	URL      string `json:"url,omitempty"`
	Function string `json:"function,omitempty"`
	Prompt   string `json:"prompt,omitempty"`
}

// ModelExtension adds fields/actions/hooks to an existing core model.
type ModelExtension struct {
	Model   string      `json:"model"`
	Columns []ColumnDef `json:"columns,omitempty"`
	Actions []ActionDef `json:"actions,omitempty"`
}

// SearchKeyDef is a normalized search key: a sequence of literal and column
// parts. Normalized keys keep only the column values, uppercased and without
// anything that is not a letter or a digit ("205/55R16" is stored as
// "2055516"), so a search typed with any separator matches once the typed text
// gets the same treatment. Exact keys keep the literals as composed.
type SearchKeyDef struct {
	Parts []SearchKeyPart `json:"parts"`
	// Match is "normalized" (default), "normalized_prefix" or "exact".
	Match string `json:"match,omitempty"`
}

// SearchKeyPart is either a Literal or a Column (with its declared Type, so
// the DDL plane can render numbers without trailing zeros).
type SearchKeyPart struct {
	Literal string `json:"literal,omitempty"`
	Column  string `json:"column,omitempty"`
	Type    string `json:"type,omitempty"`
}

// ModelDefinition declares a new table the addon installs. The host creates
// it in the addon's isolated schema (addon_{key}.{table}).
type ModelDefinition struct {
	TableName string `json:"table_name"`
	ModelKey  string `json:"model_key"`
	Label     string `json:"label"`
	// Extends carries v3 Model.extends ("<addon_key>.<ModelKey>"): this table is
	// the 1:1 extension of that model. The DDL plane emits `id` WITHOUT a default
	// (it is the target row's id) and, when the host resolves where the target
	// table lives, a FOREIGN KEY to it with ON DELETE CASCADE. Empty = an
	// ordinary model.
	// Aliases carries v3 Model.aliases: extra slugs that resolve to this model
	// (see the modelalias package). Empty = key and table only.
	Aliases []string `json:"aliases,omitempty"`
	Extends string   `json:"extends,omitempty"`
	// Scope carries v3 Model.scope (merchant | market | shared | group): the organizational boundary the model lives behind
	// (RFC 0006). Empty = undeclared. The host's data scope reads it; the kernel only validated it.
	Scope             string      `json:"scope,omitempty"`
	TranslationFields []string    `json:"translation_fields,omitempty"`
	OrgScoped         bool        `json:"org_scoped,omitempty"`
	SoftDelete        bool        `json:"soft_delete,omitempty"`
	Columns           []ColumnDef `json:"columns"`
	// DisplayColumns are the kernel-managed columns (id, created_at, updated_at)
	// the manifest opted into showing in the list table (v3 Column.show_in_table). They
	// are NOT part of Columns, so DDL, validation and forms never see them; only
	// the derived table metadata (dynamic.DeriveTableColumns) appends them.
	DisplayColumns []ColumnDef `json:"display_columns,omitempty"`
	// Indices carries the v3 model's PARTIAL indices (those with a Where) and
	// its COMPOSITE indices (unique or not, without a Where). Plain
	// single-column indices keep riding ColumnDef.Index/Unique; the
	// transactional DDL plane only emits the entries with a Where. Composite
	// non-unique entries are built only by dynamic.EnsureDeclaredIndexes
	// (CREATE INDEX CONCURRENTLY, outside any transaction).
	Indices []IndexDef `json:"indices,omitempty"`
	// AttributeClasses carries v3 Model.attribute_classes (extension tables
	// only): named sets of the table's columns a category can be assigned.
	AttributeClasses []AttributeClassDef `json:"attribute_classes,omitempty"`
	// Relations declares model-to-model edges the kernel uses to derive
	// joins, eager loading, REST sub-resources and SDK metadata. The slice
	// is optional — addons that only expose flat tables can omit it and
	// keep the legacy behaviour. See RelationDef for the supported shapes.
	Relations []RelationDef `json:"relations,omitempty"`
	Table     interface{}   `json:"table,omitempty"` // UI table spec (opaque)
	Modal     interface{}   `json:"modal,omitempty"` // UI modal spec (opaque)

	// Seed declares default data the installer inserts on install, idempotent
	// by a natural key column (Seed.Key). The host (ops executor) reads
	// def.Seed to perform the seeding after migrations. Optional — flat models
	// without seed data leave it nil and keep the legacy behaviour.
	Seed *SeedDef `json:"seed,omitempty"`

	// Formulas declare columns whose value the kernel computes from a pure
	// arithmetic expression over the SAME row's other columns, evaluated
	// before every create/update write (Tier-2 of the declarative compute
	// engine). Optional. See Formula and dynamic.RegisterComputeHooks.
	Formulas []Formula `json:"formulas,omitempty"`

	// StageField / Stages / Transitions / OnTransition are the host-side
	// projection of a v3 model's stage machine (see manifest/v3.Model). The
	// dynamic engine reads them to derive the `status` display of StageField, to
	// validate stage moves on Update, and to fire OnTransition hooks. Empty
	// StageField/Stages = no stage machine (the legacy, unrestricted behaviour).
	StageField string `json:"stageField,omitempty"`
	// StageCheck carries v3 Model.stage_check (see there).
	StageCheck   bool                `json:"stageCheck,omitempty"`
	Stages       []StageDef          `json:"stages,omitempty"`
	Transitions  []TransitionDef     `json:"transitions,omitempty"`
	OnTransition []TransitionHookDef `json:"onTransition,omitempty"`

	// Sequences carries the v3 Model.sequences (atomic per-org/branch folio
	// counters) through the v3 → host conversion so the dynamic engine can stamp
	// auto-folios on create and the wasm sequence_next import can resolve them.
	// See manifest/v3.Sequence. Empty = the model has no folios.
	Sequences []SequenceDef `json:"sequences,omitempty"`

	// RuleGuards are the pre-write guards projected from the addon's
	// contributions.rules[] with then.kind request_approval that target this
	// model (P5). Same evaluation as column Constraints (Invert = true);
	// dynamic.BuildModelConstraints folds them in.
	RuleGuards []ConstraintDef `json:"ruleGuards,omitempty"`

	// Snapshots carries the v3 Model.snapshots (columns copied from a related row
	// at create) through the v3 → host conversion. See manifest/v3.Snapshot.
	Snapshots []SnapshotDef `json:"snapshots,omitempty"`

	// Locking is the host/runtime projection of a v3 Model.locking. "row" makes
	// dynamic.Service.Update take a SELECT … FOR UPDATE lock on the target row
	// inside a transaction before evaluating column Constraints, so a concurrent
	// increment-then-check guard is race-free. Empty = no extra locking. See
	// manifest/v3.Model and dynamic constraint evaluation.
	Locking string `json:"locking,omitempty"`

	// ReasonRequired is the host/runtime projection of v3 Model.reason_required
	// (PER-4): the dynamic engine refuses a delete / the listed actions unless
	// the request carries a reason (dynamic.ReasonPolicyResolver). Nil = none.
	ReasonRequired *ReasonRequiredDef `json:"reason_required,omitempty"`
	// Ingest is the projection of v3 Model.ingest (RFC-04): the model is the
	// target of a signed idempotent upsert sink (webhooks[].do "upsert:<Model>").
	// Nil = no sink.
	Ingest *v3.IngestSpec `json:"ingest,omitempty"`
	// AppendOnly is the host/runtime projection of v3 Model.append_only: the
	// model is an append-only ledger and every UPDATE/DELETE on it is refused
	// (dynamic.Service and the wasm data_mutate / data_batch imports).
	AppendOnly bool `json:"append_only,omitempty"`
	// View is the host/runtime projection of v3 Model.view: the SELECT backing a
	// read-only, view-backed model. Empty = an ordinary table.
	View string `json:"view,omitempty"`
	// RowConditions is the host/runtime projection of v3 Model.row_conditions:
	// per-row data gates on the generic UPDATE and DELETE, enforced by
	// dynamic.Service through Config.RowConditionResolver.
	RowConditions *v3.RowConditions `json:"row_conditions,omitempty"`

	// NoAudit is the host/runtime projection of v3 Model `audit: false`: the
	// model opts out of the kernel audit-column standard (who-columns and the
	// deleted_at tombstone) and keeps only created_at/updated_at. The zero value
	// (false) is the standard: every model gets the six audit columns. See
	// dynamic.AuditColumns and docs/audit-columns.md.
	NoAudit bool `json:"no_audit,omitempty"`

	// Rules is the host/runtime projection of v3 Model.rules: cross-record
	// guards over the parent row referenced by FK, evaluated inside the write
	// transaction (dynamic.EvalCrossRecordRules). Empty = none.
	Rules []CrossRuleDef `json:"rules,omitempty"`

	// FormLayout carries the v3 Model.form_layout (create/edit form grouping —
	// collapsible sections or a step wizard) through the v3 → host conversion so
	// the host can project it onto the served form metadata. Columns bind to a
	// section/step via ColumnDef.Section. Pure UI metadata; the DDL/write planes
	// ignore it. Nil = a flat form (legacy). See manifest/v3.FormLayout.
	FormLayout *FormLayoutDef `json:"form_layout,omitempty"`

	// DocumentForms carries the v3 Model.document_forms (guided per-document-type
	// create flow) through the v3 → host conversion so the host can serve it as
	// TableMetadata.document_forms (see dynamic.DeriveDocumentForms). Pure UI
	// metadata; the DDL/write planes ignore it. Nil = the generic create modal.
	DocumentForms *DocumentFormsDef `json:"document_forms,omitempty"`

	// OptionDisplay carries the v3 Model.option_display (how the model's rows
	// read as picker options) so the host can hand it to dynamic.Service via
	// Config.OptionDisplayResolver. Pure UI metadata. Nil = plain options.
	OptionDisplay *v3.OptionDisplay `json:"option_display,omitempty"`
	// Detail carries v3 Model.detail verbatim: the record detail page panels
	// (map, timeline, chart, relation, stats, custom) the host serves with the
	// model's table metadata. Pure UI metadata. Nil = the default detail page.
	Detail *v3.ModelDetail `json:"detail,omitempty"`

	// TitleField / SubtitleField carry v3 Model.title_field / subtitle_field
	// (pure UI): the columns that head a record in detail and card views.
	TitleField    string `json:"title_field,omitempty"`
	SubtitleField string `json:"subtitle_field,omitempty"`
	// CurrencyField carries v3 Model.currency_field: the text column holding
	// the ISO currency of each row's money values. See dynamic.ModelCurrencyField.
	CurrencyField string `json:"currency_field,omitempty"`
	// OptionMetrics are the option_metrics[] of this addon that AGGREGATE this
	// model (Metric.Model == ModelKey), copied here so a host persisting only
	// model definitions keeps them. The same entries are in
	// Manifest.OptionMetrics.
	OptionMetrics []OptionMetricDef `json:"option_metrics,omitempty"`

	// Import carries the v3 Model.import (spreadsheet-import template) through
	// the v3 → host conversion, so an addon-owned model declares its import
	// columns the same way a compiled Go model does via
	// modelbase.HasImportSpec. Nil = the kernel derives the spec from the
	// model's own columns. See manifest/v3.ImportSpec.
	Import *ImportSpecDef `json:"import,omitempty"`
}

// ImportSpecDef is the legacy carrier for the v3 `import` block: the
// spreadsheet-import template of an addon-owned model. It rides the
// ModelDefinition so the declaration survives the v3 → host conversion and
// lands on the served metadata as a modelbase.ImportSpec — the same shape a
// compiled Go model produces via modelbase.HasImportSpec, so both kinds of
// model feed one import engine. JSON tags match the served host contract.
type ImportSpecDef struct {
	Columns      []ImportColumnDef `json:"columns"`
	MaxRows      int               `json:"maxRows,omitempty"`
	SheetName    string            `json:"sheetName,omitempty"`
	Instructions []string          `json:"instructions,omitempty"`
}

// ImportColumnDef is the legacy carrier for one v3 ImportColumn.
type ImportColumnDef struct {
	Key       string   `json:"key"`
	Header    string   `json:"header"`
	Aliases   []string `json:"aliases,omitempty"`
	Required  bool     `json:"required,omitempty"`
	Type      string   `json:"type,omitempty"`
	Example   string   `json:"example,omitempty"`
	Hint      string   `json:"hint,omitempty"`
	Generator string   `json:"generator,omitempty"`
	Transform string   `json:"transform,omitempty"`
}

// DocumentFormsDef is the legacy carrier for the v3 DocumentForms block. JSON
// tags match the v3 contract and modelbase.DocumentForms so it round-trips onto
// the served table metadata.
type DocumentFormsDef struct {
	TypeField  string                `json:"type_field,omitempty"`
	LinesField string                `json:"lines_field,omitempty"`
	Types      []DocumentFormTypeDef `json:"types"`
}

// DocumentFormTypeDef is the legacy carrier for one v3 DocumentFormType. Its
// Fields are FieldDef (the action-field carrier), so the whole field vocabulary
// of an action modal is available per document type.
type DocumentFormTypeDef struct {
	Key         string         `json:"key"`
	Label       string         `json:"label"`
	Description string         `json:"description,omitempty"`
	Icon        string         `json:"icon,omitempty"`
	Value       string         `json:"value,omitempty"`
	Fields      []FieldDef     `json:"fields"`
	Defaults    map[string]any `json:"defaults,omitempty"`
	// Lines is the line-items step (nil = none; an option-less step serializes
	// as `true`).
	Lines       *v3.DocumentFormLines `json:"lines,omitempty"`
	Endpoint    string                `json:"endpoint,omitempty"`
	SubmitLabel string                `json:"submit_label,omitempty"`

	// DocumentEditor block (layout/party/sources/preview/submit_action) rides
	// through with the v3 shapes so it reaches modelbase.DocumentFormType.
	Layout       string                  `json:"layout,omitempty"`
	Party        *v3.DocumentFormParty   `json:"party,omitempty"`
	Sources      []v3.DocumentFormSource `json:"sources,omitempty"`
	Preview      *v3.DocumentFormPreview `json:"preview,omitempty"`
	SubmitAction string                  `json:"submit_action,omitempty"`
	// CreateModel delegates the type's creation to another model's create flow
	// (v3 DocumentFormType.CreateModel).
	CreateModel string `json:"create_model,omitempty"`
}

// FormLayoutDef is the legacy carrier for the v3 FormLayout block. It rides the
// ModelDefinition so the {mode, sections} grouping survives the v3 → host
// conversion and lands on the served form metadata the SDK reads. JSON tags
// match the v3 + host contract so it round-trips byte-for-byte.
type FormLayoutDef struct {
	Mode     string           `json:"mode"`
	Sections []FormSectionDef `json:"sections"`
}

// FormSectionDef is the legacy carrier for one v3 FormSection (a collapsible
// section or a wizard step). Title/Description may be a literal or an i18n key.
type FormSectionDef struct {
	Key         string          `json:"key"`
	Title       string          `json:"title,omitempty"`
	Description string          `json:"description,omitempty"`
	Collapsed   bool            `json:"collapsed,omitempty"`
	VisibleWhen *VisibleWhenDef `json:"visible_when,omitempty"`
	// Assist is the AI-assisted step declaration (v3 FormSection.Assist),
	// carried through to the served form_layout.
	Assist *FormAssistDef `json:"assist,omitempty"`
}

// FormAssistDef mirrors v3.FormAssist on the host/runtime side.
type FormAssistDef struct {
	Provider    string   `json:"provider"`
	Label       string   `json:"label,omitempty"`
	Description string   `json:"description,omitempty"`
	Input       []string `json:"input,omitempty"`
	Output      []string `json:"output,omitempty"`
	Trigger     string   `json:"trigger,omitempty"`
}

// StageDef is the host/runtime projection of a v3 Stage. See manifest/v3.Stage
// for the full contract.
type StageDef struct {
	Key     string `json:"key"`
	Label   string `json:"label,omitempty"`
	Color   string `json:"color,omitempty"`
	Order   int    `json:"order,omitempty"`
	IsFinal bool   `json:"isFinal,omitempty"`
	// Locked: a record in this stage is read-only (v3 Stage.Locked).
	Locked bool `json:"locked,omitempty"`
	// EditableWhenLocked: columns that stay writable in a Locked stage
	// (v3 Stage.EditableWhenLocked).
	EditableWhenLocked []string `json:"editableWhenLocked,omitempty"`
}

// TransitionDef is the host/runtime projection of a v3 Transition: one allowed
// (from → to) stage move plus its optional policy (see manifest/v3.Transition).
type TransitionDef struct {
	From  string   `json:"from"`
	To    string   `json:"to"`
	Guard string   `json:"guard,omitempty"`
	Roles []string `json:"roles,omitempty"`
	// Permission is a capability that also authorizes the move (v3 Transition.permission).
	Permission     string         `json:"permission,omitempty"`
	RequiresFields []string       `json:"requiresFields,omitempty"`
	Approval       *ApprovalDef   `json:"approval,omitempty"`
	Reopen         bool           `json:"reopen,omitempty"`
	SLA            *TransitionSLA `json:"sla,omitempty"`
}

// TransitionSLA is the host projection of v3 TransitionSLA (informational).
type TransitionSLA struct {
	Hours    int    `json:"hours"`
	OnBreach string `json:"onBreach,omitempty"`
}

// TransitionHookDef is the host/runtime projection of a v3 TransitionHook. Set
// assigns fields on the transitioning row itself (scalar = direct assignment;
// "+tag"/"-tag" on a json column = idempotent append/remove) and is applied
// before the row is persisted. Do references the dispatchable handler
// (`wasm:`/`webhook:`/`compiled:`); Required makes a dispatch failure roll back
// the transition. A hook carries Set, Do, or both. See manifest/v3.TransitionHook.
type TransitionHookDef struct {
	From     string         `json:"from"`
	To       string         `json:"to"`
	Set      map[string]any `json:"set,omitempty"`
	Do       string         `json:"do,omitempty"`
	Required bool           `json:"required,omitempty"`
}

// Formula declares a column on the owning model whose value the kernel
// computes from a pure arithmetic expression over the SAME row's other
// columns, evaluated before every create/update DB write (Tier-2 of the
// declarative compute engine). See manifest/v3.Formula for the full contract;
// this is the legacy/runtime projection the installer and dynamic engine read.
//
// SECURITY: Expr is parsed with a strict allowlist (identifiers resolving to
// real columns, decimal numbers, + - * / and parentheses only); anything else
// is rejected at validation time.
type Formula struct {
	Target string `json:"target"`
	Expr   string `json:"expr,omitempty"`
	// Tier selects the compute engine: 0/2 = arithmetic Tier-2 over Expr (the
	// default); 3 = a wasm handler (Handler) computes the value. See
	// manifest/v3.Formula.
	Tier int `json:"tier,omitempty"`
	// Handler is the Tier-3 backend, "wasm:<export>" or "compiled:<fn>". Set only when Tier is 3.
	Handler string `json:"handler,omitempty"`
}

// SnapshotDef is the host/runtime projection of a v3 Model.Snapshot.
type SnapshotDef struct {
	From   string            `json:"from"`
	Fields map[string]string `json:"fields"`
}

// GrantDef is the host/runtime projection of a v3 Column.Grant.
type GrantDef struct {
	Policy     string            `json:"policy"`
	Sets       string            `json:"sets"`
	ContextEq  map[string]string `json:"contextEq,omitempty"`
	ContextGte map[string]string `json:"contextGte,omitempty"`
}

// SequenceDef is the host/runtime projection of a v3 Model.Sequence: an atomic
// folio counter the kernel maintains per org (or branch). See manifest/v3.Sequence.
type SequenceDef struct {
	Key         string `json:"key"`
	Scope       string `json:"scope,omitempty"`
	ScopeColumn string `json:"scopeColumn,omitempty"`
	Period      string `json:"period,omitempty"`
	Gapless     bool   `json:"gapless,omitempty"`
	AssignOn    string `json:"assignOn,omitempty"`
	Format      string `json:"format"`
}

// ConstraintDef is the host/runtime projection of a v3 Column.Constraint: a
// boolean guard predicate the dynamic engine evaluates inside the create/update
// transaction. See manifest/v3.Constraint for the full contract and the
// security note on Expr.
type ConstraintDef struct {
	Expr     string `json:"expr"`
	ErrorKey string `json:"errorKey"`
	// OnViolation is the host/runtime projection of v3 Constraint.on_violation:
	// ""/"reject" aborts the write (422 + ErrorKey); "request_approval" parks
	// the mutation as a pending ApprovalRequest instead (see dynamic approvals).
	OnViolation string `json:"onViolation,omitempty"`
	// Approval carries the v3 Constraint.approval policy (who may approve, reason
	// / expiry / label). Only meaningful with OnViolation == "request_approval".
	Approval *ApprovalDef `json:"approval,omitempty"`
	// Invert flips the polarity: the predicate states what TRIGGERS the guard
	// (a v3 contributions.rules[] `when` with then.kind request_approval), so
	// the write is flagged when Expr is TRUE. Constraints leave it false (Expr
	// states what must hold).
	Invert bool `json:"invert,omitempty"`
	// EnabledSetting (+ AddonKey, the owning addon) makes the guard opt-in per
	// org: it is evaluated only while the addon's boolean setting of that key
	// is true for the org, resolved through dynamic.Config.SettingResolver.
	// Projected from contributions.rules[].enabled_setting. Empty = always on.
	EnabledSetting string `json:"enabledSetting,omitempty"`
	AddonKey       string `json:"addonKey,omitempty"`
}

// RequestsApproval reports whether a false predicate must open an approval
// request (on_violation: request_approval with an approval policy) instead of
// rejecting the write outright.
func (c ConstraintDef) RequestsApproval() bool {
	return c.OnViolation == "request_approval" && c.Approval != nil
}

// ApprovalDef is the host/runtime projection of a v3 ApprovalPolicy: the org
// roles that may approve a pending mutation, whether a reason is mandatory, an
// optional expiry and an inbox label. When is the action-only conditional
// predicate (approval required only when it evaluates true). See
// manifest/v3.ApprovalPolicy for the full contract.
type ApprovalDef struct {
	Roles          []string `json:"roles"`
	ReasonRequired bool     `json:"reasonRequired,omitempty"`
	ExpiresHours   int      `json:"expiresHours,omitempty"`
	Label          string   `json:"label,omitempty"`
	When           string   `json:"when,omitempty"`
}

// Rollup declares a PARENT column the kernel maintains as an aggregate
// (sum/count/avg/min/max) over a relation's child rows (Tier-1 of the
// declarative compute engine). See manifest/v3.Rollup for the full contract;
// this is the legacy/runtime projection the dynamic engine reads.
//
// Either From (a single child column) or Expr (a child arithmetic expression)
// supplies the aggregated value; fn=count ignores both. Exactly one of
// From/Expr may be set (count may omit both).
//
// SECURITY: Expr goes raw into aggregate SQL — parsed with the same strict
// arithmetic allowlist as Formula.Expr and every identifier double-quoted.
type Rollup struct {
	Target string `json:"target"`
	Fn     string `json:"fn,omitempty"`
	From   string `json:"from,omitempty"`
	Expr   string `json:"expr,omitempty"`
}

// SeedDef is the host-side projection of a v3 model's seed block. The installer
// inserts each row in Rows on install, treating Key as the natural key for
// idempotency: a row is only inserted when no existing row (scoped to the
// installing org) already carries that Key value; soft-deleted rows count as
// existing, so a seeded row the user deleted is never resurrected (see
// docs/seed-contract.md). Key names a declared column
// on the owning ModelDefinition; each Row is an object of column name → value.
type SeedDef struct {
	// Key is the column used for idempotency (the natural key the installer
	// matches on to decide whether a row already exists).
	Key string `json:"key"`
	// Rows are the default records, each an object of column name → value.
	Rows []map[string]any `json:"rows"`
	// OnlyIfEmpty: seed the model only when the org has no rows at all in its
	// table (live or soft-deleted). Zero value = legacy behaviour. See
	// docs/seed-contract.md.
	OnlyIfEmpty bool `json:"only_if_empty,omitempty"`
}

// RelationDef declares an inter-model relationship rooted at the owning
// ModelDefinition. The kernel uses it to derive joins, eager-loading
// hints, REST sub-resources and the metadata exposed to the TS SDK. Only
// the two shapes below are supported in this revision; richer cardinalities
// (one_to_one, polymorphic) can be added later without breaking existing
// manifests because RelationDef.Kind is a discriminator.
//
//	Kind = "one_to_many"  — the owning model has many rows on Through.
//	                        ForeignKey is the column on Through that points
//	                        back at the owner. References is the owner
//	                        column the FK targets (defaults to "id").
//	                        Pivot MUST be empty.
//
//	Kind = "many_to_many" — Pivot is a join table between owner and Through.
//	                        ForeignKey is the column on Pivot pointing at
//	                        the owner. References is the column on the
//	                        owner the pivot row holds (defaults to "id").
//	                        Through and Pivot are both required.
//
// Field shapes are the same identifier rules as ColumnDef.Name and
// ModelDefinition.TableName so the same regexes can validate them.
//
// Consumers (dynamic schema, modelbase metadata, the TS SDK) are NOT
// updated in this revision — the types only land in the manifest contract
// so addon authors can declare relations ahead of the kernel learning to
// honour them. Follow-up PRs wire each consumer up incrementally.
type RelationDef struct {
	// Name is a stable identifier for the relation, scoped to the owning
	// ModelDefinition. Lowercase snake_case, e.g. "tickets" or "tags".
	// It is what the SDK and REST sub-resources address the relation by,
	// so two relations on the same model cannot share a Name. Required.
	Name string `json:"name"`

	// Kind discriminates the relation shape: "one_to_many" | "many_to_many".
	Kind string `json:"kind"`

	// Through is the target model/table the relation points at. For
	// one_to_many it is where the foreign key column lives; for
	// many_to_many it is the model joined via Pivot. Required.
	Through string `json:"through"`

	// ForeignKey is the column carrying the relationship.
	//   one_to_many : column on Through pointing back at the owner.
	//   many_to_many: column on Pivot pointing at the owner.
	// Required in both shapes.
	ForeignKey string `json:"foreign_key"`

	// References is the owner column the ForeignKey targets. Empty means
	// "id" — the conventional primary key — so the common case stays
	// terse. Validated as a column identifier when set.
	References string `json:"references,omitempty"`

	// Pivot is the join table for many_to_many relations. It MUST be
	// empty for one_to_many (otherwise the relation shape is ambiguous)
	// and required for many_to_many. The pivot table is expected to
	// live in the addon schema; the kernel only needs the name here.
	Pivot string `json:"pivot,omitempty"`

	// Scope is a static equality filter applied to the child query, the
	// mechanism that makes POLYMORPHIC children addressable: a shared
	// Attachment/Address/Note table carries an `owner_model` discriminator,
	// so a Customer's attachments relation declares Scope
	// {"owner_model":"Customer"} alongside ForeignKey "owner_id". Empty =
	// no extra filter (the common, non-polymorphic case).
	Scope map[string]string `json:"scope,omitempty"`

	// Label is an optional i18n key / human label for the related-records
	// panel the SDK renders on a detail page. Empty falls back to Name.
	Label string `json:"label,omitempty"`

	// Readonly declares that the related-records panel must not allow
	// creating/editing/deleting child rows. Used for relations pointing at an
	// append-only ledger (e.g. an inventory kardex). Optional; defaults false.
	Readonly bool `json:"readonly,omitempty"`

	// Embed declares that this relation is a COMPOSITION (a document's LINES),
	// so the record modal renders its children inline as a sub-table. Opt-in:
	// the modal embeds ONLY relations that declare it, which keeps opening a
	// parent from dragging an entire independently-managed collection (stock
	// movements, transfers) into the form. Mirrors v3 ModelRelation.embed.
	// Optional; defaults false. Pure UI metadata.
	Embed bool `json:"embed,omitempty"`

	// CreateInline declares that the child rows of this relation are captured
	// together with the parent: Service.Create accepts them under
	// `_children.<Name>` and writes parent + children in one call (see
	// docs/inline-relations.md). Requires Kind one_to_many, Embed true and not
	// Readonly. Optional; defaults false. Mirrors v3 ModelRelation.create_inline.
	CreateInline bool `json:"create_inline,omitempty"`

	// Min is the minimum number of child rows a create must carry under
	// `_children.<Name>`. Only with CreateInline; >= 0. Enforced only when the
	// create sends `_children` (a plain create without it is unchanged).
	Min int `json:"min,omitempty"`

	// Addon is the key of the addon that OWNS the child model (Through) when it
	// is not this manifest's own: a create_inline relation then writes rows of
	// another addon's model (Product → PriceListItem of customers) in the same
	// all-or-nothing create. Empty = the child model is of this manifest
	// (unchanged). Mirrors v3 ModelRelation.addon.
	Addon string `json:"addon,omitempty"`

	// Widget names a registered frontend relation widget that renders this
	// relation instead of the default inline sub-table. Pure UI metadata; empty
	// = the default. Mirrors v3 ModelRelation.widget.
	Widget string `json:"widget,omitempty"`

	// Rollups declare PARENT columns the kernel maintains as aggregates over
	// this relation's child rows (Tier-1 of the declarative compute engine).
	// On every child create/update/delete the dynamic engine recomputes each
	// rollup target on the affected parent. Optional; only meaningful for
	// one_to_many. See Rollup.
	Rollups []Rollup `json:"rollups,omitempty"`

	// Summary declares a virtual list column of the owner that summarizes this
	// relation's child rows (see v3.RelationSummary for the contract). Mirrors
	// v3 ModelRelation.summary; the same value, not a copy. Optional; only
	// meaningful for one_to_many.
	Summary *v3.RelationSummary `json:"summary,omitempty"`
}

// IndexDef is a declared index on an addon-installed table. The DDL plane emits
// only entries with a Where (partial indices); everything else is expressed by
// the column-level Index/Unique flags and the entry is informational.
type IndexDef struct {
	Name    string   `json:"name,omitempty"`
	Columns []string `json:"columns"`
	Unique  bool     `json:"unique,omitempty"`
	Method  string   `json:"method,omitempty"`
	// Where is the partial-index predicate (see v3.ParseIndexWhere).
	Where string `json:"where,omitempty"`
}

// ColumnDef is a column on an addon-installed table.
//
// Beyond the DDL plane (Name, Type, Size, Required, Index, Unique, Default,
// Ref) the struct also carries metadata for the kernel to derive UI hints,
// search endpoints and server-side validation from a single source of truth.
// Every metadata field is optional — zero values keep the legacy behaviour
// (column is visible everywhere, not searchable, no validation, widget
// inferred from Type), so addons authored against older kernels keep working.
type ColumnDef struct {
	Name     string `json:"name"`
	Type     string `json:"type"` // string, uuid, int, bigint, decimal, bool, timestamp, jsonb, text
	Size     int    `json:"size,omitempty"`
	Required bool   `json:"required,omitempty"`
	Index    bool   `json:"index,omitempty"`
	Unique   bool   `json:"unique,omitempty"`
	// Default accepts string ("'pending'", "now()"), number (42), or bool
	// literals from JSON. They are coerced to a DDL-safe string at install.
	Default any    `json:"default,omitempty"`
	Ref     string `json:"ref,omitempty"` // foreign key target: "orders" or "addon_tickets.comments"
	// Multiple carries the v3 Column.multiple flag through the v3 → host
	// conversion onto modelbase.ColumnDef/FieldDef.Multiple, opting a Ref
	// column into the multi-select picker (SDK DynamicMultiSelectField) —
	// the value round-trips as a plain JSON array of target ids. Only
	// meaningful alongside Ref; pure UI metadata, ignored by the DDL plane.
	Multiple bool `json:"multiple,omitempty"`

	// Options is a STATIC select choice list for the column. It rides the
	// legacy ColumnDef as a carrier for the v3 Column.Options so a declared
	// enum survives the v3 → host conversion and lands on the served
	// modelbase.ColumnDef.Options / modelbase.FieldDef.Options — the SDK then
	// renders a plain select in the native create/edit form. Ref (above) is the
	// relation-picker twin (dynamic_select). Both are pure UI metadata; the DDL
	// plane ignores them. The Icon/Color/Image hints on each Option forward the
	// v3 FieldOption visuals so a status/brand list renders richly.
	Options []Option `json:"options,omitempty"`

	// OptionsSource names a DYNAMIC options provider (e.g. "registered_models",
	// "installed_addons") the HOST resolves at metadata-serve time instead of a
	// hardcoded Options list. It rides the legacy ColumnDef as a carrier for the
	// v3 Column.options_source so the key survives the v3 → host conversion and
	// lands on the served modelbase.ColumnDef.OptionsSource /
	// modelbase.FieldDef.OptionsSource — the host then materialises the
	// localized value/label list onto the served Options. The kernel implements
	// no providers (open enum, host-registered); an unknown key yields no
	// options. Pure UI metadata; the DDL plane ignores it.
	OptionsSource string `json:"options_source,omitempty"`

	// Generated carries the v3 Column.generated expression through the v3 → host
	// conversion so the DDL builder (dynamic.schema) can emit the column as
	// `GENERATED ALWAYS AS (<expr>) STORED`. A pure arithmetic expression over
	// sibling columns, validated with the strict computeexpr allowlist and
	// incompatible with Default/Required. Empty = ordinary column.
	Generated string `json:"generated,omitempty"`

	// SearchKey marks a column the DDL plane emits as a STORED generated search
	// key composed from sibling columns (v3 Model.search_keys). The column is
	// derived by the v3 conversion, never authored. Nil = ordinary column.
	SearchKey *SearchKeyDef `json:"search_key,omitempty"`

	// Readonly carries the v3 Column.readonly flag through the v3 → host
	// conversion onto modelbase.ColumnDef/FieldDef.Readonly, marking a
	// SYSTEM-GENERATED column that DeriveFormFields excludes from the create form
	// and marks read-only in edit. Pure UI metadata; the DDL plane ignores it.
	Readonly bool `json:"readonly,omitempty"`

	// Protected carries the v3 Column.protected flag through the v3 → host
	// conversion. Unlike Readonly (UI-only guidance), this is a SERVER-ENFORCED
	// write gate: dynamic.Service.Create/Update rejects the column whenever it
	// is present in the caller's input, with no bypass by role or permission.
	// A declared Action is unaffected — action handlers write through the wasm
	// data_mutate host import, a separate path the generic gate never
	// intercepts. Use for a state-machine field or any column whose only valid
	// mutation is a business action with its own gate (e.g. a return's
	// refund_outcome). Empty/false = ordinary column (fully backward
	// compatible).
	Protected bool `json:"protected,omitempty"`

	// ReadPermission carries the v3 Column.read_permission through the v3 →
	// host conversion onto modelbase.ColumnDef.ReadPermission: a caller
	// without this permission never receives the column and cannot filter,
	// sort or aggregate by it (dynamic.ReadMask). Empty = no column gate.
	ReadPermission string `json:"read_permission,omitempty"`

	// WritePermission carries the v3 Column.write_permission onto
	// modelbase.ColumnDef.WritePermission: a caller without it cannot change the
	// column through the dynamic create/update (403 column_write_denied).
	WritePermission string `json:"write_permission,omitempty"`

	// RejectDeletedRef carries the v3 Column.reject_deleted_ref opt-in: a
	// create whose Ref points at a soft-deleted row is rejected. See
	// manifest/v3.Column.RejectDeletedRef.
	RejectDeletedRef bool `json:"reject_deleted_ref,omitempty"`

	// Constraints carries the v3 Column.constraints (declarative guard
	// predicates) through the v3 → host conversion so the dynamic engine can
	// evaluate them inside the create/update transaction. See manifest/v3.Constraint
	// and dynamic constraint evaluation. Empty = no guards on this column.
	Constraints []ConstraintDef `json:"constraints,omitempty"`

	// Grant carries the v3 Column.grant (supervisor-authorization slot).
	Grant *GrantDef `json:"grant,omitempty"`

	// Sequence carries the v3 Column.sequence binding (the sequence key whose
	// next formatted value is auto-stamped on create) through the v3 → host
	// conversion. Empty = no auto-folio on this column.
	Sequence string `json:"sequence,omitempty"`

	// Label is the column's human header OR an i18n key resolving to it. It
	// rides the legacy ColumnDef as a carrier for the v3 Column.label so a
	// declared label survives the v3 → host conversion: dynamic.DeriveTableColumns
	// / DeriveFormFields prefer it over the humanized column name, and when it
	// is an i18n key (e.g. "models.product.sku") the host's localized metadata
	// transformer (metadata.NewLocalizedTableTransformer) resolves it to the
	// browsed locale at serve time instead of showing the raw key. Empty =
	// fall back to the humanized column name. Pure UI metadata; never DDL.
	Label string `json:"label,omitempty"`

	// Visibility scopes where the column is rendered. Allowed values:
	//   ""      — legacy / current behaviour (visible everywhere).
	//   "all"   — same as empty, made explicit.
	//   "table" — only the list/index page.
	//   "modal" — only the create/edit modal.
	//   "list"  — only API list payloads (omitted from detail/modal forms).
	// Unknown values are rejected by Validate.
	Visibility string `json:"visibility,omitempty"`

	// DisplayFor / CardRole are the projection of v3 Column.display_for and
	// Column.card_role (pure UI): the column is the display text of the
	// relation column it names, and its role in the mobile record card.
	DisplayFor string `json:"display_for,omitempty"`
	CardRole   string `json:"card_role,omitempty"`

	// Searchable opts the column into the model's full-text/contains search
	// index. It is intentionally separate from Index (which is a DDL btree
	// declaration) because UI search and DB indexing are independent
	// concerns.
	Searchable bool `json:"searchable,omitempty"`

	// Validation declares server-side constraints applied before write.
	// Pointer so the zero value is "no validation" rather than an empty
	// rule that would still be evaluated.
	Validation *ValidationRule `json:"validation,omitempty"`

	// Widget hints which input/display component the UI should render. When
	// empty the host infers it from Type (e.g. "text" for string, "number"
	// for int). The whitelist lives in validate.go (validWidgets).
	Widget string `json:"widget,omitempty"`

	// Display hints — pure table/cell rendering metadata projected onto the
	// served modelbase.ColumnDef. They never touch the DDL plane. They exist
	// on the legacy struct only as a carrier so the v3 Column display hints
	// survive the v3 → legacy ModelDefinition conversion (mapModels) and the
	// subsequent derivation into modelbase.ColumnDef. All optional.
	//
	// CellStyle selects the SDK cell renderer (url, email, currency, creator,
	// status, badge, image, …). StyleConfig carries renderer options
	// (label_field, currency, decimals, base_path, …). Tooltip/Description are
	// paths to a primary text and a subtitle. BasePath is a URL/route prefix.
	CellStyle   string                 `json:"cellStyle,omitempty"`
	StyleConfig map[string]interface{} `json:"styleConfig,omitempty"`
	Tooltip     string                 `json:"tooltip,omitempty"`
	Description string                 `json:"description,omitempty"`
	BasePath    string                 `json:"basePath,omitempty"`

	// DependsOn and OptionsConfig forward the v3 dependent-picker declaration
	// (Column.depends_on + the `options` object form) so a dynamic_select column
	// scopes its candidates by a sibling field and resolves its label from a
	// related model. DependsOn names the sibling whose value supplies the cascade
	// filter_value; OptionsConfig carries the dynamic source declaration. The
	// host projects both onto the served modelbase.ColumnDef so they reach the
	// SDK and the OptionsConfigResolver. Pure UI/query metadata; never DDL.
	DependsOn     string             `json:"depends_on,omitempty"`
	OptionsConfig *DynamicOptionsDef `json:"optionsConfig,omitempty"`
	// Scan opts this field/column into camera barcode scan-to-fill (see
	// modelbase.FieldDef.Scan). Forwarded through the host round-trip.
	Scan bool `json:"scan,omitempty"`

	// VisibleWhen carries the v3 Column.visible_when conditional-visibility
	// predicate through the v3 → host conversion so form derivation
	// (DeriveFormFields) projects it onto the served modelbase.FieldDef and the
	// SDK shows/hides the field against the live form values. Pure UI metadata;
	// the DDL plane ignores it. Nil = always visible.
	VisibleWhen *VisibleWhenDef `json:"visible_when,omitempty"`

	// Section carries the v3 Column.section through the v3 → host conversion so
	// form derivation (DeriveFormFields) projects it onto the served
	// modelbase.FieldDef.Section and the SDK places the field inside the matching
	// form_layout section/step. Pure UI metadata; the DDL plane ignores it. Empty
	// = the implicit "General" block.
	Section string `json:"section,omitempty"`

	// OptionFilter carries the v3 Column.option_filter (hide options of a
	// relation / dynamic picker, evaluated by the SDK over the extra columns
	// /options returns) through the v3 → host conversion onto the served
	// modelbase.ColumnDef/FieldDef.OptionFilter. Pure UI metadata.
	OptionFilter v3.OptionFilter `json:"option_filter,omitempty"`

	// OptionFitment carries the v3 Column.option_fitment (flag / hide the
	// options that do not fit a subject chosen in the same form) onto the
	// served modelbase.ColumnDef/FieldDef.OptionFitment. Pure UI metadata.
	OptionFitment *v3.OptionFitment `json:"option_fitment,omitempty"`
}

// VisibleWhenDef is the legacy carrier for the v3 VisibleWhen block. It rides
// ColumnDef/FieldDef so the {field, equals, in} predicate survives the v3 →
// host conversion and lands on the served modelbase.VisibleWhen the SDK reads.
// JSON tags match the v3 + host contract so it round-trips byte-for-byte.
type VisibleWhenDef struct {
	Field  string   `json:"field"`
	Equals string   `json:"equals,omitempty"`
	In     []string `json:"in,omitempty"`
	// Class: visible when the record's category carries this attribute class.
	Class string `json:"class,omitempty"`
}

// AttributeClassDef is the host carrier of a v3 AttributeClass.
type AttributeClassDef struct {
	Key      string                     `json:"key"`
	Label    string                     `json:"label,omitempty"`
	Sections []AttributeClassSectionDef `json:"sections"`
}

// AttributeClassSectionDef is one titled block of an AttributeClassDef.
type AttributeClassSectionDef struct {
	Key    string   `json:"key"`
	Label  string   `json:"label,omitempty"`
	Fields []string `json:"fields"`
}

// ConditionDef is the host projection of a v3 contribution Condition: a
// SERVER-SIDE gate the host evaluates per organization before serving a
// contribution (nav entry, action, slot, widget). It is how an addon declares a
// SOFT dependency — "surface this only where addon X is installed", or "only
// where connector Y is actually connected" — without requiring either at
// install time. Nil (or no org-level predicate) means always.
type ConditionDef struct {
	// AddonInstalled is the addon key that must be installed for the org.
	AddonInstalled string `json:"addon_installed,omitempty"`
	// ConnectorConnected is the connector key that must be CONNECTED for the
	// org (credentials supplied, integration healthy). See v3.Condition.
	ConnectorConnected string `json:"connector_connected,omitempty"`
	// Unmet is the policy when the predicate fails: "hide" | "disable". Empty
	// = the per-predicate default (see UnmetPolicy).
	Unmet string `json:"unmet,omitempty"`
	// Field/Operator/Value are the host projection of a v3 record-level
	// Condition gate: the SDK surfaces the action only when the target row
	// matches (isActionConditionMet). SatisfiedBy deliberately ignores them —
	// they are not org-level. Without this projection, authors that declare
	// condition.field on an action (e.g. reject_credit → credit_pending) lose
	// the predicate at FromV3 and the host must hardcode it again.
	Field    string `json:"field,omitempty"`
	Operator string `json:"operator,omitempty"`
	Value    any    `json:"value,omitempty"`
	// Conditions combines nested row predicates when Operator is all|any
	// (see v3.RowCondition). Same vocabulary as the SDK ActionCondition.
	Conditions []v3.RowCondition `json:"conditions,omitempty"`
}

// UnmetPolicy resolves the effective unmet policy — the declared value, else
// "disable" for a connector gate (remediable by the operator) and "hide"
// otherwise. A nil condition reports "".
func (c *ConditionDef) UnmetPolicy() string {
	if c == nil {
		return ""
	}
	switch strings.TrimSpace(c.Unmet) {
	case v3.UnmetDisable:
		return v3.UnmetDisable
	case v3.UnmetHide:
		return v3.UnmetHide
	}
	if strings.TrimSpace(c.ConnectorConnected) != "" {
		return v3.UnmetDisable
	}
	return v3.UnmetHide
}

// SatisfiedBy reports whether the org-level predicates hold. installed answers
// "is this addon key installed for the org at hand?" and connected answers "is
// this connector key connected?". A nil resolver means the caller cannot answer
// that predicate, in which case it is treated as met so an unaware host never
// silently hides or disables contributions.
func (c *ConditionDef) SatisfiedBy(installed func(addonKey string) bool, connected func(connectorKey string) bool) bool {
	if c == nil {
		return true
	}
	if addon := strings.TrimSpace(c.AddonInstalled); addon != "" && installed != nil && !installed(addon) {
		return false
	}
	if conn := strings.TrimSpace(c.ConnectorConnected); conn != "" && connected != nil && !connected(conn) {
		return false
	}
	return true
}

// Satisfied is SatisfiedBy with no connector resolver — kept for callers that
// only know the addon_installed predicate.
func (c *ConditionDef) Satisfied(installed func(addonKey string) bool) bool {
	return c.SatisfiedBy(installed, nil)
}

// RouteDef is the host projection of a v3 contribution Route: one entry of a
// declarative routing table. Domain and Handler are opaque to the kernel — see
// manifest/v3.Route for the contract and the routing package for resolution.
type RouteDef struct {
	Domain    string            `json:"domain"`
	Match     map[string]string `json:"match,omitempty"`
	Handler   string            `json:"handler"`
	Priority  int               `json:"priority,omitempty"`
	Condition *ConditionDef     `json:"condition,omitempty"`
}

// ValidationRule expresses server-side input constraints. All fields are
// optional and combine additively: a value must satisfy every populated rule
// to pass. Min/Max apply to numeric values *and* to string/array length —
// the consuming validator decides which based on the column Type.
type ValidationRule struct {
	// Regex is a Go regexp/syntax pattern. When set on a non-string column
	// it is ignored. Validate compiles the pattern at manifest-load time so
	// malformed expressions are caught before install.
	Regex string `json:"regex,omitempty"`

	// Min is the inclusive lower bound. For numeric columns it bounds the
	// value; for string / array columns it bounds the length. Pointer so
	// 0 is distinguishable from "unset".
	Min *float64 `json:"min,omitempty"`

	// Max is the inclusive upper bound (same dual meaning as Min).
	Max *float64 `json:"max,omitempty"`

	// Custom names a server-side validator the addon registered with the
	// kernel (e.g. "rfc.tax_id"). Resolution and dispatch happens at write
	// time; Validate only checks the identifier shape here.
	Custom string `json:"custom,omitempty"`
}

// Signature is the cryptographic provenance info stamped by the marketplace.
type Signature struct {
	DeveloperID   string            `json:"developer_id"`
	DeveloperName string            `json:"developer_name"`
	Verified      bool              `json:"verified"`
	SignedAt      string            `json:"signed_at"`
	Algorithm     string            `json:"algorithm"`
	Digest        string            `json:"digest"`
	Value         string            `json:"value"`
	Checksums     map[string]string `json:"checksums,omitempty"`
}

// ModuleKeys extracts only the keys.
func ModuleKeys(modules []Module) []string {
	keys := make([]string, len(modules))
	for i, m := range modules {
		keys[i] = m.Key
	}
	return keys
}

// CrossRuleDef is the host/runtime projection of a v3 CrossRule.
type CrossRuleDef struct {
	Kind     string         `json:"kind"`
	ErrorKey string         `json:"errorKey"`
	Ref      string         `json:"ref"`
	Parent   string         `json:"parent"`
	Require  map[string]any `json:"require,omitempty"`
	Sum      string         `json:"sum,omitempty"`
	Max      string         `json:"max,omitempty"`
	Where    map[string]any `json:"where,omitempty"`
	// Columns / Field: unique rules only. See v3.CrossRule.
	Columns []string `json:"columns,omitempty"`
	Field   string   `json:"field,omitempty"`
	// OnMissingParent: "" / "reject" (default, fail closed) or "skip".
	OnMissingParent string `json:"onMissingParent,omitempty"`
	// Enforce: "" (default: create + Ref change) or "always" (every create,
	// update and delete; ref_state only). See v3.CrossRule.Enforce.
	Enforce string `json:"enforce,omitempty"`
}

// AddonRequirement is one peer-addon dependency of a manifest: addon Key must
// be installed at a version inside Range (a semver constraint; empty = any).
// Optional dependencies never block an install, upgrade or uninstall.
// ContractRequirement is a dependency on a capability contract (v3
// compatibility.requires[].contract). Range is a semver range over the
// contract version.
type ContractRequirement struct {
	Contract string   `json:"contract"`
	Range    string   `json:"range,omitempty"`
	Optional bool     `json:"optional,omitempty"`
	Enables  []string `json:"enables,omitempty"`
}

type AddonRequirement struct {
	Key      string `json:"key"`
	Range    string `json:"range,omitempty"`
	Optional bool   `json:"optional,omitempty"`
}

// StageAuthorityDef is the runtime projection of v3 StageAuthority.
type StageAuthorityDef struct {
	Transitions []string `json:"transitions"`
}

// Covers reports whether the action is the authority for from -> to.
func (d *StageAuthorityDef) Covers(from, to string) bool {
	if d == nil {
		return false
	}
	key := from + "->" + to
	for _, t := range d.Transitions {
		if t == key {
			return true
		}
	}
	return false
}

// Row returns the record-level predicate of the ConditionDef (field/operator/
// value/conditions), or nil when it declares none. Org-level predicates are not
// part of it.
func (c *ConditionDef) Row() *v3.RowCondition {
	if c == nil {
		return nil
	}
	rc := v3.RowCondition{Field: c.Field, Operator: c.Operator, Value: c.Value, Conditions: c.Conditions}
	if rc.IsEmpty() {
		return nil
	}
	return &rc
}

// RowMatches reports whether row satisfies the record-level predicate; a nil
// ConditionDef, or one without a row predicate, matches. The SERVER enforces it
// (dynamic.Service.ExecAction) so a hidden button is not the only gate.
func (c *ConditionDef) RowMatches(row map[string]any) bool { return c.Row().Eval(row) }
