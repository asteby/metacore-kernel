package stockguard

import (
	"errors"
	"testing"
)

func TestStrictVariant(t *testing.T) {
	s := Snapshot{ID: "cell", ProductID: "p", VariantID: "v", WarehouseID: "w", OnHandMilli: 2500, ReservedMilli: 500, OutgoingMilli: 1000}
	m, err := StrictVariant(s, 1000)
	if err != nil || m.Expect["quantity"] != "2.500" || m.Expect["reserved"] != "0.500" || m.Expect["outgoing_transit"] != "1.000" || m.Expect["variant_id"] != "v" || m.Data["reserved"] != "1.500" {
		t.Fatalf("mutation=%+v err=%v", m, err)
	}
	if _, err := StrictVariant(s, 1001); !errors.Is(err, ErrInsufficient) {
		t.Fatalf("partial allocation must fail: %v", err)
	}
	for _, qty := range []int64{0, -1, 1_000_000_000_001} {
		if _, err := StrictVariant(s, qty); !errors.Is(err, ErrInvalid) {
			t.Fatalf("qty=%d: %v", qty, err)
		}
	}
	s.VariantID = ""
	if _, err := StrictVariant(s, 1); !errors.Is(err, ErrInvalid) {
		t.Fatalf("pool must not be assumed: %v", err)
	}
	s.VariantID, s.ReservedMilli = "v", -1
	if _, err := StrictVariant(s, 1); !errors.Is(err, ErrInvalid) {
		t.Fatalf("negative reserved: %v", err)
	}
}
