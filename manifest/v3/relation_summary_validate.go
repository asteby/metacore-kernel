package v3

import (
	"fmt"
	"regexp"

	"github.com/asteby/metacore-kernel/relsummary"
)

// relationSummaryKey is the shape of RelationSummary.key (mirrors the schema).
var relationSummaryKey = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)

// validateRelationSummary checks the `summary` of one model relation
// (relsummary package): it needs a one_to_many relation, a key that does not
// collide with a parent column or another summary of the model, a template whose
// {placeholders} are columns of the child model, an order_by that is a child
// column, a limit within the ceiling and a valid card_role / read_permission.
//
// The child columns are only checked when the child model is a model of this
// manifest (`addon` unset): a child of another addon is resolved by the kernel at
// list time, where an unknown placeholder fails closed (no summary).
// A relation without summary is not checked at all.
func validateRelationSummary(m *Manifest, where string, rel ModelRelation, ownCols map[string]struct{}, taken map[string]struct{}, colsByModel map[string]map[string]struct{}, warnings *[]string) []string {
	s := rel.Summary
	if s == nil {
		return nil
	}
	w := where + ".summary"
	var errs []string
	if rel.Kind != "one_to_many" {
		errs = append(errs, fmt.Sprintf("%s requires the relation to be one_to_many (got %q)", w, rel.Kind))
	}
	switch {
	case s.Key == "":
		errs = append(errs, fmt.Sprintf("%s.key is empty", w))
	case !relationSummaryKey.MatchString(s.Key):
		errs = append(errs, fmt.Sprintf("%s.key %q must match %s", w, s.Key, relationSummaryKey))
	default:
		if _, ok := summaryReservedKeys[s.Key]; ok {
			errs = append(errs, fmt.Sprintf("%s.key %q is a framework column / reserved name", w, s.Key))
		}
		if _, ok := ownCols[s.Key]; ok {
			errs = append(errs, fmt.Sprintf("%s.key %q collides with a column of the model", w, s.Key))
		}
		if _, dup := taken[s.Key]; dup {
			errs = append(errs, fmt.Sprintf("%s.key %q is declared by another summary of the model", w, s.Key))
		}
		taken[s.Key] = struct{}{}
	}
	fields, err := relsummary.Placeholders(s.Template)
	if err != nil {
		errs = append(errs, fmt.Sprintf("%s.template: %v", w, err))
	}
	if s.Limit < 0 || s.Limit > relsummary.MaxLimit {
		errs = append(errs, fmt.Sprintf("%s.limit %d must be between 0 and %d", w, s.Limit, relsummary.MaxLimit))
	}
	switch s.Order {
	case "", "asc", "desc":
	default:
		errs = append(errs, fmt.Sprintf("%s.order %q is not one of asc|desc", w, s.Order))
	}
	if n := len([]rune(s.Separator)); n > relsummary.MaxSeparatorRunes {
		errs = append(errs, fmt.Sprintf("%s.separator is longer than %d characters", w, relsummary.MaxSeparatorRunes))
	}
	if s.CardRole != "" {
		if _, ok := CardRoles[s.CardRole]; !ok {
			errs = append(errs, fmt.Sprintf("%s.card_role %q is not one of title|subtitle|metric|status|hidden", w, s.CardRole))
		}
	}
	errs = append(errs, validateReadPermission(m, w, s.ReadPermission)...)
	if rel.Addon != "" {
		return errs
	}
	childCols, ok := colsByModel[rel.Through]
	if !ok {
		if rel.Through != "" {
			errs = append(errs, fmt.Sprintf("%s: through %q is not a model of this manifest (declare `addon` when it belongs to another addon)", w, rel.Through))
		}
		return errs
	}
	for _, f := range fields {
		if _, ok := childCols[f]; !ok {
			errs = append(errs, fmt.Sprintf("%s.template: {%s} is not a column of model %q", w, f, rel.Through))
		}
	}
	if s.OrderBy != "" {
		if _, ok := childCols[s.OrderBy]; !ok {
			errs = append(errs, fmt.Sprintf("%s.order_by %q is not a column of model %q", w, s.OrderBy, rel.Through))
		}
	}
	if rel.ForeignKey != "" {
		if _, ok := childCols[rel.ForeignKey]; !ok {
			errs = append(errs, fmt.Sprintf("%s: foreign_key %q is not a column of model %q", w, rel.ForeignKey, rel.Through))
		} else if warnings != nil && !foreignKeyIndexed(m, rel.Through, rel.ForeignKey) {
			*warnings = append(*warnings, fmt.Sprintf("[relation_summary_fk_unindexed] %s: %s.%s has no index: the list reads the children of every row on the page by that column and would scan the table (declare an index starting with it, or searchable: true)", w, rel.Through, rel.ForeignKey))
		}
	}
	return errs
}

// summaryReservedKeys are the columns the framework stamps on every table (and
// UI names) that a summary key must not shadow even though they are not declared.
var summaryReservedKeys = map[string]struct{}{
	"id": {}, "organization_id": {}, "branch_id": {}, "data_owner_id": {},
	"created_at": {}, "updated_at": {}, "deleted_at": {},
	"created_by_id": {}, "updated_by_id": {}, "deleted_by_id": {},
	"actions": {}, "select": {},
}

// foreignKeyIndexed reports whether a declared index of the child model starts
// with the foreign key, or the column asks for its own index (searchable).
func foreignKeyIndexed(m *Manifest, model, fk string) bool {
	for _, mod := range m.Models {
		if mod.Key != model {
			continue
		}
		for _, c := range mod.Columns {
			if c.Name == fk && c.Searchable {
				return true
			}
		}
		for _, ix := range mod.Indices {
			if len(ix.Columns) > 0 && (ix.Columns[0] == fk || (ix.Columns[0] == "organization_id" && len(ix.Columns) > 1 && ix.Columns[1] == fk)) {
				return true
			}
		}
	}
	return false
}
