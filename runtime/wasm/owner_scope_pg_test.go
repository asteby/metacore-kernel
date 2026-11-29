package wasm

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/google/uuid"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/asteby/metacore-kernel/dynamic"
	"github.com/asteby/metacore-kernel/manifest"
	"github.com/asteby/metacore-kernel/security"
)

// Real-Postgres tests of the data owner wall of data_query / data_mutate /
// data_batch. Every test name contains "Postgres" on purpose: the CI job runs
// `go test -run 'Postgres' ./runtime/wasm/`, and a test named otherwise would be
// skipped silently there. The workflow also runs this group by its own prefix and
// fails if any of them is skipped (lesson of the TestOwnerPG_* rename).

// ownerFixture is a tiny schema with the four shapes the wall must tell apart:
//
//	items  - owner-managed (organization_id + data_owner_id)
//	plain  - no data_owner_id: scoped by organization alone
//	orders - owner-managed parent
//	lines  - child of orders: no organization_id, no owner column of its own
type ownerFixture struct {
	db                                *gorm.DB
	items, plain, orders, lines       string
	org                               uuid.UUID
	branchA, branchB, branchC, shared uuid.UUID
}

func newOwnerFixture(t *testing.T) *ownerFixture {
	t.Helper()
	dsn := os.Getenv("TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("TEST_POSTGRES_DSN not set")
	}
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	sfx := strings.ReplaceAll(uuid.NewString()[:8], "-", "")
	f := &ownerFixture{
		db: db, org: uuid.New(),
		items: "ow_items_" + sfx, plain: "ow_plain_" + sfx, orders: "ow_orders_" + sfx, lines: "ow_lines_" + sfx,
		branchA: uuid.New(), branchB: uuid.New(), branchC: uuid.New(), shared: uuid.New(),
	}
	audit := `created_at timestamptz NOT NULL DEFAULT NOW(), updated_at timestamptz NOT NULL DEFAULT NOW(), deleted_at timestamptz`
	for _, ddl := range []string{
		fmt.Sprintf(`CREATE TABLE %s (id uuid PRIMARY KEY, organization_id uuid NOT NULL, data_owner_id uuid, name text, qty int, %s)`, f.items, audit),
		fmt.Sprintf(`CREATE TABLE %s (id uuid PRIMARY KEY, organization_id uuid NOT NULL, name text, %s)`, f.plain, audit),
		fmt.Sprintf(`CREATE TABLE %s (id uuid PRIMARY KEY, organization_id uuid NOT NULL, data_owner_id uuid, name text, %s)`, f.orders, audit),
		fmt.Sprintf(`CREATE TABLE %s (id uuid PRIMARY KEY, order_id uuid NOT NULL REFERENCES %s(id), qty int, %s)`, f.lines, f.orders, audit),
	} {
		if err := db.Exec(ddl).Error; err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() {
		for _, tbl := range []string{f.lines, f.orders, f.plain, f.items} {
			db.Exec("DROP TABLE IF EXISTS " + tbl)
		}
	})
	return f
}

func (f *ownerFixture) enforcer() *security.Enforcer {
	var caps []manifest.Capability
	for _, logical := range []string{"items", "plain", "orders", "lines"} {
		caps = append(caps, manifest.Capability{Kind: "db:read", Target: logical}, manifest.Capability{Kind: "db:write", Target: logical})
	}
	e := security.NewEnforcer(func(k string) *security.Capabilities { return security.Compile(k, caps) })
	e.SetMode(security.ModeEnforce)
	return e
}

func (f *ownerFixture) inv(t *testing.T, enabled, require bool) *invocation {
	t.Helper()
	bus, _, _ := captureBus(t, "inventory.*")
	phys := map[string]string{"items": f.items, "plain": f.plain, "orders": f.orders, "lines": f.lines}
	inv := testInvocation(f.db, bus, f.org, f.enforcer(), func(l string) string { return phys[l] })
	inv.ownerEnabled, inv.ownerRequire = enabled, require
	return inv
}

