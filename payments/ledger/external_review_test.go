package ledger

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/asteby/metacore-kernel/capability"
	"github.com/asteby/metacore-kernel/payments"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

// ---------------------------------------------------------------- tenancy

func TestTenancyExplicitValuesAreNotTrusted(t *testing.T) {
	eachDialect(t, func(t *testing.T, db *gorm.DB) {
		h := newHarness(t, db)
		b1, o1, b2 := uuid.New(), uuid.New(), uuid.New()
		rec := func(ref string, mut func(*ExternalPayment)) (ExternalResult, error) {
			r := ext(ref, "paid")
			mut(&r)
			return h.l.RecordExternal(ctx, h.org, r)
		}
		// No tenancy configured, no resolver: an explicit value is refused.
		if _, err := rec("t1", func(r *ExternalPayment) { r.BranchID = b1.String() }); ErrorCode(err) != CodeForbidden {
			t.Fatalf("explicit without resolver: %v", err)
		}
		if _, err := rec("t1b", func(r *ExternalPayment) { r.DataOwnerID = o1.String() }); ErrorCode(err) != CodeForbidden {
			t.Fatalf("explicit owner without resolver: %v", err)
		}
		if _, err := rec("t1c", func(r *ExternalPayment) { r.BranchID = "nope" }); ErrorCode(err) != CodeInvalidInput {
			t.Fatalf("bad uuid: %v", err)
		}
		// An injected resolver approves (or not) explicit values for the host.
		var asked [][2]string
		h.l.cfg.TenancyResolver = func(_ context.Context, org uuid.UUID, branch, owner string) error {
			asked = append(asked, [2]string{branch, owner})
			if org != h.org || branch == b2.String() {
				return errors.New("not yours")
			}
			return nil
		}
		got, err := rec("t2", func(r *ExternalPayment) { r.BranchID, r.DataOwnerID = b1.String(), o1.String() })
		if err != nil || got.Payment.BranchID != b1.String() || got.Payment.DataOwnerID != o1.String() || len(asked) != 1 || asked[0][0] != b1.String() || asked[0][1] != o1.String() {
			t.Fatalf("approved explicit: %+v %v %v", got.Payment, err, asked)
		}
		if _, err := rec("t3", func(r *ExternalPayment) { r.BranchID = b2.String() }); ErrorCode(err) != CodeForbidden {
			t.Fatalf("resolver refusal: %v", err)
		}
		// Tenancy from the call: stamped, an equal explicit value is fine, a
		// different one needs the resolver.
		h.l.cfg.Tenancy = func(context.Context) Tenancy { return Tenancy{BranchID: b1.String(), DataOwnerID: o1.String()} }
		h.l.cfg.TenancyResolver = nil
		got, err = rec("t4", func(*ExternalPayment) {})
		if err != nil || got.Payment.BranchID != b1.String() || got.Payment.DataOwnerID != o1.String() {
			t.Fatalf("from the call: %+v %v", got.Payment, err)
		}
		if got, err = rec("t5", func(r *ExternalPayment) { r.BranchID = b1.String() }); err != nil || got.Payment.BranchID != b1.String() {
			t.Fatalf("equal explicit: %+v %v", got.Payment, err)
		}
		if _, err = rec("t6", func(r *ExternalPayment) { r.BranchID = b2.String() }); ErrorCode(err) != CodeForbidden {
			t.Fatalf("different explicit without resolver: %v", err)
		}
		// Tenant mode (Enforced): a different explicit value is refused even
		// when a resolver would approve it (dynamic.ErrOwnerImmutable's rule).
		h.l.cfg.Tenancy = func(context.Context) Tenancy {
			return Tenancy{BranchID: b1.String(), DataOwnerID: o1.String(), Enforced: true}
		}
		h.l.cfg.TenancyResolver = func(context.Context, uuid.UUID, string, string) error { return nil }
		for name, mut := range map[string]func(*ExternalPayment){
			"owner":  func(r *ExternalPayment) { r.DataOwnerID = uuid.New().String() },
			"branch": func(r *ExternalPayment) { r.BranchID = b2.String() },
		} {
			if _, err = rec("t7"+name, mut); ErrorCode(err) != CodeForbidden {
				t.Fatalf("enforced %s: %v", name, err)
			}
		}
		if got, err = rec("t8", func(r *ExternalPayment) { r.DataOwnerID = o1.String() }); err != nil || got.Payment.DataOwnerID != o1.String() {
			t.Fatalf("enforced, equal: %+v %v", got.Payment, err)
		}
		// Nothing configured stamps nothing.
		h.l.cfg.Tenancy, h.l.cfg.TenancyResolver = nil, nil
		if got, err = rec("t9", func(*ExternalPayment) {}); err != nil || got.Payment.BranchID != "" || got.Payment.DataOwnerID != "" {
			t.Fatalf("none: %+v %v", got.Payment, err)
		}
	})
}

