package v3

import (
	"strings"
	"testing"
)

func col(name, typ string) Column { return Column{Name: name, Type: typ} }

func TestResolveRowCurrency(t *testing.T) {
	cases := []struct {
		name string
		mod  Model
		want string
	}{
		{"canonical", Model{Columns: []Column{col("total", "numeric"), col("currency_code", "text")}}, "currency_code"},
		{"short name (channel_orders)", Model{Columns: []Column{col("total", "numeric"), col("currency", "text")}}, "currency"},
		{"spanish", Model{Columns: []Column{col("total", "numeric"), col("moneda", "varchar(3)")}}, "moneda"},
		{"canonical beats short", Model{Columns: []Column{col("currency", "text"), col("currency_code", "text")}}, "currency_code"},
		{"declared beats convention", Model{CurrencyField: "billing", Columns: []Column{col("currency_code", "text"), col("billing", "text")}}, "billing"},
		{"display marker beats convention", Model{Columns: []Column{col("currency", "text"), {Name: "iso", Type: "text", Display: "currency_code"}}}, "iso"},
		{"declared but not text fails closed", Model{CurrencyField: "rate", Columns: []Column{col("rate", "numeric"), col("currency", "text")}}, ""},
		{"non-text convention ignored", Model{Columns: []Column{col("currency", "integer")}}, ""},
		{"none", Model{Columns: []Column{col("total", "numeric")}}, ""},
	}
	for _, c := range cases {
		if got := ResolveRowCurrency(c.mod); got != c.want {
			t.Errorf("%s: got %q want %q", c.name, got, c.want)
		}
	}
}

func TestRowCurrencyWarnings(t *testing.T) {
	money := col("total", "numeric")
	cases := []struct {
		name string
		mod  Model
		rule string // "" = no warning
	}{
		{"resolved by convention", Model{Key: "A", Columns: []Column{money, col("currency", "text")}}, ""},
		{"resolved by declaration", Model{Key: "A", CurrencyField: "iso", Columns: []Column{money, col("iso", "text")}}, ""},
		{"currency-like but unresolvable", Model{Key: "A", Columns: []Column{money, col("base_currency", "text")}}, RuleCurrencyFieldUnresolved},
		{"currency-like but not text", Model{Key: "A", Columns: []Column{money, col("currency", "integer")}}, RuleCurrencyFieldUnresolved},
		{"money without any currency, tenant scope", Model{Key: "A", Columns: []Column{money}}, RuleMoneyWithoutCurrency},
		{"money without currency, merchant scope", Model{Key: "A", Scope: ScopeMerchant, Columns: []Column{money}}, RuleMoneyWithoutCurrency},
		{"money without currency, group scope is quiet", Model{Key: "A", Scope: ScopeGroup, Columns: []Column{money}}, ""},
		{"no money, no warning", Model{Key: "A", Columns: []Column{col("name", "text"), col("base_currency", "text")}}, ""},
		{"numeric(18,2) money counts", Model{Key: "A", Columns: []Column{col("total", "numeric(18,2)")}}, RuleMoneyWithoutCurrency},
		{"explicit display currency counts", Model{Key: "A", Columns: []Column{{Name: "fee", Type: "numeric", Display: "currency"}}}, RuleMoneyWithoutCurrency},
		{"percent column is not money", Model{Key: "A", Columns: []Column{col("rate", "numeric")}}, ""},
	}
	for _, c := range cases {
		got := rowCurrencyWarnings(0, c.mod)
		switch {
		case c.rule == "" && len(got) != 0:
			t.Errorf("%s: unexpected warnings %v", c.name, got)
		case c.rule != "" && (len(got) != 1 || !strings.Contains(got[0], "["+c.rule+"]")):
			t.Errorf("%s: warnings %v, want one of rule %s", c.name, got, c.rule)
		}
	}
}

// The rules are advice: a manifest that trips them still validates in BOTH
// modes and reports the warning.
func TestRowCurrencyRules_WarnOnlyInValidate(t *testing.T) {
	for _, strict := range []bool{false, true} {
		raw := hubMutate(t, func(m map[string]any) {
			mod := model0(m)
			mod["columns"] = append(mod["columns"].([]any),
				map[string]any{"name": "total", "type": "numeric"},
				map[string]any{"name": "base_currency", "type": "text"})
		})
		warns, err := ValidateWithOptions(raw, Options{Strict: strict})
		if err != nil {
			t.Fatalf("strict=%v: row-currency rules must never be errors: %v", strict, err)
		}
		found := false
		for _, w := range warns {
			if strings.Contains(w, "["+RuleCurrencyFieldUnresolved+"]") {
				found = true
			}
		}
		if !found {
			t.Fatalf("strict=%v: warning %s missing in %v", strict, RuleCurrencyFieldUnresolved, warns)
		}
	}
}

func TestResolveRowCurrency_OptOut(t *testing.T) {
	off, on := false, true
	m := Model{Columns: []Column{col("total", "numeric"), col("currency", "text")}}
	if got := ResolveRowCurrency(m); got != "currency" {
		t.Fatalf("baseline: %q", got)
	}
	m.RowCurrency = &off
	if got := ResolveRowCurrency(m); got != "" {
		t.Fatalf("row_currency:false must resolve to none, got %q", got)
	}
	m.CurrencyField = "currency"
	if got := ResolveRowCurrency(m); got != "" {
		t.Fatalf("row_currency:false beats a declared currency_field, got %q", got)
	}
	m.RowCurrency = &on
	if got := ResolveRowCurrency(m); got != "currency" {
		t.Fatalf("row_currency:true resolves as usual, got %q", got)
	}
}

func TestRowCurrencyWarnings_DecisionsSilenceThem(t *testing.T) {
	off := false
	money := col("total", "numeric")
	cases := map[string]Model{
		"opted out":                {Key: "A", RowCurrency: &off, Columns: []Column{money}},
		"declared (even invalid)":  {Key: "A", CurrencyField: "nope", Columns: []Column{money}},
		"column names its own src": {Key: "A", Columns: []Column{{Name: "total", Type: "numeric", DisplayConfig: map[string]interface{}{"currency_field": "@scope"}}}},
		"column fixed currency":    {Key: "A", Columns: []Column{{Name: "total", Type: "numeric", DisplayConfig: map[string]interface{}{"currency": "EUR"}}}},
	}
	for name, m := range cases {
		if got := rowCurrencyWarnings(0, m); len(got) != 0 {
			t.Errorf("%s: unexpected warnings %v", name, got)
		}
	}
	// A currency-looking column that is not text says WHY (not "declare currency_field").
	got := rowCurrencyWarnings(0, Model{Key: "A", Columns: []Column{money, col("currency_id", "uuid")}})
	if len(got) != 1 || !strings.Contains(got[0], "not text") {
		t.Fatalf("non-text currency-like column: %v", got)
	}
	// The no-currency advice names the way out.
	got = rowCurrencyWarnings(0, Model{Key: "A", Columns: []Column{money}})
	if len(got) != 1 || !strings.Contains(got[0], "row_currency") || !strings.Contains(got[0], "@scope") {
		t.Fatalf("money_without_currency advice must name the opt-out: %v", got)
	}
}
