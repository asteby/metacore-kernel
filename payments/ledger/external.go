package ledger

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/asteby/metacore-kernel/payments"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// ReasonExternal is the decision reason of the audit event of a payment
// recorded from outside the ledger.
const ReasonExternal = "external_recorded"

// ExternalPayment is a payment that was started OUTSIDE the ledger (a
// provider own checkout, a legacy flow, another system) and must be
// mirrored into it. RecordExternal never calls the provider: it records what
// the caller already knows.
type ExternalPayment struct {
	DocumentType string
	DocumentID   string
	OrderRef     string
	Channel      payments.Channel
	Provider     string
	// ProviderRef is the provider id of the payment: required, it is the
	// natural idempotency key (unique per organization and provider).
	ProviderRef string
	SessionID   string
	DeviceID    string
	// IdempotencyKey defaults to "external:"+ProviderRef. A key already
	// recorded for another provider_ref is a conflict.
	IdempotencyKey string
	// Status is a normalized status; or leave it empty and give the
	// provider own word in ProviderStatus (mapped, never guessed).
	Status         payments.Status
	ProviderStatus string
	// Amount and Currency are the payment money, in ITS currency: the
	// ledger converts nothing and quantizes to the currency minor units. A
	// document is paid in one currency: another currency than the ones already
	// recorded for the document is currency_mismatch.
	Amount   string
	Currency string
	// DocumentTotal, when given, lets a captured payment settle the document
	// hold like any other payment.
	DocumentTotal  string
	AmountRefunded string
	Fee            string
	Net            string
	Method         string
	Installments   int
	Card           *payments.Card
	Cash           *payments.CashTender
	Seller         *payments.Seller
	TestMode       bool
	// XEnvironment is the provider verified environment ("sandbox" |
	// "production"), like Outcome.XEnvironment: sandbox forces TestMode,
	// production with TestMode is refused as contradictory.
	XEnvironment string
	// PaidAt is RFC 3339; empty on a captured payment = the recording time.
	PaidAt string
	// OccurredAt is RFC 3339, informative (the event).
	OccurredAt string
	// BranchID / DataOwnerID stamp the payment (host only; see
	// Ledger.resolveTenancy: they must match the call or be approved by
	// Config.TenancyResolver).
	BranchID    string
	DataOwnerID string
	// Source is how it was observed; default payments.SourceStaff for a host
	// call and payments.SourceWebhook for a guest.
	Source payments.Source
	// Caller is the addon that asked ("" = the host itself).
	Caller string
}

// ExternalResult is the answer to RecordExternal.
type ExternalResult struct {
	Payment payments.Payment `json:"payment"`
	// Replay: the payment was already in the ledger; nothing was written.
	Replay bool `json:"replay,omitempty"`
}

// RecordExternal mirrors a payment started outside the ledger.
//
//   - Serialized per document like StartCharge (lockDocument): a concurrent
//     charge sees it, and the document hold settles consistently.
//   - Idempotent by (organization_id, provider, provider_ref) and by
//     (organization_id, provider, idempotency_key): the second call, however
//     concurrent, returns the existing payment (Replay) via ON CONFLICT DO
//     NOTHING. The existing row is never modified: later changes arrive
//     through Observe (the provider re-read), which is monotonic. A replay
//     about another amount, currency, document, channel or provider_ref is an
//     idempotency_conflict, not a second payment; a replay that carries another
//     status is logged and answered with the stored one.
//   - Money is validated per row: ISO 4217 currency, positive amount
//     quantized to the currency minor units, refunded total consistent with
//     the status (payments.Payment.Validate).
//   - A guest (Caller != "") must be the provider itself and provide a
//     commerce.payments.* capability, like Observe, and is trusted with the
//     same weight as Observe (its source is forced to webhook / poll; it never
//     fixes branch_id / data_owner_id). It may record any status, so a webhook
//     of a checkout started outside the ledger (payment_intent.succeeded)
//     enters in ONE step as paid, with no false pending in between; what it
//     does NOT get is a commerce.payments.confirmed (see below). The host
//     (Caller "") is trusted.
//   - It publishes commerce.payments.updated (change "recorded") and NEVER
//     commerce.payments.confirmed: a mirror of a payment another flow
//     already handles must not trigger that flow confirmation twice.
//
// Refunds made outside the ledger are NOT recorded here (see
// docs/payments-ledger-external.md: the ledger is not yet the only source of
// refunds).
func (l *Ledger) RecordExternal(ctx context.Context, org uuid.UUID, req ExternalPayment) (ExternalResult, error) {
	provider, err := l.authorizeProvider(ctx, org, req.Caller, req.Provider)
	if err != nil {
		return ExternalResult{}, err
	}
	req.Provider = provider
	source := req.Source
	if source == "" {
		source = payments.SourceStaff
		if req.Caller != "" {
			source = payments.SourceWebhook
		}
	}
	if req.Caller != "" && source != payments.SourceWebhook && source != payments.SourcePoll {
		source = payments.SourceWebhook
	}
	row, err := l.externalRow(ctx, org, req)
	if err != nil {
		return ExternalResult{}, err
	}
	var res ExternalResult
	var created bool
	err = l.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := lockDocument(tx, org, row.DocumentType, row.DocumentID); err != nil {
			return err
		}
		existing, found, err := findExternal(tx, org, row)
		if err != nil {
			return err
		}
		if !found {
			doc, err := l.document(tx, org, row.DocumentType, row.DocumentID)
			if err != nil {
				return err
			}
			if err := checkDocumentCurrency(doc.Payments, row.Currency); err != nil {
				return err
			}
			ins := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&row)
			if ins.Error != nil {
				return ins.Error
			}
			if ins.RowsAffected == 1 {
				created = true
				return l.afterExternalInsert(tx, org, row, req, source)
			}
			// Lost a race the document lock does not cover (another document,
			// same provider_ref): read the winner.
			if existing, found, err = findExternal(tx, org, row); err != nil {
				return err
			}
			if !found {
				return failf(CodeIdempotency, "payment %s/%s conflicts with another one", row.Provider, deref(row.ProviderRef))
			}
		}
		if err := sameExternal(existing, row); err != nil {
			return err
		}
		if existing.Status != row.Status {
			log.Printf("payments ledger: external replay of %s/%s carries status %s, stored %s (kept; changes arrive through Observe)",
				row.Provider, deref(row.ProviderRef), row.Status, existing.Status)
		}
		res.Payment, res.Replay = existing.payment(), true
		return nil
	})
	if err != nil {
		return ExternalResult{}, err
	}
	if created {
		res.Payment = row.payment()
		l.publishUpdated(ctx, org, row, ChangeRecorded, "", req.OccurredAt, source)
	}
	return res, nil
}

