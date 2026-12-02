package doctemplate

import (
	"html"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/asteby/metacore-kernel/translations"
)

// partialToken matches {{> name}}. Legacy templates cannot contain it (the
// legacy token regexp does not accept ">").
var partialToken = regexp.MustCompile(`\{\{\s*>\s*([a-z_][a-z0-9_]*)\s*\}\}`)

// urlToken matches {{url <path>}}: a value used as an image or link target.
var urlToken = regexp.MustCompile(`\{\{\s*url\s+([a-z_][a-z0-9_.]*)\s*\}\}`)

// sectionTag matches an open ({{#a.b}}, {{^a.b}}) or close ({{/a.b}}) tag of a
// section over a dotted variable. The single-segment record flags are the
// legacy recordSection and are left to it.
var sectionTag = regexp.MustCompile(`\{\{\s*([#^/])([a-z_][a-z0-9_]*(?:\.[a-z0-9_]+)+)\s*\}\}`)

// legacyFlag is the {{#record.<flag>}} shape the legacy pass owns.
var legacyFlag = regexp.MustCompile(`^record\.[a-z_][a-z0-9_]*$`)

// dataURIImage is the only inline URL a document may carry.
var dataURIImage = regexp.MustCompile(`^data:image/(png|jpeg|gif|webp);base64,[A-Za-z0-9+/]+=*$`)

// renderer is the state of one Hydrate call.
type renderer struct {
	ctx  Context
	opts Options
	lim  Limits
	err  error

	langs      []string
	fmtLocale  string
	tz         string
	tr         map[string]map[string]string
	expansions int
	produced   int
	qrCache    map[string]string
}

// Hydrate substitutes the document tokens of tmpl against ctx and returns the
// HTML. With a zero Options and a legacy Context it is byte for byte the Ops
// HydrateTemplate; see the package documentation for the opt-in capabilities
// and the security model.
func Hydrate(tmpl string, ctx Context, opts Options) (string, error) {
	r := &renderer{ctx: ctx, opts: opts, lim: opts.Limits.withDefaults()}
	r.init()
	if len(tmpl) > r.lim.MaxTemplateBytes {
		return "", newErr(CodeTemplateTooLarge, "%d bytes, limit %d", len(tmpl), r.lim.MaxTemplateBytes)
	}
	tmpl = stripComments(tmpl)

	// 0. Partials, before anything else so they take part in every pass.
	if strings.Contains(tmpl, "{{") {
		tmpl = r.expandPartials(tmpl, 0, nil)
		if r.err != nil {
			return "", r.err
		}
	}

	// 1. Named repeatable blocks {{#<name>}}..{{/<name>}}: plain HTML with the
	// {{item.*}} of every row already resolved.
	out := namedBlock.ReplaceAllStringFunc(tmpl, func(block string) string {
		if r.err != nil {
			return ""
		}
		m := namedBlock.FindStringSubmatch(block)
		if len(m) < 4 || m[1] != m[3] {
			return block // malformed / mismatched open-close: leave untouched
		}
		inner := m[2]
		rows := r.rowsForBlock(m[1])
		if len(rows) > r.lim.MaxRowsPerBlock {
			r.err = newErr(CodeLimitExceeded, "block %q has %d rows, limit %d", m[1], len(rows), r.lim.MaxRowsPerBlock)
			return ""
		}
		var b strings.Builder
		for _, item := range rows {
			// The literal text of every iteration is output too: charge it to the
			// budget shared by the whole render before building the row.
			if !r.charge(len(inner)) {
				return ""
			}
			b.WriteString(r.renderItemRow(inner, item))
			if r.err != nil {
				return ""
			}
		}
		return b.String()
	})
	if r.err != nil {
		return "", r.err
	}

	// 1b. Conditioned sections on record flags (legacy).
	out = recordSection.ReplaceAllStringFunc(out, func(block string) string {
		m := recordSection.FindStringSubmatch(block)
		if len(m) < 5 || m[2] != m[4] {
			return block
		}
		op, field, inner := m[1], m[2], m[3]
		show := recordTruthy(r.ctx.Record, field)
		if op == "^" {
			show = !show
		}
		if !show {
			return ""
		}
		return inner
	})

	// 1c. Sections over any dotted variable.
	if sectionTag.MatchString(out) {
		out = r.sections(out, nil)
		if r.err != nil {
			return "", r.err
		}
	}

	// 2. Global token pass.
	out = simpleToken.ReplaceAllStringFunc(out, func(tok string) string {
		if r.err != nil {
			return ""
		}
		m := simpleToken.FindStringSubmatch(tok)
		if len(m) < 2 {
			return ""
		}
		res := r.resolveToken(m[1], nil)
		if !r.charge(len(res)) {
			return ""
		}
		return res
	})
	if r.err != nil {
		return "", r.err
	}
	out = urlToken.ReplaceAllStringFunc(out, func(tok string) string {
		if r.err != nil {
			return ""
		}
		res := r.resolveURL(urlToken.FindStringSubmatch(tok)[1], nil)
		if !r.charge(len(res)) {
			return ""
		}
		return res
	})
	if r.err != nil {
		return "", r.err
	}
	if len(out) > r.lim.MaxOutputBytes {
		return "", newErr(CodeOutputTooLarge, "%d bytes, limit %d", len(out), r.lim.MaxOutputBytes)
	}
	return out, nil
}

