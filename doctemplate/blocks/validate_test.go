package blocks

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/santhosh-tekuri/jsonschema/v6"
)

// base returns a valid minimal document as a map the cases mutate.
func base() map[string]any {
	return map[string]any{
		"schema": "asteby-doc/v2", "paper": "A4",
		"blocks": []any{map[string]any{"type": "text", "text": "hello"}},
	}
}

func withBlock(b map[string]any) map[string]any {
	d := base()
	d["blocks"] = []any{b}
	return d
}

func repeatBlocks(n int) map[string]any {
	d := base()
	bl := make([]any, n)
	for i := range bl {
		bl[i] = map[string]any{"type": "spacer"}
	}
	d["blocks"] = bl
	return d
}

func manyItems(n int) []any {
	out := make([]any, n)
	for i := range out {
		out[i] = map[string]any{"label": "L", "path": "record.x"}
	}
	return out
}

func manyColumns(n int) []any {
	out := make([]any, n)
	for i := range out {
		out[i] = map[string]any{"label": "L", "path": "x"}
	}
	return out
}

var invalidCases = []struct {
	name string
	doc  map[string]any
}{
	{"wrong schema version", func() map[string]any { d := base(); d["schema"] = "asteby-doc/v1"; return d }()},
	{"missing schema", func() map[string]any { d := base(); delete(d, "schema"); return d }()},
	{"bad paper", func() map[string]any { d := base(); d["paper"] = "A3"; return d }()},
	{"no blocks", func() map[string]any { d := base(); d["blocks"] = []any{}; return d }()},
	{"too many blocks", repeatBlocks(MaxBlocks + 1)},
	{"unknown top field", func() map[string]any { d := base(); d["script"] = "x"; return d }()},
	{"unknown block type", withBlock(map[string]any{"type": "iframe"})},
	{"missing block type", withBlock(map[string]any{"text": "x"})},
	{"unknown field in block", withBlock(map[string]any{"type": "text", "text": "x", "html": "<b>"})},
	{"text without text", withBlock(map[string]any{"type": "text"})},
	{"text empty string", withBlock(map[string]any{"type": "text", "text": ""})},
	{"text too long", withBlock(map[string]any{"type": "text", "text": strings.Repeat("a", MaxTextRunes+1)})},
	{"bad text style", withBlock(map[string]any{"type": "text", "text": "x", "style": "huge"})},
	{"i18n bad lang", withBlock(map[string]any{"type": "text", "text": map[string]any{"e": "x"}})},
	{"i18n empty value", withBlock(map[string]any{"type": "text", "text": map[string]any{"es": ""}})},
	{"i18n empty object", withBlock(map[string]any{"type": "text", "text": map[string]any{}})},
	{"i18n ref bad key", withBlock(map[string]any{"type": "text", "text": map[string]any{"t": "Bad Key"}})},
	{"i18n ref with extra", withBlock(map[string]any{"type": "text", "text": map[string]any{"t": "k", "es": "x"}})},
	{"i18n number", withBlock(map[string]any{"type": "text", "text": 5})},
	{"bad accent", func() map[string]any { d := base(); d["theme"] = map[string]any{"accent": "red"}; return d }()},
	{"css injection accent", func() map[string]any {
		d := base()
		d["theme"] = map[string]any{"accent": "#fff;} body{display:none"}
		return d
	}()},
	{"bad font", func() map[string]any { d := base(); d["theme"] = map[string]any{"font": "Comic Sans"}; return d }()},
	{"theme unknown field", func() map[string]any { d := base(); d["theme"] = map[string]any{"css": "x"}; return d }()},
	{"bad locale tag", func() map[string]any { d := base(); d["locales"] = []any{"e"}; return d }()},
	{"duplicate locales", func() map[string]any { d := base(); d["locales"] = []any{"es", "es"}; return d }()},
	{"too many locales", func() map[string]any {
		d := base()
		var l []any
		for i := 0; i < MaxLocales+1; i++ {
			l = append(l, fmt.Sprintf("a%c", 'a'+i))
		}
		d["locales"] = l
		return d
	}()},
	{"when unknown key", withBlock(map[string]any{"type": "spacer", "when": map[string]any{"country": []any{"mx"}}})},
	{"when bad currency", withBlock(map[string]any{"type": "spacer", "when": map[string]any{"currency": []any{"MEXICAN"}}})},
	{"when bad locale", withBlock(map[string]any{"type": "spacer", "when": map[string]any{"locale": []any{"x"}}})},
	{"when duplicate", withBlock(map[string]any{"type": "spacer", "when": map[string]any{"market": []any{"mx", "mx"}}})},
	{"when empty value", withBlock(map[string]any{"type": "spacer", "when": map[string]any{"market": []any{""}}})},
	{"spacer bad size", withBlock(map[string]any{"type": "spacer", "size": "xl"})},
	{"header bad show", withBlock(map[string]any{"type": "header", "show": []any{"ssn"}})},
	{"header duplicate show", withBlock(map[string]any{"type": "header", "show": []any{"name", "name"}})},
	{"header logo not bool", withBlock(map[string]any{"type": "header", "logo": "yes"})},
	{"fields without items", withBlock(map[string]any{"type": "fields", "items": []any{}})},
	{"fields too many items", withBlock(map[string]any{"type": "fields", "items": manyItems(MaxItems + 1)})},
	{"fields bad columns", withBlock(map[string]any{"type": "fields", "columns": 3, "items": manyItems(1)})},
	{"fields path outside namespaces", withBlock(map[string]any{"type": "fields", "items": []any{map[string]any{"label": "L", "path": "secrets.key"}}})},
	{"fields path no field", withBlock(map[string]any{"type": "fields", "items": []any{map[string]any{"label": "L", "path": "record"}}})},
	{"fields path uppercase", withBlock(map[string]any{"type": "fields", "items": []any{map[string]any{"label": "L", "path": "record.Name"}}})},
	{"fields path too deep", withBlock(map[string]any{"type": "fields", "items": []any{map[string]any{"label": "L", "path": "record.a.b.c.d.e"}}})},
	{"fields bad format", withBlock(map[string]any{"type": "fields", "items": []any{map[string]any{"label": "L", "path": "record.x", "format": "html"}}})},
	{"fields missing label", withBlock(map[string]any{"type": "fields", "items": []any{map[string]any{"path": "record.x"}}})},
	{"lines without columns", withBlock(map[string]any{"type": "lines", "columns": []any{}})},
	{"lines too many columns", withBlock(map[string]any{"type": "lines", "columns": manyColumns(MaxColumns + 1)})},
	{"lines bad source", withBlock(map[string]any{"type": "lines", "source": "a.b", "columns": manyColumns(1)})},
	{"lines bad column path", withBlock(map[string]any{"type": "lines", "columns": []any{map[string]any{"label": "L", "path": "Bad Path"}}})},
	{"totals without rows", withBlock(map[string]any{"type": "totals", "rows": []any{}})},
	{"totals bad path", withBlock(map[string]any{"type": "totals", "rows": []any{map[string]any{"label": "L", "path": "item.total"}}})},
	{"totals too many rows", withBlock(map[string]any{"type": "totals", "rows": manyItems(MaxTotalsRows + 1)})},
	{"qr without path", withBlock(map[string]any{"type": "qr"})},
	{"qr nested path", withBlock(map[string]any{"type": "qr", "path": "record.a.b"})},
	{"qr company path", withBlock(map[string]any{"type": "qr", "path": "company.name"})},
	{"legal_footer bad show", withBlock(map[string]any{"type": "legal_footer", "show": []any{"password"}})},
}

