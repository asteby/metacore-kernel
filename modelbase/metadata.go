package modelbase

// This file holds the public, framework-agnostic metadata shapes that the
// frontend DynamicTable / DynamicModal / DynamicSearch components consume via
// JSON. The JSON tags are load-bearing and MUST NOT drift from the frontend
// contract.
//
// App-specific concerns (e.g. branch-scoped filtering) are intentionally NOT
// represented here — apps layer those on via their own interfaces.
// TODO(apps): models needing branch scoping implement BranchScoper in their
// own package, not the kernel.

// TableMetadata describes a table view rendered by the frontend.
type TableMetadata struct {
	Title             string      `json:"title"`
	Columns           []ColumnDef `json:"columns"`
	SearchColumns     []string    `json:"searchColumns,omitempty"`
	Filters           []FilterDef `json:"filters,omitempty"`
	Actions           []ActionDef `json:"actions,omitempty"`
	EnableCRUDActions bool        `json:"enableCRUDActions,omitempty"`
	PerPageOptions    []int       `json:"perPageOptions,omitempty"`
	DefaultPerPage    int         `json:"defaultPerPage,omitempty"`
	// DefaultSortBy / DefaultSortOrder declare the list order used when the
	// request names no (valid) sortBy — e.g. runs by started_at, events by
	// occurred_at, when created_at is not the meaningful clock. The column must
	// be a declared column; the order is "asc" or "desc" (default "desc").
	// Empty keeps the kernel default (newest first on created_at →
	// occurred_at → updated_at). Honored by query.Builder.
	DefaultSortBy     string `json:"defaultSortBy,omitempty"`
	DefaultSortOrder  string `json:"defaultSortOrder,omitempty"`
	SearchPlaceholder string `json:"searchPlaceholder,omitempty"`

	// TitleField / SubtitleField name the columns that head a record in the
	// detail page and the mobile card (mirror manifest.ModelDefinition). The
	// host copies them from the model definition when serving; empty keeps the
	// SDK's heuristic. Pure UI.
	TitleField    string `json:"title_field,omitempty"`
	SubtitleField string `json:"subtitle_field,omitempty"`

	// CurrencyField names the text column holding the ISO currency of each
	// row's money values (see dynamic.ModelCurrencyField). Served at the root so
	// a client can resolve the row currency of a record without re-deriving the
	// rule; the same key is stamped on each money column's StyleConfig. Empty =
	// the model has no per-row currency.
	CurrencyField string `json:"currency_field,omitempty"`

	// SearchRefs names foreign-key columns (ColumnDef.Ref set) the free-text
	// search reaches THROUGH: a term matches a row when it matches the
	// referenced record's own search columns (e.g. an order found by its
	// customer's name, a work order by its vehicle's plate). The FK itself is
	// never ILIKE'd. Resolved by dynamic.Service.List into query.RefSearch;
	// hosts that do not set it keep today's behaviour.
	SearchRefs []string `json:"searchRefs,omitempty"`

	// Relations are the inverse 1:N / N:M edges the frontend renders as
	// "related records" panels on a detail page (e.g. a Customer's vehicles,
	// addresses and attachments). Populated by the metadata service from the
	// model's HasRelations / manifest-declared relations — empty for flat
	// models, so the field is omitted from their served payload. The JSON tag
	// is load-bearing: it MUST match what the SDK's <DynamicRelations> reads.
	Relations []RelationMeta `json:"relations,omitempty"`

	// FormLayout declares declarative grouping for the model's create/edit form —
	// collapsible sections on one scroll (mode "sections") or a step wizard (mode
	// "steps"). Fields bind to a section/step via FieldDef.Section. Populated by
	// the metadata service from the manifest-declared form_layout; nil for models
	// that ship a flat form. Pure UI metadata; the DDL/write planes ignore it.
	FormLayout *FormLayout `json:"form_layout,omitempty"`

	// Import declares the model's spreadsheet-import columns — the single
	// source of truth for the generated template and for parsing the filled
	// file back in. Nil on the served payload for models that neither declare
	// a spec nor have importable form fields; the SDK hides the import action
	// in that case. See import.go.
	Import *ImportSpec `json:"import,omitempty"`

	// Singleton marks a model that holds at most one row per organization
	// (settings, profile). The UI renders a settings form bound to
	// GET/PUT /dynamic/:model/current instead of a table. Set by the metadata
	// service for models implementing modelbase.Singleton or marked with
	// modelbase.MarkSingleton; a model may also set it in DefineTable.
	Singleton bool `json:"singleton,omitempty"`

	// AppendOnly marks the model as an append-only ledger (manifest
	// Model.append_only): rows are created and read, never edited or deleted, so
	// the SDK hides the edit and delete affordances. The server refuses the
	// writes regardless (dynamic.ErrAppendOnly). Set by the host from the
	// manifest; omitted for ordinary models.
	AppendOnly bool `json:"append_only,omitempty"`

	// ReadOnly marks a view-backed model (manifest Model.view): rows are listed
	// and read, never created, edited or deleted, so the SDK hides those
	// affordances. The server refuses the writes regardless (dynamic.ErrReadOnly).
	ReadOnly bool `json:"read_only,omitempty"`

	// Audit names the row keys that answer "when and who" for every change to a
	// record of this model, so the SDK can render "Creado por / Modificado por /
	// fecha" without the manifest declaring those columns. Each field holds the
	// ROW KEY (the column name) a UI reads from a record returned by the dynamic
	// API, and is empty when the model does not carry that column (an
	// append_only ledger has no updated_*/deleted_*). The *_by values are user
	// ids (dynamic.SystemActorID for unattended work); the UI resolves them to
	// names. Read-only by contract: the kernel stamps them and discards client
	// values. See docs/audit-columns.md.
	Audit *AuditMeta `json:"audit,omitempty"`

	// UniqueIndexes lists the model's unique indexes (composite and partial
	// ones; single-column ones also show on ColumnDef.Unique). Optional.
	UniqueIndexes []UniqueIndexMeta `json:"unique_indexes,omitempty"`

	// DocumentForms declares the guided, per-document-type create flow (cards
	// per type, fields per type, optional line-items step) the SDK renders
	// instead of the generic create modal. Nil for ordinary models, so the field
	// is omitted from their payload. Set by the model's DefineTable, by
	// HasDocumentForms, or by the host from the manifest (see
	// dynamic.DeriveDocumentForms). Pure UI metadata; the write plane ignores it.
	// See docs/document-forms.md.
	DocumentForms *DocumentForms `json:"document_forms,omitempty"`
}

