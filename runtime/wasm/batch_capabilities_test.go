package wasm

import (
	"context"
	"fmt"
	"testing"

	"github.com/asteby/metacore-kernel/guest"
	"github.com/google/uuid"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

func TestBatchCapabilityProbe(t *testing.T) {
	inv := &invocation{}
	response := executeDataBatch(context.Background(), inv, []byte(guest.DataBatchCapabilitiesProbe))
	if err := guest.RequireDataBatchCapabilities(response, "expect", "operation_key"); err != nil {
		t.Fatalf("%s: %v", response, err)
	}
	if err := guest.RequireDataBatchCapabilities(response, "require_future", "require_expired", "assert_row"); err == nil {
		t.Fatal("host without PostgreSQL advertised require_future")
	}
	oldHost := []byte(`{"success":true,"data":{"probe":"data_batch_capabilities_v1","capabilities":{"expect":true,"operation_key":true}}}`)
	if err := guest.RequireDataBatchCapabilities(oldHost, "expect", "operation_key", "require_future"); err == nil {
		t.Fatal("old host without the time guard must be rejected")
	}
	futureOnly := []byte(`{"success":true,"data":{"probe":"data_batch_capabilities_v1","capabilities":{"expect":true,"operation_key":true,"require_future":true}}}`)
	if err := guest.RequireDataBatchCapabilities(futureOnly, "expect", "operation_key", "require_expired"); err == nil {
		t.Fatal("host without expiry guard accepted")
	}
	db, _, cleanup := newMockGorm(t)
	defer cleanup()
	response = executeDataBatch(context.Background(), &invocation{db: db}, []byte(guest.DataBatchCapabilitiesProbe))
	if err := guest.RequireDataBatchCapabilities(response, "expect", "operation_key", "require_future", "require_expired", "assert_row"); err != nil {
		t.Fatalf("postgres capability: %s: %v", response, err)
	}
	for _, req := range []string{
		`{"abi_probe":"data_batch_capabilities_v1","mutations":null}`,
		`{"abi_probe":"data_batch_capabilities_v1","mutations":[],"operation_key":"x"}`,
		`{"abi_probe":"other","mutations":[]}`,
	} {
		if err := guest.RequireDataBatchCapabilities(executeDataBatch(context.Background(), inv, []byte(req)), "expect"); err == nil {
			t.Errorf("accepted %s", req)
		}
	}
}

func TestFutureGuardFailsClosedOnSQLite(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	org := uuid.New()
	bus, _, _ := captureBus(t, "inventory.*")
	inv := testInvocation(db, bus, org, multiWriteEnforcer("holds"), nil)
	if err := guest.RequireDataBatchCapabilities(executeDataBatch(context.Background(), inv, []byte(guest.DataBatchCapabilitiesProbe)), "require_future"); err == nil {
		t.Fatal("SQLite advertised PostgreSQL time guard")
	}
	if err := guest.RequireDataBatchCapabilities(executeDataBatch(context.Background(), inv, []byte(guest.DataBatchCapabilitiesProbe)), "require_expired"); err == nil {
		t.Fatal("SQLite advertised expiry guard")
	}
	if err := guest.RequireDataBatchCapabilities(executeDataBatch(context.Background(), inv, []byte(guest.DataBatchCapabilitiesProbe)), "assert_row"); err == nil {
		t.Fatal("SQLite advertised row assertion")
	}
	req := fmt.Sprintf(`{"mutations":[{"op":"update","table":"holds","model":"Hold","id":%q,"require_future":"expires_at","data":{"status":"done"}}]}`, uuid.NewString())
	out := executeDataBatch(context.Background(), inv, []byte(req))
	if e := unmarshalBatch(t, out); e.Success || e.Error.Code != "invalid_request" {
		t.Fatalf("SQLite guard: %s", out)
	}
	expiredReq := fmt.Sprintf(`{"mutations":[{"op":"update","table":"holds","model":"Hold","id":%q,"require_expired":"expires_at","data":{"status":"released"}}]}`, uuid.NewString())
	out = executeDataBatch(context.Background(), inv, []byte(expiredReq))
	if e := unmarshalBatch(t, out); e.Success || e.Error.Code != "invalid_request" {
		t.Fatalf("SQLite expired guard: %s", out)
	}
}
