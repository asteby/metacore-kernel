package manifest

import (
	"encoding/json"
	"reflect"
	"testing"

	v3 "github.com/asteby/metacore-kernel/manifest/v3"
)

// The host reads visible_for off the legacy manifest JSON, so the exact tag
// must survive v3 → legacy → JSON → legacy on a column and on a section.
func TestFromV3_VisibleForRoundTrip(t *testing.T) {
	const raw = `{
  "apiVersion": "asteby.com/v3",
  "kind": "Addon",
  "metadata": { "key": "products", "name": "Products", "version": "0.1.0" },
  "compatibility": { "requires": [ { "key": "kernel", "version": ">=0.1.0" } ] },
  "models": [ {
    "key": "Product", "table": "products", "label": "Products",
    "columns": [
      { "name": "id", "type": "uuid", "primary_key": true },
      { "name": "organization_id", "type": "uuid", "not_null": true },
      { "name": "created_at", "type": "timestamptz", "show_in_table": true, "visible_for": { "addons": ["audit"] } },
      { "name": "name", "type": "text", "not_null": true },
      { "name": "bin_location", "type": "text", "visible_for": { "addons": ["warehouse"] } },
      { "name": "weight_kg", "type": "numeric", "section": "shipping" }
    ],
    "form_layout": { "mode": "sections", "sections": [
      { "key": "general" },
      { "key": "shipping", "visible_for": { "addons": ["warehouse"], "capabilities": ["commerce.shipping.rates"] } }
    ] }
  } ]
}`
	m, err := v3.Parse([]byte(raw))
	if err != nil {
		t.Fatalf("v3.Parse: %v", err)
	}
	host := FromV3(m)
	if err := host.Validate("2.0.0"); err != nil {
		t.Fatalf("legacy Validate: %v", err)
	}
	encoded, err := json.Marshal(host.ModelDefinitions[0])
	if err != nil {
		t.Fatal(err)
	}

	// Untyped view: the wire key and shape, not the Go field.
	type entry = map[string]any
	var wire struct {
		Columns        []entry `json:"columns"`
		DisplayColumns []entry `json:"display_columns"`
		FormLayout     struct {
			Sections []entry `json:"sections"`
		} `json:"form_layout"`
	}
	if err := json.Unmarshal(encoded, &wire); err != nil {
		t.Fatal(err)
	}
	got := map[string]any{}
	for _, c := range append(wire.Columns, wire.DisplayColumns...) {
		if vf, ok := c["visible_for"]; ok {
			got["column "+c["name"].(string)] = vf
		}
	}
	for _, s := range wire.FormLayout.Sections {
		if vf, ok := s["visible_for"]; ok {
			got["section "+s["key"].(string)] = vf
		}
	}
	want := map[string]any{
		"column created_at":   entry{"addons": []any{"audit"}},
		"column bin_location": entry{"addons": []any{"warehouse"}},
		"section shipping":    entry{"addons": []any{"warehouse"}, "capabilities": []any{"commerce.shipping.rates"}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("visible_for on the wire = %v, want %v\n%s", got, want, encoded)
	}

	var back ModelDefinition
	if err := json.Unmarshal(encoded, &back); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(back.FormLayout, host.ModelDefinitions[0].FormLayout) || !reflect.DeepEqual(back.Columns, host.ModelDefinitions[0].Columns) {
		t.Fatalf("legacy round trip changed the model:\n%+v\n%+v", back, host.ModelDefinitions[0])
	}
}
