package dynamic

// Relation summary against a real Postgres: the window query (ROW_NUMBER /
// COUNT OVER inside a subquery), numeric/uuid scanning and the data owner scope
// (which only resolves on the Postgres dialect). Needs TEST_POSTGRES_DSN (skipped
// without it); the name holds "Postgres" so the CI job that runs
// `-run Postgres ./dynamic/` executes it.

import (
	"context"
	"fmt"
	"reflect"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"github.com/asteby/metacore-kernel/manifest"
	"github.com/asteby/metacore-kernel/metadata"
	"github.com/asteby/metacore-kernel/modelbase"
	"github.com/asteby/metacore-kernel/query"
	"github.com/asteby/metacore-kernel/relsummary"
	"strings"
)

func TestRelationSummaryPostgres_OwnerScopeBatchAndNumeric(t *testing.T) {
	db, sfx := pgTestDB(t)
	parent, child := "RsPgOrder"+sfx, "RsPgLine"+sfx
	pt, ct := "rs_pg_orders_"+sfx, "rs_pg_lines_"+sfx
	defs := map[string]manifest.ModelDefinition{
		parent: {ModelKey: parent, TableName: pt, OrgScoped: true, Columns: []manifest.ColumnDef{{Name: "number", Type: "string"}}},
		child: {ModelKey: child, TableName: ct, OrgScoped: true, Columns: []manifest.ColumnDef{
			{Name: "order_id", Type: "uuid"}, {Name: "name", Type: "string"}, {Name: "qty", Type: "decimal"}, {Name: "position", Type: "integer"}}},
	}
	sum := &modelbase.RelationSummary{Key: "products", Template: "{qty} x {name}", Limit: 2, OrderBy: "position"}
	definers := map[string]rsDefiner{
		parent: {table: pt, cols: []modelbase.ColumnDef{{Key: "number"}}, rels: []modelbase.RelationDef{
			{Name: "lines", Kind: "one_to_many", Through: child, ForeignKey: "order_id", Summary: sum}}},
		child: {table: ct, cols: []modelbase.ColumnDef{
			{Key: "order_id", Type: "uuid"}, {Key: "name", Type: "text"}, {Key: "qty", Type: "numeric"}, {Key: "position", Type: "integer"}}},
	}
	types := map[string]reflect.Type{}
	for name, def := range defs {
		stmts, err := ToDDL(def, DDLOptions{Schema: "public", AlwaysOrgColumn: true, DataOwnerColumn: true})
		if err != nil {
			t.Fatal(err)
		}
		for _, s := range stmts {
			mustExec(t, db, s)
		}
		table := def.TableName
		t.Cleanup(func() { db.Exec("DROP TABLE IF EXISTS " + table) })
		typ, err := BuildStructTypeWithOptions(def, StructOptions{DataOwnerField: true, SoftDeleteGorm: true, IncludeCreatedBy: true})
		if err != nil {
			t.Fatal(err)
		}
		types[name] = typ
		d := definers[name]
		modelbase.Register(name, func() modelbase.ModelDefiner { return d })
	}
	var lineQueries int32
	db.Callback().Query().After("gorm:query").Register("rspg:count:"+sfx, func(tx *gorm.DB) {
		if !tx.DryRun && strings.Contains(tx.Statement.SQL.String(), ct) {
			atomic.AddInt32(&lineQueries, 1)
		}
	})
	svc := New(Config{
		AllowUnconfiguredPermissions: true,
		DB:                           db,
		Metadata:                     metadata.New(metadata.Config{CacheTTL: -1}),
		EnableOwnerScope:             true,
		ModelResolver: func(_ context.Context, name string) (any, bool) {
			typ, ok := types[name]
			if !ok {
				return nil, false
			}
			return reflect.New(typ).Interface(), true
		},
		TableNameResolver: func(_ context.Context, name string) (string, bool) {
			d, ok := defs[name]
			return d.TableName, ok
		},
	})

	org, a, b := uuid.New(), uuid.New(), uuid.New()
	user := newUser(org)
	order := uuid.New()
	mustExecArgs(t, db, fmt.Sprintf(`INSERT INTO %s (id, organization_id, number, data_owner_id) VALUES (?, ?, 'O', ?)`, pt), order.String(), org.String(), a.String())
	seed := func(name string, qty string, pos int, owner uuid.UUID, o uuid.UUID) {
		mustExecArgs(t, db, fmt.Sprintf(`INSERT INTO %s (id, organization_id, order_id, name, qty, position, data_owner_id) VALUES (?, ?, ?, ?, ?::numeric, ?, ?)`, ct),
			uuid.NewString(), o.String(), order.String(), name, qty, pos, owner.String())
	}
	seed("Whey", "2.0000", 1, a, org)
	seed("Creatina", "1.5000", 2, a, org)
	seed("OfB", "9", 3, b, org)
	seed("Foreign org", "9", 0, a, uuid.New())

	get := func(ctx context.Context) relsummary.Value {
		atomic.StoreInt32(&lineQueries, 0)
		rows, _, err := svc.List(ctx, parent, user, query.Params{Page: 1, PerPage: 50})
		if err != nil {
			t.Fatalf("list: %v", err)
		}
		if len(rows) != 1 {
			t.Fatalf("rows: %v", rows)
		}
		if n := atomic.LoadInt32(&lineQueries); n != 1 {
			t.Fatalf("one query on the child table per page, got %d", n)
		}
		v, ok := rows[0]["products"].(relsummary.Value)
		if !ok {
			t.Fatalf("no summary: %v", rows[0])
		}
		return v
	}

	v := get(tenantCtx(a, a))
	if v.Total != 2 || v.More != 0 || len(v.Items) != 2 || v.Items[0] != "2 x Whey" || v.Items[1] != "1.5 x Creatina" {
		t.Fatalf("owner A: %+v (the other owner and the other organization must not count; numeric trailing zeros are trimmed)", v)
	}
	both := get(tenantCtx(a, a, b))
	if both.Total != 3 || both.More != 1 {
		t.Fatalf("owners A+B: %+v", both)
	}
	// An owner that cannot read the parent gets no row: nothing to summarize.
	rows, _, err := svc.List(tenantCtx(b, b), parent, user, query.Params{Page: 1, PerPage: 50})
	if err != nil || len(rows) != 0 {
		t.Fatalf("owner B must not see A's order: %v %v", rows, err)
	}
	// Closed scope (empty Read) fails closed for the child query too.
	rows, _, err = svc.List(tenantCtx(a), parent, user, query.Params{Page: 1, PerPage: 50})
	if err != nil || len(rows) != 0 {
		t.Fatalf("empty Read must see nothing: %v %v", rows, err)
	}
}
