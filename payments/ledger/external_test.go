package ledger

import (
	"context"
	"encoding/json"
	"sync"
	"testing"

	"github.com/asteby/metacore-kernel/capability"
	"github.com/asteby/metacore-kernel/dynamic"
	"github.com/asteby/metacore-kernel/payments"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

func ext(ref, status string) ExternalPayment {
	return ExternalPayment{
		DocumentType: "sales_order", DocumentID: "SO-9", Channel: payments.ChannelOnline, Provider: "mercadopago",
		ProviderRef: ref, Status: payments.Status(status), Amount: "100.00", Currency: "MXN",
	}
}

func countPayments(t *testing.T, db *gorm.DB) int64 {
	t.Helper()
	var n int64
	if err := db.Model(&paymentRow{}).Count(&n).Error; err != nil {
		t.Fatal(err)
	}
	return n
}

func TestRecordExternalIsIdempotent(t *testing.T) {
	eachDialect(t, func(t *testing.T, db *gorm.DB) {
		h := newHarness(t, db)
		first, err := h.l.RecordExternal(ctx, h.org, ext("pay_1", "pending"))
		if err != nil || first.Replay || first.Payment.Status != payments.StatusPending || first.Payment.IdempotencyKey != "external:pay_1" {
			t.Fatalf("first: %+v %v", first, err)
		}
		again, err := h.l.RecordExternal(ctx, h.org, ext("pay_1", "paid"))
		if err != nil || !again.Replay || again.Payment.ID != first.Payment.ID || again.Payment.Status != payments.StatusPending {
			t.Fatalf("replay must return the stored payment untouched: %+v %v", again, err)
		}
		byKey := ext("pay_1", "pending")
		byKey.IdempotencyKey = "external:pay_1"
		if r, err := h.l.RecordExternal(ctx, h.org, byKey); err != nil || !r.Replay {
			t.Fatalf("by key: %+v %v", r, err)
		}
		if n := countPayments(t, db); n != 1 {
			t.Fatalf("%d rows", n)
		}
		// Same ref in another org is another payment.
		if r, err := h.l.RecordExternal(ctx, uuid.New(), ext("pay_1", "pending")); err != nil || r.Replay {
			t.Fatalf("other org: %+v %v", r, err)
		}
		// Conflicts are not second payments.
		other := ext("pay_1", "pending")
		other.Amount = "99.00"
		if _, err := h.l.RecordExternal(ctx, h.org, other); ErrorCode(err) != CodeIdempotency {
			t.Fatalf("other amount: %v", err)
		}
		other = ext("pay_1", "pending")
		other.Currency = "USD"
		if _, err := h.l.RecordExternal(ctx, h.org, other); ErrorCode(err) != CodeIdempotency {
			t.Fatalf("other currency: %v", err)
		}
		other = ext("pay_2", "pending")
		other.IdempotencyKey = "external:pay_1"
		if _, err := h.l.RecordExternal(ctx, h.org, other); ErrorCode(err) != CodeIdempotency {
			t.Fatalf("key of another ref: %v", err)
		}
	})
}

// N goroutines recording the same provider_ref are one row.
func TestRecordExternalConcurrent(t *testing.T) {
	eachDialect(t, func(t *testing.T, db *gorm.DB) {
		h := newHarness(t, db)
		const n = 16
		var wg sync.WaitGroup
		ids := make([]string, n)
		errs := make([]error, n)
		created := make([]bool, n)
		for i := 0; i < n; i++ {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				r, err := h.l.RecordExternal(ctx, h.org, ext("pay_race", "paid"))
				ids[i], errs[i], created[i] = r.Payment.ID, err, !r.Replay
			}(i)
		}
		wg.Wait()
		made := 0
		for i := range ids {
			if errs[i] != nil {
				t.Fatalf("call %d: %v", i, errs[i])
			}
			if ids[i] != ids[0] {
				t.Fatalf("different payments: %v", ids)
			}
			if created[i] {
				made++
			}
		}
		if made != 1 || countPayments(t, db) != 1 {
			t.Fatalf("created by %d calls, %d rows", made, countPayments(t, db))
		}
		var ev int64
		db.Model(&eventRow{}).Where("reason = ?", ReasonExternal).Count(&ev)
		updated := 0
		for _, e := range h.events {
			if e.event == capability.CommercePaymentsUpdated {
				updated++
			}
		}
		if ev != 1 || updated != 1 {
			t.Fatalf("audit events %d, updated events %d", ev, updated)
		}
	})
}

