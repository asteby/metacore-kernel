package region

import (
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/asteby/metacore-kernel/money"
)

var (
	// ErrUnknownCountry means the country code is not in the catalog.
	ErrUnknownCountry = errors.New("region: unknown country")
	// ErrCurrencyNotAllowed means an override currency is not allowed by the
	// country (or is not an ISO 4217 code).
	ErrCurrencyNotAllowed = errors.New("region: currency not allowed")
	// ErrLanguageNotAllowed means an override language is not allowed by the
	// country.
	ErrLanguageNotAllowed = errors.New("region: language not allowed")
	// ErrDuplicate means an override lists the same value twice.
	ErrDuplicate = errors.New("region: duplicate value")
)

// Country is one catalog entry. Currencies and Languages are the ALLOWED sets;
// the first element is the default (Languages[0] is the source language).
type Country struct {
	Code       string   `json:"code"`
	Name       string   `json:"name"`
	Flag       string   `json:"flag"`
	TaxIDName  string   `json:"tax_id_name"`
	Currencies []string `json:"currencies"`
	Languages  []string `json:"languages"`
}

var index = func() map[string]int {
	m := make(map[string]int, len(countries))
	for i, c := range countries {
		m[c.Code] = i
	}
	return m
}()

func clone(c Country) Country {
	c.Currencies = append([]string(nil), c.Currencies...)
	c.Languages = append([]string(nil), c.Languages...)
	return c
}

// Lookup returns the country for an ISO 3166-1 alpha-2 code (case and
// surrounding space insensitive). The result is a copy.
func Lookup(code string) (Country, bool) {
	i, ok := index[strings.ToUpper(strings.TrimSpace(code))]
	if !ok {
		return Country{}, false
	}
	return clone(countries[i]), true
}

// All returns a copy of the whole catalog sorted by code.
func All() []Country {
	out := make([]Country, len(countries))
	for i, c := range countries {
		out[i] = clone(c)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Code < out[j].Code })
	return out
}

// NormalizeLanguage reduces a BCP-47 / POSIX tag to its lowercase language
// subtag: "es-MX" -> "es", "pt_BR" -> "pt", " EN " -> "en". It returns "" for
// an empty tag or one whose first subtag is not 2 or 3 ASCII letters.
func NormalizeLanguage(tag string) string {
	t := strings.ToLower(strings.TrimSpace(tag))
	if i := strings.IndexAny(t, "-_"); i >= 0 {
		t = t[:i]
	}
	if len(t) < 2 || len(t) > 3 {
		return ""
	}
	for i := 0; i < len(t); i++ {
		if t[i] < 'a' || t[i] > 'z' {
			return ""
		}
	}
	return t
}

// Profile is the resolved currency and language set of a branch. Index 0 of
// each list is the default.
type Profile struct {
	Country    string   `json:"country"`
	Currencies []string `json:"currencies"`
	Languages  []string `json:"languages"`
}

// TranslationsEnabled reports whether the branch works in more than one
// language, i.e. whether translatable content needs per-language values.
func (p Profile) TranslationsEnabled() bool { return len(p.Languages) > 1 }

// DefaultCurrency is the first currency ("" for an empty profile).
func (p Profile) DefaultCurrency() string {
	if len(p.Currencies) == 0 {
		return ""
	}
	return p.Currencies[0]
}

// SourceLanguage is the first language, the one content is authored in ("" for
// an empty profile).
func (p Profile) SourceLanguage() string {
	if len(p.Languages) == 0 {
		return ""
	}
	return p.Languages[0]
}

// ResolveProfile builds the profile of a branch in country. A nil or empty
// override inherits the set of the country. A given override must be a
// duplicate-free subset of the allowed set (currencies are compared by
// upper-cased ISO code, languages through [NormalizeLanguage], so "es-MX"
// counts as "es") and its order is kept: element [0] becomes the default.
func ResolveProfile(country string, currencyOverrides, languageOverrides []string) (Profile, error) {
	c, ok := Lookup(country)
	if !ok {
		return Profile{}, fmt.Errorf("%w: %q", ErrUnknownCountry, country)
	}
	cur, err := narrow("currency", c.Currencies, currencyOverrides, func(s string) string { return strings.ToUpper(strings.TrimSpace(s)) }, ErrCurrencyNotAllowed, c.Code)
	if err != nil {
		return Profile{}, err
	}
	for _, code := range cur {
		if _, ok := money.ISO(code); !ok {
			return Profile{}, fmt.Errorf("%w: %q is not an ISO 4217 currency", ErrCurrencyNotAllowed, code)
		}
	}
	lang, err := narrow("language", c.Languages, languageOverrides, NormalizeLanguage, ErrLanguageNotAllowed, c.Code)
	if err != nil {
		return Profile{}, err
	}
	return Profile{Country: c.Code, Currencies: cur, Languages: lang}, nil
}

func narrow(field string, allowed, override []string, norm func(string) string, notAllowed error, country string) ([]string, error) {
	if len(override) == 0 {
		return append([]string(nil), allowed...), nil
	}
	set := make(map[string]bool, len(allowed))
	for _, a := range allowed {
		set[a] = true
	}
	seen := make(map[string]bool, len(override))
	out := make([]string, 0, len(override))
	for _, raw := range override {
		v := norm(raw)
		if !set[v] {
			return nil, fmt.Errorf("%w: %q in %s (allowed %v)", notAllowed, raw, country, allowed)
		}
		if seen[v] {
			return nil, fmt.Errorf("%w: %s %q in %s", ErrDuplicate, field, raw, country)
		}
		seen[v] = true
		out = append(out, v)
	}
	return out, nil
}
