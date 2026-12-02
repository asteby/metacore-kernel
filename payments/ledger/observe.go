package ledger

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/asteby/metacore-kernel/capability"
	"github.com/asteby/metacore-kernel/payments"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Observation is what recording one provider update did.
type Observation struct {
	Payment  payments.Payment  `json:"payment"`
	Decision payments.Decision `json:"decision"`
	Reason   string            `json:"reason,omitempty"`
	// Duplicate: the update was already recorded (same provider event).
	Duplicate bool `json:"duplicate,omitempty"`
	// Corrected: an anomaly confirmed by a second read was applied.
	Corrected bool `json:"corrected,omitempty"`
	// Orphan: the provider reported a payment the ledger does not know.
	Orphan bool `json:"orphan,omitempty"`
}

// Observe records an update a provider observed (its webhook, its own poll)
// about one of ITS payments. From a guest (caller != ""), the caller must be
// that provider and provide a commerce.payments.* capability: an addon can
// never write about another provider's payments, and a non-provider writes
// nothing. The outcome must already be a re-read of the provider's API
// (commerce.payments.confirm rules), never the webhook body.
func (l *Ledger) Observe(ctx context.Context, org uuid.UUID, caller, provider string, o payments.Outcome, source payments.Source) (Observation, error) {
	provider, err := l.authorizeProvider(ctx, org, caller, provider)
	if err != nil {
		return Observation{}, err
	}
	if blank(provider) {
		return Observation{}, failf(CodeInvalidInput, "provider is required")
	}
	if source == "" {
		source = payments.SourceWebhook
	}
	return l.observe(ctx, org, provider, o, source)
}

func validOutcome(o payments.Outcome) error {
	var errs []string
	if !o.Status.Valid() {
		errs = append(errs, fmt.Sprintf("status %q is not normalized", o.Status))
	}
	if _, err := payments.ParseAmount(o.Amount); err != nil {
		errs = append(errs, "amount: "+err.Error())
	}
	if o.AmountRefunded != "" {
		if _, err := payments.ParseAmount(o.AmountRefunded); err != nil {
			errs = append(errs, "amount_refunded: "+err.Error())
		}
	}
	if o.Card != nil {
		errs = append(errs, o.Card.CheckLengths()...)
	}
	if !capability.ValidCurrency(o.Currency) {
		errs = append(errs, "currency must be ISO 4217")
	}
	if blank(o.ProviderRef) && blank(o.SessionID) && blank(o.OrderRef) {
		errs = append(errs, "provider_ref, session_id or order_ref is required")
	}
	if len(errs) > 0 {
		return failf(CodeInvalidInput, "%s", strings.Join(errs, "; "))
	}
	return nil
}

