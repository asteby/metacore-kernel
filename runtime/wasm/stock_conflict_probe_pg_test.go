package wasm

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/google/uuid"
)

// A research probe, not a replacement for the guarded host path. It checks a
// possible PostgreSQL primitive without asserting its safety under every DDL
// race or equivalence to data_batch's complete mutation contract.
func TestStockConflictInferenceProbe(t *testing.T) {
	if os.Getenv("SNAPSHOT_CONFLICT_PROBE") != "1" {
		t.Skip("explicit disposable probe only")
	}
	db := stockBenchDB(t, "stockbench_probe")
	schema := "bench_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	if err := db.Exec("CREATE SCHEMA " + schema).Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.Exec("DROP SCHEMA " + schema + " CASCADE").Error; err != nil {
			t.Errorf("cleanup: %v", err)
		}
	})
	if err := db.Exec(fmt.Sprintf(`CREATE TABLE %s.stock (id uuid PRIMARY KEY,organization_id uuid NOT NULL,product_id uuid NOT NULL,warehouse_id uuid NOT NULL,variant_id uuid,deleted_at timestamptz)`, schema)).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec(fmt.Sprintf(`CREATE UNIQUE INDEX cell_uq ON %s.stock (organization_id,product_id,warehouse_id,COALESCE(variant_id,'00000000-0000-0000-0000-000000000000'::uuid)) WHERE deleted_at IS NULL`, schema)).Error; err != nil {
		t.Fatal(err)
	}
	insert := fmt.Sprintf(`INSERT INTO %s.stock (id,organization_id,product_id,warehouse_id) VALUES (?,?,?,?) ON CONFLICT (organization_id,product_id,warehouse_id,(COALESCE(variant_id,'00000000-0000-0000-0000-000000000000'::uuid))) WHERE deleted_at IS NULL DO NOTHING RETURNING id`, schema)
	tx1 := db.Begin()
	defer tx1.Rollback()
	var id string
	if err := tx1.Raw(insert, uuid.New(), uuid.New(), uuid.New(), uuid.New()).Scan(&id).Error; err != nil || id == "" {
		t.Fatalf("first insert: id=%q err=%v", id, err)
	}
	tx2 := db.Begin()
	if err := tx2.Exec("SET LOCAL lock_timeout = '500ms'").Error; err != nil {
		t.Fatal(err)
	}
	var id2 string
	if err := tx2.Raw(insert, uuid.New(), uuid.New(), uuid.New(), uuid.New()).Scan(&id2).Error; err != nil || id2 == "" {
		tx2.Rollback()
		t.Fatalf("other organization blocked: id=%q err=%v", id2, err)
	}
	if err := tx2.Commit().Error; err != nil {
		t.Fatal(err)
	}
	sdb, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	conn, err := sdb.Conn(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err := conn.ExecContext(context.Background(), "SET lock_timeout = '500ms'"); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.ExecContext(context.Background(), "DROP INDEX CONCURRENTLY "+schema+".cell_uq"); err == nil {
		t.Fatal("concurrent index drop completed during inferred insert")
	}
	if _, err := conn.ExecContext(context.Background(), "RESET lock_timeout"); err != nil {
		t.Fatal(err)
	}
	var state struct {
		Valid bool
		Ready bool
	}
	if err := db.Raw(`SELECT indisvalid AS valid,indisready AS ready FROM pg_index WHERE indexrelid=to_regclass(?)`, schema+".cell_uq").Scan(&state).Error; err != nil {
		t.Fatal(err)
	}
	t.Logf("after interrupted concurrent drop: valid=%v ready=%v", state.Valid, state.Ready)
}
