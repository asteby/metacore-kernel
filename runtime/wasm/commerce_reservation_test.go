package wasm

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"

	"github.com/asteby/metacore-kernel/guest"
	"github.com/google/uuid"
)

func TestCommerceReservationInputFailsClosed(t *testing.T) {
	product, variant, cell := uuid.NewString(), uuid.NewString(), uuid.NewString()
	guard := json.RawMessage(fmt.Sprintf(`{"product_id":%q,"variant_id":%q,"cell_id":%q}`, product, variant, cell))
	mutation := func(raw string) dataMutateRequest {
		var m dataMutateRequest
		if err := json.Unmarshal([]byte(raw), &m); err != nil {
			t.Fatal(err)
		}
		return m
	}
	valid := mutation(fmt.Sprintf(`{"op":"update","table":"stock","id":%q,"inc":{"reserved":1}}`, cell))
	if _, err := prepareCommerceReservation(guard, []dataMutateRequest{valid}); err != nil {
		t.Fatal(err)
	}
	for name, m := range map[string]dataMutateRequest{
		"wrong_cell":      mutation(fmt.Sprintf(`{"op":"update","table":"stock","id":%q,"inc":{"reserved":1}}`, uuid.NewString())),
		"negative":        mutation(fmt.Sprintf(`{"op":"update","table":"stock","id":%q,"inc":{"reserved":-1}}`, cell)),
		"zero":            mutation(fmt.Sprintf(`{"op":"update","table":"stock","id":%q,"inc":{"reserved":0}}`, cell)),
		"extra_increment": mutation(fmt.Sprintf(`{"op":"update","table":"stock","id":%q,"inc":{"reserved":1,"quantity":1}}`, cell)),
		"absolute":        mutation(fmt.Sprintf(`{"op":"update","table":"stock","id":%q,"data":{"reserved":1}}`, cell)),
		"too_precise":     mutation(fmt.Sprintf(`{"op":"update","table":"stock","id":%q,"inc":{"reserved":0.0001}}`, cell)),
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := prepareCommerceReservation(guard, []dataMutateRequest{m}); err == nil {
				t.Fatal("accepted invalid reservation")
			}
		})
	}
	if _, err := prepareCommerceReservation(guard, []dataMutateRequest{valid, valid}); err == nil {
		t.Fatal("accepted multiple stock mutations")
	}
	if _, err := prepareCommerceReservation(json.RawMessage(`null`), []dataMutateRequest{valid}); err == nil {
		t.Fatal("accepted null guard")
	}
	if _, err := prepareCommerceReservation(json.RawMessage(fmt.Sprintf(`{"product_id":%q,"variant_id":%q,"unknown":1}`, product, variant)), []dataMutateRequest{valid}); err == nil {
		t.Fatal("accepted unknown guard field")
	}
	logicalGuard := json.RawMessage(fmt.Sprintf(`{"product_id":%q,"variant_id":%q}`, product, variant))
	logical := mutation(fmt.Sprintf(`{"op":"create","table":"stock_holds","require_future":"expires_at","data":{"product_id":%q,"variant_id":%q,"quantity":1,"status":"active","expires_at":"2099-01-01T00:00:00Z"}}`, product, variant))
	if _, err := prepareCommerceReservation(logicalGuard, []dataMutateRequest{logical}); err != nil {
		t.Fatal(err)
	}
	physicalHold := logical
	physicalHold.Data = map[string]json.RawMessage{}
	for k, v := range logical.Data {
		physicalHold.Data[k] = v
	}
	physicalHold.Data["physical_stock_cell_id"] = json.RawMessage(`"` + cell + `"`)
	if _, err := prepareCommerceReservation(guard, []dataMutateRequest{valid, physicalHold}); err != nil {
		t.Fatal(err)
	}
	physicalHold.Data["quantity"] = json.RawMessage(`2`)
	if _, err := prepareCommerceReservation(guard, []dataMutateRequest{valid, physicalHold}); err == nil {
		t.Fatal("accepted mismatched physical hold quantity")
	}
	for name, change := range map[string]func(*dataMutateRequest){
		"missing_future":  func(m *dataMutateRequest) { m.RequireFuture = "" },
		"wrong_variant":   func(m *dataMutateRequest) { m.Data["variant_id"] = json.RawMessage(`"` + uuid.NewString() + `"`) },
		"physical_marker": func(m *dataMutateRequest) { m.Data["physical_stock_cell_id"] = json.RawMessage(`"` + cell + `"`) },
		"quota":           func(m *dataMutateRequest) { m.Data["quota_owner"] = json.RawMessage(`"product"`) },
		"fractional":      func(m *dataMutateRequest) { m.Data["quantity"] = json.RawMessage(`0.5`) },
	} {
		t.Run(name, func(t *testing.T) {
			m := logical
			m.Data = map[string]json.RawMessage{}
			for k, v := range logical.Data {
				m.Data[k] = v
			}
			change(&m)
			if _, err := prepareCommerceReservation(logicalGuard, []dataMutateRequest{m}); err == nil {
				t.Fatal("accepted unsafe logical hold")
			}
		})
	}
}

func TestCommerceReservationCapabilityNegotiation(t *testing.T) {
	probe := executeDataBatch(context.Background(), &invocation{}, []byte(guest.DataBatchCapabilitiesProbe))
	if err := guest.RequireDataBatchCapabilities(probe, "commerce_reservation_v1"); err == nil {
		t.Fatal("non-PostgreSQL host advertised reservation capability")
	}
	old := []byte(`{"success":true,"data":{"probe":"data_batch_capabilities_v1","capabilities":{"expect":true,"operation_key":true,"require_future":true}}}`)
	if err := guest.RequireDataBatchCapabilities(old, "commerce_reservation_v1"); err == nil {
		t.Fatal("old host accepted")
	}
	db, _, cleanup := newMockGorm(t)
	defer cleanup()
	probe = executeDataBatch(context.Background(), &invocation{db: db}, []byte(guest.DataBatchCapabilitiesProbe))
	if err := guest.RequireDataBatchCapabilities(probe, "commerce_reservation_v1"); err != nil {
		t.Fatalf("PostgreSQL capability: %s %v", probe, err)
	}
}
