package guest

import (
	"encoding/json"
	"errors"
)

// DataBatchCapabilitiesProbe is a read-only data_batch request. Older hosts
// reject its empty mutations list, making absence of support unambiguous.
const DataBatchCapabilitiesProbe = `{"abi_probe":"data_batch_capabilities_v1","mutations":[]}`

// RequireDataBatchCapabilities fails closed unless the host explicitly
// advertises every requested capability. Probe the host for each invocation;
// do not infer support from versions, settings, or an ordinary write response.
func RequireDataBatchCapabilities(response []byte, required ...string) error {
	var env struct {
		Success bool `json:"success"`
		Data    struct {
			Probe        string          `json:"probe"`
			Capabilities map[string]bool `json:"capabilities"`
		} `json:"data"`
	}
	if json.Unmarshal(response, &env) != nil || !env.Success || env.Data.Probe != "data_batch_capabilities_v1" || env.Data.Capabilities == nil {
		return errors.New("data_batch: host capabilities unavailable")
	}
	for _, name := range required {
		if !env.Data.Capabilities[name] {
			return errors.New("data_batch: required host capability unavailable: " + name)
		}
	}
	return nil
}
