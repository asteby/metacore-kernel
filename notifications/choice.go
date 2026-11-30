package notifications

import (
	"context"
	"regexp"
	"strings"

	"github.com/google/uuid"
)

// Per-user notification choice and per-role ceiling (opt-in host contract).
//
//	effective = allowed by the recipient's roles (ceiling)
//	          ∩ chosen by the user (mode "all" or "custom")
//
// Rules are identified by the stable id "<addon>.<key>", the same key the
// addon declares in contributions/notifications; "<addon>.*" covers every rule
// of an addon. The catalog of rules is NEVER stored by this contract: the host
// reads it live from the manifests of the installed addons, so installing,
// updating or removing an addon changes it with no migration, and a stored id
// whose addon is gone simply never matches.
//
// Policy for rules that appear later: mode "all" includes them automatically;
// mode "custom" does not enable them until the user ticks them.
//
// Filter only ever REMOVES recipients the host already resolved inside one
// tenant (branch/organization). It cannot add users or cross tenants, and a
// user with no stored choice behaves as mode "all".

const (
	// ModeAll receives everything the roles allow, including new rules.
	ModeAll = "all"
	// ModeCustom receives only the ticked rules (or ticked "<addon>.*").
	ModeCustom = "custom"
)

var ruleIDPart = regexp.MustCompile(`^[A-Za-z0-9_.\-]{1,100}$`)

// ValidRuleID reports whether id is "<addon>.<key>" or "<addon>.*".
func ValidRuleID(id string) bool {
	if base, ok := strings.CutSuffix(id, ".*"); ok {
		return base != "" && ruleIDPart.MatchString(base)
	}
	return strings.Contains(id, ".") && ruleIDPart.MatchString(id)
}

// UserChoice is one user's own selection.
type UserChoice struct {
	Mode  string   `json:"mode"`
	Rules []string `json:"rules"`
}

// RoleCeilings maps a lower-cased role name to the rule ids it may NOT
// receive (deny rows; a role with no rows may receive everything).
type RoleCeilings map[string][]string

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

// AllowedByCeiling: a user is denied a rule only when EVERY one of their
// roles denies it (union of roles). A user with no known role is not
// restricted by the ceiling.
func AllowedByCeiling(roles []string, ceilings RoleCeilings, ruleID string) bool {
	if len(roles) == 0 {
		return true
	}
	for _, r := range roles {
		if !Covers(ceilings[strings.ToLower(r)], ruleID) {
			return true
		}
	}
	return false
}

// AllowedByChoice reports whether the user's own selection lets the rule
// through. A zero choice (no stored preference) is mode "all".
func AllowedByChoice(c UserChoice, ruleID string) bool {
	if c.Mode != ModeCustom {
		return true
	}
	return Covers(c.Rules, ruleID)
}

// ChoiceStore is what the host implements to plug the contract into its
// storage. Every method is scoped to one tenant; the host must never return
// data of another one.
type ChoiceStore interface {
	// Choices returns the selection of the given users (absent = mode "all").
	Choices(ctx context.Context, tenantID uuid.UUID, users []uuid.UUID) (map[uuid.UUID]UserChoice, error)
	// Ceilings returns the role deny rows of the tenant.
	Ceilings(ctx context.Context, tenantID uuid.UUID) (RoleCeilings, error)
	// Roles returns the lower-cased role names of each user.
	Roles(ctx context.Context, tenantID uuid.UUID, users []uuid.UUID) (map[uuid.UUID][]string, error)
}

// Filter narrows recipients for one rule firing. It is the single place the
// host calls where it decides whom to notify, so push, in-app and every other
// channel share the result. On a store error it returns the error and the
// untouched recipients; the host decides whether that means "deliver as today"
// (storage not migrated yet) or "drop".
func Filter(ctx context.Context, store ChoiceStore, tenantID uuid.UUID, ruleID string, recipients []uuid.UUID) ([]uuid.UUID, error) {
	if store == nil || len(recipients) == 0 {
		return recipients, nil
	}
	choices, err := store.Choices(ctx, tenantID, recipients)
	if err != nil {
		return recipients, err
	}
	out := make([]uuid.UUID, 0, len(recipients))
	for _, id := range recipients {
		if AllowedByChoice(choices[id], ruleID) {
			out = append(out, id)
		}
	}
	if len(out) == 0 {
		return out, nil
	}
	ceilings, err := store.Ceilings(ctx, tenantID)
	if err != nil {
		return recipients, err
	}
	denied := false
	for _, ids := range ceilings {
		if Covers(ids, ruleID) {
			denied = true
			break
		}
	}
	if !denied {
		return out, nil
	}
	roles, err := store.Roles(ctx, tenantID, out)
	if err != nil {
		return recipients, err
	}
	kept := make([]uuid.UUID, 0, len(out))
	for _, id := range out {
		if AllowedByCeiling(roles[id], ceilings, ruleID) {
			kept = append(kept, id)
		}
	}
	return kept, nil
}
