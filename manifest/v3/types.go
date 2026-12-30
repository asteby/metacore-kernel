// Package v3 implements the Module Contract v3 manifest types and
// validator used by the metacore kernel installer.
//
// The package is intentionally decoupled from manifest (the v2 types) so
// the kernel can dual-read both versions during the 3.x release line. The
// authoritative grammar is the JSON schema in
// docs/spec/v3/manifest-v3.schema.json; the Go structs below mirror it
// 1:1 so json.Unmarshal followed by Validate is a faithful round trip.
package v3

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/asteby/metacore-kernel/runtime/native"
)

// APIVersion is the only accepted value for the top-level apiVersion field
// in a v3 manifest. The kernel rejects anything else.
const APIVersion = "asteby.com/v3"

// Kind enumerates the top-level shape selector.
const (
	KindAddon         = "Addon"
	KindPreset        = "Preset"
	KindTheme         = "Theme"
	KindConnectorPack = "ConnectorPack"
)

// Manifest is the top-level v3 contract document.
type Manifest struct {
	APIVersion      string           `json:"apiVersion"`
	Kind            string           `json:"kind"`
	Metadata        Metadata         `json:"metadata"`
	Compatibility   Compatibility    `json:"compatibility"`
	Tenancy         *Tenancy         `json:"tenancy,omitempty"`
	Capabilities    []Capability     `json:"capabilities,omitempty"`
	Models          []Model          `json:"models,omitempty"`
	Frontend        *Frontend        `json:"frontend,omitempty"`
	Runtime         *Runtime         `json:"runtime,omitempty"`
	Contributions   *Contributions   `json:"contributions,omitempty"`
	ExtensionPoints *ExtensionPoints `json:"extension_points,omitempty"`
	// UI is the Loom block (RFC 0005): exposed Parts, published Seams and
	// grafts. Optional; see ui.go.
	UI *UIBlock `json:"ui,omitempty"`
	// Events declares the event catalog (RFC 0003): what this addon emits and
	// consumes. Optional; see event_catalog.go.
	Events        *EventsDecl    `json:"events,omitempty"`
	Lifecycle     *Lifecycle     `json:"lifecycle,omitempty"`
	I18n          *I18n          `json:"i18n,omitempty"`
	RBAC          *RBAC          `json:"rbac,omitempty"`
	Settings      []Setting      `json:"settings,omitempty"`
	Billing       *Billing       `json:"billing,omitempty"`
	Preset        *Preset        `json:"preset,omitempty"`
	Theme         *Theme         `json:"theme,omitempty"`
	ConnectorPack *ConnectorPack `json:"connector_pack,omitempty"`

	// Connectors declares the third-party credential providers this addon needs
	// (e.g. "github"). Unlike the standalone kind:ConnectorPack manifest, these
	// ride embedded in a normal Addon: the host stores their Credentials per org
	// (encrypted) and the connectors runtime resolves them for wasm handlers
	// (connector_get) and for a webhook's secret_ref. Empty = no connectors.
	Connectors []Connector `json:"connectors,omitempty"`

	// Schedules declares declarative cron jobs the kernel scheduler fires per
	// org: every Schedule.Every it dispatches Schedule.Do (a wasm:/webhook:/
	// compiled: handler). The webhook-primary + cron-reconcile pattern uses this
	// as the backstop that reconciles what an inbound webhook missed. Empty = none.
	Schedules []Schedule `json:"schedules,omitempty"`

	// Feeds declares recurring or on-demand declarative data feeds (Captor +
	// Profile + Sink + Guards + Schedule). Empty = no feeds.
	Feeds []FeedSpec `json:"feeds,omitempty"`

	// Webhooks declares inbound webhook routes the host mounts and the kernel
	// webhookin receiver routes: a verified request to InboundWebhook.Path
	// dispatches InboundWebhook.Do. Signature is checked per Verify, the secret
	// resolved from SecretRef (a connector credential). Empty = no webhooks.
	Webhooks []InboundWebhook `json:"webhooks,omitempty"`

	// EdgeDevices declares local-network hardware this addon integrates with
	// through a persistent channel (a store-local agent, not the addon's own
	// WASM code, holds the physical connection — a cash recycler, a card
	// terminal). Unlike Connector (request/response credentials to a remote
	// API), an EdgeDevice pushes Events and accepts Commands over a
	// long-lived session the host's edge gateway terminates; the addon only
	// ever sees normalized events routed to a wasm export and issues
	// Commands through its own action handlers. Empty = no edge devices.
	EdgeDevices []EdgeDevice `json:"edge_devices,omitempty"`

	// DesktopClients declares per-user desktop (or mobile) agents the product
	// ships separately from the Ops addon — e.g. a Tauri time tracker that
	// each worker installs on their PC and signs into with their Ops email/
	// password. This is NOT EdgeDevice: no pairing codes, no store hardware,
	// no edge gateway. Hub/Ops read this block to surface download CTAs on
	// catalog/preset pages and after install without hardcoding product
	// lists in the landing. Empty = no desktop client. Valid on Addon and
	// Preset (a vertical may advertise the same agent its bundled addon
	// ships).
	DesktopClients []DesktopClient `json:"desktop_clients,omitempty"`

	// Backfills declares one-shot materialization sweeps the host runs after
	// install and after every version upgrade, so an addon whose data is
	// maintained incrementally (an event subscription that refreshes a
	// projection when a row changes) also covers the rows that already
	// existed before it was installed.
	//
	// The host — not the guest — enumerates the work: ONE org-scoped
	// `SELECT DISTINCT <source.distinct> FROM <source.table>` produces the
	// key set, and `do` is dispatched once per key with its own fresh
	// invocation and its own deadline. That inversion is the whole point.
	// A guest cannot enumerate its own backlog: the data_query import is
	// capped at 200 rows with equality-only filters and no offset or cursor
	// (docs/wasm-abi.md §15.2), so a "regenerate everything" export can
	// neither see past the first page nor finish inside one wasm deadline.
	// Empty = no backfill (the pre-primitive default).
	Backfills []Backfill `json:"backfills,omitempty"`

	// ProvidesOptions PUBLISHES one of this addon's models as a reusable
	// CATALOG: any other addon can then feed a select from it by naming the
	// catalog's Key in a column's or action field's `options_source`, with no
	// code in the host and no hardcoded `options` list in the consumer.
	//
	// It is the PRODUCER half of the options_source contract. Until now the
	// consumer half existed (Column.OptionsSource / ActionField.OptionsSource
	// name a provider key the host resolves) but every provider was a Go
	// function compiled into the host, so publishing a new catalog — payment
	// methods, warehouses, cost centres, fiscal series — meant a pull request
	// against the host. This block moves that declaration into the manifest:
	// the host implements ONE generic provider that resolves any declaration,
	// and no future catalog touches host code again.
	//
	// The host always scopes the query to the invoking org and serves a
	// catalog only while its owning addon is installed and enabled for that
	// org, so a consumer's select is empty — never wrong — when the producer
	// is absent. Empty = the addon publishes no catalogs (the default).
	ProvidesOptions []OptionCatalog `json:"provides_options,omitempty"`

	// ProvidesCapabilities declares the provider-neutral capability contracts
	// this addon implements (package capability). Another addon's action /
	// tool / subscription with handler.type "capability" reaches it without
	// naming this addon or its connector; the host picks the provider
	// installed in the org (the org's default when several are). Empty = the
	// addon provides no capability (the default).
	ProvidesCapabilities []ProvidedCapability `json:"provides_capabilities,omitempty"`

	// Contracts are the versioned contracts this addon OWNS (role "contract"):
	// operations, events, states, settings and selection policy that providers
	// implement. Empty = the addon owns no contract (the default).
	Contracts []Contract `json:"contracts,omitempty"`

	// Implements lists the contracts (owned by another addon) this addon
	// implements (roles "provider" and "extension"). Empty = none.
	Implements []Implements `json:"implements,omitempty"`

	// ExtendsAddon names the provider or contract addon an "extension" addon
	// complements. It cannot exist without it, so its key must also be in
	// compatibility.requires.
	ExtendsAddon *ExtendsAddon `json:"extends_addon,omitempty"`

	// Replaces lists addon keys this addon supersedes (a rename or split):
	// the installer can migrate an installation of the old key. Informative
	// for validation; never a dependency.
	Replaces []string `json:"replaces,omitempty"`

	// OptionMetrics CONTRIBUTES computed values to the options of a model (own
	// or another addon's), e.g. inventory's "stock_available" for
	// products.Product. A target's option_display references them by key in
	// trailing[].metric; the host serves a metric only while this addon is
	// installed and enabled for the org, so the consumer degrades to "no
	// metric" — never to an error — without it. See OptionMetric.
	OptionMetrics []OptionMetric `json:"option_metrics,omitempty"`

	// ViewProfiles are this addon's presentation templates, keyed by kind of
	// business ("standard" = the base): which fields of its models are shown,
	// one tap away or off. Only valid on kind=Addon. Pure UI metadata: the host
	// resolves it per organization. See ViewProfile. Empty = none (the default).
	ViewProfiles map[string]ViewProfile `json:"view_profiles,omitempty"`

	Signature *Signature `json:"signature,omitempty"`
}

// ProvidedCapability binds one capability contract to this addon's own
// handler. Handler is restricted to "wasm" (Function) or "native" (Operation).
// Input maps the provider handler's payload fields from the contract input
// (payload.<contract field>) or constants; unmapped contract fields are passed
// through under their own names.
//
// Countries optionally restricts the provider to markets selling in those
// ISO 3166-1 alpha-2 countries (a CFDI provider declares ["MX"]); empty =
// any country. The host resolves a capability per (org, market, capability):
// see capability.Select.
type ProvidedCapability struct {
	Key         string            `json:"key"`
	Label       string            `json:"label,omitempty"`
	Description string            `json:"description,omitempty"`
	Handler     Handler           `json:"handler"`
	Input       map[string]string `json:"input,omitempty"`
	Countries   []string          `json:"countries,omitempty"`
}

// Runtime declares addon-owned executable services. The wrapper is
// intentionally extensible: request-scoped WASM continues to be inferred from
// handlers while long-lived services are explicit desired state.
type Runtime struct {
	NativeService *native.Spec `json:"native_service,omitempty"`
	// WASM tunes the request-scoped WASM runtime (the module itself is inferred
	// from handlers). Optional.
	WASM *WasmRuntime `json:"wasm,omitempty"`
}

// WasmRuntime is the per-addon tuning of the in-process WASM runtime.
type WasmRuntime struct {
	// Concurrency is the maximum number of parallel module instances per
	// installation (organization): 1..64. 0 = the default (1, or
	// manifest.DefaultAPIConcurrency for an addon with contributions.api).
	// Instances do NOT share guest state, so only raise it for handlers that
	// keep state in the database. The host caps it by memory and an operator
	// may override it (runtime/wasm § 22.2).
	Concurrency int `json:"concurrency,omitempty"`
}

// Connector declares a third-party credential provider an addon depends on. The
// host (ops) collects + encrypts the Credentials per org and the connectors
// runtime resolves them; wasm handlers read a credential via connector_get
// (gated by the connector:read capability) and a webhook's secret_ref resolves
// to one of these credentials.
type Connector struct {
	// Key identifies the connector (e.g. "github"); connector_get(key) and a
	// webhook's secret_ref ("<key>.<credential>") reference it.
	Key string `json:"key"`
	// Label is the human/i18n name shown in the authorization UI.
	Label string `json:"label,omitempty"`
	// Auth is the credential-acquisition flow: "oauth2" | "token".
	Auth string `json:"auth,omitempty"`
	// Credentials enumerates the fields the org supplies (an access_token,
	// repo, webhook_secret …). Reuses the Setting shape (key/type/default/
	// required/validation); "secret"-typed fields are stored encrypted.
	Credentials []Setting `json:"credentials,omitempty"`
	// FormLayout groups the credentials into declarative sections or a multi-step
	// WIZARD for the config UI (same shape models use). A token connector can put
	// api_key/secret in step 1 and dynamic_select fields (fed by OptionsSource)
	// that need a live connection in a later step gated by visible_when.
	FormLayout *FormLayout `json:"form_layout,omitempty"`
	// TestExport names a WASM export the host invokes to VALIDATE the credentials
	// (a cheap read-only call to the third-party API). It runs with the org's
	// connector context and returns {success,data:{ok,message}}. Powers the
	// config UI's "test connection" button. Empty = no health-check offered.
	TestExport string `json:"test_export,omitempty"`
	// Scopes lists the OAuth scopes this connector needs when Auth is "oauth2"
	// (e.g. "calendar.readonly", "mail.send"). The host/broker joins them into
	// the authorize URL's `scope` query param instead of an addon documenting
	// the required scope as free text in a credential's help. Empty is valid
	// for a provider with no scope concept, or for Auth "token". Order is
	// preserved; the host does not dedupe or sort.
	Scopes []string `json:"scopes,omitempty"`
}

// Schedule is one declarative cron job. The kernel scheduler parses Every as a
// Go duration ("30s","5m","1h") and, per installed org, fires Do on that
// interval. Do references the same dispatchable handler set as a transition
// hook: "wasm:<export>" | "webhook:<key>" | "compiled:<fn>".
type Schedule struct {
	// Key identifies the schedule within the addon (e.g. "sync_issues").
	Key string `json:"key"`
	// Every is the Go duration between fires (time.ParseDuration).
	Every string `json:"every"`
	// Do is the handler reference dispatched on each tick.
	Do string `json:"do"`
}

// BackfillOn enumerates the lifecycle moments a Backfill may be triggered at.
// An empty Backfill.On means both — an addon declaring a backfill wants its
// projection complete after an install AND after every upgrade, which is the
// only combination that keeps a long-installed org from staying stale forever.
const (
	BackfillOnInstall = "install"
	BackfillOnUpgrade = "upgrade"
)

// Backfill is one declarative materialization sweep. The host enumerates
// Source, then dispatches Do once per distinct value with the payload
//
//	{"backfill": "<key>", "<arg>": <value>, ...with}
//
// Each dispatch is an independent invocation, so per-key work stays inside the
// normal handler deadline and a failure isolates to that key. The sweep is
// expected to be idempotent: the host makes no ordering promise, may re-run a
// sweep that was interrupted, and dispatches at-least-once.
type Backfill struct {
	// Key identifies the backfill within the addon (e.g. "customer_statements").
	Key string `json:"key"`
	// On selects the triggering transitions: "install" and/or "upgrade".
	// Empty means both.
	On []string `json:"on,omitempty"`
	// Source is the row set the key list is drawn from.
	Source BackfillSource `json:"source"`
	// Do is the handler reference dispatched per key, same reference grammar
	// as Schedule.Do ("wasm:<export>" | "webhook:<key>" | "compiled:<fn>").
	Do string `json:"do"`
	// Arg names the payload field each distinct value is passed as. Defaults
	// to "id" when empty.
	Arg string `json:"arg,omitempty"`
	// With carries constant fields merged into every dispatched payload — how
	// one export serves several sweeps (e.g. {"party_type": "customer"} and
	// {"party_type": "supplier"} against the same handler). Keys colliding
	// with Arg or "backfill" are rejected at validation.
	With map[string]any `json:"with,omitempty"`
}

// BackfillSource names the rows a Backfill enumerates. The host always scopes
// the query to the invoking org and skips soft-deleted rows; Where adds
// equality-only predicates on top, mirroring the data_query contract so a
// declaration cannot express a filter the guest could not have expressed
// itself.
type BackfillSource struct {
	// Table is the logical, unqualified table the keys are read from.
	Table string `json:"table"`
	// Distinct is the column whose distinct non-null values form the key set.
	Distinct string `json:"distinct"`
	// Where narrows the source with equality-only predicates. Optional.
	Where map[string]any `json:"where,omitempty"`
}

// OptionCatalog publishes one of the addon's models as a named, reusable
// option list. A consumer addon references it by Key from
// Column.OptionsSource / ActionField.OptionsSource; the host materializes
// the rows into the served `{value,label}` option shape at metadata time, so
// the consumer never queries the producer's table and never learns its
// schema.
//
// The declaration is deliberately the SAME expressive power as the guest's
// own data_query import (docs/wasm-abi.md §15.2): equality-only Where, one
// order column, a row cap. An addon must not be able to publish a catalog it
// could not have read itself.
//
// Key collisions are unresolvable here — validation only ever sees ONE
// manifest, and two addons may legitimately both declare "payment_methods".
// The rule therefore lives in the host and is documented in
// docs/manifest-v3.md: a provider compiled into the host always wins over a
// declared catalog, and among declared catalogs the owning addon key that
// sorts first alphabetically wins. Deterministic, install-order independent,
// and logged by the host so the shadowed catalog is discoverable.
type OptionCatalog struct {
	// Key is the catalog's public name — the exact string a consuming addon
	// puts in `options_source`. It is GLOBAL across the installed set, not
	// namespaced by addon: that is the point (a fiscal addon consumes
	// "payment_methods" without naming the POS). Same identifier grammar as
	// every other manifest key: ^[a-z][a-z0-9_]*$.
	Key string `json:"key"`
	// Model is the Key of one of THIS manifest's models[] (e.g.
	// "POSPaymentMethod"). Validation rejects a model the manifest does not
	// declare, and the host projection resolves it to the physical table so
	// the host never has to re-derive it.
	Model string `json:"model"`
	// Value names the column supplying each option's `value` — the string the
	// consumer actually persists. Prefer a stable business code over a uuid:
	// it is what a downstream mapping (a SAT payment-form table, a bank
	// channel) will be keyed by.
	Value string `json:"value"`
	// Label names the column supplying each option's human `label`.
	Label string `json:"label"`
	// Where narrows the published rows with equality-only predicates (e.g.
	// {"is_active": true}). Values are always bound by the host; column names
	// are validated against the model. Optional.
	Where map[string]any `json:"where,omitempty"`
	// OrderBy names the column the options are sorted by, ascending. The host
	// appends Value as a tiebreaker so the list is fully deterministic.
	// Empty = ordered by Label. Optional.
	OrderBy string `json:"order_by,omitempty"`
	// Extras names additional columns that travel WITH each option, served
	// under a nested "extras" object:
	//
	//	{"value":"cash","label":"Efectivo","extras":{"is_cash":true,"sat_code":"01"}}
	//
	// This is what lets a consumer act on the catalog without a second
	// round-trip into a table it does not own — a fiscal addon reads the SAT
	// configuration of the selected payment method straight off the option it
	// was given. Nested rather than flattened so a column called "label" or
	// "value" can never shadow the two fields the SDK requires. Optional.
	Extras []string `json:"extras,omitempty"`
}

// InboundWebhook declares a webhook route the host mounts under the addon+org
// namespace. On a verified request the kernel webhookin receiver routes the
// body to Do. Verify selects the signature scheme; SecretRef names the connector
// credential holding the signing secret.
type InboundWebhook struct {
	// Key identifies the webhook within the addon (e.g. "github_push").
	Key string `json:"key"`
	// Path is the route mounted under the addon+org namespace (e.g.
	// "/webhooks/github").
	Path string `json:"path"`
	// Verify is the signature scheme: "" (none) | "hmac-sha256" | "bearer"
	// (a static token in Authorization: Bearer|Token <secret>) | "addon" (the
	// handler verifies from raw_body_b64/query/headers; no kernel secret) |
	// "metacore-hmac-v1" (HMAC over ts + method + path + nonce + sha256(body),
	// 5 min window, nonce required: replay-safe; works for any route).
	Verify string `json:"verify,omitempty"`
	// SecretRef resolves the signing secret as "<connector>.<credential>"
	// (e.g. "github.webhook_secret"). Required when Verify is hmac-sha256 or
	// bearer; optional (validated when set) for "addon".
	SecretRef string `json:"secret_ref,omitempty"`
	// Do is the handler reference the verified body is routed to:
	// wasm:<export> | webhook:<key> | compiled:<fn> | upsert:<Model> — the last
	// feeds a batch into the Model's ingest sink (RFC-04); <Model> must be an
	// own model with an `ingest` block and Verify must be set and not "addon".
	Do string `json:"do"`
	// Headers extends the kernel's default request-header allowlist
	// (webhookin.DefaultHeaders) for this route: lowercase names, a trailing
	// "*" matches a prefix (e.g. "x-acme-*"). Optional.
	Headers []string `json:"headers,omitempty"`
}

// IngestSpec configures the upsert sink of a model (Model.ingest, RFC-04).
type IngestSpec struct {
	// Key lists the natural-key columns (1..4). A UNIQUE index covering
	// organization_id + exactly these columns must exist (a partial
	// `deleted_at IS NULL` one is fine).
	Key []string `json:"key"`
	// Cursor is an optional monotonic column (bigint or timestamp[tz]): an entry
	// whose cursor is <= the stored one is skipped as stale. Without it the last
	// write wins.
	Cursor string `json:"cursor,omitempty"`
	// Fields lists the columns the sink may write besides the key. Default: every
	// non-managed column. Never id, organization_id, created_*, updated_*,
	// deleted_*, generated or sequence columns.
	Fields []string `json:"fields,omitempty"`
	// Exclusive turns Fields into server-side protected columns for the generic
	// write path (UI, data API, import): only the sink and declared actions
	// listing the column write them. Default false.
	Exclusive bool `json:"exclusive,omitempty"`
	// OnDelete is "soft" (default: deleted_at + deleted_by_id = system actor) or
	// "ignore". Never a physical delete.
	OnDelete string `json:"on_delete,omitempty"`
	// MaxBatch is the maximum items per request, 1..1000 (default 500).
	MaxBatch int `json:"max_batch,omitempty"`
}

// edgeDeviceKinds is the closed set of hardware categories an EdgeDevice may
// declare in v1. Drives the pairing wizard's copy/icon and lets the host
// apply category-specific health checks.
var edgeDeviceKinds = map[string]struct{}{
	"cash_recycler":   {},
	"card_terminal":   {},
	"scale":           {},
	"fiscal_printer":  {},
	"receipt_printer": {},
}

// edgeDeviceTransports is the closed set of channels a store-local agent may
// use to reach the host in v1. "ws" (WebSocket, agent-initiated, outbound
// only) is the only transport in scope — it works behind NAT/no public IP
// without opening an inbound port on store hardware. Reserved for future:
// "mqtt".
var edgeDeviceTransports = map[string]struct{}{
	"ws": {},
}

// EdgeDevice describes one class of local hardware (a cash recycler, a card
// terminal, a scale, a fiscal printer) the addon can drive through a
// persistent channel a store-local agent maintains. The agent itself is not
// part of the addon (it is not WASM — it needs USB/serial/vendor-SDK access
// and a socket open 24/7); the addon only declares the contract the host's
// edge gateway enforces: which events it can receive and which commands it
// can send to a paired device.
type EdgeDevice struct {
	// Key identifies the device class within the addon (e.g. "cashdro",
	// "mp_point"). Sessions and pairing reference "<addon_key>.<device_key>".
	Key string `json:"key"`
	// Label is the human/i18n name shown in the device pairing UI.
	Label string `json:"label,omitempty"`
	// Kind is an optional legacy/UI hint: when set to one of the v1 closed
	// categories ("cash_recycler" | "card_terminal" | "scale" |
	// "fiscal_printer" | "receipt_printer") it still drives the pairing
	// wizard's copy/icon. It is no longer the discriminator an addon MUST
	// use to describe what a device can do — Capabilities is. An addon may
	// set Kind to any value (including one outside the legacy set, or leave
	// it empty) without failing validation; a value inside the legacy set
	// keeps the existing UI treatment, anything else is opaque metadata the
	// host does not interpret.
	Kind string `json:"kind,omitempty"`
	// Capabilities is the open list of operations this device class exposes
	// (e.g. "print", "scan", "weigh", "pay_terminal", "open_cash_drawer").
	// This is the same "open list of free strings" primitive as
	// Manifest's top-level Capabilities/RequiresCapabilities: any addon can
	// declare a new capability string without a kernel change. The host's
	// edge gateway and the local agent's `hello` frame both key off these
	// strings (not Kind) to match a device instance to the operations an
	// addon needs — Kind never gates dispatch. Must be non-empty.
	Capabilities []string `json:"capabilities"`
	// Transport is how the local agent reaches the host. "ws" is the only
	// value accepted in v1.
	Transport string `json:"transport"`
	// PairingCredentials enumerates the fields an operator supplies to bind a
	// physical device/agent instance to an org+branch (a serial number, a
	// branch_id, a pairing PIN shown on the agent's local UI). Reuses the
	// Setting shape exactly like Connector.Credentials — same dynamic_select/
	// FormLayout machinery, no new form primitive.
	PairingCredentials []Setting `json:"pairing_credentials,omitempty"`
	// FormLayout groups PairingCredentials into sections or a wizard for the
	// pairing UI (same shape Connector.FormLayout uses).
	FormLayout *FormLayout `json:"form_layout,omitempty"`
	// Events lists the event types this device kind can push. The host
	// validates an inbound frame's type against this list before dispatching
	// to Do; unknown types are dropped and logged, never routed.
	Events []EdgeDeviceEvent `json:"events,omitempty"`
	// Commands lists the operations the addon can send to a paired device.
	Commands []EdgeDeviceCommand `json:"commands,omitempty"`
	// HeartbeatIntervalSeconds is the max gap the host tolerates between
	// agent heartbeats before marking the device session "offline". 0 = host
	// default (a kernel-side floor, not addon-tunable below it — prevents an
	// addon from disabling liveness checks).
	HeartbeatIntervalSeconds int `json:"heartbeat_interval_seconds,omitempty"`
}

// EdgeDeviceEvent is one inbound event type a paired device can push.
type EdgeDeviceEvent struct {
	// Type is the event name (e.g. "cash.deposited", "payment.approved",
	// "device.error"). Namespaced by convention "<noun>.<verb_past>".
	Type string `json:"type"`
	// Do is the dispatchable handler reference invoked with the event
	// payload once validated: "wasm:<export>" | "webhook:<key>" |
	// "compiled:<fn>" — same grammar and prefix set as InboundWebhook.Do.
	Do string `json:"do"`
	// Idempotent, when true, tells the host this event is safe to redeliver
	// (the addon dedupes by an id in the payload). Financial events (cash
	// deposited, payment approved) SHOULD declare an idempotency key field
	// in their payload schema and set this true.
	Idempotent bool `json:"idempotent,omitempty"`
}

// EdgeDeviceCommand is one outbound operation the addon can request against a
// paired device. The addon issues it from its own action handler (already
// covered by the normal wasm export whitelist); the host acks receipt by the
// agent within TimeoutSeconds and the physical result arrives later as a
// correlated Event, so Command carries no handler reference of its own.
type EdgeDeviceCommand struct {
	// Type is the command name (e.g. "open_session", "dispense_change",
	// "cancel_session").
	Type string `json:"type"`
	// TimeoutSeconds bounds how long the host waits for the agent to ack
	// (not for the physical operation to finish — that arrives later as an
	// Event). 0 = host default.
	TimeoutSeconds int `json:"timeout_seconds,omitempty"`
}

// desktopClientAuths is the closed set of identity modes a DesktopClient may
// declare in v1. "ops_user" = platform email/password (same credentials as the
// Ops SPA). Edge pairing stays on EdgeDevice — never here.
var desktopClientAuths = map[string]struct{}{
	"ops_user": {},
}

