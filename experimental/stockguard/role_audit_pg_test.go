package stockguard

import (
	"context"
	"database/sql"
	"os"
	"strings"
	"testing"

	"github.com/google/uuid"
	_ "github.com/jackc/pgx/v5/stdlib"
)

func TestRoleAuditPostgres(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL not set")
	}
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	suffix := strings.ReplaceAll(uuid.NewString(), "-", "")[:12]
	schema, role, parent := "sg_audit_"+suffix, "sg_runtime_"+suffix, "sg_parent_"+suffix
	exec := func(q string) {
		t.Helper()
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	exec("CREATE ROLE " + role + " NOLOGIN")
	t.Cleanup(func() { db.Exec("DROP ROLE IF EXISTS " + role) })
	exec("CREATE ROLE " + parent + " NOLOGIN")
	t.Cleanup(func() { db.Exec("DROP ROLE IF EXISTS " + parent) })
	exec("CREATE SCHEMA " + schema)
	t.Cleanup(func() { db.Exec("DROP SCHEMA IF EXISTS " + schema + " CASCADE") })
	exec("CREATE TABLE " + schema + ".stock (id integer, reserved integer)")
	check := func(want string) {
		t.Helper()
		findings, err := AuditDirectStockAccess(context.Background(), db, role, schema, "stock")
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(strings.Join(findings, ";"), want) {
			t.Fatalf("expected %q in %v", want, findings)
		}
	}
	findings, err := AuditDirectStockAccess(context.Background(), db, role, schema, "stock")
	if err != nil || len(findings) != 0 {
		t.Fatalf("restricted role: %v, %v", findings, err)
	}
	exec("GRANT UPDATE (reserved) ON " + schema + ".stock TO " + role)
	check("column write")
	exec("REVOKE UPDATE (reserved) ON " + schema + ".stock FROM " + role)
	exec("GRANT DELETE ON " + schema + ".stock TO " + parent)
	exec("GRANT " + parent + " TO " + role)
	check("table write")
	exec("REVOKE " + parent + " FROM " + role)
	exec("GRANT INSERT ON " + schema + ".stock TO PUBLIC")
	check("table write")
	exec("REVOKE INSERT ON " + schema + ".stock FROM PUBLIC")
	exec("ALTER TABLE " + schema + ".stock OWNER TO " + parent)
	exec("GRANT " + parent + " TO " + role)
	check("table owner")
	if _, err := AuditDirectStockAccess(context.Background(), db, role, schema, "missing"); err == nil {
		t.Fatal("missing relation accepted")
	}
}
