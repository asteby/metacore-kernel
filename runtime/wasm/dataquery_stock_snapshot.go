package wasm

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math/big"
	"strings"
	"time"

	"github.com/asteby/metacore-kernel/dynamic"
	"github.com/asteby/metacore-kernel/security"
	"github.com/google/uuid"
)

const (
	commerceSnapshotV1       = "commerce_stock_holds_v1"
	commerceSnapshotProducts = 100
	commerceSnapshotRows     = 4000
)

// executeCommerceStockSnapshot implements a closed read-only projection on
// the existing data_query import. It returns handled=false for legacy reads.
func executeCommerceStockSnapshot(ctx context.Context, inv *invocation, raw []byte) ([]byte, bool) {
	var discriminator map[string]json.RawMessage
	if json.Unmarshal(raw, &discriminator) != nil {
		return nil, false
	}
	_, snapshot := discriminator["snapshot_query"]
	var probe string
	_ = json.Unmarshal(discriminator["abi_probe"], &probe)
	if !snapshot && probe != commerceSnapshotV1 {
		return nil, false
	}
	start := time.Now()
	fail := func(code, msg string) []byte {
		return dataMutateErr(inv.addonKey, code, msg, inv.orgID, start, dynamic.CorrelationIDFromContext(ctx))
	}
	fields, err := snapshotObject(raw)
	if err != nil {
		return fail("invalid_request", err.Error()), true
	}
	if !snapshot {
		if len(fields) != 1 {
			return fail("invalid_request", "probe accepts no other fields"), true
		}
		b, _ := json.Marshal(map[string]any{"success": true, "data": map[string]any{"probe": commerceSnapshotV1, "limits": map[string]int{"products": commerceSnapshotProducts, "stock": commerceSnapshotRows, "holds": commerceSnapshotRows, "warehouses": commerceSnapshotRows, "response_bytes": dataQueryMaxRespBytes, "timeout_ms": int(dataQueryDeadline.Milliseconds())}}})
		return b, true
	}
	if len(fields) != 2 || fields["product_ids"] == nil {
		return fail("invalid_request", "snapshot_query requires only product_ids"), true
	}
	var name string
	var products []string
	if json.Unmarshal(fields["snapshot_query"], &name) != nil || name != commerceSnapshotV1 || json.Unmarshal(fields["product_ids"], &products) != nil || len(products) == 0 || len(products) > commerceSnapshotProducts {
		return fail("invalid_request", "invalid snapshot query or product_ids"), true
	}
	seen := map[uuid.UUID]bool{}
	ids := make([]uuid.UUID, 0, len(products))
	for _, rawID := range products {
		id, err := uuid.Parse(rawID)
		if err != nil || id == uuid.Nil || seen[id] {
			return fail("invalid_request", "product_ids must be unique nonzero UUIDs"), true
		}
		seen[id] = true
		ids = append(ids, id)
	}
	if inv.orgID == uuid.Nil {
		return fail("invalid_request", "invocation has no bound orgID"), true
	}
	// Check the actual capability object, not CheckCapability's potentially
	// shadow-mode success. The snapshot must never publish unauthorized data.
	if inv.enforcer == nil || inv.enforcer.Mode() != security.ModeEnforce || inv.enforcer.LookupCapabilities == nil {
		return fail("forbidden", "strict capability enforcement required"), true
	}
	caps := inv.enforcer.LookupCapabilities(inv.addonKey)
	if caps == nil {
		return fail("forbidden", "addon capability set unavailable"), true
	}
	for _, table := range []string{"stock", "stock_holds", "warehouses"} {
		if err := caps.CanReadModel(table); err != nil {
			return fail("forbidden", err.Error()), true
		}
	}
	// Narrow owner/entity scopes can hide a hold for visible stock. Until the
	// host can prove scope equivalence, do not serve a misleading snapshot.
	if inv.ownerPolicyFor(ctx).active {
		return fail("snapshot_unavailable", "owner-scoped snapshots are not supported"), true
	}
	if scope, ok := dynamic.EntityScopeFromContext(ctx); ok && (scope.Restricted || scope.Unresolved) {
		return fail("snapshot_unavailable", "restricted entity snapshots are not supported"), true
	}
	if dynamic.EntityIDFromContext(ctx) != "" || dynamic.BranchIDFromContext(ctx) != "" {
		return fail("snapshot_unavailable", "entity or branch context is not supported"), true
	}
	if inv.db == nil || inv.readDB().Dialector.Name() != "postgres" {
		return fail("snapshot_unavailable", "PostgreSQL host required"), true
	}

	execCtx, cancel := context.WithTimeout(ctx, dataQueryDeadline)
	defer cancel()
	work, rollback, commit, err := beginMutationScope(inv, execCtx)
	if err != nil {
		return fail("db_error", "cannot begin snapshot"), true
	}
	committed := false
	defer func() {
		if !committed {
			rollback()
		}
	}()
	logical := []string{"stock", "stock_holds", "warehouses"}
	physical := make([]string, len(logical))
	columns := make([]map[string]bool, len(logical))
	required := [][]string{
		{"id", "organization_id", "product_id", "variant_id", "warehouse_id", "quantity", "reserved", "outgoing_transit"},
		{"id", "organization_id", "cart_id", "checkout_session_id", "product_id", "variant_id", "quantity", "status", "expires_at", "created_at", "physical_stock_cell_id"},
		{"id", "organization_id", "kind"},
	}
	for i, table := range logical {
		name := table
		if inv.resolveTable != nil {
			name = inv.resolveTable(table)
		}
		physical[i], err = quoteQualifiedTable(name)
		if err != nil {
			return fail("snapshot_unavailable", "invalid table resolution"), true
		}
		columns[i], err = tableColumns(work, physical[i])
		if err != nil {
			return fail("snapshot_unavailable", "snapshot source unavailable"), true
		}
		for _, col := range required[i] {
			if !columns[i][col] {
				return fail("snapshot_unavailable", "snapshot column unavailable"), true
			}
		}
	}
	args := make([]any, 0, len(ids)+1)
	args = append(args, inv.orgID)
	placeholders := make([]string, len(ids))
	for i, id := range ids {
		args = append(args, id)
		placeholders[i] = fmt.Sprintf("$%d", i+2)
	}
	productFilter := strings.Join(placeholders, ",")
	deleted := func(i int) string {
		if columns[i]["deleted_at"] {
			return " AND deleted_at IS NULL"
		}
		return ""
	}
	// One PostgreSQL statement gives one MVCC snapshot even in an outer READ
	// COMMITTED transaction; the savepoint preserves read-your-writes and lets
	// a failed schema probe roll back without aborting the caller transaction.
	stmt := fmt.Sprintf(`WITH s AS MATERIALIZED (
SELECT id,product_id,variant_id,warehouse_id,
CASE WHEN length(quantity::text)<=64 THEN quantity::text END AS quantity,
CASE WHEN length(reserved::text)<=64 THEN reserved::text END AS reserved,
CASE WHEN length(outgoing_transit::text)<=64 THEN outgoing_transit::text END AS outgoing_transit
FROM %s WHERE organization_id=$1 AND product_id IN (%s)%s ORDER BY id LIMIT %d
), h AS MATERIALIZED (
SELECT id,cart_id,checkout_session_id,product_id,variant_id,
CASE WHEN length(quantity::text)<=64 THEN quantity::text END AS quantity,status,expires_at,created_at,physical_stock_cell_id
FROM %s WHERE organization_id=$1 AND product_id IN (%s) AND status='active'%s ORDER BY id LIMIT %d
), w AS MATERIALIZED (
SELECT id,CASE WHEN kind IS NULL OR length(kind)<=32 THEN kind ELSE '__invalid__' END AS kind FROM %s WHERE organization_id=$1 AND id IN (SELECT warehouse_id FROM s)%s ORDER BY id LIMIT %d
)
SELECT statement_timestamp(),COALESCE((SELECT json_agg(row_to_json(s)) FROM s),'[]'::json)::text,
COALESCE((SELECT json_agg(row_to_json(h)) FROM h),'[]'::json)::text,
COALESCE((SELECT json_agg(row_to_json(w)) FROM w),'[]'::json)::text`,
		physical[0], productFilter, deleted(0), commerceSnapshotRows+1, physical[1], productFilter, deleted(1), commerceSnapshotRows+1, physical[2], deleted(2), commerceSnapshotRows+1)
	var observed time.Time
	var stockJSON, holdJSON, warehouseJSON string
	if err := work.Raw(stmt, args...).Row().Scan(&observed, &stockJSON, &holdJSON, &warehouseJSON); err != nil {
		return fail("snapshot_unavailable", "snapshot query failed"), true
	}
	stock, err := snapshotRows(stockJSON)
	if err != nil {
		return fail("snapshot_unavailable", "invalid stock projection"), true
	}
	holds, err := snapshotRows(holdJSON)
	if err != nil {
		return fail("snapshot_unavailable", "invalid hold projection"), true
	}
	warehouses, err := snapshotRows(warehouseJSON)
	if err != nil {
		return fail("snapshot_unavailable", "invalid warehouse projection"), true
	}
	if len(stock) > commerceSnapshotRows || len(holds) > commerceSnapshotRows || len(warehouses) > commerceSnapshotRows {
		return fail("snapshot_too_large", "snapshot row limit exceeded"), true
	}
	if err := validateCommerceSnapshot(stock, holds, warehouses, observed); err != nil {
		return fail("snapshot_unavailable", err.Error()), true
	}
	meta := dataMutateMeta(inv.addonKey, inv.orgID, start, dynamic.CorrelationIDFromContext(ctx))
	meta["snapshot_contract"], meta["complete"] = commerceSnapshotV1, true
	out, err := json.Marshal(map[string]any{"success": true, "data": map[string]any{"contract": commerceSnapshotV1, "observed_at": observed.UTC().Format(time.RFC3339Nano), "stock": stock, "holds": holds, "warehouses": warehouses}, "meta": meta})
	if err != nil || len(out) > dataQueryMaxRespBytes {
		return fail("snapshot_too_large", "snapshot response exceeds size cap"), true
	}
	if err := commit(); err != nil {
		return fail("db_error", "snapshot transaction failed"), true
	}
	committed = true
	return out, true
}