// DesktopClient describes one per-user desktop/mobile agent the product ships
// as a separate installer (Tauri, Electron, native). Hub serves the binaries;
// Ops/Hub UIs surface the download CTA from this declaration so adding a new
// product agent is a manifest change, not a landing hardcode.
type DesktopClient struct {
	// Key identifies the client within the addon/preset (e.g. "agent").
	Key string `json:"key"`
	// Label is the human/i18n title shown on download CTAs.
	Label string `json:"label,omitempty"`
	// Auth is how the client identifies the worker. v1 accepts only
	// "ops_user" (Ops email/password). Not an edge pairing flow.
	Auth string `json:"auth"`
	// DownloadURL is an https URL for the Hub download page or the
	// /latest/ artifact directory (e.g.
	// "https://hub.asteby.com/downloads/visor" or
	// ".../downloads/visor-agent/latest/").
	DownloadURL string `json:"download_url"`
	// ListOnHub, when true, asks Hub's /downloads index to list this client
	// as a platform-wide download. Product-tied agents leave this false and
	// rely on the catalog/preset page CTA.
	ListOnHub bool `json:"list_on_hub,omitempty"`
	// Brand is an optional accent hex for Hub download chrome (e.g. "#0EA5E9").
	Brand string `json:"brand,omitempty"`
	// Logo is an optional public path or Hub-relative asset hint for the
	// download UI (e.g. "/visor.svg").
	Logo string `json:"logo,omitempty"`
	// Files optionally names OS installers when DownloadURL points at an
	// artifact directory. Hub may also probe disk; this is a hint.
	Files *DesktopClientFiles `json:"files,omitempty"`
}

// DesktopClientFiles names installer filenames under DownloadURL (when that
// URL is a directory of artifacts). Values are bare filenames — no path
// separators.
type DesktopClientFiles struct {
	Mac     string `json:"mac,omitempty"`
	Windows string `json:"windows,omitempty"`
	Linux   string `json:"linux,omitempty"`
}

// Frontend describes the federated UI bundle the host loads at runtime for
// this addon. It mirrors the legacy manifest.FrontendSpec so FromV3 maps it
// 1:1. Entry + Format identify the bundle; Container/Expose/Integrity/Layout
// tune how the host locates, verifies and frames it.
type Frontend struct {
	// Entry is the URL (or relative path) of the remoteEntry.js / bundle.
	Entry string `json:"entry"`
	// Format: "federation" | "script" (legacy window.__addon registration).
	Format string `json:"format"`
	// Expose is the federation module name to import (e.g. "./plugin").
	Expose string `json:"expose,omitempty"`
	// Integrity SRI hash, optional but recommended.
	Integrity string `json:"integrity,omitempty"`
	// Container is the global name the remoteEntry.js assigns itself on window.
	Container string `json:"container,omitempty"`
	// Layout selects how the host frames the addon UI ("shell" | "immersive").
	Layout string `json:"layout,omitempty"`
	// Load tells the host when to mount the federated remote
	// ("eager" | "route" | "action" | "idle"). Empty = host default (action).
	Load string `json:"load,omitempty"`
	// SDK is the semver range of @asteby/metacore-sdk the bundle was built
	// against (e.g. "^4.0.0"). The host checks it against the SDK it exposes
	// to remotes (HostCapabilityProfile.SDKVersion) before install. Empty = no
	// constraint beyond compatibility.requires "sdk".
	SDK string `json:"sdk,omitempty"`
	// Pages are federated pages of this remote, each with its own expose,
	// route, layout and permission. Requires Format "federation". Empty = the
	// addon registers its routes at runtime (registerRoute), as before.
	Pages []FrontendPage `json:"pages,omitempty"`
}

// Metadata is identity + presentation + authorship.
type Metadata struct {
	Key         string   `json:"key"`
	Name        string   `json:"name"`
	Description string   `json:"description,omitempty"`
	Version     string   `json:"version"`
	Category    string   `json:"category,omitempty"`
	Icon        *Icon    `json:"icon,omitempty"`
	Author      string   `json:"author,omitempty"`
	Website     string   `json:"website,omitempty"`
	License     string   `json:"license,omitempty"`
	Readme      string   `json:"readme,omitempty"`
	Screenshots []string `json:"screenshots,omitempty"`
	Features    []string `json:"features,omitempty"`
	// Countries scopes the addon to specific markets as ISO 3166-1 alpha-2
	// codes (e.g. ["MX"]). Region-specific addons (fiscal complements like
	// Carta Porte / SAT) declare their countries so the catalog can hide them
	// from users elsewhere. Empty/omitted means GLOBAL — available in every
	// country (the default for general addons).
	Countries []string `json:"countries,omitempty"`
	// I18n carries marketplace catalog localizations keyed by locale
	// ("es", "en", …). Distinct from the top-level Manifest.I18n, which
	// points at app-UI string bundles. The top-level Name/Description/Features
	// stay the default/fallback copy; the hub serves the localized variant
	// when the catalog is browsed in that locale, falling back to the default.
	I18n map[string]MetadataLocale `json:"i18n,omitempty"`
	// Visibility is the author's assertion of who may see and install the
	// bundle: "public" (default when empty) or "private". The marketplace
	// enforces it at publish time — a bundle declared private is never listed
	// publicly. WHO is granted access to a private bundle is NOT part of the
	// signed manifest (it changes without republishing); the marketplace owns
	// that allowlist.
	Visibility string `json:"visibility,omitempty"`
	// Owner is the informative slug of the account that owns a private bundle
	// (e.g. the company a private preset belongs to). The marketplace remains
	// the authority on ownership.
	Owner string `json:"owner,omitempty"`
	// Role places the addon in the base + successors pattern (see the Role*
	// constants and role_validate.go). Empty = not declared: the host infers it
	// (InferRole) and reports the warning-only rule role_missing; the
	// role-dependent rules (R-A..R-D) are hard errors only for a DECLARED role.
	Role string `json:"role,omitempty"`
	// Deprecated marks the whole addon as superseded. Informative: catalogs
	// show it and point to ReplacedBy; nothing is blocked.
	Deprecated *Deprecation `json:"deprecated,omitempty"`
}

// Deprecation is the end-of-life notice of an addon, a contract or one
// contract operation (plan §4A.4: deprecated{since, replacement, sunset}). The
// hub warns and fleet telemetry counts the calls; nothing is blocked by the
// kernel. The field names are part of the frozen contract.
type Deprecation struct {
	// Since is the version (semver) from which it is deprecated.
	Since string `json:"since,omitempty"`
	// Replacement names the successor: an addon key, a contract key, or an
	// operation key, according to what is deprecated.
	Replacement string `json:"replacement,omitempty"`
	// Sunset is the date (YYYY-MM-DD) after which it may stop being served.
	Sunset string `json:"sunset,omitempty"`
}

// Addon roles (metadata.role). Taxonomy of the base + successors pattern: a
// contract addon owns a versioned contract and the canonical data; providers
// implement it; extensions complement a provider or contract.
const (
	RoleFoundation   = "foundation"
	RoleContract     = "contract"
	RoleProvider     = "provider"
	RoleExtension    = "extension"
	RoleLocalization = "localization"
	RoleVertical     = "vertical"
	RoleApp          = "app"
	RolePreset       = "preset"
)

// Roles lists every valid metadata.role value.
var Roles = []string{RoleFoundation, RoleContract, RoleProvider, RoleExtension, RoleLocalization, RoleVertical, RoleApp, RolePreset}

// Metadata visibility values.
const (
	VisibilityPublic  = "public"
	VisibilityPrivate = "private"
)

// MetadataLocale is one locale's catalog copy. Every field is optional so an
// author can localize just the description, and the renderer falls back to the
// default Metadata field for anything omitted.
type MetadataLocale struct {
	Name        string   `json:"name,omitempty"`
	Description string   `json:"description,omitempty"`
	Features    []string `json:"features,omitempty"`
}

// Icon is the triple {type, slug, color} the host renders for the avatar.
type Icon struct {
	Type  string `json:"type"`
	Slug  string `json:"slug"`
	Color string `json:"color,omitempty"`
}

// Compatibility holds versioned dependency declarations.
type Compatibility struct {
	Requires []Requirement `json:"requires"`
	// Provides lists other addon keys this package satisfies for install /
	// marketplace purposes. Hosts that already have this addon installed
	// treat those keys as covered (e.g. full "hr" provides "hr_lite") so the
	// catalog does not offer a conflicting twin under the same display name.
	Provides []string `json:"provides,omitempty"`
	// HostCapabilities names host features the addon needs present before it
	// installs (e.g. "ui.maps"). The host checks them with
	// manifest.EvaluateCompatibility. Capabilities implied by what the manifest
	// declares (a view_type "map" implies "ui.views.map", a shell page
	// "ui.embedded_pages"…) are added automatically and need not be listed.
	HostCapabilities []string `json:"host_capabilities,omitempty"`
}

// Requirement is a single peer dependency. Key "kernel" is reserved for the
// host kernel range (→ Manifest.Kernel). Keys "sdk", "metacore-sdk", and
// "@asteby/metacore-sdk" are reserved for the host metacore-sdk range
// (→ Manifest.SDK). Key "metacore-kernel" is reserved for the host's
// metacore-kernel Go module release (→ Manifest.Runtime), e.g. ">=0.154.1"
// when the addon relies on a primitive shipped in that release. All other keys
// are installable peer addons.
type Requirement struct {
	// Key names a peer addon (or a reserved host range). Exclusive with
	// Contract: exactly one of the two is set.
	Key string `json:"key,omitempty"`
	// Contract depends on a capability CONTRACT instead of a concrete addon
	// ("payments.charge"): the installer resolves it to the contract's OWNER
	// and the organization picks the provider (RFC SDK-0001 §6). Exclusive
	// with Key; Version is then a range over the contract's semver.
	Contract string `json:"contract,omitempty"`
	Version  string `json:"version"`
	Optional bool   `json:"optional,omitempty"`
	Reason   string `json:"reason,omitempty"`
	// Enables lists the capabilities of THIS addon that only work while the
	// required addon is installed, so the host can hide or disable them when
	// it is missing instead of letting them fail at runtime. Valid only with
	// Optional (a mandatory require already blocks the install). Each item is
	// "action:<ModelKey>.<action_key>" (a contributions.actions entry of this
	// manifest); "nav:<key>" and "widget:<key>" are reserved and accepted, not
	// yet resolved. See ParseEnableRef and Manifest.OptionalRequirements.
	Enables []string `json:"enables,omitempty"`
}

// Tenancy declares per-tenant data isolation strategy.
type Tenancy struct {
	Isolation string `json:"isolation,omitempty"`  // "shared" (default) | "schema" | "database"
	RLSColumn string `json:"rls_column,omitempty"` // default "organization_id"
	// SharedDatasets lists model groups the host may explicitly bind to a shared owner.
	// A declaration grants no access. Tenants retain local ownership by default.
	SharedDatasets []SharedDataset `json:"shared_datasets,omitempty"`
	// AddonSharing binds every model the addon owns to one branch data owner.
	AddonSharing *AddonSharing `json:"addon_sharing,omitempty"`
}

type AddonSharing struct {
	Version int `json:"version"`
}

type SharedDataset struct {
	Key     string   `json:"key"`
	Version int      `json:"version"`
	Models  []string `json:"models"`
}

// Capability is a single scoped permission grant.
type Capability struct {
	Kind   string `json:"kind"`
	Target string `json:"target"`
	Reason string `json:"reason,omitempty"`
}

// Model is a data model the addon owns.
type Model struct {
	Key   string `json:"key"`
	Table string `json:"table"`
	Label string `json:"label,omitempty"`
	// Aliases are extra slugs that resolve to this model next to Key and Table
	// (RFC 0004): /metadata, /data and /options accept them, matching ignores
	// case and separators ("order-items" == "order_items" == "OrderItems").
	// They never change permissions: the canonical model's apply.
	Aliases     []string     `json:"aliases,omitempty"`
	Columns     []Column     `json:"columns"`
	Indices     []Index      `json:"indices,omitempty"`
	ForeignKeys []ForeignKey `json:"foreign_keys,omitempty"`
	// Extensions attaches columns to another addon's model through a jsonb bag
	// on the target (see ModelExtension). Deprecated for anything that needs a
	// type, an index or its own lifecycle: declare a model with Extends instead.
	Extensions []ModelExtension `json:"extensions,omitempty"`

	// Extends makes this model a 1:1 EXTENSION TABLE of another model,
	// "<addon_key>.<ModelKey>" (e.g. "products.Product"). The installer creates
	// the table with `id` as both primary key and foreign key to the target's id
	// (ON DELETE CASCADE) plus the tenancy column, so the model declares neither;
	// the dynamic service joins it on read and upserts it in the same
	// transaction as the target on write, projecting each column as
	// "<ThisModelKey>.<column>". The target's addon must list the target model
	// in its extension_points.model_extensions_accepted. Unlike Extensions (a jsonb bag
	// on the target) the columns are real: typed, indexable, validated by the
	// kernel and dropped with this addon's schema on uninstall. Empty = an
	// ordinary model. See CONTRACT-item-master.md §3.1.
	Extends string `json:"extends,omitempty"`

	// Scope declares which organizational boundary this model lives behind (RFC 0006): tenant (default: the row belongs to its data
	// owner, data_owner_id, which the kernel applies), merchant (legacy alias of tenant), group (group view only: no owner column);
	// market and shared are accepted as legacy and inert (validation warns). Empty = tenant (see ScopeKind.Effective).
	Scope ScopeKind `json:"scope,omitempty"`
	// TranslationFields is the COMPATIBILITY ALIAS of Column.translatable: editable source columns with alternate locales in
	// translations JSONB. Prefer `translatable: true` on the column; use TranslatableFields() for the effective set.
	TranslationFields []string `json:"translation_fields,omitempty"`

	// SearchKeys declares normalized search keys composed from this model's
	// columns, e.g. a tire size "{section_width_mm}/{aspect_ratio}R{rim_diameter_in}".
	// The installer materializes each as an indexed generated column and the
	// list search resolves free text typed in any spacing/separator variant of
	// the format to it ("205/55r16", "2055516", "205 55 16"). Optional.
	SearchKeys []SearchKey `json:"search_keys,omitempty"`

	// AttributeClasses groups an extension table's columns (its
	// characteristics) into named classes, SAP-classification style: which
	// categories use a class is organization data (the category's assigned
	// classes), not manifest. A column shows on the form of a record whose
	// category carries its class (VisibleWhen.Class), in the class's sections.
	// Only valid on a model with Extends. Optional.
	AttributeClasses []AttributeClass `json:"attribute_classes,omitempty"`

	// Relations declares the INVERSE edges of this model — the child records a
	// detail page should be able to list under it (e.g. a Customer's vehicles,
	// addresses and attachments). Unlike ForeignKeys (which declare the physical
	// FK constraints carried by the OWNING column) Relations are owner-rooted
	// view hints the host projects into served TableMetadata so the SDK can
	// render a "related records" panel with zero per-app wiring. Optional —
	// flat models omit it and keep the legacy behaviour. See ModelRelation for
	// the supported shapes (including polymorphic children via Scope).
	Relations []ModelRelation `json:"relations,omitempty"`

	// Seed declares DEFAULT seed data the installer inserts on install,
	// analogous to how it runs migrations — but declarative and idempotent.
	// On install the host upserts/skips each row keyed by Seed.Key (a natural
	// key column) scoped to the installing org, so re-installs and upgrades do
	// not duplicate rows. Optional — models without seed data omit it and are
	// unaffected. See Seed for the shape.
	Seed *Seed `json:"seed,omitempty"`

	// Formulas declare columns whose value is COMPUTED from other columns on
	// the SAME row via a pure arithmetic expression, evaluated by the kernel
	// before every create/update write (Tier-2 of the declarative compute
	// engine). Optional — models without computed columns omit it. See Formula
	// for the shape and the security contract on Expr.
	Formulas []Formula `json:"formulas,omitempty"`

	// Sequences declare atomic, gap-tolerant counters the kernel maintains per
	// org (or per branch) for this model — the primitive behind invoice folios,
	// remission numbers, service-order tickets, etc. Each Sequence has a Key, a
	// Scope (org|branch) and a Format template ("A-{seq:06}"). A Column may bind
	// to a sequence via Column.Sequence so the next value is stamped
	// automatically on create; a wasm handler can also pull one via the
	// `sequence_next` host import. Optional — models without folios omit it.
	Sequences []Sequence `json:"sequences,omitempty"`

	// Snapshots declare columns the kernel fills on CREATE by copying values from
	// a related row (the product's cost and floor price at the moment of sale,
	// the parent order's branch and seller on each line). Every target column is
	// system-owned: it MUST be declared `protected`, and the kernel overwrites
	// whatever any write path supplied (generic /data, wasm data_mutate and
	// data_batch, actions), so the value cannot be forged and survives later
	// edits of the source. Optional. See Snapshot.
	Snapshots []Snapshot `json:"snapshots,omitempty"`

	// FormLayout declares declarative grouping for the model's native create/edit
	// form — collapsible sections on one scroll (mode "sections") or a step
	// wizard (mode "steps"). Columns bind to a section/step via Column.Section.
	// Pure UI metadata; the DDL and write planes ignore it. Nil = a flat form
	// (the legacy behaviour). See FormLayout.
	FormLayout *FormLayout `json:"form_layout,omitempty"`

	// OptionDisplay declares how this model's rows read as picker options:
	// title, subtitle, image, right-aligned metrics with format and tone
	// (own columns or values another addon contributes via option_metrics[])
	// and badges. Resolved server-side by the options endpoint into each
	// option's `display`. Nil = the plain option. See OptionDisplay.
	OptionDisplay *OptionDisplay `json:"option_display,omitempty"`

	// DocumentForms declares the guided, per-document-type create flow the SDK
	// renders instead of the generic create modal: one card per type (invoice,
	// credit note, payment receipt...), the type's own fields and an optional
	// line-items step. Pure UI metadata; the DDL and write planes ignore it.
	// Nil = the generic create modal (the legacy behaviour). See DocumentForms
	// and docs/document-forms.md.
	DocumentForms *DocumentForms `json:"document_forms,omitempty"`

	// Import declares the model's spreadsheet-import template: the columns of
	// the generated file and the headers accepted when reading it back. Nil
	// falls back to the spec the kernel derives from the model's importable
	// columns, so an addon only declares this to get friendlier headers,
	// example values, header aliases or generated cells. Pure UI/ingest
	// metadata; the DDL and write planes ignore it. See ImportSpec.
	Import *ImportSpec `json:"import,omitempty"`

	// Locking selects the row-locking strategy the kernel applies on Update.
	//   ""     — no extra locking (default; the legacy behaviour).
	//   "row"  — the kernel wraps the whole Update in a transaction and loads
	//            the target row with SELECT … FOR UPDATE before evaluating the
	//            column Constraints, so an increment-then-check guard (e.g.
	//            "quantity >= 0" after a concurrent decrement) is race-free: two
	//            transactions touching the same row serialise instead of both
	//            reading a stale value. Only meaningful together with column
	//            Constraints; harmless otherwise.
	Locking string `json:"locking,omitempty"`

	// ReasonRequired makes the kernel refuse a destructive operation on this
	// model unless the caller states WHY (PER-4): soft-deleting a row and/or
	// invoking the named actions (cancel, void, refund…). The reason travels in
	// the request (`reason` query/body/header on DELETE, `reason` in an action
	// payload) and is stamped on the canonical event (CanonicalEvent.Reason), so
	// the activity log answers who removed/cancelled what, when, and why. Nil =
	// no reason needed (the legacy behaviour). See ReasonRequired.
	ReasonRequired *ReasonRequired `json:"reason_required,omitempty"`

	// Ingest declares the model as the TARGET of a signed idempotent upsert sink
	// (RFC-04): an external replicator posts batches to a webhooks[] route whose
	// `do` is "upsert:<ThisModel>" and the kernel creates/updates rows by their
	// natural key with a monotonic cursor. Nil = no sink. See IngestSpec.
	Ingest *IngestSpec `json:"ingest,omitempty"`

	// AppendOnly marks the model as an append-only ledger: rows may be created
	// but never modified or removed. The kernel refuses every UPDATE and DELETE
	// on it (REST, the wasm data_mutate / data_batch imports and their `inc`
	// form) with the stable code "append_only", so a payment book, a stock or
	// audit ledger cannot be rewritten after the fact — a mistake is fixed with
	// a reversing row, not by editing history. Incompatible with a stage
	// machine (a stage is a mutation by definition) and with model extensions.
	AppendOnly bool `json:"append_only,omitempty"`

	// View makes the model read-only and backed by a SQL view instead of a
	// table: the kernel emits CREATE OR REPLACE VIEW from View.SQL (no table,
	// indices, RLS or seed) and refuses every create/update/delete/restore with
	// the stable code "read_only". The SELECT must expose the declared columns
	// (id and organization_id included); the tenant scope is applied by the
	// runtime on organization_id like any model. Use it for aggregates (totals
	// per product) that must be a first-class dynamic table with search, sort
	// and filters. Incompatible with append_only, a stage machine and extensions.
	View *ModelView `json:"view,omitempty"`

	// RowConditions gates the generic UPDATE and DELETE of the model on the
	// PERSISTED row, as data (see RowConditions): `update: {field: "id",
	// operator: "neq", value: 1}` protects a default row, `delete: {field:
	// "debt", operator: "lte", value: 0}` forbids deleting a customer that still
	// owes. Refused with 409 `row_condition_failed`; nil = ungated.
	RowConditions *RowConditions `json:"row_conditions,omitempty"`

	// Audit controls the kernel's audit-column standard (created_at, updated_at,
	// deleted_at, created_by_id, updated_by_id, deleted_by_id — docs/audit-columns.md).
	// The kernel adds those columns to EVERY model whether or not the manifest
	// declares them, so a migration may assume them. nil/true (the default) keeps
	// the standard; `audit: false` opts a purely technical table (a cache, a join
	// table nobody edits) out of the *who* columns and the soft-delete tombstone,
	// leaving only the historical created_at/updated_at pair. An append_only
	// model already gets the reduced ledger set (created_at, created_by_id).
	Audit *bool `json:"audit,omitempty"`

	// Rules declare CROSS-RECORD guards: predicates over the PARENT row this
	// model references by FK (a payment over a closed session, payments summing
	// past the order total). Evaluated inside the same transaction as the write
	// on every path (CRUD and wasm data_mutate/data_batch); a violation rolls it
	// back with 422 constraint_violation + ErrorKey. See CrossRule.
	Rules []CrossRule `json:"rules,omitempty"`

	// StageField names the column that carries the model's pipeline stage
	// (e.g. "stage"). Declaring it — together with Stages — turns the model
	// into a stage machine: the kernel derives a `status` display type for the
	// column from Stages (colour/label/order, no separate `options` needed) and,
	// on every Update that changes the column, validates the move against
	// Transitions and fires the matching OnTransition hooks. Empty = the model
	// has no stage machine (the default; flat models are unaffected).
	StageField string `json:"stage_field,omitempty"`

	// StageCheck opts the model into a database CHECK derived from Stages:
	// CHECK (stage_field IN (stage keys)), created NOT VALID so rows that predate
	// the machine never block the install; validate separately once the data is
	// clean. Needs StageField and Stages. Default false: the kernel then only
	// guards moves on its own write paths.
	StageCheck bool `json:"stage_check,omitempty"`

	// Stages enumerates the ordered lifecycle stages of the StageField column.
	// Each Stage supplies the value/label/colour the kernel projects onto the
	// derived `status` display. Empty = no stage machine (back-compat): the
	// Update path applies no transition restriction at all.
	Stages []Stage `json:"stages,omitempty"`

	// Transitions whitelists the allowed (from → to) stage moves. On an Update
	// that changes StageField, the kernel rejects a move that is not listed here
	// with HTTP 422 (invalid_transition). Only enforced when Stages is non-empty.
	Transitions []Transition `json:"transitions,omitempty"`

	// OnTransition declares Bitrix-style hooks the kernel fires AFTER a valid
	// stage move is persisted and BEFORE the canonical event. Each hook matches a
	// (from, to) pair ("*" = wildcard) and dispatches Do (a `wasm:`/`webhook:`/
	// `compiled:` handler reference) with the {before, after, actor, org} payload.
	OnTransition []TransitionHook `json:"on_transition,omitempty"`

	// Detail declares the panels of the record detail page (map, timeline,
	// chart, relation, stats or a federated custom component). Pure UI
	// metadata: the host serves it with the model's table metadata and needs
	// host capability "ui.detail_panels". Nil = the default detail page.
	Detail *ModelDetail `json:"detail,omitempty"`

	// TitleField / SubtitleField name the columns whose values head a record:
	// the detail page title and subtitle and the mobile card title/subtitle.
	// Each must be a declared column of this model. Empty = the SDK guesses.
	// Pure UI metadata.
	TitleField    string `json:"title_field,omitempty"`
	SubtitleField string `json:"subtitle_field,omitempty"`

	// CurrencyField names the text column of this model that holds the ISO
	// currency code of each ROW's money values (e.g. "currency_code"). Every
	// money column of the model is then presented in its own row's currency
	// instead of one ambient currency. Must be a declared text column. Empty =
	// by convention the column named "currency_code" when the model has one,
	// otherwise the model has no per-row currency. An explicit currency_field
	// or fixed currency on a column always wins over this model default.
	CurrencyField string `json:"currency_field,omitempty"`
}

// Stage is one lifecycle stage of a model's StageField column. The kernel
// projects the set onto the column's derived `status` display (each Stage
// becoming a value/label option with a colour), ordered by Order, so a board
// or a status badge renders without a separate `options` declaration.
type Stage struct {
	// Key is the stored column value for this stage (e.g. "in_progress").
	Key string `json:"key"`
	// Label is the human/i18n label rendered for the stage.
	Label string `json:"label,omitempty"`
	// Color is a colour token (e.g. "slate", "blue", "green") for the badge.
	Color string `json:"color,omitempty"`
	// Order positions the stage left-to-right on a board / in a status select.
	Order int `json:"order,omitempty"`
	// IsFinal marks a terminal stage (no outgoing transitions expected).
	IsFinal bool `json:"is_final,omitempty"`
	// Locked makes a record in this stage read-only: the kernel rejects an
	// Update that changes any field other than the stage itself (which still
	// has to follow a declared transition) and a Delete, with 422
	// `record_locked`. For documents that must not change once issued — a
	// posted journal entry, a stamped invoice. Writes from an action (wasm
	// data_mutate) are not this gate's business. Opt-in: IsFinal alone keeps
	// the record editable.
	Locked bool `json:"locked,omitempty"`
	// EditableWhenLocked lists the columns that stay writable while the record
	// sits in this `locked` stage (a delivered sale still accepts `notes`, a
	// stamped invoice its `payment_reference`). Every other column is refused
	// 422 record_locked. Only meaningful with Locked; the names must be
	// declared columns of the model. Empty = fully read-only (the default).
	EditableWhenLocked []string `json:"editable_when_locked,omitempty"`
}

