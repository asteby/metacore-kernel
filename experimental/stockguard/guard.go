// Package stockguard builds an experimental, opt-in stock-cell mutation.
// It is not wired to checkout, warehouse, or any other production flow.
package stockguard

import (
	"errors"
	"fmt"
	"strings"
)

var (
	ErrInvalid      = errors.New("invalid stock snapshot or quantity")
	ErrInsufficient = errors.New("insufficient physical stock")
)

// Snapshot is a single exact product/variant/warehouse cell read from the
// database. Quantities must be converted exactly to thousandths; rounding,
// NULL, overflow or more than three nonzero decimal places must be rejected
// by the caller. A cell with unknown lot or quarantine eligibility must not
// be passed here. Org scoping is supplied by the kernel invocation.
type Snapshot struct {
	ID, ProductID, VariantID, WarehouseID     string
	OnHandMilli, ReservedMilli, OutgoingMilli int64
}

// Mutation is the relevant subset of the data_batch mutation ABI. It must be
// submitted with the durable reservation record in the SAME batch. A stale
// snapshot returns condition_failed; reread and rebuild after a conflict.
type Mutation struct {
	Op             string         `json:"op"`
	Table          string         `json:"table"`
	Model          string         `json:"model"`
	ID             string         `json:"id"`
	Expect         map[string]any `json:"expect,omitempty"`
	Data           map[string]any `json:"data,omitempty"`
	RequireFuture  string         `json:"require_future,omitempty"`
	RequireExpired string         `json:"require_expired,omitempty"`
}

// StrictVariant builds a compare-and-set for the full amount, with no
// backorder or partial allocation. It checks all physical counters and cell
// identity under the host's row lock before updating reserved. It does not
// serialize independent holds or writers which bypass this guard, or handle
// lots, pools, expiry, payment, release, fulfillment or idempotency by itself.
func StrictVariant(s Snapshot, qtyMilli int64) (Mutation, error) {
	// Restrict the domain so additions and subtractions cannot overflow.
	const max = int64(1_000_000_000_000)
	if strings.TrimSpace(s.ID) == "" || strings.TrimSpace(s.ProductID) == "" ||
		strings.TrimSpace(s.VariantID) == "" || strings.TrimSpace(s.WarehouseID) == "" ||
		s.OnHandMilli < 0 || s.OnHandMilli > max || s.ReservedMilli < 0 || s.ReservedMilli > max ||
		s.OutgoingMilli < 0 || s.OutgoingMilli > max || qtyMilli <= 0 || qtyMilli > max {
		return Mutation{}, ErrInvalid
	}
	if s.OnHandMilli-s.ReservedMilli-s.OutgoingMilli < qtyMilli {
		return Mutation{}, ErrInsufficient
	}
	return Mutation{
		Op: "update", Table: "stock", Model: "Stock", ID: s.ID,
		Expect: map[string]any{"product_id": s.ProductID, "variant_id": s.VariantID,
			"warehouse_id": s.WarehouseID, "quantity": decimal(s.OnHandMilli),
			"reserved": decimal(s.ReservedMilli), "outgoing_transit": decimal(s.OutgoingMilli)},
		Data: map[string]any{"reserved": decimal(s.ReservedMilli + qtyMilli)},
	}, nil
}

// Strings avoid loss of precision in the ABI's JSON-number-to-float64 decoder;
// PostgreSQL infers numeric from the column when binding these parameters.
func decimal(milli int64) string { return fmt.Sprintf("%d.%03d", milli/1000, milli%1000) }
