// Package region is the country catalog and the branch profile of the
// platform: every branch has a COUNTRY, the country defines the currencies and
// languages a branch may use, and the branch may narrow them with ordered
// overrides (element [0] is the default / source).
//
// It is the base to replace the "market" contract (org_markets): nothing here
// is tied to an industry. Retiring the duplicated catalog in Ops
// (system.Countries and MarketLanguage) is a pending migration there.
//
// Contract:
//
//   - [Lookup] / [All]: the catalog (ISO 3166-1 alpha-2 codes, case
//     insensitive on input). Country.Currencies and Country.Languages are the
//     ALLOWED sets, the first element is the default.
//   - [ResolveProfile]: country + optional currency/language overrides. A nil
//     or empty override inherits the set of the country; otherwise it must be
//     a duplicate-free subset of what the country allows, and keeps the given
//     order. Failures are typed ([ErrUnknownCountry], [ErrCurrencyNotAllowed],
//     [ErrLanguageNotAllowed], [ErrDuplicate]).
//   - [Profile.TranslationsEnabled] is true when more than one language is
//     active; [Profile.SourceLanguage] is the language content is authored in.
//   - [NormalizeLanguage] reduces a BCP-47 tag to its lowercase language
//     subtag ("es-MX" -> "es").
//
// Currencies are validated against the ISO 4217 table of package money (the
// catalog test checks every listed currency exists there).
//
// Languages: the criterion is "supported commercial languages", not only
// official ones. US = [en, es] is an EXPLICIT COMMERCIAL EXCEPTION (the
// commercial deployment sells in English and Spanish); a branch that wants English only
// narrows it with an override.
//
// Exceptions: a country that legitimately transacts in a currency outside its
// catalog entry (for example USD in MX) is NOT supported by default. The
// extension point is reserved but intentionally not implemented: it would be a
// host-supplied, explicit allow-list consulted by ResolveProfile in addition
// to the country set. Until then the catalog is the single source of truth.
//
// The package depends only on the Go standard library and on package money
// (itself stdlib-only), so it can be copied into wasm guests together with it.
package region
