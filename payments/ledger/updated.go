package ledger

import (
	"context"
	"log"
	"time"

	"github.com/asteby/metacore-kernel/capability"
	"github.com/asteby/metacore-kernel/payments"
	"github.com/google/uuid"
)

// Values of the `change` field of commerce.payments.updated
// (capability.PaymentUpdateChanges).
const (
	ChangeRecorded = "recorded"
	ChangeStatus   = "status_changed"
	ChangeRefund   = "refund_changed"
	ChangeDetails  = "details_changed"
)

// updatedChange names what an applied observation changed on the payment.
func updatedChange(prev payments.Status, prevRefunded string, now paymentRow) string {
	switch {
	case payments.Status(now.Status) != prev:
		return ChangeStatus
	case payments.MustAmount(norm(now.AmountRefunded)).Cmp(payments.MustAmount(norm(prevRefunded))) != 0:
		return ChangeRefund
	}
	return ChangeDetails
}

// safePublish publishes an event without ever failing or panicking the
// caller: the ledger row is already committed, the event is a signal.
func (l *Ledger) safePublish(ctx context.Context, emitter, event string, org uuid.UUID, payload any) {
	if l.cfg.Publish == nil {
		return
	}
	defer func() {
		if r := recover(); r != nil {
			log.Printf("payments ledger: publish %s panicked: %v", event, r)
		}
	}()
	if err := l.cfg.Publish(ctx, emitter, event, org, payload); err != nil {
		log.Printf("payments ledger: publish %s: %v", event, err)
	}
}

// publishUpdated announces ANY applied change of a payment on the canonical
// commerce.payments.updated (contract capability.CommercePaymentsUpdated),
// under the provider's key like commerce.payments.confirmed. Unlike
// confirmed it also fires for open statuses (pending, requires_action, ...)
// and for a payment recorded from outside the ledger (RecordExternal), so a
// shadow consumer sees every change. It is only a signal: the payment id is
// the handle, the subscriber re-reads. The payment's branch rides on the
// context (Config.WithBranch), which the dispatcher stamps as branch_id.
func (l *Ledger) publishUpdated(ctx context.Context, org uuid.UUID, row paymentRow, change string, prev payments.Status, occurredAt string, source payments.Source) {
	if l.cfg.Publish == nil {
		return
	}
	p := row.payment()
	payload := map[string]any{
		"provider":        p.Provider,
		"payment_id":      p.ID,
		"organization_id": org.String(),
		"document_type":   p.DocumentType,
		"document_id":     p.DocumentID,
		"status":          string(p.Status),
		"change":          change,
		"amount":          p.Amount,
		"currency":        p.Currency,
		"source":          string(source),
		"occurred_at":     firstNonBlank(occurredAt, l.now().Format(time.RFC3339)),
	}
	if prev != "" && prev != p.Status {
		payload["previous_status"] = string(prev)
	}
	for k, v := range map[string]string{"amount_refunded": p.AmountRefunded, "provider_ref": p.ProviderRef,
		"order_ref": p.OrderRef, "data_owner_id": p.DataOwnerID} {
		if v != "" {
			payload[k] = v
		}
	}
	// The event always carries the branch of the ROW, not whoever triggered the
	// change (a webhook has none; a staff action may be in another branch).
	if row.BranchID != nil && l.cfg.WithBranch != nil {
		ctx = l.cfg.WithBranch(ctx, row.BranchID.String())
	}
	l.safePublish(ctx, p.Provider, capability.CommercePaymentsUpdated, org, payload)
}