// AuditMeta is the served description of a model's audit columns.
// UniqueIndexMeta is a declared unique index spanning one or more columns.
// Partial marks a predicate index (e.g. WHERE deleted_at IS NULL). Optional
// metadata used to derive the inbound match candidates.
type UniqueIndexMeta struct {
	Columns []string `json:"columns"`
	Partial bool     `json:"partial,omitempty"`
}

type AuditMeta struct {
	CreatedAt string `json:"created_at,omitempty"`
	CreatedBy string `json:"created_by,omitempty"`
	UpdatedAt string `json:"updated_at,omitempty"`
	UpdatedBy string `json:"updated_by,omitempty"`
	DeletedAt string `json:"deleted_at,omitempty"`
	DeletedBy string `json:"deleted_by,omitempty"`
}

// FormLayout is the served grouping spec for a model's create/edit form. Mode
// "sections" renders Sections as titled, collapsible blocks on one scroll; mode
// "steps" renders them as a wizard (the SDK validates step-by-step). A field
// binds to a section/step via FieldDef.Section == FormSection.Key; unbound
// fields fall into an implicit "General" block. It mirrors manifest/v3 FormLayout
// so the block round-trips byte-for-byte through the host's served metadata.
type FormLayout struct {
	// Mode is "sections" (collapsible blocks, default) or "steps" (wizard).
	Mode string `json:"mode"`
	// Sections is the ordered list of blocks/steps.
	Sections []FormSection `json:"sections"`
}

// FormSection is one block of the create/edit form, reused for both a
// collapsible section and a wizard step. Title/Description may already be
// localized by the host's transformer or carry an i18n key the SDK resolves.
type FormSection struct {
	Key         string `json:"key"`
	Title       string `json:"title,omitempty"`
	Description string `json:"description,omitempty"`
	Collapsed   bool   `json:"collapsed,omitempty"`
	// VisibleWhen hides the whole section when the predicate is false against the
	// live form values (same {field, equals?, in?} shape as a field's
	// visible_when). Nil = always visible. The SDK does the show/hide.
	VisibleWhen *VisibleWhen `json:"visible_when,omitempty"`
	// Assist is the AI-assisted step the SDK renders inside this section
	// (provider panel + progress + merge of the returned fields). Nil = plain.
	Assist *FormAssist `json:"assist,omitempty"`
}

// FormAssist is the served declaration of an AI-assisted form step.
type FormAssist struct {
	Provider    string   `json:"provider"`
	Label       string   `json:"label,omitempty"`
	Description string   `json:"description,omitempty"`
	Input       []string `json:"input,omitempty"`
	Output      []string `json:"output,omitempty"`
	Trigger     string   `json:"trigger,omitempty"`
}