// snapshotObject rejects unknown and duplicate root keys, including alternate
// spellings that could otherwise be silently ignored by encoding/json.
func snapshotObject(raw []byte) (map[string]json.RawMessage, error) {
	d := json.NewDecoder(bytes.NewReader(raw))
	t, err := d.Token()
	if err != nil || t != json.Delim('{') {
		return nil, fmt.Errorf("request must be an object")
	}
	out := map[string]json.RawMessage{}
	for d.More() {
		t, err := d.Token()
		if err != nil {
			return nil, fmt.Errorf("invalid object key")
		}
		k, ok := t.(string)
		if !ok || out[k] != nil {
			return nil, fmt.Errorf("duplicate or invalid field")
		}
		var v json.RawMessage
		if d.Decode(&v) != nil {
			return nil, fmt.Errorf("invalid field")
		}
		out[k] = v
	}
	if _, err := d.Token(); err != nil {
		return nil, fmt.Errorf("invalid object")
	}
	if _, err := d.Token(); err != io.EOF {
		return nil, fmt.Errorf("trailing JSON")
	}
	return out, nil
}

func snapshotRows(raw string) ([]map[string]json.RawMessage, error) {
	var rows []map[string]json.RawMessage
	if err := json.Unmarshal([]byte(raw), &rows); err != nil || rows == nil {
		return nil, fmt.Errorf("invalid rows")
	}
	return rows, nil
}

