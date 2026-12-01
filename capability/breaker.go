package capability

import (
	"context"
	"sync"
	"time"
)

// Breaker marks a provider degraded after Threshold consecutive failures and
// restores it on its next success or after Cooldown without failures. It is
// an OBSERVER: it never blocks a call, never changes a query result and the
// Executor behaves exactly as before when no Breaker is configured. The host
// reads Degraded to decide what to do (skip a shadow write, show a banner,
// page someone); the money path decides for itself.
//
//	br := capability.NewBreaker(5, 30*time.Second)
//	ex := capability.Executor{Breaker: br}
//	...
//	if br.Degraded("stripe") { ... }
//
// A failure counts when it says the provider (not the request) is unhealthy:
// timeout, panic, invalid_output and provider_error. Canceled calls and the
// codes a contract declares (not_found, invalid_input, ...) are answers, not
// outages, and neither count nor reset the streak. Safe for concurrent use.
type Breaker struct {
	// Threshold is the number of consecutive failures that degrade a
	// provider; <= 0 disables the breaker (nothing is ever degraded).
	Threshold int
	// Cooldown is how long a degraded provider stays degraded without a new
	// failure; 0 = until it succeeds. After the cooldown the provider is
	// "half open": Degraded reports false, and a single new failure degrades
	// it again at once.
	Cooldown time.Duration
	// Now is the clock (tests); nil = time.Now.
	Now func() time.Time
	// OnChange, when set, is told when a provider becomes degraded or is
	// restored by a success. It runs outside the breaker's lock, must not
	// block, and its panics are swallowed.
	OnChange func(provider string, degraded bool)

	mu    sync.Mutex
	state map[string]*breakerState
}

type breakerState struct {
	failures int
	last     time.Time
}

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

// countsAsOutage reports whether a Result.ErrorCode is the provider's health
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

// Failure records one failure of provider and reports whether it is degraded
// now.
func (b *Breaker) Failure(provider string) bool {
	if b == nil || b.Threshold <= 0 {
		return false
	}
	b.mu.Lock()
	if b.state == nil {
		b.state = map[string]*breakerState{}
	}
	s := b.state[provider]
	if s == nil {
		s = &breakerState{}
		b.state[provider] = s
	}
	was := b.degradedLocked(s)
	s.failures++
	s.last = b.now()
	is := b.degradedLocked(s)
	b.mu.Unlock()
	if is && !was {
		b.changed(provider, true)
	}
	return is
}

// Success records a success of provider: its streak ends and it is restored.
func (b *Breaker) Success(provider string) {
	if b == nil || b.Threshold <= 0 {
		return
	}
	b.mu.Lock()
	s := b.state[provider]
	was := s != nil && s.failures >= b.Threshold
	delete(b.state, provider)
	b.mu.Unlock()
	if was {
		b.changed(provider, false)
	}
}

// Degraded reports whether provider is currently degraded.
func (b *Breaker) Degraded(provider string) bool {
	if b == nil {
		return false
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.degradedLocked(b.state[provider])
}

// DegradedProviders lists the providers degraded now (unordered).
func (b *Breaker) DegradedProviders() []string {
	if b == nil {
		return nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	var out []string
	for p, s := range b.state {
		if b.degradedLocked(s) {
			out = append(out, p)
		}
	}
	return out
}

// OnFailure has the shape of Executor.OnFailure so a host can chain it from
// its own hook; Executor.Breaker already does it.
func (b *Breaker) OnFailure(_ context.Context, f Failure) {
	if countsAsOutage(f.Code) {
		b.Failure(f.Provider)
	}
}

// Observe feeds one provider Result to the breaker.
func (b *Breaker) Observe(r Result) {
	if b == nil || r.Provider == "" {
		return
	}
	if r.OK() {
		b.Success(r.Provider)
		return
	}
	if code := r.ErrorCode(); countsAsOutage(code) {
		b.Failure(r.Provider)
	}
}

func (b *Breaker) changed(provider string, degraded bool) {
	if b.OnChange == nil {
		return
	}
	defer func() { _ = recover() }()
	b.OnChange(provider, degraded)
}
