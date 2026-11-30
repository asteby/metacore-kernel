package dynamic

import (
	"encoding/json"
	"sort"
	"strings"

	"github.com/asteby/metacore-kernel/manifest"
	v3 "github.com/asteby/metacore-kernel/manifest/v3"
	"github.com/asteby/metacore-kernel/modelbase"
	kstrings "github.com/asteby/metacore-kernel/strings"
)

// managedFormColumns are the system/managed columns that must never surface as
// editable form fields in a derived create/edit modal. They are owned by the
// kernel's dynamic schema layer (id/created_at/updated_at), the multi-tenant
// scope (organization_id) or the soft-delete plane (deleted_at), so the user
// never sets them by hand. Table columns may still render them (a host can
// choose to show created_at), which is why this set only gates form fields.
var managedFormColumns = map[string]struct{}{
	"id":              {},
	"created_at":      {},
	"updated_at":      {},
	"organization_id": {},
	"deleted_at":      {},
	"created_by_id":   {},
	"updated_by_id":   {},
	"deleted_by_id":   {},
}

// DeriveTableColumns builds default UI table columns from a model definition's
// physical column list. It is meant for addon-installed models that ship no
// explicit `table.columns` UI spec: without derived columns the metadata
// response carries `columns: null` and the SDK dynamic table crashes. Every
// derived column is sortable and gets a widget type mapped from its storage
// type via ColumnUIType.
//
// The function is PURE and host-agnostic: it does NOT itself translate. Label
// resolution follows a two-stage contract:
//
//  1. DERIVE (here): the served ColumnDef.Label is the column's DECLARED label
//     when the manifest author set one (manifest.ColumnDef.Label, carried from
//     v3 Column.label), otherwise a humanized form of the raw column name
//     (snake_case → Title Case, trailing " Id" stripped). So a host with no
//     i18n still gets readable headers, and an author-declared label is never
//     thrown away.
//  2. LOCALIZE (host, optional): when the declared label is an i18n KEY (it
//     starts with the host's configured prefix, e.g. "models.") the host's
//     metadata.NewLocalizedTableTransformer rewrites it to the browsed locale
//     at serve time via the registered Translator. A plain (non-prefixed)
//     label passes through untouched. The kernel deliberately keeps no
//     translation vocabulary; it only preserves the key so the transformer
//     can resolve it instead of the SDK rendering the raw key.
//
// Hosts that adopt a different i18n convention can still overwrite Label per
// column after calling this; the derivation only sets a sensible default.
func DeriveTableColumns(def manifest.ModelDefinition) []modelbase.ColumnDef {
	cols := def.Columns
	if len(def.DisplayColumns) > 0 {
		// Kernel-managed columns the manifest opted into showing (created_at, …)
		// follow the declared ones; they are not part of Columns on purpose.
		cols = append(append([]manifest.ColumnDef(nil), def.Columns...), def.DisplayColumns...)
	}
	currencyField := ModelRowCurrencySource(def)
	out := make([]modelbase.ColumnDef, 0, len(cols))
	for _, c := range cols {
		col := modelbase.ColumnDef{
			Key:      c.Name,
			Label:    columnLabel(c),
			Type:     ColumnUIType(c.Type),
			Sortable: true,
			// Display hints declared on the column (manifest authors) ride
			// straight through to the served metadata.
			CellStyle:   c.CellStyle,
			StyleConfig: c.StyleConfig,
			Tooltip:     c.Tooltip,
			Description: c.Description,
			BasePath:    c.BasePath,
			// Ref (FK target → dynamic_select) and Options (static select)
			// ride straight through from the declared manifest column onto the
			// served metadata so the SDK renders a relation picker / plain
			// select without any per-app wiring or belongs_to auto-derivation.
			Ref:        c.Ref,
			Multiple:   c.Multiple,
			Options:    toOptionDefs(c.Options),
			UseOptions: len(c.Options) > 0,
			// OptionsSource (dynamic provider key) rides through so the HOST
			// can materialise the provider's localized options onto the served
			// column at metadata-serve time. The kernel only carries the key.
			OptionsSource: c.OptionsSource,
			// DependsOn + OptionsConfig forward the dependent-picker declaration
			// (cascade scope + dynamic source) so the SDK re-fetches on change and
			// the host's OptionsConfigResolver can build the runtime query.
			DependsOn:     c.DependsOn,
			OptionsConfig: toFieldOptionsConfig(c.OptionsConfig),
			// Scan carries the camera scan-to-fill opt-in onto the served column so
			// a consumer deriving the modal from table metadata still sees it.
			Scan: c.Scan,
			// VisibleWhen rides through onto the served column so a consumer that
			// derives the modal from table metadata still sees the predicate.
			VisibleWhen: toVisibleWhen(c.VisibleWhen),
			// Visibility rides through so the SDK scopes the column to the
			// table, the form, or API payloads only.
			Visibility: c.Visibility,
			// DisplayFor / CardRole ride through (pure UI) so the SDK dedupes
			// the denormalized label in the detail and lays out the mobile card.
			DisplayFor: c.DisplayFor,
			CardRole:   c.CardRole,
			// Section rides through onto the served column so a consumer that
			// derives the modal from table metadata still sees the form grouping.
			Section: c.Section,
			// Validation rides through so a consumer that derives the modal from
			// table metadata still pre-flights regex/min/max/custom.
			Validation: toModelbaseValidation(c.Validation),
			// OptionFilter hides ineligible options of the relation picker; the
			// SDK evaluates it over the extra columns /options returns.
			OptionFilter: toOptionFilter(c.OptionFilter),
			// OptionFitment flags / hides the options that do not fit a subject.
			OptionFitment: toOptionFitment(c.OptionFitment),
			// ReadPermission rides through: the dynamic runtime strips the
			// column from the reads of a caller lacking the permission.
			ReadPermission: c.ReadPermission,
			// WritePermission rides through: the dynamic runtime rejects a changed
			// value from a caller lacking it, and a client may render it read-only.
			WritePermission: c.WritePermission,
			// Write facts (inbound target catalogue): see ColumnDef.Required.
			Required:  c.Required,
			Unique:    c.Unique,
			Generated: c.Generated,
			Protected: c.Protected,
			Default:   c.Default,
		}
		// Stage machine: when this column is the model's stage_field and the
		// model declares stages, derive a `status` display + the option list
		// (value/label/colour, ordered) straight from stages[] — the author does
		// not declare `options` separately. An explicit CellStyle/Options on the
		// column still wins (we only fill the gap).
		if c.Name == def.StageField && len(def.Stages) > 0 {
			if col.CellStyle == "" {
				col.CellStyle = "status"
			}
			if len(col.Options) == 0 {
				col.Options = stageOptions(def.Stages)
				col.UseOptions = len(col.Options) > 0
			}
		}
		// Auto-detect a prettier cell renderer for columns that ship no
		// explicit Display/CellStyle, inferred from the column name/type. An
		// author-declared CellStyle always wins.
		if col.CellStyle == "" {
			col.CellStyle = inferCellStyle(c.Name, c.Type)
		}
		// Per-row currency: a money column follows the model's currency
		// column unless it declares its own source or a fixed currency. Runs
		// AFTER the cell style is resolved (it keys on it) and clones the
		// StyleConfig, so the manifest's declared map is never mutated.
		col.StyleConfig = StampRowCurrency(col.StyleConfig, col.CellStyle, c.Type, currencyField)
		// Money precision: a numeric(p,s) column with s > 2 (unit costs) is
		// served with decimals = s so a client never rounds it to cents.
		col.StyleConfig = StampMoneyDecimals(col.StyleConfig, col.CellStyle, c.Type)
		out = append(out, col)
	}
	return out
}