// RelationMeta is one inverse relation projected onto served TableMetadata so
// the SDK can render a related-records panel without per-app wiring. It mirrors
// the relation vocabulary the addon declares in its manifest (and that compiled
// models expose via HasRelations); the JSON tags match manifest.RelationDef /
// manifest/v3 ModelRelation so the value round-trips byte-for-byte through the
// host's metadata payload.
//
// Scope carries a static equality filter applied to the child query, which is
// what makes polymorphic children addressable (e.g. {"owner_model":"Customer"}
// on a shared attachments table). Empty Scope = no extra filter.
type RelationMeta struct {
	Name       string            `json:"name"`
	Kind       string            `json:"kind"` // "one_to_many" | "many_to_many"
	Through    string            `json:"through"`
	ForeignKey string            `json:"foreign_key"`
	Scope      map[string]string `json:"scope,omitempty"`
	Label      string            `json:"label,omitempty"`
	// Readonly declares that the relation panel must not allow create/edit/delete
	// of child rows (e.g. an append-only ledger like an inventory kardex).
	// Projected from manifest/v3 ModelRelation.readonly. Pure UI.
	Readonly bool `json:"readonly,omitempty"`
	// Embed declares a COMPOSITION relation (a document's lines): the SDK's
	// record modal renders its children inline as a sub-table. Opt-in — a modal
	// embeds ONLY relations carrying this flag, so a parent with a large
	// independently-managed child collection stays cheap to open. Projected
	// from manifest/v3 ModelRelation.embed. Pure UI.
	Embed bool `json:"embed,omitempty"`
	// CreateInline declares that the create form captures this relation's child
	// rows together with the parent: the SDK posts them under
	// `_children.<name>` and the kernel writes parent + children in one call.
	// Only on one_to_many + embed relations. Projected from manifest/v3
	// ModelRelation.create_inline.
	CreateInline bool `json:"create_inline,omitempty"`
	// Min is the minimum number of child rows the create form must carry
	// (only with CreateInline).
	Min int `json:"min,omitempty"`
	// Addon is the owner addon of the child model (Through) when it is not the
	// parent's own; empty = same addon. Projected from v3 ModelRelation.addon.
	Addon string `json:"addon,omitempty"`
	// Widget is the frontend relation widget key that renders this relation
	// instead of the default sub-table. Pure UI; projected from
	// v3 ModelRelation.widget.
	Widget string `json:"widget,omitempty"`
	// Summary is the virtual list column that summarizes this relation's child
	// rows (also served as a ColumnDef of type relation_summary). Projected
	// from manifest/v3 ModelRelation.summary.
	Summary *RelationSummary `json:"summary,omitempty"`
}

