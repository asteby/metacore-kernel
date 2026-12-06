package main

import (
	"fmt"
	"html"
	"regexp"
	"sort"
	"strings"
	"time"
)

// DocumentData is the hydration context for a single printable document render.
//   - Record      the primary record (map[string]any, as produced by the dynamic
//     handler's recordToMap).
//   - Branding    org branding key/value pairs exposed to {{org.branding.<field>}}
//     (see LoadOrgBranding for the documented key set).
//   - LineItems   the child/line rows exposed to the {{#line_items}} block.
//   - Now         render timestamp, exposed to {{now}}.
type DocumentData struct {
	Record    map[string]any
	Branding  map[string]string
	LineItems []map[string]any
	// Blocks are NAMED repeatable row sets exposed to a {{#<name>}}…{{/<name>}}
	// block (each row's columns via {{item.<col>}}). This generalizes the single
	// {{#line_items}} block so a document can render several tables — e.g. a sale
	// ticket with both {{#line_items}} (products) and {{#payments}} (tenders).
	// "line_items" is resolved from LineItems when absent from this map, so the
	// original single-block contract keeps working unchanged.
	Blocks map[string][]map[string]any
	Now    time.Time
}

// nowLayout is the human-friendly timestamp {{now}} expands to. Deterministic
// tests inject a fixed Now.
const nowLayout = "2006-01-02 15:04"

// simpleToken matches {{ record.folio }}, {{ org.branding.name }}, {{ now }},
// {{ item.qty }}. NOTE: the contract's spec regexp allows a single dotted
// segment; org.branding.<field> needs TWO, so we widen the character class to
// accept multiple dot-separated segments ([a-z0-9_.]*). `#`/`/` block markers
// are handled separately below and are deliberately NOT matched here.
var simpleToken = regexp.MustCompile(`\{\{\s*([a-z_][a-z0-9_.]*)\s*\}\}`)

// htmlComment is stripped before hydration so documentation in
// <!-- {{#line_items}} --> cannot pair with the real {{/line_items}} and leak
// the tag onto the ticket (sale-ticket-80mm.html hit this in prod).
var htmlComment = regexp.MustCompile(`(?s)<!--.*?-->`)

// namedBlock matches ANY repeatable block {{#<name>}} ... {{/<name>}} (dotall).
// Group 1 = open name, group 2 = inner template, group 3 = close name. RE2 has
// no backreferences, so the open/close names are compared in the replace func;
// a mismatch (malformed / nested) leaves the text untouched. Non-nested sibling
// blocks (line_items, payments) each match their own nearest close.
var namedBlock = regexp.MustCompile(`(?s)\{\{\s*#([a-z_][a-z0-9_]*)\s*\}\}(.*?)\{\{\s*/([a-z_][a-z0-9_]*)\s*\}\}`)

// recordSection matches {{#record.flag}}…{{/record.flag}} and inverted
// {{^record.flag}}…{{/record.flag}}. Used for conditioned CFDI sections without
// nesting row-blocks inside sentinel blocks. RE2 has no backrefs — open/close
// field names are compared in the replace func.
var recordSection = regexp.MustCompile(`(?s)\{\{\s*([#^])record\.([a-z_][a-z0-9_]*)\s*\}\}(.*?)\{\{\s*/record\.([a-z_][a-z0-9_]*)\s*\}\}`)