// seedItem inserts a row straight through SQL (the way pre-existing data got there).
func (f *ownerFixture) seedItem(t *testing.T, owner *uuid.UUID, name string) string {
	t.Helper()
	id := uuid.NewString()
	var o any
	if owner != nil {
		o = owner.String()
	}
	if err := f.db.Exec(fmt.Sprintf(`INSERT INTO %s (id, organization_id, data_owner_id, name, qty) VALUES (?, ?, ?, ?, 1)`, f.items), id, f.org, o, name).Error; err != nil {
		t.Fatal(err)
	}
	return id
}

func (f *ownerFixture) ownerOfItem(t *testing.T, id string) (string, bool) {
	t.Helper()
	var rows []struct{ Owner *string }
	if err := f.db.Raw(fmt.Sprintf(`SELECT data_owner_id::text AS owner FROM %s WHERE id = ?`, f.items), id).Scan(&rows).Error; err != nil {
		t.Fatal(err)
	}
	if len(rows) == 0 {
		return "", false
	}
	if rows[0].Owner == nil {
		return "", true
	}
	return *rows[0].Owner, true
}

func (f *ownerFixture) countItems(t *testing.T) int {
	t.Helper()
	var n int
	if err := f.db.Raw(fmt.Sprintf(`SELECT count(*) FROM %s`, f.items)).Row().Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func tenant(write uuid.UUID, read ...uuid.UUID) context.Context {
	return dynamic.WithOwnerScope(context.Background(), dynamic.OwnerScope{Mode: dynamic.OwnerModeTenant, Write: write, Read: read})
}

func queryNames(t *testing.T, ctx context.Context, inv *invocation, table string) []string {
	t.Helper()
	out := executeDataQueryRecords(ctx, inv, []byte(`{"table":"`+table+`","order_by":"name"}`))
	env := unmarshalDataQuery(t, out)
	if !env.Success || env.Data == nil {
		t.Fatalf("data_query %s failed: %s", table, out)
	}
	names := make([]string, 0, len(env.Data.Rows))
	for _, r := range env.Data.Rows {
		names = append(names, fmt.Sprint(r["name"]))
	}
	return names
}

func mutateOut(t *testing.T, ctx context.Context, inv *invocation, body string) dmEnvelope {
	t.Helper()
	return unmarshalMutate(t, executeDataMutate(ctx, inv, []byte(body)))
}

func wantNames(t *testing.T, got []string, want ...string) {
	t.Helper()
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("rows = %v, want %v", got, want)
	}
}

// Legacy: no scope on a host that does not require one reads and writes exactly
// as before the wall existed, and an explicit legacy scope is the same no-op.
func TestOwnerWasmPostgres_LegacyIsIdentical(t *testing.T) {
	f := newOwnerFixture(t)
	a, b := f.branchA, f.branchB
	f.seedItem(t, &a, "a")
	f.seedItem(t, &b, "b")
	f.seedItem(t, nil, "orphan")

	for name, ctx := range map[string]context.Context{
		"no scope":        context.Background(),
		"explicit legacy": dynamic.WithOwnerScope(context.Background(), dynamic.OwnerScope{Mode: dynamic.OwnerModeLegacy}),
	} {
		for _, enabled := range []bool{false, true} {
			inv := f.inv(t, enabled, false)
			got := strings.Join(queryNames(t, ctx, inv, "items"), ",")
			for _, w := range []string{"a", "b", "orphan"} {
				if !strings.Contains(","+got+",", ","+w+",") {
					t.Fatalf("%s enabled=%v: rows = %s, want every row (missing %s)", name, enabled, got, w)
				}
			}
			env := mutateOut(t, ctx, inv, `{"op":"create","table":"items","model":"Item","data":{"name":"new"}}`)
			if !env.Success {
				t.Fatalf("%s enabled=%v: create failed: %+v", name, enabled, env.Error)
			}
			if owner, _ := f.ownerOfItem(t, env.Data.ID); owner != "" {
				t.Fatalf("%s enabled=%v: legacy create must not stamp an owner, got %q", name, enabled, owner)
			}
		}
	}

	// A host that never opted in leaves an addon's own data_owner_id column
	// alone; one that opted in drops the forged value even in legacy mode.
	own := uuid.NewString()
	env := mutateOut(t, context.Background(), f.inv(t, false, false), `{"op":"create","table":"items","model":"Item","data":{"name":"mine","data_owner_id":"`+own+`"}}`)
	if !env.Success {
		t.Fatalf("not enabled: %+v", env.Error)
	}
	if got, _ := f.ownerOfItem(t, env.Data.ID); got != own {
		t.Fatalf("not enabled: addon column must pass through, got %q", got)
	}
	env = mutateOut(t, context.Background(), f.inv(t, true, false), `{"op":"create","table":"items","model":"Item","data":{"name":"forged","data_owner_id":"`+own+`"}}`)
	if !env.Success {
		t.Fatalf("enabled legacy: %+v", env.Error)
	}
	if got, _ := f.ownerOfItem(t, env.Data.ID); got != "" {
		t.Fatalf("enabled legacy: forged owner must be dropped, got %q", got)
	}
}

