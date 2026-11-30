package dynamic

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"

	"github.com/asteby/metacore-kernel/modelbase"
	"github.com/asteby/metacore-kernel/query"
)

// Host-enforced authorization (Ops builds the service with Permissions nil and
// PermissionsEnforcedByHost): the child must NOT be read without the hook.

func hostEnforced(c *Config) {
	c.Permissions = nil
	c.AllowUnconfiguredPermissions = false
	c.PermissionsEnforcedByHost = true
}

func TestRelationSummary_HostEnforcedFailsClosedWithoutAuthorizer(t *testing.T) {
	f := newRSFixture(t, rsLinesSummary, false, hostEnforced)
	o := f.order(t, f.org, "O")
	f.line(t, f.org, o, "Whey", 1, 1, "")
	atomic.StoreInt32(f.lines, 0)
	row := byNumber(f.list(t, f.noline, query.Params{}))["O"]
	if row == nil {
		t.Fatal("the list itself is served")
	}
	if _, ok := row["products"]; ok {
		t.Fatalf("host-enforced without RelatedReadAuthorizer must not read the child: %v", row["products"])
	}
	if n := atomic.LoadInt32(f.lines); n != 0 {
		t.Fatalf("the child table must not be queried, ran %d", n)
	}
}

func TestRelationSummary_HostEnforcedWithAuthorizer(t *testing.T) {
	var asked []string
	hook := func(_ context.Context, u modelbase.AuthUser, model string) error {
		asked = append(asked, model)
		if u.GetRole() == "noline" && model == "RsLine" {
			return ErrForbidden
		}
		return nil
	}
	f := newRSFixture(t, rsLinesSummary, false, func(c *Config) { hostEnforced(c); c.RelatedReadAuthorizer = hook })
	o := f.order(t, f.org, "O")
	f.line(t, f.org, o, "Whey", 1, 1, "")
	if v := sumOf(t, byNumber(f.list(t, f.full, query.Params{}))["O"], "products"); v.Total != 1 {
		t.Fatalf("authorized caller: %+v", v)
	}
	if _, ok := byNumber(f.list(t, f.noline, query.Params{}))["O"]["products"]; ok {
		t.Fatal("the hook denied RsLine: no summary")
	}
	if len(asked) == 0 || asked[0] != "RsLine" {
		t.Fatalf("the hook must be asked about the child model: %v", asked)
	}
}

func TestRelationSummary_HostEnforcedGatedColumn(t *testing.T) {
	gated := newGatedSummary()
	allow := func(context.Context, modelbase.AuthUser, string) error { return nil }

	// Hook but no ColumnReadChecker: the gated column cannot be decided, so closed.
	f := newRSFixture(t, gated, false, func(c *Config) { hostEnforced(c); c.RelatedReadAuthorizer = allow })
	o := f.order(t, f.org, "O")
	f.line(t, f.org, o, "Whey", 1, 1, "")
	if _, ok := byNumber(f.list(t, f.full, query.Params{}))["O"]["products"]; ok {
		t.Fatal("a gated column without a ColumnReadChecker must fail closed")
	}

	for _, allowCol := range []bool{false, true} {
		allowCol := allowCol
		f := newRSFixture(t, gated, false, func(c *Config) {
			hostEnforced(c)
			c.RelatedReadAuthorizer = allow
			c.ColumnReadChecker = func(_ context.Context, _ modelbase.AuthUser, perm string) bool {
				return allowCol && perm == permRsViewCost
			}
		})
		o := f.order(t, f.org, "O")
		f.line(t, f.org, o, "Whey", 1, 1, "")
		_, ok := byNumber(f.list(t, f.full, query.Params{}))["O"]["products"]
		if ok != allowCol {
			t.Fatalf("checker allows=%v: served=%v", allowCol, ok)
		}
	}
}

func newGatedSummary() *modelbase.RelationSummary {
	return &modelbase.RelationSummary{Key: "products", Template: "{name} ({cost})"}
}

