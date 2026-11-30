package metadata

import (
	"context"
	"strings"

	"github.com/asteby/metacore-kernel/modelbase"
	"github.com/asteby/metacore-kernel/relsummary"
)

// AutoDeriveRefs is a TableTransformer that stamps ColumnDef.Ref on every
// foreign-key column whose name matches a belongs_to RelationDef declared on
// the model.
//
// Service.New does NOT register this transformer — auto-derivation runs
// inline inside computeTable so it sees the def the same factory invocation
// produced and avoids a second modelbase.Get round-trip per request. This
// function is exported for hosts that wire metadata production through a
// different surface and want the same behaviour.
//
// Idempotent and additive: an author-provided Ref always wins. Models
// without HasRelations are a no-op.
func AutoDeriveRefs(_ context.Context, modelKey string, meta *modelbase.TableMetadata) error {
	def, ok := modelbase.Get(modelKey)
	if !ok {
		return nil
	}
	deriveRefsFromDef(def, meta)
	return nil
}

// deriveRefsFromDef does the actual work given the already-resolved def.
// Internal helper used by computeTable so it can amortise the factory call. It
// does two additive things from a model's HasRelations declaration:
//
//   - stamps ColumnDef.Ref on FK columns whose name matches a belongs_to
//     relation (so the SDK renders a reference-aware select), and
//   - projects the inverse one_to_many / many_to_many relations onto
//     meta.Relations so a detail page can list the owner's child records
//     (vehicles, addresses, polymorphic attachments).
//
// Both are no-ops for models without HasRelations or without the relevant
// relation kinds, so the served payload of a flat model is unchanged.
func deriveRefsFromDef(def modelbase.ModelDefiner, meta *modelbase.TableMetadata) {
	if def == nil || meta == nil {
		return
	}
	rels, ok := def.(modelbase.HasRelations)
	if !ok {
		return
	}
	relations := rels.DefineRelations()
	if len(relations) == 0 {
		return
	}
	byCol := make(map[string]string, len(relations))
	var summaries []modelbase.ColumnDef
	for _, r := range relations {
		switch {
		case strings.EqualFold(r.Kind, "belongs_to"):
			// belongs_to feeds column Ref auto-derivation (the FK lives on THIS
			// model). It is not an inverse-view relation, so it is not projected
			// onto meta.Relations.
			if r.ForeignKey == "" || r.Through == "" {
				continue
			}
			if _, exists := byCol[r.ForeignKey]; !exists {
				byCol[r.ForeignKey] = r.Through
			}
		case strings.EqualFold(r.Kind, "one_to_many"), strings.EqualFold(r.Kind, "many_to_many"):
			// Inverse-view relations: surface them to the SDK so a detail page
			// renders a related-records panel. Through + ForeignKey are required;
			// skip malformed entries rather than emit a half-wired relation.
			if r.ForeignKey == "" || r.Through == "" {
				continue
			}
			meta.Relations = append(meta.Relations, modelbase.RelationMeta{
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
				Summary:      r.Summary,
			})
			if strings.EqualFold(r.Kind, "one_to_many") && r.Summary != nil {
				summaries = append(summaries, SummaryColumn(r))
			}
		}
	}
	meta.Columns = AppendSummaryColumns(meta.Columns, summaries)
	for i := range meta.Columns {
		col := &meta.Columns[i]
		if col.Ref != "" {
			continue
		}
		if target, ok := byCol[col.Key]; ok {
			col.Ref = target
		}
	}
}

// SummaryColumns returns the virtual list columns of the relations that declare
// a summary (one_to_many only), for hosts that build their own table metadata:
// append them to the served columns with AppendSummaryColumns so the SDK renders
// them and the kernel's list fills them (Service.FillRelationSummaries).
func SummaryColumns(rels []modelbase.RelationDef) []modelbase.ColumnDef {
	var out []modelbase.ColumnDef
	for _, r := range rels {
		if r.Summary != nil && strings.EqualFold(r.Kind, "one_to_many") {
			out = append(out, SummaryColumn(r))
		}
	}
	return out
}

// SummaryColumn is the virtual ColumnDef a relation's summary is served as: a
// read-only, non-sortable, non-filterable table cell of type relation_summary.
// Its value comes from dynamic.Service.List (relsummary.Value); the column
// stores nothing. ReadPermission rides the same gate as any column's.
func SummaryColumn(r modelbase.RelationDef) modelbase.ColumnDef {
	s := r.Summary
	label := s.Label
	if label == "" {
		label = r.Label
	}
	if label == "" {
		label = s.Key
	}
	return modelbase.ColumnDef{
		Key:            s.Key,
		Label:          label,
		Type:           relsummary.ColumnType,
		CellStyle:      relsummary.ColumnType,
		Readonly:       true,
		Visibility:     "table",
		CardRole:       s.CardRole,
		ReadPermission: s.ReadPermission,
		StyleConfig: map[string]interface{}{
			"relation":  r.Name,
			"limit":     relsummary.ClampLimit(s.Limit),
			"separator": relsummary.Separator(s.Separator),
		},
	}
}

// AppendSummaryColumns adds the summary columns after the physical ones. A
// summary whose key already names a column is dropped: a physical column always
// wins (the manifest validator rejects the collision; this guards compiled
// models).
func AppendSummaryColumns(cols, summaries []modelbase.ColumnDef) []modelbase.ColumnDef {
	for _, sc := range summaries {
		taken := false
		for _, c := range cols {
			if c.Key == sc.Key {
				taken = true
				break
			}
		}
		if !taken {
			cols = append(cols, sc)
		}
	}
	return cols
}
