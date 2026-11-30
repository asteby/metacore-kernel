// Package relsummary is the contract of a RELATION SUMMARY column: a virtual
// column of a parent model whose list cell shows a short summary of the rows of
// one of its one_to_many relations ("2 x Whey, 1 x Creatina, +3 mas").
//
// It is the sibling of the rollups (which fold the children into a NUMBER on a
// physical parent column): a summary folds them into a few display strings and
// stores nothing. The package holds only what the declaration (manifest/v3
// validation) and the runtime (dynamic.Service list) must agree on - the limits,
// the template grammar and the served value - so the rule lives in one place.
// Stdlib only.
package relsummary

import (
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	// DefaultLimit is the number of child rows shown per parent when the
	// declaration does not say.
	DefaultLimit = 3
	// MaxLimit is the hard ceiling of visible rows per parent. The list query
	// returns at most MaxLimit rows per parent, whatever the manifest asks, so
	// a summary can never inflate a page.
	MaxLimit = 10
	// MaxParents is the most parents one summary query serves; a page with more
	// rows is served in chunks of this size (one query per chunk).
	MaxParents = 500
	// MaxItemRunes bounds one rendered item.
	MaxItemRunes = 120
	// MaxTemplateRunes bounds the template.
	MaxTemplateRunes = 200
	// MaxSeparatorRunes bounds the separator.
	MaxSeparatorRunes = 8
	// DefaultSeparator joins the visible items in Value.Text.
	DefaultSeparator = ", "
	// ColumnType is the type and cell style the summary column is served with.
	ColumnType = "relation_summary"
)

// Value is what the list serves under the summary key of each parent row.
type Value struct {
	// Items are the rendered child rows, at most the declared limit, in order.
	Items []string `json:"items"`
	// Total is the number of child rows the caller may read for this parent.
	Total int `json:"total"`
	// More is Total minus the rows shown (the "+N mas"); 0 when all are shown.
	More int `json:"more"`
	// Text is Items joined with the separator, for clients without a renderer
	// (export, plain text consumers). It does not include the "+N mas".
	Text string `json:"text"`
}

// MaxFallbackRunes bounds the fallback of an optional placeholder.
const MaxFallbackRunes = 20

// Placeholders lists, in order of first appearance and without repeats, the
// child columns a template references. The grammar is a literal text with
// `{column}` placeholders: a column is lower_snake_case; `{` and `}` cannot be
// literals. A placeholder may carry a fallback for a NULL / empty value,
// `{column|fallback}` (the fallback is literal text up to the closing brace,
// at most MaxFallbackRunes characters, no braces): without it a NULL renders
// empty. An empty, unbalanced or placeholder-less template is an error.
func Placeholders(template string) ([]string, error) {
	if strings.TrimSpace(template) == "" {
		return nil, fmt.Errorf("template is empty")
	}
	if utf8.RuneCountInString(template) > MaxTemplateRunes {
		return nil, fmt.Errorf("template is longer than %d characters", MaxTemplateRunes)
	}
	var out []string
	seen := map[string]struct{}{}
	for i := 0; i < len(template); {
		switch template[i] {
		case '}':
			return nil, fmt.Errorf("template has an unmatched '}'")
		case '{':
			end := strings.IndexByte(template[i+1:], '}')
			if end < 0 {
				return nil, fmt.Errorf("template has an unclosed '{'")
			}
			name := template[i+1 : i+1+end]
			if bar := strings.IndexByte(name, '|'); bar >= 0 {
				if utf8.RuneCountInString(name[bar+1:]) > MaxFallbackRunes || strings.ContainsRune(name[bar+1:], '{') {
					return nil, fmt.Errorf("template placeholder {%s}: the fallback is longer than %d characters or has a brace", name, MaxFallbackRunes)
				}
				name = name[:bar]
			}
			if !validIdent(name) {
				return nil, fmt.Errorf("template placeholder {%s} is not a column name (lower_snake_case)", name)
			}
			if _, dup := seen[name]; !dup {
				seen[name] = struct{}{}
				out = append(out, name)
			}
			i += end + 2
		default:
			i++
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("template has no {column} placeholder")
	}
	return out, nil
}

// ClampLimit resolves the visible-rows limit: 0 -> DefaultLimit, never above
// MaxLimit, never negative.
func ClampLimit(n int) int {
	switch {
	case n <= 0:
		return DefaultLimit
	case n > MaxLimit:
		return MaxLimit
	}
	return n
}

// Render fills template with values (column -> already formatted text). A
// column absent from values (or empty) renders its `|fallback` when it has
// one, else empty. The result is trimmed, stripped of
// control characters and cut to MaxItemRunes; a row that renders to nothing is
// reported as "" so the caller can skip it.
func Render(template string, values map[string]string) string {
	var b strings.Builder
	for i := 0; i < len(template); {
		if template[i] != '{' {
			b.WriteByte(template[i])
			i++
			continue
		}
		end := strings.IndexByte(template[i+1:], '}')
		if end < 0 {
			break
		}
		name, fallback, hasFallback := strings.Cut(template[i+1:i+1+end], "|")
		v := values[name]
		if v == "" && hasFallback {
			v = fallback
		}
		b.WriteString(v)
		i += end + 2
	}
	return Clean(b.String())
}

// Clean removes control characters, collapses whitespace runs, trims and cuts
// the text to MaxItemRunes (an ellipsis marks the cut).
func Clean(s string) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, s)
	s = strings.Join(strings.Fields(s), " ")
	if utf8.RuneCountInString(s) > MaxItemRunes {
		r := []rune(s)
		s = string(r[:MaxItemRunes-1]) + "…"
	}
	return s
}

// Separator resolves the declared separator (empty = DefaultSeparator).
func Separator(s string) string {
	if s == "" {
		return DefaultSeparator
	}
	return s
}

func validIdent(s string) bool {
	if s == "" || s[0] < 'a' || s[0] > 'z' {
		return false
	}
	for i := 1; i < len(s); i++ {
		c := s[i]
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '_') {
			return false
		}
	}
	return true
}
