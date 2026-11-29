package wasm

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/google/uuid"
	"gorm.io/gorm"

	"github.com/asteby/metacore-kernel/dynamic"
)

func TestOwnerPolicyFor(t *testing.T) {
	a := uuid.New()
	tenantCtx := dynamic.WithOwnerScope(context.Background(), dynamic.OwnerScope{Mode: dynamic.OwnerModeTenant, Write: a, Read: []uuid.UUID{a}})
	legacyCtx := dynamic.WithOwnerScope(context.Background(), dynamic.OwnerScope{Mode: dynamic.OwnerModeLegacy})
	cases := []struct {
		name            string
		ctx             context.Context
		enabled, req    bool
		managed, active bool
	}{
		{"no scope, off", context.Background(), false, false, false, false},
		{"no scope, enabled", context.Background(), true, false, true, false},
		{"no scope, required", context.Background(), true, true, true, true},
		{"legacy, required stays a no-op", legacyCtx, true, true, true, false},
		{"legacy, off", legacyCtx, false, false, false, false},
		{"tenant, host not enabled", tenantCtx, false, false, true, true},
		{"tenant, enabled", tenantCtx, true, false, true, true},
	}
	for _, c := range cases {
		p := (&invocation{ownerEnabled: c.enabled, ownerRequire: c.req}).ownerPolicyFor(c.ctx)
		if p.managed != c.managed || p.active != c.active {
			t.Errorf("%s: managed=%v active=%v, want %v/%v", c.name, p.managed, p.active, c.managed, c.active)
		}
	}
	// Required and absent: a tenant call with nothing visible and no owner to stamp.
	p := (&invocation{ownerRequire: true}).ownerPolicyFor(context.Background())
	if len(p.scope.Read) != 0 || p.scope.Write != uuid.Nil {
		t.Fatalf("required-without-scope must carry an empty scope, got %+v", p.scope)
	}
	if got := (*invocation)(nil).ownerPolicyFor(context.Background()); got.managed || got.active {
		t.Fatal("nil invocation must have no wall")
	}
}

func TestOwnerGuardInput(t *testing.T) {
	a, b := uuid.NewString(), uuid.NewString()
	cols := map[string]bool{ownerColumn: true}
	noCol := map[string]bool{"id": true}
	active := ownerPolicy{managed: true, active: true}
	legacy := ownerPolicy{managed: true}
	// Tenant mode always asks the catalog; the table has the live column.
	liveDB := func() *gorm.DB {
		gdb, mock, cleanup := newMockGorm(t)
		t.Cleanup(cleanup)
		mock.MatchExpectationsInOrder(false)
		mock.ExpectQuery(`information_schema\.columns`).
			WillReturnRows(sqlmock.NewRows([]string{"data_type"}).AddRow("uuid"))
		return gdb
	}
	noColDB := func() *gorm.DB {
		gdb, mock, cleanup := newMockGorm(t)
		t.Cleanup(cleanup)
		mock.ExpectQuery(`information_schema\.columns`).
			WillReturnRows(sqlmock.NewRows([]string{"data_type"}))
		return gdb
	}

	// Not managed, or no live column: untouched.
	data := map[string]any{ownerColumn: a}
	if err := (ownerPolicy{}).guardOwnerInput(nil, "t", cols, data, nil, nil); err != nil || data[ownerColumn] != a {
		t.Fatalf("unmanaged must not touch the input: err=%v data=%v", err, data)
	}
	if err := active.guardOwnerInput(noColDB(), "t", noCol, data, nil, nil); err != nil || data[ownerColumn] != a {
		t.Fatalf("no column must not touch the input: err=%v data=%v", err, data)
	}

	// Managed outside tenant mode: dropped silently (no schema lookup).
	data = map[string]any{ownerColumn: a, "name": "x"}
	if err := legacy.guardOwnerInput(nil, "t", cols, data, nil, nil); err != nil {
		t.Fatal(err)
	}
	if _, ok := data[ownerColumn]; ok || data["name"] != "x" {
		t.Fatalf("legacy must drop only the owner: %v", data)
	}

	// Tenant: create refuses; update accepts only the stored value.
	if err := active.guardOwnerInput(liveDB(), "t", cols, map[string]any{ownerColumn: a}, nil, nil); !errors.Is(err, errOwnerForged) {
		t.Fatalf("create: want errOwnerForged, got %v", err)
	}
	before := map[string]any{ownerColumn: strings.ToUpper(a)}
	data = map[string]any{ownerColumn: a}
	if err := active.guardOwnerInput(liveDB(), "t", cols, data, nil, before); err != nil {
		t.Fatalf("same owner: %v", err)
	}
	if _, ok := data[ownerColumn]; ok {
		t.Fatal("the resent owner must be dropped so the statement never sets it")
	}
	for _, v := range []any{b, nil, 7, ""} {
		if err := active.guardOwnerInput(liveDB(), "t", cols, map[string]any{ownerColumn: v}, nil, before); !errors.Is(err, errOwnerForged) {
			t.Fatalf("value %v: want errOwnerForged, got %v", v, err)
		}
	}
	if err := active.guardOwnerInput(liveDB(), "t", cols, nil, map[string]any{ownerColumn: int64(1)}, before); !errors.Is(err, errOwnerForged) {
		t.Fatalf("inc: want errOwnerForged, got %v", err)
	}
	// The probe did not see the column but the catalog has it (or the reverse):
	// the call fails closed instead of letting a forged value through.
	if err := active.guardOwnerInput(liveDB(), "t", noCol, map[string]any{ownerColumn: a}, nil, nil); !errors.Is(err, errOwnerSchemaDisagree) {
		t.Fatalf("probe blind to a live column: want errOwnerSchemaDisagree, got %v", err)
	}
	if err := active.guardOwnerInput(noColDB(), "t", cols, map[string]any{ownerColumn: a}, nil, nil); !errors.Is(err, errOwnerSchemaDisagree) {
		t.Fatalf("catalog blind to a probed column: want errOwnerSchemaDisagree, got %v", err)
	}
	if ownerCode(errOwnerForged) != "forbidden" || ownerCode(errOwnerWriteMissing) != "forbidden" || ownerCode(errors.New("x")) != "db_error" {
		t.Fatal("ownerCode mapping")
	}
}

