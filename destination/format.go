package destination

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/asteby/metacore-kernel/money"
	"github.com/asteby/metacore-kernel/region"
)

const nbsp = "\u00a0"

// numStyle is how a locale writes numbers and where it puts the currency.
type numStyle struct {
	dec, group  string
	symbolAfter bool   // "1.234,56 €" instead of "€1,234.56"
	space       string // between number and symbol
}

type timeStyle struct {
	months [12]string
	layout func(t time.Time, months [12]string) string
	// date is the layout without the time of day (FormatDate).
	date func(t time.Time, months [12]string) string
}

// localesJSON holds the locale tables, kept apart from the code like the other
// kernel data files (region/countries.json, errcodes/locales). Supporting a
// locale is a data change: add a row to locales.json.
//
//go:embed locales.json
var localesJSON []byte

// numStyles is keyed by full lower-case tag or base language. Lookup order:
// full tag, base, then "en" (documented fallback).
var numStyles map[string]numStyle

// sharedSymbols are unambiguous in any locale.
var sharedSymbols map[string]string

// localSymbols are shown only when the locale's country uses that currency
// as its default, so "$" is never assumed. Any other currency is written with
// its ISO code.
var localSymbols map[string]string

var timeStyles map[string]timeStyle

type timeLayout struct{ full, date func(t time.Time, m [12]string) string }

var timeLayouts = map[string]timeLayout{
	"mdy": {
		full: func(t time.Time, m [12]string) string {
			return fmt.Sprintf("%s %d, %d, %s", m[t.Month()-1], t.Day(), t.Year(), t.Format("3:04 PM MST"))
		},
		date: func(t time.Time, m [12]string) string {
			return fmt.Sprintf("%s %d, %d", m[t.Month()-1], t.Day(), t.Year())
		},
	},
	"dmy": {full: dayMonthYear, date: dayMonthYearDate},
}

func init() { mustLoadLocales(localesJSON) }

// mustLoadLocales parses the embedded tables and panics on any malformed or
// incomplete entry, so a bad locales.json fails at startup, not at format time.
func mustLoadLocales(data []byte) {
	var raw struct {
		NumStyles map[string]struct {
			Dec         string `json:"dec"`
			Group       string `json:"group"`
			SymbolAfter bool   `json:"symbolAfter"`
			Space       string `json:"space"`
		} `json:"numStyles"`
		SharedSymbols map[string]string `json:"sharedSymbols"`
		LocalSymbols  map[string]string `json:"localSymbols"`
		TimeStyles    map[string]struct {
			Layout string   `json:"layout"`
			Months []string `json:"months"`
		} `json:"timeStyles"`
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&raw); err != nil {
		panic(fmt.Sprintf("destination: locales.json: %v", err))
	}
	numStyles = make(map[string]numStyle, len(raw.NumStyles))
	for k, v := range raw.NumStyles {
		if v.Dec == "" || v.Group == "" {
			panic(fmt.Sprintf("destination: locales.json: numStyles[%q] needs dec and group", k))
		}
		sp := v.Space
		if sp == "nbsp" {
			sp = nbsp
		}
		numStyles[k] = numStyle{dec: v.Dec, group: v.Group, symbolAfter: v.SymbolAfter, space: sp}
	}
	if _, ok := numStyles["en"]; !ok {
		panic(`destination: locales.json: numStyles needs the "en" fallback`)
	}
	sharedSymbols, localSymbols = raw.SharedSymbols, raw.LocalSymbols
	timeStyles = make(map[string]timeStyle, len(raw.TimeStyles))
	for k, v := range raw.TimeStyles {
		lay, ok := timeLayouts[v.Layout]
		if !ok || len(v.Months) != 12 {
			panic(fmt.Sprintf("destination: locales.json: timeStyles[%q] needs a known layout and 12 months", k))
		}
		var m [12]string
		copy(m[:], v.Months)
		timeStyles[k] = timeStyle{months: m, layout: lay.full, date: lay.date}
	}
	if _, ok := timeStyles["en"]; !ok {
		panic(`destination: locales.json: timeStyles needs the "en" fallback`)
	}
}

// splitLocale returns the lower-case full tag ("es-mx"), the base language
// ("es") and the upper-case country subtag ("MX", "" if none).
func splitLocale(locale string) (full, base, country string) {
	t := strings.ToLower(strings.ReplaceAll(strings.TrimSpace(locale), "_", "-"))
	base = region.NormalizeLanguage(t)
	if parts := strings.Split(t, "-"); len(parts) > 1 {
		for _, p := range parts[1:] {
			if len(p) == 2 {
				country = strings.ToUpper(p)
				break
			}
		}
	}
	full = base
	if country != "" {
		full = base + "-" + strings.ToLower(country)
	}
	return
}