func TestTenancyReachesEventsChargesAndRefunds(t *testing.T) {
	eachDialect(t, func(t *testing.T, db *gorm.DB) {
		h := newHarness(t, db)
		b1 := uuid.New()
		h.l.cfg.TenancyResolver = func(context.Context, uuid.UUID, string, string) error { return nil }
		type branchKey struct{}
		h.l.cfg.WithBranch = func(c context.Context, id string) context.Context { return context.WithValue(c, branchKey{}, id) }
		var branches []string
		h.l.cfg.Publish = func(c context.Context, _, ev string, _ uuid.UUID, _ any) error {
			if ev == capability.CommercePaymentsUpdated {
				b, _ := c.Value(branchKey{}).(string)
				branches = append(branches, b)
			}
			return nil
		}
		r := ext("e1", "pending")
		r.BranchID = b1.String()
		rec, err := h.l.RecordExternal(ctx, h.org, r)
		if err != nil {
			t.Fatal(err)
		}
		// A later change triggered by a webhook (no branch on its context)
		// still carries the branch of the payment ROW.
		o := payments.Outcome{OrderRef: "SO-9", Status: payments.StatusPaid, Amount: "100.00", Currency: "MXN", ProviderRef: "e1", EventID: "x1"}
		if _, err = h.l.Observe(ctx, h.org, "mercadopago", "", o, payments.SourceWebhook); err != nil {
			t.Fatal(err)
		}
		if len(branches) != 2 || branches[0] != b1.String() || branches[1] != b1.String() {
			t.Fatalf("event branches %v", branches)
		}
		// StartCharge (drawer cash) and refunds carry it too.
		cc := cashCharge("kb", "100.00")
		cc.Caller, cc.BranchID = "", b1.String()
		res, err := h.l.StartCharge(ctx, h.org, cc)
		if err != nil || res.Payment.BranchID != b1.String() {
			t.Fatalf("charge: %+v %v", res.Payment, err)
		}
		rf, err := h.l.CreateRefund(ctx, h.org, RefundRequest{PaymentID: res.Payment.ID, Amount: "10", Destination: payments.RefundToCash, IdempotencyKey: "rk"})
		if err != nil || rf.Refund.BranchID != b1.String() {
			t.Fatalf("refund: %+v %v", rf.Refund, err)
		}
		_ = rec
	})
}

// ----------------------------------------------------------- replay rules

func TestRecordExternalReplayMustBeTheSamePayment(t *testing.T) {
	eachDialect(t, func(t *testing.T, db *gorm.DB) {
		h := newHarness(t, db)
		if _, err := h.l.RecordExternal(ctx, h.org, ext("rp", "pending")); err != nil {
			t.Fatal(err)
		}
		for name, mut := range map[string]func(*ExternalPayment){
			"document id":   func(r *ExternalPayment) { r.DocumentID = "SO-OTHER" },
			"document type": func(r *ExternalPayment) { r.DocumentType = "invoice" },
			"channel":       func(r *ExternalPayment) { r.Channel = payments.ChannelQR },
		} {
			r := ext("rp", "pending")
			mut(&r)
			if _, err := h.l.RecordExternal(ctx, h.org, r); ErrorCode(err) != CodeIdempotency {
				t.Fatalf("%s: %v", name, err)
			}
		}
		// Another status is a replay of the stored payment, which is kept.
		got, err := h.l.RecordExternal(ctx, h.org, ext("rp", "paid"))
		if err != nil || !got.Replay || got.Payment.Status != payments.StatusPending {
			t.Fatalf("other status: %+v %v", got, err)
		}
		if countPayments(t, db) != 1 {
			t.Fatal("a conflicting replay created a row")
		}
	})
}

