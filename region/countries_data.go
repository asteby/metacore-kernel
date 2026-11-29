package region

import (
	_ "embed"
	"encoding/json"
	"fmt"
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
// Languages policy: only languages with an official or dominant status that
// can be verified are listed (lowercase language subtag only). Where no
// reliable multi-language data is at hand the country carries a single
// language. A branch can narrow the set (ResolveProfile) but never widen it.
//
// Currencies: one currency per country. Exceptions (for example a foreign
// currency accepted in a border region) are NOT in the catalog; see the
// "Exceptions" note in doc.go.
var countries = mustLoadCountries(countriesJSON)

// mustLoadCountries decodes the embedded catalog. A malformed catalog is a
// build-time mistake, so it fails loudly at start-up rather than serving a
// partial table.
func mustLoadCountries(raw []byte) []Country {
	var out []Country
	if err := json.Unmarshal(raw, &out); err != nil {
		panic(fmt.Sprintf("region: countries.json is malformed: %v", err))
	}
	if len(out) == 0 {
		panic("region: countries.json is empty")
	}
	return out
}
