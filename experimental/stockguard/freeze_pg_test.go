package stockguard

import (
	"context"
	"database/sql"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	_ "github.com/jackc/pgx/v5/stdlib"
)

func TestFreezeBarrierPostgres(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL not set")
	}
	u, err := url.Parse(dsn)
	if err != nil || (u.Scheme != "postgres" && u.Scheme != "postgresql") {
		t.Fatal("PostgreSQL URL required")
	}
	admin, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { admin.Close() })
	suffix := strings.ReplaceAll(uuid.NewString(), "-", "")[:12]
	name, role := "sg_freeze_"+suffix, "sg_writer_"+suffix
	exec := func(db *sql.DB, q string, args ...any) {
		t.Helper()
		if _, err := db.Exec(q, args...); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	password := uuid.NewString()
	exec(admin, "CREATE ROLE "+role+" LOGIN PASSWORD '"+password+"'")
	t.Cleanup(func() {
		if _, err := admin.Exec("DROP ROLE " + role); err != nil {
			t.Error(err)
		}
	})
	exec(admin, "CREATE DATABASE "+name)
	t.Cleanup(func() {
		if _, err := admin.Exec("DROP DATABASE " + name + " WITH (FORCE)"); err != nil {
			t.Error(err)
		}
	})
	u.Path = "/" + name
	db, err := sql.Open("pgx", u.String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	runtimeURL := *u
	runtimeURL.User = url.UserPassword(role, password)
	runtimeDB, err := sql.Open("pgx", runtimeURL.String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { runtimeDB.Close() })
	exec(db, `CREATE TABLE stock (id uuid PRIMARY KEY, organization_id uuid NOT NULL, product_id uuid NOT NULL, reserved integer NOT NULL)`)
	exec(db, `CREATE TABLE holds (organization_id uuid NOT NULL, product_id uuid NOT NULL)`)
	exec(db, "GRANT SELECT, INSERT, UPDATE, DELETE, TRUNCATE ON stock TO "+role)
	org, protected, ordinary, cell, other := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	exec(db, `INSERT INTO stock VALUES ($1,$2,$3,0),($4,$2,$5,0)`, cell, org, protected, other, ordinary)
	ctx := context.Background()
	var owner string
	if err := db.QueryRow(`SELECT current_user`).Scan(&owner); err != nil {
		t.Fatal(err)
	}
	if err := InstallFreezeBarrier(ctx, db, "public", owner); err == nil {
		t.Fatal("table owner accepted as runtime role")
	}
	if err := InstallFreezeBarrierForConnections(ctx, db, db, "public"); err == nil {
		t.Fatal("same pool accepted")
	}
	secondOwner, err := sql.Open("pgx", u.String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { secondOwner.Close() })
	if err := InstallFreezeBarrierForConnections(ctx, db, secondOwner, "public"); err == nil {
		t.Fatal("same privileged login accepted")
	}
	masked, err := sql.Open("pgx", u.String())
	if err != nil {
		t.Fatal(err)
	}
	masked.SetMaxOpenConns(1)
	t.Cleanup(func() { masked.Close() })
	if _, err := masked.Exec("SET ROLE " + role); err != nil {
		t.Fatal(err)
	}
	if err := InstallFreezeBarrierForConnections(ctx, db, masked, "public"); err == nil {
		t.Fatal("privileged login hidden by SET ROLE accepted")
	}
	if _, err := masked.Exec("RESET ROLE"); err != nil {
		t.Fatal(err)
	}
	exec(admin, "GRANT "+owner+" TO "+role)
	if err := InstallFreezeBarrierForConnections(ctx, db, runtimeDB, "public"); err == nil {
		t.Fatal("runtime can assume owner")
	}
	exec(admin, "REVOKE "+owner+" FROM "+role)
	wrongURL := runtimeURL
	wrongURL.Path = "/postgres"
	wrongDB, err := sql.Open("pgx", wrongURL.String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { wrongDB.Close() })
	if err := InstallFreezeBarrierForConnections(ctx, db, wrongDB, "public"); err == nil {
		t.Fatal("different database accepted")
	}
	if err := InstallFreezeBarrierForConnections(ctx, db, runtimeDB, "public"); err != nil {
		t.Fatal(err)
	}
	if err := FreezeStockProduct(ctx, db, "public", org, protected); err != nil {
		t.Fatal(err)
	}
	writer := func(q string, args ...any) error {
		t.Helper()
		tx, err := runtimeDB.Begin()
		if err != nil {
			return err
		}
		defer tx.Rollback()
		if _, err = tx.Exec(q, args...); err != nil {
			return err
		}
		return tx.Commit()
	}
	if err := writer(`UPDATE stock SET reserved=reserved+1 WHERE id=$1`, other); err != nil {
		t.Fatalf("ordinary product: %v", err)
	}
	for _, q := range []struct {
		query string
		args  []any
	}{
		{`UPDATE stock SET reserved=reserved+1 WHERE id=$1`, []any{cell}},
		{`UPDATE stock SET product_id=$1 WHERE id=$2`, []any{protected, other}},
		{`DELETE FROM stock WHERE id=$1`, []any{cell}},
		{`INSERT INTO stock VALUES ($1,$2,$3,0)`, []any{uuid.NewString(), org, protected}},
		{`TRUNCATE stock`, nil},
		{`DELETE FROM stockguard_freeze.products`, nil},
		{`ALTER TABLE stock DISABLE TRIGGER stockguard_freeze_row`, nil},
		{`SET LOCAL session_replication_role=replica`, nil},
	} {
		if err := writer(q.query, q.args...); err == nil {
			t.Fatalf("writer bypassed freeze: %s", q.query)
		}
	}
	// Reproduce the adversary: a logical hold takes the stock row lock, while
	// the legacy writer waits; after the hold commits the writer must fail.
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err = tx.Exec(`SELECT id FROM stock WHERE id=$1 FOR UPDATE`, cell); err != nil {
		t.Fatal(err)
	}
	if _, err = tx.Exec(`INSERT INTO holds VALUES ($1,$2)`, org, protected); err != nil {
		t.Fatal(err)
	}
	var pid int
	if err = tx.QueryRow(`SELECT pg_backend_pid()`).Scan(&pid); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- writer(`UPDATE stock SET reserved=reserved+1 WHERE id=$1`, cell) }()
	waiting := false
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); {
		var n int
		err = db.QueryRow(`SELECT count(*) FROM pg_stat_activity WHERE wait_event_type='Lock' AND $1=ANY(pg_blocking_pids(pid))`, pid).Scan(&n)
		if err != nil {
			t.Fatal(err)
		}
		if n > 0 {
			waiting = true
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !waiting {
		t.Fatal("legacy writer did not wait")
	}
	if err = tx.Commit(); err != nil {
		t.Fatal(err)
	}
	select {
	case err = <-done:
		if err == nil {
			t.Fatal("legacy writer committed after hold")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("writer timeout")
	}
	var holds, reserved int
	if err = db.QueryRow(`SELECT (SELECT count(*) FROM holds), reserved FROM stock WHERE id=$1`, cell).Scan(&holds, &reserved); err != nil || holds != 1 || reserved != 0 {
		t.Fatalf("holds=%d reserved=%d err=%v", holds, reserved, err)
	}
	if err = InstallFreezeBarrier(ctx, db, "public", role); err == nil {
		t.Fatal("duplicate installation accepted")
	}
	if err = FreezeStockProduct(ctx, db, "public", org, protected); err == nil {
		t.Fatal("duplicate freeze accepted")
	}
	if err = InstallFreezeBarrier(ctx, db, "public", "missing_"+suffix); err == nil {
		t.Fatal("missing role accepted")
	}
	if err = writer(`UPDATE stock SET reserved=reserved+1 WHERE id=$1`, other); err != nil {
		t.Fatal(err)
	}
	rr, err := db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = rr.Exec(`UPDATE stock SET reserved=reserved+1 WHERE id=$1`, other); err == nil {
		t.Fatal("repeatable read write accepted")
	}
	rr.Rollback()
	exec(db, `ALTER TABLE stock DISABLE TRIGGER stockguard_freeze_row`)
	if err = FreezeStockProduct(ctx, db, "public", org, ordinary); err == nil {
		t.Fatal("disabled trigger accepted")
	}
	exec(db, `ALTER TABLE stock ENABLE TRIGGER stockguard_freeze_row`)
	// An in-flight writer must finish before a new freeze is published.
	inflight, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer inflight.Rollback()
	if _, err = inflight.Exec(`UPDATE stock SET reserved=reserved+1 WHERE id=$1`, other); err != nil {
		t.Fatal(err)
	}
	var blockingPID int
	if err = inflight.QueryRow(`SELECT pg_backend_pid()`).Scan(&blockingPID); err != nil {
		t.Fatal(err)
	}
	freezeDone := make(chan error, 1)
	go func() { freezeDone <- FreezeStockProduct(ctx, db, "public", org, ordinary) }()
	waiting = false
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); {
		var n int
		if err = db.QueryRow(`SELECT count(*) FROM pg_stat_activity WHERE wait_event_type='Lock' AND $1=ANY(pg_blocking_pids(pid))`, blockingPID).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n > 0 {
			waiting = true
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !waiting {
		t.Fatal("freeze did not wait for in-flight writer")
	}
	if err = inflight.Commit(); err != nil {
		t.Fatal(err)
	}
	select {
	case err = <-freezeDone:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("freeze timeout")
	}
	if err = writer(`UPDATE stock SET reserved=reserved+1 WHERE id=$1`, other); err == nil {
		t.Fatal("newly frozen product writable")
	}
}