// ColumnDef describes a single column in a TableMetadata.
type ColumnDef struct {
	Key            string                 `json:"key"`
	Label          string                 `json:"label"`
	Type           string                 `json:"type"`
	Sortable       bool                   `json:"sortable,omitempty"`
	Filterable     bool                   `json:"filterable,omitempty"`
	Options        []OptionDef            `json:"options,omitempty"`
	UseOptions     bool                   `json:"useOptions,omitempty"`
	CellStyle      string                 `json:"cellStyle,omitempty"`
	StyleConfig    map[string]interface{} `json:"styleConfig,omitempty"`
	Tooltip        string                 `json:"tooltip,omitempty"`
	Description    string                 `json:"description,omitempty"`
	BasePath       string                 `json:"basePath,omitempty"`
	DisplayField   string                 `json:"displayField,omitempty"`
	IconField      string                 `json:"iconField,omitempty"`
	RelationPath   string                 `json:"relationPath,omitempty"`
	SearchEndpoint string                 `json:"searchEndpoint,omitempty"`
	Hidden         bool                   `json:"hidden,omitempty"`
	// Visibility scopes where the column renders (see manifest/v3
	// Column.visibility): "" / "all" everywhere, "table" list table only,
	// "modal" form only, "list" API payloads only. The SDK reads it through
	// its column-visibility helpers. Pure UI.
	Visibility string `json:"visibility,omitempty"`
	// DisplayFor names the relation column (one with Ref) this column is the
	// denormalized display text of; the SDK does not render it twice in the
	// record detail. CardRole is the column's role in the mobile record card:
	// title|subtitle|metric|status|hidden. Mirror manifest.ColumnDef (same JSON
	// keys, so the round-trip is lossless); pure UI.
	DisplayFor string `json:"display_for,omitempty"`
	CardRole   string `json:"card_role,omitempty"`
	// Readonly marks a SYSTEM-GENERATED column (see manifest/v3 Column.readonly):
	// the host projects it so form derivation excludes it from create and marks
	// it read-only in edit. The column still renders in tables/detail. Pure UI.
	Readonly bool `json:"readonly,omitempty"`

	// Required, Unique, Generated, Protected and Default mirror the declared
	// manifest column (DDL/write-gate facts) so a consumer of the served
	// metadata, e.g. the inbound target catalogue, can tell which columns an
	// integration may write and which identify a row. Generated is the STORED
	// expression (non-empty = never writable); Protected is the server-enforced
	// write gate. All optional; zero values keep the legacy shape.
	Required  bool   `json:"required,omitempty"`
	Unique    bool   `json:"unique,omitempty"`
	Generated string `json:"generated,omitempty"`
	Protected bool   `json:"protected,omitempty"`
	Default   any    `json:"default,omitempty"`

	// ReadPermission, when set, is the permission a caller must hold to read
	// this column. The dynamic runtime removes it from every read of a caller
	// without it and rejects filters/sorts over it (dynamic.ReadMask); hosts
	// can prune the served metadata with dynamic.ReadMask.TableMeta.
	ReadPermission string `json:"readPermission,omitempty"`
	// WritePermission, when set, is the permission a caller must hold to change
	// this column (enforced by dynamic.Service Create/Update; see
	// Service.ColumnWriteMask for the per-caller list a client renders read-only).
	WritePermission string `json:"writePermission,omitempty"`
	// Ref is the foreign-key target model the column points at (e.g.
	// "customers", "addon_tickets.comments"). When populated, the SDK
	// resolves the column's options against `/api/options/:Ref?field=id`
	// instead of falling back to a hand-wired SearchEndpoint or hardcoded
	// Options. Authors set Ref directly on compiled models; for addons it
	// is auto-derived by the metadata service from
	// `manifest.ModelDefinition.Relations` so a column named `customer_id`
	// targeting a belongs-to relation reports Ref="customers" without any
	// per-column declaration.
	Ref string `json:"ref,omitempty"`
	// Multiple opts a Ref column into the MULTI-select picker (SDK
	// DynamicMultiSelectField) instead of the default single-value
	// dynamic_select — the column's value is a plain JSON array of target
	// ids, so the backing column must be a jsonb (array-shaped) type. Mirrors
	// manifest/v3 Column.multiple. Only meaningful alongside Ref; pure UI
	// metadata, ignored by the DDL plane.
	Multiple bool `json:"multiple,omitempty"`
	// OptionsSource names a DYNAMIC options provider (e.g.
	// "registered_models", "installed_addons") the HOST resolves when serving
	// this metadata: it materialises the provider's localized value/label list
	// onto Options (and typically sets UseOptions) so the SDK renders a select
	// / multi-select filter without the manifest hardcoding choices. The
	// kernel only carries the key (mirrors manifest/v3 Column.options_source —
	// json tag matches the v3 contract so it round-trips); providers are
	// host-registered, and an unknown key simply leaves Options empty.
	OptionsSource string `json:"options_source,omitempty"`
	// DependsOn names a SIBLING field whose current value supplies the cascade
	// `filter_value` of this column's dependent picker. Mirrors manifest/v3
	// Column.depends_on (json `depends_on`) so the SDK scopes + re-fetches the
	// dynamic_select options when the depended-on field changes. Empty = no
	// cascade (lists everything). Pure UI metadata; the DDL plane ignores it.
	DependsOn string `json:"depends_on,omitempty"`
	// Scan opts the column's form field into CAMERA BARCODE SCANNING (see
	// FieldDef.Scan). Carried through DeriveFormFields onto the served FieldDef so
	// an auto-CRUD create/edit input (e.g. a product SKU) gets a scan button.
	// Pure UI metadata; the DDL plane ignores it. Empty = no scan affordance.
	Scan bool `json:"scan,omitempty"`
	// OptionsConfig carries the DYNAMIC options DECLARATION (source / filter_by /
	// value / label_ref / description) for a dependent picker — the object form
	// of the v3 `options` block. The host reads it off the served metadata to
	// build the OptionsConfigResolver entry that the kernel's Service.Options
	// uses (scope by filter_by, project description, resolve label from
	// label_ref). It is distinct from the STATIC Options list above: a column
	// declares EITHER a static enum OR a dynamic source, never both. Nil = no
	// dynamic source. Pure UI/query metadata; the DDL plane ignores it.
	OptionsConfig *FieldOptionsConfig `json:"optionsConfig,omitempty"`
	// VisibleWhen declares CONDITIONAL VISIBILITY for the column when it is
	// projected into the create/edit modal (form derivation copies it onto the
	// served FieldDef). Nil = always visible. Pure UI metadata; the DDL plane
	// ignores it. See VisibleWhen.
	VisibleWhen *VisibleWhen `json:"visible_when,omitempty"`
	// Section assigns the column, when projected into the create/edit modal, to a
	// form_layout section/step by its key (form derivation copies it onto the
	// served FieldDef). Empty = the implicit "General" block. Pure UI metadata;
	// the DDL plane ignores it.
	Section string `json:"section,omitempty"`
	// Validation declares server-side input constraints that the SDK can
	// also pre-flight in the form layer. Strings prefixed with `$org.`
	// (e.g. `$org.tax_id_validator`) are resolved at runtime against the
	// current organization's config — keeping fiscal/regional rules out of
	// the kernel and out of the SDK.
	Validation *ValidationRule `json:"validation,omitempty"`
	// OptionFilter hides options of this column's relation / dynamic picker
	// (e.g. cancelled invoices in a payments selector). The SDK applies it
	// client-side over the extra columns the options endpoint returns, so the
	// column's OptionsConfig must list them in ExtraColumns. Pure UI metadata.
	OptionFilter OptionFilter `json:"option_filter,omitempty"`
	// OptionFitment flags or hides the options of this picker that the
	// organization's fitment rules do not accept for a subject chosen in another
	// field of the form. Mirrors manifest/v3 Column.option_fitment. Pure UI metadata.
	OptionFitment *OptionFitment `json:"option_fitment,omitempty"`
}

// VisibleWhen is a single-sibling conditional-visibility predicate the SDK
// evaluates against the current create/edit form values. Field names the OTHER
// form field whose value drives visibility; the owning field is shown when that
// value satisfies Equals (exact string match) OR is a member of In (any-of).
// Exactly one of Equals / In is meaningful — when both are set In wins. Empty
// (no Field) is a no-op (always visible). It mirrors manifest/v3 VisibleWhen so
// the block round-trips byte-for-byte through the host's served metadata.
type VisibleWhen struct {
	// Field is the sibling field key whose value drives this field's visibility.
	Field string `json:"field"`
	// Equals shows the owning field when the sibling value == this string.
	Equals string `json:"equals,omitempty"`
	// In shows the owning field when the sibling value is one of these strings.
	In []string `json:"in,omitempty"`
	// Class shows the owning field when the record's category carries this
	// attribute class (the host serves each category's classes). Used alone.
	Class string `json:"class,omitempty"`
}

