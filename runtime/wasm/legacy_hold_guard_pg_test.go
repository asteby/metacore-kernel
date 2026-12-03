package wasm

import (
	"context"
	"encoding/json"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/asteby/metacore-kernel/manifest"
	"github.com/google/uuid"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// Exercises the exact conditional batch used by the storefront's legacy paths
// against the real kernel host and a migrated, isolated PostgreSQL schema.
func TestLegacyLogicalHoldGuardPostgres(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL not set")
	}
	u, err := url.Parse(dsn)
	if err != nil || (u.Scheme != "postgres" && u.Scheme != "postgresql") {
		t.Fatal("invalid PostgreSQL URL")
	}
	admin, err := gorm.Open(postgres.Open(dsn), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	adminSQL, err := admin.DB()
	if err != nil {
		t.Fatal(err)
	}
	schema := "lh_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	if err := admin.Exec(`CREATE SCHEMA "` + schema + `"`).Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := admin.Exec(`DROP SCHEMA "` + schema + `" CASCADE`).Error; err != nil {
			t.Error(err)
		}
		adminSQL.Close()
	})
	q := u.Query()
	q.Set("search_path", schema)
	u.RawQuery = q.Encode()
	db, err := gorm.Open(postgres.Open(u.String()), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sqlDB.Close() })
	for _, stmt := range []string{
		`CREATE TABLE stock_holds (id uuid PRIMARY KEY, organization_id uuid NOT NULL, status text NOT NULL, expires_at timestamptz NOT NULL, physical_stock_cell_id uuid, created_at timestamptz DEFAULT now(), updated_at timestamptz DEFAULT now())`,
		`CREATE TABLE checkout_sessions (id uuid PRIMARY KEY, organization_id uuid NOT NULL, status text NOT NULL, physical_stock_required boolean NOT NULL DEFAULT false, created_at timestamptz DEFAULT now(), updated_at timestamptz DEFAULT now())`,
		`CREATE TABLE carts (id uuid PRIMARY KEY, organization_id uuid NOT NULL, status text NOT NULL, created_at timestamptz DEFAULT now(), updated_at timestamptz DEFAULT now())`,
		`CREATE TABLE legacy_holds (id uuid PRIMARY KEY, organization_id uuid NOT NULL, status text NOT NULL, expires_at timestamptz NOT NULL, created_at timestamptz DEFAULT now(), updated_at timestamptz DEFAULT now())`,
		`CREATE TABLE legacy_sessions (id uuid PRIMARY KEY, organization_id uuid NOT NULL, status text NOT NULL, created_at timestamptz DEFAULT now(), updated_at timestamptz DEFAULT now())`,
	} {
		if err := db.Exec(stmt).Error; err != nil {
			t.Fatal(err)
		}
	}
	org := uuid.New()
	bus, _, _ := captureBus(t, "inventory.*")
	inv := testInvocation(db, bus, org, multiWriteEnforcer("stock_holds", "checkout_sessions", "carts"), nil)
	type fixture struct {
		hold, session, cart string
		expiry              time.Time
	}
	makeFixture := func(t *testing.T, physical bool) fixture {
		t.Helper()
		f := fixture{hold: uuid.NewString(), session: uuid.NewString(), cart: uuid.NewString(), expiry: time.Now().UTC().Add(-time.Hour).Truncate(time.Microsecond)}
		var cell any
		if physical {
			cell = uuid.NewString()
		}
		if err := db.Exec(`INSERT INTO stock_holds (id, organization_id, status, expires_at, physical_stock_cell_id) VALUES (?, ?, 'active', ?, ?)`, f.hold, org, f.expiry, cell).Error; err != nil {
			t.Fatal(err)
		}
		if err := db.Exec(`INSERT INTO checkout_sessions (id, organization_id, status) VALUES (?, ?, 'pending')`, f.session, org).Error; err != nil {
			t.Fatal(err)
		}
		if err := db.Exec(`INSERT INTO carts (id, organization_id, status) VALUES (?, ?, 'checked_out')`, f.cart, org).Error; err != nil {
			t.Fatal(err)
		}
		return f
	}
	batch := func(f fixture, withSession bool) []byte {
		muts := []any{map[string]any{"op": "update", "table": "stock_holds", "model": "StockHold", "id": f.hold, "expect": map[string]any{"status": "active", "physical_stock_cell_id": nil, "expires_at": f.expiry.Format(time.RFC3339Nano)}, "data": map[string]any{"status": "released"}}}
		if withSession {
			muts = append(muts, map[string]any{"op": "update", "table": "checkout_sessions", "model": "CheckoutSession", "id": f.session, "expect": map[string]any{"status": "pending", "physical_stock_required": false}, "data": map[string]any{"status": "cancelled"}}, map[string]any{"op": "update", "table": "carts", "model": "Cart", "id": f.cart, "data": map[string]any{"status": "active"}})
		}
		raw, _ := json.Marshal(map[string]any{"mutations": muts})
		return raw
	}
	assertState := func(t *testing.T, f fixture, hold, session, cart string) {
		t.Helper()
		var hs, ss, cs string
		if err := db.Raw(`SELECT status FROM stock_holds WHERE id = ?`, f.hold).Scan(&hs).Error; err != nil {
			t.Fatal(err)
		}
		if err := db.Raw(`SELECT status FROM checkout_sessions WHERE id = ?`, f.session).Scan(&ss).Error; err != nil {
			t.Fatal(err)
		}
		if err := db.Raw(`SELECT status FROM carts WHERE id = ?`, f.cart).Scan(&cs).Error; err != nil {
			t.Fatal(err)
		}
		if hs != hold || ss != session || cs != cart {
			t.Fatalf("hold=%s session=%s cart=%s", hs, ss, cs)
		}
	}
	t.Run("sweep_query_selects_only_logical_holds", func(t *testing.T) {
		logical := makeFixture(t, false)
		physical := makeFixture(t, true)
		read := testInvocation(db, bus, org, enforcerWithCaps("inventory", []manifest.Capability{{Kind: "db:read", Target: "stock_holds"}}), nil)
		req := []byte(`{"table":"stock_holds","where":{"status":"active","physical_stock_cell_id":null},"order_by":"id","limit":100}`)
		out := executeDataQueryRecords(context.Background(), read, req)
		env := unmarshalDataQuery(t, out)
		if !env.Success || env.Data == nil {
			t.Fatalf("sweep query: %s", out)
		}
		found := false
		for _, row := range env.Data.Rows {
			if row["id"] == physical.hold {
				t.Fatalf("physical row visible: %s", out)
			}
			if row["id"] == logical.hold {
				found = true
			}
		}
		if !found {
			t.Fatalf("logical row missing: %s", out)
		}
	})
	t.Run("logical_and_physical", func(t *testing.T) {
		logical := makeFixture(t, false)
		if out := executeDataBatch(context.Background(), inv, batch(logical, true)); !unmarshalBatch(t, out).Success {
			t.Fatalf("logical: %s", out)
		}
		assertState(t, logical, "released", "cancelled", "active")
		physical := makeFixture(t, true)
		if out := executeDataBatch(context.Background(), inv, batch(physical, true)); unmarshalBatch(t, out).Success || unmarshalBatch(t, out).Error.Code != "condition_failed" {
			t.Fatalf("physical: %s", out)
		}
		assertState(t, physical, "active", "pending", "checked_out")
	})
	for _, kind := range []string{"hold", "session", "expiry"} {
		t.Run("concurrent_"+kind, func(t *testing.T) {
			f := makeFixture(t, false)
			req := batch(f, true)
			tx := db.Begin()
			if tx.Error != nil {
				t.Fatal(tx.Error)
			}
			defer tx.Rollback()
			var pid int
			if err := tx.Raw(`SELECT pg_backend_pid()`).Scan(&pid).Error; err != nil {
				t.Fatal(err)
			}
			if kind == "hold" {
				err = tx.Exec(`UPDATE stock_holds SET physical_stock_cell_id = ? WHERE id = ?`, uuid.NewString(), f.hold).Error
			} else if kind == "expiry" {
				err = tx.Exec(`UPDATE stock_holds SET expires_at = clock_timestamp() + interval '1 hour' WHERE id = ?`, f.hold).Error
			} else {
				err = tx.Exec(`UPDATE checkout_sessions SET physical_stock_required = true WHERE id = ?`, f.session).Error
			}
			if err != nil {
				t.Fatal(err)
			}
			result := make(chan []byte, 1)
			go func() { result <- executeDataBatch(context.Background(), inv, req) }()
			deadline := time.Now().Add(4 * time.Second)
			blocked := false
			for time.Now().Before(deadline) {
				var n int64
				if err := db.Raw(`SELECT count(*) FROM pg_stat_activity WHERE wait_event_type = 'Lock' AND ? = ANY(pg_blocking_pids(pid))`, pid).Scan(&n).Error; err != nil {
					t.Fatal(err)
				}
				if n > 0 {
					blocked = true
					break
				}
				time.Sleep(10 * time.Millisecond)
			}
			if !blocked {
				t.Fatal("batch never waited for concurrent update")
			}
			if err := tx.Commit().Error; err != nil {
				t.Fatal(err)
			}
			out := <-result
			if e := unmarshalBatch(t, out); e.Success || e.Error.Code != "condition_failed" {
				t.Fatalf("race: %s", out)
			}
			assertState(t, f, "active", "pending", "checked_out")
		})
	}
	t.Run("missing_migration_fails_closed", func(t *testing.T) {
		f := makeFixture(t, false)
		if err := db.Exec(`INSERT INTO legacy_holds (id, organization_id, status, expires_at) VALUES (?, ?, 'active', ?)`, f.hold, org, f.expiry).Error; err != nil {
			t.Fatal(err)
		}
		if err := db.Exec(`INSERT INTO legacy_sessions (id, organization_id, status) VALUES (?, ?, 'pending')`, f.session, org).Error; err != nil {
			t.Fatal(err)
		}
		for _, missing := range []string{"stock_holds", "checkout_sessions"} {
			resolve := func(table string) string {
				if table == missing {
					if table == "stock_holds" {
						return "legacy_holds"
					}
					return "legacy_sessions"
				}
				return table
			}
			old := testInvocation(db, bus, org, multiWriteEnforcer("stock_holds", "checkout_sessions", "carts"), resolve)
			if out := executeDataBatch(context.Background(), old, batch(f, true)); unmarshalBatch(t, out).Success {
				t.Fatalf("missing %s allowed: %s", missing, out)
			}
		}
		var state string
		if err := db.Raw(`SELECT status FROM legacy_holds WHERE id = ?`, f.hold).Scan(&state).Error; err != nil || state != "active" {
			t.Fatalf("legacy hold: %s %v", state, err)
		}
		assertState(t, f, "active", "pending", "checked_out")
	})
}
