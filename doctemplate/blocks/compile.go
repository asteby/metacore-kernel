package blocks

import (
	"fmt"
	"html"
	"strings"

	"github.com/asteby/metacore-kernel/doctemplate"
	"github.com/asteby/metacore-kernel/translations"
)

// Selector is what the compiler needs to decide, at compile time, which text
// and which blocks a document has for ONE market, language and currency.
type Selector struct {
	// Market is the market code ("mx", "us") matched by when.market.
	Market string
	// Locale is the active BCP 47 locale ("es-MX"): picks the language of
	// every I18n text and is matched by when.locale.
	Locale string
	// DefaultLocale is the market default language: the fallback of every
	// I18n text when Locale has no entry.
	DefaultLocale string
	// Currency is the document currency, matched by when.currency.
	Currency string
}

// Compiled is the result of Compile.
type Compiled struct {
	// Template is the doctemplate source. Render it with doctemplate.Hydrate
	// and Options.NestedPaths = true (Render does).
	Template string
	// Lang is the language of the document: the lang attribute of <html>.
	Lang string
	// Paper is the document's paper size.
	Paper string
}

// SelectorFor derives the Selector of a hydration context: Market from
// Market["code"], Locale/DefaultLocale as given, Currency from CurrencyCode or
// the record's currency_code.
func SelectorFor(ctx doctemplate.Context) Selector {
	sel := Selector{Locale: ctx.Locale, DefaultLocale: ctx.DefaultLocale, Currency: ctx.CurrencyCode}
	if m, ok := ctx.Market["code"].(string); ok {
		sel.Market = m
	}
	if sel.Currency == "" {
		if c, ok := ctx.Record["currency_code"].(string); ok {
			sel.Currency = c
		}
	}
	return sel
}

// Render compiles d for the context's market, language and currency and
// hydrates it. It is the one call a host needs for a document made of blocks.
// opts.NestedPaths is forced on (documents address nested fields).
func Render(d *Doc, ctx doctemplate.Context, opts doctemplate.Options) (string, error) {
	c, err := Compile(d, SelectorFor(ctx))
	if err != nil {
		return "", err
	}
	opts.NestedPaths = true
	if opts.Limits.MaxTemplateBytes == 0 && len(c.Template) > doctemplate.DefaultMaxTemplateBytes {
		// The template is generated from a validated document, not authored
		// text: its size is bounded by the document bounds, not by the author
		// limit.
		opts.Limits.MaxTemplateBytes = len(c.Template)
	}
	return doctemplate.Hydrate(c.Template, ctx, opts)
}

// Compile turns a document into a doctemplate template for one Selector. It
// is pure and deterministic. A document that does not pass ValidateDoc is
// refused with a *ValidationError.
func Compile(d *Doc, sel Selector) (Compiled, error) {
	if d == nil {
		return Compiled{}, &ValidationError{Problems: []string{"document is nil"}}
	}
	if problems := validateDoc(d); len(problems) > 0 {
		return Compiled{}, &ValidationError{Problems: problems}
	}
	c := &compiler{sel: sel}
	c.lang = c.pickLang(d)
	c.fallback = translations.Language(sel.DefaultLocale)

	var body strings.Builder
	for _, b := range d.Blocks {
		if !matches(b.condition(), sel) {
			continue
		}
		body.WriteString(c.block(b))
	}
	title := "Document"
	if t, ok := c.line(d.Title); ok {
		title = t
	}

	var out strings.Builder
	out.WriteString("<!DOCTYPE html>\n<html lang=\"")
	out.WriteString(html.EscapeString(c.lang))
	out.WriteString("\">\n<head>\n<meta charset=\"utf-8\">\n<meta name=\"viewport\" content=\"width=device-width, initial-scale=1\">\n<title>")
	out.WriteString(title)
	out.WriteString("</title>\n<style>\n")
	out.WriteString(css(d))
	out.WriteString("</style>\n</head>\n<body class=\"paper-")
	out.WriteString(strings.ToLower(d.Paper))
	out.WriteString("\">\n<main class=\"doc\">\n")
	out.WriteString(body.String())
	out.WriteString("</main>\n</body>\n</html>\n")
	return Compiled{Template: out.String(), Lang: c.lang, Paper: d.Paper}, nil
}

type compiler struct {
	sel      Selector
	lang     string // document language
	fallback string // market default language
}