// DeriveUniqueIndexes projects the unique indexes declared on a model
// definition (ModelDefinition.Indices) onto TableMetadata.UniqueIndexes.
func DeriveUniqueIndexes(def manifest.ModelDefinition) []modelbase.UniqueIndexMeta {
	var out []modelbase.UniqueIndexMeta
	for _, ix := range def.Indices {
		if ix.Unique && len(ix.Columns) > 0 {
			out = append(out, modelbase.UniqueIndexMeta{Columns: append([]string(nil), ix.Columns...), Partial: ix.Where != ""})
		}
	}
	return out
}

// stageOptions projects a model's declarative stages onto the served
// modelbase.OptionDef list the SDK renders for the stage_field column: each
// stage becomes a {value:key, label, color} option, ordered by Stage.Order so a
// status select / board renders the lifecycle left-to-right without a separate
// `options` declaration. Returns nil for an empty list.
func stageOptions(stages []manifest.StageDef) []modelbase.OptionDef {
	if len(stages) == 0 {
		return nil
	}
	ordered := make([]manifest.StageDef, len(stages))
	copy(ordered, stages)
	sort.SliceStable(ordered, func(i, j int) bool {
		return ordered[i].Order < ordered[j].Order
	})
	out := make([]modelbase.OptionDef, 0, len(ordered))
	for _, st := range ordered {
		label := st.Label
		if label == "" {
			label = st.Key
		}
		out = append(out, modelbase.OptionDef{
			Value: st.Key,
			Label: label,
			Color: st.Color,
		})
	}
	return out
}