func TestRecordExternalMoneyPerRow(t *testing.T) {
	eachDialect(t, func(t *testing.T, db *gorm.DB) {
		h := newHarness(t, db)
		bad := func(name string, mut func(*ExternalPayment)) {
			t.Helper()
			r := ext("bad_"+name, "paid")
			mut(&r)
			if _, err := h.l.RecordExternal(ctx, h.org, r); ErrorCode(err) != CodeInvalidInput {
				t.Fatalf("%s: %v", name, err)
			}
		}
		bad("three decimals MXN", func(r *ExternalPayment) { r.Amount = "10.005" })
		bad("decimals JPY", func(r *ExternalPayment) { r.Currency, r.Amount = "JPY", "100.50" })
		bad("zero", func(r *ExternalPayment) { r.Amount = "0.00" })
		bad("negative", func(r *ExternalPayment) { r.Amount = "-1.00" })
		bad("float form", func(r *ExternalPayment) { r.Amount = "1e2" })
		bad("currency", func(r *ExternalPayment) { r.Currency = "mxn" })
		bad("no ref", func(r *ExternalPayment) { r.ProviderRef = " " })
		bad("no status", func(r *ExternalPayment) { r.Status = "" })
		bad("unknown status word", func(r *ExternalPayment) { r.Status, r.ProviderStatus = "", "on_the_moon" })
		bad("refunded above amount", func(r *ExternalPayment) { r.Status, r.AmountRefunded = payments.StatusPartiallyRefunded, "150.00" })
		bad("refunds on open payment", func(r *ExternalPayment) { r.Status, r.AmountRefunded = payments.StatusPending, "10.00" })
		bad("bad branch", func(r *ExternalPayment) { r.BranchID = "not-a-uuid" })
		if countPayments(t, db) != 0 {
			t.Fatal("a rejected record left a row")
		}
		// Currency by row, no conversion: JPY (0 decimals) next to MXN and USD.
		jp := ext("jp", "paid")
		jp.Currency, jp.Amount = "JPY", "1500"
		us := ext("us", "paid")
		us.Currency, us.Amount, us.DocumentID = "USD", "12.34", "SO-10"
		for _, r := range []ExternalPayment{jp, us, ext("mx", "paid")} {
			if _, err := h.l.RecordExternal(ctx, h.org, r); err != nil {
				t.Fatalf("%s: %v", r.Currency, err)
			}
		}
		var cur []string
		db.Model(&paymentRow{}).Order("currency").Pluck("currency", &cur)
		if len(cur) != 3 || cur[0] != "JPY" || cur[1] != "MXN" || cur[2] != "USD" {
			t.Fatalf("currencies %v", cur)
		}
	})
}

func TestRecordExternalProviderStatusMapping(t *testing.T) {
	eachDialect(t, func(t *testing.T, db *gorm.DB) {
		h := newHarness(t, db)
		h.l.cfg.StatusAliases = map[string]map[string]payments.Status{"mercadopago": {"charged_back_review": payments.StatusPaid}}
		for word, want := range map[string]payments.Status{
			"approved": payments.StatusPaid, "in_process": payments.StatusPending, "rejected": payments.StatusFailed,
			"requires_capture": payments.StatusAuthorized, "Canceled": payments.StatusCancelled, "charged_back_review": payments.StatusPaid,
		} {
			r := ext("ps_"+word, "")
			r.ProviderStatus = word
			got, err := h.l.RecordExternal(ctx, h.org, r)
			if err != nil || got.Payment.Status != want {
				t.Fatalf("%s: %+v %v", word, got.Payment.Status, err)
			}
		}
	})
}