// Transition is one allowed move between two stages of a stage machine. From
// and To are Stage keys; the kernel rejects any Update that moves the
// StageField to a (from, to) pair not present in the model's Transitions.
//
// The optional policy fields gate WHO may make the move and UNDER WHAT
// CONDITIONS; each is additive (a transition with only From/To behaves as
// before) and enforced by the generic Update path (REST/PATCH):
//   - Roles: the acting user must hold one of these org roles (403 otherwise).
//   - RequiresFields: columns that must be non-empty on the merged row
//     (persisted values overlaid with the incoming patch) for the move.
//   - Guard: a predicate `<arith> <op> <arith>` over the merged row's numeric
//     columns (same grammar as Constraint.Expr); false rejects the move.
//   - Approval: the move parks as a pending ApprovalRequest and only applies
//     once a user holding Approval.Roles approves it (e.g. cancelling a paid
//     sale, reopening a final stage).
//   - Reopen: marks a deliberate exit from an is_final stage (reopen a closed
//     conversation, archive a published campaign). Without Reopen or Approval
//     an exit from a final stage is flagged by the final_stage_outgoing rule.
//
// SCOPE: enforced by the generic Update path and, since K3b, by the wasm
// data_mutate / data_batch imports too (Config.WasmStagePolicy: warn by default,
// enforce to refuse/park; docs/wasm-abi.md § 14.11). A wasm action that must
// drive a roles/approval transition on purpose declares it with
// Action.stage_authority.
//   - SLA: how long a record may sit in the destination stage; informational
//     metadata projected to hosts (the kernel does not enforce the breach).
type Transition struct {
	From  string   `json:"from"`
	To    string   `json:"to"`
	Guard string   `json:"guard,omitempty"`
	Roles []string `json:"roles,omitempty"`
	// Permission names a capability ("orders.confirm") that also authorizes this
	// move: a user who holds it may make the transition without holding one of
	// Roles, so a single transition can be delegated without creating a role.
	// With both set, either is enough. Empty = only Roles (or nothing) gates it.
	Permission     string          `json:"permission,omitempty"`
	RequiresFields []string        `json:"requires_fields,omitempty"`
	Approval       *ApprovalPolicy `json:"approval,omitempty"`
	Reopen         bool            `json:"reopen,omitempty"`
	SLA            *TransitionSLA  `json:"sla,omitempty"`
}

// TransitionSLA is the time budget of the destination stage of a Transition.
type TransitionSLA struct {
	// Hours a record may stay in the destination stage before it is overdue.
	Hours int `json:"hours"`
	// OnBreach names what the host does on breach: "notify" (default) or
	// "escalate". Informational for the kernel.
	OnBreach string `json:"on_breach,omitempty"`
}

// TransitionHook is a declarative side effect the kernel fires when a record
// transitions between stages. From/To select the matching moves ("*" matches
// any stage).
//
// A hook carries Set, Do, or both — at least one is required:
//
//   - Set assigns fields on the transitioning row itself, with no handler
//     (Bitrix-style "on entering this stage, stamp these fields"). It is applied
//     BEFORE the row is persisted, so the writes ride the same Save and appear in
//     the Issue.updated canonical event (subscribers see them). Value semantics:
//     a scalar is assigned directly; on a json/array column a "+tag" string
//     appends idempotently and a "-tag" string removes. When Set is present Do
//     becomes optional; when both are present Set is applied before Do dispatches.
//   - Do references the handler to dispatch as
//     `wasm:<export>` | `webhook:<key>` | `compiled:<fn>`.
//
// When Required is true a Do dispatch failure rolls back the whole transition
// (HTTP 422); otherwise the failure is logged and the transition stands.
type TransitionHook struct {
	From     string         `json:"from"`
	To       string         `json:"to"`
	Set      map[string]any `json:"set,omitempty"`
	Do       string         `json:"do,omitempty"`
	Required bool           `json:"required,omitempty"`
}

// Formula declares a column on the owning model whose value the kernel
// computes from a pure arithmetic expression over the SAME row's other
// columns, evaluated before every create/update DB write. This is Tier-2 of
// the declarative compute engine (e.g. SalesOrderItem.subtotal =
// quantity * unit_price - discount), so the parent's Tier-1 rollup sums
// already-correct values.
//
// SECURITY: Expr is parsed with a strict allowlist — only identifiers
// ([A-Za-z_][A-Za-z0-9_]*) that resolve to real columns on the model,
// decimal numbers, whitespace, the operators + - * / and parentheses. Any
// other character (quotes, semicolons, comments, function calls) is rejected
// at validation time.
type Formula struct {
	// Target is the column this formula writes. Must be a declared column on
	// the owning model.
	Target string `json:"target"`
	// Expr is the arithmetic expression, e.g. "quantity * unit_price - discount".
	// Required for the arithmetic tiers; MUST be empty when Tier is 3 (the wasm
	// handler replaces the expression entirely).
	Expr string `json:"expr,omitempty"`
	// Tier selects the compute engine for this formula:
	//   0 / 2 — the default pure-arithmetic Tier-2 evaluator over Expr.
	//   3     — a wasm handler computes the value: the kernel invokes Handler
	//           with the (merged) row as payload and writes the returned value
	//           into Target. Use it when the computation needs data or logic an
	//           arithmetic expression cannot express (price-list resolution,
	//           tiered margins, rounding policies).
	Tier int `json:"tier,omitempty"`
	// Handler is the Tier-3 backend, "wasm:<export>" or "compiled:<fn>" — an
	// export the addon's wasm module declares, or a Go export of a compiled-in
	// module (runtime/compiled). Required (and only allowed) when Tier is 3. The
	// invocation is host-wired (dynamic.HookRegistry.SetFormulaInvoker); when no
	// invoker is configured the formula is skipped, never a hard failure.
	Handler string `json:"handler,omitempty"`
}

// Seed is a model's declarative default-data block. The installer inserts Rows
// on install, treating Key as the natural key for idempotency: a row is only
// inserted when no existing row (for the installing org) already carries that
// Key value. Key MUST name a declared column on the owning model; each entry in
// Rows is an object mapping column name → value.
type Seed struct {
	// Key is the column used for idempotency — the natural key the installer
	// matches on to decide whether a row already exists (upsert/skip).
	Key string `json:"key"`
	// Rows are the default records, each an object of column name → value.
	Rows []map[string]any `json:"rows"`
	// OnlyIfEmpty makes the host seed this model ONLY when the installing org
	// has no rows at all in the model's table (live OR soft-deleted). It is
	// evaluated once per install/upgrade, before any row is inserted, so a
	// multi-row seed is seeded whole or not at all. Optional; the zero value
	// keeps the pre-existing behaviour (seed every missing key). Use it for
	// "starter" data an org that already has its own rows must never receive
	// (e.g. a default branch in an org that already created its branches).
	// See docs/seed-contract.md.
	OnlyIfEmpty bool `json:"only_if_empty,omitempty"`
}

// ModelRelation is one inverse 1:N / N:M edge rooted at the owning Model. The
// host projects it into modelbase.TableMetadata.Relations so a detail page can
// list the owner's child records.
//
//	Kind = "one_to_many"  — the owner has many rows on Through; ForeignKey is
//	                        the column on Through pointing back at the owner.
//	Kind = "many_to_many" — Through is the target model joined to the owner;
//	                        ForeignKey is the join column pointing at the owner.
//
// Scope adds a static equality filter applied to the child query, which is what
// makes POLYMORPHIC children addressable: an Attachment table shared by many
// owners carries an `owner_model` discriminator, so a Customer's attachments
// relation declares Scope {"owner_model":"Customer"} alongside
// ForeignKey "owner_id". Empty Scope = no extra filter (the common case).
type ModelRelation struct {
	Name       string            `json:"name"`            // stable identifier, e.g. "vehicles"
	Kind       string            `json:"kind"`            // "one_to_many" | "many_to_many"
	Through    string            `json:"through"`         // child model key, e.g. "Vehicle"
	ForeignKey string            `json:"foreign_key"`     // child column pointing back, e.g. "customer_id"
	Scope      map[string]string `json:"scope,omitempty"` // static child filter for polymorphic children
	Label      string            `json:"label,omitempty"` // i18n key / human label for the panel

	// Readonly declares that the relation panel in the UI must not allow
	// creating/editing/deleting child rows. Used for relations pointing at an
	// append-only ledger (e.g. an inventory kardex). Optional; defaults false.
	Readonly bool `json:"readonly,omitempty"`

	// Embed declares that this relation is a COMPOSITION: its child rows are
	// part of the parent record (a document's LINES), so the record modal
	// renders them inline as a sub-table. Opt-in: the modal embeds ONLY the
	// relations that declare it. Relations pointing at large, independently
	// managed collections (stock movements, transfers, a kardex) must leave it
	// false so opening the parent never drags thousands of rows into the form;
	// they remain reachable from the model's own page / the detail view.
	// Optional; defaults false. Only meaningful for one_to_many.
	Embed bool `json:"embed,omitempty"`

	// CreateInline declares that the child rows are captured together with the
	// parent: the kernel's Create accepts them under `_children.<name>` and
	// writes parent + children in one call (all-or-nothing). Requires
	// kind one_to_many, embed true and not readonly. Optional; defaults false.
	CreateInline bool `json:"create_inline,omitempty"`

	// Min is the minimum number of child rows a create carrying `_children`
	// must send for this relation. Only with create_inline; >= 0.
	Min int `json:"min,omitempty"`

	// Addon is the key of the addon that owns the child model (`through`) when
	// it is not this manifest's own. With create_inline the kernel writes the
	// children of that addon's model in the parent's all-or-nothing create; the
	// addon must be listed in compatibility.requires (optional or not). Empty =
	// the child model is of this manifest. Optional.
	Addon string `json:"addon,omitempty"`

	// Widget names a registered frontend relation widget that renders this
	// relation instead of the default inline sub-table (it receives the live
	// form values). Pure UI metadata; empty = the default sub-table. Optional.
	Widget string `json:"widget,omitempty"`

	// Rollups declare PARENT columns whose value is an aggregate over this
	// relation's child rows (Tier-1 of the declarative compute engine, akin to
	// a Salesforce Roll-Up Summary or an Odoo stored computed field). On every
	// child create/update/delete the kernel recomputes each rollup target on
	// the affected parent via a single UPDATE. Optional — relations without
	// aggregates omit it. Only meaningful for one_to_many. See Rollup.
	Rollups []Rollup `json:"rollups,omitempty"`

	// Summary declares a VIRTUAL list column on the owner that shows a short
	// summary of this relation's child rows (the products of an order, the
	// lines of a quote). The kernel resolves it in the list query with ONE
	// batched query per page, scoped like the child model's own list. Stores
	// nothing (no DDL). Optional; only meaningful for one_to_many. See
	// RelationSummary.
	Summary *RelationSummary `json:"summary,omitempty"`
}

// RelationSummary declares a virtual column of the PARENT model that the list
// serves as a short summary of one relation's child rows: each visible child is
// rendered through Template, at most Limit of them, plus the total so the UI can
// say "+N more". It is the display sibling of Rollup (which folds the children
// into a number stored on a parent column).
//
// SECURITY: the kernel reads the children as the CALLER would list the child
// model: the child model's list permission, its organization / branch / data
// owner scope and its per-column read permissions all apply, the rows are
// limited to the parents on the page (a single query, never one per row) and at
// most Limit rows per parent. A child the caller cannot read, a placeholder
// over a column the caller cannot read, or a child model that is not installed
// yields no summary (the key is omitted), never partial data.
type RelationSummary struct {
	// Key is the name of the virtual column on the parent (lower_snake_case).
	// It must not collide with a column of the parent or another summary.
	Key string `json:"key"`
	// Label is the column header (i18n key or text). Empty = the relation label.
	Label string `json:"label,omitempty"`
	// Template renders one child row: literal text with {column} placeholders
	// naming columns of the child model, e.g. "{quantity} x {product_name}".
	// Required. Braces cannot be literals.
	Template string `json:"template"`
	// Limit is how many child rows are shown per parent. 0 = 3; at most 10.
	Limit int `json:"limit,omitempty"`
	// OrderBy is the child column the rows are ordered by (before the id, which
	// breaks ties). Empty = the id.
	OrderBy string `json:"order_by,omitempty"`
	// Order is asc (default) | desc.
	Order string `json:"order,omitempty"`
	// Separator joins the visible items in the plain-text form. Empty = ", ".
	Separator string `json:"separator,omitempty"`
	// ReadPermission, when set, is the permission needed to see the column; it
	// is enforced like a column's read_permission (the key is removed from the
	// rows of a caller without it and the child query is not run).
	ReadPermission string `json:"read_permission,omitempty"`
	// CardRole is the role of the column in the mobile record card
	// (title|subtitle|metric|status|hidden), as Column.card_role. Pure UI.
	CardRole string `json:"card_role,omitempty"`
}

// Rollup declares a PARENT column whose value the kernel maintains as an
// aggregate (sum/count/avg/min/max) over the child rows of the relation it is
// attached to. This is Tier-1 of the declarative compute engine.
//
// Either From (a single child column) or Expr (a child arithmetic expression)
// supplies the aggregated value; fn=count ignores both. Exactly one of
// From/Expr may be set (count may omit both).
//
// SECURITY: Expr goes RAW into the aggregate SQL, so it is parsed with the
// same strict arithmetic allowlist as Formula.Expr (identifiers resolving to
// real child columns, decimal numbers, + - * / and parentheses only). Any
// other character is rejected at validation time, and every identifier is
// double-quoted when the SQL is built.
type Rollup struct {
	// Target is the PARENT column the aggregate is written to. Must be a
	// declared column on the model owning the relation.
	Target string `json:"target"`
	// Fn is the aggregate function: sum (default) | count | avg | min | max.
	Fn string `json:"fn,omitempty"`
	// From is a single child column to aggregate. Mutually exclusive with Expr.
	From string `json:"from,omitempty"`
	// Expr is a child arithmetic expression to aggregate, e.g.
	// "subtotal + tax_amount". Mutually exclusive with From.
	Expr string `json:"expr,omitempty"`
}

// Column is a single physical column declaration.
//
// Beyond the DDL plane (Name/Type/PrimaryKey/NotNull/Default) the struct also
// carries OPTIONAL display hints the host projects onto the served
// modelbase.ColumnDef so the SDK can render a column richly (a clickable URL,
// the creator's avatar, a currency, a status badge) without per-app wiring.
// These hints are pure UI metadata: they never touch the SQL/DDL plane — the
// installer ignores them exactly as it ignores Label and Comment.
type Column struct {
	Name       string      `json:"name"`
	Type       string      `json:"type"`
	PrimaryKey bool        `json:"primary_key,omitempty"`
	NotNull    bool        `json:"not_null,omitempty"`
	Default    interface{} `json:"default,omitempty"`
	Label      string      `json:"label,omitempty"`
	Comment    string      `json:"comment,omitempty"`

	// Display selects the cell renderer the SDK applies to the column's
	// values, mapping to modelbase.ColumnDef.CellStyle. Examples: url, email,
	// phone, currency, creator, status, badge, tags, color, code, percent,
	// image, boolean, date. Empty = inferred from name/type (see auto-detect
	// in dynamic.DeriveTableColumns) or the plain text fallback.
	Display string `json:"display,omitempty"`
	// Widget selects the FORM input the SDK renders for this column in the
	// create/edit modal, mapping to modelbase.FieldDef.Type/Widget. It is the
	// DDL-agnostic input plane (Display is the read-only cell plane): a column
	// stored as `text` can declare widget "image" or "upload" so a product
	// photo / logo / attachment renders a file picker (upload → store → save
	// the URL) instead of a raw text box. Other useful values: textarea,
	// select, email, url, date, number, boolean, dynamic_select. Empty = the
	// host infers the widget from the storage type plus the name heuristics in
	// dynamic.DeriveFormFields (which already promote logo/image/photo columns
	// to a picker). Pure UI metadata; ignored by the DDL plane.
	Widget string `json:"widget,omitempty"`
	// DisplayConfig carries renderer-specific options (maps to
	// modelbase.ColumnDef.StyleConfig). Common keys: label_field, url_field,
	// currency, decimals, base_path, new_tab, name_field, max_length.
	// A `base_path` here is additionally projected onto ColumnDef.BasePath.
	DisplayConfig map[string]interface{} `json:"display_config,omitempty"`
	// Tooltip is a path to the primary text rendered on hover/secondary slot
	// (e.g. the creator's name). Maps to modelbase.ColumnDef.Tooltip.
	Tooltip string `json:"tooltip,omitempty"`
	// Description is a path to a subtitle (e.g. the creator's email). Maps to
	// modelbase.ColumnDef.Description.
	Description string `json:"description,omitempty"`

	// Ref turns the column into a FOREIGN-KEY picker: it names the target
	// model key or table (e.g. "Customer" or "addon_customers") the column
	// points at. The host projects it onto modelbase.ColumnDef.Ref /
	// modelbase.FieldDef.Ref so the SDK renders a searchable dynamic_select
	// in the native create/edit form (resolving options against
	// `/api/options/:Ref`) — no per-app action required. It is the explicit,
	// declarative twin of the host's belongs_to auto-derivation: an author
	// states the relation directly on the column instead of relying on name
	// heuristics. Pure UI metadata; the DDL/install plane ignores it.
	Ref string `json:"ref,omitempty"`
	// Multiple opts a Ref column into the MULTI-select picker (SDK
	// DynamicMultiSelectField) instead of the default single-value
	// dynamic_select — the column's value is then a plain JSON array of
	// target ids, so the backing column type must be jsonb. Only meaningful
	// alongside Ref; pure UI metadata, ignored by the DDL plane.
	Multiple bool `json:"multiple,omitempty"`
	// Options declares a STATIC select for the column: a fixed value/label
	// choice list (with optional icon/color/image visuals per FieldOption,
	// from #127) the host projects onto modelbase.ColumnDef.Options /
	// modelbase.FieldDef.Options so the SDK renders a plain select in the
	// native create/edit form — again with no custom action. Use Ref for a
	// relation picker and Options for a hardcoded enum (status, type, …).
	// Both are pure UI metadata and never touch the SQL/DDL plane.
	//
	// Options may ALSO be the OBJECT form (DynamicOptions): a dependent-picker
	// declaration {source, filter_by, value, label_ref, description} that the
	// host projects onto modelbase.FieldOptionsConfig so a dynamic_select column
	// scopes its candidates by a sibling field and resolves its label from a
	// related model. The array form (static enum) and object form (dynamic
	// source) are mutually exclusive on one column.
	Options FieldOptions `json:"options,omitempty"`
	// Scan opts the column's create/edit form field into CAMERA BARCODE SCANNING:
	// the SDK shows a camera button that scans a barcode to FILL the input fast
	// (e.g. a product SKU) when the browser supports it. The host projects it
	// onto modelbase.ColumnDef.Scan → FieldDef.Scan. Country/business-agnostic UI
	// metadata; the DDL/install plane ignores it. Optional.
	Scan bool `json:"scan,omitempty"`
	// DependsOn names a SIBLING column whose current value supplies the cascade
	// `filter_value` for this column's dependent picker (used with the
	// Options object form). The host projects it onto modelbase.ColumnDef.DependsOn
	// (json `depends_on`) so the SDK re-fetches the options whenever the
	// depended-on field changes. Empty = no cascade (lists everything). Optional.
	DependsOn string `json:"depends_on,omitempty"`
	// OptionFilter hides options of this column's relation / dynamic picker
	// (e.g. {"field":"status","not_in":["cancelada"]}). Evaluated by the SDK over
	// the extra columns /options returns, so list them in the options object's
	// extra_columns. Pure UI metadata; the DDL plane ignores it. Optional.
	OptionFilter OptionFilter `json:"option_filter,omitempty"`
	// OptionFitment declares that this picker's options are checked for FIT
	// against a subject chosen elsewhere in the same form (see OptionFitment):
	// the SDK flags or hides the options whose attributes the organization's
	// fitment rules do not accept for that subject. Pure UI metadata; the
	// DDL/install plane ignores it. Optional.
	OptionFitment *OptionFitment `json:"option_fitment,omitempty"`
	// OptionsSource declares a DYNAMIC select for the column: instead of a
	// hardcoded Options list, it names a PROVIDER key (e.g.
	// "registered_models", "installed_addons") the HOST registers and resolves
	// at metadata-serve time, materialising the localized value/label list
	// onto the served modelbase Options. The kernel itself implements no
	// providers — it only carries the key through the v3 → host conversion
	// (manifest.ColumnDef.OptionsSource → modelbase OptionsSource) so any host
	// in the ecosystem can plug its own sources. Open enum (schema pattern
	// ^[a-z][a-z0-9_]*$): an unknown key simply yields no options on hosts
	// that don't register it. Use Ref for a row-level relation picker, Options
	// for a hardcoded enum, OptionsSource for host-computed lists. Pure UI
	// metadata; the DDL/install plane ignores it.
	OptionsSource string `json:"options_source,omitempty"`

	// Constraints declare GUARD predicates the kernel evaluates inside the
	// create/update transaction, BEFORE the row is written. Each is a boolean
	// comparison over the SAME row's columns (e.g. "quantity >= 0" or
	// "price >= cost"); a false result aborts the write with a 422 carrying the
	// ErrorKey. This is the declarative twin of a CHECK constraint that the
	// kernel enforces at the application layer so an addon gets stock-never-
	// negative / price-≥-cost without a wasm handler or raw db_exec. Combine with
	// the owning Model.Locking = "row" to make an increment-then-check guard
	// safe under concurrency (SELECT … FOR UPDATE). Optional; the SAME strict
	// arithmetic allowlist as Formula.Expr governs each side of the comparison.
	Constraints []Constraint `json:"constraints,omitempty"`

	// Grant redeems a supervisor authorization carried by THIS column (an id the
	// POS obtained with a PIN) on create, and records the result in a protected
	// flag column the model's formulas / guards read. See GrantBinding.
	Grant *GrantBinding `json:"grant,omitempty"`

	// Sequence binds this column to one of the owning Model.Sequences by key: on
	// create, when the column is empty, the kernel stamps the next formatted
	// folio value automatically. The column is treated as system-generated (like
	// Readonly) for form derivation. Empty = the column carries no auto-folio.
	Sequence string `json:"sequence,omitempty"`

	// Generated declares a POSTGRES STORED GENERATED column: a pure arithmetic
	// expression over OTHER columns of the SAME row (e.g. "quantity - reserved")
	// that Postgres maintains on every write. The kernel emits it as
	// `GENERATED ALWAYS AS (<expr>) STORED`, so the value is path-independent and
	// SQL-native (filters/sorts/aggregates/exports in the database, no compute
	// hook or wasm handler). The expression is validated with the SAME strict
	// arithmetic allowlist as Formula.Expr (computeexpr): only +-*/, parentheses,
	// numbers, and identifiers resolving to sibling columns — no self-reference.
	// A STORED generated column is INCOMPATIBLE with Default and NotNull: the DDL
	// carries no DEFAULT and is never declared NOT NULL (Postgres rejects both on
	// a generated column). Empty = ordinary column. Optional.
	Generated string `json:"generated,omitempty"`

	// VisibleWhen declares CONDITIONAL VISIBILITY for this column in the native
	// create/edit modal: the SDK renders the field only when a SIBLING field's
	// current value matches the predicate. It is pure UI-plane metadata (like
	// Widget/Display) the host projects onto modelbase.ColumnDef/FieldDef.VisibleWhen
	// — the DDL and write planes ignore it. A hidden field's value never gates
	// submit (no required-check while hidden). Shape:
	//   "visible_when": {"field": "rule_scope", "equals": "product"}
	//   "visible_when": {"field": "rule_scope", "in": ["product", "category"]}
	// Empty = always visible. Optional.
	VisibleWhen *VisibleWhen `json:"visible_when,omitempty"`

	// VisibleFor declares ORG-LEVEL relevance for this column: it only matters
	// to organizations that have any of the listed addons enabled or any of the
	// listed capabilities provided (see VisibleFor). It combines with
	// VisibleWhen, and with both predicates of the column's section, by AND.
	// The host resolves it, never the client; existing data is never hidden by
	// it; the DDL and write planes ignore it. Not allowed on a not_null column
	// without default (unless readonly) nor on extension columns. Shape:
	//   "visible_for": {"addons": ["warehouse"], "capabilities": ["commerce.shipping.rates"]}
	// Nil = relevant for every organization. Optional.
	VisibleFor *VisibleFor `json:"visible_for,omitempty"`

	// Searchable asks the installer for a btree index on this column and makes
	// it a list filter / facet candidate. Meant for extension characteristics
	// (a tire's rim diameter) that are searched by value. Scalar types only.
	// Optional.
	Searchable bool `json:"searchable,omitempty"`

	// Section assigns this column to a form_layout section/step by its key: the
	// SDK places the field's input inside the matching Model.FormLayout.Sections
	// entry (a collapsible block in mode "sections", a wizard step in mode
	// "steps"). Columns without a Section fall into an implicit "General" block
	// (or the first declared one). It is pure UI-plane metadata the host projects
	// onto modelbase.ColumnDef/FieldDef.Section — the DDL and write planes ignore
	// it. Empty = the implicit General block. Optional.
	Section string `json:"section,omitempty"`

	// Translatable marks this text/varchar column as a source field whose
	// alternate-locale values live in the model's `translations` jsonb column.
	// It is the canonical declaration; Model.translation_fields is a
	// compatibility alias and both yield the same set (Model.TranslatableFields).
	// Pure metadata: it never touches the DDL plane.
	Translatable bool `json:"translatable,omitempty"`

	// ShowInTable shows a KERNEL-MANAGED column in the list table. The kernel owns
	// id, created_at and updated_at (it injects and stamps them on every model),
	// so by default a declaration of one only documents the physical shape and
	// the column is NOT shown. `show_in_table: true` on one of those three opts it in:
	// the table gets a sortable column after the declared ones (label/type/
	// cell_style/visibility honoured; the form never gets it, nor does the DDL).
	// It is only valid on those columns (every other column already shows unless
	// `visibility` hides it) and not with visibility "modal" or "list". Absent =
	// unchanged behaviour.
	ShowInTable bool `json:"show_in_table,omitempty"`

	// Visibility scopes where the column is rendered, with the same closed set
	// as the host ColumnDef.Visibility:
	//   ""/"all" — everywhere (default);
	//   "table"  — only the list/index table (left out of the create/edit form
	//              and of embedded line subtables);
	//   "modal"  — only the create/edit form;
	//   "list"   — only API payloads: no table column, no form field.
	// Pure UI-plane metadata: the value is still stored, read and written. Use
	// "list" for an internal mirror (money in minor units next to its currency
	// column) that the user never needs to see. Optional.
	Visibility string `json:"visibility,omitempty"`

	// DisplayFor declares that this column is the denormalized display text of
	// the relation column it names (e.g. customer_name with display_for
	// "customer_id"). It must name another column of the same model that
	// carries a Ref. The SDK does not render it as a separate field in the
	// record detail when the relation column is visible (it would duplicate the
	// resolved relation label) and may use it as the relation's label in
	// tables. Pure UI metadata: the value is still stored, read and written.
	// Optional.
	DisplayFor string `json:"display_for,omitempty"`

	// CardRole assigns this column a role in the mobile record card: "title",
	// "subtitle", "metric" (up to three inline figures), "status" (badge) or
	// "hidden" (left out of the card). Empty = the SDK decides heuristically.
	// Pure UI metadata. Optional.
	CardRole string `json:"card_role,omitempty"`

	// Readonly marks a SYSTEM-GENERATED column: a value the addon/host populates
	// (e.g. an id or number a remote API returns after a write), NOT something a
	// user types. It is pure UI-plane metadata that the host projects onto
	// modelbase.ColumnDef.Readonly / FieldDef.Readonly so DeriveFormFields
	// EXCLUDES the column from the create form and marks it read-only in edit;
	// the column still renders normally in tables/kanban/detail. The DDL and
	// write planes ignore it — an addon (or a compute rule) writes the value
	// server-side as usual. Use it for columns filled by an outbound sync, an
	// external id, or any value the user must never hand-edit.
	Readonly bool `json:"readonly,omitempty"`

	// Protected marks a column that a GENERIC create/update (a bare PATCH/POST
	// against the model's HTTP endpoint) must NEVER write, regardless of the
	// caller's role or update permission — unlike Readonly (UI-only guidance),
	// this is a SERVER-ENFORCED write gate. Use it for a state-machine field
	// (paired with Model.StageField/Stages) or any column whose only valid
	// mutation path is a declared business action (e.g. a return's
	// refund_outcome, only settable by an "approve_refund"/"reject_refund"
	// action, never a direct attribute edit that skips the action's own
	// business gate). The column still reads normally everywhere.
	//
	// Enforcement lives at the generic dynamic.Service.Create/Update boundary
	// (the ONLY path a bare authenticated PATCH can reach): a Protected column
	// present in the caller's input is always rejected with a validation error,
	// with NO bypass — not by role, not by permission grant. A declared Action
	// (ActionDef) is unaffected: action handlers write through the wasm
	// data_mutate host import, an entirely separate write path the generic
	// gate never intercepts, so the action's own business logic (its
	// requires_state gate, its handler code) remains the sole way to change
	// the value. Optional; defaults false (fully backward compatible).
	Protected bool `json:"protected,omitempty"`

	// ReadPermission makes the column readable only by callers holding this
	// permission (e.g. "inventory.product.view_cost"). Without it the server
	// REMOVES the column from every read surface — list, get, export,
	// options/search projections, related-model expansions, AI data tools and
	// the payloads the host forwards to clients — and rejects a filter, sort,
	// group or aggregate over it with 403 (code "column_read_denied"). Use it
	// to hide costs or margins from a kiosk, a POS cashier or a BI role that
	// may still read the rest of the record. Writes are unaffected. The value
	// is a dotted permission key (the rbac.permissions[].key shape); a key
	// under this addon's own prefix must be declared in rbac.permissions.
	// Empty = readable by whoever may read the record (backward compatible).
	ReadPermission string `json:"read_permission,omitempty"`

	// WritePermission makes the column writable only by callers holding this
	// permission (e.g. "billing.invoice.set_discount"). The dynamic create/update
	// REJECTS a changed value from a caller without it with 403 (code
	// "column_write_denied"); a value the caller merely echoes back unchanged
	// (an edit form posts every field) is dropped instead of failing the save.
	// Reads are unaffected (use read_permission to hide a column). Declared actions
	// write through their own path and are not gated. Same dotted key shape as
	// read_permission; a key under this addon's own prefix must be declared in
	// rbac.permissions. Empty = writable by whoever may write the record.
	WritePermission string `json:"write_permission,omitempty"`

	// RejectDeletedRef, on a column with a Ref, makes a CREATE fail when the
	// referenced row exists but is soft-deleted (deleted_at set): a NEW sale
	// line must not point at a product removed from the catalog (QA 7Leguas
	// VEN-N08). Enforced by dynamic.Service.Create (POST /data, 422 not_found)
	// and, when the host wires wasm.Host.WithCreateCheck, by data_mutate /
	// data_batch creates (invalid_reference). OPT-IN: documents that must
	// keep pointing at history — a return line for a product deleted after the
	// sale, a credit note — leave it unset. Updates are never affected.
	RejectDeletedRef bool `json:"reject_deleted_ref,omitempty"`

	// Validation is the write-time constraint the kernel enforces on create/
	// update (regex / min / max / custom) and the SDK pre-flights in the form.
	// Same shape as ActionField.validation. Nil = no extra rules (not_null
	// still applies as `required`). Optional.
	Validation *FieldValidation `json:"validation,omitempty"`
}

