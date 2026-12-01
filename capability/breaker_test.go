package capability

import (
	"context"
	"encoding/json"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
)

type fakeClock struct{ t time.Time }

func (c *fakeClock) now() time.Time          { return c.t }
func (c *fakeClock) advance(d time.Duration) { c.t = c.t.Add(d) }

func TestBreakerDegradesAndRecovers(t *testing.T) {
	clk := &fakeClock{t: time.Unix(1_700_000_000, 0)}
	var changes []bool
	b := NewBreaker(3, time.Minute)
	b.Now = clk.now
	b.OnChange = func(_ string, d bool) { changes = append(changes, d) }
	b.Failure("stripe")
	b.Failure("stripe")
	if b.Degraded("stripe") {
		t.Fatal("degraded before the threshold")
	}
	if !b.Failure("stripe") || !b.Degraded("stripe") || b.Degraded("clip") {
		t.Fatal("not degraded at the threshold (or leaked to another provider)")
	}
	// A success restores it and ends the streak.
	b.Success("stripe")
	if b.Degraded("stripe") || len(changes) != 2 || !changes[0] || changes[1] {
		t.Fatalf("recovery: %v %v", b.Degraded("stripe"), changes)
	}
	for i := 0; i < 3; i++ {
		b.Failure("stripe")
	}
	// Cooldown without failures: half open, one more failure degrades again.
	clk.advance(2 * time.Minute)
	if b.Degraded("stripe") {
		t.Fatal("still degraded after the cooldown")
	}
	if !b.Failure("stripe") {
		t.Fatal("a failed probe must degrade at once")
	}
	if got := b.DegradedProviders(); len(got) != 1 || got[0] != "stripe" {
		t.Fatalf("%v", got)
	}
}

func TestBreakerDisabledAndNilAreInert(t *testing.T) {
	var nilB *Breaker
	nilB.Failure("x")
	nilB.Success("x")
	nilB.Observe(Result{Provider: "x", Err: ErrTimeout})
	if nilB.Degraded("x") {
		t.Fatal("nil breaker degraded")
	}
	off := NewBreaker(0, 0)
	for i := 0; i < 10; i++ {
		off.Failure("x")
	}
	if off.Degraded("x") {
		t.Fatal("Threshold 0 must disable")
	}
}

func TestBreakerCountsOnlyOutages(t *testing.T) {
	b := NewBreaker(1, 0)
	for _, err := range []error{context_canceled(), NewCodedError("not_found", "x")} {
		b.Observe(Result{Provider: "p", Err: err})
	}
	if b.Degraded("p") {
		t.Fatal("canceled / a declared-style code are answers, not outages")
	}
	b.Observe(Result{Provider: "p", Err: ErrTimeout})
	if !b.Degraded("p") {
		t.Fatal("timeout must count")
	}
	b.Observe(Result{Provider: "p", Output: json.RawMessage(`{}`)})
	if b.Degraded("p") {
		t.Fatal("success must restore")
	}
}

func context_canceled() error { return context.Canceled }

// The Executor feeds the breaker but its results and calls are unchanged.
func TestExecutorBreakerDoesNotChangeResults(t *testing.T) {
	c, ok := Lookup(CommercePaymentsStatus)
	if !ok {
		t.Fatal("no contract")
	}
	var calls atomic.Int32
	invoke := func(context.Context, Call) (json.RawMessage, error) {
		calls.Add(1)
		return nil, errors.New("boom")
	}
	in := map[string]any{"order_ref": "SO-1", "provider_ref": "x"}
	run := func(e Executor) QueryResult {
		res, err := e.Run(context.Background(), c, uuid.New(), "mx", []Provider{{Addon: "mercadopago"}}, in, invoke)
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	br := NewBreaker(2, 0)
	plain, withB := run(Executor{}), Executor{Breaker: br}
	var last QueryResult
	for i := 0; i < 4; i++ {
		last = run(withB)
	}
	if plain.Results[0].ErrorCode() != last.Results[0].ErrorCode() || calls.Load() != 5 {
		t.Fatalf("breaker changed behaviour: %q vs %q, %d calls", plain.Results[0].ErrorCode(), last.Results[0].ErrorCode(), calls.Load())
	}
	if !br.Degraded("mercadopago") {
		t.Fatal("4 provider_error results must degrade at threshold 2")
	}
}
