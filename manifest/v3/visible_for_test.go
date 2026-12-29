package v3

import (
	"encoding/json"
	"strings"
	"testing"
)

// visibleForDoc is a valid manifest with visible_for on a column and on a
// section, plus a connector and an edge device whose form_layout share the
// FormSection type. Models[1] is an extension table.
const visibleForDoc = `{
  "apiVersion": "asteby.com/v3",
  "kind": "Addon",
  "metadata": { "key": "products", "name": "Products", "version": "0.1.0" },
  "compatibility": { "requires": [ { "key": "kernel", "version": ">=0.1.0" } ] },
  "models": [
    {
      "key": "Product", "table": "products", "label": "Products",
      "columns": [
        { "name": "id", "type": "uuid", "primary_key": true },
        { "name": "organization_id", "type": "uuid", "not_null": true },
        { "name": "name", "type": "text", "not_null": true },
        { "name": "bin_location", "type": "text", "visible_for": { "addons": ["warehouse"] } },
        { "name": "weight_kg", "type": "numeric", "section": "shipping" }
      ],
      "form_layout": { "mode": "sections", "sections": [
        { "key": "shipping", "title": "Shipping",
          "visible_for": { "addons": ["warehouse"], "capabilities": ["commerce.shipping.rates"] } }
      ] }
    },
    {
      "key": "TireSpec", "table": "tire_specs", "label": "Tires", "extends": "catalog.Item",
      "columns": [ { "name": "width_mm", "type": "integer", "section": "size" } ],
      "form_layout": { "mode": "sections", "sections": [ { "key": "size" } ] }
    }
  ]
}`

type vfObj = map[string]any

func visibleForModel(doc vfObj, i int) vfObj { return doc["models"].([]any)[i].(vfObj) }
func visibleForColumn(doc vfObj, mi, ci int) vfObj {
	return visibleForModel(doc, mi)["columns"].([]any)[ci].(vfObj)
}
func visibleForSection(doc vfObj, mi int) vfObj {
	return visibleForModel(doc, mi)["form_layout"].(vfObj)["sections"].([]any)[0].(vfObj)
}

