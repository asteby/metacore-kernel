package wasm

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/google/uuid"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestEventRowProjectionPostgres(t *testing.T) {
	dsn := os.Getenv("LEAD_PRIVACY_PG_DSN")
	if dsn == "" {
		t.Skip("LEAD_PRIVACY_PG_DSN not set")
	}
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{Logger: logger.Discard})
	if err != nil {
		t.Fatal(err)
	}
	table := "lead_privacy_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	if err = db.Exec(fmt.Sprintf(`CREATE TABLE %s (id uuid PRIMARY KEY, organization_id uuid NOT NULL, email text, utm_source text, created_at timestamptz DEFAULT now(), updated_at timestamptz DEFAULT now())`, table)).Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Exec("DROP TABLE IF EXISTS " + table); raw, _ := db.DB(); raw.Close() })
	org := uuid.New()
	bus, getEvents, _ := captureBus(t, "inventory.*")
	inv := testInvocation(db, bus, org, multiWriteEnforcer("leads"), func(string) string { return table })
	inv.eventRowProjector = func(_ string, row map[string]any) map[string]any { return map[string]any{"id": row["id"]} }
	first := uuid.NewString()
	out := executeDataMutate(context.Background(), inv, []byte(fmt.Sprintf(`{"op":"create","table":"leads","model":"Lead","id":%q,"data":{"email":"lead@example.test","utm_source":"utm-secret"}}`, first)))
	env := unmarshalMutate(t, out)
	if !env.Success || env.Data.After["email"] != "lead@example.test" {
		t.Fatalf("mutation response altered: %s", out)
	}
	second := uuid.NewString()
	out = executeDataBatch(context.Background(), inv, []byte(fmt.Sprintf(`{"mutations":[{"op":"create","table":"leads","model":"Lead","id":%q,"data":{"email":"lead@example.test","utm_source":"utm-secret"}}]}`, second)))
	if !unmarshalBatch(t, out).Success {
		t.Fatalf("batch: %s", out)
	}
	events := getEvents()
	if len(events) != 2 {
		t.Fatalf("events: %d", len(events))
	}
	for _, ev := range events {
		encoded, _ := json.Marshal(ev)
		if strings.Contains(string(encoded), "lead@example.test") || strings.Contains(string(encoded), "utm-secret") || len(ev.After) != 1 || ev.After["id"] == nil {
			t.Fatalf("unsafe event: %s", encoded)
		}
	}
	var count int64
	db.Table(table).Where("email = ? AND utm_source = ?", "lead@example.test", "utm-secret").Count(&count)
	if count != 2 {
		t.Fatalf("persistence changed: %d", count)
	}
}
