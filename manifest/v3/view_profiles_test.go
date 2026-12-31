package v3

import (
	"encoding/json"
	"os"
	"reflect"
	"regexp"
	"strings"
	"testing"
)

// viewProfilesDoc: Product has a required column (name), a required one that
// never reaches the form (folio), a readonly one, an embedded relation, one
// that is not, and a relation summary. Size extends a foreign model and
// StockItem gets a jsonb column; Extra extends an own model.
const viewProfilesDoc = `{
  "apiVersion": "asteby.com/v3",
  "kind": "Addon",
  "metadata": { "key": "shop", "name": "Shop", "version": "0.1.0" },
  "compatibility": { "requires": [ { "key": "kernel", "version": ">=0.1.0" }, { "key": "catalog", "version": ">=0.1.0" } ] },
  "extension_points": { "model_extensions_accepted": ["Product"] },
  "models": [
    {
      "key": "Product", "table": "shop_products", "label": "Products",
      "columns": [
        { "name": "id", "type": "uuid", "primary_key": true },
        { "name": "organization_id", "type": "uuid", "not_null": true },
        { "name": "name", "type": "text", "not_null": true },
        { "name": "folio", "type": "text", "not_null": true, "visibility": "table" },
        { "name": "total", "type": "numeric", "not_null": true, "readonly": true },
        { "name": "kind", "type": "text", "not_null": true, "default": "basic" },
        { "name": "weight", "type": "numeric" },
        { "name": "deleted_at", "type": "timestamptz" }
      ],
      "relations": [
        { "name": "variants", "kind": "one_to_many", "through": "Variant", "foreign_key": "product_id", "embed": true,
          "summary": { "key": "variant_names", "template": "{name}" } },
        { "name": "movements", "kind": "one_to_many", "through": "Variant", "foreign_key": "product_id" }
      ],
      "extensions": [ { "target_model": "stock.Item", "columns": [ { "name": "shelf", "type": "text" } ] } ]
    },
    {
      "key": "Variant", "table": "shop_variants", "label": "Variants",
      "columns": [
        { "name": "id", "type": "uuid", "primary_key": true },
        { "name": "organization_id", "type": "uuid", "not_null": true },
        { "name": "product_id", "type": "uuid", "ref": "Product" },
        { "name": "name", "type": "text" }
      ]
    },
    { "key": "Size", "table": "shop_sizes", "label": "Size", "extends": "catalog.Item",
      "columns": [ { "name": "width", "type": "integer" }, { "name": "unit", "type": "text", "not_null": true } ] },
    { "key": "Extra", "table": "shop_extras", "label": "Extra", "extends": "shop.Product",
      "columns": [ { "name": "color", "type": "text" } ] }
  ],
  "view_profiles": %s
}`

func viewProfilesRaw(profiles string) []byte {
	return []byte(strings.Replace(viewProfilesDoc, "%s", profiles, 1))
}

func TestViewProfiles_Valid(t *testing.T) {
	raw := viewProfilesRaw(`{
	  "standard": { "label": "shop.view.standard", "description": "Everyday fields", "models": {
	    "shop.Product": {
	      "table": { "main": ["name", "variant_names"], "rest": "secondary", "order": ["name"] },
	      "form": { "main": ["name", "relation:variants"], "secondary": ["Extra.color"], "rest": "secondary" }
	    } } },
	  "some_new_niche": { "models": {
	    "shop.Product": {
	      "all": { "off": ["folio", "total", "kind", "weight", "name"] },
	      "form": { "main": ["name"] }, "card": { "main": ["kind"] }, "detail": { "rest": "main" } },
	    "catalog.Item": { "form": { "main": ["width"] }, "all": { "main": ["unit"] } },
	    "stock.Item": { "all": { "off": ["shelf"] } } } },
	  "empty": { "models": {} }
	}`)
	for _, strict := range []bool{false, true} {
		if _, err := ValidateWithOptions(raw, Options{Strict: strict}); err != nil {
			t.Fatalf("strict=%v: %v", strict, err)
		}
	}
	var m Manifest
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	if got := m.ViewProfiles["standard"].Models["shop.Product"].Table.Rest; got != ViewRestSecondary {
		t.Errorf("rest = %q", got)
	}
}

