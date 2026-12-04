package stockguard

import (
	"errors"
	"strings"
	"testing"
	"time"
)

func TestPublicationIntentStagesOnlyAfterAdoption(t *testing.T) {
	now := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	s := Snapshot{ID: "ac551c17-e7e4-4965-b3c5-8e30f45de147", ProductID: "3b69e59b-8ebf-49e4-8f35-d6135d483303", VariantID: "e347bfa3-4059-40fc-8d8d-b0d8a6e328ec", WarehouseID: "7b125f7e-1753-4201-a482-fb38d02f8d22", ReservedMilli: 5000}
	h := PhysicalHold{ID: "2645bc15-3b9b-45fb-936d-bb64e8366e7b", CartID: "b8efa72c-a3d5-4e1e-b83e-9fbf16ae7b04", SessionID: "08733094-2ef5-41b6-98d8-9661fed4a199", ProductID: s.ProductID, VariantID: s.VariantID, StockCellID: s.ID, QuantityMilli: 5000, Status: "active", ExpiresAt: now.Add(time.Hour)}
	dst := WarehouseHandoff{SalesOrderID: "dbafebc8-d9e9-54d8-ad26-b9bae241d745", SalesOrderItemID: "df4e20e0-8cab-527d-b4a7-626d21447724", WarehouseOrderID: "b092a6ce-d3db-580c-aa39-facc3d594ce4"}
	payload := []byte(`{"channel":"web","external_order_id":"08733094-2ef5-41b6-98d8-9661fed4a199","source":{"addon":"storefront_cart","cart_id":"b8efa72c-a3d5-4e1e-b83e-9fbf16ae7b04"},"payment":{"status":"paid","external_id":"pay1"},"lines":[{"product_id":"3b69e59b-8ebf-49e4-8f35-d6135d483303","variant_id":"e347bfa3-4059-40fc-8d8d-b0d8a6e328ec","qty":5}]}`)
	i, create, err := PreparePublication(s, h, dst, payload, now)
	if err != nil || i.State != PublicationAwaitingTransfer || create.Data["payload_text"] != string(payload) {
		t.Fatalf("prepare: %+v %+v %v", i, create, err)
	}
	muts, err := QueueAfterAdoption(s, h, dst, i, now)
	if err != nil || len(muts) != 3 || muts[0].Data["status"] != "converted" || muts[1].ID != i.ReservationID || muts[2].Expect["state"] != PublicationAwaitingTransfer || muts[2].Data["state"] != PublicationTransferred {
		t.Fatalf("queue: %+v %v", muts, err)
	}
	changed := i
	changed.Payload += " "
	if _, err := QueueAfterAdoption(s, h, dst, changed, now); !errors.Is(err, ErrInvalid) {
		t.Fatalf("changed snapshot: %v", err)
	}
	if _, _, err := PreparePublication(s, h, dst, []byte(strings.Replace(string(payload), `"qty":5`, `"qty":6`, 1)), now); !errors.Is(err, ErrInvalid) {
		t.Fatalf("partial hold: %v", err)
	}
	if _, _, err := PreparePublication(s, h, dst, []byte(strings.Replace(string(payload), `"status":"paid"`, `"status":"pending"`, 1)), now); !errors.Is(err, ErrInvalid) {
		t.Fatalf("unpaid: %v", err)
	}
	oversized := strings.TrimSuffix(string(payload), "}") + `,"padding":"` + strings.Repeat("x", maxPublicationPayload) + `"}`
	if _, _, err := PreparePublication(s, h, dst, []byte(oversized), now); !errors.Is(err, ErrInvalid) {
		t.Fatalf("oversized snapshot: %v", err)
	}
	if _, err := QueueAfterAdoption(s, h, dst, i, h.ExpiresAt); !errors.Is(err, ErrHoldExpired) {
		t.Fatalf("late payment: %v", err)
	}
	if _, err := ReviewUnavailableHold(h, dst, i, now); !errors.Is(err, ErrNotExpired) {
		t.Fatalf("premature review: %v", err)
	}
	review, err := ReviewUnavailableHold(h, dst, i, h.ExpiresAt)
	if err != nil || review.Expect["state"] != PublicationAwaitingTransfer || review.Data["state"] != PublicationReviewRequired {
		t.Fatalf("review: %+v %v", review, err)
	}
}
