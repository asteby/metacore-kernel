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
