package dynamic

import (
	"context"
	"fmt"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"github.com/asteby/metacore-kernel/manifest"
	"github.com/asteby/metacore-kernel/metadata"
	"github.com/asteby/metacore-kernel/modelbase"
	"github.com/asteby/metacore-kernel/permission"
	"github.com/asteby/metacore-kernel/query"
	"github.com/asteby/metacore-kernel/relsummary"
)

// Relation summary column (relsummary, modelbase.RelationDef.Summary): the list
// of a parent serves a short summary of its one_to_many children from ONE
// batched query, scoped like the child model's own list.
//
// Harness: RsOrder (parent) with a summary over RsLine (child), plus a second
// summary over RsNote (a polymorphic child with a static scope and a gated
// column), so a page carries two summaries.

const permRsViewCost = "rs.line.view_cost"

type rsDefiner struct {
	table string
	cols  []modelbase.ColumnDef
	rels  []modelbase.RelationDef
}

func (d rsDefiner) TableName() string { return d.table }
func (d rsDefiner) DefineTable() modelbase.TableMetadata {
	return modelbase.TableMetadata{Title: d.table, Columns: append([]modelbase.ColumnDef{{Key: "id"}}, d.cols...)}
}
func (d rsDefiner) DefineModal() modelbase.ModalMetadata {
	return modelbase.ModalMetadata{Title: d.table}
}
func (d rsDefiner) DefineRelations() []modelbase.RelationDef { return d.rels }

type rsFixture struct {
	svc    *Service
	db     *gorm.DB
	org    uuid.UUID
	other  uuid.UUID
	full   modelbase.AuthUser // reads parent, lines, notes and the gated cost
	basic  modelbase.AuthUser // reads parent, lines and notes, not the cost
	noline modelbase.AuthUser // reads the parent only
	nogate modelbase.AuthUser // reads everything but cannot hold the summary's own permission
	lines  *int32             // queries seen on rs_lines
}

func rsRelations(sumLines *modelbase.RelationSummary) []modelbase.RelationDef {
	return []modelbase.RelationDef{
		{Name: "lines", Kind: "one_to_many", Through: "RsLine", ForeignKey: "order_id", Summary: sumLines},
		{Name: "notes", Kind: "one_to_many", Through: "RsNote", ForeignKey: "owner_id",
			Scope:   map[string]string{"owner_model": "RsOrder"},
			Summary: &modelbase.RelationSummary{Key: "note_text", Template: "{body}", Limit: 2, Separator: " | "}},
	}
}