// ValidationRule mirrors `manifest.ValidationRule` but lives on the metadata
// payload exposed to the frontend. Apps can populate it directly on compiled
// models (HasMetadata) and the metadata service projects it from manifest
// authors automatically. The Custom field accepts either a literal validator
// identifier (e.g. "rfc.tax_id") OR a `$org.<key>` reference that the SDK
// resolves against the current org config — this is the contract that lets
// region-specific rules ride the same plumbing without leaking fiscal
// vocabulary into core.
type ValidationRule struct {
	Regex  string   `json:"regex,omitempty"`
	Min    *float64 `json:"min,omitempty"`
	Max    *float64 `json:"max,omitempty"`
	Custom string   `json:"custom,omitempty"`
}

// ModalMetadata describes a create/edit modal rendered by the frontend.
type ModalMetadata struct {
	Title         string            `json:"title"`
	CreateTitle   string            `json:"createTitle,omitempty"`
	EditTitle     string            `json:"editTitle,omitempty"`
	DeleteTitle   string            `json:"deleteTitle,omitempty"`
	Fields        []FieldDef        `json:"fields"`
	CustomActions []ActionDef       `json:"customActions,omitempty"`
	Messages      map[string]string `json:"messages,omitempty"`
}

// FieldDef describes a single form field inside a ModalMetadata.
//
// Validation is the structured rule the kernel enforces and the SDK
// pre-flights. JSON accepts either `{regex,min,max,custom}` or a Laravel /
// go-playground / custom-slug string (see ValidationRule.UnmarshalJSON).
// `$org.<key>` tokens in Custom are resolved at serve time against the org
// config — same contract as ColumnDef.Validation.Custom. Ref points at a
// foreign-key target model so the SDK can resolve the field's option list
// against the canonical `/api/options/:ref?field=id` endpoint.
// SearchableSelectThreshold is the option count above which a static select
// is served as a searchable combobox (FieldDef.Searchable). A select with this
// many options or fewer stays a flat dropdown. The SDK uses the same default.
const SearchableSelectThreshold = 8

// SearchableFor resolves the served FieldDef.Searchable for a select with n
// options: the explicit value wins; otherwise true above the threshold and nil
// (renderer default) at or below it.
func SearchableFor(explicit *bool, n int) *bool {
	if explicit != nil {
		return explicit
	}
	if n > SearchableSelectThreshold {
		t := true
		return &t
	}
	return nil
}

