package notifications

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/google/uuid"

	v3 "github.com/asteby/metacore-kernel/manifest/v3"
)

type fakeStore struct {
	choices    map[uuid.UUID]UserChoice
	caps       map[string]map[uuid.UUID]bool // capability -> users
	members    map[uuid.UUID]bool
	choicesErr error
	capErr     error
	memErr     error

	calls                  map[string]int
	lastTenant, lastBranch uuid.UUID
	lastCap                string
}

func (f *fakeStore) hit(n string) {
	if f.calls == nil {
		f.calls = map[string]int{}
	}
	f.calls[n]++
}

func (f *fakeStore) Choices(_ context.Context, t uuid.UUID, _ []uuid.UUID) (map[uuid.UUID]UserChoice, error) {
	f.hit("choices")
	f.lastTenant = t
	return f.choices, f.choicesErr
}

func (f *fakeStore) Capable(_ context.Context, _ uuid.UUID, c string, _ []uuid.UUID) (map[uuid.UUID]bool, error) {
	f.hit("capable")
	f.lastCap = c
	return f.caps[c], f.capErr
}

// branchStore adds the optional BranchMembership.
type branchStore struct{ *fakeStore }

func (b branchStore) Members(_ context.Context, _, br uuid.UUID, _ []uuid.UUID) (map[uuid.UUID]bool, error) {
	b.hit("members")
	b.lastBranch = br
	return b.members, b.memErr
}

func grant(rule string, users ...uuid.UUID) map[string]map[uuid.UUID]bool {
	m := map[uuid.UUID]bool{}
	for _, u := range users {
		m[u] = true
	}
	return map[string]map[uuid.UUID]bool{Capability(rule): m}
}

var scope = Scope{TenantID: uuid.New()}

func TestValidRuleID(t *testing.T) {
	long64 := "a" + strings.Repeat("b", 63)
	for id, want := range map[string]bool{
		"shop.order": true, "shop.*": true, "my_addon.new_order": true, "ab.cd": true,
		long64 + "." + long64: false, // 129 bytes: over the 128 total cap
		"shop":                false, "*": false, "a b.c": false, "": false, ".*": false, "shop.": false,
		".order": false, "a..b": false, "shop.*.*": false, "shop.or*": false, "*.order": false,
		"a.b.c": false, "a.b.*": false, // key with dots: split at first dot, key "b.c" is invalid
		"my-addon.order": false, "shop.new-order": false, // hyphens
		"Shop.order": false, "shop.Order": false, // uppercase is rejected, never normalised
		"shop.order x": false, "shop.o": false, "s.order": false, // too short (2-64)
		"1shop.order": false,
	} {
		if ValidRuleID(id) != want {
			t.Errorf("ValidRuleID(%q) != %v", id, want)
		}
	}
	// length boundary: 63+1+64 = 128 ok on key/addon max sizes
	a64, k63 := "a"+strings.Repeat("b", 63), "k"+strings.Repeat("c", 62)
	if !ValidConcreteRuleID(a64 + "." + k63) {
		t.Fatal("127 bytes must be valid")
	}
	if ValidConcreteRuleID(a64 + "." + a64) {
		t.Fatal("129 bytes must be invalid")
	}
	if ValidConcreteRuleID("shop.*") || !ValidConcreteRuleID("shop.order") {
		t.Fatal("concrete must exclude wildcards")
	}
	if AddonOf("shop.order") != "shop" || AddonOf("shop.*") != "shop" || AddonOf("bad") != "" || AddonOf("a.b.c") != "" {
		t.Fatal("AddonOf")
	}
	if Capability("shop.order") != "notifications.shop.order" {
		t.Fatal("Capability")
	}
}

func TestRuleID(t *testing.T) {
	if id, err := RuleID("shop", "order_paid"); err != nil || id != "shop.order_paid" {
		t.Fatalf("%v %v", id, err)
	}
	for _, c := range [][2]string{{"shop", "a.b"}, {"sh.op", "x1"}, {"Shop", "order"}, {"shop", "Order"}, {"shop", "or-der"}, {"shop", "or der"}, {"shop", ""}, {"", "order"}, {"shop", "*"}} {
		if id, err := RuleID(c[0], c[1]); !errors.Is(err, ErrInvalidRule) || id != "" {
			t.Errorf("%v: %q %v", c, id, err)
		}
	}
}

func TestCatalogFromManifests(t *testing.T) {
	mk := func(key string, rules ...string) *v3.Manifest {
		m := &v3.Manifest{Contributions: &v3.Contributions{}}
		m.Metadata.Key = key
		for _, r := range rules {
			m.Contributions.Notifications = append(m.Contributions.Notifications, v3.NotificationRule{Key: r})
		}
		return m
	}
	got := Catalog([]*v3.Manifest{mk("shop", "order", "refund", "order", "Bad-Key", "a.b"), nil, {}, mk("crm", "lead"), mk("Bad", "x1")})
	want := []string{"crm.lead", "shop.order", "shop.refund"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("%v", got)
	}
}