func TestRecordExternalXEnvironment(t *testing.T) {
	eachDialect(t, func(t *testing.T, db *gorm.DB) {
		h := newHarness(t, db)
		sb := ext("env1", "paid")
		sb.XEnvironment = "sandbox"
		got, err := h.l.RecordExternal(ctx, h.org, sb)
		if err != nil || !got.Payment.TestMode {
			t.Fatalf("sandbox must force test_mode: %+v %v", got.Payment, err)
		}
		bad := ext("env2", "paid")
		bad.XEnvironment, bad.TestMode = "production", true
		if _, err = h.l.RecordExternal(ctx, h.org, bad); ErrorCode(err) != CodeInvalidInput {
			t.Fatalf("production + test_mode: %v", err)
		}
		bad = ext("env3", "paid")
		bad.XEnvironment = "staging"
		if _, err = h.l.RecordExternal(ctx, h.org, bad); ErrorCode(err) != CodeInvalidInput {
			t.Fatalf("unknown environment: %v", err)
		}
		long := ext("card1", "paid")
		long.Card = &payments.Card{Brand: strings.Repeat("v", 200)}
		if _, err = h.l.RecordExternal(ctx, h.org, long); ErrorCode(err) != CodeInvalidInput {
			t.Fatalf("oversized card brand: %v", err)
		}
	})
}

// ------------------------------------------------------------ currencies

func TestOneCurrencyPerDocument(t *testing.T) {
	eachDialect(t, func(t *testing.T, db *gorm.DB) {
		h := newHarness(t, db)
		if _, err := h.l.RecordExternal(ctx, h.org, ext("c1", "paid")); err != nil {
			t.Fatal(err)
		}
		usd := ext("c2", "paid")
		usd.Currency = "USD"
		if _, err := h.l.RecordExternal(ctx, h.org, usd); ErrorCode(err) != CodeCurrencyMismatch {
			t.Fatalf("external in another currency: %v", err)
		}
		// StartCharge on the same document in USD is refused too.
		cc := cashCharge("c3", "10.00")
		cc.DocumentID, cc.Currency, cc.DocumentTotal = "SO-9", "USD", "500.00"
		if _, err := h.l.StartCharge(ctx, h.org, cc); ErrorCode(err) != CodeCurrencyMismatch {
			t.Fatalf("charge in another currency: %v", err)
		}
		// A payment that moved nothing does not pin the currency.
		if _, err := h.l.RecordExternal(ctx, h.org, func() ExternalPayment { r := ext("c4", "failed"); r.DocumentID = "SO-F"; return r }()); err != nil {
			t.Fatal(err)
		}
		other := ext("c5", "paid")
		other.DocumentID, other.Currency = "SO-F", "USD"
		if _, err := h.l.RecordExternal(ctx, h.org, other); err != nil {
			t.Fatalf("after a failed attempt: %v", err)
		}
	})
}

// ------------------------------------------------------- race with charge

