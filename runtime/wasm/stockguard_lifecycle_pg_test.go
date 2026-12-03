package wasm

import (
	"context"
	"crypto/sha1"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/asteby/metacore-kernel/experimental/stockguard"
	"github.com/asteby/metacore-kernel/idempotency"
	"github.com/google/uuid"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// This exercises the experimental builders with the real kernel batch host.
// The stock_holds field is a proposed schema, not an installed addon model.
func TestPhysicalHoldLifecyclePostgres(t *testing.T) {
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
	schema := "ph_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	if err := admin.Exec(`CREATE SCHEMA "` + schema + `"`).Error; err != nil {
		adminSQL.Close()
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := admin.Exec(`DROP SCHEMA IF EXISTS "` + schema + `" CASCADE`).Error; err != nil {
			t.Errorf("drop schema: %v", err)
		}
		if err := adminSQL.Close(); err != nil {
			t.Errorf("close admin: %v", err)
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
		`CREATE TABLE stock_holds (id uuid PRIMARY KEY, organization_id uuid NOT NULL, cart_id uuid NOT NULL, checkout_session_id uuid NOT NULL, product_id uuid NOT NULL, variant_id uuid NOT NULL, physical_stock_cell_id uuid NOT NULL, quantity integer NOT NULL, status text NOT NULL, expires_at timestamptz NOT NULL, created_at timestamptz DEFAULT now(), updated_at timestamptz DEFAULT now())`,
		`CREATE TABLE stock_reservations (id uuid PRIMARY KEY, organization_id uuid NOT NULL, sales_order_id uuid NOT NULL, sales_order_item_id uuid NOT NULL, warehouse_order_id uuid NOT NULL, warehouse_id uuid NOT NULL, product_id uuid NOT NULL, variant_id uuid NOT NULL, quantity numeric NOT NULL, status text NOT NULL, reserved_at timestamptz NOT NULL, created_at timestamptz DEFAULT now(), updated_at timestamptz DEFAULT now())`,
		`CREATE TABLE physical_order_publications (id uuid PRIMARY KEY, organization_id uuid NOT NULL, checkout_id uuid NOT NULL, hold_id uuid NOT NULL, sales_order_id uuid NOT NULL, sales_order_item_id uuid NOT NULL, warehouse_order_id uuid NOT NULL, reservation_id uuid NOT NULL, payload_text text NOT NULL, payload_sha256 text NOT NULL, state text NOT NULL, created_at timestamptz DEFAULT now(), updated_at timestamptz DEFAULT now())`,
	} {
		if err := db.Exec(stmt).Error; err != nil {
			t.Fatal(err)
		}
	}
	org := uuid.New()
	s := stockguard.Snapshot{ID: uuid.NewString(), ProductID: uuid.NewString(), VariantID: uuid.NewString(), WarehouseID: uuid.NewString(), OnHandMilli: 6000}
	now := time.Now().UTC().Truncate(time.Microsecond)
	h := stockguard.PhysicalHold{ID: uuid.NewString(), CartID: uuid.NewString(), SessionID: uuid.NewString(), ProductID: s.ProductID, VariantID: s.VariantID, StockCellID: s.ID, QuantityMilli: 5000, Status: "active", ExpiresAt: now.Add(time.Hour)}
	if err := db.Exec(`INSERT INTO stock (id, organization_id, product_id, variant_id, warehouse_id, quantity, reserved, outgoing_transit) VALUES (?, ?, ?, ?, ?, 6, 0, 0)`, s.ID, org, s.ProductID, s.VariantID, s.WarehouseID).Error; err != nil {
		t.Fatal(err)
	}
	bus, _, _ := captureBus(t, "inventory.*")
	inv := testInvocation(db, bus, org, multiWriteEnforcer("stock", "stock_holds", "stock_reservations", "physical_order_publications"), nil)
	request := func(key string, mutations []stockguard.Mutation) []byte {
		b, err := json.Marshal(map[string]any{"operation_key": key, "mutations": mutations})
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	read := func(wantReserved, wantStatus string, wantCount int64) {
		t.Helper()
		var reserved, status string
		var n int64
		if err := db.Raw(`SELECT reserved::text FROM stock WHERE id = ?`, s.ID).Scan(&reserved).Error; err != nil {
			t.Fatal(err)
		}
		if err := db.Raw(`SELECT status FROM stock_holds WHERE id = ?`, h.ID).Scan(&status).Error; err != nil {
			t.Fatal(err)
		}
		if err := db.Table("stock_holds").Count(&n).Error; err != nil {
			t.Fatal(err)
		}
		if reserved != wantReserved || status != wantStatus || n != wantCount {
			t.Fatalf("reserved=%s status=%s holds=%d", reserved, status, n)
		}
	}
	create, err := stockguard.CreateHold(s, h, now)
	if err != nil {
		t.Fatal(err)
	}
	createReq := request("create:"+h.ID, create)
	for i := 0; i < 2; i++ {
		out := executeDataBatch(context.Background(), inv, createReq)
		if e := unmarshalBatch(t, out); !e.Success {
			t.Fatalf("create/replay: %s", out)
		}
	}
	read("5.000", "active", 1)
	s.ReservedMilli = 5000
	if _, err := stockguard.ReleaseHold(s, h, stockguard.Expire, now); !errors.Is(err, stockguard.ErrNotExpired) {
		t.Fatalf("early expiry: %v", err)
	}
	expire, err := stockguard.ReleaseHold(s, h, stockguard.Expire, now.Add(2*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	cancel, err := stockguard.ReleaseHold(s, h, stockguard.Cancel, now)
	if err != nil {
		t.Fatal(err)
	}
	reqs := [][]byte{request("expire:"+h.ID, expire), request("cancel:"+h.ID, cancel)}
	start := make(chan struct{})
	results := make(chan struct {
		index int
		out   []byte
	}, 2)
	for i := range reqs {
		go func(i int) {
			<-start
			results <- struct {
				index int
				out   []byte
			}{i, executeDataBatch(context.Background(), inv, reqs[i])}
		}(i)
	}
	close(start)
	winner, failed := -1, 0
	for range reqs {
		r := <-results
		e := unmarshalBatch(t, r.out)
		if e.Success {
			if winner != -1 {
				t.Fatal("both release operations won")
			}
			winner = r.index
		} else if e.Error.Code == "condition_failed" {
			failed++
		} else {
			t.Fatalf("release: %s", r.out)
		}
	}
	if winner < 0 || failed != 1 {
		t.Fatalf("winner=%d failed=%d", winner, failed)
	}
	read("0.000", "released", 1)
	if out := executeDataBatch(context.Background(), inv, reqs[winner]); !unmarshalBatch(t, out).Success {
		t.Fatalf("release replay: %s", out)
	}
	read("0.000", "released", 1)

	// A concurrent voucher extension invalidates the old expiry snapshot; the
	// counter update rolls back when the hold's expiry precondition fails.
	s.ReservedMilli = 0
	h.ID = uuid.NewString()
	create, err = stockguard.CreateHold(s, h, now)
	if err != nil {
		t.Fatal(err)
	}
	if out := executeDataBatch(context.Background(), inv, request("create:"+h.ID, create)); !unmarshalBatch(t, out).Success {
		t.Fatalf("second create: %s", out)
	}
	s.ReservedMilli = 5000
	stale, err := stockguard.ReleaseHold(s, h, stockguard.Expire, now.Add(2*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	newExpiry := h.ExpiresAt.Add(3 * time.Hour)
	if err := db.Exec(`UPDATE stock_holds SET expires_at = ? WHERE id = ?`, newExpiry, h.ID).Error; err != nil {
		t.Fatal(err)
	}
	out := executeDataBatch(context.Background(), inv, request("stale:"+h.ID, stale))
	if e := unmarshalBatch(t, out); e.Success || e.Error.Code != "condition_failed" {
		t.Fatalf("stale expiry: %s", out)
	}
	read("5.000", "active", 2)
	h.ExpiresAt = newExpiry
	cancel, err = stockguard.ReleaseHold(s, h, stockguard.Cancel, now)
	if err != nil {
		t.Fatal(err)
	}
	// Conversion wins a race against a cancellation built from an old read.
	// A failed hold CAS must roll back the already attempted counter update.
	if err := db.Exec(`UPDATE stock_holds SET status = 'converted' WHERE id = ?`, h.ID).Error; err != nil {
		t.Fatal(err)
	}
	out = executeDataBatch(context.Background(), inv, request("converted:"+h.ID, cancel))
	if e := unmarshalBatch(t, out); e.Success || e.Error.Code != "condition_failed" {
		t.Fatalf("converted hold: %s", out)
	}
	read("5.000", "converted", 2)
	// Restore this fixture to exercise successful cancellation separately.
	if err := db.Exec(`UPDATE stock_holds SET status = 'active' WHERE id = ?`, h.ID).Error; err != nil {
		t.Fatal(err)
	}
	if out := executeDataBatch(context.Background(), inv, request("cancel:"+h.ID, cancel)); !unmarshalBatch(t, out).Success {
		t.Fatalf("cancel: %s", out)
	}
	read("0.000", "released", 2)

	// Both clients start from the same last-unit snapshot. The physical CAS
	// and StockHold insertion commit together, so only one hold is created.
	last := stockguard.Snapshot{ID: uuid.NewString(), ProductID: s.ProductID, VariantID: uuid.NewString(), WarehouseID: s.WarehouseID, OnHandMilli: 1000}
	if err := db.Exec(`INSERT INTO stock (id, organization_id, product_id, variant_id, warehouse_id, quantity, reserved, outgoing_transit) VALUES (?, ?, ?, ?, ?, 1, 0, 0)`, last.ID, org, last.ProductID, last.VariantID, last.WarehouseID).Error; err != nil {
		t.Fatal(err)
	}
	lastReqs := make([][]byte, 2)
	for i := range lastReqs {
		candidate := stockguard.PhysicalHold{ID: uuid.NewString(), CartID: uuid.NewString(), SessionID: uuid.NewString(), ProductID: last.ProductID, VariantID: last.VariantID, StockCellID: last.ID, QuantityMilli: 1000, Status: "active", ExpiresAt: now.Add(time.Hour)}
		mutations, err := stockguard.CreateHold(last, candidate, now)
		if err != nil {
			t.Fatal(err)
		}
		lastReqs[i] = request("last:"+candidate.ID, mutations)
	}
	start3 := make(chan struct{})
	results3 := make(chan []byte, 2)
	for i := range lastReqs {
		go func(i int) { <-start3; results3 <- executeDataBatch(context.Background(), inv, lastReqs[i]) }(i)
	}
	close(start3)
	wins, losses := 0, 0
	for range lastReqs {
		out := <-results3
		e := unmarshalBatch(t, out)
		if e.Success {
			wins++
		} else if e.Error.Code == "condition_failed" {
			losses++
		} else {
			t.Fatalf("last unit: %s", out)
		}
	}
	var lastReserved string
	var lastHolds int64
	if err := db.Raw(`SELECT reserved::text FROM stock WHERE id = ?`, last.ID).Scan(&lastReserved).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Table("stock_holds").Where("physical_stock_cell_id = ? AND status = ?", last.ID, "active").Count(&lastHolds).Error; err != nil {
		t.Fatal(err)
	}
	if wins != 1 || losses != 1 || lastReserved != "1.000" || lastHolds != 1 {
		t.Fatalf("last unit wins=%d losses=%d reserved=%s holds=%d", wins, losses, lastReserved, lastHolds)
	}

	// Race the same hold's transfer against release. Exactly one owns the
	// existing counter; the loser must roll back both its writes. Repeat with
	// distinct cells and operation keys, then replay the winner unchanged.
	for i := 0; i < 8; i++ {
		cell := stockguard.Snapshot{ID: uuid.NewString(), ProductID: uuid.NewString(), VariantID: uuid.NewString(), WarehouseID: uuid.NewString(), OnHandMilli: 1000, ReservedMilli: 1000}
		hold := stockguard.PhysicalHold{ID: uuid.NewString(), CartID: uuid.NewString(), SessionID: uuid.NewString(), ProductID: cell.ProductID, VariantID: cell.VariantID, StockCellID: cell.ID, QuantityMilli: 1000, Status: "active", ExpiresAt: now.Add(time.Hour)}
		dst := stockguard.WarehouseHandoff{SalesOrderID: uuid.NewString(), SalesOrderItemID: uuid.NewString(), WarehouseOrderID: uuid.NewString()}
		if err := db.Exec(`INSERT INTO stock (id, organization_id, product_id, variant_id, warehouse_id, quantity, reserved, outgoing_transit) VALUES (?, ?, ?, ?, ?, 1, 1, 0)`, cell.ID, org, cell.ProductID, cell.VariantID, cell.WarehouseID).Error; err != nil {
			t.Fatal(err)
		}
		if err := db.Exec(`INSERT INTO stock_holds (id, organization_id, cart_id, checkout_session_id, product_id, variant_id, physical_stock_cell_id, quantity, status, expires_at) VALUES (?, ?, ?, ?, ?, ?, ?, 1, 'active', ?)`, hold.ID, org, hold.CartID, hold.SessionID, hold.ProductID, hold.VariantID, hold.StockCellID, hold.ExpiresAt).Error; err != nil {
			t.Fatal(err)
		}
		adopt, err := stockguard.AdoptHold(cell, hold, dst, now)
		if err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			// A stale expiry must roll back instead of transferring ownership.
			if err := db.Exec(`UPDATE stock_holds SET expires_at = ? WHERE id = ?`, hold.ExpiresAt.Add(time.Hour), hold.ID).Error; err != nil {
				t.Fatal(err)
			}
			out := executeDataBatch(context.Background(), inv, request("stale-adopt:"+hold.ID, adopt))
			if e := unmarshalBatch(t, out); e.Success || e.Error.Code != "condition_failed" {
				t.Fatalf("stale handoff: %s", out)
			}
			if err := db.Exec(`UPDATE stock_holds SET expires_at = ? WHERE id = ?`, hold.ExpiresAt, hold.ID).Error; err != nil {
				t.Fatal(err)
			}
			// Missing warehouse-write permission must not convert the hold.
			deniedInv := testInvocation(db, bus, org, multiWriteEnforcer("stock_holds"), nil)
			out = executeDataBatch(context.Background(), deniedInv, request("denied-adopt:"+hold.ID, adopt))
			if e := unmarshalBatch(t, out); e.Success || e.Error.Code != "forbidden" {
				t.Fatalf("handoff permission: %s", out)
			}
			foreignInv := testInvocation(db, bus, uuid.New(), multiWriteEnforcer("stock_holds", "stock_reservations"), nil)
			out = executeDataBatch(context.Background(), foreignInv, request("foreign-adopt:"+hold.ID, adopt))
			if unmarshalBatch(t, out).Success {
				t.Fatalf("foreign organization adopted hold: %s", out)
			}
			var status string
			var count int64
			if err := db.Raw(`SELECT status FROM stock_holds WHERE id = ?`, hold.ID).Scan(&status).Error; err != nil {
				t.Fatal(err)
			}
			if err := db.Table("stock_reservations").Where("sales_order_item_id = ?", dst.SalesOrderItemID).Count(&count).Error; err != nil {
				t.Fatal(err)
			}
			if status != "active" || count != 0 {
				t.Fatalf("failed handoff mutated state: %s %d", status, count)
			}
		}
		if _, err := stockguard.AdoptHold(cell, hold, dst, hold.ExpiresAt); !errors.Is(err, stockguard.ErrHoldExpired) {
			t.Fatalf("late payment: %v", err)
		}
		cancel, err := stockguard.ReleaseHold(cell, hold, stockguard.Cancel, now)
		if err != nil {
			t.Fatal(err)
		}
		reqs := [][]byte{request("adopt:"+hold.ID, adopt), request("cancel:"+hold.ID, cancel)}
		start := make(chan struct{})
		type result struct {
			index int
			out   []byte
		}
		results := make(chan result, 2)
		if i < 2 {
			// Force each possible winner once; the remaining iterations overlap.
			results <- result{i, executeDataBatch(context.Background(), inv, reqs[i])}
			results <- result{1 - i, executeDataBatch(context.Background(), inv, reqs[1-i])}
		} else {
			for j := range reqs {
				go func(j int) { <-start; results <- result{j, executeDataBatch(context.Background(), inv, reqs[j])} }(j)
			}
			close(start)
		}
		winner := -1
		for range reqs {
			r := <-results
			e := unmarshalBatch(t, r.out)
			if e.Success {
				if winner != -1 {
					t.Fatal("handoff and release both succeeded")
				}
				winner = r.index
			} else if e.Error.Code != "condition_failed" {
				t.Fatalf("handoff race: %s", r.out)
			}
		}
		if winner < 0 {
			t.Fatal("neither handoff nor release succeeded")
		}
		if out := executeDataBatch(context.Background(), inv, reqs[winner]); !unmarshalBatch(t, out).Success {
			t.Fatalf("handoff race replay: %s", out)
		}
		var reserved, status string
		var count int64
		if err := db.Raw(`SELECT reserved::text FROM stock WHERE id = ?`, cell.ID).Scan(&reserved).Error; err != nil {
			t.Fatal(err)
		}
		if err := db.Raw(`SELECT status FROM stock_holds WHERE id = ?`, hold.ID).Scan(&status).Error; err != nil {
			t.Fatal(err)
		}
		if err := db.Table("stock_reservations").Where("sales_order_item_id = ? AND status = 'reserved' AND quantity = 1 AND warehouse_id = ? AND variant_id = ?", dst.SalesOrderItemID, cell.WarehouseID, cell.VariantID).Count(&count).Error; err != nil {
			t.Fatal(err)
		}
		if winner == 0 && (reserved != "1" || status != "converted" || count != 1) {
			t.Fatalf("adoption reserved=%s hold=%s reservations=%d", reserved, status, count)
		}
		if winner == 1 && (reserved != "0.000" || status != "released" || count != 0) {
			t.Fatalf("release reserved=%s hold=%s reservations=%d", reserved, status, count)
		}
		if i == 0 {
			// A second hold for the same order line cannot create a second
			// reservation; insertion failure must undo its hold conversion.
			other := cell
			other.ID = uuid.NewString()
			otherHold := hold
			otherHold.ID, otherHold.StockCellID = uuid.NewString(), other.ID
			if err := db.Exec(`INSERT INTO stock (id, organization_id, product_id, variant_id, warehouse_id, quantity, reserved, outgoing_transit) VALUES (?, ?, ?, ?, ?, 1, 1, 0)`, other.ID, org, other.ProductID, other.VariantID, other.WarehouseID).Error; err != nil {
				t.Fatal(err)
			}
			if err := db.Exec(`INSERT INTO stock_holds (id, organization_id, cart_id, checkout_session_id, product_id, variant_id, physical_stock_cell_id, quantity, status, expires_at) VALUES (?, ?, ?, ?, ?, ?, ?, 1, 'active', ?)`, otherHold.ID, org, otherHold.CartID, otherHold.SessionID, otherHold.ProductID, otherHold.VariantID, otherHold.StockCellID, otherHold.ExpiresAt).Error; err != nil {
				t.Fatal(err)
			}
			dup, err := stockguard.AdoptHold(other, otherHold, dst, now)
			if err != nil {
				t.Fatal(err)
			}
			if out := executeDataBatch(context.Background(), inv, request("duplicate-line:"+otherHold.ID, dup)); unmarshalBatch(t, out).Success {
				t.Fatalf("duplicate line accepted: %s", out)
			}
			var otherStatus, otherReserved string
			if err := db.Raw(`SELECT status FROM stock_holds WHERE id = ?`, otherHold.ID).Scan(&otherStatus).Error; err != nil {
				t.Fatal(err)
			}
			if err := db.Raw(`SELECT reserved::text FROM stock WHERE id = ?`, other.ID).Scan(&otherReserved).Error; err != nil {
				t.Fatal(err)
			}
			if otherStatus != "active" || otherReserved != "1" {
				t.Fatalf("duplicate line left state: %s %s", otherStatus, otherReserved)
			}
		}
	}

	// Document the missing database-time guard: a batch built before expiry can
	// still adopt after expiry if the sweeper has not changed the hold. This is
	// a negative integration finding, not a guarantee of safe late payments.
	{
		var dbNow time.Time
		if err := db.Raw(`SELECT clock_timestamp()`).Scan(&dbNow).Error; err != nil {
			t.Fatal(err)
		}
		cell := stockguard.Snapshot{ID: uuid.NewString(), ProductID: uuid.NewString(), VariantID: uuid.NewString(), WarehouseID: uuid.NewString(), OnHandMilli: 6000, ReservedMilli: 5000}
		hold := stockguard.PhysicalHold{ID: uuid.NewString(), CartID: uuid.NewString(), SessionID: uuid.NewString(), ProductID: cell.ProductID, VariantID: cell.VariantID, StockCellID: cell.ID, QuantityMilli: 5000, Status: "active", ExpiresAt: dbNow.Add(-time.Hour)}
		sum := sha1.Sum([]byte("sales-order-from-channel\x00web|" + hold.SessionID))
		var order uuid.UUID
		copy(order[:], sum[:16])
		order[6] = order[6]&0x0f | 0x50
		order[8] = order[8]&0x3f | 0x80
		dst := stockguard.WarehouseHandoff{SalesOrderID: order.String(), SalesOrderItemID: uuid.NewSHA1(order, []byte("channel-line:0:"+cell.ProductID)).String(), WarehouseOrderID: uuid.NewSHA1(order, []byte("warehouse:order")).String()}
		payload, err := json.Marshal(map[string]any{"channel": "web", "external_order_id": hold.SessionID, "source": map[string]any{"addon": "storefront_cart", "cart_id": hold.CartID}, "payment": map[string]any{"status": "paid", "external_id": "verified-payment"}, "lines": []any{map[string]any{"product_id": cell.ProductID, "variant_id": cell.VariantID, "qty": 5}}})
		if err != nil {
			t.Fatal(err)
		}
		if err := db.Exec(`INSERT INTO stock (id, organization_id, product_id, variant_id, warehouse_id, quantity, reserved, outgoing_transit) VALUES (?, ?, ?, ?, ?, 6, 5, 0)`, cell.ID, org, cell.ProductID, cell.VariantID, cell.WarehouseID).Error; err != nil {
			t.Fatal(err)
		}
		if err := db.Exec(`INSERT INTO stock_holds (id, organization_id, cart_id, checkout_session_id, product_id, variant_id, physical_stock_cell_id, quantity, status, expires_at) VALUES (?, ?, ?, ?, ?, ?, ?, 5, 'active', ?)`, hold.ID, org, hold.CartID, hold.SessionID, hold.ProductID, hold.VariantID, hold.StockCellID, hold.ExpiresAt).Error; err != nil {
			t.Fatal(err)
		}
		beforeExpiry := hold.ExpiresAt.Add(-time.Minute)
		intent, create, err := stockguard.PreparePublication(cell, hold, dst, payload, beforeExpiry)
		if err != nil {
			t.Fatal(err)
		}
		if out := executeDataBatch(context.Background(), inv, request("expired-intent:"+intent.ID, []stockguard.Mutation{create})); !unmarshalBatch(t, out).Success {
			t.Fatalf("intent: %s", out)
		}
		batch, err := stockguard.QueueAfterAdoption(cell, hold, dst, intent, beforeExpiry)
		if err != nil {
			t.Fatal(err)
		}
		if out := executeDataBatch(context.Background(), inv, request("expired-adoption:"+intent.ID, batch)); !unmarshalBatch(t, out).Success {
			t.Fatalf("expected to reproduce missing expiry guard: %s", out)
		}
		var adoptedAfterExpiry bool
		if err := db.Raw(`SELECT status = 'converted' AND expires_at <= clock_timestamp() FROM stock_holds WHERE id = ?`, hold.ID).Scan(&adoptedAfterExpiry).Error; err != nil || !adoptedAfterExpiry {
			t.Fatalf("expired hold not adopted: %v %v", adoptedAfterExpiry, err)
		}
	}

	// An intent becomes ready only in the batch that transfers the hold. The
	// result of each operation is durable under its key; no event is emitted.
	for n := 0; n < 11; n++ {
		cell := stockguard.Snapshot{ID: uuid.NewString(), ProductID: uuid.NewString(), VariantID: uuid.NewString(), WarehouseID: uuid.NewString(), OnHandMilli: 6000, ReservedMilli: 5000}
		hold := stockguard.PhysicalHold{ID: uuid.NewString(), CartID: uuid.NewString(), SessionID: uuid.NewString(), ProductID: cell.ProductID, VariantID: cell.VariantID, StockCellID: cell.ID, QuantityMilli: 5000, Status: "active", ExpiresAt: now.Add(time.Hour)}
		sum := sha1.Sum([]byte("sales-order-from-channel\x00web|" + hold.SessionID))
		var order uuid.UUID
		copy(order[:], sum[:16])
		order[6] = order[6]&0x0f | 0x50
		order[8] = order[8]&0x3f | 0x80
		dst := stockguard.WarehouseHandoff{SalesOrderID: order.String(), SalesOrderItemID: uuid.NewSHA1(order, []byte("channel-line:0:"+cell.ProductID)).String(), WarehouseOrderID: uuid.NewSHA1(order, []byte("warehouse:order")).String()}
		payload, err := json.Marshal(map[string]any{"channel": "web", "external_order_id": hold.SessionID, "source": map[string]any{"addon": "storefront_cart", "cart_id": hold.CartID}, "payment": map[string]any{"status": "paid", "external_id": "verified-payment"}, "lines": []any{map[string]any{"product_id": cell.ProductID, "variant_id": cell.VariantID, "qty": 5}}})
		if err != nil {
			t.Fatal(err)
		}
		if err := db.Exec(`INSERT INTO stock (id, organization_id, product_id, variant_id, warehouse_id, quantity, reserved, outgoing_transit) VALUES (?, ?, ?, ?, ?, 6, 5, 0)`, cell.ID, org, cell.ProductID, cell.VariantID, cell.WarehouseID).Error; err != nil {
			t.Fatal(err)
		}
		if err := db.Exec(`INSERT INTO stock_holds (id, organization_id, cart_id, checkout_session_id, product_id, variant_id, physical_stock_cell_id, quantity, status, expires_at) VALUES (?, ?, ?, ?, ?, ?, ?, 5, 'active', ?)`, hold.ID, org, hold.CartID, hold.SessionID, hold.ProductID, hold.VariantID, hold.StockCellID, hold.ExpiresAt).Error; err != nil {
			t.Fatal(err)
		}
		intent, createIntent, err := stockguard.PreparePublication(cell, hold, dst, payload, now)
		if err != nil {
			t.Fatal(err)
		}
		intentReq := request("prepare-publication:"+intent.ID, []stockguard.Mutation{createIntent})
		for j := 0; j < 2; j++ {
			if out := executeDataBatch(context.Background(), inv, intentReq); !unmarshalBatch(t, out).Success {
				t.Fatalf("intent create/replay: %s", out)
			}
		}
		queue, err := stockguard.QueueAfterAdoption(cell, hold, dst, intent, now)
		if err != nil {
			t.Fatal(err)
		}
		queueReq := request("queue-publication:"+intent.ID, queue)
		if n == 0 {
			if err := db.Exec(`UPDATE physical_order_publications SET payload_sha256 = 'changed' WHERE id = ?`, intent.ID).Error; err != nil {
				t.Fatal(err)
			}
			out := executeDataBatch(context.Background(), inv, request("stale-publication:"+intent.ID, queue))
			if e := unmarshalBatch(t, out); e.Success || e.Error.Code != "condition_failed" {
				t.Fatalf("stale intent: %s", out)
			}
			var st string
			var cnt int64
			if err := db.Raw(`SELECT status FROM stock_holds WHERE id = ?`, hold.ID).Scan(&st).Error; err != nil {
				t.Fatal(err)
			}
			if err := db.Table("stock_reservations").Where("id = ?", intent.ReservationID).Count(&cnt).Error; err != nil {
				t.Fatal(err)
			}
			if st != "active" || cnt != 0 {
				t.Fatalf("stale intent caused partial adoption: %s %d", st, cnt)
			}
			if err := db.Exec(`UPDATE physical_order_publications SET payload_sha256 = ? WHERE id = ?`, intent.PayloadHash, intent.ID).Error; err != nil {
				t.Fatal(err)
			}
		}
		cancel, err := stockguard.ReleaseHold(cell, hold, stockguard.Cancel, now)
		if err != nil {
			t.Fatal(err)
		}
		reqs := [][]byte{queueReq, request("cancel-publication:"+intent.ID, cancel)}
		if n >= 6 {
			review, err := stockguard.ReviewUnavailableHold(hold, dst, intent, hold.ExpiresAt)
			if err != nil {
				t.Fatal(err)
			}
			reqs[1] = request("review-publication:"+intent.ID, []stockguard.Mutation{review})
		}
		type pubResult struct {
			index  int
			output []byte
		}
		results := make(chan pubResult, 2)
		if n < 2 || n == 6 || n == 7 {
			first := n
			if n == 6 {
				first = 1
			}
			if n == 7 {
				first = 0
			}
			results <- pubResult{first, executeDataBatch(context.Background(), inv, reqs[first])}
			results <- pubResult{1 - first, executeDataBatch(context.Background(), inv, reqs[1-first])}
		} else {
			start := make(chan struct{})
			for j := range reqs {
				go func(j int) { <-start; results <- pubResult{j, executeDataBatch(context.Background(), inv, reqs[j])} }(j)
			}
			close(start)
		}
		winner := -1
		for range reqs {
			r := <-results
			e := unmarshalBatch(t, r.output)
			if e.Success {
				if winner >= 0 {
					t.Fatal("queue and release both succeeded")
				}
				winner = r.index
			} else if e.Error.Code != "condition_failed" {
				t.Fatalf("queue race: %s", r.output)
			}
		}
		if winner < 0 {
			t.Fatal("neither queue nor release succeeded")
		}
		if out := executeDataBatch(context.Background(), inv, reqs[winner]); !unmarshalBatch(t, out).Success {
			t.Fatalf("queue/release replay: %s", out)
		}
		var state, storedPayload, holdStatus, reserved string
		var count int64
		if err := db.Raw(`SELECT state FROM physical_order_publications WHERE id = ?`, intent.ID).Scan(&state).Error; err != nil {
			t.Fatal(err)
		}
		if err := db.Raw(`SELECT payload_text FROM physical_order_publications WHERE id = ?`, intent.ID).Scan(&storedPayload).Error; err != nil {
			t.Fatal(err)
		}
		if err := db.Raw(`SELECT status FROM stock_holds WHERE id = ?`, hold.ID).Scan(&holdStatus).Error; err != nil {
			t.Fatal(err)
		}
		if err := db.Raw(`SELECT reserved::text FROM stock WHERE id = ?`, cell.ID).Scan(&reserved).Error; err != nil {
			t.Fatal(err)
		}
		if err := db.Table("stock_reservations").Where("id = ?", intent.ReservationID).Count(&count).Error; err != nil {
			t.Fatal(err)
		}
		if storedPayload != string(payload) {
			t.Fatal("frozen payload changed")
		}
		if winner == 0 && (state != stockguard.PublicationTransferred || holdStatus != "converted" || reserved != "5" || count != 1) {
			t.Fatalf("adopt/queue state=%s hold=%s reserved=%s rows=%d", state, holdStatus, reserved, count)
		}
		if winner == 1 && n < 6 && (state != stockguard.PublicationAwaitingTransfer || holdStatus != "released" || reserved != "0.000" || count != 0) {
			t.Fatalf("cancel state=%s hold=%s reserved=%s rows=%d", state, holdStatus, reserved, count)
		}
		if winner == 1 && n >= 6 && (state != stockguard.PublicationReviewRequired || holdStatus != "active" || reserved != "5" || count != 0) {
			t.Fatalf("review state=%s hold=%s reserved=%s rows=%d", state, holdStatus, reserved, count)
		}
	}

	// Storefront reads stock and holds in different queries. Force a reservation
	// to commit between those reads: the old counter can appear to cover the
	// newly visible hold even though the counter did not include that hold.
	torn := stockguard.Snapshot{ID: uuid.NewString(), ProductID: s.ProductID, VariantID: uuid.NewString(), WarehouseID: s.WarehouseID, OnHandMilli: 6000, ReservedMilli: 5000}
	if err := db.Exec(`INSERT INTO stock (id, organization_id, product_id, variant_id, warehouse_id, quantity, reserved, outgoing_transit) VALUES (?, ?, ?, ?, ?, 6, 5, 0)`, torn.ID, org, torn.ProductID, torn.VariantID, torn.WarehouseID).Error; err != nil {
		t.Fatal(err)
	}
	// data_query is the actual org-scoped host import used by cart. Unknown
	// fields are ignored by old hosts, so a guessed include must never be taken
	// as evidence of a related-table snapshot.
	queryReq, err := json.Marshal(map[string]any{"table": "stock", "where": map[string]any{"id": torn.ID}, "include": map[string]any{"stock_holds": true}})
	if err != nil {
		t.Fatal(err)
	}
	stockOut := executeDataQueryRecords(context.Background(), inv, queryReq)
	stockEnv := unmarshalDataQuery(t, stockOut)
	if !stockEnv.Success || stockEnv.Data == nil || len(stockEnv.Data.Rows) != 1 {
		t.Fatalf("stock data_query: %s", stockOut)
	}
	if fmt.Sprint(stockEnv.Data.Rows[0]["reserved"]) != "5" {
		t.Fatalf("expected old reserved counter: %s", stockOut)
	}
	if _, exists := stockEnv.Data.Rows[0]["stock_holds"]; exists {
		t.Fatalf("unexpected related projection: %s", stockOut)
	}
	if _, exists := stockEnv.Meta["snapshot_contract"]; exists {
		t.Fatalf("legacy host unexpectedly claims snapshot support: %s", stockOut)
	}
	proposedReq, err := json.Marshal(map[string]any{"snapshot_query": "commerce_stock_holds_v1", "product_ids": []string{torn.ProductID}})
	if err != nil {
		t.Fatal(err)
	}
	missingWarehouseOut := executeDataQueryRecords(context.Background(), inv, proposedReq)
	missingWarehouse := unmarshalDataQuery(t, missingWarehouseOut)
	if missingWarehouse.Success || missingWarehouse.Error == nil || missingWarehouse.Error.Code != "forbidden" {
		t.Fatalf("snapshot must require warehouse capability: %s", missingWarehouseOut)
	}
	var oldReserved int64
	if err := db.Raw(`SELECT reserved::bigint FROM stock WHERE id = ?`, torn.ID).Scan(&oldReserved).Error; err != nil {
		t.Fatal(err)
	}
	tornHold := stockguard.PhysicalHold{ID: uuid.NewString(), CartID: uuid.NewString(), SessionID: uuid.NewString(), ProductID: torn.ProductID, VariantID: torn.VariantID, StockCellID: torn.ID, QuantityMilli: 1000, Status: "active", ExpiresAt: now.Add(time.Hour)}
	tornCreate, err := stockguard.CreateHold(torn, tornHold, now)
	if err != nil {
		t.Fatal(err)
	}
	if out := executeDataBatch(context.Background(), inv, request("torn:"+tornHold.ID, tornCreate)); !unmarshalBatch(t, out).Success {
		t.Fatalf("torn fixture: %s", out)
	}
	var newReserved, visibleHolds int64
	if err := db.Raw(`SELECT reserved::bigint FROM stock WHERE id = ?`, torn.ID).Scan(&newReserved).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Table("stock_holds").Where("id = ? AND physical_stock_cell_id = ? AND status = ?", tornHold.ID, torn.ID, "active").Count(&visibleHolds).Error; err != nil {
		t.Fatal(err)
	}
	foreignHold := uuid.NewString()
	if err := db.Exec(`INSERT INTO stock_holds (id, organization_id, cart_id, checkout_session_id, product_id, variant_id, physical_stock_cell_id, quantity, status, expires_at) VALUES (?, ?, ?, ?, ?, ?, ?, 1, 'active', ?)`, foreignHold, uuid.New(), uuid.NewString(), uuid.NewString(), torn.ProductID, torn.VariantID, torn.ID, now.Add(time.Hour)).Error; err != nil {
		t.Fatal(err)
	}
	holdReq, err := json.Marshal(map[string]any{"table": "stock_holds", "where": map[string]any{"product_id": torn.ProductID, "variant_id": torn.VariantID, "status": "active"}})
	if err != nil {
		t.Fatal(err)
	}
	holdOut := executeDataQueryRecords(context.Background(), inv, holdReq)
	holdEnv := unmarshalDataQuery(t, holdOut)
	if !holdEnv.Success || holdEnv.Data == nil || len(holdEnv.Data.Rows) != 1 || holdEnv.Data.Rows[0]["id"] != tornHold.ID {
		t.Fatalf("org-scoped holds data_query: %s", holdOut)
	}
	deniedInv := testInvocation(db, nil, org, stockReadEnforcer(), nil)
	stockOnlyOut := executeDataQueryRecords(context.Background(), deniedInv, queryReq)
	stockOnly := unmarshalDataQuery(t, stockOnlyOut)
	if !stockOnly.Success || stockOnly.Data == nil || len(stockOnly.Data.Rows) != 1 {
		t.Fatalf("stock-only query: %s", stockOnlyOut)
	}
	if _, exists := stockOnly.Data.Rows[0]["stock_holds"]; exists {
		t.Fatalf("include bypassed hold authorization: %s", stockOnlyOut)
	}
	denied := executeDataQueryRecords(context.Background(), deniedInv, holdReq)
	deniedEnv := unmarshalDataQuery(t, denied)
	if deniedEnv.Success || deniedEnv.Error == nil || deniedEnv.Error.Code != "forbidden" {
		t.Fatalf("hold permission: %s", denied)
	}
	if oldReserved != 5 || newReserved != 6 || visibleHolds != 1 {
		t.Fatalf("torn view: old=%d new=%d holds=%d", oldReserved, newReserved, visibleHolds)
	}
}
