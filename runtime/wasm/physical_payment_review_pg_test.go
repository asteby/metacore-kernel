package wasm

import (
	"context"
	"encoding/json"
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/asteby/metacore-kernel/dynamic"
	"github.com/asteby/metacore-kernel/idempotency"
	"github.com/google/uuid"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// Exercises the cart review batch shape against the real PostgreSQL host.
// The cart's provider and routing are tested separately in the addon.
func TestPhysicalPaymentReviewPostgres(t *testing.T) {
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
	schema := "pr_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	if err := admin.Exec(`CREATE SCHEMA "` + schema + `"`).Error; err != nil {
		adminSQL.Close()
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := admin.Exec(`DROP SCHEMA IF EXISTS "` + schema + `" CASCADE`).Error; err != nil {
			t.Error(err)
		}
		adminSQL.Close()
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
	for _, sql := range []string{
		`CREATE TABLE checkout_sessions (id uuid PRIMARY KEY, organization_id uuid NOT NULL, needs_review boolean NOT NULL DEFAULT false, created_at timestamptz DEFAULT now(), updated_at timestamptz DEFAULT now())`,
		`CREATE TABLE physical_payment_reviews (id uuid PRIMARY KEY, organization_id uuid NOT NULL, checkout_id uuid NOT NULL, provider text NOT NULL, provider_payment_id text NOT NULL, amount numeric NOT NULL, currency_code text NOT NULL, status text NOT NULL CHECK(status = 'pending'), created_at timestamptz DEFAULT now(), updated_at timestamptz DEFAULT now(), UNIQUE(organization_id,checkout_id,provider,provider_payment_id))`,
	} {
		if err := db.Exec(sql).Error; err != nil {
			t.Fatal(err)
		}
	}
	org, checkout, review := uuid.New(), uuid.NewString(), uuid.NewString()
	if err := db.Exec(`INSERT INTO checkout_sessions (id,organization_id) VALUES (?,?)`, checkout, org).Error; err != nil {
		t.Fatal(err)
	}
	bus, _, _ := captureBus(t, "inventory.*")
	inv := testInvocation(db, bus, org, multiWriteEnforcer("checkout_sessions", "physical_payment_reviews"), nil)
	request := func(key, id, payment string) []byte {
		b, err := json.Marshal(map[string]any{"operation_key": key, "mutations": []any{
			map[string]any{"op": "create", "table": "physical_payment_reviews", "model": "PhysicalPaymentReview", "id": id, "data": map[string]any{"checkout_id": checkout, "provider": "mercadopago", "provider_payment_id": payment, "amount": "1948.00", "currency_code": "MXN", "status": "pending"}},
			map[string]any{"op": "update", "table": "checkout_sessions", "model": "CheckoutSession", "id": checkout, "data": map[string]any{"needs_review": true}},
		}})
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	req := request("review:"+review, review, "payment-1")
	start := make(chan struct{})
	results := make(chan []byte, 2)
	for i := 0; i < 2; i++ {
		go func() { <-start; results <- executeDataBatch(context.Background(), inv, req) }()
	}
	close(start)
	for i := 0; i < 2; i++ {
		out := <-results
		if !unmarshalBatch(t, out).Success {
			t.Fatalf("same payment retry: %s", out)
		}
	}
	var count int64
	var needsReview bool
	if err := db.Table("physical_payment_reviews").Count(&count).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Raw(`SELECT needs_review FROM checkout_sessions WHERE id = ?`, checkout).Scan(&needsReview).Error; err != nil {
		t.Fatal(err)
	}
	if count != 1 || !needsReview {
		t.Fatalf("reviews=%d needs_review=%v", count, needsReview)
	}
	actorCtx := dynamic.WithActorID(context.Background(), uuid.NewString())
	if out := executeDataBatch(actorCtx, inv, req); unmarshalBatch(t, out).Success || unmarshalBatch(t, out).Error.Code != "idempotency_conflict" {
		t.Fatalf("different actor must conflict before the scoped reread: %s", out)
	}
	second := uuid.NewString()
	if out := executeDataBatch(context.Background(), inv, request("review:"+second, second, "payment-2")); !unmarshalBatch(t, out).Success {
		t.Fatalf("second payment: %s", out)
	}
	duplicate := uuid.NewString()
	if out := executeDataBatch(context.Background(), inv, request("duplicate:"+duplicate, duplicate, "payment-1")); unmarshalBatch(t, out).Success {
		t.Fatalf("duplicate payment under another key accepted: %s", out)
	}
	denied := testInvocation(db, bus, org, multiWriteEnforcer("physical_payment_reviews"), nil)
	deniedID := uuid.NewString()
	if out := executeDataBatch(context.Background(), denied, request("denied:"+deniedID, deniedID, "payment-3")); unmarshalBatch(t, out).Success {
		t.Fatalf("missing session permission accepted: %s", out)
	}
	foreign := testInvocation(db, bus, uuid.New(), multiWriteEnforcer("checkout_sessions", "physical_payment_reviews"), nil)
	foreignID := uuid.NewString()
	if out := executeDataBatch(context.Background(), foreign, request("foreign:"+foreignID, foreignID, "foreign")); unmarshalBatch(t, out).Success {
		t.Fatalf("foreign checkout accepted: %s", out)
	}
	if err := db.Table("physical_payment_reviews").Count(&count).Error; err != nil {
		t.Fatal(err)
	}
	if count != 2 {
		t.Fatalf("unexpected rows after foreign rollback: %d", count)
	}
}
