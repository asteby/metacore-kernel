package customerpush

import (
	"context"
	"sort"
	"sync"
	"time"
)

// MemoryStore implements Store and Ledger in memory: for tests and for hosts
// that keep no database. Safe for concurrent use; Claim is atomic.
type MemoryStore struct {
	mu     sync.Mutex
	byID   map[string]*Subscription
	claims map[string]LedgerEntry // key: subscriptionID + "\x00" + dedupe key
}

// NewMemoryStore returns an empty MemoryStore.
func NewMemoryStore() *MemoryStore {
	return &MemoryStore{byID: map[string]*Subscription{}, claims: map[string]LedgerEntry{}}
}

func cp(s *Subscription) *Subscription { c := *s; return &c }

// FindByEndpoint implements Store.
func (m *MemoryStore) FindByEndpoint(_ context.Context, endpoint string) (*Subscription, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, s := range m.byID {
		if s.Endpoint == endpoint {
			return cp(s), nil
		}
	}
	return nil, ErrNotFound
}

// Insert implements Store.
func (m *MemoryStore) Insert(_ context.Context, s *Subscription) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, o := range m.byID {
		if o.Endpoint == s.Endpoint {
			return ErrDuplicate
		}
	}
	m.byID[s.ID] = cp(s)
	return nil
}

// Update implements Store.
func (m *MemoryStore) Update(_ context.Context, s *Subscription) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	cur, ok := m.byID[s.ID]
	if !ok || cur.OrganizationID != s.OrganizationID {
		return ErrNotFound
	}
	m.byID[s.ID] = cp(s)
	return nil
}

// Rebind implements Store.
func (m *MemoryStore) Rebind(_ context.Context, s *Subscription, fromOrg string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	cur, ok := m.byID[s.ID]
	if !ok || cur.OrganizationID != fromOrg {
		return ErrNotFound
	}
	m.byID[s.ID] = cp(s)
	return nil
}

func (m *MemoryStore) dropLocked(id string) {
	delete(m.byID, id)
	for k, e := range m.claims {
		if e.SubscriptionID == id {
			delete(m.claims, k)
		}
	}
}

// Delete implements Store.
func (m *MemoryStore) Delete(_ context.Context, org, id, account string) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	cur, ok := m.byID[id]
	if !ok || cur.OrganizationID != org || cur.CustomerAccountID != account {
		return false, nil
	}
	m.dropLocked(id)
	return true, nil
}

// DeleteByAccount implements Store.
func (m *MemoryStore) DeleteByAccount(_ context.Context, org, account string) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var n int64
	for id, s := range m.byID {
		if s.OrganizationID == org && s.CustomerAccountID == account {
			m.dropLocked(id)
			n++
		}
	}
	return n, nil
}

// DeleteStale implements Store.
func (m *MemoryStore) DeleteStale(_ context.Context, inactiveBefore, noSuccessBefore time.Time) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var n int64
	for id, s := range m.byID {
		last := s.CreatedAt
		if s.LastSuccessAt != nil {
			last = *s.LastSuccessAt
		}
		if (!s.IsActive && last.Before(inactiveBefore)) || last.Before(noSuccessBefore) {
			m.dropLocked(id)
			n++
		}
	}
	return n, nil
}

// ActiveForAccount implements Store.
func (m *MemoryStore) ActiveForAccount(_ context.Context, org, account string) ([]Subscription, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []Subscription
	for _, s := range m.byID {
		if s.OrganizationID == org && s.CustomerAccountID == account && s.IsActive {
			out = append(out, *s)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.Before(out[j].CreatedAt) })
	return out, nil
}

// Get returns a copy of a row by id (any state), for assertions.
func (m *MemoryStore) Get(id string) (*Subscription, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.byID[id]
	if !ok {
		return nil, false
	}
	return cp(s), true
}

// Claim implements Ledger atomically (one lock covers dedupe, caps and insert).
func (m *MemoryStore) Claim(_ context.Context, e LedgerEntry, caps []Cap) (ClaimResult, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	k := e.SubscriptionID + "\x00" + e.DedupeKey
	if _, ok := m.claims[k]; ok {
		return ClaimDuplicate, nil
	}
	for _, c := range caps {
		if m.countLocked(e, c) >= c.Max {
			return ClaimCapped, nil
		}
	}
	m.claims[k] = e
	return ClaimOK, nil
}

func (m *MemoryStore) countLocked(e LedgerEntry, c Cap) int {
	keys := map[string]struct{}{}
	n := 0
	for _, o := range m.claims {
		if o.Kind != e.Kind || o.At.Before(c.Since) || (c.OrderRef != "" && o.OrderRef != c.OrderRef) {
			continue
		}
		switch c.Scope {
		case CapAccount:
			if o.OrganizationID == e.OrganizationID && o.AccountID == e.AccountID && o.DedupeKey != e.DedupeKey {
				keys[o.DedupeKey] = struct{}{}
			}
		default:
			if o.SubscriptionID == e.SubscriptionID {
				n++
			}
		}
	}
	if c.Scope == CapAccount {
		return len(keys)
	}
	return n
}

// Release implements Ledger.
func (m *MemoryStore) Release(_ context.Context, subscriptionID, dedupeKey string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.claims, subscriptionID+"\x00"+dedupeKey)
	return nil
}

var (
	_ Store  = (*MemoryStore)(nil)
	_ Ledger = (*MemoryStore)(nil)
)
