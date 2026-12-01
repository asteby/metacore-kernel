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
	if t.Enforced && blank(t.DataOwnerID) {
		// Tenant mode with no write owner: stamping nothing would leave the row
		// NULL, invisible to the tenant that made it (dynamic answers
		// ErrOwnerScopeRequired in the same situation).
		return stamp{}, failf(CodeForbidden, "tenant scope without write owner: the payment would belong to nobody")
	}
	var s stamp
	var approve bool
	var err error
	if s.branch, approve, err = pick("branch_id", branchID, t.BranchID, t.Enforced, l.cfg.TenancyResolver != nil, approve); err != nil {
		return s, err
	}
	if s.owner, approve, err = pick("data_owner_id", ownerID, t.DataOwnerID, t.Enforced, l.cfg.TenancyResolver != nil, approve); err != nil {
		return s, err
	}
	if approve {
		// ONE question with the pair that will be stamped (an owner is only
		// meaningful inside its branch, so the resolver sees both).
		if err := l.cfg.TenancyResolver(ctx, org, uuidStr(s.branch), uuidStr(s.owner)); err != nil {
			return stamp{}, failf(CodeForbidden, "explicit tenancy was not approved: %v", err)
		}
	}
	return s, nil
}

// pick resolves one value: the call's own, or an explicit one that equals it,
// or an explicit one the host's resolver has to approve (approve=true).
func pick(name, explicit, own string, enforced, haveResolver, approve bool) (*uuid.UUID, bool, error) {
	parse := func(v string) *uuid.UUID {
		if id, err := uuid.Parse(strings.TrimSpace(v)); err == nil && id != uuid.Nil {
			return &id
		}
		return nil
	}
	ownID := parse(own)
	if blank(explicit) {
		return ownID, approve, nil
	}
	id := parse(explicit)
	if id == nil {
		return nil, approve, failf(CodeInvalidInput, "%s %q is not a uuid", name, explicit)
	}
	if ownID != nil && *ownID == *id {
		return id, approve, nil
	}
	if enforced {
		return nil, approve, failf(CodeForbidden, "%s %s is outside the call's tenant scope", name, id)
	}
	if !haveResolver {
		return nil, approve, failf(CodeForbidden, "an explicit %s needs Config.TenancyResolver to be approved", name)
	}
	return id, true, nil
}
