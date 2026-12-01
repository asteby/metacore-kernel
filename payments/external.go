package payments

import (
	"math/big"
	"strings"
)

// providerStatusAliases maps ONLY the status words that mean the same thing at
// every provider onto the kernel's normalized statuses
// (capability.PaymentStatuses). A word that is not here is NEVER guessed:
// NormalizeProviderStatus reports it unknown and the host must either send a
// normalized status or declare the word for that provider in
// ledger.Config.StatusAliases.
//
// Deliberately absent, because their meaning depends on the provider:
//   - approved: Mercado Pago = captured, PayPal Orders / Square APPROVED =
//     authorized only.
//   - complete / completed / success / settled: a Stripe Checkout Session is
//     "complete" with payment_status=unpaid for a voucher (OXXO) still to pay.
//   - error, new, open, created: too generic to say whether money moved.
//   - dispute / chargeback / in_mediation: not a payment status (they are
//     events of kind dispute).
var providerStatusAliases = map[string]Status{
	"pending": StatusPending, "processing": StatusPending, "in_process": StatusPending, "unpaid": StatusPending,
	"requires_payment_method": StatusPending, "requires_confirmation": StatusPending,
	"requires_action": StatusRequiresAction, "action_required": StatusRequiresAction,
	"requires_authentication": StatusRequiresAction,
	"authorized":              StatusAuthorized, "requires_capture": StatusAuthorized,
	"paid": StatusPaid, "succeeded": StatusPaid, "captured": StatusPaid,
	"failed": StatusFailed, "rejected": StatusFailed, "declined": StatusFailed, "refused": StatusFailed,
	"cancelled": StatusCancelled, "canceled": StatusCancelled, "voided": StatusCancelled,
	"expired":  StatusExpired,
	"refunded": StatusRefunded, "partially_refunded": StatusPartiallyRefunded, "partial_refund": StatusPartiallyRefunded,
	"at_device": StatusAtDevice, "cancelling": StatusCancelling,
}

// normalizeWord is the one spelling of a provider status word: lower case,
// "-" and spaces as "_" ("In-Process" == "in_process").
func normalizeWord(raw string) string {
	k := strings.ToLower(strings.TrimSpace(raw))
	return strings.NewReplacer("-", "_", " ", "_").Replace(k)
}

// NormalizeProviderStatus maps a provider status word to a normalized
// Status. overrides (per provider) win over the default table; their keys are
// normalized the same way as raw, so "In-Process" and "in_process" are one
// key. ok=false: unknown word (never guessed).
func NormalizeProviderStatus(raw string, overrides map[string]Status) (Status, bool) {
	k := normalizeWord(raw)
	if k == "" {
		return "", false
	}
	for key, s := range overrides {
		if normalizeWord(key) == k && s.Valid() {
			return s, true
		}
	}
	s, ok := providerStatusAliases[k]
	return s, ok
}

// AmountFromMinor renders an integer amount of minor units as an exact Amount
// using the KERNEL currency table (ISO 4217, MinorUnits). Providers do not
// always agree with ISO (Stripe: MGA 0 decimals, ISK and UGX x100, KWD / BHD /
// JOD / OMR / TND 3 decimals, CLF 2): an adapter that converts the integers of
// its provider must use AmountFromMinorExp with the exponent THAT provider
// documents for the currency, never this one.
func AmountFromMinor(units int64, currency string) Amount {
	return AmountFromMinorExp(units, MinorUnits(currency))
}

// AmountFromMinorExp renders units with exactly exponent decimals (units /
// 10^exponent; a negative exponent counts as 0). The adapter passes the
// exponent its provider documents for the currency; the ledger then validates
// the amount against the kernel table (CheckQuantized).
func AmountFromMinorExp(units int64, exponent int) Amount {
	if exponent < 0 {
		exponent = 0
	}
	var a Amount
	a.r.SetFrac(big.NewInt(units), new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(exponent)), nil))
	return a
}
