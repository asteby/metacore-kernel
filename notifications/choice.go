package notifications

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/google/uuid"
)

// Per-user notification choice with a ceiling derived from permissions
// (opt-in host contract).
//
//	effective = capability held by the user (set by roles and permissions)
//	          ∩ rule chosen by the user (mode "all" or "custom")
//	          ∩ member of the event's branch (when the event has one)
//
// Rules are identified by the stable id "<addon>.<key>", the same key the
// addon declares in contributions/notifications; "<addon>.*" covers every rule
// of an addon. The key is the last dot-separated segment, so "a.b.c" belongs
// to addon "a.b" and "a.*" does not cover it. The catalog of rules is NEVER
// stored by this contract: the host reads it live from the manifests of the
// installed addons, so installing, updating or removing an addon changes it
// with no migration, and a stored id whose addon is gone simply never matches.
//
// The ceiling is NOT a table of per-role denials. Every rule is a capability
// (see Capability: "notifications.<addon>.<key>") that the host resolves with
// its own roles and permissions, so the ceiling is controlled from the same
// place as every other permission. The kernel only defines the contract and
// the pure logic; the recommended host default is default-deny: grant the
// capability only to whoever can read the model the rule is about (rule.On).
// A user whose capabilities are unknown holds none.
//
// Single source of truth for the user's choice: UserChoice (mode + rules)
// read through ChoiceStore.Choices. A legacy per-rule "is_muted" flag must not
// be consulted next to it; the host migrates it once with FromMuted and then
// stops reading it, so there are never two parallel mechanisms.
//
// Policy for rules that appear later: mode "all" includes them automatically;
// mode "custom" does not enable them until the user ticks them.
//
// Filter only ever REMOVES recipients the host already resolved inside one
// tenant. It cannot add users or cross tenants, and it is FAIL-CLOSED: any
// store error yields (nil, err), never the untouched recipients.

const (
	// ModeAll receives everything the capabilities allow, including new rules.
	ModeAll = "all"
	// ModeCustom receives only the ticked rules (or ticked "<addon>.*").
	ModeCustom = "custom"
)

// Reasons a recipient was dropped (stable strings for logs and metrics).
const (
	ReasonNotMember     = "not_branch_member"
	ReasonNoCapability  = "no_capability"
	ReasonNotChosen     = "not_chosen"
	ReasonInvalidChoice = "invalid_choice"
)

var (
	// ErrNotProvisioned is returned by ChoiceStore.Choices ONLY when the
	// storage (table or column) does not exist yet. Any other failure
	// (timeout, connection, permission) must be a different error, which
	// makes Filter fail closed. It exists solely for the window between the
	// migration and the deploy; Filter then returns the recipients as they
	// came, which is the behaviour before the host opted in.
	ErrNotProvisioned = errors.New("notifications: choice storage not provisioned")
	// ErrInvalidRule: the fired rule is not a concrete "<addon>.<key>" id.
	ErrInvalidRule = errors.New("notifications: invalid rule id")
	// ErrBranchUnsupported: the event has a branch but the store cannot
	// tell branch membership, so it cannot be enforced.
	ErrBranchUnsupported = errors.New("notifications: store does not implement BranchMembership")
)

var (
	addonPart = regexp.MustCompile(`^[A-Za-z0-9_\-]{1,100}(\.[A-Za-z0-9_\-]{1,100})*$`)
	keyPart   = regexp.MustCompile(`^[A-Za-z0-9_\-]{1,100}$`)
)

// AddonOf returns the addon of a rule id ("shop.order" and "shop.*" give
// "shop"), or "" when id is not a valid rule id.
func AddonOf(id string) string {
	if !ValidRuleID(id) {
		return ""
	}
	return id[:strings.LastIndex(id, ".")]
}

// IsWildcard reports whether id is a valid "<addon>.*".
func IsWildcard(id string) bool { return ValidRuleID(id) && strings.HasSuffix(id, ".*") }

// ValidConcreteRuleID reports whether id is "<addon>.<key>" (no wildcard).
func ValidConcreteRuleID(id string) bool {
	i := strings.LastIndex(id, ".")
	return i > 0 && addonPart.MatchString(id[:i]) && keyPart.MatchString(id[i+1:])
}

// ValidRuleID reports whether id is "<addon>.<key>" or "<addon>.*".
func ValidRuleID(id string) bool {
	if base, ok := strings.CutSuffix(id, ".*"); ok {
		return addonPart.MatchString(base)
	}
	return ValidConcreteRuleID(id)
}

