package notifications

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/google/uuid"

	v3 "github.com/asteby/metacore-kernel/manifest/v3"
)

// Per-user notification choice with a ceiling derived from permissions
// (opt-in host contract).
//
//	effective = capability held by the user (set by roles and permissions)
//	          ∩ rule chosen by the user (mode "all" minus Except, or "custom")
//	          ∩ member of the event's branch (when the event has one)
//
// Rule ids. A rule is "<addon>.<key>"; "<addon>.*" covers every rule of an
// addon. The id is split at the FIRST dot: the addon is the addon key and the
// key is the rule key declared in contributions/notifications[].key. Both
// must match ^[a-z][a-z0-9_]{1,63}$ (lowercase only: "Shop.x" is rejected, it
// is never normalised silently; no dots, hyphens or spaces) and the whole id
// is at most 128 bytes. Build ids with RuleID. The catalog of rules is NEVER
// stored by this contract: the host reads it live from the manifests of the
// installed addons (Catalog), so installing, updating or removing an addon
// changes it with no migration, and a stored id whose addon is gone simply
// never matches.
//
// The ceiling is NOT a table of per-role denials. Every rule is a capability
// (see Capability: "notifications.<addon>.<key>") that the host resolves with
// its own roles and permissions, so the ceiling is controlled from the same
// place as every other permission. The kernel only defines the contract and
// the pure logic; the recommended host default is default-deny: grant the
// capability only to whoever can read the model the rule is about (rule.On).
// A user whose capabilities are unknown holds none.
//
// Single source of truth for the user's choice: UserChoice read through
// ChoiceStore.Choices.
//
//	{mode: "all"}                          everything, including new rules
//	{mode: "all",    except: ["shop.x"]}   everything but those (or "addon.*")
//	{mode: "custom", rules:  ["shop.y"]}   only those (or "addon.*")
//
// New rules enter "all" automatically and never enter "custom" until ticked.
// A legacy per-rule "is_muted" flag must not be consulted next to it; the host
// migrates it once with FromMuted (muted becomes except) and stops reading it.
// The shape is extensible in JSON (for example per-channel selections can be
// added later as new optional fields); channels are NOT part of this contract.
//
// Filter only ever REMOVES recipients the host already resolved inside one
// tenant. It cannot add users or cross tenants, and it is FAIL-CLOSED: any
// store error yields (nil, err), never the untouched recipients.