func newRSFixture(t *testing.T, sum *modelbase.RelationSummary, owner bool, tweak func(*Config)) *rsFixture {
	t.Helper()
	db := setupTestDB(t)
	defs := map[string]manifest.ModelDefinition{
		"RsOrder": {ModelKey: "RsOrder", TableName: "rs_orders", OrgScoped: true, Columns: []manifest.ColumnDef{{Name: "number", Type: "string"}}},
		"RsLine": {ModelKey: "RsLine", TableName: "rs_lines", OrgScoped: true, Columns: []manifest.ColumnDef{
			{Name: "order_id", Type: "uuid"}, {Name: "name", Type: "string"}, {Name: "qty", Type: "decimal"},
			{Name: "cost", Type: "decimal"}, {Name: "position", Type: "integer"}}},
		"RsNote": {ModelKey: "RsNote", TableName: "rs_notes", OrgScoped: true, Columns: []manifest.ColumnDef{
			{Name: "owner_id", Type: "uuid"}, {Name: "owner_model", Type: "string"}, {Name: "body", Type: "string"}}},
	}
	definers := map[string]rsDefiner{
		"RsOrder": {table: "rs_orders", cols: []modelbase.ColumnDef{{Key: "number"}}, rels: rsRelations(sum)},
		"RsLine": {table: "rs_lines", cols: []modelbase.ColumnDef{
			{Key: "order_id", Type: "uuid"}, {Key: "name", Type: "text"},
			{Key: "qty", Type: "numeric"}, {Key: "cost", Type: "numeric", ReadPermission: permRsViewCost}, {Key: "position", Type: "integer"}}},
		"RsNote": {table: "rs_notes", cols: []modelbase.ColumnDef{{Key: "owner_id"}, {Key: "owner_model"}, {Key: "body", Type: "text"}}},
	}
	types := map[string]reflect.Type{}
	for name, def := range defs {
		cols := "id TEXT PRIMARY KEY, organization_id TEXT, created_at DATETIME, updated_at DATETIME, deleted_at DATETIME, created_by_id TEXT, updated_by_id TEXT, deleted_by_id TEXT, data_owner_id TEXT"
		for _, c := range def.Columns {
			sqlType := "TEXT"
			switch c.Type {
			case "decimal":
				sqlType = "REAL"
			case "integer":
				sqlType = "INTEGER"
			}
			cols += ", " + c.Name + " " + sqlType
		}
		mustExec(t, db, fmt.Sprintf("CREATE TABLE %s (%s)", def.TableName, cols))
		typ, err := BuildStructTypeWithOptions(def, StructOptions{DataOwnerField: owner})
		if err != nil {
			t.Fatal(err)
		}
		types[name] = typ
		d := definers[name]
		modelbase.Register(name, func() modelbase.ModelDefiner { return d })
	}
	crud := func(models ...string) []permission.Capability {
		var out []permission.Capability
		for _, m := range models {
			for _, a := range []string{"read", "create", "update", "delete"} {
				out = append(out, permission.Cap(m, a))
			}
		}
		return out
	}
	store := permission.NewInMemoryStore(map[permission.Role][]permission.Capability{
		"full":   append(crud("RsOrder", "RsLine", "RsNote"), permRsViewCost, "rs.order.view_lines"),
		"basic":  append(crud("RsOrder", "RsLine", "RsNote"), "rs.order.view_lines"),
		"noline": append(crud("RsOrder", "RsNote"), "rs.order.view_lines"),
		"nogate": crud("RsOrder", "RsLine", "RsNote"),
	}, nil)
	var lineQueries int32
	db.Callback().Query().After("gorm:query").Register("rs:count", func(tx *gorm.DB) {
		if !tx.DryRun && strings.Contains(tx.Statement.SQL.String(), "rs_lines") {
			atomic.AddInt32(&lineQueries, 1)
		}
	})
	cfg := Config{
		AllowUnconfiguredPermissions: true,
		DB:                           db,
		Metadata:                     metadata.New(metadata.Config{CacheTTL: -1}),
		Permissions:                  permission.New(permission.Config{Store: store}),
		DisableEventOutbox:           true,
		EnableOwnerScope:             owner,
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
	}
	if tweak != nil {
		tweak(&cfg)
	}
	org := uuid.New()
	mk := func(role string) modelbase.AuthUser { return &fakeUser{id: uuid.New(), orgID: org, role: role} }
	return &rsFixture{svc: New(cfg), db: db, org: org, other: uuid.New(),
		full: mk("full"), basic: mk("basic"), noline: mk("noline"), nogate: mk("nogate"), lines: &lineQueries}
}

// order inserts a parent (and returns its id).
func (f *rsFixture) order(t *testing.T, org uuid.UUID, number string) string {
	t.Helper()
	id := uuid.NewString()
	rsExec(t, f.db, "INSERT INTO rs_orders (id, organization_id, number) VALUES (?, ?, ?)", id, org.String(), number)
	return id
}

func (f *rsFixture) line(t *testing.T, org uuid.UUID, order, name string, qty float64, pos int, owner string) string {
	t.Helper()
	id := uuid.NewString()
	var o any
	if owner != "" {
		o = owner
	}
	rsExec(t, f.db, "INSERT INTO rs_lines (id, organization_id, order_id, name, qty, cost, position, data_owner_id) VALUES (?, ?, ?, ?, ?, ?, ?, ?)",
		id, org.String(), order, name, qty, 99.5, pos, o)
	return id
}

func (f *rsFixture) list(t *testing.T, user modelbase.AuthUser, params query.Params) []map[string]any {
	t.Helper()
	return f.listCtx(t, context.Background(), user, params)
}

