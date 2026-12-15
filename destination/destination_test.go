package destination

import (
	"encoding/json"
	"errors"
	"testing"
	"time"
	_ "time/tzdata" // zones must resolve on hosts without a system tz database (Windows)

	"github.com/asteby/metacore-kernel/money"
)

func fields(mut func(*Fields)) Fields {
	f := Fields{
		OrgID: "org1", BranchID: "br-us", Country: "US", Currency: "USD",
		Language: "en", Languages: []string{"en", "es"}, SourceLanguage: "en",
		TimeZone:   "America/New_York",
		Legal:      Legal{Name: "Acme US LLC", TaxID: "12-3456789", TaxIDName: "EIN"},
		Storefront: Storefront{Origin: "https://shop.example", PathPrefix: "/us", RoutesLang: "en"},
		Contact:    Contact{Email: "help@acme.example"},
		CapturedAt: time.Date(2026, 1, 1, 3, 0, 0, 0, time.UTC), ProfileRevision: 7,
	}
	if mut != nil {
		mut(&f)
	}
	return f
}

func asMX(f *Fields) {
	f.Country, f.Currency, f.Language, f.Languages, f.SourceLanguage = "MX", "MXN", "es", []string{"es"}, "es"
	f.TimeZone = "America/Mexico_City"
	f.Storefront.RoutesLang = "es"
}

func TestNewAndValidate(t *testing.T) {
	tests := []struct {
		name string
		mut  func(*Fields)
		want error
	}{
		{"ok", nil, nil},
		{"normalizes tags", func(f *Fields) {
			f.Country = " us "
			f.Currency = "usd"
			f.Language = "EN_us"
			f.Languages = []string{"en-US", "es_MX"}
		}, nil},
		{"mx es only", asMX, nil},
		{"bad version", func(f *Fields) { f.Version = 9 }, ErrVersion},
		{"no org", func(f *Fields) { f.OrgID = "" }, ErrIncomplete},
		{"no branch", func(f *Fields) { f.BranchID = " " }, ErrIncomplete},
		{"no legal name", func(f *Fields) { f.Legal.Name = "" }, ErrIncomplete},
		{"no captured", func(f *Fields) { f.CapturedAt = time.Time{} }, ErrIncomplete},
		{"unknown country", func(f *Fields) { f.Country = "ZZ" }, ErrCountry},
		{"unknown currency", func(f *Fields) { f.Currency = "XXX1" }, ErrCurrency},
		{"empty languages", func(f *Fields) { f.Languages = nil }, ErrLanguage},
		{"language not allowed by country", func(f *Fields) { f.Languages = []string{"en", "fr"} }, ErrLanguage},
		{"duplicate language", func(f *Fields) { f.Languages = []string{"en", "en-US"} }, ErrLanguage},
		{"chosen not in languages", func(f *Fields) { f.Languages = []string{"es"}; f.SourceLanguage = "es" }, ErrLanguage},
		{"source not in languages", func(f *Fields) { f.Languages = []string{"en"}; f.SourceLanguage = "es" }, ErrLanguage},
		{"garbage language", func(f *Fields) { f.Language = "!!" }, ErrLanguage},
		{"bad tz", func(f *Fields) { f.TimeZone = "Mars/Base" }, ErrTimeZone},
		{"empty tz", func(f *Fields) { f.TimeZone = "" }, ErrTimeZone},
		{"local tz", func(f *Fields) { f.TimeZone = "Local" }, ErrTimeZone},
		{"bad origin", func(f *Fields) { f.Storefront.Origin = "shop.example" }, ErrStorefront},
		{"origin with creds", func(f *Fields) { f.Storefront.Origin = "https://u:p@shop.example" }, ErrStorefront},
		{"ok legal urls", func(f *Fields) {
			f.Legal.PrivacyURL = "https://acme.example/privacy"
			f.Legal.TermsURL = "http://acme.example/terms"
		}, nil},
		{"javascript privacy url", func(f *Fields) { f.Legal.PrivacyURL = "javascript:alert(1)" }, ErrLegalURL},
		{"relative terms url", func(f *Fields) { f.Legal.TermsURL = "/terms" }, ErrLegalURL},
		{"terms url with creds", func(f *Fields) { f.Legal.TermsURL = "https://u:p@acme.example/t" }, ErrLegalURL},
		{"bad prefix", func(f *Fields) { f.Storefront.PathPrefix = "us" }, ErrStorefront},
		{"routes lang not allowed", func(f *Fields) { f.Storefront.RoutesLang = "fr" }, ErrStorefront},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			d, err := New(fields(tc.mut))
			if tc.want == nil {
				if err != nil {
					t.Fatalf("unexpected: %v", err)
				}
				if d.Country() != "US" && d.Country() != "MX" || d.Fields().Version != CurrentVersion {
					t.Fatalf("not normalized: %+v", d.Fields())
				}
				return
			}
			if !errors.Is(err, tc.want) {
				t.Fatalf("got %v want %v", err, tc.want)
			}
		})
	}
}

