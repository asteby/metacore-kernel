package mediavariant

import (
	"context"
	"errors"
	"sync"
	"time"
)

// Defaults for the conversion gate.
const (
	DefaultConcurrency = 2
	DefaultQueue       = 32
	DefaultQueueWait   = 2 * time.Second
	DefaultNegativeTTL = 5 * time.Minute
	negativeMax        = 4096
)

// Limiter errors: the handler serves the original (no-store) on either.
var (
	ErrQueueFull   = errors.New("mediavariant: conversion queue full")
	ErrQueueWaited = errors.New("mediavariant: waited too long for a conversion slot")
)

// Limiter bounds concurrent conversions (CPU/RAM) with a bounded waiting line.
type Limiter struct {
	sem      chan struct{}
	maxQueue int
	maxWait  time.Duration

	mu      sync.Mutex
	waiting int
}

// NewLimiter returns a gate with `concurrency` slots (default 2), a waiting line
// of `queue` (default 32; use a negative value for no line at all) and a
// maximum wait of `wait` (default 2 s).
func NewLimiter(concurrency, queue int, wait time.Duration) *Limiter {
	if concurrency < 1 {
		concurrency = DefaultConcurrency
	}
	if queue == 0 {
		queue = DefaultQueue
	}
	if queue < 0 {
		queue = 0
	}
	if wait <= 0 {
		wait = DefaultQueueWait
	}
	return &Limiter{sem: make(chan struct{}, concurrency), maxQueue: queue, maxWait: wait}
}

// Acquire takes a slot or fails fast: ErrQueueFull when the line is full,
// ErrQueueWaited after the maximum wait, ctx.Err() when the caller gives up.
func (l *Limiter) Acquire(ctx context.Context) (release func(), err error) {
	rel := func() { <-l.sem }
	select {
	case l.sem <- struct{}{}:
		return rel, nil
	default:
	}
	l.mu.Lock()
	if l.waiting >= l.maxQueue {
		l.mu.Unlock()
		return nil, ErrQueueFull
	}
	l.waiting++
	l.mu.Unlock()
	defer func() { l.mu.Lock(); l.waiting--; l.mu.Unlock() }()
	t := time.NewTimer(l.maxWait)
	defer t.Stop()
	select {
	case l.sem <- struct{}{}:
		return rel, nil
	case <-t.C:
		return nil, ErrQueueWaited
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// negCache remembers, for a while, images that cannot be converted
// (unreadable, too large, corrupt, unsupported) so they are not retried.
type negCache struct {
	mu  sync.Mutex
	ttl time.Duration
	now func() time.Time
	m   map[string]time.Time
}

func newNegCache(ttl time.Duration, now func() time.Time) *negCache {
	if ttl <= 0 {
		ttl = DefaultNegativeTTL
	}
	if now == nil {
		now = time.Now
	}
	return &negCache{ttl: ttl, now: now, m: map[string]time.Time{}}
}

func (n *negCache) has(key string) bool {
	n.mu.Lock()
	defer n.mu.Unlock()
	until, ok := n.m[key]
	if !ok {
		return false
	}
	if !n.now().Before(until) {
		delete(n.m, key)
		return false
	}
	return true
}

func (n *negCache) add(key string) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if len(n.m) >= negativeMax {
		now := n.now()
		for k, u := range n.m { // drop expired first, then anything (bounded memory beats precision)
			if !now.Before(u) {
				delete(n.m, k)
			}
		}
		for k := range n.m {
			if len(n.m) < negativeMax {
				break
			}
			delete(n.m, k)
		}
	}
	n.m[key] = n.now().Add(n.ttl)
}
