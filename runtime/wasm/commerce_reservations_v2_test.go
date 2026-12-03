package wasm

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"

	"github.com/asteby/metacore-kernel/guest"
	"github.com/google/uuid"
)

func TestCommerceReservationsV2Validation(t *testing.T) {
	p, v1, v2, h1, h2, h3 := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	hold := func(id, variant, qty string) dataMutateRequest {
		var m dataMutateRequest
		raw := fmt.Sprintf(`{"op":"create","table":"stock_holds","id":%q,"require_future":"expires_at","data":{"product_id":%q,"variant_id":%q,"quantity":%s,"status":"active","expires_at":"2099-01-01T00:00:00Z"}}`, id, p, variant, qty)
		if err := json.Unmarshal([]byte(raw), &m); err != nil {
			t.Fatal(err)
		}
		return m
	}
	muts := []dataMutateRequest{hold(h1, v1, "1"), hold(h2, v2, "1"), hold(h3, v1, "2")}
	lines, _ := json.Marshal([]commerceReservationLineV2{{ProductID: p, VariantID: v2, HoldID: h2}, {ProductID: p, VariantID: v1, HoldID: h3}, {ProductID: p, VariantID: v1, HoldID: h1}})
	groups, err := prepareCommerceReservationsV2(lines, muts)
	if err != nil || len(groups) != 2 {
		t.Fatalf("valid cart: %+v %v", groups, err)
	}
	for _, g := range groups {
		if g.VariantID == v1 && g.amount != "3" {
			t.Fatalf("same variant not aggregated: %+v", g)
		}
	}
	if groups[0].ProductID+groups[0].VariantID > groups[1].ProductID+groups[1].VariantID {
		t.Fatal("locks not canonically sorted")
	}
	for _, tc := range []struct {
		name string
		raw  json.RawMessage
		mut  []dataMutateRequest
	}{
		{"missing", lines, muts[:2]},
		{"duplicate", json.RawMessage(fmt.Sprintf(`[{"product_id":%q,"variant_id":%q,"hold_id":%q},{"product_id":%q,"variant_id":%q,"hold_id":%q}]`, p, v1, h1, p, v1, h1)), muts[:2]},
		{"unknown", json.RawMessage(fmt.Sprintf(`[{"product_id":%q,"variant_id":%q,"hold_id":%q,"extra":1}]`, p, v1, h1)), muts[:1]},
		{"mixed_stock", lines, append(append([]dataMutateRequest{}, muts...), dataMutateRequest{Op: "update", Table: "stock"})},
		{"null", json.RawMessage(`null`), muts},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := prepareCommerceReservationsV2(tc.raw, tc.mut); err == nil {
				t.Fatal("unsafe multi-reservation accepted")
			}
		})
	}
}

func TestCommerceReservationsV2Capability(t *testing.T) {
	old := []byte(`{"success":true,"data":{"probe":"data_batch_capabilities_v1","capabilities":{"expect":true,"operation_key":true,"commerce_reservation_v1":true}}}`)
	if guest.RequireDataBatchCapabilities(old, "commerce_reservations_v2") == nil {
		t.Fatal("old host accepted")
	}
	db, _, cleanup := newMockGorm(t)
	defer cleanup()
	response := executeDataBatch(context.Background(), &invocation{db: db}, []byte(guest.DataBatchCapabilitiesProbe))
	if err := guest.RequireDataBatchCapabilities(response, "commerce_reservations_v2"); err != nil {
		t.Fatal(err)
	}
}