func TestCoversWildcardScope(t *testing.T) {
	if !Covers([]string{"shop.*"}, "shop.order") || Covers([]string{"shop.*"}, "other.x1") || Covers([]string{"shop.*"}, "bad") {
		t.Fatal("wildcard covers only its own addon")
	}
}

func TestFilterNilStoreAndEmpty(t *testing.T) {
	a := uuid.New()
	if got, err := Filter(t.Context(), nil, scope, "shop.order", []uuid.UUID{a}); err != nil || len(got) != 1 {
		t.Fatal("nil store = host did not opt in")
	}
	if got, err := Filter(t.Context(), &fakeStore{}, scope, "shop.order", nil); err != nil || len(got) != 0 {
		t.Fatal("no recipients")
	}
}

func TestFilterInvalidRuleFailsClosed(t *testing.T) {
	a := uuid.New()
	for _, id := range []string{"", "shop.*", "x", "a b.c"} {
		got, err := Filter(t.Context(), &fakeStore{}, scope, id, []uuid.UUID{a})
		if !errors.Is(err, ErrInvalidRule) || got != nil {
			t.Errorf("%q: %v %v", id, got, err)
		}
	}
}

func TestFilterCapabilityRequiredNoRoleNoAccess(t *testing.T) {
	a, noRole := uuid.New(), uuid.New()
	s := &fakeStore{caps: grant("shop.order", a)}
	got, err := Filter(t.Context(), s, scope, "shop.order", []uuid.UUID{a, noRole})
	if err != nil || !reflect.DeepEqual(got, []uuid.UUID{a}) {
		t.Fatalf("user with unknown capabilities must be denied: %v %v", got, err)
	}
	if s.lastCap != "notifications.shop.order" {
		t.Fatalf("capability asked: %q", s.lastCap)
	}
	// nobody known at all: nobody gets it, never free access.
	got, _ = Filter(t.Context(), &fakeStore{}, scope, "shop.order", []uuid.UUID{a, noRole})
	if len(got) != 0 {
		t.Fatalf("empty store must deny everyone: %v", got)
	}
}

func TestFilterCeilingBeatsChoiceAndChoiceNarrowsCeiling(t *testing.T) {
	a, b, c := uuid.New(), uuid.New(), uuid.New()
	s := &fakeStore{
		caps: grant("shop.order", a, b),
		choices: map[uuid.UUID]UserChoice{
			a: {Mode: ModeCustom, Rules: []string{"shop.order"}},
			b: {Mode: ModeCustom, Rules: []string{"other.x"}},
			c: {Mode: ModeAll}, // chooses everything but has no capability
		},
	}
	res, err := FilterDetailed(t.Context(), s, scope, "shop.order", []uuid.UUID{a, b, c})
	if err != nil || !reflect.DeepEqual(res.Kept, []uuid.UUID{a}) {
		t.Fatalf("%v %v", res, err)
	}
	reasons := map[uuid.UUID]string{}
	for _, d := range res.Dropped {
		reasons[d.User] = d.Reason
	}
	if reasons[b] != ReasonNotChosen || reasons[c] != ReasonNoCapability || len(reasons) != 2 {
		t.Fatalf("reasons: %v", reasons)
	}
}

func TestFilterCustomDoesNotAutoEnableNewRules(t *testing.T) {
	a, b, c := uuid.New(), uuid.New(), uuid.New()
	s := &fakeStore{choices: map[uuid.UUID]UserChoice{
		a: {Mode: ModeCustom, Rules: []string{"shop.order"}},
		b: {Mode: ModeCustom, Rules: []string{"gone.old"}}, // stale id: ignored
		c: {Mode: ModeAll},
	}}
	s.caps = grant("shop.order", a, b, c)
	got, _ := Filter(t.Context(), s, scope, "shop.order", []uuid.UUID{a, b, c})
	if !reflect.DeepEqual(got, []uuid.UUID{a, c}) {
		t.Fatalf("got %v", got)
	}
	s.caps = grant("shop.brand_new", a, c)
	got, _ = Filter(t.Context(), s, scope, "shop.brand_new", []uuid.UUID{a, c})
	if !reflect.DeepEqual(got, []uuid.UUID{c}) {
		t.Fatalf("new rule must not reach custom users: %v", got)
	}
	s.choices[a] = UserChoice{Mode: ModeCustom, Rules: []string{"shop.*"}}
	if got, _ = Filter(t.Context(), s, scope, "shop.brand_new", []uuid.UUID{a}); len(got) != 1 {
		t.Fatal("addon wildcard covers new rules")
	}
}

