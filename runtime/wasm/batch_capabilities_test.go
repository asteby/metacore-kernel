package wasm

import (
	"context"
	"testing"

	"github.com/asteby/metacore-kernel/guest"
)

func TestBatchCapabilityProbe(t *testing.T) {
	inv := &invocation{}
	response := executeDataBatch(context.Background(), inv, []byte(guest.DataBatchCapabilitiesProbe))
	if err := guest.RequireDataBatchCapabilities(response, "expect", "operation_key", "unique_stock_cells_v1"); err != nil {
		t.Fatalf("%s: %v", response, err)
	}
	for _, req := range []string{
		`{"abi_probe":"data_batch_capabilities_v1","mutations":null}`,
		`{"abi_probe":"data_batch_capabilities_v1","mutations":[],"operation_key":"x"}`,
		`{"abi_probe":"other","mutations":[]}`,
	} {
		if err := guest.RequireDataBatchCapabilities(executeDataBatch(context.Background(), inv, []byte(req)), "expect"); err == nil {
			t.Errorf("accepted %s", req)
		}
	}
}
