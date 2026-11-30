package v3

import (
	"strings"
	"testing"
)

func summaryManifest(summary string) string {
	return `{
  "apiVersion": "asteby.com/v3", "kind": "Addon",
  "metadata": { "key": "sales", "name": "Sales", "version": "1.0.0" },
  "compatibility": { "requires": [ { "key": "kernel", "version": ">=0.1.0" } ] },
  "models": [
    { "key": "Order", "table": "orders", "label": "Orders",
      "columns": [ { "name": "id", "type": "uuid", "primary_key": true }, { "name": "organization_id", "type": "uuid", "not_null": true }, { "name": "number", "type": "text" } ],
      "relations": [ { "name": "items", "kind": "one_to_many", "through": "OrderItem", "foreign_key": "order_id", "summary": ` + summary + ` } ] },
    { "key": "OrderItem", "table": "order_items", "label": "Items",
      "columns": [ { "name": "id", "type": "uuid", "primary_key": true }, { "name": "organization_id", "type": "uuid", "not_null": true },
        { "name": "order_id", "type": "uuid" }, { "name": "product_name", "type": "text" }, { "name": "quantity", "type": "numeric" } ] }
  ]
}`
}

func TestRelationSummaryValidate(t *testing.T) {
	cases := []struct {
		name, summary, wantErr string
	}{
		{"ok", `{"key":"products","template":"{quantity} x {product_name}","limit":3,"order_by":"quantity","order":"desc","card_role":"subtitle"}`, ""},
		{"minimal", `{"key":"products","template":"{product_name}"}`, ""},
		{"collides with column", `{"key":"number","template":"{product_name}"}`, "collides"},
		{"bad key", `{"key":"Products","template":"{product_name}"}`, "key"},
		{"unknown placeholder", `{"key":"products","template":"{nope}"}`, "not a column"},
		{"no placeholder", `{"key":"products","template":"plain"}`, "placeholder"},
		{"limit too high", `{"key":"products","template":"{product_name}","limit":11}`, "limit"},
		{"bad order", `{"key":"products","template":"{product_name}","order":"up"}`, "order"},
		{"unknown order_by", `{"key":"products","template":"{product_name}","order_by":"zzz"}`, "order_by"},
		{"bad card_role", `{"key":"products","template":"{product_name}","card_role":"big"}`, "card_role"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			err := Validate([]byte(summaryManifest(c.summary)))
			if c.wantErr == "" {
				if err != nil {
					t.Fatalf("unexpected: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), c.wantErr) {
				t.Fatalf("want error containing %q, got %v", c.wantErr, err)
			}
		})
	}
}

func TestRelationSummaryReservedKeysAndFKIndexWarning(t *testing.T) {
	for _, key := range []string{"created_at", "updated_at", "data_owner_id", "deleted_at", "id"} {
		err := Validate([]byte(summaryManifest(`{"key":"` + key + `","template":"{product_name}"}`)))
		if err == nil || !strings.Contains(err.Error(), "reserved") && !strings.Contains(err.Error(), "collides") {
			t.Errorf("key %q must be rejected, got %v", key, err)
		}
	}
	warns, err := ValidateWithOptions([]byte(summaryManifest(`{"key":"products","template":"{product_name|-}"}`)), Options{})
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, w := range warns {
		if strings.Contains(w, "[relation_summary_fk_unindexed]") {
			found = true
		}
	}
	if !found {
		t.Fatalf("the unindexed foreign key must warn: %v", warns)
	}
	indexed := strings.Replace(summaryManifest(`{"key":"products","template":"{product_name}"}`),
		`{ "name": "order_id", "type": "uuid" }`, `{ "name": "order_id", "type": "uuid", "searchable": true }`, 1)
	warns, err = ValidateWithOptions([]byte(indexed), Options{})
	if err != nil {
		t.Fatal(err)
	}
	for _, w := range warns {
		if strings.Contains(w, "relation_summary_fk_unindexed") {
			t.Fatalf("an indexed foreign key must not warn: %v", warns)
		}
	}
}
