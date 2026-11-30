package v3

import (
	"fmt"
	"strings"
)

// Per-row currency: the single definition of "which column of a model holds the
// currency of its money values".
//
// A money value only means something next to its currency. The kernel resolves,
// for every model, the text column that carries the ISO currency of each row
// (dynamic.ModelCurrencyField) and serves it on each money column so no client
// ever has to guess. The vocabulary of that resolution lives here, in the leaf
// package every consumer already imports (the runtime in dynamic, the
// validator, host tools), so there is exactly one copy of it.
//
// Resolution precedence, strongest first:
//
//  1. Model.currency_field, declared by the author;
//  2. a text column whose display is CurrencyCodeCellStyle;
//  3. the first text column named like one of RowCurrencyConventions.
//
// Nothing here converts between currencies.

const (
	// RuleCurrencyFieldUnresolved: the model has money columns and a column that
	// looks like its currency (currency_iso, base_currency, moneda_pago, ...) but
	// the kernel cannot resolve it, so the amounts would be presented in the
	// ambient currency of the organization. Fix: declare Model.currency_field.
	// Warning-only in both modes.
	RuleCurrencyFieldUnresolved = "currency_field_unresolved"
	// RuleMoneyWithoutCurrency: a branch-scoped model has money columns and no
	// currency column at all, so in a multi-branch / multi-currency organization
	// its amounts have no currency of their own. Fix: add a currency column and
	// declare currency_field, or split the model per currency. Warning-only in
	// both modes (published addons predate the rule); strong wording on purpose.
	RuleMoneyWithoutCurrency = "money_without_currency"
)

// CurrencyCodeCellStyle is the column display an author sets on a text column
// to say "this column holds the ISO currency of the row" whatever its name.
const CurrencyCodeCellStyle = "currency_code"

// DefaultRowCurrencyColumn is the canonical conventional name of the column
// holding the ISO currency of a row.
const DefaultRowCurrencyColumn = "currency_code"

var rowCurrencyConventions = []string{DefaultRowCurrencyColumn, "currency", "moneda"}

// RowCurrencyConventions returns a copy of the ordered conventional names of a
// row-currency column (canonical first). Order is precedence when a model has
// several.
func RowCurrencyConventions() []string {
	return append([]string(nil), rowCurrencyConventions...)
}

// LooksLikeCurrencyColumn reports whether name is one of RowCurrencyConventions
// (case-insensitive). Name test only: resolving also needs a text column.
func LooksLikeCurrencyColumn(name string) bool {
	n := strings.ToLower(strings.TrimSpace(name))
	for _, c := range rowCurrencyConventions {
		if n == c {
			return true
		}
	}
	return false
}

// MoneyColumnName reports whether a (case-insensitive) column name reads as a
// monetary amount. Pure name heuristic; callers additionally gate on a numeric
// storage type.
func MoneyColumnName(name string) bool {
	n := strings.ToLower(strings.TrimSpace(name))
	switch n {
	case "price", "amount", "total", "cost", "subtotal", "balance", "paid":
		return true
	}
	for _, suf := range []string{"_price", "_amount", "_total", "_cost", "_subtotal", "_balance", "_paid"} {
		if strings.HasSuffix(n, suf) {
			return true
		}
	}
	return false
}

// isNumericColumnType reports whether a storage type carries a number
// (precision suffix tolerated: numeric(18,4)).
func isNumericColumnType(t string) bool {
	t = strings.ToLower(strings.TrimSpace(t))
	if i := strings.IndexByte(t, '('); i >= 0 {
		t = strings.TrimSpace(t[:i])
	}
	switch t {
	case "integer", "int", "bigint", "float", "numeric", "decimal", "number":
		return true
	}
	return false
}

// isMoneyColumn mirrors dynamic.IsMoneyColumn for a v3 column: an explicit
// display of currency|money, or (no display) a money-looking name, over a
// numeric type.
func isMoneyColumn(c Column) bool {
	if !isNumericColumnType(c.Type) {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(c.Display)) {
	case "currency", "money":
		return true
	case "":
		return MoneyColumnName(c.Name)
	}
	return false
}

// ResolveRowCurrency returns the column of mod that holds each row's currency,
// or "". It is the v3 twin of dynamic.ModelCurrencyField (which delegates its
// vocabulary here): declared Model.currency_field, else a text column displayed
// as CurrencyCodeCellStyle, else the first text column named like a convention.
// A declared field that is not a declared text column resolves to "" (the
// validator reports it as an error).
func ResolveRowCurrency(mod Model) string {
	text := func(name string) string {
		for _, c := range mod.Columns {
			if strings.EqualFold(c.Name, name) && isTextColumnType(c.Type) {
				return c.Name
			}
		}
		return ""
	}
	if f := strings.TrimSpace(mod.CurrencyField); f != "" {
		return text(f)
	}
	for _, c := range mod.Columns {
		if strings.EqualFold(strings.TrimSpace(c.Display), CurrencyCodeCellStyle) && isTextColumnType(c.Type) {
			return c.Name
		}
	}
	for _, conv := range rowCurrencyConventions {
		if n := text(conv); n != "" {
			return n
		}
	}
	return ""
}

// currencyLikeName reports a broader "this column is probably a currency"
// name than the conventions: contains currency / moneda / divisa.
func currencyLikeName(name string) bool {
	n := strings.ToLower(name)
	return strings.Contains(n, "currency") || strings.Contains(n, "moneda") || strings.Contains(n, "divisa")
}

// rowCurrencyWarnings returns the warning-only findings about how a model's
// money columns resolve their currency. Never an error: the rules are advice
// for authors in the compatibility window.
func rowCurrencyWarnings(mi int, mod Model) []string {
	var money []string
	for _, c := range mod.Columns {
		if isMoneyColumn(c) {
			money = append(money, c.Name)
		}
	}
	if len(money) == 0 || ResolveRowCurrency(mod) != "" {
		return nil
	}
	where := fmt.Sprintf("models[%d] (%s)", mi, mod.Key)
	for _, c := range mod.Columns {
		if currencyLikeName(c.Name) && c.Name != mod.CurrencyField {
			return []string{fmt.Sprintf("[%s] %s: money columns (%s) but column %q looks like their currency and is not resolvable; declare \"currency_field\": %q (it must be a text column) so each row shows its own currency instead of the organization's",
				RuleCurrencyFieldUnresolved, where, strings.Join(money, ", "), c.Name, c.Name)}
		}
	}
	switch mod.Scope.Effective() {
	case ScopeTenant, ScopeMerchant:
		return []string{fmt.Sprintf("[%s] %s: money columns (%s) and NO currency column: in an organization with branches in several currencies these amounts have no currency of their own and a client can only show the ambient one. Add a text currency column and declare \"currency_field\", or keep the model to a single-currency branch",
			RuleMoneyWithoutCurrency, where, strings.Join(money, ", "))}
	}
	return nil
}