func TestZeroInvalid(t *testing.T) {
	var d Destination
	if d.Validate() == nil {
		t.Fatal("zero destination must be invalid")
	}
	if _, err := json.Marshal(d); err == nil {
		t.Fatal("zero destination must not serialize")
	}
	if PickLanguage(d, "en") != "" {
		t.Fatal("zero destination must pick nothing")
	}
}

func TestImmutable(t *testing.T) {
	in := fields(nil)
	d, _ := New(in)
	in.Languages[0] = "xx"
	in.Country = "MX"
	d.Languages()[0] = "zz"
	f := d.Fields()
	f.Languages[1] = "qq"
	if got := d.Languages(); got[0] != "en" || got[1] != "es" || d.Country() != "US" {
		t.Fatalf("destination mutated: %v %s", got, d.Country())
	}
}

func TestJSONRoundTrip(t *testing.T) {
	d, err := New(fields(nil))
	if err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	const want = `{"version":1,"org_id":"org1","branch_id":"br-us","country":"US","currency":"USD","language":"en","languages":["en","es"],"source_language":"en","time_zone":"America/New_York","legal":{"name":"Acme US LLC","tax_id":"12-3456789","tax_id_name":"EIN"},"storefront":{"origin":"https://shop.example","path_prefix":"/us","routes_lang":"en"},"contact":{"email":"help@acme.example"},"captured_at":"2026-01-01T03:00:00Z","profile_revision":7}`
	if string(b) != want {
		t.Fatalf("wire changed:\n got %s\nwant %s", b, want)
	}
	var back Destination
	if err := json.Unmarshal(b, &back); err != nil {
		t.Fatal(err)
	}
	if !back.Fields().CapturedAt.Equal(d.Fields().CapturedAt) || back.Language() != "en" {
		t.Fatalf("round trip: %+v", back.Fields())
	}
	for _, bad := range []string{`{"version":2}`, `{}`, `{"version":1,"country":"ZZ"}`, `nope`} {
		var x Destination
		if json.Unmarshal([]byte(bad), &x) == nil {
			t.Errorf("accepted %s", bad)
		}
		if x.Validate() == nil {
			t.Errorf("left %s valid", bad)
		}
	}
}

func TestPickLanguage(t *testing.T) {
	us, _ := New(fields(nil)) // en, es allowed; source en
	mx, _ := New(fields(asMX))
	usEs, _ := New(fields(func(f *Fields) { f.Language = "es" }))
	tests := []struct {
		name string
		d    Destination
		in   []string
		want string
	}{
		{"exact base", us, []string{"es"}, "es"},
		{"region tag to base", us, []string{"es-MX"}, "es"},
		{"underscore tag", us, []string{"es_US"}, "es"},
		{"first allowed wins", us, []string{"fr", "es-419", "en"}, "es"},
		{"not allowed -> source", us, []string{"fr", "de-DE"}, "en"},
		{"no candidates -> source", us, nil, "en"},
		{"garbage -> source", us, []string{"", "!!", "  "}, "en"},
		{"mx never english", mx, []string{"en-US", "en"}, "es"},
		{"snapshot language first", usEs, []string{usEs.Language(), "en"}, "es"},
		{"case", us, []string{"ES-mx"}, "es"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := PickLanguage(tc.d, tc.in...); got != tc.want {
				t.Fatalf("got %q want %q", got, tc.want)
			}
		})
	}
}

