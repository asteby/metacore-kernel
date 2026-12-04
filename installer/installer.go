// Package installer orchestrates the full install/enable/disable/uninstall
// flow: validate manifest, create schema, run migrations, register lifecycle,
// emit events, and record the installation row. It is the single entry point
// host applications call — they never drive individual kernel steps directly.
//
// Trust model — supply chain security:
//
//	hub (offline Ed25519 key) signs published bundles
//	    ↓
//	kernel installer verifies the signature against PublicKeys before
//	running any addon code (manifest, migrations, lifecycle)
//	    ↓
//	addon executes inside the runtime sandbox (capabilities, schema scoping)
//
// PublicKeys is loaded by New() in priority order:
//
//  1. MARKETPLACE_PUBKEY (single key) or MARKETPLACE_PUBKEYS (comma-
//     separated, for rotation) — explicit operator pin. Customer-on-VPS
//     and air-gapped deployments that want a deterministic trust anchor
//     set this.
//  2. {MARKETPLACE_URL}/v1/marketplace/pubkey — fetched at construction
//     time when no env key is pinned. This is the central marketplace
//     trust anchor (Let's Encrypt-style: ONE hub-owned key counter-signs
//     every bundle, so consumers trust ONE key instead of the union of
//     every developer pubkey). MARKETPLACE_URL defaults to
//     https://hub.asteby.com so the SaaS path needs zero env config. See
//     central_trust.go for the fetch semantics.
//
// When PublicKeys ends up empty AND ALLOW_UNSIGNED_BUNDLES is not "true",
// Install() refuses to proceed — production deploys MUST resolve at least
// one trust anchor. The unsigned escape hatch exists for local development
// and self-hosted sideloading only.
//
// ops's services/addonbundle/signature.go performs an equivalent check
// before reaching the kernel; that path remains as defense-in-depth but is
// now redundant for the standard install flow. Direct kernel users (link,
// future apps) get the verification for free through this package.
package installer

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/Masterminds/semver/v3"
	"github.com/asteby/metacore-kernel/bundle"
	"github.com/asteby/metacore-kernel/cachecoherence"
	"github.com/asteby/metacore-kernel/capability"
	"github.com/asteby/metacore-kernel/database/staleplan"
	"github.com/asteby/metacore-kernel/dynamic"
	"github.com/asteby/metacore-kernel/i18n"
	"github.com/asteby/metacore-kernel/lifecycle"
	"github.com/asteby/metacore-kernel/manifest"
	"github.com/asteby/metacore-kernel/obs"
	"github.com/asteby/metacore-kernel/security"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Installation is the kernel's persisted record. Host apps may extend it.
type Installation struct {
	ID uuid.UUID `gorm:"type:uuid;primaryKey;default:gen_random_uuid()" json:"id"`
	// The composite unique index is named table-specifically (NOT the bare
	// "idx_org_addon") because Postgres index names are unique per schema: a
	// host that also owns an addon_installations/marketplace_installations table
	// with its own "idx_org_addon" would collide, and CREATE INDEX IF NOT EXISTS
	// / GORM's HasIndex both match by NAME — so the index here would silently
	// never get created, breaking the ON CONFLICT upsert with 42P10.
	OrganizationID uuid.UUID `gorm:"type:uuid;not null;uniqueIndex:uq_metacore_installations_org_addon" json:"organization_id"`
	AddonKey       string    `gorm:"size:100;not null;uniqueIndex:uq_metacore_installations_org_addon" json:"addon_key"`
	Version        string    `gorm:"size:40;not null" json:"version"`
	Status         string    `gorm:"size:20;not null;default:'enabled'" json:"status"`
	Source         string    `gorm:"size:20;not null" json:"source"` // compiled | bundle | federated
	SecretHash     string    `gorm:"size:128" json:"-"`              // hash of install-time secret
	// SecretEnc stores the per-installation HMAC secret encrypted with the
	// host's master key (AES-256-GCM, base64). Only populated when the
	// Installer is constructed with a MasterKey. Hosts with a KMS can ignore
	// this and supply their own SecretResolver.
	SecretEnc string         `gorm:"size:512;column:secret_enc" json:"-"`
	Settings  map[string]any `gorm:"serializer:json;type:jsonb" json:"settings"`
	// ManifestHash is the SHA-256 of the manifest as it landed on disk. The
	// installer recomputes it on every Install and compares against the
	// previous value to drive ManifestChangeBroadcaster hot-swap signals so
	// the frontend can invalidate its metadata-cache without polling. Empty
	// on legacy rows that pre-date this column — they are auto-populated on
	// the first reinstall.
	ManifestHash string     `gorm:"size:80;column:manifest_hash" json:"manifest_hash,omitempty"`
	InstalledAt  time.Time  `gorm:"autoCreateTime" json:"installed_at"`
	EnabledAt    *time.Time `json:"enabled_at,omitempty"`
	DisabledAt   *time.Time `json:"disabled_at,omitempty"`
}

func (Installation) TableName() string { return "metacore_installations" }

// IsInstalled reports whether the org has a live installation row for the addon
// in the installer's authoritative table (metacore_installations). This is the
// single source of truth for "is this addon installed?" — the marketplace
// bookkeeping table (marketplace_installations) is only a projection that is
// populated on the marketplace install path, so it can be missing for addons
// installed by other flows (e.g. bundle-sync).
func (i *Installer) IsInstalled(orgID uuid.UUID, addonKey string) (bool, error) {
	var count int64
	if err := i.DB.Model(&Installation{}).
		Where("organization_id = ? AND addon_key = ?", orgID, addonKey).
		Count(&count).Error; err != nil {
		return false, err
	}
	return count > 0, nil
}

// InstalledSet loads every addon key installed for the org in one query and
// returns a predicate over it. It is the resolver for declarative contribution
// conditions (manifest.ConditionDef / v3 `condition.addon_installed`): building
// a sidebar or filtering actions asks about many keys, and one query beats one
// round-trip per question. The snapshot is taken at call time — callers rebuild
// it per request, not per process.
func (i *Installer) InstalledSet(orgID uuid.UUID) (func(addonKey string) bool, error) {
	var keys []string
	if err := i.DB.Model(&Installation{}).
		Where("organization_id = ?", orgID).
		Pluck("addon_key", &keys).Error; err != nil {
		return nil, err
	}
	set := make(map[string]struct{}, len(keys))
	for _, k := range keys {
		set[k] = struct{}{}
	}
	return func(addonKey string) bool {
		_, ok := set[addonKey]
		return ok
	}, nil
}

// installationOrgAddonIndex is the table-specific name of the composite unique
// index. It MUST stay in sync with the struct tag above. It is deliberately not
// the bare "idx_org_addon": that name is commonly used by host-owned tables
// (e.g. ops' addon_installations) and Postgres index names are unique per
// schema, so a generic name silently no-ops here (IF NOT EXISTS / HasIndex match
// by name) and leaves the ON CONFLICT upsert without its constraint → 42P10.
const installationOrgAddonIndex = "uq_metacore_installations_org_addon"

// ensureInstallationUniqueIndex idempotently creates the composite unique index
// over (organization_id, addon_key) that Install's ON CONFLICT upsert targets.
// It does NOT rely on GORM's AutoMigrate index reconciliation, which has been
// observed to leave a pre-existing table (created by an older kernel) without
// this index — making the upsert fail with Postgres 42P10. The index columns
// (not its name) are what ON CONFLICT matches, so any unique index over exactly
// these two columns satisfies the clause. Table name and columns are trusted
// literals — no injection surface.
// EnsureSchema creates or upgrades metacore_installations: the table, the
// composite unique index the idempotent upsert needs, and the best-effort
// last_error column. Hosts call it ONCE at boot, before serving installs
// (host.New does; hosts that build an Installer themselves call it). Running this DDL lazily during the first Install
// instead breaks hosts that use prepared statements (gorm PrepareStmt): every
// pooled connection keeps a plan prepared against the old row shape and fails
// with "cached plan must not change result type" until a restart.
func EnsureSchema(db *gorm.DB) error {
	if err := db.AutoMigrate(&Installation{}); err != nil {
		return err
	}
	if err := ensureInstallationUniqueIndex(db); err != nil {
		return fmt.Errorf("ensure installation unique index: %w", err)
	}
	ensureLastErrorColumn(db)
	return nil
}

func ensureInstallationUniqueIndex(db *gorm.DB) error {
	tbl := (Installation{}).TableName()
	switch db.Dialector.Name() {
	case "postgres", "sqlite", "sqlite3":
		return db.Exec(fmt.Sprintf(
			"CREATE UNIQUE INDEX IF NOT EXISTS %s ON %s (organization_id, addon_key)",
			installationOrgAddonIndex, tbl)).Error
	default:
		// Dialects without a portable CREATE INDEX IF NOT EXISTS (e.g. MySQL):
		// fall back to GORM's migrator, which builds the index from the struct
		// tag when absent.
		m := db.Migrator()
		if m.HasIndex(&Installation{}, installationOrgAddonIndex) {
			return nil
		}
		return m.CreateIndex(&Installation{}, installationOrgAddonIndex)
	}
}

// checkHostCapabilities refuses a manifest needing a host capability this
// installer's host does not implement. No-op when HostCapabilities is nil.
func (i *Installer) checkHostCapabilities(m *manifest.Manifest) error {
	if i.HostCapabilities == nil {
		return nil
	}
	return m.CheckHostCapabilities(i.HostCapabilities)
}

