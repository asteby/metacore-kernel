package stockguard

import (
	"errors"
	"testing"
	"time"
)

func TestPhysicalHoldLifecyclePlans(t *testing.T) {
	now := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	s := Snapshot{ID: "cell", ProductID: "p", VariantID: "v", WarehouseID: "w", OnHandMilli: 6000}
	h := PhysicalHold{ID: "h", CartID: "c", SessionID: "s", ProductID: "p", VariantID: "v", StockCellID: "cell", QuantityMilli: 5000, Status: "active", ExpiresAt: now.Add(time.Hour)}
	create, err := CreateHold(s, h, now)
	if err != nil || len(create) != 2 || create[0].Data["reserved"] != "5.000" || create[1].RequireFuture != "expires_at" || create[1].Data["physical_stock_cell_id"] != "cell" || create[1].Data["quantity"] != int64(5) {
		t.Fatalf("create=%+v err=%v", create, err)
	}
	s.ReservedMilli = 5000
	if _, err := ReleaseHold(s, h, Expire, now); !errors.Is(err, ErrNotExpired) {
		t.Fatalf("early expiration: %v", err)
	}
	release, err := ReleaseHold(s, h, Expire, h.ExpiresAt)
	if err != nil || len(release) != 2 || release[0].Data["reserved"] != "0.000" || release[1].RequireExpired != "expires_at" || release[1].Expect["status"] != "active" || release[1].Data["status"] != "released" {
		t.Fatalf("release=%+v err=%v", release, err)
	}
	if m, err := ReleaseHold(s, h, Cancel, now); err != nil || m[1].RequireExpired != "" {
		t.Fatalf("cancel before expiry: %v", err)
	}
	h.Status = "converted"
	if _, err := ReleaseHold(s, h, Cancel, now); !errors.Is(err, ErrNotActive) {
		t.Fatalf("converted hold: %v", err)
	}
	h.Status, h.StockCellID = "active", "other"
	if _, err := ReleaseHold(s, h, Cancel, now); !errors.Is(err, ErrInvalid) {
		t.Fatalf("wrong cell: %v", err)
	}
	h.StockCellID, s.ReservedMilli = "cell", 4999
	if _, err := ReleaseHold(s, h, Cancel, now); !errors.Is(err, ErrInvalid) {
		t.Fatalf("underflow: %v", err)
	}
	h.QuantityMilli, s.ReservedMilli = 1500, 5000
	if _, err := ReleaseHold(s, h, Cancel, now); !errors.Is(err, ErrInvalid) {
		t.Fatalf("fractional cart hold: %v", err)
	}
}
