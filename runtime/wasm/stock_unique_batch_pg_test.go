package wasm

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/asteby/metacore-kernel/idempotency"
	"github.com/google/uuid"
)

// Requires TEST_POSTGRES_DSN to point to an isolated scratch database.
func TestUniqueStockBatchPostgres(t *testing.T) {
	db := openSourcePG(t)
	store, err := idempotency.NewGormStore(db, idempotency.GormStoreOptions{CleanupInterval: -1})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	suffix := uuid.NewString()[:8]
	stock, ledger := "snapshot_stock_"+suffix, "snapshot_ledger_"+suffix
	for _, stmt := range []string{
		fmt.Sprintf(`CREATE TABLE %s (id uuid PRIMARY KEY, organization_id uuid NOT NULL, product_id uuid NOT NULL, warehouse_id uuid NOT NULL, variant_id uuid, quantity numeric, deleted_at timestamptz, created_at timestamptz DEFAULT now(), updated_at timestamptz DEFAULT now())`, stock),
		fmt.Sprintf(`CREATE TABLE %s (id uuid PRIMARY KEY, organization_id uuid NOT NULL, delta numeric, created_at timestamptz DEFAULT now(), updated_at timestamptz DEFAULT now())`, ledger),
	} {
		if err := db.Exec(stmt).Error; err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() { db.Exec("DROP TABLE IF EXISTS " + stock); db.Exec("DROP TABLE IF EXISTS " + ledger) })
	org, product, wh := uuid.New(), uuid.NewString(), uuid.NewString()
	bus, _, _ := captureBus(t, "inventory.*")
	inv := testInvocation(db, bus, org, multiWriteEnforcer("stock", "ledger"), func(s string) string {
		if s == "stock" {
			return stock
		}
		return ledger
	})
	request := func(key string) string {
		return fmt.Sprintf(`{"operation_key":%q,"require_unique_stock_cells":true,"mutations":[{"op":"create","table":"stock","model":"Stock","id":%q,"data":{"product_id":%q,"warehouse_id":%q,"quantity":4}},{"op":"create","table":"ledger","model":"Ledger","id":%q,"data":{"delta":4}}]}`, key, uuid.NewString(), product, wh, uuid.NewString())
	}
	one := request("one")
	if env := unmarshalBatch(t, executeDataBatch(context.Background(), inv, []byte(one))); env.Success || env.Error.Code != "stock_uniqueness_unavailable" {
		t.Fatalf("missing index accepted: %+v", env)
	}
	// A similarly named unique index with a stronger predicate cannot guard
	// all live cells and must not be trusted.
	if err := db.Exec(fmt.Sprintf(`CREATE UNIQUE INDEX %s ON %s (organization_id,product_id,warehouse_id,COALESCE(variant_id,'00000000-0000-0000-0000-000000000000'::uuid)) WHERE deleted_at IS NULL AND quantity > 0`, "snapshot_bad_"+suffix, stock)).Error; err != nil {
		t.Fatal(err)
	}
	if env := unmarshalBatch(t, executeDataBatch(context.Background(), inv, []byte(one))); env.Success || env.Error.Code != "stock_uniqueness_unavailable" {
		t.Fatalf("partial coverage accepted: %+v", env)
	}
	if err := db.Exec("DROP INDEX snapshot_bad_" + suffix).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec(fmt.Sprintf(`CREATE UNIQUE INDEX %s ON %s (organization_id,product_id,warehouse_id,COALESCE(variant_id,'00000000-0000-0000-0000-000000000000'::uuid)) WHERE deleted_at IS NULL`, "snapshot_uq_"+suffix, stock)).Error; err != nil {
		t.Fatal(err)
	}
	first := executeDataBatch(context.Background(), inv, []byte(one))
	if env := unmarshalBatch(t, first); !env.Success {
		t.Fatalf("first: %s", first)
	}
	if again := executeDataBatch(context.Background(), inv, []byte(one)); string(first) != string(again) {
		t.Fatalf("replay differs: %s", again)
	}
	if env := unmarshalBatch(t, executeDataBatch(context.Background(), inv, []byte(request("two")))); env.Success {
		t.Fatal("duplicate cell accepted")
	}
	var cells, moves int64
	db.Table(stock).Count(&cells)
	db.Table(ledger).Count(&moves)
	if cells != 1 || moves != 1 {
		t.Fatalf("cells=%d movements=%d", cells, moves)
	}

	// Distinct operations racing to create the same absent cell may not both
	// commit, even though both began from an absent observation.
	product = uuid.NewString()
	requests := []string{request("race-a"), request("race-b")}
	start := make(chan struct{})
	results := make(chan []byte, 2)
	for _, body := range requests {
		go func(body string) { <-start; results <- executeDataBatch(context.Background(), inv, []byte(body)) }(body)
	}
	close(start)
	wins := 0
	for range requests {
		if unmarshalBatch(t, <-results).Success {
			wins++
		}
	}
	db.Table(stock).Count(&cells)
	db.Table(ledger).Count(&moves)
	if wins != 1 || cells != 2 || moves != 2 {
		t.Fatalf("race: wins=%d cells=%d movements=%d", wins, cells, moves)
	}

	// Concurrent replay of exactly the same request has exactly one effect.
	product = uuid.NewString()
	same := request("same")
	start = make(chan struct{})
	for range 2 {
		go func() { <-start; results <- executeDataBatch(context.Background(), inv, []byte(same)) }()
	}
	close(start)
	a, b := <-results, <-results
	if !unmarshalBatch(t, a).Success || string(a) != string(b) {
		t.Fatalf("concurrent replay: %s / %s", a, b)
	}
	db.Table(stock).Count(&cells)
	db.Table(ledger).Count(&moves)
	if cells != 3 || moves != 3 {
		t.Fatalf("replay: cells=%d movements=%d", cells, moves)
	}

	// Identical cell IDs and operation key in another organization remain
	// isolated both in the unique index and the idempotency ledger.
	otherInv := testInvocation(db, bus, uuid.New(), multiWriteEnforcer("stock", "ledger"), func(s string) string {
		if s == "stock" {
			return stock
		}
		return ledger
	})
	if out := executeDataBatch(context.Background(), otherInv, []byte(request("same"))); !unmarshalBatch(t, out).Success {
		t.Fatalf("other organization: %s", out)
	}
	db.Table(stock).Count(&cells)
	db.Table(ledger).Count(&moves)
	if cells != 4 || moves != 4 {
		t.Fatalf("organization isolation: cells=%d movements=%d", cells, moves)
	}

	// An additional product-level unique index can cover soft-deleted rows,
	// even though the required live-cell index does not. It must reject the
	// create atomically rather than revive the old row or write a movement.
	if err := db.Exec(fmt.Sprintf(`CREATE UNIQUE INDEX %s ON %s (organization_id,product_id,warehouse_id) WHERE variant_id IS NULL`, "snapshot_product_"+suffix, stock)).Error; err != nil {
		t.Fatal(err)
	}
	product = uuid.NewString()
	deletedID := uuid.NewString()
	if err := db.Exec("INSERT INTO "+stock+" (id,organization_id,product_id,warehouse_id,quantity,deleted_at) VALUES (?,?,?,?,13,now())", deletedID, org, product, wh).Error; err != nil {
		t.Fatal(err)
	}
	softRequest := request("soft-deleted-conflict")
	if out := executeDataBatch(context.Background(), inv, []byte(softRequest)); unmarshalBatch(t, out).Success {
		t.Fatalf("soft-deleted conflict succeeded: %s", out)
	}
	if out := executeDataBatch(context.Background(), inv, []byte(softRequest)); unmarshalBatch(t, out).Success {
		t.Fatalf("soft-deleted retry succeeded: %s", out)
	}
	var deletedCount int64
	db.Table(stock).Where("id = ? AND deleted_at IS NOT NULL AND quantity = 13", deletedID).Count(&deletedCount)
	db.Table(stock).Count(&cells)
	db.Table(ledger).Count(&moves)
	if deletedCount != 1 || cells != 5 || moves != 4 {
		t.Fatalf("soft-deleted row changed: deleted=%d cells=%d movements=%d", deletedCount, cells, moves)
	}

	// The guarded transaction holds its schema lock against concurrent DDL.
	tx := db.Begin()
	if err := requireUniqueStockCells(tx, `"`+stock+`"`); err != nil {
		tx.Rollback()
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		other := db.Begin()
		defer other.Rollback()
		other.Exec("SET LOCAL lock_timeout = '200ms'")
		if err := other.Exec("DROP INDEX snapshot_uq_" + suffix).Error; err == nil {
			t.Error("index dropped while guard held")
		}
	}()
	wg.Wait()
	sqlDB, err := db.DB()
	if err != nil {
		tx.Rollback()
		t.Fatal(err)
	}
	conn, err := sqlDB.Conn(context.Background())
	if err != nil {
		tx.Rollback()
		t.Fatal(err)
	}
	if _, err := conn.ExecContext(context.Background(), "SET lock_timeout = '200ms'"); err != nil {
		conn.Close()
		tx.Rollback()
		t.Fatal(err)
	}
	if _, err := conn.ExecContext(context.Background(), "DROP INDEX CONCURRENTLY snapshot_uq_"+suffix); err == nil {
		conn.Close()
		tx.Rollback()
		t.Fatal("concurrent index drop bypassed guard")
	}
	conn.ExecContext(context.Background(), "RESET lock_timeout")
	conn.Close()
	tx.Rollback()
}