func (l *Ledger) observe(ctx context.Context, org uuid.UUID, provider string, o payments.Outcome, source payments.Source) (Observation, error) {
	if err := validOutcome(o); err != nil {
		return Observation{}, err
	}
	if o.Kind == "" {
		o.Kind = payments.KindPayment
	}
	now := l.now()
	var obs Observation
	var publish, applied bool
	var prevStatus payments.Status
	var prevRefunded string
	var anomaly *Anomaly
	var stored paymentRow
	err := l.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		row, found, err := findPayment(forUpdate(tx), org, provider, o)
		if err != nil {
			return err
		}
		eventID := o.DedupeEventID()
		ev := eventRow{
			ID: uuid.New(), OrganizationID: org, Provider: provider, EventID: eventID, Kind: string(o.Kind),
			Source: string(source), Status: string(o.Status), Outcome: jsonPtr(o), ObservedAt: now,
		}
		if !found {
			ev.Decision, ev.Reason = string(payments.Anomaly), ReasonOrphan
			dup, err := insertEvent(tx, ev)
			if err != nil || dup {
				obs.Duplicate = dup
				return err
			}
			obs = Observation{Decision: payments.Anomaly, Reason: ReasonOrphan, Orphan: true}
			anomaly = &Anomaly{Org: org, Provider: provider, ProviderRef: o.ProviderRef, OrderRef: o.OrderRef,
				Reason: ReasonOrphan, Observed: o.Status, Amount: o.Amount, Currency: o.Currency, Source: source}
			return nil
		}
		ev.PaymentID = &row.ID
		p := row.payment()
		// Status AND money: another amount, currency, provider_ref or a
		// refunded total that went down is an anomaly (payments.ObserveOutcome).
		decision := payments.ObserveOutcome(p, o)
		corrected := false
		if decision.Decision == payments.Anomaly && source == payments.SourceReconcile &&
			row.Anomaly == decision.Reason && row.AnomalyStatus == string(o.Status) && !moneyMismatch[decision.Reason] {
			// Second consistent read: the provider decides. Audited correction.
			corrected = true
		}
		ev.Decision, ev.Reason = string(decision.Decision), decision.Reason
		if corrected {
			// Its own audit row: the confirming read may derive the same
			// event id as the read that raised the anomaly.
			ev.Decision, ev.EventID = "corrected", ev.EventID+"|corrected"
		}
		dup, err := insertEvent(tx, ev)
		if err != nil {
			return err
		}
		if dup && !corrected && decision.Decision == payments.Apply && o.EventID == "" && p.Status != o.Status {
			// A derived id names the observed state, not the move: the same
			// state can come back as a valid move (authorized → cancelling →
			// authorized when the cancellation is refused). Its own row.
			ev.ID, ev.EventID = uuid.New(), ev.EventID+"|after|"+string(p.Status)
			if dup, err = insertEvent(tx, ev); err != nil {
				return err
			}
		}
		updates := map[string]any{"last_checked_at": now, "updated_at": now}
		if dup && !corrected {
			obs = Observation{Payment: p, Decision: payments.Ignore, Reason: payments.ReasonDuplicate, Duplicate: true}
			return tx.Model(&paymentRow{}).Where("id = ?", row.ID).Updates(updates).Error
		}
		switch {
		case decision.Decision == payments.Apply || corrected:
			applyOutcome(updates, row, o, now)
			applied, prevStatus, prevRefunded = true, p.Status, row.AmountRefunded
			// A consistent read the lifecycle accepts closes whatever anomaly an
			// earlier read left on the payment (a late refund, a stale total).
			updates["anomaly"], updates["anomaly_status"] = "", ""
			publish = o.Status != payments.StatusPending && o.Status != payments.StatusRequiresAction
		case decision.Decision == payments.Anomaly:
			updates["anomaly"], updates["anomaly_status"] = decision.Reason, string(o.Status)
		}
		if err := tx.Model(&paymentRow{}).Where("id = ?", row.ID).Updates(updates).Error; err != nil {
			return err
		}
		if err := tx.Where("id = ?", row.ID).Take(&stored).Error; err != nil {
			return err
		}
		if (decision.Decision == payments.Apply || corrected) &&
			payments.MustAmount(norm(stored.AmountRefunded)).Cmp(payments.MustAmount(norm(row.AmountRefunded))) > 0 {
			// The provider refunded more: queue a re-query of OUR pending
			// refunds (the reconciliation job runs it, never this webhook).
			// The total alone cannot tell which refund it was: one made in
			// the provider's panel must not settle ours.
			if err := queueRefundRecheck(tx, org, stored.ID, now); err != nil {
				return err
			}
		}
		obs = Observation{Payment: stored.payment(), Decision: decision.Decision, Reason: decision.Reason, Corrected: corrected}
		if decision.Decision == payments.Anomaly || corrected {
			anomaly = &Anomaly{Org: org, PaymentID: row.ID.String(), DocumentType: row.DocumentType, DocumentID: row.DocumentID,
				Provider: provider, ProviderRef: firstNonBlank(o.ProviderRef, p.ProviderRef), OrderRef: row.OrderRef,
				Reason: decision.Reason, Stored: p.Status, Observed: o.Status, Amount: o.Amount, Currency: o.Currency,
				Source: source, Resolved: corrected}
		}
		if publish && o.Status.Counts() {
			// A paid document's hold is moot.
			return l.settleDocument(tx, org, row.DocumentType, row.DocumentID, normPtr(row.DocumentTotal))
		}
		return nil
	})
	if err != nil {
		return obs, err
	}
	if anomaly != nil {
		l.raise(ctx, *anomaly)
	}
	if publish {
		l.publish(ctx, org, stored, o, source)
	}
	if applied {
		l.publishUpdated(ctx, org, stored, updatedChange(prevStatus, prevRefunded, stored), prevStatus, o.OccurredAt, source)
	}
	return obs, nil
}

