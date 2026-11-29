package region

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/asteby/metacore-kernel/money"
)

// countriesJSON is the catalog data, kept apart from the code like the other
// kernel data files (errcodes/locales, genui schema, dynamic/locales). Editing
// the catalog is a data change, not a code change.
//
//go:embed countries.json
var countriesJSON []byte

// countries is the catalog, sorted by code. Currencies and Languages are the
// ALLOWED sets; the first element of each is the default.
//
// Languages policy: the criterion is "supported commercial languages", not
// only official ones. Where no reliable multi-language data is at hand the
// country carries a single language. US is an explicit commercial exception
// (see doc.go).
// A branch can narrow the set (ResolveProfile) but never widen it.
//
// Currencies: one currency per country. Exceptions (for example a foreign
// currency accepted in a border region) are NOT in the catalog; see the
// "Exceptions" note in doc.go.
var countries = mustLoadCountries(countriesJSON)

// mustLoadCountries decodes and validates the embedded catalog. A bad catalog
// is a build-time mistake, so it fails loudly at start-up rather than serving
// a partial or ambiguous table.
func mustLoadCountries(raw []byte) []Country {
	out, err := decodeCountries(raw)
	if err != nil {
		panic("region: countries.json is invalid: " + err.Error())
	}
	return out
}

// decodeCountries strictly decodes the catalog (unknown fields and trailing
// data are rejected) and validates every entry: a code of two upper-case ASCII
// letters, unique across the catalog; at least one currency and one language,
// each without duplicates; currencies present in money.ISO; languages already
// in the normalized form of NormalizeLanguage.
func decodeCountries(raw []byte) ([]Country, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var out []Country
	if err := dec.Decode(&out); err != nil {
		return nil, fmt.Errorf("malformed: %w", err)
	}
	if dec.More() {
		return nil, errors.New("trailing data after the catalog")
	}
	if len(out) == 0 {
		return nil, errors.New("empty catalog")
	}
	seen := make(map[string]bool, len(out))
	for _, c := range out {
		if !validCode(c.Code) {
			return nil, fmt.Errorf("invalid country code %q (want two upper-case letters A-Z)", c.Code)
		}
		if seen[c.Code] {
			return nil, fmt.Errorf("duplicate country %s", c.Code)
		}
		seen[c.Code] = true
		if len(c.Currencies) == 0 || len(c.Languages) == 0 {
			return nil, fmt.Errorf("%s: needs at least one currency and one language", c.Code)
		}
		dup := make(map[string]bool, len(c.Currencies))
		for _, cur := range c.Currencies {
			if _, ok := money.ISO(cur); !ok || cur != strings.ToUpper(cur) {
				return nil, fmt.Errorf("%s: currency %q is not an upper-case ISO 4217 code", c.Code, cur)
			}
			if dup[cur] {
				return nil, fmt.Errorf("%s: duplicate currency %q", c.Code, cur)
			}
			dup[cur] = true
		}
		dup = make(map[string]bool, len(c.Languages))
		for _, l := range c.Languages {
			if NormalizeLanguage(l) != l {
				return nil, fmt.Errorf("%s: language %q is not a normalized language subtag", c.Code, l)
			}
			if dup[l] {
				return nil, fmt.Errorf("%s: duplicate language %q", c.Code, l)
			}
			dup[l] = true
		}
	}
	return out, nil
}

func validCode(s string) bool {
	return len(s) == 2 && s[0] >= 'A' && s[0] <= 'Z' && s[1] >= 'A' && s[1] <= 'Z'
}