// pickLang chooses the document language: the locale's, else the market
// default's, restricted to the document's allow-list when it has one.
func (c *compiler) pickLang(d *Doc) string {
	allowed := map[string]bool{}
	for _, l := range d.Locales {
		allowed[translations.Language(l)] = true
	}
	for _, cand := range []string{c.sel.Locale, c.sel.DefaultLocale} {
		l := translations.Language(cand)
		if l != "" && (len(allowed) == 0 || allowed[l]) {
			return l
		}
	}
	if len(d.Locales) > 0 {
		return translations.Language(d.Locales[0])
	}
	return "en"
}

// esc writes author text: HTML-escaped, and unable to form a template token
// (every "{" becomes its character reference), so a document can never reach
// into the record by writing "{{record.x}}".
func esc(s string) string {
	return strings.ReplaceAll(html.EscapeString(s), "{", "&#123;")
}

// escLine is esc for a value that goes in an attribute or the <title>: line
// breaks collapse to a space (a <br> there would be literal text).
func escLine(s string) string {
	return esc(strings.Join(strings.Fields(s), " "))
}

// escText is esc for multi-line text: line breaks become <br>.
func escText(s string) string {
	s = strings.ReplaceAll(strings.ReplaceAll(s, "\r\n", "\n"), "\r", "\n")
	return strings.ReplaceAll(esc(s), "\n", "<br>")
}

// text resolves an I18n to a template fragment: an escaped literal, or the
// {{t.<key>}} token of a reference. ok is false for an empty value.
func (c *compiler) text(v I18n) (string, bool) { return c.resolve(v, escText) }

// line is text for an attribute or the <title>: a single line.
func (c *compiler) line(v I18n) (string, bool) { return c.resolve(v, escLine) }

func (c *compiler) resolve(v I18n, esc func(string) string) (string, bool) {
	if v.Ref != "" {
		return "{{t." + v.Ref + "}}", true
	}
	s, ok := v.Resolve(c.lang, c.fallback)
	if !ok {
		return "", false
	}
	return esc(s), true
}

// matches evaluates a block condition against the selector.
func matches(w *When, sel Selector) bool {
	if w == nil {
		return true
	}
	return listHas(w.Market, sel.Market) &&
		listHas(w.Currency, sel.Currency) &&
		localeHas(w.Locale, sel.Locale, sel.DefaultLocale)
}

func listHas(list []string, v string) bool {
	if len(list) == 0 {
		return true
	}
	for _, x := range list {
		if strings.EqualFold(strings.TrimSpace(x), strings.TrimSpace(v)) {
			return true
		}
	}
	return false
}

// localeHas: an entry "es" matches any es-* locale; an entry "es-MX" matches
// only es-MX. With no active locale the market default stands in.
func localeHas(list []string, locale, def string) bool {
	if len(list) == 0 {
		return true
	}
	active := locale
	if strings.TrimSpace(active) == "" {
		active = def
	}
	norm := func(s string) string {
		return strings.ToLower(strings.ReplaceAll(strings.TrimSpace(s), "_", "-"))
	}
	a := norm(active)
	for _, x := range list {
		n := norm(x)
		if n == a || (!strings.Contains(n, "-") && n == translations.Language(a)) {
			return true
		}
	}
	return false
}

func (c *compiler) block(b Block) string {
	switch x := b.(type) {
	case *HeaderBlock:
		return c.header(x)
	case *FieldsBlock:
		return c.fields(x)
	case *LinesBlock:
		return c.lines(x)
	case *TotalsBlock:
		return c.totals(x)
	case *QRBlock:
		return c.qr(x)
	case *TextBlock:
		return c.textBlock(x)
	case *LegalFooterBlock:
		return c.legalFooter(x)
	case *SpacerBlock:
		size := x.Size
		if size == "" {
			size = "md"
		}
		return `<div class="spacer spacer-` + size + `" aria-hidden="true"></div>` + "\n"
	}
	return ""
}

// valueToken is the template token of a path in a format.
func valueToken(path, format string) string {
	switch format {
	case FormatMoney:
		return "{{fmt.money." + path + "}}"
	case FormatDate:
		return "{{fmt.date." + path + "}}"
	case FormatDateTime:
		return "{{fmt.datetime." + path + "}}"
	}
	return "{{" + path + "}}"
}

func cellClass(format string) string {
	if format == FormatMoney {
		return ` class="num"`
	}
	return ""
}

// section wraps inner in {{#path}}..{{/path}} so a blank value prints nothing.
func section(path, inner string) string {
	return "{{#" + path + "}}" + inner + "{{/" + path + "}}"
}

