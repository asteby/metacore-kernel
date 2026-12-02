package blocks

import (
	"encoding/json"
	"errors"
	"flag"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/asteby/metacore-kernel/doctemplate"
)

var update = flag.Bool("update", false, "rewrite the golden files")

const logoData = "data:image/png;base64,iVBORw0KGgo="

func quoteDoc(t *testing.T, paper string) *Doc {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", "quote.json"))
	if err != nil {
		t.Fatal(err)
	}
	d, err := Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	d.Paper = paper
	return d
}

func quoteCtx(locale, def, currency, tz, market string) doctemplate.Context {
	return doctemplate.Context{
		Now:           time.Date(2026, 3, 14, 18, 30, 0, 0, time.UTC),
		Locale:        locale,
		DefaultLocale: def,
		CurrencyCode:  currency,
		TimeZone:      tz,
		Market:        map[string]any{"code": market},
		Company: map[string]any{
			"name": "Taller <Norte> & Hijos", "legal_name": "Taller Norte SA de CV", "tax_id": "TNO010101AA1", "tax_id_name": "Tax ID",
			"address": "Av. Principal 100, Leon", "phone": "+52 477 000 0000", "email": "ventas@example.test",
		},
		Brand: map[string]any{"logo_url": logoData},
		Record: map[string]any{
			"number": "Q-0042", "issued_at": "2026-01-01T03:30:00Z", "valid_until": "2026-01-31T18:00:00Z",
			"customer": map[string]any{"name": "Ana \"La Jefa\" Perez"}, "deposit": 500.0,
			"sub_total": 1000.5, "tax_amount": 160.08, "total": 1160.58, "public_url": "https://quotes.example.test/q/42?x=1&y=2",
		},
		LineItems: []map[string]any{
			{"description": "Alineacion <4 ruedas>", "quantity": 1.0, "unit_price": 450.0, "subtotal": 450.0},
			{"description": "Balanceo {{record.number}}", "quantity": 4.0, "unit_price": 137.625, "subtotal": 550.5},
		},
		Translations: map[string]map[string]string{"es": {"subtotal": "Subtotal"}, "en": {"subtotal": "Subtotal (net)"}},
	}
}

func qrStub(p string) string { return "data:image/png;base64,QR(" + p + ")" }

var scenarios = []struct {
	name  string
	paper string
	ctx   doctemplate.Context
}{
	{"mx_es_a4", PaperA4, quoteCtx("es-MX", "es-MX", "MXN", "America/Mexico_City", "mx")},
	{"us_en_letter", PaperLetter, quoteCtx("en-US", "en-US", "USD", "America/New_York", "us")},
	{"mx_en_ticket80", PaperTicket80, quoteCtx("en", "es-MX", "MXN", "America/Mexico_City", "mx")},
}

