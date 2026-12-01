package ledger

import (
	"context"
	"strings"

	"github.com/google/uuid"
)

// Tenancy is what the host knows about the branch (sucursal) and data owner of
// the call in progress. The ledger does not know how a host models tenancy and
// imports nothing for it: the host injects it through Config.Tenancy
// (payments/ledger/dyntenancy adapts the kernel's dynamic.OwnerScope and
// dynamic.BranchIDFromContext).
type Tenancy struct {
	// BranchID is the active branch of the call ("" = none).
	BranchID string
	// DataOwnerID is the owner new rows are stamped with: the WRITE owner of a
	// tenant-mode scope ("" = none).
	DataOwnerID string
	// Enforced is set in tenant mode: the call is walled to BranchID /
	// DataOwnerID and an explicit value that differs is refused, never trusted.
	Enforced bool
}

// stamp is the branch and data owner a payment or refund is stamped with.
// Both are optional: a host without branch tenancy leaves them NULL.
type stamp struct{ branch, owner *uuid.UUID }

// resolveTenancy decides what a new payment is stamped with.
//
//   - No explicit value: the call's own (Config.Tenancy), else NULL. The
//     ledger never invents either.
//   - An explicit value (a field of the Go request; a guest can never send
//     one, see HostQuerier) must be a uuid and is accepted only when it equals
//     the call's own value, or when the host injected a Config.TenancyResolver
//     that approves it. In tenant mode (Tenancy.Enforced) an explicit value
//     that differs from the scope is refused whatever the resolver says: the
//     same rule as dynamic.ErrOwnerImmutable.
func (l *Ledger) resolveTenancy(ctx context.Context, org uuid.UUID, branchID, ownerID string) (stamp, error) {
	var t Tenancy
	if l.cfg.Tenancy != nil {
		t = l.cfg.Tenancy(ctx)
	}
	var s stamp
	var err error
	if s.branch, err = l.pick(ctx, org, "branch_id", branchID, t.BranchID, t.Enforced, func(c context.Context, v string) error {
		return l.cfg.TenancyResolver(c, org, v, "")
	}); err != nil {
		return s, err
	}
	s.owner, err = l.pick(ctx, org, "data_owner_id", ownerID, t.DataOwnerID, t.Enforced, func(c context.Context, v string) error {
		return l.cfg.TenancyResolver(c, org, "", v)
	})
	return s, err
}

func (l *Ledger) pick(ctx context.Context, org uuid.UUID, name, explicit, own string, enforced bool, approve func(context.Context, string) error) (*uuid.UUID, error) {
	parse := func(v string) *uuid.UUID {
		if id, err := uuid.Parse(strings.TrimSpace(v)); err == nil && id != uuid.Nil {
			return &id
		}
		return nil
	}
	ownID := parse(own)
	if blank(explicit) {
		return ownID, nil
	}
	id := parse(explicit)
	if id == nil {
		return nil, failf(CodeInvalidInput, "%s %q is not a uuid", name, explicit)
	}
	if ownID != nil && *ownID == *id {
		return id, nil
	}
	if enforced {
		return nil, failf(CodeForbidden, "%s %s is outside the call's tenant scope", name, id)
	}
	if l.cfg.TenancyResolver == nil {
		return nil, failf(CodeForbidden, "an explicit %s needs Config.TenancyResolver to be approved", name)
	}
	if err := approve(ctx, id.String()); err != nil {
		return nil, failf(CodeForbidden, "%s %s was not approved: %v", name, id, err)
	}
	return id, nil
}
