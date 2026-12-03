package stockguard

import (
	"errors"
	"strings"
	"time"
)

var (
	ErrNotExpired = errors.New("physical hold has not expired")
	ErrNotActive  = errors.New("physical hold is not active")
)

// PhysicalHold is the trusted, persisted association between a checkout hold
// and the exact cell whose reserved counter includes QuantityMilli. The field
// physical_stock_cell_id requires the storefront_cart migration. IDs and
// quantities must come from the server, never a
// buyer. storefront_cart stores hold quantities as integers, so only whole
// units are accepted. A hold covers one cell; splitting needs separate holds.
type PhysicalHold struct {
	ID, CartID, SessionID, ProductID, VariantID, StockCellID string
	QuantityMilli                                            int64
	Status                                                   string
	ExpiresAt                                                time.Time
}

type ReleaseReason string

const (
	Expire ReleaseReason = "expire"
	Cancel ReleaseReason = "cancel"
)

// CreateHold builds ONE atomic batch: a stock CAS and the corresponding hold.
// The caller must check host capabilities and submit with a stable operation
// key and exactly the same bytes on uncertain replay. The host must advertise
// require_future; old hosts may silently ignore that field. It must not be deployed
// until readers and the full payment/warehouse lifecycle support this marker.
func CreateHold(s Snapshot, h PhysicalHold, now time.Time) ([]Mutation, error) {
	if !validHoldIdentity(s, h) || strings.TrimSpace(h.CartID) == "" || strings.TrimSpace(h.SessionID) == "" ||
		h.Status != "active" || now.IsZero() || h.ExpiresAt.IsZero() || !h.ExpiresAt.After(now) {
		return nil, ErrInvalid
	}
	stock, err := StrictVariant(s, h.QuantityMilli)
	if err != nil {
		return nil, err
	}
	hold := Mutation{Op: "create", Table: "stock_holds", Model: "StockHold", ID: h.ID, RequireFuture: "expires_at",
		Data: map[string]any{"cart_id": h.CartID, "checkout_session_id": h.SessionID,
			"product_id": h.ProductID, "variant_id": h.VariantID, "physical_stock_cell_id": h.StockCellID,
			"quantity": h.QuantityMilli / 1000, "status": "active", "expires_at": h.ExpiresAt.UTC().Format(time.RFC3339Nano)}}
	return []Mutation{stock, hold}, nil
}

// ReleaseHold constructs the atomic transition active -> released plus the
// physical counter decrement. Both rows are conditional; a stale snapshot or
// simultaneous conversion, extension, cancellation or expiry fails the whole
// batch. After a confirmed conflict the caller must reread; after an unknown
// outcome replay the identical batch and operation key. An already released or
// converted row is not automatically proof that this caller released it.
// Expire requires the host's require_expired capability: PostgreSQL decides
// under the hold lock. The caller clock is only an early rejection.
func ReleaseHold(s Snapshot, h PhysicalHold, reason ReleaseReason, now time.Time) ([]Mutation, error) {
	if !validHoldIdentity(s, h) || (reason != Expire && reason != Cancel) || now.IsZero() || h.ExpiresAt.IsZero() {
		return nil, ErrInvalid
	}
	if h.Status != "active" {
		return nil, ErrNotActive
	}
	if reason == Expire && now.Before(h.ExpiresAt) {
		return nil, ErrNotExpired
	}
	if s.ReservedMilli < h.QuantityMilli || s.ReservedMilli > 1_000_000_000_000 {
		return nil, ErrInvalid
	}
	stock := Mutation{Op: "update", Table: "stock", Model: "Stock", ID: s.ID,
		Expect: map[string]any{"product_id": s.ProductID, "variant_id": s.VariantID, "warehouse_id": s.WarehouseID,
			"reserved": decimal(s.ReservedMilli)}, Data: map[string]any{"reserved": decimal(s.ReservedMilli - h.QuantityMilli)}}
	hold := Mutation{Op: "update", Table: "stock_holds", Model: "StockHold", ID: h.ID,
		Expect: map[string]any{"product_id": h.ProductID, "variant_id": h.VariantID, "physical_stock_cell_id": h.StockCellID,
			"quantity": h.QuantityMilli / 1000, "status": "active", "expires_at": h.ExpiresAt.UTC().Format(time.RFC3339Nano)},
		Data: map[string]any{"status": "released"}}
	if reason == Expire {
		hold.RequireExpired = "expires_at"
	}
	// Same lock order as CreateHold for the stock row; rollback if hold changed.
	return []Mutation{stock, hold}, nil
}

func validHoldIdentity(s Snapshot, h PhysicalHold) bool {
	return strings.TrimSpace(s.ID) != "" && strings.TrimSpace(s.ProductID) != "" &&
		strings.TrimSpace(s.VariantID) != "" && strings.TrimSpace(s.WarehouseID) != "" &&
		strings.TrimSpace(h.ID) != "" && h.StockCellID == s.ID && h.ProductID == s.ProductID &&
		h.VariantID == s.VariantID && h.QuantityMilli > 0 && h.QuantityMilli <= 1_000_000_000_000 && h.QuantityMilli%1000 == 0
}
