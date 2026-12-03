package wasm

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/asteby/metacore-kernel/experimental/stockguard"
	"github.com/asteby/metacore-kernel/idempotency"
	"github.com/google/uuid"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// Exercises the actual data_batch host, including its row lock, tenant scope,
// operation key, and rollback of the reservation when the CAS loses.
func TestStockGuardVariantPostgres(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL not set")
	}
	u, err := url.Parse(dsn)
	if err != nil || (u.Scheme != "postgres" && u.Scheme != "postgresql") {
		t.Fatal("TEST_DATABASE_URL must be a PostgreSQL URL")
	}
	admin, err := gorm.Open(postgres.Open(dsn), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	adminSQL, err := admin.DB()
	if err != nil {
		t.Fatal(err)
	}
	schema := "sg_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	if err := admin.Exec(`CREATE SCHEMA "` + schema + `"`).Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := admin.Exec(`DROP SCHEMA IF EXISTS "` + schema + `" CASCADE`).Error; err != nil {
			t.Errorf("drop test schema %s: %v", schema, err)
		}
		if err := adminSQL.Close(); err != nil {
			t.Errorf("close test admin connection: %v", err)
		}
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
		`CREATE TABLE stock (id uuid PRIMARY KEY, organization_id uuid NOT NULL, product_id uuid NOT NULL, variant_id uuid NOT NULL, warehouse_id uuid NOT NULL, quantity numeric NOT NULL, reserved numeric NOT NULL, outgoing_transit numeric NOT NULL, created_at timestamptz DEFAULT now(), updated_at timestamptz DEFAULT now())`,
		`CREATE TABLE stock_reservations (id uuid PRIMARY KEY, organization_id uuid NOT NULL, stock_cell_id uuid NOT NULL, variant_id uuid NOT NULL, quantity numeric NOT NULL, created_at timestamptz DEFAULT now(), updated_at timestamptz DEFAULT now())`,
		`CREATE TABLE stock_holds (id uuid PRIMARY KEY, organization_id uuid NOT NULL, status text NOT NULL, expires_at timestamptz NOT NULL, created_at timestamptz DEFAULT now(), updated_at timestamptz DEFAULT now())`,
	} {
		if err := db.Exec(stmt).Error; err != nil {
			t.Fatal(err)
		}
	}
	org, product, variant, otherVariant, warehouse := uuid.New(), uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	cell, otherCell := uuid.NewString(), uuid.NewString()
	for _, row := range [][2]string{{cell, variant}, {otherCell, otherVariant}} {
		if err := db.Exec(`INSERT INTO stock (id, organization_id, product_id, variant_id, warehouse_id, quantity, reserved, outgoing_transit) VALUES (?, ?, ?, ?, ?, 1.500, 0.250, 0.250)`, row[0], org, product, row[1], warehouse).Error; err != nil {
			t.Fatal(err)
		}
	}
	bus, _, _ := captureBus(t, "inventory.*")
	inv := testInvocation(db, bus, org, multiWriteEnforcer("stock", "stock_reservations"), nil)
	snap := stockguard.Snapshot{ID: cell, ProductID: product, VariantID: variant, WarehouseID: warehouse, OnHandMilli: 1500, ReservedMilli: 250, OutgoingMilli: 250}
	guard, err := stockguard.StrictVariant(snap, 1000)
	if err != nil {
		t.Fatal(err)
	}
	build := func(key, reservation string, m stockguard.Mutation) []byte {
		request := map[string]any{"operation_key": key, "mutations": []any{
			map[string]any{"op": "create", "table": "stock_reservations", "model": "StockReservation", "id": reservation, "data": map[string]any{"stock_cell_id": m.ID, "variant_id": m.Expect["variant_id"], "quantity": "1.000"}}, m,
		}}
		b, e := json.Marshal(request)
		if e != nil {
			t.Fatal(e)
		}
		return b
	}
	requests := [][]byte{build("sale-a", uuid.NewString(), guard), build("sale-b", uuid.NewString(), guard)}
	start, results := make(chan struct{}), make(chan struct {
		index int
		out   []byte
	}, 2)
	for i := range requests {
		go func(i int) {
			<-start
			results <- struct {
				index int
				out   []byte
			}{i, executeDataBatch(context.Background(), inv, requests[i])}
		}(i)
	}
	close(start)
	winner, failures := -1, 0
	for range requests {
		r := <-results
		env := unmarshalBatch(t, r.out)
		if env.Success {
			if winner != -1 {
				t.Fatal("both claims succeeded")
			}
			winner = r.index
		} else if env.Error.Code == "condition_failed" {
			failures++
		} else {
			t.Fatalf("unexpected host response: %s", r.out)
		}
	}
	if winner == -1 || failures != 1 {
		t.Fatalf("winner=%d failures=%d", winner, failures)
	}
	// The exact same operation key and body is a successful replay, not another reservation.
	if out := executeDataBatch(context.Background(), inv, requests[winner]); !unmarshalBatch(t, out).Success {
		t.Fatalf("replay: %s", out)
	}
	var reserved string
	var count int64
	if err := db.Raw(`SELECT reserved::text FROM stock WHERE id = ?`, cell).Scan(&reserved).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Table("stock_reservations").Count(&count).Error; err != nil {
		t.Fatal(err)
	}
	if reserved != "1.250" || count != 1 {
		t.Fatalf("reserved=%s reservations=%d", reserved, count)
	}
	// A caller cannot redirect a fresh snapshot to a different variant's row.
	wrong := snap
	wrong.ID = otherCell
	wrongGuard, err := stockguard.StrictVariant(wrong, 1000)
	if err != nil {
		t.Fatal(err)
	}
	out := executeDataBatch(context.Background(), inv, build("wrong-variant", uuid.NewString(), wrongGuard))
	if env := unmarshalBatch(t, out); env.Success || env.Error.Code != "condition_failed" {
		t.Fatalf("wrong variant: %s", out)
	}
	if err := db.Table("stock_reservations").Count(&count).Error; err != nil || count != 1 {
		t.Fatal(fmt.Sprintf("rollback: count=%d err=%v", count, err))
	}

	// Changing the physical counters after a read invalidates the snapshot even
	// when a different variant of the same product has stock.
	other := snap
	other.ID, other.VariantID = otherCell, otherVariant
	otherGuard, err := stockguard.StrictVariant(other, 1000)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Exec(`UPDATE stock SET outgoing_transit = 0.500 WHERE id = ?`, otherCell).Error; err != nil {
		t.Fatal(err)
	}
	out = executeDataBatch(context.Background(), inv, build("stale-transit", uuid.NewString(), otherGuard))
	if env := unmarshalBatch(t, out); env.Success || env.Error.Code != "condition_failed" {
		t.Fatalf("stale transit: %s", out)
	}
	if err := db.Exec(`UPDATE stock SET outgoing_transit = 0.250 WHERE id = ?`, otherCell).Error; err != nil {
		t.Fatal(err)
	}

	// Two retries of the very same request/key both receive success, but the
	// kernel commits only one reservation and increments reserved only once.
	replay := build("sale-other", uuid.NewString(), otherGuard)
	start2, replayResults := make(chan struct{}), make(chan []byte, 2)
	for i := 0; i < 2; i++ {
		go func() { <-start2; replayResults <- executeDataBatch(context.Background(), inv, replay) }()
	}
	close(start2)
	for i := 0; i < 2; i++ {
		out = <-replayResults
		if env := unmarshalBatch(t, out); !env.Success {
			t.Fatalf("concurrent replay: %s", out)
		}
	}
	if err := db.Raw(`SELECT reserved::text FROM stock WHERE id = ?`, otherCell).Scan(&reserved).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Table("stock_reservations").Count(&count).Error; err != nil {
		t.Fatal(err)
	}
	if reserved != "1.250" || count != 2 {
		t.Fatalf("variant isolation/replay: reserved=%s reservations=%d", reserved, count)
	}
	conflicting := build("sale-other", uuid.NewString(), otherGuard)
	out = executeDataBatch(context.Background(), inv, conflicting)
	if env := unmarshalBatch(t, out); env.Success || env.Error.Code != "idempotency_conflict" {
		t.Fatalf("key reused for another claim: %s", out)
	}

	// Organization scope is applied by the host, independently of the stock
	// identifiers and values supplied in the request.
	otherOrgInv := testInvocation(db, bus, uuid.New(), multiWriteEnforcer("stock", "stock_reservations"), nil)
	out = executeDataBatch(context.Background(), otherOrgInv, build("other-org", uuid.NewString(), otherGuard))
	if env := unmarshalBatch(t, out); env.Success || env.Error.Code != "not_found" {
		t.Fatalf("tenant scope: %s", out)
	}
	if err := db.Table("stock_reservations").Count(&count).Error; err != nil || count != 2 {
		t.Fatalf("unexpected claims after failures: %d, %v", count, err)
	}

	// The physical guard alone admits 5 of 6 in a single cell. This is not a
	// storefront checkout test: its soft-hold verifier currently counts a hold
	// again after reserved rises, as documented by the addons boundary test.
	fiveCell, fiveVariant := uuid.NewString(), uuid.NewString()
	if err := db.Exec(`INSERT INTO stock (id, organization_id, product_id, variant_id, warehouse_id, quantity, reserved, outgoing_transit) VALUES (?, ?, ?, ?, ?, 6.000, 0, 0)`, fiveCell, org, product, fiveVariant, warehouse).Error; err != nil {
		t.Fatal(err)
	}
	five, err := stockguard.StrictVariant(stockguard.Snapshot{ID: fiveCell, ProductID: product, VariantID: fiveVariant, WarehouseID: warehouse, OnHandMilli: 6000}, 5000)
	if err != nil {
		t.Fatal(err)
	}
	fiveReq, err := json.Marshal(map[string]any{"operation_key": "sale-five", "mutations": []any{
		map[string]any{"op": "create", "table": "stock_reservations", "model": "StockReservation", "id": uuid.NewString(), "data": map[string]any{"stock_cell_id": fiveCell, "variant_id": fiveVariant, "quantity": "5.000"}}, five,
	}})
	if err != nil {
		t.Fatal(err)
	}
	// The storefront's current manifest grants stock read, not stock write.
	// A batch touching stock must fail closed when that write grant is absent.
	readOnlyStockInv := testInvocation(db, bus, org, multiWriteEnforcer("stock_reservations"), nil)
	denied := executeDataBatch(context.Background(), readOnlyStockInv, fiveReq)
	if env := unmarshalBatch(t, denied); env.Success || env.Error.Code != "forbidden" {
		t.Fatalf("missing stock grant: %s", denied)
	}
	out = executeDataBatch(context.Background(), inv, fiveReq)
	if env := unmarshalBatch(t, out); !env.Success {
		t.Fatalf("5 of 6 physical guard: %s", out)
	}
	if err := db.Raw(`SELECT reserved::text FROM stock WHERE id = ?`, fiveCell).Scan(&reserved).Error; err != nil || reserved != "5.000" {
		t.Fatalf("5 of 6 physical guard: reserved=%s err=%v", reserved, err)
	}

	// Characterize the current expiry mutation emitted by releaseExpiredHolds:
	// changing only StockHold.status does not release a physical reservation.
	// This is deliberately a kernel-host reproduction, not a checkout test.
	holdID := uuid.NewString()
	if err := db.Exec(`INSERT INTO stock_holds (id,organization_id,status,expires_at) VALUES (?,?,'active',now()-interval '1 second')`, holdID, org).Error; err != nil {
		t.Fatal(err)
	}
	expiryReq, err := json.Marshal(map[string]any{"mutations": []any{map[string]any{
		"op": "update", "table": "stock_holds", "model": "StockHold", "id": holdID, "data": map[string]any{"status": "released"},
	}}})
	if err != nil {
		t.Fatal(err)
	}
	expiryInv := testInvocation(db, bus, org, multiWriteEnforcer("stock_holds"), nil)
	out = executeDataBatch(context.Background(), expiryInv, expiryReq)
	if env := unmarshalBatch(t, out); !env.Success {
		t.Fatalf("expiry status: %s", out)
	}
	if err := db.Raw(`SELECT reserved::text FROM stock WHERE id = ?`, fiveCell).Scan(&reserved).Error; err != nil || reserved != "5.000" {
		t.Fatalf("current expiry unexpectedly released physical stock: reserved=%s err=%v", reserved, err)
	}
}