// applyOutcome copies what the provider says onto the payment.
func applyOutcome(updates map[string]any, row paymentRow, o payments.Outcome, now time.Time) {
	updates["status"] = string(o.Status)
	if o.Status != payments.StatusCancelling {
		updates["cancelled_from"] = ""
	}
	if o.ProviderRef != "" && (row.ProviderRef == nil || *row.ProviderRef == "") {
		updates["provider_ref"] = o.ProviderRef
	}
	if o.SessionID != "" && row.SessionID == "" {
		updates["session_id"] = o.SessionID
	}
	if o.DeviceID != "" {
		updates["device_id"] = o.DeviceID
	}
	// amount_refunded only grows: max(stored, observed).
	stored := payments.MustAmount(norm(row.AmountRefunded))
	grow := func(observed payments.Amount) { updates["amount_refunded"] = payments.Max(stored, observed).String() }
	switch {
	case o.Status == payments.StatusRefunded:
		grow(payments.MustAmount(norm(row.Amount)))
	case o.AmountRefunded != "":
		grow(payments.MustAmount(o.AmountRefunded))
	case o.Kind == payments.KindRefund && o.Status == payments.StatusPartiallyRefunded:
		// No total given: the update amount is this refund; add it.
		grow(stored.Add(payments.MustAmount(o.Amount)))
	}
	if d := firstNonBlank(o.StatusDetail, o.ProviderStatus); d != "" {
		updates["status_detail"] = truncate(d, 500)
	}
	if o.Status.Captured() && row.PaidAt == nil {
		paid := now
		if t, err := time.Parse(time.RFC3339, o.PaidAt); err == nil {
			paid = t.UTC()
		}
		updates["paid_at"] = paid
	}
	if o.Kind == payments.KindRefund || o.Kind == payments.KindDispute {
		// A refund / dispute update carries the refunded or disputed sum, not
		// the payment: it never rewrites fee, net, method, card or test_mode.
		return
	}
	if o.Fee != "" {
		updates["fee"] = o.Fee
	}
	if o.NetAmount != "" {
		updates["net"] = o.NetAmount
	}
	if o.Method != "" {
		updates["method"] = o.Method
	}
	if o.Installments > 0 {
		updates["installments"] = o.Installments
	}
	if o.Card != nil {
		updates["card"] = jsonPtr(o.Card)
	}
	if o.Cash != nil {
		updates["cash"] = jsonPtr(o.Cash)
	}
	if o.TestMode {
		updates["test_mode"] = true
	}
}

// findPayment resolves the payment an outcome is about: by provider_ref, then
// session id, then the newest open payment of the order reference.
func findPayment(tx *gorm.DB, org uuid.UUID, provider string, o payments.Outcome) (paymentRow, bool, error) {
	var row paymentRow
	try := func(q *gorm.DB) (bool, error) {
		err := q.Take(&row).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return false, nil
		}
		return err == nil, err
	}
	base := func() *gorm.DB { return tx.Where("organization_id = ? AND provider = ?", org, provider) }
	if o.ProviderRef != "" {
		if ok, err := try(base().Where("provider_ref = ?", o.ProviderRef)); ok || err != nil {
			return row, ok, err
		}
	}
	if o.SessionID != "" {
		if ok, err := try(base().Where("session_id = ?", o.SessionID).Order("created_at DESC")); ok || err != nil {
			return row, ok, err
		}
	}
	if o.OrderRef != "" {
		if ok, err := try(base().Where("order_ref = ? AND (provider_ref IS NULL OR provider_ref = '')", o.OrderRef).Order("created_at DESC")); ok || err != nil {
			return row, ok, err
		}
	}
	return row, false, nil
}

// insertEvent records an event; dup=true when (org, provider, event_id) was
// already recorded. ON CONFLICT DO NOTHING: two concurrent deliveries of the
// same event (no payment row to lock: orphans) are one insert and one
// duplicate, never a unique violation.
func insertEvent(tx *gorm.DB, ev eventRow) (dup bool, err error) {
	res := tx.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "organization_id"}, {Name: "provider"}, {Name: "event_id"}},
		DoNothing: true,
	}).Create(&ev)
	return res.Error == nil && res.RowsAffected == 0, res.Error
}

