package dyntenancy

import (
	"context"
	"testing"

	"github.com/asteby/metacore-kernel/dynamic"
	"github.com/google/uuid"
)

func TestTenancyFromDynamicContext(t *testing.T) {
	b, o := uuid.New(), uuid.New()
	if got := Tenancy(context.Background()); got.BranchID != "" || got.DataOwnerID != "" || got.Enforced {
		t.Fatalf("empty context: %+v", got)
	}
	ctx := WithBranch(context.Background(), b.String())
	if got := Tenancy(ctx); got.BranchID != b.String() || got.Enforced || got.DataOwnerID != "" {
		t.Fatalf("branch only: %+v", got)
	}
	legacy := dynamic.WithOwnerScope(ctx, dynamic.OwnerScope{Mode: dynamic.OwnerModeLegacy, Write: o})
	if got := Tenancy(legacy); got.Enforced || got.DataOwnerID != "" {
		t.Fatalf("legacy mode stamps and enforces nothing: %+v", got)
	}
	tenant := dynamic.WithOwnerScope(ctx, dynamic.OwnerScope{Mode: dynamic.OwnerModeTenant, Write: o, Read: []uuid.UUID{o}})
	if got := Tenancy(tenant); !got.Enforced || got.DataOwnerID != o.String() || got.BranchID != b.String() {
		t.Fatalf("tenant mode: %+v", got)
	}
	noWrite := dynamic.WithOwnerScope(ctx, dynamic.OwnerScope{Mode: dynamic.OwnerModeTenant})
	if got := Tenancy(noWrite); !got.Enforced || got.DataOwnerID != "" {
		t.Fatalf("tenant without write owner: %+v", got)
	}
}