type FieldDef struct {
	Key      string `json:"key"`
	Label    string `json:"label"`
	Type     string `json:"type"` // text, textarea, select, search, number, date, email, url, boolean, image, dynamic_select, array
	Required bool   `json:"required,omitempty"`

	// Nullable is the EXPLICIT nullability contract for the served form field:
	// true means the field accepts SQL NULL and the SDK must submit `null` (not
	// "" or the nil-UUID) when the user leaves it empty. Its canonical semantics
	// are the inverse of Required — a field is nullable exactly when it is not
	// NOT NULL — and in particular an OPTIONAL Ref (a relation/FK picker with
	// !Required) is nullable, which is the case the SDK previously had to INFER
	// with the `normalize-submit.ts` / `nil-uuid.ts` heuristics. Carrying the
	// flag explicitly on the metadata lets the SDK stop reimplementing that
	// inference: it reads `nullable` and emits `null` directly. `omitempty` keeps
	// the payload retro-compatible (a NOT NULL / required field simply omits it).
	Nullable bool `json:"nullable,omitempty"`

	Validation     *ValidationRule `json:"validation,omitempty"`
	Options        []OptionDef     `json:"options,omitempty"`
	DefaultValue   interface{}     `json:"defaultValue,omitempty"`
	HideInView     bool            `json:"hideInView,omitempty"`
	SearchEndpoint string          `json:"searchEndpoint,omitempty"`
	Placeholder    string          `json:"placeholder,omitempty"`
	Ref            string          `json:"ref,omitempty"`
	// Multiple opts a Ref field into the multi-select picker (SDK
	// DynamicMultiSelectField) instead of the default single-value
	// dynamic_select — submitted/stored as a plain array of target ids.
	// Mirrors manifest/v3 ActionField.multiple / Column.multiple.
	Multiple bool `json:"multiple,omitempty"`

	// OptionsSource names a DYNAMIC options provider the HOST resolves when
	// serving this metadata, materialising the localized value/label list onto
	// Options so the form renders a select without hardcoded choices. Mirrors
	// manifest/v3 Column.options_source (json tag matches the v3 contract so
	// it round-trips). Providers are host-registered; unknown keys leave
	// Options empty.
	OptionsSource string `json:"options_source,omitempty"`

	// DependsOn names ANOTHER field in the same form whose current value supplies
	// this dependent picker's cascade `filter_value`. Mirrors manifest/v3
	// ActionField.depends_on / Column.depends_on (json `depends_on`) so the SDK
	// scopes + re-fetches the dynamic_select options when the depended-on field
	// changes. Empty = no cascade. Pure UI metadata.
	DependsOn string `json:"depends_on,omitempty"`

	// OptionsConfig carries the DYNAMIC options DECLARATION (source / filter_by /
	// value / label_ref / description) for a dependent picker — the object form
	// of the v3 `options` block. The host reads it off the served metadata to
	// build the OptionsConfigResolver entry Service.Options uses. Distinct from
	// the static Options list: a field declares EITHER a static enum OR a
	// dynamic source, never both. Nil = no dynamic source.
	OptionsConfig *FieldOptionsConfig `json:"optionsConfig,omitempty"`

	// Widget overrides the renderer inferred from Type (e.g. "textarea",
	// "dynamic_select"). Optional — empty lets the SDK infer from Type.
	Widget string `json:"widget,omitempty"`

	// Scan opts this field into CAMERA BARCODE SCANNING: when true and the
	// browser supports it, the SDK shows a camera button that scans a barcode to
	// FILL the field fast (a text/number input like a product SKU, or a
	// dynamic_select reference — scan feeds the picker's search). Country/
	// business-agnostic UI metadata; ignored by the DDL plane and by hosts/SDKs
	// that don't implement it. Empty = no scan affordance.
	Scan bool `json:"scan,omitempty"`

	// Searchable opts a (static-options) select field into the SEARCHABLE
	// combobox: the SDK renders a type-to-filter picker (case/accent
	// insensitive, matches label, value and option description) instead of the
	// flat dropdown. Tri-state on purpose: nil = let the renderer decide (it
	// switches to the combobox above SearchableSelectThreshold options), true =
	// always searchable, false = always the flat select. DeriveFormFields emits
	// true for a select with more than SearchableSelectThreshold options. Pure
	// UI metadata; ignored by the DDL plane and by SDKs that predate it. NOT the
	// same as ColumnDef.Searchable (search index / filter), which is untouched.
	Searchable *bool `json:"searchable,omitempty"`

	// Readonly marks a SYSTEM-GENERATED field the user must never hand-edit — a
	// value the addon/host populates server-side (e.g. an external id/number a
	// remote API returns). Mirrors manifest/v3 Column.readonly (json `readonly`).
	// The SDK hides a readonly field from the create form and disables it in the
	// edit form; the value still shows in read views. Pure UI metadata.
	Readonly bool `json:"readonly,omitempty"`

	// ItemFields declares the columns of a repeatable line-items group, set on a
	// field with Type "array" (e.g. the debit/credit lines of a journal entry).
	// Each entry is itself a FieldDef describing one cell widget; the field's
	// value is an array of objects keyed by these item-field keys. The SDK
	// (runtime-react dynamic-line-items) renders a row grid. Mirrors
	// manifest/v3 ActionField.item_fields so the rich modal survives the
	// v3 → host conversion (previously dropped, collapsing the grid to a single
	// text input).
	ItemFields []FieldDef `json:"item_fields,omitempty"`

	// LockRows, set on a Type "array" line-items field, declares that its rows
	// are FIXED: the SDK (dynamic-line-items) hides the add-row and delete-row
	// controls so the user can only edit existing rows' cells (e.g. a receive
	// form prefilled from the ordered lines). Mirrors manifest/v3
	// ActionField.lock_rows. Ignored on non-array fields.
	LockRows bool `json:"lock_rows,omitempty"`

	// Total flags an ItemFields column for summation in the line-items footer.
	Total bool `json:"total,omitempty"`

	// Balance declares a generic reconciliation constraint on a line-items
	// (Type "array") field: the summed Total of one column must equal another
	// (Σdebit == Σcredit). Drives the balanced/out-of-balance indicator and the
	// submit gate. Domain-agnostic.
	Balance *FieldBalanceRule `json:"balance,omitempty"`

	// Accept, MaxSize and StoragePath configure a Type "upload" field (a file
	// attachment input). Mirrors manifest/v3 ActionField so the upload
	// declaration survives the v3 → host conversion; the SDK reads them off the
	// served action metadata and the host's upload handler honours MaxSize /
	// StoragePath. Ignored on non-upload fields.
	Accept      string `json:"accept,omitempty"`
	MaxSize     int64  `json:"max_size,omitempty"`
	StoragePath string `json:"storage_path,omitempty"`

	// LabelImage/LabelIcon/LabelColor name a column on the REMOTE model a
	// dynamic_select / search field resolves against whose value the SDK
	// renders as a visual beside each option's label (a product thumbnail, a
	// brand icon, a status colour). Mirrors manifest/v3 ActionField so the
	// mapping survives the v3 → host conversion. Ignored on non-reference fields.
	LabelImage string `json:"label_image,omitempty"`
	LabelIcon  string `json:"label_icon,omitempty"`
	LabelColor string `json:"label_color,omitempty"`

	// OptionFilter hides options of this field's relation / dynamic picker (see
	// ColumnDef.OptionFilter). Mirrors manifest/v3 ActionField.option_filter.
	OptionFilter OptionFilter `json:"option_filter,omitempty"`
	// OptionFitment mirrors ColumnDef.OptionFitment on the served form field.
	OptionFitment *OptionFitment `json:"option_fitment,omitempty"`

	// DefaultFromRecord seeds the field from a column of the record the action
	// was opened on (string), or the first non-empty of a list of columns.
	// Mirrors manifest/v3 ActionField.default_from_record; read by the SDK
	// (scalarDefaultFromRecord). Nil = no record seeding.
	DefaultFromRecord any `json:"default_from_record,omitempty"`

	// VisibleWhen declares CONDITIONAL VISIBILITY for this field in the
	// create/edit modal: the SDK renders it only when the referenced sibling
	// field's current value matches the condition (see VisibleWhen). Nil = the
	// field is always visible (legacy behaviour). A hidden field's value never
	// gates submit. Pure UI metadata; the DDL and write planes ignore it.
	VisibleWhen *VisibleWhen `json:"visible_when,omitempty"`

	// Section places this field inside a form_layout section/step by its key (the
	// SDK groups fields by Section against the model's served FormLayout). Empty =
	// the implicit "General" block. Pure UI metadata; the DDL/write planes ignore it.
	Section string `json:"section,omitempty"`
}