// checkDocumentCurrency refuses a payment in another currency than the live
// payments of its document: Document / DocumentPaid add amounts, and adding
// MXN to USD is not money. Failed, cancelled and expired payments moved
// nothing and do not count.
func checkDocumentCurrency(existing []payments.Payment, currency string) error {
	for _, p := range existing {
		if p.Currency == currency {
			continue
		}
		switch p.Status {
		case payments.StatusFailed, payments.StatusCancelled, payments.StatusExpired:
			continue
		}
		return failf(CodeCurrencyMismatch, "the document already has a %s payment in %s: a document is paid in one currency, not %s", p.Status, p.Currency, currency)
	}
	return nil
}

func (l *Ledger) externalRow(ctx context.Context, org uuid.UUID, req ExternalPayment) (paymentRow, error) {
	status := req.Status
	if status == "" && !blank(req.ProviderStatus) {
		s, ok := payments.NormalizeProviderStatus(req.ProviderStatus, l.cfg.StatusAliases[req.Provider])
		if !ok {
			return paymentRow{}, failf(CodeInvalidInput, "provider_status %q is not known for provider %q: send a normalized status or declare it in Config.StatusAliases", req.ProviderStatus, req.Provider)
		}
		status = s
	}
	var errs []string
	if blank(req.ProviderRef) {
		errs = append(errs, "provider_ref is required")
	}
	if status == "" {
		errs = append(errs, "status or provider_status is required")
	}
	if blank(req.Provider) {
		errs = append(errs, "provider is required")
	}
	if len(errs) > 0 {
		return paymentRow{}, failf(CodeInvalidInput, "%s", strings.Join(errs, "; "))
	}
	if req.Caller != "" && (!blank(req.BranchID) || !blank(req.DataOwnerID)) {
		return paymentRow{}, failf(CodeForbidden, "branch_id and data_owner_id are set by the host, not by an addon")
	}
	switch req.XEnvironment {
	case "", "production", "sandbox":
	default:
		return paymentRow{}, failf(CodeInvalidInput, "x_environment must be sandbox or production, got %q", req.XEnvironment)
	}
	if req.XEnvironment == "sandbox" {
		req.TestMode = true
	}
	if req.XEnvironment == "production" && req.TestMode {
		return paymentRow{}, failf(CodeInvalidInput, "x_environment production contradicts test_mode")
	}
	// Money is checked on the raw strings, before norm() could hide a bad one.
	if _, err := payments.ParseMoney(req.Amount, req.Currency); err != nil {
		return paymentRow{}, failf(CodeInvalidInput, "amount: %v", err)
	}
	if req.DocumentTotal != "" {
		if a, err := payments.ParseMoney(req.DocumentTotal, req.Currency); err != nil || a.Sign() <= 0 {
			return paymentRow{}, failf(CodeInvalidInput, "document_total must be a positive decimal string of the payment currency")
		}
	}
	if req.Card != nil {
		if p := req.Card.CheckLengths(); len(p) > 0 {
			return paymentRow{}, failf(CodeInvalidInput, "%s", strings.Join(p, "; "))
		}
	}
	tenant, err := l.resolveTenancy(ctx, org, req.BranchID, req.DataOwnerID)
	if err != nil {
		return paymentRow{}, err
	}
	now := l.now()
	ref := strings.TrimSpace(req.ProviderRef)
	row := paymentRow{
		ID: uuid.New(), OrganizationID: org, DocumentType: req.DocumentType, DocumentID: req.DocumentID,
		OrderRef: firstNonBlank(req.OrderRef, req.DocumentID), Channel: string(req.Channel), Provider: req.Provider,
		ProviderRef: &ref, SessionID: req.SessionID, DeviceID: req.DeviceID,
		IdempotencyKey: firstNonBlank(req.IdempotencyKey, "external:"+ref), Status: string(status),
		Amount: norm(req.Amount), Currency: req.Currency, DocumentTotal: strPtr(norm(req.DocumentTotal)),
		AmountRefunded: firstNonBlank(norm(req.AmountRefunded), "0"), Fee: strPtr(norm(req.Fee)), Net: strPtr(norm(req.Net)),
		Method: req.Method, Installments: req.Installments, Card: jsonPtr(req.Card), Cash: jsonPtr(req.Cash),
		Seller: jsonPtr(req.Seller), TestMode: req.TestMode, CreatedBy: firstNonBlank(req.Caller, "host"),
		LastCheckedAt: &now, BranchID: tenant.branch, DataOwnerID: tenant.owner, CreatedAt: now, UpdatedAt: now,
	}
	if status.Captured() {
		paid := now
		if t, err := time.Parse(time.RFC3339, req.PaidAt); err == nil {
			paid = t.UTC()
		}
		row.PaidAt = &paid
	}
	if errs := row.payment().Validate(); len(errs) > 0 {
		return paymentRow{}, failf(CodeInvalidInput, "%s", strings.Join(errs, "; "))
	}
	return row, nil
}

