package wasm

import (
	"context"
	"fmt"
	"testing"

	"github.com/asteby/metacore-kernel/idempotency"
	"github.com/google/uuid"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

func TestBatchOperationKeyReplayAndConflict(t *testing.T) {
	db, err := gorm.Open(sqlite.Open("file:batch_"+uuid.NewString()+"?mode=memory&cache=shared"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	store, err := idempotency.NewGormStore(db, idempotency.GormStoreOptions{CleanupInterval: -1})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := db.Exec(`CREATE TABLE holds (id text PRIMARY KEY, organization_id text, status text, created_at datetime, updated_at datetime, deleted_at datetime)`).Error; err != nil {
		t.Fatal(err)
	}
	org, id := uuid.New(), uuid.NewString()
	if err := db.Exec(`INSERT INTO holds (id,organization_id,status) VALUES (?,?,?)`, id, org.String(), "active").Error; err != nil {
		t.Fatal(err)
	}
	bus, events, _ := captureBus(t, "inventory.*")
	inv := testInvocation(db, bus, org, multiWriteEnforcer("holds"), nil)
	request := fmt.Sprintf(`{"operation_key":"op-1","mutations":[{"op":"update","table":"holds","model":"Hold","id":%q,"expect":{"status":"active","deleted_at":null},"data":{"status":"confirmed"}}]}`, id)
	first := executeDataBatch(context.Background(), inv, []byte(request))
	if env := unmarshalBatch(t, first); !env.Success {
		t.Fatalf("first: %s", first)
	}
	again := executeDataBatch(context.Background(), inv, []byte(request))
	if string(first) != string(again) {
		t.Fatalf("replay differs: %s / %s", first, again)
	}
	changed := fmt.Sprintf(`{"operation_key":"op-1","mutations":[{"op":"update","table":"holds","model":"Hold","id":%q,"data":{"status":"released"}}]}`, id)
	out := executeDataBatch(context.Background(), inv, []byte(changed))
	if env := unmarshalBatch(t, out); env.Success || env.Error.Code != "idempotency_conflict" {
		t.Fatalf("conflict: %s", out)
	}
	if len(events()) != 1 {
		t.Fatalf("want one event, got %d", len(events()))
	}
	var status string
	if err := db.Raw(`SELECT status FROM holds WHERE id = ?`, id).Scan(&status).Error; err != nil || status != "confirmed" {
		t.Fatalf("status=%s err=%v", status, err)
	}
	stale := fmt.Sprintf(`{"operation_key":"op-2","mutations":[{"op":"update","table":"holds","model":"Hold","id":%q,"expect":{"status":"active"},"data":{"status":"released"}}]}`, id)
	out = executeDataBatch(context.Background(), inv, []byte(stale))
	if env := unmarshalBatch(t, out); env.Success || env.Error.Code != "condition_failed" {
		t.Fatalf("stale: %s", out)
	}
	corrected := fmt.Sprintf(`{"operation_key":"op-2","mutations":[{"op":"update","table":"holds","model":"Hold","id":%q,"expect":{"status":"confirmed"},"data":{"status":"released"}}]}`, id)
	out = executeDataBatch(context.Background(), inv, []byte(corrected))
	if env := unmarshalBatch(t, out); !env.Success {
		t.Fatalf("retry after rollback: %s", out)
	}
}