var defaultHeaderShow = []string{"name", "legal_name", "tax_id", "address", "phone"}
var defaultFooterShow = []string{"legal_name", "tax_id", "address"}

func (c *compiler) companyLines(show []string) string {
	var b strings.Builder
	for _, f := range show {
		switch f {
		case "name":
			b.WriteString(section("company.name", `<p class="company-name">{{company.name}}</p>`))
		case "tax_id":
			b.WriteString(section("company.tax_id", `<p class="company-line">`+section("company.tax_id_name", `{{company.tax_id_name}} `)+`{{company.tax_id}}</p>`))
		default:
			b.WriteString(section("company."+f, `<p class="company-line">{{company.`+f+`}}</p>`))
		}
	}
	return b.String()
}

func (c *compiler) header(h *HeaderBlock) string {
	show := h.Show
	if len(show) == 0 {
		show = defaultHeaderShow
	}
	var b strings.Builder
	b.WriteString("<header class=\"doc-header\">")
	if h.Logo == nil || *h.Logo {
		b.WriteString(section("brand.logo_url", `<img class="logo" src="{{url brand.logo_url}}" alt="{{company.name}}">`))
	}
	b.WriteString(`<div class="company">`)
	b.WriteString(c.companyLines(show))
	b.WriteString("</div>")
	if t, ok := c.text(h.Title); ok {
		b.WriteString(`<h1 class="doc-title">` + t + `</h1>`)
	}
	b.WriteString("</header>\n")
	return b.String()
}

func (c *compiler) legalFooter(f *LegalFooterBlock) string {
	show := f.Show
	if len(show) == 0 {
		show = defaultFooterShow
	}
	var b strings.Builder
	b.WriteString("<footer class=\"doc-footer\">")
	b.WriteString(c.companyLines(show))
	if t, ok := c.text(f.Text); ok {
		b.WriteString(`<p class="legal-text">` + t + `</p>`)
	}
	b.WriteString("</footer>\n")
	return b.String()
}

func (c *compiler) label(v I18n) string {
	t, _ := c.text(v)
	return t
}

func (c *compiler) fields(f *FieldsBlock) string {
	rows := func(items []Field) string {
		var b strings.Builder
		b.WriteString(`<table class="fields"><tbody>`)
		for _, it := range items {
			b.WriteString(`<tr><th scope="row">` + c.label(it.Label) + `</th><td` + cellClass(it.Format) + `>` + valueToken(it.Path, it.Format) + `</td></tr>`)
		}
		b.WriteString("</tbody></table>")
		return b.String()
	}
	if f.Columns == 2 && len(f.Items) > 1 {
		half := (len(f.Items) + 1) / 2
		return `<div class="cols-2">` + rows(f.Items[:half]) + rows(f.Items[half:]) + "</div>\n"
	}
	return rows(f.Items) + "\n"
}

func (c *compiler) lines(l *LinesBlock) string {
	source := l.Source
	if source == "" {
		source = "line_items"
	}
	var b strings.Builder
	b.WriteString(`<table class="lines">`)
	if t, ok := c.text(l.Caption); ok {
		b.WriteString("<caption>" + t + "</caption>")
	}
	b.WriteString("<thead><tr>")
	for _, col := range l.Columns {
		b.WriteString(`<th scope="col"` + cellClass(col.Format) + `>` + c.label(col.Label) + `</th>`)
	}
	b.WriteString("</tr></thead><tbody>{{#" + source + "}}<tr>")
	for _, col := range l.Columns {
		b.WriteString(`<td` + cellClass(col.Format) + `>` + valueToken("item."+col.Path, col.Format) + `</td>`)
	}
	b.WriteString("</tr>{{/" + source + "}}</tbody></table>\n")
	return b.String()
}

func (c *compiler) totals(t *TotalsBlock) string {
	var b strings.Builder
	b.WriteString(`<table class="totals"><tbody>`)
	for _, r := range t.Rows {
		cls := ""
		if r.Emphasis {
			cls = ` class="emph"`
		}
		b.WriteString(`<tr` + cls + `><th scope="row">` + c.label(r.Label) + `</th><td class="num">` + valueToken(r.Path, r.Format) + `</td></tr>`)
	}
	b.WriteString("</tbody></table>\n")
	return b.String()
}

