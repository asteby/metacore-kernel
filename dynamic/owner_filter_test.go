package dynamic

import (
	"testing"

	"github.com/google/uuid"
)

func TestOwnerFilterSQL(t *testing.T) {
	a, b := uuid.New(), uuid.New()
	live := OwnerFilter{Live: true, ids: ownerIDStrings([]uuid.UUID{a, uuid.Nil, b, a})}
	if got, want := live.SQL(""), `"data_owner_id" IN ('`+a.String()+`', '`+b.String()+`')`; got != want {
		t.Fatalf("bare = %s, want %s", got, want)
	}
	if got, want := live.SQL(`"t"`), `"t"."data_owner_id" IN ('`+a.String()+`', '`+b.String()+`')`; got != want {
		t.Fatalf("qualified = %s, want %s", got, want)
	}
	if live.Denied() {
		t.Fatal("a filter with owners is not denied")
	}
	closed := OwnerFilter{Live: true}
	if !closed.Denied() || closed.SQL("") != "1 = 0" {
		t.Fatalf("empty Read must match nothing: denied=%v sql=%q", closed.Denied(), closed.SQL(""))
	}
	none := OwnerFilter{}
	if none.Denied() || none.SQL("x") != "" {
		t.Fatalf("a table without an owner has no predicate: %q", none.SQL("x"))
	}
}
