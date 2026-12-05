package dynamic

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"reflect"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/asteby/metacore-kernel/auth/adapters"
	"github.com/asteby/metacore-kernel/metadata"
	"github.com/asteby/metacore-kernel/modelalias"
	"github.com/asteby/metacore-kernel/modelbase"
	"github.com/asteby/metacore-kernel/permission"
	"github.com/asteby/metacore-kernel/query"
	"github.com/asteby/metacore-kernel/validate"
)

// Config wires the dynamic CRUD service.
type Config struct {
	DB       *gorm.DB
	Metadata *metadata.Service
	// Permissions is the authorization service every dynamic read/write is
	// checked against. It is optional ONLY for hosts that authorize in their
	// own handler layer; leaving it nil means the dynamic runtime itself
	// performs NO authorization. New logs a warning when that happens, and
	// RequirePermissions turns it into a hard denial — see below.
	Permissions *permission.Service

	// RequireTenantScope makes every tenant-scoped reader — List, Aggregate,
	// Get, Facets, Options and Search — REFUSE to answer (ErrTenantScopeUnavailable,
	// HTTP 403) when they could not apply tenant scoping, instead of quietly
	// returning rows across every organization. Two cases stop being silent:
	//
	//   - no user on the request, for a model that IS org-scoped;
	//   - a model with no organization_id column at all, which for a
	//     multi-tenant host usually means a manifest forgot to declare it.
	//
	// Multi-tenant hosts (ops) SHOULD set it: Postgres RLS is not a boundary
	// today, so this Go-side scope is the only isolation. Default false keeps
	// the legacy behaviour for single-tenant hosts. Hosts with genuinely global
	// catalogues (countries, currencies) either leave it false or keep those
	// models out of the org-scoped surface — there is no per-model allowlist
	// yet, so enabling it makes every model without organization_id unreadable
	// through the dynamic runtime. Writes are not covered by this flag.
	RequireTenantScope bool

	// SequenceClock returns the instant period-scoped sequences (period: year|
	// month|day) are cut on for an organization. nil = UTC. Wire it to the
	// org's timezone before using a period in a fiscal series: a UTC cut makes
	// the folio's day/year roll over hours away from the business's midnight.
	SequenceClock func(ctx context.Context, orgID uuid.UUID) time.Time

	// LenientFilters keeps the legacy behaviour for ONE release: a list/aggregate
	// filter on an unknown column, with an unsupported operator or a malformed
	// value is dropped (and logged as `filter.dropped`) instead of answering
	// HTTP 400 (query.ErrUnknownFilter). A dropped filter returns more rows than
	// the caller asked for, so leave this false unless a client still sends junk
	// filters; it will be removed.
	LenientFilters bool

	// StrictStageCreate rejects (422 invalid_transition) a CREATE that lands a
	// record directly in an `is_final` or `locked` stage of its stage machine
	// (a sale born "cancelled", an order born "delivered"): a final stage is
	// reached by a declared transition, never by inserting there. Off by
	// default for ONE release: the create still succeeds and is logged as
	// `stage.create_in_final`, so hosts can find the offenders first.
	StrictStageCreate bool

	// WasmStagePolicy sets how the wasm data_mutate / data_batch imports apply
	// the stage machine's per-transition policy (roles, approval, guard,
	// requires_fields, locked stage) that Service.Update already enforces:
	//
	//   - WasmStagePolicyWarn (DEFAULT for one release): evaluate it and log
	//     `stage_policy.wasm_bypass` for every write it would refuse, but let
	//     the write through, so installed addons that cancel / close records on
	//     purpose can be found and fixed first.
	//   - WasmStagePolicyEnforce: refuse (roles -> forbidden, guard ->
	//     invalid_transition, requires_fields -> validation_failed, locked ->
	//     record_locked) or park (approval -> approval_required + a pending
	//     ApprovalRequest) exactly like the REST path.
	//   - WasmStagePolicyOff: the legacy from->to whitelist only.
	//
	// Empty = warn. See docs/wasm-abi.md § 14.11.
	WasmStagePolicy WasmStagePolicyMode

	// RequirePermissions makes a missing Permissions service DENY every
	// request instead of allowing it. Without this, `perms == nil` fails OPEN:
	// the safest default a host can pick is to fail closed, so a wiring
	// mistake surfaces as "forbidden" rather than as silent full access.
	// Desde la fase 1 de seguridad, sin Permissions se deniega aunque esto sea
	// false; ver AllowUnconfiguredPermissions / PermissionsEnforcedByHost.
	RequirePermissions bool

	// PermissionsEnforcedByHost declares that the host authorizes every
	// request in its own layer (middlewares/handlers) BEFORE it reaches the
	// dynamic runtime. It only changes the startup log: with no Permissions
	// service and RequirePermissions false, New logs a one-line informational
	// "authorization delegated to the host" instead of the "authorization
	// DISABLED" warning. Sin Permissions, declararlo PERMITE (el host
	// asume la autorizacion); RequirePermissions sigue denegando.
	PermissionsEnforcedByHost bool

	// AllowUnconfiguredPermissions es la salida EXPLICITA al comportamiento
	// historico (fail-open): sin Permissions, el runtime permite todo. Por
	// omision, sin Permissions el runtime DENIEGA (fail-closed), salvo que el
	// host declare PermissionsEnforcedByHost (autoriza en su propia capa) o
	// ponga esta opcion. Usarla en produccion sin otra capa de autorizacion
	// deja el CRUD dinamico abierto a cualquier usuario autenticado.
	AllowUnconfiguredPermissions bool

	// UpdateDenyFields lista campos que Update descarta del body ademas de los
	// siempre protegidos (id, organization_id y las columnas de auditoria).
	// La clave es el nombre del modelo; "*" aplica a todos. Util para modelos
	// de usuario: {"users": {"role", "email", "password_hash"}} evita que un
	// PATCH escale privilegios por mass assignment.
	UpdateDenyFields map[string][]string

	Hooks  *HookRegistry // optional
	Scoper TenantScoper  // optional — default OrganizationScoper

	// EnableOwnerScope activa el dueño de datos (owner_scope.go): New compone el Scoper del host con OwnerScoper, Create estampa
	// data_owner_id y Update lo vuelve inmutable. Es OPT-IN del host y el ÚNICO camino a cambios de comportamiento: apagada (por
	// omisión) el motor se comporta exactamente como antes, y encendida una llamada sin OwnerScope (WithOwnerScope) o con Mode
	// legacy sigue sin cambios. La columna y su índice los materializan DDLOptions.DataOwnerColumn / TableOptions.DataOwnerColumn /
	// StructOptions.DataOwnerField, con la misma decisión del host.
	EnableOwnerScope bool

	// RequireOwner endurece EnableOwnerScope: una llamada SIN OwnerScope en el contexto no ve filas con dueño (1 = 0) y no puede
	// escribirlas (ErrOwnerScopeRequired). Sin EnableOwnerScope no tiene efecto. Las llamadas con Mode legacy explícito siguen
	// siendo no-op (organización no inscrita).
	RequireOwner bool

	// OptionsConfigResolver returns the OptionsConfig for a model. Apps
	// typically check (a) a compiled HasMetadata interface on the model and
	// (b) an addon-defined dynamic metadata registry for non-compiled models.
	// If nil, Service.Options returns ErrNoOptionsConfig.
	OptionsConfigResolver OptionsConfigResolver

	// SearchConfigResolver does the same for Service.Search. Apps usually
	// check an alias registry first, then HasMetadata, then the addon registry.
	SearchConfigResolver SearchConfigResolver

	// EnableSelfOptions turns on the self-referential options fallback: when
	// Service.Options is asked for the options of a model's own identity field
	// ("id" / its primary key) and no explicit OptionsConfig declares that
	// field, the service synthesizes a dynamic config that lists the model
	// itself (value = the id column, label auto-derived from the first
	// name-like column). This makes a searchable async picker
	// (`type: "dynamic_select"`, `ref: "<Model>"`) work for ANY model with
	// zero manifest configuration — the declarative, cross-module FK lookup.
	//
	// It never shadows an explicitly declared field config (static enums like
	// an order's status, or a hand-tuned dynamic source, always win), and it
	// only fires for the identity field, so a genuinely-unconfigured non-id
	// field still surfaces ErrOptionsFieldNotFound. Default false keeps the
	// previous strict behaviour for hosts that have not opted in.
	EnableSelfOptions bool

	// SearchMatchClause builds the SQL fragment and argument used for a
	// single OR-clause of a search query. Default: `<col> LIKE ?` with value
	// `%<q>%` — portable across sqlite, mysql and postgres.
	//
	// Postgres apps with the unaccent extension installed typically override
	// with:
	//
	//    func(col, q string) (string, any) {
	//        return fmt.Sprintf("unaccent(%s) ILIKE unaccent(?)", col), "%" + q + "%"
	//    }
	SearchMatchClause SearchMatchClause

	// ModelResolver returns a live instance of a registered model by name.
	// Apps that keep their own model registry (e.g. meta-core/models with
	// an addon-populated table) plug it here. When nil, modelbase.Get is
	// used — which only covers models explicitly registered at package init.
	ModelResolver ModelResolver

	// ModelAliases resolves alternative slugs (models[].aliases, RFC 0004) to the
	// canonical model key at the HTTP edge. It is consulted only when the slug is
	// NOT itself a known model, so models without aliases pay nothing and the
	// canonical name always wins. Typically a *modelalias.Index the host fills at
	// install time. Nil = no aliases (the historical behaviour).
	ModelAliases modelalias.Resolver

	// EmitTransitionEvents publishes a "<addon>.<Model>.transitioned" canonical
	// event (with stage_from / stage_to) after every committed Update that moves a
	// stage machine, through the same transactional outbox as created/updated/
	// deleted. Off by default so existing subscribers see no new event names.
	EmitTransitionEvents bool

	// TableNameResolver returns the database table for a model name. It exists
	// for hosts whose dynamic (addon) models are reflect-built structs that
	// CANNOT carry a Go TableName() method — so neither the modelbase.ModelDefiner
	// assertion nor GORM's pluralized schema parse can recover the real table.
	// The host (which already knows the table from its addon metadata registry)
	// plugs it here. Resolution order in the CRUD paths is:
	//   1. TableNameResolver(model) if set and ok,
	//   2. instance.(modelbase.ModelDefiner).TableName() if implemented,
	//   3. GORM schema parse (pluralized struct name) as last resort.
	// nil leaves the previous behaviour (compiled models) unchanged.
	TableNameResolver TableNameResolver

	// Bus is the in-process event bus where the service publishes canonical
	// "<addonKey>.<model>.<created|updated|deleted>" events post-commit.
	// nil disables emission — existing apps that do not wire a Bus keep the
	// previous behaviour.
	//
	// The contract matches *events.Bus.Publish — pass *events.Bus directly,
	// or any test double satisfying the Publisher interface. The decoupled
	// interface is necessary because events → security → bundle → dynamic
	// would close an import cycle.
	Bus Publisher

	// DisableEventOutbox opts OUT of the transactional-outbox durability
	// layer (outbox.go). When a Bus is wired, New migrates
	// kernel_event_outbox and starts the recovery relay automatically —
	// canonical events are persisted before fan-out so a crash between the
	// data commit and the publish can no longer lose them. Set true only
	// for hosts that cannot tolerate the extra table/write (e.g. read-only
	// replicas in tests).
	DisableEventOutbox bool

	// OnOutboxExhausted, when set, is called (from the relay goroutine) with
	// the outbox row that just spent its last relay attempt without ever being
	// recorded. The kernel always logs `kernel.outbox.exhausted` at error
	// level; this hook is where the host opens an incident / pages someone.
	OnOutboxExhausted func(ctx context.Context, row EventOutbox)

	// AddonKeyForModel resolves the addon owner of a model name. The result
	// is used both as the producer addonKey passed to Bus.Publish and as
	// the leading segment of the canonical event name. nil (or returning
	// "") falls back to "kernel" — appropriate for core models and for hosts
	// that have not yet wired an addon registry.
	AddonKeyForModel func(ctx context.Context, model string) string

	// ModelKeyForModel canonicalizes the model segment of a canonical event
	// name to the manifest ModelKey (e.g. table "transfers" -> "Transfer").
	// Create/Update/Delete may be invoked with EITHER the ModelKey or the
	// table/route name (the action-create path passes the route's table name);
	// without this the event fires as `<addon>.transfers.created` while
	// subscribers register on `<addon>.Transfer.created` (the documented
	// contract `<addon>.<ModelKey>.<action>`), so the handler never matches.
	// nil (or returning "") leaves the model segment as passed (retrocompat).
	ModelKeyForModel func(ctx context.Context, model string) string

	// ActionResolver returns the manifest.ActionDef declared for a
	// (model, key) pair. nil disables the action endpoint — calls return
	// ErrNoActionResolver. Hosts wire it from their addon registry: the
	// kernel does not own a global Actions index because actions live
	// inside the addon manifest.
	ActionResolver ActionResolver

	// ActionDispatchers maps Trigger.Type → ActionDispatcher. The built-in
	// "noop" dispatcher is registered automatically when the host does not
	// override it; "wasm" / "webhook" must be wired by the host (the
	// kernel deliberately does not import runtime/wasm or net/http here to
	// keep the dynamic package minimal).
	//
	// The same dispatchers double as the on_transition hook backends: a hook's
	// `do` ("wasm:<export>" | "webhook:<key>" | "compiled:<fn>") is split on its
	// prefix and routed to ActionDispatchers[prefix]. A model with stage hooks
	// therefore needs the matching dispatcher wired (a missing one is logged and
	// skipped for a non-required hook).
	ActionDispatchers map[string]ActionDispatcher

	// StageMachineResolver returns the stage-machine config for a model name —
	// the host wires it from its addon registry (the kernel owns no global model
	// index). When it returns a non-empty machine, Service.Update validates every
	// move of the StageField against Transitions and fires the matching
	// OnTransition hooks. nil (or returning ok=false / an empty machine) disables
	// the stage machine entirely, leaving Update unrestricted (back-compat).
	StageMachineResolver StageMachineResolver

	// ConstraintResolver returns the declarative guard predicates + row-locking
	// strategy for a model name — the host wires it from its addon registry, the
	// same way as StageMachineResolver. When it returns a non-empty set,
	// Service.Create/Update evaluate each Constraint before writing (aborting with
	// 422 + the ErrorKey on a false predicate) and, when Locking=="row", take a
	// SELECT … FOR UPDATE lock inside a transaction so an increment-then-check
	// guard is race-free. nil / ok=false / an empty set disables guards for the
	// model (back-compat).
	ConstraintResolver ConstraintResolver

	// SupervisorBypass reports whether the caller may authorize `policy` on
	// their own (holds general.approve_<policy>, or is an admin) — such a caller
	// runs a supervisor_policy action without presenting a PIN grant. nil = nobody
	// bypasses: every caller must present a grant.
	SupervisorBypass SupervisorBypass

	// ReasonPolicyResolver returns the mandatory-reason policy (Model.reason_required,
	// PER-4) for a model. When set, Delete and the listed actions are refused with
	// a 422 field error on `reason` unless the request states one, and the reason
	// is stamped on the canonical event. nil disables the primitive (back-compat).
	ReasonPolicyResolver ReasonPolicyResolver
	// AppendOnlyResolver reports whether a model is an append-only ledger
	// (manifest Model.append_only) — host-wired from the addon registry like the
	// resolvers above. When it answers true, Service.Update and Service.Delete
	// refuse with ErrAppendOnly (HTTP 409, code "append_only"); Create is
	// unaffected. nil = every model stays writable (back-compat).
	AppendOnlyResolver AppendOnlyResolver
	// ReadOnlyResolver reports whether a model is read-only (manifest Model.view).
	// When true every write is refused with ErrReadOnly (HTTP 405, code
	// "read_only"). nil = every model stays writable.
	ReadOnlyResolver ReadOnlyResolver
	// MediaURLResolver resolves relative storage keys of columns declaring
	// display_config.storage_key into URLs in List responses (see media_url.go).
	// nil leaves the stored values untouched.
	MediaURLResolver MediaURLResolver
	// RowConditionResolver returns the per-row gates (manifest row_conditions) the
	// generic Update and Delete enforce against the persisted row. nil leaves every
	// model ungated (back-compat). See row_condition.go.
	RowConditionResolver RowConditionResolver

	// ValidationSchemaResolver returns the declarative column definitions the
	// pre-write field-validation pass enforces for a model name — the host wires
	// it from its addon registry / manifest, the same way as the resolvers
	// above. When it returns a non-empty column slice, Service.Create/Update run
	// a structured validation pass BEFORE the DB write (required / invalid_option
	// / not_found / duplicate / invalid_type) and abort with 422 + a per-field
	// code map (a *ValidationError) on any failure. nil / ok=false / an empty
	// slice disables field validation for the model (back-compat: bad values are
	// dropped by coerce and any surviving violation surfaces from Postgres).
	ValidationSchemaResolver ValidationSchemaResolver

	// CustomValidatorResolver looks up a named write-time check (manifest
	// ValidationRule.Custom / FieldDef.Validation.custom, e.g. "rfc.tax_id").
	// Returning nil skips the slug (unresolved $org refs never crash a write).
	// Builtins (email, uuid, url, numeric, integer) live in package validate
	// and apply even when this resolver is nil. Hosts typically wrap
	// validate.Register + org-config here.
	CustomValidatorResolver validate.Resolver

	// SequenceResolver returns the folio-sequence config for a model name —
	// host-wired from the addon registry, like the resolvers above. When set,
	// Service.Create auto-stamps every sequence-bound column left empty with the
	// next atomic folio value, and Service.NextSequence (the wasm sequence_next
	// backend) resolves a counter by (model, key). nil = no folios.
	SequenceResolver SequenceResolver

	// StampResolver returns the create-time stamp configuration of a model:
	// snapshots copied from a related row and supervisor-grant slots (manifest
	// Model.snapshots / Column.grant). nil disables the phase (back-compat).
	StampResolver StampResolver

	// AuthUserExtractor optionally lets the Handler pull the authenticated
	// principal from the request context using the narrow AuthUserProvider
	// contract instead of the legacy UserResolver (which forces apps to
	// materialise a full modelbase.AuthUser).
	//
	// When configured, Handler.user falls back to the extractor whenever the
	// legacy UserResolver is nil or returns nil — apps mid-migration can wire
	// both and the handler picks the first that yields a principal. When nil
	// (the default), behaviour is unchanged.
	//
	// See the adapters package for built-in extractors
	// (ModelbaseExtractor / FiberLocalsExtractor / JWTClaimsExtractor).
	AuthUserExtractor adapters.AuthUserExtractor

	// RelationResolver returns the many-to-many relations declared for a model,
	// resolved to executable pivot descriptors (qualified pivot table + the two
	// join columns) — host-wired from the addon registry, like
	// StageMachineResolver / ConstraintResolver. When it returns a non-empty
	// set, Service.Create/Update REPLACE the owner's join rows for any relation
	// whose IDs are present in the input, and Service.Delete cleans up the join
	// rows a deleted owner leaves behind. nil / ok=false / an empty slice
	// disables association handling for the model — flat models (and hosts that
	// have not wired the resolver) are entirely unaffected.
	//
	// Only many_to_many is acted on; one_to_many / has_many children are left
	// untouched by design (cascading into independently-owned child rows is not
	// an unambiguous contract). See dynamic/relations.go.
	RelationResolver RelationResolver

	// DocumentLinesResolver returns the executable document_forms lines of a
	// model (see DeriveDocumentLines). When set, Create/Update write the lines
	// posted under a document type's lines field as rows of its one_to_many
	// line model, and enforce the «crear desde» pending quantity of the type's
	// sources. nil = the lines field is ignored, as before. See document_lines.go.
	DocumentLinesResolver DocumentLinesResolver

	// InlineRelationsResolver returns the create_inline relations of a model (see
	// DeriveInlineRelations). When set, Create accepts `_children` = {relation:
	// [rows]} and writes parent + children in one call, undoing everything when a
	// child fails. nil = `_children` is rejected (422). See inline_children.go.
	InlineRelationsResolver InlineRelationsResolver

	// ExtensionResolver returns the model's 1:1 extension tables (manifest v3
	// Model.extends) installed and enabled for the request's organization —
	// host-wired from the addon registry like RelationResolver. When set, List
	// and Get serve each extension column as "<Key>.<column>", List filters by
	// f_<Key>.<column> and searches the extensions' search keys, and
	// Create/Update validate and upsert the "<Key>.*" input into the extension
	// row. nil = no extensions (see extensions.go).
	ExtensionResolver ExtensionResolver

	// OptionDisplayResolver returns the declarative option display of a model
	// (v3 models[].option_display) and the metrics contributed to it by the
	// org's enabled addons (v3 option_metrics[]). When set, Service.Options
	// stamps a resolved Display on every dynamic option of that Source —
	// listing and ?ids= resolve mode alike — with one grouped query per
	// referenced metric for the whole page. nil = plain options (unchanged).
	OptionDisplayResolver OptionDisplayResolver

	// FileDeleter disposes of file/image assets a dynamic record referenced
	// once that reference is removed — when the record is DELETED, or when a
	// file/image column's value is REPLACED on update. The kernel detects which
	// stored values are orphaned (by inspecting the model's file/image columns
	// against the pre/post row snapshots) but is storage-agnostic: it never
	// touches a filesystem. It hands the orphaned values to this host callback,
	// which resolves them to its backing store and removes them with its own
	// safety guards. nil disables file cleanup entirely (the prior behaviour).
	// See the FileDeleter type doc for the best-effort, non-fatal contract.
	FileDeleter FileDeleter

	// ActorRolesResolver returns the org role keys the acting user holds — the
	// set an approval policy's `roles` is matched against when deciding who may
	// approve / reject a pending ApprovalRequest (see approvals.go). Hosts with
	// many-to-many roles (ops: users.role ∪ user_roles) wire it here; when nil
	// the single modelbase.AuthUser.GetRole() is used.
	ActorRolesResolver ActorRolesResolver

	// SettingResolver answers whether an addon's boolean setting is true for an
	// org; it gates the rules that declare contributions.rules[].enabled_setting
	// (opt-in per organization). nil = those rules never run (OFF by default),
	// as does a resolver error or a false value. Memoized per write; hosts
	// should cache the org's installation settings.
	SettingResolver SettingResolver

	// AccessPolicyResolver returns the declarative access policy of a model
	// the host knows outside the Go registry (addon models). ok=false defers
	// to modelbase.AccessPolicyFor: a policy registered with
	// modelbase.SetAccessPolicy (host.WithAccess), else the model's own
	// DefineAccess. A policy only NARROWS access — the capability check still
	// runs — and roles are matched against the JWT role, the roles of a
	// modelbase.RolesProvider principal and ActorRolesResolver. nil = Go
	// registry only; models without a policy behave exactly as before.
	AccessPolicyResolver AccessPolicyResolver

	// ApprovalRequesterResolver loads the ORIGINAL requester of an approved
	// request so the replayed mutation runs as that principal (created_by /
	// actor attribution stays truthful). Optional: when nil (or it returns
	// nil) the kernel synthesizes a minimal principal from the stored
	// requested_by / organization_id / requested_by_role.
	ApprovalRequesterResolver ApprovalRequesterResolver

	// ApprovalExpiryInterval starts the background expirer that flips pending
	// requests past their `expires_hours` to `expired` (see
	// Service.StartApprovalExpirer). 0 disables the goroutine — reads and
	// decisions still expire lazily, so correctness never depends on it.
	ApprovalExpiryInterval time.Duration

	// ApprovalPINVerifier resolves a supervisor PIN to the approver principal so
	// a cashier can get an approval on the spot (see approvals_pin.go). The host
	// owns PIN storage; nil disables the PIN routes (501).
	ApprovalPINVerifier ApprovalPINVerifier

	// ColumnReadChecker decides whether a caller holds the permission a column
	// declares in ReadPermission (manifest columns[].read_permission). nil
	// asks Config.Permissions for the permission as a capability. See
	// column_read.go for every read surface the column gate covers.
	ColumnReadChecker ColumnReadChecker

	// RelatedReadAuthorizer lets a host that authorizes in its own layer
	// (PermissionsEnforcedByHost, no Permissions service) decide whether the
	// caller may READ a model the kernel reads on its behalf as a side effect
	// of listing another one: today the child rows of a relation summary
	// (relations[].summary). It is called with the child model name and must
	// return nil only when the caller could list that model. Without it, under
	// PermissionsEnforcedByHost the kernel cannot tell, so it FAILS CLOSED: the
	// summary is not served. With Permissions configured the kernel's own
	// check applies and this hook, when set, can only narrow it. The columns of
	// the child that the summary renders are gated by ColumnReadChecker (also
	// required under PermissionsEnforcedByHost when such a column declares a
	// read_permission).
	RelatedReadAuthorizer func(ctx context.Context, user modelbase.AuthUser, model string) error

	// ModelForModelKey is the inverse of ModelKeyForModel: the model name the
	// metadata service knows for a canonical ModelKey ("Product" →
	// "products"). Records that reach a client named by their ModelKey
	// (canonical events, audit entries, approval requests) resolve their
	// column gates through it. Optional: the kernel also matches the
	// registered model keys ignoring case and through ModelKeyForModel, but a
	// host whose addon models live outside the modelbase registry should wire
	// it — without a match those records are reduced to their id.
	ModelForModelKey func(ctx context.Context, modelKey string) string
}

