package doctemplate

import (
	"encoding/json"
	"strconv"
	"strings"

	"github.com/asteby/metacore-kernel/destination"
	"github.com/asteby/metacore-kernel/money"
)

// resolveFmt handles {{fmt.money.<path>}}, {{fmt.date.<path>}} and
// {{fmt.datetime.<path>}}. A missing value is an empty string (a blank field
// is legitimate); a value that is present but cannot be formatted is a
// warning (lenient: empty) or an error (strict).
func (r *renderer) resolveFmt(key string, item map[string]any) string {
	rest := strings.TrimPrefix(key, "fmt.")
	kind, path, ok := strings.Cut(rest, ".")
	if !ok || path == "" {
		r.warn(CodeUnknownVariable, "%q", key)
		return ""
	}
	v, found := r.lookup(path, item)
	if !found || v == nil {
		return ""
	}
	if s, isStr := v.(string); isStr && strings.TrimSpace(s) == "" {
		return ""
	}
	switch kind {
	case "money":
		return r.formatMoney(path, v)
	case "date", "datetime":
		return r.formatDate(kind, path, v)
	}
	r.warn(CodeUnknownVariable, "%q", key)
	return ""
}

// formatMoney writes an amount in the DOCUMENT currency (Context.CurrencyCode,
// else Record["currency_code"]) with the locale's separators and the
// currency's own decimals. Nothing is converted. A value that carries its own
// currency, {"amount": "..", "currency_code": ".."}, is written in it.
func (r *renderer) formatMoney(path string, v any) string {
	currency := strings.ToUpper(strings.TrimSpace(r.ctx.CurrencyCode))
	if currency == "" {
		if c, ok := r.ctx.Record["currency_code"].(string); ok {
			currency = strings.ToUpper(strings.TrimSpace(c))
		}
	}
	if m, ok := v.(map[string]any); ok {
		if c, ok := m["currency_code"].(string); ok && strings.TrimSpace(c) != "" {
			currency = strings.ToUpper(strings.TrimSpace(c))
		}
		v = m["amount"]
	}
	amount, err := toDecimal(v)
	if err != nil {
		r.warn(CodeFormat, "%s is not an amount", path)
		return ""
	}
	if currency == "" {
		r.warn(CodeFormat, "%s: the document has no currency_code", path)
		return ""
	}
	out, err := destination.FormatMoney(amount, currency, r.fmtLocale)
	if err != nil {
		r.warn(CodeFormat, "%s: %v", path, err)
		return ""
	}
	return escapeString(out)
}

// formatDate writes a date (or date and time) in the document time zone. A
// bare calendar date ("2026-03-14") is a day, not an instant: it is shown as
// is and never shifted by the zone.
func (r *renderer) formatDate(kind, path string, v any) string {
	t, dateOnly, ok := timeOf(v)
	if !ok {
		r.warn(CodeFormat, "%s is not a date", path)
		return ""
	}
	tz := r.tz
	if dateOnly {
		tz = "UTC"
	}
	var (
		out string
		err error
	)
	if kind == "date" || dateOnly {
		out, err = destination.FormatDate(t, tz, r.fmtLocale)
	} else {
		out, err = destination.FormatTime(t, tz, r.fmtLocale)
	}
	if err != nil {
		// A bad zone is a configuration error, not a data blemish: it fails the
		// render in both modes.
		if r.err == nil {
			r.err = newErr(CodeTimeZone, "%q: %v", r.tz, err)
		}
		return ""
	}
	return escapeString(out)
}

// toDecimal reads an amount from the shapes a record carries: a JSON number,
// a Go number, a decimal string ("1234.50"; no thousands separators) or a
// json.Number. Floats go through their shortest decimal representation, so
// 0.1 is 0.1 and not 0.1000000000000000055.
func toDecimal(v any) (money.Decimal, error) {
	switch x := v.(type) {
	case float64:
		return money.ParseDecimal(strconv.FormatFloat(x, 'f', -1, 64))
	case float32:
		return money.ParseDecimal(strconv.FormatFloat(float64(x), 'f', -1, 32))
	case int:
		return money.ParseDecimal(strconv.Itoa(x))
	case int64:
		return money.ParseDecimal(strconv.FormatInt(x, 10))
	case json.Number:
		return money.ParseDecimal(x.String())
	case string:
		return money.ParseDecimal(strings.TrimSpace(x))
	}
	return money.Decimal{}, ErrFormat
}
