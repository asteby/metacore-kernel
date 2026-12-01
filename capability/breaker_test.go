package capability

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
)

type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *fakeClock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}
func (c *fakeClock) advance(d time.Duration) { c.mu.Lock(); c.t = c.t.Add(d); c.mu.Unlock() }

func key(p string) BreakerKey { return BreakerKey{Provider: p} }

func TestBreakerDegradesAndRecovers(t *testing.T) {
	clk := &fakeClock{t: time.Unix(1_700_000_000, 0)}
	changes := make(chan bool, 10)
	b := NewBreaker(3, time.Minute)
	b.Now = clk.now
	b.OnChange = func(_ BreakerKey, d bool) { changes <- d }
	b.Failure(key("stripe"))
	b.Failure(key("stripe"))
	if b.Degraded(key("stripe")) {
		t.Fatal("degraded before the threshold")
	}
	if !b.Failure(key("stripe")) || !b.Degraded(key("stripe")) || b.Degraded(key("clip")) {
		t.Fatal("not degraded at the threshold (or leaked to another provider)")
	}
	if d := <-changes; !d {
		t.Fatal("first notification must be degraded=true")
	}
	// A success restores it and ends the streak.
	b.Success(key("stripe"))
	if b.Degraded(key("stripe")) {
		t.Fatal("not restored")
	}
	if d := <-changes; d {
		t.Fatal("second notification must be degraded=false")
	}
	// A success on a healthy key restores nothing: no spurious OnChange(false).
	b.Success(key("stripe"))
	b.Success(key("never-failed"))
	for i := 0; i < 3; i++ {
		b.Failure(key("stripe"))
	}
	<-changes
	// Cooldown without failures: half open, one more failure degrades again.
	clk.advance(2 * time.Minute)
	if b.Degraded(key("stripe")) {
		t.Fatal("still degraded after the cooldown")
	}
	// A success AFTER the cooldown has nothing to restore either.
	probe := NewBreaker(1, time.Minute)
	probe.Now = clk.now
	n := int32(0)
	probe.OnChange = func(BreakerKey, bool) { atomic.AddInt32(&n, 1) }
	probe.Failure(key("p"))
	clk.advance(2 * time.Minute)
	probe.Success(key("p"))
	time.Sleep(50 * time.Millisecond)
	if got := atomic.LoadInt32(&n); got != 1 {
		t.Fatalf("OnChange called %d times, want only the degrade", got)
	}
	if !b.Failure(key("stripe")) {
		t.Fatal("a failed probe must degrade at once")
	}
	if got := b.DegradedKeys(); len(got) != 1 || got[0].Provider != "stripe" {
		t.Fatalf("%v", got)
	}
	select {
	case d := <-changes:
		if !d {
			t.Fatal("unexpected restore")
		}
	case <-time.After(time.Second):
		t.Fatal("no degrade notification after the failed probe")
	}
}

func TestBreakerKeyScope(t *testing.T) {
	org1, org2 := uuid.New(), uuid.New()
	st := BreakerKey{Provider: "stripe", Capability: CommercePaymentsStatus, Org: org1}
	se := BreakerKey{Provider: "stripe", Capability: CommercePaymentsSession, Org: org1}
	other := BreakerKey{Provider: "stripe", Capability: CommercePaymentsStatus, Org: org2}

	byProvider := NewBreaker(1, 0)
	byProvider.Failure(st)
	if !byProvider.Degraded(se) || !byProvider.Degraded(other) {
		t.Fatal("default scope is the provider alone")
	}

	scoped := NewBreaker(1, 0)
	scoped.PerCapability, scoped.PerOrg = true, true
	scoped.Failure(st)
	if !scoped.Degraded(st) || scoped.Degraded(se) || scoped.Degraded(other) {
		t.Fatal("(provider, capability, org) must be independent keys")
	}
	scoped.Success(se) // another key's success does not restore this one
	if !scoped.Degraded(st) {
		t.Fatal("success of another capability restored the key")
	}

	capOnly := NewBreaker(1, 0)
	capOnly.PerCapability = true
	capOnly.Failure(st)
	if capOnly.Degraded(se) || !capOnly.Degraded(other) {
		t.Fatal("PerCapability without PerOrg")
	}
}

