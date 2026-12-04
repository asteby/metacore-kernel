package stockguard

import (
	"errors"
	"testing"
	"time"
)

func TestAdoptHoldContract(t *testing.T) {
	now := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	s := Snapshot{ID: "cell", ProductID: "product", VariantID: "variant", WarehouseID: "warehouse", ReservedMilli: 5000}
	h := PhysicalHold{ID: "hold", CartID: "b8efa72c-a3d5-4e1e-b83e-9fbf16ae7b04", SessionID: "08733094-2ef5-41b6-98d8-9661fed4a199", ProductID: s.ProductID, VariantID: s.VariantID, StockCellID: s.ID, QuantityMilli: 5000, Status: "active", ExpiresAt: now.Add(time.Hour)}
	dst := WarehouseHandoff{SalesOrderID: "03bc6044-9d9e-44c7-b50d-133039d2cfb2", SalesOrderItemID: "63a1ab1e-2045-4ee0-a1f0-c2a613e1199a", WarehouseOrderID: "d8c7a0c9-cd8b-430d-a4ad-7e0806aa3af4"}
	m, err := AdoptHold(s, h, dst, now)
	if err != nil || len(m) != 2 {
		t.Fatalf("adopt: %v %v", m, err)
	}
	if m[0].RequireFuture != "expires_at" || m[0].Expect["status"] != "active" || m[0].Data["status"] != "converted" || m[1].ID != "9b92c444-3295-5f3c-82db-37a502d2a977" || m[1].Data["quantity"] != "5.000" || m[1].Data["warehouse_id"] != s.WarehouseID {
		t.Fatalf("incorrect ownership transfer: %+v", m)
	}
	if _, err := AdoptHold(s, h, dst, h.ExpiresAt); !errors.Is(err, ErrHoldExpired) {
		t.Fatalf("payment at expiry: %v", err)
	}
	h.Status = "released"
	if _, err := AdoptHold(s, h, dst, now); !errors.Is(err, ErrNotActive) {
		t.Fatalf("released hold: %v", err)
	}
	h.Status = "active"
	h.VariantID = "different"
	if _, err := AdoptHold(s, h, dst, now); !errors.Is(err, ErrInvalid) {
		t.Fatalf("variant mismatch: %v", err)
	}
}