// ActorRolesResolver returns the org role keys a user holds (lower-cased or
// not — matching is case-insensitive). See Config.ActorRolesResolver.
type ActorRolesResolver func(ctx context.Context, user modelbase.AuthUser) []string

// ApprovalRequesterResolver loads the principal a replayed approval runs as.
// See Config.ApprovalRequesterResolver.
type ApprovalRequesterResolver func(ctx context.Context, orgID, userID uuid.UUID) modelbase.AuthUser

// Publisher is the minimal subset of events.Bus that dynamic.Service depends
// on. *events.Bus satisfies it natively; tests can plug a stub.
type Publisher interface {
	Publish(ctx context.Context, addonKey, event string, orgID uuid.UUID, payload any) error
}

// ModelResolver lets apps supply their own model-name → instance lookup. The
// returned instance should implement modelbase.ModelDefiner; reflect-built
// addon models that cannot (no Go methods) must additionally wire a
// TableNameResolver so the CRUD paths can pin the table explicitly.
type ModelResolver func(ctx context.Context, model string) (any, bool)

// TableNameResolver lets apps map a model name to its database table when the
// instance cannot carry a TableName() method (reflect-built addon models).
// Returning ("", false) defers to the ModelDefiner / GORM-parse fallbacks.
type TableNameResolver func(ctx context.Context, model string) (string, bool)