func TestRecordExternalGuestRules(t *testing.T) {
	eachDialect(t, func(t *testing.T, db *gorm.DB) {
		h := newHarness(t, db)
		r := ext("g1", "paid")
		r.Caller, r.Provider = "clip", "mercadopago"
		if _, err := h.l.RecordExternal(ctx, h.org, r); ErrorCode(err) != CodeForbidden {
			t.Fatalf("another provider: %v", err)
		}
		r.Caller, r.Provider = "pos", ""
		if _, err := h.l.RecordExternal(ctx, h.org, r); ErrorCode(err) != CodeForbidden {
			t.Fatalf("non provider: %v", err)
		}
		r.Caller = "mercadopago"
		got, err := h.l.RecordExternal(ctx, h.org, r)
		if err != nil || got.Payment.Provider != "mercadopago" {
			t.Fatalf("own: %+v %v", got, err)
		}
	})
}

func TestRecordExternalEventsAndContract(t *testing.T) {
	eachDialect(t, func(t *testing.T, db *gorm.DB) {
		h := newHarness(t, db)
		if _, err := h.l.RecordExternal(ctx, h.org, ext("ev1", "paid")); err != nil {
			t.Fatal(err)
		}
		if len(h.confirmed()) != 0 {
			t.Fatal("a recorded payment must not publish commerce.payments.confirmed")
		}
		var ups []published
		for _, e := range h.events {
			if e.event == capability.CommercePaymentsUpdated {
				ups = append(ups, e)
			}
		}
		if len(ups) != 1 || ups[0].emitter != "mercadopago" || ups[0].payload["change"] != ChangeRecorded {
			t.Fatalf("events %+v", h.events)
		}
		c, ok := capability.LookupEvent(capability.CommercePaymentsUpdated)
		if !ok || c.ContractVersion() != 1 {
			t.Fatalf("contract %+v", c)
		}
		raw, _ := json.Marshal(ups[0].payload)
		if problems := c.ValidatePayload(raw); len(problems) > 0 {
			t.Fatalf("payload breaks its own contract: %v\n%s", problems, raw)
		}
	})
}

// After a record the provider's re-reads apply normally (it is not an
// orphan), and the states are monotonic.
func TestObserveMonotonicAfterRecord(t *testing.T) {
	eachDialect(t, func(t *testing.T, db *gorm.DB) {
		h := newHarness(t, db)
		rec, err := h.l.RecordExternal(ctx, h.org, ext("mono", "pending"))
		if err != nil {
			t.Fatal(err)
		}
		o := payments.Outcome{OrderRef: "SO-9", Status: payments.StatusPaid, Amount: "100.00", Currency: "MXN", ProviderRef: "mono", EventID: "e1"}
		obs, err := h.l.Observe(ctx, h.org, "mercadopago", "", o, payments.SourceWebhook)
		if err != nil || obs.Orphan || obs.Decision != payments.Apply || obs.Payment.ID != rec.Payment.ID {
			t.Fatalf("paid: %+v %v", obs, err)
		}
		o = payments.Outcome{OrderRef: "SO-9", Status: payments.StatusRefunded, Amount: "100.00", AmountRefunded: "100.00", Currency: "MXN", ProviderRef: "mono", EventID: "e2"}
		if obs, err = h.l.Observe(ctx, h.org, "mercadopago", "", o, payments.SourceWebhook); err != nil || obs.Payment.Status != payments.StatusRefunded {
			t.Fatalf("refunded: %+v %v", obs, err)
		}
		// refunded never goes back to paid, not even on a second consistent
		// reconcile read (a human decides).
		for i, src := range []payments.Source{payments.SourceWebhook, payments.SourceReconcile, payments.SourceReconcile} {
			back := payments.Outcome{OrderRef: "SO-9", Status: payments.StatusPaid, Amount: "100.00", Currency: "MXN", ProviderRef: "mono", EventID: "back" + string(rune('a'+i))}
			obs, err = h.l.Observe(ctx, h.org, "mercadopago", "", back, src)
			if err != nil || obs.Decision == payments.Apply || obs.Corrected || obs.Payment.Status != payments.StatusRefunded {
				t.Fatalf("read %d: %+v %v", i, obs, err)
			}
		}
		// partially_refunded does not replace refunded, amount_refunded does not drop.
		part := payments.Outcome{OrderRef: "SO-9", Status: payments.StatusPartiallyRefunded, Amount: "100.00", AmountRefunded: "30.00", Currency: "MXN", ProviderRef: "mono", EventID: "p1"}
		if obs, err = h.l.Observe(ctx, h.org, "mercadopago", "", part, payments.SourceWebhook); err != nil || obs.Payment.Status != payments.StatusRefunded || obs.Payment.AmountRefunded != "100.00" {
			t.Fatalf("partial after refunded: %+v %v", obs, err)
		}
	})
}