var validCases = []struct {
	name string
	doc  map[string]any
}{
	{"minimal", base()},
	{"all papers", func() map[string]any { d := base(); d["paper"] = "ticket80"; return d }()},
	{"i18n object tags", withBlock(map[string]any{"type": "text", "text": map[string]any{"es": "a", "en-US": "b", "pt_BR": "c"}})},
	{"i18n ref", withBlock(map[string]any{"type": "text", "text": map[string]any{"t": "footer.legal"}})},
	{"max blocks", repeatBlocks(MaxBlocks)},
	{"max items", withBlock(map[string]any{"type": "fields", "items": manyItems(MaxItems)})},
	{"max columns", withBlock(map[string]any{"type": "lines", "columns": manyColumns(MaxColumns)})},
	{"when full", withBlock(map[string]any{"type": "spacer", "when": map[string]any{"market": []any{"mx", "us"}, "locale": []any{"es", "en-US"}, "currency": []any{"MXN", "usd"}}})},
	{"theme", func() map[string]any {
		d := base()
		d["theme"] = map[string]any{"accent": "#0AF", "font": "mono"}
		return d
	}()},
	{"nested row path", withBlock(map[string]any{"type": "lines", "source": "payments", "columns": []any{map[string]any{"label": "L", "path": "a.b.c", "format": "money"}}})},
	{"org.branding path", withBlock(map[string]any{"type": "fields", "items": []any{map[string]any{"label": "L", "path": "org.branding.name"}}})},
}