func (c *compiler) qr(q *QRBlock) string {
	alt := "QR"
	if t, ok := c.line(q.Caption); ok {
		alt = t
	}
	field := strings.TrimPrefix(q.Path, "record.")
	cap := ""
	if t, ok := c.text(q.Caption); ok {
		cap = `<figcaption>` + t + `</figcaption>`
	}
	inner := `<figure class="qr"><img src="{{qr.record.` + field + `}}" alt="` + alt + `" width="120" height="120">` + cap + `</figure>`
	return section(q.Path, inner) + "\n"
}

func (c *compiler) textBlock(t *TextBlock) string {
	body, _ := c.text(t.Text)
	switch t.Style {
	case "heading":
		return `<h2 class="text-heading">` + body + "</h2>\n"
	case "small":
		return `<p class="text text-small">` + body + "</p>\n"
	}
	return `<p class="text">` + body + "</p>\n"
}

// DefaultPartials are the shared partials a host can register for plain HTML
// templates: {{> header}} (logo and company) and {{> legal_footer}} (legal
// identity of the issuer). They are produced by the same code as the header
// and legal_footer blocks, so a document made of blocks and a hand written
// template print the same.
func DefaultPartials() doctemplate.Partials {
	c := &compiler{lang: "en"}
	return doctemplate.Partials{
		"header":       c.header(&HeaderBlock{}),
		"legal_footer": c.legalFooter(&LegalFooterBlock{}),
	}
}

var fontStacks = map[string]string{
	"sans":  `system-ui, -apple-system, "Segoe UI", Roboto, "Helvetica Neue", Arial, sans-serif`,
	"serif": `Georgia, "Times New Roman", Times, serif`,
	"mono":  `ui-monospace, "SFMono-Regular", Menlo, Consolas, monospace`,
}

// css is the stylesheet of a document: a fixed template where only the paper
// size and two validated theme values vary. No @import, no url(), no fonts
// fetched: nothing leaves the page.
func css(d *Doc) string {
	accent, font := "#0f766e", "sans"
	if d.Theme != nil {
		if d.Theme.Accent != "" {
			accent = d.Theme.Accent
		}
		if d.Theme.Font != "" {
			font = d.Theme.Font
		}
	}
	page, base, width := "A4", "10.5pt", "auto"
	switch d.Paper {
	case PaperLetter:
		page = "letter"
	case PaperTicket80:
		page, base, width = "80mm auto", "9pt", "74mm"
	}
	margin := "14mm"
	if d.Paper == PaperTicket80 {
		margin = "3mm"
	}
	return fmt.Sprintf(`@page { size: %s; margin: %s; }
:root { --accent: %s; }
* { box-sizing: border-box; }
body { margin: 0; color: #111; font-family: %s; font-size: %s; line-height: 1.4; }
.doc { width: %s; margin: 0 auto; }
.doc-header { display: flex; flex-wrap: wrap; gap: 12px; align-items: center; margin-bottom: 12px; border-bottom: 2px solid var(--accent); padding-bottom: 8px; }
.logo { max-height: 64px; max-width: 160px; }
.company-name { margin: 0; font-weight: 700; font-size: 1.2em; }
.company-line { margin: 0; color: #444; }
.doc-title { flex-basis: 100%%; margin: 4px 0 0; font-size: 1.4em; color: var(--accent); }
table { width: 100%%; border-collapse: collapse; margin: 8px 0; }
caption { text-align: left; font-weight: 700; padding-bottom: 4px; }
th, td { padding: 4px 6px; text-align: left; vertical-align: top; }
.lines thead th { background: var(--accent); color: #fff; }
.lines tbody td { border-bottom: 1px solid #ddd; }
.fields th { width: 35%%; font-weight: 600; color: #444; }
.cols-2 { display: flex; gap: 16px; }
.cols-2 table { flex: 1; }
.num { text-align: right; font-variant-numeric: tabular-nums; }
.totals { width: auto; margin-left: auto; min-width: 45%%; }
.totals th { font-weight: 600; text-align: right; }
.totals .emph th, .totals .emph td { font-weight: 700; border-top: 2px solid var(--accent); }
.text { margin: 8px 0; }
.text-small { font-size: 0.85em; color: #444; }
.text-heading { margin: 12px 0 4px; color: var(--accent); }
.qr { margin: 8px 0; text-align: center; }
.qr img { display: block; margin: 0 auto; }
.spacer-sm { height: 6px; } .spacer-md { height: 14px; } .spacer-lg { height: 28px; }
.doc-footer { margin-top: 16px; border-top: 1px solid #ccc; padding-top: 6px; font-size: 0.85em; color: #444; }
.legal-text { margin: 4px 0 0; }
`, page, margin, accent, fontStacks[font], base, width)
}
