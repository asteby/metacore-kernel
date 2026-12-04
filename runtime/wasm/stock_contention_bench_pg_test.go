package wasm

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/asteby/metacore-kernel/events"
	"github.com/asteby/metacore-kernel/idempotency"
	"github.com/google/uuid"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

type stockBenchResult struct {
	Role       string    `json:"role"`
	Cells      int       `json:"cells"`
	Batches    int       `json:"batches"`
	Errors     int       `json:"errors"`
	DurationMS float64   `json:"duration_ms"`
	Latencies  []float64 `json:"latencies_ms"`
}

func stockBenchWarehouses(t *testing.T) int {
	t.Helper()
	raw := os.Getenv("SNAPSHOT_BENCH_WAREHOUSES")
	if raw == "" {
		return 1
	}
	n, err := strconv.Atoi(raw)
	if err != nil || (n != 1 && n != 2) {
		t.Fatal("benchmark supports one or two warehouses")
	}
	return n
}

func stockBenchDB(t *testing.T, app string) *gorm.DB {
	t.Helper()
	dsn := os.Getenv("SNAPSHOT_BENCH_DSN")
	if dsn == "" || os.Getenv("SNAPSHOT_BENCH_CONFIRM_DISPOSABLE") != "1" {
		t.Fatal("explicit disposable benchmark database required")
	}
	db, err := gorm.Open(postgres.Open(dsn+" application_name="+app), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	d, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	var v struct {
		Name    string
		Address string
	}
	if err := db.Raw(`SELECT current_database() AS name, inet_server_addr()::text AS address`).Scan(&v).Error; err != nil {
		t.Fatal(err)
	}
	ip := net.ParseIP(strings.Split(v.Address, "/")[0])
	if v.Name != "snapshot_e2e_disposable" || ip == nil || !ip.IsLoopback() {
		t.Fatalf("refusing benchmark target %s / %s", v.Name, v.Address)
	}
	return db
}

func TestStockContentionWorker(t *testing.T) {
	role := os.Getenv("SNAPSHOT_BENCH_ROLE")
	if role == "" {
		t.Skip("worker only")
	}
	db := stockBenchDB(t, "stockbench_"+role)
	schema, dir, org := os.Getenv("SNAPSHOT_BENCH_SCHEMA"), os.Getenv("SNAPSHOT_BENCH_DIR"), os.Getenv("SNAPSHOT_BENCH_ORG")
	if !strings.HasPrefix(schema, "bench_") || len(schema) != 38 {
		t.Fatal("invalid benchmark schema")
	}
	if err := os.WriteFile(filepath.Join(dir, "ready-"+role), []byte("ready"), 0600); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Minute)
	for {
		if _, err := os.Stat(filepath.Join(dir, "start")); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("start timeout")
		}
		time.Sleep(10 * time.Millisecond)
	}
	start := time.Now()
	result := stockBenchResult{Role: role}
	if role == "writer" {
		id := os.Getenv("SNAPSHOT_BENCH_WRITER_ROW")
		for {
			if _, err := os.Stat(filepath.Join(dir, "stop")); err == nil {
				break
			}
			begin := time.Now()
			err := db.Transaction(func(tx *gorm.DB) error {
				if err := tx.Exec("UPDATE "+schema+".stock SET quantity=quantity-1 WHERE id=?", id).Error; err != nil {
					return err
				}
				return tx.Exec("INSERT INTO "+schema+".inventory_movements (id,organization_id,delta) VALUES (?,?,?)", uuid.New(), org, -1).Error
			})
			result.Latencies = append(result.Latencies, float64(time.Since(begin).Microseconds())/1000)
			result.Batches++
			if err != nil {
				result.Errors++
			}
			time.Sleep(10 * time.Millisecond)
		}
	} else {
		oid, err := uuid.Parse(org)
		if err != nil {
			t.Fatal(err)
		}
		bus := events.NewBus(nil).WithLogger(log.New(io.Discard, "", 0))
		inv := testInvocation(db, bus, oid, multiWriteEnforcer("stock", "inventory_movements"), func(s string) string { return schema + "." + s })
		guarded := os.Getenv("SNAPSHOT_BENCH_GUARDED") == "1"
		warehouseCount := stockBenchWarehouses(t)
		warehouses := make([]string, warehouseCount)
		for i := range warehouses {
			warehouses[i] = uuid.NewString()
		}
		products := make([]string, 5105)
		for i := range products {
			products[i] = uuid.NewString()
		}
		cells := len(products) * warehouseCount
		for offset := 0; offset < cells; offset += 40 {
			end := offset + 40
			if end > cells {
				end = cells
			}
			mutations := make([]map[string]any, 0, (end-offset)*2)
			for j := offset; j < end; j++ {
				product := products[j/warehouseCount]
				warehouse := warehouses[j%warehouseCount]
				mutations = append(mutations,
					map[string]any{"op": "create", "table": "stock", "model": "Stock", "id": uuid.NewString(), "data": map[string]any{"product_id": product, "warehouse_id": warehouse, "quantity": 4, "reserved": 0}},
					map[string]any{"op": "create", "table": "inventory_movements", "model": "InventoryMovement", "id": uuid.NewString(), "data": map[string]any{"product_id": product, "warehouse_id": warehouse, "delta": 4}},
				)
			}
			req := map[string]any{"operation_key": fmt.Sprintf("bench-%s-%s-%d", schema, role, offset), "mutations": mutations}
			if guarded {
				req["require_unique_stock_cells"] = true
			}
			payload, err := json.Marshal(req)
			if err != nil {
				t.Fatal(err)
			}
			begin := time.Now()
			out := executeDataBatch(context.Background(), inv, payload)
			result.Latencies = append(result.Latencies, float64(time.Since(begin).Microseconds())/1000)
			result.Batches++
			var env struct {
				Success bool `json:"success"`
				Error   any  `json:"error"`
			}
			if err := json.Unmarshal(out, &env); err != nil || !env.Success {
				t.Fatalf("batch %d: %s (%v)", offset, out, err)
			}
			result.Cells += end - offset
		}
	}
	result.DurationMS = float64(time.Since(start).Microseconds()) / 1000
	raw, err := json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "result-"+role+".json"), raw, 0600); err != nil {
		t.Fatal(err)
	}
}

