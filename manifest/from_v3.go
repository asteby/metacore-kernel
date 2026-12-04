package manifest

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	v3 "github.com/asteby/metacore-kernel/manifest/v3"
	"github.com/asteby/metacore-kernel/runtime/native"
)

// kernelRequirementKey is the reserved compatibility.requires[] key whose
// version range the kernel reads as the legacy `Manifest.Kernel` field.
const kernelRequirementKey = "kernel"

// sdkRequirementKeys are reserved compatibility.requires[] keys whose version
// range projects onto Manifest.SDK (host @asteby/metacore-sdk / equivalent).
// First match in declaration order wins. Keep in sync with hub/internal/compat.
var sdkRequirementKeys = map[string]struct{}{
	"sdk":                  {},
	"metacore-sdk":         {},
	"@asteby/metacore-sdk": {},
}

// runtimeRequirementKeys are reserved compatibility.requires[] keys whose
// version range projects onto Manifest.Runtime: the host's metacore-kernel Go
// module release (see Manifest.Runtime). Keep in sync with hub/internal/compat.
var runtimeRequirementKeys = map[string]struct{}{
	"metacore-kernel":                   {},
	"github.com/asteby/metacore-kernel": {},
}

// IsReservedRequirementKey reports whether a compatibility.requires[] key is a
// host range (kernel contract, SDK or kernel runtime) rather than an
// installable peer addon. Dependency graphs (install / uninstall / catalog
// peers) must skip these.
func IsReservedRequirementKey(key string) bool {
	key = strings.TrimSpace(key)
	if key == kernelRequirementKey {
		return true
	}
	if _, ok := sdkRequirementKeys[key]; ok {
		return true
	}
	_, ok := runtimeRequirementKeys[key]
	return ok
}

// managedColumns are the physical columns the kernel's dynamic schema layer
// injects automatically for every addon table (see dynamic.CreateTable). A v3
// model declares these explicitly to document its full physical shape, but the
// legacy ModelDefinition path must NOT re-declare them or CreateTable would
// emit duplicate column definitions ("id" twice, etc.). We strip them during
// mapping and instead translate their presence into the legacy flags
// (organization_id → OrgScoped, deleted_at → SoftDelete).
var managedColumns = map[string]struct{}{
	"id":         {},
	"created_at": {},
	"updated_at": {},
}

// FromV3 maps a validated v3 manifest into the legacy manifest.Manifest shape
// so the ~14 existing kernel consumers (installer, lifecycle, bridge, dynamic
// hooks, host, httpx/metacore, …) keep working unchanged during the 3.x
// dual-read window. It is intentionally conservative: fields with a clean v3
// equivalent are populated; fields with no faithful mapping (or that no kernel
// consumer reads) are left zero-valued rather than fabricated.
//
// The direction is strictly one-way: the manifest package imports manifest/v3,
// never the reverse, so the v3 contract stays free of legacy coupling.
func FromV3(m *v3.Manifest) Manifest {
	if m == nil {
		return Manifest{}
	}

	out := Manifest{
		Key:          m.Metadata.Key,
		Name:         m.Metadata.Name,
		Description:  m.Metadata.Description,
		Version:      m.Metadata.Version,
		Category:     m.Metadata.Category,
		Author:       m.Metadata.Author,
		Website:      m.Metadata.Website,
		License:      m.Metadata.License,
		Readme:       m.Metadata.Readme,
		Screenshots:  m.Metadata.Screenshots,
		Features:     m.Metadata.Features,
		Countries:    m.Metadata.Countries,
		MetadataI18n: mapMetadataI18n(m.Metadata.I18n),

		Role:         m.Metadata.Role,
		Deprecated:   m.Metadata.Deprecated,
		Contracts:    m.Contracts,
		Implements:   m.Implements,
		ExtendsAddon: m.ExtendsAddon,
		Replaces:     m.Replaces,
	}

	// Icon triplet. v3 carries the structured {type, slug, color}; the legacy
	// single-string Icon stays empty (consumers prefer the triplet).
	if m.Metadata.Icon != nil {
		out.IconType = m.Metadata.Icon.Type
		out.IconSlug = m.Metadata.Icon.Slug
		out.IconColor = m.Metadata.Icon.Color
	}

	// Kernel / SDK semver ranges live under compatibility.requires[].
	// Key "kernel" → Manifest.Kernel; keys sdk / metacore-sdk /
	// @asteby/metacore-sdk → Manifest.SDK. First match per field wins.
	for _, r := range m.Compatibility.Requires {
		if c := strings.TrimSpace(r.Contract); c != "" && strings.TrimSpace(r.Key) == "" {
			out.ContractRequires = append(out.ContractRequires, ContractRequirement{
				Contract: c, Range: strings.TrimSpace(r.Version), Optional: r.Optional,
				Enables: append([]string(nil), r.Enables...),
			})
			continue
		}
		if peer, ok := peerRequirement(r); ok {
			out.AddonRequires = append(out.AddonRequires, peer)
			continue
		}
		if r.Key == kernelRequirementKey && out.Kernel == "" {
			out.Kernel = r.Version
			continue
		}
		if _, ok := sdkRequirementKeys[r.Key]; ok && out.SDK == "" && strings.TrimSpace(r.Version) != "" {
			out.SDK = strings.TrimSpace(r.Version)
			continue
		}
		if _, ok := runtimeRequirementKeys[r.Key]; ok && out.Runtime == "" && strings.TrimSpace(r.Version) != "" {
			out.Runtime = strings.TrimSpace(r.Version)
		}
	}
	if len(m.Compatibility.Provides) > 0 {
		out.Provides = append([]string(nil), m.Compatibility.Provides...)
	}
	if len(m.Compatibility.HostCapabilities) > 0 {
		out.HostCapabilities = append([]string(nil), m.Compatibility.HostCapabilities...)
	}

	// Tenancy → TenantIsolation. nil tenancy maps to "" which the kernel and
	// dynamic.ParseIsolation both treat as the "shared" default.
	if m.Tenancy != nil {
		out.TenantIsolation = m.Tenancy.Isolation
		out.SharedDatasets = m.Tenancy.SharedDatasets
		out.AddonSharing = m.Tenancy.AddonSharing
	}

	// Frontend federation block. v3.Frontend mirrors FrontendSpec 1:1, so the
	// mapping is a straight field copy.
	if m.Frontend != nil {
		out.Frontend = &FrontendSpec{
			Entry:     m.Frontend.Entry,
			Format:    m.Frontend.Format,
			Expose:    m.Frontend.Expose,
			Integrity: m.Frontend.Integrity,
			Container: m.Frontend.Container,
			Layout:    m.Frontend.Layout,
			Load:      m.Frontend.Load,
			SDK:       m.Frontend.SDK,
			Pages:     m.Frontend.Pages,
		}
	}

	out.Capabilities = mapCapabilities(m.Capabilities)
	out.ModelDefinitions = mapModels(m.Models)
	attachRuleGuards(out.ModelDefinitions, m)
	// Shared tenancy (default): every model is org-scoped at the host layer even
	// when the author omitted organization_id from columns[]. Ops DDL always
	// materializes the managed column; OrgScoped=false historically built a
	// reflect struct WITHOUT OrganizationID, and /api/data skipped the tenant
	// filter → cross-org list leak (e.g. POSSalePayment). Force the flag so
	// BuildStructType / IndexMe stay fail-closed. Authoring still SHOULD declare
	// the column (v3.Validate enforces it); this is the runtime backstop.
	if isSharedTenancy(m) {
		for i := range out.ModelDefinitions {
			out.ModelDefinitions[i].OrgScoped = true
		}
	}
	out.Navigation = mapNavigation(m)
	if m.ExtensionPoints != nil && len(m.ExtensionPoints.NavAnchors) > 0 {
		out.NavAnchors = make([]v3.NavAnchor, len(m.ExtensionPoints.NavAnchors))
		for i, a := range m.ExtensionPoints.NavAnchors {
			a.Accepts = append([]string(nil), a.Accepts...)
			a.Order = copyIntPtr(a.Order)
			out.NavAnchors[i] = a
		}
	}
	out.Routes = mapRoutes(m)
	out.Settings = mapSettings(m.Settings)
	out.Actions = mapActions(m)
	out.Tools = mapTools(m)
	out.Subscriptions = mapSubscriptions(m)
	out.Events = mapEvents(m)
	out.LifecycleHooks = mapLifecycle(m.Lifecycle)
	out.I18n = mapI18n(m.I18n)
	out.Signature = mapSignature(m.Signature)
	out.Backend = deriveBackend(m)
	if m.Runtime != nil && m.Runtime.NativeService != nil {
		spec := *m.Runtime.NativeService
		if spec.Ingress != nil {
			ingress := *spec.Ingress
			spec.Ingress = &ingress
		}
		spec.Listeners = append([]native.Listener(nil), spec.Listeners...)
		out.NativeService = &spec
	}
	out.Connectors = mapConnectors(m.Connectors)
	out.Schedules = mapSchedules(m.Schedules)
	out.Webhooks = mapWebhooks(m.Webhooks)
	out.EdgeDevices = mapEdgeDevices(m.EdgeDevices)
	out.DesktopClients = mapDesktopClients(m.DesktopClients)
	out.Backfills = mapBackfills(m.Backfills)
	out.ProvidesOptions = mapProvidesOptions(m.ProvidesOptions, m.Models)
	out.OptionMetrics = mapOptionMetrics(m.OptionMetrics, m.Models)
	// Each metric also rides the definition of the model it aggregates, so a
	// host that persists only ModelDefinitions (ops) keeps it across restarts
	// and gates it by that model's addon like any other model feature.
	for _, om := range out.OptionMetrics {
		for i := range out.ModelDefinitions {
			if out.ModelDefinitions[i].ModelKey == om.Model {
				out.ModelDefinitions[i].OptionMetrics = append(out.ModelDefinitions[i].OptionMetrics, om)
			}
		}
	}
	out.ProvidesCapabilities = mapProvidesCapabilities(m.ProvidesCapabilities)
	out.Documents = mapDocuments(m)
	if m.Contributions != nil {
		out.AgentCapabilities = m.Contributions.AgentCapabilities
		out.PublicRoutes = m.Contributions.PublicRoutes
		out.APIRoutes = m.Contributions.API
		out.Setup = m.Contributions.Setup
		out.Health = m.Contributions.Health
	}

	return out
}

// isSharedTenancy reports whether the addon uses the default shared-schema
// isolation (single table set, rows distinguished by organization_id). nil
// tenancy and empty isolation both mean shared — matching ParseIsolation.
func isSharedTenancy(m *v3.Manifest) bool {
	if m == nil || m.Tenancy == nil || m.Tenancy.Isolation == "" {
		return true
	}
	return m.Tenancy.Isolation == "shared"
}