// The virtual column cannot be sorted / filtered / searched (it was a 500).
func TestRelationSummary_VirtualColumnIsNotQueryable(t *testing.T) {
	f := newRSFixture(t, rsLinesSummary, false, nil)
	o := f.order(t, f.org, "O")
	f.line(t, f.org, o, "Whey", 1, 1, "")
	if rows := f.list(t, f.full, query.Params{SortBy: "products", Order: "asc"}); len(rows) != 1 {
		t.Fatalf("sort by the summary: %v", rows)
	}
	_, _, err := f.svc.List(context.Background(), "RsOrder", f.full, query.Params{
		Filters: map[string]query.Filter{"products": {Op: query.OpEq, Value: "x"}}})
	if !errors.Is(err, query.ErrUnknownFilter) {
		t.Fatalf("filter over the summary: want ErrUnknownFilter, got %v", err)
	}
	if _, _, err := f.svc.List(context.Background(), "RsOrder", f.full, query.Params{Search: "O"}); err != nil {
		t.Fatalf("search: %v", err)
	}
}

// A child that was read but renders empty is neither an item nor a +N.
func TestRelationSummary_BlankRowsAreNotMore(t *testing.T) {
	sum := &modelbase.RelationSummary{Key: "products", Template: "{name}", Limit: 3}
	f := newRSFixture(t, sum, false, nil)
	o := f.order(t, f.org, "O")
	for i := 0; i < 3; i++ {
		rsExec(t, f.db, "INSERT INTO rs_lines (id, organization_id, order_id, name, position) VALUES (?, ?, ?, NULL, ?)", uuid.NewString(), f.org.String(), o, i)
	}
	v := sumOf(t, byNumber(f.list(t, f.full, query.Params{}))["O"], "products")
	if len(v.Items) != 0 || v.Total != 3 || v.More != 0 {
		t.Fatalf("blank rows must not announce more: %+v", v)
	}
}

func TestRelationSummary_NullFallback(t *testing.T) {
	sum := &modelbase.RelationSummary{Key: "products", Template: "{name|sin nombre}", Limit: 3, OrderBy: "position"}
	f := newRSFixture(t, sum, false, nil)
	o := f.order(t, f.org, "O")
	rsExec(t, f.db, "INSERT INTO rs_lines (id, organization_id, order_id, name, position) VALUES (?, ?, ?, NULL, 1)", uuid.NewString(), f.org.String(), o)
	f.line(t, f.org, o, "Whey", 1, 2, "")
	v := sumOf(t, byNumber(f.list(t, f.full, query.Params{}))["O"], "products")
	if len(v.Items) != 2 || v.Items[0] != "sin nombre" || v.Items[1] != "Whey" {
		t.Fatalf("fallback: %+v", v)
	}
}

// A relation whose through is qualified (addon.Model) resolves like a ref.
func TestRelationSummary_QualifiedThrough(t *testing.T) {
	f := newRSFixture(t, rsLinesSummary, false, nil)
	h := rsDefiner{table: "rs_orders", cols: []modelbase.ColumnDef{{Key: "number"}}, rels: []modelbase.RelationDef{
		{Name: "lines", Kind: "one_to_many", Through: "pricing.RsLine", ForeignKey: "order_id", Summary: rsLinesSummary}}}
	modelbase.Register("RsOrder", func() modelbase.ModelDefiner { return h })
	o := f.order(t, f.org, "Q")
	f.line(t, f.org, o, "Whey", 2, 1, "")
	if v := sumOf(t, byNumber(f.list(t, f.full, query.Params{}))["Q"], "products"); v.Total != 1 {
		t.Fatalf("qualified through: %+v", v)
	}
}

// Hosts with their own list route fill the rows with the same rules.
func TestRelationSummary_FillRelationSummariesForHostLists(t *testing.T) {
	f := newRSFixture(t, rsLinesSummary, false, nil)
	o := f.order(t, f.org, "O")
	f.line(t, f.org, o, "Whey", 2, 1, "")
	rows := []map[string]any{{"id": o, "number": "O"}}
	f.svc.FillRelationSummaries(context.Background(), "RsOrder", f.full, nil, rows)
	if v := sumOf(t, rows[0], "products"); v.Items[0] != "2 x Whey" {
		t.Fatalf("%+v", v)
	}
	rows = []map[string]any{{"id": o, "number": "O"}}
	f.svc.FillRelationSummaries(context.Background(), "RsOrder", f.noline, nil, rows)
	if _, ok := rows[0]["products"]; ok {
		t.Fatal("no summary without access to the child model")
	}
	rows = []map[string]any{{"id": o, "number": "O"}}
	f.svc.FillRelationSummaries(context.Background(), "RsOrder", f.full, []string{"number"}, rows)
	if _, ok := rows[0]["products"]; ok {
		t.Fatal("projected out")
	}
}

