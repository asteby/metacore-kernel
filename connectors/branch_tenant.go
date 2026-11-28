package connectors

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
)

// BranchStore retrieves only the connector installed and configured by the given
// branch of the given organization. It must report a miss when the branch has
// no such installation, even if a parent has credentials.
type BranchStore interface {
	GetForBranch(ctx context.Context, orgID uuid.UUID, connectorKey string, branchID uuid.UUID) (map[string]string, bool, error)
}

// ErrBranchConnectorRequired means the host cannot prove a branch-specific
// lookup: the destination was missing/inconsistent or the store lacks BranchStore.
var ErrBranchConnectorRequired = errors.New("connectors: exact branch connector lookup required")

type branchTenantKey struct{}

type branchTenant struct {
	org, branch uuid.UUID
}

// WithBranchTenant enables exact credential lookup for a host-authenticated
// destination, including Get, GetScoped and Secret. Passing an empty ID leaves
// the requirement in effect so an unresolved destination fails closed.
func WithBranchTenant(ctx context.Context, orgID, branchID uuid.UUID) context.Context {
	return context.WithValue(ctx, branchTenantKey{}, branchTenant{orgID, branchID})
}

func branchTenantFrom(ctx context.Context) (branchTenant, bool) {
	if ctx == nil {
		return branchTenant{}, false
	}
	t, ok := ctx.Value(branchTenantKey{}).(branchTenant)
	return t, ok
}

func (r *Resolver) getForBranch(ctx context.Context, orgID uuid.UUID, key string, tenant branchTenant, scope Scope) (map[string]string, error) {
	if orgID == uuid.Nil || orgID != tenant.org || tenant.branch == uuid.Nil ||
		(scope.BranchID != uuid.Nil && scope.BranchID != tenant.branch) {
		return nil, ErrBranchConnectorRequired
	}
	store, ok := r.store.(BranchStore)
	if !ok {
		return nil, ErrBranchConnectorRequired
	}
	creds, found, err := store.GetForBranch(ctx, orgID, key, tenant.branch)
	if err != nil {
		return nil, fmt.Errorf("connectors: get %q for branch %s: %w", key, tenant.branch, err)
	}
	if !found {
		return nil, fmt.Errorf("%w: %q for branch %s", ErrConnectorNotFound, key, tenant.branch)
	}
	return creds, nil
}
