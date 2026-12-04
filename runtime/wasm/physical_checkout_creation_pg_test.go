package wasm

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/asteby/metacore-kernel/guest"
	"github.com/asteby/metacore-kernel/idempotency"
	"github.com/google/uuid"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// The fixture is the exact JSON produced and pinned by the cartsvc builder.
// This tests that wire against the real host; it is not a full addon install.
func TestPhysicalCheckoutCreationPostgres(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL not set")
	}
	raw, err := os.ReadFile("testdata/physical_checkout_batch.json")
	if err != nil {
		t.Fatal(err)
	}
	raw = bytes.TrimSpace(raw)
	if got := fmt.Sprintf("%x", sha256.Sum256(raw)); got != "7b803c6bf1ee29600896c9aeb87584220ad44bd6c301b958d9a3099850729846" {
		t.Fatalf("cart wire fixture hash %s", got)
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
	schema := "pc_" + strings.ReplaceAll(uuid.NewString(), "-", "")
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
	store, err := idempotency.NewGormStore(db, idempotency.GormStoreOptions{CleanupInterval: -1})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	for _, stmt := range []string{
		`CREATE TABLE carts (id uuid PRIMARY KEY, organization_id uuid NOT NULL, status text NOT NULL, checked_out_at timestamptz, created_at timestamptz DEFAULT now(), updated_at timestamptz DEFAULT now())`,
		`CREATE TABLE stock (id uuid PRIMARY KEY, organization_id uuid NOT NULL, product_id uuid NOT NULL, variant_id uuid NOT NULL, warehouse_id uuid NOT NULL, quantity numeric NOT NULL, reserved numeric NOT NULL, outgoing_transit numeric NOT NULL, created_at timestamptz DEFAULT now(), updated_at timestamptz DEFAULT now())`,
		`CREATE TABLE checkout_sessions (id uuid PRIMARY KEY, organization_id uuid NOT NULL, cart_id uuid NOT NULL UNIQUE, currency_code text NOT NULL, external_order_id text NOT NULL, order_payload jsonb NOT NULL, payment_provider text NOT NULL, physical_stock_required boolean NOT NULL DEFAULT false, sales_order_id uuid NOT NULL, status text NOT NULL, stock_hold_expires_at timestamptz NOT NULL, total numeric NOT NULL, created_at timestamptz DEFAULT now(), updated_at timestamptz DEFAULT now())`,
		`CREATE TABLE stock_holds (id uuid PRIMARY KEY, organization_id uuid NOT NULL, cart_id uuid NOT NULL, checkout_session_id uuid NOT NULL REFERENCES checkout_sessions(id), expires_at timestamptz NOT NULL, physical_stock_cell_id uuid NOT NULL, product_id uuid NOT NULL, variant_id uuid NOT NULL, quantity integer NOT NULL, status text NOT NULL, created_at timestamptz DEFAULT now(), updated_at timestamptz DEFAULT now())`,
	} {
		if err := db.Exec(stmt).Error; err != nil {
			t.Fatal(err)
		}
	}
	org := uuid.New()
	const cell = "40000000-0000-4000-8000-000000000001"
	const cart = "82000000-0000-4000-8000-000000000001"
	const sess = "81000000-0000-4000-8000-000000000001"
	const hold = "851d6a80-05c2-584c-a79b-579230ff1eef"
	reset := func(t *testing.T) {
		t.Helper()
		if err := db.Exec(`TRUNCATE stock_holds, checkout_sessions, stock, carts, metacore_idempotency_keys`).Error; err != nil {
			t.Fatal(err)
		}
		if err := db.Exec(`INSERT INTO stock (id,organization_id,product_id,variant_id,warehouse_id,quantity,reserved,outgoing_transit) VALUES (?,?, '10000000-0000-4000-8000-000000000003','10000000-0000-4000-8000-000000000031','50000000-0000-4000-8000-000000000001',6,5,0)`, cell, org).Error; err != nil {
			t.Fatal(err)
		}
		if err := db.Exec(`INSERT INTO carts (id,organization_id,status) VALUES (?,?,'active')`, cart, org).Error; err != nil {
			t.Fatal(err)
		}
	}
	bus, _, _ := captureBus(t, "inventory.*")
	inv := testInvocation(db, bus, org, multiWriteEnforcer("stock", "stock_holds", "checkout_sessions", "carts"), nil)
	if err := guest.RequireDataBatchCapabilities(executeDataBatch(context.Background(), inv, []byte(guest.DataBatchCapabilitiesProbe)), "expect", "operation_key", "require_future"); err != nil {
		t.Fatal(err)
	}
	assertState := func(t *testing.T, count int64, reserved, status string) {
		t.Helper()
		var sessions, holds int64
		var value, cartStatus string
		if err := db.Table("checkout_sessions").Where("id = ? AND physical_stock_required = true", sess).Count(&sessions).Error; err != nil {
			t.Fatal(err)
		}
		if err := db.Table("stock_holds").Where("id = ? AND physical_stock_cell_id = ? AND checkout_session_id = ?", hold, cell, sess).Count(&holds).Error; err != nil {
			t.Fatal(err)
		}
		if err := db.Raw(`SELECT reserved::text FROM stock WHERE id = ?`, cell).Scan(&value).Error; err != nil {
			t.Fatal(err)
		}
		if err := db.Raw(`SELECT status FROM carts WHERE id = ?`, cart).Scan(&cartStatus).Error; err != nil {
			t.Fatal(err)
		}
		if sessions != count || holds != count || value != reserved || cartStatus != status {
			t.Fatalf("sessions=%d holds=%d reserved=%s cart=%s", sessions, holds, value, cartStatus)
		}
	}
	t.Run("permissions_and_idempotent_replay", func(t *testing.T) {
		reset(t)
		denied := testInvocation(db, bus, org, multiWriteEnforcer("stock_holds", "checkout_sessions", "carts"), nil)
		if out := executeDataBatch(context.Background(), denied, raw); unmarshalBatch(t, out).Success || unmarshalBatch(t, out).Error.Code != "forbidden" {
			t.Fatalf("missing stock grant: %s", out)
		}
		assertState(t, 0, "5", "active")
		start := make(chan struct{})
		results := make(chan []byte, 2)
		for i := 0; i < 2; i++ {
			go func() { <-start; results <- executeDataBatch(context.Background(), inv, raw) }()
		}
		close(start)
		a, b := <-results, <-results
		if !unmarshalBatch(t, a).Success || !bytes.Equal(a, b) {
			t.Fatalf("concurrent replay: %s / %s", a, b)
		}
		assertState(t, 1, "6.000", "checked_out")
	})
	t.Run("two_carts_compete_for_one_unit", func(t *testing.T) {
		reset(t)
		var other map[string]any
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.UseNumber()
		if err := dec.Decode(&other); err != nil {
			t.Fatal(err)
		}
		otherCart, otherSession, otherHold := uuid.NewString(), uuid.NewString(), uuid.NewString()
		muts := other["mutations"].([]any)
		sessionMut := muts[0].(map[string]any)
		sessionMut["id"] = otherSession
		sessionData := sessionMut["data"].(map[string]any)
		sessionData["cart_id"], sessionData["external_order_id"], sessionData["sales_order_id"] = otherCart, otherSession, uuid.NewString()
		payload := sessionData["order_payload"].(map[string]any)
		payload["external_order_id"] = otherSession
		payload["source"].(map[string]any)["cart_id"] = otherCart
		holdMut := muts[2].(map[string]any)
		holdMut["id"] = otherHold
		holdData := holdMut["data"].(map[string]any)
		holdData["cart_id"], holdData["checkout_session_id"] = otherCart, otherSession
		muts[3].(map[string]any)["id"] = otherCart
		other["operation_key"] = "physical-checkout:" + otherSession
		otherRaw, err := json.Marshal(other)
		if err != nil {
			t.Fatal(err)
		}
		if err := db.Exec(`INSERT INTO carts (id,organization_id,status) VALUES (?,?,'active')`, otherCart, org).Error; err != nil {
			t.Fatal(err)
		}
		type result struct {
			index int
			out   []byte
		}
		reqs := [][]byte{raw, otherRaw}
		start, results := make(chan struct{}), make(chan result, 2)
		for i := range reqs {
			go func(i int) { <-start; results <- result{i, executeDataBatch(context.Background(), inv, reqs[i])} }(i)
		}
		close(start)
		winner := -1
		var saved []byte
		for i := 0; i < 2; i++ {
			r := <-results
			e := unmarshalBatch(t, r.out)
			if e.Success {
				if winner != -1 {
					t.Fatal("both checkouts reserved the last unit")
				}
				winner, saved = r.index, r.out
			} else if e.Error.Code != "condition_failed" {
				t.Fatalf("stock race: %s", r.out)
			}
		}
		if winner < 0 {
			t.Fatal("neither checkout reserved the unit")
		}
		if out := executeDataBatch(context.Background(), inv, reqs[winner]); !bytes.Equal(out, saved) {
			t.Fatalf("winner replay: %s", out)
		}
		var sessions, holds, checkedOut int64
		var reserved string
		if err := db.Table("checkout_sessions").Where("physical_stock_required = true").Count(&sessions).Error; err != nil {
			t.Fatal(err)
		}
		if err := db.Table("stock_holds").Count(&holds).Error; err != nil {
			t.Fatal(err)
		}
		if err := db.Table("carts").Where("status='checked_out'").Count(&checkedOut).Error; err != nil {
			t.Fatal(err)
		}
		if err := db.Raw(`SELECT reserved::text FROM stock WHERE id=?`, cell).Scan(&reserved).Error; err != nil {
			t.Fatal(err)
		}
		if sessions != 1 || holds != 1 || checkedOut != 1 || reserved != "6.000" {
			t.Fatalf("sessions=%d holds=%d carts=%d reserved=%s", sessions, holds, checkedOut, reserved)
		}
	})
	t.Run("cart_conflict_rolls_back_everything", func(t *testing.T) {
		reset(t)
		if err := db.Exec(`UPDATE carts SET status='checked_out' WHERE id=?`, cart).Error; err != nil {
			t.Fatal(err)
		}
		out := executeDataBatch(context.Background(), inv, raw)
		if e := unmarshalBatch(t, out); e.Success || e.Error.Code != "condition_failed" {
			t.Fatalf("cart conflict: %s", out)
		}
		assertState(t, 0, "5", "checked_out")
	})
	t.Run("expired_batch_rolls_back_everything", func(t *testing.T) {
		reset(t)
		var doc map[string]any
		if err := json.Unmarshal(raw, &doc); err != nil {
			t.Fatal(err)
		}
		mut := doc["mutations"].([]any)[2].(map[string]any)
		mut["data"].(map[string]any)["expires_at"] = "2000-01-01T00:00:00Z"
		expired, _ := json.Marshal(doc)
		out := executeDataBatch(context.Background(), inv, expired)
		if e := unmarshalBatch(t, out); e.Success || e.Error.Code != "condition_failed" {
			t.Fatalf("expired: %s", out)
		}
		assertState(t, 0, "5", "active")
	})
	t.Run("no_partial_visibility_while_cart_locked", func(t *testing.T) {
		reset(t)
		tx := db.Begin()
		if tx.Error != nil {
			t.Fatal(tx.Error)
		}
		defer tx.Rollback()
		var pid int
		if err := tx.Raw(`SELECT pg_backend_pid()`).Scan(&pid).Error; err != nil {
			t.Fatal(err)
		}
		var id string
		if err := tx.Raw(`SELECT id::text FROM carts WHERE id=? FOR UPDATE`, cart).Scan(&id).Error; err != nil {
			t.Fatal(err)
		}
		result := make(chan []byte, 1)
		go func() { result <- executeDataBatch(context.Background(), inv, raw) }()
		deadline := time.Now().Add(4 * time.Second)
		blocked := false
		for time.Now().Before(deadline) {
			var n int64
			if err := db.Raw(`SELECT count(*) FROM pg_stat_activity WHERE wait_event_type='Lock' AND ?=ANY(pg_blocking_pids(pid))`, pid).Scan(&n).Error; err != nil {
				t.Fatal(err)
			}
			if n > 0 {
				blocked = true
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		if !blocked {
			t.Fatal("batch did not wait for cart lock")
		}
		assertState(t, 0, "5", "active")
		if err := tx.Commit().Error; err != nil {
			t.Fatal(err)
		}
		out := <-result
		if !unmarshalBatch(t, out).Success {
			t.Fatalf("create: %s", out)
		}
		assertState(t, 1, "6.000", "checked_out")
	})
}
