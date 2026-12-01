package customerpush

import (
	"sync"
	"time"
)

// Limiter is a per-key budget. Allow reports whether one more event fits.
type Limiter interface{ Allow(key string) bool }

// WindowLimiter is an in-memory fixed-window limiter, safe for concurrent use.
// Memory is bounded: stale keys are swept and a hard cap on keys fails closed.
type WindowLimiter struct {
	max    int
	window time.Duration
	now    func() time.Time
	mu     sync.Mutex
	hits   map[string]*bucket
	sweep  time.Time
}

type bucket struct {
	start time.Time
	n     int
}

const maxLimiterKeys = 50000

// NewWindowLimiter allows max events per key per window (max <= 0 = unlimited).
func NewWindowLimiter(max int, window time.Duration) *WindowLimiter {
	return &WindowLimiter{max: max, window: window, now: time.Now, hits: map[string]*bucket{}}
}

// Allow implements Limiter.
func (l *WindowLimiter) Allow(key string) bool {
	if l == nil || l.max <= 0 {
		return true
	}
	now := l.now()
	l.mu.Lock()
	defer l.mu.Unlock()
	if now.Sub(l.sweep) > l.window {
		for k, b := range l.hits {
			if now.Sub(b.start) >= l.window {
				delete(l.hits, k)
			}
		}
		l.sweep = now
	}
	b, ok := l.hits[key]
	if !ok || now.Sub(b.start) >= l.window {
		if !ok && len(l.hits) >= maxLimiterKeys {
			return false
		}
		l.hits[key] = &bucket{start: now, n: 1}
		return true
	}
	if b.n >= l.max {
		return false
	}
	b.n++
	return true
}