// inferCellStyle guesses a rich cell renderer from a column's name and storage
// type when the manifest declares none. Heuristics are case-insensitive and key
// off common naming conventions (suffixes like `_url`/`_by`/`_at`, or whole
// names like `email`/`status`/`color`). It returns "" when nothing better than
// the plain text fallback applies, so the caller keeps CellStyle empty and the
// SDK renders the default text cell.
func inferCellStyle(name, storageType string) string {
	n := strings.ToLower(name)
	ui := ColumnUIType(storageType)

	// Timestamps/dates: by name suffix or storage type.
	if strings.HasSuffix(n, "_at") || ui == "datetime" {
		return "date"
	}
	switch n {
	case "url", "website", "link":
		return "url"
	case "email", "correo":
		return "email"
	case "phone", "telefono", "tel":
		return "phone"
	case "status", "state", "estado":
		return "status"
	case "color":
		return "color"
	case "image", "photo":
		return "image"
	case "logo":
		// Brand marks and wordmarks are almost always landscape — stack
		// image above label so wide logos stay readable in table + modal.
		return "image_stack"
	}
	if strings.HasSuffix(n, "_url") || strings.HasSuffix(n, "_link") {
		return "url"
	}
	if strings.HasSuffix(n, "_image") || strings.HasSuffix(n, "_photo") ||
		strings.HasSuffix(n, "avatar") {
		return "image"
	}
	if strings.HasSuffix(n, "_logo") {
		return "image_stack"
	}
	// Creator/owner audit columns → render the actor (avatar + name).
	switch n {
	case "created_by", "updated_by", "owner", "author":
		return "creator"
	}
	if strings.HasSuffix(n, "_by") {
		return "creator"
	}
	// Money columns: name match AND a numeric storage type.
	// A precision suffix (numeric(18,2)) is still a number: judge the base type.
	if ColumnUIType(baseStorageType(storageType)) == "number" && moneyColumn(n) {
		return "currency"
	}
	// Booleans get a dedicated renderer.
	if ui == "boolean" {
		return "boolean"
	}
	return ""
}

// moneyColumn reports whether a (lowercased) column name reads as a monetary
// amount. Pure name heuristic; the caller additionally gates on a numeric type.
func moneyColumn(n string) bool { return v3.MoneyColumnName(n) }

// toOptionDefs projects a declared column's static choice list
// (manifest.Option, carried from the v3 Column.Options) onto the served
// modelbase.OptionDef list the SDK reads. The optional icon/color/image visuals
// ride across verbatim so a status/brand select renders richly. Returns nil for
// an empty list so the omitempty json tag drops the field for plain columns.
// searchableForSelect derives FieldDef.Searchable for a derived form field:
// only a static "select" with more than modelbase.SearchableSelectThreshold
// options is flagged; everything else keeps nil so the payload is unchanged.
func searchableForSelect(ftype string, n int) *bool {
	if ftype != "select" {
		return nil
	}
	return modelbase.SearchableFor(nil, n)
}

