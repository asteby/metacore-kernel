package wasm

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/asteby/metacore-kernel/bundle"
	"github.com/asteby/metacore-kernel/dynamic"
	"github.com/asteby/metacore-kernel/idempotency"
	"github.com/asteby/metacore-kernel/installer"
	"github.com/asteby/metacore-kernel/lifecycle"
	"github.com/asteby/metacore-kernel/manifest"
	v3 "github.com/asteby/metacore-kernel/manifest/v3"
	"github.com/google/uuid"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// Uses the user's selected addon checkout and its actual manifests and
// migrations in a disposable database, never in the supplied test database.
func TestPhysicalRealManifestPostgres(t *testing.T) {
	dsn, root := os.Getenv("TEST_DATABASE_URL"), os.Getenv("PHYSICAL_ADDONS_ROOT")
	if dsn == "" || root == "" {
		t.Skip("TEST_DATABASE_URL and PHYSICAL_ADDONS_ROOT required")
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
	name := "physical_contract_" + strings.ReplaceAll(uuid.NewString(), "-", "")[:16]
	if err := admin.Exec(`CREATE DATABASE "` + name + `"`).Error; err != nil {
		adminSQL.Close()
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := admin.Exec(`DROP DATABASE IF EXISTS "` + name + `" WITH (FORCE)`).Error; err != nil {
			t.Errorf("drop %s: %v", name, err)
		}
		adminSQL.Close()
	})
	u.Path = "/" + name
	db, err := gorm.Open(postgres.Open(u.String()), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sqlDB.Close() })
	if err := db.Exec(`CREATE EXTENSION IF NOT EXISTS pgcrypto`).Error; err != nil {
		t.Fatal(err)
	}
	materialize := func(db *gorm.DB, m manifest.Manifest) error {
		opts := dynamic.SingleSchemaDDLOptions("public")
		opts.AlwaysSoftDelete = false
		opts.IncludeCreatedBy = false
		for _, def := range m.ModelDefinitions {
			stmts, err := dynamic.ToDDL(def, opts)
			if err != nil {
				return fmt.Errorf("%s: %w", def.ModelKey, err)
			}
			for _, stmt := range stmts {
				if err := db.Exec(stmt).Error; err != nil {
					return fmt.Errorf("%s: %w", def.ModelKey, err)
				}
			}
		}
		return nil
	}
	inst := (&installer.Installer{DB: db, KernelVersion: "3.99.0", RuntimeVersion: "99.0.0", AllowUnsigned: true, Lifecycles: lifecycle.NewRegistry(), Broadcaster: installer.NoopBroadcaster{}}).WithMigrationSchema(func(string) string { return "public" }).WithModelMaterializer(materialize)
	org := uuid.New()
	var cartManifest manifest.Manifest
	for _, name := range []string{"products", "inventory", "warehouse", "storefront_cart"} {
		dir := filepath.Join(root, "packages", name)
		raw, err := os.ReadFile(filepath.Join(dir, "manifest.json"))
		if err != nil {
			t.Fatal(err)
		}
		m, err := v3.Parse(raw)
		if err != nil {
			t.Fatalf("parse %s manifest: %v", name, err)
		}
		b := &bundle.Bundle{Manifest: manifest.FromV3(m), RawManifest: raw}
		if name == "storefront_cart" {
			cartManifest = b.Manifest
		}
		files, err := filepath.Glob(filepath.Join(dir, "migrations", "*.up.sql"))
		if err != nil {
			t.Fatal(err)
		}
		sort.Strings(files)
		for _, file := range files {
			data, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			b.Migrations = append(b.Migrations, dynamic.File{Version: strings.TrimSuffix(filepath.Base(file), ".sql"), SQL: string(data)})
		}
		if _, _, err := inst.Install(org, b); err != nil {
			t.Fatalf("install %s: %v", name, err)
		}
		t.Logf("installed %s %s (%d models, %d migrations)", name, b.Manifest.Version, len(b.Manifest.ModelDefinitions), len(b.Migrations))
	}
	actualCartCaps := enforcerWithCaps("storefront_cart", cartManifest.Capabilities)
	if err := actualCartCaps.CheckCapability("storefront_cart", "db:read", "warehouses"); err != nil {
		t.Fatalf("cart lacks warehouse read: %v", err)
	}
	if err := actualCartCaps.CheckCapability("storefront_cart", "db:write", "stock"); err == nil {
		t.Fatal("cart manifest unexpectedly grants stock writes")
	}
	for _, p := range [][2]string{{"stock", "variant_id"}, {"warehouses", "kind"}, {"stock_holds", "physical_stock_cell_id"}, {"checkout_sessions", "physical_stock_required"}, {"stock_reservations", "warehouse_id"}} {
		var count int64
		if err := db.Raw(`SELECT count(*) FROM information_schema.columns WHERE table_schema='public' AND table_name=? AND column_name=?`, p[0], p[1]).Scan(&count).Error; err != nil || count != 1 {
			t.Fatalf("missing installed column %v: %v", p, err)
		}
	}
	warehouse, cell, product, variant := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	for _, query := range []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO warehouses (id,organization_id,code,name,kind) VALUES (?,?,'W','Warehouse','stock')`, []any{warehouse, org}},
		{`INSERT INTO stock (id,organization_id,product_id,variant_id,warehouse_id,quantity,reserved,outgoing_transit) VALUES (?,?,?,?,?,6,5,0)`, []any{cell, org, product, variant, warehouse}},
	} {
		if err := db.Exec(query.sql, query.args...).Error; err != nil {
			t.Fatal(err)
		}
	}
	bus, events, _ := captureBus(t, "inventory.*")
	capabilities := []manifest.Capability{{Kind: "db:read", Target: "warehouses"}, {Kind: "db:write", Target: "stock"}}
	inv := testInvocation(db, bus, org, enforcerWithCaps("inventory", capabilities), nil)
	req, err := json.Marshal(map[string]any{"mutations": []any{
		map[string]any{"op": "assert", "table": "warehouses", "model": "Warehouse", "id": warehouse, "expect": map[string]any{"kind": "stock", "deleted_at": nil}},
		map[string]any{"op": "update", "table": "stock", "model": "Stock", "id": cell, "expect": map[string]any{"warehouse_id": warehouse, "quantity": "6", "reserved": "5"}, "data": map[string]any{"reserved": "6"}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	unauthorized := testInvocation(db, bus, org, multiWriteEnforcer("stock"), nil)
	if out := executeDataBatch(context.Background(), unauthorized, req); unmarshalBatch(t, out).Success || unmarshalBatch(t, out).Error.Code != "forbidden" {
		t.Fatalf("assert without read permission: %s", out)
	}
	otherTenant := testInvocation(db, bus, uuid.New(), enforcerWithCaps("inventory", capabilities), nil)
	if out := executeDataBatch(context.Background(), otherTenant, req); unmarshalBatch(t, out).Success || unmarshalBatch(t, out).Error.Code != "condition_failed" {
		t.Fatalf("cross-tenant assertion: %s", out)
	}
	standalone := fmt.Sprintf(`{"op":"assert","table":"warehouses","model":"Warehouse","id":%q,"expect":{"kind":"stock"}}`, warehouse)
	var standaloneResult struct {
		Success bool `json:"success"`
		Error   struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	out := executeDataMutate(context.Background(), inv, []byte(standalone))
	if json.Unmarshal(out, &standaloneResult) != nil || standaloneResult.Success || standaloneResult.Error.Code != "invalid_request" {
		t.Fatalf("standalone assertion: %s", out)
	}
	// A concurrent change already holding the warehouse lock must be observed
	// after it commits, before stock or session state may be changed.
	tx := db.Begin()
	if err := tx.Exec(`UPDATE warehouses SET kind='quarantine' WHERE id=?`, warehouse).Error; err != nil {
		tx.Rollback()
		t.Fatal(err)
	}
	var pid int
	if err := tx.Raw(`SELECT pg_backend_pid()`).Scan(&pid).Error; err != nil {
		tx.Rollback()
		t.Fatal(err)
	}
	done := make(chan []byte, 1)
	go func() { done <- executeDataBatch(context.Background(), inv, req) }()
	blocked := false
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); {
		var n int64
		if err := db.Raw(`SELECT count(*) FROM pg_stat_activity WHERE wait_event_type='Lock' AND ?=ANY(pg_blocking_pids(pid))`, pid).Scan(&n).Error; err != nil {
			tx.Rollback()
			t.Fatal(err)
		}
		if n > 0 {
			blocked = true
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !blocked {
		tx.Rollback()
		t.Fatal("batch did not wait for warehouse lock")
	}
	if err := tx.Commit().Error; err != nil {
		t.Fatal(err)
	}
	select {
	case response := <-done:
		if result := unmarshalBatch(t, response); result.Success || result.Error.Code != "condition_failed" {
			t.Fatalf("warehouse change accepted: %s", response)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("batch remained blocked")
	}
	var reserved string
	if err := db.Raw(`SELECT reserved::text FROM stock WHERE id=?`, cell).Scan(&reserved).Error; err != nil || reserved != "5.0000" {
		t.Fatalf("stock changed: %s %v", reserved, err)
	}
	if err := db.Exec(`UPDATE warehouses SET kind='stock' WHERE id=?`, warehouse).Error; err != nil {
		t.Fatal(err)
	}
	response := executeDataBatch(context.Background(), inv, req)
	if result := unmarshalBatch(t, response); !result.Success {
		t.Fatalf("eligible warehouse: %s", response)
	}
	if got := len(events()); got != 1 {
		t.Fatalf("assert must not publish an event: got %d", got)
	}
	// A logical hold uses a different row and the legacy creator does not
	// lock stock. Demonstrate the phantom while a competing physical writer
	// owns the stock row, rather than mistaking the snapshot for serialization.
	logicalCart, logicalSession := uuid.NewString(), uuid.NewString()
	if err := db.Exec(`INSERT INTO carts (id,organization_id,status,currency_code) VALUES (?,?,'active','MXN')`, logicalCart, org).Error; err != nil {
		t.Fatal(err)
	}
	physical := db.Begin()
	if err := physical.Exec(`UPDATE stock SET reserved=6 WHERE id=?`, cell).Error; err != nil {
		physical.Rollback()
		t.Fatal(err)
	}
	logicalInv := testInvocation(db, bus, org, enforcerWithCaps("inventory", []manifest.Capability{{Kind: "db:write", Target: "stock_holds"}, {Kind: "db:write", Target: "checkout_sessions"}, {Kind: "db:write", Target: "carts"}}), nil)
	logicalReq, err := json.Marshal(map[string]any{"mutations": []any{
		map[string]any{"op": "create", "table": "checkout_sessions", "model": "CheckoutSession", "id": logicalSession, "data": map[string]any{"cart_id": logicalCart, "external_order_id": logicalSession, "sales_order_id": uuid.NewString(), "currency_code": "MXN", "order_payload": map[string]any{}, "payment_provider": "manual", "status": "pending", "total": 1}},
		map[string]any{"op": "create", "table": "stock_holds", "model": "StockHold", "id": uuid.NewString(), "data": map[string]any{"cart_id": logicalCart, "checkout_session_id": logicalSession, "product_id": product, "variant_id": variant, "quantity": 1, "status": "active", "expires_at": "2099-01-01T00:00:00Z"}},
		map[string]any{"op": "update", "table": "carts", "model": "Cart", "id": logicalCart, "data": map[string]any{"status": "checked_out"}},
	}})
	if err != nil {
		physical.Rollback()
		t.Fatal(err)
	}
	logicalDone := make(chan []byte, 1)
	go func() { logicalDone <- executeDataBatch(context.Background(), logicalInv, logicalReq) }()
	select {
	case raw := <-logicalDone:
		var e struct {
			Success bool `json:"success"`
		}
		if json.Unmarshal(raw, &e) != nil || !e.Success {
			physical.Rollback()
			t.Fatalf("logical hold creator: %s", raw)
		}
	case <-time.After(5 * time.Second):
		physical.Rollback()
		t.Fatal("logical hold unexpectedly blocked on stock")
	}
	if err := physical.Commit().Error; err != nil {
		t.Fatal(err)
	}
	var logicalCount int64
	if err := db.Raw(`SELECT count(*) FROM stock_holds WHERE organization_id=? AND product_id=? AND variant_id=? AND physical_stock_cell_id IS NULL AND status='active'`, org, product, variant).Scan(&logicalCount).Error; err != nil || logicalCount != 1 {
		t.Fatalf("logical hold missing: %d %v", logicalCount, err)
	}
	// Characterize the remaining integration gap using the legacy warehouse
	// writer's unconditional increment on the actual installed stock model.
	legacy := fmt.Sprintf(`{"op":"update","table":"stock","model":"Stock","id":%q,"inc":{"reserved":1}}`, cell)
	out = executeDataMutate(context.Background(), inv, []byte(legacy))
	var envelope struct {
		Success bool `json:"success"`
	}
	if json.Unmarshal(out, &envelope) != nil || !envelope.Success {
		t.Fatalf("legacy writer: %s", out)
	}
	if err := db.Raw(`SELECT reserved::text FROM stock WHERE id=?`, cell).Scan(&reserved).Error; err != nil || reserved != "7.0000" {
		t.Fatalf("expected unguarded writer to oversubscribe: %s %v", reserved, err)
	}
	t.Run("physical checkout creation", func(t *testing.T) { testPhysicalCreationRealManifest(t, db, org) })
	t.Run("common reservation race", func(t *testing.T) { testCommonReservationRealManifest(t, db) })
}

func testCommonReservationRealManifest(t *testing.T, db *gorm.DB) {
	org := uuid.New()
	product, variant, warehouse, cell := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	cart, session := uuid.NewString(), uuid.NewString()
	physicalCart, physicalSession := uuid.NewString(), uuid.NewString()
	for _, q := range []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO warehouses (id,organization_id,code,name,kind) VALUES (?,?,'RACE','Race','stock')`, []any{warehouse, org}},
		{`INSERT INTO stock (id,organization_id,product_id,variant_id,warehouse_id,quantity,reserved,outgoing_transit) VALUES (?,?,?,?,?,1,0,0)`, []any{cell, org, product, variant, warehouse}},
		{`INSERT INTO carts (id,organization_id,status,currency_code) VALUES (?,?,'active','MXN')`, []any{cart, org}},
		{`INSERT INTO carts (id,organization_id,status,currency_code) VALUES (?,?,'active','MXN')`, []any{physicalCart, org}},
	} {
		if err := db.Exec(q.sql, q.args...).Error; err != nil {
			t.Fatal(err)
		}
	}
	bus, _, _ := captureBus(t, "inventory.*")
	caps := []manifest.Capability{{Kind: "db:read", Target: "stock"}, {Kind: "db:read", Target: "stock_holds"}, {Kind: "db:read", Target: "warehouses"}, {Kind: "db:write", Target: "stock"}, {Kind: "db:write", Target: "stock_holds"}, {Kind: "db:write", Target: "checkout_sessions"}, {Kind: "db:write", Target: "carts"}}
	inv := testInvocation(db, bus, org, enforcerWithCaps("inventory", caps), nil)
	physical, _ := json.Marshal(map[string]any{"operation_key": "race-physical", "commerce_reservation_v1": map[string]any{"product_id": product, "variant_id": variant, "cell_id": cell}, "mutations": []any{
		map[string]any{"op": "create", "table": "checkout_sessions", "model": "CheckoutSession", "id": physicalSession, "data": map[string]any{"cart_id": physicalCart, "external_order_id": physicalSession, "sales_order_id": uuid.NewString(), "currency_code": "MXN", "order_payload": map[string]any{}, "payment_provider": "manual", "status": "pending", "total": 1, "physical_stock_required": true}},
		map[string]any{"op": "update", "table": "stock", "model": "Stock", "id": cell, "inc": map[string]any{"reserved": 1}},
		map[string]any{"op": "create", "table": "stock_holds", "model": "StockHold", "id": uuid.NewString(), "require_future": "expires_at", "data": map[string]any{"cart_id": physicalCart, "checkout_session_id": physicalSession, "product_id": product, "variant_id": variant, "physical_stock_cell_id": cell, "quantity": 1, "status": "active", "expires_at": "2099-01-01T00:00:00Z"}},
		map[string]any{"op": "update", "table": "carts", "model": "Cart", "id": physicalCart, "data": map[string]any{"status": "checked_out"}},
	}})
	logical, _ := json.Marshal(map[string]any{"operation_key": "race-logical", "commerce_reservation_v1": map[string]any{"product_id": product, "variant_id": variant}, "mutations": []any{
		map[string]any{"op": "create", "table": "checkout_sessions", "model": "CheckoutSession", "id": session, "data": map[string]any{"cart_id": cart, "external_order_id": session, "sales_order_id": uuid.NewString(), "currency_code": "MXN", "order_payload": map[string]any{}, "payment_provider": "manual", "status": "pending", "total": 1}},
		map[string]any{"op": "create", "table": "stock_holds", "model": "StockHold", "id": uuid.NewString(), "require_future": "expires_at", "data": map[string]any{"cart_id": cart, "checkout_session_id": session, "product_id": product, "variant_id": variant, "quantity": 1, "status": "active", "expires_at": "2099-01-01T00:00:00Z"}},
		map[string]any{"op": "update", "table": "carts", "model": "Cart", "id": cart, "data": map[string]any{"status": "checked_out"}},
	}})
	// Synchronize requests rather than relying on scheduling and prove exactly
	// one claimant receives the final unit, across unlike writer types.
	start := make(chan struct{})
	results := make(chan []byte, 2)
	for _, request := range [][]byte{physical, logical} {
		request := request
		go func() { <-start; results <- executeDataBatch(context.Background(), inv, request) }()
	}
	close(start)
	var winners int
	var winning []byte
	var winningReq []byte
	for i := 0; i < 2; i++ {
		select {
		case raw := <-results:
			e := unmarshalBatch(t, raw)
			if e.Success {
				winners++
				winning = raw
			} else if e.Error.Code != "condition_failed" && e.Error.Code != "reservation_unavailable" {
				t.Fatalf("unexpected reservation result: %s", raw)
			}
		case <-time.After(10 * time.Second):
			t.Fatal("reservation race timed out")
		}
	}
	if winners != 1 {
		t.Fatalf("expected one winner, got %d", winners)
	}
	var reserved string
	var holds, physicalHolds int64
	if err := db.Raw(`SELECT reserved::text FROM stock WHERE id=?`, cell).Scan(&reserved).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Raw(`SELECT count(*) FROM stock_holds WHERE organization_id=? AND product_id=? AND status='active' AND physical_stock_cell_id IS NULL`, org, product).Scan(&holds).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Raw(`SELECT count(*) FROM stock_holds WHERE organization_id=? AND product_id=? AND status='active' AND physical_stock_cell_id=?`, org, product, cell).Scan(&physicalHolds).Error; err != nil {
		t.Fatal(err)
	}
	if reserved == "1.0000" && holds == 0 && physicalHolds == 1 {
		winningReq = physical
	} else if reserved == "0.0000" && holds == 1 && physicalHolds == 0 {
		winningReq = logical
	} else {
		t.Fatalf("inconsistent winner: reserved=%s logical=%d physical=%d", reserved, holds, physicalHolds)
	}
	if replay := executeDataBatch(context.Background(), inv, winningReq); !bytes.Equal(winning, replay) {
		t.Fatalf("reservation replay: %s", replay)
	}
	denied := testInvocation(db, bus, org, multiWriteEnforcer("stock"), nil)
	if e := unmarshalBatch(t, executeDataBatch(context.Background(), denied, physical)); e.Success || e.Error.Code != "reservation_unavailable" {
		t.Fatalf("missing read grants: %+v", e)
	}
	// Force a contender to wait behind the protocol lock, then commit a
	// product-level logical hold before releasing it. The later decision must
	// use fresh READ COMMITTED state and count the nullable-variant hold.
	p2, v2, w2, c2, cart2, sess2 := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	for _, q := range []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO warehouses (id,organization_id,code,name,kind) VALUES (?,?,'RACE2','Race','stock')`, []any{w2, org}},
		{`INSERT INTO stock (id,organization_id,product_id,variant_id,warehouse_id,quantity,reserved,outgoing_transit) VALUES (?,?,?,?,?,1,0,0)`, []any{c2, org, p2, v2, w2}},
		{`INSERT INTO carts (id,organization_id,status,currency_code) VALUES (?,?,'active','MXN')`, []any{cart2, org}},
		{`INSERT INTO checkout_sessions (id,organization_id,cart_id,external_order_id,sales_order_id,currency_code,order_payload,payment_provider,status,total) VALUES (?,?,?,?,?,'MXN','{}','manual','pending',1)`, []any{sess2, org, cart2, sess2, uuid.NewString()}},
	} {
		if err := db.Exec(q.sql, q.args...).Error; err != nil {
			t.Fatal(err)
		}
	}
	blocker := db.Begin()
	if err := blocker.Exec(`SELECT pg_advisory_xact_lock(hashtextextended('commerce-reservation-v1:' || ?::text || ':' || ?::text,0))`, org, p2).Error; err != nil {
		blocker.Rollback()
		t.Fatal(err)
	}
	var pid int
	if err := blocker.Raw(`SELECT pg_backend_pid()`).Scan(&pid).Error; err != nil {
		blocker.Rollback()
		t.Fatal(err)
	}
	if err := blocker.Exec(`INSERT INTO stock_holds (id,organization_id,cart_id,checkout_session_id,product_id,variant_id,quantity,status,expires_at) VALUES (?,?,?,?,?,NULL,1,'active',clock_timestamp()+interval '1 hour')`, uuid.NewString(), org, cart2, sess2, p2).Error; err != nil {
		blocker.Rollback()
		t.Fatal(err)
	}
	req2, _ := json.Marshal(map[string]any{"commerce_reservation_v1": map[string]any{"product_id": p2, "variant_id": v2, "cell_id": c2}, "mutations": []any{map[string]any{"op": "update", "table": "stock", "model": "Stock", "id": c2, "inc": map[string]any{"reserved": 1}}}})
	done := make(chan []byte, 1)
	go func() { done <- executeDataBatch(context.Background(), inv, req2) }()
	blocked := false
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); {
		var n int64
		if err := db.Raw(`SELECT count(*) FROM pg_stat_activity WHERE wait_event_type='Lock' AND ?=ANY(pg_blocking_pids(pid))`, pid).Scan(&n).Error; err != nil {
			blocker.Rollback()
			t.Fatal(err)
		}
		if n > 0 {
			blocked = true
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !blocked {
		blocker.Rollback()
		t.Fatal("reservation did not wait for product lock")
	}
	if err := blocker.Commit().Error; err != nil {
		t.Fatal(err)
	}
	select {
	case raw := <-done:
		if e := unmarshalBatch(t, raw); e.Success || e.Error.Code != "condition_failed" {
			t.Fatalf("committed logical hold missed: %s", raw)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("waiting reservation did not finish")
	}
	if err := db.Raw(`SELECT reserved::text FROM stock WHERE id=?`, c2).Scan(&reserved).Error; err != nil || reserved != "0.0000" {
		t.Fatalf("partial stock mutation: %s %v", reserved, err)
	}
	// A sibling-variant hold may draw from a legacy product pool, so v1
	// conservatively counts it even if this variant has its own cell.
	if err := db.Exec(`UPDATE stock_holds SET variant_id=? WHERE organization_id=? AND product_id=?`, uuid.NewString(), org, p2).Error; err != nil {
		t.Fatal(err)
	}
	if e := unmarshalBatch(t, executeDataBatch(context.Background(), inv, req2)); e.Success || e.Error.Code != "condition_failed" {
		t.Fatalf("sibling hold ignored: %+v", e)
	}
	if err := db.Exec(`UPDATE stock_holds SET status='converted' WHERE organization_id=? AND product_id=?`, org, p2).Error; err != nil {
		t.Fatal(err)
	}
	if e := unmarshalBatch(t, executeDataBatch(context.Background(), inv, req2)); e.Success || e.Error.Code != "reservation_unavailable" {
		t.Fatalf("unverified order handoff accepted: %+v", e)
	}
	tx := db.Begin(&sql.TxOptions{Isolation: sql.LevelRepeatableRead})
	if tx.Error != nil {
		t.Fatal(tx.Error)
	}
	txInv := testInvocation(db, bus, org, enforcerWithCaps("inventory", caps), nil)
	txInv.tx = tx
	if e := unmarshalBatch(t, executeDataBatch(context.Background(), txInv, req2)); e.Success || e.Error.Code != "reservation_unavailable" {
		tx.Rollback()
		t.Fatalf("repeatable read accepted: %+v", e)
	}
	if err := tx.Rollback().Error; err != nil {
		t.Fatal(err)
	}
}

func testPhysicalCreationRealManifest(t *testing.T, db *gorm.DB, org uuid.UUID) {
	const warehouse = "50000000-0000-4000-8000-000000000001"
	const cell = "40000000-0000-4000-8000-000000000001"
	const cart = "82000000-0000-4000-8000-000000000001"
	for _, q := range []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO warehouses (id,organization_id,code,name,kind) VALUES (?,?,'W2','Checkout','stock')`, []any{warehouse, org}},
		{`INSERT INTO stock (id,organization_id,product_id,variant_id,warehouse_id,quantity,reserved,outgoing_transit) VALUES (?,?,'10000000-0000-4000-8000-000000000003','10000000-0000-4000-8000-000000000031',?,6,5,0)`, []any{cell, org, warehouse}},
		{`INSERT INTO carts (id,organization_id,status,currency_code) VALUES (?,?,'active','MXN')`, []any{cart, org}},
	} {
		if err := db.Exec(q.sql, q.args...).Error; err != nil {
			t.Fatal(err)
		}
	}
	store, err := idempotency.NewGormStore(db, idempotency.GormStoreOptions{CleanupInterval: -1})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	raw, err := os.ReadFile("testdata/physical_checkout_reservation_batch.json")
	if err != nil {
		t.Fatal(err)
	}
	raw = bytes.TrimSpace(raw)
	if got := fmt.Sprintf("%x", sha256.Sum256(raw)); got != "f2d57caa14570fe7d99dfe2989e52134f45b8802f8912dc977fdd35c6bc42004" {
		t.Fatalf("cart guarded wire hash: %s", got)
	}
	bus, _, _ := captureBus(t, "inventory.*")
	caps := []manifest.Capability{{Kind: "db:read", Target: "warehouses"}, {Kind: "db:read", Target: "stock"}, {Kind: "db:read", Target: "stock_holds"}, {Kind: "db:write", Target: "stock"}, {Kind: "db:write", Target: "carts"}, {Kind: "db:write", Target: "checkout_sessions"}, {Kind: "db:write", Target: "stock_holds"}}
	inv := testInvocation(db, bus, org, enforcerWithCaps("inventory", caps), nil)
	logicalID := uuid.NewString()
	if err := db.Exec(`INSERT INTO stock_holds (id,organization_id,cart_id,checkout_session_id,product_id,variant_id,quantity,status,expires_at) VALUES (?,?,?,?,?,?,1,'active',clock_timestamp()+interval '1 hour')`, logicalID, org, uuid.NewString(), uuid.NewString(), "10000000-0000-4000-8000-000000000003", "10000000-0000-4000-8000-000000000031").Error; err != nil {
		t.Fatal(err)
	}
	if rejected := executeDataBatch(context.Background(), inv, raw); unmarshalBatch(t, rejected).Success || unmarshalBatch(t, rejected).Error.Code != "condition_failed" {
		t.Fatalf("existing logical hold ignored: %s", rejected)
	}
	var created int64
	if err := db.Raw(`SELECT count(*) FROM checkout_sessions WHERE id='81000000-0000-4000-8000-000000000001'`).Scan(&created).Error; err != nil || created != 0 {
		t.Fatalf("partial session on rejection: %d %v", created, err)
	}
	if err := db.Exec(`DELETE FROM stock_holds WHERE id=? AND organization_id=?`, logicalID, org).Error; err != nil {
		t.Fatal(err)
	}
	first := executeDataBatch(context.Background(), inv, raw)
	if !unmarshalBatch(t, first).Success {
		t.Fatalf("physical creation on installed schema: %s", first)
	}
	second := executeDataBatch(context.Background(), inv, raw)
	if string(first) != string(second) {
		t.Fatalf("idempotent replay differs: %s %s", first, second)
	}
	// A marker plus a large enough counter does not prove ownership: a later
	// allocation must fail closed rather than assume the hold is backed.
	next, _ := json.Marshal(map[string]any{"commerce_reservation_v1": map[string]any{"product_id": "10000000-0000-4000-8000-000000000003", "variant_id": "10000000-0000-4000-8000-000000000031", "cell_id": cell}, "mutations": []any{map[string]any{"op": "update", "table": "stock", "model": "Stock", "id": cell, "inc": map[string]any{"reserved": 1}}}})
	if e := unmarshalBatch(t, executeDataBatch(context.Background(), inv, next)); e.Success || e.Error.Code != "reservation_unavailable" {
		t.Fatalf("live physical marker not refused: %+v", e)
	}
	var count int64
	if err := db.Raw(`SELECT count(*) FROM checkout_sessions s JOIN stock_holds h ON h.checkout_session_id=s.id JOIN stock st ON st.id=h.physical_stock_cell_id JOIN carts c ON c.id=s.cart_id WHERE s.organization_id=? AND s.physical_stock_required=true AND st.id=? AND st.reserved=6 AND c.status='checked_out'`, org, cell).Scan(&count).Error; err != nil || count != 1 {
		t.Fatalf("creation state: %d %v", count, err)
	}
}
