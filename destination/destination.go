package destination

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/asteby/metacore-kernel/money"
	"github.com/asteby/metacore-kernel/region"
)

// CurrentVersion is the schema version written by [New] and the only one
// [Destination.Validate] accepts.
const CurrentVersion = 1

// Typed validation errors; use errors.Is. Each is wrapped with the field and
// the offending value.
var (
	ErrVersion    = errors.New("destination: unsupported version")
	ErrIncomplete = errors.New("destination: required field missing")
	ErrCountry    = errors.New("destination: invalid country")
	ErrCurrency   = errors.New("destination: invalid currency")
	ErrLanguage   = errors.New("destination: invalid language")
	ErrTimeZone   = errors.New("destination: invalid time zone")
	ErrStorefront = errors.New("destination: invalid storefront")
	ErrLegalURL   = errors.New("destination: invalid legal url")
)

// Legal is the legal entity that issues the communication.
type Legal struct {
	Name       string `json:"name"`
	TaxID      string `json:"tax_id,omitempty"`
	TaxIDName  string `json:"tax_id_name,omitempty"`
	Address    string `json:"address,omitempty"`
	PrivacyURL string `json:"privacy_url,omitempty"`
	TermsURL   string `json:"terms_url,omitempty"`
}

// Storefront locates the customer-facing store of the destination.
type Storefront struct {
	Origin     string `json:"origin,omitempty"`      // https://shop.example
	PathPrefix string `json:"path_prefix,omitempty"` // /us
	RoutesLang string `json:"routes_lang,omitempty"` // language of the route names
}

// Contact is how the customer reaches the branch.
type Contact struct {
	Email    string `json:"email,omitempty"`
	Phone    string `json:"phone,omitempty"`
	WhatsApp string `json:"whatsapp,omitempty"`
}

// Fields is the plain, mutable input of [New] and the wire shape of a
// Destination. Its JSON is stable.
type Fields struct {
	Version         int        `json:"version"`
	OrgID           string     `json:"org_id"`
	BranchID        string     `json:"branch_id"`
	Country         string     `json:"country"`
	Currency        string     `json:"currency"`
	Language        string     `json:"language"`
	Languages       []string   `json:"languages"`
	SourceLanguage  string     `json:"source_language"`
	TimeZone        string     `json:"time_zone"`
	Legal           Legal      `json:"legal"`
	Storefront      Storefront `json:"storefront"`
	Contact         Contact    `json:"contact"`
	BrandRef        string     `json:"brand_ref,omitempty"`
	CapturedAt      time.Time  `json:"captured_at"`
	ProfileRevision int64      `json:"profile_revision"`
}

// Destination is an immutable, validated snapshot. Copy it into the order
// (Marshal it) when the operation is created and render every later
// communication from that copy, never from the live branch profile. The zero
// value is invalid.
type Destination struct {
	f Fields
}

func norm(f Fields) Fields {
	f.Country = strings.ToUpper(strings.TrimSpace(f.Country))
	f.Currency = strings.ToUpper(strings.TrimSpace(f.Currency))
	f.Language = region.NormalizeLanguage(f.Language)
	f.SourceLanguage = region.NormalizeLanguage(f.SourceLanguage)
	f.Storefront.RoutesLang = region.NormalizeLanguage(f.Storefront.RoutesLang)
	ls := make([]string, len(f.Languages))
	for i, l := range f.Languages {
		ls[i] = region.NormalizeLanguage(l)
	}
	f.Languages = ls
	f.CapturedAt = f.CapturedAt.UTC()
	return f
}

// New normalizes (upper-case country/currency, base lower-case languages, UTC
// capture time, Version 0 -> CurrentVersion), copies the slices and validates.
func New(f Fields) (Destination, error) {
	if f.Version == 0 {
		f.Version = CurrentVersion
	}
	d := Destination{f: norm(f)}
	if err := d.Validate(); err != nil {
		return Destination{}, err
	}
	return d, nil
}