func TestRecordExternalVersusStartChargeSerialize(t *testing.T) {
	eachDialect(t, func(t *testing.T, db *gorm.DB) {
		h := newHarness(t, db)
		for i := 0; i < 12; i++ {
			doc := "SO-RACE-" + string(rune('A'+i))
			var wg sync.WaitGroup
			var cres ChargeResult
			var cerr, eerr error
			var eres ExternalResult
			wg.Add(2)
			go func() {
				defer wg.Done()
				c := cashCharge("race-"+doc, "100.00")
				c.DocumentID = doc
				cres, cerr = h.l.StartCharge(ctx, h.org, c)
			}()
			go func() {
				defer wg.Done()
				r := ext("ext-"+doc, "paid")
				r.DocumentID, r.DocumentTotal = doc, "100.00"
				eres, eerr = h.l.RecordExternal(ctx, h.org, r)
			}()
			wg.Wait()
			if cerr != nil || eerr != nil {
				t.Fatalf("%s: charge %v external %v", doc, cerr, eerr)
			}
			d, err := h.l.Document(ctx, h.org, "sales_order", doc)
			if err != nil {
				t.Fatal(err)
			}
			// External money always lands; the charge either went first (two
			// payments) or saw the document already paid (one).
			switch cres.Verdict {
			case payments.VerdictNew:
				if len(d.Payments) != 2 {
					t.Fatalf("%s: charge new but %d payments", doc, len(d.Payments))
				}
			case payments.VerdictAlreadyPaid:
				if len(d.Payments) != 1 || d.Payments[0].ID != eres.Payment.ID {
					t.Fatalf("%s: already paid but %+v", doc, d.Payments)
				}
			default:
				t.Fatalf("%s: verdict %s", doc, cres.Verdict)
			}
			if d.Hold != nil {
				t.Fatalf("%s: a paid document keeps its hold", doc)
			}
		}
	})
}

// ------------------------------------------------- guests and reconcile

// A guest cannot pose as the reconciliation job: its second consistent read
// would otherwise apply an audited correction (late_capture, capture_reversed).
func TestGuestObserveSourceIsForced(t *testing.T) {
	eachDialect(t, func(t *testing.T, db *gorm.DB) {
		h := newHarness(t, db)
		hq := HostQuerier{Ledger: h.l}
		observe := func(o payments.Outcome, src string) Observation {
			t.Helper()
			res, err := hq.Query(ctx, capability.Query{Org: h.org, Capability: ObserveKey, Caller: "mercadopago",
				Input: map[string]any{"result": mustMap(o), "source": src}})
			if err != nil {
				t.Fatal(err)
			}
			raw, err := res.One()
			if err != nil {
				t.Fatal(err)
			}
			var obs Observation
			_ = json.Unmarshal(raw, &obs)
			return obs
		}
		if _, err := h.l.RecordExternal(ctx, h.org, ext("gs", "paid")); err != nil {
			t.Fatal(err)
		}
		// capture_reversed: the provider says a captured payment is cancelled.
		for i, src := range []string{"reconcile", "reconcile", "staff", "hint"} {
			o := payments.Outcome{OrderRef: "SO-9", Status: payments.StatusCancelled, Amount: "100.00", Currency: "MXN", ProviderRef: "gs", EventID: "cr" + string(rune('a'+i))}
			obs := observe(o, src)
			if obs.Decision != payments.Anomaly || obs.Corrected || obs.Payment.Status != payments.StatusPaid {
				t.Fatalf("read %d (%s): %+v", i, src, obs)
			}
		}
		// Even the real reconcile job never applies it on its own (a human
		// decides: it would reopen the document debt).
		for i := 0; i < 2; i++ {
			o := payments.Outcome{OrderRef: "SO-9", Status: payments.StatusCancelled, Amount: "100.00", Currency: "MXN", ProviderRef: "gs", EventID: "rr" + string(rune('a'+i))}
			obs, err := h.l.Observe(ctx, h.org, "mercadopago", "", o, payments.SourceReconcile)
			if err != nil || obs.Corrected || obs.Payment.Status != payments.StatusPaid {
				t.Fatalf("reconcile %d: %+v %v", i, obs, err)
			}
		}
		// late_capture (failed, then paid): a guest's "reconcile" is a webhook,
		// so it stays an anomaly; the host job's second read does correct it.
		if _, err := h.l.RecordExternal(ctx, h.org, func() ExternalPayment { r := ext("lc", "pending"); r.DocumentID = "SO-LC"; return r }()); err != nil {
			t.Fatal(err)
		}
		fail := payments.Outcome{OrderRef: "SO-LC", Status: payments.StatusFailed, Amount: "100.00", Currency: "MXN", ProviderRef: "lc", EventID: "f1"}
		if _, err := h.l.Observe(ctx, h.org, "mercadopago", "", fail, payments.SourceWebhook); err != nil {
			t.Fatal(err)
		}
		for i := 0; i < 2; i++ {
			late := payments.Outcome{OrderRef: "SO-LC", Status: payments.StatusPaid, Amount: "100.00", Currency: "MXN", ProviderRef: "lc", EventID: "late" + string(rune('a'+i))}
			if obs := observe(late, "reconcile"); obs.Corrected || obs.Payment.Status != payments.StatusFailed {
				t.Fatalf("guest late_capture %d: %+v", i, obs)
			}
		}
		var corrected bool
		for i := 0; i < 2; i++ {
			late := payments.Outcome{OrderRef: "SO-LC", Status: payments.StatusPaid, Amount: "100.00", Currency: "MXN", ProviderRef: "lc", EventID: "host" + string(rune('a'+i))}
			obs, err := h.l.Observe(ctx, h.org, "mercadopago", "", late, payments.SourceReconcile)
			if err != nil {
				t.Fatal(err)
			}
			corrected = corrected || obs.Corrected
		}
		if !corrected {
			t.Fatal("the host reconcile job must still correct a late capture on its second read")
		}
	})
}