func (f *rsFixture) listCtx(t *testing.T, ctx context.Context, user modelbase.AuthUser, params query.Params) []map[string]any {
	t.Helper()
	items, _, err := f.svc.List(ctx, "RsOrder", user, params)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	return items
}

func byNumber(items []map[string]any) map[string]map[string]any {
	out := map[string]map[string]any{}
	for _, it := range items {
		out[fmt.Sprint(it["number"])] = it
	}
	return out
}

func sumOf(t *testing.T, row map[string]any, key string) relsummary.Value {
	t.Helper()
	raw, ok := row[key]
	if !ok {
		t.Fatalf("row has no %q: %v", key, row)
	}
	v, ok := raw.(relsummary.Value)
	if !ok {
		t.Fatalf("%q is %T, want relsummary.Value", key, raw)
	}
	return v
}

var rsLinesSummary = &modelbase.RelationSummary{Key: "products", Template: "{qty} x {name}", Limit: 2, OrderBy: "position"}

func TestRelationSummary_NoChildrenManyChildrenAndCap(t *testing.T) {
	f := newRSFixture(t, rsLinesSummary, false, nil)
	f.order(t, f.org, "A-empty")
	one := f.order(t, f.org, "B-one")
	many := f.order(t, f.org, "C-many")
	f.line(t, f.org, one, "Whey", 2, 1, "")
	// Inserted out of order: position, not insertion, orders them.
	f.line(t, f.org, many, "Third", 1, 3, "")
	f.line(t, f.org, many, "First", 3, 1, "")
	f.line(t, f.org, many, "Second", 1.5, 2, "")
	for i := 0; i < 40; i++ {
		f.line(t, f.org, many, fmt.Sprintf("Extra %d", i), 1, 10+i, "")
	}

	rows := byNumber(f.list(t, f.full, query.Params{PerPage: 50}))

	if v := sumOf(t, rows["A-empty"], "products"); len(v.Items) != 0 || v.Total != 0 || v.More != 0 || v.Text != "" {
		t.Fatalf("a parent without children must serve an empty summary, got %+v", v)
	}
	if v := sumOf(t, rows["B-one"], "products"); v.Total != 1 || v.More != 0 || len(v.Items) != 1 || v.Items[0] != "2 x Whey" || v.Text != "2 x Whey" {
		t.Fatalf("one child: %+v", v)
	}
	v := sumOf(t, rows["C-many"], "products")
	if v.Total != 43 || v.More != 41 || len(v.Items) != 2 {
		t.Fatalf("limit/total/more: %+v", v)
	}
	if v.Items[0] != "3 x First" || v.Items[1] != "1.5 x Second" || v.Text != "3 x First, 1.5 x Second" {
		t.Fatalf("order_by position and the number format: %+v", v)
	}
}

func TestRelationSummary_DescOrderAndLimitCeiling(t *testing.T) {
	sum := &modelbase.RelationSummary{Key: "products", Template: "{name}", Limit: 500, OrderBy: "position", Order: "desc"}
	f := newRSFixture(t, sum, false, nil)
	o := f.order(t, f.org, "O")
	for i := 0; i < 30; i++ {
		f.line(t, f.org, o, fmt.Sprintf("L%02d", i), 1, i, "")
	}
	v := sumOf(t, byNumber(f.list(t, f.full, query.Params{}))["O"], "products")
	if len(v.Items) != relsummary.MaxLimit || v.Total != 30 || v.More != 30-relsummary.MaxLimit {
		t.Fatalf("a declared limit above the ceiling is clamped: %+v", v)
	}
	if v.Items[0] != "L29" || v.Items[1] != "L28" {
		t.Fatalf("desc: %v", v.Items)
	}
}