// Tenant mode narrows reads to Read on tables with the column and leaves tables
// without it (organization scope only) untouched; an empty Read matches nothing.
func TestOwnerWasmPostgres_TenantFiltersReads(t *testing.T) {
	f := newOwnerFixture(t)
	a, b, c := f.branchA, f.branchB, f.branchC
	f.seedItem(t, &a, "a")
	f.seedItem(t, &b, "b")
	f.seedItem(t, &c, "c")
	f.seedItem(t, nil, "orphan")
	if err := f.db.Exec(fmt.Sprintf(`INSERT INTO %s (id, organization_id, name) VALUES (?, ?, 'p')`, f.plain), uuid.NewString(), f.org).Error; err != nil {
		t.Fatal(err)
	}

	for _, enabled := range []bool{true, false} { // the scope in the context is enough
		inv := f.inv(t, enabled, false)
		wantNames(t, queryNames(t, tenant(a, a, b), inv, "items"), "a", "b")
		wantNames(t, queryNames(t, tenant(a, a), inv, "items"), "a")
		wantNames(t, queryNames(t, tenant(a, a, f.shared), inv, "items"), "a") // an owner with no rows adds none
		wantNames(t, queryNames(t, tenant(a), inv, "items"))                   // empty Read: closed
		wantNames(t, queryNames(t, tenant(a, a), inv, "plain"), "p")           // no owner column: org scope only
	}

	// The guest can not widen the wall through its own filter.
	out := executeDataQueryRecords(tenant(a, a), f.inv(t, true, false), []byte(`{"table":"items","where":{"data_owner_id":"`+b.String()+`"}}`))
	if env := unmarshalDataQuery(t, out); !env.Success || len(env.Data.Rows) != 0 {
		t.Fatalf("filtering by another owner must return nothing: %s", out)
	}
	// Aggregates take the same predicate.
	agg := executeDataQueryRecords(tenant(a, a), f.inv(t, true, false), []byte(`{"table":"items","aggregate":{"select":[{"fn":"count","as":"n"}]}}`))
	if env := unmarshalDataQuery(t, agg); !env.Success || len(env.Data.Rows) != 1 || fmt.Sprint(env.Data.Rows[0]["n"]) != "1" {
		t.Fatalf("aggregate leaked other owners: %s", agg)
	}
}

