package stockguard

import (
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
)

var ErrHoldExpired = errors.New("physical hold expired; payment requires reconciliation")

// WarehouseHandoff identifies an already-created, trusted order and line.
// It only supports a complete single-cell hold for a single order line.
type WarehouseHandoff struct {
	SalesOrderID, SalesOrderItemID, WarehouseOrderID string
}

// AdoptHold constructs a single atomic batch that transfers the existing
// reservation to warehouse without changing stock.reserved. The deterministic
// reservation ID matches warehouse.stock_allocate's ID for the order line.
// The caller must ensure the order, line, warehouse header, quantity and hold
// belong together and that fulfillment cannot race ahead of this batch. The
// batch does not lock or reread stock: the caller must establish that s is the
// correct tenant's cell and that all writers preserve hold ownership.
//
// The host must advertise require_future, which checks the persisted expiry
// against PostgreSQL clock_timestamp() under the row lock. The caller's clock
// provides an additional early rejection, never the final expiry decision.
// Once expired, never create an order or
// promise the stock on this basis: record the confirmed payment for manual
// reconciliation or refund instead. A stale active hold, including one released
// concurrently, fails the conditional update and rolls back the reservation.
// An uncertain result requires the identical batch and operation key on retry.
// This experimental helper is not connected to checkout or warehouse.
func AdoptHold(s Snapshot, h PhysicalHold, dst WarehouseHandoff, now time.Time) ([]Mutation, error) {
	lineID, err := uuid.Parse(dst.SalesOrderItemID)
	if err != nil || lineID == uuid.Nil || strings.ToLower(dst.SalesOrderItemID) != lineID.String() || !nonzeroUUID(dst.SalesOrderID) || !nonzeroUUID(dst.WarehouseOrderID) ||
		!validHoldIdentity(s, h) || !nonzeroUUID(h.CartID) || !nonzeroUUID(h.SessionID) ||
		now.IsZero() || h.ExpiresAt.IsZero() || s.ReservedMilli < h.QuantityMilli || s.ReservedMilli > 1_000_000_000_000 {
		return nil, ErrInvalid
	}
	if h.Status != "active" {
		return nil, ErrNotActive
	}
	if !now.Before(h.ExpiresAt) {
		return nil, ErrHoldExpired
	}
	reservationID := uuid.NewSHA1(lineID, []byte("warehouse:stock_allocate")).String()
	hold := Mutation{Op: "update", Table: "stock_holds", Model: "StockHold", ID: h.ID, RequireFuture: "expires_at",
		Expect: map[string]any{"cart_id": h.CartID, "checkout_session_id": h.SessionID,
			"product_id": h.ProductID, "variant_id": h.VariantID, "physical_stock_cell_id": h.StockCellID,
			"quantity": h.QuantityMilli / 1000, "status": "active", "expires_at": h.ExpiresAt.UTC().Format(time.RFC3339Nano)},
		Data: map[string]any{"status": "converted"}}
	reservation := Mutation{Op: "create", Table: "stock_reservations", Model: "StockReservation", ID: reservationID,
		Data: map[string]any{"sales_order_id": dst.SalesOrderID, "sales_order_item_id": dst.SalesOrderItemID,
			"warehouse_order_id": dst.WarehouseOrderID, "warehouse_id": s.WarehouseID,
			"product_id": h.ProductID, "variant_id": h.VariantID, "quantity": decimal(h.QuantityMilli),
			"status": "reserved", "reserved_at": now.UTC().Format(time.RFC3339Nano)}}
	return []Mutation{hold, reservation}, nil
}

func nonzeroUUID(value string) bool {
	id, err := uuid.Parse(value)
	return err == nil && id != uuid.Nil
}