func benchPercentiles(in []float64) (float64, float64, float64) {
	if len(in) == 0 {
		return 0, 0, 0
	}
	x := append([]float64(nil), in...)
	sort.Float64s(x)
	at := func(p float64) float64 { return x[int(float64(len(x)-1)*p)] }
	return at(.5), at(.95), at(.99)
}

// Opt-in: two separate batch processes (5,105 products each, one or two
// warehouses) plus a separate ordinary stock/ledger writer. The control is
// deliberately limited
// to this disposable experiment, where schema DDL is not concurrent: it is
// not a safe deployment configuration.
func TestStockContentionBenchmark(t *testing.T) {
	if os.Getenv("SNAPSHOT_CONTENTION_BENCH") != "1" {
		t.Skip("explicit multi-process benchmark only")
	}
	db := stockBenchDB(t, "stockbench_parent")
	store, err := idempotency.NewGormStore(db, idempotency.GormStoreOptions{CleanupInterval: -1})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	order := []bool{true, false}
	if os.Getenv("SNAPSHOT_BENCH_REVERSE") == "1" {
		order = []bool{false, true}
	}
	for _, guarded := range order {
		name := "guarded"
		if !guarded {
			name = "control_no_ddl"
		}
		t.Run(name, func(t *testing.T) {
			schema := "bench_" + strings.ReplaceAll(uuid.NewString(), "-", "")
			if err := db.Exec("CREATE SCHEMA " + schema).Error; err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := db.Exec("DROP SCHEMA " + schema + " CASCADE").Error; err != nil {
					t.Errorf("cleanup: %v", err)
				}
			})
			for _, q := range []string{
				`CREATE TABLE %s.stock (id uuid PRIMARY KEY,organization_id uuid NOT NULL,product_id uuid NOT NULL,warehouse_id uuid NOT NULL,variant_id uuid,quantity numeric NOT NULL DEFAULT 0,reserved numeric NOT NULL DEFAULT 0,deleted_at timestamptz,created_at timestamptz DEFAULT now(),updated_at timestamptz DEFAULT now())`,
				`CREATE TABLE %s.inventory_movements (id uuid PRIMARY KEY,organization_id uuid NOT NULL,product_id uuid,warehouse_id uuid,delta numeric,deleted_at timestamptz,created_at timestamptz DEFAULT now(),updated_at timestamptz DEFAULT now())`,
				`CREATE UNIQUE INDEX ON %s.stock (organization_id,product_id,warehouse_id,COALESCE(variant_id,'00000000-0000-0000-0000-000000000000'::uuid)) WHERE deleted_at IS NULL`,
			} {
				if err := db.Exec(fmt.Sprintf(q, schema)).Error; err != nil {
					t.Fatal(err)
				}
			}
			orgA, orgB, row := uuid.NewString(), uuid.NewString(), uuid.NewString()
			if err := db.Exec("INSERT INTO "+schema+".stock (id,organization_id,product_id,warehouse_id,quantity) VALUES (?,?,?,?,100000)", row, orgA, uuid.New(), uuid.New()).Error; err != nil {
				t.Fatal(err)
			}
			dir := t.TempDir()
			roles := []string{"a", "b", "writer"}
			cmds := make([]*exec.Cmd, 0, 3)
			done := make(chan error, 3)
			for _, role := range roles {
				cmd := exec.Command(exe, "-test.run=^TestStockContentionWorker$", "-test.v")
				org := orgA
				if role == "b" {
					org = orgB
				}
				guard := "0"
				if guarded {
					guard = "1"
				}
				cmd.Env = append(os.Environ(), "SNAPSHOT_BENCH_ROLE="+role, "SNAPSHOT_BENCH_SCHEMA="+schema, "SNAPSHOT_BENCH_DIR="+dir, "SNAPSHOT_BENCH_ORG="+org, "SNAPSHOT_BENCH_GUARDED="+guard, "SNAPSHOT_BENCH_WRITER_ROW="+row)
				var output strings.Builder
				cmd.Stdout = &output
				cmd.Stderr = &output
				if err := cmd.Start(); err != nil {
					t.Fatal(err)
				}
				cmds = append(cmds, cmd)
				go func(c *exec.Cmd, b *strings.Builder) {
					if err := c.Wait(); err != nil {
						done <- fmt.Errorf("%v: %s", err, b.String())
						return
					}
					done <- nil
				}(cmd, &output)
			}
			t.Cleanup(func() {
				for _, c := range cmds {
					if c.Process != nil {
						_ = c.Process.Kill()
					}
				}
			})
			deadline := time.Now().Add(2 * time.Minute)
			for {
				ready := true
				for _, role := range roles {
					if _, err := os.Stat(filepath.Join(dir, "ready-"+role)); err != nil {
						ready = false
					}
				}
				if ready {
					break
				}
				if time.Now().After(deadline) {
					t.Fatal("workers did not become ready")
				}
				time.Sleep(20 * time.Millisecond)
			}
			start := time.Now()
			if err := os.WriteFile(filepath.Join(dir, "start"), []byte("start"), 0600); err != nil {
				t.Fatal(err)
			}
			// The writer is stopped only after both batch processes exit.
			for i := 0; i < 2; i++ {
				select {
				case err := <-done:
					if err != nil {
						t.Fatal(err)
					}
				case <-time.After(10 * time.Minute):
					t.Fatal("batch workers timed out")
				}
			}
			elapsed := time.Since(start)
			if err := os.WriteFile(filepath.Join(dir, "stop"), []byte("stop"), 0600); err != nil {
				t.Fatal(err)
			}
			if err := <-done; err != nil {
				t.Fatal(err)
			}
			var results []stockBenchResult
			for _, role := range roles {
				raw, err := os.ReadFile(filepath.Join(dir, "result-"+role+".json"))
				if err != nil {
					t.Fatal(err)
				}
				var result stockBenchResult
				if err := json.Unmarshal(raw, &result); err != nil {
					t.Fatal(err)
				}
				results = append(results, result)
			}
			cellsPerOrg := 5105 * stockBenchWarehouses(t)
			for _, r := range results {
				p50, p95, p99 := benchPercentiles(r.Latencies)
				t.Logf("scenario=%s role=%s cells=%d batches=%d errors=%d wall_ms=%.1f p50_ms=%.3f p95_ms=%.3f p99_ms=%.3f", name, r.Role, r.Cells, r.Batches, r.Errors, r.DurationMS, p50, p95, p99)
				if r.Errors != 0 {
					t.Fatal("writer failures")
				}
				if r.Role != "writer" && r.Cells != cellsPerOrg {
					t.Fatal("incomplete feed")
				}
			}
			var cellCount, movementCount int64
			db.Table(schema + ".stock").Count(&cellCount)
			db.Table(schema + ".inventory_movements").Count(&movementCount)
			if cellCount != int64(2*cellsPerOrg+1) || movementCount != int64(2*cellsPerOrg+results[2].Batches) {
				t.Fatalf("unexpected totals: cells=%d movements=%d", cellCount, movementCount)
			}
			t.Logf("scenario=%s warehouses=%d elapsed_ms=%.1f feed_cells_per_s=%.1f", name, stockBenchWarehouses(t), float64(elapsed.Microseconds())/1000, float64(2*cellsPerOrg)/elapsed.Seconds())
		})
	}
}
