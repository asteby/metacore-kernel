package wasm

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/google/uuid"
)

func TestCommerceSnapshotProbeAndValidation(t *testing.T) {
	inv := testInvocation(nil, nil, uuid.New(), nil, nil)
	out := executeDataQueryRecords(context.Background(), inv, []byte(`{"abi_probe":"commerce_stock_holds_v1"}`))
	var probe struct {
		Success bool `json:"success"`
		Data    struct {
			Probe  string         `json:"probe"`
			Limits map[string]int `json:"limits"`
		} `json:"data"`
	}
	if err := json.Unmarshal(out, &probe); err != nil || !probe.Success || probe.Data.Probe != commerceSnapshotV1 || probe.Data.Limits["stock"] != commerceSnapshotRows {
		t.Fatalf("probe: %s / %v", out, err)
	}
	id := uuid.NewString()
	for _, raw := range []string{
		`{"snapshot_query":"commerce_stock_holds_v1","product_ids":[]}`,
		`{"snapshot_query":"commerce_stock_holds_v1","product_ids":["` + id + `","` + id + `"]}`,
		`{"snapshot_query":"commerce_stock_holds_v1","product_ids":["` + id + `"],"table":"stock"}`,
		`{"snapshot_query":"commerce_stock_holds_v1","product_ids":["` + id + `"],"organization_id":"x"}`,
		`{"snapshot_query":"commerce_stock_holds_v1","snapshot_query":"commerce_stock_holds_v1","product_ids":["` + id + `"]}`,
	} {
		env := unmarshalDataQuery(t, executeDataQueryRecords(context.Background(), inv, []byte(raw)))
		if env.Success || env.Error == nil || env.Error.Code != "invalid_request" {
			t.Fatalf("invalid %s: %+v", raw, env)
		}
	}
	ids := make([]string, commerceSnapshotProducts+1)
	for i := range ids {
		ids[i] = uuid.NewString()
	}
	b, _ := json.Marshal(map[string]any{"snapshot_query": commerceSnapshotV1, "product_ids": ids})
	env := unmarshalDataQuery(t, executeDataQueryRecords(context.Background(), inv, b))
	if env.Success || env.Error == nil || env.Error.Code != "invalid_request" {
		t.Fatalf("too many product ids: %+v", env)
	}
}

func TestCommerceSnapshotQuantityFailsClosed(t *testing.T) {
	for _, tc := range []struct {
		value              string
		nonnegative, valid bool
	}{
		{"0", true, true}, {"123.456", true, true}, {"-1.001", false, true},
		{"-1", true, false}, {"0.0001", true, false}, {"NaN", false, false},
		{"1e9", true, false}, {strings.Repeat("9", 65), false, false},
	} {
		raw, _ := json.Marshal(tc.value)
		err := snapshotQuantity(map[string]json.RawMessage{"quantity": raw}, "quantity", tc.nonnegative)
		if (err == nil) != tc.valid {
			t.Errorf("%q: %v, valid=%v", tc.value, err, tc.valid)
		}
	}
}
