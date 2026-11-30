package query

import (
	"errors"
	"testing"

	"github.com/asteby/metacore-kernel/modelbase"
	"github.com/asteby/metacore-kernel/relsummary"
)

// A relation summary is a virtual list column: the builder never whitelists it,
// so no sort, filter or search can reach SQL that names a column that is not there.
func TestBuilderDoesNotAllowVirtualSummaryColumn(t *testing.T) {
	meta := &modelbase.TableMetadata{
		Columns: []modelbase.ColumnDef{
			{Key: "number"},
			{Key: "products", Type: relsummary.ColumnType, CellStyle: relsummary.ColumnType},
		},
		SearchColumns: []string{"number", "products"},
		DefaultSortBy: "products",
	}
	b := New(meta)
	if _, ok := b.allowed["products"]; ok {
		t.Fatal("the virtual column must not be allowed")
	}
	if _, ok := b.allowed["number"]; !ok {
		t.Fatal("real columns stay allowed")
	}
	for _, s := range b.searchable {
		if s == "products" {
			t.Fatal("the virtual column must not be searchable")
		}
	}
	if col, _ := b.defaultSort(); col == "products" {
		t.Fatal("the virtual column cannot be the default sort")
	}
	err := b.CheckFilters(Params{Filters: map[string]Filter{"products": {Op: OpEq, Value: "x"}}})
	if !errors.Is(err, ErrUnknownFilter) {
		t.Fatalf("filter over the virtual column: %v", err)
	}
}