// Validate fails closed. It checks: version; org/branch/legal name present;
// country in the region catalog; currency ISO 4217 (the country's allowed set
// is NOT enforced: a hook for currency exceptions, see docs/region.md);
// Languages non-empty, duplicate-free and allowed by the country
// (region.ResolveProfile); Language and SourceLanguage within Languages;
// TimeZone a loadable IANA name (NOT tied to the country: countries span
// several zones, so that consistency is the host's); legal privacy/terms URLs,
// when set, absolute http(s) without credentials like the origin; storefront origin an absolute http(s) URL,
// prefix starting with "/", routes language within Languages; capture time set.
func (d Destination) Validate() error {
	f := d.f
	if f.Version != CurrentVersion {
		return fmt.Errorf("%w: %d", ErrVersion, f.Version)
	}
	for _, r := range []struct{ name, v string }{{"org_id", f.OrgID}, {"branch_id", f.BranchID}, {"legal.name", f.Legal.Name}} {
		if strings.TrimSpace(r.v) == "" {
			return fmt.Errorf("%w: %s", ErrIncomplete, r.name)
		}
	}
	if f.CapturedAt.IsZero() {
		return fmt.Errorf("%w: captured_at", ErrIncomplete)
	}
	if _, ok := region.Lookup(f.Country); !ok || f.Country != strings.ToUpper(strings.TrimSpace(f.Country)) {
		return fmt.Errorf("%w: %q", ErrCountry, f.Country)
	}
	if spec, ok := money.ISO(f.Currency); !ok || spec.Code != f.Currency {
		return fmt.Errorf("%w: %q", ErrCurrency, f.Currency)
	}
	if len(f.Languages) == 0 {
		return fmt.Errorf("%w: languages empty", ErrLanguage)
	}
	for _, l := range f.Languages {
		if l == "" {
			return fmt.Errorf("%w: empty entry in languages", ErrLanguage)
		}
	}
	if _, err := region.ResolveProfile(f.Country, nil, f.Languages); err != nil {
		return fmt.Errorf("%w: %v", ErrLanguage, err)
	}
	if !has(f.Languages, f.Language) {
		return fmt.Errorf("%w: language %q not in %v", ErrLanguage, f.Language, f.Languages)
	}
	if !has(f.Languages, f.SourceLanguage) {
		return fmt.Errorf("%w: source_language %q not in %v", ErrLanguage, f.SourceLanguage, f.Languages)
	}
	if f.TimeZone == "" || strings.EqualFold(f.TimeZone, "local") {
		return fmt.Errorf("%w: %q", ErrTimeZone, f.TimeZone)
	}
	if _, err := time.LoadLocation(f.TimeZone); err != nil {
		return fmt.Errorf("%w: %q", ErrTimeZone, f.TimeZone)
	}
	if o := f.Storefront.Origin; o != "" && !absHTTP(o) {
		return fmt.Errorf("%w: origin %q", ErrStorefront, o)
	}
	for _, u := range []struct{ name, v string }{{"privacy_url", f.Legal.PrivacyURL}, {"terms_url", f.Legal.TermsURL}} {
		if u.v != "" && !absHTTP(u.v) {
			return fmt.Errorf("%w: %s %q", ErrLegalURL, u.name, u.v)
		}
	}
	if p := f.Storefront.PathPrefix; p != "" && !strings.HasPrefix(p, "/") {
		return fmt.Errorf("%w: path_prefix %q must start with /", ErrStorefront, p)
	}
	if r := f.Storefront.RoutesLang; r != "" && !has(f.Languages, r) {
		return fmt.Errorf("%w: routes_lang %q not in %v", ErrStorefront, r, f.Languages)
	}
	return nil
}

// absHTTP reports whether s is an absolute http(s) URL with a host and no
// credentials (rejects javascript:, data:, relative and userinfo URLs).
func absHTTP(s string) bool {
	u, err := url.Parse(s)
	return err == nil && (u.Scheme == "https" || u.Scheme == "http") && u.Host != "" && u.User == nil
}

func has(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

// Fields returns a deep copy of the snapshot data.
func (d Destination) Fields() Fields {
	f := d.f
	f.Languages = append([]string(nil), f.Languages...)
	return f
}

// Accessors for the fields every renderer needs (all return copies).
func (d Destination) Country() string        { return d.f.Country }
func (d Destination) Currency() string       { return d.f.Currency }
func (d Destination) Language() string       { return d.f.Language }
func (d Destination) SourceLanguage() string { return d.f.SourceLanguage }
func (d Destination) TimeZone() string       { return d.f.TimeZone }
func (d Destination) Languages() []string    { return append([]string(nil), d.f.Languages...) }
func (d Destination) Legal() Legal           { return d.f.Legal }
func (d Destination) Storefront() Storefront { return d.f.Storefront }
func (d Destination) Contact() Contact       { return d.f.Contact }

// MarshalJSON writes the stable wire shape. An invalid destination does not
// serialize.
func (d Destination) MarshalJSON() ([]byte, error) {
	if err := d.Validate(); err != nil {
		return nil, err
	}
	return json.Marshal(d.f)
}

// UnmarshalJSON reads the wire shape and validates it (fail closed: unknown
// version or invalid data is an error and leaves d untouched).
func (d *Destination) UnmarshalJSON(b []byte) error {
	var f Fields
	if err := json.Unmarshal(b, &f); err != nil {
		return err
	}
	nd := Destination{f: norm(f)}
	if err := nd.Validate(); err != nil {
		return err
	}
	*d = nd
	return nil
}

// PickLanguage chooses the language to communicate in. For each candidate in
// order it reduces the tag to its base language ("es-MX" -> "es", "pt_BR" ->
// "pt"; destinations store base languages only) and accepts it only if the
// destination allows it; when none matches it returns the destination's
// SourceLanguage. It never returns a language the
// destination does not allow and never a global default; for an invalid
// (zero) destination it returns "" and the caller must not send. Pass
// dest.Language() first to honor the language stored in the snapshot.
func PickLanguage(dest Destination, candidates ...string) string {
	if dest.Validate() != nil {
		return ""
	}
	for _, c := range candidates {
		if base := region.NormalizeLanguage(c); base != "" && has(dest.f.Languages, base) {
			return base
		}
	}
	return dest.f.SourceLanguage
}

// Locale returns the BCP 47 locale ("es-MX") renderers pass to the
// formatters: the language chosen by [PickLanguage] (lang is the candidate; an
// empty or disallowed one falls back as PickLanguage does) joined with the
// destination's country, so addons never build lang+"-"+country by hand
// (language alone renders MXN as "1.234,50 MXN" instead of "$1,234.50"). An
// invalid destination returns "".
func (d Destination) Locale(lang string) string {
	l := PickLanguage(d, lang)
	if l == "" {
		return ""
	}
	return l + "-" + d.f.Country
}

// FormatMoney renders amount in the destination's currency with [Destination.Locale]
// for lang. An invalid destination is an error.
func (d Destination) FormatMoney(amount money.Decimal, lang string) (string, error) {
	if err := d.Validate(); err != nil {
		return "", err
	}
	return FormatMoney(amount, d.f.Currency, d.Locale(lang))
}

// FormatTime renders t in the destination's time zone with [Destination.Locale]
// for lang. An invalid destination is an error.
func (d Destination) FormatTime(t time.Time, lang string) (string, error) {
	if err := d.Validate(); err != nil {
		return "", err
	}
	return FormatTime(t, d.f.TimeZone, d.Locale(lang))
}