func mustMap(v any) map[string]any {
	b, _ := json.Marshal(v)
	var m map[string]any
	_ = json.Unmarshal(b, &m)
	return m
}

// ------------------------------------------------- inverted partial refunds

func TestPartialRefundsArrivingInReverseOrder(t *testing.T) {
	eachDialect(t, func(t *testing.T, db *gorm.DB) {
		h := newHarness(t, db)
		if _, err := h.l.RecordExternal(ctx, h.org, ext("inv", "paid")); err != nil {
			t.Fatal(err)
		}
		refund := func(id, total string) Observation {
			t.Helper()
			o := payments.Outcome{OrderRef: "SO-9", Kind: payments.KindRefund, Status: payments.StatusPartiallyRefunded, Amount: "20.00",
				AmountRefunded: total, Currency: "MXN", ProviderRef: "inv", EventID: id}
			obs, err := h.l.Observe(ctx, h.org, "mercadopago", "", o, payments.SourceWebhook)
			if err != nil {
				t.Fatal(err)
			}
			return obs
		}
		if obs := refund("r2", "50.00"); obs.Decision != payments.Apply || obs.Payment.AmountRefunded != "50.00" {
			t.Fatalf("second refund first: %+v", obs)
		}
		// The first refund (total 30) arrives late: stale, not an anomaly, and
		// nothing sticks to the payment.
		obs := refund("r1", "30.00")
		if obs.Decision != payments.Ignore || obs.Reason != payments.ReasonStale || obs.Payment.AmountRefunded != "50.00" || obs.Payment.Anomaly != "" {
			t.Fatalf("late first refund: %+v", obs)
		}
		if len(h.anomalies) != 0 {
			t.Fatalf("anomalies raised: %+v", h.anomalies)
		}
		// A STATUS read below the stored total is still a reversal anomaly,
		// and a later consistent read clears it.
		low := payments.Outcome{OrderRef: "SO-9", Status: payments.StatusPartiallyRefunded, Amount: "100.00", AmountRefunded: "30.00", Currency: "MXN", ProviderRef: "inv", EventID: "s1"}
		o2, err := h.l.Observe(ctx, h.org, "mercadopago", "", low, payments.SourcePoll)
		if err != nil || o2.Decision != payments.Anomaly || o2.Reason != payments.ReasonRefundReversed {
			t.Fatalf("status below stored: %+v %v", o2, err)
		}
		up := low
		up.AmountRefunded, up.EventID = "70.00", "s2"
		if o2, err = h.l.Observe(ctx, h.org, "mercadopago", "", up, payments.SourcePoll); err != nil || o2.Decision != payments.Apply || o2.Payment.Anomaly != "" {
			t.Fatalf("consistent read must apply and clear the anomaly: %+v %v", o2, err)
		}
	})
}

