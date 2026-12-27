package manifest_test

import (
	"testing"

	"github.com/asteby/metacore-kernel/manifest"
	v3 "github.com/asteby/metacore-kernel/manifest/v3"
)

const documentsBlocksManifestJSON = `{
  "apiVersion": "asteby.com/v3",
  "kind": "Addon",
  "metadata": { "key": "quotes", "name": "Quotes", "version": "0.1.0" },
  "compatibility": { "requires": [{ "key": "kernel", "version": ">=3.0.0 <4.0.0" }] },
  "models": [
    { "key": "Quote", "table": "quotes", "columns": [
      { "name": "id", "type": "uuid", "primary_key": true },
      { "name": "organization_id", "type": "uuid", "not_null": true }
    ] }
  ],
  "contributions": {
    "documents": [
      { "key": "quote", "model": "Quote", "blocks": "templates/quote.tpl.json", "paper": "A4",
        "context": "quote", "channel": "print", "locales": ["es", "en"], "storefront": true,
        "variables": [{ "name": "deposit", "type": "money", "label": "Deposit" }] },
      { "key": "legacy", "model": "Quote", "template": "templates/legacy.html", "paper": "letter" }
    ]
  }
}`

// The v3 additive fields ride through FromV3 onto the host projection, and a
// legacy document projects with none of them.
func TestFromV3_ProjectsDocumentBlocksFields(t *testing.T) {
	m, err := v3.Parse([]byte(documentsBlocksManifestJSON))
	if err != nil {
		t.Fatalf("v3.Parse: %v", err)
	}
	if err := v3.Validate([]byte(documentsBlocksManifestJSON)); err != nil {
		t.Fatalf("v3.Validate: %v", err)
	}
	host := manifest.FromV3(m)
	if len(host.Documents) != 2 {
		t.Fatalf("documents: %+v", host.Documents)
	}
	d := host.Documents[0]
	if d.Blocks != "templates/quote.tpl.json" || d.Template != "" || d.Context != "quote" || d.Channel != "print" ||
		len(d.Locales) != 2 || !d.Storefront || len(d.Variables) != 1 || d.Variables[0].Type != "money" {
		t.Fatalf("projection lost fields: %+v", d)
	}
	l := host.Documents[1]
	if l.Template != "templates/legacy.html" || l.Blocks != "" || l.Context != "" || l.Variables != nil || l.Storefront {
		t.Fatalf("legacy document changed: %+v", l)
	}
}

func TestHostValidate_DocumentFiles(t *testing.T) {
	base := func(d manifest.DocumentDef) manifest.Manifest {
		d.Key, d.Model, d.Paper = "quote", "Quote", "A4"
		return manifest.Manifest{
			Key: "quotes", Name: "Quotes", Version: "0.1.0",
			ModelDefinitions: []manifest.ModelDefinition{{
				ModelKey: "Quote", TableName: "quotes",
				Columns: []manifest.ColumnDef{{Name: "id", Type: "uuid"}, {Name: "organization_id", Type: "uuid"}},
			}},
			Documents: []manifest.DocumentDef{d},
		}
	}
	for name, d := range map[string]manifest.DocumentDef{
		"template":        {Template: "templates/q.html"},
		"blocks":          {Blocks: "templates/q.tpl.json", Context: "quote", Channel: "email"},
		"blocks+metadata": {Blocks: "templates/q.tpl.json", Variables: []v3.DocumentVariable{{Name: "x", Type: "text"}}, Locales: []string{"es"}},
	} {
		m := base(d)
		if err := m.Validate(""); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	for name, d := range map[string]manifest.DocumentDef{
		"both":            {Template: "templates/q.html", Blocks: "templates/q.tpl.json"},
		"neither":         {},
		"blocks suffix":   {Blocks: "templates/q.json"},
		"blocks escapes":  {Blocks: "../q.tpl.json"},
		"bad channel":     {Template: "templates/q.html", Channel: "fax"},
		"duplicate var":   {Template: "templates/q.html", Variables: []v3.DocumentVariable{{Name: "x", Type: "text"}, {Name: "x", Type: "text"}}},
		"template escape": {Template: "../q.html", Context: "quote"},
	} {
		m := base(d)
		if err := m.Validate(""); err == nil {
			t.Errorf("%s: accepted on the install surface", name)
		}
	}
}