func toOptionDefs(in []manifest.Option) []modelbase.OptionDef {
	if len(in) == 0 {
		return nil
	}
	out := make([]modelbase.OptionDef, 0, len(in))
	for _, o := range in {
		out = append(out, modelbase.OptionDef{
			Value: o.Value,
			Label: o.Label,
			Icon:  o.Icon,
			Color: o.Color,
			Image: o.Image,
			When:  mapModelbaseOptionCondition(o.When),
		})
	}
	return out
}

// mapModelbaseOptionCondition projects the legacy static-option cascade guard
// (manifest.OptionCondition) onto the served modelbase.OptionCondition. Nil
// stays nil so plain enum options without a `when` block are unaffected.
func mapModelbaseOptionCondition(w *manifest.OptionCondition) *modelbase.OptionCondition {
	if w == nil {
		return nil
	}
	return &modelbase.OptionCondition{
		Field: w.Field,
		In:    w.In,
		NotIn: w.NotIn,
	}
}

// toFieldOptionsConfig projects the legacy DYNAMIC options carrier
// (manifest.DynamicOptionsDef, from the v3 `options` object form) onto the
// served modelbase.FieldOptionsConfig so the host's OptionsConfigResolver reads
// {source,filter_by,value,label_ref,description} straight off the metadata. The
// served Type is "dynamic" so the kernel's Service.Options queries Source.
// Returns nil for an absent declaration so the omitempty json tag drops it.
func toFieldOptionsConfig(in *manifest.DynamicOptionsDef) *modelbase.FieldOptionsConfig {
	if in == nil {
		return nil
	}
	return &modelbase.FieldOptionsConfig{
		Type:        "dynamic",
		Source:      in.Source,
		FilterBy:    in.FilterBy,
		Value:       in.Value,
		Label:       in.Label,
		LabelRef:    in.LabelRef,
		Description: in.Description,
		// ExtraColumns makes /options return these Source columns on every
		// option so the field's option_filter can test them client-side.
		ExtraColumns: append([]string(nil), in.ExtraColumns...),
	}
}

// toOptionFitment projects the manifest option_fitment onto the served
// modelbase.OptionFitment. Nil stays nil (the picker lists every option as-is).
func toOptionFitment(in *v3.OptionFitment) *modelbase.OptionFitment {
	if in == nil {
		return nil
	}
	return &modelbase.OptionFitment{
		SubjectField: in.SubjectField,
		SubjectModel: in.SubjectModel,
		TargetModel:  in.TargetModel,
		Mode:         in.Mode,
	}
}

// toOptionFilter projects the manifest option_filter onto the served
// modelbase.OptionFilter. Empty stays nil (the picker lists every option).
func toOptionFilter(in v3.OptionFilter) modelbase.OptionFilter {
	if len(in) == 0 {
		return nil
	}
	out := make(modelbase.OptionFilter, 0, len(in))
	for _, r := range in {
		out = append(out, modelbase.OptionFilterRule{
			Field:     r.Field,
			Equals:    r.Equals,
			NotEquals: r.NotEquals,
			In:        append([]any(nil), r.In...),
			NotIn:     append([]any(nil), r.NotIn...),
		})
	}
	return out
}