// mapDocuments folds v3 contributions.documents[] onto the host Manifest so the
// render engine can read the printable-document templates off the installed
// manifest. Near-1:1 field copy; no contributions or an empty slice maps to nil
// (the addon prints nothing, the back-compat default).
func mapDocuments(m *v3.Manifest) []DocumentDef {
	if m.Contributions == nil || len(m.Contributions.Documents) == 0 {
		return nil
	}
	out := make([]DocumentDef, 0, len(m.Contributions.Documents))
	for _, d := range m.Contributions.Documents {
		out = append(out, DocumentDef{
			Key:           d.Key,
			Model:         d.Model,
			Template:      d.Template,
			Paper:         d.Paper,
			Filename:      d.Filename,
			Label:         d.Label,
			RequiresState: d.RequiresState,
			Condition:     d.Condition,
			Kind:          d.Kind,
		})
	}
	return out
}

// mapConnectors / mapSchedules / mapWebhooks fold the v3 pipeline-runtime
// primitives onto the host Manifest so the connectors runtime, the scheduler
// and the webhookin receiver can read them off the installed manifest. Each is
// a near-1:1 field copy; an empty input maps to nil (no primitive declared,
// the back-compat default).
func mapConnectors(in []v3.Connector) []ConnectorDef {
	if len(in) == 0 {
		return nil
	}
	out := make([]ConnectorDef, 0, len(in))
	for _, c := range in {
		out = append(out, ConnectorDef{
			Key:         c.Key,
			Label:       c.Label,
			Auth:        c.Auth,
			Credentials: mapCredentials(c.Credentials),
			FormLayout:  c.FormLayout,
			TestExport:  c.TestExport,
		})
	}
	return out
}

// mapCredentials projects v3 connector credential Settings onto CredentialDefs.
// A credential whose type is "secret" sets Secret so the host stores it
// encrypted (mirroring SettingDef.Secret).
func mapCredentials(in []v3.Setting) []CredentialDef {
	if len(in) == 0 {
		return nil
	}
	out := make([]CredentialDef, 0, len(in))
	for _, s := range in {
		var opts []Option
		for _, o := range s.Options {
			opts = append(opts, Option{Value: o.Value, Label: o.Label})
		}
		out = append(out, CredentialDef{
			Key:           s.Key,
			Type:          s.Type,
			Label:         s.Label,
			Description:   s.Description,
			Options:       opts,
			Default:       s.Default,
			Required:      s.Required,
			Validation:    s.Validation,
			Secret:        s.Type == "secret",
			OptionsSource: s.OptionsSource,
			Section:       s.Section,
			VisibleWhen:   s.VisibleWhen,
			WriteOnly:     s.WriteOnly,
			Auto:          s.Auto,
		})
	}
	return out
}

func mapSchedules(in []v3.Schedule) []ScheduleDef {
	if len(in) == 0 {
		return nil
	}
	out := make([]ScheduleDef, 0, len(in))
	for _, s := range in {
		out = append(out, ScheduleDef{Key: s.Key, Every: s.Every, Do: s.Do})
	}
	return out
}

func mapBackfills(in []v3.Backfill) []BackfillDef {
	if len(in) == 0 {
		return nil
	}
	out := make([]BackfillDef, 0, len(in))
	for _, b := range in {
		out = append(out, BackfillDef{
			Key: b.Key,
			On:  append([]string(nil), b.On...),
			Source: BackfillSourceDef{
				Table:    b.Source.Table,
				Distinct: b.Source.Distinct,
				Where:    b.Source.Where,
			},
			Do:   b.Do,
			Arg:  b.Arg,
			With: b.With,
		})
	}
	return out
}

// mapProvidesOptions folds the v3 published option catalogs into their host
// projection, resolving each declaration's model key to the physical table
// from models[]. A catalog naming a model the manifest does not declare
// cannot reach here (validation rejects it); should it ever do so, Table stays
// empty and the host skips the catalog rather than guessing a table name.
func mapProvidesOptions(in []v3.OptionCatalog, models []v3.Model) []OptionCatalogDef {
	if len(in) == 0 {
		return nil
	}
	tables := make(map[string]string, len(models))
	for _, m := range models {
		tables[m.Key] = m.Table
	}
	out := make([]OptionCatalogDef, 0, len(in))
	for _, c := range in {
		out = append(out, OptionCatalogDef{
			Key:     c.Key,
			Model:   c.Model,
			Table:   tables[c.Model],
			Value:   c.Value,
			Label:   c.Label,
			Where:   c.Where,
			OrderBy: c.OrderBy,
			Extras:  append([]string(nil), c.Extras...),
		})
	}
	return out
}

// mapOptionMetrics folds v3 option_metrics[] into their host projection,
// resolving the aggregated model and every scope's through model to its table
// from models[]. An unknown model cannot reach here (validation rejects it);
// should it, the table stays empty and the host skips the metric.
func mapOptionMetrics(in []v3.OptionMetric, models []v3.Model) []OptionMetricDef {
	if len(in) == 0 {
		return nil
	}
	tables := make(map[string]string, len(models))
	for _, m := range models {
		tables[m.Key] = m.Table
	}
	out := make([]OptionMetricDef, 0, len(in))
	for _, om := range in {
		def := OptionMetricDef{OptionMetric: om, Table: tables[om.Model]}
		if len(om.Scope) > 0 {
			def.ThroughTables = make([]string, len(om.Scope))
			for i, sc := range om.Scope {
				if sc.Through != nil {
					def.ThroughTables[i] = tables[sc.Through.Model]
				}
			}
		}
		out = append(out, def)
	}
	return out
}

func mapWebhooks(in []v3.InboundWebhook) []InboundWebhookDef {
	if len(in) == 0 {
		return nil
	}
	out := make([]InboundWebhookDef, 0, len(in))
	for _, w := range in {
		out = append(out, InboundWebhookDef{
			Key:       w.Key,
			Path:      w.Path,
			Verify:    w.Verify,
			SecretRef: w.SecretRef,
			Do:        w.Do,
			Headers:   append([]string(nil), w.Headers...),
		})
	}
	return out
}

// mapEdgeDevices folds v3 edge_devices[] onto the host Manifest so the (host-
// side, out of this repo) edge gateway can read the device contract off the
// installed manifest: which event types dispatch to which wasm export, which
// commands the addon may send to a paired device. PairingCredentials reuse
// mapCredentials (same Setting shape connector credentials use) so a "secret"
// field (a pairing PIN) is flagged for encrypted storage identically. Near-1:1
// field copy; an empty input maps to nil (no edge hardware, the back-compat
// default).
func mapEdgeDevices(in []v3.EdgeDevice) []EdgeDeviceDef {
	if len(in) == 0 {
		return nil
	}
	out := make([]EdgeDeviceDef, 0, len(in))
	for _, d := range in {
		out = append(out, EdgeDeviceDef{
			Key:                      d.Key,
			Label:                    d.Label,
			Kind:                     d.Kind,
			Capabilities:             d.Capabilities,
			Transport:                d.Transport,
			PairingCredentials:       mapCredentials(d.PairingCredentials),
			FormLayout:               d.FormLayout,
			Events:                   mapEdgeDeviceEvents(d.Events),
			Commands:                 mapEdgeDeviceCommands(d.Commands),
			HeartbeatIntervalSeconds: d.HeartbeatIntervalSeconds,
		})
	}
	return out
}

// mapDesktopClients folds v3 desktop_clients[] onto the host Manifest so Hub
// and Ops can render download CTAs without re-parsing RawManifest. Empty → nil.
func mapDesktopClients(in []v3.DesktopClient) []DesktopClientDef {
	if len(in) == 0 {
		return nil
	}
	out := make([]DesktopClientDef, 0, len(in))
	for _, c := range in {
		def := DesktopClientDef{
			Key:         c.Key,
			Label:       c.Label,
			Auth:        c.Auth,
			DownloadURL: c.DownloadURL,
			ListOnHub:   c.ListOnHub,
			Brand:       c.Brand,
			Logo:        c.Logo,
		}
		if c.Files != nil {
			def.Files = &DesktopClientFilesDef{
				Mac:     c.Files.Mac,
				Windows: c.Files.Windows,
				Linux:   c.Files.Linux,
			}
		}
		out = append(out, def)
	}
	return out
}

func mapEdgeDeviceEvents(in []v3.EdgeDeviceEvent) []EdgeDeviceEventDef {
	if len(in) == 0 {
		return nil
	}
	out := make([]EdgeDeviceEventDef, 0, len(in))
	for _, e := range in {
		out = append(out, EdgeDeviceEventDef{Type: e.Type, Do: e.Do, Idempotent: e.Idempotent})
	}
	return out
}

func mapEdgeDeviceCommands(in []v3.EdgeDeviceCommand) []EdgeDeviceCommandDef {
	if len(in) == 0 {
		return nil
	}
	out := make([]EdgeDeviceCommandDef, 0, len(in))
	for _, c := range in {
		out = append(out, EdgeDeviceCommandDef{Type: c.Type, TimeoutSeconds: c.TimeoutSeconds})
	}
	return out
}

// mapCapabilities is a 1:1 field copy — both shapes are {Kind, Target, Reason}.
func mapCapabilities(in []v3.Capability) []Capability {
	if len(in) == 0 {
		return nil
	}
	out := make([]Capability, 0, len(in))
	for _, c := range in {
		out = append(out, Capability{Kind: c.Kind, Target: c.Target, Reason: c.Reason})
	}
	return out
}