// One query on the child table per page however many parents it has.
func TestRelationSummary_NoNPlusOne(t *testing.T) {
	f := newRSFixture(t, rsLinesSummary, false, nil)
	for i := 0; i < 25; i++ {
		o := f.order(t, f.org, fmt.Sprintf("N%02d", i))
		f.line(t, f.org, o, "x", 1, 1, "")
		f.line(t, f.org, o, "y", 1, 2, "")
	}
	atomic.StoreInt32(f.lines, 0)
	items := f.list(t, f.full, query.Params{PerPage: 25})
	if len(items) != 25 {
		t.Fatalf("page: %d", len(items))
	}
	if got := atomic.LoadInt32(f.lines); got != 1 {
		t.Fatalf("expected exactly 1 query on rs_lines for the page, got %d", got)
	}
	for _, it := range items {
		if v := sumOf(t, it, "products"); v.Total != 2 {
			t.Fatalf("%v: %+v", it["number"], v)
		}
	}
}

// Children of another organization that point at this organization's parent are
// neither shown nor counted; soft-deleted children neither.
func TestRelationSummary_OtherOrganizationAndSoftDelete(t *testing.T) {
	f := newRSFixture(t, rsLinesSummary, false, nil)
	o := f.order(t, f.org, "O")
	f.line(t, f.org, o, "Mine", 1, 1, "")
	f.line(t, f.other, o, "Foreign", 9, 0, "")
	gone := f.line(t, f.org, o, "Deleted", 1, 2, "")
	rsExec(t, f.db, "UPDATE rs_lines SET deleted_at = CURRENT_TIMESTAMP WHERE id = ?", gone)

	v := sumOf(t, byNumber(f.list(t, f.full, query.Params{}))["O"], "products")
	if v.Total != 1 || len(v.Items) != 1 || v.Items[0] != "1 x Mine" {
		t.Fatalf("scope leak: %+v", v)
	}
	// The other organization does not see this parent at all.
	if rows := f.list(t, &fakeUser{id: uuid.New(), orgID: f.other, role: "full"}, query.Params{}); len(rows) != 0 {
		t.Fatalf("other org sees parents: %v", rows)
	}
}

// branchScoper is a host scoper: organization plus the caller's branch, matched
// on data_owner_id. The summary must go through the SAME scoper as the list.
type branchScoper struct{ branches map[uuid.UUID]string }

func (b branchScoper) ScopeQuery(db *gorm.DB, user modelbase.AuthUser) *gorm.DB {
	db = OrganizationScoper{}.ScopeQuery(db, user)
	if br, ok := b.branches[user.GetID()]; ok {
		return db.Where("data_owner_id = ?", br)
	}
	return db.Where("1 = 0")
}

// The branch / data owner scope of the host applies to the children too.
func TestRelationSummary_BranchScope(t *testing.T) {
	scoper := branchScoper{branches: map[uuid.UUID]string{}}
	f := newRSFixture(t, rsLinesSummary, false, func(c *Config) { c.Scoper = scoper })
	a, b := uuid.NewString(), uuid.NewString()
	o := f.order(t, f.org, "O")
	rsExec(t, f.db, "UPDATE rs_orders SET data_owner_id = ?", a)
	f.line(t, f.org, o, "OfA", 1, 1, a)
	f.line(t, f.org, o, "OfB", 1, 2, b)
	f.line(t, f.org, o, "OfA2", 1, 3, a)
	userA := &fakeUser{id: uuid.New(), orgID: f.org, role: "full"}
	userB := &fakeUser{id: uuid.New(), orgID: f.org, role: "full"}
	scoper.branches[userA.id] = a
	scoper.branches[userB.id] = b

	got := sumOf(t, byNumber(f.list(t, userA, query.Params{}))["O"], "products")
	if got.Total != 2 || got.Items[0] != "1 x OfA" || got.Items[1] != "1 x OfA2" {
		t.Fatalf("branch A must only see its children: %+v", got)
	}
	if rows := f.list(t, userB, query.Params{}); len(rows) != 0 {
		t.Fatalf("branch B sees A's parent: %v", rows)
	}
}