// Installer wires the collaborators the kernel needs.
type Installer struct {
	DB *gorm.DB
	// schemaDB is configured only through WithSchemaDB; nil preserves legacy.
	schemaDB *gorm.DB
	// RowLockHook, when set, is called by Upgrade at the start of its final
	// short transaction (the one that re-reads the installation row FOR UPDATE
	// and commits version / manifest_hash / merged settings), BEFORE the row is
	// locked. A host that serialises installation settings with its own lock
	// (e.g. a per-organisation pg_advisory_xact_lock) takes it here on tx so
	// the order is always host lock -> row lock. `existing` is the row as
	// loaded at the start of Upgrade (identity fields only are reliable). The
	// hook must not call external services; returning an error aborts the
	// commit. It runs on every dialect, sqlite included (where the row lock
	// below is a no-op), and must not write to the installation row. Optional: nil keeps the previous behaviour. See WithRowLockHook.
	RowLockHook   func(tx *gorm.DB, existing *Installation) error
	KernelVersion string
	// ContractRegistry, when set, returns the registry of declared capability
	// contracts of an organization (or installation: the host decides the
	// scope). Install and Upgrade record the addon's contracts[] in it AFTER the
	// change is committed; the host rehydrates it at boot with
	// Registry.Rehydrate(InstalledContracts(org)). nil = no registry wiring
	// (the pre-existing behaviour). Registering never fails an install.
	ContractRegistry func(orgID uuid.UUID) *capability.Registry
	// RuntimeVersion is the host's metacore-kernel release (default
	// manifest.HostRuntimeVersion()). An addon whose compatibility.requires
	// "metacore-kernel" range it does not satisfy is refused on install and
	// upgrade (manifest.CheckRuntime).
	RuntimeVersion string
	// EnforceAddonRequires sets how unmet peer-addon requires
	// (compatibility.requires naming another addon) are treated on install,
	// upgrade and uninstall: RequiresOff, RequiresWarn (default when empty:
	// logs "installer.requires_unmet" and proceeds) or RequiresEnforce (typed
	// errors ErrMissingDependency / ErrIncompatibleVersion / ErrHasDependents).
	// Hosts read it from config with ParseRequiresMode.
	EnforceAddonRequires RequiresMode
	// HostCapabilities, when non-nil, is the set of named capabilities this
	// host implements (e.g. "wasm-runtime", "ui.pages", "ui.views.map"). An
	// addon that requires one it lacks — declared in host_capabilities or
	// implied by its UI (manifest.RequiredHostCapabilities) — is refused on
	// install and upgrade. Nil skips the check (the pre-existing behaviour).
	HostCapabilities []string
	Lifecycles       *lifecycle.Registry
	Interceptors     *lifecycle.InterceptorRegistry

	// HookRunner reads manifest.LifecycleHooks at install/enable/disable/
	// uninstall and dispatches each declared HookDef through its registered
	// HookDispatchers. Optional: a nil runner skips lifecycle-event hook
	// dispatch entirely (the pre-implementation behaviour). When set, hosts
	// register dispatchers for "wasm" and "webhook" before calling Install.
	HookRunner *lifecycle.HookRunner

	// DynamicHooks is the dynamic.HookRegistry the installer projects
	// manifest CRUD hooks into. Optional: when nil the installer skips the
	// CRUD plane wiring. Hosts wiring both fields get full lifecycle +
	// CRUD coverage; hosts that only want lifecycle (install/enable/...)
	// can leave DynamicHooks nil.
	DynamicHooks *dynamic.HookRegistry

	// FrontendBasePath, when non-empty, is the on-disk root under which
	// federation artifacts shipped inside a bundle are materialized by
	// Install() — see WriteFrontend. Hosts that do not serve addon frontends
	// from disk (e.g. CDN-only deployments) leave this empty.
	FrontendBasePath string

	// MasterKey (32 bytes) enables at-rest encryption of per-installation
	// HMAC secrets into Installation.SecretEnc. When nil the kernel never
	// persists the cleartext secret — callers must build their own
	// SecretResolver (e.g. backed by a KMS).
	MasterKey []byte

	// PublicKeys are the Ed25519 keys trusted to have signed published
	// bundles. Multiple keys support marketplace key rotation: a bundle is
	// accepted if it verifies under ANY of them. New() populates this from
	// (in priority order):
	//
	//   1. MARKETPLACE_PUBKEY / MARKETPLACE_PUBKEYS env (explicit pins).
	//   2. The central marketplace pubkey fetched from
	//      {MARKETPLACE_URL}/v1/marketplace/pubkey when no env key is set.
	//      MARKETPLACE_URL defaults to https://hub.asteby.com.
	//
	// When empty AND AllowUnsigned is false, Install() refuses every bundle
	// — fail-closed is the kernel default. Set AllowUnsigned (env
	// ALLOW_UNSIGNED_BUNDLES=true) only in local dev / self-hosted sideloads.
	//
	// Hosts that need to add a key at runtime (rotation without restart)
	// call AppendTrustedPubKey on the live Installer.
	PublicKeys []ed25519.PublicKey

	// AllowUnsigned opts out of signature verification entirely. Tied to the
	// ALLOW_UNSIGNED_BUNDLES env var by New(). DO NOT enable in production.
	AllowUnsigned bool

	// schemaApplier runs the dynamic schema / migration steps an Upgrade
	// performs (EnsureSchema → Apply → CreateTable/SyncSchema). Production
	// hosts leave this nil and the real Postgres-backed helpers fire. Tests
	// (sqlite-only) inject a stub to assert the Upgrade fire-site without a
	// real Postgres instance. Unexported on purpose — the field is an
	// implementation detail of the test harness, not a public extension
	// point.
	schemaApplier schemaApplier

	// Broadcaster is invoked after a successful Install whenever the
	// computed manifest hash differs from what was previously persisted (or
	// when there is no previous record — the first install also fires an
	// event with OldHash=""). Defaults to NoopBroadcaster so hosts that do
	// not surface a real-time channel keep working unchanged.
	//
	// Wired via WithBroadcaster (Law 2 — opinionated default, pluggable
	// escape hatch). The installer never imports kernel/ws directly; the
	// host glue in bridge/installer_broadcaster.go is what closes the loop.
	Broadcaster ManifestChangeBroadcaster

	// CompiledHandlers is the optional host registry the installer cross-checks
	// declared `handler.type=compiled` symbols against at Install/Upgrade time
	// (S7 bootstrap validation). When set, an addon that references a compiled
	// handler the host has not registered fails the install with a clear error
	// instead of installing and then 403-ing on first dispatch. When nil
	// (default) the installer downgrades to a logged warning per declared
	// compiled handler, so hosts that have not adopted the registry keep
	// working unchanged. Wired via WithCompiledHandlers. See compiled_handlers.go.
	CompiledHandlers CompiledHandlerRegistry

	// BackendRuntime materialises an addon's in-process backend (today: WASM)
	// after the database state has been persisted. Defaults to a no-op so
	// hosts that don't run in-process backends (CLI tools, schema-only smoke
	// tests) keep working unchanged. Hosts that do run WASM wire an adapter
	// over host.LoadWASMFromBundle via WithBackendRuntime. See
	// backend_runtime.go for the contract.
	BackendRuntime BackendRuntimeLoader

	// NativeRuntime supervises manifest.runtime.native_service. Unlike the
	// optional WASM loader, its default fails closed so an installation cannot
	// claim enabled while its required sidecar is absent.
	NativeRuntime NativeServiceRuntime

	// MigrationSchema, when set, returns the schema the host serves an
	// addon's model tables from (ops: "public", where it materialises every
	// declared model). Install/Upgrade then run each pending migration with
	// that schema first in the search_path — as long as the addon's model
	// tables already exist there — so bare table names hit the live tables
	// and not the empty addon_<key> twins. nil (default) keeps
	// `addon_<key>, public`. Wired via WithMigrationSchema; see
	// dynamic.ApplyOptions.
	MigrationSchema func(addonKey string) string

	// MaterializeModels, when set, is called on Install and Upgrade right
	// before the addon's SQL migrations run, so a host that serves the model
	// tables from a schema other than `addon_<key>` (ops: `public`, with its
	// own table shape) creates them there FIRST. Without it, on a fresh tenant
	// the migrations find no `public.<table>` (migrationSearchPath only
	// prioritises the host schema once one of the addon's tables exists there):
	// pos@011 fails 42P01, customers@024 / products@007 42703, and a trigger
	// migration (inventory@019, kardex) attaches to the empty addon_<key> twin.
	// Must be idempotent (CREATE IF NOT EXISTS + additive sync). An error
	// aborts the install. Wired via WithModelMaterializer.
	MaterializeModels func(db *gorm.DB, m manifest.Manifest) error

	// ModelTarget, when set, locates the model an extension table (v3
	// Model.extends) points at, so install emits the 1:1 FOREIGN KEY (id →
	// target.id, ON DELETE CASCADE) and refuses a target whose addon does not
	// accept extensions. Nil = extension tables without a physical FK. Wired
	// via WithModelTarget.
	ModelTarget dynamic.ModelTargetResolver

	// DataOwnerColumn, when true, makes install/upgrade add the managed data_owner_id column (+ index organization_id,
	// data_owner_id) to every tenant-class model table (dynamic.OwnerScoper; see dynamic/owner_scope.go). It is the host's
	// opt-in, the same decision as dynamic.Config.EnableOwnerScope: false (default) leaves the schema exactly as before. The
	// column is nullable with no default (catalog-only on PostgreSQL 11+); on populated tables the index is built
	// CONCURRENTLY when no transaction is open. Wired via WithDataOwnerColumn.
	DataOwnerColumn bool

	// Revocations, when set, makes Install/Upgrade/Enable refuse revoked
	// addon versions and enables CheckRevocations. See revocations.go.
	Revocations RevocationSource
	// RevocationsFailOpenWhenUnknown lets Install/Upgrade proceed when no
	// verified revocation list has ever been obtained. Default false: fail closed.
	RevocationsFailOpenWhenUnknown bool

	// Coherence is the registry bumped after every install / upgrade / enable
	// / disable / uninstall. Nil = cachecoherence.Default, which is what every
	// kernel cache registers with.
	Coherence *cachecoherence.Registry

	// StrictBackendExports makes Install/Upgrade fail when, even after one
	// automatic reload, the loaded module lacks exports the manifest declares.
	// Default false: the mismatch is logged, counted (wasm_export_drift_total)
	// and left to the operator, which is what installs did before the check
	// existed.
	StrictBackendExports bool

	// installFailpoint is a test seam: called after each Install step with the
	// step name; a non-nil return aborts the install at that point so the
	// compensation of every step can be exercised.
	installFailpoint func(step string) error
	// rollbackObserver (test seam) receives the compensation names run by a
	// failed Install, in execution order.
	rollbackObserver func(undone []string)
}

// WithModelMaterializer declares how the host creates the addon's model tables
// in the schema it serves them from, before the addon's migrations run (see the
// MaterializeModels field). Returns the receiver so it chains on construction.
func (i *Installer) WithModelMaterializer(fn func(db *gorm.DB, m manifest.Manifest) error) *Installer {
	i.MaterializeModels = fn
	return i
}

// WithDataOwnerColumn opts the installer into the managed data_owner_id column (see the DataOwnerColumn field). Returns the
// receiver so it chains on construction.
func (i *Installer) WithDataOwnerColumn(on bool) *Installer {
	i.DataOwnerColumn = on
	return i
}

// WithModelTarget declares how the host locates a model another addon's
// extension table points at (see the ModelTarget field). Returns the receiver
// so it chains on construction.
func (i *Installer) WithModelTarget(fn dynamic.ModelTargetResolver) *Installer {
	i.ModelTarget = fn
	return i
}

// WithMigrationSchema declares where the host keeps each addon's model tables
// so addon migrations resolve bare table names there first (see the
// MigrationSchema field). Returns the receiver so it chains on construction.
func (i *Installer) WithMigrationSchema(fn func(addonKey string) string) *Installer {
	i.MigrationSchema = fn
	return i
}

// materializeUniqueRules backs every `unique` rule of the manifest with its
// partial UNIQUE index where the table holds no duplicates
// (dynamic.MaterializeUniqueRules). Never fails the install/upgrade: a table
// with duplicates keeps the rule enforced by the application check and the
// duplicates are logged; the host's report endpoint lists them and retries.
// Tables are looked up where the host serves them (MigrationSchema), falling
// back to the addon's own schema.
func (i *Installer) materializeUniqueRules(ctx context.Context, orgID uuid.UUID, iso dynamic.Isolation, m manifest.Manifest) {
	schema := dynamic.SchemaName(m.Key, orgID, iso)
	if i.MigrationSchema != nil {
		if s := i.MigrationSchema(m.Key); s != "" {
			schema = s
		}
	}
	for _, def := range m.ModelDefinitions {
		if len(def.Rules) == 0 || def.TableName == "" {
			continue
		}
		for _, st := range dynamic.MaterializeUniqueRules(ctx, i.schemaConnection(), schema+"."+def.TableName, def.Rules) {
			slog.Info("installer.unique_rule", "addon", m.Key, "table", def.TableName, "rule", st.ErrorKey,
				"index", st.Index, "enforcement", st.Enforcement, "duplicate_groups", st.BlockedGroups, "error", st.Error)
		}
	}
}

// migrationOptions builds the dynamic.ApplyOptions for a bundle's migrations.
func migrationOptions(fn func(addonKey string) string, m manifest.Manifest) dynamic.ApplyOptions {
	if fn == nil {
		return dynamic.ApplyOptions{}
	}
	tables := make([]string, 0, len(m.ModelDefinitions))
	for _, def := range m.ModelDefinitions {
		if def.TableName != "" {
			tables = append(tables, def.TableName)
		}
	}
	return dynamic.ApplyOptions{PrimarySchema: fn(m.Key), ModelTables: tables}
}