// findExternal finds the payment an external record is the same as: by
// provider_ref, then by idempotency key.
func findExternal(tx *gorm.DB, org uuid.UUID, want paymentRow) (paymentRow, bool, error) {
	var row paymentRow
	for _, q := range []*gorm.DB{
		tx.Where("organization_id = ? AND provider = ? AND provider_ref = ?", org, want.Provider, deref(want.ProviderRef)),
		tx.Where("organization_id = ? AND provider = ? AND idempotency_key = ?", org, want.Provider, want.IdempotencyKey),
	} {
		err := q.Take(&row).Error
		if err == nil {
			return row, true, nil
		}
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return row, false, err
		}
	}
	return row, false, nil
}

// sameExternal checks a replay is about the same payment: same provider_ref,
// document, channel, amount and currency.
func sameExternal(have, want paymentRow) error {
	ref := deref(want.ProviderRef)
	switch {
	case deref(have.ProviderRef) != ref:
		return failf(CodeIdempotency, "idempotency_key %q belongs to provider_ref %q, not %q", want.IdempotencyKey, deref(have.ProviderRef), ref)
	case have.DocumentType != want.DocumentType || have.DocumentID != want.DocumentID:
		return failf(CodeIdempotency, "payment %s was recorded for document %s/%s, not %s/%s", ref, have.DocumentType, have.DocumentID, want.DocumentType, want.DocumentID)
	case have.Channel != want.Channel:
		return failf(CodeIdempotency, "payment %s was recorded on channel %s, not %s", ref, have.Channel, want.Channel)
	case have.Currency != want.Currency:
		return failf(CodeIdempotency, "payment %s was recorded in %s, not %s", ref, have.Currency, want.Currency)
	case payments.MustAmount(norm(have.Amount)).Cmp(payments.MustAmount(norm(want.Amount))) != 0:
		return failf(CodeIdempotency, "payment %s was recorded for %s, not %s", ref, norm(have.Amount), norm(want.Amount))
	}
	return nil
}

// afterExternalInsert writes the audit event of the record and, for a payment
// that counts, closes the document hold when it is now paid in full.
func (l *Ledger) afterExternalInsert(tx *gorm.DB, org uuid.UUID, row paymentRow, req ExternalPayment, source payments.Source) error {
	ref := deref(row.ProviderRef)
	ev := eventRow{
		ID: uuid.New(), OrganizationID: org, PaymentID: &row.ID, Provider: row.Provider,
		EventID: "external|" + ref, Kind: string(payments.KindPayment), Source: string(source), Status: row.Status,
		Decision: string(payments.Apply), Reason: ReasonExternal, ObservedAt: l.now(),
		Outcome: jsonPtr(map[string]any{"provider_ref": ref, "status": row.Status, "amount": row.Amount,
			"currency": row.Currency, "provider_status": req.ProviderStatus}),
	}
	if _, err := insertEvent(tx, ev); err != nil {
		return fmt.Errorf("payments ledger: external event: %w", err)
	}
	if payments.Status(row.Status).Counts() {
		return l.settleDocument(tx, org, row.DocumentType, row.DocumentID, normPtr(row.DocumentTotal))
	}
	return nil
}
