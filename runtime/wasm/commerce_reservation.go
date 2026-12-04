package wasm

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"math/big"
	"strings"

	"github.com/asteby/metacore-kernel/dynamic"
	"github.com/asteby/metacore-kernel/security"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

// commerceReservationV1 is deliberately opt-in. It serializes participating
// writers, not arbitrary SQL or old addons. Callers must probe the serving
// host and all stock consumers must migrate before physical checkout is enabled.
type commerceReservationV1 struct {
	ProductID string `json:"product_id"`
	VariantID string `json:"variant_id"`
	CellID    string `json:"cell_id,omitempty"`
	amount    string
}

func prepareCommerceReservation(raw json.RawMessage, muts []dataMutateRequest) (*commerceReservationV1, error) {
	if string(raw) == "null" {
		return nil, fmt.Errorf("reservation guard cannot be null")
	}
	var g commerceReservationV1
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if err := d.Decode(&g); err != nil {
		return nil, fmt.Errorf("invalid reservation guard")
	}
	for _, id := range []*string{&g.ProductID, &g.VariantID} {
		u, err := uuid.Parse(*id)
		if err != nil || u == uuid.Nil {
			return nil, fmt.Errorf("product and variant UUID required")
		}
		*id = u.String()
	}
	if g.CellID != "" {
		u, err := uuid.Parse(g.CellID)
		if err != nil || u == uuid.Nil {
			return nil, fmt.Errorf("invalid stock cell")
		}
		g.CellID = u.String()
	}
	var stock, hold *dataMutateRequest
	for i := range muts {
		m := &muts[i]
		if m.Table == "warehouses" && m.Op != "assert" {
			return nil, fmt.Errorf("guarded batch cannot modify warehouses")
		}
		switch m.Table {
		case "stock":
			if stock != nil {
				return nil, fmt.Errorf("multiple stock mutations unsupported")
			}
			stock = m
		case "stock_holds":
			if hold != nil {
				return nil, fmt.Errorf("multiple hold mutations unsupported")
			}
			hold = m
		}
	}
	var amount json.RawMessage
	if g.CellID != "" {
		if stock == nil || stock.Op != "update" || !strings.EqualFold(stock.ID, g.CellID) || len(stock.Data) != 0 || len(stock.Inc) != 1 || stock.Inc["reserved"] == nil {
			return nil, fmt.Errorf("physical reservation requires a single reserved increment")
		}
		amount = stock.Inc["reserved"]
	} else {
		if stock != nil || hold == nil {
			return nil, fmt.Errorf("logical reservation requires exactly one hold")
		}
		amount = hold.Data["quantity"]
	}
	if hold != nil {
		if hold.Op != "create" || len(hold.Inc) != 0 || hold.RequireFuture != "expires_at" {
			return nil, fmt.Errorf("reservation hold must be future-guarded")
		}
		str := func(k string) string { var s string; _ = json.Unmarshal(hold.Data[k], &s); return s }
		if !strings.EqualFold(str("product_id"), g.ProductID) || !strings.EqualFold(str("variant_id"), g.VariantID) || str("status") != "active" {
			return nil, fmt.Errorf("hold identity or status mismatch")
		}
		if q := hold.Data["quota_owner"]; q != nil && string(q) != "null" {
			return nil, fmt.Errorf("quota hold unsupported")
		}
		marker := hold.Data["physical_stock_cell_id"]
		if g.CellID == "" && marker != nil && string(marker) != "null" {
			return nil, fmt.Errorf("logical hold has physical marker")
		}
		if g.CellID != "" && !strings.EqualFold(str("physical_stock_cell_id"), g.CellID) {
			return nil, fmt.Errorf("physical hold cell mismatch")
		}
	}
	// Numeric precision is bounded and never passes through float arithmetic.
	a := string(amount)
	n, ok := new(big.Rat).SetString(a)
	if !ok || n.Sign() <= 0 || n.Cmp(big.NewRat(1_000_000_000, 1)) > 0 {
		return nil, fmt.Errorf("invalid reservation amount")
	}
	// Hold quantities are integer in the installed schema. Fractional physical
	// reservations need a separate precision contract before they can join it.
	if !n.IsInt() {
		return nil, fmt.Errorf("unsupported reservation precision")
	}
	if hold != nil {
		hq, ok := new(big.Rat).SetString(string(hold.Data["quantity"]))
		if !ok || !hq.IsInt() || hq.Cmp(n) != 0 {
			return nil, fmt.Errorf("hold quantity must match reservation")
		}
	}
	g.amount = a
	return &g, nil
}