func TestViewProfiles_Rules(t *testing.T) {
	product := func(blocks string) string {
		return `{"niche": {"models": {"shop.Product": ` + blocks + `}}}`
	}
	cases := []struct{ name, profiles, rule, contains string }{
		{"reserved key", `{"complete": {"models": {}}}`, RuleViewProfileKey, "reserved"},
		{"bad key", `{"Online-Store": {"models": {}}}`, RuleViewProfileKey, "Online-Store"},
		{"short key", `{"x": {"models": {}}}`, RuleViewProfileKey, `"x"`},
		{"unknown model", `{"niche": {"models": {"shop.Nope": {}}}}`, RuleViewProfileModel, "shop.Nope"},
		{"model without addon key", `{"niche": {"models": {"Product": {}}}}`, RuleViewProfileModel, "Product"},
		{"foreign model not extended", `{"niche": {"models": {"other.Thing": {}}}}`, RuleViewProfileModel, "other.Thing"},
		{"unknown column", product(`{"all": {"off": ["nope"]}}`), RuleViewProfileField, "all.off[0]"},
		{"unknown in order", product(`{"table": {"order": ["name", "nope"]}}`), RuleViewProfileField, "table.order[1]"},
		{"managed id", product(`{"all": {"off": ["id"]}}`), RuleViewProfileField, "managed by the host"},
		{"managed organization_id", product(`{"all": {"off": ["organization_id"]}}`), RuleViewProfileField, "managed by the host"},
		{"managed deleted_at", product(`{"all": {"off": ["deleted_at"]}}`), RuleViewProfileField, "managed by the host"},
		{"relation not embedded", product(`{"form": {"off": ["relation:movements"]}}`), RuleViewProfileField, "embed: true"},
		{"foreign column not contributed", `{"niche": {"models": {"catalog.Item": {"all": {"off": ["price"]}}}}}`, RuleViewProfileField, "contributes"},
		{"foreign column by served key", `{"niche": {"models": {"catalog.Item": {"all": {"off": ["Size.width"]}}}}}`, RuleViewProfileField, "contributes"},
		{"two lists", product(`{"form": {"main": ["weight"], "secondary": ["weight"]}}`), RuleViewProfileDuplicate, "already in main"},
		{"repeated in order", product(`{"form": {"order": ["weight", "weight"]}}`), RuleViewProfileDuplicate, "form.order[1]"},
		{"standard off", `{"standard": {"models": {"shop.Product": {"all": {"off": ["weight"]}}}}}`, RuleViewProfileStandardOff, "all.off"},
		{"required off in form", product(`{"form": {"off": ["name"]}}`), RuleViewProfileRequired, "form.off"},
		{"required secondary in form", product(`{"form": {"secondary": ["name"]}}`), RuleViewProfileRequired, "form.secondary"},
		{"required off by inheritance", product(`{"all": {"off": ["name"]}}`), RuleViewProfileRequired, "all.off"},
		{"required foreign", `{"niche": {"models": {"catalog.Item": {"all": {"off": ["unit"]}}}}}`, RuleViewProfileRequired, `"unit"`},
		{"foreign rest", `{"niche": {"models": {"catalog.Item": {"form": {"rest": "secondary"}}}}}`, RuleViewProfileForeignBlock, "form"},
		{"foreign order", `{"niche": {"models": {"catalog.Item": {"form": {"order": ["width"]}}}}}`, RuleViewProfileForeignBlock, "form"},
		{"rest off", product(`{"form": {"rest": "off"}}`), RuleViewProfileRest, `"off"`},
	}
	seen := map[string]bool{}
	for _, tc := range cases {
		seen[tc.rule] = true
		t.Run(tc.name, func(t *testing.T) {
			raw := viewProfilesRaw(tc.profiles)
			// The rules hold on the typed manifest, without the schema.
			var m Manifest
			if err := json.Unmarshal(raw, &m); err != nil {
				t.Fatal(err)
			}
			errs := validateViewProfiles(&m)
			if len(errs) != 1 || !strings.HasPrefix(errs[0], "["+tc.rule+"] ") || !strings.Contains(errs[0], tc.contains) {
				t.Errorf("want one [%s] error with %q, got %q", tc.rule, tc.contains, errs)
			}
			if again := validateViewProfiles(&m); !reflect.DeepEqual(errs, again) {
				t.Errorf("not deterministic: %q vs %q", errs, again)
			}
			// And the manifest is rejected in both modes.
			for _, strict := range []bool{false, true} {
				if _, err := ValidateWithOptions(raw, Options{Strict: strict}); err == nil {
					t.Errorf("strict=%v: accepted", strict)
				}
			}
		})
	}
	for _, r := range []string{RuleViewProfileKey, RuleViewProfileModel, RuleViewProfileField, RuleViewProfileDuplicate,
		RuleViewProfileStandardOff, RuleViewProfileRequired, RuleViewProfileForeignBlock, RuleViewProfileRest} {
		if !seen[r] {
			t.Errorf("rule %s has no case", r)
		}
	}
}