func (r *renderer) init() {
	loc := r.ctx.Locale
	if loc == "" {
		loc = r.ctx.DefaultLocale
	}
	if loc == "" {
		loc = "en"
	}
	r.fmtLocale = loc
	for _, l := range []string{r.ctx.Locale, r.ctx.DefaultLocale} {
		if lang := translations.Language(l); lang != "" {
			dup := false
			for _, have := range r.langs {
				dup = dup || have == lang
			}
			if !dup {
				r.langs = append(r.langs, lang)
			}
		}
	}
	r.tz = r.ctx.TimeZone
	if r.tz == "" {
		r.tz = "UTC"
	}
	if len(r.ctx.Translations) > 0 {
		r.tr = make(map[string]map[string]string, len(r.ctx.Translations))
		// Sorted so two tags of one language ("es", "es-MX") merge the same way
		// every time.
		keys := make([]string, 0, len(r.ctx.Translations))
		for k := range r.ctx.Translations {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			lang := translations.Language(k)
			if lang == "" {
				continue
			}
			if r.tr[lang] == nil {
				r.tr[lang] = map[string]string{}
			}
			for key, text := range r.ctx.Translations[k] {
				r.tr[lang][key] = text
			}
		}
	}
}

func (r *renderer) warn(code, format string, a ...any) *Error {
	e := newErr(code, format, a...)
	if r.opts.Strict {
		if r.err == nil {
			r.err = e
		}
		return e
	}
	if r.opts.OnWarning != nil {
		r.opts.OnWarning(Warning{Code: e.Code, Detail: e.Detail})
	}
	return e
}

// expandPartials replaces {{> name}} with the registered partial, recursively,
// bounded by depth and by the total number of expansions.
func (r *renderer) expandPartials(text string, depth int, stack []string) string {
	if !partialToken.MatchString(text) {
		return text
	}
	return partialToken.ReplaceAllStringFunc(text, func(tok string) string {
		if r.err != nil {
			return ""
		}
		name := partialToken.FindStringSubmatch(tok)[1]
		body, ok := r.opts.Partials[name]
		if !ok {
			// Legacy leaves what it does not understand; strict is an error.
			r.warn(CodePartialUnknown, "%q", name)
			if r.err != nil {
				return ""
			}
			return tok
		}
		for _, s := range stack {
			if s == name {
				r.err = newErr(CodePartialCycle, "%s -> %s", strings.Join(stack, " -> "), name)
				return ""
			}
		}
		if depth >= r.lim.MaxPartialDepth {
			r.err = newErr(CodePartialDepth, "%q nested deeper than %d", name, r.lim.MaxPartialDepth)
			return ""
		}
		r.expansions++
		if r.expansions > r.lim.MaxPartialExpansions {
			r.err = newErr(CodeLimitExceeded, "more than %d partial expansions", r.lim.MaxPartialExpansions)
			return ""
		}
		if len(body) > r.lim.MaxTemplateBytes {
			r.err = newErr(CodeTemplateTooLarge, "partial %q has %d bytes, limit %d", name, len(body), r.lim.MaxTemplateBytes)
			return ""
		}
		out := r.expandPartials(stripComments(body), depth+1, append(stack[:len(stack):len(stack)], name))
		if !r.charge(len(out)) {
			return ""
		}
		return out
	})
}

// rowsForBlock returns the rows of a named block. "line_items" falls back to
// Context.LineItems when the caller did not put it in Blocks.
func (r *renderer) rowsForBlock(name string) []map[string]any {
	if r.ctx.Blocks != nil {
		if rows, ok := r.ctx.Blocks[name]; ok {
			return rows
		}
	}
	if name == "line_items" {
		return r.ctx.LineItems
	}
	return nil
}