// ErrSignatureRequired is returned by Install when the host has not configured
// any trusted public keys and ALLOW_UNSIGNED_BUNDLES is not set. Misconfigured
// production deploys hit this on every install attempt.
var ErrSignatureRequired = errors.New("installer: signature verification is required (set MARKETPLACE_URL to a reachable hub, or MARKETPLACE_PUBKEY explicitly, or — for dev — ALLOW_UNSIGNED_BUNDLES=true)")

// ErrNotInstalled is returned by Upgrade when the (orgID, addonKey) pair has
// no row in metacore_installations. Hosts surface it as "install first" guidance.
var ErrNotInstalled = errors.New("installer: addon is not installed for this organization")

// ErrCannotDowngrade is returned by Upgrade when newBundle.Manifest.Version
// sorts strictly lower than the currently-installed version. Downgrades are
// refused by default because rolled-back migrations are an addon-author
// concern, not a kernel responsibility — the kernel cannot safely "undo" a
// schema migration that the new (older) manifest no longer ships. Hosts that
// need downgrade semantics (e.g. rollback after a bad release) Uninstall +
// Install at their own risk.
var ErrCannotDowngrade = errors.New("installer: cannot downgrade addon (new version is older than installed version)")

// ErrSameVersionUpgrade is returned by Upgrade when newBundle.Manifest.Version
// equals the currently-installed version. Re-installing the same version is
// a no-op upgrade and the caller almost certainly meant Install (which is
// idempotent for unchanged manifests) or a forced reinstall.
var ErrSameVersionUpgrade = errors.New("installer: upgrade target version matches installed version (use Install for reinstall)")

// New returns a ready-to-use installer with initialized registries.
//
// The installer reads two env vars at construction time so that hosts (ops,
// link, future apps) get signature enforcement automatically:
//
//	MARKETPLACE_PUBKEY     — single hex Ed25519 public key (32 bytes / 64 hex)
//	MARKETPLACE_PUBKEYS    — comma-separated list of hex keys (for rotation)
//	ALLOW_UNSIGNED_BUNDLES — "true" to skip verification (dev / sideload only)
//
// If the env vars contain malformed hex, New logs a noisy nil-key result and
// returns the installer with PublicKeys empty; Install() will then refuse
// every bundle until the operator fixes the configuration. We deliberately
// do NOT panic — failing-closed at install time is observable in the audit
// trail; panicking at boot can mask the cause.
func New(db *gorm.DB, kernelVersion string) *Installer {
	pubs, _ := loadTrustedKeysFromEnv()
	allowUnsigned := envFlag("ALLOW_UNSIGNED_BUNDLES")
	if allowUnsigned && isProductionEnv() && !envFlag("ALLOW_UNSIGNED_BUNDLES_IN_PRODUCTION") {
		slog.Warn("installer.allow_unsigned_ignored_in_production",
			"hint", "ALLOW_UNSIGNED_BUNDLES se ignora en produccion (APP_ENV/GO_ENV/ENV/ENVIRONMENT=production); se exige firma. Para forzarlo: ALLOW_UNSIGNED_BUNDLES_IN_PRODUCTION=true")
		allowUnsigned = false
	}
	// Central trust anchor: when no key is pinned via env we try to fetch
	// the hub's marketplace pubkey at boot. Best-effort + logged — see
	// central_trust.go for the contract. Skipped when the operator has
	// explicitly opted into ALLOW_UNSIGNED_BUNDLES and pinned no key: the
	// fetch would otherwise silently populate PublicKeys and defeat the
	// escape hatch (verifySignature only honours AllowUnsigned when
	// PublicKeys is empty — see signature_gate_test.go).
	pubs = loadCentralPubKeyIfNeeded(pubs, allowUnsigned)
	// The installer's own writes (and every migration it runs) go through db:
	// make sure a stale prepared plan is retried once instead of failing every
	// later query (no-op for non-Postgres and when already installed).
	if err := staleplan.Install(db); err != nil {
		slog.Warn("installer.staleplan_install_failed", "err", err.Error())
	}
	return &Installer{
		DB:             db,
		KernelVersion:  kernelVersion,
		RuntimeVersion: manifest.HostRuntimeVersion(),
		Lifecycles:     lifecycle.NewRegistry(),
		Interceptors:   lifecycle.NewInterceptorRegistry(),
		PublicKeys:     pubs,
		AllowUnsigned:  allowUnsigned,
		Broadcaster:    NoopBroadcaster{},
		BackendRuntime: NoopBackendRuntimeLoader{},
		NativeRuntime:  UnsupportedNativeServiceRuntime{},
	}
}

// WithNativeRuntime installs the host adapter for supervised native services.
// Passing nil restores the fail-closed unsupported adapter.
func (i *Installer) WithNativeRuntime(r NativeServiceRuntime) *Installer {
	if r == nil {
		i.NativeRuntime = UnsupportedNativeServiceRuntime{}
		return i
	}
	i.NativeRuntime = r
	return i
}

// WithBackendRuntime swaps the installer's backend runtime loader and
// returns the receiver so callers can chain it on construction:
//
//	inst := installer.New(db, "2.0.0").
//	    WithBackendRuntime(bridge.NewWASMBackendLoader(hostApp))
//
// Passing nil reverts to NoopBackendRuntimeLoader so a host can opt out
// at runtime without panicking the install flow. The default zero-value
// installer also keeps working — Install / Upgrade only invoke the
// loader when manifest.Backend.Runtime selects an in-process runtime.
func (i *Installer) WithBackendRuntime(l BackendRuntimeLoader) *Installer {
	if l == nil {
		i.BackendRuntime = NoopBackendRuntimeLoader{}
		return i
	}
	i.BackendRuntime = l
	return i
}

// WithBroadcaster swaps the installer's manifest-change broadcaster and
// returns the receiver so callers can chain it on construction:
//
//	inst := installer.New(db, "2.0.0").
//	    WithBroadcaster(bridge.NewWSManifestBroadcaster(hub))
//
// Passing nil reverts to NoopBroadcaster so a host can opt out at runtime
// without panicking the install flow.
func (i *Installer) WithBroadcaster(b ManifestChangeBroadcaster) *Installer {
	if b == nil {
		i.Broadcaster = NoopBroadcaster{}
		return i
	}
	i.Broadcaster = b
	return i
}

// WithRowLockHook sets Installer.RowLockHook (see its docs): a callback run
// inside Upgrade's final transaction before the installation row is locked,
// so the host can acquire its own lock first. Passing nil removes it.
func (i *Installer) WithRowLockHook(fn func(tx *gorm.DB, existing *Installation) error) *Installer {
	i.RowLockHook = fn
	return i
}

// WithCompiledHandlers wires the host's compiled-handler registry so the
// installer hard-validates declared `handler.type=compiled` symbols at install
// time (S7). Passing nil disables the gate (the installer falls back to a
// logged warning per declared compiled handler). Returns the receiver so it
// chains on construction:
//
//	inst := installer.New(db, "2.0.0").
//	    WithCompiledHandlers(installer.CompiledHandlerRegistryFunc(ops.HasCompiledHandler))
func (i *Installer) WithCompiledHandlers(r CompiledHandlerRegistry) *Installer {
	i.CompiledHandlers = r
	return i
}

// loadTrustedKeysFromEnv reads MARKETPLACE_PUBKEYS first (the rotation-
// friendly form), then falls back to MARKETPLACE_PUBKEY. Both can be set
// simultaneously; entries are concatenated and de-duplication is left to
// the caller (ed25519.Verify on a duplicate just runs twice — harmless).
func loadTrustedKeysFromEnv() ([]ed25519.PublicKey, error) {
	var out []ed25519.PublicKey
	if csv := strings.TrimSpace(os.Getenv("MARKETPLACE_PUBKEYS")); csv != "" {
		k, err := security.ParseHexPublicKeys(csv)
		if err != nil {
			return nil, err
		}
		out = append(out, k...)
	}
	if single := strings.TrimSpace(os.Getenv("MARKETPLACE_PUBKEY")); single != "" {
		k, err := security.ParseHexPublicKeys(single)
		if err != nil {
			return nil, err
		}
		out = append(out, k...)
	}
	return out, nil
}

// isProductionEnv detecta un despliegue de produccion por las variables de
// entorno habituales.
func isProductionEnv() bool {
	for _, k := range []string{"APP_ENV", "GO_ENV", "ENV", "ENVIRONMENT"} {
		switch strings.ToLower(strings.TrimSpace(os.Getenv(k))) {
		case "production", "prod":
			return true
		}
	}
	return false
}

func envFlag(name string) bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(name))) {
	case "true", "1", "yes":
		return true
	}
	return false
}

// Install applies a bundle to the given organization. It:
//  1. validates the manifest
//  2. creates the addon schema and runs migrations
//  3. creates tables from model_definitions (idempotent)
//  4. registers a declarative lifecycle (if no compiled one was pre-registered)
//  5. writes the metacore_installations row with a new per-install secret
//  6. broadcasts a ManifestChangeEvent when the manifest hash changes
//     (first install too — OldHash is empty in that case) so frontends can
//     drop their metadata-cache without polling. Broadcaster errors are
//     logged and do NOT roll back the install.
//
// Returns the per-installation secret (caller shares only with the addon).
func (i *Installer) Install(orgID uuid.UUID, b *bundle.Bundle) (inst *Installation, secret []byte, err error) {
	if err := i.validateSchemaConnection(context.Background()); err != nil {
		return nil, nil, err
	}
	// Whatever happened, migrations or lifecycle hooks may have touched the
	// schema and the registries: flush every derived cache (see
	// cachecoherence) so nothing keeps serving the world before this install.
	// The success path bumps just before it announces the change (announce);
	// this covers the failed one.
	defer func() {
		if b != nil && err != nil {
			i.coherenceBump("addon.install.failed", orgID, b.Manifest.Key)
		}
	}()
	if err := i.verifySignature(b); err != nil {
		return nil, nil, err
	}
	if err := i.checkNotRevoked(context.Background(), b.Manifest.Key, b.Manifest.Version, true); err != nil {
		return nil, nil, err
	}
	warnings, err := b.Manifest.ValidateAdvisory(i.KernelVersion)
	if err != nil {
		return nil, nil, err
	}
	if err := b.Manifest.CheckRuntime(i.RuntimeVersion); err != nil {
		return nil, nil, err
	}
	if err := i.checkHostCapabilities(&b.Manifest); err != nil {
		return nil, nil, err
	}
	for _, w := range warnings {
		slog.Warn("manifest.advisory",
			"addon", b.Manifest.Key,
			"version", b.Manifest.Version,
			"warning", w)
	}
	// S7 bootstrap gate: every declared compiled handler must resolve against
	// the host registry (when wired) BEFORE any DB/schema state is created, so
	// a missing implementation fails the install fast instead of leaking into a
	// runtime 403. A nil registry downgrades this to a logged warning inside
	// validateCompiledHandlers.
	if err := validateCompiledHandlers(b, i.CompiledHandlers); err != nil {
		return nil, nil, err
	}
	if err := i.schemaConnection().AutoMigrate(&Installation{}); err != nil {
		return nil, nil, err
	}
	// Self-heal the composite unique index the upsert below depends on. GORM's
	// AutoMigrate does NOT reliably add a multi-column `uniqueIndex` to a table
	// that already exists (observed on prod: metacore_installations carried only
	// its primary key). The idempotent persist further down uses ON CONFLICT
	// (organization_id, addon_key), and Postgres rejects that with 42P10 ("no
	// unique or exclusion constraint matching the ON CONFLICT specification")
	// unless a unique index over exactly those columns exists. Ensure it
	// explicitly so the installer is correct regardless of how — or by which
	// kernel version — the table was first created.
	if err := ensureInstallationUniqueIndex(i.schemaConnection()); err != nil {
		return nil, nil, fmt.Errorf("ensure installation unique index: %w", err)
	}
	ensureLastErrorColumn(i.schemaConnection())
	// Peer-requires gate: after the installations table is guaranteed to exist
	// (a fresh database has none before AutoMigrate) and before any side effect.
	if err := i.checkRequires("install", orgID, b.Manifest); err != nil {
		return nil, nil, err
	}
	t := i.beginInstallTxn(orgID, b)
	inst, secret, err = i.installSteps(orgID, b, t)
	if err != nil {
		if rbErr := t.rollback(err); rbErr != nil {
			err = fmt.Errorf("%w (compensation incomplete: %v)", err, rbErr)
		}
		return nil, nil, err
	}
	t.commit()
	// Only after the install is committed: a failed or rolled-back install never
	// leaves its contract keys registered.
	i.registerDeclaredContracts(orgID, &b.Manifest)
	return inst, secret, nil
}

