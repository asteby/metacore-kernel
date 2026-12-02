package query

import (
	"regexp"
	"strconv"
	"strings"
	"time"
)

// nowTokenRe matches relative timestamp tokens: "$now", "$now-<n>(m|h|d)", and
// "$now+<n>(m|h|d)". Shared across the ops filter dialect and the dashboard
// aggregation engine so list views and KPI widgets speak the exact same syntax.
var nowTokenRe = regexp.MustCompile(`^\$now(?:([+-])(\d+)([mhd]))?$`)

// dialectNow is the clock used by ParseOpsFilterValue when resolving relative
// "$now" tokens. Overridden only in tests for determinism.
var dialectNow = time.Now

// ParseNowToken parses "$now", "$now-<n>(m|h|d)", or "$now+<n>(m|h|d)" into a
// signed duration relative to now (0 for "$now", negative for "-", positive for
// "+"). Offsets must be positive integers and at most MaxFilterDays (400d).
// Returns ok=false for malformed or out-of-range tokens.
func ParseNowToken(s string) (time.Duration, bool) {
	g := nowTokenRe.FindStringSubmatch(s)
	if g == nil {
		return 0, false
	}
	if g[1] == "" {
		return 0, true
	}
	n, err := strconv.Atoi(g[2])
	if err != nil || n <= 0 {
		return 0, false
	}
	maxMinutes := MaxFilterDays * 24 * 60
	var minutes int
	switch g[3] {
	case "m":
		if n > maxMinutes {
			return 0, false
		}
		minutes = n
	case "h":
		if n > maxMinutes/60 {
			return 0, false
		}
		minutes = n * 60
	case "d":
		if n > MaxFilterDays {
			return 0, false
		}
		minutes = n * 60 * 24
	default:
		return 0, false
	}
	d := time.Duration(minutes) * time.Minute
	if g[1] == "-" {
		d = -d
	}
	return d, true
}

// ResolveNowToken resolves a "$now" / "$now±<n>(m|h|d)" token against now
// (defaulting to time.Now() when now is zero) and returns the resulting UTC
// instant. Returns ok=false if s is not a valid relative token.
func ResolveNowToken(s string, now time.Time) (time.Time, bool) {
	offset, ok := ParseNowToken(s)
	if !ok {
		return time.Time{}, false
	}
	if now.IsZero() {
		now = time.Now()
	}
	return now.UTC().Add(offset), true
}

// parseComparisonDate decodes a date/timestamp argument for GT/LT/GTE/LTE:
//   - "$now" / "$now-<n>(m|h|d)" / "$now+<n>(m|h|d)" → UTC time.Time
//   - "YYYY-MM-DD" (exact 10-char calendar date)      → string (civil date, no TZ shift)
//   - RFC3339 / RFC3339Nano timestamp                 → UTC time.Time
//
// Returns (nil, false) when arg is not a valid date, timestamp, or $now token.
func parseComparisonDate(arg string, now time.Time) (any, bool) {
	s := strings.TrimSpace(arg)
	if s == "" {
		return nil, false
	}
	if t, ok := ResolveNowToken(s, now); ok {
		return t, true
	}
	if len(s) == len(dateRangeLayout) {
		if _, err := time.Parse(dateRangeLayout, s); err == nil {
			return s, true
		}
	}
	if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
		return t.UTC(), true
	}
	return nil, false
}