func TestFilterInvalidModeDenied(t *testing.T) {
	a := uuid.New()
	s := &fakeStore{caps: grant("shop.order", a), choices: map[uuid.UUID]UserChoice{a: {Mode: "bogus"}}}
	res, _ := FilterDetailed(t.Context(), s, scope, "shop.order", []uuid.UUID{a})
	if len(res.Kept) != 0 || res.Dropped[0].Reason != ReasonInvalidChoice {
		t.Fatalf("%v", res)
	}
}

func TestFilterFailsClosedOnEveryStoreError(t *testing.T) {
	a := uuid.New()
	boom := errors.New("boom")
	for name, s := range map[string]*fakeStore{
		"choices":   {choicesErr: boom, caps: grant("shop.order", a)},
		"capable":   {capErr: boom},
		"transient": {choicesErr: errors.New("connection refused")},
	} {
		got, err := Filter(t.Context(), s, scope, "shop.order", []uuid.UUID{a})
		if err == nil || got != nil {
			t.Errorf("%s: must be (nil, err), got %v %v", name, got, err)
		}
	}
	b := branchStore{&fakeStore{memErr: boom, caps: grant("shop.order", a)}}
	got, err := Filter(t.Context(), b, Scope{TenantID: uuid.New(), BranchID: uuid.New()}, "shop.order", []uuid.UUID{a})
	if err == nil || got != nil {
		t.Fatalf("members error: %v %v", got, err)
	}
}

func TestFilterNotProvisionedOnlyFromChoices(t *testing.T) {
	a, b := uuid.New(), uuid.New()
	wrapped := errors.Join(errors.New("relation does not exist"), ErrNotProvisioned)
	res, err := FilterDetailed(t.Context(), &fakeStore{choicesErr: wrapped}, scope, "shop.order", []uuid.UUID{a, b})
	if err != nil || !res.Unprovisioned || len(res.Kept) != 2 {
		t.Fatalf("migration window passes recipients through: %v %v", res, err)
	}
	// A missing permissions store is NOT the migration window: fail closed.
	if got, err := Filter(t.Context(), &fakeStore{capErr: ErrNotProvisioned}, scope, "shop.order", []uuid.UUID{a}); err == nil || got != nil {
		t.Fatalf("Capable must not be able to open the gate: %v %v", got, err)
	}
}

func TestFilterBranchScope(t *testing.T) {
	member, outsider := uuid.New(), uuid.New()
	br := uuid.New()
	s := branchStore{&fakeStore{
		caps:    grant("shop.order", member, outsider),
		members: map[uuid.UUID]bool{member: true},
	}}
	sc := Scope{TenantID: uuid.New(), BranchID: br}
	res, err := FilterDetailed(t.Context(), s, sc, "shop.order", []uuid.UUID{member, outsider})
	if err != nil || !reflect.DeepEqual(res.Kept, []uuid.UUID{member}) {
		t.Fatalf("%v %v", res, err)
	}
	if res.Dropped[0].User != outsider || res.Dropped[0].Reason != ReasonNotMember {
		t.Fatalf("%v", res.Dropped)
	}
	if s.lastTenant != sc.TenantID || s.lastBranch != br {
		t.Fatal("tenant and branch must reach the store")
	}
	// No branch on the event: membership is not consulted.
	s.calls = nil
	if got, _ := Filter(t.Context(), s, scope, "shop.order", []uuid.UUID{member, outsider}); len(got) != 2 || s.calls["members"] != 0 {
		t.Fatalf("no branch, no membership: %v %v", got, s.calls)
	}
	// Branch set but the store cannot tell membership: cannot enforce, fail closed.
	got, err := Filter(t.Context(), &fakeStore{caps: grant("shop.order", member)}, sc, "shop.order", []uuid.UUID{member})
	if !errors.Is(err, ErrBranchUnsupported) || got != nil {
		t.Fatalf("%v %v", got, err)
	}
}

func TestFilterBatchesOneCallPerKind(t *testing.T) {
	var users []uuid.UUID
	for range 50 {
		users = append(users, uuid.New())
	}
	m := map[uuid.UUID]bool{}
	for _, u := range users {
		m[u] = true
	}
	s := branchStore{&fakeStore{caps: grant("shop.order", users...), members: m}}
	if _, err := Filter(t.Context(), s, Scope{TenantID: uuid.New(), BranchID: uuid.New()}, "shop.order", users); err != nil {
		t.Fatal(err)
	}
	if s.calls["choices"] != 1 || s.calls["capable"] != 1 || s.calls["members"] != 1 {
		t.Fatalf("N+1: %v", s.calls)
	}
}

func TestFilterCannotAddUsers(t *testing.T) {
	a, stranger := uuid.New(), uuid.New()
	s := &fakeStore{caps: grant("shop.order", a, stranger)}
	got, _ := Filter(t.Context(), s, scope, "shop.order", []uuid.UUID{a})
	if !reflect.DeepEqual(got, []uuid.UUID{a}) {
		t.Fatalf("%v", got)
	}
}