// installSteps is the body of Install. Every side-effecting step registers its
// compensation on t (see compensation.go) and passes through t.check so tests
// can inject a failure after it.
func (i *Installer) installSteps(orgID uuid.UUID, b *bundle.Bundle, t *installTxn) (*Installation, []byte, error) {
	// Snapshot the previous manifest hash BEFORE we run the rest of Install
	// so a post-persist comparison can distinguish "fresh install"
	// (OldHash="") from "hash unchanged" from "hot-swap".
	prevHash, _ := loadPrevManifestHash(i.DB, orgID, b.Manifest.Key)
	newHash := manifestHashFromBundle(b)
	iso := dynamic.ParseIsolation(b.Manifest.TenantIsolation)
	if err := dynamic.EnsureSchema(i.schemaConnection(), b.Manifest.Key, orgID, iso); err != nil {
		return nil, nil, err
	}
	if err := t.check("schema"); err != nil {
		return nil, nil, err
	}
	// Materialise the model_definitions tables (the manifest is the schema
	// source of truth) BEFORE running the SQL migrations. An additive migration
	// that ALTERs a model table must find it already present; running migrations
	// first (the old order) broke installs whose 00N migration altered a table
	// the migrations themselves didn't (re)create — e.g. addon-pos 002 ALTERing
	// addon_pos.pos_sessions, addon-inventory 002 ALTERing fulfillments. With
	// metadata-driven creation first, every ALTER lands on an existing table and
	// the migrations are pure additive alignment on top.
	for _, def := range b.Manifest.ModelDefinitions {
		if err := dynamic.CreateTableWithOptions(i.schemaConnection(), b.Manifest.Key, orgID, iso, def, dynamic.TableOptions{ResolveModelTarget: i.ModelTarget, DataOwnerColumn: i.DataOwnerColumn}); err != nil {
			return nil, nil, err
		}
		if err := dynamic.SyncSchema(i.schemaConnection(), b.Manifest.Key, orgID, iso, def); err != nil {
			return nil, nil, err
		}
	}
	if i.MaterializeModels != nil {
		if err := i.MaterializeModels(i.schemaConnection(), b.Manifest); err != nil {
			return nil, nil, fmt.Errorf("materialize models: %w", err)
		}
	}
	if err := t.check("models"); err != nil {
		return nil, nil, err
	}
	if err := ensureAuditInPrimarySchema(i.schemaConnection(), i.MigrationSchema, b.Manifest, orgID, iso, i.DataOwnerColumn); err != nil {
		return nil, nil, err
	}
	if err := dynamic.ApplyWithOptions(i.schemaConnection(), b.Manifest.Key, orgID, iso, b.Migrations, migrationOptions(i.MigrationSchema, b.Manifest)); err != nil {
		return nil, nil, err
	}
	i.materializeUniqueRules(context.Background(), orgID, iso, b.Manifest)
	if err := t.check("migrations"); err != nil {
		return nil, nil, err
	}
	// Install doubles as the marketplace "Actualizar" (upgrade) path — the
	// embed re-runs Install with the NEW bundle rather than calling Upgrade.
	// Refresh the in-memory lifecycle so its Manifest().Version reflects the
	// new bundle: this registry is the SINGLE source the host's
	// /metacore/manifests endpoint reports installed versions from, and a stale
	// entry here is exactly what left the marketplace "Actualización disponible"
	// badge stuck on the old version after an upgrade (addon_manifests + the
	// host registries updated, but this lifecycle didn't).
	refreshDeclarativeLifecycle(i.Lifecycles, b.Manifest)
	t.add("lifecycle_registry", func() error {
		if t.prevOK {
			i.Lifecycles.Register(b.Manifest.Key, t.prevLC)
		} else {
			i.Lifecycles.Unregister(b.Manifest.Key)
		}
		return nil
	})
	lc, _ := i.Lifecycles.Get(b.Manifest.Key)
	if err := lc.OnInstall(i.DB, orgID); err != nil {
		return nil, nil, fmt.Errorf("OnInstall: %w", err)
	}
	if err := t.check("lifecycle_install"); err != nil {
		return nil, nil, err
	}
	if err := i.runLifecycleHooks(context.Background(), b.Manifest, orgID, lifecycle.HookEventInstall); err != nil {
		return nil, nil, fmt.Errorf("lifecycle hook install: %w", err)
	}
	if err := lc.OnEnable(i.DB, orgID); err != nil {
		return nil, nil, fmt.Errorf("OnEnable: %w", err)
	}
	if t.fresh {
		t.add("lifecycle_enable", func() error {
			if err := lc.OnDisable(i.DB, orgID); err != nil {
				return err
			}
			return i.runLifecycleHooks(context.Background(), b.Manifest, orgID, lifecycle.HookEventDisable)
		})
	}
	if err := i.runLifecycleHooks(context.Background(), b.Manifest, orgID, lifecycle.HookEventEnable); err != nil {
		return nil, nil, fmt.Errorf("lifecycle hook enable: %w", err)
	}
	if err := t.check("lifecycle_enable"); err != nil {
		return nil, nil, err
	}
	// Wire the manifest's CRUD hooks (before_*/after_*) into the dynamic
	// engine's HookRegistry. Idempotent — the registry first removes any
	// previous registration for this addon before re-adding the new shape,
	// so reinstalls don't double-fire.
	if i.DynamicHooks != nil {
		t.add("hooks", func() error {
			restoreHooks(i, b.Manifest.Key, t.prevLC, t.prevOK)
			return nil
		})
	}
	if i.DynamicHooks != nil && i.HookRunner != nil {
		i.DynamicHooks.RegisterManifestHooks(b.Manifest.Key, b.Manifest, i.HookRunner)
	}
	// Wire the declarative COMPUTE ENGINE (Tier-1 rollups / Tier-2 formulas)
	// onto the same dynamic HookRegistry. Unlike the manifest CRUD hooks above
	// this does NOT need a HookRunner — the rollup/formula logic is interpreted
	// by the kernel itself off the manifest, using the per-request hc.DB/hc.User
	// at fire time.
	if i.DynamicHooks != nil {
		dynamic.RegisterComputeHooks(i.DynamicHooks, b.Manifest)
	}
	if err := t.check("hooks"); err != nil {
		return nil, nil, err
	}
	secret, err := newSecret()
	if err != nil {
		return nil, nil, err
	}
	now := time.Now()
	inst := &Installation{
		OrganizationID: orgID,
		AddonKey:       b.Manifest.Key,
		Version:        b.Manifest.Version,
		Status:         "enabled",
		Source:         sourceOf(b.Manifest),
		SecretHash:     hashSecret(secret),
		Settings:       defaultSettings(b.Manifest),
		ManifestHash:   newHash,
		EnabledAt:      &now,
	}
	if len(i.MasterKey) == 32 {
		enc, err := security.Encrypt(i.MasterKey, secret)
		if err != nil {
			return nil, nil, fmt.Errorf("encrypt secret: %w", err)
		}
		inst.SecretEnc = enc
	}
	// Idempotent persist. Because Install is also the upgrade path (see the
	// lifecycle refresh above), an installation row may already exist for this
	// (org, addon) — a blind Create would violate the idx_org_addon unique
	// index and the re-install would fail. Upsert instead: refresh the
	// versioned columns (so metacore_installations.Version tracks the new
	// bundle, keeping telemetry/rollback consistent with the lifecycle) while
	// PRESERVING the install-time secret, per-org settings, id and created_at
	// (those columns are intentionally absent from DoUpdates).
	updateCols := []string{"version", "manifest_hash", "status", "source", "enabled_at"}
	if t.prev != nil && t.prev.Status == "failed" {
		// The previous row is a placeholder written by a failed install: it
		// carries no usable secret, so adopt the one minted now.
		updateCols = append(updateCols, "secret_hash", "secret_enc")
	}
	t.persists = true
	if err := i.DB.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "organization_id"}, {Name: "addon_key"}},
		DoUpdates: clause.AssignmentColumns(updateCols),
	}).Create(inst).Error; err != nil {
		return nil, nil, err
	}
	i.setLastError(orgID, b.Manifest.Key, "")
	if err := t.check("persist"); err != nil {
		return nil, nil, err
	}
	// Persist any i18n catalog the manifest declares so consumers (frontend
	// translator, hub catalog renderer, conversational hosts) can look the
	// strings up via i18n.GetAddonI18n. Idempotent — re-running Install on
	// the same manifest is a deterministic upsert. We log-and-continue on
	// error because i18n is a nice-to-have (the addon stays installed even
	// if string registration hiccups); a hard failure here would mask a
	// successful schema/lifecycle install.
	if err := i18n.RegisterAddonI18nWithSchemaDB(context.Background(), i.DB, i.schemaConnection(), b.Manifest.Key, b.Manifest); err != nil {
		slog.Warn("installer.i18n_register_failed",
			"addon_key", b.Manifest.Key,
			"err", err.Error())
	} else if t.fresh {
		t.add("i18n", func() error { return removeI18n(i, b.Manifest.Key) })
	}
	if err := t.check("i18n"); err != nil {
		return nil, nil, err
	}
	// Materialize federation artifacts to disk so the host's static route can
	// serve them. Non-federation bundles (no frontend, or "script" format) are
	// a no-op. An empty FrontendBasePath opts the host out entirely.
	if b.Manifest.Frontend != nil && b.Manifest.Frontend.Format == "federation" {
		bak, err := stageFrontendBackup(i.FrontendBasePath, b.Manifest.Key)
		if err != nil {
			return nil, nil, err
		}
		if i.FrontendBasePath != "" {
			t.add("frontend", func() error {
				dir := FrontendDir(i.FrontendBasePath, b.Manifest.Key)
				if err := os.RemoveAll(dir); err != nil {
					return err
				}
				if bak != "" {
					return os.Rename(bak, dir)
				}
				return nil
			})
			if bak != "" {
				t.onCommit(func() { _ = os.RemoveAll(bak) })
			}
		}
		if err := WriteFrontend(i.FrontendBasePath, b.Manifest.Key, b.Frontend); err != nil {
			return nil, nil, fmt.Errorf("WriteFrontend: %w", err)
		}
	}
	if err := t.check("frontend"); err != nil {
		return nil, nil, err
	}
	// Materialise the addon's in-process backend runtime when the manifest
	// declares one (WASM today; "binary" reserved). The loader reads the
	// declared entry path (defaulting to backend/backend.wasm) out of
	// bundle.Backend, registers it on the host's runtime, and cross-checks
	// the declared exports — the same fields the v0.18.0 action-trigger
	// validator gates on. Skipped silently when the manifest has no
	// backend block or selects the legacy "webhook" runtime.
	if needsBackendRuntime(b.Manifest.Backend) {
		loader := i.BackendRuntime
		if loader == nil {
			loader = NoopBackendRuntimeLoader{}
		}
		if err := loader.LoadFromBundle(context.Background(), b); err != nil {
			return nil, nil, fmt.Errorf("LoadBackendRuntime: %w", err)
		}
		if err := i.verifyBackendExports(context.Background(), loader, b); err != nil {
			return nil, nil, fmt.Errorf("LoadBackendRuntime: %w", err)
		}
		if u, ok := loader.(BackendRuntimeUnloader); ok && t.fresh {
			t.add("backend_runtime", func() error {
				// The compiled module is per addon, shared by every org:
				// never unload it from under another org's installation.
				if i.otherInstallations(orgID, b.Manifest.Key) > 0 {
					return nil
				}
				return u.UnloadAddon(context.Background(), b.Manifest.Key)
			})
		}
	}
	if err := t.check("backend"); err != nil {
		return nil, nil, err
	}
	if b.Manifest.NativeService != nil {
		var persisted Installation
		if err := i.DB.Where("organization_id = ? AND addon_key = ?", orgID, b.Manifest.Key).
			Take(&persisted).Error; err != nil {
			return nil, nil, fmt.Errorf("LoadNativeService: installation lookup: %w", err)
		}
		runtime := i.NativeRuntime
		if runtime == nil {
			runtime = UnsupportedNativeServiceRuntime{}
		}
		if err := verifyNativeBundle(b, runtime); err != nil {
			i.DB.Model(&Installation{}).Where("id = ?", persisted.ID).Update("status", "failed")
			return nil, nil, fmt.Errorf("LoadNativeService: %w", err)
		}
		if err := runtime.Ensure(context.Background(), b, persisted); err != nil {
			i.DB.Model(&Installation{}).Where("id = ?", persisted.ID).Update("status", "failed")
			return nil, nil, fmt.Errorf("LoadNativeService: %w", err)
		}
		*inst = persisted
		if t.fresh {
			t.add("native_service", func() error {
				return runtime.Remove(context.Background(), b.Manifest, persisted)
			})
		}
	}
	if err := t.check("native"); err != nil {
		return nil, nil, err
	}
	// Broadcast the manifest-hash change (or first-install signal). Errors
	// are logged but never fail the install — the WebSocket fan-out is a
	// nice-to-have, not part of the install contract.
	action := ChangeActionInstall
	if prevHash != "" {
		// Same-org reinstall: from the consumer's perspective this is an
		// upgrade-shaped event (the version may not have moved but the
		// manifest/bundle did). Uninstall has its own branch in Uninstall.
		action = ChangeActionUpgrade
	}
	assetPaths, contentHash := frontendAssetDigest(b)
	i.announce(context.Background(), "addon.install", ManifestChangeEvent{
		OrgID:       orgID,
		AddonKey:    b.Manifest.Key,
		OldHash:     prevHash,
		NewHash:     newHash,
		Version:     b.Manifest.Version,
		Timestamp:   now,
		Action:      action,
		AssetPaths:  assetPaths,
		ContentHash: contentHash,
	})
	return inst, secret, nil
}