// Create stamps Write; a guest-sent owner is refused and nothing is inserted;
// a tenant call with no Write owner fails closed; a table without the column is
// written as before.
func TestOwnerWasmPostgres_CreateStampsAndRejectsForged(t *testing.T) {
	f := newOwnerFixture(t)
	inv := f.inv(t, true, false)
	a := f.branchA

	env := mutateOut(t, tenant(a, a), inv, `{"op":"create","table":"items","model":"Item","data":{"name":"x"}}`)
	if !env.Success {
		t.Fatalf("create: %+v", env.Error)
	}
	if got, _ := f.ownerOfItem(t, env.Data.ID); got != a.String() {
		t.Fatalf("owner = %q, want the Write owner %s", got, a)
	}
	if got := fmt.Sprint(env.Data.After["data_owner_id"]); got != a.String() {
		t.Fatalf("after.data_owner_id = %q, want %s", got, a)
	}

	before := f.countItems(t)
	for _, forged := range []string{f.branchB.String(), a.String()} { // another owner, even its own
		env = mutateOut(t, tenant(a, a), inv, `{"op":"create","table":"items","model":"Item","data":{"name":"y","data_owner_id":"`+forged+`"}}`)
		if env.Success || env.Error.Code != "forbidden" {
			t.Fatalf("forged owner %s: want forbidden, got %+v", forged, env)
		}
	}
	if got := f.countItems(t); got != before {
		t.Fatalf("a refused create inserted rows: %d -> %d", before, got)
	}

	env = mutateOut(t, tenant(uuid.Nil, a), inv, `{"op":"create","table":"items","model":"Item","data":{"name":"z"}}`)
	if env.Success || env.Error.Code != "forbidden" {
		t.Fatalf("no Write owner: want forbidden, got %+v", env)
	}

	env = mutateOut(t, tenant(uuid.Nil), inv, `{"op":"create","table":"plain","model":"Plain","data":{"name":"ok"}}`)
	if !env.Success {
		t.Fatalf("table without owner column must keep working: %+v", env.Error)
	}
}

// An id owned by another owner answers exactly like an id that does not exist,
// for update and delete, and the row is untouched.
func TestOwnerWasmPostgres_ForeignIDIsIndistinguishableFromMissing(t *testing.T) {
	f := newOwnerFixture(t)
	a, c := f.branchA, f.branchC
	mine := f.seedItem(t, &a, "mine")
	theirs := f.seedItem(t, &c, "theirs")
	inv := f.inv(t, true, false)
	ctx := tenant(a, a)
	missing := uuid.NewString()

	norm := func(msg, id string) string { return strings.ReplaceAll(msg, id, "<id>") }
	for _, op := range []string{
		`{"op":"update","table":"items","model":"Item","id":"%s","data":{"name":"hacked"}}`,
		`{"op":"delete","table":"items","model":"Item","id":"%s"}`,
	} {
		foreign := mutateOut(t, ctx, inv, fmt.Sprintf(op, theirs))
		absent := mutateOut(t, ctx, inv, fmt.Sprintf(op, missing))
		if foreign.Success || absent.Success {
			t.Fatalf("both must fail: foreign=%+v absent=%+v", foreign, absent)
		}
		if foreign.Error.Code != "not_found" || absent.Error.Code != "not_found" {
			t.Fatalf("codes: foreign=%s absent=%s, want not_found", foreign.Error.Code, absent.Error.Code)
		}
		if norm(foreign.Error.Message, theirs) != norm(absent.Error.Message, missing) {
			t.Fatalf("messages differ: %q vs %q", foreign.Error.Message, absent.Error.Message)
		}
	}
	var name string
	if err := f.db.Raw(fmt.Sprintf(`SELECT name FROM %s WHERE id = ?`, f.items), theirs).Row().Scan(&name); err != nil || name != "theirs" {
		t.Fatalf("foreign row was touched: name=%q err=%v", name, err)
	}

	// Inside its own scope the same operations work (soft delete keeps the row).
	if env := mutateOut(t, ctx, inv, fmt.Sprintf(`{"op":"update","table":"items","model":"Item","id":"%s","data":{"name":"renamed"}}`, mine)); !env.Success {
		t.Fatalf("own update: %+v", env.Error)
	}
	if env := mutateOut(t, ctx, inv, fmt.Sprintf(`{"op":"delete","table":"items","model":"Item","id":"%s"}`, mine)); !env.Success {
		t.Fatalf("own delete: %+v", env.Error)
	}
}

