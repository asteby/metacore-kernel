// Package textsearch widens free-text queries the way shoppers and operators
// type them: plural endings and per-store synonyms. It has no dependencies so
// WASM addons can import it.
//
// Every helper assumes SUBSTRING matching (ILIKE %term%, strpos). Accent folding
// stays with the caller (unaccent in SQL, the addon's own folder in memory).
package textsearch

import (
	"strings"
	"unicode"
)

// Singular drops a Spanish/English plural ending so the term matches both forms
// ("balatas" -> "balata"). Short words and codes with digits (part numbers) are
// returned as typed. It may cut more than grammar would ("cables" -> "cabl"),
// which only widens a substring match.
func Singular(word string) string {
	r := []rune(word)
	n := len(r)
	if n < 4 || (r[n-1] != 's' && r[n-1] != 'S') || strings.IndexFunc(word, unicode.IsDigit) >= 0 {
		return word
	}
	if n >= 5 && unicode.ToLower(r[n-2]) == 'e' && strings.ContainsRune("rlnd", unicode.ToLower(r[n-3])) {
		return string(r[:n-2])
	}
	return string(r[:n-1])
}

// Widen singularizes only the last word of a phrase. For a single phrase match
// this is a strict superset of the typed text: cutting a middle word would stop
// matching the plural phrase itself.
func Widen(q string) string {
	q = strings.TrimSpace(q)
	i := strings.LastIndexFunc(q, unicode.IsSpace)
	return q[:i+1] + Singular(q[i+1:])
}

// Synonyms maps a word the user types to the word the catalog uses.
type Synonyms map[string]string

// ParseSynonyms reads "typed = catalog" pairs separated by new lines, commas or
// semicolons. fold normalizes both sides (lowercase, accents); nil lowercases.
// Keys are stored singular, so one pair covers both forms. Malformed pairs are
// skipped.
func ParseSynonyms(text string, fold func(string) string) Synonyms {
	if fold == nil {
		fold = strings.ToLower
	}
	out := Synonyms{}
	for _, pair := range strings.FieldsFunc(text, func(r rune) bool { return r == '\n' || r == ',' || r == ';' }) {
		from, to, ok := strings.Cut(pair, "=")
		from, to = fold(strings.TrimSpace(from)), fold(strings.TrimSpace(to))
		if !ok || from == "" || to == "" || strings.ContainsAny(from, " \t") {
			continue
		}
		out[Singular(from)] = to
	}
	return out
}

// Apply replaces each word of q that has a synonym (singular or plural). Words
// without one are kept as typed. fold must match the one given to ParseSynonyms.
func (s Synonyms) Apply(q string, fold func(string) string) string {
	if len(s) == 0 {
		return q
	}
	if fold == nil {
		fold = strings.ToLower
	}
	words := strings.Fields(q)
	for i, w := range words {
		if to, ok := s[Singular(fold(w))]; ok {
			words[i] = to
		}
	}
	return strings.Join(words, " ")
}