func snapshotString(row map[string]json.RawMessage, key string, nullable bool) (string, error) {
	raw, ok := row[key]
	if !ok {
		return "", fmt.Errorf("missing %s", key)
	}
	if string(raw) == "null" && nullable {
		return "", nil
	}
	var value string
	if json.Unmarshal(raw, &value) != nil || (!nullable && strings.TrimSpace(value) == "") {
		return "", fmt.Errorf("invalid %s", key)
	}
	return value, nil
}

func snapshotUUID(row map[string]json.RawMessage, key string, nullable bool) (string, error) {
	s, err := snapshotString(row, key, nullable)
	if err != nil || (s == "" && nullable) {
		return s, err
	}
	id, err := uuid.Parse(s)
	if err != nil || id == uuid.Nil {
		return "", fmt.Errorf("invalid %s", key)
	}
	return id.String(), nil
}

// Availability uses thousandths. Reject rounding, extreme values, NaN and
// negative reservation counters rather than misrepresenting stock.
func snapshotQuantity(row map[string]json.RawMessage, key string, nonnegative bool) error {
	s, err := snapshotString(row, key, false)
	if err != nil {
		return err
	}
	if len(s) > 64 {
		return fmt.Errorf("invalid %s", key)
	}
	for i, r := range s {
		if (r < '0' || r > '9') && r != '.' && !(r == '-' && i == 0) {
			return fmt.Errorf("invalid %s", key)
		}
	}
	n, ok := new(big.Rat).SetString(s)
	if !ok || (nonnegative && n.Sign() < 0) {
		return fmt.Errorf("invalid %s", key)
	}
	n.Mul(n, big.NewRat(1000, 1))
	max := new(big.Int).Lsh(big.NewInt(1), 60)
	if !n.IsInt() || new(big.Int).Abs(n.Num()).Cmp(max) > 0 {
		return fmt.Errorf("invalid %s", key)
	}
	return nil
}