// The summary's OWN read_permission under host authorization: it needs the
// host's ColumnReadChecker, never defaults to everybody.
func TestRelationSummary_OwnReadPermissionUnderHostAuthorization(t *testing.T) {
	own := func() *modelbase.RelationSummary {
		return &modelbase.RelationSummary{Key: "products", Template: "{name}", ReadPermission: "rs.order.view_lines"}
	}
	allow := func(context.Context, modelbase.AuthUser, string) error { return nil }
	cases := []struct {
		name    string
		checker ColumnReadChecker
		served  bool
	}{
		{"hook but no checker", nil, false},
		{"checker grants", func(context.Context, modelbase.AuthUser, string) bool { return true }, true},
		{"checker denies", func(context.Context, modelbase.AuthUser, string) bool { return false }, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newRSFixture(t, own(), false, func(cfg *Config) {
				hostEnforced(cfg)
				cfg.RelatedReadAuthorizer = allow
				cfg.ColumnReadChecker = c.checker
			})
			o := f.order(t, f.org, "O")
			f.line(t, f.org, o, "Whey", 1, 1, "")
			if _, ok := byNumber(f.list(t, f.full, query.Params{}))["O"]["products"]; ok != c.served {
				t.Fatalf("served=%v want %v", ok, c.served)
			}
		})
	}
}

// A host with its own metadata may serve Relations.Summary without the virtual
// column: the read_permission is still evaluated (rows come from FillRelationSummaries).
func TestRelationSummary_OwnReadPermissionWithoutServedColumn(t *testing.T) {
	sum := &modelbase.RelationSummary{Key: "products", Template: "{name}", ReadPermission: "rs.order.view_lines"}
	var granted atomic.Bool
	f := newRSFixture(t, sum, false, func(cfg *Config) {
		cfg.ColumnReadChecker = func(context.Context, modelbase.AuthUser, string) bool { return granted.Load() }
	})
	o := f.order(t, f.org, "O")
	f.line(t, f.org, o, "Whey", 1, 1, "")
	meta, err := f.svc.TableMetadata(context.Background(), "RsOrder")
	if err != nil {
		t.Fatal(err)
	}
	cp := *meta
	cp.Columns = nil
	for _, c := range meta.Columns {
		if c.Key != "products" {
			cp.Columns = append(cp.Columns, c)
		}
	}
	run := func() map[string]any {
		rows := []map[string]any{{"id": o, "number": "O"}}
		f.svc.mergeRelationSummaries(context.Background(), "RsOrder", &cp, &ReadMask{}, f.full, query.Params{}, rows)
		return rows[0]
	}
	if _, ok := run()["products"]; ok {
		t.Fatal("checker denies: not served, even with the column missing from the metadata")
	}
	granted.Store(true)
	if _, ok := run()["products"]; !ok {
		t.Fatal("checker grants: served")
	}
}

// A summary whose key is also a physical column never overwrites it.
func TestRelationSummary_DoesNotOverwritePhysicalColumn(t *testing.T) {
	sum := &modelbase.RelationSummary{Key: "number", Template: "{name}"}
	f := newRSFixture(t, sum, false, nil)
	o := f.order(t, f.org, "REAL-NUMBER")
	f.line(t, f.org, o, "Whey", 1, 1, "")
	row := byNumber(f.list(t, f.full, query.Params{}))["REAL-NUMBER"]
	if row == nil || row["number"] != "REAL-NUMBER" {
		t.Fatalf("the physical column must win: %v", row)
	}
}

// A panicking or failing host hook is a denial, never a crash or an open read.
func TestRelationSummary_FailingHookIsClosed(t *testing.T) {
	for name, hook := range map[string]func(context.Context, modelbase.AuthUser, string) error{
		"panic": func(context.Context, modelbase.AuthUser, string) error { panic("boom") },
		"error": func(context.Context, modelbase.AuthUser, string) error { return errors.New("db timeout") },
	} {
		t.Run(name, func(t *testing.T) {
			f := newRSFixture(t, rsLinesSummary, false, func(c *Config) { hostEnforced(c); c.RelatedReadAuthorizer = hook })
			o := f.order(t, f.org, "O")
			f.line(t, f.org, o, "Whey", 1, 1, "")
			atomic.StoreInt32(f.lines, 0)
			if _, ok := byNumber(f.list(t, f.full, query.Params{}))["O"]["products"]; ok {
				t.Fatal("must fail closed")
			}
			if n := atomic.LoadInt32(f.lines); n != 0 {
				t.Fatalf("child queried: %d", n)
			}
		})
	}
}