// DeriveDocumentForms projects a model definition's guided document create flow
// onto the served modelbase.DocumentForms (TableMetadata.document_forms). Nil
// stays nil, so ordinary models keep their payload. Fields are projected by a
// JSON round-trip: manifest.FieldDef and modelbase.FieldDef share their JSON
// tags (the same contract that carries action fields to the SDK), so every
// declared field property — pickers, line-items, option_filter — survives.
// Hosts call it from their addon model definer's DefineTable, like
// DeriveFormLayout.
func DeriveDocumentForms(def manifest.ModelDefinition) *modelbase.DocumentForms {
	if def.DocumentForms == nil {
		return nil
	}
	raw, err := json.Marshal(def.DocumentForms)
	if err != nil {
		return nil
	}
	var out modelbase.DocumentForms
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil
	}
	if len(out.Types) == 0 {
		return nil
	}
	for i := range out.Types {
		if out.Types[i].Fields == nil {
			out.Types[i].Fields = []modelbase.FieldDef{}
		}
		// The manifest carrier spells a field's default `default`, the served
		// FieldDef `defaultValue`: the JSON round trip above dropped it, so no
		// document_forms field could declare one (a date `$today`, a select's
		// preselected option). Same index: the round trip keeps field order.
		src := def.DocumentForms.Types[i].Fields
		for j := range out.Types[i].Fields {
			if j < len(src) && out.Types[i].Fields[j].DefaultValue == nil && src[j].Default != nil {
				out.Types[i].Fields[j].DefaultValue = src[j].Default
			}
		}
	}
	return &out
}

// toVisibleWhen projects the legacy conditional-visibility carrier onto the
// served modelbase.VisibleWhen the SDK reads. Nil stays nil (always visible).
func toVisibleWhen(in *manifest.VisibleWhenDef) *modelbase.VisibleWhen {
	if in == nil {
		return nil
	}
	return &modelbase.VisibleWhen{
		Field:  in.Field,
		Equals: in.Equals,
		In:     in.In,
		Class:  in.Class,
	}
}

func toModelbaseValidation(in *manifest.ValidationRule) *modelbase.ValidationRule {
	if in == nil {
		return nil
	}
	if in.Regex == "" && in.Min == nil && in.Max == nil && in.Custom == "" {
		return nil
	}
	return &modelbase.ValidationRule{Regex: in.Regex, Min: in.Min, Max: in.Max, Custom: in.Custom}
}

