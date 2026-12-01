package payments

import "testing"

func TestNormalizeProviderStatus(t *testing.T) {
	for raw, want := range map[string]Status{
		"approved": StatusPaid, "Succeeded": StatusPaid, "in-process": StatusPending, "in process": StatusPending,
		"requires_capture": StatusAuthorized, "canceled": StatusCancelled, "rejected": StatusFailed,
		"partially_refunded": StatusPartiallyRefunded, "at_device": StatusAtDevice,
	} {
		if got, ok := NormalizeProviderStatus(raw, nil); !ok || got != want {
			t.Errorf("%q -> %q %v, want %q", raw, got, ok, want)
		}
	}
	for _, raw := range []string{"", "  ", "chargeback", "in_mediation", "on_the_moon"} {
		if got, ok := NormalizeProviderStatus(raw, nil); ok {
			t.Errorf("%q must not be guessed, got %q", raw, got)
		}
	}
	// Per-provider overrides win; an invalid target is ignored.
	if got, _ := NormalizeProviderStatus("approved", map[string]Status{"approved": StatusAuthorized}); got != StatusAuthorized {
		t.Errorf("override ignored: %q", got)
	}
	if got, _ := NormalizeProviderStatus("approved", map[string]Status{"approved": "bogus"}); got != StatusPaid {
		t.Errorf("invalid override applied: %q", got)
	}
	// Every default maps onto a valid kernel status.
	for w, s := range providerStatusAliases {
		if !s.Valid() {
			t.Errorf("%q maps to invalid %q", w, s)
		}
	}
}

func TestAmountFromMinor(t *testing.T) {
	for _, c := range []struct {
		units    int64
		cur, out string
	}{
		{149900, "MXN", "1499.00"}, {5, "USD", "0.05"}, {1500, "JPY", "1500.00"}, {12345, "KWD", "12.345"},
		{0, "MXN", "0.00"}, {-250, "USD", "-2.50"}, {1000000, "CLP", "1000000.00"},
	} {
		if got := AmountFromMinor(c.units, c.cur).String(); got != c.out {
			t.Errorf("%d %s = %s, want %s", c.units, c.cur, got, c.out)
		}
	}
}
