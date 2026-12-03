package guest

import "testing"

func TestRequireDataBatchCapabilities(t *testing.T) {
	for _, tc := range []struct {
		response string
		ok       bool
	}{
		{`{"success":true,"data":{"probe":"data_batch_capabilities_v1","capabilities":{"expect":true,"operation_key":true}}}`, true},
		{`{"success":false,"error":{"code":"invalid_request"}}`, false},
		{`{"success":true,"data":{"count":0}}`, false},
		{`{"success":true,"data":{"probe":"data_batch_capabilities_v1","capabilities":{"expect":true}}}`, false},
		{`{"success":true,"data":{"probe":"data_batch_capabilities_v1","capabilities":{"expect":true,"operation_key":"true"}}}`, false},
		{`broken`, false},
	} {
		err := RequireDataBatchCapabilities([]byte(tc.response), "expect", "operation_key")
		if (err == nil) != tc.ok {
			t.Errorf("response %s: %v", tc.response, err)
		}
	}
}
