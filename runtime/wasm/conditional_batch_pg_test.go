package wasm

import (
	"context"
	"fmt"
	"os"
	"testing"

	"github.com/google/uuid"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestConditionalBatchPostgres_ConcurrentHold(t *testing.T) {
	dsn := os.Getenv("TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("TEST_POSTGRES_DSN not set")
	}
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	suffix := uuid.NewString()[:8]
	holds, quota := "holds_"+suffix, "quota_"+suffix
	for _, stmt := range []string{
		fmt.Sprintf(`CREATE TABLE %s (id uuid PRIMARY KEY, organization_id uuid, status text, created_at timestamptz DEFAULT now(), updated_at timestamptz DEFAULT now())`, holds),
		fmt.Sprintf(`CREATE TABLE %s (id uuid PRIMARY KEY, organization_id uuid, quantity int, created_at timestamptz DEFAULT now(), updated_at timestamptz DEFAULT now())`, quota),
	} {
		if err := db.Exec(stmt).Error; err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() { db.Exec("DROP TABLE IF EXISTS " + holds); db.Exec("DROP TABLE IF EXISTS " + quota) })
	org, holdID, quotaID := uuid.New(), uuid.NewString(), uuid.NewString()
	if err := db.Exec("INSERT INTO "+holds+" (id, organization_id, status) VALUES (?, ?, 'active')", holdID, org).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec("INSERT INTO "+quota+" (id, organization_id, quantity) VALUES (?, ?, 0)", quotaID, org).Error; err != nil {
		t.Fatal(err)
	}
	bus, _, _ := captureBus(t, "inventory.*")
	resolve := func(s string) string {
		if s == "holds" {
			return holds
		}
		return quota
	}
	inv := testInvocation(db, bus, org, multiWriteEnforcer("holds", "quota"), resolve)
	start := make(chan struct{})
	results := make(chan []byte, 2)
	for _, state := range []string{"confirmed", "released"} {
		go func(state string) {
			<-start
			req := fmt.Sprintf(`{"mutations":[{"op":"update","table":"quota","model":"Quota","id":%q,"inc":{"quantity":1}},{"op":"update","table":"holds","model":"Hold","id":%q,"expect":{"status":"active"},"data":{"status":%q}}]}`, quotaID, holdID, state)
			results <- executeDataBatch(context.Background(), inv, []byte(req))
		}(state)
	}
	close(start)
	successes, conflicts := 0, 0
	for i := 0; i < 2; i++ {
		out := <-results
		env := unmarshalBatch(t, out)
		if env.Success {
			successes++
		} else if env.Error.Code == "condition_failed" {
			conflicts++
		} else {
			t.Fatalf("unexpected result: %s", out)
		}
	}
	var quantity int
	if err := db.Raw("SELECT quantity FROM "+quota+" WHERE id = ?", quotaID).Scan(&quantity).Error; err != nil {
		t.Fatal(err)
	}
	if successes != 1 || conflicts != 1 || quantity != 1 {
		t.Fatalf("successes=%d conflicts=%d quantity=%d", successes, conflicts, quantity)
	}
}