// An update can not move a row to another owner; the stored value sent back
// unchanged is accepted and dropped.
func TestOwnerWasmPostgres_UpdateCannotChangeOwner(t *testing.T) {
	f := newOwnerFixture(t)
	a, b := f.branchA, f.branchB
	id := f.seedItem(t, &a, "mine")
	inv := f.inv(t, true, false)
	ctx := tenant(a, a, b)

	env := mutateOut(t, ctx, inv, fmt.Sprintf(`{"op":"update","table":"items","model":"Item","id":"%s","data":{"data_owner_id":"%s"}}`, id, b))
	if env.Success || env.Error.Code != "forbidden" {
		t.Fatalf("changing the owner: want forbidden, got %+v", env)
	}
	if got, _ := f.ownerOfItem(t, id); got != a.String() {
		t.Fatalf("owner moved to %q", got)
	}
	env = mutateOut(t, ctx, inv, fmt.Sprintf(`{"op":"update","table":"items","model":"Item","id":"%s","data":{"data_owner_id":null,"name":"n"}}`, id))
	if env.Success {
		t.Fatalf("clearing the owner must be refused: %+v", env)
	}
	env = mutateOut(t, ctx, inv, fmt.Sprintf(`{"op":"update","table":"items","model":"Item","id":"%s","data":{"data_owner_id":"%s","name":"same"}}`, id, strings.ToUpper(a.String())))
	if !env.Success {
		t.Fatalf("resending the stored owner must be accepted: %+v", env.Error)
	}
	if got, _ := f.ownerOfItem(t, id); got != a.String() {
		t.Fatalf("owner = %q after a no-op owner resend", got)
	}
	env = mutateOut(t, ctx, inv, fmt.Sprintf(`{"op":"update","table":"items","model":"Item","id":"%s","inc":{"data_owner_id":1}}`, id))
	if env.Success || env.Error.Code != "forbidden" {
		t.Fatalf("inc on the owner column: want forbidden, got %+v", env)
	}
}

// data_batch is atomic with the wall: a foreign target or a forged owner in any
// entry rolls back the entries before it.
func TestOwnerWasmPostgres_BatchIsAtomicWithOwner(t *testing.T) {
	f := newOwnerFixture(t)
	a, c := f.branchA, f.branchC
	theirs := f.seedItem(t, &c, "theirs")
	inv := f.inv(t, true, false)
	ctx := tenant(a, a)
	base := f.countItems(t)

	run := func(body string) map[string]any {
		var env map[string]any
		if err := json.Unmarshal(executeDataBatch(ctx, inv, []byte(body)), &env); err != nil {
			t.Fatal(err)
		}
		return env
	}
	code := func(env map[string]any) string {
		if e, ok := env["error"].(map[string]any); ok {
			return fmt.Sprint(e["code"])
		}
		return ""
	}

	env := run(fmt.Sprintf(`{"mutations":[
		{"op":"create","table":"items","model":"Item","data":{"name":"one"}},
		{"op":"update","table":"items","model":"Item","id":"%s","data":{"name":"hacked"}}]}`, theirs))
	if env["success"] != false || code(env) != "not_found" {
		t.Fatalf("foreign target: want not_found, got %v", env)
	}
	env = run(`{"mutations":[
		{"op":"create","table":"items","model":"Item","data":{"name":"one"}},
		{"op":"create","table":"items","model":"Item","data":{"name":"two","data_owner_id":"` + c.String() + `"}}]}`)
	if env["success"] != false || code(env) != "forbidden" {
		t.Fatalf("forged owner: want forbidden, got %v", env)
	}
	if got := f.countItems(t); got != base {
		t.Fatalf("a failed batch left rows behind: %d -> %d", base, got)
	}

	env = run(`{"mutations":[
		{"op":"create","table":"items","model":"Item","data":{"name":"one"}},
		{"op":"create","table":"items","model":"Item","data":{"name":"two"}}]}`)
	if env["success"] != true {
		t.Fatalf("clean batch: %v", env)
	}
	if got := f.countItems(t); got != base+2 {
		t.Fatalf("rows = %d, want %d", got, base+2)
	}
	wantNames(t, queryNames(t, ctx, inv, "items"), "one", "two")
}