// VisibleWhen is a single-sibling conditional-visibility predicate for a form
// field in the native create/edit modal. Field names the OTHER field whose
// current value drives visibility; the owning field is shown when that value
// equals Equals (exact string match) OR is a member of In (any-of). When both
// are set In wins. It is pure UI metadata — the kernel only carries it through
// the v3 → host conversion onto modelbase.ColumnDef/FieldDef.VisibleWhen; the
// SDK does the actual show/hide against the live form values. JSON tags match
// the host contract so the block round-trips byte-for-byte.
type VisibleWhen struct {
	// Field is the sibling field key whose value drives visibility.
	Field string `json:"field,omitempty"`
	// Equals shows the owning field when the sibling value == this string.
	Equals string `json:"equals,omitempty"`
	// In shows the owning field when the sibling value is one of these strings.
	In []string `json:"in,omitempty"`
	// Class shows the owning field when the record's category carries this
	// attribute class (Model.AttributeClasses, assigned to categories as data
	// by each organization). Used alone, without Field. See
	// CONTRACT-item-master.md §3.2.
	Class string `json:"class,omitempty"`
}

// VisibleFor is an ORG-level visibility predicate for a column or a form
// section: relevant only when the organization has ANY of the listed addons
// enabled OR ANY of the listed capabilities provided.
//
//   - It is organization-level: it says nothing about the record being edited
//     (that is VisibleWhen). The two combine by AND: visible_for AND the
//     field's visible_when AND the section's visible_when.
//   - The HOST resolves it against its own installation state, never the
//     client; the kernel carries it through the v3 → host conversion
//     (manifest.ColumnDef / manifest.FormSectionDef) and does not serve it.
//   - Existing data is never hidden by it: a field that holds a value stays
//     visible even when the predicate is not met.
//   - The DDL and write planes ignore it: the column always exists and accepts
//     writes.
//
// Keys are SOFT references: an addon or capability this manifest does not
// declare is allowed.
type VisibleFor struct {
	// Addons lists addon keys; any one enabled in the organization is enough.
	Addons []string `json:"addons,omitempty"`
	// Capabilities lists capability keys (e.g. "commerce.shipping.rates"); any
	// one provided by an enabled addon is enough.
	Capabilities []string `json:"capabilities,omitempty"`
}

// SatisfiedBy reports whether the predicate holds for an organization. addon
// answers "is this addon enabled", capability "is this capability provided".
// A nil or empty predicate always holds. It FAILS OPEN: a non-empty list whose
// resolver is nil (a host that cannot answer it) counts as met, so an upgrade
// never makes fields vanish.
func (v *VisibleFor) SatisfiedBy(addon func(string) bool, capability func(string) bool) bool {
	if v == nil || (len(v.Addons) == 0 && len(v.Capabilities) == 0) {
		return true
	}
	if (len(v.Addons) > 0 && addon == nil) || (len(v.Capabilities) > 0 && capability == nil) {
		return true
	}
	return slices.ContainsFunc(v.Addons, addon) || slices.ContainsFunc(v.Capabilities, capability)
}

// FormLayout declares declarative GROUPING for the model's native create/edit
// form. Mode "sections" renders the Sections as titled, collapsible blocks on a
// single scroll; mode "steps" renders them as a step-by-step wizard (the SDK
// validates step-by-step). A section and a step share the SAME FormSection
// shape — the mode only changes how the SDK presents them. Columns assign
// themselves to a section/step via Column.Section == FormSection.Key; unassigned
// columns fall into an implicit "General" block. It is pure UI metadata — the
// kernel only carries it through the v3 → host conversion onto the served
// form_layout; the DDL and write planes ignore it. Nil = a flat form (legacy).
type FormLayout struct {
	// Mode selects the presentation: "sections" (collapsible blocks in one
	// scroll, the default) or "steps" (a wizard, one section per step).
	Mode string `json:"mode"`
	// Sections is the ordered list of blocks (mode "sections") or steps
	// (mode "steps").
	Sections []FormSection `json:"sections"`
}

// FormSection is one block of the create/edit form, reused for both a
// collapsible section (mode "sections") and a wizard step (mode "steps").
// Columns bind to it via Column.Section == Key. Title/Description may be a
// literal or an i18n key the host's localized transformer resolves at serve
// time (the SAME mechanism as column/action labels). JSON tags match the host
// contract so the block round-trips byte-for-byte.
type FormSection struct {
	// Key is the stable identifier of the section/step, unique within the
	// model. Columns reference it via Column.Section.
	Key string `json:"key"`
	// Title is the human header (literal text or an i18n key).
	Title string `json:"title,omitempty"`
	// Description is optional secondary text under the title (literal or i18n key).
	Description string `json:"description,omitempty"`
	// Collapsed renders the block initially collapsed in mode "sections".
	// Ignored in mode "steps".
	Collapsed bool `json:"collapsed,omitempty"`
	// VisibleWhen declares CONDITIONAL VISIBILITY for the whole section: the SDK
	// hides the entire block (all its fields) when the predicate is false against
	// the live form values, using the SAME {field, equals?, in?} shape as
	// Column.VisibleWhen. Pure UI metadata — the kernel only carries it through
	// the v3 → host conversion onto the served form_layout; the SDK does the
	// actual show/hide. Nil = always visible.
	VisibleWhen *VisibleWhen `json:"visible_when,omitempty"`
	// VisibleFor declares ORG-LEVEL relevance for the whole section, with the
	// SAME shape and rules as Column.VisibleFor: combined with VisibleWhen by
	// AND, resolved by the host and never by the client, never hides existing
	// data, ignored by the DDL and write planes. Only valid in a model's
	// form_layout with mode "sections" (not in steps, connectors[],
	// edge_devices[] or a model with extends). Nil = every organization.
	VisibleFor *VisibleFor `json:"visible_for,omitempty"`
	// Assist declares an AI-ASSISTED step: the SDK renders a provider-driven
	// panel inside this section (button or auto-run) that sends the listed
	// input fields to the host's assist provider and merges the returned
	// output fields into the form, showing progress while it works. The
	// kernel only carries it through; the host owns the provider registry
	// and the SDK the panel. Nil = a plain section.
	Assist *FormAssist `json:"assist,omitempty"`
	// Blocks are non-input elements of a CONNECTOR setup step: the per-org
	// webhook URL to paste in the provider's panel, instructions with links,
	// and verification actions with a visible result. Only valid inside
	// connectors[].form_layout; see FormBlock (connector_blocks.go).
	Blocks []FormBlock `json:"blocks,omitempty"`
}

// FormAssist is the declaration of an AI-assisted form step (see
// FormSection.Assist).
type FormAssist struct {
	// Provider is the host-registered assist provider key (e.g.
	// "brand.website_dna"). The host maps it to an implementation.
	Provider string `json:"provider"`
	// Label / Description are the button text and helper copy (literal or
	// i18n key).
	Label       string `json:"label,omitempty"`
	Description string `json:"description,omitempty"`
	// Input lists the form fields sent to the provider; Output the fields the
	// provider may fill. Both are column names of the owning model.
	Input  []string `json:"input,omitempty"`
	Output []string `json:"output,omitempty"`
	// Trigger: "button" (default) renders a call-to-action; "auto" runs the
	// provider as soon as the step opens with every input filled.
	Trigger string `json:"trigger,omitempty"`
}

// ReasonRequired is the model-level "mandatory reason" policy (PER-4).
type ReasonRequired struct {
	// Delete requires a reason on DELETE /dynamic/:model/:id.
	Delete bool `json:"delete,omitempty"`
	// Actions are the keys of actions targeting this model that require a
	// reason in their payload (`reason`). Each must be a declared action whose
	// target_model is this model.
	Actions []string `json:"actions,omitempty"`
	// MinLength is the minimum trimmed length of the reason (default 3).
	MinLength int `json:"min_length,omitempty"`
}

// Sequence declares one atomic counter the kernel maintains for the owning
// model, formatted through a template. The counter increments atomically
// (UPDATE … RETURNING) so concurrent creates never collide on a folio.
type Sequence struct {
	// Key is the sequence identifier, unique within the model (e.g. "invoice").
	// A Column binds to it via Column.Sequence, and the wasm `sequence_next`
	// import addresses it by (model, key).
	Key string `json:"key"`
	// Scope selects the counter's partitioning: "org" (one counter per
	// organization, the default), "branch" (one counter per branch, so each
	// branch has its own folio series) or "column" (one counter per distinct
	// value of ScopeColumn: a fiscal series per issuer, a file number per
	// clinic). Empty = "org".
	Scope string `json:"scope,omitempty"`
	// ScopeColumn names the model column whose value partitions the counter.
	// Required when Scope is "column", forbidden otherwise. The column must be
	// declared on the model; an empty value on create falls back to the org-wide
	// partition.
	ScopeColumn string `json:"scope_column,omitempty"`
	// Period restarts the counter: "none" (default, never), "year", "month" or
	// "day" (UTC calendar). A daily order ticket, a yearly file number. The
	// matching {yyyy}/{yy}/{mm}/{dd} format tokens render the period.
	Period string `json:"period,omitempty"`
	// Gapless makes the numbering gap-free: the counter increments INSIDE the
	// transaction that inserts the numbered row, so a failed insert releases the
	// number (the default autocommit counter may skip one). Concurrent creates
	// of the same partition serialize on the counter row. A gapless sequence is
	// consumed only by its bound columns (create / transition); the standalone
	// `sequence_next` import refuses it, since a guest failure after the call
	// would burn the number.
	Gapless bool `json:"gapless,omitempty"`
	// AssignOn selects when the bound columns are stamped: "create" (default)
	// or "transition:<stage>" — the number is issued when the record enters that
	// stage of the model's stage machine (a fiscal folio at "issued", not at
	// "draft"). Drafts then carry no number and cannot burn one.
	AssignOn string `json:"assign_on,omitempty"`
	// Format is the template rendered around the numeric value. It MUST contain
	// exactly one `{seq}` or zero-padded `{seq:0N}` placeholder (e.g. "A-{seq:06}"
	// → "A-000042"). Optional tokens: {yyyy} {yy} {mm} {dd} (the period's date,
	// need a matching Period) and {scope} (the ScopeColumn value, or the branch
	// id). Any other text is emitted verbatim.
	Format string `json:"format"`
}

// Snapshot copies columns from a related row onto the new row at CREATE time.
//
//	{"from": "product_id", "fields": {"min_price": "min_price_at_sale", "cost_price": "unit_cost"}}
//
// From names a column of the same model that carries a `ref` (the related
// table); Fields maps a source column of that table to the target column on
// this model. The lookup is scoped to the writer's organization when the source
// table is tenant-scoped. A missing source row or an empty ref leaves the
// targets unset (the write is not refused). Targets must be declared
// `protected`. Snapshots run before the model's formulas, so a formula or guard
// can read the copied values (price_shortfall = f(min_price_at_sale, ...)).
type Snapshot struct {
	// From is the ref column on this model identifying the source row.
	From string `json:"from"`
	// Fields maps source column -> target column on this model.
	Fields map[string]string `json:"fields"`
}

// GrantBinding turns the column it sits on into a supervisor-authorization slot.
// When the column holds an approval id on create, the kernel redeems that PIN
// grant (single use; same org, kind=pin of Policy, requested by the writer, still
// fresh) — but only when the authorization is actually needed, i.e. some
// ContextGte expression is positive. On success the numeric flag column Sets is
// stamped 1; on failure the write is refused (approval_invalid). When no
// authorization is needed the id is ignored and Sets stays 0.
type GrantBinding struct {
	// Policy is the PIN policy the grant must have been issued for.
	Policy string `json:"policy"`
	// Sets is the protected numeric column stamped 1 on a redeemed grant.
	Sets string `json:"sets"`
	// ContextEq maps a key of the grant's recorded context to a column of this
	// row whose value must equal it (anchors the grant to a product, ...).
	ContextEq map[string]string `json:"context_eq,omitempty"`
	// ContextGte maps a context key to an arithmetic expression over this row:
	// the amount the grant must cover (e.g. the per-unit shortfall).
	ContextGte map[string]string `json:"context_gte,omitempty"`
}

// Constraint is one declarative GUARD predicate on a column: a boolean
// comparison the kernel evaluates before every create/update write.
//
// SECURITY: Expr is a single comparison `<arith> <op> <arith>` where op is one
// of >= <= > < == != (and `=` as an alias for ==). Each side is parsed with the
// SAME strict arithmetic allowlist as Formula.Expr (identifiers resolving to
// real columns, decimal numbers, + - * / and parentheses only), so a constraint
// can never inject SQL — it is evaluated in Go against the row's numeric values.
type Constraint struct {
	// Expr is the guard predicate, e.g. "quantity >= 0" or "price >= cost".
	Expr string `json:"expr"`
	// ErrorKey is the i18n key / stable code surfaced to the client (422) when
	// the predicate is false, e.g. "stock.negative".
	ErrorKey string `json:"error_key"`

	// OnViolation selects what the kernel does when the predicate is false:
	//   ""/"reject"          — abort the write with 422 + ErrorKey (the default).
	//   "request_approval"   — do NOT write. The kernel rolls the business
	//                          mutation back, stores the full pending mutation
	//                          as an ApprovalRequest (status pending), emits
	//                          `approval.requested` and answers the caller with
	//                          `success:false`, `error.code = "approval_required"`
	//                          and `meta.approval_request_id`. A user holding one
	//                          of Approval.Roles later approves it and the kernel
	//                          re-applies the SAME mutation skipping ONLY this
	//                          constraint (every other guard still runs). This is
	//                          the declarative "sell below the minimum price needs
	//                          a supervisor" primitive. Requires Approval.
	OnViolation string `json:"on_violation,omitempty"`

	// Approval configures WHO may approve a violation of this constraint and
	// how. Required when OnViolation is "request_approval"; ignored otherwise.
	Approval *ApprovalPolicy `json:"approval,omitempty"`
}

// ApprovalPolicy declares who may approve a pending mutation and the shape of
// the decision. It is shared by Constraint.Approval (a guard that requests
// approval instead of rejecting) and Action.Approval (an action that always —
// or conditionally — needs a supervisor). The kernel stores the pending
// mutation in its own `approval_requests` model, notifies the host (canonical
// `approval.requested` event) and re-applies the mutation when approved.
type ApprovalPolicy struct {
	// Roles are the org role keys allowed to approve (e.g. ["manager","owner"]).
	// The host resolves the acting user's roles (dynamic.Config.ActorRolesResolver);
	// an approver holding none of them is refused (403). Required, non-empty.
	Roles []string `json:"roles"`
	// ReasonRequired forces the approver to supply a non-empty reason on
	// approve AND reject. Optional; defaults false.
	ReasonRequired bool `json:"reason_required,omitempty"`
	// ExpiresHours auto-expires a pending request after this many hours
	// (status "expired"; it can no longer be approved). 0 = never expires.
	ExpiresHours int `json:"expires_hours,omitempty"`
	// Label is the human/i18n title shown on the approval inbox card (e.g.
	// "approvals.below_min_price"). Optional; the host falls back to the
	// constraint ErrorKey / action label.
	Label string `json:"label,omitempty"`
	// When is an OPTIONAL predicate — ONLY meaningful on Action.Approval — that
	// gates the approval on the invocation: the action needs approval only when
	// the predicate is TRUE against the merged (record ∪ payload) numeric
	// environment, e.g. "discount_pct > 10". Empty = the action always needs
	// approval. Same strict `<arith> <op> <arith>` grammar as Constraint.Expr.
	// Rejected by validation when set on a column constraint.
	When string `json:"when,omitempty"`
}

// Index is a single index declaration.
type Index struct {
	Name    string   `json:"name"`
	Columns []string `json:"columns"`
	Unique  bool     `json:"unique,omitempty"`
	Method  string   `json:"method,omitempty"`
	// Where makes the index PARTIAL: it only covers rows matching the predicate
	// (e.g. "external_id IS NOT NULL" so many NULL/empty rows never collide). A
	// conjunction of `<column> IS [NOT] NULL` and `<column> <op> <literal>`
	// terms joined by AND (see manifest.ParseIndexWhere). A unique index with a
	// Where is NEVER folded onto ColumnDef.Unique (that would create the global
	// unique index the predicate exists to avoid): the DDL plane emits it as its
	// own CREATE UNIQUE INDEX ... WHERE at install time.
	Where string `json:"where,omitempty"`
}

// ForeignKey is a cross-model reference, materialised physically or logically.
type ForeignKey struct {
	Columns    []string  `json:"columns"`
	References Reference `json:"references"`
	Policy     string    `json:"policy"` // "logical" | "physical"
	OnDelete   string    `json:"on_delete,omitempty"`
}

// Reference is the target of a ForeignKey.
type Reference struct {
	Model   string   `json:"model"`
	Columns []string `json:"columns"`
}

// ModelExtension attaches columns to a model owned by another addon.
type ModelExtension struct {
	TargetModel string   `json:"target_model"`
	Columns     []Column `json:"columns"`
	// JSONBag is the jsonb column on the target model that stores these
	// extension fields (dotted form keys `<bag>.<column>`). Empty defaults to
	// "fiscal_data" — the conventional fiscal extension bag. Tire catalog
	// extensions (products_tires) set this to "product_specs". Hosts read it
	// from here instead of inferring the bag from column names.
	JSONBag string `json:"jsonb_bag,omitempty"`
}

// AttributeClass is a named set of an extension table's columns.
type AttributeClass struct {
	// Key identifies the class across addons ("tire"); categories store it.
	Key   string `json:"key"`
	Label string `json:"label,omitempty"`
	// Sections order the class's columns into titled form blocks.
	Sections []AttributeClassSection `json:"sections"`
}

// AttributeClassSection is one titled block of an AttributeClass.
type AttributeClassSection struct {
	Key    string   `json:"key"`
	Label  string   `json:"label,omitempty"`
	Fields []string `json:"fields"`
}

// SearchKey is a normalized search key composed from a model's columns.
type SearchKey struct {
	// Name is the generated column the installer adds (snake_case). It must not
	// collide with a declared column.
	Name string `json:"name"`
	// Format composes the key from literal text and {column} placeholders, each
	// a column declared on the same model: "{section_width_mm}/{aspect_ratio}R{rim_diameter_in}".
	Format string `json:"format"`
	// Match is how typed text is compared: "normalized" (default) folds case,
	// whitespace and separators on both sides so "205 55 r16" finds
	// "205/55R16"; "normalized_prefix" is the same folding but matches the
	// START of the key, so a partly typed "205/55" already finds "205/55R16";
	// "exact" compares the composed value as is.
	Match string `json:"match,omitempty"`
}

// Contributions is what this addon contributes to other modules' extension points.
type Contributions struct {
	Navigation []NavGroup         `json:"navigation,omitempty"`
	Slots      []SlotContribution `json:"slots,omitempty"`
	Actions    []Action           `json:"actions,omitempty"`
	Tools      []Tool             `json:"tools,omitempty"`

	// AgentCapabilities declares discoverable AI capabilities exposed to the
	// host copilot (Aby). Guides may navigate and highlight federated UI
	// targets; mutating capabilities declare risk and confirmation policy.
	// Optional. See AgentCapability.
	AgentCapabilities []AgentCapability `json:"agent_capabilities,omitempty"`

	// Guides declares in-app help for the host's help center: short guides and
	// guided tours whose steps point at UI elements, aimed at one or more
	// roles and optionally auto-started the first time a user reaches a
	// route. Optional. See HelpGuide.
	Guides []HelpGuide `json:"guides,omitempty"`

	Subscriptions []Subscription `json:"subscriptions,omitempty"`

	// Notifications declares in-app bell notifications the host should emit
	// when matching canonical CRUD events fire (addon.Model.action). The host
	// (ops) evaluates these rules — no wasm required. Optional.
	Notifications []NotificationRule `json:"notifications,omitempty"`

	// Routes contributes entries to the host's declarative ROUTING TABLES: for
	// a given decision domain, which named handler wins for a record with these
	// attributes. It is how a family of addons agrees on "who fulfils this
	// order line" without any of them importing the others — each addon
	// declares the routes it can serve, gated by its own installation, and the
	// host resolves the winner per org. Optional. See Route.
	Routes []Route `json:"routes,omitempty"`

	// Dashboard contributes one or more widgets to the host's modular
	// dashboard. Two flavours coexist in the same grid: DECLARATIVE widgets
	// (every kind except "custom") carry a Query the host computes with the
	// kernel aggregation engine (org-scoped, soft-delete aware, permission-
	// gated) and the SDK paints with a built-in renderer — zero per-addon
	// code. FEDERATED widgets (kind "custom") reference an Expose from the
	// addon's frontend bundle so the addon ships a 100%-custom React widget,
	// placed and sized inside the same grid. Optional — addons with no
	// dashboard surface omit it. See DashboardWidget for the full contract.
	Dashboard []DashboardWidget `json:"dashboard,omitempty"`

	// Pages contributes declarative pages (a genui/v2 body wrapped with an
	// identity, a permission and an i18n title). A navigation entry opens one
	// with NavItem.Page. Optional; see PageDef.
	Pages []PageDef `json:"pages,omitempty"`

	// Blocks contributes named, reusable genui/v2 blocks, defined ONCE and
	// referenced from page bodies ({"type":"ref","ref":"<key>"}), from
	// dashboard widgets (DashboardWidget.Block) and from other blocks. Another
	// addon in compatibility.requires references one as "<addon>.<key>".
	// Optional; see BlockDef and ExpandBlockRefs.
	Blocks []BlockDef `json:"blocks,omitempty"`

	// Documents contributes printable document templates. Each entry binds a
	// bundle-relative HTML template to one of the addon's models; the host
	// hydrates the template with the record (and its child rows) and the org
	// branding, then renders it to PDF. Optional — addons with nothing to
	// print omit it. See DocumentDef for the full contract.
	Documents []DocumentDef `json:"documents,omitempty"`

	// PublicRoutes contributes org-scoped, token-addressed PUBLIC views of a
	// record — a shareable quote, an order-tracking page, a customer
	// statement, a waiting-room screen — served by the host WITHOUT a login.
	// Each entry binds a model + the column holding the per-record secret
	// token to a rendering kind (a printable document, an allowlisted JSON
	// projection, or a minimal branded HTML page). Optional — addons that
	// expose nothing publicly omit it. See PublicRoute for the full contract.
	PublicRoutes []PublicRoute `json:"public_routes,omitempty"`

	// API contributes HTTP API routes the host serves through the kernel
	// runtime/apiroute gateway: each entry binds a method + path pattern
	// (with :param segments and an optional trailing *rest) to a handler,
	// gated by an authentication kind and a set of scopes, optionally
	// cacheable. Unlike Webhooks (POST-only, body-only, no response), the
	// handler sees the method, path params, query, allowlisted headers and
	// the resolved principal, and answers with a status, allowlisted headers
	// and a body. Optional — addons that expose no API omit it. See APIRoute.
	API []APIRoute `json:"api,omitempty"`

	// Config declares the addon's configuration surface so hosts can render a
	// "Configure" affordance (e.g. in the installed-addons view). Optional —
	// an addon with nothing to configure omits it and hosts show nothing.
	Config *ConfigEntry `json:"config,omitempty"`

	// Setup declares the addon's guided, resumable setup flows (the
	// /setup/<addon> page): ordered steps with dependencies, each a check, a
	// form, an action, a records table or a custom component. Optional — an
	// addon without it behaves as before. See SetupFlow.
	Setup []SetupFlow `json:"setup,omitempty"`

	// Health declares the addon's periodic health handler, surfaced on the
	// installed-addons card and the global setup banner. Optional. See
	// HealthProbe.
	Health *HealthProbe `json:"health,omitempty"`

	// Rules contributes declarative anomaly/business rules evaluated by the
	// host against canonical CRUD events (contributions.rules[]). Each rule
	// pairs an arithmetic `when` predicate over the record with an outcome
	// (flag a row for review, or notify roles) — no wasm, no hardcoded
	// business logic in the kernel. Optional. See RuleDef.
	Rules []RuleDef `json:"rules,omitempty"`
}

