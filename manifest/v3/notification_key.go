package v3

import (
	"fmt"
	"regexp"
)

// RuleNotificationKeyInvalid: contributions.notifications[].key does not match
// the key shape the per-user notification choice contract relies on
// (2-64 chars: the schema already enforces ^[a-z][a-z0-9_]*$ so dots, hyphens,
// spaces and uppercase are errors; this rule adds the length bounds). The rule id "<addon>.<key>" is split at the FIRST dot,
// so a dotted key would be ambiguous. Warning-only for its first minor
// (warnOnlyWindow): a published addon must not be rejected by the release
// that introduces the rule.
const RuleNotificationKeyInvalid = "notification_key_invalid"

var notificationKeyRe = regexp.MustCompile(`^[a-z][a-z0-9_]{1,63}$`)

// ValidNotificationKey reports whether s is a valid addon key or notification
// rule key for the rule id "<addon>.<key>" (same shape as an addon key).
func ValidNotificationKey(s string) bool { return notificationKeyRe.MatchString(s) }

func validateNotificationKeys(m *Manifest, warn func(rule, msg string)) {
	if m.Contributions == nil {
		return
	}
	for i, n := range m.Contributions.Notifications {
		if !ValidNotificationKey(n.Key) {
			warn(RuleNotificationKeyInvalid, fmt.Sprintf("contributions.notifications[%d].key %q must match ^[a-z][a-z0-9_]{1,63}$ (no dots, hyphens, spaces or uppercase) to be selectable per user as %q", i, n.Key, m.Metadata.Key+".<key>"))
		}
	}
}