// Legacy and no-scope calls do not even look at the schema: sqlmock fails the
// test on any query the probe + SELECT did not expect.
func TestDataQuery_OwnerLegacyAddsNothing(t *testing.T) {
	gdb, mock, cleanup := newMockGorm(t)
	defer cleanup()
	orgID := uuid.New()
	for _, ctx := range []context.Context{
		context.Background(),
		dynamic.WithOwnerScope(context.Background(), dynamic.OwnerScope{Mode: dynamic.OwnerModeLegacy}),
	} {
		expectProbe(mock, `"stock"`, "id", "organization_id", "data_owner_id")
		mock.ExpectQuery(`SELECT \* FROM "stock" WHERE organization_id = \$1 LIMIT 50`).
			WithArgs(orgID).WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow("1"))
		inv := testInvocation(gdb, nil, orgID, stockReadEnforcer(), nil)
		inv.ownerEnabled = true
		env := unmarshalDataQuery(t, executeDataQueryRecords(ctx, inv, []byte(`{"table":"stock"}`)))
		if !env.Success {
			t.Fatalf("legacy query failed: %+v", env.Error)
		}
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

// Tenant mode that cannot read the schema fails closed instead of running
// without the predicate, and the data statement is never sent.
func TestDataQuery_OwnerUnreadableSchemaFailsClosed(t *testing.T) {
	gdb, mock, cleanup := newMockGorm(t)
	defer cleanup()
	orgID := uuid.New()
	expectProbe(mock, `"stock"`, "id", "organization_id", "data_owner_id")
	mock.ExpectQuery(`information_schema\.columns`).WillReturnError(errors.New("catalog unavailable"))

	a := uuid.New()
	ctx := dynamic.WithOwnerScope(context.Background(), dynamic.OwnerScope{Mode: dynamic.OwnerModeTenant, Write: a, Read: []uuid.UUID{a}})
	inv := testInvocation(gdb, nil, orgID, stockReadEnforcer(), nil)
	env := unmarshalDataQuery(t, executeDataQueryRecords(ctx, inv, []byte(`{"table":"stock"}`)))
	if env.Success || env.Error == nil {
		t.Fatalf("an unreadable schema must fail the read, got %+v", env)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

// The tenant predicate is rendered with the closed Read set and an empty Read
// matches nothing.
func TestDataQuery_OwnerTenantPredicateSQL(t *testing.T) {
	orgID := uuid.New()
	a, b := uuid.New(), uuid.New()
	for _, tc := range []struct {
		read []uuid.UUID
		want string
	}{
		{[]uuid.UUID{a, b, a, uuid.Nil}, `"data_owner_id" IN \('` + a.String() + `', '` + b.String() + `'\)`},
		{nil, `1 = 0`},
	} {
		// A fresh connection per case: the column-type lookup is cached per pool.
		gdb, mock, cleanup := newMockGorm(t)
		expectProbe(mock, `"stock"`, "id", "organization_id", "data_owner_id")
		mock.ExpectQuery(`information_schema\.columns`).
			WillReturnRows(sqlmock.NewRows([]string{"data_type"}).AddRow("uuid"))
		mock.ExpectQuery(`SELECT \* FROM "stock" WHERE organization_id = \$1 AND ` + tc.want + ` LIMIT 50`).
			WithArgs(orgID).WillReturnRows(sqlmock.NewRows([]string{"id"}))
		ctx := dynamic.WithOwnerScope(context.Background(), dynamic.OwnerScope{Mode: dynamic.OwnerModeTenant, Write: a, Read: tc.read})
		inv := testInvocation(gdb, nil, orgID, stockReadEnforcer(), nil)
		env := unmarshalDataQuery(t, executeDataQueryRecords(ctx, inv, []byte(`{"table":"stock"}`)))
		if !env.Success {
			t.Fatalf("read=%v: %+v", tc.read, env.Error)
		}
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Fatal(err)
		}
		cleanup()
	}
}

// The probe sees data_owner_id but the catalog lookup does not (a bare name that
// the search_path resolves outside current_schema(), a stale catalog cache): the
// read fails closed instead of running with no owner predicate.
func TestDataQuery_OwnerProbeCatalogDisagreeFailsClosed(t *testing.T) {
	orgID := uuid.New()
	a := uuid.New()
	for name, catalog := range map[string]*sqlmock.Rows{
		"probe sees column, catalog does not": sqlmock.NewRows([]string{"data_type"}),
		"catalog sees column, probe does not": sqlmock.NewRows([]string{"data_type"}).AddRow("uuid"),
	} {
		gdb, mock, cleanup := newMockGorm(t)
		if strings.HasPrefix(name, "probe sees") {
			expectProbe(mock, `"stock"`, "id", "organization_id", "data_owner_id")
		} else {
			expectProbe(mock, `"stock"`, "id", "organization_id")
		}
		mock.ExpectQuery(`information_schema\.columns`).WillReturnRows(catalog)
		ctx := dynamic.WithOwnerScope(context.Background(), dynamic.OwnerScope{Mode: dynamic.OwnerModeTenant, Write: a, Read: []uuid.UUID{a}})
		inv := testInvocation(gdb, nil, orgID, stockReadEnforcer(), nil)
		env := unmarshalDataQuery(t, executeDataQueryRecords(ctx, inv, []byte(`{"table":"stock"}`)))
		if env.Success || env.Error == nil {
			t.Fatalf("%s: must fail closed, got %+v", name, env)
		}
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		cleanup()
	}
}

// A create on a table the probe saw with the column but the catalog did not must
// not be written unstamped.
func TestOwnerStamp_ProbeCatalogDisagreeFailsClosed(t *testing.T) {
	a := uuid.New()
	p := ownerPolicy{managed: true, active: true, scope: dynamic.OwnerScope{Mode: dynamic.OwnerModeTenant, Write: a, Read: []uuid.UUID{a}}}
	gdb, mock, cleanup := newMockGorm(t)
	defer cleanup()
	mock.ExpectQuery(`information_schema\.columns`).WillReturnRows(sqlmock.NewRows([]string{"data_type"}))
	if id, err := p.stampOwner(gdb, `"stock"`, map[string]bool{ownerColumn: true}); !errors.Is(err, errOwnerSchemaDisagree) || id != "" {
		t.Fatalf("want errOwnerSchemaDisagree, got id=%q err=%v", id, err)
	}
}

func TestSameOwnerAcceptsRawUUIDBytes(t *testing.T) {
	id := uuid.New()
	raw := [16]byte(id)
	for _, stored := range []any{id.String(), []byte(id.String()), id[:], raw, id} {
		if !sameOwner(id.String(), stored) {
			t.Fatalf("stored %T must match", stored)
		}
	}
	if sameOwner(id.String(), uuid.New().String()) || sameOwner(id.String(), []byte{1, 2, 3}) || sameOwner(id.String(), [16]byte{}) {
		t.Fatal("a different or empty owner must not match")
	}
}
