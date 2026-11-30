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
