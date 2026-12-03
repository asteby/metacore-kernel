package wasm

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math/big"
	"sort"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// Each entry identifies one actual hold mutation; its quantity and identity
// are taken from that mutation and checked by the existing v1 validator.
type commerceReservationLineV2 struct {
	ProductID string `json:"product_id"`
	VariantID string `json:"variant_id"`
	HoldID    string `json:"hold_id"`
}

func prepareCommerceReservationsV2(raw json.RawMessage, muts []dataMutateRequest) ([]commerceReservationV1, error) {
	var lines []commerceReservationLineV2
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if err := d.Decode(&lines); err != nil || len(lines) == 0 || len(lines) > 50 {
		return nil, fmt.Errorf("invalid reservation lines")
	}
	holds := map[string]dataMutateRequest{}
	for _, m := range muts {
		if m.Table == "stock" || (m.Table == "warehouses" && m.Op != "assert") {
			return nil, fmt.Errorf("multiline batch cannot change stock or warehouses")
		}
		if m.Table != "stock_holds" {
			continue
		}
		id, err := uuid.Parse(m.ID)
		if err != nil || id == uuid.Nil || holds[id.String()].Table != "" {
			return nil, fmt.Errorf("invalid or duplicate hold id")
		}
		holds[id.String()] = m
	}
	if len(holds) != len(lines) {
		return nil, fmt.Errorf("every hold requires one reservation line")
	}
	seen := map[string]bool{}
	groups := map[string]*commerceReservationV1{}
	for _, line := range lines {
		id, err := uuid.Parse(line.HoldID)
		if err != nil || id == uuid.Nil || seen[id.String()] {
			return nil, fmt.Errorf("invalid or duplicate reservation hold")
		}
		seen[id.String()] = true
		m, ok := holds[id.String()]
		if !ok {
			return nil, fmt.Errorf("reservation hold not found")
		}
		guard, _ := json.Marshal(map[string]string{"product_id": line.ProductID, "variant_id": line.VariantID})
		g, err := prepareCommerceReservation(guard, []dataMutateRequest{m})
		if err != nil {
			return nil, err
		}
		key := g.ProductID + ":" + g.VariantID
		if previous := groups[key]; previous != nil {
			a, ok1 := new(big.Int).SetString(previous.amount, 10)
			r, ok2 := new(big.Rat).SetString(g.amount)
			if !ok1 || !ok2 || !r.IsInt() {
				return nil, fmt.Errorf("integer reservation quantity required")
			}
			a.Add(a, r.Num())
			if a.Cmp(big.NewInt(1_000_000_000)) > 0 {
				return nil, fmt.Errorf("reservation quantity too large")
			}
			previous.amount = a.String()
		} else {
			// Normalize 1.0 and other valid integer JSON values for aggregation.
			n, _ := new(big.Rat).SetString(g.amount)
			g.amount = n.Num().String()
			groups[key] = g
		}
	}
	keys := make([]string, 0, len(groups))
	for key := range groups {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	out := make([]commerceReservationV1, 0, len(keys))
	for _, key := range keys {
		out = append(out, *groups[key])
	}
	return out, nil
}

// Take every product lock in canonical order before reading any availability;
// the caller retains all locks through the single encompassing batch commit.
func lockCommerceReservationsV2(work *gorm.DB, inv *invocation, groups []commerceReservationV1) (string, error) {
	last := ""
	for _, g := range groups {
		if g.ProductID == last {
			continue
		}
		last = g.ProductID
		if err := work.Exec(`SELECT pg_advisory_xact_lock(hashtextextended('commerce-reservation-v1:' || ?::text || ':' || ?::text,0))`, inv.orgID, g.ProductID).Error; err != nil {
			return "db_error", err
		}
	}
	// Check sums per exact variant before applying any mutations. Existing
	// logical holds are counted conservatively by v1. New sibling-variant holds
	// are independently bounded by their own existing stock cells.
	for i := range groups {
		if code, err := lockCommerceReservation(work, inv, &groups[i]); err != nil {
			return code, err
		}
	}
	return "", nil
}
