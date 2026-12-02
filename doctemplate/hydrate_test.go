package doctemplate

import (
	"errors"
	"github.com/asteby/metacore-kernel/money"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func mustHydrate(t *testing.T, tmpl string, ctx Context, opts Options) string {
	t.Helper()
	out, err := Hydrate(tmpl, ctx, opts)
	if err != nil {
		t.Fatalf("Hydrate: %v", err)
	}
	return out
}

func TestTranslationsFallBackToTheMarketDefaultLanguage(t *testing.T) {
	ctx := Context{
		Locale: "fr-CA", DefaultLocale: "es-MX",
		Translations: map[string]map[string]string{
			"es":    {"total": "Total", "thanks": "Gracias"},
			"fr-CA": {"total": "Total (fr)"}, // region tag normalizes to "fr"
		},
	}
	got := mustHydrate(t, "{{t.total}}|{{t.thanks}}|{{t.absent}}", ctx, Options{})
	if got != "Total (fr)|Gracias|" {
		t.Fatalf("got %q", got)
	}
	// Active language wins over the default one.
	ctx.Locale = "es"
	if got := mustHydrate(t, "{{t.total}}", ctx, Options{}); got != "Total" {
		t.Fatalf("got %q", got)
	}
}

func TestTranslationTextIsEscapedAndNeverATemplate(t *testing.T) {
	ctx := Context{Locale: "en", Translations: map[string]map[string]string{"en": {
		"a": `<b>"hi" & bye</b>`, "b": "{{record.secret}}",
	}}, Record: map[string]any{"secret": "S3CRET"}}
	got := mustHydrate(t, "{{t.a}}|{{t.b}}", ctx, Options{})
	if strings.Contains(got, "S3CRET") || strings.Contains(got, "<b>") {
		t.Fatalf("translation was interpreted: %q", got)
	}
	if !strings.Contains(got, "&lt;b&gt;") || !strings.Contains(got, "&#123;&#123;record.secret}}") {
		t.Fatalf("got %q", got)
	}
}

func TestMissingTranslationStrictVsLenient(t *testing.T) {
	var warned []Warning
	out, err := Hydrate("[{{t.nope}}]", Context{Locale: "en"}, Options{OnWarning: func(w Warning) { warned = append(warned, w) }})
	if err != nil || out != "[]" || len(warned) != 1 || warned[0].Code != CodeMissingTranslate {
		t.Fatalf("lenient: %q %v %v", out, err, warned)
	}
	_, err = Hydrate("[{{t.nope}}]", Context{Locale: "en"}, Options{Strict: true})
	if !errors.Is(err, ErrMissingTranslate) {
		t.Fatalf("strict: %v", err)
	}
}

func TestMoneyUsesTheDocumentCurrencyAndLocale(t *testing.T) {
	rec := map[string]any{"total": 1234567.891, "tiny": "0.1", "whole": 5.0, "yen": 1999.6, "bad": "12,5", "none": nil}
	cases := []struct {
		locale, currency, tmpl, want string
	}{
		{"en-US", "USD", "{{fmt.money.record.total}}", "$1,234,567.89"},
		{"es-MX", "MXN", "{{fmt.money.record.total}}", "$1,234,567.89"},
		{"es-ES", "EUR", "{{fmt.money.record.total}}", "1.234.567,89 €"},
		{"en-US", "EUR", "{{fmt.money.record.tiny}}", "€0.10"},
		{"en-US", "JPY", "{{fmt.money.record.yen}}", "JPY 2,000"},
		{"en-US", "KWD", "{{fmt.money.record.whole}}", "KWD 5.000"},
		{"en", "MXN", "{{fmt.money.record.whole}}", "MXN 5.00"}, // no country: no ambiguous symbol
		{"es-MX", "MXN", "[{{fmt.money.record.none}}]", "[]"},
		{"es-MX", "MXN", "[{{fmt.money.record.missing}}]", "[]"},
		{"es-MX", "MXN", "[{{fmt.money.record.bad}}]", "[]"},
	}
	for _, c := range cases {
		got := mustHydrate(t, c.tmpl, Context{Record: rec, Locale: c.locale, CurrencyCode: c.currency}, Options{})
		if got != c.want {
			t.Errorf("%s %s %s: got %q want %q", c.locale, c.currency, c.tmpl, got, c.want)
		}
	}
}

func TestMoneyCurrencyFallbackAndNoConversion(t *testing.T) {
	// No Context.CurrencyCode: the document's own currency_code column.
	got := mustHydrate(t, "{{fmt.money.record.total}}", Context{
		Record: map[string]any{"total": "10", "currency_code": "usd"}, Locale: "en-US",
	}, Options{})
	if got != "$10.00" {
		t.Fatalf("got %q", got)
	}
	// A value that carries its own currency is written in it, not converted.
	got = mustHydrate(t, "{{fmt.money.record.price}}", Context{
		Record: map[string]any{"price": map[string]any{"amount": "10", "currency_code": "EUR"}}, Locale: "en-US", CurrencyCode: "USD",
	}, Options{})
	if got != "€10.00" {
		t.Fatalf("got %q", got)
	}
	// No currency at all: blank (lenient), error (strict).
	if got := mustHydrate(t, "[{{fmt.money.record.total}}]", Context{Record: map[string]any{"total": 1}}, Options{}); got != "[]" {
		t.Fatalf("got %q", got)
	}
	if _, err := Hydrate("{{fmt.money.record.total}}", Context{Record: map[string]any{"total": 1}}, Options{Strict: true}); !errors.Is(err, ErrFormat) {
		t.Fatalf("strict: %v", err)
	}
}

func TestMoneyFloatsAreExactDecimals(t *testing.T) {
	got := mustHydrate(t, "{{fmt.money.item.p}}", Context{Locale: "en-US", CurrencyCode: "USD", LineItems: nil}, Options{})
	if got != "" {
		t.Fatalf("stray item token: %q", got)
	}
	got = mustHydrate(t, "{{#line_items}}{{fmt.money.item.p}};{{/line_items}}", Context{
		Locale: "en-US", CurrencyCode: "USD",
		LineItems: []map[string]any{{"p": 0.1 + 0.2}, {"p": 1.005}, {"p": 2.675}},
	}, Options{})
	// 0.30000000000000004 rounds to 0.30; 1.005 and 2.675 round half away from zero.
	if got != "$0.30;$1.01;$2.68;" {
		t.Fatalf("got %q", got)
	}
}

func TestDatesUseTheDocumentTimeZone(t *testing.T) {
	rec := map[string]any{
		"at":   "2026-01-01T03:30:00Z", // Dec 31 21:30 in Mexico City
		"day":  "2026-01-01",           // a calendar day: never shifted
		"when": time.Date(2026, 3, 14, 18, 30, 0, 0, time.UTC),
		"bad":  "yesterday",
	}
	mx := Context{Record: rec, Locale: "es-MX", TimeZone: "America/Mexico_City"}
	cases := []struct{ tmpl, want string }{
		{"{{fmt.date.record.at}}", "31 de diciembre de 2025"},
		{"{{fmt.datetime.record.at}}", "31 de diciembre de 2025, 21:30 CST"},
		{"{{fmt.date.record.day}}", "1 de enero de 2026"},
		{"{{fmt.datetime.record.day}}", "1 de enero de 2026"},
		{"{{fmt.date.record.when}}", "14 de marzo de 2026"},
		{"[{{fmt.date.record.bad}}]", "[]"},
		{"{{fmt.date.now}}", "14 de marzo de 2026"},
	}
	mx.Now = time.Date(2026, 3, 14, 20, 0, 0, 0, time.UTC)
	for _, c := range cases {
		if got := mustHydrate(t, c.tmpl, mx, Options{}); got != c.want {
			t.Errorf("%s: got %q want %q", c.tmpl, got, c.want)
		}
	}
	us := Context{Record: rec, Locale: "en-US", TimeZone: "America/New_York"}
	if got := mustHydrate(t, "{{fmt.date.record.at}}", us, Options{}); got != "December 31, 2025" {
		t.Fatalf("got %q", got)
	}
	// Default zone is UTC.
	if got := mustHydrate(t, "{{fmt.date.record.at}}", Context{Record: rec, Locale: "en"}, Options{}); got != "January 1, 2026" {
		t.Fatalf("got %q", got)
	}
}

func TestBadTimeZoneFailsInBothModes(t *testing.T) {
	ctx := Context{Record: map[string]any{"at": "2026-01-01T00:00:00Z"}, TimeZone: "Mars/Olympus"}
	for _, strict := range []bool{false, true} {
		if _, err := Hydrate("{{fmt.date.record.at}}", ctx, Options{Strict: strict}); !errors.Is(err, ErrTimeZone) {
			t.Fatalf("strict=%v: %v", strict, err)
		}
	}
}

func TestCompanyMarketBrandAndNestedPaths(t *testing.T) {
	ctx := Context{
		Company: map[string]any{"legal_name": "Acme & Sons", "address": map[string]any{"city": "Leon"}},
		Market:  map[string]any{"code": "mx"},
		Brand:   map[string]any{"logo_url": "x.png"},
		Record:  map[string]any{"customer": map[string]any{"tax_id": "T-1", "label": "Cust"}},
	}
	got := mustHydrate(t, "{{company.legal_name}}|{{company.address.city}}|{{market.code}}|{{brand.logo_url}}|{{company.nope}}", ctx, Options{})
	if got != "Acme &amp; Sons|Leon|mx|x.png|" {
		t.Fatalf("got %q", got)
	}
	// Plain record tokens keep the legacy flat lookup unless asked.
	if got := mustHydrate(t, "{{record.customer.tax_id}}", ctx, Options{}); got != "" {
		t.Fatalf("legacy flat lookup changed: %q", got)
	}
	if got := mustHydrate(t, "{{record.customer.tax_id}}", ctx, Options{NestedPaths: true}); got != "T-1" {
		t.Fatalf("nested: %q", got)
	}
	// fmt.* and sections always walk.
	if got := mustHydrate(t, "{{#record.customer.tax_id}}has{{/record.customer.tax_id}}", ctx, Options{}); got != "has" {
		t.Fatalf("section: %q", got)
	}
}

func TestSectionsOverAnyVariableNestAndInvert(t *testing.T) {
	ctx := Context{
		Company: map[string]any{"tax_id": "X1", "phone": ""},
		Market:  map[string]any{"code": "mx"},
		Record:  map[string]any{"flag": true},
	}
	tmpl := "{{#company.tax_id}}A{{#company.tax_id}}B{{/company.tax_id}}C{{/company.tax_id}}" +
		"{{#company.phone}}P{{/company.phone}}{{^company.phone}}noP{{/company.phone}}" +
		"{{#market.code}}[{{market.code}}]{{/market.code}}{{^market.code}}none{{/market.code}}" +
		"{{#record.flag}}legacy{{/record.flag}}"
	if got := mustHydrate(t, tmpl, ctx, Options{}); got != "ABCnoP[mx]legacy" {
		t.Fatalf("got %q", got)
	}
}

func TestSectionsInsideRowsSeeTheRow(t *testing.T) {
	ctx := Context{LineItems: []map[string]any{{"n": "a", "d": map[string]any{"x": "1"}}, {"n": "b"}}}
	got := mustHydrate(t, "{{#line_items}}{{item.n}}{{#item.d.x}}+{{item.d.x}}{{/item.d.x}}{{^item.d.x}}-{{/item.d.x}};{{/line_items}}", ctx, Options{NestedPaths: true})
	if got != "a+1;b-;" {
		t.Fatalf("got %q", got)
	}
}

func TestUnbalancedSectionsLeftUntouchedOrStrictError(t *testing.T) {
	tmpl := "{{#company.a}}open"
	if got := mustHydrate(t, tmpl, Context{}, Options{}); got != tmpl {
		t.Fatalf("lenient: %q", got)
	}
	if _, err := Hydrate(tmpl, Context{}, Options{Strict: true}); !errors.Is(err, ErrSyntax) {
		t.Fatalf("strict: %v", err)
	}
	if _, err := Hydrate("{{#company.a}}{{#company.b}}{{/company.a}}{{/company.b}}", Context{}, Options{Strict: true}); !errors.Is(err, ErrSyntax) {
		t.Fatalf("crossed: %v", err)
	}
}

func TestSectionDepthIsBounded(t *testing.T) {
	var b strings.Builder
	for i := 0; i < 40; i++ {
		b.WriteString("{{#company.a}}")
	}
	for i := 0; i < 40; i++ {
		b.WriteString("{{/company.a}}")
	}
	if _, err := Hydrate(b.String(), Context{Company: map[string]any{"a": true}}, Options{}); !errors.Is(err, ErrLimitExceeded) {
		t.Fatalf("got %v", err)
	}
}

func TestValuesAreEscapedAndOnlyTheHostCanMarkSafeHTML(t *testing.T) {
	ctx := Context{Record: map[string]any{
		"name":  `<script>alert("x")</script>`,
		"trust": SafeHTML("<b>ok</b>"),
	}, Company: map[string]any{"bio": SafeHTML("<i>c</i>")}}
	got := mustHydrate(t, "{{record.name}}|{{record.trust}}|{{company.bio}}", ctx, Options{})
	if got != "&lt;script&gt;alert(&#34;x&#34;)&lt;/script&gt;|<b>ok</b>|<i>c</i>" {
		t.Fatalf("got %q", got)
	}
	// A template cannot ask for raw output: there is no such syntax.
	for _, raw := range []string{"{{{record.name}}}", "{{raw record.name}}", "{{& record.name}}"} {
		if strings.Contains(mustHydrate(t, raw, ctx, Options{}), "<script>") {
			t.Fatalf("%s emitted raw HTML", raw)
		}
	}
}

func TestDataCannotInjectTemplateSyntax(t *testing.T) {
	ctx := Context{
		Record: map[string]any{"a": "{{record.secret}}", "secret": "S3CRET", "left": "{", "right": "{record.secret}}"},
		LineItems: []map[string]any{
			{"v": "{{record.secret}}"}, {"v": "{"}, {"v": "{record.secret}}"},
		},
	}
	got := mustHydrate(t, "{{record.a}}|{{record.left}}{{record.right}}|{{#line_items}}<{{item.v}}>{{/line_items}}|{{line_items}}", ctx, Options{})
	if strings.Contains(got, "S3CRET") {
		t.Fatalf("data became a template: %q", got)
	}
}

func TestPartials(t *testing.T) {
	opts := Options{Partials: Partials{
		"header":       "<h1>{{company.name}}</h1>{{> legal_footer}}",
		"legal_footer": "<!-- gone --><small>{{t.legal}}</small>",
	}}
	ctx := Context{Company: map[string]any{"name": "Acme"}, Locale: "en", Translations: map[string]map[string]string{"en": {"legal": "All rights"}}}
	got := mustHydrate(t, "{{> header}}<p>{{>header}}</p>", ctx, opts)
	want := "<h1>Acme</h1><small>All rights</small><p><h1>Acme</h1><small>All rights</small></p>"
	if got != want {
		t.Fatalf("got %q", got)
	}
	// A partial sees block rows? No: partials expand before blocks, so a block
	// inside a partial works like one in the template.
	opts.Partials["rows"] = "{{#line_items}}[{{item.n}}]{{/line_items}}"
	ctx.LineItems = []map[string]any{{"n": "1"}, {"n": "2"}}
	if got := mustHydrate(t, "{{> rows}}", ctx, opts); got != "[1][2]" {
		t.Fatalf("got %q", got)
	}
}

func TestPartialUnknownCycleDepthAndExpansions(t *testing.T) {
	// Unknown: left as the legacy engine leaves what it does not understand.
	if got := mustHydrate(t, "a{{> nope}}b", Context{}, Options{}); got != "a{{> nope}}b" {
		t.Fatalf("lenient: %q", got)
	}
	if _, err := Hydrate("{{> nope}}", Context{}, Options{Strict: true}); !errors.Is(err, ErrPartialUnknown) {
		t.Fatalf("strict: %v", err)
	}
	// Cycle.
	_, err := Hydrate("{{> a}}", Context{}, Options{Partials: Partials{"a": "x{{> b}}", "b": "{{> a}}"}})
	if !errors.Is(err, ErrPartialCycle) {
		t.Fatalf("cycle: %v", err)
	}
	// Self cycle.
	_, err = Hydrate("{{> a}}", Context{}, Options{Partials: Partials{"a": "{{> a}}"}})
	if !errors.Is(err, ErrPartialCycle) {
		t.Fatalf("self: %v", err)
	}
	// Depth: a chain of 12 distinct partials.
	chain := Partials{}
	for i := 0; i < 12; i++ {
		chain["p"+strconv.Itoa(i)] = "{{> p" + strconv.Itoa(i+1) + "}}"
	}
	chain["p12"] = "end"
	if _, err = Hydrate("{{> p0}}", Context{}, Options{Partials: chain}); !errors.Is(err, ErrPartialDepth) {
		t.Fatalf("depth: %v", err)
	}
	// Expansion bomb: every level doubles. Depth 8 would be 2^8 = 256 leaves;
	// a lower cap stops it.
	bomb := Partials{}
	for i := 0; i < 7; i++ {
		bomb["b"+strconv.Itoa(i)] = "{{> b" + strconv.Itoa(i+1) + "}}{{> b" + strconv.Itoa(i+1) + "}}"
	}
	bomb["b7"] = "x"
	_, err = Hydrate("{{> b0}}", Context{}, Options{Partials: bomb, Limits: Limits{MaxPartialExpansions: 50}})
	if !errors.Is(err, ErrLimitExceeded) {
		t.Fatalf("bomb: %v", err)
	}
	// Output bomb through size.
	big := Partials{"a": strings.Repeat("y", 1000) + "{{> b}}{{> b}}", "b": strings.Repeat("z", 1000)}
	_, err = Hydrate("{{> a}}", Context{}, Options{Partials: big, Limits: Limits{MaxOutputBytes: 2000}})
	if !errors.Is(err, ErrOutputTooLarge) {
		t.Fatalf("output: %v", err)
	}
	// Comments inside partials do not leak or pair with template tags.
	got := mustHydrate(t, "{{> c}}", Context{}, Options{Partials: Partials{"c": "<!-- {{#line_items}} -->ok"}})
	if got != "ok" {
		t.Fatalf("comment: %q", got)
	}
}

func TestPartialsValidate(t *testing.T) {
	if err := (Partials{"ok_name": "x"}).Validate(); err != nil {
		t.Fatal(err)
	}
	if err := (Partials{"Bad-Name": "x"}).Validate(); !errors.Is(err, ErrPartialInvalid) {
		t.Fatalf("got %v", err)
	}
	if err := (Partials{"big": strings.Repeat("x", DefaultMaxTemplateBytes+1)}).Validate(); !errors.Is(err, ErrTemplateTooLarge) {
		t.Fatalf("got %v", err)
	}
}

func TestLimits(t *testing.T) {
	if _, err := Hydrate(strings.Repeat("x", 100), Context{}, Options{Limits: Limits{MaxTemplateBytes: 99}}); !errors.Is(err, ErrTemplateTooLarge) {
		t.Fatalf("template: %v", err)
	}
	rows := make([]map[string]any, 11)
	if _, err := Hydrate("{{#line_items}}x{{/line_items}}", Context{LineItems: rows}, Options{Limits: Limits{MaxRowsPerBlock: 10}}); !errors.Is(err, ErrLimitExceeded) {
		t.Fatalf("rows: %v", err)
	}
	// A block times many rows must stop growing, not exhaust memory.
	many := make([]map[string]any, 5000)
	for i := range many {
		many[i] = map[string]any{"v": strings.Repeat("a", 100)}
	}
	_, err := Hydrate("{{#line_items}}{{item.v}}{{item.v}}{{/line_items}}", Context{LineItems: many}, Options{Limits: Limits{MaxOutputBytes: 100000}})
	if !errors.Is(err, ErrOutputTooLarge) {
		t.Fatalf("output: %v", err)
	}
	_, err = Hydrate("{{record.a}}{{record.a}}", Context{Record: map[string]any{"a": strings.Repeat("a", 100)}}, Options{Limits: Limits{MaxOutputBytes: 150}})
	if !errors.Is(err, ErrOutputTooLarge) {
		t.Fatalf("final output: %v", err)
	}
}

func TestURLTokenIsSanitized(t *testing.T) {
	ctx := Context{Brand: map[string]any{
		"data": "data:image/png;base64,iVBORw0KGgo=", "rel": "/assets/logo.png", "web": "https://cdn.example.test/l.png?a=1&b=2",
		"js": "javascript:alert(1)", "svg": "data:image/svg+xml;base64,PHN2Zz4=", "proto": "//evil.test/x", "ctl": "a\nb",
	}}
	cases := []struct {
		tmpl string
		opts Options
		want string
	}{
		{"{{url brand.data}}", Options{}, "data:image/png;base64,iVBORw0KGgo="},
		{"{{url brand.rel}}", Options{}, "/assets/logo.png"},
		{"[{{url brand.web}}]", Options{}, "[]"},
		{"{{url brand.web}}", Options{URLSchemes: []string{"https"}}, "https://cdn.example.test/l.png?a=1&amp;b=2"},
		{"[{{url brand.js}}]", Options{URLSchemes: []string{"javascript"}}, "[]"},
		{"[{{url brand.svg}}]", Options{}, "[]"},
		{"[{{url brand.proto}}]", Options{}, "[]"},
		{"[{{url brand.ctl}}]", Options{}, "[]"},
		{"[{{url brand.absent}}]", Options{}, "[]"},
	}
	for _, c := range cases {
		if got := mustHydrate(t, c.tmpl, ctx, c.opts); got != c.want {
			t.Errorf("%s: got %q want %q", c.tmpl, got, c.want)
		}
	}
	if _, err := Hydrate("{{url brand.js}}", ctx, Options{Strict: true}); !errors.Is(err, ErrUnsafeURL) {
		t.Fatalf("strict: %v", err)
	}
	// Inside a row.
	got := mustHydrate(t, "{{#line_items}}{{url item.img}};{{/line_items}}", Context{LineItems: []map[string]any{{"img": "/a.png"}, {"img": "javascript:x"}}}, Options{})
	if got != "/a.png;;" {
		t.Fatalf("row: %q", got)
	}
}

func TestNewSyntaxIsInertWithoutItsContext(t *testing.T) {
	// A legacy context renders the new tokens as the legacy engine renders any
	// unknown token: nothing (and never a panic).
	got := mustHydrate(t, "[{{t.a}}][{{company.x}}][{{market.x}}][{{brand.x}}][{{fmt.money.record.x}}][{{fmt.date.record.x}}][{{url brand.x}}]", Context{}, Options{})
	if got != "[][][][][][][]" {
		t.Fatalf("got %q", got)
	}
}

func TestQRIsAHostPort(t *testing.T) {
	ctx := Context{Record: map[string]any{"u": "https://x.test/?a=1&b=2"}}
	if got := mustHydrate(t, "[{{qr.record.u}}]", ctx, Options{}); got != "[]" {
		t.Fatalf("no encoder: %q", got)
	}
	got := mustHydrate(t, `<img src="{{qr.record.u}}">`, ctx, Options{QR: func(p string) string { return "data:image/png;base64,AAA" + strconv.Itoa(len(p)) }})
	if got != `<img src="data:image/png;base64,AAA23">` {
		t.Fatalf("got %q", got)
	}
}

func TestHydrateIsDeterministic(t *testing.T) {
	ctx := Context{
		Locale: "es-MX", CurrencyCode: "MXN", TimeZone: "America/Mexico_City",
		Record:    map[string]any{"total": 10.5, "at": "2026-01-01T12:00:00Z"},
		LineItems: []map[string]any{{"b": 1, "a": 2, "c": "x"}},
	}
	tmpl := "{{line_items}}{{fmt.money.record.total}}{{fmt.datetime.record.at}}"
	first := mustHydrate(t, tmpl, ctx, Options{})
	for i := 0; i < 20; i++ {
		if got := mustHydrate(t, tmpl, ctx, Options{}); got != first {
			t.Fatalf("run %d differs", i)
		}
	}
}

// The package must stay pure: stdlib plus the pure kernel packages, so a WASM
// guest or any host renders the same bytes.
func TestStdlibAndPureKernelPackagesOnly(t *testing.T) {
	allowed := map[string]bool{
		"github.com/asteby/metacore-kernel/money":        true,
		"github.com/asteby/metacore-kernel/region":       true,
		"github.com/asteby/metacore-kernel/destination":  true,
		"github.com/asteby/metacore-kernel/translations": true,
	}
	files, _ := filepath.Glob("*.go")
	fset := token.NewFileSet()
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		src, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		f, err := parser.ParseFile(fset, name, src, parser.ImportsOnly)
		if err != nil {
			t.Fatal(err)
		}
		for _, imp := range f.Imports {
			p, _ := strconv.Unquote(imp.Path.Value)
			if strings.Contains(strings.SplitN(p, "/", 2)[0], ".") && !allowed[p] {
				t.Errorf("%s imports %s: only the standard library and pure kernel packages are allowed", name, p)
			}
		}
	}
}

