package manifest

import (
	"reflect"
	"testing"

	"github.com/asteby/metacore-kernel/manifest/v3"
)

// Both declaration forms (columns[].translatable and the legacy
// translation_fields alias) project the same effective set to the host.
func TestFromV3TranslatableFieldsBothForms(t *testing.T) {
	cols := func(flag bool) []v3.Column {
		return []v3.Column{{Name: "id", Type: "uuid"}, {Name: "name", Type: "text", Translatable: flag}, {Name: "translations", Type: "jsonb"}}
	}
	m := &v3.Manifest{Models: []v3.Model{
		{Key: "A", Table: "a", Columns: cols(true)},
		{Key: "B", Table: "b", TranslationFields: []string{"name"}, Columns: cols(false)},
		{Key: "C", Table: "c", Columns: cols(false)},
	}}
	defs := FromV3(m).ModelDefinitions
	if !reflect.DeepEqual(defs[0].TranslationFields, []string{"name"}) || !reflect.DeepEqual(defs[0].TranslationFields, defs[1].TranslationFields) {
		t.Fatalf("forms differ: %v vs %v", defs[0].TranslationFields, defs[1].TranslationFields)
	}
	if defs[2].TranslationFields != nil {
		t.Fatalf("undeclared model must project none: %v", defs[2].TranslationFields)
	}
}