// A refund update never rewrites the payment's money-describing columns and
// amount_refunded only grows.
func TestRefundUpdatesKeepPaymentFacts(t *testing.T) {
	eachDialect(t, func(t *testing.T, db *gorm.DB) {
		h := newHarness(t, db)
		r := ext("facts", "paid")
		r.Fee, r.Net, r.Method = "3.00", "97.00", "credit_card"
		if _, err := h.l.RecordExternal(ctx, h.org, r); err != nil {
			t.Fatal(err)
		}
		up := payments.Outcome{OrderRef: "SO-9", Kind: payments.KindRefund, Status: payments.StatusPartiallyRefunded, Amount: "20.00", Currency: "MXN",
			ProviderRef: "facts", EventID: "r1", Fee: "0.50", NetAmount: "19.50", Method: "other"}
		obs, err := h.l.Observe(ctx, h.org, "mercadopago", "", up, payments.SourceWebhook)
		if err != nil || obs.Decision != payments.Apply {
			t.Fatalf("%+v %v", obs, err)
		}
		p := obs.Payment
		if p.Fee != "3.00" || p.Net != "97.00" || p.Method != "credit_card" || p.Amount != "100.00" || p.AmountRefunded != "20.00" {
			t.Fatalf("refund update rewrote the payment: %+v", p)
		}
		up.EventID = "r2"
		if obs, err = h.l.Observe(ctx, h.org, "mercadopago", "", up, payments.SourceWebhook); err != nil || obs.Payment.AmountRefunded != "40.00" {
			t.Fatalf("second refund: %+v %v", obs, err)
		}
	})
}