// The output budget is shared by the whole render and cuts as soon as it is
// exceeded, so a template that repeats a cheap construct thousands of times
// cannot build hundreds of megabytes before failing.
func TestOutputBudgetIsCumulative(t *testing.T) {
	rows := make([]map[string]any, 100)
	for i := range rows {
		rows[i] = map[string]any{"v": strings.Repeat("x", 100000)}
	}
	ctx := Context{LineItems: rows, Record: map[string]any{"a": strings.Repeat("a", 100000)}}
	lim := Limits{MaxOutputBytes: 200000}

	// N sibling blocks, each small on its own.
	blocks := strings.Repeat("{{#line_items}}{{item.v}}{{/line_items}}", 500)
	// N bare {{line_items}} tokens.
	bare := strings.Repeat("{{line_items}}", 500)
	// N copies of a large value in the global pass.
	tokens := strings.Repeat("{{record.a}}", 20000)
	// N url / fmt tokens.
	urls := strings.Repeat("{{url record.a}}", 1)
	_ = urls
	for name, tmpl := range map[string]string{"blocks": blocks, "bare": bare, "tokens": tokens} {
		var m runtimeMem
		m.start()
		_, err := Hydrate(tmpl, ctx, Options{Limits: lim})
		grown := m.grown()
		if !errors.Is(err, ErrOutputTooLarge) {
			t.Errorf("%s: %v", name, err)
		}
		// It must cut near the cap, not after building the whole expansion
		// (uncut: blocks 500*100*100 KB = 5 GB; tokens 20000*100 KB = 2 GB; bare: far more).
		if grown > 150<<20 {
			t.Errorf("%s: allocated %d MB before failing", name, grown>>20)
		}
	}
	// A single row repeating one value many times is caught inside the row.
	big := []map[string]any{{"v": strings.Repeat("v", 50000)}}
	_, err := Hydrate("{{#line_items}}"+strings.Repeat("{{item.v}}", 400)+"{{/line_items}}", Context{LineItems: big}, Options{Limits: lim})
	if !errors.Is(err, ErrOutputTooLarge) {
		t.Errorf("one row: %v", err)
	}
	// {{line_items}} honors the row bound too.
	_, err = Hydrate("{{line_items}}", Context{LineItems: make([]map[string]any, 11)}, Options{Limits: Limits{MaxRowsPerBlock: 10}})
	if !errors.Is(err, ErrLimitExceeded) {
		t.Errorf("bare rows: %v", err)
	}
	// A legitimate long statement is fine with the defaults, and a negative
	// limit turns the bound off.
	long := make([]map[string]any, 50000)
	for i := range long {
		long[i] = map[string]any{"n": i}
	}
	if _, err := Hydrate("{{#line_items}}{{item.n}}{{/line_items}}", Context{LineItems: long}, Options{}); err != nil {
		t.Errorf("50 000 rows with defaults: %v", err)
	}
	if _, err := Hydrate("{{#line_items}}x{{/line_items}}", Context{LineItems: make([]map[string]any, DefaultMaxRowsPerBlock+1)}, Options{Limits: Limits{MaxRowsPerBlock: -1}}); err != nil {
		t.Errorf("unlimited rows: %v", err)
	}
}

