package stockguard

import (
	"bytes"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
)

const (
	PublicationAwaitingTransfer = "awaiting_transfer"
	PublicationTransferred      = "transfer_recorded"
	PublicationReviewRequired   = "review_required"
	// The host limits the entire encoded data_batch to 64 KiB. An 8 KiB
	// snapshot leaves room for JSON escaping, identity fields and mutations.
	maxPublicationPayload = 8 * 1024
)

// PublicationIntent is the immutable single-line order snapshot and ownership
// identity held by the experimental coordinator. It is not an outbox event.
type PublicationIntent struct {
	ID, SessionID, HoldID, OrderID, OrderItemID, WarehouseOrderID, ReservationID string
	Payload, PayloadHash, State                                                  string
}

// PreparePublication builds a deterministic, durable intent. Its caller must
// use one stable operation key and identical batch bytes on uncertain replay.
// The line, header and payment remain the caller's responsibility; this does
// not create an order, reserve stock or publish an event.
func PreparePublication(s Snapshot, h PhysicalHold, dst WarehouseHandoff, payload []byte, now time.Time) (PublicationIntent, Mutation, error) {
	adoption, err := AdoptHold(s, h, dst, now)
	if err != nil {
		return PublicationIntent{}, Mutation{}, err
	}
	if !nonzeroUUID(h.ID) || !nonzeroUUID(h.SessionID) || !nonzeroUUID(h.CartID) || len(payload) == 0 || len(payload) > maxPublicationPayload {
		return PublicationIntent{}, Mutation{}, ErrInvalid
	}
	if err := validatePublicationPayload(payload, h, dst); err != nil {
		return PublicationIntent{}, Mutation{}, err
	}
	orderID, _ := uuid.Parse(dst.SalesOrderID)
	id := uuid.NewSHA1(orderID, []byte("stockguard:publication-intent:v1")).String()
	hash := fmt.Sprintf("%x", sha256.Sum256(payload))
	i := PublicationIntent{ID: id, SessionID: h.SessionID, HoldID: h.ID, OrderID: dst.SalesOrderID,
		OrderItemID: dst.SalesOrderItemID, WarehouseOrderID: dst.WarehouseOrderID,
		ReservationID: adoption[1].ID, Payload: string(payload), PayloadHash: hash, State: PublicationAwaitingTransfer}
	create := Mutation{Op: "create", Table: "physical_order_publications", Model: "PhysicalOrderPublication", ID: id,
		Data: map[string]any{"checkout_id": i.SessionID, "hold_id": i.HoldID, "sales_order_id": i.OrderID,
			"sales_order_item_id": i.OrderItemID, "warehouse_order_id": i.WarehouseOrderID,
			"reservation_id": i.ReservationID, "payload_text": i.Payload, "payload_sha256": i.PayloadHash, "state": i.State}}
	return i, create, nil
}

// QueueAfterAdoption returns ONE batch: hold conversion, warehouse reservation
// and awaiting_transfer -> transfer_recorded. No publication may run on the
// prior state. A stale intent, cancellation, duplicate reservation or expired
// hold prevents the whole transition. It only supports one hold/order line.
// The caller must verify the preexisting order/line/header and payment in the
// same tenant, and ensure every writer preserves reservation ownership.
func QueueAfterAdoption(s Snapshot, h PhysicalHold, dst WarehouseHandoff, i PublicationIntent, now time.Time) ([]Mutation, error) {
	expected, _, err := PreparePublication(s, h, dst, []byte(i.Payload), now)
	if err != nil {
		return nil, err
	}
	if i != expected {
		return nil, ErrInvalid
	}
	muts, err := AdoptHold(s, h, dst, now)
	if err != nil {
		return nil, err
	}
	muts = append(muts, Mutation{Op: "update", Table: "physical_order_publications", Model: "PhysicalOrderPublication", ID: i.ID,
		Expect: publicationExpect(i),
		Data:   map[string]any{"state": PublicationTransferred}})
	return muts, nil
}

