package validate

import (
	"fmt"
	"net/mail"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
)

func builtinEmail(value any) (string, map[string]any) {
	s := valueToString(value)
	if s == "" {
		return "", nil
	}
	addr, err := mail.ParseAddress(s)
	if err != nil || addr.Address != s {
		return CodeEmail, nil
	}
	return "", nil
}

func builtinUUID(value any) (string, map[string]any) {
	s := valueToString(value)
	if s == "" {
		return "", nil
	}
	if _, err := uuid.Parse(s); err != nil {
		return CodeUUID, nil
	}
	return "", nil
}

func builtinURL(value any) (string, map[string]any) {
	s := valueToString(value)
	if s == "" {
		return "", nil
	}
	u, err := url.ParseRequestURI(s)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return CodeURL, nil
	}
	return "", nil
}

func builtinNumeric(value any) (string, map[string]any) {
	if isNumeric(value) {
		return "", nil
	}
	return CodeNumeric, map[string]any{"expected": "number"}
}

func builtinInteger(value any) (string, map[string]any) {
	switch v := value.(type) {
	case int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64:
		return "", nil
	case float64:
		if v == float64(int64(v)) {
			return "", nil
		}
	case string:
		if _, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64); err == nil {
			return "", nil
		}
	}
	return CodeInteger, map[string]any{"expected": "integer"}
}

// nowFunc is the reference clock for time-dependent builtins (model_year,
// date.future, date.not_past). Tests may override it for determinism.
var nowFunc = time.Now

// modelYearFloor is the earliest year builtinModelYear accepts.
const modelYearFloor = 1900

// builtinModelYear checks a model / manufacturing year: an integer from 1900
// through next calendar year (a vehicle or product line can be sold as next
// year's model). A static max would go stale; this bound moves with the clock.
// Fails with min/max (kind=value) so the SDK reuses the bound messages.
func builtinModelYear(value any) (string, map[string]any) {
	if isEmpty(value) {
		return "", nil
	}
	if code, params := builtinInteger(value); code != "" {
		return code, params
	}
	f, _ := strconv.ParseFloat(strings.TrimSpace(valueToString(value)), 64)
	y := int64(f)
	if y < modelYearFloor {
		return CodeMin, map[string]any{"kind": KindValue, "min": modelYearFloor}
	}
	if next := int64(nowFunc().Year() + 1); y > next {
		return CodeMax, map[string]any{"kind": KindValue, "max": next}
	}
	return "", nil
}

const isoDateLayout = "2006-01-02"

// parseDateInput parses a calendar date ("YYYY-MM-DD") or RFC 3339 timestamp
// (including fractional seconds) or Go time.Time / *time.Time.
// Empty/nil/zero values report empty=true so optional fields are skipped.
func parseDateInput(value any) (t time.Time, dateOnly bool, empty bool, ok bool) {
	if value == nil {
		return time.Time{}, false, true, true
	}
	switch v := value.(type) {
	case time.Time:
		if v.IsZero() {
			return time.Time{}, false, true, true
		}
		return v.UTC(), false, false, true
	case *time.Time:
		if v == nil || v.IsZero() {
			return time.Time{}, false, true, true
		}
		return v.UTC(), false, false, true
	case string:
		s := strings.TrimSpace(v)
		if s == "" {
			return time.Time{}, false, true, true
		}
		if len(s) == len(isoDateLayout) {
			if parsed, err := time.Parse(isoDateLayout, s); err == nil {
				return parsed.UTC(), true, false, true
			}
			return time.Time{}, false, false, false
		}
		if parsed, err := time.Parse(time.RFC3339Nano, s); err == nil {
			return parsed.UTC(), false, false, true
		}
		return time.Time{}, false, false, false
	default:
		return time.Time{}, false, false, false
	}
}

// builtinDateISO checks that value is a valid ISO calendar date (YYYY-MM-DD) or
// RFC 3339 timestamp. Empty/nil values are skipped (pair with required when
// mandatory).
func builtinDateISO(value any) (string, map[string]any) {
	_, _, empty, ok := parseDateInput(value)
	if empty {
		return "", nil
	}
	if !ok {
		return CodeDate, map[string]any{"expected": "YYYY-MM-DD"}
	}
	return "", nil
}

// builtinDateNotPast checks that value is a valid ISO date or RFC 3339
// timestamp on or after today (UTC midnight: >= today). Today is accepted;
// yesterday and earlier fail with CodeDateNotPast. Empty/nil values are skipped.
func builtinDateNotPast(value any) (string, map[string]any) {
	t, _, empty, ok := parseDateInput(value)
	if empty {
		return "", nil
	}
	if !ok {
		return CodeDate, map[string]any{"expected": "YYYY-MM-DD"}
	}
	now := nowFunc().UTC()
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	if t.Before(today) {
		return CodeDateNotPast, map[string]any{"min": today.Format(isoDateLayout)}
	}
	return "", nil
}

// builtinDateFuture checks that value is a valid ISO date strictly after today
// (UTC) or a valid RFC 3339 timestamp strictly after now (UTC). Today (bare
// date) and past instants fail with CodeDateFuture. Empty/nil values are
// skipped.
func builtinDateFuture(value any) (string, map[string]any) {
	t, dateOnly, empty, ok := parseDateInput(value)
	if empty {
		return "", nil
	}
	if !ok {
		return CodeDate, map[string]any{"expected": "YYYY-MM-DD"}
	}
	now := nowFunc().UTC()
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	if dateOnly {
		if !t.After(today) {
			return CodeDateFuture, map[string]any{"min": today.AddDate(0, 0, 1).Format(isoDateLayout)}
		}
		return "", nil
	}
	if !t.After(now) {
		return CodeDateFuture, map[string]any{"min": now.Format(time.RFC3339)}
	}
	return "", nil
}

func isNumeric(raw any) bool {
	switch v := raw.(type) {
	case float64, float32, int, int8, int16, int32, int64,
		uint, uint8, uint16, uint32, uint64:
		return true
	case string:
		_, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
		return err == nil
	default:
		return false
	}
}

func valueToString(raw any) string {
	switch v := raw.(type) {
	case string:
		return strings.TrimSpace(v)
	case nil:
		return ""
	default:
		return strings.TrimSpace(fmt.Sprintf("%v", v))
	}
}