// loadPrevManifestHash reads the previous manifest hash for (orgID, addonKey)
// directly from metacore_installations. Returns ("", nil) when there's no
// prior row — the caller distinguishes "first install" from "hash unchanged"
// off the empty string and the new hash respectively. Errors are propagated
// to the caller but Install treats them as "no prior hash known" so a flaky
// read can't block an install.
func loadPrevManifestHash(db *gorm.DB, orgID uuid.UUID, addonKey string) (string, error) {
	if db == nil {
		return "", nil
	}
	var row struct {
		ManifestHash string `gorm:"column:manifest_hash"`
	}
	err := db.Table((Installation{}).TableName()).
		Select("manifest_hash").
		Where("organization_id = ? AND addon_key = ?", orgID, addonKey).
		Take(&row).Error
	if err == gorm.ErrRecordNotFound {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return row.ManifestHash, nil
}

// manifestHashFromBundle returns the canonical SHA-256 fingerprint of an
// addon's manifest. It prefers the digest the bundle reader already computed
// over manifest.json (zero-cost on the install hot path) and falls back to a
// fresh marshal+hash when the bundle was constructed in-memory (e.g. tests
// or compiled-in addons). The Signature field is stripped before hashing so
// re-signing the same manifest does not appear as a hot-swap.
func manifestHashFromBundle(b *bundle.Bundle) string {
	if b == nil {
		return ""
	}
	if dig, ok := b.EntryDigests["manifest.json"]; ok && dig != "" {
		return "sha256:" + dig
	}
	return manifestHash(b.Manifest)
}

// manifestHash returns "sha256:<hex>" over a stable JSON encoding of m. The
// Signature field is zeroed first because the kernel hashes the *contents*
// the frontend cares about — re-signing the same manifest with a new
// timestamp must NOT flip the hash and cause spurious cache invalidations.
func manifestHash(m manifest.Manifest) string {
	m.Signature = nil
	raw, err := json.Marshal(m)
	if err != nil {
		// json.Marshal on the manifest type cannot fail in practice — all
		// fields are JSON-clean. The empty hash falls through as "" so the
		// broadcaster treats it as "no hash known" rather than panicking.
		return ""
	}
	sum := sha256.Sum256(raw)
	return "sha256:" + hex.EncodeToString(sum[:])
}

// maybeBroadcastManifestChange forwards the event to the configured
// broadcaster whenever the new hash differs from the previous one. Pure
// helper extracted so unit tests can exercise the diff logic without a DB
// or a bundle pipeline. The function is intentionally non-fatal: a nil
// broadcaster or a broadcast error is logged and swallowed.
func maybeBroadcastManifestChange(ctx context.Context, bcast ManifestChangeBroadcaster, evt ManifestChangeEvent) {
	if bcast == nil {
		return
	}
	if evt.NewHash == "" {
		// No hash known (in-memory bundle without EntryDigests AND a
		// manifest that failed to marshal — should be impossible). Skip
		// the broadcast rather than spam consumers with empty events.
		return
	}
	if evt.OldHash == evt.NewHash {
		return
	}
	if err := bcast.Broadcast(ctx, evt); err != nil {
		obs.Warn(ctx, "installer.manifest_broadcast_failed",
			slog.String("addon_key", evt.AddonKey),
			slog.String("org_id", evt.OrgID.String()),
			slog.String("err", err.Error()),
		)
	}
}

// RotateSecret generates a fresh per-installation HMAC secret, re-hashes it,
// re-encrypts it with the master key (if configured) and returns the new
// cleartext — which the caller MUST redistribute to the addon backend.
// Invalidating the old secret is atomic: once the DB row updates, all
// subsequent signed calls use the new secret; the old one stops verifying.
func (i *Installer) RotateSecret(orgID uuid.UUID, addonKey string) ([]byte, error) {
	secret, err := newSecret()
	if err != nil {
		return nil, err
	}
	updates := map[string]any{"secret_hash": hashSecret(secret)}
	if len(i.MasterKey) == 32 {
		enc, err := security.Encrypt(i.MasterKey, secret)
		if err != nil {
			return nil, fmt.Errorf("encrypt rotated secret: %w", err)
		}
		updates["secret_enc"] = enc
	}
	res := i.DB.Model(&Installation{}).
		Where("organization_id = ? AND addon_key = ?", orgID, addonKey).
		Updates(updates)
	if res.Error != nil {
		return nil, res.Error
	}
	if res.RowsAffected == 0 {
		return nil, fmt.Errorf("rotate: no installation for %s", addonKey)
	}
	return secret, nil
}

// Enable marks an existing installation as enabled and fires OnEnable.
func (i *Installer) Enable(orgID uuid.UUID, addonKey string) (err error) {
	defer func() {
		if err == nil {
			i.coherenceBump("addon.enable", orgID, addonKey)
		}
	}()
	// A revoked version must never be (re-)enabled. The installed version is
	// the one on the row; an unknown row falls through to the existing flow.
	if i.Revocations != nil {
		var cur Installation
		if err := i.DB.Where("organization_id = ? AND addon_key = ?", orgID, addonKey).Take(&cur).Error; err == nil {
			if err := i.checkNotRevoked(context.Background(), addonKey, cur.Version, false); err != nil {
				return err
			}
		}
	}
	lc, ok := i.Lifecycles.Get(addonKey)
	if !ok {
		return fmt.Errorf("addon %q not registered", addonKey)
	}
	if err := lc.OnEnable(i.DB, orgID); err != nil {
		return err
	}
	if err := i.runLifecycleHooks(context.Background(), lc.Manifest(), orgID, lifecycle.HookEventEnable); err != nil {
		return fmt.Errorf("lifecycle hook enable: %w", err)
	}
	if lc.Manifest().NativeService != nil {
		var installation Installation
		if err := i.DB.Where("organization_id = ? AND addon_key = ?", orgID, addonKey).Take(&installation).Error; err != nil {
			return err
		}
		runtime := i.NativeRuntime
		if runtime == nil {
			runtime = UnsupportedNativeServiceRuntime{}
		}
		if err := runtime.Start(context.Background(), lc.Manifest(), installation); err != nil {
			return fmt.Errorf("StartNativeService: %w", err)
		}
	}
	now := time.Now()
	return i.DB.Model(&Installation{}).
		Where("organization_id = ? AND addon_key = ?", orgID, addonKey).
		Updates(map[string]any{"status": "enabled", "enabled_at": now, "disabled_at": nil}).Error
}

// Disable flips the row to disabled and fires OnDisable.
func (i *Installer) Disable(orgID uuid.UUID, addonKey string) (err error) {
	defer func() {
		if err == nil {
			i.coherenceBump("addon.disable", orgID, addonKey)
		}
	}()
	lc, ok := i.Lifecycles.Get(addonKey)
	if !ok {
		return fmt.Errorf("addon %q not registered", addonKey)
	}
	if err := lc.OnDisable(i.DB, orgID); err != nil {
		return err
	}
	if err := i.runLifecycleHooks(context.Background(), lc.Manifest(), orgID, lifecycle.HookEventDisable); err != nil {
		return fmt.Errorf("lifecycle hook disable: %w", err)
	}
	now := time.Now()
	if err := i.DB.Model(&Installation{}).
		Where("organization_id = ? AND addon_key = ?", orgID, addonKey).
		Updates(map[string]any{"status": "disabled", "disabled_at": now}).Error; err != nil {
		return err
	}
	if lc.Manifest().NativeService != nil {
		var installation Installation
		if err := i.DB.Where("organization_id = ? AND addon_key = ?", orgID, addonKey).Take(&installation).Error; err != nil {
			return err
		}
		runtime := i.NativeRuntime
		if runtime == nil {
			runtime = UnsupportedNativeServiceRuntime{}
		}
		if err := runtime.Stop(context.Background(), lc.Manifest(), installation); err != nil {
			return fmt.Errorf("StopNativeService: %w", err)
		}
	}
	return nil
}

// Uninstall removes an addon from an organization. If dropSchema is true the
// addon's Postgres schema is destroyed — caller is responsible for confirming
// destructive intent with the admin.
//
// For schema-per-tenant addons the per-org schema is always dropped (the
// only way to reclaim storage); for shared addons the global schema is only
// dropped when no org still has the addon installed.
func (i *Installer) Uninstall(orgID uuid.UUID, addonKey string, dropSchema bool) error {
	// Dependents policy (EnforceAddonRequires): never a silent cascade — use
	// UninstallWithOptions{Cascade: true} to remove dependents explicitly.
	if err := i.checkUninstallRequires(orgID, addonKey); err != nil {
		return err
	}
	return i.uninstallAddon(orgID, addonKey, dropSchema)
}

// uninstallAddon is the unconditional removal (no dependents check).
func (i *Installer) uninstallAddon(orgID uuid.UUID, addonKey string, dropSchema bool) (err error) {
	// Bumped once before the uninstall is announced (announce) and once more
	// here, after a possible DROP SCHEMA has run.
	defer func() {
		if err == nil {
			i.unregisterDeclaredContracts(orgID, addonKey)
			i.coherenceBump("addon.uninstall.done", orgID, addonKey)
		}
	}()
	lc, ok := i.Lifecycles.Get(addonKey)
	if ok {
		warnDanglingContracts(i.Lifecycles, lc.Manifest())
	}
	var installation Installation
	_ = i.DB.Where("organization_id = ? AND addon_key = ?", orgID, addonKey).Take(&installation).Error
	var iso dynamic.Isolation = dynamic.IsolationShared
	if ok {
		iso = dynamic.ParseIsolation(lc.Manifest().TenantIsolation)
		if err := lc.OnDisable(i.DB, orgID); err != nil {
			return err
		}
		if err := i.runLifecycleHooks(context.Background(), lc.Manifest(), orgID, lifecycle.HookEventDisable); err != nil {
			return fmt.Errorf("lifecycle hook disable: %w", err)
		}
		if err := lc.OnUninstall(i.DB, orgID); err != nil {
			return err
		}
		if err := i.runLifecycleHooks(context.Background(), lc.Manifest(), orgID, lifecycle.HookEventUninstall); err != nil {
			return fmt.Errorf("lifecycle hook uninstall: %w", err)
		}
		if lc.Manifest().NativeService != nil {
			runtime := i.NativeRuntime
			if runtime == nil {
				runtime = UnsupportedNativeServiceRuntime{}
			}
			if err := runtime.Remove(context.Background(), lc.Manifest(), installation); err != nil {
				return fmt.Errorf("RemoveNativeService: %w", err)
			}
		}
	}
	if err := i.DB.Where("organization_id = ? AND addon_key = ?", orgID, addonKey).
		Delete(&Installation{}).Error; err != nil {
		return err
	}
	i.Interceptors.UnregisterAddon(addonKey)
	// Release the addon's in-process backend runtime once its last
	// installation is gone (the compiled module is shared across orgs).
	if u, ok := i.BackendRuntime.(BackendRuntimeUnloader); ok && i.otherInstallations(orgID, addonKey) == 0 {
		if err := u.UnloadAddon(context.Background(), addonKey); err != nil {
			slog.Warn("installer.backend_unload_failed", "addon_key", addonKey, "err", err.Error())
		}
	}
	// Drop any manifest-driven CRUD hooks the installer projected at
	// Install time. Safe to call even when the addon never registered any
	// (UnregisterAddon is a no-op for unknown keys).
	if i.DynamicHooks != nil {
		i.DynamicHooks.UnregisterAddon(addonKey)
	}
	// Drop the persisted i18n catalog so removed addons stop surfacing
	// stale translations. Best-effort: a transient DB error here doesn't
	// invalidate the rest of the uninstall.
	if err := i18n.UnregisterAddonI18n(context.Background(), i.DB, addonKey); err != nil {
		slog.Warn("installer.i18n_unregister_failed",
			"addon_key", addonKey,
			"err", err.Error())
	}
	// Broadcast uninstall so frontends drop their cached federated module
	// and stop probing for assets that no longer exist. We do not have a
	// bundle in hand here (uninstall takes only an addon key), so we fire
	// the event with empty AssetPaths/ContentHash — the Action="uninstall"
	// is sufficient signal for the consumer to evict.
	i.announce(context.Background(), "addon.uninstall", ManifestChangeEvent{
		OrgID:     orgID,
		AddonKey:  addonKey,
		OldHash:   "",
		NewHash:   "uninstalled",
		Version:   "",
		Timestamp: time.Now(),
		Action:    ChangeActionUninstall,
	})
	if !dropSchema {
		return nil
	}
	if iso == dynamic.IsolationPerTenant {
		// Per-tenant schema only belongs to this org → always safe to drop.
		if err := dynamic.DropSchema(i.DB, addonKey, orgID, iso); err != nil {
			return err
		}
	} else {
		// Shared schema — only drop when no other org still has it installed.
		var remaining int64
		i.DB.Model(&Installation{}).Where("addon_key = ?", addonKey).Count(&remaining)
		if remaining == 0 {
			if err := dynamic.DropSchema(i.DB, addonKey, orgID, iso); err != nil {
				return err
			}
		}
	}
	return nil
}

// Upgrade applies a newer bundle on top of an existing installation.
//
// Pre-flight checks (fail-closed before any state mutation):
//
//  1. Signature verification on the new bundle — same gate as Install.
//  2. Manifest validation against KernelVersion (advisory warnings logged,
//     hard errors abort).
//  3. The (orgID, addonKey) row must exist — otherwise ErrNotInstalled.
//  4. newBundle.Manifest.Version MUST be strict-greater than the installed
//     version (semver). Equal version returns ErrSameVersionUpgrade; lower
//     version returns ErrCannotDowngrade. The kernel does not "undo"
//     migrations — downgrades are a host concern.
//
// Flow once preflight passes:
//
//	a. Dispatch lifecycle_hooks["upgrade"] (BEFORE) with payload
//	   {event, addon_key, org_id, from_version, to_version}. A non-nil
//	   error aborts: the installed row remains untouched, no migrations
//	   are applied, no bundle artifacts are replaced.
//	b. Apply migrations declared in the new bundle. dynamic.Apply is
//	   idempotent — migrations the previous version already ran are
//	   skipped by (addon_key, version) lookup; only new files execute.
//	   Migration count is captured in the post-hook payload as
//	   migrations_applied.
//	c. CreateTable / SyncSchema each model definition in the new manifest
//	   (additive — old tables/columns are not dropped to preserve data).
//	d. Replace the lifecycle.Addon registration with the new manifest
//	   (so subsequent Enable/Disable/CRUD see the new declarations).
//	e. Re-project manifest CRUD hooks (UnregisterAddon + RegisterManifestHooks
//	   on the dynamic.HookRegistry) so before_*/after_* dispatchers point
//	   at the new declarations.
//	f. Materialise new frontend artifacts to disk (federation only). The
//	   old assets are overwritten in place — atomic per-file write.
//	g. Update metacore_installations row (version, manifest_hash,
//	   settings merge: new defaults add, existing user values keep).
//	h. Dispatch lifecycle_hooks["upgrade"] AFTER with the same payload
//	   shape plus migrations_applied.
//	i. Broadcast a ManifestChangeEvent (hash will diverge by construction).
//
// On any error AFTER the BEFORE hook has fired but BEFORE the version row
// has been committed, Upgrade attempts a best-effort rollback: the row is
// not yet updated so the installation continues to read as the old version.
// Applied migrations are NOT rolled back (Postgres does not undo DDL on a
// per-version basis); however a future Upgrade attempt with the same target
// version will skip them as already-applied. The error is returned wrapped
// with the failed stage for operator triage.
//
// Upgrade does NOT change the per-installation secret. Rotation is an
// orthogonal concern — call RotateSecret if the new bundle introduces new
// signed-webhook endpoints that need a fresh key.
func (i *Installer) Upgrade(ctx context.Context, orgID uuid.UUID, newBundle *bundle.Bundle) (inst *Installation, err error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := i.validateSchemaConnection(ctx); err != nil {
		return nil, err
	}
	// Migrations run before the version row is committed, so even a failed
	// upgrade may have changed the schema: always flush. The exception is
	// ErrSameVersionUpgrade: it is rejected before any DB or schema work, so it
	// is a no-op, not a failure, and must not be logged as addon.upgrade.failed.
	defer func() {
		if newBundle != nil && err != nil && !errors.Is(err, ErrSameVersionUpgrade) {
			i.coherenceBump("addon.upgrade.failed", orgID, newBundle.Manifest.Key)
		}
	}()
	if ctx == nil {
		ctx = context.Background()
	}
	if newBundle == nil {
		return nil, fmt.Errorf("installer.Upgrade: bundle is required")
	}
	if err := i.verifySignature(newBundle); err != nil {
		return nil, err
	}
	if err := i.checkNotRevoked(ctx, newBundle.Manifest.Key, newBundle.Manifest.Version, true); err != nil {
		return nil, err
	}
	// Validation / schema failures are typed (*UpgradeError) with the phase;
	// the sentinel errors below (ErrNotInstalled, ErrCannotDowngrade, ...) stay
	// bare. fromVersion is filled in once the installation row is loaded.
	vfail := func(err error) error {
		return upgradeFailure(newBundle.Manifest.Key, "", newBundle.Manifest.Version, UpgradePhaseValidate, false, err)
	}
	warnings, err := newBundle.Manifest.ValidateAdvisory(i.KernelVersion)
	if err != nil {
		return nil, vfail(err)
	}
	if err := newBundle.Manifest.CheckRuntime(i.RuntimeVersion); err != nil {
		return nil, vfail(err)
	}
	if err := i.checkRequires("upgrade", orgID, newBundle.Manifest); err != nil {
		return nil, vfail(err)
	}
	if err := i.checkHostCapabilities(&newBundle.Manifest); err != nil {
		return nil, vfail(err)
	}
	// Findings of legacy-tolerated v3 rules the bundle reader downgraded
	// (compat window): logged, never fatal on upgrade.
	warnings = append(warnings, newBundle.ValidationWarnings...)
	for _, w := range warnings {
		slog.Warn("manifest.advisory",
			"addon", newBundle.Manifest.Key,
			"version", newBundle.Manifest.Version,
			"warning", w)
	}
	// S7 bootstrap gate (symmetric with Install): a version bump must not
	// introduce a compiled handler the host cannot resolve. Validated before
	// the BEFORE upgrade hook fires / any schema work runs. Nil registry → warn.
	if err := validateCompiledHandlers(newBundle, i.CompiledHandlers); err != nil {
		return nil, vfail(err)
	}

	// Pre-flight: the installation row must exist; capture its current
	// version so we can guard against same-version / downgrade attempts
	// before doing any DB work.
	var existing Installation
	err = i.DB.Where("organization_id = ? AND addon_key = ?", orgID, newBundle.Manifest.Key).
		Take(&existing).Error
	if err == gorm.ErrRecordNotFound {
		return nil, ErrNotInstalled
	}
	if err != nil {
		return nil, fmt.Errorf("installer.Upgrade: lookup installation: %w", err)
	}
	fromVersion := existing.Version
	toVersion := newBundle.Manifest.Version
	if err := guardUpgradeVersion(fromVersion, toVersion); err != nil {
		if errors.Is(err, ErrSameVersionUpgrade) {
			// The table already holds this version (another replica, a
			// previous Install, a manual fix) but THIS process may still hold
			// an older manifest in memory; we return before the refresh below,
			// which left the "Actualizar" badge stuck until a restart. Align
			// the registry with the bundle (same version == same release);
			// compiled lifecycles are preserved by the helper.
			refreshDeclarativeLifecycle(i.Lifecycles, newBundle.Manifest)
		}
		return nil, err
	}

	// Dry-run pre-flight: rehearse the schema + migration work in a transaction
	// that is always rolled back, BEFORE the BEFORE hook fires or anything is
	// persisted. A failure leaves the installed version, the ledger and the
	// schema exactly as they were and comes back as a typed *UpgradeError.
	// (The real apply below is NOT atomic across migrations — each migration
	// commits on its own — which is precisely why it is rehearsed first.)
	if dr, ok := i.upgradeApplier().(upgradeDryRunner); ok {
		if err := dr.DryRunForUpgrade(i.schemaConnection(), orgID, dynamic.ParseIsolation(newBundle.Manifest.TenantIsolation), newBundle); err != nil {
			return nil, upgradeFailure(newBundle.Manifest.Key, fromVersion, toVersion, UpgradePhaseSchema, true, err)
		}
	}

	// Build the lifecycle payload once — the BEFORE hook reads it as-is;
	// the AFTER hook re-marshals with migrations_applied attached.
	beforePayload := map[string]any{
		"event":        lifecycle.HookEventUpgrade,
		"addon_key":    newBundle.Manifest.Key,
		"org_id":       orgID.String(),
		"from_version": fromVersion,
		"to_version":   toVersion,
		"phase":        "before",
	}
	if err := i.runLifecycleHooksWithPayload(ctx, newBundle.Manifest, orgID, lifecycle.HookEventUpgrade, beforePayload); err != nil {
		return nil, fmt.Errorf("lifecycle hook upgrade (before): %w", err)
	}

	// Apply migrations and schema changes. dynamic.Apply is keyed on
	// (addon_key, version) so previously-applied files are skipped — only
	// new files declared in the upgrade bundle execute.
	iso := dynamic.ParseIsolation(newBundle.Manifest.TenantIsolation)
	applier := i.upgradeApplier()
	migrationsApplied, err := countAppliedMigrations(i.schemaConnection(), newBundle.Manifest.Key, newBundle.Migrations)
	if err != nil {
		return nil, fmt.Errorf("installer.Upgrade: count migrations: %w", err)
	}
	if err := applier.ApplyForUpgrade(i.schemaConnection(), orgID, iso, newBundle); err != nil {
		return nil, upgradeFailure(newBundle.Manifest.Key, fromVersion, toVersion, UpgradePhaseSchema, false, err)
	}
	i.materializeUniqueRules(ctx, orgID, iso, newBundle.Manifest)

	// Replace the lifecycle.Addon binding with the new manifest. Compiled
	// addons that registered themselves before Install retain their custom
	// implementation — we only swap when the previous entry was a
	// ManifestOnly (declarative) shim.
	refreshDeclarativeLifecycle(i.Lifecycles, newBundle.Manifest)

	// Re-project manifest CRUD hooks. Idempotent: RegisterManifestHooks
	// first removes the previous registration for this addon, so the new
	// before_*/after_* shape replaces the old one cleanly.
	if i.DynamicHooks != nil && i.HookRunner != nil {
		i.DynamicHooks.RegisterManifestHooks(newBundle.Manifest.Key, newBundle.Manifest, i.HookRunner)
	}

	// Materialise federation artifacts. Federation paths are deterministic
	// per addon key so the new files overwrite the previous version's files
	// in-place. Non-federation bundles skip this.
	if newBundle.Manifest.Frontend != nil && newBundle.Manifest.Frontend.Format == "federation" {
		if err := WriteFrontend(i.FrontendBasePath, newBundle.Manifest.Key, newBundle.Frontend); err != nil {
			return nil, fmt.Errorf("installer.Upgrade: WriteFrontend: %w", err)
		}
	}
	// Reload the addon's in-process backend so the new module replaces the
	// previous compile. wasm.Host.Load already swaps the cached entry and
	// disposes stale per-installation instances; we just need to call it
	// with the new bundle's bytes. Skipped silently when the new manifest
	// has no backend or runtime="webhook".
	if needsBackendRuntime(newBundle.Manifest.Backend) {
		loader := i.BackendRuntime
		if loader == nil {
			loader = NoopBackendRuntimeLoader{}
		}
		if err := loader.LoadFromBundle(ctx, newBundle); err != nil {
			return nil, fmt.Errorf("installer.Upgrade: LoadBackendRuntime: %w", err)
		}
		if err := i.verifyBackendExports(ctx, loader, newBundle); err != nil {
			return nil, fmt.Errorf("installer.Upgrade: LoadBackendRuntime: %w", err)
		}
	}
	if newBundle.Manifest.NativeService != nil {
		runtime := i.NativeRuntime
		if runtime == nil {
			runtime = UnsupportedNativeServiceRuntime{}
		}
		if err := verifyNativeBundle(newBundle, runtime); err != nil {
			return nil, fmt.Errorf("installer.Upgrade: LoadNativeService: %w", err)
		}
		if err := runtime.Ensure(ctx, newBundle, existing); err != nil {
			return nil, fmt.Errorf("installer.Upgrade: LoadNativeService: %w", err)
		}
	}

	// Persist the version bump. Settings merge keeps user-tuned values from
	// the old installation and ADDS defaults for any new settings declared
	// by the new manifest — addon authors don't have to teach every host to
	// run a migration just to surface a new toggle.
	newHash := manifestHashFromBundle(newBundle)
	now := time.Now()
	// The row was read at the top of Upgrade and the migrations / wasm load /
	// native Ensure above can take a long time. Saving that stale struct would
	// overwrite anything the host changed meanwhile (a capability selection in
	// settings, a wasm block flipping status). So re-read the row under a row
	// lock in one short transaction (no external calls inside) and write back
	// ONLY the columns Upgrade owns: version, manifest_hash and settings.
	fresh, prevHash, err := i.persistUpgradedRow(existing, toVersion, newHash, newBundle.Manifest)
	if err != nil {
		return nil, err
	}
	existing = *fresh

	// Refresh the persisted i18n catalog so an upgrade picks up renamed /
	// added / removed translation keys. The store purges-then-upserts the
	// addon's rows, so removed keys disappear in lockstep with the new
	// version. Log-and-continue: a stale catalog is preferable to rolling
	// back a successful schema upgrade.
	if err := i18n.RegisterAddonI18nWithSchemaDB(ctx, i.DB, i.schemaConnection(), newBundle.Manifest.Key, newBundle.Manifest); err != nil {
		slog.Warn("installer.upgrade.i18n_register_failed",
			"addon_key", newBundle.Manifest.Key,
			"err", err.Error())
	}

	// AFTER hook fires once the row has committed — its payload includes
	// migrations_applied so audit pipelines can correlate schema drift with
	// the version bump.
	afterPayload := map[string]any{
		"event":              lifecycle.HookEventUpgrade,
		"addon_key":          newBundle.Manifest.Key,
		"org_id":             orgID.String(),
		"from_version":       fromVersion,
		"to_version":         toVersion,
		"phase":              "after",
		"migrations_applied": migrationsApplied,
	}
	if err := i.runLifecycleHooksWithPayload(ctx, newBundle.Manifest, orgID, lifecycle.HookEventUpgrade, afterPayload); err != nil {
		// AFTER errors are logged but do NOT roll back — the upgrade
		// has committed and rolling back DDL is unsafe. Matches the
		// install/enable contract where post-state hooks are best-effort.
		slog.Warn("installer.upgrade.after_hook_failed",
			"addon_key", newBundle.Manifest.Key,
			"org_id", orgID.String(),
			"from_version", fromVersion,
			"to_version", toVersion,
			"err", err.Error())
	}

	i.registerDeclaredContracts(orgID, &newBundle.Manifest)
	upgradeAssets, upgradeHash := frontendAssetDigest(newBundle)
	i.announce(ctx, "addon.upgrade", ManifestChangeEvent{
		OrgID:       orgID,
		AddonKey:    newBundle.Manifest.Key,
		OldHash:     prevHash,
		NewHash:     newHash,
		Version:     toVersion,
		Timestamp:   now,
		Action:      ChangeActionUpgrade,
		AssetPaths:  upgradeAssets,
		ContentHash: upgradeHash,
	})

	return &existing, nil
}

// persistUpgradedRow commits the version bump of Upgrade. It opens a short
// transaction, gives the host's RowLockHook the chance to take its own lock
// first (lock order: host lock -> row lock), re-reads the installation row
// FOR UPDATE (a no-op on sqlite) and updates only version, manifest_hash and
// the merged settings. status and any settings the host added since Upgrade
// started are preserved. Nothing external may run inside this transaction.
func (i *Installer) persistUpgradedRow(loaded Installation, toVersion, newHash string, m manifest.Manifest) (*Installation, string, error) {
	var fresh Installation
	var prevHash string
	err := i.DB.Transaction(func(tx *gorm.DB) error {
		if i.RowLockHook != nil {
			if err := i.RowLockHook(tx, &loaded); err != nil {
				return fmt.Errorf("row lock hook: %w", err)
			}
		}
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("id = ?", loaded.ID).
			Take(&fresh).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrNotInstalled
			}
			return err
		}
		// Re-check the version ordering against the fresh row: two concurrent
		// upgrades (1.0->1.1 and 1.0->1.2) must not move the version back.
		if err := guardUpgradeVersion(fresh.Version, toVersion); err != nil {
			return err
		}
		prevHash = fresh.ManifestHash
		fresh.Version = toVersion
		fresh.ManifestHash = newHash
		fresh.Settings = mergeSettings(fresh.Settings, defaultSettings(m))
		// Select + struct keeps gorm's JSON serializer on Settings (a raw
		// map Updates would stringify the map) while limiting the write.
		return tx.Model(&fresh).Select("Version", "ManifestHash", "Settings").Updates(&fresh).Error
	})
	if err != nil {
		return nil, "", fmt.Errorf("installer.Upgrade: persist row: %w", err)
	}
	return &fresh, prevHash, nil
}