// DeriveFormFields builds default create/edit form fields from a model
// definition's physical column list, for addon models that ship no modal spec.
// Managed columns (id/created_at/updated_at/organization_id/deleted_at) are
// skipped so the user only edits real attributes. Like DeriveTableColumns it is
// PURE and host-agnostic: Label is humanized, not localized; the host overrides
// it with its own dictionary.
func DeriveFormFields(def manifest.ModelDefinition) []modelbase.FieldDef {
	out := make([]modelbase.FieldDef, 0, len(def.Columns))
	for _, c := range def.Columns {
		if _, managed := managedFormColumns[c.Name]; managed {
			continue
		}
		// A column scoped to the table ("table") or to API payloads ("list")
		// has no form input.
		if c.Visibility == "table" || c.Visibility == "list" {
			continue
		}
		// Resolve the form field type: an explicit Widget wins (the manifest
		// opted in, e.g. "textarea"/"email"), else map the storage type, then
		// promote known image columns (logo/image/photo/…) to a file picker and
		// long-text columns (description/notes/…) to a textarea.
		// An addon widget (`<addon>.<name>`, manifest.IsAddonFieldWidget) is carried
		// in Widget only: the type stays the storage/promoted one so a host
		// without that widget registered renders the input it always did.
		ftype := FormFieldType(c.Type)
		if c.Widget != "" && !manifest.IsNamespacedWidget(c.Widget) {
			ftype = c.Widget
		} else if c.Ref != "" {
			// A column declaring a FK target renders as a searchable relation
			// picker in the native form even when the author left Widget empty.
			ftype = "dynamic_select"
		} else if c.OptionsConfig != nil {
			// A column declaring a DYNAMIC options source (the object form, a
			// dependent picker) renders as a searchable dynamic_select whose
			// candidates stream from /api/options scoped by the cascade field.
			ftype = "dynamic_select"
		} else if len(c.Options) > 0 {
			// A column declaring a static choice list renders as a plain select.
			ftype = "select"
		} else if c.OptionsSource != "" {
			// A column declaring a dynamic options provider also renders as a
			// select: the HOST materialises the provider's localized options
			// onto the served field, so the input plane is the same as a
			// static choice list — only the option source differs.
			ftype = "select"
		} else if ftype == "text" && imageColumn(c.Name) {
			ftype = "image"
		} else if ftype == "text" && longTextColumn(c.Name) {
			ftype = "textarea"
		}
		out = append(out, modelbase.FieldDef{
			Key:      c.Name,
			Label:    columnLabel(c),
			Type:     ftype,
			Widget:   c.Widget,
			Required: c.Required,
			// Nullable is the EXPLICIT inverse of Required (manifest Required is
			// itself derived from v3 Column.NotNull): a non-required column accepts
			// NULL, so the SDK submits `null` for an empty value instead of
			// inferring it from an empty "" / nil-UUID. An optional Ref picker is
			// the motivating case — it is nullable here so the front stops
			// reimplementing normalize-submit.ts.
			Nullable: !c.Required,
			// Ref (dynamic_select target) and Options (static select) project
			// onto the served form field so the SDK renders the picker/select
			// in the native create/edit modal without a custom action.
			Ref:      c.Ref,
			Multiple: c.Multiple,
			Options:  toOptionDefs(c.Options),
			// OptionsSource rides through so the host materialises the
			// provider's options onto the served form field.
			OptionsSource: c.OptionsSource,
			// DependsOn + OptionsConfig forward the dependent-picker declaration
			// so the SDK scopes + re-fetches and the host resolves the options.
			DependsOn:     c.DependsOn,
			OptionsConfig: toFieldOptionsConfig(c.OptionsConfig),
			// Scan carries the camera scan-to-fill opt-in onto the served form
			// field (e.g. a product SKU input gets a barcode scan button).
			Scan: c.Scan,
			// Searchable: a static select over the threshold is served as a
			// searchable combobox; short lists stay nil (flat select).
			Searchable: searchableForSelect(ftype, len(c.Options)),
			// Readonly marks a system-generated field: the SDK hides it from the
			// create form and disables it in edit (the value is written
			// server-side, e.g. by an addon's outbound sync). A Protected column
			// is read-only too: the generic write gate rejects any change to it.
			Readonly: c.Readonly || c.Protected,
			// VisibleWhen projects the conditional-visibility predicate onto the
			// served form field so the SDK renders it only when the referenced
			// sibling field's value matches. A hidden field never gates submit.
			VisibleWhen: toVisibleWhen(c.VisibleWhen),
			// Section places the field inside a form_layout section/step (the SDK
			// groups fields by Section against the model's DeriveFormLayout). Empty
			// = the implicit "General" block.
			Section: c.Section,
			// Validation projects the write-time constraint so the SDK pre-flights
			// the same regex/min/max/custom codes the kernel enforces on create.
			Validation: toModelbaseValidation(c.Validation),
			// OptionFilter hides ineligible options of the relation picker.
			OptionFilter: toOptionFilter(c.OptionFilter),
			// OptionFitment flags / hides the options that do not fit a subject.
			OptionFitment: toOptionFitment(c.OptionFitment),
		})
	}
	return out
}

// DeriveFormLayout projects a model definition's create/edit form grouping onto
// the served modelbase.FormLayout the SDK reads to render collapsible sections
// (mode "sections") or a step wizard (mode "steps"). Nil stays nil (a flat
// form). Fields bind to a section/step via FieldDef.Section == FormSection.Key.
// Pure UI metadata; the DDL/write planes ignore it.
func DeriveFormLayout(def manifest.ModelDefinition) *modelbase.FormLayout {
	if def.FormLayout == nil {
		return nil
	}
	out := &modelbase.FormLayout{Mode: def.FormLayout.Mode}
	for _, s := range def.FormLayout.Sections {
		out.Sections = append(out.Sections, modelbase.FormSection{
			Key:         s.Key,
			Title:       s.Title,
			Description: s.Description,
			Collapsed:   s.Collapsed,
			VisibleWhen: toVisibleWhen(s.VisibleWhen),
			Assist:      toFormAssist(s.Assist),
		})
	}
	return out
}