// A placeholder over a column the caller may not read yields no summary (never
// a partial one); a template that avoids it still works for the same caller.
func TestRelationSummary_ProtectedColumn(t *testing.T) {
	gated := &modelbase.RelationSummary{Key: "products", Template: "{name} ({cost})"}
	f := newRSFixture(t, gated, false, nil)
	o := f.order(t, f.org, "O")
	f.line(t, f.org, o, "Whey", 1, 1, "")

	if v := sumOf(t, byNumber(f.list(t, f.full, query.Params{}))["O"], "products"); v.Items[0] != "Whey (99.5)" {
		t.Fatalf("holder of the permission: %+v", v)
	}
	basic := byNumber(f.list(t, f.basic, query.Params{}))["O"]
	if _, ok := basic["products"]; ok {
		t.Fatalf("a caller who cannot read cost must get no summary: %v", basic["products"])
	}
	if _, ok := basic["note_text"]; !ok {
		t.Fatalf("the other summary is unaffected: %v", basic)
	}

	ordered := &modelbase.RelationSummary{Key: "products", Template: "{name}", OrderBy: "cost"}
	f2 := newRSFixture(t, ordered, false, nil)
	o2 := f2.order(t, f2.org, "O")
	f2.line(t, f2.org, o2, "Whey", 1, 1, "")
	if _, ok := byNumber(f2.list(t, f2.basic, query.Params{}))["O"]["products"]; ok {
		t.Fatal("ordering by an unreadable column is a side channel: no summary")
	}
}

// No list permission on the child model, an unknown or unsafe column, a missing
// child model: fail closed, the key is simply absent and the list still works.
func TestRelationSummary_FailClosed(t *testing.T) {
	f := newRSFixture(t, rsLinesSummary, false, nil)
	o := f.order(t, f.org, "O")
	f.line(t, f.org, o, "Whey", 1, 1, "")
	row := byNumber(f.list(t, f.noline, query.Params{}))["O"]
	if row == nil {
		t.Fatal("the list itself must still be served")
	}
	if _, ok := row["products"]; ok {
		t.Fatalf("a caller without list permission on the child got a summary: %v", row["products"])
	}

	for name, sum := range map[string]*modelbase.RelationSummary{
		"unknown column":  {Key: "products", Template: "{nope}"},
		"bad template":    {Key: "products", Template: "no placeholder"},
		"unsafe order_by": {Key: "products", Template: "{name}", OrderBy: "name; DROP TABLE rs_lines"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newRSFixture(t, sum, false, nil)
			o := f.order(t, f.org, "O")
			f.line(t, f.org, o, "Whey", 1, 1, "")
			if _, ok := byNumber(f.list(t, f.full, query.Params{}))["O"]["products"]; ok {
				t.Fatal("must fail closed")
			}
			var n int64
			f.db.Raw("SELECT COUNT(*) FROM rs_lines").Scan(&n)
			if n != 1 {
				t.Fatalf("table damaged: %d", n)
			}
		})
	}

	ghost := &modelbase.RelationSummary{Key: "ghosts", Template: "{name}"}
	f3 := newRSFixture(t, rsLinesSummary, false, nil)
	h := rsDefiner{table: "rs_orders", cols: []modelbase.ColumnDef{{Key: "number"}}, rels: []modelbase.RelationDef{
		{Name: "ghosts", Kind: "one_to_many", Through: "RsGhost", ForeignKey: "order_id", Summary: ghost}}}
	modelbase.Register("RsOrder", func() modelbase.ModelDefiner { return h })
	o3 := f3.order(t, f3.org, "G")
	if _, ok := byNumber(f3.list(t, f3.full, query.Params{}))["G"]["ghosts"]; ok || o3 == "" {
		t.Fatal("a child model that is not installed yields no summary")
	}
}

// The summary's own read_permission removes the key (and skips the query).
func TestRelationSummary_ReadPermission(t *testing.T) {
	sum := &modelbase.RelationSummary{Key: "products", Template: "{name}", ReadPermission: "rs.order.view_lines"}
	f := newRSFixture(t, sum, false, nil)
	o := f.order(t, f.org, "O")
	f.line(t, f.org, o, "Whey", 1, 1, "")
	if _, ok := byNumber(f.list(t, f.full, query.Params{}))["O"]["products"]; !ok {
		t.Fatal("holder must see the summary")
	}
	atomic.StoreInt32(f.lines, 0)
	if _, ok := byNumber(f.list(t, f.nogate, query.Params{}))["O"]["products"]; ok {
		t.Fatal("caller without the summary's read_permission must not see it")
	}
	if n := atomic.LoadInt32(f.lines); n != 0 {
		t.Fatalf("the child query must not run for a denied summary, ran %d", n)
	}
}

