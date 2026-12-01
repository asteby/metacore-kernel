package capability

import (
	"sync"
	"time"

	"github.com/google/uuid"
)

// BreakerKey is what a Breaker tracks. Provider is always part of it; the
// capability and the organization only when the Breaker is configured
// PerCapability / PerOrg (a provider can be down for commerce.payments.status
// and fine for commerce.payments.session, or fail for one organization own
// credentials only).
type BreakerKey struct {
	Provider   string
	Capability string
	Org        uuid.UUID
}

// Breaker marks a provider degraded after Threshold consecutive failures and
// restores it on its next success or after Cooldown without failures. It is
// an OBSERVER: it never blocks a call, never changes a query result and the
// Executor behaves exactly as before when no Breaker is configured. The host
// reads Degraded to decide what to do (skip a shadow write, show a banner,
// page someone); the money path decides for itself.
//
//	br := capability.NewBreaker(5, 30*time.Second)
//	br.PerCapability = true
//	ex := capability.Executor{Breaker: br}
//	...
//	if br.Degraded(capability.BreakerKey{Provider: "stripe", Capability: capability.CommercePaymentsStatus}) { ... }
//
// Executor.Breaker is the ONLY feed: Executor feeds every provider result
// itself, so a host must not also call Failure from Executor.OnFailure (it
// would count each failure twice). A failure counts when it says the
// provider (not the request) is unhealthy: timeout, panic, invalid_output and
// provider_error. Canceled calls and the codes a contract declares
// (not_found, invalid_input, ...) are answers, not outages, and neither count
// nor reset the streak. Safe for concurrent use.
type Breaker struct {
	// Threshold is the number of consecutive failures that degrade a
	// provider; <= 0 disables the breaker (nothing is ever degraded).
	Threshold int
	// Cooldown is how long a degraded provider stays degraded without a new
	// failure; 0 = until it succeeds. After the cooldown the provider is
	// "half open": Degraded reports false (no OnChange is sent), and a single
	// new failure degrades it again at once.
	Cooldown time.Duration
	// IdleTTL bounds the memory of the breaker: a key with no failure for this
	// long (default DefaultBreakerIdleTTL) is forgotten, streak and all, so
	// PerOrg / PerCapability cannot grow the map without limit. A degraded key
	// with Cooldown <= 0 (until it succeeds) is kept while it stays degraded.
	IdleTTL time.Duration
	// PerCapability keys the streak by (provider, capability) instead of the
	// provider alone; PerOrg adds the organization. Set them before use.
	PerCapability, PerOrg bool
	// Now is the clock (tests); nil = time.Now.
	Now func() time.Time
	// OnChange, when set, is told when a key becomes degraded or is restored
	// by a success. It runs ASYNCHRONOUSLY on its own goroutine (a slow or
	// blocked hook can never stall a payment call), its panics are swallowed,
	// and notifications of one key may therefore arrive out of order: treat
	// them as a nudge to read Degraded, not as a log.
	OnChange func(key BreakerKey, degraded bool)

	mu        sync.Mutex
	state     map[BreakerKey]*breakerState
	lastSweep time.Time
}

type breakerState struct {
	failures int
	last     time.Time
}

// DefaultBreakerIdleTTL is Breaker.IdleTTL when unset.
const DefaultBreakerIdleTTL = time.Hour

// NewBreaker builds a Breaker with the real clock.
func NewBreaker(threshold int, cooldown time.Duration) *Breaker {
	return &Breaker{Threshold: threshold, Cooldown: cooldown}
}

func (b *Breaker) now() time.Time {
	if b.Now != nil {
		return b.Now()
	}
	return time.Now()
}

// key narrows k to what this Breaker tracks.
func (b *Breaker) key(k BreakerKey) BreakerKey {
	if !b.PerCapability {
		k.Capability = ""
	}
	if !b.PerOrg {
		k.Org = uuid.Nil
	}
	return k
}

// countsAsOutage reports whether a Result.ErrorCode is the provider health
// speaking (see Breaker).
func countsAsOutage(code string) bool {
	switch code {
	case "timeout", "panic", "invalid_output", "provider_error":
		return true
	}
	return false
}

func (b *Breaker) degradedLocked(s *breakerState) bool {
	if s == nil || b.Threshold <= 0 || s.failures < b.Threshold {
		return false
	}
	return b.Cooldown <= 0 || b.now().Sub(s.last) < b.Cooldown
}

// Failure records one failure and reports whether k is degraded now.
func (b *Breaker) Failure(k BreakerKey) bool {
	if b == nil || b.Threshold <= 0 {
		return false
	}
	k = b.key(k)
	b.mu.Lock()
	if b.state == nil {
		b.state = map[BreakerKey]*breakerState{}
	}
	b.sweepLocked()
	s := b.state[k]
	if s == nil {
		s = &breakerState{}
		b.state[k] = s
	}
	was := b.degradedLocked(s)
	s.failures++
	s.last = b.now()
	is := b.degradedLocked(s)
	b.mu.Unlock()
	if is && !was {
		b.changed(k, true)
	}
	return is
}

// Success records a success: the streak ends. OnChange(false) is sent only
// when the key was actually degraded at that moment (a success after the
// cooldown, or on a healthy key, restores nothing).
func (b *Breaker) Success(k BreakerKey) {
	if b == nil || b.Threshold <= 0 {
		return
	}
	k = b.key(k)
	b.mu.Lock()
	was := b.degradedLocked(b.state[k])
	delete(b.state, k)
	b.mu.Unlock()
	if was {
		b.changed(k, false)
	}
}

// Degraded reports whether k is currently degraded.
func (b *Breaker) Degraded(k BreakerKey) bool {
	if b == nil {
		return false
	}
	k = b.key(k)
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.degradedLocked(b.state[k])
}

// DegradedKeys lists the keys degraded now (unordered).
func (b *Breaker) DegradedKeys() []BreakerKey {
	if b == nil {
		return nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	var out []BreakerKey
	for k, s := range b.state {
		if b.degradedLocked(s) {
			out = append(out, k)
		}
	}
	return out
}

// Observe feeds one provider Result of capability for org to the breaker
// (Executor does it for every provider it calls).
func (b *Breaker) Observe(capability string, org uuid.UUID, r Result) {
	if b == nil || r.Provider == "" {
		return
	}
	k := BreakerKey{Provider: r.Provider, Capability: capability, Org: org}
	if r.OK() {
		b.Success(k)
		return
	}
	if countsAsOutage(r.ErrorCode()) {
		b.Failure(k)
	}
}

func (b *Breaker) changed(k BreakerKey, degraded bool) {
	if b.OnChange == nil {
		return
	}
	go func() {
		defer func() { _ = recover() }()
		b.OnChange(k, degraded)
	}()
}

// sweepLocked drops the keys idle for longer than IdleTTL (at most once per
// quarter of it, on the failure path: a healthy provider costs nothing).
func (b *Breaker) sweepLocked() {
	ttl := b.IdleTTL
	if ttl <= 0 {
		ttl = DefaultBreakerIdleTTL
	}
	now := b.now()
	if now.Sub(b.lastSweep) < ttl/4 {
		return
	}
	b.lastSweep = now
	for k, s := range b.state {
		if now.Sub(s.last) < ttl {
			continue
		}
		if b.Cooldown <= 0 && b.Threshold > 0 && s.failures >= b.Threshold {
			continue
		}
		delete(b.state, k)
	}
}

// size is the number of tracked keys (tests).
func (b *Breaker) size() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.state)
}