func TestGoldenPerMarketLanguageAndPaper(t *testing.T) {
	for _, sc := range scenarios {
		t.Run(sc.name, func(t *testing.T) {
			d := quoteDoc(t, sc.paper)
			got, err := Render(d, sc.ctx, doctemplate.Options{QR: qrStub, Strict: true, URLSchemes: nil})
			if err != nil {
				t.Fatal(err)
			}
			path := filepath.Join("testdata", "golden", sc.name+".html")
			if *update {
				if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			want, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if got != strings.ReplaceAll(string(want), "\r\n", "\n") {
				t.Fatalf("output differs from %s (run with -update after reviewing)", path)
			}
			// Deterministic.
			again, _ := Render(d, sc.ctx, doctemplate.Options{QR: qrStub, Strict: true})
			if again != got {
				t.Fatal("not deterministic")
			}
		})
	}
}

// What the goldens must show, asserted separately so a regenerated golden
// cannot silently lose it.
func TestGoldenContent(t *testing.T) {
	html := func(i int) string {
		sc := scenarios[i]
		out, err := Render(quoteDoc(t, sc.paper), sc.ctx, doctemplate.Options{QR: qrStub, Strict: true})
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	mx, us, tk := html(0), html(1), html(2)

	for name, h := range map[string]string{"mx": mx, "us": us, "ticket": tk} {
		if strings.Contains(h, "<script") || strings.Contains(h, "javascript:") || regexp.MustCompile(`(?i)(src|href)="https?:`).MatchString(h) || strings.Contains(h, "url(") || strings.Contains(h, "@import") {
			t.Errorf("%s: output reaches the network or runs script", name)
		}
		if strings.Contains(h, "{{") {
			t.Errorf("%s: unresolved token in output", name)
		}
		if !strings.Contains(h, `<th scope="col"`) || !strings.Contains(h, `<th scope="row">`) || !strings.Contains(h, "<caption>") {
			t.Errorf("%s: tables lack th scope / caption", name)
		}
	}
	// lang attribute is the ACTIVE language.
	if !strings.Contains(mx, `<html lang="es">`) || !strings.Contains(us, `<html lang="en">`) || !strings.Contains(tk, `<html lang="en">`) {
		t.Error("html lang does not follow the active language")
	}
	// Money: locale separators and the document currency, no conversion.
	if !strings.Contains(mx, "$1,160.58") || !strings.Contains(us, "$1,160.58") {
		t.Error("money not formatted")
	}
	if !strings.Contains(tk, "MXN 1,160.58") { // locale "en" has no country: ISO code, never a guessed symbol
		t.Errorf("ticket money: %q", tk)
	}
	// Dates in the document zone: 2026-01-01T03:30Z is still Dec 31 in Mexico City and New York.
	if !strings.Contains(mx, "31 de diciembre de 2025") || !strings.Contains(us, "December 31, 2025") {
		t.Error("dates not shown in the document time zone")
	}
	// Per-market and per-locale blocks.
	if !strings.Contains(mx, "Clausula para Mexico.") || strings.Contains(mx, "Estados Unidos") || strings.Contains(mx, "English-only") {
		t.Error("mx conditions wrong")
	}
	if !strings.Contains(us, "US clause.") || strings.Contains(us, "Mexico clause") || !strings.Contains(us, "English-only note") {
		t.Error("us conditions wrong")
	}
	// Translations: field labels in the active language, host text via {{t.key}}.
	if !strings.Contains(mx, "Descripcion") || !strings.Contains(us, "Description") || !strings.Contains(us, "Subtotal (net)") || !strings.Contains(mx, ">Subtotal<") {
		t.Error("labels not translated")
	}
	// Author text and data cannot inject tokens or markup.
	if strings.Contains(mx, "<Norte>") || !strings.Contains(mx, "Taller &lt;Norte&gt; &amp; Hijos") {
		t.Error("company text not escaped")
	}
	if strings.Contains(mx, "Balanceo 4") || !strings.Contains(mx, "Balanceo &#123;&#123;record.number}}") {
		t.Error("line data was interpreted as a template")
	}
	// Paper geometry.
	if !strings.Contains(mx, "size: A4") || !strings.Contains(us, "size: letter") || !strings.Contains(tk, "size: 80mm auto") {
		t.Error("paper size")
	}
	// QR through the host encoder; multi-line text kept.
	if !strings.Contains(mx, "QR(https://quotes.example.test/q/42?x=1&amp;y=2)") || !strings.Contains(mx, "Precios en pesos mexicanos.<br>Vigente 30 dias.") {
		t.Error("qr or text")
	}
}

func TestBlockWithoutDataPrintsNothing(t *testing.T) {
	d := quoteDoc(t, PaperA4)
	ctx := doctemplate.Context{Locale: "es-MX", DefaultLocale: "es-MX", CurrencyCode: "MXN", Market: map[string]any{"code": "mx"}}
	out, err := Render(d, ctx, doctemplate.Options{})
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{"<img", `class="company-name"`, `class="company-line"`, "<figure"} {
		if strings.Contains(out, s) {
			t.Errorf("empty data still printed %q", s)
		}
	}
}

func TestDefaultPartialsMatchTheBlocks(t *testing.T) {
	p := DefaultPartials()
	if err := p.Validate(); err != nil {
		t.Fatal(err)
	}
	ctx := quoteCtx("es-MX", "es-MX", "MXN", "UTC", "mx")
	out, err := doctemplate.Hydrate("<!-- doc -->{{> header}}<main/>{{> legal_footer}}", ctx, doctemplate.Options{Partials: p, Strict: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`<header class="doc-header">`, `src="` + logoData + `"`, "Taller &lt;Norte&gt; &amp; Hijos", "Tax ID TNO010101AA1", `<footer class="doc-footer">`, "Av. Principal 100, Leon"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in %s", want, out)
		}
	}
}

func TestSelectorConditions(t *testing.T) {
	w := &When{Market: []string{"MX"}, Locale: []string{"es", "en-US"}, Currency: []string{"mxn"}}
	cases := []struct {
		sel  Selector
		want bool
	}{
		{Selector{Market: "mx", Locale: "es-MX", Currency: "MXN"}, true},
		{Selector{Market: "mx", Locale: "en-US", Currency: "MXN"}, true},
		{Selector{Market: "mx", Locale: "en-GB", Currency: "MXN"}, false}, // en-US entry is region specific
		{Selector{Market: "us", Locale: "es", Currency: "MXN"}, false},
		{Selector{Market: "mx", Locale: "es", Currency: "USD"}, false},
		{Selector{Market: "mx", DefaultLocale: "es-MX", Currency: "MXN"}, true}, // no active locale: market default
	}
	for i, c := range cases {
		if got := matches(w, c.sel); got != c.want {
			t.Errorf("case %d: got %v", i, got)
		}
	}
	if !matches(nil, Selector{}) || !matches(&When{}, Selector{}) {
		t.Error("an absent or empty condition matches everything")
	}
}

func TestLanguageFallbackAndAllowList(t *testing.T) {
	d := quoteDoc(t, PaperA4) // locales: es, en
	c, err := Compile(d, Selector{Locale: "fr-FR", DefaultLocale: "es-MX"})
	if err != nil || c.Lang != "es" {
		t.Fatalf("fr not allowed, market default es: %v %q", err, c.Lang)
	}
	c, _ = Compile(d, Selector{Locale: "fr-FR", DefaultLocale: "de-DE"})
	if c.Lang != "es" {
		t.Fatalf("neither allowed: first of the allow-list, got %q", c.Lang)
	}
	d.Locales = nil
	c, _ = Compile(d, Selector{})
	if c.Lang != "en" {
		t.Fatalf("nothing at all: %q", c.Lang)
	}
}

func TestI18nResolution(t *testing.T) {
	v := I18n{Langs: map[string]string{"es": "hola", "en-US": "hello", "pt": "ola"}}
	for _, c := range []struct{ lang, fb, want string }{
		{"en", "", "hello"}, {"es-MX", "", "hola"}, {"fr", "pt", "ola"}, {"fr", "de", "hello"}, // alphabetical: en first
	} {
		if got, _ := v.Resolve(c.lang, c.fb); got != c.want {
			t.Errorf("%s/%s: got %q want %q", c.lang, c.fb, got, c.want)
		}
	}
	var r I18n
	if err := json.Unmarshal([]byte(`{"t":"total"}`), &r); err != nil || r.Ref != "total" {
		t.Fatalf("ref: %v %+v", err, r)
	}
	if err := json.Unmarshal([]byte(`{"t":"total","es":"x"}`), &r); err == nil {
		t.Fatal("a reference takes no other key")
	}
}

func TestRoundTripJSON(t *testing.T) {
	d := quoteDoc(t, PaperA4)
	raw, err := json.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	if problems := Validate(raw); len(problems) != 0 {
		t.Fatalf("re-marshaled document invalid: %v", problems)
	}
	d2, err := Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	a, _ := Compile(d, Selector{Locale: "es-MX"})
	b, _ := Compile(d2, Selector{Locale: "es-MX"})
	if a.Template != b.Template {
		t.Fatal("round trip changed the compiled template")
	}
	// A document built in code with empty Type fields still marshals valid.
	built := &Doc{Schema: SchemaVersion, Paper: PaperA4, Blocks: []Block{&SpacerBlock{}, &TextBlock{Text: I18n{Text: "x"}}}}
	raw, _ = json.Marshal(built)
	if problems := Validate(raw); len(problems) != 0 {
		t.Fatalf("built document: %v (%s)", problems, raw)
	}
}

func TestCompileRefusesInvalidDocuments(t *testing.T) {
	_, err := Compile(&Doc{Schema: "nope", Paper: "A3"}, Selector{})
	var ve *ValidationError
	if !errors.As(err, &ve) || len(ve.Problems) < 3 {
		t.Fatalf("got %v", err)
	}
	if _, err := Compile(nil, Selector{}); err == nil {
		t.Fatal("nil document")
	}
}

func TestAuthorTextCannotFormTokens(t *testing.T) {
	d := &Doc{Schema: SchemaVersion, Paper: PaperA4, Title: I18n{Text: "{{record.secret}}"}, Blocks: []Block{
		&TextBlock{Text: I18n{Text: "{{record.secret}} and {{> header}} and {{#company.x}}"}},
		&LinesBlock{Caption: I18n{Text: "{"}, Columns: []Column{{Label: I18n{Text: "{{x}}"}, Path: "a"}}},
	}}
	out, err := Render(d, doctemplate.Context{Record: map[string]any{"secret": "S3CRET"}}, doctemplate.Options{Strict: true, Partials: DefaultPartials()})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out, "S3CRET") || strings.Contains(out, `class="company-name"`) {
		t.Fatalf("author text became template syntax: %s", out)
	}
}

func TestMultilineTextInAttributesAndTitleStaysOneLine(t *testing.T) {
	d := &Doc{Schema: SchemaVersion, Paper: PaperA4, Title: I18n{Text: "Line one\nline two"}, Blocks: []Block{
		&QRBlock{Path: "record.u", Caption: I18n{Text: "scan\nme"}},
		&TextBlock{Text: I18n{Text: "a\nb"}},
	}}
	c, err := Compile(d, Selector{})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(c.Template, "<title>Line one line two</title>") || !strings.Contains(c.Template, `alt="scan me"`) {
		t.Fatalf("attribute/title text kept line breaks:\n%s", c.Template)
	}
	if !strings.Contains(c.Template, "a<br>b") || strings.Contains(c.Template, `alt="scan<br>`) {
		t.Fatal("body text must keep <br>, attributes must not")
	}
}

func TestI18nResolveIsDeterministicWithSameLanguageTags(t *testing.T) {
	v := I18n{Langs: map[string]string{"es-MX": "mx", "es": "plain", "es-ES": "es", "en": "en"}}
	for i := 0; i < 50; i++ {
		if got, _ := v.Resolve("es", ""); got != "plain" {
			t.Fatalf("run %d: %q", i, got)
		}
	}
	// Documents that repeat a language are refused by validation too.
	raw := []byte(`{"schema":"asteby-doc/v2","paper":"A4","blocks":[{"type":"text","text":{"es":"a","es-MX":"b"}}]}`)
	if len(Validate(raw)) == 0 {
		t.Fatal("two tags of one language must be refused")
	}
}