// renderItemRow renders one {{#<name>}} iteration: it resolves the item.*
// family against the row and leaves every other token for the global pass.
func (r *renderer) renderItemRow(inner string, item map[string]any) string {
	if sectionTag.MatchString(inner) {
		inner = r.sections(inner, item)
		if r.err != nil {
			return ""
		}
	}
	out := simpleToken.ReplaceAllStringFunc(inner, func(tok string) string {
		m := simpleToken.FindStringSubmatch(tok)
		if len(m) < 2 {
			return tok
		}
		key := m[1]
		if strings.HasPrefix(key, "item.") {
			res := escape(r.itemValue(item, strings.TrimPrefix(key, "item.")))
			if !r.charge(len(res)) {
				return ""
			}
			return res
		}
		if strings.HasPrefix(key, "fmt.") && strings.Contains(key, ".item.") {
			res := r.resolveToken(key, item)
			if !r.charge(len(res)) {
				return ""
			}
			return res
		}
		return tok // defer record.*/org.*/now to the global pass
	})
	out = urlToken.ReplaceAllStringFunc(out, func(tok string) string {
		m := urlToken.FindStringSubmatch(tok)
		if strings.HasPrefix(m[1], "item.") {
			return r.resolveURL(m[1], item)
		}
		return tok
	})
	return out
}

// itemValue is the legacy item[col], optionally walking nested objects.
func (r *renderer) itemValue(item map[string]any, col string) any {
	v, _ := getPath(item, col, r.opts.NestedPaths)
	return v
}

// getPath reads key from m. The whole key is tried first as one column name
// (the legacy lookup); when nested is true and it is absent, a dotted key
// walks nested objects.
func getPath(m map[string]any, key string, nested bool) (any, bool) {
	if m == nil {
		return nil, false
	}
	if v, ok := m[key]; ok {
		return v, true
	}
	if !nested || !strings.Contains(key, ".") {
		return nil, false
	}
	var cur any = m
	for _, seg := range strings.Split(key, ".") {
		switch t := cur.(type) {
		case map[string]any:
			next, ok := t[seg]
			if !ok {
				return nil, false
			}
			cur = next
		case map[string]string:
			next, ok := t[seg]
			if !ok {
				return nil, false
			}
			cur = next
		default:
			return nil, false
		}
	}
	return cur, true
}

// resolveToken maps a dotted token to its escaped string value. item is the
// current row inside a block, nil outside.
func (r *renderer) resolveToken(key string, item map[string]any) string {
	switch {
	case key == "now":
		return escapeString(r.ctx.Now.Format(nowLayout))
	case key == "line_items":
		// Bare convenience token: auto-table of every line item.
		return r.autoLineItems(r.ctx.LineItems)
	case strings.HasPrefix(key, "qr.record."):
		// {{qr.record.<field>}} -> the host's QR encoding of the field's value as
		// an image data: URI. An empty value, or no encoder, gives "".
		if r.opts.QR == nil {
			return ""
		}
		return r.qr(valueToString(r.ctx.Record[strings.TrimPrefix(key, "qr.record.")]))
	case strings.HasPrefix(key, "record."):
		v, _ := getPath(r.ctx.Record, strings.TrimPrefix(key, "record."), r.opts.NestedPaths)
		return escape(v)
	case strings.HasPrefix(key, "org.branding."):
		field := strings.TrimPrefix(key, "org.branding.")
		if r.ctx.Branding == nil {
			return ""
		}
		return escapeString(r.ctx.Branding[field])
	case strings.HasPrefix(key, "fmt."):
		return r.resolveFmt(key, item)
	case strings.HasPrefix(key, "t."):
		text, ok := r.translate(strings.TrimPrefix(key, "t."))
		if !ok {
			r.warn(CodeMissingTranslate, "%q for %v", strings.TrimPrefix(key, "t."), r.langs)
			return ""
		}
		return escapeString(text)
	case strings.HasPrefix(key, "company."), strings.HasPrefix(key, "market."), strings.HasPrefix(key, "brand."):
		v, _ := r.lookup(key, item)
		return escape(v)
	default:
		// Unknown namespace / stray item.* outside a block -> "".
		return ""
	}
}