func visibleForRaw(t *testing.T, mut func(doc vfObj)) []byte {
	t.Helper()
	var doc vfObj
	if err := json.Unmarshal([]byte(visibleForDoc), &doc); err != nil {
		t.Fatal(err)
	}
	if mut != nil {
		mut(doc)
	}
	raw, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestVisibleFor_Accepted(t *testing.T) {
	warehouse := vfObj{"addons": []any{"warehouse"}}
	cases := map[string]func(doc vfObj){
		"column and section": nil,
		"undeclared keys are soft references": func(d vfObj) {
			visibleForColumn(d, 0, 3)["visible_for"] = vfObj{"addons": []any{"never-heard_of"}, "capabilities": []any{"x.y"}}
		},
		"not_null with default": func(d vfObj) {
			c := visibleForColumn(d, 0, 3)
			c["not_null"], c["default"] = true, "A1"
		},
		"not_null with a falsy default": func(d vfObj) {
			c := visibleForColumn(d, 0, 4)
			c["not_null"], c["default"] = true, 0
		},
		"not_null but readonly, own and in section": func(d vfObj) {
			for _, ci := range []int{3, 4} {
				c := visibleForColumn(d, 0, ci)
				c["not_null"], c["readonly"] = true, true
				c["visible_for"] = warehouse
			}
		},
		"with visible_when": func(d vfObj) {
			visibleForColumn(d, 0, 3)["visible_when"] = vfObj{"field": "name", "equals": "x"}
		},
		"column of a model with a steps layout": func(d vfObj) {
			visibleForModel(d, 0)["form_layout"].(vfObj)["mode"] = "steps"
			delete(visibleForSection(d, 0), "visible_for")
		},
	}
	for name, mut := range cases {
		t.Run(name, func(t *testing.T) {
			if err := Validate(visibleForRaw(t, mut)); err != nil {
				t.Fatalf("rejected: %v", err)
			}
		})
	}
	m, err := Parse([]byte(visibleForDoc))
	if err != nil {
		t.Fatal(err)
	}
	if vf := m.Models[0].Columns[3].VisibleFor; vf == nil || len(vf.Addons) != 1 || vf.Addons[0] != "warehouse" {
		t.Errorf("column visible_for = %+v", vf)
	}
	if vf := m.Models[0].FormLayout.Sections[0].VisibleFor; vf == nil || len(vf.Capabilities) != 1 || vf.Capabilities[0] != "commerce.shipping.rates" {
		t.Errorf("section visible_for = %+v", vf)
	}
}

func TestVisibleFor_SchemaRejects(t *testing.T) {
	cases := map[string]any{
		"empty object":         vfObj{},
		"empty addons":         vfObj{"addons": []any{}},
		"empty capabilities":   vfObj{"capabilities": []any{}},
		"blank addon":          vfObj{"addons": []any{""}},
		"malformed addon":      vfObj{"addons": []any{"Ware House"}},
		"blank capability":     vfObj{"capabilities": []any{""}},
		"duplicate addon":      vfObj{"addons": []any{"pos", "pos"}},
		"duplicate capability": vfObj{"capabilities": []any{"a.b", "a.b"}},
		"unknown key":          vfObj{"addons": []any{"pos"}, "roles": []any{"admin"}},
		"not an object":        "warehouse",
	}
	for name, vf := range cases {
		for place, set := range map[string]func(vfObj){
			"column":  func(d vfObj) { visibleForColumn(d, 0, 3)["visible_for"] = vf },
			"section": func(d vfObj) { visibleForSection(d, 0)["visible_for"] = vf },
		} {
			t.Run(name+"/"+place, func(t *testing.T) {
				err := Validate(visibleForRaw(t, set))
				if err == nil || !strings.Contains(err.Error(), "schema validation failed") {
					t.Fatalf("want a schema error, got %v", err)
				}
			})
		}
	}
}

// One case per place where the predicate is forbidden, asserted on the path.
// It goes through Validate, so it also proves the rules are wired in, and that
// they are errors with or without strict mode.
func TestVisibleFor_ForbiddenPlaces(t *testing.T) {
	warehouse := vfObj{"addons": []any{"warehouse"}}
	sections := func() vfObj {
		return vfObj{"mode": "sections", "sections": []any{vfObj{"key": "account", "visible_for": warehouse}}}
	}
	cases := []struct {
		name string
		mut  func(doc vfObj)
		want string
	}{
		{"not_null column without default", func(d vfObj) {
			visibleForColumn(d, 0, 3)["not_null"] = true
		}, `models[0].columns[3].visible_for is not allowed: column "bin_location"`},
		{"section with a not_null column without default", func(d vfObj) {
			visibleForColumn(d, 0, 4)["not_null"] = true
		}, `models[0].form_layout.sections[0].visible_for is not allowed: section "shipping" contains column "weight_kg"`},
		{"steps layout", func(d vfObj) {
			visibleForModel(d, 0)["form_layout"].(vfObj)["mode"] = "steps"
		}, `models[0].form_layout.sections[0].visible_for is not supported with form_layout.mode "steps"`},
		{"column of an extends model", func(d vfObj) {
			visibleForColumn(d, 1, 0)["visible_for"] = warehouse
		}, "models[1].columns[0].visible_for is not supported on a model with extends"},
		{"section of an extends model", func(d vfObj) {
			visibleForSection(d, 1)["visible_for"] = warehouse
		}, "models[1].form_layout.sections[0].visible_for is not supported on a model with extends"},
		{"extension column", func(d vfObj) {
			visibleForModel(d, 0)["extensions"] = []any{vfObj{"target_model": "crm.Customer", "columns": []any{
				vfObj{"name": "tax_code", "type": "text", "visible_for": warehouse}}}}
		}, "models[0].extensions[0].columns[0].visible_for is not supported on extension columns"},
		{"connector", func(d vfObj) {
			d["connectors"] = []any{vfObj{"key": "acme", "label": "Acme", "auth": "token", "form_layout": sections()}}
		}, "connectors[0].form_layout.sections[0].visible_for is only supported in models[].form_layout"},
		{"edge device", func(d vfObj) {
			d["edge_devices"] = []any{vfObj{"key": "printer", "transport": "ws", "capabilities": []any{"print"}, "form_layout": sections()}}
		}, "edge_devices[0].form_layout.sections[0].visible_for is only supported in models[].form_layout"},
		{"whitespace capability", func(d vfObj) {
			visibleForColumn(d, 0, 3)["visible_for"] = vfObj{"capabilities": []any{"  "}}
		}, "models[0].columns[3].visible_for.capabilities[0] is blank"},
		{"padded capability", func(d vfObj) {
			visibleForSection(d, 0)["visible_for"] = vfObj{"capabilities": []any{"a.b", " a.b"}}
		}, `models[0].form_layout.sections[0].visible_for.capabilities[1] "a.b" is duplicated`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			raw := visibleForRaw(t, tc.mut)
			for _, strict := range []bool{true, false} {
				_, err := ValidateWithOptions(raw, Options{Strict: strict})
				if err == nil || !strings.Contains(err.Error(), tc.want) {
					t.Fatalf("strict=%v: want %q, got %v", strict, tc.want, err)
				}
			}
		})
	}
}