func TestRecordExternalStampsBranchAndOwner(t *testing.T) {
	eachDialect(t, func(t *testing.T, db *gorm.DB) {
		h := newHarness(t, db)
		b1, o1 := uuid.New(), uuid.New()
		r := ext("br1", "paid")
		r.BranchID, r.DataOwnerID = b1.String(), o1.String()
		got, err := h.l.RecordExternal(ctx, h.org, r)
		if err != nil || got.Payment.BranchID != b1.String() || got.Payment.DataOwnerID != o1.String() {
			t.Fatalf("explicit: %+v %v", got.Payment, err)
		}
		// From the context the host already carries.
		b2, o2 := uuid.New(), uuid.New()
		cx := dynamic.WithBranchID(context.Background(), b2.String())
		cx = dynamic.WithOwnerScope(cx, dynamic.OwnerScope{Mode: dynamic.OwnerModeTenant, Write: o2, Read: []uuid.UUID{o2}})
		if got, err = h.l.RecordExternal(cx, h.org, ext("br2", "paid")); err != nil || got.Payment.BranchID != b2.String() || got.Payment.DataOwnerID != o2.String() {
			t.Fatalf("context: %+v %v", got.Payment, err)
		}
		// Explicit wins over context; legacy owner mode stamps nothing.
		cx = dynamic.WithOwnerScope(dynamic.WithBranchID(context.Background(), b2.String()), dynamic.OwnerScope{Mode: dynamic.OwnerModeLegacy, Write: o2})
		r = ext("br3", "paid")
		r.BranchID = b1.String()
		if got, err = h.l.RecordExternal(cx, h.org, r); err != nil || got.Payment.BranchID != b1.String() || got.Payment.DataOwnerID != "" {
			t.Fatalf("explicit over context: %+v %v", got.Payment, err)
		}
		// No branch tenancy: NULL, as before.
		if got, err = h.l.RecordExternal(ctx, h.org, ext("br4", "paid")); err != nil || got.Payment.BranchID != "" || got.Payment.DataOwnerID != "" {
			t.Fatalf("none: %+v %v", got.Payment, err)
		}
		// The updated event rides the branch of the payment (dispatcher stamp).
		var branches []string
		h2 := newHarness(t, db)
		h2.l.cfg.Publish = func(c context.Context, _, ev string, _ uuid.UUID, _ any) error {
			if ev == capability.CommercePaymentsUpdated {
				branches = append(branches, dynamic.BranchIDFromContext(c))
			}
			return nil
		}
		r = ext("br5", "paid")
		r.BranchID = b1.String()
		if _, err = h2.l.RecordExternal(ctx, h2.org, r); err != nil || len(branches) != 1 || branches[0] != b1.String() {
			t.Fatalf("event branch %v %v", branches, err)
		}
		// StartCharge (drawer cash) and refunds carry it too.
		cc := cashCharge("kb", "100.00")
		cc.BranchID = b1.String()
		res, err := h.l.StartCharge(ctx, h.org, cc)
		if err != nil || res.Payment.BranchID != b1.String() {
			t.Fatalf("charge: %+v %v", res.Payment, err)
		}
		rf, err := h.l.CreateRefund(ctx, h.org, RefundRequest{PaymentID: res.Payment.ID, Amount: "10", Destination: payments.RefundToCash, IdempotencyKey: "rk"})
		if err != nil || rf.Refund.BranchID != b1.String() {
			t.Fatalf("refund: %+v %v", rf.Refund, err)
		}
	})
}

// Ledgers created by an older kernel get the columns, once, idempotently.
func TestMigrateAddsBranchColumns(t *testing.T) {
	eachDialect(t, func(t *testing.T, db *gorm.DB) {
		if err := Migrate(ctx, db); err != nil {
			t.Fatal(err)
		}
		// Back to the old shape: no indexes on, no columns.
		for _, q := range []string{
			"DROP INDEX idx_" + TablePayments + "_branch", "DROP INDEX idx_" + TableRefunds + "_branch", "DROP INDEX idx_" + TablePayments + "_owner",
			"ALTER TABLE " + TablePayments + " DROP COLUMN branch_id", "ALTER TABLE " + TablePayments + " DROP COLUMN data_owner_id",
			"ALTER TABLE " + TableRefunds + " DROP COLUMN branch_id", "ALTER TABLE " + TableRefunds + " DROP COLUMN data_owner_id",
		} {
			if err := db.Exec(q).Error; err != nil {
				t.Fatalf("%s: %v", q, err)
			}
		}
		id := uuid.New()
		if err := db.Exec("INSERT INTO "+TablePayments+" (id, organization_id, document_type, document_id, channel, provider, idempotency_key, status, amount, currency) VALUES (?, ?, 'so', '1', 'online', 'p', 'k', 'paid', '10', 'MXN')", id, uuid.New()).Error; err != nil {
			t.Fatal(err)
		}
		for i := 0; i < 2; i++ {
			if err := Migrate(ctx, db); err != nil {
				t.Fatalf("migrate %d: %v", i, err)
			}
		}
		m := db.Migrator()
		for _, tbl := range []string{TablePayments, TableRefunds} {
			for _, c := range BranchColumns {
				if !m.HasColumn(tbl, c) {
					t.Fatalf("%s.%s missing", tbl, c)
				}
			}
		}
		var row paymentRow
		if err := db.Where("id = ?", id).Take(&row).Error; err != nil || row.BranchID != nil || row.Status != "paid" {
			t.Fatalf("old row: %+v %v", row, err)
		}
		if !m.HasIndex(&paymentRow{}, "idx_"+TablePayments+"_branch") {
			t.Fatal("branch index missing")
		}
	})
}

