package notifications

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/google/uuid"
)

var catalog = []string{"shop.order", "shop.refund", "shop.stock", "crm.lead"}

func must(c UserChoice, err error) UserChoice {
	if err != nil {
		panic(err)
	}
	return c
}

func TestExpand(t *testing.T) {
	got, err := Expand([]string{"shop.*", "crm.lead", "crm.lead", "gone.*"}, catalog)
	if err != nil || !reflect.DeepEqual(got, []string{"crm.lead", "shop.order", "shop.refund", "shop.stock"}) {
		t.Fatalf("%v %v", got, err)
	}
	if _, err := Expand([]string{"shop.*"}, nil); !errors.Is(err, ErrEmptyCatalog) {
		t.Fatal("empty catalog")
	}
	if _, err := Expand([]string{"bad"}, catalog); !errors.Is(err, ErrInvalidRule) {
		t.Fatal("invalid entry")
	}
}

func TestUntickCustomExpandsOnlyOwnAddonWildcard(t *testing.T) {
	in := UserChoice{Mode: ModeCustom, Rules: []string{"crm.*", "shop.*"}}
	c := must(Untick(in, "shop.refund", catalog))
	if !reflect.DeepEqual(c.Rules, []string{"crm.*", "shop.order", "shop.stock"}) {
		t.Fatalf("crm.* must stay intact: %v", c.Rules)
	}
	if AllowedByChoice(c, "shop.refund") || !AllowedByChoice(c, "shop.order") || !AllowedByChoice(c, "crm.lead") {
		t.Fatal("effect")
	}
	if !reflect.DeepEqual(in.Rules, []string{"crm.*", "shop.*"}) {
		t.Fatal("input mutated")
	}
	if c2 := must(Untick(c, "shop.refund", catalog)); !reflect.DeepEqual(c2, c) {
		t.Fatalf("not idempotent: %v", c2)
	}
	c = must(Untick(UserChoice{Mode: ModeCustom, Rules: []string{"shop.*", "shop.order", "crm.lead"}}, "shop.*", catalog))
	if !reflect.DeepEqual(c.Rules, []string{"crm.lead"}) {
		t.Fatalf("%v", c)
	}
	c = must(Untick(UserChoice{Mode: ModeCustom, Rules: []string{"crm.lead"}}, "crm.lead", catalog))
	if c.Mode != ModeCustom || c.Rules == nil || len(c.Rules) != 0 || AllowedByChoice(c, "crm.lead") {
		t.Fatalf("%v", c)
	}
}

func TestTickAllExceptRoundTrip(t *testing.T) {
	all := UserChoice{Mode: ModeAll}
	off := must(Untick(all, "shop.refund", catalog))
	if off.Mode != ModeAll || !reflect.DeepEqual(off.Except, []string{"shop.refund"}) {
		t.Fatalf("all stays all: %v", off)
	}
	if AllowedByChoice(off, "shop.refund") || !AllowedByChoice(off, "shop.brand_new") {
		t.Fatal("new rules keep arriving under all+except")
	}
	if again := must(Untick(off, "shop.refund", catalog)); !reflect.DeepEqual(again, off) {
		t.Fatal("idempotent")
	}
	if back := must(Tick(off, "shop.refund", catalog)); !reflect.DeepEqual(back, all) {
		t.Fatalf("Tick(Untick(all,x),x) must equal all: %#v", back)
	}
	if again := must(Tick(all, "shop.refund", catalog)); !reflect.DeepEqual(again, all) {
		t.Fatal("tick idempotent")
	}
	if c := must(Untick(UserChoice{}, "crm.lead", catalog)); c.Mode != ModeAll || len(c.Except) != 1 {
		t.Fatalf("%v", c)
	}
	c := must(Tick(UserChoice{Mode: ModeAll, Except: []string{"shop.*", "crm.lead"}}, "shop.order", catalog))
	if !reflect.DeepEqual(c.Except, []string{"shop.refund", "shop.stock", "crm.lead"}) {
		t.Fatalf("%v", c.Except)
	}
	c = must(Untick(UserChoice{Mode: ModeAll, Except: []string{"shop.order", "crm.lead"}}, "shop.*", catalog))
	if !reflect.DeepEqual(c.Except, []string{"crm.lead", "shop.*"}) {
		t.Fatalf("%v", c.Except)
	}
	c = must(Untick(UserChoice{Mode: ModeAll, Except: []string{"shop.*"}}, "shop.order", catalog))
	if !reflect.DeepEqual(c.Except, []string{"shop.*"}) {
		t.Fatalf("%v", c.Except)
	}
}