// mapModels translates v3 Models into legacy ModelDefinitions. The kernel's
// dynamic.CreateTable auto-injects id/organization_id/created_at/updated_at/
// deleted_at, so those columns are stripped here and surfaced as OrgScoped /
// SoftDelete flags instead. v3 ForeignKeys (the physical FK constraints carried
// by the OWNING column) still do not map onto legacy owner-rooted RelationDef
// shapes and are not guessed; the addon-declared inverse-view relations
// (m.Relations) ARE mapped, via mapModelRelations, so a detail page can list a
// model's child records.
func mapModels(in []v3.Model) []ModelDefinition {
	if len(in) == 0 {
		return nil
	}
	out := make([]ModelDefinition, 0, len(in))
	for _, m := range in {
		def := ModelDefinition{
			TableName:         m.Table,
			ModelKey:          m.Key,
			Label:             m.Label,
			Extends:           m.Extends,
			Scope:             string(m.Scope),
			TranslationFields: m.TranslatableFields(),
		}
		// An extension table carries the tenancy column implicitly (Validate
		// forbids declaring it), so it is org-scoped like its target.
		if m.Extends != "" {
			def.OrgScoped = true
		}
		// Index of single-column index declarations so we can fold the
		// unique/index hint back onto the matching ColumnDef.
		uniqueCols := map[string]struct{}{}
		indexCols := map[string]struct{}{}
		for _, idx := range m.Indices {
			if idx.Where != "" {
				// Partial index: it must NOT fold onto ColumnDef.Unique/Index
				// (that would emit the global index the predicate exists to
				// avoid). It rides ModelDefinition.Indices instead.
				def.Indices = append(def.Indices, IndexDef{
					Name: idx.Name, Columns: append([]string(nil), idx.Columns...),
					Unique: idx.Unique, Where: idx.Where,
				})
				continue
			}
			if len(idx.Columns) != 1 {
				// Composite indices have no ColumnDef equivalent. Unique ones ride
				// Indices as informational entries (no Where: the DDL plane skips
				// them) so the inbound target catalogue can offer them as match keys.
				// Non-unique composites ride Indices too (no Unique, no Where):
				// the transactional DDL plane still skips them, and only
				// dynamic.EnsureDeclaredIndexes builds them, CONCURRENTLY.
				if len(idx.Columns) > 1 {
					def.Indices = append(def.Indices, IndexDef{
						Name: idx.Name, Columns: append([]string(nil), idx.Columns...),
						Unique: idx.Unique, Method: idx.Method,
					})
				}
				continue
			}
			if idx.Unique {
				uniqueCols[idx.Columns[0]] = struct{}{}
			} else {
				indexCols[idx.Columns[0]] = struct{}{}
			}
		}
		// Index of single-column foreign_keys so we can DERIVE a column ref from
		// the FK's target model. A model commonly declares its relations at the
		// MODEL level (foreign_keys: [{columns:["product_id"], references:{model:
		// "inventory.Product"}}]) and leaves the column's own `ref` empty. The
		// host resolves relation display names ONLY from a column's ref, so such
		// FK columns would render the raw UUID instead of the related record's
		// name. Auto-setting Ref to references.model here (when the column carries
		// no explicit ref) makes every model-level FK render as a relation picker
		// + resolved name with zero per-addon wiring. An author-provided column
		// ref always wins (we only fill the gap). Composite FKs have no single
		// ColumnDef equivalent and are skipped.
		fkRef := map[string]string{}
		for _, fk := range m.ForeignKeys {
			if len(fk.Columns) != 1 || fk.References.Model == "" {
				continue
			}
			fkRef[fk.Columns[0]] = fk.References.Model
		}
		for _, c := range m.Columns {
			switch c.Name {
			case "organization_id":
				def.OrgScoped = true
				continue
			case "deleted_at":
				def.SoftDelete = true
				continue
			}
			if _, managed := managedColumns[c.Name]; managed {
				if c.ShowInTable {
					def.DisplayColumns = append(def.DisplayColumns, ColumnDef{
						Name: c.Name, Type: c.Type, Label: c.Label,
						Description: c.Description, Tooltip: c.Tooltip,
						CellStyle: c.Display, StyleConfig: c.DisplayConfig,
						Visibility: c.Visibility, ReadPermission: c.ReadPermission,
					})
				}
				continue
			}
			// v3 Column.Comment has no legacy ColumnDef slot, so it
			// intentionally does NOT round-trip — consumers read it off the
			// v3-served metadata. We do not grow legacy ColumnDef for it.
			col := ColumnDef{
				Name:     c.Name,
				Type:     c.Type,
				Required: c.NotNull,
				Default:  renderColumnDefault(c.Default),
				// Label (a literal header or an i18n key like "models.x.y")
				// rides across so the derived metadata keeps the author's
				// header and the localized transformer can resolve a key at
				// serve time instead of falling back to the humanized name.
				Label: c.Label,
				// Display hints are pure UI metadata: they ride the legacy
				// ColumnDef as a carrier so they survive the v3 → host
				// conversion and land on the served modelbase.ColumnDef. They
				// never touch the DDL plane.
				CellStyle:   c.Display,
				StyleConfig: c.DisplayConfig,
				Tooltip:     c.Tooltip,
				Description: c.Description,
				// Widget is the FORM input plane (image/upload/textarea/…). It
				// rides the legacy ColumnDef.Widget so DeriveFormFields renders
				// the declared picker instead of inferring one. Pure UI metadata.
				Widget: c.Widget,
				// Ref turns the column into a dynamic_select (FK picker): it
				// rides the legacy ColumnDef.Ref so DeriveTableColumns /
				// DeriveFormFields project it onto the served modelbase Ref and
				// the SDK renders a searchable relation picker — without a
				// belongs_to relation or a custom action. Pure UI metadata.
				Ref: c.Ref,
				// Multiple opts a Ref column into the multi-select picker;
				// rides the legacy ColumnDef.Multiple so DeriveTableColumns /
				// DeriveFormFields project it onto the served modelbase field
				// and the SDK renders/stores a jsonb array of ids.
				Multiple: c.Multiple,
				// OptionsSource is the DYNAMIC twin of Options: a provider key
				// (e.g. "registered_models") the HOST resolves at serve time to
				// materialise localized options. It rides the legacy
				// ColumnDef.OptionsSource so the key survives the v3 → host
				// conversion; the kernel implements no providers.
				OptionsSource: c.OptionsSource,
				// DependsOn names a sibling column whose value scopes this
				// dependent picker (cascade filter_value). Rides the legacy
				// ColumnDef so the SDK re-fetches on change.
				DependsOn: c.DependsOn,
				// OptionFilter hides ineligible options of this picker (SDK-side).
				OptionFilter: c.OptionFilter,
				// OptionFitment flags / hides options that do not fit a subject (SDK-side).
				OptionFitment: c.OptionFitment,
				// Scan opts the column's form input into camera barcode scanning;
				// rides ColumnDef.Scan so DeriveFormFields carries it onto the
				// served FieldDef and the SDK shows a scan-to-fill button.
				Scan: c.Scan,
				// Visibility rides through so table/form derivation scopes where
				// the column renders (table / modal / list-only).
				Visibility: c.Visibility,
				// DisplayFor / CardRole ride through (pure UI): the relation
				// column this one is the label of, and its mobile-card role.
				DisplayFor: c.DisplayFor,
				CardRole:   c.CardRole,
				// Readonly rides through so DeriveFormFields excludes the
				// system-generated column from create and marks it read-only in edit.
				Readonly: c.Readonly,
				// Protected rides through so dynamic.Service.Create/Update rejects
				// the column from generic caller input, with no role/permission
				// bypass; only a declared Action's own write path (data_mutate)
				// can change it.
				Protected: c.Protected,
				// ReadPermission rides through so the dynamic runtime strips the
				// column from every read of a caller lacking the permission.
				ReadPermission: c.ReadPermission,
				// WritePermission rides through so the dynamic create/update rejects a
				// changed value from a caller lacking the permission.
				WritePermission: c.WritePermission,
				// RejectDeletedRef rides through so a create pointing at a
				// soft-deleted ref target is refused (opt-in, VEN-N08).
				RejectDeletedRef: c.RejectDeletedRef,
				// Constraints ride through so the dynamic engine evaluates the
				// declarative guard predicates inside the create/update transaction.
				Constraints: mapColumnConstraints(c.Constraints),
				// Sequence binds the column to a model folio counter (auto-stamped
				// on create).
				Sequence: c.Sequence,
				Grant:    mapColumnGrant(c.Grant),
				// Generated rides through so the DDL builder emits the column as
				// `GENERATED ALWAYS AS (<expr>) STORED` (Postgres-maintained).
				Generated: c.Generated,
				// VisibleWhen rides through so form derivation projects the
				// conditional-visibility predicate onto the served FieldDef and the
				// SDK shows/hides the field against the live form values. Pure UI.
				VisibleWhen: mapVisibleWhen(c.VisibleWhen),
				// Section rides through so form derivation projects the field's
				// form_layout section/step key onto the served FieldDef. Pure UI.
				Section: c.Section,
				// Validation is the write-time constraint (regex/min/max/custom)
				// the kernel executes on create/update and the SDK pre-flights.
				Validation: mapFieldValidation(c.Validation),
			}
			// Options is EITHER the STATIC-select list (array form) OR the
			// DYNAMIC dependent-source object (DynamicOptions). The static list
			// (with optional icon/color/image visuals) rides ColumnDef.Options;
			// the dynamic object rides ColumnDef.OptionsConfig so the
			// {source,filter_by,value,label_ref,description} block survives to the
			// served modelbase.FieldOptionsConfig.
			for _, o := range c.Options.Static {
				col.Options = append(col.Options, Option{
					Value: o.Value,
					Label: o.Label,
					Icon:  o.Icon,
					Color: o.Color,
					Image: o.Image,
					When:  mapOptionCondition(o.When),
				})
			}
			if d := c.Options.Dynamic; d != nil {
				col.OptionsConfig = &DynamicOptionsDef{
					Type:        "dynamic",
					Source:      d.Source,
					FilterBy:    d.FilterBy,
					Value:       d.Value,
					Label:       d.Label,
					LabelRef:    d.LabelRef,
					Description: d.Description,
					// ExtraColumns: scalar Source columns /options returns on each
					// option so option_filter can test them.
					ExtraColumns: append([]string(nil), d.ExtraColumns...),
				}
			}
			// A base_path inside display_config is also projected onto the
			// dedicated BasePath slot the SDK reads for URL/route prefixes.
			if bp, ok := c.DisplayConfig["base_path"].(string); ok {
				col.BasePath = bp
			}
			if _, ok := uniqueCols[c.Name]; ok {
				col.Unique = true
			}
			if _, ok := indexCols[c.Name]; ok {
				col.Index = true
			}
			// Searchable asks for a btree index (the filter/facet side is served
			// metadata). A unique column already has its index.
			if c.Searchable && !col.Unique {
				col.Index = true
			}
			// Derive the column ref from a model-level foreign_keys entry when the
			// author did not state one explicitly (an explicit c.Ref above wins).
			if col.Ref == "" {
				if target, ok := fkRef[c.Name]; ok {
					col.Ref = target
				}
			}
			def.Columns = append(def.Columns, col)
		}
		def.Columns = append(def.Columns, mapSearchKeys(m)...)
		def.AttributeClasses = mapAttributeClasses(m.AttributeClasses)
		def.Relations = mapModelRelations(m.Relations)
		def.Seed = mapModelSeed(m.Seed)
		def.Formulas = mapModelFormulas(m.Formulas)
		// Stage machine: the field/stages/transitions/hooks ride across so the
		// dynamic engine derives the status display, validates moves and fires
		// on_transition hooks. Empty StageField/Stages leaves the model
		// unrestricted (the legacy behaviour).
		def.Aliases = append([]string(nil), m.Aliases...)
		def.StageField = m.StageField
		def.StageCheck = m.StageCheck
		def.Stages = mapModelStages(m.Stages)
		def.Transitions = mapModelTransitions(m.Transitions)
		def.OnTransition = mapModelTransitionHooks(m.OnTransition)
		def.Locking = m.Locking
		if ig := m.Ingest; ig != nil {
			cp := *ig
			cp.Key = append([]string(nil), ig.Key...)
			cp.Fields = append([]string(nil), ig.Fields...)
			def.Ingest = &cp
		}
		if rr := m.ReasonRequired; rr != nil {
			def.ReasonRequired = &ReasonRequiredDef{Delete: rr.Delete, Actions: rr.Actions, MinLength: rr.MinLength}
		}
		def.AppendOnly = m.AppendOnly
		if m.View != nil {
			def.View = strings.TrimSpace(m.View.SQL)
			def.SoftDelete = false
		}
		def.RowConditions = m.RowConditions
		def.NoAudit = m.Audit != nil && !*m.Audit
		def.Rules = mapModelRules(m.Rules)
		def.Sequences = mapModelSequences(m.Sequences)
		def.Snapshots = mapModelSnapshots(m.Snapshots)
		// FormLayout rides through so the host projects the create/edit form
		// grouping (collapsible sections or step wizard) onto the served metadata.
		// Nil = a flat form (legacy). Pure UI.
		def.FormLayout = mapFormLayout(m.FormLayout)
		// DocumentForms rides through so the host serves the guided per-document
		// create flow as table metadata (dynamic.DeriveDocumentForms). Nil = the
		// generic create modal. Pure UI.
		def.DocumentForms = mapDocumentForms(m.DocumentForms)
		// OptionDisplay rides through verbatim (pure UI): the host hands it to
		// dynamic.Service so the options endpoint serves each option's display.
		def.OptionDisplay = m.OptionDisplay
		// Detail panels ride through verbatim (pure UI), served with the
		// model's table metadata.
		def.Detail = m.Detail
		// TitleField / SubtitleField ride through verbatim (pure UI).
		def.TitleField = m.TitleField
		def.SubtitleField = m.SubtitleField
		def.CurrencyField = m.CurrencyField
		out = append(out, def)
	}
	return out
}