func TestHostRecordContract(t *testing.T) {
	eachDialect(t, func(t *testing.T, db *gorm.DB) {
		h := newHarness(t, db)
		hq := HostQuerier{Ledger: h.l}
		in := map[string]any{
			"document_type": "sales_order", "document_id": "SO-7", "channel": "online", "provider": "mercadopago",
			"provider_ref": "hq1", "amount": "50.00", "currency": "MXN", "provider_status": "approved",
		}
		call := func(caller string) (map[string]any, error) {
			res, err := hq.Query(ctx, capability.Query{Org: h.org, Capability: ChargeRecord, Input: in, Caller: caller})
			if err != nil {
				return nil, err
			}
			raw, err := res.One()
			if err != nil {
				return nil, err
			}
			var m map[string]any
			_ = json.Unmarshal(raw, &m)
			return m, nil
		}
		out, err := call("")
		if err != nil || out["payment"].(map[string]any)["status"] != "paid" || out["replay"] != nil {
			t.Fatalf("%v %v", out, err)
		}
		if out, err = call("mercadopago"); err != nil || out["replay"] != true {
			t.Fatalf("replay: %v %v", out, err)
		}
		if _, err = call("clip"); err == nil {
			t.Fatal("another provider recorded as mercadopago")
		}
		in["amount"] = "50.005"
		if _, err = call(""); err == nil {
			t.Fatal("sub-cent amount accepted")
		}
	})
}

// The confirmed payload the ledger already published keeps validating
// against its event contract (verified, not changed).
func TestConfirmedPayloadMatchesContract(t *testing.T) {
	eachDialect(t, func(t *testing.T, db *gorm.DB) {
		h := newHarness(t, db)
		if _, err := h.l.RecordExternal(ctx, h.org, ext("cf", "pending")); err != nil {
			t.Fatal(err)
		}
		o := payments.Outcome{OrderRef: "SO-9", Status: payments.StatusPaid, Amount: "100.00", Currency: "MXN", ProviderRef: "cf", EventID: "c1"}
		if _, err := h.l.Observe(ctx, h.org, "mercadopago", "", o, payments.SourceWebhook); err != nil {
			t.Fatal(err)
		}
		cs := h.confirmed()
		if len(cs) != 1 {
			t.Fatalf("%d confirmed", len(cs))
		}
		c, _ := capability.LookupEvent(capability.CommercePaymentsConfirmed)
		raw, _ := json.Marshal(cs[0].payload)
		if problems := c.ValidatePayload(raw); len(problems) > 0 {
			t.Fatalf("%v\n%s", problems, raw)
		}
		// And the same change also went out as updated (status_changed).
		var got []string
		for _, e := range h.events {
			if e.event == capability.CommercePaymentsUpdated {
				got = append(got, e.payload["change"].(string))
			}
		}
		if len(got) != 2 || got[0] != ChangeRecorded || got[1] != ChangeStatus {
			t.Fatalf("updated changes %v", got)
		}
	})
}

// A panicking publisher cannot take the ledger down after the commit.
func TestPublisherPanicIsContained(t *testing.T) {
	db := sqliteDB(t)
	h := newHarness(t, db)
	h.l.cfg.Publish = func(context.Context, string, string, uuid.UUID, any) error { panic("boom") }
	if _, err := h.l.RecordExternal(ctx, h.org, ext("pp", "paid")); err != nil {
		t.Fatal(err)
	}
}