func TestTickCustom(t *testing.T) {
	c := must(Tick(UserChoice{Mode: ModeCustom, Rules: []string{"shop.order"}}, "crm.lead", catalog))
	if !AllowedByChoice(c, "crm.lead") || len(c.Rules) != 2 {
		t.Fatalf("%v", c)
	}
	if c2 := must(Tick(c, "crm.lead", catalog)); len(c2.Rules) != 2 {
		t.Fatal("idempotent")
	}
	w := UserChoice{Mode: ModeCustom, Rules: []string{"shop.*"}}
	if c2 := must(Tick(w, "shop.order", catalog)); !reflect.DeepEqual(c2.Rules, []string{"shop.*"}) {
		t.Fatalf("no redundant entry: %v", c2)
	}
	c = must(Tick(UserChoice{Mode: ModeCustom, Rules: []string{"shop.order", "crm.lead"}}, "shop.*", catalog))
	if !reflect.DeepEqual(c.Rules, []string{"crm.lead", "shop.*"}) {
		t.Fatalf("%v", c.Rules)
	}
}

func TestHelpersDegenerateInputsDoNotChangeChoice(t *testing.T) {
	in := UserChoice{Mode: ModeCustom, Rules: []string{"shop.*"}}
	cases := []struct {
		name    string
		rule    string
		catalog []string
		in      UserChoice
		want    error
	}{
		{"empty catalog", "shop.order", nil, in, ErrEmptyCatalog},
		{"invalid rule", "Shop.order", catalog, in, ErrInvalidRule},
		{"empty rule", "", catalog, in, ErrInvalidRule},
		{"absent from catalog", "shop.gone", catalog, in, ErrInvalidRule},
		{"wildcard of absent addon", "gone.*", catalog, in, ErrInvalidRule},
		{"unknown mode", "shop.order", catalog, UserChoice{Mode: "bogus", Rules: []string{"xx.yy"}}, ErrInvalidMode},
	}
	for _, c := range cases {
		for name, fn := range map[string]func(UserChoice, string, []string) (UserChoice, error){"untick": Untick, "tick": Tick} {
			got, err := fn(c.in, c.rule, c.catalog)
			if !errors.Is(err, c.want) || !reflect.DeepEqual(got, c.in) {
				t.Errorf("%s/%s: %v %v", c.name, name, got, err)
			}
		}
	}
	if _, err := FromMuted(nil, []string{"shop.order"}); !errors.Is(err, ErrEmptyCatalog) {
		t.Fatal("FromMuted empty catalog")
	}
	if _, err := FromMuted(catalog, []string{"nope"}); !errors.Is(err, ErrInvalidRule) {
		t.Fatal("FromMuted invalid id")
	}
}

func TestFromMuted(t *testing.T) {
	if c := must(FromMuted(catalog, nil)); c.Mode != ModeAll || len(c.Except) != 0 {
		t.Fatalf("%v", c)
	}
	c := must(FromMuted(catalog, []string{"shop.refund", "crm.*", "shop.refund"}))
	if c.Mode != ModeAll || !reflect.DeepEqual(c.Except, []string{"shop.refund", "crm.*"}) {
		t.Fatalf("%v", c)
	}
	if AllowedByChoice(c, "shop.refund") || AllowedByChoice(c, "crm.lead") || !AllowedByChoice(c, "shop.brand_new") || !AllowedByChoice(c, "shop.order") {
		t.Fatal("muted stay off, new rules keep arriving")
	}
}

func TestFilterRespectsExcept(t *testing.T) {
	a, b := uuid.New(), uuid.New()
	s := &fakeStore{
		caps:    grant("shop.order", a, b),
		choices: map[uuid.UUID]UserChoice{a: {Mode: ModeAll, Except: []string{"shop.*"}}, b: {Mode: ModeAll, Except: []string{"crm.lead"}}},
	}
	res, _ := FilterDetailed(t.Context(), s, scope, "shop.order", []uuid.UUID{a, b})
	if !reflect.DeepEqual(res.Kept, []uuid.UUID{b}) || res.Dropped[0].User != a || res.Dropped[0].Reason != ReasonNotChosen {
		t.Fatalf("%v", res)
	}
}

type recordingStore struct {
	*fakeStore
	asked []uuid.UUID
}

func (r *recordingStore) Capable(ctx context.Context, t uuid.UUID, c string, u []uuid.UUID) (map[uuid.UUID]bool, error) {
	r.asked = append([]uuid.UUID(nil), u...)
	return r.fakeStore.Capable(ctx, t, c, u)
}

func TestFilterDedupesRecipients(t *testing.T) {
	a, b := uuid.New(), uuid.New()
	rec := &recordingStore{fakeStore: &fakeStore{caps: grant("shop.order", a)}}
	res, err := FilterDetailed(t.Context(), rec, scope, "shop.order", []uuid.UUID{b, a, b, a, b})
	if err != nil || !reflect.DeepEqual(res.Kept, []uuid.UUID{a}) || len(res.Dropped) != 1 || res.Dropped[0].User != b {
		t.Fatalf("%v %v", res, err)
	}
	if !reflect.DeepEqual(rec.asked, []uuid.UUID{b, a}) {
		t.Fatalf("store must receive unique ids in first order: %v", rec.asked)
	}
}

