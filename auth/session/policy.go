package session

import "time"

// Hard limits. Policy values above them are clamped, never honoured.
const (
	MaxRememberTTL  = 90 * 24 * time.Hour
	MaxAccessTTL    = time.Hour
	// MinAccessTTL keeps the refresh cadence sane (a tiny TTL would hammer the
	// refresh endpoint and break clients with clock skew).
	MinAccessTTL = 2 * time.Minute
	MaxIdleTTL      = 7 * 24 * time.Hour
	MaxDevicesLimit = 50
	// MaxRememberAbsoluteTTL is the hard lifetime of a remember-me session no
	// matter how often it slides: 90 days in total, then a fresh sign-in.
	MaxRememberAbsoluteTTL = 90 * 24 * time.Hour
)

// Policy holds the lifetimes of a session. Zero fields take the defaults.
type Policy struct {
	// AccessTTL is the lifetime of the access JWT minted on each refresh.
	AccessTTL time.Duration `json:"access_ttl"`
	// IdleTTL is the sliding window of a session WITHOUT remember-me.
	IdleTTL time.Duration `json:"idle_ttl"`
	// RememberTTL is the sliding window of a remember-me session.
	RememberTTL time.Duration `json:"remember_ttl"`
	// MaxDevices is how many active sessions a user may hold; the oldest are
	// revoked when it is exceeded.
	MaxDevices int `json:"max_devices"`
	// ReuseGrace absorbs a legitimate race (two tabs, a retry after a lost
	// response) before a replayed token is treated as theft.
	ReuseGrace time.Duration `json:"reuse_grace"`
}

// DefaultPolicy returns the baseline: 15 min access, 12 h idle, 30 d remember,
// 10 devices, 60 s grace (longer than any client refresh timeout, so a response
// lost in flight is always retried INSIDE the window).
func DefaultPolicy() Policy {
	return Policy{
		AccessTTL:   15 * time.Minute,
		IdleTTL:     12 * time.Hour,
		RememberTTL: 30 * 24 * time.Hour,
		MaxDevices:  10,
		ReuseGrace:  60 * time.Second,
	}
}

// Normalize fills defaults and clamps to the hard limits.
func (p Policy) Normalize() Policy {
	d := DefaultPolicy()
	if p.AccessTTL <= 0 {
		p.AccessTTL = d.AccessTTL
	}
	if p.IdleTTL <= 0 {
		p.IdleTTL = d.IdleTTL
	}
	if p.RememberTTL <= 0 {
		p.RememberTTL = d.RememberTTL
	}
	if p.MaxDevices <= 0 {
		p.MaxDevices = d.MaxDevices
	}
	if p.ReuseGrace <= 0 {
		p.ReuseGrace = d.ReuseGrace
	}
	p.AccessTTL = minDur(p.AccessTTL, MaxAccessTTL)
	if p.AccessTTL < MinAccessTTL {
		p.AccessTTL = MinAccessTTL
	}
	p.IdleTTL = minDur(p.IdleTTL, MaxIdleTTL)
	p.RememberTTL = minDur(p.RememberTTL, MaxRememberTTL)
	if p.MaxDevices > MaxDevicesLimit {
		p.MaxDevices = MaxDevicesLimit
	}
	p.ReuseGrace = minDur(p.ReuseGrace, time.Minute)
	return p
}

// window returns the sliding and absolute lifetimes for a session kind. A
// remember session lives at most MaxRememberAbsoluteTTL (90 d) in total; a
// plain session never outlives MaxIdleTTL.
func (p Policy) window(remember bool) (sliding, absolute time.Duration) {
	if remember {
		return p.RememberTTL, MaxRememberAbsoluteTTL
	}
	return p.IdleTTL, MaxIdleTTL
}

func minDur(a, b time.Duration) time.Duration {
	if a < b {
		return a
	}
	return b
}