func outcomeOf(p payments.Payment) payments.Outcome {
	return payments.Outcome{
		OrderRef: p.OrderRef, Status: p.Status, Amount: p.Amount, Currency: p.Currency, ProviderRef: p.ProviderRef,
		Kind: payments.KindPayment, Method: p.Method, Installments: p.Installments, AmountRefunded: p.AmountRefunded,
		Fee: p.Fee, NetAmount: p.Net, TestMode: p.TestMode, Channel: p.Channel, SessionID: p.SessionID,
		DeviceID: p.DeviceID, Card: p.Card, Cash: p.Cash, Seller: p.Seller,
	}
}

// publish announces an applied change on commerce.payments.confirmed under
// the provider's key, with the canonical payment id and document.
func (l *Ledger) publish(ctx context.Context, org uuid.UUID, row paymentRow, o payments.Outcome, source payments.Source) {
	if l.cfg.Publish == nil {
		return
	}
	p := row.payment()
	result := outcomeOf(p)
	result.Kind, result.EventID, result.OccurredAt, result.PaidAt = o.Kind, o.DedupeEventID(), o.OccurredAt, o.PaidAt
	if o.Kind == payments.KindRefund {
		result.Amount = o.Amount
	}
	result.XEnvironment = verifiedEnvironment(o.XEnvironment, result.TestMode)
	payload := map[string]any{
		"provider":        p.Provider,
		"result":          result,
		"organization_id": org.String(),
		"occurred_at":     firstNonBlank(o.OccurredAt, l.now().Format(time.RFC3339)),
		"source":          string(source),
		"payment_id":      p.ID,
		"document_type":   p.DocumentType,
		"document_id":     p.DocumentID,
	}
	l.safePublish(ctx, p.Provider, capability.CommercePaymentsConfirmed, org, payload)
}

// verifiedEnvironment is the provider's x_environment as the event may carry it:
// exactly "sandbox" or "production", else "" (unknown). "production" never
// travels next to a test payment (the stored test_mode wins).
func verifiedEnvironment(env string, testMode bool) string {
	switch env {
	case "sandbox":
		return env
	case "production":
		if !testMode {
			return env
		}
	}
	return ""
}

func (l *Ledger) raise(ctx context.Context, a Anomaly) {
	log.Printf("payments ledger: anomaly org=%s payment=%s provider=%s reason=%s stored=%s observed=%s resolved=%v",
		a.Org, a.PaymentID, a.Provider, a.Reason, a.Stored, a.Observed, a.Resolved)
	if l.cfg.Anomalies != nil {
		if err := l.cfg.Anomalies.PaymentAnomaly(ctx, a); err != nil {
			log.Printf("payments ledger: anomaly sink: %v", err)
		}
	}
	if l.cfg.Publish != nil {
		if err := l.cfg.Publish(ctx, "kernel", AnomalyEvent, a.Org, a); err != nil {
			log.Printf("payments ledger: publish %s: %v", AnomalyEvent, err)
		}
	}
}

// raw helper for host outputs.
func mustJSON(v any) json.RawMessage {
	b, _ := json.Marshal(v)
	return b
}

// authorizeProvider is the rule of every write a provider makes about its own
// payments (Observe, RecordExternal): a host call (caller "") names the
// provider; a guest is that provider and must provide a commerce.payments.*
// capability in the org. It returns the provider the write is about.
func (l *Ledger) authorizeProvider(ctx context.Context, org uuid.UUID, caller, provider string) (string, error) {
	if caller == "" {
		return provider, nil
	}
	if provider != "" && provider != caller {
		return "", failf(CodeForbidden, "addon %q cannot record payments of provider %q", caller, provider)
	}
	if l.cfg.IsPaymentsProvider == nil {
		return "", failf(CodeForbidden, "host cannot verify payment providers")
	}
	ok, err := l.cfg.IsPaymentsProvider(ctx, org, caller)
	if err != nil {
		return "", fail(CodeUnavailable, err)
	}
	if !ok {
		return "", failf(CodeForbidden, "addon %q provides no commerce.payments.* capability", caller)
	}
	return caller, nil
}