func TestFilterNoTenantFailsClosed(t *testing.T) {
	a := uuid.New()
	got, err := Filter(t.Context(), &fakeStore{caps: grant("shop.order", a)}, Scope{}, "shop.order", []uuid.UUID{a})
	if !errors.Is(err, ErrNoTenant) || got != nil {
		t.Fatalf("%v %v", got, err)
	}
}

func TestFilterWrapsErrorsKeepingIs(t *testing.T) {
	a := uuid.New()
	boom := errors.New("boom")
	_, err := Filter(t.Context(), &fakeStore{capErr: boom}, scope, "shop.order", []uuid.UUID{a})
	if !errors.Is(err, boom) || !strings.Contains(err.Error(), "capable") {
		t.Fatalf("%v", err)
	}
}

func TestFilterMembersNotProvisionedFailsClosed(t *testing.T) {
	a := uuid.New()
	s := branchStore{&fakeStore{memErr: ErrNotProvisioned, caps: grant("shop.order", a)}}
	got, err := Filter(t.Context(), s, Scope{TenantID: uuid.New(), BranchID: uuid.New()}, "shop.order", []uuid.UUID{a})
	if err == nil || got != nil {
		t.Fatalf("only Choices may open the migration window: %v %v", got, err)
	}
}

func TestFilterIgnoresUnrequestedChoices(t *testing.T) {
	a, stranger := uuid.New(), uuid.New()
	s := &fakeStore{caps: grant("shop.order", a, stranger), choices: map[uuid.UUID]UserChoice{stranger: {Mode: ModeAll}}}
	res, _ := FilterDetailed(t.Context(), s, scope, "shop.order", []uuid.UUID{a})
	if !reflect.DeepEqual(res.Kept, []uuid.UUID{a}) || len(res.Dropped) != 0 {
		t.Fatalf("%v", res)
	}
}

func TestFilterPassThroughDoesNotAliasInput(t *testing.T) {
	a := uuid.New()
	in := []uuid.UUID{a}
	got, _ := Filter(t.Context(), nil, scope, "shop.order", in)
	got[0] = uuid.New()
	if in[0] != a {
		t.Fatal("nil store path aliased the input")
	}
	res, _ := FilterDetailed(t.Context(), &fakeStore{choicesErr: ErrNotProvisioned}, scope, "shop.order", in)
	res.Kept[0] = uuid.New()
	if in[0] != a {
		t.Fatal("unprovisioned path aliased the input")
	}
}

func TestFilterDroppedGroupedByStage(t *testing.T) {
	member, outsider, noCap, notChosen := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	s := branchStore{&fakeStore{
		caps:    grant("shop.order", member, notChosen),
		members: map[uuid.UUID]bool{member: true, noCap: true, notChosen: true},
		choices: map[uuid.UUID]UserChoice{notChosen: {Mode: ModeCustom}},
	}}
	res, _ := FilterDetailed(t.Context(), s, Scope{TenantID: uuid.New(), BranchID: uuid.New()}, "shop.order", []uuid.UUID{notChosen, noCap, outsider, member})
	want := []Drop{{outsider, ReasonNotMember}, {noCap, ReasonNoCapability}, {notChosen, ReasonNotChosen}}
	if !reflect.DeepEqual(res.Dropped, want) || !reflect.DeepEqual(res.Kept, []uuid.UUID{member}) {
		t.Fatalf("%v", res)
	}
}

func TestFilterManyBatchesAndPerRuleResults(t *testing.T) {
	var users []uuid.UUID
	for range 40 {
		users = append(users, uuid.New())
	}
	a, b := users[0], users[1]
	s := &fakeStore{
		caps: map[string]map[uuid.UUID]bool{
			Capability("shop.order"):  {a: true, b: true},
			Capability("shop.refund"): {a: true},
		},
		choices: map[uuid.UUID]UserChoice{b: {Mode: ModeAll, Except: []string{"shop.order"}}},
	}
	out, err := FilterMany(t.Context(), s, scope, []string{"shop.order", "shop.refund", "shop.order"}, users)
	if err != nil {
		t.Fatal(err)
	}
	if s.calls["choices"] != 1 || s.calls["capable"] != 2 {
		t.Fatalf("one Choices, one Capable per distinct rule: %v", s.calls)
	}
	if len(out) != 2 || !reflect.DeepEqual(out["shop.order"].Kept, []uuid.UUID{a}) || !reflect.DeepEqual(out["shop.refund"].Kept, []uuid.UUID{a}) {
		t.Fatalf("%v", out)
	}
	if len(out["shop.order"].Dropped) != 39 || len(out["shop.refund"].Dropped) != 39 {
		t.Fatalf("dropped: %d %d", len(out["shop.order"].Dropped), len(out["shop.refund"].Dropped))
	}
	if got, err := FilterMany(t.Context(), s, scope, []string{"shop.order", "shop.*"}, users); err == nil || got != nil {
		t.Fatal("invalid rule must fail closed")
	}
}
