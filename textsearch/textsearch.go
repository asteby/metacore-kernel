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

// Synonyms maps a word or phrase the user types to what the catalog uses.
type Synonyms map[string]string

// ParseSynonyms reads "typed = catalog" pairs separated by new lines, commas or
// semicolons. The typed side may be a phrase ("pastillas de freno = balatas").
// fold normalizes both sides (lowercase, accents); nil lowercases. Keys are
// stored singular, so one pair covers both forms. Malformed pairs are skipped.
func ParseSynonyms(text string, fold func(string) string) Synonyms {
	if fold == nil {
		fold = strings.ToLower
	}
	out := Synonyms{}
	for _, pair := range strings.FieldsFunc(text, func(r rune) bool { return r == '\n' || r == ',' || r == ';' }) {
		from, to, ok := strings.Cut(pair, "=")
		key, to := synonymKey(strings.Fields(from), fold), fold(strings.TrimSpace(to))
		if !ok || key == "" || to == "" {
			continue
		}
		out[key] = to
	}
	return out
}

func synonymKey(words []string, fold func(string) string) string {
	key := make([]string, len(words))
	for i, w := range words {
		key[i] = Singular(fold(w))
	}
	return strings.Join(key, " ")
}

// Apply replaces each word or phrase of q that has a synonym (singular or
// plural), longest phrase first. The rest is kept as typed. fold must match the
// one given to ParseSynonyms.
func (s Synonyms) Apply(q string, fold func(string) string) string {
	if len(s) == 0 {
		return q
	}
	if fold == nil {
		fold = strings.ToLower
	}
	longest := 1
	for key := range s {
		longest = max(longest, strings.Count(key, " ")+1)
	}
	words := strings.Fields(q)
	out := make([]string, 0, len(words))
	for i := 0; i < len(words); {
		n := min(longest, len(words)-i)
		for ; n > 0; n-- {
			if to, ok := s[synonymKey(words[i:i+n], fold)]; ok {
				out = append(out, to)
				break
			}
		}
		if n == 0 {
			out = append(out, words[i])
			n = 1
		}
		i += n
	}
	return strings.Join(out, " ")
}