// ------------------------------------------------------------- migration

// Migrate waits at most lock_timeout for a table lock: a long transaction
// holding commerce_payments fails the migration in seconds (the boot is
// retried), it never hangs behind the lock.
func TestMigrateFailsFastOnHeldLockAndSkipsPresentColumns(t *testing.T) {
	db := postgresDB(t)
	if err := Migrate(ctx, db); err != nil {
		t.Fatal(err)
	}
	// Columns and indexes already present: Migrate must not touch the table,
	// so a held ACCESS EXCLUSIVE lock does not stop it.
	holder := db.Begin()
	if holder.Error != nil {
		t.Fatal(holder.Error)
	}
	if err := holder.Exec("LOCK TABLE " + TablePayments + " IN ACCESS EXCLUSIVE MODE").Error; err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- Migrate(ctx, db) }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("up-to-date schema touched the locked table: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Migrate waited on a lock although nothing had to change")
	}
	holder.Rollback()

	// Columns missing + lock held: fails after lock_timeout instead of hanging.
	for _, q := range []string{
		"DROP INDEX idx_" + TablePayments + "_branch", "DROP INDEX idx_" + TablePayments + "_owner",
		"ALTER TABLE " + TablePayments + " DROP COLUMN branch_id", "ALTER TABLE " + TablePayments + " DROP COLUMN data_owner_id",
	} {
		if err := db.Exec(q).Error; err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	holder = db.Begin()
	if err := holder.Exec("LOCK TABLE " + TablePayments + " IN ACCESS SHARE MODE").Error; err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	done = make(chan error, 1)
	go func() { done <- Migrate(ctx, db) }()
	select {
	case err := <-done:
		if err == nil || time.Since(start) < 4*time.Second || time.Since(start) > 15*time.Second {
			t.Fatalf("want a failure after ~5s, got %v after %s", err, time.Since(start))
		}
	case <-time.After(30 * time.Second):
		t.Fatal("Migrate hung behind a held lock")
	}
	holder.Rollback()
	if err := Migrate(ctx, db); err != nil {
		t.Fatalf("after the lock is gone: %v", err)
	}
}

// ---------------------------------------------------------------- the rest

func TestRecordedPaymentFollowsDocumentLockSemantics(t *testing.T) {
	// A captured external payment that covers the document closes its hold.
	eachDialect(t, func(t *testing.T, db *gorm.DB) {
		h := newHarness(t, db)
		hold, err := h.l.AcquireHold(ctx, h.org, payments.HoldRequest{DocumentType: "sales_order", DocumentID: "SO-9", Holder: "pos:1"}, "pos")
		if err != nil || hold.Token == "" {
			t.Fatal(err)
		}
		r := ext("hl", "paid")
		r.DocumentTotal = "100.00"
		if _, err := h.l.RecordExternal(ctx, h.org, r); err != nil {
			t.Fatal(err)
		}
		d, err := h.l.Document(ctx, h.org, "sales_order", "SO-9")
		if err != nil || d.Hold != nil || d.Paid != "100.00" {
			t.Fatalf("%+v %v", d, err)
		}
	})
}

func TestObserveRejectsOversizedCardFields(t *testing.T) {
	db := sqliteDB(t)
	h := newHarness(t, db)
	if _, err := h.l.RecordExternal(ctx, h.org, ext("card", "pending")); err != nil {
		t.Fatal(err)
	}
	o := payments.Outcome{OrderRef: "SO-9", Status: payments.StatusPaid, Amount: "100.00", Currency: "MXN", ProviderRef: "card",
		EventID: "c1", Card: &payments.Card{AuthCode: strings.Repeat("9", 500)}}
	if _, err := h.l.Observe(ctx, h.org, "mercadopago", "", o, payments.SourceWebhook); ErrorCode(err) != CodeInvalidInput {
		t.Fatalf("oversized auth_code: %v", err)
	}
}