// A static relation scope (polymorphic children) filters the child query, and
// ?fields= that drops the key skips it.
func TestRelationSummary_ScopeAndFieldsProjection(t *testing.T) {
	f := newRSFixture(t, rsLinesSummary, false, nil)
	o := f.order(t, f.org, "O")
	for i, m := range []string{"RsOrder", "Other", "RsOrder", "RsOrder"} {
		rsExec(t, f.db, "INSERT INTO rs_notes (id, organization_id, owner_id, owner_model, body) VALUES (?, ?, ?, ?, ?)",
			uuid.NewString(), f.org.String(), o, m, fmt.Sprintf("%s-%d", m, i))
	}
	row := byNumber(f.list(t, f.full, query.Params{}))["O"]
	v := sumOf(t, row, "note_text")
	if v.Total != 3 || len(v.Items) != 2 || v.More != 1 || !strings.Contains(v.Text, " | ") || strings.Contains(v.Text, "Other") {
		t.Fatalf("scope / separator: %+v", v)
	}

	atomic.StoreInt32(f.lines, 0)
	proj := byNumber(f.list(t, f.full, query.Params{Fields: []string{"number", "note_text"}}))["O"]
	if _, ok := proj["products"]; ok {
		t.Fatalf("projection must drop products: %v", proj)
	}
	if n := atomic.LoadInt32(f.lines); n != 0 {
		t.Fatalf("a projected-out summary must not query: %d", n)
	}
}

func TestRelationSummary_ServedColumn(t *testing.T) {
	f := newRSFixture(t, &modelbase.RelationSummary{Key: "products", Label: "Productos", Template: "{name}", Limit: 4, CardRole: "subtitle"}, false, nil)
	meta, err := f.svc.TableMetadata(context.Background(), "RsOrder")
	if err != nil {
		t.Fatal(err)
	}
	var col *modelbase.ColumnDef
	for i := range meta.Columns {
		if meta.Columns[i].Key == "products" {
			col = &meta.Columns[i]
		}
	}
	if col == nil || col.Type != relsummary.ColumnType || col.CellStyle != relsummary.ColumnType || col.Label != "Productos" ||
		col.CardRole != "subtitle" || col.Sortable || col.Filterable || !col.Readonly || col.StyleConfig["limit"] != 4 {
		t.Fatalf("served column: %+v", col)
	}
	if len(meta.Relations) != 2 || meta.Relations[0].Summary == nil || meta.Relations[0].Summary.Template != "{name}" {
		t.Fatalf("relations: %+v", meta.Relations)
	}
}

func TestRelationSummary_FormatValue(t *testing.T) {
	cases := []struct {
		v    any
		typ  string
		want string
	}{
		{"2.5000", "numeric", "2.5"}, {"3.000", "numeric", "3"}, {"10", "numeric", "10"}, {"100.0", "numeric", "100"},
		{"1.50", "text", "1.50"}, {float64(2), "numeric", "2"}, {1.25, "numeric", "1.25"}, {int64(7), "integer", "7"},
		{[]byte("4.10"), "decimal", "4.1"}, {nil, "text", ""}, {map[string]any{"a": 1}, "jsonb", ""}, {true, "boolean", "true"},
	}
	for _, c := range cases {
		if got := formatSummaryValue(c.v, c.typ); got != c.want {
			t.Errorf("format(%v,%s)=%q want %q", c.v, c.typ, got, c.want)
		}
	}
}

func rsExec(t *testing.T, db *gorm.DB, sql string, args ...any) {
	t.Helper()
	if err := db.Exec(sql, args...).Error; err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
}

func (b branchScoper) InjectOnCreate(input map[string]any, user modelbase.AuthUser) {
	OrganizationScoper{}.InjectOnCreate(input, user)
}