// FieldBalanceRule is the host-facing mirror of manifest/v3 FieldBalanceRule.
// It reconciles two summed line-items columns. JSON tags match the v3 contract
// so it round-trips byte-for-byte through the host's action metadata.
type FieldBalanceRule struct {
	DebitColumn    string `json:"debit_column"`
	CreditColumn   string `json:"credit_column"`
	Message        string `json:"message,omitempty"`
	RequireNonzero *bool  `json:"require_nonzero,omitempty"`
}

// OptionFitment is the served form of manifest/v3 OptionFitment: the picker's
// options are checked for fit against a subject picked in another field of the
// form (SubjectField, an id of SubjectModel) using the fitment rules whose
// target is TargetModel. Mode is "flag" (default) or "filter". The SDK resolves
// it; the kernel only carries it.
type OptionFitment struct {
	SubjectField string `json:"subject_field"`
	SubjectModel string `json:"subject_model"`
	TargetModel  string `json:"target_model"`
	Mode         string `json:"mode,omitempty"`
}

// ActionDef is the UI metadata for a frontend action button. The backend
// handler that implements the action is bound separately per-app (handlers
// depend on the app's DB, which modelbase does not).
type ActionDef struct {
	Key            string      `json:"key"`
	Name           string      `json:"name"`
	Label          string      `json:"label"`
	Icon           string      `json:"icon,omitempty"`
	Class          string      `json:"class,omitempty"`
	Color          string      `json:"color,omitempty"`
	Type           string      `json:"type,omitempty"`       // custom, link
	LinkURL        string      `json:"linkUrl,omitempty"`    // URL pattern for type=link
	Placement      string      `json:"placement,omitempty"`  // "row" (default), "table", or "create" — see manifest/v3.Action.Placement
	Priority       string      `json:"priority,omitempty"`   // "primary", "secondary", "overflow" or "" (auto) — see manifest/v3.Action.Priority. Must match manifest.ActionDef.Priority for the host→SDK round-trip.
	ModalWidth     string      `json:"modalWidth,omitempty"` // explicit modal width (CSS length / px); SDK reads action.modalWidth. Must match manifest.ActionDef.ModalWidth so the host→SDK JSON round-trip preserves it.
	Condition      interface{} `json:"condition,omitempty"`
	Confirm        bool        `json:"confirm,omitempty"`
	ConfirmMessage string      `json:"confirmMessage,omitempty"`
	// ConfirmTyped mirrors manifest.ActionDef.ConfirmTyped: the SDK asks the user
	// to type the current value of Field before dispatching and sends it as
	// payload.confirm_text; the server verifies it.
	ConfirmTyped *ConfirmTypedDef `json:"confirmTyped,omitempty"`
	// Tone mirrors manifest.ActionDef.Tone ("default" | "danger"): pure UI.
	Tone string `json:"tone,omitempty"`
	// Destructive mirrors manifest.ActionDef.Destructive: the action undoes or
	// releases something irreversibly. Pure UI; omitted when false so existing
	// payloads are unchanged.
	Destructive bool `json:"destructive,omitempty"`
	// Modal is the federated UI slot ("<addon_key>.<action_key>"). Must match
	// manifest.ActionDef.Modal so the host→frontend JSON round-trip preserves it;
	// without this field the SDK never learns a custom modal was declared and
	// falls back to a generic confirm that hides a missing remote.
	Modal  string     `json:"modal,omitempty"`
	Fields []FieldDef `json:"fields,omitempty"`
	// Steps mirrors manifest.ActionDef.Steps (a declarative multi-step wizard);
	// JSON key matches the SDK's ActionMetadata.steps so the host→SDK round-trip
	// preserves it.
	Steps         []ActionStepDef `json:"steps,omitempty"`
	RequiresState []string        `json:"requiresState,omitempty"`
	// SupervisorPolicy mirrors manifest.ActionDef.SupervisorPolicy: the SDK asks
	// for a supervisor PIN before dispatching, and the host verifies the grant
	// (payload.approval_id) unless the caller holds general.approve_<policy>.
	SupervisorPolicy string `json:"supervisorPolicy,omitempty"`
	IsCollection     bool   `json:"isCollection,omitempty"`
	// Trigger declares how the action dispatches (the served twin of
	// manifest.ActionTrigger). JSON key `trigger` matches manifest.ActionDef.Trigger
	// so the manifest→host JSON round-trip (KernelManifestToRecord) preserves it —
	// without this field the host drops the trigger and a `connector`-typed action
	// (cross-addon connector dispatch) can never reach the host's action registry.
	Trigger *ActionTrigger `json:"trigger,omitempty"`
}