func schemaOK(t *testing.T, raw []byte) bool {
	t.Helper()
	inst, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	return compiledSchema.Validate(inst) == nil
}

func goOK(raw []byte) bool {
	var d Doc
	if err := json.Unmarshal(raw, &d); err != nil {
		return false
	}
	return len(validateDoc(&d)) == 0
}

// Dual validation: the JSON Schema and the Go validator must agree on every
// case, so a document is never accepted by one layer and refused by the other.
func TestSchemaAndGoValidatorAgree(t *testing.T) {
	for _, c := range validCases {
		raw, _ := json.Marshal(c.doc)
		if !schemaOK(t, raw) {
			t.Errorf("valid %q: schema refuses it", c.name)
		}
		if !goOK(raw) {
			t.Errorf("valid %q: Go validator refuses it", c.name)
		}
		if p := Validate(raw); len(p) != 0 {
			t.Errorf("valid %q: Validate: %v", c.name, p)
		}
	}
	for _, c := range invalidCases {
		raw, _ := json.Marshal(c.doc)
		s, g := schemaOK(t, raw), goOK(raw)
		if s {
			t.Errorf("invalid %q: schema accepts it", c.name)
		}
		if g {
			t.Errorf("invalid %q: Go validator accepts it", c.name)
		}
		if p := Validate(raw); len(p) == 0 {
			t.Errorf("invalid %q: Validate accepts it", c.name)
		}
	}
}

func TestValidateRejectsWhatIsNotJSONOrTooBig(t *testing.T) {
	if p := Validate([]byte(`{not json`)); len(p) == 0 {
		t.Error("garbage accepted")
	}
	if p := Validate([]byte(`[]`)); len(p) == 0 {
		t.Error("array accepted")
	}
	big := append([]byte(`{"schema":"asteby-doc/v2","paper":"A4","blocks":[{"type":"text","text":"`), bytes.Repeat([]byte("a"), MaxDocBytes)...)
	if p := Validate(append(big, []byte(`"}]}`)...)); len(p) == 0 || !strings.Contains(p[0], "limit") {
		t.Errorf("oversized document: %v", p)
	}
	if _, err := Parse([]byte(`{"schema":"asteby-doc/v2"}`)); err == nil {
		t.Error("Parse accepted an invalid document")
	}
}

func TestSchemaJSONIsServedAsACopy(t *testing.T) {
	a := SchemaJSON()
	a[0] = 'X'
	if SchemaJSON()[0] == 'X' {
		t.Fatal("SchemaJSON returns the embedded slice")
	}
	var v map[string]any
	if err := json.Unmarshal(SchemaJSON(), &v); err != nil || v["title"] != "asteby-doc/v2" {
		t.Fatalf("schema: %v", err)
	}
}

func TestSampleDocumentIsValid(t *testing.T) {
	d := quoteDoc(t, PaperA4)
	if len(d.Blocks) != 11 {
		t.Fatalf("the sample should cover every block type, got %d blocks", len(d.Blocks))
	}
	types := map[string]bool{}
	for _, b := range d.Blocks {
		types[b.BlockType()] = true
	}
	for _, want := range []string{TypeHeader, TypeFields, TypeLines, TypeTotals, TypeQR, TypeText, TypeLegalFooter, TypeSpacer} {
		if !types[want] {
			t.Errorf("sample lacks a %s block", want)
		}
	}
}
