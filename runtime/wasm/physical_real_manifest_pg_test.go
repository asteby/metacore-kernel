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
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/asteby/metacore-kernel/bundle"
	"github.com/asteby/metacore-kernel/dynamic"
	"github.com/asteby/metacore-kernel/experimental/stockguard"
	"github.com/asteby/metacore-kernel/idempotency"
	"github.com/asteby/metacore-kernel/installer"
	"github.com/asteby/metacore-kernel/lifecycle"
	"github.com/asteby/metacore-kernel/manifest"
	v3 "github.com/asteby/metacore-kernel/manifest/v3"
	"github.com/asteby/metacore-kernel/routing"
	"github.com/asteby/metacore-kernel/security"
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
	var cartManifest, warehouseManifest manifest.Manifest
	for _, name := range []string{"products", "inventory", "warehouse", "storefront_cart", "storefront_api", "customers", "locations", "region_mx"} {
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
		if name == "warehouse" {
			warehouseManifest = b.Manifest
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
	for _, table := range []string{"carts", "cart_lines", "checkout_sessions", "stock_holds", "store_state"} {
		if err := actualCartCaps.CheckCapability("storefront_cart", "db:write", table); err != nil {
			t.Fatalf("cart logical table grant %s: %v", table, err)
		}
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
	t.Run("multi reservation race", func(t *testing.T) { testMultiReservationRealManifest(t, db) })
	t.Run("warehouse guarded reservation", func(t *testing.T) { testProtectedWarehouseReservation(t, db, warehouseManifest) })
	t.Run("warehouse actual allocation guest", func(t *testing.T) { testWarehouseAllocationGuest(t, db, root, warehouseManifest) })
	t.Run("warehouse versus cart actual guests", func(t *testing.T) { testWarehouseCartRace(t, db, root, warehouseManifest, cartManifest) })
	t.Run("legacy writer bypass evidence", func(t *testing.T) { testLegacyWriterBypass(t, db, warehouseManifest, cartManifest, false) })
	t.Run("real checkout guest logical first", func(t *testing.T) { testLogicalCheckoutGuest(t, db, root, cartManifest, false) })
	t.Run("real checkout guest physical first", func(t *testing.T) { testLogicalCheckoutGuest(t, db, root, cartManifest, true) })
	t.Run("legacy writer blocked by freeze", func(t *testing.T) { testLegacyWriterBypass(t, db, warehouseManifest, cartManifest, true) })
}

// Documents why the opt-in protocol is not an enforcement boundary. The old
// host's ordinary mutation waits for the row lock, then commits without ever
// checking the logical hold. This intentionally reproduces an unsafe state in
// a disposable database; remove or invert it once the DB boundary is enforced.
func testLegacyWriterBypass(t *testing.T, db *gorm.DB, wm, cm manifest.Manifest, frozen bool) {
	org := uuid.New()
	p, v, w, cell := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	if err := db.Exec(`INSERT INTO warehouses (id,organization_id,code,name,kind) VALUES (?,?,'LEG','Legacy test','stock')`, w, org).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec(`INSERT INTO stock (id,organization_id,product_id,variant_id,warehouse_id,quantity,reserved,outgoing_transit) VALUES (?,?,?,?,?,1,0,0)`, cell, org, p, v, w).Error; err != nil {
		t.Fatal(err)
	}
	var role string
	legacyDB := db
	if frozen {
		role = "sg_real_" + strings.ReplaceAll(uuid.NewString(), "-", "")[:12]
		password := uuid.NewString()
		if err := db.Exec("CREATE ROLE " + role + " LOGIN PASSWORD '" + password + "'").Error; err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { db.Exec("DROP OWNED BY " + role); db.Exec("DROP ROLE " + role) })
		if err := db.Exec("GRANT SELECT, INSERT, UPDATE, DELETE ON stock TO " + role).Error; err != nil {
			t.Fatal(err)
		}
		sqlDB, err := db.DB()
		if err != nil {
			t.Fatal(err)
		}
		pg, ok := db.Dialector.(*postgres.Dialector)
		if !ok {
			t.Fatal("PostgreSQL dialector required")
		}
		u, err := url.Parse(pg.Config.DSN)
		if err != nil {
			t.Fatal(err)
		}
		u.User = url.UserPassword(role, password)
		legacyDB, err = gorm.Open(postgres.Open(u.String()), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
		if err != nil {
			t.Fatal(err)
		}
		runtimeSQL, err := legacyDB.DB()
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { runtimeSQL.Close() })
		if err := stockguard.InstallFreezeBarrierForConnections(context.Background(), sqlDB, runtimeSQL, "public"); err != nil {
			t.Fatal(err)
		}
		if err := stockguard.FreezeStockProduct(context.Background(), sqlDB, "public", org.String(), p); err != nil {
			t.Fatal(err)
		}
	}
	bus, _, _ := captureBus(t, "no-events-match-this")
	ctx := context.Background()
	guarded := testInvocation(db, bus, org, enforcerWithCaps("storefront_cart", cm.Capabilities), nil)
	guarded.addonKey = "storefront_cart"
	tx := db.Begin()
	if tx.Error != nil {
		t.Fatal(tx.Error)
	}
	defer tx.Rollback()
	guarded.tx = tx
	hold := uuid.NewString()
	req, _ := json.Marshal(map[string]any{
		"commerce_reservation_v1": map[string]any{"product_id": p, "variant_id": v},
		"mutations":               []any{map[string]any{"op": "create", "table": "stock_holds", "model": "StockHold", "id": hold, "require_future": "expires_at", "data": map[string]any{"cart_id": uuid.NewString(), "checkout_session_id": uuid.NewString(), "product_id": p, "variant_id": v, "quantity": 1, "status": "active", "expires_at": "2099-01-01T00:00:00Z"}}},
	})
	if out := executeDataBatch(ctx, guarded, req); !unmarshalBatch(t, out).Success {
		t.Fatalf("guarded hold: %s", out)
	}
	var pid int
	if err := tx.Raw(`SELECT pg_backend_pid()`).Scan(&pid).Error; err != nil {
		t.Fatal(err)
	}
	legacy := testInvocation(legacyDB, bus, org, enforcerWithCaps("warehouse", wm.Capabilities), nil)
	legacy.addonKey = "warehouse"
	if frozen {
		writer := legacyDB.Begin()
		if writer.Error != nil {
			t.Fatal(writer.Error)
		}
		defer writer.Rollback()
		legacy.tx = writer
	}
	mutation, _ := json.Marshal(map[string]any{"op": "update", "table": "stock", "model": "Stock", "id": cell, "inc": map[string]any{"reserved": 1}})
	done := make(chan []byte, 1)
	go func() { done <- executeDataMutate(ctx, legacy, mutation) }()
	waiting := false
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); {
		var n int64
		if db.Raw(`SELECT count(*) FROM pg_stat_activity WHERE wait_event_type='Lock' AND ?=ANY(pg_blocking_pids(pid))`, pid).Scan(&n).Error == nil && n > 0 {
			waiting = true
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !waiting {
		t.Fatal("legacy mutation did not wait for the guarded row")
	}
	if err := tx.Commit().Error; err != nil {
		t.Fatal(err)
	}
	select {
	case out := <-done:
		var result struct {
			Success bool `json:"success"`
		}
		if json.Unmarshal(out, &result) != nil || result.Success == frozen {
			t.Fatalf("unexpected legacy mutation outcome (frozen=%v): %s", frozen, out)
		}
		if frozen && !bytes.Contains(out, []byte("stock product frozen")) {
			t.Fatalf("legacy mutation failed for a reason other than the freeze: %s", out)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("legacy mutation timed out")
	}
	var holds int64
	var reserved string
	if err := db.Raw(`SELECT count(*) FROM stock_holds WHERE organization_id=? AND id=? AND status='active'`, org, hold).Scan(&holds).Error; err != nil {
		t.Fatal(err)
	}
	want := "1.0000"
	if frozen {
		want = "0.0000"
	}
	if err := db.Raw(`SELECT reserved::text FROM stock WHERE organization_id=? AND id=?`, org, cell).Scan(&reserved).Error; err != nil || holds != 1 || reserved != want {
		t.Fatalf("expected competing claims on one unit: holds=%d reserved=%s err=%v", holds, reserved, err)
	}
}

// Both contestants are their actual WASM entry points with the installed
// manifests and permissions. The lock is held to force both orders of arrival.
func testWarehouseCartRace(t *testing.T, db *gorm.DB, root string, wm, cm manifest.Manifest) {
	build := func(pkg string) []byte {
		path := filepath.Join(t.TempDir(), pkg+".wasm")
		cmd := exec.Command("go", "build", "-buildmode=c-shared", "-trimpath", "-o", path, ".")
		cmd.Dir = filepath.Join(root, "packages", pkg, "backend", "wasm")
		for _, e := range os.Environ() {
			if !strings.HasPrefix(e, "GOOS=") && !strings.HasPrefix(e, "GOARCH=") && !strings.HasPrefix(e, "GOWORK=") {
				cmd.Env = append(cmd.Env, e)
			}
		}
		cmd.Env = append(cmd.Env, "GOOS=wasip1", "GOARCH=wasm", "GOWORK=off")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("build %s: %v %s", pkg, err, out)
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	whBytes, cartBytes := build("warehouse"), build("storefront_cart")
	store, err := idempotency.NewGormStore(db, idempotency.GormStoreOptions{CleanupInterval: -1})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	ctx := context.Background()
	bus, _, _ := captureBus(t, "no-events-match-this")
	newHost := func(key string, m manifest.Manifest, wasm []byte) *Host {
		h, err := NewHost(ctx, security.Compile(key, m.Capabilities), nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { h.Close(ctx) })
		h.WithDurableEmits(false).WithBus(bus).WithDB(db).WithEnforcer(enforcerWithCaps(key, m.Capabilities))
		if key == "warehouse" {
			h.WithRoutingTable(func(context.Context, uuid.UUID) (*routing.Table, error) {
				return routing.Build([]routing.Contribution{{AddonKey: "warehouse", Routes: wm.Routes}}, func(string) bool { return true }), nil
			})
		}
		if m.Backend == nil {
			t.Fatalf("%s backend missing", key)
		}
		if err := h.Load(ctx, key, wasm, m.Backend); err != nil {
			t.Fatal(err)
		}
		return h
	}
	whHost, cartHost := newHost("warehouse", wm, whBytes), newHost("storefront_cart", cm, cartBytes)
	for _, warehouseFirst := range []bool{false, true} {
		t.Run(fmt.Sprintf("warehouse_first_%t", warehouseFirst), func(t *testing.T) {
			org := uuid.New()
			p, v, w, cell, pickup, cart, line := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
			for _, q := range []struct {
				sql  string
				args []any
			}{
				{`INSERT INTO products (id,organization_id,name,sku,unit_price,track_inventory,is_active,published) VALUES (?,?,'Race','RACE',10,true,true,true)`, []any{p, org}},
				{`INSERT INTO product_variants (id,organization_id,product_id,name,sku,is_active) VALUES (?,?,?,'Variant','RACE-V',true)`, []any{v, org, p}},
				{`INSERT INTO warehouses (id,organization_id,code,name,kind) VALUES (?,?,'RACE','Warehouse','stock')`, []any{w, org}},
				{`INSERT INTO stock (id,organization_id,product_id,variant_id,warehouse_id,quantity,reserved,outgoing_transit) VALUES (?,?,?,?,?,6,5,0)`, []any{cell, org, p, v, w}},
				{`INSERT INTO storefront_settings (id,organization_id,name,currency_code,stock_policy) VALUES (?,?, 'Shop','MXN','enforce')`, []any{uuid.NewString(), org}},
				{`INSERT INTO storefront_pickup_points (id,organization_id,name,warehouse_id,is_active) VALUES (?,?,'Pickup',?,true)`, []any{pickup, org, w}},
				{`INSERT INTO store_state (id,organization_id,store_open) VALUES (?,?,true)`, []any{uuid.NewString(), org}},
				{`INSERT INTO carts (id,organization_id,currency_code,status,buyer_email,delivery_method,delivery_branch_id) VALUES (?,?,'MXN','active','a@example.com','pickup',?)`, []any{cart, org, pickup}},
				{`INSERT INTO cart_lines (id,organization_id,cart_id,product_id,variant_id,quantity,sku,title) VALUES (?,?,?,?,?,1,'RACE-V','Race')`, []any{uuid.NewString(), org, cart, p, v}},
			} {
				if err := db.Exec(q.sql, q.args...).Error; err != nil {
					t.Fatal(err)
				}
			}
			event, _ := json.Marshal(map[string]any{"event": "customers.SalesOrderItem.created", "id": line, "after": map[string]any{"id": line, "product_id": p, "variant_id": v, "product_type": "storable", "quantity": 1}})
			req, _ := json.Marshal(map[string]any{"addon": "storefront_cart", "route": "cart_checkout", "method": "POST", "params": map[string]string{"id": cart}, "body": map[string]any{"payment_method": "manual", "return_url": "https://tienda.mx/gracias"}, "org": org.String()})
			blocker := db.Begin()
			if err := blocker.Exec(`SELECT pg_advisory_xact_lock(hashtextextended('commerce-reservation-v1:' || ?::text || ':' || ?::text,0))`, org, p).Error; err != nil {
				blocker.Rollback()
				t.Fatal(err)
			}
			var pid int
			if err := blocker.Raw(`SELECT pg_backend_pid()`).Scan(&pid).Error; err != nil {
				blocker.Rollback()
				t.Fatal(err)
			}
			type answer struct {
				raw []byte
				err error
			}
			whDone, cartDone := make(chan answer, 1), make(chan answer, 1)
			startWH := func() {
				go func() {
					raw, e := whHost.InvokeFor(ctx, org, uuid.New(), "warehouse", "on_sale_allocate", event, map[string]string{"warehouse_reservation_barrier_v1": "true", "stock_deduct_on": "pick"})
					whDone <- answer{raw, e}
				}()
			}
			startCart := func() {
				go func() {
					raw, e := cartHost.InvokeFor(ctx, org, uuid.New(), "storefront_cart", "cart_checkout", req, map[string]string{"logical_reservation_barrier_v1": "true", "payment_methods": "manual"})
					cartDone <- answer{raw, e}
				}()
			}
			wait := func(target int64) bool {
				for deadline := time.Now().Add(7 * time.Second); time.Now().Before(deadline); {
					var n int64
					if db.Raw(`SELECT count(*) FROM pg_stat_activity WHERE wait_event_type='Lock' AND ?=ANY(pg_blocking_pids(pid))`, pid).Scan(&n).Error == nil && n >= target {
						return true
					}
					time.Sleep(10 * time.Millisecond)
				}
				return false
			}
			if warehouseFirst {
				startWH()
			} else {
				startCart()
			}
			if !wait(1) {
				blocker.Rollback()
				select {
				case r := <-whDone:
					t.Fatalf("warehouse did not wait: %s %v", r.raw, r.err)
				case r := <-cartDone:
					t.Fatalf("cart did not wait: %s %v", r.raw, r.err)
				default:
					t.Fatal("first guest did not reach barrier")
				}
			}
			if warehouseFirst {
				startCart()
			} else {
				startWH()
			}
			if !wait(2) {
				blocker.Rollback()
				select {
				case r := <-whDone:
					t.Fatalf("warehouse did not wait: %s %v", r.raw, r.err)
				case r := <-cartDone:
					t.Fatalf("cart did not wait: %s %v", r.raw, r.err)
				default:
					t.Fatal("second guest did not reach barrier")
				}
			}
			if err := blocker.Commit().Error; err != nil {
				t.Fatal(err)
			}
			var wr, cr answer
			select {
			case wr = <-whDone:
			case <-time.After(12 * time.Second):
				t.Fatal("warehouse timeout")
			}
			select {
			case cr = <-cartDone:
			case <-time.After(12 * time.Second):
				t.Fatal("cart timeout")
			}
			if wr.err != nil || cr.err != nil {
				t.Fatalf("guest errors: %v %v", wr.err, cr.err)
			}
			var we struct {
				Success bool `json:"success"`
			}
			var ce struct {
				Status int `json:"status"`
			}
			if json.Unmarshal(wr.raw, &we) != nil || json.Unmarshal(cr.raw, &ce) != nil {
				t.Fatalf("invalid responses: %s %s", wr.raw, cr.raw)
			}
			var holds, reservations int64
			if err := db.Raw(`SELECT count(*) FROM stock_holds WHERE organization_id=? AND cart_id=? AND status='active'`, org, cart).Scan(&holds).Error; err != nil {
				t.Fatal(err)
			}
			if err := db.Raw(`SELECT count(*) FROM stock_reservations WHERE organization_id=? AND product_id=? AND status='reserved'`, org, p).Scan(&reservations).Error; err != nil {
				t.Fatal(err)
			}
			if !warehouseFirst && ce.Status == 201 && !we.Success && holds == 1 && reservations == 0 {
				return
			}
			if warehouseFirst && ce.Status == 503 && we.Success && holds == 0 && reservations == 1 {
				return
			}
			t.Fatalf("actual guest race: warehouse=%s cart=%s holds=%d reservations=%d", wr.raw, cr.raw, holds, reservations)
		})
	}
}

func testWarehouseAllocationGuest(t *testing.T, db *gorm.DB, root string, wm manifest.Manifest) {
	path := filepath.Join(t.TempDir(), "warehouse.wasm")
	cmd := exec.Command("go", "build", "-buildmode=c-shared", "-trimpath", "-o", path, ".")
	cmd.Dir = filepath.Join(root, "packages", "warehouse", "backend", "wasm")
	for _, e := range os.Environ() {
		if !strings.HasPrefix(e, "GOOS=") && !strings.HasPrefix(e, "GOARCH=") && !strings.HasPrefix(e, "GOWORK=") {
			cmd.Env = append(cmd.Env, e)
		}
	}
	cmd.Env = append(cmd.Env, "GOOS=wasip1", "GOARCH=wasm", "GOWORK=off")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build warehouse guest: %v %s", err, out)
	}
	wasm, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	org := uuid.New()
	p, v, w, cell, line := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	for _, q := range []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO warehouses (id,organization_id,code,name,kind) VALUES (?,?,'WHG','Warehouse','stock')`, []any{w, org}},
		{`INSERT INTO stock (id,organization_id,product_id,variant_id,warehouse_id,quantity,reserved,outgoing_transit) VALUES (?,?,?,?,?,6,5,0)`, []any{cell, org, p, v, w}},
		{`INSERT INTO stock_holds (id,organization_id,cart_id,checkout_session_id,product_id,variant_id,quantity,status,expires_at) VALUES (?,?,?,?,?,?,1,'active',clock_timestamp()+interval '1 hour')`, []any{uuid.NewString(), org, uuid.NewString(), uuid.NewString(), p, v}},
	} {
		if err := db.Exec(q.sql, q.args...).Error; err != nil {
			t.Fatal(err)
		}
	}
	ctx := context.Background()
	bus, _, _ := captureBus(t, "warehouse.StockReservation.created")
	host, err := NewHost(ctx, security.Compile("warehouse", wm.Capabilities), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { host.Close(ctx) })
	host.WithDurableEmits(false).WithBus(bus).WithDB(db).WithEnforcer(enforcerWithCaps("warehouse", wm.Capabilities))
	host.WithRoutingTable(func(context.Context, uuid.UUID) (*routing.Table, error) {
		return routing.Build([]routing.Contribution{{AddonKey: "warehouse", Routes: wm.Routes}}, func(string) bool { return true }), nil
	})
	if wm.Backend == nil {
		t.Fatal("warehouse manifest backend missing")
	}
	if err := host.Load(ctx, "warehouse", wasm, wm.Backend); err != nil {
		t.Fatal(err)
	}
	event, _ := json.Marshal(map[string]any{"event": "customers.SalesOrderItem.created", "id": line, "after": map[string]any{"id": line, "product_id": p, "variant_id": v, "product_type": "storable", "quantity": 1}})
	settings := map[string]string{"warehouse_reservation_barrier_v1": "true", "stock_deduct_on": "pick"}
	call := func() []byte {
		out, err := host.InvokeFor(ctx, org, uuid.New(), "warehouse", "on_sale_allocate", event, settings)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	first := call()
	var e struct {
		Success bool `json:"success"`
		Data    struct {
			Skipped string `json:"skipped"`
		} `json:"data"`
	}
	if json.Unmarshal(first, &e) != nil || e.Success {
		t.Fatalf("warehouse ignored active logical hold: %s", first)
	}
	var n int64
	if err := db.Raw(`SELECT count(*) FROM stock_reservations WHERE organization_id=? AND product_id=?`, org, p).Scan(&n).Error; err != nil || n != 0 {
		t.Fatalf("partial warehouse reservation: %d %v", n, err)
	}
	if err := db.Exec(`UPDATE stock_holds SET status='released' WHERE organization_id=? AND product_id=?`, org, p).Error; err != nil {
		t.Fatal(err)
	}
	second := call()
	e.Success = false
	if json.Unmarshal(second, &e) != nil || !e.Success || e.Data.Skipped != "" {
		t.Fatalf("warehouse allocation: %s", second)
	}
	if err := db.Raw(`SELECT count(*) FROM stock_reservations WHERE organization_id=? AND product_id=? AND variant_id=? AND status='reserved'`, org, p, v).Scan(&n).Error; err != nil || n != 1 {
		t.Fatalf("warehouse reservation: %d %v", n, err)
	}
	var reserved string
	if err := db.Raw(`SELECT reserved::text FROM stock WHERE id=?`, cell).Scan(&reserved).Error; err != nil || reserved != "6.0000" {
		t.Fatalf("warehouse stock: %s %v", reserved, err)
	}
	var reservation struct{ ID string }
	if err := db.Raw(`SELECT id FROM stock_reservations WHERE organization_id=? AND product_id=?`, org, p).Scan(&reservation).Error; err != nil || reservation.ID == "" {
		t.Fatalf("reservation identity: %+v %v", reservation, err)
	}
	otherWH, otherCell := uuid.NewString(), uuid.NewString()
	if err := db.Exec(`INSERT INTO warehouses (id,organization_id,code,name,kind) VALUES (?,?,'WHG2','Other','stock')`, otherWH, org).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec(`INSERT INTO stock (id,organization_id,product_id,variant_id,warehouse_id,quantity,reserved,outgoing_transit) VALUES (?,?,?,?,?,6,0,0)`, otherCell, org, p, v, otherWH).Error; err != nil {
		t.Fatal(err)
	}
	invoke := func(export string, payload map[string]any, want bool) {
		t.Helper()
		wire, _ := json.Marshal(payload)
		out, err := host.InvokeFor(ctx, org, uuid.New(), "warehouse", export, wire, settings)
		var envelope struct {
			Success bool `json:"success"`
		}
		if err != nil || json.Unmarshal(out, &envelope) != nil || envelope.Success != want {
			t.Fatalf("%s: %s %v", export, out, err)
		}
	}
	invoke("handle_StockReservation_set_warehouse", map[string]any{"id": reservation.ID, "payload": map[string]any{"warehouse_id": w}}, true)
	invoke("handle_StockReservation_set_warehouse", map[string]any{"id": reservation.ID, "payload": map[string]any{"warehouse_id": otherWH}}, false)
	orderID := uuid.NewString()
	invoke("handle_WarehouseOrder_dispatch", map[string]any{"id": orderID, "payload": map[string]any{"pick": false, "lines": []any{map[string]any{"id": reservation.ID, "warehouse_id": otherWH}}}}, false)
	invoke("handle_WarehouseOrder_dispatch", map[string]any{"id": orderID, "payload": map[string]any{"pick": true}}, false)
	invoke("handle_StockReservation_pick", map[string]any{"id": reservation.ID}, false)
	var state struct{ WarehouseID, Status, OldReserved, NewReserved, OldQuantity string }
	if err := db.Raw(`SELECT r.warehouse_id, r.status, s.reserved::text old_reserved, d.reserved::text new_reserved, s.quantity::text old_quantity FROM stock_reservations r JOIN stock s ON s.id=? JOIN stock d ON d.id=? WHERE r.id=?`, cell, otherCell, reservation.ID).Scan(&state).Error; err != nil || state.WarehouseID != w || state.Status != "reserved" || state.OldReserved != "6.0000" || state.NewReserved != "0.0000" || state.OldQuantity != "6.0000" {
		t.Fatalf("protected reassignment or dispatch changed state: %+v %v", state, err)
	}
}

// The wire is produced by warehouse's actual protected reserveBatch builder;
// permissions and tables come from the installed warehouse/cart manifests.
func testProtectedWarehouseReservation(t *testing.T, db *gorm.DB, wm manifest.Manifest) {
	const p = "10000000-0000-4000-8000-000000000003"
	const v = "10000000-0000-4000-8000-000000000031"
	const w = "50000000-0000-4000-8000-000000000001"
	const cell = "40000000-0000-4000-8000-000000000001"
	const reservation = "90000000-0000-4000-8000-000000000001"
	raw, err := os.ReadFile("testdata/warehouse_protected_reservation_batch.json")
	if err != nil {
		t.Fatal(err)
	}
	raw = bytes.TrimSpace(raw)
	if got := fmt.Sprintf("%x", sha256.Sum256(raw)); got != "76738fd71e59f24132766d990567c47804d8d285a9c8a55d9d668f37920b5795" {
		t.Fatalf("warehouse wire hash: %s", got)
	}
	org := uuid.New()
	for _, q := range []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO warehouses (id,organization_id,code,name,kind) VALUES (?,?,'WR','Warehouse','stock')`, []any{w, org}},
		{`INSERT INTO stock (id,organization_id,product_id,variant_id,warehouse_id,quantity,reserved,outgoing_transit) VALUES (?,?,?,?,?,6,5,0)`, []any{cell, org, p, v, w}},
		{`INSERT INTO stock_holds (id,organization_id,cart_id,checkout_session_id,product_id,variant_id,quantity,status,expires_at) VALUES (?,?,?,?,?,?,1,'active',clock_timestamp()+interval '1 hour')`, []any{uuid.NewString(), org, uuid.NewString(), uuid.NewString(), p, v}},
	} {
		if err := db.Exec(q.sql, q.args...).Error; err != nil {
			t.Fatal(err)
		}
	}
	bus, _, _ := captureBus(t, "warehouse.*")
	inv := testInvocation(db, bus, org, enforcerWithCaps("warehouse", wm.Capabilities), nil)
	inv.addonKey = "warehouse"
	if out := executeDataBatch(context.Background(), inv, raw); unmarshalBatch(t, out).Success || unmarshalBatch(t, out).Error.Code != "condition_failed" {
		t.Fatalf("warehouse ignored logical hold: %s", out)
	}
	var count int64
	var reserved string
	if err := db.Raw(`SELECT count(*) FROM stock_reservations WHERE id=?`, reservation).Scan(&count).Error; err != nil || count != 0 {
		t.Fatalf("partial reservation: %d %v", count, err)
	}
	if err := db.Exec(`UPDATE stock_holds SET status='released' WHERE organization_id=? AND product_id=?`, org, p).Error; err != nil {
		t.Fatal(err)
	}
	otherWarehouse := uuid.NewString()
	if err := db.Exec(`INSERT INTO warehouses (id,organization_id,code,name,kind) VALUES (?,?,'WR2','Other','stock')`, otherWarehouse, org).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec(`UPDATE stock SET warehouse_id=? WHERE id=?`, otherWarehouse, cell).Error; err != nil {
		t.Fatal(err)
	}
	if out := executeDataBatch(context.Background(), inv, raw); unmarshalBatch(t, out).Success || unmarshalBatch(t, out).Error.Code != "condition_failed" {
		t.Fatalf("stale warehouse accepted: %s", out)
	}
	if err := db.Raw(`SELECT count(*) FROM stock_reservations WHERE id=?`, reservation).Scan(&count).Error; err != nil || count != 0 {
		t.Fatalf("stale warehouse left reservation: %d %v", count, err)
	}
	if err := db.Exec(`UPDATE stock SET warehouse_id=? WHERE id=?`, w, cell).Error; err != nil {
		t.Fatal(err)
	}
	if out := executeDataBatch(context.Background(), inv, raw); !unmarshalBatch(t, out).Success {
		t.Fatalf("protected warehouse creation: %s", out)
	}
	if out := executeDataBatch(context.Background(), inv, raw); unmarshalBatch(t, out).Success {
		t.Fatalf("duplicate reservation unexpectedly succeeded: %s", out)
	}
	if err := db.Raw(`SELECT reserved::text FROM stock WHERE id=?`, cell).Scan(&reserved).Error; err != nil || reserved != "6.0000" {
		t.Fatalf("stock count: %s %v", reserved, err)
	}
	if err := db.Raw(`SELECT count(*) FROM stock_reservations WHERE id=? AND organization_id=?`, reservation, org).Scan(&count).Error; err != nil || count != 1 {
		t.Fatalf("reservation count: %d %v", count, err)
	}
}

func testMultiReservationRealManifest(t *testing.T, db *gorm.DB) {
	org := uuid.New()
	p1, p2, v1, v2, warehouse := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	if err := db.Exec(`INSERT INTO warehouses (id,organization_id,code,name,kind) VALUES (?,?,'MULTIRACE','Race','stock')`, warehouse, org).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec(`INSERT INTO stock (id,organization_id,product_id,variant_id,warehouse_id,quantity,reserved,outgoing_transit) VALUES (?,?,?,?,?,1,0,0),(?,?,?,?,?,1,0,0)`, uuid.NewString(), org, p1, v1, warehouse, uuid.NewString(), org, p2, v2, warehouse).Error; err != nil {
		t.Fatal(err)
	}
	store, err := idempotency.NewGormStore(db, idempotency.GormStoreOptions{CleanupInterval: -1})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	bus, _, _ := captureBus(t, "inventory.*")
	caps := []manifest.Capability{{Kind: "db:read", Target: "stock"}, {Kind: "db:read", Target: "stock_holds"}, {Kind: "db:read", Target: "warehouses"}, {Kind: "db:write", Target: "stock_holds"}, {Kind: "db:write", Target: "checkout_sessions"}, {Kind: "db:write", Target: "carts"}}
	inv := testInvocation(db, bus, org, enforcerWithCaps("inventory", caps), nil)
	build := func(reverse bool) ([]byte, string) {
		cart, session := uuid.NewString(), uuid.NewString()
		if err := db.Exec(`INSERT INTO carts (id,organization_id,status,currency_code) VALUES (?,?,'active','MXN')`, cart, org).Error; err != nil {
			t.Fatal(err)
		}
		pairs := [][2]string{{p1, v1}, {p2, v2}}
		if reverse {
			pairs[0], pairs[1] = pairs[1], pairs[0]
		}
		muts := []any{map[string]any{"op": "create", "table": "checkout_sessions", "model": "CheckoutSession", "id": session, "data": map[string]any{"cart_id": cart, "external_order_id": session, "sales_order_id": uuid.NewString(), "currency_code": "MXN", "order_payload": map[string]any{}, "payment_provider": "manual", "status": "pending", "total": 1}}}
		var guards []any
		for _, pair := range pairs {
			id := uuid.NewString()
			guards = append(guards, map[string]any{"product_id": pair[0], "variant_id": pair[1], "hold_id": id})
			muts = append(muts, map[string]any{"op": "create", "table": "stock_holds", "model": "StockHold", "id": id, "require_future": "expires_at", "data": map[string]any{"cart_id": cart, "checkout_session_id": session, "product_id": pair[0], "variant_id": pair[1], "quantity": 1, "status": "active", "expires_at": "2099-01-01T00:00:00Z"}})
		}
		muts = append(muts, map[string]any{"op": "update", "table": "carts", "model": "Cart", "id": cart, "data": map[string]any{"status": "checked_out"}})
		raw, _ := json.Marshal(map[string]any{"operation_key": "multi:" + session, "commerce_reservations_v2": guards, "mutations": muts})
		return raw, cart
	}
	a, cartA := build(false)
	b, cartB := build(true)
	start := make(chan struct{})
	done := make(chan []byte, 2)
	for _, req := range [][]byte{a, b} {
		req := req
		go func() { <-start; done <- executeDataBatch(context.Background(), inv, req) }()
	}
	close(start)
	winners := 0
	var winner []byte
	for i := 0; i < 2; i++ {
		select {
		case raw := <-done:
			e := unmarshalBatch(t, raw)
			if e.Success {
				winners++
				winner = raw
			} else if e.Error.Code != "condition_failed" {
				t.Fatalf("multi race: %s", raw)
			}
		case <-time.After(12 * time.Second):
			t.Fatal("multi reservation race deadlocked")
		}
	}
	if winners != 1 {
		t.Fatalf("multi winners=%d", winners)
	}
	var ca, cb int64
	if err := db.Raw(`SELECT count(*) FROM stock_holds WHERE organization_id=? AND cart_id=? AND status='active'`, org, cartA).Scan(&ca).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Raw(`SELECT count(*) FROM stock_holds WHERE organization_id=? AND cart_id=? AND status='active'`, org, cartB).Scan(&cb).Error; err != nil {
		t.Fatal(err)
	}
	var wonReq []byte
	if ca == 2 && cb == 0 {
		wonReq = a
	} else if ca == 0 && cb == 2 {
		wonReq = b
	} else {
		t.Fatalf("partial multi holds: %d %d", ca, cb)
	}
	if again := executeDataBatch(context.Background(), inv, wonReq); !bytes.Equal(winner, again) {
		t.Fatalf("multi replay differs: %s", again)
	}
	// Two holds for the same variant must be summed before either is written.
	p3, v3, c3, s3 := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	if err := db.Exec(`INSERT INTO stock (id,organization_id,product_id,variant_id,warehouse_id,quantity,reserved,outgoing_transit) VALUES (?,?,?,?,?,1,0,0)`, uuid.NewString(), org, p3, v3, warehouse).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec(`INSERT INTO carts (id,organization_id,status,currency_code) VALUES (?,?,'active','MXN')`, c3, org).Error; err != nil {
		t.Fatal(err)
	}
	var guards []any
	muts := []any{map[string]any{"op": "create", "table": "checkout_sessions", "model": "CheckoutSession", "id": s3, "data": map[string]any{"cart_id": c3, "external_order_id": s3, "sales_order_id": uuid.NewString(), "currency_code": "MXN", "order_payload": map[string]any{}, "payment_provider": "manual", "status": "pending", "total": 1}}}
	for i := 0; i < 2; i++ {
		h := uuid.NewString()
		guards = append(guards, map[string]any{"product_id": p3, "variant_id": v3, "hold_id": h})
		muts = append(muts, map[string]any{"op": "create", "table": "stock_holds", "model": "StockHold", "id": h, "require_future": "expires_at", "data": map[string]any{"cart_id": c3, "checkout_session_id": s3, "product_id": p3, "variant_id": v3, "quantity": 1, "status": "active", "expires_at": "2099-01-01T00:00:00Z"}})
	}
	request, _ := json.Marshal(map[string]any{"commerce_reservations_v2": guards, "mutations": muts})
	if e := unmarshalBatch(t, executeDataBatch(context.Background(), inv, request)); e.Success || e.Error.Code != "condition_failed" {
		t.Fatalf("same-variant capacity not aggregated: %+v", e)
	}
	var count int64
	if err := db.Raw(`SELECT count(*) FROM checkout_sessions WHERE organization_id=? AND cart_id=?`, org, c3).Scan(&count).Error; err != nil || count != 0 {
		t.Fatalf("partial summed checkout: %d %v", count, err)
	}
}

// Compiles and invokes the actual guest route on tables installed from the
// source manifests. No fake cart host or reconstructed logical wire is used.
func testLogicalCheckoutGuest(t *testing.T, db *gorm.DB, root string, cartManifest manifest.Manifest, physicalFirst bool) {
	path := filepath.Join(t.TempDir(), "storefront_cart.wasm")
	cmd := exec.Command("go", "build", "-buildmode=c-shared", "-trimpath", "-o", path, ".")
	cmd.Dir = filepath.Join(root, "packages", "storefront_cart", "backend", "wasm")
	for _, e := range os.Environ() {
		if !strings.HasPrefix(e, "GOOS=") && !strings.HasPrefix(e, "GOARCH=") && !strings.HasPrefix(e, "GOWORK=") {
			cmd.Env = append(cmd.Env, e)
		}
	}
	cmd.Env = append(cmd.Env, "GOOS=wasip1", "GOARCH=wasm", "GOWORK=off")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build actual guest: %v %s", err, out)
	}
	guestBytes, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	org := uuid.New()
	product, variant, warehouse, cell, pickup, cart := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	physicalCart, physicalSession := uuid.NewString(), uuid.NewString()
	for _, q := range []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO products (id,organization_id,name,sku,unit_price,track_inventory,is_active,published) VALUES (?,?,'Real product','REAL',10,true,true,true)`, []any{product, org}},
		{`INSERT INTO product_variants (id,organization_id,product_id,name,sku,is_active) VALUES (?,?,?,'Variant','REAL-V',true)`, []any{variant, org, product}},
		{`INSERT INTO warehouses (id,organization_id,code,name,kind) VALUES (?,?,'E2E','Warehouse','stock')`, []any{warehouse, org}},
		{`INSERT INTO stock (id,organization_id,product_id,variant_id,warehouse_id,quantity,reserved,outgoing_transit) VALUES (?,?,?,?,?,6,5,0)`, []any{cell, org, product, variant, warehouse}},
		{`INSERT INTO storefront_settings (id,organization_id,name,currency_code,stock_policy) VALUES (?,?, 'Shop','MXN','enforce')`, []any{uuid.NewString(), org}},
		{`INSERT INTO storefront_pickup_points (id,organization_id,name,warehouse_id,is_active) VALUES (?,?,'Pickup',?,true)`, []any{pickup, org, warehouse}},
		{`INSERT INTO store_state (id,organization_id,store_open) VALUES (?,?,true)`, []any{uuid.NewString(), org}},
		{`INSERT INTO carts (id,organization_id,currency_code,status,buyer_email,delivery_method,delivery_branch_id) VALUES (?,?,'MXN','active','a@example.com','pickup',?)`, []any{cart, org, pickup}},
		{`INSERT INTO carts (id,organization_id,currency_code,status) VALUES (?,?,'MXN','active')`, []any{physicalCart, org}},
		{`INSERT INTO cart_lines (id,organization_id,cart_id,product_id,variant_id,quantity,sku,title) VALUES (?,?,?,?,?,1,'REAL-V','Real product')`, []any{uuid.NewString(), org, cart, product, variant}},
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
	ctx := context.Background()
	bus, _, _ := captureBus(t, "storefront_cart.StockHold.created")
	host, err := NewHost(ctx, security.Compile("storefront_cart", cartManifest.Capabilities), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { host.Close(ctx) })
	host.WithDurableEmits(false).WithBus(bus).WithDB(db).WithEnforcer(enforcerWithCaps("storefront_cart", cartManifest.Capabilities))
	if cartManifest.Backend == nil {
		t.Fatal("manifest has no backend")
	}
	if err := host.Load(ctx, "storefront_cart", guestBytes, cartManifest.Backend); err != nil {
		t.Fatal(err)
	}
	if !physicalFirst {
		// Ordinary product without a variant retains the default checkout path.
		normalProduct, normalCell, normalCart := uuid.NewString(), uuid.NewString(), uuid.NewString()
		for _, q := range []struct {
			sql  string
			args []any
		}{
			{`INSERT INTO products (id,organization_id,name,sku,unit_price,track_inventory,is_active,published) VALUES (?,?,'Normal product','NORMAL',10,true,true,true)`, []any{normalProduct, org}},
			{`INSERT INTO stock (id,organization_id,product_id,warehouse_id,quantity,reserved,outgoing_transit) VALUES (?,?,?,?,1,0,0)`, []any{normalCell, org, normalProduct, warehouse}},
			{`INSERT INTO carts (id,organization_id,currency_code,status,buyer_email,delivery_method,delivery_branch_id) VALUES (?,?,'MXN','active','a@example.com','pickup',?)`, []any{normalCart, org, pickup}},
			{`INSERT INTO cart_lines (id,organization_id,cart_id,product_id,quantity,sku,title) VALUES (?,?,?,?,1,'NORMAL','Normal product')`, []any{uuid.NewString(), org, normalCart, normalProduct}},
		} {
			if err := db.Exec(q.sql, q.args...).Error; err != nil {
				t.Fatal(err)
			}
		}
		normalReq, _ := json.Marshal(map[string]any{"addon": "storefront_cart", "route": "cart_checkout", "method": "POST", "params": map[string]string{"id": normalCart}, "body": map[string]any{"payment_method": "manual", "return_url": "https://tienda.mx/gracias"}, "org": org.String()})
		normalOut, err := host.InvokeFor(ctx, org, uuid.New(), "storefront_cart", "cart_checkout", normalReq, map[string]string{"payment_methods": "manual"})
		var result struct {
			Status int `json:"status"`
		}
		if err != nil || json.Unmarshal(normalOut, &result) != nil || result.Status != 201 {
			t.Fatalf("normal checkout changed: %s %v", normalOut, err)
		}
		// Execute the real multi-line checkout for two variants of the same
		// product, first with capacity and then with a concurrent stock writer.
		seedMulti := func() (string, string, string) {
			p, a, b, sa, sb, c := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
			skuA, skuB := "A-"+a[:8], "B-"+b[:8]
			for _, q := range []struct {
				sql  string
				args []any
			}{
				{`INSERT INTO products (id,organization_id,name,sku,unit_price,track_inventory,is_active,published) VALUES (?,?,'Multi',?,10,true,true,true)`, []any{p, org, "M-" + p[:8]}},
				{`INSERT INTO product_variants (id,organization_id,product_id,name,sku,is_active) VALUES (?,?,?,'A',?,true),(?,?,?,'B',?,true)`, []any{a, org, p, skuA, b, org, p, skuB}},
				{`INSERT INTO stock (id,organization_id,product_id,variant_id,warehouse_id,quantity,reserved,outgoing_transit) VALUES (?,?,?,?,?,1,0,0),(?,?,?,?,?,1,0,0)`, []any{sa, org, p, a, warehouse, sb, org, p, b, warehouse}},
				{`INSERT INTO carts (id,organization_id,currency_code,status,buyer_email,delivery_method,delivery_branch_id) VALUES (?,?,'MXN','active','a@example.com','pickup',?)`, []any{c, org, pickup}},
				{`INSERT INTO cart_lines (id,organization_id,cart_id,product_id,variant_id,quantity,sku,title) VALUES (?,?,?,?,?,1,?,'Multi'),(?,?,?,?,?,1,?,'Multi')`, []any{uuid.NewString(), org, c, p, a, skuA, uuid.NewString(), org, c, p, b, skuB}},
			} {
				if err := db.Exec(q.sql, q.args...).Error; err != nil {
					t.Fatal(err)
				}
			}
			return p, sb, c
		}
		multiRequest := func(c string) []byte {
			raw, _ := json.Marshal(map[string]any{"addon": "storefront_cart", "route": "cart_checkout", "method": "POST", "params": map[string]string{"id": c}, "body": map[string]any{"payment_method": "manual", "return_url": "https://tienda.mx/gracias"}, "org": org.String()})
			return raw
		}
		_, _, multiCart := seedMulti()
		multiOut, err := host.InvokeFor(ctx, org, uuid.New(), "storefront_cart", "cart_checkout", multiRequest(multiCart), map[string]string{"logical_reservation_barrier_v1": "true", "payment_methods": "manual"})
		var multiResult struct {
			Status int `json:"status"`
		}
		if err != nil || json.Unmarshal(multiOut, &multiResult) != nil || multiResult.Status != 201 {
			t.Fatalf("multi-variant checkout: %s %v", multiOut, err)
		}
		var n int64
		if err := db.Raw(`SELECT count(*) FROM stock_holds WHERE organization_id=? AND cart_id=? AND status='active'`, org, multiCart).Scan(&n).Error; err != nil || n != 2 {
			t.Fatalf("multi-variant holds: %d %v", n, err)
		}
		p, stockB, loserCart := seedMulti()
		blocker := db.Begin()
		if err := blocker.Exec(`SELECT pg_advisory_xact_lock(hashtextextended('commerce-reservation-v1:' || ?::text || ':' || ?::text,0))`, org, p).Error; err != nil {
			blocker.Rollback()
			t.Fatal(err)
		}
		var blockerPID int
		if err := blocker.Raw(`SELECT pg_backend_pid()`).Scan(&blockerPID).Error; err != nil {
			blocker.Rollback()
			t.Fatal(err)
		}
		type multiInvokeResult struct {
			out []byte
			err error
		}
		done := make(chan multiInvokeResult, 1)
		go func() {
			out, e := host.InvokeFor(ctx, org, uuid.New(), "storefront_cart", "cart_checkout", multiRequest(loserCart), map[string]string{"logical_reservation_barrier_v1": "true", "payment_methods": "manual"})
			done <- multiInvokeResult{out, e}
		}()
		blocked := false
		for deadline := time.Now().Add(7 * time.Second); time.Now().Before(deadline); {
			var waiting int64
			if db.Raw(`SELECT count(*) FROM pg_stat_activity WHERE wait_event_type='Lock' AND ?=ANY(pg_blocking_pids(pid))`, blockerPID).Scan(&waiting).Error == nil && waiting > 0 {
				blocked = true
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		if !blocked {
			blocker.Rollback()
			select {
			case r := <-done:
				t.Fatalf("multi checkout did not wait: %s %v", r.out, r.err)
			default:
				t.Fatal("multi checkout never reached lock")
			}
		}
		if err := blocker.Exec(`UPDATE stock SET reserved=1 WHERE id=?`, stockB).Error; err != nil {
			blocker.Rollback()
			t.Fatal(err)
		}
		if err := blocker.Commit().Error; err != nil {
			t.Fatal(err)
		}
		select {
		case r := <-done:
			var e struct {
				Status int `json:"status"`
			}
			if r.err != nil || json.Unmarshal(r.out, &e) != nil || e.Status != 503 {
				t.Fatalf("multi checkout accepted stale capacity: %s %v", r.out, r.err)
			}
		case <-time.After(12 * time.Second):
			t.Fatal("multi checkout timed out")
		}
		if err := db.Raw(`SELECT count(*) FROM checkout_sessions WHERE organization_id=? AND cart_id=?`, org, loserCart).Scan(&n).Error; err != nil || n != 0 {
			t.Fatalf("partial multi checkout session: %d %v", n, err)
		}
		if err := db.Raw(`SELECT count(*) FROM stock_holds WHERE organization_id=? AND cart_id=?`, org, loserCart).Scan(&n).Error; err != nil || n != 0 {
			t.Fatalf("partial multi checkout holds: %d %v", n, err)
		}
	}
	req, _ := json.Marshal(map[string]any{"addon": "storefront_cart", "route": "cart_checkout", "method": "POST", "params": map[string]string{"id": cart}, "headers": map[string]string{"idempotency-key": "e2e-logical"}, "body": map[string]any{"payment_method": "manual", "return_url": "https://tienda.mx/gracias"}, "org": org.String()})
	settings := map[string]string{"logical_reservation_barrier_v1": "true", "payment_methods": "manual"}
	// Physical checkout is deliberately not exposed by a route. Use the exact
	// pinned wire produced by its private builder and the real batch host, with
	// a test-only stock-write grant. The logical side runs the actual WASM API.
	physicalRaw, err := os.ReadFile("testdata/physical_checkout_reservation_batch.json")
	if err != nil {
		t.Fatal(err)
	}
	physicalText := string(physicalRaw)
	for _, pair := range [][2]string{{"10000000-0000-4000-8000-000000000003", product}, {"10000000-0000-4000-8000-000000000031", variant}, {"50000000-0000-4000-8000-000000000001", warehouse}, {"40000000-0000-4000-8000-000000000001", cell}, {"82000000-0000-4000-8000-000000000001", physicalCart}, {"81000000-0000-4000-8000-000000000001", physicalSession}, {"851d6a80-05c2-584c-a79b-579230ff1eef", uuid.NewString()}, {"606dea86-4265-523a-8f92-d8f2e95c938b", uuid.NewString()}} {
		physicalText = strings.ReplaceAll(physicalText, pair[0], pair[1])
	}
	physicalCaps := append([]manifest.Capability(nil), cartManifest.Capabilities...)
	physicalCaps = append(physicalCaps, manifest.Capability{Kind: "db:write", Target: "stock"})
	physicalInv := testInvocation(db, bus, org, enforcerWithCaps("storefront_cart", physicalCaps), nil)
	physicalInv.addonKey = "storefront_cart"
	blocker := db.Begin()
	if err := blocker.Exec(`SELECT pg_advisory_xact_lock(hashtextextended('commerce-reservation-v1:' || ?::text || ':' || ?::text,0))`, org, product).Error; err != nil {
		blocker.Rollback()
		t.Fatal(err)
	}
	var pid int
	if err := blocker.Raw(`SELECT pg_backend_pid()`).Scan(&pid).Error; err != nil {
		blocker.Rollback()
		t.Fatal(err)
	}
	type invokeResult struct {
		raw []byte
		err error
	}
	logicalDone := make(chan invokeResult, 1)
	startLogical := func() {
		go func() {
			raw, e := host.InvokeFor(ctx, org, uuid.New(), "storefront_cart", "cart_checkout", req, settings)
			logicalDone <- invokeResult{raw, e}
		}()
	}
	physicalDone := make(chan []byte, 1)
	startPhysical := func() { go func() { physicalDone <- executeDataBatch(ctx, physicalInv, []byte(physicalText)) }() }
	waitFor := func(target int64) bool {
		for deadline := time.Now().Add(7 * time.Second); time.Now().Before(deadline); {
			var n int64
			if db.Raw(`SELECT count(*) FROM pg_stat_activity WHERE wait_event_type='Lock' AND ?=ANY(pg_blocking_pids(pid))`, pid).Scan(&n).Error == nil && n >= target {
				return true
			}
			time.Sleep(10 * time.Millisecond)
		}
		return false
	}
	if physicalFirst {
		startPhysical()
	} else {
		startLogical()
	}
	if !waitFor(1) {
		blocker.Rollback()
		select {
		case result := <-logicalDone:
			t.Fatalf("logical checkout did not wait: %s %v", result.raw, result.err)
		default:
			t.Fatal("first reservation did not reach product lock")
		}
	}
	if physicalFirst {
		startLogical()
	} else {
		startPhysical()
	}
	if !waitFor(2) {
		blocker.Rollback()
		t.Fatal("physical reservation did not reach product lock")
	}
	if err := blocker.Commit().Error; err != nil {
		t.Fatal(err)
	}
	var logical invokeResult
	select {
	case logical = <-logicalDone:
	case <-time.After(12 * time.Second):
		t.Fatal("logical checkout timed out")
	}
	var physical []byte
	select {
	case physical = <-physicalDone:
	case <-time.After(12 * time.Second):
		t.Fatal("physical reservation timed out")
	}
	if logical.err != nil {
		t.Fatal(logical.err)
	}
	var envelope struct {
		Status int             `json:"status"`
		Body   json.RawMessage `json:"body"`
	}
	if err := json.Unmarshal(logical.raw, &envelope); err != nil {
		t.Fatalf("real checkout response: %s %v", logical.raw, err)
	}
	physicalResult := unmarshalBatch(t, physical)
	var logicalHolds, physicalHolds int64
	if err := db.Raw(`SELECT count(*) FROM stock_holds WHERE organization_id=? AND cart_id=? AND status='active' AND physical_stock_cell_id IS NULL`, org, cart).Scan(&logicalHolds).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Raw(`SELECT count(*) FROM stock_holds WHERE organization_id=? AND cart_id=? AND status='active' AND physical_stock_cell_id=?`, org, physicalCart, cell).Scan(&physicalHolds).Error; err != nil {
		t.Fatal(err)
	}
	if !physicalFirst && envelope.Status == 201 && !physicalResult.Success && logicalHolds == 1 && physicalHolds == 0 {
		return
	}
	if physicalFirst && envelope.Status == 503 && physicalResult.Success && logicalHolds == 0 && physicalHolds == 1 {
		return
	}
	t.Fatalf("real route race inconsistent: checkout=%s physical=%s logical_holds=%d physical_holds=%d", logical.raw, physical, logicalHolds, physicalHolds)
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