func TestViewProfiles_OnlyOnAddons(t *testing.T) {
	const doc = `{
	  "apiVersion": "asteby.com/v3", "kind": "Preset",
	  "metadata": { "key": "bundle", "name": "Bundle", "version": "0.1.0" },
	  "compatibility": { "requires": [ { "key": "kernel", "version": ">=0.1.0" } ] },
	  "preset": { "addons": [ { "key": "shop", "version": ">=0.1.0" } ],
	    "defaults": { "view_profile": { "profile": "niche", "models": { "shop.Product": { "all": { "off": ["weight"] } } } } } }%s
	}`
	if err := Validate([]byte(strings.Replace(doc, "%s", "", 1))); err != nil {
		t.Fatalf("preset.defaults.view_profile must be accepted: %v", err)
	}
	err := Validate([]byte(strings.Replace(doc, "%s", `, "view_profiles": {"standard": {"models": {}}}`, 1)))
	if err == nil || !strings.Contains(err.Error(), "["+RuleViewProfileKey+"]") {
		t.Fatalf("got %v", err)
	}
}

func TestViewProfiles_SchemaIsClosed(t *testing.T) {
	for name, profiles := range map[string]string{
		"profile":        `{"niche": {"models": {}, "extends": "standard"}}`,
		"missing models": `{"niche": {"label": "x"}}`,
		"surface":        `{"niche": {"models": {"shop.Product": {"kanban": {}}}}}`,
		"block":          `{"niche": {"models": {"shop.Product": {"form": {"hidden": ["weight"]}}}}}`,
		"repeated field": `{"niche": {"models": {"shop.Product": {"form": {"off": ["weight", "weight"]}}}}}`,
		"rest":           `{"niche": {"models": {"shop.Product": {"form": {"rest": "off"}}}}}`,
	} {
		if err := Validate(viewProfilesRaw(profiles)); err == nil || !strings.Contains(err.Error(), "schema validation failed") {
			t.Errorf("%s: want a schema error, got %v", name, err)
		}
	}
}

// Every rule id is documented.
func TestViewProfiles_RulesAreDocumented(t *testing.T) {
	doc, err := os.ReadFile("../../docs/spec/v3/README.md")
	if err != nil {
		t.Fatal(err)
	}
	src, err := os.ReadFile("view_profiles_validate.go")
	if err != nil {
		t.Fatal(err)
	}
	ids := regexp.MustCompile(`= "(view_profiles\.[a-z_]+)"`).FindAllStringSubmatch(string(src), -1)
	if len(ids) != 8 {
		t.Fatalf("found %d rule ids", len(ids))
	}
	for _, id := range ids {
		if !strings.Contains(string(doc), "`"+id[1]+"`") {
			t.Errorf("%s is not in docs/spec/v3/README.md", id[1])
		}
	}
}

func TestViewProfiles_AbsentKeyChangesNothing(t *testing.T) {
	raw, err := os.ReadFile("../../docs/spec/v3/examples/addon-example.json")
	if err != nil {
		t.Fatal(err)
	}
	var m Manifest
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	out, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(out), "view_profiles") {
		t.Error("a manifest without view_profiles must not gain the key")
	}
}
