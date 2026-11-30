package v3

import (
	"reflect"
	"strings"
	"testing"
)

func translModel(flagged []string, alias []string, extra ...map[string]interface{}) map[string]interface{} {
	cols := []interface{}{
		map[string]interface{}{"name": "id", "type": "uuid"},
		map[string]interface{}{"name": "organization_id", "type": "uuid", "not_null": true},
	}
	for _, c := range extra {
		cols = append(cols, c)
	}
	for _, n := range []string{"name", "description"} {
		col := map[string]interface{}{"name": n, "type": "text"}
		for _, f := range flagged {
			if f == n {
				col["translatable"] = true
			}
		}
		cols = append(cols, col)
	}
	m := map[string]interface{}{"key": "Product", "table": "products", "columns": cols}
	if alias != nil {
		m["translation_fields"] = alias
	}
	return m
}

var translationsCol = map[string]interface{}{"name": "translations", "type": "jsonb"}

func TestTranslatable_ValidAndEquivalent(t *testing.T) {
	for name, m := range map[string]map[string]interface{}{
		"canonical column flag": translModel([]string{"name", "description"}, nil, translationsCol),
		"legacy alias":          translModel(nil, []string{"name", "description"}, translationsCol),
		"both, same set":        translModel([]string{"name"}, []string{"name", "description"}, translationsCol),
		"nothing declared":      translModel(nil, nil),
	} {
		if err := Validate(mustJSON(t, aliasManifest(m))); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestTranslatable_Invalid(t *testing.T) {
	cases := map[string]struct {
		model map[string]interface{}
		want  string
	}{
		"flag without translations column":  {translModel([]string{"name"}, nil), "translations jsonb column"},
		"alias without translations column": {translModel(nil, []string{"name"}), "translations jsonb column"},
		"translations is not jsonb":         {translModel([]string{"name"}, nil, map[string]interface{}{"name": "translations", "type": "text"}), "translations jsonb column"},
		"flag on a non-text column": {translModel([]string{"name"}, nil, translationsCol,
			map[string]interface{}{"name": "price", "type": "numeric", "translatable": true}), `translation field "price" must be a text column`},
		"alias names a missing column": {translModel(nil, []string{"ghost"}, translationsCol), `translation field "ghost" must be a text column`},
	}
	for name, c := range cases {
		err := Validate(mustJSON(t, aliasManifest(c.model)))
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: got %v, want %q", name, err, c.want)
		}
	}
}

func TestModel_TranslatableFields(t *testing.T) {
	col := func(n string, tr bool) Column { return Column{Name: n, Type: "text", Translatable: tr} }
	cases := []struct {
		name string
		m    Model
		want []string
	}{
		{"none", Model{Columns: []Column{col("a", false)}}, nil},
		{"flags in column order", Model{Columns: []Column{col("a", true), col("b", false), col("c", true)}}, []string{"a", "c"}},
		{"alias only", Model{TranslationFields: []string{"b", "a"}, Columns: []Column{col("a", false), col("b", false)}}, []string{"b", "a"}},
		{"both equal sets give the same set", Model{TranslationFields: []string{"a", "c"}, Columns: []Column{col("a", true), col("c", true)}}, []string{"a", "c"}},
		{"union deduplicated, alias first", Model{TranslationFields: []string{"c"}, Columns: []Column{col("a", true), col("c", true)}}, []string{"c", "a"}},
	}
	for _, c := range cases {
		if got := c.m.TranslatableFields(); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: got %v, want %v", c.name, got, c.want)
		}
	}
}