type runtimeMem struct{ before uint64 }

func (m *runtimeMem) start()        { m.before = totalAlloc() }
func (m *runtimeMem) grown() uint64 { return totalAlloc() - m.before }

func TestQRIsCachedAndBounded(t *testing.T) {
	calls := 0
	enc := func(p string) string { calls++; return "data:image/png;base64,AA" }
	ctx := Context{Record: map[string]any{"u": "https://x.test"}}
	out := mustHydrate(t, strings.Repeat("{{qr.record.u}}", 30000), ctx, Options{QR: enc})
	if calls != 1 || !strings.HasPrefix(out, "data:image/png") {
		t.Fatalf("30 000 identical tokens made %d encodings", calls)
	}
	// Distinct payloads are bounded.
	rec := map[string]any{}
	var b strings.Builder
	for i := 0; i < 40; i++ {
		k := "f" + strconv.Itoa(i)
		rec[k] = "payload-" + k
		b.WriteString("{{qr.record." + k + "}}")
	}
	calls = 0
	if _, err := Hydrate(b.String(), Context{Record: rec}, Options{QR: enc}); !errors.Is(err, ErrLimitExceeded) || calls != DefaultMaxQRCodes {
		t.Fatalf("distinct QR bound: err=%v calls=%d", err, calls)
	}
	if _, err := Hydrate(b.String(), Context{Record: rec}, Options{QR: enc, Limits: Limits{MaxQRCodes: 40}}); err != nil {
		t.Fatalf("raised bound: %v", err)
	}
}

