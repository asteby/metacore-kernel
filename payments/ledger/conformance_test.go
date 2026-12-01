package ledger

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/asteby/metacore-kernel/capability"
	"github.com/asteby/metacore-kernel/payments"
	"github.com/asteby/metacore-kernel/payments/conformance"
	"github.com/asteby/metacore-kernel/payments/conformance/refsim"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

// simQuerier serves the ledger's provider queries from the CONF-PAYMENTS@1
// reference simulator: the ledger is exercised against a provider the suite
// certifies, not only against hand-written fakes.
type simQuerier struct{ sim *refsim.Sim }

func (q simQuerier) Query(c context.Context, in capability.Query) (capability.QueryResult, error) {
	raw, err := q.sim.Invoke(c, in.Capability, in.Input)
	return capability.QueryResult{Capability: in.Capability, Results: []capability.Result{{Provider: in.Provider, Output: raw, Err: err}}}, nil
}

// The reference provider conforms, and a payment it created OUTSIDE the
// ledger can be mirrored (RecordExternal), settled by the provider, refreshed
// through the ledger (commerce.payments.status) and refunded through it
// (commerce.payments.refund) without the ledger ever creating a session.
func TestLedgerOverConformingProvider(t *testing.T) {
	sim := refsim.New()
	if rep := conformance.RunT(t, sim.Target("refsim"), conformance.Options{}); rep.Verdict() != "conforms" {
		t.Fatalf("the simulator must conform before it certifies the ledger:\n%s", rep)
	}
	eachDialect(t, func(t *testing.T, db *gorm.DB) {
		h := newHarness(t, db)
		h.l.cfg.Providers = simQuerier{sim}
		h.l.cfg.IsPaymentsProvider = func(_ context.Context, _ uuid.UUID, addon string) (bool, error) { return addon == "refsim", nil }
		raw, err := sim.Invoke(context.Background(), capability.CommercePaymentsSession, map[string]any{
			"order_ref": "SO-ext-" + randHex(), "amount": "250.00", "currency": "MXN", "idempotency_key": "k-" + randHex(),
		})
		if err != nil {
			t.Fatal(err)
		}
		var ses struct {
			ProviderRef string `json:"provider_ref"`
			SessionID   string `json:"session_id"`
			OrderRef    string `json:"order_ref"`
			Status      string `json:"status"`
		}
		_ = json.Unmarshal(raw, &ses)
		sesIn := ext(ses.ProviderRef, "")
		sesIn.Provider, sesIn.ProviderStatus, sesIn.SessionID, sesIn.Amount = "refsim", firstNonBlank(ses.Status, "pending"), ses.SessionID, "250.00"
		if ses.ProviderRef == "" {
			t.Fatalf("session output has no provider_ref: %s", raw)
		}
		rec, err := h.l.RecordExternal(ctx, h.org, sesIn)
		if err != nil {
			t.Fatalf("record: %v (%s)", err, raw)
		}
		if _, err := sim.Settle(ctx, conformance.SettleSpec{SessionID: ses.SessionID, Status: payments.StatusPaid}); err != nil {
			t.Fatal(err)
		}
		obs, err := h.l.Refresh(ctx, h.org, rec.Payment.ID, payments.SourcePoll)
		if err != nil || obs.Decision != payments.Apply || obs.Payment.Status != payments.StatusPaid {
			t.Fatalf("refresh: %+v %v", obs, err)
		}
		rf, err := h.l.CreateRefund(ctx, h.org, RefundRequest{PaymentID: rec.Payment.ID, Amount: "50.00", Destination: payments.RefundToOriginal, IdempotencyKey: "rf-1"})
		if err != nil || rf.Refund.Status != payments.RefundSucceeded {
			t.Fatalf("refund: %+v %v", rf, err)
		}
		if again, err := h.l.CreateRefund(ctx, h.org, RefundRequest{PaymentID: rec.Payment.ID, Amount: "50.00", Destination: payments.RefundToOriginal, IdempotencyKey: "rf-1"}); err != nil || !again.Replay {
			t.Fatalf("refund replay: %+v %v", again, err)
		}
		if obs, err = h.l.Refresh(ctx, h.org, rec.Payment.ID, payments.SourcePoll); err != nil || obs.Payment.AmountRefunded != "50.00" || obs.Payment.Status != payments.StatusPartiallyRefunded {
			t.Fatalf("after refund: %+v %v", obs, err)
		}
	})
}