// SearchMatchClause is the app-supplied builder used by Service.Search to
// turn a (column, query) pair into a SQL predicate + bind value. Returning
// ("", nil) from the callback skips the column.
type SearchMatchClause func(col, q string) (fragment string, value any)

// OptionsConfigResolver is the app-supplied lookup used by Service.Options to
// discover how a model exposes its field options.
type OptionsConfigResolver func(ctx context.Context, model string, instance any) (*OptionsConfig, error)

// SearchConfigResolver is the app-supplied lookup used by Service.Search.
type SearchConfigResolver func(ctx context.Context, model string, instance any) (*SearchConfig, error)

// Service is the transport-agnostic dynamic CRUD engine.
type Service struct {
	db                *gorm.DB
	meta              *metadata.Service
	perms             *permission.Service
	hooks             *HookRegistry
	scope             TenantScoper
	ownerScope        bool // Config.EnableOwnerScope: scope ya viene envuelto en OwnerScoper
	requireOwner      bool
	optsResolver      OptionsConfigResolver
	searchResolver    SearchConfigResolver
	matchClause       SearchMatchClause
	listSearchClause  SearchMatchClause // explicit-only; threaded into List's builder search
	modelResolver     ModelResolver
	slugAliases       modelalias.Resolver
	emitTransitions   bool
	requirePerms      bool
	updateDeny        map[string][]string
	requireTenant     bool
	lenientFilters    bool
	strictStageCreate bool
	wasmStagePolicy   WasmStagePolicyMode
	sequenceClock     func(ctx context.Context, orgID uuid.UUID) time.Time
	tableNameResolver TableNameResolver
	bus               Publisher
	addonKeyForModel  func(ctx context.Context, model string) string
	modelKeyForModel  func(ctx context.Context, model string) string
	actionResolver    ActionResolver
	actionDispatchers map[string]ActionDispatcher
	stageMachines     StageMachineResolver
	constraints       ConstraintResolver
	reasonPolicies    ReasonPolicyResolver
	supervisorBypass  SupervisorBypass
	appendOnly        AppendOnlyResolver
	readOnly          ReadOnlyResolver
	mediaURL          MediaURLResolver
	rowConditions     RowConditionResolver
	validationSchema  ValidationSchemaResolver
	customValidators  validate.Resolver
	sequences         SequenceResolver
	stamps            StampResolver
	authExtractor     adapters.AuthUserExtractor
	selfOptions       bool
	fileDeleter       FileDeleter
	relations         RelationResolver
	documentLines     DocumentLinesResolver
	inlineRelations   InlineRelationsResolver
	extensions        ExtensionResolver
	optionDisplays    OptionDisplayResolver
	accessPolicies    AccessPolicyResolver
	colCache          liveColsCache // live table columns (tablecols.go)
	columnReadChecker ColumnReadChecker
	relatedRead       func(ctx context.Context, user modelbase.AuthUser, model string) error
	hostEnforced      bool // PermissionsEnforcedByHost with no Permissions service: the host authorizes
	rsLogged          sync.Map
	modelForModelKey  func(ctx context.Context, modelKey string) string
	modelAliases      sync.Map // canonical event ModelKey → model as invoked (column_read.go)

	// Transactional-outbox state (outbox.go). outboxEnabled arms after the
	// table migrates at New; outboxStop terminates the background relay.
	outboxEnabled     bool
	outboxStop        chan struct{}
	onOutboxExhausted func(ctx context.Context, row EventOutbox)

	// Approvals primitive state (approvals.go): who may decide, who a replay
	// runs as, the per-op replay backends and the background expirer.
	actorRolesResolver        ActorRolesResolver
	settingResolver           SettingResolver
	approvalRequesterResolver ApprovalRequesterResolver
	approvalPINVerifier       ApprovalPINVerifier
	pinThrottles              map[string]*pinThrottle
	approvalMu                sync.Mutex
	approvalAppliers          map[string]ApprovalApplier
	approvalExpireStop        chan struct{}
}

// New constructs a dynamic Service.
func New(cfg Config) *Service {
	if cfg.DB == nil {
		panic("dynamic: Config.DB is required")
	}
	if cfg.Metadata == nil {
		panic("dynamic: Config.Metadata is required")
	}
	if cfg.Scoper == nil {
		cfg.Scoper = OrganizationScoper{}
	}
	// El alcance por mercado es OPT-IN: el host que lo quiere compone
	// MarketScoper{Inner: …} él mismo. El motor no lo envuelve por defecto ni
	// estampa `markets` en las altas (revertido de #716): un tenant sin mercados
	// no debe acumular `markets` en filas nuevas.
	// El dueño de datos también es OPT-IN: solo con EnableOwnerScope se compone OwnerScoper sobre el scoper del host (y el de
	// mercado, si lo compuso). Cubre todo lo que pasa por s.scope.ScopeQuery.
	if cfg.RequireOwner && !cfg.EnableOwnerScope {
		log.Printf("dynamic: Config.RequireOwner has no effect without Config.EnableOwnerScope")
	}
	if cfg.EnableOwnerScope {
		cfg.Scoper = OwnerScoper{Inner: cfg.Scoper, Require: cfg.RequireOwner}
	}
	// Capture whether the host explicitly provided a search clause BEFORE
	// defaulting — only an explicit clause is threaded into List's builder, so
	// List's default search behaviour (builder ILIKE) is unchanged unless the
	// host opts in (e.g. ops wires unaccent ILIKE for accent-insensitive search).
	explicitSearchClause := cfg.SearchMatchClause
	if cfg.SearchMatchClause == nil {
		cfg.SearchMatchClause = defaultSearchMatchClause
	}
	// Authorization wiring is easy to forget and impossible to notice once
	// forgotten: without a permission service every dynamic endpoint answers
	// as if the caller were allowed. Say so loudly, once, at construction —
	// not per request, which would drown in the log.
	if cfg.Perms() == nil {
		if cfg.RequirePermissions {
			log.Printf("dynamic: no permission service wired; RequirePermissions is set, so every dynamic request will be DENIED")
		} else if cfg.PermissionsEnforcedByHost {
			log.Printf("dynamic: authorization delegated to the host (Config.PermissionsEnforcedByHost)")
		} else if cfg.AllowUnconfiguredPermissions {
			log.Printf("dynamic: WARNING — authorization DISABLED for the dynamic runtime (Config.AllowUnconfiguredPermissions): no permission service wired. " +
				"Every dynamic read/write will be allowed. Pass Config.Permissions to enforce.")
		} else {
			log.Printf("dynamic: no permission service wired; every dynamic request will be DENIED (fail-closed). " +
				"Pass Config.Permissions, or set Config.PermissionsEnforcedByHost / Config.AllowUnconfiguredPermissions to opt out explicitly.")
		}
	}

	dispatchers := make(map[string]ActionDispatcher, len(cfg.ActionDispatchers)+1)
	for k, d := range cfg.ActionDispatchers {
		if d != nil {
			dispatchers[k] = d
		}
	}
	if _, ok := dispatchers["noop"]; !ok {
		dispatchers["noop"] = NoopDispatcher{}
	}
	svc := &Service{
		db:                cfg.DB,
		meta:              cfg.Metadata,
		perms:             cfg.Perms(),
		updateDeny:        cfg.UpdateDenyFields,
		requirePerms:      cfg.RequirePermissions || !(cfg.PermissionsEnforcedByHost || cfg.AllowUnconfiguredPermissions),
		requireTenant:     cfg.RequireTenantScope,
		lenientFilters:    cfg.LenientFilters,
		strictStageCreate: cfg.StrictStageCreate,
		wasmStagePolicy:   cfg.WasmStagePolicy.normalize(),
		sequenceClock:     cfg.SequenceClock,
		hooks:             cfg.Hooks,
		scope:             cfg.Scoper,
		ownerScope:        cfg.EnableOwnerScope,
		requireOwner:      cfg.EnableOwnerScope && cfg.RequireOwner,
		optsResolver:      cfg.OptionsConfigResolver,
		searchResolver:    cfg.SearchConfigResolver,
		matchClause:       cfg.SearchMatchClause,
		listSearchClause:  explicitSearchClause,
		modelResolver:     cfg.ModelResolver,
		slugAliases:       cfg.ModelAliases,
		emitTransitions:   cfg.EmitTransitionEvents,
		tableNameResolver: cfg.TableNameResolver,
		bus:               cfg.Bus,
		addonKeyForModel:  cfg.AddonKeyForModel,
		modelKeyForModel:  cfg.ModelKeyForModel,
		actionResolver:    cfg.ActionResolver,
		actionDispatchers: dispatchers,
		stageMachines:     cfg.StageMachineResolver,
		constraints:       cfg.ConstraintResolver,
		reasonPolicies:    cfg.ReasonPolicyResolver,
		supervisorBypass:  cfg.SupervisorBypass,
		appendOnly:        cfg.AppendOnlyResolver,
		readOnly:          cfg.ReadOnlyResolver,
		mediaURL:          cfg.MediaURLResolver,
		rowConditions:     cfg.RowConditionResolver,
		validationSchema:  cfg.ValidationSchemaResolver,
		customValidators:  cfg.CustomValidatorResolver,
		sequences:         cfg.SequenceResolver,
		stamps:            cfg.StampResolver,
		authExtractor:     cfg.AuthUserExtractor,
		selfOptions:       cfg.EnableSelfOptions,
		fileDeleter:       cfg.FileDeleter,
		relations:         cfg.RelationResolver,
		documentLines:     cfg.DocumentLinesResolver,
		inlineRelations:   cfg.InlineRelationsResolver,
		extensions:        cfg.ExtensionResolver,
		optionDisplays:    cfg.OptionDisplayResolver,
		accessPolicies:    cfg.AccessPolicyResolver,
		columnReadChecker: cfg.ColumnReadChecker,
		relatedRead:       cfg.RelatedReadAuthorizer,
		hostEnforced:      cfg.PermissionsEnforcedByHost && cfg.Permissions == nil && !cfg.RequirePermissions,
		modelForModelKey:  cfg.ModelForModelKey,

		actorRolesResolver:        cfg.ActorRolesResolver,
		settingResolver:           cfg.SettingResolver,
		approvalRequesterResolver: cfg.ApprovalRequesterResolver,
		approvalPINVerifier:       cfg.ApprovalPINVerifier,
	}

	svc.onOutboxExhausted = cfg.OnOutboxExhausted

	// Arm the transactional outbox (outbox.go) when events can actually fan
	// out. Migration failure degrades loudly to direct publish — never block
	// construction over the durability nicety.
	if svc.bus != nil && !cfg.DisableEventOutbox {
		if err := MigrateEventOutbox(cfg.DB); err != nil {
			log.Printf("dynamic: event outbox DISABLED (migrate failed: %v) — canonical events fan out without crash durability", err)
		} else {
			svc.outboxEnabled = true
			svc.StartOutboxRelay()
		}
	}

	// Approvals primitive (approvals.go): the kernel-native replay backends
	// are always available; the background expirer is opt-in.
	svc.registerBuiltinApprovalAppliers()
	if cfg.ApprovalExpiryInterval > 0 {
		svc.StartApprovalExpirer(cfg.ApprovalExpiryInterval)
	}
	return svc
}

// AuthExtractor returns the configured AuthUserExtractor (or nil).
// dynamic.Handler uses it as the second-chance source for the authenticated
// principal when the legacy UserResolver is unwired or returns nil.
func (s *Service) AuthExtractor() adapters.AuthUserExtractor { return s.authExtractor }

// lookupModel resolves a model name to an instance. Apps that wire a
// ModelResolver get app-specific behaviour (e.g. addon-registered models);
// otherwise we fall back to modelbase's package-init registry.
func (s *Service) lookupModel(ctx context.Context, name string) (any, bool) {
	if s.modelResolver != nil {
		return s.modelResolver(ctx, name)
	}
	inst, ok := modelbase.Get(name)
	if !ok {
		return nil, false
	}
	return inst, true
}

// defaultSearchMatchClause is the portable LIKE matcher used when apps do not
// configure a dialect-specific one.
func defaultSearchMatchClause(col, q string) (string, any) {
	return fmt.Sprintf("%s LIKE ?", col), "%" + q + "%"
}

