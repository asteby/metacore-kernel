package wasm

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/asteby/metacore-kernel/dynamic"
	"github.com/asteby/metacore-kernel/security"
	"github.com/google/uuid"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

type commerceSnapshotEnvelope struct {
	Success bool `json:"success"`
	Data    struct {
		Contract                 string `json:"contract"`
		Observed                 string `json:"observed_at"`
		Stock, Holds, Warehouses []map[string]any
	} `json:"data"`
	Error *dbqError      `json:"error"`
	Meta  map[string]any `json:"meta"`
}

func TestCommerceStockSnapshotPostgres(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL not set")
	}
	u, err := url.Parse(dsn)
	if err != nil || (u.Scheme != "postgres" && u.Scheme != "postgresql") {
		t.Fatal("TEST_DATABASE_URL must be a PostgreSQL URL")
	}
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	schema := "ss_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	if err := db.Exec(`CREATE SCHEMA "` + schema + `"`).Error; err != nil {
		sqlDB.Close()
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.Exec(`DROP SCHEMA IF EXISTS "` + schema + `" CASCADE`).Error; err != nil {
			t.Errorf("drop schema: %v", err)
		}
		sqlDB.Close()
	})
	for _, stmt := range []string{
		`CREATE TABLE "` + schema + `".stock (id uuid PRIMARY KEY, organization_id uuid NOT NULL, product_id uuid NOT NULL, variant_id uuid, warehouse_id uuid NOT NULL, quantity numeric NOT NULL, reserved numeric NOT NULL, outgoing_transit numeric NOT NULL, deleted_at timestamptz)`,
		`CREATE TABLE "` + schema + `".stock_holds (id uuid PRIMARY KEY, organization_id uuid NOT NULL, cart_id uuid NOT NULL, checkout_session_id uuid NOT NULL, product_id uuid NOT NULL, variant_id uuid, quantity numeric NOT NULL, status text NOT NULL, expires_at timestamptz NOT NULL, created_at timestamptz NOT NULL, physical_stock_cell_id uuid, deleted_at timestamptz)`,
		`CREATE TABLE "` + schema + `".warehouses (id uuid PRIMARY KEY, organization_id uuid NOT NULL, kind text, deleted_at timestamptz)`,
	} {
		if err := db.Exec(stmt).Error; err != nil {
			t.Fatal(err)
		}
	}
	tbl := func(s string) string { return `"` + schema + `"."` + s + `"` }
	resolve := func(s string) string { return schema + "." + s }
	org, foreign := uuid.New(), uuid.New()
	p, v, w, cell := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	if err := db.Exec(`INSERT INTO `+tbl("warehouses")+` (id,organization_id,kind) VALUES (?,?,NULL)`, w, org).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec(`INSERT INTO `+tbl("stock")+` (id,organization_id,product_id,variant_id,warehouse_id,quantity,reserved,outgoing_transit) VALUES (?,?,?,?,?,6,5,0),(?,?,?,?,?,99,0,0)`, cell, org, p, v, w, uuid.NewString(), foreign, p, v, w).Error; err != nil {
		t.Fatal(err)
	}
	holdID := uuid.NewString()
	insertHold := `INSERT INTO ` + tbl("stock_holds") + ` (id,organization_id,cart_id,checkout_session_id,product_id,variant_id,quantity,status,expires_at,created_at,physical_stock_cell_id) VALUES (?,?,?,?,?,? ,?, 'active', now()+interval '1 hour',now(),?)`
	if err := db.Exec(insertHold, holdID, org, uuid.NewString(), uuid.NewString(), p, v, 5, cell).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec(insertHold, uuid.NewString(), foreign, uuid.NewString(), uuid.NewString(), p, v, 1, cell).Error; err != nil {
		t.Fatal(err)
	}
	inv := testInvocation(db, nil, org, multiWriteEnforcer("stock", "stock_holds", "warehouses"), resolve)
	request := func(product string) []byte {
		b, _ := json.Marshal(map[string]any{"snapshot_query": commerceSnapshotV1, "product_ids": []string{product}})
		return b
	}
	call := func(ctx context.Context, i *invocation, raw []byte) commerceSnapshotEnvelope {
		t.Helper()
		out := executeDataQueryRecords(ctx, i, raw)
		var e commerceSnapshotEnvelope
		if err := json.Unmarshal(out, &e); err != nil {
			t.Fatalf("decode %s: %v", out, err)
		}
		return e
	}
	good := call(context.Background(), inv, request(p))
	if !good.Success || good.Data.Contract != commerceSnapshotV1 || good.Meta["snapshot_contract"] != commerceSnapshotV1 || good.Meta["complete"] != true || len(good.Data.Stock) != 1 || len(good.Data.Holds) != 1 || len(good.Data.Warehouses) != 1 {
		t.Fatalf("snapshot: %+v", good)
	}
	if good.Data.Stock[0]["reserved"] != "5" || good.Data.Holds[0]["id"] != holdID || good.Data.Holds[0]["physical_stock_cell_id"] != cell {
		t.Fatalf("wrong projection: %+v", good.Data)
	}
	if _, ok := good.Data.Stock[0]["organization_id"]; ok {
		t.Fatal("unrequested org column leaked")
	}
	if _, err := time.Parse(time.RFC3339Nano, good.Data.Observed); err != nil {
		t.Fatal(err)
	}
	// Expired-but-active holds remain in the snapshot. Deleted rows and another
	// tenant's rows must not appear; status changes are not guessed from time.
	expired, deleted := uuid.NewString(), uuid.NewString()
	if err := db.Exec(insertHold, expired, org, uuid.NewString(), uuid.NewString(), p, v, 1, nil).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec(`UPDATE `+tbl("stock_holds")+` SET expires_at=now()-interval '1 hour' WHERE id=?`, expired).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec(insertHold, deleted, org, uuid.NewString(), uuid.NewString(), p, v, 1, nil).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec(`UPDATE `+tbl("stock_holds")+` SET deleted_at=now() WHERE id=?`, deleted).Error; err != nil {
		t.Fatal(err)
	}
	withExpired := call(context.Background(), inv, request(p))
	if !withExpired.Success || len(withExpired.Data.Holds) != 2 {
		t.Fatalf("active and expired holds: %+v", withExpired)
	}
	for _, subset := range [][]string{{"stock_holds", "warehouses"}, {"stock", "warehouses"}, {"stock", "stock_holds"}} {
		i := testInvocation(db, nil, org, multiWriteEnforcer(subset...), resolve)
		e := call(context.Background(), i, request(p))
		if e.Success || e.Error == nil || e.Error.Code != "forbidden" {
			t.Fatalf("missing capability %v: %+v", subset, e)
		}
	}
	shadow := multiWriteEnforcer("stock", "stock_holds", "warehouses")
	shadow.SetMode(security.ModeShadow)
	for _, enforcer := range []*security.Enforcer{nil, shadow} {
		i := testInvocation(db, nil, org, enforcer, resolve)
		e := call(context.Background(), i, request(p))
		if e.Success || e.Error == nil || e.Error.Code != "forbidden" {
			t.Fatalf("non-strict enforcer: %+v", e)
		}
	}
	ownerCtx := dynamic.WithOwnerScope(context.Background(), dynamic.OwnerScope{Mode: dynamic.OwnerModeTenant})
	entityCtx := dynamic.WithEntityScope(context.Background(), dynamic.EntityScope{Restricted: true})
	for _, ctx := range []context.Context{ownerCtx, entityCtx} {
		e := call(ctx, inv, request(p))
		if e.Success || e.Error == nil || e.Error.Code != "snapshot_unavailable" {
			t.Fatalf("scoped call: %+v", e)
		}
	}
	for _, raw := range []string{`{"snapshot_query":"commerce_stock_holds_v1","product_ids":[]}`, fmt.Sprintf(`{"snapshot_query":"commerce_stock_holds_v1","product_ids":[%q,%q]}`, p, p), fmt.Sprintf(`{"snapshot_query":"commerce_stock_holds_v1","product_ids":[%q],"organization_id":"x"}`, p), fmt.Sprintf(`{"snapshot_query":"commerce_stock_holds_v1","snapshot_query":"commerce_stock_holds_v1","product_ids":[%q]}`, p)} {
		e := call(context.Background(), inv, []byte(raw))
		if e.Success || e.Error == nil || e.Error.Code != "invalid_request" {
			t.Fatalf("invalid request %s: %+v", raw, e)
		}
	}
	probe := call(context.Background(), inv, []byte(`{"abi_probe":"commerce_stock_holds_v1"}`))
	if !probe.Success {
		t.Fatalf("probe: %+v", probe)
	}

	// A single statement inside an outer READ COMMITTED transaction must see
	// that transaction's own writes, without committing or aborting it.
	tx := db.Begin()
	if tx.Error != nil {
		t.Fatal(tx.Error)
	}
	defer tx.Rollback()
	extra := uuid.NewString()
	if err := tx.Exec(`INSERT INTO `+tbl("stock")+` (id,organization_id,product_id,variant_id,warehouse_id,quantity,reserved,outgoing_transit) VALUES (?,?,?,?,?,1,0,0)`, extra, org, p, v, w).Error; err != nil {
		t.Fatal(err)
	}
	txInv := testInvocation(db, nil, org, multiWriteEnforcer("stock", "stock_holds", "warehouses"), resolve)
	txInv.tx = tx
	inside := call(context.Background(), txInv, request(p))
	if !inside.Success || len(inside.Data.Stock) != 2 {
		t.Fatalf("read own writes: %+v", inside)
	}
	if err := tx.Rollback().Error; err != nil {
		t.Fatal(err)
	}
	// A missing source must fail closed and roll back only the host savepoint,
	// leaving an enclosing transaction usable.
	missingTx := db.Begin()
	if missingTx.Error != nil {
		t.Fatal(missingTx.Error)
	}
	missingResolve := func(name string) string {
		if name == "stock_holds" {
			return schema + ".missing_holds"
		}
		return resolve(name)
	}
	missingInv := testInvocation(db, nil, org, multiWriteEnforcer("stock", "stock_holds", "warehouses"), missingResolve)
	missingInv.tx = missingTx
	missing := call(context.Background(), missingInv, request(p))
	if missing.Success || missing.Error == nil || missing.Error.Code != "snapshot_unavailable" {
		t.Fatalf("missing source: %+v", missing)
	}
	if err := missingTx.Exec(`SELECT 1`).Error; err != nil {
		t.Fatalf("outer transaction aborted: %v", err)
	}
	if err := missingTx.Rollback().Error; err != nil {
		t.Fatal(err)
	}
	missingWarehouseP := uuid.NewString()
	if err := db.Exec(`INSERT INTO `+tbl("stock")+` (id,organization_id,product_id,variant_id,warehouse_id,quantity,reserved,outgoing_transit) VALUES (?,?,?,?,?,1,0,0)`, uuid.NewString(), org, missingWarehouseP, v, uuid.NewString()).Error; err != nil {
		t.Fatal(err)
	}
	missingWarehouse := call(context.Background(), inv, request(missingWarehouseP))
	if missingWarehouse.Success || missingWarehouse.Error == nil || missingWarehouse.Error.Code != "snapshot_unavailable" || missingWarehouse.Meta["complete"] == true {
		t.Fatalf("missing warehouse: %+v", missingWarehouse)
	}

	// Extra rows must cause an error instead of an apparently complete prefix.
	largeP := uuid.NewString()
	if err := db.Exec(`INSERT INTO `+tbl("stock")+` (id,organization_id,product_id,variant_id,warehouse_id,quantity,reserved,outgoing_transit) SELECT gen_random_uuid(),?,?,?, ?,1,0,0 FROM generate_series(1,4001)`, org, largeP, v, w).Error; err != nil {
		t.Fatal(err)
	}
	large := call(context.Background(), inv, request(largeP))
	if large.Success || large.Error == nil || large.Error.Code != "snapshot_too_large" || large.Meta["complete"] == true {
		t.Fatalf("row cap: %+v", large)
	}

	// Hold the snapshot statement inside a stock view while another transaction
	// commits the matching counter and hold. One SELECT must see the old pair.
	interP, interV, interCell := uuid.NewString(), uuid.NewString(), uuid.NewString()
	if err := db.Exec(`INSERT INTO `+tbl("stock")+` (id,organization_id,product_id,variant_id,warehouse_id,quantity,reserved,outgoing_transit) VALUES (?,?,?,?,?,6,5,0)`, interCell, org, interP, interV, w).Error; err != nil {
		t.Fatal(err)
	}
	key := time.Now().UnixNano() & 0x7fffffff
	conn, err := sqlDB.Conn(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err := conn.ExecContext(context.Background(), `SELECT pg_advisory_lock($1)`, key); err != nil {
		t.Fatal(err)
	}
	locked := true
	defer func() {
		if locked {
			_, _ = conn.ExecContext(context.Background(), `SELECT pg_advisory_unlock($1)`, key)
		}
	}()
	fn := fmt.Sprintf(`CREATE FUNCTION "%s".wait_qty(n numeric) RETURNS numeric LANGUAGE plpgsql VOLATILE AS $$ BEGIN PERFORM pg_advisory_xact_lock(%d); RETURN n; END $$`, schema, key)
	if err := db.Exec(fn).Error; err != nil {
		t.Fatal(err)
	}
	view := `CREATE VIEW ` + tbl("slow_stock") + ` AS SELECT id,organization_id,product_id,variant_id,warehouse_id,` + `"` + schema + `".wait_qty(quantity) AS quantity,reserved,outgoing_transit,deleted_at FROM ` + tbl("stock")
	if err := db.Exec(view).Error; err != nil {
		t.Fatal(err)
	}
	slowResolve := func(s string) string {
		if s == "stock" {
			return schema + ".slow_stock"
		}
		return resolve(s)
	}
	slowInv := testInvocation(db, nil, org, multiWriteEnforcer("stock", "stock_holds", "warehouses"), slowResolve)
	result := make(chan []byte, 1)
	go func() { result <- executeDataQueryRecords(context.Background(), slowInv, request(interP)) }()
	deadline := time.Now().Add(4 * time.Second)
	waiting := false
	for time.Now().Before(deadline) {
		if err := db.Raw(`SELECT EXISTS(SELECT 1 FROM pg_locks WHERE locktype='advisory' AND NOT granted AND objid=?)`, key).Scan(&waiting).Error; err != nil {
			t.Fatal(err)
		}
		if waiting {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !waiting {
		t.Fatal("snapshot did not reach the barrier")
	}
	if err := db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec(`UPDATE `+tbl("stock")+` SET reserved=6 WHERE id=?`, interCell).Error; err != nil {
			return err
		}
		return tx.Exec(insertHold, uuid.NewString(), org, uuid.NewString(), uuid.NewString(), interP, interV, 1, interCell).Error
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.ExecContext(context.Background(), `SELECT pg_advisory_unlock($1)`, key); err != nil {
		t.Fatal(err)
	}
	locked = false
	var prior commerceSnapshotEnvelope
	out := <-result
	if err := json.Unmarshal(out, &prior); err != nil {
		t.Fatal(err)
	}
	if !prior.Success || len(prior.Data.Stock) != 1 || prior.Data.Stock[0]["reserved"] != "5" || len(prior.Data.Holds) != 0 {
		t.Fatalf("torn snapshot: %s", out)
	}
	after := call(context.Background(), inv, request(interP))
	if !after.Success || len(after.Data.Stock) != 1 || after.Data.Stock[0]["reserved"] != "6" || len(after.Data.Holds) != 1 {
		t.Fatalf("after commit: %+v", after)
	}
}
