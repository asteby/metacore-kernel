// Package destination is the immutable snapshot of WHERE an operation (a sale,
// a checkout session) is going: country, currency, chosen language, allowed
// languages, source language, IANA time zone, legal entity, storefront
// origin/prefix and contact. Every communication (emails, receipts, legal
// footers, fiscal data) is rendered from it, never from a global default.
//
// Contract:
//
//   - [New] builds and validates a [Destination]; there are no setters, the
//     value is copied into the order and never changes afterwards. Accessors
//     return copies.
//   - [Destination.Validate] fails closed with typed errors ([ErrCountry],
//     [ErrCurrency], [ErrLanguage], [ErrTimeZone], ...), reusing package
//     region (country, allowed languages) and money (ISO 4217).
//   - [PickLanguage]: candidate base language -> the destination's
//     SourceLanguage. NEVER a global language.
//   - [FormatMoney] / [FormatTime]: per-locale rendering with ISO minor units
//     and the destination's time zone. Addons call the (dest, lang) methods
//     [Destination.Locale], [Destination.FormatMoney] and
//     [Destination.FormatTime]; nobody builds lang+"-"+country by hand.
//   - Host integration: embed the snapshot as *destination.Destination with
//     `json:"destination,omitempty"`. A nil pointer (legacy record, unresolved
//     destination) means "skipped: destination_unresolved": do not send. A
//     value field would break: the zero value does not marshal and `null`
//     does not unmarshal.
//   - The time zone is NOT tied to the country (countries span zones); the
//     host owns that consistency.
//
// Standard library plus region and money only, so it can be copied verbatim
// to WASM guests like money and region. The host must provide tzdata for
// time.LoadLocation (or import time/tzdata).
package destination