// HydrateTemplate substitutes the document tokens in tmpl against data and
// returns the resulting HTML.
//
// LINE-ITEMS STRATEGY (documented): two forms are supported, evaluated in this
// order —
//
//  1. Repeatable block (RECOMMENDED, author controls the markup):
//     {{#line_items}}<tr><td>{{item.name}}</td><td>{{item.qty}}</td></tr>{{/line_items}}
//     The inner template is emitted once per LineItem; {{item.<col>}} resolves
//     against that row. Non-item tokens inside the block are left to the global
//     pass (so {{now}} still works inside a block).
//
//  2. Bare token {{line_items}} (convenience): auto-emits one
//     <tr>…</tr> per row with a <td> per column value, columns in sorted key
//     order for deterministic output. Use when you don't need custom cell markup.
//
// Escaping: every substituted value is HTML-escaped (html.EscapeString) to
// prevent injection from record/branding/line-item data. Template markup itself
// is trusted (authored by the addon).
//
// Unknown tokens (a namespace we don't recognise, or a missing field) expand to
// the empty string — documented choice so a stale template never leaks raw
// {{…}} braces into a printed document.
func HydrateTemplate(tmpl string, data DocumentData) (string, error) {
	// Protect @print-theme markers, strip every other HTML comment (including
	// broken leftovers from nested <!-- … <!-- @print-theme --> … -->), then
	// restore markers so ApplyPrintTheme still sees them.
	var preserved []string
	tmpl = printThemeMarker.ReplaceAllStringFunc(tmpl, func(m string) string {
		preserved = append(preserved, m)
		return fmt.Sprintf("@@PRINT_THEME_SLOT_%d@@", len(preserved)-1)
	})
	tmpl = htmlComment.ReplaceAllString(tmpl, "")
	for i, m := range preserved {
		tmpl = strings.Replace(tmpl, fmt.Sprintf("@@PRINT_THEME_SLOT_%d@@", i), m, 1)
	}
	// 1. Expand every named repeatable block {{#<name>}}…{{/<name>}} first,
	// producing plain HTML with {{item.*}} already resolved per row.
	out := namedBlock.ReplaceAllStringFunc(tmpl, func(block string) string {
		m := namedBlock.FindStringSubmatch(block)
		if len(m) < 4 || m[1] != m[3] {
			return block // malformed / mismatched open-close: leave untouched
		}
		inner := m[2]
		var b strings.Builder
		for _, item := range rowsForBlock(m[1], data) {
			b.WriteString(renderItemRow(inner, item))
		}
		return b.String()
	})

	// 1b. Conditioned sections on record flags: {{#record.show_x}}…{{/record.show_x}}
	// and {{^record.show_x}}…{{/record.show_x}} (inverted). Truthy = non-empty,
	// non-false, non-zero after valueToString / bool / numeric checks.
	out = recordSection.ReplaceAllStringFunc(out, func(block string) string {
		m := recordSection.FindStringSubmatch(block)
		if len(m) < 5 || m[2] != m[4] {
			return block
		}
		op, field, inner := m[1], m[2], m[3]
		show := recordTruthy(data.Record, field)
		if op == "^" {
			show = !show
		}
		if !show {
			return ""
		}
		return inner
	})

	// 2. Global token pass for {{record.*}}, {{org.branding.*}}, {{now}},
	// {{line_items}} (bare), and any stray {{item.*}} (→ "").
	out = simpleToken.ReplaceAllStringFunc(out, func(tok string) string {
		m := simpleToken.FindStringSubmatch(tok)
		if len(m) < 2 {
			return ""
		}
		return resolveToken(m[1], data)
	})

	return out, nil
}

