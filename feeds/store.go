package feeds

import (
	"context"
	"encoding/json"
	"sort"
	"sync"
)

// RunStore persists FeedRuns per organization and provides idempotency and
// freshness lookups. Ops implements this over PostgreSQL; kernel provides
// MemoryRunStore for tests and embedded use.
type RunStore interface {
	// LockFeed serializes runs and decisions for an org/feed across all users
	// of this store. Durable implementations must coordinate across processes.
	// The lock remains held until release is called, even if ctx is canceled
	// after acquisition; ctx bounds acquisition, not lock ownership.
	LockFeed(ctx context.Context, org, feedKey string) (func(), error)
	Save(ctx context.Context, run FeedRun) error
	Get(ctx context.Context, org, id string) (FeedRun, error)
	FindAppliedByKey(ctx context.Context, org, idempotencyKey string) (FeedRun, bool, error)
	LatestApplied(ctx context.Context, org, feedKey string) (FeedRun, bool, error)
	List(ctx context.Context, org, feedKey string, limit int) ([]FeedRun, error)
}

// MemoryRunStore is a thread-safe in-memory RunStore.
type MemoryRunStore struct {
	mu    sync.RWMutex
	runs  map[string]FeedRun // key: org + "\x00" + id
	locks map[string]chan struct{}
}

// NewMemoryRunStore creates an empty MemoryRunStore.
func NewMemoryRunStore() *MemoryRunStore {
	return &MemoryRunStore{runs: map[string]FeedRun{}, locks: map[string]chan struct{}{}}
}

func (s *MemoryRunStore) LockFeed(ctx context.Context, org, feedKey string) (func(), error) {
	s.mu.Lock()
	key := runStoreKey(org, feedKey)
	ch := s.locks[key]
	if ch == nil {
		ch = make(chan struct{}, 1)
		s.locks[key] = ch
	}
	s.mu.Unlock()
	select {
	case ch <- struct{}{}:
		return func() { <-ch }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func copyRun(run FeedRun) (FeedRun, error) {
	b, err := json.Marshal(run)
	if err != nil {
		return FeedRun{}, err
	}
	var out FeedRun
	err = json.Unmarshal(b, &out)
	return out, err
}

func runStoreKey(org, id string) string { return org + "\x00" + id }

func (s *MemoryRunStore) Save(_ context.Context, run FeedRun) error {
	run, err := copyRun(run)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.runs[runStoreKey(run.Org, run.ID)] = run
	return nil
}

func (s *MemoryRunStore) Get(_ context.Context, org, id string) (FeedRun, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	r, ok := s.runs[runStoreKey(org, id)]
	if !ok {
		return FeedRun{}, newErr(CodeRunNotFound, "id", id)
	}
	return copyRun(r)
}

func (s *MemoryRunStore) FindAppliedByKey(_ context.Context, org, idempotencyKey string) (FeedRun, bool, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var best FeedRun
	found := false
	for _, r := range s.runs {
		if r.Org != org || r.IdempotencyKey != idempotencyKey {
			continue
		}
		if r.State != RunStateApplied || r.ReplayOf != "" {
			continue
		}
		if !found || r.CreatedAt.After(best.CreatedAt) {
			best = r
			found = true
		}
	}
	if !found {
		return FeedRun{}, false, nil
	}
	copy, err := copyRun(best)
	return copy, true, err
}

func (s *MemoryRunStore) LatestApplied(_ context.Context, org, feedKey string) (FeedRun, bool, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var best FeedRun
	found := false
	for _, r := range s.runs {
		if r.Org != org || r.FeedKey != feedKey {
			continue
		}
		if r.State != RunStateApplied || r.ReplayOf != "" {
			continue
		}
		if !found || r.ArtifactAt.After(best.ArtifactAt) || (r.ArtifactAt.Equal(best.ArtifactAt) && r.CreatedAt.After(best.CreatedAt)) {
			best = r
			found = true
		}
	}
	if !found {
		return FeedRun{}, false, nil
	}
	copy, err := copyRun(best)
	return copy, true, err
}

func (s *MemoryRunStore) List(_ context.Context, org, feedKey string, limit int) ([]FeedRun, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []FeedRun
	for _, r := range s.runs {
		if r.Org != org {
			continue
		}
		if feedKey != "" && r.FeedKey != feedKey {
			continue
		}
		out = append(out, r)
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].CreatedAt.After(out[j].CreatedAt)
	})
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	for i := range out {
		var err error
		out[i], err = copyRun(out[i])
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}