func TestMoneyEdgeCases(t *testing.T) {
	cases := []struct {
		cur, loc string
		v        any
		want     string
	}{
		{"USD", "en-US", -1234.56, "-$1,234.56"},
		{"USD", "en-US", "-1234.56", "-$1,234.56"},
		{"USD", "en-US", -0.001, "$0.00"}, // rounds to zero: never "-$0.00"
		{"MXN", "es-MX", -0.004, "$0.00"},
		{"EUR", "es-ES", -1234.5, "-1.234,50 €"},
		{"CLF", "es-CL", 1.23456, "1,2346 CLF"}, // four minor units
		{"MGA", "fr-FR", 1234.5, ""},            // checked against the ISO table below
		{"KWD", "en", 1.2345, "KWD 1.235"},
	}
	for _, c := range cases {
		got := mustHydrate(t, "{{fmt.money.record.v}}", Context{Locale: c.loc, CurrencyCode: c.cur, Record: map[string]any{"v": c.v}}, Options{})
		want := c.want
		if c.cur == "MGA" {
			if spec, _ := money.ISO("MGA"); spec.MinorUnits != 2 || !strings.HasSuffix(got, ",50 MGA") {
				t.Errorf("MGA %q does not follow its ISO minor units (%d)", got, spec.MinorUnits)
			}
			continue
		}
		if got != want {
			t.Errorf("%s %s %v: got %q want %q", c.cur, c.loc, c.v, got, want)
		}
	}
}