func (c Config) Perms() *permission.Service { return c.Permissions }

// listBuilderOpts returns the query.Builder options for List. Currently it only
// threads a host-supplied search clause (e.g. unaccent ILIKE) when one was
// explicitly configured; otherwise List keeps the builder's default ILIKE. Kept
// as a helper so future List-only builder options have one wiring point.
func (s *Service) listBuilderOpts() []query.Option {
	var opts []query.Option
	if s.listSearchClause != nil {
		opts = append(opts, query.WithSearchClause(query.SearchClause(s.listSearchClause)))
	}
	if s.lenientFilters {
		opts = append(opts, query.WithLenientFilters())
	}
	return opts
}

// maxRefSearchColumns caps how many of a referenced model's search columns a
// relation search probes, keeping the subquery cheap.
const maxRefSearchColumns = 4

// refSearchFor resolves tableMeta.SearchRefs into the builder's relation
// search: each fk column's Ref → the referenced model → its table and its own
// (plain) search columns. A ref that cannot be resolved, or whose model has no
// search columns, is skipped — the list never fails because of it. Skipped
// entirely when there is no search term (no lookups on plain list requests).
func (s *Service) refSearchFor(ctx context.Context, tableMeta *modelbase.TableMetadata, term string, user modelbase.AuthUser) map[string]query.RefSearch {
	if tableMeta == nil || len(tableMeta.SearchRefs) == 0 || strings.TrimSpace(term) == "" {
		return nil
	}
	refOf := make(map[string]string, len(tableMeta.Columns))
	for _, c := range tableMeta.Columns {
		if c.Ref != "" {
			refOf[c.Key] = c.Ref
		}
	}
	out := map[string]query.RefSearch{}
	for _, fk := range tableMeta.SearchRefs {
		ref, ok := refOf[fk]
		if !ok {
			continue
		}
		model, inst, refMeta := s.resolveRefModel(ctx, ref)
		if inst == nil || refMeta == nil {
			continue
		}
		table, err := s.tableNameFor(ctx, model, inst)
		if err != nil || table == "" {
			continue
		}
		// The referenced model's own read mask: a search through the fk must
		// never match a column the caller may not read on that model.
		refMask := s.readMask(ctx, model, refMeta, user, maxMaskDepth)
		cols := make([]string, 0, maxRefSearchColumns)
		for _, c := range refMask.Allowed(refMeta.SearchColumns) {
			if strings.Contains(c, ".") {
				continue // one hop only
			}
			cols = append(cols, c)
			if len(cols) == maxRefSearchColumns {
				break
			}
		}
		if len(cols) == 0 {
			continue
		}
		out[fk] = query.RefSearch{Table: table, Columns: cols}
	}
	return out
}

// resolveRefModel resolves a column Ref ("customers.Customer", "Customer" or a
// table key) to its model key, instance and table metadata. It tries the ref
// verbatim, then the part after the last dot (addon-qualified refs).
func (s *Service) resolveRefModel(ctx context.Context, ref string) (string, any, *modelbase.TableMetadata) {
	candidates := []string{ref}
	if i := strings.LastIndex(ref, "."); i >= 0 && i < len(ref)-1 {
		candidates = append(candidates, ref[i+1:])
	}
	for _, m := range candidates {
		inst, meta, err := s.resolveModel(ctx, m)
		if err == nil && inst != nil && meta != nil {
			return m, inst, meta
		}
	}
	return "", nil, nil
}

// List returns paginated, filtered, sorted records for a model.
func (s *Service) List(ctx context.Context, model string, user modelbase.AuthUser, params query.Params) ([]map[string]any, query.PageMeta, error) {
	instance, tableMeta, err := s.resolveModel(ctx, model)
	if err != nil {
		return nil, query.PageMeta{}, err
	}
	if err := s.authorize(ctx, user, model, instance, modelbase.AccessList); err != nil {
		return nil, query.PageMeta{}, err
	}
	// Column read gate: refuse a filter/sort/group/aggregate over a column the
	// caller may not read, and bind the builder to the masked metadata so the
	// search never reaches one either.
	mask := s.readMask(ctx, model, tableMeta, user, 0)
	if err := mask.CheckParams(params); err != nil {
		return nil, query.PageMeta{}, err
	}
	tableMeta = mask.TableMeta(tableMeta)

	sliceType := reflect.SliceOf(reflect.TypeOf(instance))
	results := reflect.New(sliceType).Interface()

	tableName, err := s.tableNameFor(ctx, model, instance)
	if err != nil {
		return nil, query.PageMeta{}, err
	}
	db := s.tableDB(ctx, s.queryDB(ctx).WithContext(ctx), tableName, instance)
	db, err = s.scopeRead(db, instance, user)
	if err != nil {
		return nil, query.PageMeta{}, err
	}

	// Wire relations into the builder so ?with= preloads and
	// f_<relation>.<field> filters work without callers having to plumb
	// HasRelations themselves. Models that do not implement HasRelations
	// get an empty relation set — the new query features are no-ops.
	exts := s.resolveExtensions(ctx, model)
	builder := query.New(tableMeta, s.listBuilderOpts()...).WithTableName(tableName).
		WithRefSearch(s.refSearchFor(ctx, tableMeta, params.Search, user)).
		WithUUIDColumns(uuidColumnsOf(instance)).
		WithExtensions(queryExtensions(mask.extensions(exts)))
	if rels, ok := instance.(modelbase.HasRelations); ok {
		builder = builder.WithRelations(rels.DefineRelations())
	}
	if err := builder.CheckFilters(params); err != nil {
		return nil, query.PageMeta{}, err
	}
	db = builder.Apply(db, params)

	var total int64
	if !params.SkipCount {
		total, err = builder.Count(s.tableDB(ctx, s.queryDB(ctx).WithContext(ctx), tableName, instance).Scopes(func(d *gorm.DB) *gorm.DB {
			// Count must NOT carry the ORDER BY (applySort) — a COUNT(*) ordered by a
			// non-grouped column 42803s. Apply only the WHERE-shaping clauses.
			// scopeSoftDelete: Find's dest schema hides soft-deleted rows; a bare
			// COUNT has no schema, and a total above the listable set makes clients
			// page forever after the last row.
			return s.scope.ScopeQuery(scopeSoftDelete(builder.ApplyForCount(d, params), instance), user)
		}), params)
		if err != nil {
			return nil, query.PageMeta{}, fmt.Errorf("dynamic: count: %w", err)
		}
	}

	db = builder.Paginate(db, params)
	if err := db.Find(results).Error; err != nil {
		return nil, query.PageMeta{}, fmt.Errorf("dynamic: list: %w", err)
	}

	items := toMapSlice(results)
	if err := s.mergeExtensions(ctx, exts, items); err != nil {
		return nil, query.PageMeta{}, err
	}
	// Relation summary columns (one batched query per summary per page, scoped
	// like the child model's own list); before the mask so a gated summary key
	// is removed like any column.
	s.mergeRelationSummaries(ctx, model, tableMeta, mask, user, params, items)
	items = mask.RedactRows(items)
	s.resolveMediaURLs(ctx, user, tableMeta, items)
	items = query.ProjectMaps(items, params.Fields)
	if params.SkipCount {
		meta := builder.PageMeta(int64(len(items)), params)
		if meta.PerPage > 0 && len(items) >= meta.PerPage {
			meta.LastPage = meta.Page + 1
			meta.Total = 0
		}
		return items, meta, nil
	}
	return items, builder.PageMeta(total, params), nil
}

// TableMetadata is a thin accessor over the metadata service so the export /
// import handlers in this package can read column definitions without
// pulling another dependency through the constructor.
func (s *Service) TableMetadata(ctx context.Context, model string) (*modelbase.TableMetadata, error) {
	return s.meta.GetTable(ctx, model)
}

// ImportSpec resolves the model's spreadsheet-import declaration: the model's
// own DefineImport when it implements modelbase.HasImportSpec, otherwise the
// spec derived from its form metadata. Serving one resolved spec is what keeps
// the generated template and the parser that reads it back in agreement.
func (s *Service) ImportSpec(ctx context.Context, model string) (modelbase.ImportSpec, error) {
	// Read the spec off the SERVED table metadata, which is the same value the
	// SDK renders and which has already been through the host's transformer
	// chain (i18n of headers and hints, org overlays). Resolving independently
	// here would let the template and the parser drift from the contract the
	// user was shown — the exact failure this whole design exists to prevent.
	table, err := s.meta.GetTable(ctx, model)
	if err != nil {
		return modelbase.ImportSpec{}, err
	}
	if table.Import != nil && len(table.Import.Columns) > 0 {
		return *table.Import, nil
	}

	// Fallback for a metadata service that does not project the spec (an older
	// host, or a table transformer that cleared it): resolve from the model.
	definer, ok := s.lookupModel(ctx, model)
	if !ok {
		return modelbase.ImportSpec{}, ErrModelNotFound
	}
	modal, err := s.meta.GetModal(ctx, model)
	if err != nil {
		return modelbase.ImportSpec{}, err
	}
	return modelbase.ResolveImportSpec(definer, *modal), nil
}

// Get returns a single record by ID, without the columns the caller may not
// read (ReadPermission).
func (s *Service) Get(ctx context.Context, model string, user modelbase.AuthUser, id uuid.UUID) (map[string]any, error) {
	row, err := s.getRow(ctx, model, user, id)
	if err != nil {
		return nil, err
	}
	return s.redactFor(ctx, model, user, row)
}

// getRow is Get without the column read mask, for server-side consumers of
// the record (action dispatch, state gates, canonical events).
func (s *Service) getRow(ctx context.Context, model string, user modelbase.AuthUser, id uuid.UUID) (map[string]any, error) {
	instance, _, err := s.resolveModel(ctx, model)
	if err != nil {
		return nil, err
	}
	if err := s.authorize(ctx, user, model, instance, modelbase.AccessGet); err != nil {
		return nil, err
	}

	tableName, err := s.tableNameFor(ctx, model, instance)
	if err != nil {
		return nil, err
	}
	db := s.tableDB(ctx, s.queryDB(ctx).WithContext(ctx), tableName, instance)
	db, err = s.scopeRead(db, instance, user)
	if err != nil {
		return nil, err
	}

	if err := db.First(instance, "id = ?", id).Error; err != nil {
		if err == gorm.ErrRecordNotFound {
			return nil, ErrRecordNotFound
		}
		return nil, err
	}
	row := toMap(instance)
	if err := s.mergeExtensions(ctx, s.resolveExtensions(ctx, model), []map[string]any{row}); err != nil {
		return nil, err
	}
	return row, nil
}