// toFormAssist projects the AI-assisted step declaration onto the served
// modelbase.FormAssist the SDK reads. Nil stays nil (plain section).
func toFormAssist(in *manifest.FormAssistDef) *modelbase.FormAssist {
	if in == nil {
		return nil
	}
	return &modelbase.FormAssist{
		Provider:    in.Provider,
		Label:       in.Label,
		Description: in.Description,
		Input:       append([]string(nil), in.Input...),
		Output:      append([]string(nil), in.Output...),
		Trigger:     in.Trigger,
	}
}

// columnLabel returns the label the derivation should emit for a column: the
// author-DECLARED label when present (a literal header or an i18n key the
// host's localized transformer resolves at serve time — see DeriveTableColumns'
// two-stage contract), else the humanized column name. Keeping this in one
// place means table and form derivation stay in lock-step on label resolution.
func columnLabel(c manifest.ColumnDef) string {
	if c.Label != "" {
		return c.Label
	}
	return humanizeColumnName(c.Name)
}

// ColumnUIType maps a physical/storage column type to the table column display
// type understood by the SDK dynamic table. Unknown types fall back to "text".
func ColumnUIType(storageType string) string {
	switch storageType {
	case "integer", "int", "bigint", "float", "numeric", "decimal", "number":
		return "number"
	case "boolean", "bool":
		return "boolean"
	case "date", "datetime", "timestamp", "timestamptz":
		return "datetime"
	default:
		return "text"
	}
}

// FormFieldType maps a physical/storage column type to the form widget type
// understood by the SDK dynamic form. Unknown types fall back to "text".
func FormFieldType(storageType string) string {
	switch storageType {
	case "integer", "int", "bigint", "float", "numeric", "decimal", "number":
		return "number"
	case "boolean", "bool":
		return "boolean"
	case "date", "datetime", "timestamp", "timestamptz":
		return "date"
	case "jsonb", "json":
		// Structured blobs need the room; a single-line input can't show them.
		return "textarea"
	default:
		// `text`, `varchar`, `string`, … all default to a single-line input.
		// Most text columns (sku, name, email, slug) are short; a textarea for
		// every one of them turns forms into a wall of giant boxes. Long-text
		// fields opt into a textarea via an explicit Widget or the name
		// heuristic applied in DeriveFormFields.
		return "text"
	}
}

// longTextColumn names columns that read better as a multi-line textarea even
// though they're stored as plain `text`. Pure heuristic on the column name so
// addons get sensible forms without hand-authoring a Widget for every field.
func longTextColumn(name string) bool {
	switch strings.ToLower(name) {
	case "description", "notes", "note", "comment", "comments", "body",
		"content", "address", "message", "summary", "bio", "remarks",
		"observations", "details":
		return true
	default:
		return false
	}
}

// imageColumn names columns that hold an image/file URL and should render as a
// file picker (upload → store → save the URL) instead of a raw text input.
// Pure heuristic on the column name (the value is still a `text` URL), so logo/
// image/avatar fields get an uploader without hand-authoring a Widget.
func imageColumn(name string) bool {
	switch strings.ToLower(name) {
	case "logo", "image", "image_url", "photo", "picture", "avatar", "icon",
		"banner", "cover", "thumbnail", "thumb", "logo_url", "avatar_url":
		return true
	default:
		return false
	}
}

// DefaultsCRUDEnabled documents the kernel's stance on CRUD-on-by-default: a
// derived (addon) model with physical columns but no hand-authored actions
// should expose the standard create/edit/view/delete affordances, otherwise its
// records can never be managed from the UI. The actual wiring of CRUD action
// buttons is host-specific (the action shapes, icons and i18n live in the
// host), so the kernel only reports the recommendation; the host decides.
func DefaultsCRUDEnabled(def manifest.ModelDefinition) bool {
	return len(def.Columns) > 0
}

// humanizeColumnName turns a raw snake_case column name into a readable Title
// Case label, dropping a trailing " Id" so foreign-key columns like
// `customer_id` read as "Customer" rather than "Customer Id". This is the
// host-agnostic fallback; a host with i18n overrides it.
func humanizeColumnName(name string) string {
	humanized := kstrings.TitleCase(strings.ReplaceAll(name, "_", " "))
	return strings.TrimSuffix(humanized, " Id")
}