// Tenant mode with no write owner would stamp NULL and hide the payment from
// the tenant that made it: refused, like dynamic's ErrOwnerScopeRequired.
func TestEnforcedTenancyWithoutOwnerIsForbidden(t *testing.T) {
	eachDialect(t, func(t *testing.T, db *gorm.DB) {
		h := newHarness(t, db)
		h.l.cfg.Tenancy = func(context.Context) Tenancy { return Tenancy{BranchID: uuid.NewString(), Enforced: true} }
		if _, err := h.l.RecordExternal(ctx, h.org, ext("nw", "paid")); ErrorCode(err) != CodeForbidden {
			t.Fatalf("record: %v", err)
		}
		cc := cashCharge("nw", "100.00")
		cc.Caller = ""
		if _, err := h.l.StartCharge(ctx, h.org, cc); ErrorCode(err) != CodeForbidden {
			t.Fatalf("charge: %v", err)
		}
		if countPayments(t, db) != 0 {
			t.Fatal("a refused payment left a row")
		}
		// With an owner it works.
		o := uuid.NewString()
		h.l.cfg.Tenancy = func(context.Context) Tenancy { return Tenancy{DataOwnerID: o, Enforced: true} }
		if got, err := h.l.RecordExternal(ctx, h.org, ext("nw2", "paid")); err != nil || got.Payment.DataOwnerID != o {
			t.Fatalf("with owner: %+v %v", got.Payment, err)
		}
	})
}

// The guard against a guest fixing tenancy lives in the ledger, not only in
// HostQuerier.
func TestGuestNeverFixesTenancyInTheLedger(t *testing.T) {
	db := sqliteDB(t)
	h := newHarness(t, db)
	h.l.cfg.TenancyResolver = func(context.Context, uuid.UUID, string, string) error { return nil }
	r := ext("gt", "pending")
	r.Caller, r.BranchID = "mercadopago", uuid.NewString()
	if _, err := h.l.RecordExternal(ctx, h.org, r); ErrorCode(err) != CodeForbidden {
		t.Fatalf("record: %v", err)
	}
	r = ext("gt2", "pending")
	r.Caller, r.DataOwnerID = "mercadopago", uuid.NewString()
	if _, err := h.l.RecordExternal(ctx, h.org, r); ErrorCode(err) != CodeForbidden {
		t.Fatalf("record owner: %v", err)
	}
	cc := cashCharge("gt3", "100.00")
	cc.Caller, cc.DataOwnerID = "pos", uuid.NewString()
	if _, err := h.l.StartCharge(ctx, h.org, cc); ErrorCode(err) != CodeForbidden {
		t.Fatalf("charge: %v", err)
	}
}

// A payment_intent.succeeded webhook of a checkout started outside the ledger
// is recorded in ONE step, as paid, with no false pending and no confirmed.
func TestGuestRecordsCapturedInOneStepWithoutConfirmed(t *testing.T) {
	eachDialect(t, func(t *testing.T, db *gorm.DB) {
		h := newHarness(t, db)
		r := ext("pi_1", "")
		r.Caller, r.ProviderStatus, r.Source = "mercadopago", "succeeded", payments.SourceReconcile
		r.DocumentTotal = "100.00"
		got, err := h.l.RecordExternal(ctx, h.org, r)
		if err != nil || got.Replay || got.Payment.Status != payments.StatusPaid || got.Payment.PaidAt == nil {
			t.Fatalf("%+v %v", got, err)
		}
		if len(h.confirmed()) != 0 {
			t.Fatal("a recorded payment must not publish commerce.payments.confirmed")
		}
		var statuses []string
		db.Model(&eventRow{}).Where("payment_id = ?", got.Payment.ID).Pluck("status", &statuses)
		if len(statuses) != 1 || statuses[0] != "paid" {
			t.Fatalf("the payment must never have been pending: %v", statuses)
		}
		var updates []published
		for _, e := range h.events {
			if e.event == capability.CommercePaymentsUpdated {
				updates = append(updates, e)
			}
		}
		if len(updates) != 1 || updates[0].payload["change"] != ChangeRecorded || updates[0].payload["status"] != "paid" || updates[0].payload["source"] != "webhook" {
			t.Fatalf("events %+v", h.events)
		}
		// The provider re-read afterwards is a plain duplicate, not an orphan.
		o := payments.Outcome{OrderRef: "SO-9", Status: payments.StatusPaid, Amount: "100.00", Currency: "MXN", ProviderRef: "pi_1", EventID: "e"}
		if obs, err := h.l.Observe(ctx, h.org, "mercadopago", "", o, payments.SourceWebhook); err != nil || obs.Orphan || obs.Decision != payments.Ignore {
			t.Fatalf("observe after record: %+v %v", obs, err)
		}
	})
}