func validateCommerceSnapshot(stock, holds, warehouses []map[string]json.RawMessage, observed time.Time) error {
	if observed.IsZero() {
		return fmt.Errorf("missing observation time")
	}
	whIDs := map[string]bool{}
	for _, w := range warehouses {
		id, err := snapshotUUID(w, "id", false)
		if err != nil {
			return err
		}
		kind, err := snapshotString(w, "kind", true)
		if err != nil || (kind != "" && kind != "stock" && kind != "quarantine") {
			return fmt.Errorf("invalid warehouse kind")
		}
		whIDs[id] = true
	}
	for _, row := range stock {
		for _, key := range []string{"id", "product_id", "warehouse_id"} {
			if _, err := snapshotUUID(row, key, false); err != nil {
				return err
			}
		}
		if _, err := snapshotUUID(row, "variant_id", true); err != nil {
			return err
		}
		warehouseID, _ := snapshotUUID(row, "warehouse_id", false)
		if !whIDs[warehouseID] {
			return fmt.Errorf("warehouse unavailable")
		}
		for _, key := range []string{"quantity", "reserved", "outgoing_transit"} {
			if err := snapshotQuantity(row, key, key != "quantity"); err != nil {
				return err
			}
		}
	}
	for _, row := range holds {
		for _, key := range []string{"id", "cart_id", "checkout_session_id", "product_id"} {
			if _, err := snapshotUUID(row, key, false); err != nil {
				return err
			}
		}
		for _, key := range []string{"variant_id", "physical_stock_cell_id"} {
			if _, err := snapshotUUID(row, key, true); err != nil {
				return err
			}
		}
		if err := snapshotQuantity(row, "quantity", true); err != nil {
			return err
		}
		status, err := snapshotString(row, "status", false)
		if err != nil || status != "active" {
			return fmt.Errorf("invalid hold status")
		}
		for _, key := range []string{"expires_at", "created_at"} {
			value, err := snapshotString(row, key, false)
			if err != nil {
				return err
			}
			if _, err := time.Parse(time.RFC3339Nano, value); err != nil {
				return fmt.Errorf("invalid %s", key)
			}
		}
	}
	return nil
}