func commerceReservationScope(ctx context.Context, inv *invocation) error {
	if inv.enforcer == nil || inv.enforcer.Mode() != security.ModeEnforce || inv.enforcer.LookupCapabilities == nil {
		return fmt.Errorf("strict capability enforcement required")
	}
	caps := inv.enforcer.LookupCapabilities(inv.addonKey)
	if caps == nil {
		return fmt.Errorf("capabilities unavailable")
	}
	for _, table := range []string{"stock", "stock_holds", "warehouses"} {
		if err := caps.CanReadModel(table); err != nil {
			return err
		}
	}
	if inv.ownerPolicyFor(ctx).active {
		return fmt.Errorf("owner-scoped reservation unsupported")
	}
	if s, ok := dynamic.EntityScopeFromContext(ctx); ok && (s.Restricted || s.Unresolved) {
		return fmt.Errorf("restricted entity reservation unsupported")
	}
	if dynamic.EntityIDFromContext(ctx) != "" || dynamic.BranchIDFromContext(ctx) != "" {
		return fmt.Errorf("entity or branch reservation unsupported")
	}
	if inv.db == nil || inv.db.Dialector == nil || inv.db.Dialector.Name() != "postgres" {
		return fmt.Errorf("PostgreSQL required")
	}
	return nil
}

