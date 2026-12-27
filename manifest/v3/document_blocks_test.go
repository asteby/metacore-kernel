package v3

import (
	"encoding/json"
	"strings"
	"testing"
)

func docEntry(extra map[string]interface{}) []interface{} {
	d := map[string]interface{}{"key": "quote", "model": "Order", "paper": "A4"}
	for k, v := range extra {
		d[k] = v
	}
	return []interface{}{d}
}

// A document that sets none of the additive fields validates and projects
// exactly as before.
func TestDocumentsBlocks_LegacyDocumentUnchanged(t *testing.T) {
	m := withDocuments(docEntry(map[string]interface{}{"template": "templates/remision.html"}))
	if err := Validate(mustJSON(t, m)); err != nil {
		t.Fatalf("legacy document rejected: %v", err)
	}
	var parsed Manifest
	if err := json.Unmarshal(mustJSON(t, m), &parsed); err != nil {
		t.Fatal(err)
	}
	d := parsed.Contributions.Documents[0]
	if d.Blocks != "" || d.Context != "" || d.Channel != "" || d.Variables != nil || d.Locales != nil || d.Storefront {
		t.Fatalf("additive fields leaked into a legacy document: %+v", d)
	}
	out, _ := json.Marshal(d)
	for _, k := range []string{"blocks", "context", "channel", "variables", "locales", "storefront"} {
		if strings.Contains(string(out), `"`+k+`"`) {
			t.Fatalf("legacy document re-marshals %q: %s", k, out)
		}
	}
	// Even an odd template path keeps validating when no new field is used.
	m = withDocuments(docEntry(map[string]interface{}{"template": "../shared/odd.html"}))
	if err := Validate(mustJSON(t, m)); err != nil {
		t.Fatalf("legacy template path became stricter: %v", err)
	}
}

func TestDocumentsBlocks_Valid(t *testing.T) {
	m := withDocuments(docEntry(map[string]interface{}{
		"blocks":     "templates/quote.tpl.json",
		"context":    "quote",
		"channel":    "email",
		"locales":    []interface{}{"es", "en-US"},
		"storefront": true,
		"variables": []interface{}{
			map[string]interface{}{"name": "deposit", "type": "money", "label": "Deposit"},
			map[string]interface{}{"name": "logo", "type": "image"},
			map[string]interface{}{"name": "valid_until", "type": "date"},
			map[string]interface{}{"name": "notes", "type": "text"},
			map[string]interface{}{"name": "payments", "type": "list"},
		},
	}))
	if err := Validate(mustJSON(t, m)); err != nil {
		t.Fatalf("expected valid, got: %v", err)
	}
	// A template document may also use the new metadata.
	m = withDocuments(docEntry(map[string]interface{}{"template": "templates/q.html", "context": "invoice_pdf", "channel": "print"}))
	if err := Validate(mustJSON(t, m)); err != nil {
		t.Fatalf("template with context: %v", err)
	}
}

func TestDocumentsBlocks_Invalid(t *testing.T) {
	cases := []struct {
		name  string
		extra map[string]interface{}
		want  string
	}{
		{"both", map[string]interface{}{"template": "a.html", "blocks": "a.tpl.json"}, "mutually exclusive"},
		{"neither", map[string]interface{}{}, "template"},
		{"blocks wrong suffix", map[string]interface{}{"blocks": "templates/q.json"}, "tpl.json"},
		{"blocks absolute", map[string]interface{}{"blocks": "/etc/q.tpl.json"}, "relative"},
		{"blocks traversal", map[string]interface{}{"blocks": "../q.tpl.json"}, "relative"},
		{"blocks traversal inner", map[string]interface{}{"blocks": "a/../../q.tpl.json"}, "relative"},
		{"blocks backslash", map[string]interface{}{"blocks": "a\\q.tpl.json"}, "relative"},
		{"blocks scheme", map[string]interface{}{"blocks": "https://x.test/q.tpl.json"}, "relative"},
		{"blocks unclean", map[string]interface{}{"blocks": "a//q.tpl.json"}, "clean"},
		{"template traversal with new field", map[string]interface{}{"template": "../x.html", "context": "quote"}, "template"},
		{"context not snake", map[string]interface{}{"template": "a.html", "context": "Order-Receipt"}, "context"},
		{"channel unknown", map[string]interface{}{"template": "a.html", "channel": "sms"}, "channel"},
		{"variable duplicate", map[string]interface{}{"template": "a.html", "variables": []interface{}{
			map[string]interface{}{"name": "x", "type": "text"}, map[string]interface{}{"name": "x", "type": "money"}}}, "duplicated"},
		{"variable bad type", map[string]interface{}{"template": "a.html", "variables": []interface{}{map[string]interface{}{"name": "x", "type": "blob"}}}, "type"},
		{"variable bad name", map[string]interface{}{"template": "a.html", "variables": []interface{}{map[string]interface{}{"name": "X Y", "type": "text"}}}, "name"},
		{"variable unknown field", map[string]interface{}{"template": "a.html", "variables": []interface{}{map[string]interface{}{"name": "x", "type": "text", "default": "1"}}}, "default"},
		{"locale bad", map[string]interface{}{"template": "a.html", "locales": []interface{}{"e"}}, "locales"},
		{"locale duplicate", map[string]interface{}{"template": "a.html", "locales": []interface{}{"es-MX", "es_mx"}}, "locales"},
	}
	for _, c := range cases {
		m := withDocuments(docEntry(c.extra))
		if err := Validate(mustJSON(t, m)); err == nil {
			t.Errorf("%s: accepted", c.name)
			continue
		}
		// The schema layer says only "does not match"; the Go layer names the
		// rule, so the wording is checked there.
		var d DocumentDef
		if err := json.Unmarshal(mustJSON(t, docEntry(c.extra)[0]), &d); err != nil {
			continue // a shape the Go types cannot even hold: the schema refused it
		}
		if problems := strings.Join(d.FileProblems("d"), "|"); problems != "" && !strings.Contains(problems, c.want) {
			t.Errorf("%s: problems %q do not mention %q", c.name, problems, c.want)
		}
	}
}