// RuleDef is one declarative rule (contributions.rules[]) the host evaluates
// against a canonical CRUD event's AFTER snapshot. `When` is an arithmetic
// comparison ("amount_paid + amount_due != total", "qty_on_hand < reorder_point")
// parsed and evaluated by manifest/rulesexpr — the same computeexpr engine
// that backs rollup/formula columns, so it can only reference numeric columns
// with + - * / and one comparison operator; it can never run arbitrary SQL or
// call out. When the predicate holds, the host applies Then: "flag" records a
// rule_flags row (surfaced in a review queue); "notify" pushes an in-app
// notification to NotifyRoles (reusing the same audience mechanism as
// contributions.notifications[]).
type RuleDef struct {
	// Key is the rule's stable id, unique within the addon.
	Key string `json:"key"`
	// Model is the model key (own model or one this addon extends) the rule
	// evaluates against.
	Model string `json:"model"`
	// When is the arithmetic predicate. Required.
	When string `json:"when"`
	// EventTypes restricts which canonical actions trigger evaluation:
	// created | updated | transitioned. Empty means all three.
	EventTypes []string `json:"event_types,omitempty"`
	// EnabledSetting makes the rule opt-in per organization: it names a
	// BOOLEAN, org-scoped entry of this manifest's own settings[]. The rule is
	// evaluated only while that setting is true for the acting org; when the
	// setting is false/unset, the host has no resolver or the resolver errors,
	// the rule is skipped (OFF by default, fail closed toward off). Empty =
	// always evaluated (the legacy behaviour). Lets one addon ship a
	// guard (price floor, credit cap, ...) that each org switches on.
	EnabledSetting string `json:"enabled_setting,omitempty"`
	// Then is the rule's outcome. Required.
	Then RuleThen `json:"then"`
}

// RuleThen is the outcome of a RuleDef whose When predicate holds.
type RuleThen struct {
	// Kind is "flag" (record a rule_flags row), "notify" (in-app notification)
	// or "request_approval" (P5). Required.
	//
	// request_approval makes the rule a PRE-WRITE guard instead of a post-event
	// observation: when `when` holds on the row about to be written, the write
	// is not applied but parked as a pending ApprovalRequest and every surface
	// answers `approval_required` (REST 202-class error with the request id,
	// wasm data_mutate / data_batch envelope code with {policy, context}). A
	// user holding Approval.Roles approves it and the SAME write is replayed,
	// skipping only this rule. It unifies price floors, out-of-cap discounts,
	// overdue credit and refunds without a ticket under one declarative
	// primitive (same engine as column constraints with
	// on_violation: request_approval, with the predicate polarity inverted:
	// the constraint states what must hold, the rule what triggers).
	Kind string `json:"kind"`
	// Severity is info | warning | error. Defaults to "warning".
	Severity string `json:"severity,omitempty"`
	// Message is an i18n key (or literal) shown on the flag / notification.
	// Required.
	Message string `json:"message"`
	// NotifyRoles lists the roles to notify when Kind is "notify". Required
	// (non-empty) for "notify"; ignored for "flag".
	NotifyRoles []string `json:"notify_roles,omitempty"`
	// Approval says who may approve (roles, reason_required, expires_hours,
	// label). Required when Kind is "request_approval", forbidden otherwise.
	// `approval.when` is not allowed (the rule's own `when` is the predicate).
	Approval *ApprovalPolicy `json:"approval,omitempty"`
}

// PublicRoute is one public, login-less view of a record an addon contributes
// (contributions.public_routes[]). The host serves it at
//
//	GET /p/<orgRef>/<addon>/<key>/<token>[.pdf|.json]
//
// where <orgRef> identifies the organization (or is omitted when the request
// arrives on the org's own custom domain) and <token> is the value stored in
// TokenColumn on exactly one record of Model. The lookup is ALWAYS scoped to
// the resolved organization — a token never resolves across tenants — and the
// host answers 404 for an unknown token, 410 once ExpiresColumn is in the past
// and 404 when EnabledWhen evaluates false for the record.
//
// Kind selects the rendering:
//   - "document": the host renders the printable document named by Document
//     (a contributions.documents[] key bound to the same model) and streams
//     the PDF inline. Columns/Relations are ignored.
//   - "json": the host returns ONLY the columns listed in Columns (plus the
//     relations listed in Relations, resolved to {value,label} / child rows).
//     Nothing outside the allowlist is ever serialised — not even the token.
//   - "html": a minimal server-rendered page carrying the org branding
//     (logo, colours, name) that lists Columns (and Relations) and, when
//     Document is also set, offers a "download PDF" button.
type PublicRoute struct {
	// Key is the route's stable id, unique within the addon. It is the
	// "<key>" path segment of the public URL. Required, snake_case.
	Key string `json:"key"`
	// Model is the model key (own model or a model this addon extends) whose
	// records the route exposes. Required.
	Model string `json:"model"`
	// TokenColumn is the text column of Model that holds the per-record
	// secret. The host generates/rotates it (32 random bytes, base64url) on
	// demand and matches it in constant time. Required; must be a text-typed
	// column (text | varchar(n)).
	TokenColumn string `json:"token_column"`
	// Kind is the rendering: document | json | html. Required.
	Kind string `json:"kind"`
	// Document is the contributions.documents[] key rendered as PDF. Required
	// when Kind is "document"; optional for "html" (adds a download button)
	// and "json" (adds a document_url to the payload). Must bind to Model.
	Document string `json:"document,omitempty"`
	// Columns is the allowlist of Model columns the json/html renderings may
	// expose. Anything not listed here is never serialised. Required for
	// "json"; for "html" it may be empty only when Document is set. Ignored
	// for "document". The token column itself is never allowed.
	Columns []string `json:"columns,omitempty"`
	// Relations is the allowlist of Model relation names (models[].relations[]
	// .name, or a ref column's resolved sibling) included in json/html
	// renderings: FK refs resolve to {value,label}, one_to_many edges to their
	// child rows. Optional.
	Relations []string `json:"relations,omitempty"`
	// ExpiresColumn optionally names a date/timestamp column of Model; once
	// its value is in the past the host answers 410 Gone. Empty = never
	// expires.
	ExpiresColumn string `json:"expires_column,omitempty"`
	// Label is an optional i18n key (or literal) hosts show on the "public
	// link" affordance. Falls back to Key.
	Label string `json:"label,omitempty"`
	// EnabledWhen is an optional predicate over the record that must hold for
	// the route to serve it, e.g. `status != 'draft'` or
	// `status in ('sent','accepted') && total > 0`. Grammar: comparisons
	// `<column> <op> <literal>` with ops == != < <= > >= in not_in, literals
	// 'string' | number | true | false | null | ('a','b'), joined by && and ||
	// (&& binds tighter). See ParseRecordExpr. Empty = always enabled.
	EnabledWhen string `json:"enabled_when,omitempty"`
	// Actions lets the holder of the token ACT on the record from the public
	// page — accept or reject a quote, approve a work order — without a login.
	// Only the listed row actions are reachable; the host renders one button per
	// entry on the "html" kind and serves
	//
	//	POST /p/<orgRef>/<addon>/<key>/<token>/actions/<action>
	//
	// which runs the addon's own action handler as the organization's system
	// actor (no user session). The action keeps its own guards: RequiresState is
	// enforced (and mandatory here, so a link can never fire an action outside
	// its window), and EnabledWhen / ExpiresColumn gate the POST like the GET.
	// Optional; only valid on kind "html".
	Actions []PublicRouteAction `json:"actions,omitempty"`
}

// PublicRouteAction exposes one row action of the route's model on the public
// page (PublicRoute.Actions). The action must be a contributions.actions[] row
// action targeting the route's model with a non-empty requires_state whose
// fields, if any, are free text or a select over a static option list (the page
// renders a text input / dropdown per field; a required field is enforced, and
// a select value outside its options is refused). No steps or modal.
type PublicRouteAction struct {
	// Action is the contributions.actions[] key. Required.
	Action string `json:"action"`
	// Label is the button text: an i18n key or a literal. Falls back to the
	// action's own label.
	Label string `json:"label,omitempty"`
	// Confirm is the confirmation the page asks before posting (i18n key or
	// literal). Empty = no confirmation.
	Confirm string `json:"confirm,omitempty"`
	// Style is a hint for the button emphasis: "primary" (default) or
	// "danger". Hosts that do not know a value use "primary".
	Style string `json:"style,omitempty"`
	// ShowMessage lets the public page show the handler's own message — the
	// confirmation on success and the reason of a business refusal ("el RFC no
	// es válido") — instead of the generic "answer recorded / no longer
	// possible" copy. The addon opts in because it takes responsibility for the
	// text being safe to show to anyone holding the link; without it the host
	// never echoes handler output to an anonymous visitor.
	ShowMessage bool `json:"show_message,omitempty"`
}

// APIRoute is one HTTP API route an addon contributes (contributions.api[]).
// The host mounts the kernel gateway (runtime/apiroute) under a prefix of its
// choosing (e.g. /api/gw) and every installed addon's routes share that
// namespace: two addons may not declare the same Method + Path shape.
//
// Path is a slash-separated pattern: static segments, ":name" parameters and
// an optional trailing "*name" (or bare "*") wildcard that captures the rest of
// the path. When several patterns match a request, static segments beat
// parameters and parameters beat the wildcard, segment by segment from the
// left, so "/products/featured" wins over "/products/:handle".
//
//	{ "key": "product_get", "method": "GET",
//	  "path": "/storefront/products/:handle",
//	  "auth": "token", "scopes": ["catalog:read"],
//	  "cache": { "max_age": 60, "swr": 600 },
//	  "do": "wasm:product_get" }
type APIRoute struct {
	// Key is the route's stable id, unique within the addon. Required,
	// snake_case.
	Key string `json:"key"`
	// Method is the HTTP method: GET | POST | PUT | PATCH | DELETE. HEAD is
	// served by GET routes. Required.
	Method string `json:"method"`
	// Path is the route pattern, starting with "/". Required.
	Path string `json:"path"`
	// Auth is the principal the route requires: "none" (public; the host
	// still resolves the organization, e.g. by domain), "token" (a scoped API
	// token, see package apitoken), "customer" (an end-customer session) or
	// "staff" (a back-office user). Required.
	Auth string `json:"auth"`
	// Scopes the principal must hold, each "<area>:<verb>" (e.g.
	// "catalog:read"). All are required. Not allowed when Auth is "none".
	Scopes []string `json:"scopes,omitempty"`
	// Cache makes a GET route cacheable: the gateway derives Cache-Control
	// (unless the handler sets it), computes a weak ETag and answers
	// If-None-Match with 304. Only valid on GET.
	Cache *APICache `json:"cache,omitempty"`
	// Do is the handler reference: "wasm:<export>" | "compiled:<fn>".
	// Required.
	Do string `json:"do"`
	// Audience says who the route is for: "store" (default when empty — the
	// public storefront surface a store credential may use) or "tooling"
	// (back-office/automation routes that a store profile must not be granted,
	// e.g. content writes). Hosts derive the scopes of a profile from the
	// routes of its audience. Optional and additive; it does not change
	// authorization by itself.
	Audience string `json:"audience,omitempty"`
}

// APICache is the HTTP caching policy of a GET APIRoute. With Private the
// gateway emits "private, no-store" (buyer-specific data); otherwise
// "public, max-age=<MaxAge>[, stale-while-revalidate=<SWR>]".
type APICache struct {
	// MaxAge is the freshness lifetime in seconds (>= 0).
	MaxAge int `json:"max_age,omitempty"`
	// SWR is the stale-while-revalidate window in seconds (>= 0).
	SWR int `json:"swr,omitempty"`
	// Private marks the response as caller-specific: never stored by shared
	// caches. Mutually exclusive with MaxAge/SWR.
	Private bool `json:"private,omitempty"`
}

// ConfigEntry points at where an addon's configuration lives: a declarative
// model (the host renders its generic CRUD page, e.g. /m/<model>) or an
// addon-owned URL (a custom screen the addon's frontend ships). Exactly one of
// Model/URL should be set; Title optionally overrides the affordance label
// with an i18n key.
type ConfigEntry struct {
	Model string `json:"model,omitempty"`
	URL   string `json:"url,omitempty"`
	Title string `json:"title,omitempty"`
}

// RecordFieldCondition gates a row action or printable document on a field
// value read from the target record (status/state gates use requires_state).
type RecordFieldCondition struct {
	Field      string         `json:"field,omitempty"`
	Operator   string         `json:"operator,omitempty"` // see RowCondition (default eq)
	Value      any            `json:"value,omitempty"`
	Conditions []RowCondition `json:"conditions,omitempty"`
}

// DocumentDef is one printable document an addon contributes
// (contributions.documents[]). It binds a bundle-relative HTML template to a
// model so the host can render a per-record PDF (delivery notes, tickets,
// invoices) hydrated with the record, its line-items and the org branding.
//
// The host serves it at GET /api/data/:model/:id/documents/:key.pdf, gated by
// the model's read permission and scoped to the caller's organization. The
// template body uses {{record.<col>}}, {{org.branding.<field>}}, {{line_items}}
// and {{now}} tokens the host substitutes at render time.
type DocumentDef struct {
	// Key is the document's stable id, unique within the addon. It is the
	// ":key" path segment of the PDF route. Required, snake_case.
	Key string `json:"key"`
	// Model is the model key (from this addon's models or model extensions)
	// the document renders a record of. Required.
	Model string `json:"model"`
	// Template is the bundle-relative path to the HTML template, e.g.
	// "templates/remision.html". Required, must end in .html.
	Template string `json:"template"`
	// Paper is the page geometry: A4|letter|ticket80. ticket80 is an 80mm-wide
	// receipt roll for POS. Required.
	Paper string `json:"paper"`
	// Filename is an optional download filename (without the .pdf extension).
	// It may contain {{record.<col>}} tokens the host expands. When empty the
	// host falls back to "<key>-<id>".
	Filename string `json:"filename,omitempty"`
	// Label is an optional human title for the host Plantillas catalog
	// ("Ticket de venta"). When empty the host falls back to the key.
	Label string `json:"label,omitempty"`
	// RequiresState gates the print action on the target record's lifecycle
	// column (`status`, or `state` when status is empty): the host only
	// surfaces the document (and Render rejects deep links) when that value
	// is one of these. Empty/omitted means always available.
	RequiresState []string `json:"requires_state,omitempty"`
	// Condition is an optional field gate on the target record (e.g.
	// fiscal_uuid must be set before printing a CFDI). Evaluated by the host
	// against the row being printed; distinct from org-level Condition on
	// actions/routes.
	Condition *RecordFieldCondition `json:"condition,omitempty"`
	// Comment is an optional author note for the Plantillas catalog; not
	// shown to end users unless the host chooses to surface it.
	Comment string `json:"comment,omitempty"`
	// Kind is the optional regional/semantic kind of the document
	// (snake_case, e.g. "invoice", "credit_note"). The host passes
	// it as doc_kind to the documents.enrich capability so a region pack can
	// enrich the record before the template is hydrated, instead of the host
	// guessing from the key or model name. Empty = no enrichment is asked
	// for. Additive: manifests without it behave as before.
	Kind string `json:"kind,omitempty"`
}

// DashboardWidget is one tile an addon contributes to the host's modular
// dashboard (manifest.contributions.dashboard[]). The host renders the union
// of every enabled addon's widgets, grouped by Group and ordered by Order,
// filtered by the viewer's permissions.
//
// Kind selects the shape. Every kind except "custom" is DECLARATIVE: the host
// computes the aggregate from Query with the kernel aggregation engine and the
// SDK paints it with a built-in renderer. Kind "custom" is FEDERATED: the host
// mounts the addon's own React component (named by Expose, from the addon's
// frontend bundle) into Slot, with the same Card chrome so it blends in. Kind
// "block" is DOCUMENTED: the tile body is a genui/v2 document, either inline
// (UI) or a reference to a named block (Block), validated exactly like
// PageDef.UI, so a widget composes any block of the catalog (map, timeline,
// metric, chart...) without a bundle or a query.
type DashboardWidget struct {
	// Key is the widget's stable id, unique within the addon. The capability
	// gating it is "<addon>.dashboard.<key>". Required, snake_case.
	Key string `json:"key"`
	// Title is the i18n key for the widget heading. Required.
	Title string `json:"title"`
	// Subtitle is an optional i18n key shown under the title.
	Subtitle string `json:"subtitle,omitempty"`
	// Icon is an optional lucide slug rendered in the accent colour.
	Icon string `json:"icon,omitempty"`
	// Kind is the renderer selector: stat|bar|line|area|pie|donut|list|
	// progress|block|custom. Required.
	Kind string `json:"kind"`
	// Size is the grid span over a 4-column grid: sm(1)|md(2)|lg(3)|full(4).
	// Default sm.
	Size string `json:"size,omitempty"`
	// Group is the optional i18n key the widget is bucketed under. Default:
	// the addon's name.
	Group string `json:"group,omitempty"`
	// Order positions the widget within its group (ascending). Default 100.
	Order int `json:"order,omitempty"`
	// Accent is an optional colour token: emerald|sky|violet|amber|rose|slate.
	Accent string `json:"accent,omitempty"`
	// Format applies to the scalar value and series points:
	// number|currency|percent|compact. Default number.
	Format string `json:"format,omitempty"`
	// Permission optionally gates visibility. If empty and Query.Model is set
	// the host derives "<table>.index".
	Permission string `json:"permission,omitempty"`
	// Empty is an optional i18n key for the widget's empty state.
	Empty string `json:"empty,omitempty"`
	// Presentation selects an optional renderer for the same authorized query.
	Presentation *WidgetPresentation `json:"presentation,omitempty"`

	// Query is the aggregation spec for declarative widgets (every kind but
	// "custom"). Required for those kinds; ignored for "custom".
	Query *WidgetQuery `json:"query,omitempty"`
	// Compare optionally requests a delta vs the previous window (a "+14.2%"
	// chip). Requires Query.DateField + Query.Range.
	Compare *WidgetCompare `json:"compare,omitempty"`

	// Link makes the widget clickable: it navigates to a list view, pinning
	// filters in the URL. Optional.
	Link *WidgetLink `json:"link,omitempty"`

	// Slot is the federation slot the host mounts a kind:"custom" widget into.
	// Default "dashboard.widgets". Ignored for declarative kinds.
	Slot string `json:"slot,omitempty"`
	// Expose is the federated module name from the addon's frontend bundle
	// (e.g. "./StockHeatmap") rendered for a kind:"custom" widget. Required for
	// "custom"; the addon must also declare a frontend block. Ignored otherwise.
	Expose string `json:"expose,omitempty"`

	// UI is the genui/v2 document that is the tile body of a kind:"block"
	// widget. A block widget has exactly ONE origin: this inline document or
	// Block. Forbidden for every other kind. Same contract as PageDef.UI
	// (closed block catalog, depth/blocks limits, i18n:"keys") with a
	// MaxWidgetUIBytes cap. Block widgets carry neither Query nor Expose.
	UI json.RawMessage `json:"ui,omitempty"`
	// Block references a named block (contributions.blocks[].key of this
	// addon, or "<addon>.<key>" of an addon in compatibility.requires) as the
	// tile body, so the same block is defined once and shown on a page and on
	// the dashboard. Exclusive with UI; kind:"block" only. The host expands it
	// (ExpandBlockRefs) when it serves the catalog.
	Block string `json:"block,omitempty"`
	// RefreshS is the optional backup poll interval in seconds (>= 10) the
	// host re-fetches the widget at. Applies to any kind. 0/absent = no poll.
	RefreshS int `json:"refresh_s,omitempty"`

	// Params declares which parts of the dashboard's GLOBAL FILTER (period,
	// comparison, branches; query.DashboardFilter) this widget honours. Nil =
	// the defaults of WidgetParams, i.e. exactly the behaviour before the
	// global filter existed for manifests that never heard of it. Optional.
	Params *WidgetParams `json:"params,omitempty"`

	// Condition gates this contribution server-side: when set, the host only
	// serves it to organizations where the predicate holds (e.g. another addon
	// is installed). Nil = always served. See Condition.
	Condition *Condition `json:"condition,omitempty"`
}

// WidgetPresentation changes the view without changing query semantics.
type WidgetPresentation struct {
	Variant      string            `json:"variant,omitempty"`
	SeriesLabels map[string]string `json:"series_labels,omitempty"`
	StageOrder   []string          `json:"stage_order,omitempty"`
}

// Dashboard-filter vocabulary shared by WidgetParams.Compare, WidgetCompare.To
// and query.DashboardFilter.Compare. Strings (not a named type) so manifests
// round-trip as they always did.
const (
	WidgetComparePreviousPeriod     = "previous_period"
	WidgetCompareSamePeriodLastYear = "same_period_last_year"

	WidgetCurrencyAuto  = "auto"
	WidgetCurrencyByRow = "by_row"
)

// WidgetParams declares what a widget supports of the dashboard's global
// filter. Every field is optional and the zero value keeps the historical
// behaviour, so an old manifest means the same thing as before.
type WidgetParams struct {
	// PeriodOverride says whether the global period replaces query.range.
	// Default (nil) true. false pins the widget to its own query.range (e.g.
	// "Total de clientes", an all-time count): the host must not apply the
	// filter's window to it and should show it as fixed.
	PeriodOverride *bool `json:"period_override,omitempty"`
	// Compare lists the comparisons the widget can show:
	// previous_period|same_period_last_year. Empty = only what Compare.To
	// (WidgetCompare) already declares, or none.
	Compare []string `json:"compare,omitempty"`
	// BranchScope says whether the global branch selection narrows the widget.
	// Default (nil) true. false = always the whole organization.
	BranchScope *bool `json:"branch_scope,omitempty"`
	// Currency says how a money widget behaves with several currencies:
	// auto (default: the host decides, never adding different currencies) or
	// by_row (one figure per currency, using the model's currency_field).
	Currency string `json:"currency,omitempty"`
}

// AllowsPeriodOverride reports whether the global period applies to the widget
// (default true). Nil-safe.
func (p *WidgetParams) AllowsPeriodOverride() bool {
	return p == nil || p.PeriodOverride == nil || *p.PeriodOverride
}

// AllowsBranchScope reports whether the global branch selection applies to the
// widget (default true). Nil-safe.
func (p *WidgetParams) AllowsBranchScope() bool {
	return p == nil || p.BranchScope == nil || *p.BranchScope
}

// HonoursPeriod reports whether the global period can actually bound this
// widget: it must accept the override AND have a date column to bound
// (query.date_field). Hosts MUST gate on it before building the aggregate: a
// widget without date_field cannot take From/To (the engine would answer with
// an error, and a host that swallows it makes the widget vanish), so it keeps
// its own query.range and is shown as fixed. Nil-safe; false for widgets
// without a query (block/custom decide for themselves).
func (w DashboardWidget) HonoursPeriod() bool {
	return w.Query != nil && w.Query.DateField != "" && w.Params.AllowsPeriodOverride()
}

// SupportsCompare reports whether the widget can show the comparison mode
// (previous_period|same_period_last_year). With params.compare declared that
// list decides; otherwise only the legacy compare.to the widget already had.
// A widget with a fixed period (params.period_override=false) never compares.
func (w DashboardWidget) SupportsCompare(mode string) bool {
	if !w.Params.AllowsPeriodOverride() {
		return false
	}
	if w.Params != nil && len(w.Params.Compare) > 0 {
		for _, c := range w.Params.Compare {
			if c == mode {
				return true
			}
		}
		return false
	}
	return w.Compare != nil && w.Compare.To == mode
}

// WidgetQuery is the aggregation spec a declarative DashboardWidget carries.
// The host resolves Model to a logical table, then runs the kernel aggregation
// engine org-scoped and soft-delete aware.
type WidgetQuery struct {
	// Model is the model key of the SAME addon to aggregate over. Required.
	Model string `json:"model"`
	// Aggregate is the aggregate function: count|sum|avg|min|max. count
	// ignores Field. Default count.
	Aggregate string `json:"aggregate,omitempty"`
	// Field is the column to aggregate. Required unless Aggregate is count.
	Field string `json:"field,omitempty"`
	// Where is a filter map: equality by default, or {op: value} where op is
	// eq|neq|gt|gte|lt|lte|contains — the same operators the list builder uses.
	// Values are raw JSON so booleans/numbers/strings round-trip faithfully.
	// With gt|gte|lt|lte over a timestamp/date column the value may be the token
	// "$now", "$now-<dur>", or "$now+<dur>" (<dur> = \d+(m|h|d), at most 400d),
	// substituted by the clock at query time.
	Where map[string]json.RawMessage `json:"where,omitempty"`
	// GroupBy buckets the result by a column (bar/line/area/pie/donut/list).
	GroupBy string `json:"group_by,omitempty"`
	// LabelField names a column whose value labels each bucket. If it is a ref
	// (FK) the host resolves a human-readable name.
	LabelField string `json:"label_field,omitempty"`
	// DateField drives a time series for line/area widgets.
	DateField string `json:"date_field,omitempty"`
	// Interval buckets the time series: day|week|month. Used with DateField.
	Interval string `json:"interval,omitempty"`
	// Range is the time window: last_hour|last_24_hours|last_7_days|
	// last_30_days|last_12_months|this_month|this_year|this_day|all.
	Range string `json:"range,omitempty"`
	// Order sorts buckets by value: asc|desc.
	Order string `json:"order,omitempty"`
	// Limit caps the number of buckets (host clamps to 1..24).
	Limit int `json:"limit,omitempty"`
}

// WidgetLink is where a dashboard widget navigates on click. Exactly one of
// Model (an own model, optionally with Filter) or URL (a relative internal
// route, never absolute) is set.
type WidgetLink struct {
	// Model is a model key of THIS addon; the SDK opens its list.
	Model string `json:"model,omitempty"`
	// Filter maps column -> value, written to the URL as f_<column>=<value>.
	Filter map[string]any `json:"filter,omitempty"`
	// URL is an internal route such as "/m/instances?f_environment=production".
	URL string `json:"url,omitempty"`
}

// WidgetCompare requests a delta computation against an earlier window.
type WidgetCompare struct {
	// To is the comparison window. "previous_period" compares against the
	// window immediately preceding Query.Range; "same_period_last_year"
	// against the same dates one year earlier. It is the widget's default
	// comparison: the global filter's compare mode (query.DashboardFilter),
	// when the user picks one the widget supports (WidgetParams.Compare),
	// takes priority.
	To string `json:"to"`
}

// NavGroup is a sidebar group.
type NavGroup struct {
	Title string `json:"title"`
	Icon  string `json:"icon,omitempty"`
	// Target is the legacy free-text host group ("sidebar.sales"). Deprecated
	// in favour of Section; NavSectionForTarget maps one onto the other.
	Target string    `json:"target,omitempty"`
	Items  []NavItem `json:"items"`

	// Key is the stable identity of the group, "<addon_key>.<name>" (layouts,
	// telemetry, dedupe). Optional; empty = identified by position.
	Key string `json:"key,omitempty"`
	// Section is one of the closed sidebar sections (NavSections) or
	// "settings". Replaces Target; when both are set they must agree.
	Section string `json:"section,omitempty"`
	// Order places the group inside its section (ascending). Nil =
	// DefaultNavOrder.
	Order *int `json:"order,omitempty"`

	// Condition gates this contribution server-side: when set, the host only
	// serves it to organizations where the predicate holds (e.g. another addon
	// is installed). Nil = always served. See Condition.
	Condition *Condition `json:"condition,omitempty"`
}

