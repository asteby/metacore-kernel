package v3

import "testing"

func TestSharedDatasets(t *testing.T) {
	model := scopeModel("", map[string]any{"name": "data_owner_id", "type": "uuid", "readonly": true})
	dataset := map[string]any{"key": "catalog", "version": 1, "models": []string{"Product"}}
	tests := []struct {
		name   string
		groups []any
		valid  bool
	}{
		{"catalog", []any{dataset}, true},
		{"duplicate dataset", []any{dataset, dataset}, false},
		{"two possible owners", []any{dataset, map[string]any{"key": "other", "version": 1, "models": []string{"Product"}}}, false},
		{"missing model", []any{map[string]any{"key": "catalog", "version": 1, "models": []string{"Invented"}}}, false},
		{"invalid version", []any{map[string]any{"key": "catalog", "version": 0, "models": []string{"Product"}}}, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			m := aliasManifest(model)
			m["tenancy"] = map[string]any{"shared_datasets": tc.groups}
			err := Validate(mustJSON(t, m))
			if (err == nil) != tc.valid {
				t.Fatalf("valid=%v err=%v", tc.valid, err)
			}
		})
	}
}

func TestSharedDatasetsCompositionAndScope(t *testing.T) {
	cols := []Column{{Name: "data_owner_id", Type: "uuid", Readonly: true}}
	m := &Manifest{Kind: KindAddon, Models: []Model{
		{Key: "Product", Columns: cols, Relations: []ModelRelation{{Through: "Variant", Embed: true}}},
		{Key: "Variant", Columns: cols},
	}, Tenancy: &Tenancy{SharedDatasets: []SharedDataset{{Key: "catalog", Version: 1, Models: []string{"Product"}}}}}
	if len(validateSharedDatasets(m)) == 0 {
		t.Fatal("accepted a composed child with a different owner")
	}
	m.Tenancy.SharedDatasets[0].Models = append(m.Tenancy.SharedDatasets[0].Models, "Variant")
	if errs := validateSharedDatasets(m); len(errs) > 0 {
		t.Fatal(errs)
	}
	m.Models[1].Scope = ScopeMerchant
	if len(validateSharedDatasets(m)) == 0 {
		t.Fatal("accepted sharing of a model owned by one merchant")
	}
}

func TestSharedDatasetReferencesUseSameOwner(t *testing.T) {
	cols := []Column{{Name: "data_owner_id", Type: "uuid", Readonly: true}}
	m := &Manifest{
		Kind: KindAddon, Metadata: Metadata{Key: "products"},
		Tenancy: &Tenancy{SharedDatasets: []SharedDataset{{Key: "catalog", Version: 1, Models: []string{"Product", "Category"}}}},
		Models: []Model{
			{Key: "Product", Columns: cols, ForeignKeys: []ForeignKey{{References: Reference{Model: "products.Category"}}}},
			{Key: "Category", Columns: cols},
			{Key: "Sale", ForeignKeys: []ForeignKey{{References: Reference{Model: "products.Product"}}}},
		},
	}
	if errs := validateSharedDatasets(m); len(errs) > 0 {
		t.Fatal(errs)
	}
	for _, ref := range []string{"products.Sale", "other.Category"} {
		m.Models[0].ForeignKeys[0].References.Model = ref
		if len(validateSharedDatasets(m)) == 0 {
			t.Fatalf("accepted shared record with private foreign key %q", ref)
		}
	}
}