// guardUpgradeVersion enforces strict-greater semver ordering on the upgrade
// target. Non-semver versions on either side fall back to lexicographic
// string compare so legacy installations with calendar-versioned addons
// ("2025.10.01") still benefit from same-version / downgrade guards.
func guardUpgradeVersion(from, to string) error {
	fv, fErr := semver.NewVersion(from)
	tv, tErr := semver.NewVersion(to)
	if fErr == nil && tErr == nil {
		cmp := tv.Compare(fv)
		switch {
		case cmp == 0:
			return ErrSameVersionUpgrade
		case cmp < 0:
			return ErrCannotDowngrade
		}
		return nil
	}
	// Lexicographic fallback — never as accurate as semver but the only
	// thing the kernel can do for arbitrary version strings.
	switch {
	case from == to:
		return ErrSameVersionUpgrade
	case to < from:
		return ErrCannotDowngrade
	}
	return nil
}

// countAppliedMigrations reports how many of the supplied migration files
// will actually execute on the next dynamic.Apply call — i.e. those that
// are not yet recorded in metacore_addon_migrations. The count goes into
// the upgrade AFTER-hook payload so audit consumers can see exactly how
// much schema work a version bump performed.
//
// Failure modes are non-fatal: a DB error returns (0, err) and Upgrade
// surfaces it to the caller; a missing table (first-ever migration) is
// auto-created by dynamic.Apply later in the flow and reads as zero applied
// rows here, so we treat ErrRecordNotFound / "no such table" as zero.
func countAppliedMigrations(db *gorm.DB, addonKey string, files []dynamic.File) (int, error) {
	if len(files) == 0 {
		return 0, nil
	}
	versions := make([]string, 0, len(files))
	for _, f := range files {
		versions = append(versions, f.Version)
	}
	var alreadyApplied int64
	err := db.Model(&dynamic.Migration{}).
		Where("addon_key = ? AND version IN ?", addonKey, versions).
		Count(&alreadyApplied).Error
	if err != nil {
		// Migration table not yet auto-migrated (first-ever migration for
		// any addon) — treat as zero already-applied. Both sqlite and
		// postgres surface this with substring "no such table" / "does not
		// exist"; matching on substrings is more robust than driver-
		// specific error codes for a non-fatal hint.
		es := err.Error()
		if strings.Contains(es, "no such table") || strings.Contains(es, "does not exist") {
			return len(files), nil
		}
		return 0, err
	}
	return len(files) - int(alreadyApplied), nil
}

