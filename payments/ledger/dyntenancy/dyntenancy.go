// Package dyntenancy adapts the kernel's dynamic tenancy context
// (dynamic.BranchIDFromContext, dynamic.OwnerScope) to the ledger's injected
// Config.Tenancy / Config.WithBranch. It is a separate package so that
// payments/ledger itself does not depend on dynamic.
//
//	ledger.New(ctx, db, ledger.Config{
//	    Tenancy:    dyntenancy.Tenancy,
//	    WithBranch: dyntenancy.WithBranch,
//	})
package dyntenancy

import (
	"context"

	"github.com/asteby/metacore-kernel/dynamic"
	"github.com/asteby/metacore-kernel/payments/ledger"
	"github.com/google/uuid"
)

// Tenancy reads the active branch and, in tenant mode only, the write owner
// of the call's OwnerScope (legacy mode stamps and enforces nothing).
func Tenancy(ctx context.Context) ledger.Tenancy {
	t := ledger.Tenancy{BranchID: dynamic.BranchIDFromContext(ctx)}
	if s, ok := dynamic.OwnerScopeFromContext(ctx); ok && s.Active() {
		t.Enforced = true
		if s.Write != uuid.Nil {
			t.DataOwnerID = s.Write.String()
		}
	}
	return t
}

// WithBranch returns ctx carrying branch as the active branch, which the
// event dispatcher stamps as branch_id.
func WithBranch(ctx context.Context, branchID string) context.Context {
	return dynamic.WithBranchID(ctx, branchID)
}
