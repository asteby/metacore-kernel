package payments

import (
	"math/big"
	"strings"
)

// providerStatusAliases maps the status words providers use onto the kernel's
// normalized statuses (capability.PaymentStatuses). It is the documented
// default of RecordExternal (docs/payments-ledger-external.md); a host
// refines it per provider through ledger.Config.StatusAliases. A word that is
// not here is NEVER guessed: NormalizeProviderStatus reports it unknown and
// the caller must send a normalized status.
//
// Deliberately absent: dispute / chargeback / in_mediation words. A dispute
// is not a payment status; it is a payment event the provider reports with
// kind "dispute" and that never changes the stored status by itself.
var providerStatusAliases = map[string]Status{
	// not paid yet
	"pending": StatusPending, "created": StatusPending, "new": StatusPending, "open": StatusPending,
	"processing": StatusPending, "in_process": StatusPending, "unpaid": StatusPending,
	"requires_payment_method": StatusPending, "requires_confirmation": StatusPending,
	"waiting_payment": StatusPending,
	// the buyer must act
	"requires_action": StatusRequiresAction, "action_required": StatusRequiresAction,
	"requires_authentication": StatusRequiresAction,
	// funds reserved
	"authorized": StatusAuthorized, "requires_capture": StatusAuthorized,
	// captured
	"paid": StatusPaid, "succeeded": StatusPaid, "success": StatusPaid, "approved": StatusPaid,
	"captured": StatusPaid, "completed": StatusPaid, "complete": StatusPaid, "settled": StatusPaid,
	// gave up, no money
	"failed": StatusFailed, "rejected": StatusFailed, "declined": StatusFailed, "refused": StatusFailed, "error": StatusFailed,
	"cancelled": StatusCancelled, "canceled": StatusCancelled, "voided": StatusCancelled,
	"expired": StatusExpired,
	// refunds
	"refunded": StatusRefunded, "partially_refunded": StatusPartiallyRefunded, "partial_refund": StatusPartiallyRefunded,
	// device / cancellation states are already kernel words
	"at_device": StatusAtDevice, "cancelling": StatusCancelling,
}

// NormalizeProviderStatus maps a provider's status word to a normalized
// Status. overrides (per provider, lower-case keys) win over the default
// table. ok=false: unknown word (never guessed).
func NormalizeProviderStatus(raw string, overrides map[string]Status) (Status, bool) {
	k := strings.ToLower(strings.TrimSpace(raw))
	k = strings.NewReplacer("-", "_", " ", "_").Replace(k)
	if k == "" {
		return "", false
	}
	if s, ok := overrides[k]; ok && s.Valid() {
		return s, true
	}
	s, ok := providerStatusAliases[k]
	return s, ok
}

// AmountFromMinor renders an integer amount of minor units as an exact
// Amount using the currency's minor units (MinorUnits): 1499 MXN minor →
// 14.99, 1500 JPY → 1500. It is the provider-neutral version of the
// "integer cents → decimal string" step every provider adapter needs; the
// currency table is the kernel's (ISO 4217), not a provider's.
func AmountFromMinor(units int64, currency string) Amount {
	var a Amount
	a.r.SetFrac(big.NewInt(units), new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(MinorUnits(currency))), nil))
	return a
}