func TestDaylightSavingTime(t *testing.T) {
	rec := map[string]any{"jul": "2026-07-04T15:00:00Z", "jan": "2026-01-04T15:00:00Z", "edge": "2026-03-08T06:59:59Z"}
	ctx := Context{Locale: "en-US", TimeZone: "America/New_York", Record: rec}
	cases := map[string]string{
		"{{fmt.datetime.record.jul}}":  "July 4, 2026, 11:00 AM EDT",
		"{{fmt.datetime.record.jan}}":  "January 4, 2026, 10:00 AM EST",
		"{{fmt.datetime.record.edge}}": "March 8, 2026, 1:59 AM EST", // the second before the spring-forward gap
	}
	for tmpl, want := range cases {
		if got := mustHydrate(t, tmpl, ctx, Options{}); got != want {
			t.Errorf("%s: got %q want %q", tmpl, got, want)
		}
	}
}

func TestURLNeverClimbsOutOfTheBase(t *testing.T) {
	ctx := Context{Brand: map[string]any{"a": "../../etc/passwd", "b": "img/../../x.png", "c": "./x.png", "d": "img/logo.png", "e": "a/b/../c"}}
	for _, k := range []string{"a", "b", "c", "e"} {
		if got := mustHydrate(t, "[{{url brand."+k+"}}]", ctx, Options{}); got != "[]" {
			t.Errorf("%s: %q", k, got)
		}
	}
	if got := mustHydrate(t, "{{url brand.d}}", ctx, Options{}); got != "img/logo.png" {
		t.Errorf("d: %q", got)
	}
}
