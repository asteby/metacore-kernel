package customerpush

import (
	"context"
	"sort"
	"sync"
	"time"
)

// MemoryStore implements Store and Ledger in memory: for tests and for hosts
// that keep no database. Safe for concurrent use.
type MemoryStore struct {
	mu     sync.Mutex
	byID   map[string]*Subscription
	claims map[string]LedgerEntry // key: subscriptionID + "\x00" + tag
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

// Delete implements Store.
func (m *MemoryStore) Delete(_ context.Context, org, id, account string) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	cur, ok := m.byID[id]
	if !ok || cur.OrganizationID != org || cur.CustomerAccountID != account {
		return false, nil
	}
	delete(m.byID, id)
	return true, nil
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

// Claim implements Ledger.
func (m *MemoryStore) Claim(_ context.Context, e LedgerEntry) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	k := e.SubscriptionID + "\x00" + e.Tag
	if _, ok := m.claims[k]; ok {
		return false, nil
	}
	m.claims[k] = e
	return true, nil
}

// Release implements Ledger.
func (m *MemoryStore) Release(_ context.Context, subscriptionID, tag string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.claims, subscriptionID+"\x00"+tag)
	return nil
}

// CountSince implements Ledger.
func (m *MemoryStore) CountSince(_ context.Context, subscriptionID, kind, orderRef string, since time.Time) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := 0
	for _, e := range m.claims {
		if e.SubscriptionID == subscriptionID && e.Kind == kind && !e.At.Before(since) &&
			(orderRef == "" || e.OrderRef == orderRef) {
			n++
		}
	}
	return n, nil
}

var (
	_ Store  = (*MemoryStore)(nil)
	_ Ledger = (*MemoryStore)(nil)
)
