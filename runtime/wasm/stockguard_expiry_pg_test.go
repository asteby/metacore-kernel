package wasm

import (
	"bytes"
	"context"
	"testing"
	"time"

	"github.com/asteby/metacore-kernel/experimental/stockguard"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

// Called with the isolated schema and real batch host from the lifecycle test.
func testPhysicalExpiryRaces(t *testing.T, db *gorm.DB, inv *invocation, org uuid.UUID, request func(string, []stockguard.Mutation) []byte) {
	t.Helper()
	newFixture := func(t *testing.T, reserved int64) (stockguard.Snapshot, stockguard.PhysicalHold, stockguard.WarehouseHandoff, time.Time) {
		t.Helper()
		var now time.Time
		if err := db.Raw(`SELECT clock_timestamp()`).Scan(&now).Error; err != nil {
			t.Fatal(err)
		}
		s := stockguard.Snapshot{ID: uuid.NewString(), ProductID: uuid.NewString(), VariantID: uuid.NewString(), WarehouseID: uuid.NewString(), OnHandMilli: 6000, ReservedMilli: reserved}
		h := stockguard.PhysicalHold{ID: uuid.NewString(), CartID: uuid.NewString(), SessionID: uuid.NewString(), ProductID: s.ProductID, VariantID: s.VariantID, StockCellID: s.ID, QuantityMilli: 5000, Status: "active", ExpiresAt: now.Add(3 * time.Second).Truncate(time.Microsecond)}
		dst := stockguard.WarehouseHandoff{SalesOrderID: uuid.NewString(), SalesOrderItemID: uuid.NewString(), WarehouseOrderID: uuid.NewString()}
		if err := db.Exec(`INSERT INTO stock (id, organization_id, product_id, variant_id, warehouse_id, quantity, reserved, outgoing_transit) VALUES (?, ?, ?, ?, ?, 6, ?, 0)`, s.ID, org, s.ProductID, s.VariantID, s.WarehouseID, reserved/1000).Error; err != nil {
			t.Fatal(err)
		}
		if reserved > 0 {
			if err := db.Exec(`INSERT INTO stock_holds (id, organization_id, cart_id, checkout_session_id, product_id, variant_id, physical_stock_cell_id, quantity, status, expires_at) VALUES (?, ?, ?, ?, ?, ?, ?, 5, 'active', ?)`, h.ID, org, h.CartID, h.SessionID, h.ProductID, h.VariantID, h.StockCellID, h.ExpiresAt).Error; err != nil {
				t.Fatal(err)
			}
		}
		return s, h, dst, now
	}
	waitPast := func(t *testing.T, expiry time.Time) {
		t.Helper()
		if err := db.Exec(`SELECT pg_sleep(GREATEST(0, EXTRACT(EPOCH FROM (?::timestamptz - clock_timestamp())) + 0.15))`, expiry).Error; err != nil {
			t.Fatal(err)
		}
	}
	// Wait for a real PostgreSQL lock wait, not a scheduler-dependent sleep.
	waitBlocked := func(t *testing.T, pid int) {
		t.Helper()
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			var blocked int64
			if err := db.Raw(`SELECT count(*) FROM pg_stat_activity WHERE wait_event_type = 'Lock' AND ? = ANY(pg_blocking_pids(pid))`, pid).Scan(&blocked).Error; err != nil {
				t.Fatal(err)
			}
			if blocked > 0 {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatal("batch never blocked on the concurrent transaction")
	}
	t.Run("rejects_null_and_non_timestamptz", func(t *testing.T) {
		s, h, _, now := newFixture(t, 0)
		create, err := stockguard.CreateHold(s, h, now)
		if err != nil {
			t.Fatal(err)
		}
		create[1].RequireFuture = "naive_expiry"
		create[1].Data["naive_expiry"] = h.ExpiresAt.Format(time.RFC3339Nano)
		if out := executeDataBatch(context.Background(), inv, request("naive-expiry:"+h.ID, create)); unmarshalBatch(t, out).Success || unmarshalBatch(t, out).Error.Code != "condition_failed" {
			t.Fatalf("naive timestamp: %s", out)
		}
		var reserved int64
		if err := db.Raw(`SELECT reserved::bigint FROM stock WHERE id = ?`, s.ID).Scan(&reserved).Error; err != nil || reserved != 0 {
			t.Fatalf("naive timestamp changed reserved=%d: %v", reserved, err)
		}
		s2, h2, dst, now2 := newFixture(t, 5000)
		adopt, err := stockguard.AdoptHold(s2, h2, dst, now2)
		if err != nil {
			t.Fatal(err)
		}
		adopt[0].RequireFuture = "nullable_expiry"
		if out := executeDataBatch(context.Background(), inv, request("null-expiry:"+h2.ID, adopt)); unmarshalBatch(t, out).Success || unmarshalBatch(t, out).Error.Code != "condition_failed" {
			t.Fatalf("null timestamp: %s", out)
		}
		var status string
		if err := db.Raw(`SELECT status FROM stock_holds WHERE id = ?`, h2.ID).Scan(&status).Error; err != nil || status != "active" {
			t.Fatalf("null timestamp changed status=%s: %v", status, err)
		}
	})
	for _, mode := range []string{"acquire", "adopt"} {
		t.Run(mode+"_waits_past_expiry", func(t *testing.T) {
			reserved := int64(0)
			if mode == "adopt" {
				reserved = 5000
			}
			s, h, dst, now := newFixture(t, reserved)
			var mutations []stockguard.Mutation
			var err error
			table, id := "stock", s.ID
			if mode == "acquire" {
				mutations, err = stockguard.CreateHold(s, h, now)
			} else {
				mutations, err = stockguard.AdoptHold(s, h, dst, now)
				table, id = "stock_holds", h.ID
			}
			if err != nil {
				t.Fatal(err)
			}
			batch := request("expiry-race:"+h.ID, mutations)
			tx := db.Begin()
			if tx.Error != nil {
				t.Fatal(tx.Error)
			}
			defer tx.Rollback()
			var pid int
			if err := tx.Raw(`SELECT pg_backend_pid()`).Scan(&pid).Error; err != nil {
				t.Fatal(err)
			}
			var locked string
			if err := tx.Raw(`SELECT id::text FROM `+table+` WHERE id = ? FOR UPDATE`, id).Scan(&locked).Error; err != nil || locked != id {
				t.Fatalf("lock: %s %v", locked, err)
			}
			out := make(chan []byte, 1)
			go func() { out <- executeDataBatch(context.Background(), inv, batch) }()
			waitBlocked(t, pid)
			waitPast(t, h.ExpiresAt)
			if err := tx.Commit().Error; err != nil {
				t.Fatal(err)
			}
			var result []byte
			select {
			case result = <-out:
			case <-time.After(8 * time.Second):
				t.Fatal("blocked batch did not return")
			}
			if e := unmarshalBatch(t, result); e.Success || e.Error.Code != "condition_failed" {
				t.Fatalf("expired batch: %s", result)
			}
			if out := executeDataBatch(context.Background(), inv, batch); unmarshalBatch(t, out).Success || unmarshalBatch(t, out).Error.Code != "condition_failed" {
				t.Fatalf("retry of rejected batch: %s", out)
			}
			var storedReserved int64
			if err := db.Raw(`SELECT reserved::bigint FROM stock WHERE id = ?`, s.ID).Scan(&storedReserved).Error; err != nil || storedReserved != reserved/1000 {
				t.Fatalf("reserved=%d: %v", storedReserved, err)
			}
			var holdCount, reservationCount int64
			if err := db.Table("stock_holds").Where("id = ? AND status = 'active'", h.ID).Count(&holdCount).Error; err != nil {
				t.Fatal(err)
			}
			if err := db.Table("stock_reservations").Where("sales_order_item_id = ?", dst.SalesOrderItemID).Count(&reservationCount).Error; err != nil {
				t.Fatal(err)
			}
			wantHolds := int64(0)
			if mode == "adopt" {
				wantHolds = 1
			}
			if holdCount != wantHolds || reservationCount != 0 {
				t.Fatalf("holds=%d reservations=%d", holdCount, reservationCount)
			}
		})
	}
	t.Run("committed_operations_replay_after_expiry", func(t *testing.T) {
		s, h, dst, now := newFixture(t, 0)
		create, err := stockguard.CreateHold(s, h, now)
		if err != nil {
			t.Fatal(err)
		}
		createReq := request("expiry-replay-create:"+h.ID, create)
		created := executeDataBatch(context.Background(), inv, createReq)
		if !unmarshalBatch(t, created).Success {
			t.Fatalf("create: %s", created)
		}
		s.ReservedMilli = 5000
		adopt, err := stockguard.AdoptHold(s, h, dst, now)
		if err != nil {
			t.Fatal(err)
		}
		adoptReq := request("expiry-replay-adopt:"+h.ID, adopt)
		adopted := executeDataBatch(context.Background(), inv, adoptReq)
		if !unmarshalBatch(t, adopted).Success {
			t.Fatalf("adopt: %s", adopted)
		}
		waitPast(t, h.ExpiresAt)
		for _, replay := range []struct{ request, saved []byte }{{createReq, created}, {adoptReq, adopted}} {
			results := make(chan []byte, 2)
			start := make(chan struct{})
			for i := 0; i < 2; i++ {
				go func() { <-start; results <- executeDataBatch(context.Background(), inv, replay.request) }()
			}
			close(start)
			for i := 0; i < 2; i++ {
				if out := <-results; !bytes.Equal(out, replay.saved) {
					t.Fatalf("concurrent replay: %s", out)
				}
			}
		}
		var reserved int64
		var status string
		var count int64
		if err := db.Raw(`SELECT reserved::bigint FROM stock WHERE id = ?`, s.ID).Scan(&reserved).Error; err != nil {
			t.Fatal(err)
		}
		if err := db.Raw(`SELECT status FROM stock_holds WHERE id = ?`, h.ID).Scan(&status).Error; err != nil {
			t.Fatal(err)
		}
		if err := db.Table("stock_reservations").Where("sales_order_item_id = ?", dst.SalesOrderItemID).Count(&count).Error; err != nil {
			t.Fatal(err)
		}
		if reserved != 5 || status != "converted" || count != 1 {
			t.Fatalf("reserved=%d status=%s reservations=%d", reserved, status, count)
		}
	})
}