// A host that requires an owner treats a call without a scope as tenant with
// nothing visible and nothing writable; an explicit legacy scope stays a no-op;
// tables without the column are unaffected.
func TestOwnerWasmPostgres_RequireOwnerFailsClosed(t *testing.T) {
	f := newOwnerFixture(t)
	a := f.branchA
	f.seedItem(t, &a, "a")
	if err := f.db.Exec(fmt.Sprintf(`INSERT INTO %s (id, organization_id, name) VALUES (?, ?, 'p')`, f.plain), uuid.NewString(), f.org).Error; err != nil {
		t.Fatal(err)
	}
	inv := f.inv(t, true, true)

	wantNames(t, queryNames(t, context.Background(), inv, "items"))
	wantNames(t, queryNames(t, context.Background(), inv, "plain"), "p")
	env := mutateOut(t, context.Background(), inv, `{"op":"create","table":"items","model":"Item","data":{"name":"x"}}`)
	if env.Success || env.Error.Code != "forbidden" {
		t.Fatalf("create without scope: want forbidden, got %+v", env)
	}
	env = mutateOut(t, context.Background(), inv, `{"op":"create","table":"plain","model":"Plain","data":{"name":"ok"}}`)
	if !env.Success {
		t.Fatalf("table without owner: %+v", env.Error)
	}
	legacy := dynamic.WithOwnerScope(context.Background(), dynamic.OwnerScope{Mode: dynamic.OwnerModeLegacy})
	wantNames(t, queryNames(t, legacy, inv, "items"), "a")
}

// Child tables without organization_id inherit the wall through their parent:
// a line is visible only when its order is inside Read, and a create may only
// attach to a parent inside Read.
func TestOwnerWasmPostgres_ChildInheritsParentOwner(t *testing.T) {
	f := newOwnerFixture(t)
	a, c := f.branchA, f.branchC
	orderA, orderC := uuid.NewString(), uuid.NewString()
	for id, owner := range map[string]uuid.UUID{orderA: a, orderC: c} {
		if err := f.db.Exec(fmt.Sprintf(`INSERT INTO %s (id, organization_id, data_owner_id, name) VALUES (?, ?, ?, 'o')`, f.orders), id, f.org, owner.String()).Error; err != nil {
			t.Fatal(err)
		}
	}
	for _, o := range []string{orderA, orderC} {
		if err := f.db.Exec(fmt.Sprintf(`INSERT INTO %s (id, order_id, qty) VALUES (?, ?, 1)`, f.lines), uuid.NewString(), o).Error; err != nil {
			t.Fatal(err)
		}
	}
	inv := f.inv(t, true, false)
	count := func(ctx context.Context) int {
		env := unmarshalDataQuery(t, executeDataQueryRecords(ctx, inv, []byte(`{"table":"lines"}`)))
		if !env.Success {
			t.Fatalf("lines query failed: %+v", env.Error)
		}
		return len(env.Data.Rows)
	}
	if got := count(context.Background()); got != 2 {
		t.Fatalf("legacy sees %d lines, want 2", got)
	}
	if got := count(tenant(a, a)); got != 1 {
		t.Fatalf("tenant sees %d lines, want only the one under its order", got)
	}
	if got := count(tenant(a)); got != 0 {
		t.Fatalf("empty Read sees %d lines, want 0", got)
	}

	ok := mutateOut(t, tenant(a, a), inv, fmt.Sprintf(`{"op":"create","table":"lines","model":"Line","data":{"order_id":"%s","qty":2}}`, orderA))
	if !ok.Success {
		t.Fatalf("line under an owned order: %+v", ok.Error)
	}
	bad := mutateOut(t, tenant(a, a), inv, fmt.Sprintf(`{"op":"create","table":"lines","model":"Line","data":{"order_id":"%s","qty":2}}`, orderC))
	if bad.Success || bad.Error.Code != "forbidden" {
		t.Fatalf("line under a foreign order: want forbidden, got %+v", bad)
	}
}
