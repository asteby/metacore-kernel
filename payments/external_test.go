package payments

import "testing"

func TestNormalizeProviderStatus(t *testing.T) {
	for raw, want := range map[string]Status{
		"paid": StatusPaid, "Succeeded": StatusPaid, "in-process": StatusPending, "in process": StatusPending,
		"requires_capture": StatusAuthorized, "canceled": StatusCancelled, "rejected": StatusFailed,
		"partially_refunded": StatusPartiallyRefunded, "at_device": StatusAtDevice,
	} {
		if got, ok := NormalizeProviderStatus(raw, nil); !ok || got != want {
			t.Errorf("%q -> %q %v, want %q", raw, got, ok, want)
		}
	}
	// Provider-dependent words are never guessed by default.
	for _, raw := range []string{"", "  ", "approved", "APPROVED", "complete", "completed", "success", "settled", "error", "open", "chargeback", "in_mediation", "on_the_moon"} {
		if got, ok := NormalizeProviderStatus(raw, nil); ok {
			t.Errorf("%q must not be guessed, got %q", raw, got)
		}
	}
	// Per-provider overrides: keys are normalized (case, dash, space).
	for _, key := range []string{"approved", "APPROVED", " Approved "} {
		if got, ok := NormalizeProviderStatus("approved", map[string]Status{key: StatusAuthorized}); !ok || got != StatusAuthorized {
			t.Errorf("override key %q: %q %v", key, got, ok)
		}
	}
	if got, ok := NormalizeProviderStatus("in_process", map[string]Status{"In-Process": StatusRequiresAction}); !ok || got != StatusRequiresAction {
		t.Errorf("dashed override key: %q %v", got, ok)
	}
	if got, ok := NormalizeProviderStatus("in process", map[string]Status{"IN_PROCESS": StatusAtDevice}); !ok || got != StatusAtDevice {
		t.Errorf("upper override key: %q %v", got, ok)
	}
	if got, _ := NormalizeProviderStatus("paid", map[string]Status{"paid": "bogus"}); got != StatusPaid {
		t.Errorf("invalid override applied: %q", got)
	}
	for w, s := range providerStatusAliases {
		if !s.Valid() || w != normalizeWord(w) {
			t.Errorf("default %q -> %q is not valid / normalized", w, s)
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

// Providers diverge from ISO: the adapter passes ITS exponent.
func TestAmountFromMinorExp(t *testing.T) {
	for _, c := range []struct {
		name  string
		units int64
		exp   int
		out   string
	}{
		{"MGA stripe 0 decimals", 5000, 0, "5000.00"},
		{"ISK stripe x100", 150000, 2, "1500.00"},
		{"UGX stripe x100", 250000, 2, "2500.00"},
		{"KWD stripe 3 decimals", 12340, 3, "12.34"},
		{"KWD paykit 2 decimals", 1234, 2, "12.34"},
		{"CLF stripe 2", 1234, 2, "12.34"},
	} {
		if got := AmountFromMinorExp(c.units, c.exp).String(); got != c.out {
			t.Errorf("%s: %s, want %s", c.name, got, c.out)
		}
	}
	// The kernel ISO table disagrees with the provider on these: using it
	// would misprice the payment by 100x.
	for _, c := range []struct {
		cur   string
		units int64
		exp   int
	}{{"MGA", 5000, 0}, {"ISK", 150000, 2}, {"UGX", 250000, 2}, {"KWD", 1234, 2}, {"CLF", 1234, 2}} {
		if AmountFromMinor(c.units, c.cur).Cmp(AmountFromMinorExp(c.units, c.exp)) == 0 {
			t.Logf("%s: ISO table and provider exponent agree here", c.cur)
		}
	}
	if AmountFromMinor(5000, "MGA").Cmp(AmountFromMinorExp(5000, 0)) == 0 {
		t.Error("MGA: expected the ISO table (2) to differ from Stripe (0)")
	}
	if AmountFromMinor(1234, "KWD").Cmp(AmountFromMinorExp(1234, 2)) == 0 {
		t.Error("KWD: expected the ISO table (3) to differ from a 2-decimal provider")
	}
	if AmountFromMinorExp(7, -3).String() != "7.00" {
		t.Error("negative exponent must clamp to 0")
	}
}