// mapAttributeClasses carries v3 attribute classes onto the host carrier.
func mapAttributeClasses(in []v3.AttributeClass) []AttributeClassDef {
	if len(in) == 0 {
		return nil
	}
	out := make([]AttributeClassDef, 0, len(in))
	for _, c := range in {
		d := AttributeClassDef{Key: c.Key, Label: c.Label}
		for _, s := range c.Sections {
			d.Sections = append(d.Sections, AttributeClassSectionDef{Key: s.Key, Label: s.Label, Fields: append([]string(nil), s.Fields...)})
		}
		out = append(out, d)
	}
	return out
}

// mapSearchKeys turns each v3 SearchKey into an indexed, read-only generated
// text column (SearchKeyDef) composed from the model's own columns. Unknown
// placeholders are dropped here; Validate rejects them at publish.
func mapSearchKeys(m v3.Model) []ColumnDef {
	if len(m.SearchKeys) == 0 {
		return nil
	}
	types := make(map[string]string, len(m.Columns))
	for _, c := range m.Columns {
		types[c.Name] = c.Type
	}
	var out []ColumnDef
	for _, sk := range m.SearchKeys {
		def := &SearchKeyDef{Match: sk.Match}
		rest := sk.Format
		for rest != "" {
			open := strings.IndexByte(rest, '{')
			if open < 0 {
				def.Parts = append(def.Parts, SearchKeyPart{Literal: rest})
				break
			}
			if open > 0 {
				def.Parts = append(def.Parts, SearchKeyPart{Literal: rest[:open]})
			}
			close := strings.IndexByte(rest[open:], '}')
			if close < 0 {
				break
			}
			name := strings.TrimSpace(rest[open+1 : open+close])
			if t, ok := types[name]; ok {
				def.Parts = append(def.Parts, SearchKeyPart{Column: name, Type: t})
			}
			rest = rest[open+close+1:]
		}
		out = append(out, ColumnDef{
			Name:      sk.Name,
			Type:      "text",
			Index:     true,
			Readonly:  true,
			SearchKey: def,
		})
	}
	return out
}

// mapModelRelations folds v3 ModelRelations (the inverse 1:N / N:M view edges
// an addon declares for its detail pages) onto the legacy ModelDefinition's
// Relations slice so they survive the v3 → host conversion. The host projects
// them into modelbase.TableMetadata.Relations. v3 ModelRelation does not carry
// References/Pivot (the inverse-view contract only needs Through + ForeignKey
// + an optional polymorphic Scope), so those legacy fields stay zero. Scope and
// Label copy across verbatim.
func mapModelRelations(in []v3.ModelRelation) []RelationDef {
	if len(in) == 0 {
		return nil
	}
	out := make([]RelationDef, 0, len(in))
	for _, r := range in {
		out = append(out, RelationDef{
			Name:         r.Name,
			Kind:         r.Kind,
			Through:      r.Through,
			ForeignKey:   r.ForeignKey,
			Scope:        r.Scope,
			Label:        r.Label,
			Readonly:     r.Readonly,
			Embed:        r.Embed,
			CreateInline: r.CreateInline,
			Min:          r.Min,
			Addon:        r.Addon,
			Widget:       r.Widget,
			Rollups:      mapRollups(r.Rollups),
			Summary:      r.Summary,
		})
	}
	return out
}

// mapRollups folds a v3 relation's rollups (Tier-1 parent-aggregate specs)
// onto the legacy RelationDef.Rollups slice so they survive the v3 → host
// conversion. The dynamic compute engine reads them off the legacy shape at
// install time. A nil/empty input maps to nil (the common case).
func mapRollups(in []v3.Rollup) []Rollup {
	if len(in) == 0 {
		return nil
	}
	out := make([]Rollup, 0, len(in))
	for _, r := range in {
		out = append(out, Rollup{
			Target: r.Target,
			Fn:     r.Fn,
			From:   r.From,
			Expr:   r.Expr,
		})
	}
	return out
}

// mapModelFormulas folds a v3 model's formulas (Tier-2 same-row computed
// columns) onto the legacy ModelDefinition.Formulas slice so they survive the
// v3 → host conversion. The dynamic compute engine reads them off the legacy
// shape at install time. A nil/empty input maps to nil (the common case).
func mapModelFormulas(in []v3.Formula) []Formula {
	if len(in) == 0 {
		return nil
	}
	out := make([]Formula, 0, len(in))
	for _, f := range in {
		out = append(out, Formula{
			Target:  f.Target,
			Expr:    f.Expr,
			Tier:    f.Tier,
			Handler: f.Handler,
		})
	}
	return out
}

// mapColumnConstraints folds a v3 column's declarative guard predicates onto
// the legacy ColumnDef.Constraints slice so the dynamic engine can evaluate them
// inside the create/update transaction. Nil/empty maps to nil (the common case).
func mapColumnConstraints(in []v3.Constraint) []ConstraintDef {
	if len(in) == 0 {
		return nil
	}
	out := make([]ConstraintDef, 0, len(in))
	for _, c := range in {
		out = append(out, ConstraintDef{
			Expr:        c.Expr,
			ErrorKey:    c.ErrorKey,
			OnViolation: c.OnViolation,
			Approval:    mapApprovalPolicy(c.Approval),
		})
	}
	return out
}

// mapApprovalPolicy folds a v3 ApprovalPolicy (constraint or action approval
// block) onto the legacy ApprovalDef carrier so the dynamic engine reads who may
// approve, the reason/expiry knobs and the action-only `when` predicate. Nil
// maps to nil (the common, unsupervised case).
func mapApprovalPolicy(in *v3.ApprovalPolicy) *ApprovalDef {
	if in == nil {
		return nil
	}
	return &ApprovalDef{
		Roles:          append([]string(nil), in.Roles...),
		ReasonRequired: in.ReasonRequired,
		ExpiresHours:   in.ExpiresHours,
		Label:          in.Label,
		When:           in.When,
	}
}

// mapModelSequences folds a v3 model's folio counters onto the legacy
// ModelDefinition.Sequences slice. Nil/empty maps to nil (the common case).
func mapModelSequences(in []v3.Sequence) []SequenceDef {
	if len(in) == 0 {
		return nil
	}
	out := make([]SequenceDef, 0, len(in))
	for _, s := range in {
		out = append(out, SequenceDef{
			Key: s.Key, Scope: s.Scope, ScopeColumn: s.ScopeColumn, Period: s.Period,
			Gapless: s.Gapless, AssignOn: s.AssignOn, Format: s.Format,
		})
	}
	return out
}

// mapModelStages / mapModelTransitions / mapModelTransitionHooks fold a v3
// model's stage machine onto the host ModelDefinition so the dynamic engine can
// derive the status display, validate stage moves and fire on_transition hooks.
// Each is a 1:1 field copy; an empty input maps to nil (the no-stage-machine
// default that leaves the model unrestricted).
func mapModelStages(in []v3.Stage) []StageDef {
	if len(in) == 0 {
		return nil
	}
	out := make([]StageDef, 0, len(in))
	for _, s := range in {
		out = append(out, StageDef{
			Key:     s.Key,
			Label:   s.Label,
			Color:   s.Color,
			Order:   s.Order,
			IsFinal: s.IsFinal,
			Locked:  s.Locked,

			EditableWhenLocked: append([]string(nil), s.EditableWhenLocked...),
		})
	}
	return out
}

func mapModelTransitions(in []v3.Transition) []TransitionDef {
	if len(in) == 0 {
		return nil
	}
	out := make([]TransitionDef, 0, len(in))
	for _, t := range in {
		td := TransitionDef{
			From:           t.From,
			To:             t.To,
			Guard:          t.Guard,
			Roles:          append([]string(nil), t.Roles...),
			Permission:     t.Permission,
			RequiresFields: append([]string(nil), t.RequiresFields...),
			Approval:       mapApprovalPolicy(t.Approval),
			Reopen:         t.Reopen,
		}
		if t.SLA != nil {
			td.SLA = &TransitionSLA{Hours: t.SLA.Hours, OnBreach: t.SLA.OnBreach}
		}
		out = append(out, td)
	}
	return out
}

func mapModelTransitionHooks(in []v3.TransitionHook) []TransitionHookDef {
	if len(in) == 0 {
		return nil
	}
	out := make([]TransitionHookDef, 0, len(in))
	for _, h := range in {
		out = append(out, TransitionHookDef{
			From:     h.From,
			To:       h.To,
			Set:      h.Set,
			Do:       h.Do,
			Required: h.Required,
		})
	}
	return out
}

// mapModelSeed folds a v3 model's seed block (declarative default data the
// installer inserts on install, idempotent by a natural key column) onto the
// host ModelDefinition.Seed so it survives the v3 → host conversion. The host
// (ops executor) reads def.Seed to perform the seeding. Key and Rows copy
// across verbatim; a nil v3 seed maps to a nil host seed (the common case).
func mapModelSeed(in *v3.Seed) *SeedDef {
	if in == nil {
		return nil
	}
	return &SeedDef{
		Key:         in.Key,
		Rows:        in.Rows,
		OnlyIfEmpty: in.OnlyIfEmpty,
	}
}