// NavItem is a single sidebar entry.
type NavItem struct {
	// Key identifies the item inside the addon (unique across its groups).
	// Optional; required in practice to be addressable in dedupe events.
	Key string `json:"key,omitempty"`
	// AttachTo plugs this top-level item into a navigation anchor published by
	// another (or the same) addon, "<section>.<name>" (e.g. "sales.order"),
	// instead of making it an entry of the group. Requires As.
	AttachTo string `json:"attach_to,omitempty"`
	// As is how the item plugs into the anchor: tab|view|action|panel|filter|
	// mode|setting (NavAs*). Only with AttachTo.
	As string `json:"as,omitempty"`
	// Fallback is what happens when the anchor is absent (owner not installed
	// or not visible to the user): "section" (own entry in the group, in the
	// anchor's section; only for tab|view|filter|mode) or "hide". Empty =
	// DefaultNavFallback(As). Only with AttachTo.
	Fallback string `json:"fallback,omitempty"`
	// Order places the item inside its anchor or group (ascending). Nil =
	// DefaultNavOrder.
	Order *int `json:"order,omitempty"`

	Title      string    `json:"title"`
	URL        string    `json:"url,omitempty"`
	Icon       string    `json:"icon,omitempty"`
	Model      string    `json:"model,omitempty"`
	Permission string    `json:"permission,omitempty"`
	Items      []NavItem `json:"items,omitempty"`

	// Page opens the declarative page contributions.pages[].key instead of a
	// model screen. A page entry has its own identity: it must not combine
	// with url, model, view_type, view or group_by. Empty = unchanged.
	Page string `json:"page,omitempty"`

	// Filter declares a static column→value filter the host applies when it
	// renders this entry's list view, so an addon can publish one nav entry per
	// status (e.g. {"status":"reception"} for an "En recepción" entry pointing
	// at the same model). The host AND-combines these with any runtime filters.
	// Empty/omitted means no filter (the default, unfiltered list).
	//
	// When LockedScope is true, Filter is also a server-side authorization
	// predicate gated by Permission (not a removable UI chip).
	Filter map[string]string `json:"filter,omitempty"`

	// LockedScope marks Filter as a security view scope. Hosts must enforce it
	// on list/show/export for callers that hold Permission. Default false keeps
	// cosmetic status/type sidebar tabs as client-only deep-links.
	LockedScope bool `json:"locked_scope,omitempty"`

	// ViewType selects the renderer the SDK mounts for this entry's model.
	// "table" (the default when empty) renders the DynamicTable; "kanban"
	// renders a board grouped by GroupBy. The same model can have one table nav
	// and one kanban nav. Hosts that don't understand a value fall back to table.
	// map|timeline|calendar|chart|split are declarative views configured by
	// View and need host capability "ui.views.<type>" (checked at install).
	ViewType string `json:"view_type,omitempty"`

	// View configures the declarative renderer ViewType selects: exactly the
	// block named like ViewType (view.map for view_type "map"…). Required for
	// map|timeline|calendar|chart, optional for split, invalid otherwise.
	View *NavView `json:"view,omitempty"`

	// GroupBy names the column the kanban board groups its columns by (typically
	// the model's stage_field). Required when ViewType is "kanban"; ignored
	// otherwise. The host projects ViewType + GroupBy onto the served
	// TableMetadata so the SDK picks the renderer with zero per-app wiring.
	GroupBy string `json:"group_by,omitempty"`

	// Requires declares the screen's public data surface as model + actions
	// (same vocabulary as dynamic tables / /api/data/<Model>). The host projects
	// each entry to ModelKey capability strings (Product + index → product.index)
	// and expands Acceder (`screen.<slug>.access`) with them. Prefer this over
	// RequiresCapabilities for new manifests.
	Requires []NavRequire `json:"requires,omitempty"`

	// Columns, when set, is the exact allowlist (and order) of column keys the
	// SDK's DynamicTable renders for THIS nav entry — not the model's full
	// column set. Two nav entries filtering the SAME model (e.g. "Pedidos de
	// venta" and a credit-approval addon's "Solicitudes pendientes", both on
	// SalesOrder) otherwise render identically: same generic columns, same
	// title, every action the model declares, regardless of what the entry is
	// actually FOR. Empty/omitted means the model's default column set (the
	// existing behaviour, unchanged). Column keys not present on the model are
	// silently ignored by the SDK rather than erroring, so a stale override
	// after a model rename degrades instead of breaking the screen.
	Columns []string `json:"columns,omitempty"`

	// Actions, when set, is the allowlist of action keys visible for THIS nav
	// entry (row/table actions the model declares elsewhere in the manifest).
	// Empty/omitted means every action the model declares (the existing
	// behaviour, unchanged) — so a generic "Pedidos de venta" list keeps
	// showing "Generar factura", "Cancelar", etc., while a purpose-built
	// "Solicitudes de crédito" entry can restrict itself to just
	// authorize_credit/reject_credit without hiding those actions from the
	// generic view. Action keys not declared by the model are silently
	// ignored, same reasoning as Columns.
	Actions []string `json:"actions,omitempty"`

	// RequiresCapabilities lists host RBAC capability strings this screen needs
	// when its Acceder grant (`screen.<slug>.access`) is given — typically
	// ModelKey CRUD / custom actions the federated UI calls via `/api/data/*`
	// (e.g. "product.index", "salesreturn.confirm_return"). Prefer Requires
	// (structured); this flat list is kept as an escape hatch / projected form.
	// Empty means Acceder alone is enough (unless Requires is set).
	RequiresCapabilities []string `json:"requires_capabilities,omitempty"`

	// Condition gates this contribution server-side: when set, the host only
	// serves it to organizations where the predicate holds (e.g. another addon
	// is installed). Nil = always served. See Condition.
	Condition *Condition `json:"condition,omitempty"`
}

// NavRequire binds a screen to one model's actions the federated UI needs at
// runtime. Model is the manifest model key (e.g. "Product", "SalesOrder");
// Actions are capability suffixes (index/create/update/delete or custom keys).
type NavRequire struct {
	Model   string   `json:"model"`
	Actions []string `json:"actions"`
}

// SlotContribution renders into a slot_kind published by another addon.
type SlotContribution struct {
	SlotKind   string `json:"slot_kind"`
	Entry      string `json:"entry"`
	Order      int    `json:"order,omitempty"`
	Permission string `json:"permission,omitempty"`

	// Props is static JSON handed to the mounted component as its `props`
	// (docs/spec/v3/slots.md). Optional.
	Props map[string]any `json:"props,omitempty"`
	// TimeoutMS bounds how long the host waits for the remote component to
	// load before applying Fallback, 1000..30000. 0 = host default.
	TimeoutMS int `json:"timeout_ms,omitempty"`
	// Fallback is what the host renders when the contribution fails to load or
	// throws: "hide" (default; render nothing) or "notice" (a neutral inline
	// notice). A broken remote never takes the host shell down.
	Fallback string `json:"fallback,omitempty"`

	// Condition gates this contribution server-side: when set, the host only
	// serves it to organizations where the predicate holds (e.g. another addon
	// is installed). Nil = always served. See Condition.
	Condition *Condition `json:"condition,omitempty"`
}

// Action is a UI-triggered operation. Beyond the thin {key,label,handler,
// target_model} dispatch core it can declare a rich, declarative action modal
// (a form built from Fields) and/or delegate to a custom federated modal
// component (Modal — the slot_kind the host loads from the addon's frontend
// bundle). Both surfaces are consumed by the SDK's ActionModalDispatcher.
type Action struct {
	Key         string  `json:"key"`
	Label       string  `json:"label,omitempty"`
	Icon        string  `json:"icon,omitempty"`
	Handler     Handler `json:"handler"`
	TargetModel string  `json:"target_model,omitempty"`

	// Placement declares where the host surfaces the action's trigger.
	//   ""/"row" — a per-row action in the model's table (default; executes
	//              against the hovered record).
	//   "table"  — a toolbar button at the page level (no record context).
	//   "create" — a toolbar button that REPLACES the generic "create" button,
	//              for addons that ship a custom create experience (e.g. a
	//              journal entry with debit/credit lines). Opens with an empty
	//              record; the host suppresses its default create button.
	// Hosts that don't understand a value fall back to "row".
	Placement string `json:"placement,omitempty"`

	// Priority ranks the action among the record's actions so the host keeps
	// ONE prominent trigger and tucks the rest away:
	//   "primary"   — the highlighted action of the row menu / document header
	//                 (the host shows only one; the first declared wins).
	//   "secondary" — share / print / email / send-to-chat style actions: the
	//                 host moves them to the document's secondary bar (footer)
	//                 and to a discreet «Más…» group in the row menu.
	//   "overflow"  — rarely used / maintenance actions: the host always tucks
	//                 them behind the «⋯» menu, never as a visible button (on a
	//                 narrow screen the toolbar shows primary and, if there is
	//                 room, secondary; overflow never).
	//   ""          — auto: the host classifies by convention (share, print,
	//                 email, chat, download keys → secondary; the rest stay in
	//                 the main menu).
	// Hosts that don't understand it ignore it (no layout change).
	Priority string `json:"priority,omitempty"`

	// Destructive marks an action that deletes, voids or releases something
	// irreversibly (cancel an order, release stock). Pure UI: the SDK paints it
	// with the destructive variant, separates it from the other actions and
	// asks for a destructive confirmation. It complements Tone ("danger"),
	// which keeps working; neither implies the other. Default false (omitted).
	Destructive bool `json:"destructive,omitempty"`

	// Fields declares a declarative form the host renders in the action modal
	// before dispatching the handler. Optional — an action with no fields and
	// no modal is a plain one-click action.
	Fields []ActionField `json:"fields,omitempty"`

	// Steps splits the declarative action form into a MULTI-STEP WIZARD: the
	// SDK renders one page per step (title + its fields) with per-step
	// validation, and submits the union of all steps' values on finish —
	// exactly as if they had been declared flat in Fields. Mutually exclusive
	// with Fields (a wizard IS the form). Use it for guided flows a flat field
	// list serves poorly (a workshop checklist, a purchase reception); anything
	// richer belongs in a federated Modal.
	Steps []ActionStep `json:"steps,omitempty"`

	// Modal is the slot_kind of a custom federated modal component the host
	// mounts instead of (or alongside) the declarative form — for actions whose
	// UI is too rich for a flat field list (e.g. a checkout panel). It is the
	// same federation slot_kind addressing used elsewhere in the contract.
	Modal string `json:"modal,omitempty"`

	// Confirm asks the host to show a confirmation step before dispatching.
	Confirm bool `json:"confirm,omitempty"`
	// ConfirmMessage is the body shown in that confirmation step.
	ConfirmMessage string `json:"confirm_message,omitempty"`

	// ConfirmTyped asks the user to TYPE the current value of a column of the
	// acted-on row before the action runs («escribe el nombre de la instancia»).
	// The server verifies it (payload.confirm_text) for ANY handler type, so a
	// script with a token must also name the resource. Implies Confirm.
	ConfirmTyped *ConfirmTyped `json:"confirm_typed,omitempty"`

	// Tone is pure UI: "default" (omitted) or "danger" — the SDK groups
	// destructive actions at the end of the menu with a destructive variant.
	Tone string `json:"tone,omitempty"`

	// RequiresState gates the action on the target record's lifecycle column
	// (`status`, or `state` when status is empty): the action is only valid
	// (and the host only surfaces it) when that value is one of these. The
	// kernel ENFORCES this at dispatch — an action invoked against a record in
	// a disallowed state is rejected. Empty/omitted means no state gate (the
	// action is always valid), so existing actions are unaffected.
	RequiresState []string `json:"requires_state,omitempty"`

	// SupervisorPolicy makes the action require an on-the-spot supervisor
	// authorization of that policy (`general.approve_<policy>`: discount,
	// refund, cancel_cfdi, inventory_adjust…). A caller holding the capability
	// runs it directly; anyone else first obtains a PIN grant from a supervisor
	// (POST /approvals/pin-grant) and sends its id as `approval_id` in the action
	// payload. The grant is SINGLE-USE, must be for this policy and (when it was
	// anchored to a record) this record, comes from the same caller and expires
	// (dynamic.ConsumePINGrant). The SDK asks for the PIN by itself when the served
	// action carries the policy. Empty = no supervisor gate. Distinct from
	// Approval, which parks the request for an asynchronous decision.
	SupervisorPolicy string `json:"supervisor_policy,omitempty"`

	// Ingest opts the action in to be run by an inbound event (`record.action`
	// of the inbound chain): without it the kernel refuses to run the action
	// from an ingest contract, so a declared payment capture or a destructive
	// operation can never be reached by a signed event by accident. It is
	// incompatible with Approval, SupervisorPolicy and ConfirmTyped (an event
	// cannot approve, hold a PIN or type a confirmation) and with a `table` or
	// `create` placement (no record context). Default false.
	Ingest bool `json:"ingest,omitempty"`

	// StageAuthority is the EXPLICIT, narrow way a wasm action drives a stage
	// transition that declares `roles` or `approval` (K3b). The wasm
	// data_mutate / data_batch imports enforce those policies against the
	// acting user (or park the move as an ApprovalRequest); an action that is
	// itself the authority for a move (cancel_sale, abort_sale: the caller
	// already holds the action's permission) lists the exact `from->to` pairs
	// here and, while that action runs, those moves skip the transition's
	// `roles` and `approval`. guard, requires_fields and locked ALWAYS apply.
	// Requires the action to be a record action (no ingest, see Ingest).
	StageAuthority *StageAuthority `json:"stage_authority,omitempty"`

	// ModalWidth lets an addon size the action's modal explicitly: a CSS length
	// ("720px", "60rem") or a number (px). Empty = the host's default (compact
	// for a flat field list, roomy for line-items). The SDK reads it as
	// `action.modalWidth`. Lets a rich create/edit form declare a wider modal.
	ModalWidth string `json:"modal_width,omitempty"`

	// Idempotency makes the action REPLAY-SAFE. When set, the kernel keys a
	// stored response by (org, model, action, <the KeyField value read from the
	// invocation payload>) and returns the SAME response on any later invocation
	// carrying that key, WITHOUT dispatching the handler again. This is what lets
	// a payment capture or a fiscal stamp be retried over a flaky network without
	// double-charging / double-stamping. Optional — omit for ordinary actions.
	Idempotency *ActionIdempotency `json:"idempotency,omitempty"`

	// Approval makes the action SUPERVISED: instead of dispatching, the kernel
	// stores the invocation (record id + payload) as a pending ApprovalRequest,
	// emits `approval.requested` and answers `success:false` with
	// `error.code = "approval_required"` + `meta.approval_request_id`. When a
	// user holding one of Approval.Roles approves it, the kernel dispatches the
	// SAME invocation (same payload, on behalf of the original requester).
	// Approval.When makes it conditional (approval only when the predicate is
	// true, e.g. "discount_pct > 10"); empty When = always. Nil = an ordinary,
	// immediately-dispatched action. See ApprovalPolicy.
	Approval *ApprovalPolicy `json:"approval,omitempty"`

	// Condition gates this contribution server-side: when set, the host only
	// serves it to organizations where the predicate holds (e.g. another addon
	// is installed). Nil = always served. See Condition.
	Condition *Condition `json:"condition,omitempty"`
}

// ConfirmTyped names the column whose current value the user must type to
// confirm an action (Action.ConfirmTyped).
type ConfirmTyped struct {
	// Field is a column of the action's target model.
	Field string `json:"field"`
}

// ActionIdempotency declares the payload field that carries an action's
// idempotency key. The client supplies a stable, unique value in that field
// (a UUID it generates per logical attempt); the kernel replays the first
// response for any repeat of the same (org, model, action, key).
type ActionIdempotency struct {
	// KeyField names the field in the action PAYLOAD whose value is the
	// idempotency key (e.g. "request_id"). Required when idempotency is set;
	// an invocation that omits the field (empty key) is dispatched normally
	// with no replay guarantee.
	KeyField string `json:"key_field"`
}

// ActionStep is one page of a multi-step declarative action wizard (see
// Action.Steps): a title, an optional description, and the fields the SDK
// renders and validates on that page. Field semantics are identical to
// Action.Fields entries.
type ActionStep struct {
	// Title is the step's heading (or an i18n key resolving to it).
	Title string `json:"title"`
	// Description is optional helper text rendered under the title.
	Description string `json:"description,omitempty"`
	// Fields are the step's form fields — same contract as Action.Fields.
	Fields []ActionField `json:"fields"`
}

// ActionField is one input in an action modal's declarative form. It mirrors
// the SDK's ActionFieldDef (runtime-react/src/types.ts) 1:1 so the v3 field
// maps cleanly onto what dynamic-form / ActionModalDispatcher render.
type ActionField struct {
	Key         string       `json:"key"`
	Label       string       `json:"label,omitempty"`
	Type        string       `json:"type"`
	Required    bool         `json:"required,omitempty"`
	Options     FieldOptions `json:"options,omitempty"`
	Default     any          `json:"default,omitempty"`
	Placeholder string       `json:"placeholder,omitempty"`
	Widget      string       `json:"widget,omitempty"`
	Ref         string       `json:"ref,omitempty"`
	// Multiple opts a Ref field into the multi-select picker (SDK
	// DynamicMultiSelectField) instead of the default single-value
	// dynamic_select — submitted as a plain array of target ids.
	Multiple       bool             `json:"multiple,omitempty"`
	SearchEndpoint string           `json:"search_endpoint,omitempty"`
	Validation     *FieldValidation `json:"validation,omitempty"`
	// DefaultFromRecord siembra el campo con una columna (o la primera no vacía
	// de una lista) del registro sobre el que se abrió la acción: el SDK ya lo
	// lee (action-modal-dispatcher scalarDefaultFromRecord) pero el kernel lo
	// tiraba al servir la metadata. Ej.: register_payment.invoice_id ← "id".
	DefaultFromRecord any `json:"default_from_record,omitempty"`

	// OptionsSource declares a DYNAMIC select for this action field: instead of
	// a hardcoded Options list, it names a PROVIDER key (e.g. "connector_repos",
	// "installed_addons") the HOST registers and resolves at metadata-serve time,
	// materialising the localized value/label list onto the served
	// modelbase.FieldDef.Options. It is the action-field twin of Column.OptionsSource
	// (both map onto modelbase FieldDef.OptionsSource); the kernel implements no
	// providers — it only carries the key through the v3 → host conversion so any
	// host can plug its own sources. Open enum (schema pattern ^[a-z][a-z0-9_]*$):
	// an unknown key simply yields no options on hosts that don't register it. Use
	// Ref for a relation picker, Options for a hardcoded enum, OptionsSource for
	// host-computed lists. Pure UI metadata.
	OptionsSource string `json:"options_source,omitempty"`

	// DependsOn names ANOTHER field in the same action form (a header field or a
	// sibling item-field) whose current value supplies this picker's cascade
	// `filter_value`. Used with the Options object form (DynamicOptions) on a
	// dynamic_select. The host projects it onto modelbase.FieldDef.DependsOn
	// (json `depends_on`) so the SDK scopes + re-fetches the picker's options
	// when the depended-on field changes. Empty = no cascade. Optional.
	DependsOn string `json:"depends_on,omitempty"`

	// OptionFilter hides options of this field's relation / dynamic picker (see
	// Column.OptionFilter). The host projects it onto modelbase.FieldDef.OptionFilter.
	OptionFilter OptionFilter `json:"option_filter,omitempty"`
	// OptionFitment flags or hides this picker's options that the fitment rules
	// do not accept for a subject chosen in another field (see OptionFitment).
	// Mirrors Column.option_fitment. Pure UI metadata.
	OptionFitment *OptionFitment `json:"option_fitment,omitempty"`

	// Scan opts this action field into CAMERA BARCODE SCANNING: the SDK shows a
	// camera button that scans a barcode to FILL the field fast — a text/number
	// input (e.g. a SKU) or a dynamic_select reference (scan feeds the picker's
	// search so you pick without typing the UUID). The host projects it onto
	// modelbase.FieldDef.Scan. Country/business-agnostic UI metadata. Optional.
	Scan bool `json:"scan,omitempty"`

	// Searchable forces (true) or disables (false) the searchable combobox for a
	// select action field. Omitted = auto: the SDK/host switch to the combobox
	// when the field has more than modelbase.SearchableSelectThreshold options.
	// The host projects it onto modelbase.FieldDef.Searchable. Pure UI metadata.
	Searchable *bool `json:"searchable,omitempty"`

	// VisibleWhen declares CONDITIONAL VISIBILITY for this action field: the SDK
	// renders it only when a SIBLING field's current value matches the predicate
	// (see VisibleWhen). The host projects it onto modelbase.FieldDef.VisibleWhen
	// so the action-modal renderer shows/hides the field against the live form
	// values. A hidden field's value never gates submit. Nil = always visible.
	VisibleWhen *VisibleWhen `json:"visible_when,omitempty"`

	// ItemFields declares the columns of a repeatable line-items group. It is
	// set on a field with type "array" (the multi-row container — e.g. the
	// item rows of a "Recibir mercancía" modal, or the debit/credit lines of a
	// journal entry). Each ItemFields entry is itself an ActionField (the cell
	// widget for one column), so the structure is self-referential. The field's
	// value is an array of objects keyed by the ItemFields keys. The SDK
	// (dynamic-line-items) renders a row grid with add/remove controls.
	ItemFields []ActionField `json:"item_fields,omitempty"`

	// LockRows, set on a type:"array" line-items field, declares that its rows
	// are FIXED: the SDK (dynamic-line-items) hides the add-row and delete-row
	// controls so the user can only edit existing rows' cells (e.g. a receive
	// form prefilled from the ordered lines). Ignored on non-array fields.
	LockRows bool `json:"lock_rows,omitempty"`

	// Accept, MaxSize and StoragePath configure a field with type "upload" (a
	// file attachment input). They are declarative hints the SDK reads off the
	// served action metadata — the actual upload HANDLER lives in the host
	// (ops/SDK); this contract only lets authors DECLARE an upload field.
	//   Accept      — a comma-separated MIME / extension allow-list passed to the
	//                 file picker's `accept` attribute, e.g. "image/*,.pdf".
	//   MaxSize     — max accepted file size in BYTES (0 = host default).
	//   StoragePath — optional logical bucket / path prefix the host stores the
	//                 file under, e.g. "attachments/customers". Empty = host default.
	// All three are ignored on non-upload fields.
	Accept      string `json:"accept,omitempty"`
	MaxSize     int64  `json:"max_size,omitempty"`
	StoragePath string `json:"storage_path,omitempty"`

	// LabelImage, LabelIcon and LabelColor map a column of the REMOTE model a
	// dynamic_select (Ref / search_endpoint) resolves against to a visual the
	// SDK renders beside each option's label. They make a relation picker read
	// richly — a product thumbnail, a brand icon, a status colour — without
	// hardcoding per-option visuals (which Options[] covers for STATIC lists).
	// Each is the NAME of a field on the referenced model whose value the SDK
	// reads:
	//   LabelImage — a column holding an image URL (e.g. "image_url" → product
	//                photo / contact avatar / brand logo).
	//   LabelIcon  — a column holding an icon identifier.
	//   LabelColor — a column holding a CSS colour.
	// All optional and ignored on non-reference fields; existing pickers are
	// unaffected.
	LabelImage string `json:"label_image,omitempty"`
	LabelIcon  string `json:"label_icon,omitempty"`
	LabelColor string `json:"label_color,omitempty"`

	// Readonly marks the field (typically an ItemFields column, e.g. a computed
	// subtotal alongside Total) as display-only: the SDK renders its current
	// value but disables input. Pure UI metadata — the kernel neither derives
	// nor validates the value; the addon's own action handler computes it.
	Readonly bool `json:"readonly,omitempty"`

	// Total, on an ItemFields column, flags it for summation in the line-items
	// footer. The SDK renders a totals row summing every numeric column marked
	// Total (e.g. debit and credit of a journal entry). Ignored on flat fields.
	Total bool `json:"total,omitempty"`

	// Balance declares an optional, generic balance constraint on a line-items
	// (type "array") field: the summed Total of one column must equal the summed
	// Total of another (e.g. Σdebit == Σcredit). The SDK shows a balanced /
	// out-of-balance indicator and blocks submit until the two sides match. It
	// is deliberately domain-agnostic — "debit"/"credit" are just the two column
	// keys to reconcile. Ignored when ItemFields is empty.
	Balance *FieldBalanceRule `json:"balance,omitempty"`
}

// FieldBalanceRule is a declarative reconciliation constraint between two summed
// columns of a line-items field. Generic by design: the SDK sums DebitColumn and
// CreditColumn across all rows and reports balanced only when they are equal
// (and, unless RequireNonzero is false, strictly positive). A journal entry sets
// {debit_column:"debit", credit_column:"credit"}, but any two reconcilable
// columns work.
type FieldBalanceRule struct {
	DebitColumn    string `json:"debit_column"`
	CreditColumn   string `json:"credit_column"`
	Message        string `json:"message,omitempty"`
	RequireNonzero *bool  `json:"require_nonzero,omitempty"`
}

// DynamicOptions is the OBJECT form of a field/column `options` block: instead
// of a static value/label list, it declares WHERE a dependent picker's choices
// come from and HOW to project each option. It is the kernel-side mirror of the
// dependent-options contract — a dynamic_select whose candidates are scoped by a
// sibling field (DependsOn) and whose label is resolved from a related model.
//
// All fields map onto modelbase.FieldOptionsConfig so the host's
// OptionsConfigResolver can build the runtime query with zero per-app glue:
//
//	Source      — the real table the candidates come from (scope + computed cols).
//	FilterBy    — column on Source compared to the cascade `filter_value`.
//	Value       — column on Source that becomes the option's value.
//	LabelRef    — related model (key/table) whose row, looked up by Value (a
//	              foreign id), supplies the human label. Optional: when empty the
//	              label is Value itself.
//	Description — column on Source projected onto option.description (e.g. qty).
//
// Generic by design — no domain model name is baked into the kernel; an addon
// names its own tables here.
type DynamicOptions struct {
	Source   string `json:"source,omitempty"`
	FilterBy string `json:"filter_by,omitempty"`
	Value    string `json:"value,omitempty"`
	// Label names the column ON the Source row used as the option's display
	// text (and the column the `q` typeahead + ordering match against). When
	// empty the projection defaults to "name". Use it for a SAME-source picker
	// whose label is a column on Source itself (e.g. a product picker labelled
	// by `name`); LabelRef is its cross-model twin for when the label lives on
	// ANOTHER model keyed by Value. Setting Label also fixes search/ordering,
	// which otherwise fall back to Value (the raw id) when no label is declared.
	Label       string `json:"label,omitempty"`
	LabelRef    string `json:"label_ref,omitempty"`
	Description string `json:"description,omitempty"`
	// ExtraColumns lists additional scalar columns of Source that /options
	// returns on every option (as sibling keys of id/value/label), so a picker's
	// option_filter can test them client-side (e.g. ["status"] to hide cancelled
	// invoices). Names are lowercase snake_case identifiers; each must be a
	// column of Source when Source is an own model. Optional.
	ExtraColumns []string `json:"extra_columns,omitempty"`
}

// Fitment modes of OptionFitment.
const (
	// OptionFitmentFlag keeps every option and marks the ones that do not fit.
	OptionFitmentFlag = "flag"
	// OptionFitmentFilter hides the options that do not fit.
	OptionFitmentFilter = "filter"
)

// OptionFitment declares, on a picker column (or action field), that the
// candidates must fit a SUBJECT picked in another field of the same form (the
// row being edited, or the header of the document the row belongs to), using
// the fitment rules the organization keeps as records: a subject accepts
// targets according to those rules. The kernel only validates and carries the
// declaration; the SDK resolves it (rules + the subject row + the options'
// attributes), so no host code is involved.
//
//	SubjectField — name of the field holding the subject's id, looked up in the
//	               row first and then in the header form. ONE field: support for
//	               several subjects, if ever needed, arrives as a NEW additive
//	               field (e.g. subject_fields), never by changing this type.
//	               Required.
//	SubjectModel — model of the subject, whose row supplies the attributes the
//	               rules compare. Required.
//	TargetModel  — the rules' target model: names which rules apply and which
//	               attribute group of the option's row is compared. Required.
//	Mode         — "flag" (default: mark non-fitting options) or "filter" (hide
//	               them). A consumer that does not know a mode MUST behave as
//	               "flag" (marking never loses data). A subject with no rules
//	               for the target never flags or hides anything: no data is not
//	               a mismatch.
type OptionFitment struct {
	SubjectField string `json:"subject_field"`
	SubjectModel string `json:"subject_model"`
	TargetModel  string `json:"target_model"`
	Mode         string `json:"mode,omitempty"`
}

