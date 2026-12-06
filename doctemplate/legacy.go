package doctemplate

import (
	"fmt"
	"html"
	"regexp"
	"strings"
	"time"
)

// This file is the port of the pieces of the Ops hydrator
// (backend/services/document_render.go) whose behavior is the compatibility
// contract. Do not "improve" them: testdata/golden pins their output.

// nowLayout is the human-friendly timestamp {{now}} and every RFC 3339
// string value expand to.
const nowLayout = "2006-01-02 15:04"

// simpleToken matches {{ record.folio }}, {{ org.branding.name }}, {{ now }},
// {{ item.qty }}, and the dotted tokens of the new namespaces.
var simpleToken = regexp.MustCompile(`\{\{\s*([a-z_][a-z0-9_.]*)\s*\}\}`)

// htmlComment is stripped before hydration so documentation inside
// <!-- {{#line_items}} --> cannot pair with the real {{/line_items}}.
var htmlComment = regexp.MustCompile(`(?s)<!--.*?-->`)

// namedBlock matches ANY repeatable block {{#<name>}} ... {{/<name>}}.
var namedBlock = regexp.MustCompile(`(?s)\{\{\s*#([a-z_][a-z0-9_]*)\s*\}\}(.*?)\{\{\s*/([a-z_][a-z0-9_]*)\s*\}\}`)

// recordSection matches {{#record.flag}}..{{/record.flag}} and the inverted
// {{^record.flag}}..{{/record.flag}}.
var recordSection = regexp.MustCompile(`(?s)\{\{\s*([#^])record\.([a-z_][a-z0-9_]*)\s*\}\}(.*?)\{\{\s*/record\.([a-z_][a-z0-9_]*)\s*\}\}`)

// printThemeMarker is the host print-theme marker comment that survives the
// comment stripping.
var printThemeMarker = regexp.MustCompile(`(?i)<!--\s*@print-theme:\s*(letter|ticket)\s*-->`)

// stripComments removes every HTML comment except the print-theme markers.
// It protects the markers, strips every other comment (including broken
// leftovers from nested "<!-- ... <!-- @print-theme --> ... -->"), then
// restores the markers.
func stripComments(tmpl string) string {
	var preserved []string
	tmpl = printThemeMarker.ReplaceAllStringFunc(tmpl, func(m string) string {
		preserved = append(preserved, m)
		return fmt.Sprintf("@@PRINT_THEME_SLOT_%d@@", len(preserved)-1)
	})
	tmpl = htmlComment.ReplaceAllString(tmpl, "")
	for i, m := range preserved {
		tmpl = strings.Replace(tmpl, fmt.Sprintf("@@PRINT_THEME_SLOT_%d@@", i), m, 1)
	}
	return tmpl
}

func recordTruthy(rec map[string]any, field string) bool {
	if rec == nil {
		return false
	}
	v, ok := rec[field]
	if !ok || v == nil {
		return false
	}
	return truthy(v)
}

// truthy: non-empty, non-false, non-zero after the string/bool/numeric checks
// (the legacy flag semantics).
func truthy(v any) bool {
	switch t := v.(type) {
	case nil:
		return false
	case bool:
		return t
	case string:
		s := strings.TrimSpace(t)
		return s != "" && s != "0" && !strings.EqualFold(s, "false")
	case int:
		return t != 0
	case int64:
		return t != 0
	case float64:
		return t != 0
	case float32:
		return t != 0
	default:
		return strings.TrimSpace(valueToString(v)) != ""
	}
}

// truthyExt is truthy plus the collections the new section syntax can meet:
// a list is truthy when it has rows, a time when it is not the zero time.
func truthyExt(v any) bool {
	switch t := v.(type) {
	case SafeHTML:
		return strings.TrimSpace(string(t)) != ""
	case []any:
		return len(t) > 0
	case []map[string]any:
		return len(t) > 0
	case []string:
		return len(t) > 0
	case time.Time:
		return !t.IsZero()
	default:
		return truthy(v)
	}
}

