package notifications

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"
)

type fakeStore struct {
	choices  map[uuid.UUID]UserChoice
	ceilings RoleCeilings
	roles    map[uuid.UUID][]string
	err      error
}

func (f fakeStore) Choices(context.Context, uuid.UUID, []uuid.UUID) (map[uuid.UUID]UserChoice, error) {
	return f.choices, f.err
}
func (f fakeStore) Ceilings(context.Context, uuid.UUID) (RoleCeilings, error) { return f.ceilings, f.err }
func (f fakeStore) Roles(context.Context, uuid.UUID, []uuid.UUID) (map[uuid.UUID][]string, error) {
	return f.roles, f.err
}

func TestValidRuleID(t *testing.T) {
	for id, want := range map[string]bool{"shop.order": true, "shop.*": true, "shop": false, "*": false, "a b.c": false, "": false, ".*": false} {
		if ValidRuleID(id) != want {
			t.Errorf("ValidRuleID(%q) != %v", id, want)
		}
	}
}

func TestFilterNoPreferenceIsToday(t *testing.T) {
	a, b := uuid.New(), uuid.New()
	got, err := Filter(t.Context(), fakeStore{}, uuid.New(), "shop.order", []uuid.UUID{a, b})
	if err != nil || len(got) != 2 {
		t.Fatalf("got %v %v", got, err)
	}
	if got, _ := Filter(t.Context(), nil, uuid.New(), "shop.order", []uuid.UUID{a}); len(got) != 1 {
		t.Fatal("nil store = host did not opt in")
	}
}

func TestFilterCustomDoesNotAutoEnableNewRules(t *testing.T) {
	a, b, c := uuid.New(), uuid.New(), uuid.New()
	s := fakeStore{choices: map[uuid.UUID]UserChoice{
		a: {Mode: ModeCustom, Rules: []string{"shop.order"}},
		b: {Mode: ModeCustom, Rules: []string{"gone.old"}}, // stale id: ignored
		c: {Mode: ModeAll},
	}}
	got, _ := Filter(t.Context(), s, uuid.New(), "shop.order", []uuid.UUID{a, b, c})
	if len(got) != 2 || got[0] != a || got[1] != c {
		t.Fatalf("got %v", got)
	}
	got, _ = Filter(t.Context(), s, uuid.New(), "shop.brand_new", []uuid.UUID{a, c})
	if len(got) != 1 || got[0] != c {
		t.Fatalf("new rule must not reach custom users: %v", got)
	}
	s.choices[a] = UserChoice{Mode: ModeCustom, Rules: []string{"shop.*"}}
	if got, _ = Filter(t.Context(), s, uuid.New(), "shop.brand_new", []uuid.UUID{a}); len(got) != 1 {
		t.Fatal("addon wildcard covers new rules")
	}
}

func TestFilterCeilingBeatsChoice(t *testing.T) {
	a, b := uuid.New(), uuid.New()
	s := fakeStore{
		choices:  map[uuid.UUID]UserChoice{a: {Mode: ModeCustom, Rules: []string{"shop.order"}}},
		ceilings: RoleCeilings{"ventas": {"shop.*"}},
		roles:    map[uuid.UUID][]string{a: {"ventas"}, b: {"ventas", "admin"}},
	}
	got, _ := Filter(t.Context(), s, uuid.New(), "shop.order", []uuid.UUID{a, b})
	if len(got) != 1 || got[0] != b {
		t.Fatalf("a is denied by role, b keeps via admin role (union): %v", got)
	}
}

func TestFilterErrorReturnsRecipientsUntouched(t *testing.T) {
	a := uuid.New()
	got, err := Filter(t.Context(), fakeStore{err: errors.New("boom")}, uuid.New(), "shop.order", []uuid.UUID{a})
	if err == nil || len(got) != 1 {
		t.Fatalf("host decides on error: %v %v", got, err)
	}
}