const (
	// ModeAll receives everything the capabilities allow, minus Except.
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

// MaxRuleIDLen is the maximum length of a rule id.
const MaxRuleIDLen = 128

var (
	// ErrNotProvisioned is returned by ChoiceStore.Choices ONLY when the
	// storage (table or column) does not exist yet. Any other failure
	// (timeout, connection, permission) must be a different error, which
	// makes Filter fail closed. It exists solely for the window between the
	// migration and the deploy; Filter then returns the recipients as they
	// came, which is the behaviour before the host opted in. From Members or
	// Capable it is just an error: it does not open the gate.
	ErrNotProvisioned = errors.New("notifications: choice storage not provisioned")
	// ErrInvalidRule: not a valid rule id, or (for the choice helpers) not
	// present in the catalog.
	ErrInvalidRule = errors.New("notifications: invalid rule id")
	// ErrInvalidMode: the choice has an unknown mode.
	ErrInvalidMode = errors.New("notifications: invalid choice mode")
	// ErrEmptyCatalog: a helper that needs the live catalog got none.
	ErrEmptyCatalog = errors.New("notifications: empty rule catalog")
	// ErrNoTenant: the scope has no tenant.
	ErrNoTenant = errors.New("notifications: scope without tenant")
	// ErrBranchUnsupported: the event has a branch but the store cannot
	// tell branch membership, so it cannot be enforced.
	ErrBranchUnsupported = errors.New("notifications: store does not implement BranchMembership")
)

// RuleID builds "<addonKey>.<ruleKey>" and validates both parts and the length.
func RuleID(addonKey, ruleKey string) (string, error) {
	id := addonKey + "." + ruleKey
	if !ValidConcreteRuleID(id) {
		return "", fmt.Errorf("%w: %q", ErrInvalidRule, id)
	}
	return id, nil
}

// SplitRuleID splits a valid rule id (concrete or wildcard) at its first dot.
func SplitRuleID(id string) (addon, key string, ok bool) {
	if len(id) > MaxRuleIDLen {
		return "", "", false
	}
	addon, key, found := strings.Cut(id, ".")
	if !found || !v3.ValidNotificationKey(addon) {
		return "", "", false
	}
	if key != "*" && !v3.ValidNotificationKey(key) {
		return "", "", false
	}
	return addon, key, true
}

// AddonOf returns the addon of a rule id ("shop.order" and "shop.*" give
// "shop"), or "" when id is not a valid rule id.
func AddonOf(id string) string {
	a, _, _ := SplitRuleID(id)
	return a
}

// IsWildcard reports whether id is a valid "<addon>.*".
func IsWildcard(id string) bool {
	_, k, ok := SplitRuleID(id)
	return ok && k == "*"
}

// ValidConcreteRuleID reports whether id is "<addon>.<key>" (no wildcard).
func ValidConcreteRuleID(id string) bool {
	_, k, ok := SplitRuleID(id)
	return ok && k != "*"
}

// ValidRuleID reports whether id is "<addon>.<key>" or "<addon>.*".
func ValidRuleID(id string) bool {
	_, _, ok := SplitRuleID(id)
	return ok
}

// Capability is the permission the host resolves for a concrete rule:
// "notifications.<addon>.<key>".
func Capability(ruleID string) string { return "notifications." + ruleID }

// Catalog derives the sorted, de-duplicated rule ids of the given manifests
// from contributions.notifications[].key. Rules whose addon key or rule key
// are invalid are skipped (the manifest validator warns about them).
func Catalog(manifests []*v3.Manifest) []string {
	set := map[string]bool{}
	for _, m := range manifests {
		if m == nil || m.Contributions == nil {
			continue
		}
		for _, r := range m.Contributions.Notifications {
			if id, err := RuleID(m.Metadata.Key, r.Key); err == nil {
				set[id] = true
			}
		}
	}
	out := make([]string, 0, len(set))
	for id := range set {
		out = append(out, id)
	}
	sort.Strings(out)
	return out
}

// UserChoice is one user's own selection. The zero value (no stored
// preference) is mode "all". Except only applies to mode "all" and Rules only
// to mode "custom"; entries may be "<addon>.*".
type UserChoice struct {
	Mode   string   `json:"mode"`
	Rules  []string `json:"rules"`
	Except []string `json:"except,omitempty"`
}

// Covers reports whether ids include the rule or its addon wildcard.
func Covers(ids []string, ruleID string) bool {
	addon := AddonOf(ruleID)
	for _, id := range ids {
		if id == ruleID || (addon != "" && id == addon+".*") {
			return true
		}
	}
	return false
}

// Decide applies the user's own selection to a concrete rule. An unknown mode
// is denied (ReasonInvalidChoice); a rule excluded by "all" or not ticked in
// "custom" gives ReasonNotChosen. The reason is "" when allowed.
func Decide(c UserChoice, ruleID string) (allowed bool, reason string) {
	switch c.Mode {
	case "", ModeAll:
		if Covers(c.Except, ruleID) {
			return false, ReasonNotChosen
		}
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

func modeOf(c UserChoice) (string, error) {
	switch c.Mode {
	case "", ModeAll:
		return ModeAll, nil
	case ModeCustom:
		return ModeCustom, nil
	}
	return "", fmt.Errorf("%w: %q", ErrInvalidMode, c.Mode)
}

// checkTarget validates the helper arguments: non-empty catalog and a rule id
// (or wildcard) present in it.
func checkTarget(ruleID string, catalog []string) error {
	if len(catalog) == 0 {
		return ErrEmptyCatalog
	}
	if !ValidRuleID(ruleID) {
		return fmt.Errorf("%w: %q", ErrInvalidRule, ruleID)
	}
	for _, c := range catalog {
		if c == ruleID || (IsWildcard(ruleID) && AddonOf(c) == AddonOf(ruleID) && ValidConcreteRuleID(c)) {
			return nil
		}
	}
	return fmt.Errorf("%w: %q is not in the catalog", ErrInvalidRule, ruleID)
}

// concretesOf lists the catalog rules of addon, in catalog order.
func concretesOf(catalog []string, addon string) []string {
	var out []string
	for _, c := range catalog {
		if ValidConcreteRuleID(c) && AddonOf(c) == addon {
			out = append(out, c)
		}
	}
	return out
}

// dedupe keeps the first occurrence of each entry; nil when empty.
func dedupe(in []string) []string {
	var out []string
	seen := map[string]bool{}
	for _, s := range in {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}

// Expand replaces every "<addon>.*" in rules by the concrete ids of that
// addon found in catalog and returns a sorted, de-duplicated list of concrete
// ids (a wildcard whose addon is not in the catalog expands to nothing, so use
// it to read a selection, not to rewrite one: Untick and Tick never lose
// entries). An empty catalog or an invalid entry is an error.
func Expand(rules, catalog []string) ([]string, error) {
	if len(catalog) == 0 {
		return nil, ErrEmptyCatalog
	}
	set := map[string]bool{}
	for _, r := range rules {
		switch {
		case IsWildcard(r):
			for _, c := range concretesOf(catalog, AddonOf(r)) {
				set[c] = true
			}
		case ValidConcreteRuleID(r):
			set[r] = true
		default:
			return nil, fmt.Errorf("%w: %q", ErrInvalidRule, r)
		}
	}
	out := make([]string, 0, len(set))
	for r := range set {
		out = append(out, r)
	}
	sort.Strings(out)
	return out, nil
}

// without removes ruleID from list and, when it is a concrete id, expands a
// wildcard of the same addon into its remaining catalog rules. Other entries
// stay untouched and in order. When ruleID is a wildcard every entry of the
// addon is removed.
func without(list []string, ruleID string, catalog []string) []string {
	addon := AddonOf(ruleID)
	var out []string
	for _, e := range list {
		switch {
		case e == ruleID:
		case IsWildcard(ruleID) && AddonOf(e) == addon:
		case IsWildcard(e) && AddonOf(e) == addon: // concrete ruleID under a wildcard entry
			for _, c := range concretesOf(catalog, addon) {
				if c != ruleID {
					out = append(out, c)
				}
			}
		default:
			out = append(out, e)
		}
	}
	return dedupe(out)
}

// Untick returns the choice with ruleID (or every rule of the addon when it is
// a wildcard) turned off, validated against the live catalog. In mode "all" it
// is added to Except (the user keeps receiving rules added later); in "custom"
// only the wildcard of ruleID's own addon is expanded and every other entry,
// wildcards included, is kept as is. It is idempotent. On any error (empty
// catalog, invalid or unknown rule, unknown mode) the choice is not changed.
func Untick(c UserChoice, ruleID string, catalog []string) (UserChoice, error) {
	mode, err := modeOf(c)
	if err != nil {
		return c, err
	}
	if err := checkTarget(ruleID, catalog); err != nil {
		return c, err
	}
	if mode == ModeAll {
		if Covers(c.Except, ruleID) && !IsWildcard(ruleID) {
			return UserChoice{Mode: ModeAll, Except: slices.Clone(c.Except)}, nil
		}
		ex := c.Except
		if IsWildcard(ruleID) {
			ex = without(ex, ruleID, catalog)
		}
		return UserChoice{Mode: ModeAll, Except: dedupe(append(slices.Clone(ex), ruleID))}, nil
	}
	rules := without(c.Rules, ruleID, catalog)
	if rules == nil {
		rules = []string{}
	}
	return UserChoice{Mode: ModeCustom, Rules: rules}, nil
}

// Tick returns the choice with ruleID (or every rule of the addon when it is a
// wildcard) turned on, validated against the live catalog. It is the inverse
// of Untick (Tick(Untick(all, x), x) == all) and idempotent. In "custom" it
// adds nothing when an entry already covers the rule. On any error the choice
// is not changed.
func Tick(c UserChoice, ruleID string, catalog []string) (UserChoice, error) {
	mode, err := modeOf(c)
	if err != nil {
		return c, err
	}
	if err := checkTarget(ruleID, catalog); err != nil {
		return c, err
	}
	if mode == ModeAll {
		return UserChoice{Mode: ModeAll, Except: without(c.Except, ruleID, catalog)}, nil
	}
	if Covers(c.Rules, ruleID) {
		return UserChoice{Mode: ModeCustom, Rules: slices.Clone(c.Rules)}, nil
	}
	rules := slices.Clone(c.Rules)
	if IsWildcard(ruleID) {
		rules = without(rules, ruleID, catalog) // drop the addon's concrete entries
	}
	return UserChoice{Mode: ModeCustom, Rules: append(rules, ruleID)}, nil
}

// FromMuted migrates the legacy per-rule is_muted flags into the single choice
// model: mode "all" with Except = muted, so whoever muted a rule keeps
// receiving the rules added later, as today. Nothing muted is plain "all". An
// empty catalog or an invalid muted id is an error.
func FromMuted(catalog, muted []string) (UserChoice, error) {
	if len(catalog) == 0 {
		return UserChoice{}, ErrEmptyCatalog
	}
	for _, m := range muted {
		if !ValidRuleID(m) {
			return UserChoice{}, fmt.Errorf("%w: %q", ErrInvalidRule, m)
		}
	}
	return UserChoice{Mode: ModeAll, Except: dedupe(slices.Clone(muted))}, nil
}

// Scope is where an event happened: the tenant (hard boundary, required) and,
// when the event belongs to one, its branch (zero BranchID = no branch scoping).
type Scope struct {
	TenantID uuid.UUID
	BranchID uuid.UUID
}

// ChoiceStore is what the host implements to plug the contract into its
// storage. Every method is scoped to one tenant; the host must never return
// data of another one (entries for users that were not asked are ignored).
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

// Result is the auditable outcome for one rule.
type Result struct {
	Kept []uuid.UUID
	// Dropped is grouped by stage, in this order: branch membership,
	// capability, user choice; within a stage it follows the recipients order.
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

// FilterDetailed is FilterMany for one rule.
func FilterDetailed(ctx context.Context, store ChoiceStore, scope Scope, ruleID string, recipients []uuid.UUID) (Result, error) {
	m, err := FilterMany(ctx, store, scope, []string{ruleID}, recipients)
	if err != nil {
		return Result{}, err
	}
	return m[ruleID], nil
}

// FilterMany decides, for each rule in ruleIDs, whom of recipients to notify.
// It is the single place the host calls where it decides, so push, in-app,
// digests and every other channel share the result. Recipients are
// de-duplicated keeping the first position; the store only receives unique
// ids. Calls are batched: one Choices and one Members for the whole call, one
// Capable per distinct rule.
//
// A nil store means the host did not opt in: every rule keeps all recipients.
// After that it is fail-closed: an invalid rule id, a scope without tenant,
// any store error (wrapped with context, errors.Is still works) returns
// (nil, err) so the host sends nothing, and a user absent from Capable holds
// no capability. The one exception is ErrNotProvisioned from Choices, meant
// only for the window between migrating and deploying: recipients pass
// unchanged with Unprovisioned set.
func FilterMany(ctx context.Context, store ChoiceStore, scope Scope, ruleIDs []string, recipients []uuid.UUID) (map[string]Result, error) {
	rules := dedupe(slices.Clone(ruleIDs))
	users := dedupeUsers(recipients)
	out := make(map[string]Result, len(rules))
	if store == nil || len(users) == 0 || len(rules) == 0 {
		for _, r := range rules {
			out[r] = Result{Kept: slices.Clone(users)}
		}
		return out, nil
	}
	for _, r := range rules {
		if !ValidConcreteRuleID(r) {
			return nil, fmt.Errorf("%w: %q", ErrInvalidRule, r)
		}
	}
	if scope.TenantID == uuid.Nil {
		return nil, ErrNoTenant
	}
	var mem BranchMembership
	if scope.BranchID != uuid.Nil {
		var ok bool
		if mem, ok = store.(BranchMembership); !ok {
			return nil, ErrBranchUnsupported
		}
	}
	choices, err := store.Choices(ctx, scope.TenantID, users)
	if errors.Is(err, ErrNotProvisioned) {
		for _, r := range rules {
			out[r] = Result{Kept: slices.Clone(users), Unprovisioned: true}
		}
		return out, nil
	}
	if err != nil {
		return nil, fmt.Errorf("notifications: choices: %w", err)
	}

	live := users
	var notMember []Drop
	if mem != nil {
		members, err := mem.Members(ctx, scope.TenantID, scope.BranchID, users)
		if err != nil {
			return nil, fmt.Errorf("notifications: members: %w", err)
		}
		live = make([]uuid.UUID, 0, len(users))
		for _, u := range users {
			if members[u] {
				live = append(live, u)
			} else {
				notMember = append(notMember, Drop{User: u, Reason: ReasonNotMember})
			}
		}
	}
	for _, r := range rules {
		res := Result{Kept: []uuid.UUID{}, Dropped: slices.Clone(notMember)}
		capable := map[uuid.UUID]bool{}
		if len(live) > 0 {
			if capable, err = store.Capable(ctx, scope.TenantID, Capability(r), live); err != nil {
				return nil, fmt.Errorf("notifications: capable %s: %w", r, err)
			}
		}
		withCap := make([]uuid.UUID, 0, len(live))
		for _, u := range live {
			if capable[u] {
				withCap = append(withCap, u)
			} else {
				res.Dropped = append(res.Dropped, Drop{User: u, Reason: ReasonNoCapability})
			}
		}
		for _, u := range withCap {
			if ok, why := Decide(choices[u], r); ok {
				res.Kept = append(res.Kept, u)
			} else {
				res.Dropped = append(res.Dropped, Drop{User: u, Reason: why})
			}
		}
		out[r] = res
	}
	return out, nil
}

func dedupeUsers(in []uuid.UUID) []uuid.UUID {
	out := make([]uuid.UUID, 0, len(in))
	seen := make(map[uuid.UUID]bool, len(in))
	for _, u := range in {
		if !seen[u] {
			seen[u] = true
			out = append(out, u)
		}
	}
	return out
}
