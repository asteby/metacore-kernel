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

// RowCurrencyScope is the value of a money column's currency_field (and of the
// style_config key the kernel serves) that says "this amount is in the currency
// of the scope, not of a row column": the explicit opt-out of the per-row
// currency. Authors write it as display_config.currency_field: "@scope" on a
// column, or as Model.row_currency: false for the whole model.
const RowCurrencyScope = "@scope"

// IsCurrencyHolderType reports whether a storage type can hold an ISO currency
// code: text, string, varchar, varchar(n). The one definition shared by the
// resolver and the runtime.
func IsCurrencyHolderType(t string) bool {
	t = strings.ToLower(strings.TrimSpace(t))
	return t == "text" || t == "string" || t == "varchar" || strings.HasPrefix(t, "varchar(")
}

// RowCurrencyColumn is the minimal, representation-neutral view of a column the
// resolver needs, so the v3 manifest and the runtime's ModelDefinition resolve
// through the SAME code (ResolveRowCurrencyColumns).
type RowCurrencyColumn struct {
	Name string
	Type string
	// Display is the column's cell renderer (v3 display / legacy CellStyle).
	Display string
}

// ResolveRowCurrencyColumns is THE resolver of "the column holding the
// currency of each row": declared (Model.currency_field) > a text column
// displayed as CurrencyCodeCellStyle > the first text column named like one of
// RowCurrencyConventions > "". optOut (Model.row_currency: false) resolves to
// "". A declared field that is not a declared text column resolves to "" and
// does NOT fall back to the convention (the validator reports it).
func ResolveRowCurrencyColumns(declared string, optOut bool, cols []RowCurrencyColumn) string {
	if optOut {
		return ""
	}
	text := func(name string) string {
		for _, c := range cols {
			if strings.EqualFold(c.Name, name) && IsCurrencyHolderType(c.Type) {
				return c.Name
			}
		}
		return ""
	}
	if f := strings.TrimSpace(declared); f != "" {
		return text(f)
	}
	for _, c := range cols {
		if strings.EqualFold(strings.TrimSpace(c.Display), CurrencyCodeCellStyle) && IsCurrencyHolderType(c.Type) {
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

// ResolveRowCurrency is ResolveRowCurrencyColumns over a v3 model.
func ResolveRowCurrency(mod Model) string {
	cols := make([]RowCurrencyColumn, len(mod.Columns))
	for i, c := range mod.Columns {
		cols[i] = RowCurrencyColumn{Name: c.Name, Type: c.Type, Display: c.Display}
	}
	return ResolveRowCurrencyColumns(mod.CurrencyField, mod.RowCurrencyOptOut(), cols)
}

// RowCurrencyOptOut reports Model.row_currency: false.
func (m Model) RowCurrencyOptOut() bool { return m.RowCurrency != nil && !*m.RowCurrency }

// columnOptsOutOfRowCurrency: the column serves its own source (a currency_field,
// including "@scope") or a fixed currency, so the model-level resolution does
// not apply to it.
func columnOptsOutOfRowCurrency(c Column) bool {
	for _, k := range []string{"currency_field", "currency"} {
		if v, ok := c.DisplayConfig[k].(string); ok && strings.TrimSpace(v) != "" {
			return true
		}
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

// currencyLikeName reports a broader "this column is probably a currency"
// name than the conventions: contains currency / moneda / divisa.
func currencyLikeName(name string) bool {
	n := strings.ToLower(name)
	return strings.Contains(n, "currency") || strings.Contains(n, "moneda") || strings.Contains(n, "divisa")
}

// rowCurrencyWarnings returns the warning-only findings about how a model's
// money columns resolve their currency. Never an error: the rules are advice
// for authors in the compatibility window. Silent when the author already made
// a decision: a declared currency_field (validated as an error elsewhere),
// row_currency: false, or a column that names its own source.
func rowCurrencyWarnings(mi int, mod Model) []string {
	if strings.TrimSpace(mod.CurrencyField) != "" || mod.RowCurrencyOptOut() {
		return nil
	}
	var money []string
	for _, c := range mod.Columns {
		if isMoneyColumn(c) && !columnOptsOutOfRowCurrency(c) {
			money = append(money, c.Name)
		}
	}
	if len(money) == 0 || ResolveRowCurrency(mod) != "" {
		return nil
	}
	where := fmt.Sprintf("models[%d] (%s)", mi, mod.Key)
	for _, c := range mod.Columns {
		if !currencyLikeName(c.Name) {
			continue
		}
		if IsCurrencyHolderType(c.Type) {
			return []string{fmt.Sprintf("[%s] %s: money columns (%s) and a text column %q that looks like their currency, but its name is not one of the conventions (%s): declare \"currency_field\": %q so each row shows its own currency instead of the organization's",
				RuleCurrencyFieldUnresolved, where, strings.Join(money, ", "), c.Name, strings.Join(rowCurrencyConventions, ", "), c.Name)}
		}
		return []string{fmt.Sprintf("[%s] %s: money columns (%s) and a column %q that looks like their currency but is %q, not text, so it cannot hold a currency code and the amounts have no row currency",
			RuleCurrencyFieldUnresolved, where, strings.Join(money, ", "), c.Name, c.Type)}
	}
	switch mod.Scope.Effective() {
	case ScopeTenant, ScopeMerchant:
		return []string{fmt.Sprintf("[%s] %s: money columns (%s) and NO currency column: in an organization with branches in several currencies a client can only show these amounts in the ambient (scope) currency. Add a text currency column (currency_code, currency or moneda, or declare \"currency_field\"); if the amounts really are in the base/scope currency, say so with \"row_currency\": false on the model or display_config.currency_field: \"@scope\" on the column",
			RuleMoneyWithoutCurrency, where, strings.Join(money, ", "))}
	}
	return nil
}