// ActionTrigger is the served twin of manifest.ActionTrigger: it tells the host
// how an action dispatches. JSON tags MUST match manifest.ActionTrigger so the
// manifest→host round-trip preserves every field. Type "connector" targets the
// export of ANOTHER addon's connector (Connector + Export) — a cross-addon
// dispatch the host performs via the connector-owning addon.
type ActionTrigger struct {
	Type      string `json:"type"`
	Export    string `json:"export,omitempty"`
	RunInTx   bool   `json:"run_in_tx,omitempty"`
	Connector string `json:"connector,omitempty"`
	// Operation names the metacore.native/v1 operation for Type=="native".
	// The tag mirrors manifest.ActionTrigger so host JSON projections cannot
	// silently erase the dispatch target.
	Operation string `json:"operation,omitempty"`
	// Capability + Input mirror manifest.ActionTrigger for Type=="capability"
	// (provider-neutral capability dispatch, package capability).
	Capability string            `json:"capability,omitempty"`
	Input      map[string]string `json:"input,omitempty"`

	// Webhook dispatch config and set_fields mapping (RFC-01/02). Tags mirror
	// manifest.ActionTrigger for the round-trip. DISPATCH CONFIG: never serve it
	// to the browser — use Served().
	URL        string           `json:"url,omitempty"`
	URLRef     string           `json:"url_ref,omitempty"`
	URLSetting string           `json:"url_setting,omitempty"`
	Path       string           `json:"path,omitempty"`
	Method     string           `json:"method,omitempty"`
	Signing    *ActionSigning   `json:"signing,omitempty"`
	SendRecord []string         `json:"send_record,omitempty"`
	TimeoutMS  int              `json:"timeout_ms,omitempty"`
	Retries    *int             `json:"retries,omitempty"`
	OnSuccess  *ActionOnSuccess `json:"on_success,omitempty"`
	Set        map[string]any   `json:"set,omitempty"`
}

// ActionSigning is the served twin of v3.HandlerSigning.
type ActionSigning struct {
	Scheme    string `json:"scheme"`
	SecretRef string `json:"secret_ref,omitempty"`
}

// ActionOnSuccess is the served twin of v3.HandlerOnSuccess.
type ActionOnSuccess struct {
	Set map[string]any `json:"set,omitempty"`
}

// ConfirmTypedDef is the served twin of v3.ConfirmTyped.
type ConfirmTypedDef struct {
	Field string `json:"field"`
}

// Served returns the browser-safe projection of the trigger: only the dispatch
// type (what the UI needs to know), never the destination, path, signing
// reference or set mapping. A nil trigger stays nil.
func (t *ActionTrigger) Served() *ActionTrigger {
	if t == nil {
		return nil
	}
	return &ActionTrigger{Type: t.Type}
}

// ActionStepDef is one wizard page of a multi-step action form — the served
// twin of manifest.ActionStepDef.
type ActionStepDef struct {
	Title       string     `json:"title"`
	Description string     `json:"description,omitempty"`
	Fields      []FieldDef `json:"fields"`
}

// FilterDef describes a filter chip rendered above a TableMetadata.
type FilterDef struct {
	Key            string      `json:"key"`
	Label          string      `json:"label"`
	Type           string      `json:"type"`   // select, boolean, date_range, number_range, text
	Column         string      `json:"column"` // actual DB column for f_ param
	Default        interface{} `json:"default,omitempty"`
	Options        []OptionDef `json:"options,omitempty"`
	SearchEndpoint string      `json:"searchEndpoint,omitempty"`
}

// OptionDef represents a single option inside a select-like widget. Also known
// historically as KV / OptionPair — this is the canonical name going forward.
type OptionDef struct {
	Value interface{} `json:"value"`
	Label string      `json:"label"`
	Color string      `json:"color,omitempty"`
	Icon  string      `json:"icon,omitempty"`
	// Image is a URL (or bundle-relative path) to a small image / avatar /
	// logo the SDK renders beside the option label. Mirrors manifest/v3
	// FieldOption.image so a static option list can show a thumbnail. Optional.
	Image string `json:"image,omitempty"`
	// When is the OPTIONAL static cascade guard: it gates this option by the
	// current value of a sibling enum field (see OptionCondition). The SDK
	// filters the option list by the parent's value and hides the select when
	// nothing applies. Nil = the option always applies (retro-compatible).
	When *OptionCondition `json:"when,omitempty"`
}

// OptionCondition gates a single static OptionDef by the current value of a
// sibling enum field — the served form of the manifest/v3 OptionCondition. It
// is the static twin of the relational cascade (DependsOn + FieldOptionsConfig).
//
//	Field — the sibling field whose value is evaluated. Empty = fall back to the
//	        container ColumnDef/FieldDef.DependsOn.
//	In    — the option applies when the sibling's value ∈ In (string compare).
//	NotIn — the option applies when the sibling's value ∉ NotIn.
type OptionCondition struct {
	Field string   `json:"field,omitempty"`
	In    []string `json:"in,omitempty"`
	NotIn []string `json:"not_in,omitempty"`
}

// KV is an alias retained for backwards compatibility with older call-sites
// that referred to the option pair as KV.
type KV = OptionDef