func TestFormatMoney(t *testing.T) {
	const n = " "
	tests := []struct {
		name, amount, cur, loc, want string
	}{
		{"en-US USD", "1234.5", "USD", "en-US", "$1,234.50"},
		{"es-MX MXN", "1234.5", "MXN", "es-MX", "$1,234.50"},
		{"es-MX USD not dollar sign", "1234.5", "USD", "es-MX", "USD" + n + "1,234.50"},
		{"en-US MXN not dollar sign", "1234.5", "MXN", "en-US", "MXN" + n + "1,234.50"},
		{"es-US USD (US with es)", "1234.5", "USD", "es-US", "$1,234.50"},
		{"es-US underscore", "1234.5", "USD", "es_US", "$1,234.50"},
		{"es-ES EUR", "1234.5", "EUR", "es-ES", "1.234,50" + n + "€"},
		{"en-US EUR", "1234.5", "EUR", "en-US", "€1,234.50"},
		{"de EUR", "1234567.891", "EUR", "de", "1.234.567,89" + n + "€"},
		{"JPY zero decimals", "1234.5", "JPY", "ja-JP", "¥1,235"},
		{"JPY in en-US uses code", "1234.4", "JPY", "en-US", "JPY" + n + "1,234"},
		{"KWD three decimals", "1234.5678", "KWD", "en-US", "KWD" + n + "1,234.568"},
		{"KWD es-MX", "5", "KWD", "es-MX", "KWD" + n + "5.000"},
		{"negative", "-1234.5", "USD", "en-US", "-$1,234.50"},
		{"no country uses code", "999", "USD", "en", "USD" + n + "999.00"},
		{"zero", "0", "MXN", "es-MX", "$0.00"},
		{"unknown locale falls back to en", "1234.5", "USD", "xx-US", "$1,234.50"},
		{"empty locale", "1234.5", "EUR", "", "€1,234.50"},
		{"lower currency and rounding", "1.005", "usd", "en-US", "$1.01"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := FormatMoney(money.MustDecimal(tc.amount), tc.cur, tc.loc)
			if err != nil {
				t.Fatal(err)
			}
			if got != tc.want {
				t.Fatalf("got %q want %q", got, tc.want)
			}
		})
	}
	if _, err := FormatMoney(money.MustDecimal("1"), "ZZZ", "en"); !errors.Is(err, ErrCurrency) {
		t.Fatalf("unknown currency: %v", err)
	}
}

func TestFormatTime(t *testing.T) {
	utc := time.Date(2026, 1, 1, 3, 0, 0, 0, time.UTC) // Dec 31 in the Americas
	tests := []struct{ name, tz, loc, want string }{
		{"mx es date changes", "America/Mexico_City", "es-MX", "31 de diciembre de 2025, 21:00 CST"},
		{"mx en", "America/Mexico_City", "en-US", "December 31, 2025, 9:00 PM CST"},
		{"us east es-US", "America/New_York", "es_US", "31 de diciembre de 2025, 22:00 EST"},
		{"tokyo same utc day", "Asia/Tokyo", "en", "January 1, 2026, 12:00 PM JST"},
		{"unknown locale -> en", "UTC", "xx", "January 1, 2026, 3:00 AM UTC"},
		{"pt", "Europe/Lisbon", "pt-PT", "1 de janeiro de 2026, 03:00 WET"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := FormatTime(utc, tc.tz, tc.loc)
			if err != nil {
				t.Fatal(err)
			}
			if got != tc.want {
				t.Fatalf("got %q want %q", got, tc.want)
			}
		})
	}
	for _, tz := range []string{"", "Local", "Mars/Base"} {
		if _, err := FormatTime(utc, tz, "en"); !errors.Is(err, ErrTimeZone) {
			t.Errorf("tz %q: %v", tz, err)
		}
	}
}