// ReviewUnavailableHold blocks publication when a verified payment no longer
// has an eligible hold. The caller must also durably record the verified payment
// for reconciliation. This only records a review state: it never refunds,
// emits an order, releases stock, or proves that the payment is authentic.
// A competing adoption must condition on the same prior state, so both cannot
// succeed. Expiry uses the trusted caller clock, not database time.
func ReviewUnavailableHold(h PhysicalHold, dst WarehouseHandoff, i PublicationIntent, now time.Time) (Mutation, error) {
	order, err := uuid.Parse(dst.SalesOrderID)
	if err != nil || order == uuid.Nil || now.IsZero() || h.ExpiresAt.IsZero() ||
		i.State != PublicationAwaitingTransfer || i.SessionID != h.SessionID || i.HoldID != h.ID ||
		i.OrderID != dst.SalesOrderID || i.OrderItemID != dst.SalesOrderItemID || i.WarehouseOrderID != dst.WarehouseOrderID ||
		i.ID != uuid.NewSHA1(order, []byte("stockguard:publication-intent:v1")).String() ||
		i.PayloadHash != fmt.Sprintf("%x", sha256.Sum256([]byte(i.Payload))) || len(i.Payload) == 0 || len(i.Payload) > maxPublicationPayload ||
		validatePublicationPayload([]byte(i.Payload), h, dst) != nil {
		return Mutation{}, ErrInvalid
	}
	line, err := uuid.Parse(dst.SalesOrderItemID)
	if err != nil || i.ReservationID != uuid.NewSHA1(line, []byte("warehouse:stock_allocate")).String() {
		return Mutation{}, ErrInvalid
	}
	if h.Status != "released" && now.Before(h.ExpiresAt) {
		return Mutation{}, ErrNotExpired
	}
	return Mutation{Op: "update", Table: "physical_order_publications", Model: "PhysicalOrderPublication", ID: i.ID,
		Expect: publicationExpect(i), Data: map[string]any{"state": PublicationReviewRequired}}, nil
}

func publicationExpect(i PublicationIntent) map[string]any {
	return map[string]any{"state": PublicationAwaitingTransfer, "checkout_id": i.SessionID, "hold_id": i.HoldID,
		"sales_order_id": i.OrderID, "sales_order_item_id": i.OrderItemID, "warehouse_order_id": i.WarehouseOrderID,
		"reservation_id": i.ReservationID, "payload_text": i.Payload, "payload_sha256": i.PayloadHash}
}

func validatePublicationPayload(raw []byte, h PhysicalHold, dst WarehouseHandoff) error {
	var p struct {
		Channel         string `json:"channel"`
		ExternalOrderID string `json:"external_order_id"`
		Payment         struct {
			Status     string `json:"status"`
			ExternalID string `json:"external_id"`
		} `json:"payment"`
		Lines []struct {
			ProductID string      `json:"product_id"`
			VariantID string      `json:"variant_id"`
			Qty       json.Number `json:"qty"`
		} `json:"lines"`
		RawSource struct {
			Addon  string `json:"addon"`
			CartID string `json:"cart_id"`
		} `json:"source"`
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if !json.Valid(raw) || dec.Decode(&p) != nil || p.Channel != "web" || p.ExternalOrderID != h.SessionID || p.RawSource.Addon != "storefront_cart" || p.RawSource.CartID != h.CartID || p.Payment.Status != "paid" || strings.TrimSpace(p.Payment.ExternalID) == "" || len(p.Lines) != 1 {
		return ErrInvalid
	}
	qty, err := strconv.ParseInt(string(p.Lines[0].Qty), 10, 64)
	if err != nil || qty != h.QuantityMilli/1000 || p.Lines[0].ProductID != h.ProductID || p.Lines[0].VariantID != h.VariantID {
		return ErrInvalid
	}
	// Match channel_orders' sales-order ID and customers' single-line ID.
	sum := sha1.Sum([]byte("sales-order-from-channel\x00web|" + h.SessionID))
	var order uuid.UUID
	copy(order[:], sum[:16])
	order[6] = order[6]&0x0f | 0x50
	order[8] = order[8]&0x3f | 0x80
	line := uuid.NewSHA1(order, []byte("channel-line:0:"+h.ProductID))
	if !strings.EqualFold(order.String(), dst.SalesOrderID) || !strings.EqualFold(line.String(), dst.SalesOrderItemID) {
		return ErrInvalid
	}
	return nil
}