// Capability is the permission the host resolves for a concrete rule:
// "notifications.<addon>.<key>".
func Capability(ruleID string) string { return "notifications." + ruleID }

// UserChoice is one user's own selection. The zero value (no stored
// preference) is mode "all".
type UserChoice struct {
	Mode  string   `json:"mode"`
	Rules []string `json:"rules"`
}

// Covers reports whether ids include the rule or its addon wildcard.
func Covers(ids []string, ruleID string) bool {
	wild := ""
	if i := strings.LastIndex(ruleID, "."); i > 0 {
		wild = ruleID[:i] + ".*"
	}
	for _, id := range ids {
		if id == ruleID || (wild != "" && id == wild) {
			return true
		}
	}
	return false
}

// Decide applies the user's own selection to a concrete rule. An unknown mode
// is denied (ReasonInvalidChoice); a custom selection that does not cover the
// rule gives ReasonNotChosen. The reason is "" when allowed.
func Decide(c UserChoice, ruleID string) (allowed bool, reason string) {
	switch c.Mode {
	case "", ModeAll:
		return true, ""
	case ModeCustom:
		if Covers(c.Rules, ruleID) {
			return true, ""
		}
		return false, ReasonNotChosen
	}
	return false, ReasonInvalidChoice
}

// AllowedByChoice is Decide without the reason.
func AllowedByChoice(c UserChoice, ruleID string) bool {
	ok, _ := Decide(c, ruleID)
	return ok
}

// Expand replaces every "<addon>.*" in rules by the concrete ids of that
// addon found in catalog (the live catalog of installed addons) and returns a
// sorted, de-duplicated list. Concrete ids are kept as they are (even stale
// ones); invalid ids are dropped.
func Expand(rules, catalog []string) []string {
	set := map[string]bool{}
	for _, r := range rules {
		switch {
		case IsWildcard(r):
			for _, c := range catalog {
				if ValidConcreteRuleID(c) && AddonOf(c) == AddonOf(r) {
					set[c] = true
				}
			}
		case ValidConcreteRuleID(r):
			set[r] = true
		}
	}
	out := make([]string, 0, len(set))
	for r := range set {
		out = append(out, r)
	}
	sort.Strings(out)
	return out
}

// Untick returns the choice with ruleID (or every rule of the addon when it
// is a wildcard) unticked. "all" and "<addon>.*" cannot express an exception,
// so they are first expanded against catalog into a custom list: the result
// no longer auto-enables rules the addon adds later. Use this instead of
// removing the string from Rules, which would leave a ticked wildcard behind.
func Untick(c UserChoice, ruleID string, catalog []string) UserChoice {
	var base []string
	if c.Mode == ModeCustom {
		base = Expand(c.Rules, catalog)
	} else {
		base = Expand(catalog, catalog)
	}
	out := []string{}
	for _, r := range base {
		if r == ruleID || (IsWildcard(ruleID) && AddonOf(r) == AddonOf(ruleID)) {
			continue
		}
		out = append(out, r)
	}
	return UserChoice{Mode: ModeCustom, Rules: out}
}

// Tick returns the choice with ruleID ticked. Mode "all" already includes it
// and is returned unchanged.
func Tick(c UserChoice, ruleID string) UserChoice {
	if c.Mode != ModeCustom || !ValidRuleID(ruleID) || slices.Contains(c.Rules, ruleID) {
		return c
	}
	return UserChoice{Mode: ModeCustom, Rules: append(slices.Clone(c.Rules), ruleID)}
}

// FromMuted migrates the legacy per-rule is_muted flags into the single
// choice model: nothing muted is mode "all"; otherwise a custom list with
// every catalog rule except the muted ones.
func FromMuted(catalog, muted []string) UserChoice {
	if len(muted) == 0 {
		return UserChoice{Mode: ModeAll}
	}
	drop := Expand(muted, catalog)
	out := []string{}
	for _, r := range Expand(catalog, catalog) {
		if !slices.Contains(drop, r) {
			out = append(out, r)
		}
	}
	return UserChoice{Mode: ModeCustom, Rules: out}
}

// Scope is where an event happened: the tenant (hard boundary) and, when the
// event belongs to one, its branch (zero BranchID = no branch scoping).
type Scope struct {
	TenantID uuid.UUID
	BranchID uuid.UUID
}