func recordTruthy(rec map[string]any, field string) bool {
	if rec == nil {
		return false
	}
	v, ok := rec[field]
	if !ok || v == nil {
		return false
	}
	switch t := v.(type) {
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

// rowsForBlock returns the rows for a named block. "line_items" falls back to
// the LineItems field when the caller didn't put it in Blocks, preserving the
// original single-block contract; every other name comes from Blocks.
func rowsForBlock(name string, data DocumentData) []map[string]any {
	if data.Blocks != nil {
		if rows, ok := data.Blocks[name]; ok {
			return rows
		}
	}
	if name == "line_items" {
		return data.LineItems
	}
	return nil
}

// renderItemRow renders one {{#<name>}} iteration: resolves {{item.<col>}}
// against the given row, escaping values. Other tokens are left intact for the
// global pass.
func renderItemRow(inner string, item map[string]any) string {
	return simpleToken.ReplaceAllStringFunc(inner, func(tok string) string {
		m := simpleToken.FindStringSubmatch(tok)
		if len(m) < 2 {
			return tok
		}
		key := m[1]
		if strings.HasPrefix(key, "item.") {
			return html.EscapeString(valueToString(item[strings.TrimPrefix(key, "item.")]))
		}
		return tok // defer record.*/org.*/now to the global pass
	})
}

// resolveToken maps a dotted token to its escaped string value.
func resolveToken(key string, data DocumentData) string {
	switch {
	case key == "now":
		return html.EscapeString(data.Now.Format(nowLayout))
	case key == "line_items":
		// Bare convenience token: auto-table of every line item.
		return autoLineItems(data.LineItems)
	case strings.HasPrefix(key, "qr.record."):
		// {{qr.record.<field>}} -> a PNG QR (data: URI) of the field's value, for
		// <img src="{{qr.record.public_url_autofactura}}">. Empty value or a
		// value too long for a QR -> "" so the image simply does not render.
		return html.EscapeString(QRCodeDataURI(valueToString(data.Record[strings.TrimPrefix(key, "qr.record.")])))
	case strings.HasPrefix(key, "record."):
		return html.EscapeString(valueToString(data.Record[strings.TrimPrefix(key, "record.")]))
	case strings.HasPrefix(key, "org.branding."):
		field := strings.TrimPrefix(key, "org.branding.")
		if data.Branding == nil {
			return ""
		}
		return html.EscapeString(data.Branding[field])
	default:
		// Unknown namespace / stray item.* outside a block → "".
		return ""
	}
}

// autoLineItems renders the bare {{line_items}} token: one <tr> per row, one
// <td> per value, columns sorted for determinism. Values are HTML-escaped.
func autoLineItems(items []map[string]any) string {
	var b strings.Builder
	for _, item := range items {
		keys := make([]string, 0, len(item))
		for k := range item {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		b.WriteString("<tr>")
		for _, k := range keys {
			b.WriteString("<td>")
			b.WriteString(html.EscapeString(valueToString(item[k])))
			b.WriteString("</td>")
		}
		b.WriteString("</tr>")
	}
	return b.String()
}

// valueToString renders any JSON-decoded value as a display string. nil/absent
// → "". Floats that are whole numbers print without a trailing ".0" so ids and
// quantities read cleanly.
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
		// Resolved relation sibling {value,label[,image,subtitle]} injected by
		// resolveRefRelations onto the record (e.g. record.customer for a
		// payment receipt, record.creator, etc.). Print its human label so
		// {{record.<rel>}} reads as a name, not "map[label:… value:…]".
		// Falls back to name, then the raw value.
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

// filenameToken matches only {{record.<col>}} for filename expansion.
var filenameToken = regexp.MustCompile(`\{\{\s*record\.([a-z0-9_]+)\s*\}\}`)

// unsafeFilenameChars is everything not allowed in a safe download filename.
var unsafeFilenameChars = regexp.MustCompile(`[^A-Za-z0-9._-]+`)

// FilenameFor computes the download filename stem (WITHOUT extension) for a
// document. It expands {{record.<col>}} tokens in def.Filename against record,
// falls back to "<key>-<id>" when def.Filename is empty, and sanitises the
// result to a safe filesystem name. The handler appends ".pdf".
//
// Manifests often ship "….pdf" in filename; strip a trailing extension so the
// handler does not produce "name.pdf.pdf".
func FilenameFor(def DocumentDef, record map[string]any, id string) string {
	name := strings.TrimSpace(def.Filename)
	name = strings.TrimSuffix(name, ".pdf")
	name = strings.TrimSuffix(name, ".PDF")
	if name == "" {
		name = fmt.Sprintf("%s-%s", def.Key, id)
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
		name = fmt.Sprintf("%s-%s", def.Key, id)
		name = unsafeFilenameChars.ReplaceAllString(name, "-")
	}
	return name
}