// The schema lock is per physical table, not per organization. Normal writers
// do not acquire this lock; their row-exclusive locks remain compatible.
func TestUniqueStockBatchPostgresLockScope(t *testing.T) {
	db := openSourcePG(t)
	suffix := uuid.NewString()[:8]
	table := "snapshot_lock_" + suffix
	if err := db.Exec(fmt.Sprintf(`CREATE TABLE %s (organization_id uuid NOT NULL,product_id uuid NOT NULL,warehouse_id uuid NOT NULL,variant_id uuid,quantity int,deleted_at timestamptz)`, table)).Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Exec("DROP TABLE IF EXISTS " + table) })
	if err := db.Exec(fmt.Sprintf(`CREATE UNIQUE INDEX %s ON %s (organization_id,product_id,warehouse_id,COALESCE(variant_id,'00000000-0000-0000-0000-000000000000'::uuid)) WHERE deleted_at IS NULL`, "snapshot_lock_uq_"+suffix, table)).Error; err != nil {
		t.Fatal(err)
	}
	tx := db.Begin()
	if err := requireUniqueStockCells(tx, `"`+table+`"`); err != nil {
		tx.Rollback()
		t.Fatal(err)
	}
	other := db.Begin()
	if err := other.Exec("SET LOCAL lock_timeout = '200ms'").Error; err != nil {
		t.Fatal(err)
	}
	if err := requireUniqueStockCells(other, `"`+table+`"`); err == nil {
		other.Rollback()
		tx.Rollback()
		t.Fatal("another guarded batch bypassed the table lock")
	}
	other.Rollback()
	writer := db.Begin()
	if err := writer.Exec("SET LOCAL lock_timeout = '200ms'").Error; err != nil {
		t.Fatal(err)
	}
	if err := writer.Exec("INSERT INTO "+table+" (organization_id,product_id,warehouse_id,quantity) VALUES (?,?,?,1)", uuid.New(), uuid.New(), uuid.New()).Error; err != nil {
		writer.Rollback()
		tx.Rollback()
		t.Fatalf("normal writer blocked: %v", err)
	}
	if err := writer.Commit().Error; err != nil {
		t.Fatal(err)
	}
	tx.Rollback()
	// Illustrative local cost only; includes a transaction, lock and catalog
	// verification, not a full batch, network, contention or production load.
	start := time.Now()
	const samples = 30
	for i := 0; i < samples; i++ {
		one := db.Begin()
		if err := requireUniqueStockCells(one, `"`+table+`"`); err != nil {
			one.Rollback()
			t.Fatal(err)
		}
		if err := one.Rollback().Error; err != nil {
			t.Fatal(err)
		}
	}
	t.Logf("%d uncontended lock+catalog transactions: total=%s average=%s", samples, time.Since(start), time.Since(start)/samples)
}