// The typed rules hold by themselves, for lists the schema already stops.
func TestVisibleFor_KeyRules(t *testing.T) {
	cases := []struct {
		name string
		vf   VisibleFor
		want string
	}{
		{"empty", VisibleFor{}, "at is empty"},
		{"blank addon", VisibleFor{Addons: []string{""}}, "at.addons[0] is blank"},
		{"bad addon", VisibleFor{Addons: []string{"Pos"}}, "not a valid addon key"},
		{"duplicate addon", VisibleFor{Addons: []string{"pos", "pos"}}, "at.addons[1] \"pos\" is duplicated"},
		{"padded capability", VisibleFor{Capabilities: []string{" a.b"}}, "surrounding spaces"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := strings.Join(validateVisibleForKeys("at", &tc.vf), "; "); !strings.Contains(got, tc.want) {
				t.Fatalf("want %q, got %q", tc.want, got)
			}
		})
	}
}

func TestVisibleFor_SatisfiedBy(t *testing.T) {
	has := func(keys ...string) func(string) bool {
		return func(k string) bool {
			for _, x := range keys {
				if x == k {
					return true
				}
			}
			return false
		}
	}
	both := &VisibleFor{Addons: []string{"warehouse", "pos"}, Capabilities: []string{"ship.rates", "ship.track"}}
	addons := &VisibleFor{Addons: []string{"warehouse", "pos"}}
	caps := &VisibleFor{Capabilities: []string{"ship.rates"}}
	cases := []struct {
		name       string
		vf         *VisibleFor
		addon, cap func(string) bool
		want       bool
	}{
		{"nil receiver", nil, has(), has(), true},
		{"empty", &VisibleFor{}, has(), has(), true},
		{"empty, nil resolvers", &VisibleFor{}, nil, nil, true},
		{"none", both, has("crm"), has("x"), false},
		{"second addon", both, has("pos"), has(), true},
		{"second capability", both, has(), has("ship.track"), true},
		{"key in the wrong list", both, has("ship.rates"), has("pos"), false},
		{"nil addon resolver", both, nil, has(), true},
		{"nil capability resolver", both, has(), nil, true},
		{"addons only, unmet", addons, has(), has("ship.rates"), false},
		{"addons only ignores the nil capability resolver", addons, has(), nil, false},
		{"addons only, met", addons, has("warehouse"), nil, true},
		{"capabilities only ignores the nil addon resolver", caps, nil, has(), false},
		{"capabilities only, met", caps, nil, has("ship.rates"), true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.vf.SatisfiedBy(tc.addon, tc.cap); got != tc.want {
				t.Fatalf("SatisfiedBy = %v, want %v", got, tc.want)
			}
		})
	}
}
