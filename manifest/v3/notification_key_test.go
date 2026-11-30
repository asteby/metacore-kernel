package v3

import (
	"strings"
	"testing"
)

func TestNotificationKeyInvalid_WarnsNotErrors(t *testing.T) {
	bad := slotsMutate(t, func(m map[string]any) {
		m["contributions"].(map[string]any)["notifications"] = []any{
			map[string]any{"key": "x", "on": "x.Thing.created", "title": "t"},
			map[string]any{"key": "good_key", "on": "x.Thing.created", "title": "t"},
		}
	})
	for _, strict := range []bool{false, true} {
		warns, err := ValidateWithOptions(bad, Options{Strict: strict})
		if err != nil {
			t.Fatalf("strict=%v: must not be an error: %v", strict, err)
		}
		n := 0
		for _, w := range warns {
			if strings.Contains(w, RuleNotificationKeyInvalid) {
				n++
			}
		}
		if n != 1 {
			t.Fatalf("strict=%v: want exactly 1 warning, got %v", strict, warns)
		}
	}
	good := slotsMutate(t, func(m map[string]any) {
		m["contributions"].(map[string]any)["notifications"] = []any{
			map[string]any{"key": "good_key", "on": "x.Thing.created", "title": "t"},
		}
	})
	if warns, err := ValidateWithOptions(good, Options{Strict: true}); err != nil || hasRule(warns, RuleNotificationKeyInvalid) {
		t.Fatalf("valid key: %v %v", err, warns)
	}
	if !ValidNotificationKey("order_paid") || ValidNotificationKey("a.b") || ValidNotificationKey("A1") || ValidNotificationKey("a") {
		t.Fatal("ValidNotificationKey")
	}
}