// renderColumnDefault translates a v3 column default into a DDL-safe legacy
// ColumnDef.Default. In v3 a column `default` is a JSON value, so a bare string
// like "draft", "MXN" or "{}" is a literal VALUE — not a SQL expression — and
// must be emitted as a quoted SQL literal ('draft') to satisfy the DDL default
// whitelist. Values that already read as valid SQL (numeric, an existing
// quoted literal, or a recognised function/keyword like now() /
// gen_random_uuid() / true / false / null) pass through untouched. Numbers,
// bools and nil are handled by DefaultLiteral downstream and pass through here.
func renderColumnDefault(v any) any {
	s, ok := v.(string)
	if !ok {
		return v
	}
	if s == "" {
		return nil
	}
	if _, valid := DefaultLiteral(s); valid {
		return s
	}
	// Quote the bare literal, unless it carries characters the whitelist's
	// quoted-string form forbids (' " ; \) — leave those for validation to flag
	// rather than emit an unsafe DEFAULT expression.
	if !strings.ContainsAny(s, "'\";\\") {
		return "'" + s + "'"
	}
	return s
}

// mapNavigation copies contributions.navigation field-by-field. NavGroup and
// NavItem have the same shape in both contracts.
//
// It also RESOLVES each model-bound nav item's URL to the host dynamic-CRUD
// route (/m/<table_name>) up front, using the manifest's own models. Addon nav
// items typically declare only `model: "Customer"` (no url); without resolution
// the consumer must rebuild a model→table index from model_definitions (which
// the frontend often lacks → every item falls back to "#" and clicking does
// nothing). Resolving here makes the served nav self-contained.
func mapNavigation(m *v3.Manifest) []NavGroup {
	if m.Contributions == nil || len(m.Contributions.Navigation) == 0 {
		return nil
	}
	// model key → table name, the route the kernel also creates tables at.
	modelTable := make(map[string]string, len(m.Models))
	for _, mod := range m.Models {
		if mod.Key != "" && mod.Table != "" {
			modelTable[mod.Key] = mod.Table
		}
	}
	out := make([]NavGroup, 0, len(m.Contributions.Navigation))
	for _, g := range m.Contributions.Navigation {
		out = append(out, NavGroup{
			Title:     g.Title,
			Icon:      g.Icon,
			Target:    g.Target,
			Key:       g.Key,
			Section:   g.Section,
			Order:     copyIntPtr(g.Order),
			Items:     mapNavItems(g.Items, modelTable),
			Condition: mapCondition(g.Condition),
		})
	}
	return out
}

func mapNavItems(in []v3.NavItem, modelTable map[string]string) []NavItem {
	if len(in) == 0 {
		return nil
	}
	out := make([]NavItem, 0, len(in))
	for _, it := range in {
		url := it.URL
		if url == "" && it.Model != "" {
			if table, ok := modelTable[it.Model]; ok {
				url = "/m/" + table
			}
		}
		page := ""
		if it.AttachTo != "" {
			page = it.Page
		}
		out = append(out, NavItem{
			Key:         it.Key,
			AttachTo:    it.AttachTo,
			As:          it.As,
			Fallback:    it.Fallback,
			Order:       copyIntPtr(it.Order),
			Page:        page,
			Title:       it.Title,
			URL:         url,
			Icon:        it.Icon,
			Model:       it.Model,
			Permission:  it.Permission,
			Items:       mapNavItems(it.Items, modelTable),
			Filter:      it.Filter,
			LockedScope: it.LockedScope,
			// Kanban view-type hint rides across so the host can project it onto
			// the served TableMetadata and the SDK picks the board renderer.
			ViewType: it.ViewType,
			GroupBy:  it.GroupBy,
			// Declarative view config rides across verbatim; the host serves
			// it with the table metadata (never in the lite manifest).
			View: it.View,
			// Column/action allowlists ride across verbatim so two nav entries
			// filtering the same model can render distinct screens — see
			// v3.NavItem.Columns/Actions.
			Columns: it.Columns,
			Actions: it.Actions,
			// Screen → API caps: structured requires projected to ModelKey strings,
			// unioned with any flat requires_capabilities (table-path aliases).
			RequiresCapabilities: v3.ProjectNavRequires(it.Requires, it.RequiresCapabilities),
			// Cross-addon soft gate: the host drops the entry for orgs where the
			// referenced addon is not installed.
			Condition: mapCondition(it.Condition),
		})
	}
	return out
}

// mapSettings maps v3 settings into legacy SettingDef. v3 {key,type,label,
// default,options} → legacy {Key,Type,Label,DefaultValue,Options}. v3 has no
// Secret flag, so legacy Secret stays false.
//
// Description, OptionsSource and Ref (dynamic_select) also project onto the
// legacy def, so /api/addons/:key/settings serves them. (v3 Setting.Type
// "number" carries across as the raw type string; no special-casing.)
func mapSettings(in []v3.Setting) []SettingDef {
	if len(in) == 0 {
		return nil
	}
	out := make([]SettingDef, 0, len(in))
	for _, s := range in {
		def := SettingDef{
			Key:          s.Key,
			Label:        s.Label,
			Type:         s.Type,
			DefaultValue: s.Default,
			Scope:        s.Scope,
			VisibleWhen:  s.VisibleWhen,
			WriteOnly:    s.WriteOnly,

			Description:   s.Description,
			OptionsSource: s.OptionsSource,
			Ref:           s.Ref,
		}
		for _, o := range s.Options {
			def.Options = append(def.Options, Option{Value: o.Value, Label: o.Label})
		}
		out = append(out, def)
	}
	return out
}

// mapActions projects contributions.actions into the legacy Actions map keyed
// by target model (the same "<model>::<action>" addressing the bridge expects).
// Actions with no target model are bucketed under "" so they still register.
//
// Besides the Handler→Trigger / TargetModel dispatch core, the richer v3 Action
// surface (declarative action modals + custom federated modals) is carried over:
// Icon, Confirm, ConfirmMessage and Modal copy straight across, and each v3
// ActionField is folded into a legacy FieldDef.
//
// The legacy FieldDef carries matching JSON tags for the rich ActionField
// properties (widget / ref / placeholder / search_endpoint / item_fields /
// total / balance and the upload triplet accept / max_size / storage_path), so
// those survive the v3 → host conversion and the SDK renders the full
// declarative modal off the manifest-served action metadata. See
// mapActionFields for the per-field copy.
func mapActions(m *v3.Manifest) map[string][]ActionDef {
	if m.Contributions == nil || len(m.Contributions.Actions) == 0 {
		return nil
	}
	out := map[string][]ActionDef{}
	for _, a := range m.Contributions.Actions {
		// confirm_message alone is a confirmation intent. v3 authors often set
		// the body without the boolean (warehouse, POS); the React dispatcher
		// historically gated only on `confirm`, so a message-only action opened
		// as executable and then rendered null. Derive Confirm when a message
		// is present so host metadata and the SDK stay aligned.
		// Exception: when `modal` declares a federated custom UI, never invent
		// Confirm — the SDK must fail closed if the remote is missing instead
		// of opening a generic confirmation that hides the broken custom flow.
		// confirm_typed implies a confirmation step (the SDK renders the typed
		// field inside it).
		confirm := a.Modal == "" && (a.Confirm || a.ConfirmMessage != "" || a.ConfirmTyped != nil)
		def := ActionDef{
			Key:              a.Key,
			Name:             a.Key,
			Label:            a.Label,
			Icon:             a.Icon,
			Confirm:          confirm,
			ConfirmMessage:   a.ConfirmMessage,
			ConfirmTyped:     copyConfirmTyped(a.ConfirmTyped),
			Tone:             a.Tone,
			Modal:            a.Modal,
			Placement:        a.Placement,
			Priority:         a.Priority,
			Destructive:      a.Destructive,
			ModalWidth:       a.ModalWidth,
			RequiresState:    a.RequiresState,
			SupervisorPolicy: a.SupervisorPolicy,
			Ingest:           a.Ingest,
			Fields:           mapActionFields(a.Fields),
			Steps:            mapActionSteps(a.Steps),
			Condition:        mapCondition(a.Condition),
		}
		def.Trigger = handlerToTrigger(a.Handler)
		if a.StageAuthority != nil {
			def.StageAuthority = &StageAuthorityDef{Transitions: append([]string(nil), a.StageAuthority.Transitions...)}
		}
		if a.Idempotency != nil {
			def.Idempotency = &IdempotencyDef{KeyField: a.Idempotency.KeyField}
		}
		// Supervised action: the approval policy rides across so ExecAction can
		// park the invocation as a pending ApprovalRequest instead of dispatching.
		def.Approval = mapApprovalPolicy(a.Approval)
		out[a.TargetModel] = append(out[a.TargetModel], def)
	}
	return out
}

// mapRoutes copies contributions.routes[] onto the host carrier so the
// declarative routing table survives the v3 → host conversion.
func mapRoutes(m *v3.Manifest) []RouteDef {
	if m.Contributions == nil || len(m.Contributions.Routes) == 0 {
		return nil
	}
	out := make([]RouteDef, 0, len(m.Contributions.Routes))
	for _, r := range m.Contributions.Routes {
		out = append(out, RouteDef{
			Domain:    r.Domain,
			Match:     r.Match,
			Handler:   r.Handler,
			Priority:  r.Priority,
			Condition: mapCondition(r.Condition),
		})
	}
	return out
}

// mapCondition projects a v3 contribution Condition onto its host carrier so
// the server-side gate survives the v3 → host conversion. Nil stays nil (the
// contribution is unconditional). Org-level predicates (addon_installed /
// connector_connected / unmet) AND record-level Field/Operator/Value are all
// carried — the latter is what lets the SDK hide row actions that don't apply
// to the hovered record (credit_pending, fiscal_uuid, …).
func mapCondition(c *v3.Condition) *ConditionDef {
	if c == nil {
		return nil
	}
	return &ConditionDef{
		AddonInstalled:     c.AddonInstalled,
		ConnectorConnected: c.ConnectorConnected,
		Unmet:              c.Unmet,
		Field:              c.Field,
		Operator:           c.Operator,
		Value:              c.Value,
		Conditions:         c.Conditions,
	}
}

// mapActionSteps folds a v3 action's wizard pages onto ActionStepDefs, each
// page's fields through the same per-field copy as the flat form.
func mapActionSteps(in []v3.ActionStep) []ActionStepDef {
	if len(in) == 0 {
		return nil
	}
	out := make([]ActionStepDef, 0, len(in))
	for _, st := range in {
		out = append(out, ActionStepDef{
			Title:       st.Title,
			Description: st.Description,
			Fields:      mapActionFields(st.Fields),
		})
	}
	return out
}