// charge adds n bytes to the output budget SHARED by the whole render (blocks,
// rows, tokens, partials) and fails the render the moment it is exceeded, so a
// template that multiplies a value cannot build hundreds of megabytes before
// the final size check.
func (r *renderer) charge(n int) bool {
	if r.err != nil {
		return false
	}
	r.produced += n
	if r.produced > r.lim.MaxOutputBytes {
		r.err = newErr(CodeOutputTooLarge, "render exceeds %d bytes", r.lim.MaxOutputBytes)
		return false
	}
	return true
}

// qr encodes payload with the host encoder at most once per distinct payload
// per render (the cache), and at most MaxQRCodes distinct payloads: a PNG
// encoding is far more expensive than any other token.
func (r *renderer) qr(payload string) string {
	if res, ok := r.qrCache[payload]; ok {
		return res
	}
	if len(r.qrCache) >= r.lim.MaxQRCodes {
		r.err = newErr(CodeLimitExceeded, "more than %d distinct QR codes", r.lim.MaxQRCodes)
		return ""
	}
	res := escapeString(r.opts.QR(payload))
	if r.qrCache == nil {
		r.qrCache = map[string]string{}
	}
	r.qrCache[payload] = res
	return res
}

// translate finds key in the active language, then in the default one.
func (r *renderer) translate(key string) (string, bool) {
	for _, lang := range r.langs {
		if text, ok := r.tr[lang][key]; ok && text != "" {
			return text, true
		}
	}
	return "", false
}

// lookup resolves a variable path of the new syntax (sections, fmt.*, url):
// nested objects are always walked.
func (r *renderer) lookup(path string, item map[string]any) (any, bool) {
	switch {
	case path == "now":
		return r.ctx.Now, true
	case strings.HasPrefix(path, "record."):
		return getPath(r.ctx.Record, strings.TrimPrefix(path, "record."), true)
	case strings.HasPrefix(path, "item."):
		return getPath(item, strings.TrimPrefix(path, "item."), true)
	case strings.HasPrefix(path, "org.branding."):
		v, ok := r.ctx.Branding[strings.TrimPrefix(path, "org.branding.")]
		return v, ok
	case strings.HasPrefix(path, "company."):
		return getPath(r.ctx.Company, strings.TrimPrefix(path, "company."), true)
	case strings.HasPrefix(path, "market."):
		return getPath(r.ctx.Market, strings.TrimPrefix(path, "market."), true)
	case strings.HasPrefix(path, "brand."):
		return getPath(r.ctx.Brand, strings.TrimPrefix(path, "brand."), true)
	case strings.HasPrefix(path, "t."):
		text, ok := r.translate(strings.TrimPrefix(path, "t."))
		return text, ok
	}
	return nil, false
}