func TestBreakerDisabledAndNilAreInert(t *testing.T) {
	var nilB *Breaker
	nilB.Failure(key("x"))
	nilB.Success(key("x"))
	nilB.Observe("c", uuid.Nil, Result{Provider: "x", Err: ErrTimeout})
	if nilB.Degraded(key("x")) || nilB.DegradedKeys() != nil {
		t.Fatal("nil breaker degraded")
	}
	off := NewBreaker(0, 0)
	for i := 0; i < 10; i++ {
		off.Failure(key("x"))
	}
	if off.Degraded(key("x")) {
		t.Fatal("Threshold 0 must disable")
	}
}

func TestBreakerCountsOnlyOutages(t *testing.T) {
	b := NewBreaker(1, 0)
	for _, err := range []error{context.Canceled, NewCodedError("not_found", "x")} {
		b.Observe("c", uuid.Nil, Result{Provider: "p", Err: err})
	}
	if b.Degraded(key("p")) {
		t.Fatal("canceled / a declared-style code are answers, not outages")
	}
	b.Observe("c", uuid.Nil, Result{Provider: "p", Err: ErrTimeout})
	if !b.Degraded(key("p")) {
		t.Fatal("timeout must count")
	}
	b.Observe("c", uuid.Nil, Result{Provider: "p", Output: json.RawMessage(`{}`)})
	if b.Degraded(key("p")) {
		t.Fatal("success must restore")
	}
}

// A blocked OnChange never stalls the caller, and concurrent use is race-free
// (run with -race).
func TestBreakerConcurrentAndBlockingHook(t *testing.T) {
	release := make(chan struct{})
	b := NewBreaker(5, time.Second)
	b.PerCapability = true
	b.OnChange = func(BreakerKey, bool) { <-release }
	var wg sync.WaitGroup
	done := make(chan struct{})
	go func() {
		for g := 0; g < 16; g++ {
			wg.Add(1)
			go func(g int) {
				defer wg.Done()
				k := BreakerKey{Provider: "p", Capability: []string{"a", "b", "c"}[g%3]}
				for i := 0; i < 200; i++ {
					switch i % 7 {
					case 0:
						b.Success(k)
					default:
						b.Failure(k)
					}
					b.Degraded(k)
					b.DegradedKeys()
				}
			}(g)
		}
		wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("a blocked OnChange stalled Failure / Success")
	}
	close(release)
}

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
	org := uuid.New()
	run := func(e Executor) QueryResult {
		res, err := e.Run(context.Background(), c, org, "mx", []Provider{{Addon: "mercadopago"}}, in, invoke)
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	br := NewBreaker(2, 0)
	br.PerCapability, br.PerOrg = true, true
	plain, withB := run(Executor{}), Executor{Breaker: br}
	var last QueryResult
	for i := 0; i < 4; i++ {
		last = run(withB)
	}
	if plain.Results[0].ErrorCode() != last.Results[0].ErrorCode() || calls.Load() != 5 {
		t.Fatalf("breaker changed behaviour: %q vs %q, %d calls", plain.Results[0].ErrorCode(), last.Results[0].ErrorCode(), calls.Load())
	}
	k := BreakerKey{Provider: "mercadopago", Capability: CommercePaymentsStatus, Org: org}
	if !br.Degraded(k) || br.Degraded(BreakerKey{Provider: "mercadopago", Capability: CommercePaymentsSession, Org: org}) {
		t.Fatal("4 provider_error results must degrade exactly the (provider, capability, org) key")
	}
}

// PerOrg / PerCapability cannot grow the state without limit.
func TestBreakerForgetsIdleKeys(t *testing.T) {
	clk := &fakeClock{t: time.Unix(1_700_000_000, 0)}
	b := NewBreaker(3, time.Minute)
	b.PerOrg = true
	b.Now = clk.now
	b.IdleTTL = time.Hour
	for i := 0; i < 500; i++ {
		b.Failure(BreakerKey{Provider: "p", Org: uuid.New()})
	}
	if b.size() != 500 {
		t.Fatalf("size %d", b.size())
	}
	clk.advance(2 * time.Hour)
	b.Failure(BreakerKey{Provider: "p", Org: uuid.New()}) // triggers the sweep
	if b.size() != 1 {
		t.Fatalf("idle keys not forgotten: %d", b.size())
	}
	// A degraded key with no cooldown (until success) is kept.
	keep := NewBreaker(1, 0)
	keep.Now, keep.IdleTTL = clk.now, time.Hour
	keep.Failure(key("down"))
	clk.advance(3 * time.Hour)
	keep.Failure(key("other"))
	if !keep.Degraded(key("down")) {
		t.Fatal("a provider still down was forgotten")
	}
}