// mergeSettings combines the previously-persisted settings with the new
// manifest's defaults. User-set values (anything already present in `old`)
// win — the upgrade must NOT clobber a tenant's customisation. Defaults
// that did not exist before are added so addon authors can ship new
// toggles without per-tenant migrations.
func mergeSettings(old, newDefaults map[string]any) map[string]any {
	out := make(map[string]any, len(old)+len(newDefaults))
	for k, v := range newDefaults {
		out[k] = v
	}
	for k, v := range old {
		out[k] = v
	}
	return out
}

// SignerFor rebuilds the HMAC signer for a known secret. Hosts persist the
// cleartext secret in a secrets manager and only store the hash here.
func SignerFor(secret []byte) *security.Signer { return security.NewSigner(secret) }

// runLifecycleHooks dispatches the `event`-family hooks (install, enable,
// disable, uninstall, upgrade) declared in the manifest. A nil HookRunner
// or absent declaration is a silent no-op so legacy hosts and legacy
// manifests both keep working unchanged.
//
// The payload is the JSON envelope `{event, addon_key, org_id, version}` —
// addons receive enough context to disambiguate which install just landed
// without having to read kernel internals. The shape mirrors the CRUD hook
// adapter so guest authors can reuse a single decoder.
func (i *Installer) runLifecycleHooks(ctx context.Context, m manifest.Manifest, orgID uuid.UUID, event string) error {
	if i.HookRunner == nil {
		return nil
	}
	payload, err := json.Marshal(map[string]any{
		"event":     event,
		"addon_key": m.Key,
		"org_id":    orgID.String(),
		"version":   m.Version,
	})
	if err != nil {
		// Marshal of a fixed shape with primitive types cannot fail in
		// practice; fall back to a nil payload rather than aborting the
		// install on an impossible error.
		payload = nil
	}
	return i.HookRunner.Run(ctx, m.Key, orgID, event, m, payload)
}

