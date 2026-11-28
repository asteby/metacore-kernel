package connectors

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"
)

type exactStore struct {
	scopedMapStore
	org uuid.UUID
}

func (s *exactStore) GetForBranch(_ context.Context, org uuid.UUID, key string, branch uuid.UUID) (map[string]string, bool, error) {
	if org != s.org {
		return nil, false, nil
	}
	creds, ok := s.branch[branch][key]
	return creds, ok, nil
}

func TestBranchTenantAllLookupPaths(t *testing.T) {
	org, branch, other, entity := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	s := &exactStore{org: org, scopedMapStore: scopedMapStore{
		org:    map[string]map[string]string{"pay": {"token": "group"}},
		entity: map[uuid.UUID]map[string]map[string]string{entity: {"pay": {"token": "legal"}}},
		branch: map[uuid.UUID]map[string]map[string]string{branch: {"pay": {"token": "branch"}}},
	}}
	ctx := WithBranchTenant(context.Background(), org, branch)
	r := NewResolver(s)
	if token, err := r.Secret(ctx, org, "pay.token"); err != nil || token != "branch" {
		t.Fatalf("Secret resolved %q, err=%v", token, err)
	}
	if _, err := r.Get(ctx, uuid.New(), "pay"); !errors.Is(err, ErrBranchConnectorRequired) {
		t.Fatalf("cross-org destination: %v", err)
	}
	if _, err := r.GetScoped(ctx, org, "pay", Scope{BranchID: other}); !errors.Is(err, ErrBranchConnectorRequired) {
		t.Fatalf("contradictory branch: %v", err)
	}
	missing := WithBranchTenant(context.Background(), org, other)
	if creds, err := r.GetScoped(missing, org, "pay", Scope{EntityID: entity}); !errors.Is(err, ErrConnectorNotFound) || creds != nil {
		t.Fatalf("branch without installation: %v", err)
	}
	if _, err := r.Get(WithBranchTenant(ctx, org, uuid.Nil), org, "pay"); !errors.Is(err, ErrBranchConnectorRequired) {
		t.Fatalf("unresolved destination: %v", err)
	}
	legacy := NewResolver(&s.scopedMapStore)
	if _, err := legacy.GetScoped(ctx, org, "pay", Scope{}); !errors.Is(err, ErrBranchConnectorRequired) {
		t.Fatalf("legacy store used by branch tenant: %v", err)
	}
	if s.getCalls != 0 {
		t.Fatalf("read organization credentials %d times", s.getCalls)
	}
}