// ChoiceStore is what the host implements to plug the contract into its
// storage. Every method is scoped to one tenant; the host must never return
// data of another one.
type ChoiceStore interface {
	// Choices returns the selection of the given users (absent = mode "all").
	// It returns ErrNotProvisioned only when the storage does not exist yet.
	Choices(ctx context.Context, tenantID uuid.UUID, users []uuid.UUID) (map[uuid.UUID]UserChoice, error)
	// Capable returns, for the given users, whether each holds capability
	// (see Capability). The host resolves the effective permissions as the
	// union of all the user's roles, including a legacy single-role column,
	// in ONE batch call per rule. A user absent from the map holds nothing.
	Capable(ctx context.Context, tenantID uuid.UUID, capability string, users []uuid.UUID) (map[uuid.UUID]bool, error)
}

// BranchMembership is implemented by hosts that scope events to a branch.
type BranchMembership interface {
	// Members returns which of the users belong to the branch. Absent = not.
	Members(ctx context.Context, tenantID, branchID uuid.UUID, users []uuid.UUID) (map[uuid.UUID]bool, error)
}

// Drop explains why one recipient was filtered out.
type Drop struct {
	User   uuid.UUID
	Reason string
}

// Result is the auditable outcome of FilterDetailed.
type Result struct {
	Kept    []uuid.UUID
	Dropped []Drop
	// Unprovisioned is true when the storage did not exist yet and the
	// recipients were returned untouched (see ErrNotProvisioned).
	Unprovisioned bool
}

// Filter narrows recipients for one rule firing; see FilterDetailed. On any
// error it returns (nil, err).
func Filter(ctx context.Context, store ChoiceStore, scope Scope, ruleID string, recipients []uuid.UUID) ([]uuid.UUID, error) {
	r, err := FilterDetailed(ctx, store, scope, ruleID, recipients)
	if err != nil {
		return nil, err
	}
	return r.Kept, nil
}

// FilterDetailed is the single place the host calls where it decides whom to
// notify, so push, in-app and every other channel share the result.
//
// A nil store means the host did not opt in: recipients pass unchanged. After
// that it is fail-closed: any store error returns (zero Result, err) so the
// host sends nothing, and a user absent from Capable holds no capability. The
// one exception is ErrNotProvisioned from Choices, meant only for the window
// between migrating and deploying: recipients pass unchanged. Calls are
// batched: at most one Choices, one Members and one Capable.
func FilterDetailed(ctx context.Context, store ChoiceStore, scope Scope, ruleID string, recipients []uuid.UUID) (Result, error) {
	if store == nil || len(recipients) == 0 {
		return Result{Kept: recipients}, nil
	}
	if !ValidConcreteRuleID(ruleID) {
		return Result{}, fmt.Errorf("%w: %q", ErrInvalidRule, ruleID)
	}
	var mem BranchMembership
	if scope.BranchID != uuid.Nil {
		var ok bool
		if mem, ok = store.(BranchMembership); !ok {
			return Result{}, ErrBranchUnsupported
		}
	}
	choices, err := store.Choices(ctx, scope.TenantID, recipients)
	if errors.Is(err, ErrNotProvisioned) {
		return Result{Kept: recipients, Unprovisioned: true}, nil
	}
	if err != nil {
		return Result{}, err
	}
	var res Result
	drop := func(u uuid.UUID, why string) { res.Dropped = append(res.Dropped, Drop{User: u, Reason: why}) }

	live := recipients
	if mem != nil {
		members, err := mem.Members(ctx, scope.TenantID, scope.BranchID, live)
		if err != nil {
			return Result{}, err
		}
		next := make([]uuid.UUID, 0, len(live))
		for _, u := range live {
			if members[u] {
				next = append(next, u)
			} else {
				drop(u, ReasonNotMember)
			}
		}
		live = next
	}
	if len(live) > 0 {
		capable, err := store.Capable(ctx, scope.TenantID, Capability(ruleID), live)
		if err != nil {
			return Result{}, err
		}
		next := make([]uuid.UUID, 0, len(live))
		for _, u := range live {
			if capable[u] {
				next = append(next, u)
			} else {
				drop(u, ReasonNoCapability)
			}
		}
		live = next
	}
	res.Kept = make([]uuid.UUID, 0, len(live))
	for _, u := range live {
		if ok, why := Decide(choices[u], ruleID); ok {
			res.Kept = append(res.Kept, u)
		} else {
			drop(u, why)
		}
	}
	return res, nil
}