// autoLineItems renders the bare {{line_items}} token: one <tr> per row, one
// <td> per value, columns sorted for determinism.
func (r *renderer) autoLineItems(items []map[string]any) string {
	if len(items) > r.lim.MaxRowsPerBlock {
		r.err = newErr(CodeLimitExceeded, "line_items has %d rows, limit %d", len(items), r.lim.MaxRowsPerBlock)
		return ""
	}
	var b strings.Builder
	for _, item := range items {
		if r.err != nil {
			return ""
		}
		keys := make([]string, 0, len(item))
		for k := range item {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		b.WriteString("<tr>")
		for _, k := range keys {
			b.WriteString("<td>")
			b.WriteString(escape(item[k]))
			b.WriteString("</td>")
		}
		b.WriteString("</tr>")
	}
	return b.String()
}

// sections evaluates {{#path}}..{{/path}} and {{^path}}..{{/path}} over dotted
// variables, with correct nesting (the same name may nest in itself). It
// leaves the legacy record flags to the legacy pass. An unbalanced document
// is left untouched (lenient) or an error (strict).
func (r *renderer) sections(text string, item map[string]any) string {
	locs := sectionTag.FindAllStringSubmatchIndex(text, -1)
	type tag struct {
		start, end int
		kind       byte
		path       string
	}
	var tags []tag
	for _, l := range locs {
		path := text[l[4]:l[5]]
		if legacyFlag.MatchString(path) {
			continue
		}
		tags = append(tags, tag{l[0], l[1], text[l[2]], path})
	}
	if len(tags) == 0 {
		return text
	}
	// Validate balance and depth first, so a malformed document is untouched.
	var stack []string
	for _, t := range tags {
		if t.kind == '/' {
			if len(stack) == 0 || stack[len(stack)-1] != t.path {
				r.syntax("section {{/%s}} closes nothing", t.path)
				return text
			}
			stack = stack[:len(stack)-1]
			continue
		}
		stack = append(stack, t.path)
		if len(stack) > r.lim.MaxSectionDepth {
			r.err = newErr(CodeLimitExceeded, "sections nested deeper than %d", r.lim.MaxSectionDepth)
			return text
		}
	}
	if len(stack) != 0 {
		r.syntax("section {{#%s}} is never closed", stack[len(stack)-1])
		return text
	}

	var b strings.Builder
	var emit func(from, to int, tagFrom int) int
	// emit renders text[from:to] whose tags start at tags[tagFrom]; it returns
	// the index of the first tag it did not consume.
	emit = func(from, to int, tagFrom int) int {
		pos := from
		i := tagFrom
		for i < len(tags) && tags[i].start < to {
			t := tags[i]
			b.WriteString(text[pos:t.start])
			if t.kind == '/' { // only reached at depth 0 by construction
				pos = t.end
				i++
				continue
			}
			// Find the matching close.
			depth, j := 1, i+1
			for ; j < len(tags); j++ {
				if tags[j].path == t.path {
					if tags[j].kind == '/' {
						depth--
					} else {
						depth++
					}
					if depth == 0 {
						break
					}
				}
			}
			v, _ := r.lookup(t.path, item)
			show := truthyExt(v)
			if t.kind == '^' {
				show = !show
			}
			if show {
				emit(t.end, tags[j].start, i+1)
			}
			pos = tags[j].end
			i = j + 1
		}
		b.WriteString(text[pos:to])
		return i
	}
	emit(0, len(text), 0)
	return b.String()
}

func (r *renderer) syntax(format string, a ...any) {
	if r.opts.Strict {
		if r.err == nil {
			r.err = newErr(CodeSyntax, format, a...)
		}
		return
	}
	if r.opts.OnWarning != nil {
		e := newErr(CodeSyntax, format, a...)
		r.opts.OnWarning(Warning{Code: e.Code, Detail: e.Detail})
	}
}

// resolveURL is {{url <path>}}: the value, if it is safe as an image or link
// target, else "".
func (r *renderer) resolveURL(path string, item map[string]any) string {
	v, _ := r.lookup(path, item)
	s := strings.TrimSpace(valueToStringRaw(v))
	if s == "" {
		return ""
	}
	if !r.urlAllowed(s) {
		r.warn(CodeUnsafeURL, "%s", path)
		return ""
	}
	return neutralize(html.EscapeString(s))
}

// valueToStringRaw is valueToString without the date reformatting of strings:
// a URL is not a date.
func valueToStringRaw(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	if s, ok := v.(SafeHTML); ok {
		return string(s)
	}
	return valueToString(v)
}

func (r *renderer) urlAllowed(s string) bool {
	for _, c := range s {
		if c < 0x20 || c == 0x7f || c == '\\' {
			return false
		}
	}
	if dataURIImage.MatchString(s) {
		return true
	}
	lower := strings.ToLower(s)
	if i := strings.IndexByte(lower, ':'); i > 0 && !strings.ContainsAny(lower[:i], "/?#") {
		scheme := lower[:i]
		switch scheme {
		case "http", "https", "mailto", "tel":
		default:
			return false
		}
		for _, ok := range r.opts.URLSchemes {
			if strings.EqualFold(ok, scheme) {
				return true
			}
		}
		return false
	}
	// Relative path: no scheme, not protocol-relative, and never climbing out
	// of the base the host resolves it against ("../../etc/passwd").
	if strings.HasPrefix(s, "//") {
		return false
	}
	for _, seg := range strings.FieldsFunc(s, func(c rune) bool { return c == '/' || c == '?' || c == '#' }) {
		if seg == ".." || seg == "." {
			return false
		}
	}
	return true
}

// timeOf converts a document date value to a time and whether it is a bare
// calendar date (no clock, no zone: shown as is, never shifted by the zone).
func timeOf(v any) (t time.Time, dateOnly bool, ok bool) {
	switch x := v.(type) {
	case time.Time:
		return x, false, !x.IsZero()
	case *time.Time:
		if x == nil {
			return time.Time{}, false, false
		}
		return *x, false, !x.IsZero()
	case string:
		s := strings.TrimSpace(x)
		if p, err := time.Parse(time.RFC3339Nano, s); err == nil {
			return p, false, true
		}
		if p, err := time.Parse("2006-01-02", s); err == nil {
			return p, true, true
		}
	}
	return time.Time{}, false, false
}