// valueToString renders any JSON-decoded value as a display string. nil/absent
// is "". Floats that are whole numbers print without a trailing ".0".
func valueToString(v any) string {
	if v == nil {
		return ""
	}
	switch t := v.(type) {
	case string:
		if parsed, err := time.Parse(time.RFC3339Nano, t); err == nil {
			return parsed.Format(nowLayout)
		}
		if parsed, err := time.Parse(time.RFC3339, t); err == nil {
			return parsed.Format(nowLayout)
		}
		return t
	case bool:
		if t {
			return "true"
		}
		return "false"
	case float64:
		if t == float64(int64(t)) {
			return fmt.Sprintf("%d", int64(t))
		}
		return fmt.Sprintf("%g", t)
	case float32:
		return valueToString(float64(t))
	case int:
		return fmt.Sprintf("%d", t)
	case int64:
		return fmt.Sprintf("%d", t)
	case time.Time:
		return t.Format(nowLayout)
	case map[string]any:
		// A resolved relation sibling {value,label[,image,subtitle]}: print its
		// human label, then name, then the raw value.
		if lbl, ok := t["label"].(string); ok && lbl != "" {
			return lbl
		}
		if nm, ok := t["name"].(string); ok && nm != "" {
			return nm
		}
		if val, ok := t["value"]; ok {
			return valueToString(val)
		}
		return ""
	default:
		return fmt.Sprintf("%v", t)
	}
}

// escape renders v for HTML: the legacy html.EscapeString(valueToString(v)),
// except a SafeHTML (written as is) and the neutralization of "{{".
func escape(v any) string {
	if s, ok := v.(SafeHTML); ok {
		return neutralize(string(s))
	}
	return neutralize(html.EscapeString(valueToString(v)))
}

// escapeString is escape for an already-string value that must not be run
// through the display conversion (branding values).
func escapeString(s string) string { return neutralize(html.EscapeString(s)) }

// neutralize makes sure substituted data can never form a template token in
// a later pass: when a value contains "{{", or starts or ends with "{" (so it
// could pair with a neighbor), every "{" is written as its character
// reference, which renders identically. Values without braces, and ordinary
// values with single inner braces, are untouched (legacy bytes).
func neutralize(s string) string {
	if !strings.Contains(s, "{") {
		return s
	}
	if strings.Contains(s, "{{") || strings.HasPrefix(s, "{") || strings.HasSuffix(s, "{") {
		return strings.ReplaceAll(s, "{", "&#123;")
	}
	return s
}

// filenameToken matches only {{record.<col>}} for filename expansion.
var filenameToken = regexp.MustCompile(`\{\{\s*record\.([a-z0-9_]+)\s*\}\}`)

// unsafeFilenameChars is everything not allowed in a safe download filename.
var unsafeFilenameChars = regexp.MustCompile(`[^A-Za-z0-9._-]+`)

// FilenameFor computes the download filename stem (WITHOUT extension) of a
// document: it expands {{record.<col>}} tokens of the DocumentDef.filename
// template against record, falls back to "<key>-<id>" when it is empty, and
// sanitizes the result to a safe file name. A trailing ".pdf" of the template
// is dropped so the caller can append the extension without doubling it.
func FilenameFor(filename, key string, record map[string]any, id string) string {
	name := strings.TrimSpace(filename)
	name = strings.TrimSuffix(name, ".pdf")
	name = strings.TrimSuffix(name, ".PDF")
	if name == "" {
		name = fmt.Sprintf("%s-%s", key, id)
	} else {
		name = filenameToken.ReplaceAllStringFunc(name, func(tok string) string {
			m := filenameToken.FindStringSubmatch(tok)
			if len(m) < 2 {
				return ""
			}
			col := m[1]
			v := valueToString(record[col])
			if v == "" {
				// Common aliases when addons name the human folio differently.
				for _, alt := range []string{"folio", "number", "name", "reference", "fiscal_uuid"} {
					if alt == col {
						continue
					}
					if s := valueToString(record[alt]); s != "" {
						return s
					}
				}
			}
			return v
		})
	}
	name = unsafeFilenameChars.ReplaceAllString(name, "-")
	name = strings.Trim(name, "-._")
	if name == "" {
		name = fmt.Sprintf("%s-%s", key, id)
		name = unsafeFilenameChars.ReplaceAllString(name, "-")
	}
	return name
}