// lockCommerceReservation checks the current database state after taking the
// product lock. It runs inside the same READ COMMITTED transaction as the
// checked mutation. A legacy writer can still bypass this opt-in protocol.
func lockCommerceReservation(work *gorm.DB, inv *invocation, g *commerceReservationV1) (string, error) {
	var isolation string
	if err := work.Raw(`SHOW transaction_isolation`).Row().Scan(&isolation); err != nil || isolation != "read committed" {
		return "reservation_unavailable", fmt.Errorf("READ COMMITTED transaction required")
	}
	if err := work.Exec(`SELECT pg_advisory_xact_lock(hashtextextended('commerce-reservation-v1:' || ?::text || ':' || ?::text, 0))`, inv.orgID, g.ProductID).Error; err != nil {
		return "db_error", err
	}
	names := []string{"stock", "stock_holds", "warehouses"}
	tables := make([]string, 3)
	cols := make([]map[string]bool, 3)
	required := [][]string{{"id", "organization_id", "product_id", "variant_id", "warehouse_id", "quantity", "reserved", "outgoing_transit"}, {"id", "organization_id", "product_id", "variant_id", "quantity", "status", "expires_at", "physical_stock_cell_id"}, {"id", "organization_id", "kind", "deleted_at"}}
	for i, name := range names {
		if inv.resolveTable != nil {
			name = inv.resolveTable(name)
		}
		var err error
		tables[i], err = quoteQualifiedTable(name)
		if err != nil {
			return "reservation_unavailable", err
		}
		cols[i], err = tableColumns(work, tables[i])
		if err != nil {
			return "reservation_unavailable", err
		}
		for _, col := range required[i] {
			if !cols[i][col] {
				return "reservation_unavailable", fmt.Errorf("required source column missing")
			}
		}
	}
	var expiryType string
	if err := work.Raw(`SELECT format_type(atttypid,atttypmod) FROM pg_attribute WHERE attrelid=?::regclass AND attname='expires_at' AND NOT attisdropped`, tables[1]).Row().Scan(&expiryType); err != nil || expiryType != "timestamp with time zone" {
		return "reservation_unavailable", fmt.Errorf("hold expiry must be timestamptz")
	}
	soft := func(i int, alias string) string {
		if cols[i]["deleted_at"] {
			return " AND " + alias + ".deleted_at IS NULL"
		}
		return ""
	}
	// Lock every cell in deterministic order; the common advisory lock also
	// protects the no-cell case and serializes different variants of a product.
	stmt := fmt.Sprintf(`SELECT s.id FROM %s s WHERE s.organization_id=? AND s.product_id=? AND s.variant_id=?%s ORDER BY s.id FOR UPDATE`, tables[0], soft(0, "s"))
	rows, err := work.Raw(stmt, inv.orgID, g.ProductID, g.VariantID).Rows()
	if err != nil {
		return "db_error", err
	}
	for rows.Next() {
		var id string
		if err = rows.Scan(&id); err != nil {
			rows.Close()
			return "db_error", err
		}
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return "db_error", err
	}
	stmt = fmt.Sprintf(`SELECT w.id FROM %s w WHERE w.organization_id=? AND w.id IN (SELECT s.warehouse_id FROM %s s WHERE s.organization_id=? AND s.product_id=? AND s.variant_id=?%s) ORDER BY w.id FOR SHARE`, tables[2], tables[0], soft(0, "s"))
	rows, err = work.Raw(stmt, inv.orgID, inv.orgID, g.ProductID, g.VariantID).Rows()
	if err != nil {
		return "db_error", err
	}
	for rows.Next() {
		var id string
		if err = rows.Scan(&id); err != nil {
			rows.Close()
			return "db_error", err
		}
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return "db_error", err
	}
	// Stock's actual manifest does not enforce a unique cell in every install.
	// Reject ambiguity, invalid rows, unavailable warehouses and any live
	// physical marker until the host can prove ownership of reserved stock.
	stmt = fmt.Sprintf(`WITH cells AS MATERIALIZED (
 SELECT s.*,w.kind,w.id AS wid,w.deleted_at AS wdeleted FROM %s s LEFT JOIN %s w ON w.id=s.warehouse_id AND w.organization_id=s.organization_id
 WHERE s.organization_id=$1 AND s.product_id=$2 AND s.variant_id=$3%s
), relevant AS MATERIALIZED (
 SELECT h.* FROM %s h WHERE h.organization_id=$1 AND h.product_id=$2%s
), active AS MATERIALIZED (
 SELECT * FROM relevant WHERE status='active'
), live AS MATERIALIZED (
 SELECT * FROM active WHERE expires_at>clock_timestamp()
)
SELECT
 EXISTS(SELECT 1 FROM cells WHERE wid IS NULL OR kind NOT IN ('stock','quarantine','') OR quantity IS NULL OR reserved IS NULL OR outgoing_transit IS NULL OR reserved<0 OR outgoing_transit<0),
 EXISTS(SELECT 1 FROM cells GROUP BY warehouse_id HAVING count(*)>1),
 EXISTS(SELECT 1 FROM active WHERE expires_at IS NULL OR quantity<=0 OR quantity IS NULL),
 EXISTS(SELECT 1 FROM live WHERE physical_stock_cell_id IS NOT NULL),
 EXISTS(SELECT 1 FROM relevant WHERE status IS NULL OR status NOT IN ('active','released')),
 COALESCE((SELECT SUM(quantity-reserved-outgoing_transit) FROM cells WHERE wdeleted IS NULL AND (kind IS NULL OR kind IN ('stock',''))),0)::text,
 COALESCE((SELECT SUM(quantity) FROM live WHERE physical_stock_cell_id IS NULL),0)::text,
 COALESCE((SELECT quantity-reserved-outgoing_transit FROM cells WHERE id=$4 AND wdeleted IS NULL AND (kind IS NULL OR kind IN ('stock',''))),0)::text`, tables[0], tables[2], soft(0, "s"), tables[1], soft(1, "h"))
	var invalid, duplicate, badHold, badPhysical, converted bool
	var total, logical, cell string
	if err := work.Raw(stmt, inv.orgID, g.ProductID, g.VariantID, nullableReservationCell(g.CellID)).Row().Scan(&invalid, &duplicate, &badHold, &badPhysical, &converted, &total, &logical, &cell); err != nil {
		return "reservation_unavailable", err
	}
	if invalid || duplicate || badHold || badPhysical || converted {
		return "reservation_unavailable", fmt.Errorf("ambiguous or invalid inventory state")
	}
	t, ok1 := new(big.Rat).SetString(total)
	h, ok2 := new(big.Rat).SetString(logical)
	requested, ok3 := new(big.Rat).SetString(g.amount)
	selected, ok4 := new(big.Rat).SetString(cell)
	if !ok1 || !ok2 || !ok3 || !ok4 {
		return "reservation_unavailable", fmt.Errorf("invalid inventory amount")
	}
	if new(big.Rat).Sub(t, h).Cmp(requested) < 0 || (g.CellID != "" && selected.Cmp(requested) < 0) {
		return "condition_failed", fmt.Errorf("insufficient unreserved stock")
	}
	return "", nil
}

func nullableReservationCell(id string) any {
	if id == "" {
		return nil
	}
	return id
}