// OptionFilterRule hides options of a relation / dynamic picker. The SDK
// evaluates it client-side over the extra columns /options returns (see
// DynamicOptions.ExtraColumns). Field names the option property tested: an
// extra column (e.g. "status") or id/value/label/name/description/color/icon.
// Declare at least one of Equals / NotEquals / In / NotIn. Values are string,
// number or boolean. Comparison is trimmed + case-insensitive; positive rules
// need the property to exist, negative rules keep an option that lacks it.
type OptionFilterRule struct {
	Field     string `json:"field"`
	Equals    any    `json:"equals,omitempty"`
	NotEquals any    `json:"not_equals,omitempty"`
	In        []any  `json:"in,omitempty"`
	NotIn     []any  `json:"not_in,omitempty"`
}

// OptionFilter is one rule or a list of rules that must ALL pass (AND). The
// manifest accepts either an object or an array; it is always served as an
// array.
type OptionFilter []OptionFilterRule

// UnmarshalJSON accepts a single rule object or an array of rules.
func (f *OptionFilter) UnmarshalJSON(data []byte) error {
	t := bytesTrimSpace(data)
	if len(t) == 0 || string(t) == "null" {
		*f = nil
		return nil
	}
	if t[0] == '{' {
		var r OptionFilterRule
		if err := json.Unmarshal(data, &r); err != nil {
			return err
		}
		*f = OptionFilter{r}
		return nil
	}
	var list []OptionFilterRule
	if err := json.Unmarshal(data, &list); err != nil {
		return err
	}
	*f = list
	return nil
}

// FieldOptions carries a field/column `options` declaration that is EITHER a
// static value/label list (the historical array form) OR a dynamic-source
// object (DynamicOptions). The two never coexist for one field — a static enum
// uses the array, a dependent picker uses the object — so a single json key
// (`options`) holds whichever shape the author wrote. UnmarshalJSON peeks the
// first significant byte (`[` vs `{`) to pick the branch; MarshalJSON re-emits
// the shape that was set so the value round-trips byte-compatibly. A nil/empty
// FieldOptions marshals to nothing (omitempty-friendly via len()/IsZero()).
type FieldOptions struct {
	Static  []FieldOption
	Dynamic *DynamicOptions
}

// Len reports the number of static options (0 for a dynamic or empty block).
// Lets existing call-sites that did `len(c.Options)` keep working.
func (o FieldOptions) Len() int { return len(o.Static) }

// IsZero reports whether neither shape is set, so the field can be omitted.
func (o FieldOptions) IsZero() bool { return len(o.Static) == 0 && o.Dynamic == nil }

// UnmarshalJSON decodes either the array (static) or object (dynamic) form.
func (o *FieldOptions) UnmarshalJSON(data []byte) error {
	trimmed := bytesTrimSpace(data)
	if len(trimmed) == 0 || string(trimmed) == "null" {
		o.Static = nil
		o.Dynamic = nil
		return nil
	}
	switch trimmed[0] {
	case '[':
		var arr []FieldOption
		if err := json.Unmarshal(data, &arr); err != nil {
			return err
		}
		o.Static = arr
		o.Dynamic = nil
		return nil
	case '{':
		var dyn DynamicOptions
		if err := json.Unmarshal(data, &dyn); err != nil {
			return err
		}
		o.Dynamic = &dyn
		o.Static = nil
		return nil
	default:
		return fmt.Errorf("v3: options must be an array (static) or object (dynamic), got %q", string(trimmed[:1]))
	}
}

// MarshalJSON re-emits whichever shape is set.
func (o FieldOptions) MarshalJSON() ([]byte, error) {
	if o.Dynamic != nil {
		return json.Marshal(o.Dynamic)
	}
	if len(o.Static) > 0 {
		return json.Marshal(o.Static)
	}
	return []byte("null"), nil
}

// bytesTrimSpace trims leading/trailing JSON whitespace without importing
// bytes for a single call-site.
func bytesTrimSpace(b []byte) []byte {
	i := 0
	for i < len(b) && (b[i] == ' ' || b[i] == '\t' || b[i] == '\n' || b[i] == '\r') {
		i++
	}
	j := len(b)
	for j > i && (b[j-1] == ' ' || b[j-1] == '\t' || b[j-1] == '\n' || b[j-1] == '\r') {
		j--
	}
	return b[i:j]
}

// FieldOption is a value/label choice for select-typed action fields.
//
// Beyond {value,label} an option can carry OPTIONAL visual hints the SDK
// renders alongside the label so a static choice list reads richly (a coloured
// status dot, a brand icon, a thumbnail). They are generic, domain-agnostic
// presentation metadata — the runtime ignores them entirely; only the SDK
// option renderer reads them. All optional, so existing two-field options keep
// working unchanged.
//
//	Icon  — an icon identifier (lucide PascalCase or simple-icons slug) shown
//	        before the label.
//	Color — a CSS colour (hex / token) used for a dot / chip / text accent.
//	Image — a URL (or bundle-relative path) to a small image / avatar / logo
//	        rendered beside the label.
//	When  — an OPTIONAL cascade guard that gates THIS static option by the
//	        current value of a sibling enum field. When set, the option is only
//	        offered while the sibling's value satisfies the condition; the SDK
//	        hides the select entirely once no option applies. Omitted = the
//	        option always applies (retro-compatible with existing enums).
type FieldOption struct {
	Value string           `json:"value"`
	Label string           `json:"label"`
	Icon  string           `json:"icon,omitempty"`
	Color string           `json:"color,omitempty"`
	Image string           `json:"image,omitempty"`
	When  *OptionCondition `json:"when,omitempty"`
}

// OptionCondition gates a single STATIC FieldOption by the current value of a
// sibling enum field — the static twin of the relational cascade (DependsOn +
// the DynamicOptions object). It only ever appears inside the array form of
// `options`; the object form (DynamicOptions) already scopes via FilterBy.
//
//	Field — the sibling field whose value is evaluated. Optional: when empty the
//	        evaluation falls back to the container column/field's DependsOn, so an
//	        author can name the governing field once at the field level.
//	In    — the option applies when the sibling's value ∈ In (string compare).
//	NotIn — the option applies when the sibling's value ∉ NotIn.
//
// At least one of In / NotIn must be non-empty, and at least one of Field /
// container DependsOn must resolve a sibling — enforced by validation.
type OptionCondition struct {
	Field string   `json:"field,omitempty"`
	In    []string `json:"in,omitempty"`
	NotIn []string `json:"not_in,omitempty"`
}

// FieldValidation carries write-time + client-side validation for a column or
// action field. The kernel enforces these on create/update / action payload
// (locale-agnostic codes); the SDK localizes them to the operator's language.
type FieldValidation struct {
	Regex  string   `json:"regex,omitempty"`
	Min    *float64 `json:"min,omitempty"`
	Max    *float64 `json:"max,omitempty"`
	Custom string   `json:"custom,omitempty"`
}

// Tool is an LLM-facing action wired into the host agent-tool registry.
type Tool struct {
	Key         string                 `json:"key"`
	Description string                 `json:"description"`
	InputSchema map[string]interface{} `json:"input_schema,omitempty"`
	Handler     Handler                `json:"handler,omitempty"`
}

// AgentCapability declares one discoverable AI capability (contributions.
// agent_capabilities[]) the host copilot (Aby) can surface to a user: an
// answer, a guided walkthrough, an action, or a transaction, each carrying
// its own risk/confirmation policy so the copilot host can gate execution
// consistently across addons.
type AgentCapability struct {
	ID                   string                 `json:"id"`
	Title                string                 `json:"title"`
	Description          string                 `json:"description"`
	Kind                 string                 `json:"kind"` // answer|guide|act|transact
	Risk                 string                 `json:"risk"` // none|low|medium|high|critical
	Permission           string                 `json:"permission,omitempty"`
	Route                string                 `json:"route,omitempty"`
	InputSchema          map[string]interface{} `json:"input_schema,omitempty"`
	RequiresConfirmation bool                   `json:"requires_confirmation,omitempty"`
	Reversible           bool                   `json:"reversible,omitempty"`
	Tags                 []string               `json:"tags,omitempty"`
	Guide                *AgentGuide            `json:"guide,omitempty"`
}

// AgentGuide is the step-by-step walkthrough body of an AgentCapability of
// kind "guide": the copilot host drives the user through Steps, matching
// natural-language Intents to trigger the guide.
type AgentGuide struct {
	ID          string   `json:"id"`
	Title       string   `json:"title,omitempty"`
	Description string   `json:"description,omitempty"`
	Intents     []string `json:"intents,omitempty"`
	// Prerequisites lists other guide IDs that should run (or be offered) before
	// this one — e.g. customer segments before price lists.
	Prerequisites []string         `json:"prerequisites,omitempty"`
	Steps         []AgentGuideStep `json:"steps"`
}

// AgentGuideStep is one highlighted stop of an AgentGuide: Target names the
// federated UI element the host highlights (e.g. a data-testid-like anchor),
// optionally scoped to Route. AdvanceOn, when set, lets the SDK auto-advance
// on a DOM event instead of waiting for an explicit "next" from the user.
// Kind "concept" (or an empty Target) is a teaching popover without a DOM
// spotlight — used for domain context before UI steps.
type AgentGuideStep struct {
	ID          string             `json:"id"`
	Route       string             `json:"route,omitempty"`
	Target      string             `json:"target,omitempty"`
	Title       string             `json:"title"`
	Description string             `json:"description"`
	Kind        string             `json:"kind,omitempty"` // ui (default) | concept
	AdvanceOn   *AgentGuideAdvance `json:"advanceOn,omitempty"`
}

// AgentGuideAdvance declares the DOM event that auto-advances a guide step.
type AgentGuideAdvance struct {
	Event string `json:"event"` // click|change|input
}

// HelpGuide is one in-app help entry (contributions.guides[]): a short guide
// or guided tour for the host's help center. Steps reuse AgentGuideStep (a
// step targets a UI element, or is a "concept" step without spotlight), so the
// same runner that drives copilot walkthroughs drives these. Roles scopes the
// guide to the role keys of the org (empty = every user); Trigger "first_visit"
// makes the host start the guide automatically the first time a user opens
// Route, while "manual" (default) only lists it in the help center. Title,
// Description and step copy are i18n keys or literal text, translated by the
// host like the rest of the manifest.
type HelpGuide struct {
	Key         string           `json:"key"`
	Title       string           `json:"title"`
	Description string           `json:"description,omitempty"`
	Icon        string           `json:"icon,omitempty"`
	Roles       []string         `json:"roles,omitempty"`
	Permission  string           `json:"permission,omitempty"`
	Trigger     string           `json:"trigger,omitempty"` // manual (default) | first_visit
	Route       string           `json:"route,omitempty"`   // required when trigger=first_visit
	Order       int              `json:"order,omitempty"`
	Steps       []AgentGuideStep `json:"steps"`
}

// Subscription is an event handler. Must be backed by an event:subscribe capability.
type Subscription struct {
	Event   string  `json:"event"`
	Handler Handler `json:"handler"`
	Filter  string  `json:"filter,omitempty"`
	Comment string  `json:"comment,omitempty"` // author note; ignored by the runtime
}

// NotificationRule is one declarative in-app notification
// (contributions.notifications[]). The host matches `On` against canonical
// CRUD event names (addon.Model.action), renders Title/Body/Link with a tiny
// Mustache subset, and fans out to the audience described by To.
//
// When filters on the event (ops evaluates it in notification_bridge.go):
//   - keys are paths: "after.<field>", "before.<field>", a bare "<field>" (read
//     from after, then before) or one of id, model, action, addon_key, actor_id.
//     Paths are one level deep: nested objects are not reachable.
//   - values must be a string or a list of strings. The field is compared as
//     TEXT, exactly but ignoring case; a list matches ANY of its items (OR);
//     all keys must match (AND). A JSON boolean or number never matches: write
//     "true" or "5". There is no negation, comparison or substring, and an
//     empty string matches an absent field.
//
// Entered fires only when Field changed between before and after and the new
// value is one of Values (any non-empty value when Values is empty).
type NotificationRule struct {
	Key          string               `json:"key"`
	On           string               `json:"on"`
	Title        string               `json:"title"`
	Body         string               `json:"body,omitempty"`
	Severity     string               `json:"severity,omitempty"` // info|success|warning|error
	Icon         string               `json:"icon,omitempty"`
	Link         string               `json:"link,omitempty"`
	To           NotificationAudience `json:"to,omitempty"`
	ExcludeActor bool                 `json:"exclude_actor,omitempty"`
	When         map[string]any       `json:"when,omitempty"`
	Entered      *NotificationEntered `json:"entered,omitempty"`
	Comment      string               `json:"comment,omitempty"`
}

// NotificationAudience selects recipients for a NotificationRule.
// Type: "org" (default) | "roles" | "actor" | "field".
type NotificationAudience struct {
	Type  string   `json:"type,omitempty"`
	Roles []string `json:"roles,omitempty"`
	Path  string   `json:"path,omitempty"`
}

// NotificationEntered gates a rule on a before→after field transition.
type NotificationEntered struct {
	Field  string   `json:"field"`
	Values []string `json:"values"`
}

// Handler is the polymorphic invocation target for actions/tools/subscriptions.
type Handler struct {
	Type     string `json:"type"` // "wasm" | "webhook" | "compiled" | "connector" | "native" | "capability" | "set_fields"
	Function string `json:"function,omitempty"`
	URL      string `json:"url,omitempty"`
	// Operation names the metacore.native/v1 operation when Type=="native".
	Operation string `json:"operation,omitempty"`
	// Connector + Export target the export of ANOTHER addon's connector when
	// Type=="connector": the action runs `Export` on the addon that provides
	// connector `Connector`, org-scoped, with the action's field payload. This
	// lets an addon action drive a connector (messaging/payments/fiscal) it does
	// not own, WITHOUT duplicating that connector's client.
	Connector string `json:"connector,omitempty"`
	Export    string `json:"export,omitempty"`
	// Capability + Input, when Type=="capability", require a provider-neutral
	// capability contract (package capability, e.g. "messaging.whatsapp.send")
	// instead of naming a connector: the host dispatches to whichever installed
	// addon PROVIDES it (provides_capabilities[]) in the invoking org. Input
	// maps contract fields to record.<col> | payload.<field> | const:<literal>.
	Capability string            `json:"capability,omitempty"`
	Input      map[string]string `json:"input,omitempty"`

	// ---- type=="webhook" dispatch (RFC-01 §2.1). Valid ONLY on
	// contributions.actions[] handlers; tools, subscriptions and provided
	// capabilities reject them (the async outbox is another RFC).

	// URLRef reads the destination BASE URL from a connector credential of the
	// org, "<connector>.<credential>". Requires an http:fetch capability
	// "connector:<same ref>". Exclusive with URL and URLSetting.
	URLRef string `json:"url_ref,omitempty"`
	// URLSetting reads the base URL from a string setting of the addon
	// (settings[].key). The resolved host must ALSO be covered by a fixed-host
	// http:fetch capability. Exclusive with URL and URLRef.
	URLSetting string `json:"url_setting,omitempty"`
	// Path is appended to the URLRef/URLSetting base. It may embed
	// {record.<column>} and {payload.<field>} placeholders (path-escaped).
	Path string `json:"path,omitempty"`
	// Method is POST (default) | PUT | PATCH | DELETE.
	Method string `json:"method,omitempty"`
	// Signing selects how the outgoing request is authenticated.
	Signing *HandlerSigning `json:"signing,omitempty"`
	// SendRecord lists the record columns that travel in the body (default: only
	// the id), so a third party never receives the whole row.
	SendRecord []string `json:"send_record,omitempty"`
	// TimeoutMS is the TOTAL budget including retries, 1000..30000 (default 10000).
	TimeoutMS int `json:"timeout_ms,omitempty"`
	// Retries is the number of retries on network error / 429 / 5xx, 0..3
	// (default 2 when omitted; a pointer so an explicit 0 survives).
	Retries *int `json:"retries,omitempty"`
	// OnSuccess runs when the destination answers 2xx.
	OnSuccess *HandlerOnSuccess `json:"on_success,omitempty"`

	// ---- type=="set_fields" (RFC-02 §2.1).

	// Set maps column -> value for a declarative field change on the acted-on
	// row. A value is a scalar literal, null or a token: $now, $actor.id,
	// $payload.<field>, $record.<column>. A literal starting with "$" is written
	// "$$...". Valid only on contributions.actions[] with placement row.
	Set map[string]any `json:"set,omitempty"`
}

// HandlerSigning is the request-signing block of a webhook action handler.
type HandlerSigning struct {
	// Scheme is "metacore-hmac-v1" (shared secret per destination) or
	// "instance-ed25519-v1" (the instance's Ed25519 key, bound to host + path).
	Scheme string `json:"scheme"`
	// SecretRef is "<connector>.<credential>" (a type "secret" credential).
	// Required with metacore-hmac-v1, forbidden with instance-ed25519-v1. Never a
	// setting: settings do not get the secret treatment of connector credentials.
	SecretRef string `json:"secret_ref,omitempty"`
}

// HandlerOnSuccess is applied only on a 2xx answer of a webhook action.
type HandlerOnSuccess struct {
	// Set has the same contract as Handler.Set (set_fields).
	Set map[string]any `json:"set,omitempty"`
}

// ExtensionPoints is what this addon publishes for others to extend.
type ExtensionPoints struct {
	Events                  []PublishedEvent `json:"events,omitempty"`
	SlotKinds               []PublishedSlot  `json:"slot_kinds,omitempty"`
	ModelExtensionsAccepted []string         `json:"model_extensions_accepted,omitempty"`
	// NavAnchors are the domain screens this addon OWNS and lets other addons
	// plug into with contributions.navigation[].items[].attach_to (RFC
	// SDK-0001 §4). See NavAnchor.
	NavAnchors []NavAnchor `json:"nav_anchors,omitempty"`
}

// NavAnchor is a navigation anchor: a domain screen ("sales.order") with an
// owner, a main resource and the kinds of plug-ins it accepts.
type NavAnchor struct {
	// Key is "<section>.<name>" (or a bare section for host anchors).
	Key string `json:"key"`
	// Section must equal the prefix of Key and be in the closed registry.
	Section string `json:"section"`
	// Title / Icon are the i18n key and lucide icon of the anchor entry.
	Title string `json:"title"`
	Icon  string `json:"icon,omitempty"`
	// Model | Page | URL: exactly one, the main resource (list + detail).
	Model string `json:"model,omitempty"`
	Page  string `json:"page,omitempty"`
	URL   string `json:"url,omitempty"`
	// Order places the anchor inside its section (ascending). Nil =
	// DefaultNavOrder.
	Order *int `json:"order,omitempty"`
	// Accepts lists the As values plug-ins may use. A minor only adds.
	Accepts []string `json:"accepts"`
	// Permission is the capability needed to see the anchor.
	Permission string `json:"permission,omitempty"`
	// Provisional marks a temporary owner: a definitive anchor with the same
	// key wins over it (with a warning) instead of conflicting.
	Provisional bool `json:"provisional,omitempty"`
}

// PublishedEvent declares an event this addon emits.
type PublishedEvent struct {
	Name          string `json:"name"`
	PayloadSchema string `json:"payload_schema,omitempty"`
	Description   string `json:"description,omitempty"`
}

// PublishedSlot declares a UI slot this addon owns.
type PublishedSlot struct {
	Name        string `json:"name"`
	PropsSchema string `json:"props_schema,omitempty"`
	Description string `json:"description,omitempty"`
}

// Lifecycle is the hook map plus the upgrade ladder.
type Lifecycle struct {
	Install   string        `json:"install,omitempty"`
	Uninstall string        `json:"uninstall,omitempty"`
	Enable    string        `json:"enable,omitempty"`
	Disable   string        `json:"disable,omitempty"`
	Upgrade   []UpgradeStep `json:"upgrade,omitempty"`
}

// UpgradeStep is one entry in the upgrade ladder.
type UpgradeStep struct {
	From     string `json:"from"`
	Type     string `json:"type"` // "wasm" | "sql" | "webhook"
	Function string `json:"function"`
}

// I18n is the i18n bundle pointer.
type I18n struct {
	DefaultLocale string       `json:"default_locale"`
	Bundles       []I18nBundle `json:"bundles"`
}

// I18nBundle is a single (locale, path) pair.
type I18nBundle struct {
	Locale string `json:"locale"`
	Path   string `json:"path"`
}

// RBAC is the role + permission catalog.
type RBAC struct {
	Roles       []Role          `json:"roles,omitempty"`
	Permissions []PermissionDef `json:"permissions,omitempty"`
}

// Role is a named bundle of permission keys.
type Role struct {
	Key         string `json:"key"`
	Label       string `json:"label"`
	Description string `json:"description,omitempty"`
	// Icon is an optional Lucide PascalCase name (e.g. "Wrench") the host
	// materializes onto the org Role row for Equipo / Permisos chips.
	Icon string `json:"icon,omitempty"`
	// Color is an optional hex accent (#rrggbb). Hosts may ignore and pick a
	// default palette entry when empty.
	Color       string   `json:"color,omitempty"`
	Permissions []string `json:"permissions,omitempty"`
}

// PermissionDef declares a permission key.
type PermissionDef struct {
	Key         string `json:"key"`
	Label       string `json:"label,omitempty"`
	Description string `json:"description,omitempty"`
	// Models is the explicit capability -> (model, actions) mapping. Hosts
	// resolve a grant of Key against the data gate through it, so a capability
	// can cover a model owned by ANOTHER addon (pos.sale.read over the
	// customers-owned SalesOrder) or a model with no owner segment in the key
	// (caja.queue.read, refund_claims.settle). Only the listed (model, action)
	// pairs are authorized: a capability never leaks onto unmapped models.
	Models []PermissionModel `json:"models,omitempty"`
}

// PermissionModel is one (model, actions) entry of PermissionDef.Models.
type PermissionModel struct {
	// Model is the model key ("SalesOrder"), table name, or "addon.Model"
	// qualified key of any addon's model (cross-addon grants are the point).
	Model string `json:"model"`
	// Actions are the data-gate actions the capability authorizes: index, show,
	// create, update, delete, export, import, or a declared custom action key.
	Actions []string `json:"actions"`
}

// Setting is a user-facing tenant-scoped setting.
type Setting struct {
	Key         string          `json:"key"`
	Type        string          `json:"type"`
	Label       string          `json:"label,omitempty"`
	Description string          `json:"description,omitempty"`
	Default     interface{}     `json:"default,omitempty"`
	Required    bool            `json:"required,omitempty"`
	Options     []SettingOption `json:"options,omitempty"`
	// OptionsSource names a WASM export the host invokes to fetch this setting's
	// options at config time (type "dynamic_select"). For a CONNECTOR credential
	// the export runs with the org's connector context (connector_get resolves
	// the same connector), so options can be pulled live from the third-party API
	// (e.g. factura.com /v4/series). The export returns
	// {success,data:{options:[{value,label}]}}. Empty = static Options only.
	OptionsSource string `json:"options_source,omitempty"`
	// Ref (type "dynamic_select") names the model whose rows are the options
	// ("Warehouse"), resolved declaratively and bounded to the tenant — the same
	// primitive as a column's ref, without a WASM export. Use it OR
	// OptionsSource, not both.
	Ref string `json:"ref,omitempty"`
	// Section binds this setting to a FormLayout section (by its key), exactly
	// like a Column.Section — lets a connector's credentials group into the
	// connector's form_layout sections / wizard steps. Empty = the implicit
	// first/General section.
	Section string `json:"section,omitempty"`
	// Validation is an optional constraint hint (e.g. a regex or a named rule)
	// the host applies when collecting the value. Used by connector credentials.
	Validation string `json:"validation,omitempty"`
	// Scope says at which level the value lives. "org" (default) is one value
	// per organization. "branch" lets each branch override it: the effective
	// value for a branch is its own override, else the org value, else Default
	// (see manifest.ResolveSetting). Lets a chain run a strict stock policy in
	// one store and a permissive one in another (POS-1). "market" does the same
	// per market ("mx", "us"): market override, else org value, else Default
	// (see manifest.ResolveSettingScoped; precedence market > branch > org >
	// default).
	Scope string `json:"scope,omitempty"`
	// VisibleWhen shows this setting only while a SIBLING setting (same
	// settings[] list, or the same connector's credentials) has a given value
	// (field + equals | in; class is not supported here). Pure UI metadata the
	// SDK evaluates; a hidden setting keeps its stored value and still counts
	// for required checks only while visible.
	VisibleWhen *VisibleWhen `json:"visible_when,omitempty"`
	// WriteOnly marks a value the host accepts but NEVER serves back (API
	// tokens, passwords): reads return only whether it is set. Implied for
	// type "secret"; use it for string/json settings that hold credentials.
	// A write_only setting cannot declare a default.
	WriteOnly bool `json:"write_only,omitempty"`
	// Auto marks a connector credential the HOST generates instead of asking a
	// person to invent and paste it. Only valid on a connector credential of
	// type "secret" (never a third-party key: Stripe, Mercado Pago, Emissary,
	// YSell cannot be self-generated). Known values: see SettingAuto*. The
	// host creates the value when the addon is installed or upgraded, stores it
	// encrypted, hides the field in the connect form and offers "rotate". A
	// required auto credential is never reported missing. Empty = a person
	// supplies it (today's behaviour).
	Auto string `json:"auto,omitempty"`
}

// SettingOption is a value/label pair for select-typed settings.
type SettingOption struct {
	Value string `json:"value"`
	Label string `json:"label"`
}

// Billing groups marketplace billing surface.
type Billing struct {
	MeteredEvents []MeteredEvent `json:"metered_events,omitempty"`
}

// MeteredEvent declares a billing meter.
type MeteredEvent struct {
	Event        string  `json:"event"`
	Unit         string  `json:"unit"`
	RevenueShare float64 `json:"revenue_share,omitempty"`
}

// Preset block for kind: "Preset" manifests.
type Preset struct {
	// Extends names the preset this one builds on (e.g. a company's private
	// preset over a public vertical). The host resolves the base, then
	// flattens this manifest on top of it (preset.Flatten): Addons are added or
	// patched by key, RemoveAddons drops base entries and Defaults are merged
	// per key strategy. Nil = a standalone preset.
	Extends *PresetExtends `json:"extends,omitempty"`
	// Addons may be empty when Extends is set (an overlay that only changes
	// defaults); a standalone preset must list at least one.
	Addons []PresetAddon `json:"addons"`
	// RemoveAddons drops addons the base preset lists. Only valid with Extends.
	RemoveAddons []string               `json:"remove_addons,omitempty"`
	Defaults     map[string]interface{} `json:"defaults,omitempty"`
}

// PresetExtends references the base preset by key and semver range. The host
// picks the highest published version that satisfies Version.
type PresetExtends struct {
	Key     string `json:"key"`
	Version string `json:"version"`
}