// Create inserts a record from a map[string]any input.
func (s *Service) Create(ctx context.Context, model string, user modelbase.AuthUser, input map[string]any) (map[string]any, error) {
	if inlineScope(ctx) != nil {
		if err := s.atomicInlineChildSupported(ctx, model, input); err != nil {
			return nil, err
		}
	}
	instance, tableMeta, err := s.resolveModel(ctx, model)
	if err != nil {
		return nil, err
	}
	if err := s.authorize(ctx, user, model, instance, modelbase.AccessCreate); err != nil {
		return nil, err
	}
	if err := s.refuseIfReadOnly(ctx, model, "create"); err != nil {
		return nil, err
	}

	tableName, err := s.tableNameFor(ctx, model, instance)
	if err != nil {
		return nil, err
	}

	// Singleton models hold one row per organization: a second create is a
	// 409 carrying the existing id instead of a duplicate (or a unique-index
	// 500). See access.go.
	if err := s.guardSingletonCreate(ctx, model, user, tableName, instance, tableMeta); err != nil {
		return nil, err
	}

	// Keep the caller's ORIGINAL input: when a guard parks this create for
	// approval, the replay must issue the exact same call (scope injection,
	// coercion, hooks and formulas all run again on approve).
	// Audit columns are runtime-owned: whatever the client sent for them is
	// discarded, then the actor is stamped (docs/audit-columns.md).
	stripAuditInput(input)
	// data_owner_id es gestionado: se saca SIEMPRE del cuerpo del cliente (tambien en legacy / sin alcance), antes de la copia original.
	ownerIn := s.takeOwnerInput(instance, input)
	orig := cloneMap(input)

	// Document lines (document_forms) are rows of the line model, not columns:
	// out of the input here, checked against the source's pending quantity
	// below and written once the document exists.
	docLines, err := s.takeDocumentLines(ctx, model, input)
	if err != nil {
		return nil, err
	}

	// Inline children (`_children`, create_inline relations): rows of the
	// child models, out of the input here (orig keeps them for an approval
	// replay), validated with the parent below and written after it.
	inline, inlineVE, err := s.takeInlineChildren(ctx, model, user, input)
	if err != nil {
		return nil, err
	}
	// The children carry the parent's id as their foreign key and the undo of a
	// failed create targets it, so with children the id is fixed BEFORE the insert
	// instead of left to the table default (a table without one — or an insert that
	// does not hand the default back — would leave an unaddressable parent).
	if inline != nil {
		if v, ok := input["id"]; !ok || v == nil || fmt.Sprint(v) == "" {
			input["id"] = uuid.NewString()
		}
	}

	s.scope.InjectOnCreate(input, user)
	// Dueño de datos (owner_scope.go): estampa el del alcance (o el del padre, en un hijo inline) y rechaza el que mande el cliente.
	if err := s.stampOwner(ctx, tableName, instance, input, ownerIn); err != nil {
		return nil, err
	}
	// La herencia del padre ya se consumio: no se filtra a los hooks del hijo.
	ctx = clearOwnerInherit(ctx)
	input[ColCreatedByID] = user.GetID()
	input[ColUpdatedByID] = user.GetID()

	// 1:1 extension columns ("<Key>.<column>") leave the owner input here and
	// are validated with it, then upserted once the owner row exists.
	exts := s.resolveExtensions(ctx, model)
	extIn := splitExtensionInput(exts, input)

	// The same lifecycle rule Update enforces: a create that names the stage
	// column must land on a declared stage (an empty from is a placement, not
	// a move). Models without a machine are unrestricted.
	csm := s.resolveStageMachine(ctx, model)
	if err := GateWrite(csm, nil, input, nil); err != nil {
		return nil, err
	}
	if err := s.checkCreateStage(csm, model, input); err != nil {
		return nil, err
	}

	// Normalize string-encoded typed fields (uuid/number/bool) so a form that
	// sends everything as strings doesn't fail the unmarshal. See coerce.go.
	// Structured pre-write validation: required / invalid_option / not_found /
	// duplicate / invalid_type, collected into a per-field code map. Runs after
	// scope injection but BEFORE coerce (so invalid_type can catch the raw
	// string values coerce would silently drop) and before hooks/guards/
	// mapToStruct — a bad input is rejected 422 with a field map instead of a
	// raw Postgres 500. A model with no wired validation schema is unaffected.
	extVE, err := s.validateExtensionInput(ctx, user, exts, extIn, nil, nil)
	if err != nil {
		return nil, err
	}
	if err := mergeValidation(mergeValidation(s.validateWrite(ctx, model, tableName, user, input, nil, nil), extVE), inlineVE); err != nil {
		return nil, err
	}
	// document_forms: an option gated by a sibling (`when`) must apply.
	if ve := s.checkDocumentFormFields(ctx, model, input, nil); ve != nil {
		return nil, ve
	}
	// «Crear desde»: no line may take more than what its source line has
	// pending (a rejected create burns no folio).
	if err := s.checkDocumentSources(ctx, user, model, input, nil, ""); err != nil {
		return nil, err
	}
	if err := s.checkDocumentLines(ctx, user, model, docLines, ""); err != nil {
		return nil, err
	}

	coerceInputToStruct(input, instance)

	// Stamp phase (snapshots + supervisor grants): server-owned columns copied
	// from a related row, overwriting whatever the caller sent, BEFORE the
	// formulas (before-create hooks) and guards that read them.
	// Grants are only VALIDATED here (the guards read their flag); they are
	// spent with the INSERT, after every guard passed.
	pendingGrants, err := s.StampCreatePrepare(ctx, s.queryDB(ctx), orgIDFromUser(user), user.GetID(), model, input)
	if err != nil {
		return nil, err
	}

	hc := HookContext{Model: model, User: user, DB: s.queryDB(ctx)}
	if err := s.hooks.runBeforeCreate(ctx, hc, input); err != nil {
		return nil, err
	}

	// Declarative guards: evaluate the model's column Constraints against the
	// (formula-computed) input BEFORE the write. A false predicate aborts with a
	// 422 + ErrorKey and nothing is inserted. No locking is needed on create —
	// there is no prior row to serialize against. A guard declared with
	// on_violation: request_approval parks the create as a pending
	// ApprovalRequest instead (nothing is inserted either) and answers
	// *ApprovalRequiredError; the replay skips exactly that guard.
	if mc := s.resolveConstraints(ctx, model); mc != nil {
		mc = ResolveEnabledGuards(ctx, user.GetOrganizationID(), mc, s.settingResolver)
		if err := evalConstraintsCtx(ctx, model, mc, input); err != nil {
			var ce *ConstraintError
			if errors.As(err, &ce) && ce.RequestsApproval() {
				return nil, s.openConstraintApproval(ctx, model, user, ApprovalOpCreate, "", orig, nil, ce)
			}
			return nil, err
		}
	}

	// Folio sequences: stamp the next atomic value onto every sequence-bound
	// column the caller left empty. Runs AFTER the guards so a rejected create
	// never burns a folio. A non-gapless sequence draws its number from its own
	// autocommit statement (a failed INSERT below can skip one); a GAPLESS one is
	// drawn inside the insert transaction below, so a failed insert releases it.
	// An explicitly-supplied value wins (ETL imports keep historical numbers).
	if err := s.rejectExplicitGapless(ctx, model, user, input); err != nil {
		return nil, err
	}
	gapless := s.hasGaplessCreateBinding(ctx, model, input)
	if err := s.assignSequences(ctx, nil, model, user, input, false); err != nil {
		return nil, err
	}

	// insertRow runs the INSERT with its transactional companions (cross-record
	// rules, grant redemption). outer != nil is an already-open transaction (the
	// gapless path) the insert joins instead of opening its own.
	insertRow := func(ictx context.Context, outer *gorm.DB) error {
		run := func(fn func(tx *gorm.DB) error) error {
			if outer != nil {
				return fn(outer)
			}
			return s.db.WithContext(ictx).Transaction(fn)
		}
		// .Table pins the INTO so reflect-built addon models (no TableName()
		// method) insert into the right table instead of GORM's pluralized guess.
		//
		// Cross-record rules need the write and their parent-row read/lock in ONE
		// transaction (a payment must not slip past a concurrently-closed session
		// or a concurrent payment's share of the order total). Models without
		// rules keep the plain single-statement insert.
		if mc := s.resolveConstraints(ictx, model); mc != nil && len(mc.Rules) > 0 {
			row := toMap(instance)
			if err := run(func(tx *gorm.DB) error {
				if err := EvalCrossRecordRules(ictx, tx, mc.Rules, tableName, user.GetOrganizationID(), row, nil, s.parentTableFn(ictx)); err != nil {
					return err
				}
				if err := pendingGrants.Redeem(ictx, tx, s.ConsumeApproval); err != nil {
					return err
				}
				return s.writeDB(ictx, tx, tableName, instance, input).Create(instance).Error
			}); err != nil {
				err = uniqueIndexViolation(err, tableName, mc.Rules)
				if errors.Is(err, ErrConstraintViolation) || errors.Is(err, ErrInvalidInput) || errors.Is(err, ErrApprovalConsume) {
					return err
				}
				return fmt.Errorf("dynamic: create: %w", err)
			}
			return nil
		}
		if len(pendingGrants) > 0 {
			// The redemption and the INSERT share one transaction: a failed INSERT
			// leaves the grant unspent.
			if err := run(func(tx *gorm.DB) error {
				if err := pendingGrants.Redeem(ictx, tx, s.ConsumeApproval); err != nil {
					return err
				}
				return s.writeDB(ictx, tx, tableName, instance, input).Create(instance).Error
			}); err != nil {
				if errors.Is(err, ErrApprovalConsume) {
					return err
				}
				return fmt.Errorf("dynamic: create: %w", err)
			}
			return nil
		}
		db := s.db.WithContext(ictx)
		if outer != nil {
			db = outer
		}
		if err := s.writeDB(ictx, db, tableName, instance, input).Create(instance).Error; err != nil {
			return fmt.Errorf("dynamic: create: %w", err)
		}
		return nil
	}

	prepare := func(pctx context.Context) error {
		if err := mapToStruct(input, instance); err != nil {
			return fmt.Errorf("%w: %v", ErrInvalidInput, err)
		}
		// The Go model's own validation (modelbase.Validatable / WriteValidator)
		// sees the fully built instance, after hooks, guards and sequences.
		return validateModel(pctx, instance, "create")
	}

	if gapless {
		// The counter table is DDL'd on the service handle, never inside the
		// insert transaction.
		if err := ensureSequenceTable(s.db); err != nil {
			return nil, err
		}
		if err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			tctx := withTxHandle(ctx, tx)
			if err := s.assignSequences(tctx, tx, model, user, input, true); err != nil {
				return err
			}
			if err := prepare(tctx); err != nil {
				return err
			}
			return insertRow(tctx, tx)
		}); err != nil {
			return nil, err
		}
	} else {
		if err := prepare(ctx); err != nil {
			return nil, err
		}
		var outer *gorm.DB
		if inlineScope(ctx) != nil {
			outer = s.queryDB(ctx)
		}
		if err := insertRow(ctx, outer); err != nil {
			return nil, err
		}
	}

	after := toMap(instance)
	idStr, _ := after["id"].(string)
	if scope := inlineScope(ctx); scope != nil {
		scope.enqueue(func(postCtx context.Context) {
			s.publishCanonical(postCtx, model, "created", user, idStr, nil, after)
			_ = s.hooks.runAfterCreate(postCtx, HookContext{Model: model, User: user, DB: s.db}, instance)
		})
		return s.redactFor(ctx, model, user, after)
	}

	// Many-to-many associations: set the pivot rows for every declared relation
	// whose IDs the caller supplied. Runs after the owner INSERT (the pivot needs
	// the new owner id) on the standalone handle. A pivot failure surfaces as the
	// create error — the row is already committed, so this is intentionally the
	// same best-effort-but-reported boundary as the rest of the post-insert work.
	if rels := s.resolveRelations(ctx, model); len(rels) > 0 {
		if ownerID, perr := uuid.Parse(idStr); perr == nil {
			if err := s.syncPivotOnWrite(ctx, s.db, rels, ownerID, input, true); err != nil {
				return nil, err
			}
		}
	}

	// Extension rows: same post-insert boundary as the pivots above.
	if len(extIn) > 0 {
		if err := s.upsertExtensions(ctx, s.db, exts, extIn, idStr, user.GetOrganizationID()); err != nil {
			return nil, err
		}
	}
	// Document lines: same post-insert boundary. Written before the document's
	// created event so its subscribers see the lines, and the document is
	// re-read so the served totals include the line rollups.
	var docWritten []string
	if docLines != nil && len(docLines.rows) > 0 {
		written, err := s.writeDocumentLines(ctx, user, docLines, idStr)
		if err != nil {
			s.undoDocument(ctx, user, model, tableName, instance, idStr, docLines, written)
			return nil, err
		}
		docWritten = written
	}
	// Inline children (create_inline relations): same boundary, after the
	// lines. A failing child takes the parent, the lines and the children
	// already written with it.
	if inline != nil {
		written, err := s.writeInlineChildren(withOwnerInherit(ctx, ownerOf(input)), user, inline, idStr)
		if err != nil {
			s.undoInlineChildren(ctx, written)
			s.undoDocument(ctx, user, model, tableName, instance, idStr, docLines, docWritten)
			return nil, err
		}
	}
	if (docLines != nil && len(docLines.rows) > 0) || inline != nil {
		if err := s.tableDB(ctx, s.db.WithContext(ctx), tableName, instance).First(instance, "id = ?", idStr).Error; err == nil {
			after = toMap(instance)
		}
	}
	if err := s.mergeExtensions(ctx, exts, []map[string]any{after}); err != nil {
		return nil, err
	}

	s.publishCanonical(ctx, model, "created", user, idStr, nil, after)

	_ = s.hooks.runAfterCreate(ctx, hc, instance)
	// The event keeps the full row; the caller gets what it may read.
	return s.redactFor(ctx, model, user, after)
}

// Update modifies a record by ID.
func (s *Service) Update(ctx context.Context, model string, user modelbase.AuthUser, id uuid.UUID, input map[string]any) (map[string]any, error) {
	return s.update(ctx, model, user, id, input, nil)
}