func styleFor(full, base string) numStyle {
	if s, ok := numStyles[full]; ok {
		return s
	}
	if s, ok := numStyles[base]; ok {
		return s
	}
	return numStyles["en"]
}

func symbolFor(currency, country string) string {
	if s, ok := sharedSymbols[currency]; ok {
		return s
	}
	if c, ok := region.Lookup(country); ok && len(c.Currencies) > 0 && c.Currencies[0] == currency {
		if s, ok := localSymbols[currency]; ok {
			return s
		}
	}
	return currency
}

// FormatMoney renders amount in currency for locale ("es-MX", "en_US", "es").
// The amount is rounded half away from zero to the ISO 4217 minor units of
// the currency (JPY 0, USD 2, KWD 3). The symbol is the currency's own only
// in the locale of its home country (or when unambiguous: EUR, GBP);
// otherwise the ISO code is used, separated by a no-break space. An unknown
// locale falls back to "en" separators; an unknown currency is an error
// (fail closed).
func FormatMoney(amount money.Decimal, currency, locale string) (string, error) {
	code := strings.ToUpper(strings.TrimSpace(currency))
	spec, ok := money.ISO(code)
	if !ok {
		return "", fmt.Errorf("%w: %q", ErrCurrency, currency)
	}
	r, err := amount.Round(int32(spec.MinorUnits), money.HalfAwayFromZero)
	if err != nil {
		return "", err
	}
	full, base, country := splitLocale(locale)
	st := styleFor(full, base)
	neg := r.Sign() < 0
	digits := strings.TrimPrefix(r.String(), "-")
	intPart, frac, _ := strings.Cut(digits, ".")
	var b strings.Builder
	for i, c := range intPart {
		if i > 0 && (len(intPart)-i)%3 == 0 {
			b.WriteString(st.group)
		}
		b.WriteRune(c)
	}
	num := b.String()
	if frac != "" {
		num += st.dec + frac
	}
	sym := symbolFor(code, country)
	space := st.space
	if sym == code {
		space = nbsp
	}
	if st.symbolAfter {
		num = num + space + sym
	} else {
		num = sym + space + num
	}
	if neg {
		num = "-" + num
	}
	return num, nil
}

func dayMonthYear(t time.Time, m [12]string) string {
	return fmt.Sprintf("%d de %s de %d, %s", t.Day(), m[t.Month()-1], t.Year(), t.Format("15:04 MST"))
}

// FormatTime renders t in the IANA zone tz using the locale's long date and
// time ("en-US": "January 2, 2026, 3:04 PM CST"; "es-MX": "2 de enero de
// 2026, 15:04 CST"). The zone decides the calendar day: 2026-01-01T03:00Z in
// America/Mexico_City is December 31. Unknown locales fall back to "en"; an
// invalid zone is an error (never the server's local zone).
func FormatTime(t time.Time, tz, locale string) (string, error) {
	if tz == "" || strings.EqualFold(tz, "local") {
		return "", fmt.Errorf("%w: %q", ErrTimeZone, tz)
	}
	loc, err := time.LoadLocation(tz)
	if err != nil {
		return "", fmt.Errorf("%w: %q", ErrTimeZone, tz)
	}
	_, base, _ := splitLocale(locale)
	st, ok := timeStyles[base]
	if !ok {
		st = timeStyles["en"]
	}
	return st.layout(t.In(loc), st.months), nil
}

func dayMonthYearDate(t time.Time, m [12]string) string {
	return fmt.Sprintf("%d de %s de %d", t.Day(), m[t.Month()-1], t.Year())
}

// FormatDate renders the calendar day of t in the IANA zone tz, without the
// time of day, with the locale's long date ("en-US": "January 2, 2026";
// "es-MX": "2 de enero de 2026"). Same zone, locale and fallback rules as
// [FormatTime]: the zone decides the calendar day, unknown locales fall back
// to "en", an invalid zone is an error.
func FormatDate(t time.Time, tz, locale string) (string, error) {
	if tz == "" || strings.EqualFold(tz, "local") {
		return "", fmt.Errorf("%w: %q", ErrTimeZone, tz)
	}
	loc, err := time.LoadLocation(tz)
	if err != nil {
		return "", fmt.Errorf("%w: %q", ErrTimeZone, tz)
	}
	_, base, _ := splitLocale(locale)
	st, ok := timeStyles[base]
	if !ok {
		st = timeStyles["en"]
	}
	return st.date(t.In(loc), st.months), nil
}