// PresetAddon is one entry in a preset's bundle list.
//
// Requires names other addon keys in the SAME preset that must be
// installed before this one. The preset resolver topologically sorts the
// addons on this field so the install loop respects ordering even when
// the preset author lists them out of order. Empty/nil = no constraint
// beyond the preset's declared manifest order. References to keys that
// are not part of the preset are reported as errors at resolve time —
// cross-preset dependencies are not modelled here (those are the host's
// concern, e.g. ops's marketplace catalog).
type PresetAddon struct {
	Key      string   `json:"key"`
	Version  string   `json:"version"`
	Optional bool     `json:"optional,omitempty"`
	Requires []string `json:"requires,omitempty"`
}

// Theme block for kind: "Theme" manifests.
type Theme struct {
	Tokens        string            `json:"tokens,omitempty"`
	Fonts         []string          `json:"fonts,omitempty"`
	IconOverrides map[string]string `json:"icon_overrides,omitempty"`
}

// ConnectorPack block for kind: "ConnectorPack" manifests.
type ConnectorPack struct {
	Providers []ConnectorProvider `json:"providers,omitempty"`
}

// ConnectorProvider declares a third-party API + its credential settings.
type ConnectorProvider struct {
	Key         string    `json:"key"`
	Label       string    `json:"label,omitempty"`
	Credentials []Setting `json:"credentials"`
}

// Signature is the detached ed25519 signature over the manifest body.
type Signature struct {
	Algorithm string `json:"algorithm"`
	KeyID     string `json:"key_id"`
	Value     string `json:"value"`
	SignedAt  string `json:"signed_at"`
}

// ImportSpec is a model's spreadsheet-import declaration in a v3 manifest —
// the addon-authored twin of modelbase.ImportSpec. It is the single source of
// truth for BOTH the template the user downloads and the parser that reads the
// filled file back, so a column cannot be renamed in one half without the
// other following. Omitting the block lets the kernel derive a spec from the
// model's own columns.
type ImportSpec struct {
	// Columns is the ordered column list of the template.
	Columns []ImportColumn `json:"columns"`
	// MaxRows caps a single upload. Zero uses the kernel default.
	MaxRows int `json:"max_rows,omitempty"`
	// SheetName titles the data sheet of the generated workbook. Empty uses
	// the model's label.
	SheetName string `json:"sheet_name,omitempty"`
	// Instructions are free-form lines rendered on a second sheet — the place
	// to state what the import does NOT cover.
	Instructions []string `json:"instructions,omitempty"`
}

// ImportColumn is one spreadsheet column of an ImportSpec.
type ImportColumn struct {
	// Key is the column (or dot-path) the cell value is written to.
	Key string `json:"key"`
	// Header is the human title written into the template, and the primary
	// match when reading a file back.
	Header string `json:"header"`
	// Aliases are extra headers accepted on the way in. Matching ignores case
	// and a trailing "*", so those variants need not be listed.
	Aliases []string `json:"aliases,omitempty"`
	// Required rejects the row when the cell is empty.
	Required bool `json:"required,omitempty"`
	// Type mirrors the column type and drives cell validation.
	Type string `json:"type,omitempty"`
	// Example fills the sample row of the template.
	Example string `json:"example,omitempty"`
	// Hint is the short description rendered under the example row.
	Hint string `json:"hint,omitempty"`
	// Generator names a host-registered value provider used when the cell is
	// left blank (e.g. "random_secret"). Unknown names leave the value absent.
	Generator string `json:"generator,omitempty"`
	// Transform names a cell post-processor (e.g. "media_url") run after
	// coercion. Unknown names fail the row at import time.
	Transform string `json:"transform,omitempty"`
}

// Condition is a declarative predicate the HOST evaluates server-side before it
// serves a contribution to an organization. It is the cross-addon visibility
// primitive: an addon can contribute a nav entry, an action or a widget that
// only materialises when some OTHER addon is present in that org, or when a
// third-party CONNECTOR the contribution depends on is actually connected.
//
//	"condition": { "addon_installed": "workshop" }
//	"condition": { "connector_connected": "factura_com" }
//
// A nil Condition means "always". An empty Condition (no predicate set) is also
// "always" — forward-compatible with hosts that don't know a newer predicate.
// Unlike VisibleWhen (a client-side, single-sibling form predicate the SDK
// evaluates against the record being edited), Condition is resolved on the
// server against org-level installation state, so a contribution filtered out
// by it never reaches the browser.
type Condition struct {
	// AddonInstalled is the addon key that must be installed in the current
	// organization for the contribution to be served (e.g. "workshop"). The
	// host answers it with its authoritative installation table — in the
	// kernel that is installer.Installer.IsInstalled. Empty = no constraint.
	AddonInstalled string `json:"addon_installed,omitempty"`
	// ConnectorConnected is the key of a connector — one of this manifest's own
	// connectors[] — that must be CONNECTED for the organization (credentials
	// supplied, integration healthy) for the contribution to be usable. It is
	// the capability gate for everything that talks to a third party: stamping
	// a CFDI through a PAC, sending a WhatsApp message, charging a card.
	// Declaring it is what stops a button from looking operational on an org
	// that never configured the integration. Empty = no constraint.
	//
	// Unlike AddonInstalled (a soft dependency the operator cannot act on from
	// the screen where it bites), an unmet connector gate is REMEDIABLE — the
	// operator can go connect it — which is why the default Unmet policy
	// differs. See Unmet.
	ConnectorConnected string `json:"connector_connected,omitempty"`
	// Unmet selects what the host does when the org-level predicate does NOT
	// hold:
	//
	//	"disable" — serve the contribution but mark it inert, carrying a
	//	            machine-readable reason the SDK renders as a tooltip
	//	            ("Conecta factura.com para timbrar"). Default for a
	//	            ConnectorConnected gate: a button that silently vanishes
	//	            teaches nothing, a disabled one names the fix.
	//	"hide"    — do not serve the contribution at all. Default for an
	//	            AddonInstalled gate: an addon the org has not installed is
	//	            not a fix the operator can apply from this screen.
	//
	// Empty = the per-predicate default above (see UnmetPolicy). A host that
	// does not understand a value falls back to "hide", never less safe than
	// serving the contribution.
	Unmet string `json:"unmet,omitempty"`
	// Field/Operator/Value optionally gate a row action on the target record
	// (see RowCondition for the operator vocabulary); with operator all|any,
	// Conditions combines nested predicates. The SERVER enforces it: an action
	// whose target row does not match is refused, whatever the client shows.
	Field      string         `json:"field,omitempty"`
	Operator   string         `json:"operator,omitempty"`
	Value      any            `json:"value,omitempty"`
	Conditions []RowCondition `json:"conditions,omitempty"`
}

// Unmet policies for Condition.Unmet.
const (
	UnmetHide    = "hide"
	UnmetDisable = "disable"
)

// UnmetPolicy resolves the effective Unmet policy: the declared value when the
// author set one, else the per-predicate default — "disable" for a connector
// gate the operator can go fix, "hide" otherwise. A nil condition reports "".
func (c *Condition) UnmetPolicy() string {
	if c == nil {
		return ""
	}
	switch strings.TrimSpace(c.Unmet) {
	case UnmetDisable:
		return UnmetDisable
	case UnmetHide:
		return UnmetHide
	}
	if strings.TrimSpace(c.ConnectorConnected) != "" {
		return UnmetDisable
	}
	return UnmetHide
}

// SatisfiedBy reports whether the ORG-LEVEL predicates hold. installed answers
// "is this addon key installed for the org at hand?" and connected answers "is
// this connector key connected for the org at hand?". A nil resolver means the
// host cannot answer that predicate, in which case it is treated as met so an
// unaware host never silently hides or disables contributions. Field/Operator/
// Value are record-level and deliberately NOT evaluated here.
func (c *Condition) SatisfiedBy(installed func(addonKey string) bool, connected func(connectorKey string) bool) bool {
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

// Satisfied reports whether the addon-installation predicate holds. It is
// SatisfiedBy with no connector resolver — kept for hosts that only know the
// addon_installed predicate; a connector gate they cannot resolve is treated as
// met rather than silently hiding the contribution.
func (c *Condition) Satisfied(installed func(addonKey string) bool) bool {
	return c.SatisfiedBy(installed, nil)
}

// Route is one entry of a declarative routing table
// (contributions.routes[]). It answers a single question — "for this decision
// DOMAIN, when the record looks like MATCH, which named HANDLER wins?" — and
// the host resolves it per organization over the routes of every INSTALLED
// addon.
//
// The kernel is deliberately agnostic about what any of these strings mean.
// Domain and Handler are opaque vocabulary owned by the addons that agree on
// them; the kernel only matches attributes, applies precedence and honours the
// installation gate. That is what keeps a cross-addon decision (which addon
// fulfils an order line: move stock directly, allocate across warehouses, open
// a work order) out of the framework as domain knowledge while still being
// resolvable by it.
//
//	{ "domain": "fulfillment",
//	  "match": { "product_type": "service" },
//	  "handler": "service_workorder",
//	  "priority": 100,
//	  "condition": { "addon_installed": "workshop" } }
type Route struct {
	// Domain is the decision table this route belongs to (e.g. "fulfillment").
	// Required, snake_case.
	Domain string `json:"domain"`
	// Match is the attribute predicate: every key must equal the corresponding
	// attribute of the record being routed. An EMPTY match is the domain's
	// CATCH-ALL (it matches anything) — that is how an addon declares the
	// default handler. Values are compared as strings, exactly.
	Match map[string]string `json:"match,omitempty"`
	// Handler is the opaque name the winning route resolves to. Required.
	Handler string `json:"handler"`
	// Priority breaks ties: the highest priority wins. Default 0. Routes with
	// a more specific Match should carry a higher priority than the catch-all
	// they override. Equal priorities are broken deterministically — see
	// routing.Table.Resolve.
	Priority int `json:"priority,omitempty"`

	// Condition gates this contribution server-side: when set, the host only
	// serves it to organizations where the predicate holds (e.g. another addon
	// is installed). Nil = always served. See Condition.
	Condition *Condition `json:"condition,omitempty"`
}

// CrossRule is one declarative cross-record rule. Kind selects the shape:
//
//	ref_state — the parent row (Parent, addressed by this row's Ref column)
//	            must match Require (parent column -> scalar or list). Checked
//	            on create and when Ref changes on update.
//	            With Enforce "always" it is checked on every create, update
//	            and delete instead (the row is frozen while the parent is
//	            outside Require).
//	sum_lte   — sum(Sum over this model's rows sharing the same Ref and
//	            matching Where) must stay <= parent.Max. The parent row is
//	            locked FOR UPDATE first so concurrent writers serialize.
//	unique    — no other live row of THIS model in the organization (matching
//	            Where) has the same values in Columns. Validated on write, with
//	            no DDL index, so installing it never fails on a tenant that
//	            already holds duplicates; an edit that leaves Columns and Where
//	            untouched is not re-checked. Ref/Parent are not used. The
//	            installer then backs the rule with a partial UNIQUE index
//	            (CONCURRENTLY) only when the table holds no duplicates; with
//	            duplicates the upgrade still succeeds and the host lists them
//	            (GET /dynamic/:model/unique-violations).
//
// SECURITY: nothing here is free-form SQL — columns are identifiers checked
// against the manifest, values are bound parameters.
type CrossRule struct {
	Kind     string         `json:"kind"`
	ErrorKey string         `json:"error_key"`
	Ref      string         `json:"ref"`
	Parent   string         `json:"parent"`
	Require  map[string]any `json:"require,omitempty"`
	Sum      string         `json:"sum,omitempty"`
	Max      string         `json:"max,omitempty"`
	Where    map[string]any `json:"where,omitempty"`
	// Columns are the own columns a unique rule keeps unique together (e.g.
	// ["branch_id", "code"]). A row with any of them empty is not checked.
	Columns []string `json:"columns,omitempty"`
	// Field is the column a unique violation is reported on (a 422 field
	// error with code "duplicate"); one of Columns, defaults to the last one.
	Field string `json:"field,omitempty"`
	// OnMissingParent decides what happens when the referenced parent row does
	// not exist (yet): "reject" (default, fail closed) or "skip" (the rule is
	// not applied for this write). Use "skip" only when the flow legitimately
	// writes children before their parent (e.g. POS tenders before the order).
	OnMissingParent string `json:"on_missing_parent,omitempty"`
	// Enforce widens WHEN a ref_state rule is checked:
	//   ""       (default) — on create and when Ref changes on update. A later
	//                        edit of a row whose parent moved on is allowed
	//                        (a payment edited after its session closed).
	//   "always" — on EVERY write of the row: create, any update (even one that
	//              keeps Ref) and delete. The row is FROZEN while its parent is
	//              outside Require — e.g. the lines of a quote once it is
	//              accepted: none can be added, edited or removed (QA LIVE-10).
	// Only valid on ref_state.
	Enforce string `json:"enforce,omitempty"`
}

// DocumentForms is the guided create flow of a document-like model. Mirrors the
// SDK's DocumentFormsManifest (runtime-react/src/types.ts) 1:1.
type DocumentForms struct {
	// TypeField is the model column that discriminates the document type (e.g.
	// "type"); the SDK writes the picked type's value into it. Must be a column
	// of the owning model. Empty = the type is not written.
	TypeField string `json:"type_field,omitempty"`
	// LinesField is the default payload field receiving the line items (a type's
	// lines.field overrides it). Empty = "lines".
	LinesField string `json:"lines_field,omitempty"`
	// Types are the selectable document types, in display order. At least one.
	Types []DocumentFormType `json:"types"`
}

// DocumentFormType is one selectable document type.
type DocumentFormType struct {
	// Key identifies the type within the model (lowercase snake_case, unique).
	Key string `json:"key"`
	// Label is the card title (literal or i18n key).
	Label       string `json:"label"`
	Description string `json:"description,omitempty"`
	Icon        string `json:"icon,omitempty"`
	// Value is what the SDK writes into type_field (e.g. "E"). Empty = key.
	Value string `json:"value,omitempty"`
	// Fields are the type's header fields, same vocabulary as Action.Fields.
	Fields []ActionField `json:"fields"`
	// Defaults are fixed values that travel with this type's create payload.
	Defaults map[string]any `json:"defaults,omitempty"`
	// Lines gives the type a line-items step: `true` (all defaults) or an object.
	// `false` / absent = no lines step.
	Lines *DocumentFormLines `json:"lines,omitempty"`
	// Endpoint overrides the create endpoint for this type. Empty = the model's.
	Endpoint string `json:"endpoint,omitempty"`
	// SubmitLabel is the final button text (literal or i18n key).
	SubmitLabel string `json:"submit_label,omitempty"`

	// --- DocumentEditor (plan Pitsline 2026-10-05, patches 07/09) ---------
	// Layout is "wizard" (default, today's flow) or "editor" (one screen).
	Layout string `json:"layout,omitempty"`
	// Party is the counterparty card (customer / supplier) of the editor.
	Party *DocumentFormParty `json:"party,omitempty"`
	// Sources are the «Cargar desde…» documents whose lines are copied.
	Sources []DocumentFormSource `json:"sources,omitempty"`
	// Preview names the analyze-only action that renders the pre-stamp preview.
	Preview *DocumentFormPreview `json:"preview,omitempty"`
	// SubmitAction saves through a create-placed model action instead of the
	// generic create (e.g. Payment → collect_multi_payment_create).
	SubmitAction string `json:"submit_action,omitempty"`

	// CreateModel delegates this type's creation to ANOTHER model's own create
	// flow: «Crear» opens that model's page with its create (document form or
	// record form) already open, instead of a form here. For a listing whose
	// rows are born elsewhere — fiscal_mexico's FiscalDocument invoices are
	// stamped from customers.Invoice — so the filtered view still offers
	// «Crear» without duplicating the other addon's form. Model key, optionally
	// addon-qualified ("customers.Invoice"). Excludes fields, lines, endpoint,
	// submit_action and the editor block: nothing is created here.
	CreateModel string `json:"create_model,omitempty"`
}

// DocumentFormParty: which header field picks the counterparty and what the
// PartyCard shows. Extension columns (fiscal_data.*) are always appended.
type DocumentFormParty struct {
	Field    string            `json:"field"`
	Model    string            `json:"model"`
	Endpoint string            `json:"endpoint,omitempty"`
	Summary  []string          `json:"summary,omitempty"`
	Credit   map[string]string `json:"credit,omitempty"`
}

// DocumentFormSource is one «Cargar desde…» origin.
type DocumentFormSource struct {
	Key           string            `json:"key"`
	Label         string            `json:"label"`
	Model         string            `json:"model"`
	Lines         string            `json:"lines"`
	Map           map[string]string `json:"map,omitempty"`
	Header        map[string]string `json:"header,omitempty"`
	LinkField     string            `json:"link_field,omitempty"`
	OptionFilter  json.RawMessage   `json:"option_filter,omitempty"`
	RequiresAddon string            `json:"requires_addon,omitempty"`

	// --- Cantidad pendiente (crear desde otro documento) -------------------
	// QtyField is the source line's quantity column. Empty = "quantity".
	QtyField string `json:"qty_field,omitempty"`
	// LineLinkField is the column of THIS document's line model that stores
	// the source line id (e.g. invoice_items.sales_order_item_id). With it the
	// runtime serves the pending quantity per source line (source quantity −
	// what live documents of this model already consumed) and rejects a save
	// that exceeds it.
	LineLinkField string `json:"line_link_field,omitempty"`
	// RemainingQtyField is a source line column that already holds the pending
	// quantity (kept by the source's addon). Wins over the computed one.
	RemainingQtyField string `json:"remaining_qty_field,omitempty"`
	// RemainingEndpoint is an addon-owned GET endpoint that serves the source
	// lines with their pending quantity (`?id=<source id>`). The SDK reads it
	// instead of the runtime's; the addon's own handler validates the save.
	RemainingEndpoint string `json:"remaining_endpoint,omitempty"`
	// ExcludeStates are states of THIS document that do not consume the
	// source (e.g. cancelled, void). Read from the model's stage_field (or
	// `state`).
	ExcludeStates []string `json:"exclude_states,omitempty"`
}

// DocumentFormPreview: row action called with analyze=true on the draft.
type DocumentFormPreview struct {
	Action        string `json:"action"`
	RequiresAddon string `json:"requires_addon,omitempty"`
	Label         string `json:"label,omitempty"`
}

// DocumentFormOpenDocuments feeds PaymentAllocator (lines.kind = allocation).
type DocumentFormOpenDocuments struct {
	Model             string          `json:"model"`
	PartyField        string          `json:"party_field"`
	BalanceField      string          `json:"balance_field"`
	NumberField       string          `json:"number_field"`
	TotalField        string          `json:"total_field,omitempty"`
	DueField          string          `json:"due_field,omitempty"`
	IssuedField       string          `json:"issued_field,omitempty"`
	MethodField       string          `json:"method_field,omitempty"`
	LineDocumentField string          `json:"line_document_field"`
	LineAmountField   string          `json:"line_amount_field"`
	OptionFilter      json.RawMessage `json:"option_filter,omitempty"`
}

// DocumentFormLines configures the line-items step of a document type. In the
// manifest it is `true` or an object; `false` disables it.
type DocumentFormLines struct {
	// Field is the payload field receiving the lines. Empty = DocumentForms.LinesField.
	Field string `json:"field,omitempty"`
	// Columns are optional editor columns ("discount", "tax", "unit"...).
	Columns []string `json:"columns,omitempty"`
	// PriceSource is "sale" (list price, default) or "cost" (purchases).
	PriceSource string `json:"price_source,omitempty"`
	// Required: at least one line is needed to save. Nil = true.
	Required *bool `json:"required,omitempty"`
	// Title is the step heading. Empty = the SDK default.
	Title string `json:"title,omitempty"`
	// DiscountMode: "percent" (default), "amount" or "both". Must match the
	// line model's formula (customers.InvoiceItem subtracts an AMOUNT).
	DiscountMode string `json:"discount_mode,omitempty"`
	// Kind: sale (default) | purchase | credit | allocation | workorder.
	Kind string `json:"kind,omitempty"`
	// OpenDocuments is required when Kind = allocation.
	OpenDocuments *DocumentFormOpenDocuments `json:"open_documents,omitempty"`

	// off records an explicit `false` so Enabled() can tell it from `true`.
	off bool
}

// Enabled reports whether the type has a line-items step (nil-safe).
func (l *DocumentFormLines) Enabled() bool { return l != nil && !l.off }

type documentFormLinesAlias DocumentFormLines

// UnmarshalJSON accepts `true`, `false` or the object form.
func (l *DocumentFormLines) UnmarshalJSON(data []byte) error {
	switch t := string(bytesTrimSpace(data)); t {
	case "true", "null":
		*l = DocumentFormLines{}
		return nil
	case "false":
		*l = DocumentFormLines{off: true}
		return nil
	}
	var a documentFormLinesAlias
	if err := json.Unmarshal(data, &a); err != nil {
		return err
	}
	*l = DocumentFormLines(a)
	return nil
}

// MarshalJSON re-emits `true` for an option-less step, `false` when disabled,
// the object otherwise, so a manifest round-trips.
func (l DocumentFormLines) MarshalJSON() ([]byte, error) {
	if l.off {
		return []byte("false"), nil
	}
	if l.Field == "" && len(l.Columns) == 0 && l.PriceSource == "" && l.Required == nil && l.Title == "" &&
		l.DiscountMode == "" && l.Kind == "" && l.OpenDocuments == nil {
		return []byte("true"), nil
	}
	return json.Marshal(documentFormLinesAlias(l))
}

// StageAuthority declares that an action is the authority for the listed stage
// transitions of its target model (see Action.StageAuthority).
type StageAuthority struct {
	// Authority is the source of the authority. The only value is
	// "action_permission": the caller's permission to run THIS action.
	Authority string `json:"authority"`
	// Transitions are "<from>-><to>" pairs, each declared in the target model's
	// stage machine. Required, non-empty.
	Transitions []string `json:"transitions"`
}

// StageAuthorityActionPermission is the only StageAuthority.Authority value.
const StageAuthorityActionPermission = "action_permission"

// ModelView is the SQL definition of a view-backed model (Model.view).
type ModelView struct {
	// SQL is a single SELECT statement (no trailing ";"). It is stored as the
	// view body verbatim, so it must come from the manifest author, never from
	// request data.
	SQL string `json:"sql"`
}

// Contract is a versioned capability contract owned by a "contract" addon.
type Contract struct {
	// Key is "<family>.<name>" in lower snake case, e.g. "acme.document". The
	// FAMILY of a contract is its first segment (Family()): there is no
	// separate field, so the two can never disagree. The owning addon is
	// conventionally "<family>_core".
	Key string `json:"key"`
	// Version is the contract's semver. A minor is additive only.
	Version string `json:"version"`
	// Operations are the verbs a provider implements.
	Operations []ContractOperation `json:"operations,omitempty"`
	// Events the contract emits, each versioned.
	Events []ContractEvent `json:"events,omitempty"`
	// States binds the canonical record's stage machine to the contract.
	States *ContractStates `json:"states,omitempty"`
	// WritableModels are the owner's models a provider may write (R-B).
	WritableModels []string `json:"writable_models,omitempty"`
	// ProviderSettings are the per-provider settings the base renders.
	ProviderSettings []ContractSetting `json:"provider_settings,omitempty"`
	// Selection says how a provider is chosen at runtime.
	Selection *ContractSelection `json:"selection,omitempty"`
	// Health names the operation polled to report a provider's status.
	Health *ContractHealth `json:"health,omitempty"`
	// Conformance is the path of the contract's conformance vectors.
	Conformance string `json:"conformance,omitempty"`
	// Deprecated marks this contract version line as superseded.
	Deprecated *Deprecation `json:"deprecated,omitempty"`
}

// Family is the first segment of the contract key ("acme" for "acme.document").
func (c Contract) Family() string {
	if i := strings.Index(c.Key, "."); i > 0 {
		return c.Key[:i]
	}
	return c.Key
}

// Contract operation failover modes (plan §4A.3).
const (
	// FailoverNever: the effect is irreversible or the outcome can be
	// indeterminate; the call stays pending and is reconciled, never retried on
	// another provider.
	FailoverNever = "never"
	// FailoverAllowed: reads and idempotent calls without external effect.
	FailoverAllowed = "allowed"
	// FailoverBeforeEffect: the host may retry on another provider only when
	// the failed provider provably did not receive the request.
	FailoverBeforeEffect = "before_effect"
)

// ContractOperation is one verb of a contract.
type ContractOperation struct {
	Key string `json:"key"`
	// Kind is "action" (changes state) or "query" (read-only).
	Kind   string `json:"kind"`
	Input  string `json:"input,omitempty"`
	Output string `json:"output,omitempty"`
	// Idempotent promises that repeating the call with the same key is safe.
	Idempotent bool `json:"idempotent,omitempty"`
	// TimeoutS is the per-call budget in seconds (0 = host default).
	TimeoutS int `json:"timeout_s,omitempty"`
	// Failover is "never", "allowed" or "before_effect" (FailoverNever,
	// FailoverAllowed, FailoverBeforeEffect): whether and when the host may
	// retry the operation on another provider after a failure. Empty = never.
	Failover string `json:"failover,omitempty"`
	// Errors is the closed set of error codes the operation may return.
	Errors []string `json:"errors,omitempty"`
	// Required false makes the operation optional for a provider (default true).
	Required *bool `json:"required,omitempty"`
	// Deprecated marks this operation as superseded.
	Deprecated *Deprecation `json:"deprecated,omitempty"`
}

// ContractEvent is a versioned event of a contract.
type ContractEvent struct {
	Name    string `json:"name"`
	Version int    `json:"version"`
	// PayloadSchema is the path of the payload JSON schema. Optional on
	// purpose: making it required later would break manifests, relaxing it
	// never does; the conformance suite is what asks for it.
	PayloadSchema string `json:"payload_schema,omitempty"`
}

// ContractStates binds a model's stage machine to a contract.
type ContractStates struct {
	Model string `json:"model"`
	Field string `json:"field"`
	// Indeterminate is the stage an unknown outcome stays in.
	Indeterminate string `json:"indeterminate,omitempty"`
}

// ContractSetting is one provider setting declared by a contract.
type ContractSetting struct {
	Key     string   `json:"key"`
	Type    string   `json:"type"`
	Options []string `json:"options,omitempty"`
	Default any      `json:"default,omitempty"`
	// ConfirmTypedOn names the value that demands a typed confirmation.
	ConfirmTypedOn string `json:"confirm_typed_on,omitempty"`
}

// ContractSelection is the runtime provider-selection policy.
type ContractSelection struct {
	// Cardinality is "one" (a single active provider) or "many".
	Cardinality string `json:"cardinality,omitempty"`
	// Scopes the binding may be set at: org|entity|branch|country|channel.
	Scopes []string `json:"scopes,omitempty"`
}

// ContractHealth is the periodic provider health probe.
type ContractHealth struct {
	Operation string `json:"operation"`
	// Every is a duration such as "5m".
	Every string `json:"every,omitempty"`
}

// Implements declares that the addon implements a contract of another addon.
type Implements struct {
	// Contract is the contract key.
	Contract string `json:"contract"`
	// Version is a semver range the implemented contract must satisfy.
	Version string `json:"version"`
	// Scope lists the binding scopes (org|entity|branch|country|channel) at
	// which this implementation can be selected; empty = any scope the
	// contract's selection allows.
	Scope []string `json:"scope,omitempty"`
	// Countries scopes the implementation to ISO 3166-1 alpha-2 markets.
	Countries []string `json:"countries,omitempty"`
	// Operations lists the operations implemented (empty = all required).
	Operations []string `json:"operations,omitempty"`
}

// ExtendsAddon names the addon an extension complements.
type ExtendsAddon struct {
	Key     string `json:"key"`
	Version string `json:"version"`
}