// update is Update's body. o (nil for a plain Update) adds the guarded-write
// options of guarded.go: a row-lock claim plus stale check at the start of the
// transaction, and a step that runs in the same transaction after the save.
func (s *Service) update(ctx context.Context, model string, user modelbase.AuthUser, id uuid.UUID, input map[string]any, o *updateOpts) (map[string]any, error) {
	if inlineScope(ctx) != nil {
		if err := s.atomicInlineChildSupported(ctx, model, input); err != nil {
			return nil, err
		}
	}
	instance, tableMeta, err := s.resolveModel(ctx, model)
	if err != nil {
		return nil, err
	}
	if err := s.authorize(ctx, user, model, instance, modelbase.AccessUpdate); err != nil {
		return nil, err
	}
	if err := s.refuseIfReadOnly(ctx, model, "update"); err != nil {
		return nil, err
	}
	if err := s.refuseIfAppendOnly(ctx, model, "update"); err != nil {
		return nil, err
	}
	if err := s.refuseIfRowCondition(ctx, model, "update", user, id); err != nil {
		return nil, err
	}
	inlineRaw, inlineSent := input[InlineChildrenKey]
	// Only the explicit companion APIs opt in to strict atomic child writes.
	// Ordinary Update and UpdateGuarded retain their historical inline path.
	atomicInline := inlineSent && o != nil && o.companion != nil && inlineScope(ctx) == nil && !o.deleting()
	if atomicInline {
		delete(input, InlineChildrenKey)
	}
	if atomicInline || (o != nil && o.companion != nil) {
		for _, rel := range s.resolveRelations(ctx, model) {
			if rel.isM2M() && rel.valid() {
				if _, present := relationInputPresent(rel, input); present {
					return nil, ErrAtomicRelatedWritesUnsupported
				}
			}
		}
	}

	tableName, err := s.tableNameFor(ctx, model, instance)
	if err != nil {
		return nil, err
	}

	// Audit columns are runtime-owned: discard what the client sent for them.
	stripAuditInput(input)
	ownerIn := s.takeOwnerInput(instance, input)
	// Mass assignment: la identidad de la fila y su tenant no se mueven por
	// el body, y el host puede vedar mas campos (UpdateDenyFields).
	s.stripUpdateDeny(model, input)

	if o.needsTx() {
		// Warm the table-shape cache BEFORE the transaction: the lookup uses the
		// service handle, which on a single-connection pool would wait for the
		// connection the transaction holds.
		_ = s.hasLiveColumn(ctx, tableName, ColDeletedAt)
	}

	// Declarative guards: when the model declares column Constraints AND
	// Locking=="row", the load → evaluate → save must share ONE transaction so
	// the SELECT … FOR UPDATE taken on load is still held at write time (an
	// increment-then-check guard is then race-free). When there is no row
	// locking, execDB stays s.db and the legacy per-statement flow is unchanged.
	mc := s.resolveConstraints(ctx, model)
	mc = ResolveEnabledGuards(ctx, user.GetOrganizationID(), mc, s.settingResolver)
	hasRules := mc != nil && len(mc.Rules) > 0
	lockRows := mc.locksRows()

	sm := s.resolveStageMachine(ctx, model)
	if atomicInline && sm != nil {
		return nil, fmt.Errorf("%w: inline parent %s: stage machine", ErrAtomicRelatedWritesUnsupported, model)
	}
	var before, after map[string]any
	// movedFrom/movedTo/moved record the stage move for the post-commit
	// "transitioned" event; set inside core once the move is validated.
	var movedFrom, movedTo string
	var moved bool
	// A model with a sequence issued on entering a stage updates in a
	// transaction: the number commits (or rolls back) with the stage move.
	seqTx := sm != nil && s.hasTransitionSequences(ctx, model)

	exts := s.resolveExtensions(ctx, model)
	extIn := splitExtensionInput(exts, input)
	if (atomicInline || (o != nil && o.companion != nil)) && len(extIn) > 0 {
		return nil, ErrAtomicRelatedWritesUnsupported
	}

	// Approval parking (approvals.go): the caller's original input is what a
	// replay re-issues; pendingCE/pendingBefore carry the guard that asked for
	// a supervisor out of the (rolled-back) transaction so the request row is
	// written on the standalone handle AFTER the business mutation is undone.
	orig := cloneMap(input)
	if atomicInline {
		orig[InlineChildrenKey] = inlineRaw
	}
	var pendingCE *ConstraintError
	var pendingBefore map[string]any

	// Document lines sent with the update replace the document's lines; the
	// pending-quantity check leaves this document's own lines out.
	docLines, err := s.takeDocumentLines(ctx, model, input)
	if err != nil {
		return nil, err
	}
	if (atomicInline || (o != nil && o.companion != nil)) && docLines != nil {
		return nil, ErrAtomicRelatedWritesUnsupported
	}
	if err := s.checkDocumentSources(ctx, user, model, input, nil, id.String()); err != nil {
		return nil, err
	}
	if err := s.checkDocumentLines(ctx, user, model, docLines, id.String()); err != nil {
		return nil, err
	}

	// The compatibility path plans before saving the parent and applies the
	// regular child CRUD after it. Its rollback is best-effort compensation.
	var inlineSync *inlineSyncPlan
	if !atomicInline && !o.deleting() {
		var inlineVE *ValidationError
		inlineSync, inlineVE, err = s.planInlineChildrenUpdate(ctx, model, user, id.String(), input)
		if err != nil {
			return nil, err
		}
		if inlineVE != nil {
			return nil, inlineVE
		}
	}

	// core runs the load/evaluate/save against execDB. inTx reports whether it
	// runs inside a caller-owned transaction (the row-locking path) — the save +
	// transition hooks then run directly on execDB rather than opening a nested
	// transaction, and the FOR UPDATE lock is applied on load.
	core := func(execDB *gorm.DB, inTx bool) error {
		// A guarded write holds ONE connection for the whole transaction: every
		// query below that does not take execDB explicitly (validation lookups,
		// extension reads, schema introspection) finds that handle in ctx
		// (queryDB). The shadow is local to core: what runs after the commit
		// keeps the plain ctx. Plain Update/Delete never take this branch.
		ctx := ctx
		if inTx && (o.needsTx() || seqTx || atomicInline || inlineScope(ctx) != nil) {
			ctx = withTxHandle(ctx, execDB)
		}
		if g := o.writeGuard(); g != nil {
			// Row lock first: from here to the commit nobody else writes the
			// row, so the stale check below judges the value that will be
			// overwritten (see guarded.go).
			if err := s.claimRow(ctx, execDB, tableName, instance, user, id, g.Field); err != nil {
				return err
			}
		}
		load := s.scope.ScopeQuery(s.tableDB(ctx, execDB.WithContext(ctx), tableName, instance), user)
		if inTx && (lockRows || atomicInline) {
			load = load.Clauses(clause.Locking{Strength: "UPDATE"})
		}
		if err := load.First(instance, "id = ?", id).Error; err != nil {
			if err == gorm.ErrRecordNotFound {
				return ErrRecordNotFound
			}
			return err
		}

		// Snapshot the loaded record before BeforeUpdate hooks or input merging
		// can mutate `instance` — the canonical event needs the pre-mutation row
		// as `before`.
		before = toMap(instance)

		// El dueño no se mueve con una edición (owner_scope.go).
		if err := s.guardOwnerUpdate(ctx, tableName, instance, before, ownerIn); err != nil {
			return err
		}

		if g := o.writeGuard(); g != nil {
			stale, gerr := g.Stale(before[g.Field])
			if gerr != nil {
				return gerr
			}
			if stale {
				return ErrStaleWrite
			}
		}

		// A row in a `locked` stage (a posted journal entry) only accepts the
		// stage move itself; everything else is refused 422 record_locked.
		if err := CheckStageLock(sm, before, input); err != nil {
			return err
		}

		// document_forms: an option gated by a sibling (`when`) must apply to
		// the row as it will be (input over the persisted values).
		if ve := s.checkDocumentFormFields(ctx, model, input, before); ve != nil {
			return ve
		}

		// Stage machine: when the model declares one and this Update changes the
		// stage_field, validate the move against the declared transitions BEFORE we
		// persist anything (a disallowed move is rejected 422, never written).
		var fromStage, toStage string
		var stageChanged bool
		if sm != nil {
			fromStage, toStage, stageChanged, err = s.checkTransition(sm, before, input)
			if err != nil {
				return err
			}
			movedFrom, movedTo, moved = fromStage, toStage, stageChanged
			// Declarative `set`: when the move fires hooks that stamp fields on the
			// row itself, apply them into `input` BEFORE we persist so they ride the
			// same Save and surface in the canonical event (subscribers see them). We
			// resolve "+tag"/"-tag" against the merged current-plus-incoming view, then
			// fold only the set keys back onto input.
			if stageChanged {
				merged := make(map[string]any, len(before)+len(input))
				for k, v := range before {
					merged[k] = v
				}
				for k, v := range input {
					merged[k] = v
				}
				// Per-transition policy (P3): roles, requires_fields and guard
				// reject the move; `approval` parks it for a supervisor and the
				// approved replay skips exactly this gate.
				roles, bypass := s.transitionRoles(ctx, user, model, fromStage, toStage)
				if !bypass && s.transitionPermitted(ctx, user, sm, fromStage, toStage) {
					bypass = true
				}
				if err := CheckTransitionPolicy(sm, fromStage, toStage, merged, roles, bypass); err != nil {
					return err
				}
				if ce := transitionApproval(ctx, model, sm, fromStage, toStage, merged); ce != nil {
					pendingCE, pendingBefore = ce, before
					return errApprovalPending
				}
				if inTx && seqTx {
					if err := s.assignTransitionSequences(ctx, execDB, model, user, toStage, merged, input); err != nil {
						return err
					}
				}
				if ApplyTransitionSets(sm, fromStage, toStage, merged) {
					for _, h := range sm.MatchingHooks(fromStage, toStage) {
						for k := range h.Set {
							input[k] = merged[k]
						}
					}
				}
			}
		}

		// Structured pre-write validation (PATCH-style: only keys present in
		// input are checked, and this record's own id is excluded from the
		// unique check). Runs before coerce (raw values for invalid_type) and
		// before hooks/guards/mapToStruct; inside the lock when locking so the
		// duplicate check is serialized with the write.
		selfID := id
		var extVE *ValidationError
		if len(extIn) > 0 {
			extBefore, err := extensionBefore(ctx, s, exts, id)
			if err != nil {
				return err
			}
			if extVE, err = s.validateExtensionInput(ctx, user, exts, extIn, &selfID, extBefore); err != nil {
				return err
			}
		}
		if err := mergeValidation(s.validateWrite(ctx, model, tableName, user, input, &selfID, before), extVE); err != nil {
			return err
		}

		// Normalize string-encoded typed fields before merging into the record.
		coerceInputToStruct(input, instance)

		// Stamp phase: server-owned snapshot / authorization columns follow the
		// patch. A change to what a grant covered (unit_price, product_id, ...)
		// drops the authorization; a new grant id in the patch is validated here
		// and spent with the write, after the guards.
		pendingGrants, stampErr := s.StampUpdate(ctx, execDB, orgIDFromUser(user), user.GetID(), model, id.String(), before, input, nil)
		if stampErr != nil {
			return stampErr
		}
		redeem := func(db *gorm.DB) error { return pendingGrants.Redeem(ctx, db, s.ConsumeApproval) }

		if o != nil && o.batchAuthorize != nil {
			if err := o.batchAuthorize(ctx, execDB, input); err != nil {
				return err
			}
		}
		hc := HookContext{Model: model, User: user, DB: execDB}
		if err := s.hooks.runBeforeUpdate(ctx, hc, id.String(), input); err != nil {
			return err
		}
		// An audited transactional hook may still mutate the input. A reviewed
		// batch must authorize and compare the exact post-hook patch too.
		if o != nil && o.batchAuthorize != nil {
			if err := o.batchAuthorize(ctx, execDB, input); err != nil {
				return err
			}
		}

		// Declarative guards: evaluate the model's column Constraints against the
		// merged (locked, formula-computed) row BEFORE the write. A false predicate
		// aborts with a 422 + ErrorKey, rolling back the transaction when locking.
		if mc != nil {
			merged := make(map[string]any, len(before)+len(input))
			for k, v := range before {
				merged[k] = v
			}
			for k, v := range input {
				merged[k] = v
			}
			if err := evalConstraintsUpdateCtx(ctx, model, mc, merged, before, input); err != nil {
				var ce *ConstraintError
				if errors.As(err, &ce) && ce.RequestsApproval() {
					pendingCE, pendingBefore = ce, before
					return errApprovalPending
				}
				return err
			}
		}

		// Cross-record rules read/lock the parent row on the SAME handle as the
		// save (a transaction: hasRules forces the tx path below).
		if hasRules && inTx {
			merged := make(map[string]any, len(before)+len(input))
			for k, v := range before {
				merged[k] = v
			}
			for k, v := range input {
				merged[k] = v
			}
			if err := EvalCrossRecordRules(ctx, execDB, mc.Rules, tableName, user.GetOrganizationID(), merged, before, s.parentTableFn(ctx)); err != nil {
				return err
			}
		}

		// Who changed it: stamped after hooks/guards so nothing upstream can
		// forge it. updated_at is maintained by GORM (autoUpdateTime).
		input[ColUpdatedByID] = user.GetID()
		if err := mapToStruct(input, instance); err != nil {
			return fmt.Errorf("%w: %v", ErrInvalidInput, err)
		}
		// A JSON null leaves a non-pointer field untouched (a string grant would
		// keep its spent id): zero the cleared grant columns explicitly.
		if stampSt := s.resolveStamps(ctx, model); stampSt != nil {
			for _, g := range stampSt.Grants {
				if v, ok := input[g.Column]; ok && v == nil {
					zeroFieldByJSONName(instance, g.Column)
				}
			}
		}

		// The Go model's own validation runs on the persisted row merged
		// with the changes (inside the lock when locking).
		if err := validateModel(ctx, instance, "update"); err != nil {
			return err
		}

		// When the stage changed and the machine declares on_transition hooks, the
		// save + hook dispatch run together in a transaction so a REQUIRED hook
		// failure rolls back the whole transition. Otherwise the save is a plain
		// write (unchanged from the legacy path) and any (non-required) hooks fire
		// best-effort post-commit. In the row-locking path we are ALREADY inside a
		// transaction, so save + hooks run directly on execDB.
		runHooksInTx := stageChanged && len(sm.MatchingHooks(fromStage, toStage)) > 0
		if inTx {
			if err := redeem(execDB); err != nil {
				return err
			}
			write := s.writeDB(ctx, execDB, tableName, instance, input)
			if o != nil && o.batchPatchOnly {
				// A full Save can materialize an unrequested nullable column as
				// its Go zero value. Preserve absent data in reviewed patches.
				cols := make([]string, 0, len(input)+1)
				for key := range input { cols = append(cols, key) }
				if s.hasLiveColumn(ctx, tableName, ColUpdatedAt) { cols = append(cols, ColUpdatedAt) }
				write = write.Select(cols)
			}
			if err := write.Save(instance).Error; err != nil {
				return fmt.Errorf("dynamic: update: %w", err)
			}
			after = toMap(instance)
			if runHooksInTx {
				return s.runTransitionHooks(ctx, model, user, execDB, sm, fromStage, toStage, before, after)
			}
			return nil
		}
		if runHooksInTx {
			return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
				if err := redeem(tx); err != nil {
					return err
				}
				if err := s.writeDB(ctx, tx, tableName, instance, input).Save(instance).Error; err != nil {
					return fmt.Errorf("dynamic: update: %w", err)
				}
				after = toMap(instance)
				return s.runTransitionHooks(ctx, model, user, tx, sm, fromStage, toStage, before, after)
			})
		}
		if len(pendingGrants) > 0 {
			// The redemption and the UPDATE share one transaction.
			return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
				if err := redeem(tx); err != nil {
					return err
				}
				if err := s.writeDB(ctx, tx, tableName, instance, input).Save(instance).Error; err != nil {
					return fmt.Errorf("dynamic: update: %w", err)
				}
				after = toMap(instance)
				return nil
			})
		}
		if err := s.writeDB(ctx, s.db.WithContext(ctx), tableName, instance, input).Save(instance).Error; err != nil {
			return fmt.Errorf("dynamic: update: %w", err)
		}
		after = toMap(instance)
		return nil
	}

	var coreErr error
	if seqTx {
		// The counter table is DDL'd on the service handle, never inside the
		// update transaction.
		if err := ensureSequenceTable(s.db); err != nil {
			return nil, err
		}
	}
	var effects *inlineTxScope
	if atomicInline {
		effects = &inlineTxScope{postCtx: ctx}
		if o != nil {
			effects.authorize = o.inlineAuthorize
		}
	}
	if inlineScope(ctx) != nil {
		coreErr = core(s.queryDB(ctx), true)
	} else if lockRows || hasRules || o.needsTx() || seqTx || atomicInline {
		coreErr = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			tctx := withTxHandle(ctx, tx)
			if effects != nil {
				tctx = context.WithValue(tctx, inlineTxScopeKey{}, effects)
			}
			if err := core(tx, true); err != nil {
				return err
			}
			if atomicInline {
				plan, ve, err := s.planInlineChildrenUpdate(tctx, model, user, id.String(), map[string]any{InlineChildrenKey: inlineRaw})
				if err != nil {
					return err
				}
				if ve != nil {
					return ve
				}
				if plan != nil {
					for _, rel := range plan.rels {
						if err := s.atomicInlineChildSupported(tctx, rel.rel.Model, nil); err != nil {
							return err
						}
						for _, row := range rel.update {
							if err := s.atomicInlineChildSupported(tctx, rel.rel.Model, row.row); err != nil {
								return err
							}
						}
						for _, row := range rel.create {
							if err := s.atomicInlineChildSupported(tctx, rel.rel.Model, row.row); err != nil {
								return err
							}
						}
					}
					if err := s.applyInlineChildrenUpdateAtomic(withOwnerInherit(tctx, ownerOf(before)), user, plan, id.String()); err != nil {
						return err
					}
				}
			}
			if o != nil && o.companion != nil {
				if err := o.companion(tctx, tx); err != nil {
					return err
				}
			}
			if o != nil && o.then != nil {
				return o.then(withTxHandle(ctx, tx), tx)
			}
			return nil
		})
	} else {
		coreErr = core(s.db, false)
	}
	if coreErr != nil {
		if errors.Is(coreErr, errApprovalPending) && pendingCE != nil {
			// The business mutation was rolled back (or never written); persist
			// the pending request on the standalone handle and hand the caller
			// the typed approval_required error.
			return nil, s.openConstraintApproval(ctx, model, user, ApprovalOpUpdate, id.String(), orig, pendingBefore, pendingCE)
		}
		if hasRules {
			// A writer that raced past the check hits the materialized index.
			coreErr = uniqueIndexViolation(coreErr, tableName, mc.Rules)
		}
		return nil, coreErr
	}
	if effects != nil {
		for _, fn := range effects.after {
			fn(effects.postCtx)
		}
	}
	if o != nil && o.after != nil {
		*o.after = after
	}
	if scope := inlineScope(ctx); scope != nil {
		scope.enqueue(func(postCtx context.Context) {
			if s.fileDeleter != nil {
				if orphaned := collectOrphanedFromUpdate(before, after, tableMeta); len(orphaned) > 0 {
					s.fileDeleter(postCtx, model, orphaned)
				}
			}
			s.publishCanonical(postCtx, model, "updated", user, id.String(), before, after)
			_ = s.hooks.runAfterUpdate(postCtx, HookContext{Model: model, User: user, DB: s.db}, instance)
		})
		return s.redactFor(ctx, model, user, after)
	}

	// Orphaned-file cleanup: any file/image column whose value changed leaves
	// its OLD asset unreferenced. Storage-agnostic — we hand the orphaned values
	// to the host's FileDeleter (best-effort, post-commit). nil deleter = no-op.
	if s.fileDeleter != nil {
		if orphaned := collectOrphanedFromUpdate(before, after, tableMeta); len(orphaned) > 0 {
			s.fileDeleter(ctx, model, orphaned)
		}
	}

	// DeleteSealed's seal: the commit already tombstoned the row. The steps
	// below are best effort (a failure is logged, never returned: the row is
	// deleted, and the caller must still publish "deleted" and clean up), and
	// nothing is published as "updated" (see DeleteSealed).
	if o.deleting() {
		s.sealPostCommit(ctx, model, id, input, extIn, exts, docLines, user)
		return nil, nil
	}

	// Many-to-many associations: REPLACE the owner's pivot rows for every
	// relation whose IDs are present in the input (PATCH semantics — a relation
	// key absent from the input is left untouched). Runs after the row Save has
	// committed, on the standalone handle, mirroring the post-core file-cleanup /
	// publish boundary above.
	if rels := s.resolveRelations(ctx, model); len(rels) > 0 {
		if err := s.syncPivotOnWrite(ctx, s.db, rels, id, input, false); err != nil {
			return nil, err
		}
	}

	// Extension rows: PATCH-style upsert of the "<Key>.*" columns sent, on
	// the same post-commit boundary as the pivots above.
	if len(extIn) > 0 {
		if err := s.upsertExtensions(ctx, s.db, exts, extIn, id.String(), user.GetOrganizationID()); err != nil {
			return nil, err
		}
	}
	// Document lines: replaced on the same boundary; the row is re-read so the
	// served totals carry the line rollups.
	if docLines != nil {
		if err := s.replaceDocumentLines(ctx, user, docLines, id.String()); err != nil {
			return nil, err
		}
		if err := s.tableDB(ctx, s.db.WithContext(ctx), tableName, instance).First(instance, "id = ?", id).Error; err == nil {
			after = toMap(instance)
		}
	}
	if inlineSync != nil {
		undo, err := s.applyInlineChildrenUpdateLegacy(withOwnerInherit(ctx, ownerOf(before)), user, inlineSync, id.String())
		if err != nil {
			s.undoInlineChildrenUpdate(ctx, undo)
			s.revertParentUpdate(ctx, tableName, id.String(), before, input)
			return nil, err
		}
		if err := s.tableDB(ctx, s.db.WithContext(ctx), tableName, instance).First(instance, "id = ?", id).Error; err == nil {
			after = toMap(instance)
		}
	}
	if err := s.mergeExtensions(ctx, exts, []map[string]any{after}); err != nil {
		return nil, err
	}

	s.publishCanonical(ctx, model, "updated", user, id.String(), before, after)
	if moved && s.emitTransitions {
		s.publishCanonicalWith(ctx, model, "transitioned", user, id.String(), before, after, func(ev *CanonicalEvent) {
			ev.StageFrom, ev.StageTo = movedFrom, movedTo
		})
	}

	// After-hooks fire post-commit against the standalone handle (the tx, if any,
	// is already committed here).
	_ = s.hooks.runAfterUpdate(ctx, HookContext{Model: model, User: user, DB: s.db}, instance)
	// The event keeps the full row; the caller gets what it may read.
	return s.redactFor(ctx, model, user, after)
}