// Dual validation: for every case the JSON schema alone and the Go validator
// alone agree with the combined verdict (Go side checked through FileProblems).
func TestDocumentsBlocks_GoValidatorMatchesSchema(t *testing.T) {
	cases := []struct {
		d   DocumentDef
		bad bool
	}{
		{DocumentDef{Template: "a.html"}, false},
		{DocumentDef{Blocks: "a.tpl.json"}, false},
		{DocumentDef{Template: "a.html", Blocks: "a.tpl.json"}, true},
		{DocumentDef{}, true},
		{DocumentDef{Blocks: "a.json"}, true},
		{DocumentDef{Blocks: "../a.tpl.json"}, true},
		{DocumentDef{Template: "a.html", Context: "BAD"}, true},
		{DocumentDef{Template: "a.html", Channel: "fax"}, true},
		{DocumentDef{Template: "a.html", Variables: []DocumentVariable{{Name: "a", Type: "text"}, {Name: "a", Type: "text"}}}, true},
		{DocumentDef{Template: "a.html", Variables: []DocumentVariable{{Name: "a", Type: "nope"}}}, true},
	}
	for i, c := range cases {
		goBad := len(c.d.FileProblems("d")) > 0
		d := c.d
		d.Key, d.Model, d.Paper = "k", "Order", "A4"
		raw, _ := json.Marshal(d)
		var inst map[string]interface{}
		_ = json.Unmarshal(raw, &inst)
		schemaErr := Validate(mustJSON(t, withDocuments([]interface{}{inst})))
		// Validate runs both layers; they must not disagree with the Go-only verdict.
		if goBad != (schemaErr != nil) {
			t.Errorf("case %d: Go validator bad=%v, Validate err=%v", i, goBad, schemaErr)
		}
		if c.bad != goBad {
			t.Errorf("case %d: expected bad=%v, got %v", i, c.bad, goBad)
		}
	}
}

// An empty "blocks" next to a template means "not set", on the JSON schema
// layer and on the Go layer alike.
func TestDocumentsBlocks_EmptyStringMeansAbsent(t *testing.T) {
	for name, tc := range map[string]struct {
		extra map[string]interface{}
		bad   bool
	}{
		"template + blocks empty": {map[string]interface{}{"template": "a.html", "blocks": ""}, false},
		"blocks + template empty": {map[string]interface{}{"template": "", "blocks": "a.tpl.json"}, false},
		"both empty":              {map[string]interface{}{"template": "", "blocks": ""}, true},
		"both set":                {map[string]interface{}{"template": "a.html", "blocks": "a.tpl.json"}, true},
	} {
		err := Validate(mustJSON(t, withDocuments(docEntry(tc.extra))))
		var d DocumentDef
		_ = json.Unmarshal(mustJSON(t, docEntry(tc.extra)[0]), &d)
		goBad := len(d.FileProblems("d")) > 0
		if (err != nil) != tc.bad || goBad != tc.bad {
			t.Errorf("%s: schema+go err=%v, go bad=%v, want bad=%v", name, err, goBad, tc.bad)
		}
	}
}
