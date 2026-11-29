package region

import (
	"errors"
	"reflect"
	"sort"
	"testing"

	"github.com/asteby/metacore-kernel/money"
)

func TestResolveProfile(t *testing.T) {
	tests := []struct {
		name     string
		country  string
		cur, lan []string
		want     Profile
		err      error
		trans    bool
	}{
		{"MX inherits", "MX", nil, nil, Profile{"MX", []string{"MXN"}, []string{"es"}}, nil, false},
		{"empty slices inherit", "MX", []string{}, []string{}, Profile{"MX", []string{"MXN"}, []string{"es"}}, nil, false},
		{"US inherits", "US", nil, nil, Profile{"US", []string{"USD"}, []string{"en", "es"}}, nil, true},
		{"US narrowed to en", "US", nil, []string{"en"}, Profile{"US", []string{"USD"}, []string{"en"}}, nil, false},
		{"US reordered", "US", nil, []string{"es", "en"}, Profile{"US", []string{"USD"}, []string{"es", "en"}}, nil, true},
		{"lowercase country", "mx", nil, nil, Profile{"MX", []string{"MXN"}, []string{"es"}}, nil, false},
		{"spaced country", " ca ", nil, nil, Profile{"CA", []string{"CAD"}, []string{"en", "fr"}}, nil, true},
		{"locale tags normalized", "US", []string{"usd"}, []string{"es-MX", "EN_us"}, Profile{"US", []string{"USD"}, []string{"es", "en"}}, nil, true},
		{"ES four languages", "ES", nil, nil, Profile{"ES", []string{"EUR"}, []string{"es", "ca", "eu", "gl"}}, nil, true},
		{"language not allowed", "MX", nil, []string{"en"}, Profile{}, ErrLanguageNotAllowed, false},
		{"currency not allowed", "MX", []string{"USD"}, nil, Profile{}, ErrCurrencyNotAllowed, false},
		{"currency not ISO", "MX", []string{"ZZZ"}, nil, Profile{}, ErrCurrencyNotAllowed, false},
		{"duplicate language", "US", nil, []string{"en", "en"}, Profile{}, ErrDuplicate, false},
		{"duplicate via tag", "US", nil, []string{"es", "es-MX"}, Profile{}, ErrDuplicate, false},
		{"duplicate currency", "US", []string{"USD", "usd"}, nil, Profile{}, ErrDuplicate, false},
		{"unknown country", "XX", nil, nil, Profile{}, ErrUnknownCountry, false},
		{"empty country", "", nil, nil, Profile{}, ErrUnknownCountry, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ResolveProfile(tc.country, tc.cur, tc.lan)
			if tc.err != nil {
				if !errors.Is(err, tc.err) {
					t.Fatalf("err = %v, want %v", err, tc.err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("got %+v, want %+v", got, tc.want)
			}
			if got.TranslationsEnabled() != tc.trans {
				t.Fatalf("TranslationsEnabled = %v", got.TranslationsEnabled())
			}
		})
	}
}

func TestProfileAccessors(t *testing.T) {
	p, _ := ResolveProfile("US", nil, []string{"es", "en"})
	if p.DefaultCurrency() != "USD" || p.SourceLanguage() != "es" {
		t.Fatalf("%+v", p)
	}
	var z Profile
	if z.DefaultCurrency() != "" || z.SourceLanguage() != "" || z.TranslationsEnabled() {
		t.Fatal("zero profile must be empty")
	}
}

func TestResolveDoesNotAliasCatalog(t *testing.T) {
	p, _ := ResolveProfile("US", nil, nil)
	p.Languages[0] = "zz"
	c, _ := Lookup("US")
	c.Currencies[0] = "ZZZ"
	again, _ := Lookup("US")
	if again.Languages[0] != "en" || again.Currencies[0] != "USD" {
		t.Fatal("catalog mutated through a returned value")
	}
}

func TestLookup(t *testing.T) {
	for _, code := range []string{"MX", "mx", " Mx "} {
		c, ok := Lookup(code)
		if !ok || c.Code != "MX" || c.TaxIDName != "RFC" {
			t.Fatalf("Lookup(%q) = %+v, %v", code, c, ok)
		}
	}
	if _, ok := Lookup("ZZ"); ok {
		t.Fatal("ZZ must be unknown")
	}
}

func TestNormalizeLanguage(t *testing.T) {
	for in, want := range map[string]string{
		"es-MX": "es", "pt_BR": "pt", " EN ": "en", "zh-Hant-TW": "zh", "fil": "fil",
		"": "", "e": "", "english": "", "1x": "", "-": "",
	} {
		if got := NormalizeLanguage(in); got != want {
			t.Errorf("NormalizeLanguage(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestCatalogIntegrity(t *testing.T) {
	all := All()
	if len(all) < 130 {
		t.Fatalf("catalog has %d countries", len(all))
	}
	if !sort.SliceIsSorted(all, func(i, j int) bool { return all[i].Code < all[j].Code }) {
		t.Fatal("All is not sorted")
	}
	seen := map[string]bool{}
	for _, c := range all {
		if len(c.Code) != 2 || c.Name == "" || c.Flag == "" || c.TaxIDName == "" {
			t.Errorf("incomplete entry %+v", c)
		}
		if seen[c.Code] {
			t.Errorf("duplicate country %s", c.Code)
		}
		seen[c.Code] = true
		if len(c.Currencies) == 0 || len(c.Languages) == 0 {
			t.Errorf("%s: needs at least one currency and language", c.Code)
		}
		for _, cur := range c.Currencies {
			if _, ok := money.ISO(cur); !ok {
				t.Errorf("%s: currency %s is not in money ISO", c.Code, cur)
			}
		}
		dup := map[string]bool{}
		for _, l := range c.Languages {
			if NormalizeLanguage(l) != l || dup[l] {
				t.Errorf("%s: bad or duplicate language %q", c.Code, l)
			}
			dup[l] = true
		}
	}
}