// sealPostCommit runs, for DeleteSealed's seal, the post-commit steps update
// inherits (pivot sync, extension upsert, document lines), tolerating their
// failures: the row is already deleted, so an error is logged and the caller
// goes on to the deleted event and the cleanup. The return-value steps of
// update (mergeExtensions, redactFor) are skipped: DeleteSealed returns nothing.
func (s *Service) sealPostCommit(ctx context.Context, model string, id uuid.UUID, input map[string]any, extIn map[string]map[string]any, exts []ExtensionTable, docLines *documentLines, user modelbase.AuthUser) {
	if rels := s.resolveRelations(ctx, model); len(rels) > 0 {
		if err := s.syncPivotOnWrite(ctx, s.db, rels, id, input, false); err != nil {
			log.Printf("dynamic: sealed delete %s/%s: pivot sync after commit: %v", model, id, err)
		}
	}
	if len(extIn) > 0 {
		if err := s.upsertExtensions(ctx, s.db, exts, extIn, id.String(), user.GetOrganizationID()); err != nil {
			log.Printf("dynamic: sealed delete %s/%s: extension upsert after commit: %v", model, id, err)
		}
	}
	if docLines != nil {
		if err := s.replaceDocumentLines(ctx, user, docLines, id.String()); err != nil {
			log.Printf("dynamic: sealed delete %s/%s: document lines after commit: %v", model, id, err)
		}
	}
}

// Delete soft-deletes a record by ID.
func (s *Service) Delete(ctx context.Context, model string, user modelbase.AuthUser, id uuid.UUID) error {
	if inlineScope(ctx) != nil {
		if err := s.atomicInlineChildSupported(ctx, model, nil); err != nil {
			return err
		}
	}
	instance, tableMeta, err := s.resolveModel(ctx, model)
	if err != nil {
		return err
	}
	if err := s.authorize(ctx, user, model, instance, modelbase.AccessDelete); err != nil {
		return err
	}
	if ctx, err = s.requireDeleteReason(ctx, model); err != nil {
		return err
	}
	if err := s.refuseIfReadOnly(ctx, model, "delete"); err != nil {
		return err
	}
	if err := s.refuseIfAppendOnly(ctx, model, "delete"); err != nil {
		return err
	}
	if err := s.refuseIfRowCondition(ctx, model, "delete", user, id); err != nil {
		return err
	}

	tableName, err := s.tableNameFor(ctx, model, instance)
	if err != nil {
		return err
	}

	hc := HookContext{Model: model, User: user, DB: s.queryDB(ctx)}
	if err := s.hooks.runBeforeDelete(ctx, hc, id.String()); err != nil {
		return err
	}

	if err := s.checkDeletable(ctx, model, tableName, instance, user, id); err != nil {
		return err
	}

	// Snapshot the row before the delete so the canonical event can carry
	// `before` AND so we can route the deleted row's file/image assets to the
	// FileDeleter. A miss here is tolerated: the delete itself drives the error
	// semantics and subscribers see `before == nil` to mean the row was
	// already gone (or out of tenant scope) at publish time. We load whenever a
	// bus OR a file deleter is wired — either consumer needs the pre-delete row.
	var before map[string]any
	if s.bus != nil || s.fileDeleter != nil {
		loadDB := s.tableDB(ctx, s.queryDB(ctx).WithContext(ctx), tableName, instance)
		loadDB = s.scope.ScopeQuery(loadDB, user)
		if err := loadDB.First(instance, "id = ?", id).Error; err == nil {
			before = toMap(instance)
		}
	}

	if err := s.softDelete(ctx, tableName, instance, user, id); err != nil {
		return fmt.Errorf("dynamic: delete: %w", err)
	}
	if scope := inlineScope(ctx); scope != nil {
		scope.enqueue(func(postCtx context.Context) {
			_ = s.afterDelete(postCtx, model, tableMeta, user, id, before, HookContext{Model: model, User: user, DB: s.db})
		})
		return nil
	}
	return s.afterDelete(ctx, model, tableMeta, user, id, before, hc)
}