// runLifecycleHooksWithPayload is the sibling helper Upgrade uses to ship
// extra context (from_version, to_version, phase, migrations_applied) into
// the hook payload — runLifecycleHooks's fixed shape is intentionally minimal
// for the symmetric install/enable/disable/uninstall events. The caller owns
// every key in `payload`; this helper just marshals and dispatches.
func (i *Installer) runLifecycleHooksWithPayload(ctx context.Context, m manifest.Manifest, orgID uuid.UUID, event string, payload map[string]any) error {
	if i.HookRunner == nil {
		return nil
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		// Same rationale as runLifecycleHooks: encoding a map of
		// JSON-clean primitives cannot fail in practice; fall back to a
		// nil payload rather than aborting the upgrade.
		raw = nil
	}
	return i.HookRunner.Run(ctx, m.Key, orgID, event, m, raw)
}

// refreshDeclarativeLifecycle re-registers the addon's lifecycle binding with
// the new manifest IFF the current entry is a declarative ManifestOnly shim
// (or absent). Compiled addons that registered a custom lifecycle.Addon keep
// it untouched. Both Install (the de-facto upgrade path the marketplace embed
// uses) and Upgrade call this so the in-memory Lifecycles registry — the single
// source the host's /metacore/manifests endpoint reports installed versions
// from — never reports a stale version after a re-install/upgrade.
func refreshDeclarativeLifecycle(reg *lifecycle.Registry, m manifest.Manifest) {
	if lc, ok := reg.Get(m.Key); ok {
		if _, isManifestOnly := lc.(*lifecycle.ManifestOnly); !isManifestOnly {
			return // compiled custom lifecycle — preserve it
		}
	}
	reg.Register(m.Key, &lifecycle.ManifestOnly{Data: m})
}

// verifySignature enforces the supply-chain trust model on a bundle before
// any other Install step touches the database or filesystem. The decision
// matrix is:
//
//	PublicKeys non-empty  → always verify; reject on missing or invalid sig.
//	PublicKeys empty + AllowUnsigned → permit (dev / sideload).
//	PublicKeys empty + !AllowUnsigned → reject every bundle (fail-closed).
//
// Returning an error here aborts Install before manifest validation, schema
// creation, or lifecycle registration — i.e. nothing untrusted runs.
func (i *Installer) verifySignature(b *bundle.Bundle) error {
	if len(i.PublicKeys) == 0 {
		if i.AllowUnsigned {
			return nil
		}
		return ErrSignatureRequired
	}
	if err := security.VerifyBundle(b, i.PublicKeys); err != nil {
		return fmt.Errorf("installer: bundle signature rejected: %w", err)
	}
	return nil
}

func newSecret() ([]byte, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return nil, err
	}
	out := make([]byte, hex.EncodedLen(len(buf)))
	hex.Encode(out, buf)
	return out, nil
}

func hashSecret(secret []byte) string {
	// Real SHA-256 over the full secret. Stored for integrity/rotation — an
	// attacker with DB access sees only the digest, never partial plaintext.
	sum := sha256.Sum256(secret)
	return "sha256:" + hex.EncodeToString(sum[:])
}

func defaultSettings(m manifest.Manifest) map[string]any {
	out := map[string]any{}
	for _, s := range m.Settings {
		if s.DefaultValue != nil {
			out[s.Key] = s.DefaultValue
		}
	}
	return out
}

// frontendAssetDigest returns the sorted bundle-relative paths of every
// frontend asset and a SHA-256 hex digest covering their concatenated
// bytes in path order. It is the seam ManifestChangeEvent uses so a
// frontend consumer can:
//
//   - invalidate exact asset URLs without guessing paths (paths flow
//     verbatim into the event);
//   - skip a full module reload when only the backend bundle rotated
//     (ContentHash unchanged signals "user-facing surface is the same").
//
// Empty for non-federation bundles, missing frontends, and uninstall
// events. Returned slice is freshly allocated so callers can append to it
// without aliasing bundle internals.
func frontendAssetDigest(b *bundle.Bundle) ([]string, string) {
	if b == nil || b.Manifest.Frontend == nil || b.Manifest.Frontend.Format != "federation" || len(b.Frontend) == 0 {
		return nil, ""
	}
	paths := make([]string, 0, len(b.Frontend))
	for k := range b.Frontend {
		paths = append(paths, k)
	}
	sort.Strings(paths)
	h := sha256.New()
	for _, p := range paths {
		// Include the path itself in the hash so a rename without bytes
		// change still flips ContentHash — frontends watch the right thing.
		h.Write([]byte(p))
		h.Write([]byte{0})
		h.Write(b.Frontend[p])
	}
	return paths, hex.EncodeToString(h.Sum(nil))
}

// needsBackendRuntime reports whether the manifest's Backend block selects
// an in-process runtime that warrants calling BackendRuntimeLoader. The
// legacy "webhook" runtime (or a nil block) is dispatched over HTTP and
// needs no runtime materialisation; "wasm" and the reserved "binary"
// runtimes do. Centralised here so Install / Upgrade stay symmetric and
// future runtime kinds only add to this predicate.
func needsBackendRuntime(spec *manifest.BackendSpec) bool {
	if spec == nil {
		return false
	}
	switch spec.Runtime {
	case "", "webhook":
		return false
	default:
		return true
	}
}

func sourceOf(m manifest.Manifest) string {
	if m.Frontend != nil && m.Frontend.Format == "federation" {
		return "federated"
	}
	return "bundle"
}

// schemaApplier abstracts the dynamic-schema mutations Upgrade performs so
// tests can exercise the lifecycle fire-site without spinning up a Postgres
// instance (kernel/dynamic only supports Postgres syntax). Production keeps
// the default applier which delegates to the dynamic package verbatim.
type schemaApplier interface {
	ApplyForUpgrade(db *gorm.DB, orgID uuid.UUID, iso dynamic.Isolation, b *bundle.Bundle) error
}

// defaultSchemaApplier is the production implementation — runs EnsureSchema,
// then CreateTable / SyncSchema for every model definition (the manifest is the
// schema source of truth), and ONLY THEN dynamic.Apply over the bundle's
// migrations. Materialising the model tables before the SQL migrations means an
// additive migration that ALTERs a model table always finds it present —
// running migrations first broke installs/upgrades whose 00N migration altered
// a table the migrations themselves didn't (re)create (addon-pos 002 →
// pos_sessions, addon-inventory 002 → fulfillments). The migrations become pure
// additive alignment on top of the metadata-driven schema.
// upgradeApplier returns the injected test applier, or the production one
// carrying the host's MigrationSchema.
func (i *Installer) upgradeApplier() schemaApplier {
	if i.schemaApplier != nil {
		return i.schemaApplier
	}
	return defaultSchemaApplier{migrationSchema: i.MigrationSchema, modelTarget: i.ModelTarget, materialize: i.MaterializeModels, dataOwner: i.DataOwnerColumn}
}

type defaultSchemaApplier struct {
	migrationSchema func(addonKey string) string
	modelTarget     dynamic.ModelTargetResolver
	materialize     func(db *gorm.DB, m manifest.Manifest) error
	dataOwner       bool // Installer.DataOwnerColumn
}

func (a defaultSchemaApplier) ApplyForUpgrade(db *gorm.DB, orgID uuid.UUID, iso dynamic.Isolation, b *bundle.Bundle) error {
	if err := a.applyModels(db, orgID, iso, b); err != nil {
		return inPhase(UpgradePhaseSchema, err)
	}
	if err := dynamic.ApplyWithOptions(db, b.Manifest.Key, orgID, iso, b.Migrations, migrationOptions(a.migrationSchema, b.Manifest)); err != nil {
		return inPhase(UpgradePhaseMigrations, fmt.Errorf("apply migrations: %w", err))
	}
	return nil
}

// applyModels is the schema half of an upgrade (everything before the SQL
// migrations); shared by ApplyForUpgrade and the dry run.
func (a defaultSchemaApplier) applyModels(db *gorm.DB, orgID uuid.UUID, iso dynamic.Isolation, b *bundle.Bundle) error {
	if err := dynamic.EnsureSchema(db, b.Manifest.Key, orgID, iso); err != nil {
		return fmt.Errorf("EnsureSchema: %w", err)
	}
	for _, def := range b.Manifest.ModelDefinitions {
		if err := dynamic.CreateTableWithOptions(db, b.Manifest.Key, orgID, iso, def, dynamic.TableOptions{ResolveModelTarget: a.modelTarget, DataOwnerColumn: a.dataOwner}); err != nil {
			return fmt.Errorf("CreateTable %s: %w", def.ModelKey, err)
		}
		if err := dynamic.SyncSchema(db, b.Manifest.Key, orgID, iso, def); err != nil {
			return fmt.Errorf("SyncSchema %s: %w", def.ModelKey, err)
		}
	}
	if a.materialize != nil {
		if err := a.materialize(db, b.Manifest); err != nil {
			return fmt.Errorf("materialize models: %w", err)
		}
	}
	return ensureAuditInPrimarySchema(db, a.migrationSchema, b.Manifest, orgID, iso, a.dataOwner)
}

// ensureAuditInPrimarySchema applies the audit-column standard to the tables a
// host serves from its own schema (ops: public) when that differs from the
// addon schema dynamic.SyncSchema already covered. It runs after the host
// materialized its tables and BEFORE the SQL migrations, so a migration may
// assume deleted_at / created_by_id on those tables (the customers@037 trigger
// on invoices). A table absent from that schema is skipped.
func ensureAuditInPrimarySchema(db *gorm.DB, migrationSchema func(addonKey string) string, m manifest.Manifest, orgID uuid.UUID, iso dynamic.Isolation, dataOwner bool) error {
	if migrationSchema == nil {
		return nil
	}
	primary := migrationSchema(m.Key)
	if primary == "" || primary == dynamic.SchemaName(m.Key, orgID, iso) {
		return nil
	}
	for _, def := range m.ModelDefinitions {
		if err := dynamic.EnsureAuditColumnsWith(db, primary, def, dynamic.AuditOptions{DataOwnerColumn: dataOwner}); err != nil {
			return fmt.Errorf("audit columns %s: %w", def.ModelKey, err)
		}
	}
	return nil
}