// mapActionFields folds v3 ActionFields into FieldDefs the host serves to the
// SDK. v3 field.Key maps to BOTH FieldDef.Key (the tag the host/SDK read) and
// FieldDef.Name (kept for legacy consumers); Label/Type/Required/Default and
// mapOptionCondition projects a v3 static-option cascade guard onto the legacy
// carrier so it survives the v3 → host conversion and lands on the served
// modelbase.OptionDef.When. Nil stays nil (retro-compatible: no `when` block).
func mapOptionCondition(w *v3.OptionCondition) *OptionCondition {
	if w == nil {
		return nil
	}
	return &OptionCondition{
		Field: w.Field,
		In:    w.In,
		NotIn: w.NotIn,
	}
}

// mapVisibleWhen projects a v3 conditional-visibility predicate onto the legacy
// carrier so the {field, equals, in} block survives the v3 → host conversion
// and lands on the served modelbase FieldDef/ColumnDef.VisibleWhen. Nil stays
// nil (retro-compatible: no `visible_when` block = always visible).
func mapVisibleWhen(w *v3.VisibleWhen) *VisibleWhenDef {
	if w == nil {
		return nil
	}
	return &VisibleWhenDef{
		Field:  w.Field,
		Equals: w.Equals,
		In:     w.In,
		Class:  w.Class,
	}
}

func mapFieldValidation(v *v3.FieldValidation) *ValidationRule {
	if v == nil {
		return nil
	}
	if v.Regex == "" && v.Min == nil && v.Max == nil && v.Custom == "" {
		return nil
	}
	return &ValidationRule{Regex: v.Regex, Min: v.Min, Max: v.Max, Custom: v.Custom}
}

// mapImportSpec projects a v3 model's `import` block onto the legacy carrier
// the host converts into a modelbase.ImportSpec. Nil in, nil out: a model that
// declares nothing keeps the derived-spec behaviour.
func mapImportSpec(in *v3.ImportSpec) *ImportSpecDef {
	if in == nil {
		return nil
	}
	out := &ImportSpecDef{
		MaxRows:      in.MaxRows,
		SheetName:    in.SheetName,
		Instructions: append([]string(nil), in.Instructions...),
		Columns:      make([]ImportColumnDef, 0, len(in.Columns)),
	}
	for _, col := range in.Columns {
		out.Columns = append(out.Columns, ImportColumnDef{
			Key:       col.Key,
			Header:    col.Header,
			Aliases:   append([]string(nil), col.Aliases...),
			Required:  col.Required,
			Type:      col.Type,
			Example:   col.Example,
			Hint:      col.Hint,
			Generator: col.Generator,
			Transform: col.Transform,
		})
	}
	return out
}

// mapDocumentForms projects a v3 model's guided document create flow onto the
// legacy carrier. Fields go through mapActionFields, so each type's fields get
// the full action-field vocabulary (pickers, line-items, option_filter...). A
// lines step disabled with `false` is dropped; Nil stays nil.
func mapDocumentForms(df *v3.DocumentForms) *DocumentFormsDef {
	if df == nil {
		return nil
	}
	out := &DocumentFormsDef{TypeField: df.TypeField, LinesField: df.LinesField}
	for _, t := range df.Types {
		td := DocumentFormTypeDef{
			Key:         t.Key,
			Label:       t.Label,
			Description: t.Description,
			Icon:        t.Icon,
			Value:       t.Value,
			Fields:      mapActionFields(t.Fields),
			Defaults:    t.Defaults,
			Endpoint:    t.Endpoint,
			SubmitLabel: t.SubmitLabel,
			// DocumentEditor block — pure UI metadata, copied verbatim.
			Layout:       t.Layout,
			Party:        t.Party,
			Sources:      t.Sources,
			Preview:      t.Preview,
			SubmitAction: t.SubmitAction,
			CreateModel:  t.CreateModel,
		}
		if td.Fields == nil {
			td.Fields = []FieldDef{}
		}
		if t.Lines.Enabled() {
			l := *t.Lines
			td.Lines = &l
		}
		out.Types = append(out.Types, td)
	}
	return out
}

// mapFormLayout projects a v3 model's create/edit form grouping onto the legacy
// carrier so the {mode, sections} block survives the v3 → host conversion and
// lands on the served form metadata. Nil stays nil (a flat form). Section
// titles/descriptions copy across verbatim (literal or i18n key).
func mapFormLayout(fl *v3.FormLayout) *FormLayoutDef {
	if fl == nil {
		return nil
	}
	out := &FormLayoutDef{Mode: fl.Mode}
	for _, s := range fl.Sections {
		out.Sections = append(out.Sections, FormSectionDef{
			Key:         s.Key,
			Title:       s.Title,
			Description: s.Description,
			Collapsed:   s.Collapsed,
			VisibleWhen: mapVisibleWhen(s.VisibleWhen),
			Assist:      mapFormAssist(s.Assist),
		})
	}
	return out
}

func mapFormAssist(a *v3.FormAssist) *FormAssistDef {
	if a == nil {
		return nil
	}
	return &FormAssistDef{
		Provider:    a.Provider,
		Label:       a.Label,
		Description: a.Description,
		Input:       append([]string(nil), a.Input...),
		Output:      append([]string(nil), a.Output...),
		Trigger:     a.Trigger,
	}
}

// FieldOptions copy across.
//
// The rich properties — widget, ref, placeholder, search_endpoint, total,
// balance, and the nested item_fields of a line-items (type:"array") group —
// are now forwarded too. FieldDef carries matching JSON tags, so they survive
// the v3 → host conversion and the SDK (runtime-react) renders the full
// declarative modal (searchable pickers, multi-column line-items with
// totals/balance). Previously these were dropped, collapsing every rich field
// to a plain input. item_fields recurses (each item column is itself an
// ActionField).
func mapActionFields(in []v3.ActionField) []FieldDef {
	if len(in) == 0 {
		return nil
	}
	out := make([]FieldDef, 0, len(in))
	for _, f := range in {
		fd := FieldDef{
			Name:     f.Key,
			Key:      f.Key, // host/SDK key off "key"; Name kept for legacy
			Label:    f.Label,
			Type:     f.Type,
			Required: f.Required,
			Default:  f.Default,
			// Rich properties — forwarded so the declarative modal renders
			// searchable pickers and line-items grids instead of plain inputs.
			Widget:         f.Widget,
			Ref:            f.Ref,
			Multiple:       f.Multiple,
			Placeholder:    f.Placeholder,
			SearchEndpoint: f.SearchEndpoint,
			Readonly:       f.Readonly,
			Total:          f.Total,
			// Scan opts the field into camera barcode scan-to-fill (text/number
			// input or dynamic_select reference). Forwarded to modelbase.FieldDef.
			Scan: f.Scan,
			// Searchable forces/disables the searchable select combobox (nil = auto).
			Searchable: f.Searchable,
			// Upload-field properties (type:"upload") — forwarded so the host's
			// upload widget gets the accept allow-list, byte cap and storage prefix.
			Accept:      f.Accept,
			MaxSize:     f.MaxSize,
			StoragePath: f.StoragePath,
			// Remote-model visual mapping for dynamic_select — forwarded so the
			// SDK can render a thumbnail/icon/colour beside each option's label.
			LabelImage: f.LabelImage,
			LabelIcon:  f.LabelIcon,
			LabelColor: f.LabelColor,
			// ItemFields are themselves ActionFields — recurse so a line-items
			// group's columns (debit/credit/account picker) survive intact.
			ItemFields: mapActionFields(f.ItemFields),
			// LockRows forwards the fixed-rows flag so the SDK hides the
			// add-row/delete-row controls on a prefilled line-items grid.
			LockRows: f.LockRows,
			// DependsOn forwards the cascade dependency so the SDK scopes +
			// re-fetches this picker's options from the depended-on field's value.
			DependsOn: f.DependsOn,
			// OptionFilter forwards the option-hiding rules of this picker.
			OptionFilter: f.OptionFilter,
			// OptionFitment forwards the fitment declaration of this picker.
			OptionFitment: f.OptionFitment,
			// DefaultFromRecord forwards the record-seeding column(s) so the SDK
			// prefills the field from the row the action was opened on.
			DefaultFromRecord: f.DefaultFromRecord,
			// OptionsSource forwards the host-registered dynamic options provider
			// key (e.g. "connector_repos") so the host materialises the field's
			// choices from its registry at metadata-serve time.
			OptionsSource: f.OptionsSource,
			// VisibleWhen forwards the conditional-visibility predicate so the SDK
			// shows/hides this action field against the live form values.
			VisibleWhen: mapVisibleWhen(f.VisibleWhen),
			// Validation rides through so the kernel enforces regex/min/max/custom
			// on the action payload and the SDK pre-flights the same codes.
			Validation: mapFieldValidation(f.Validation),
		}
		// Options is EITHER the static value/label list (array form) OR the
		// dynamic dependent-source object (DynamicOptions). The static list rides
		// FieldDef.Options; the dynamic object rides FieldDef.OptionsConfig so the
		// {source,filter_by,value,label_ref,description} block reaches the served
		// action spec and the host's OptionsConfigResolver.
		for _, o := range f.Options.Static {
			// Static-option visual hints (icon/color/image) ride across so a
			// status/brand option list renders richly in the SDK.
			fd.Options = append(fd.Options, Option{
				Value: o.Value,
				Label: o.Label,
				Icon:  o.Icon,
				Color: o.Color,
				Image: o.Image,
				When:  mapOptionCondition(o.When),
			})
		}
		if d := f.Options.Dynamic; d != nil {
			fd.OptionsConfig = &DynamicOptionsDef{
				Type:         "dynamic",
				Source:       d.Source,
				FilterBy:     d.FilterBy,
				Value:        d.Value,
				Label:        d.Label,
				LabelRef:     d.LabelRef,
				Description:  d.Description,
				ExtraColumns: append([]string(nil), d.ExtraColumns...),
			}
		}
		if f.Balance != nil {
			fd.Balance = &FieldBalanceRule{
				DebitColumn:    f.Balance.DebitColumn,
				CreditColumn:   f.Balance.CreditColumn,
				Message:        f.Balance.Message,
				RequireNonzero: f.Balance.RequireNonzero,
			}
		}
		out = append(out, fd)
	}
	return out
}