// A replay of the same StartCharge key answers as before even if the request
// currency differs; only a NEW payment is refused for its currency.
func TestChargeReplayAnswersBeforeCurrencyCheck(t *testing.T) {
	eachDialect(t, func(t *testing.T, db *gorm.DB) {
		h := newHarness(t, db)
		first := cashCharge("same-key", "40.00")
		if _, err := h.l.StartCharge(ctx, h.org, first); err != nil {
			t.Fatal(err)
		}
		again := first
		again.Currency = "USD"
		res, err := h.l.StartCharge(ctx, h.org, again)
		if ErrorCode(err) == CodeCurrencyMismatch {
			t.Fatalf("a replay of the key must not become currency_mismatch: %+v", res)
		}
		newKey := again
		newKey.IdempotencyKey = "other-key"
		if _, err := h.l.StartCharge(ctx, h.org, newKey); ErrorCode(err) != CodeCurrencyMismatch {
			t.Fatalf("a new payment in another currency must be refused: %v", err)
		}
	})
}

// Deterministic proof that RecordExternal and StartCharge take the document
// lock: a holder transaction owns it and has an MXN payment not yet committed;
// the USD calls must wait for the holder, then see the MXN payment.
func TestDocumentLockSerializesRecordAndCharge(t *testing.T) {
	db := postgresDB(t)
	h := newHarness(t, db)
	const doc = "SO-L"
	for _, name := range []string{"record", "charge"} {
		t.Run("Postgres_"+name, func(t *testing.T) {
			d := doc + "-" + name
			holder := db.Begin()
			if holder.Error != nil {
				t.Fatal(holder.Error)
			}
			if err := holder.Exec("SELECT pg_advisory_xact_lock(?)", lockKey("doc:"+h.org.String()+":sales_order:"+d)).Error; err != nil {
				t.Fatal(err)
			}
			now := time.Now().UTC()
			ref := "held-" + name
			row := paymentRow{ID: uuid.New(), OrganizationID: h.org, DocumentType: "sales_order", DocumentID: d, OrderRef: d,
				Channel: "online", Provider: "mercadopago", ProviderRef: &ref, IdempotencyKey: "held-" + name, Status: "paid",
				Amount: "100.00", Currency: "MXN", AmountRefunded: "0", CreatedAt: now, UpdatedAt: now}
			if err := holder.Create(&row).Error; err != nil {
				t.Fatal(err)
			}
			done := make(chan error, 1)
			go func() {
				if name == "record" {
					r := ext("usd-"+name, "paid")
					r.DocumentID, r.Currency = d, "USD"
					_, err := h.l.RecordExternal(ctx, h.org, r)
					done <- err
					return
				}
				c := cashCharge("usd-"+name, "10.00")
				c.DocumentID, c.Currency, c.DocumentTotal, c.Caller = d, "USD", "500.00", ""
				_, err := h.l.StartCharge(ctx, h.org, c)
				done <- err
			}()
			select {
			case err := <-done:
				t.Fatalf("finished without waiting for the document lock: %v", err)
			case <-time.After(300 * time.Millisecond):
			}
			if err := holder.Commit().Error; err != nil {
				t.Fatal(err)
			}
			select {
			case err := <-done:
				if ErrorCode(err) != CodeCurrencyMismatch {
					t.Fatalf("after the holder committed the call must see the MXN payment: %v", err)
				}
			case <-time.After(10 * time.Second):
				t.Fatal("the call never finished after the lock was released")
			}
		})
	}
}