// checkDeletable runs the model-level refusals of a delete that need the row:
// a locked stage and the cross-record rules that guard deletes.
func (s *Service) checkDeletable(ctx context.Context, model, tableName string, instance any, user modelbase.AuthUser, id uuid.UUID) error {
	// A row in a `locked` stage cannot be deleted (a posted journal entry).
	if sm := s.resolveStageMachine(ctx, model); sm.active() {
		row := map[string]any{}
		loadDB := s.scope.ScopeQuery(s.tableDB(ctx, s.queryDB(ctx).WithContext(ctx), tableName, instance), user)
		if err := loadDB.Where("id = ?", id).Take(&row).Error; err == nil {
			if err := CheckStageLockDelete(sm, row); err != nil {
				return err
			}
		}
	}

	// Cross-record rules that guard deletes (ref_state with enforce "always"):
	// a row frozen by its parent's state cannot be removed either (the line of
	// an accepted quote). Evaluated against the pre-delete row.
	if mc := s.resolveConstraints(ctx, model); mc != nil && len(deleteGuardRules(mc.Rules)) > 0 {
		row := map[string]any{}
		loadDB := s.scope.ScopeQuery(s.tableDB(ctx, s.queryDB(ctx).WithContext(ctx), tableName, instance), user)
		if err := loadDB.Where("id = ?", id).Take(&row).Error; err == nil {
			if err := EvalCrossRecordDeleteRules(ctx, s.queryDB(ctx), mc.Rules, tableName, user.GetOrganizationID(), row, s.parentTableFn(ctx)); err != nil {
				return err
			}
		}
	}
	return nil
}

// afterDelete is everything a delete does once the row is tombstoned: file
// cleanup, pivot cleanup, the canonical "deleted" event and the after hooks.
func (s *Service) afterDelete(ctx context.Context, model string, tableMeta *modelbase.TableMetadata, user modelbase.AuthUser, id uuid.UUID, before map[string]any, hc HookContext) error {
	// Orphaned-file cleanup: the row is gone, so every file/image asset it
	// referenced is now unreachable. Storage-agnostic — hand the values to the
	// host's FileDeleter (best-effort, post-commit). nil deleter = no-op.
	if s.fileDeleter != nil {
		if orphaned := collectOrphanedFromDelete(before, tableMeta); len(orphaned) > 0 {
			s.fileDeleter(ctx, model, orphaned)
		}
	}

	// Many-to-many pivot cleanup: the owner row is gone, so every join row it
	// owned is now orphaned. Drop them for each declared m2m relation. We do NOT
	// cascade into one_to_many / has_many child rows: those are independently
	// owned records, and deleting or re-parenting them is not an unambiguous
	// contract — see the GAP note in dynamic/relations.go.
	if rels := s.resolveRelations(ctx, model); len(rels) > 0 {
		if err := s.cleanupPivotsOnDelete(ctx, rels, id); err != nil {
			return err
		}
	}

	s.publishCanonical(ctx, model, "deleted", user, id.String(), before, nil)

	_ = s.hooks.runAfterDelete(ctx, hc, id.String())
	return nil
}

// softDelete tombstones the row: GORM's soft delete sets deleted_at, and when
// the model carries deleted_by_id the acting user is stamped in the same
// transaction. The caller's tenant scope applies to both statements.
func (s *Service) softDelete(ctx context.Context, tableName string, instance any, user modelbase.AuthUser, id uuid.UUID) error {
	hasBy := s.stampsDeletedBy(ctx, tableName, instance)
	if inlineScope(ctx) != nil {
		return s.softDeleteIn(ctx, s.queryDB(ctx), tableName, instance, user, id, hasBy)
	}
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		return s.softDeleteIn(ctx, tx, tableName, instance, user, id, hasBy)
	})
}

// stampsDeletedBy reports whether a soft delete also stamps deleted_by_id: the
// model carries it and the table really has it. It may query the schema, so a
// caller about to open a transaction asks BEFORE it (a single-connection pool
// would otherwise wait for the connection the transaction holds).
func (s *Service) stampsDeletedBy(ctx context.Context, tableName string, instance any) bool {
	_, hasBy := structColumnSet(instance)[ColDeletedByID]
	return hasBy && s.hasLiveColumn(ctx, tableName, ColDeletedByID)
}

// softDeleteIn is softDelete's two statements on a caller-owned transaction.
func (s *Service) softDeleteIn(ctx context.Context, tx *gorm.DB, tableName string, instance any, user modelbase.AuthUser, id uuid.UUID, hasBy bool) error {
	if hasBy {
		// GORM adds `deleted_at IS NULL` for a gorm.DeletedAt model, so an
		// already-deleted row keeps its original deleter.
		q := s.scope.ScopeQuery(s.tableDB(ctx, tx, tableName, instance), user)
		if err := q.Model(instance).Where("id = ?", id).UpdateColumn(ColDeletedByID, user.GetID()).Error; err != nil {
			return err
		}
	}
	q := s.scope.ScopeQuery(s.tableDB(ctx, tx, tableName, instance), user)
	return q.Delete(instance, "id = ?", id).Error
}

// Restore undoes a soft delete: it clears deleted_at / deleted_by_id and stamps
// updated_by_id / updated_at with the acting user. It needs the `update`
// permission, refuses append-only models, and answers ErrRecordNotFound when no
// tombstoned row with that id exists in the caller's tenant scope.
func (s *Service) Restore(ctx context.Context, model string, user modelbase.AuthUser, id uuid.UUID) (map[string]any, error) {
	instance, _, err := s.resolveModel(ctx, model)
	if err != nil {
		return nil, err
	}
	if err := s.authorize(ctx, user, model, instance, modelbase.AccessUpdate); err != nil {
		return nil, err
	}
	if err := s.refuseIfReadOnly(ctx, model, "update"); err != nil {
		return nil, err
	}
	if err := s.refuseIfAppendOnly(ctx, model, "update"); err != nil {
		return nil, err
	}
	tableName, err := s.tableNameFor(ctx, model, instance)
	if err != nil {
		return nil, err
	}
	cols := structColumnSet(instance)
	if _, ok := cols[ColDeletedAt]; !ok {
		return nil, ErrRecordNotFound
	}
	if !s.hasLiveColumn(ctx, tableName, ColDeletedAt) {
		return nil, ErrRecordNotFound // no tombstones without deleted_at
	}
	set := map[string]any{ColDeletedAt: nil}
	if _, ok := cols[ColDeletedByID]; ok && s.hasLiveColumn(ctx, tableName, ColDeletedByID) {
		set[ColDeletedByID] = nil
	}
	if _, ok := cols[ColUpdatedByID]; ok && s.hasLiveColumn(ctx, tableName, ColUpdatedByID) {
		set[ColUpdatedByID] = user.GetID()
	}
	if _, ok := cols[ColUpdatedAt]; ok && s.hasLiveColumn(ctx, tableName, ColUpdatedAt) {
		set[ColUpdatedAt] = time.Now()
	}
	q := s.scope.ScopeQuery(s.db.WithContext(ctx).Table(tableName).Unscoped(), user)
	res := q.Where("id = ? AND deleted_at IS NOT NULL", id).Updates(set)
	if res.Error != nil {
		return nil, fmt.Errorf("dynamic: restore: %w", res.Error)
	}
	if res.RowsAffected == 0 {
		return nil, ErrRecordNotFound
	}
	row, err := s.getRow(ctx, model, user, id)
	if err != nil {
		return nil, err
	}
	s.publishCanonical(ctx, model, "updated", user, id.String(), nil, row)
	return s.redactFor(ctx, model, user, row)
}

// --- internal -----------------------------------------------------------

func (s *Service) resolveModel(ctx context.Context, model string) (any, *modelbase.TableMetadata, error) {
	// Route through lookupModel so an app-supplied Config.ModelResolver wins
	// over the package-init modelbase registry. Hosts that keep their own
	// model index (e.g. meta-core/models) plug it via Config.ModelResolver;
	// when nil, lookupModel falls back to modelbase.Get for backward compat.
	definer, ok := s.lookupModel(ctx, model)
	if !ok {
		return nil, nil, ErrModelNotFound
	}
	meta, err := s.meta.GetTable(ctx, model)
	if err != nil {
		return nil, nil, err
	}
	return definer, meta, nil
}

// scopeOrDeny applies tenant scoping to db, or reports why it could not.
//
// The previous shape of this check — `if user != nil && hasOrgColumn(x)` —
// had two negative branches that neither scoped NOR failed, so the query ran
// globally and nothing said so. Since the Postgres RLS is inert, this Go-side
// scope is the only isolation boundary there is; when it cannot be applied the
// safe answer is to refuse, which is what RequireTenantScope selects.
func (s *Service) scopeOrDeny(db *gorm.DB, instance any, user modelbase.AuthUser) (*gorm.DB, error) {
	orgScoped := hasOrgColumn(instance)
	switch {
	case user != nil && orgScoped:
		return s.scope.ScopeQuery(db, user), nil
	case !orgScoped:
		// Nothing to isolate: the model is global by construction. Under
		// RequireTenantScope that is treated as a declaration mistake.
		if s.requireTenant {
			return nil, ErrTenantScopeUnavailable
		}
		return db, nil
	default:
		// Org-scoped model, no user: this is the leak. Reading without auth is
		// allowed by default (public endpoints rely on it) but never silently
		// once the host asked for scoping.
		if s.requireTenant {
			return nil, ErrTenantScopeUnavailable
		}
		return db, nil
	}
}

// scopeRead scopes a List/Aggregate/Get read. Without RequireTenantScope it is
// exactly the host's ScopeQuery (unchanged legacy behaviour); with it, the read
// goes through scopeOrDeny so a model with no organization_id column, or no
// user on an org-scoped model, answers ErrTenantScopeUnavailable instead of
// running unscoped (or failing with a SQL error).
func (s *Service) scopeRead(db *gorm.DB, instance any, user modelbase.AuthUser) (*gorm.DB, error) {
	if s.requireTenant {
		return s.scopeOrDeny(db, instance, user)
	}
	return s.scope.ScopeQuery(db, user), nil
}

// checkPerm gates one model+action for one user.
//
// With no permission service wired the outcome is decided by the host's
// RequirePermissions choice: DENY when it opted into failing closed, ALLOW
// otherwise (the historical behaviour, kept so existing hosts that authorize
// in their handler layer do not break). New() warns loudly about the second
// case at construction.
func (s *Service) checkPerm(ctx context.Context, user modelbase.AuthUser, model, action string) error {
	// System-caller bypass: gated on the concrete unexported type, never on
	// role or any interface an external package could satisfy. See
	// NewSystemCaller's doc for the security contract — tenant scoping still
	// applies below via ScopeQuery(user), this only skips the perms gate.
	if _, ok := user.(systemPrincipal); ok {
		return nil
	}
	if s.perms == nil {
		if s.requirePerms {
			return ErrPermissionServiceMissing
		}
		return nil
	}
	return s.perms.Check(ctx, user, permission.Cap(model, action))
}

func mapToStruct(input map[string]any, target any) error {
	b, err := json.Marshal(input)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, target)
}

func toMap(v any) map[string]any {
	b, _ := json.Marshal(v)
	var m map[string]any
	_ = json.Unmarshal(b, &m)
	return m
}

func toMapSlice(slicePtr any) []map[string]any {
	v := reflect.ValueOf(slicePtr).Elem()
	result := make([]map[string]any, v.Len())
	for i := 0; i < v.Len(); i++ {
		result[i] = toMap(v.Index(i).Addr().Interface())
	}
	return result
}

// zeroFieldByJSONName sets the struct field of target whose json tag is name to
// its zero value (nil for a pointer column, which GORM writes as NULL).
func zeroFieldByJSONName(target any, name string) {
	v := reflect.ValueOf(target)
	if v.Kind() != reflect.Ptr || v.IsNil() {
		return
	}
	v = v.Elem()
	if v.Kind() != reflect.Struct {
		return
	}
	t := v.Type()
	for i := 0; i < t.NumField(); i++ {
		if strings.Split(t.Field(i).Tag.Get("json"), ",")[0] == name && v.Field(i).CanSet() {
			v.Field(i).Set(reflect.Zero(t.Field(i).Type))
			return
		}
	}
}

// stripUpdateDeny descarta del body de Update los campos que el cliente nunca
// debe fijar: id, organization_id y los que el host vede en UpdateDenyFields.
func (s *Service) stripUpdateDeny(model string, input map[string]any) {
	delete(input, "id")
	delete(input, "organization_id")
	for _, k := range s.updateDeny["*"] {
		delete(input, k)
	}
	for _, k := range s.updateDeny[model] {
		delete(input, k)
	}
}

// CanonicalModel maps a request slug to the canonical model key: the slug
// itself when it names a known model, else the model whose models[].aliases
// (RFC 0004) it matches, else the slug unchanged (so the caller reports its
// usual "model not found"). HTTP handlers call it once at the edge so every
// downstream permission check, audit row and event sees the canonical key.
func (s *Service) CanonicalModel(ctx context.Context, slug string) string {
	if s.slugAliases == nil {
		return slug
	}
	return modelalias.Canonical(slug, func(name string) bool {
		_, ok := s.lookupModel(ctx, name)
		return ok
	}, s.slugAliases)
}