// mapTools projects contributions.tools into legacy ToolDef. v3 tools are leaner
// ({key, description, input_schema, handler}) than the rich legacy ToolDef; only
// the fields with a clean equivalent are populated.
func mapTools(m *v3.Manifest) []ToolDef {
	if m.Contributions == nil || len(m.Contributions.Tools) == 0 {
		return nil
	}
	out := make([]ToolDef, 0, len(m.Contributions.Tools))
	for _, t := range m.Contributions.Tools {
		td := ToolDef{
			ID:          t.Key,
			Name:        t.Key,
			Description: t.Description,
		}
		if t.Handler.Type == "webhook" {
			td.Endpoint = t.Handler.URL
			if td.Endpoint == "" {
				td.Endpoint = t.Handler.Path
			}
			td.Method = t.Handler.Method
			if t.Handler.TimeoutMS > 0 {
				td.Timeout = (t.Handler.TimeoutMS + 999) / 1000
			}
		}
		td.Schema, td.InputSchema = projectToolInput(t.InputSchema)
		td.Trigger = handlerToTrigger(t.Handler)
		out = append(out, td)
	}
	return out
}

// mapSubscriptions projects contributions.subscriptions into legacy
// SubscriptionDef, reusing handlerToTrigger — the SAME wasm/native/connector
// Handler→Trigger projection mapActions already uses — so the host dispatches
// a subscription through the identical invoker/context as an action (Fase D,
// asteby-platform-continuation-2026-09-10.md §6: "reuse the same invoker and
// trusted context", no second dispatch mechanism).
func mapSubscriptions(m *v3.Manifest) []SubscriptionDef {
	if m.Contributions == nil || len(m.Contributions.Subscriptions) == 0 {
		return nil
	}
	out := make([]SubscriptionDef, 0, len(m.Contributions.Subscriptions))
	for _, s := range m.Contributions.Subscriptions {
		out = append(out, SubscriptionDef{
			Event:   s.Event,
			Trigger: handlerToTrigger(s.Handler),
			Filter:  s.Filter,
		})
	}
	return out
}

// handlerToTrigger is the shared v3 Handler → legacy ActionTrigger
// projection used by actions, tools, and subscriptions alike. Keeping this
// as ONE function is deliberate: it is the single place that decides how a
// declarative handler.type becomes a dispatchable ActionTrigger, so actions,
// tools and subscriptions can never drift into different native/wasm/
// connector semantics.
func handlerToTrigger(h v3.Handler) *ActionTrigger {
	switch h.Type {
	case "wasm", "compiled":
		// "compiled" shares the wasm dispatch seam: the host resolves the symbol
		// through Host.Invoke*, where a Go export registered with Host.LoadNative
		// (runtime/wasm/native.go) answers it exactly like a wasm export. One
		// projection, so actions, tools and subscriptions of a native module reach
		// the same tiers as an addon guest.
		return &ActionTrigger{Type: "wasm", Export: h.Function}
	case "webhook":
		return &ActionTrigger{
			Type:       "webhook",
			URL:        h.URL,
			URLRef:     h.URLRef,
			URLSetting: h.URLSetting,
			Path:       h.Path,
			Method:     h.Method,
			Signing:    copyHandlerSigning(h.Signing),
			SendRecord: append([]string(nil), h.SendRecord...),
			TimeoutMS:  h.TimeoutMS,
			Retries:    copyIntPtr(h.Retries),
			OnSuccess:  copyHandlerOnSuccess(h.OnSuccess),
		}
	case "set_fields":
		return &ActionTrigger{Type: "set_fields", Set: copyAnyMap(h.Set)}
	case "connector":
		return &ActionTrigger{Type: "connector", Connector: h.Connector, Export: h.Export}
	case "native":
		return &ActionTrigger{Type: "native", Operation: h.Operation}
	case "capability":
		return &ActionTrigger{Type: "capability", Capability: h.Capability, Input: copyStringMap(h.Input)}
	default:
		return nil
	}
}

// mapEvents derives the legacy Events list from the events this addon publishes
// (extension_points.events) plus its event:emit capabilities. Both are sources
// of truth in v3; the union keeps the legacy advisory drift-check happy.
func mapEvents(m *v3.Manifest) []string {
	seen := map[string]struct{}{}
	var out []string
	add := func(name string) {
		if name == "" {
			return
		}
		if _, ok := seen[name]; ok {
			return
		}
		seen[name] = struct{}{}
		out = append(out, name)
	}
	if m.ExtensionPoints != nil {
		for _, e := range m.ExtensionPoints.Events {
			add(e.Name)
		}
	}
	for _, c := range m.Capabilities {
		if c.Kind == "event:emit" {
			add(c.Target)
		}
	}
	return out
}

// mapLifecycle translates the v3 Lifecycle block into the legacy
// LifecycleHooks map. v3 declares a single handler function name per
// transition (install/uninstall/enable/disable) dispatched against the addon's
// wasm module; the legacy map keys those transitions to a HookDef list with a
// wasm HookTarget. The v3 upgrade ladder (UpgradeStep[]) has no single-target
// legacy equivalent and is left unmapped (the installer's upgrade path reads
// migrations, not these hooks).
func mapLifecycle(lc *v3.Lifecycle) map[string][]HookDef {
	if lc == nil {
		return nil
	}
	out := map[string][]HookDef{}
	add := func(event, fn string) {
		if fn == "" {
			return
		}
		out[event] = append(out[event], HookDef{
			Event:  event,
			Target: HookTarget{Type: "wasm", Function: fn},
		})
	}
	add("install", lc.Install)
	add("uninstall", lc.Uninstall)
	add("enable", lc.Enable)
	add("disable", lc.Disable)
	if len(out) == 0 {
		return nil
	}
	return out
}

