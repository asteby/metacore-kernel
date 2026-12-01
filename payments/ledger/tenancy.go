package ledger

import (
	"context"
	"strings"

	"github.com/asteby/metacore-kernel/dynamic"
	"github.com/google/uuid"
)

// tenancy is the branch (sucursal) and data owner a payment or refund is
// stamped with. Both are optional: a host without branch tenancy leaves them
// NULL and nothing else changes.
type tenancy struct{ branch, owner *uuid.UUID }

// resolveTenancy decides what a new payment is stamped with. An explicit id
// (the caller's field on the request) wins and must be a uuid; otherwise the
// ledger reads what the host already carries on the context, with the same
// helpers the rest of the kernel uses: dynamic.BranchIDFromContext (the
// active branch) and dynamic.OwnerScopeFromContext (the write owner of a
// tenant-mode scope; legacy mode stamps nothing). The ledger never invents
// either: no value, no stamp.
func resolveTenancy(ctx context.Context, branchID, ownerID string) (tenancy, error) {
	var t tenancy
	explicit := func(name, v string) (*uuid.UUID, error) {
		id, err := uuid.Parse(strings.TrimSpace(v))
		if err != nil || id == uuid.Nil {
			return nil, failf(CodeInvalidInput, "%s %q is not a uuid", name, v)
		}
		return &id, nil
	}
	var err error
	switch {
	case !blank(branchID):
		if t.branch, err = explicit("branch_id", branchID); err != nil {
			return t, err
		}
	default:
		if id, perr := uuid.Parse(dynamic.BranchIDFromContext(ctx)); perr == nil && id != uuid.Nil {
			t.branch = &id
		}
	}
	switch {
	case !blank(ownerID):
		if t.owner, err = explicit("data_owner_id", ownerID); err != nil {
			return t, err
		}
	default:
		if s, ok := dynamic.OwnerScopeFromContext(ctx); ok && s.Active() && s.Write != uuid.Nil {
			id := s.Write
			t.owner = &id
		}
	}
	return t, nil
}