func TestLocaleAndMethods(t *testing.T) {
	mx, _ := New(fields(asMX))
	us, _ := New(fields(nil)) // en, es allowed
	amt := money.MustDecimal("1234.5")
	tests := []struct {
		name  string
		d     Destination
		lang  string
		loc   string
		money string
	}{
		{"es+MX", mx, "es", "es-MX", "$1,234.50"},
		{"en+US", us, "en", "en-US", "$1,234.50"},
		{"es+US", us, "es", "es-US", "$1,234.50"},
		{"disallowed falls to source", us, "fr", "en-US", "$1,234.50"},
		{"mx never english", mx, "en", "es-MX", "$1,234.50"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.d.Locale(tc.lang); got != tc.loc {
				t.Fatalf("locale %q want %q", got, tc.loc)
			}
			got, err := tc.d.FormatMoney(amt, tc.lang)
			if err != nil || got != tc.money {
				t.Fatalf("money %q %v want %q", got, err, tc.money)
			}
			if _, err := tc.d.FormatTime(time.Now(), tc.lang); err != nil {
				t.Fatal(err)
			}
		})
	}
	if got, _ := us.FormatTime(time.Date(2026, 1, 1, 3, 0, 0, 0, time.UTC), "en"); got == "" {
		t.Fatal("empty time")
	}
	var zero Destination
	if zero.Locale("es") != "" {
		t.Fatal("zero destination has a locale")
	}
	if _, err := zero.FormatMoney(amt, "es"); err == nil {
		t.Fatal("zero destination formatted money")
	}
	if _, err := zero.FormatTime(time.Now(), "es"); err == nil {
		t.Fatal("zero destination formatted time")
	}
}

// order mimics a host record: the snapshot is a *Destination with omitempty.
type order struct {
	ID          string       `json:"id"`
	Destination *Destination `json:"destination,omitempty"`
}

func TestHostEmbedsPointerOmitempty(t *testing.T) {
	// Legacy order without snapshot: serializes, nil means skipped:
	// destination_unresolved.
	b, err := json.Marshal(order{ID: "legacy"})
	if err != nil || string(b) != `{"id":"legacy"}` {
		t.Fatalf("legacy marshal: %s %v", b, err)
	}
	var o order
	for _, in := range []string{`{"id":"legacy"}`, `{"id":"legacy","destination":null}`} {
		o = order{}
		if err := json.Unmarshal([]byte(in), &o); err != nil || o.Destination != nil {
			t.Fatalf("legacy %s: %v %v", in, o.Destination, err)
		}
	}
	// With snapshot: round-trips.
	d, _ := New(fields(nil))
	b, err = json.Marshal(order{ID: "o1", Destination: &d})
	if err != nil {
		t.Fatal(err)
	}
	o = order{}
	if err := json.Unmarshal(b, &o); err != nil || o.Destination == nil || o.Destination.Country() != "US" {
		t.Fatalf("round trip: %v %v", o.Destination, err)
	}
	// A value field would not survive the zero value.
	if _, err := json.Marshal(struct{ D Destination }{}); err == nil {
		t.Fatal("zero Destination value serialized")
	}
}

func TestFormatDate(t *testing.T) {
	at := time.Date(2026, 1, 1, 3, 30, 0, 0, time.UTC) // still Dec 31 in Mexico City
	cases := []struct{ tz, locale, want string }{
		{"America/Mexico_City", "es-MX", "31 de diciembre de 2025"},
		{"America/New_York", "en-US", "December 31, 2025"},
		{"UTC", "pt-BR", "1 de janeiro de 2026"},
		{"UTC", "xx-YY", "January 1, 2026"}, // unknown locale falls back to en
	}
	for _, c := range cases {
		got, err := FormatDate(at, c.tz, c.locale)
		if err != nil || got != c.want {
			t.Errorf("%s %s: got %q, %v want %q", c.tz, c.locale, got, err, c.want)
		}
	}
	for _, tz := range []string{"", "local", "Mars/Olympus"} {
		if _, err := FormatDate(at, tz, "en"); !errors.Is(err, ErrTimeZone) {
			t.Errorf("tz %q: got %v", tz, err)
		}
	}
}