// mapI18n maps the v3 i18n bundle pointer into the legacy lang-keyed map. The
// v3 bundles reference file PATHS only — the actual translation strings live in
// the bundle files and are loaded at runtime, NOT carried in the manifest. So
// we produce a map keyed by locale with empty inner maps purely so length /
// presence checks on Manifest.I18n behave, without fabricating any translation
// content.
func mapI18n(i *v3.I18n) map[string]map[string]string {
	if i == nil || len(i.Bundles) == 0 {
		return nil
	}
	out := make(map[string]map[string]string, len(i.Bundles))
	for _, b := range i.Bundles {
		if b.Locale == "" {
			continue
		}
		out[b.Locale] = map[string]string{}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// mapMetadataI18n copies the v3 metadata.i18n catalog localizations into the
// internal map. Unlike mapI18n (app-UI bundle pointers), these carry the actual
// localized name/description/features inline, so the hub can store + serve them
// without reading any bundle file.
func mapMetadataI18n(in map[string]v3.MetadataLocale) map[string]MetadataLocale {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]MetadataLocale, len(in))
	for locale, l := range in {
		if locale == "" {
			continue
		}
		out[locale] = MetadataLocale{
			Name:        l.Name,
			Description: l.Description,
			Features:    l.Features,
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// deriveBackend synthesises a BackendSpec from the handlers a v3 manifest
// declares. A v3 manifest cannot carry an explicit top-level "backend" block
// (the JSON schema is additionalProperties:false), so the backend spec must be
// derived from WASM handler references in actions, subscriptions, API routes,
// and lifecycle hooks.
//
// If ANY handler in those sources has type "wasm" a BackendSpec{Runtime:"wasm"}
// is returned with Exports set to the deduplicated set of function names
// declared by those handlers. The Entry defaults to the conventional path
// "backend/backend.wasm" when none of the handlers specify a URL (v3 Handler
// does not carry an Entry path; the bundle loader uses the default).
//
// Returns nil when no wasm handler is declared — the caller then leaves
// Manifest.Backend nil, which preserves the legacy webhook behaviour.
func deriveBackend(m *v3.Manifest) *BackendSpec {
	seen := map[string]struct{}{}
	var exports []string
	add := func(fn string) {
		if fn == "" {
			return
		}
		if _, ok := seen[fn]; ok {
			return
		}
		seen[fn] = struct{}{}
		exports = append(exports, fn)
	}
	// compiledFns are the Go exports of a compiled-in module (handler.type
	// "compiled"). They never create a wasm backend on their own (a pure compiled
	// module has none); when the manifest ALSO declares wasm handlers they join
	// the whitelist, so the legacy export cross-check does not reject them.
	var compiledFns []string
	addCompiled := func(fn string) {
		if fn != "" {
			compiledFns = append(compiledFns, fn)
		}
	}

	if m.Contributions != nil {
		// API routes dispatch through the same WASM export whitelist as actions.
		for _, route := range m.Contributions.API {
			if prefix, fn, found := strings.Cut(route.Do, ":"); found && (prefix == "wasm" || prefix == "compiled") {
				if prefix == "wasm" {
					add(fn)
				} else {
					addCompiled(fn)
				}
			}
		}
		for _, a := range m.Contributions.Actions {
			if a.Handler.Type == "wasm" {
				add(a.Handler.Function)
			} else if a.Handler.Type == "compiled" {
				addCompiled(a.Handler.Function)
			}
		}
		for _, s := range m.Contributions.Subscriptions {
			if s.Handler.Type == "wasm" {
				add(s.Handler.Function)
			} else if s.Handler.Type == "compiled" {
				addCompiled(s.Handler.Function)
			}
		}
		for _, t := range m.Contributions.Tools {
			if t.Handler.Type == "wasm" {
				add(t.Handler.Function)
			} else if t.Handler.Type == "compiled" {
				addCompiled(t.Handler.Function)
			}
		}
	}

	// Provided capabilities: a wasm provider's function is invoked by the host
	// when ANOTHER addon's handler.type=capability resolves to this addon, so
	// it must be whitelisted exactly like an action's own handler.
	for _, pc := range m.ProvidesCapabilities {
		if pc.Handler.Type == "wasm" {
			add(pc.Handler.Function)
		} else if pc.Handler.Type == "compiled" {
			addCompiled(pc.Handler.Function)
		}
	}

	// Connector lookups/health-checks: a credential's options_source (populates
	// a dynamic_select at config time) and a connector's test_export ("test
	// connection") are wasm exports the host invokes, so they must be in the
	// whitelist the runtime dispatches against (runtime/wasm invokeImpl).
	for _, c := range m.Connectors {
		add(c.TestExport)
		// Setup action blocks ("Crear orden de prueba") are invoked the same way.
		for _, fn := range v3.FormLayoutBlockExports(c.FormLayout) {
			add(fn)
		}
		for _, cr := range c.Credentials {
			if cr.Type == "dynamic_select" {
				add(cr.OptionsSource)
			}
		}
	}

	// Edge device events: an EdgeDeviceEvent.Do carrying the "wasm:" prefix is
	// a wasm export the host's edge gateway invokes once it has validated an
	// inbound device frame, so it must be in the whitelist the runtime
	// dispatches against — same reasoning as a Connector's test_export/
	// options_source above. Commands carry no handler of their own (the
	// addon issues them from its own action handlers, already covered by the
	// contributions.actions loop), so there is nothing to add for those.
	for _, d := range m.EdgeDevices {
		for _, ev := range d.Events {
			if prefix, fn, found := strings.Cut(ev.Do, ":"); found && (prefix == "wasm" || prefix == "compiled") {
				if prefix == "compiled" {
					addCompiled(fn)
				} else {
					add(fn)
				}
			}
		}
	}

	// Setup/health handlers: check, records and health handlers of type wasm
	// are invoked by the host like action handlers, so their functions join
	// the export surface (and the hub scanner verifies the module has them).
	if m.Contributions != nil {
		for _, fn := range v3.SetupWasmExports(m.Contributions.Setup, m.Contributions.Health) {
			add(fn)
		}
	}

	// Backfill handlers: a Backfill.Do carrying the "wasm:" prefix is invoked
	// once per enumerated key by the host's backfill runner, so it must be in
	// the whitelist the runtime dispatches against — same reasoning as an edge
	// device event's Do above. In the common case the target is an export the
	// contributions loop already added (the addon points its sweep at the very
	// subscription handler that keeps the projection current), and `add` is
	// idempotent, so this only matters for a dedicated backfill-only export.
	for _, b := range m.Backfills {
		if prefix, fn, found := strings.Cut(b.Do, ":"); found && (prefix == "wasm" || prefix == "compiled") {
			if prefix == "compiled" {
				addCompiled(fn)
			} else {
				add(fn)
			}
		}
	}

	// Tier-3 formulas: a model formula with tier 3 names a "wasm:<export>"
	// handler the compute engine invokes in the model's BeforeCreate /
	// BeforeUpdate (dynamic/compute.go, via the host FormulaInvoker). It must
	// be in the whitelist too, or the host refuses the call ("not in
	// backend.exports") and the formula never runs.
	for _, md := range m.Models {
		for _, f := range md.Formulas {
			if f.Tier != 3 {
				continue
			}
			if prefix, fn, found := strings.Cut(f.Handler, ":"); found && (prefix == "wasm" || prefix == "compiled") {
				if prefix == "compiled" {
					addCompiled(fn)
				} else {
					add(fn)
				}
			}
		}
	}

	// Lifecycle hooks declared with wasm function names also contribute
	// to the export list so the wasm host can resolve them at dispatch time.
	if m.Lifecycle != nil {
		for _, fn := range []string{
			m.Lifecycle.Install,
			m.Lifecycle.Uninstall,
			m.Lifecycle.Enable,
			m.Lifecycle.Disable,
		} {
			// Lifecycle fields hold just a function name (no type field).
			// Only add them when there is already a wasm backend implied by
			// contributions, to avoid promoting a pure-webhook addon.
			if fn != "" && len(seen) > 0 {
				add(fn)
			}
		}
	}

	if len(exports) > 0 {
		for _, fn := range compiledFns {
			add(fn)
		}
	}
	if len(exports) == 0 {
		return nil
	}
	spec := &BackendSpec{
		Runtime: "wasm",
		Entry:   "backend/backend.wasm",
		Exports: exports,
	}
	spec.Concurrency = WasmConcurrencyFromV3(m)
	return spec
}

// WasmConcurrencyFromV3 is the number of parallel wasm instances per
// installation a v3 manifest asks for: runtime.wasm.concurrency when declared,
// else DefaultAPIConcurrency for an addon that serves contributions.api routes
// (a store's shoppers hit them concurrently and one serialised instance turns a
// page's parallel reads into a queue), else 0 (the host default). Hosts that
// build a BackendSpec themselves (an addon whose only wasm entry points are API
// routes, schedules or webhooks gets no kernel-derived Backend) should set
// BackendSpec.Concurrency from it.
func WasmConcurrencyFromV3(m *v3.Manifest) int {
	switch {
	case m == nil:
		return 0
	case m.Runtime != nil && m.Runtime.WASM != nil && m.Runtime.WASM.Concurrency > 0:
		return min(m.Runtime.WASM.Concurrency, MaxConcurrency)
	case m.Contributions != nil && len(m.Contributions.API) > 0:
		return DefaultAPIConcurrency
	}
	return 0
}

// mapSignature maps the v3 detached-signature block into the legacy Signature.
// The shapes overlap only on Algorithm / Value / SignedAt; v3 has no developer
// identity / verified / digest / per-entry checksums, so those legacy fields
// stay zero (the security package treats an absent/empty Value as "unsigned").
func mapSignature(s *v3.Signature) *Signature {
	if s == nil {
		return nil
	}
	return &Signature{
		Algorithm: s.Algorithm,
		Value:     s.Value,
		SignedAt:  s.SignedAt,
	}
}

// mapModelRules folds v3 cross-record rules onto ModelDefinition.Rules.
func mapModelRules(in []v3.CrossRule) []CrossRuleDef {
	if len(in) == 0 {
		return nil
	}
	out := make([]CrossRuleDef, 0, len(in))
	for _, r := range in {
		out = append(out, CrossRuleDef{Kind: r.Kind, ErrorKey: r.ErrorKey, Ref: r.Ref, Parent: r.Parent,
			Require: r.Require, Sum: r.Sum, Max: r.Max, Where: r.Where, Columns: r.Columns, Field: r.Field, OnMissingParent: r.OnMissingParent, Enforce: r.Enforce})
	}
	return out
}

// mapProvidesCapabilities projects v3 provides_capabilities[] onto the host
// form, reusing handlerToTrigger so the provider's dispatch target survives the
// same way an action's does.
func mapProvidesCapabilities(in []v3.ProvidedCapability) []CapabilityProviderDef {
	if len(in) == 0 {
		return nil
	}
	out := make([]CapabilityProviderDef, 0, len(in))
	for _, pc := range in {
		out = append(out, CapabilityProviderDef{
			Key:       pc.Key,
			Label:     pc.Label,
			Trigger:   handlerToTrigger(pc.Handler),
			Input:     copyStringMap(pc.Input),
			Countries: append([]string(nil), pc.Countries...),
		})
	}
	return out
}

func copyConfirmTyped(in *v3.ConfirmTyped) *v3.ConfirmTyped {
	if in == nil {
		return nil
	}
	out := *in
	return &out
}

func copyAnyMap(in map[string]any) map[string]any {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]any, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

func copyIntPtr(p *int) *int {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

func copyHandlerSigning(in *v3.HandlerSigning) *v3.HandlerSigning {
	if in == nil {
		return nil
	}
	out := *in
	return &out
}

func copyHandlerOnSuccess(in *v3.HandlerOnSuccess) *v3.HandlerOnSuccess {
	if in == nil {
		return nil
	}
	return &v3.HandlerOnSuccess{Set: copyAnyMap(in.Set)}
}

func copyStringMap(in map[string]string) map[string]string {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

// mapModelSnapshots folds a v3 model's snapshots onto the legacy slice.
func mapModelSnapshots(in []v3.Snapshot) []SnapshotDef {
	if len(in) == 0 {
		return nil
	}
	out := make([]SnapshotDef, 0, len(in))
	for _, s := range in {
		out = append(out, SnapshotDef{From: s.From, Fields: s.Fields})
	}
	return out
}

// mapColumnGrant projects a v3 Column.grant (nil when absent).
func mapColumnGrant(g *v3.GrantBinding) *GrantDef {
	if g == nil {
		return nil
	}
	return &GrantDef{Policy: g.Policy, Sets: g.Sets, ContextEq: g.ContextEq, ContextGte: g.ContextGte}
}

// attachRuleGuards projects contributions.rules[] with then.kind
// request_approval onto the ModelDefinition they target as inverted
// ConstraintDefs (ErrorKey "rule:<key>"), so the dynamic engine parks the write
// for approval through the same machinery as a column constraint.
func attachRuleGuards(defs []ModelDefinition, m *v3.Manifest) {
	if m.Contributions == nil {
		return
	}
	for _, r := range m.Contributions.Rules {
		if r.Then.Kind != "request_approval" || r.Then.Approval == nil {
			continue
		}
		for i := range defs {
			if defs[i].ModelKey != r.Model {
				continue
			}
			pol := mapApprovalPolicy(r.Then.Approval)
			if pol.Label == "" {
				pol.Label = r.Then.Message
			}
			g := ConstraintDef{
				Expr:        r.When,
				ErrorKey:    "rule:" + r.Key,
				OnViolation: "request_approval",
				Approval:    pol,
				Invert:      true,
			}
			if r.EnabledSetting != "" {
				g.EnabledSetting = r.EnabledSetting
				g.AddonKey = m.Metadata.Key
			}
			defs[i].RuleGuards = append(defs[i].RuleGuards, g)
		}
	}
}

// peerRequirement projects a compatibility.requires entry that names a peer
// addon (not the reserved kernel / sdk / runtime ranges). A trailing "?" on
// the key ("mercadopago?") marks it optional, same as Optional=true.
func peerRequirement(r v3.Requirement) (AddonRequirement, bool) {
	key := strings.TrimSpace(r.Key)
	optional := r.Optional
	if strings.HasSuffix(key, "?") {
		key = strings.TrimSpace(strings.TrimSuffix(key, "?"))
		optional = true
	}
	if key == "" || IsReservedRequirementKey(key) {
		return AddonRequirement{}, false
	}
	return AddonRequirement{Key: key, Range: strings.TrimSpace(r.Version), Optional: optional}, true
}

// projectToolInput keeps the tool's full JSON Schema (deep-copied) and also
// flattens its top-level properties into ToolInputParam (type, description,
// required, default, example), sorted by name, for hosts that normalize inputs.
// A nil/empty schema yields (nil, nil).
func projectToolInput(schema map[string]interface{}) (map[string]any, []ToolInputParam) {
	if len(schema) == 0 {
		return nil, nil
	}
	var full map[string]any
	if raw, err := json.Marshal(schema); err == nil {
		_ = json.Unmarshal(raw, &full)
	}
	if full == nil {
		return nil, nil
	}
	props, _ := full["properties"].(map[string]any)
	req := map[string]bool{}
	if rs, ok := full["required"].([]any); ok {
		for _, r := range rs {
			if s, ok := r.(string); ok {
				req[s] = true
			}
		}
	}
	names := make([]string, 0, len(props))
	for n := range props {
		names = append(names, n)
	}
	sort.Strings(names)
	var params []ToolInputParam
	for _, n := range names {
		p, _ := props[n].(map[string]any)
		typ, _ := p["type"].(string)
		desc, _ := p["description"].(string)
		ip := ToolInputParam{Name: n, Type: typ, Description: desc, Required: req[n]}
		if d, ok := p["default"]; ok {
			ip.DefaultValue = fmt.Sprint(d)
		}
		params = append(params, ip)
	}
	return full, params
}

// OwnerManaged reporta si el kernel aísla las filas del modelo por dueño de datos (v3.ScopeKind.OwnerManaged sobre su Scope: tenant
// por omisión, group excluido). Es la ÚNICA lectura de la clase efectiva del modelo para la columna data_owner_id; el kernel no
// decide por addon ni por vertical.
func (d ModelDefinition) OwnerManaged() bool { return v3.ScopeKind(d.Scope).OwnerManaged() }
