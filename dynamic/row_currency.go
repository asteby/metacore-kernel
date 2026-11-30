package dynamic

import (
	"strconv"
	"strings"

	"github.com/asteby/metacore-kernel/manifest"
	v3 "github.com/asteby/metacore-kernel/manifest/v3"
	"github.com/asteby/metacore-kernel/modelbase"
)

// Per-row currency.
//
// A money value only means something next to the currency it is written in. A
// model whose rows carry their own currency (an order stored in USD next to one
// stored in EUR) must therefore present every money column in the ROW's
// currency, never in one ambient currency of the organization or the viewer.
//
// The rule lives here and only here. The kernel decides which money columns of
// a model follow which currency column and serves that decision as
// ColumnDef.StyleConfig["currency_field"] (and TableMetadata.CurrencyField at
// the root). A client only reads it; it never re-derives it. The same stamped
// key drives the grouped footer totals (see Service.AggregateTotals), so the
// list, the footer and the dashboards agree on what "the currency of a row" is.
//
// Precedence, strongest first:
//
//  1. a column that declares its own currency_field or a fixed currency
//     (StyleConfig["currency_field"] / StyleConfig["currency"]) keeps it;
//  2. the model's Model.currency_field;
//  3. a text column the author marked as the currency of the row with
//     display "currency_code" (CurrencyCodeCellStyle);
//  4. by convention, the model's text column named like one of
//     RowCurrencyConventions (currency_code, currency, moneda), first match;
//  5. none: the column has no per-row currency and the scope's currency applies.
//
// There is no implicit currency conversion anywhere in this chain: a total is
// reported per currency, never converted into one.

// RowCurrencyKey is the StyleConfig key that names, for a money column, the
// column of the same row holding that row's ISO currency code. The cell
// renderer of the SDK already reads this key per row.
const RowCurrencyKey = "currency_field"

// RowCurrencyScope is the RowCurrencyKey value meaning "this amount is in the
// currency of the scope, not of a row column" (the explicit opt-out: a column's
// display_config.currency_field or Model.row_currency: false). Clients read it
// as: do not look in the row, use the scope currency. It is never a column name.
const RowCurrencyScope = v3.RowCurrencyScope

// fixedCurrencyKey is the StyleConfig key of a currency fixed by the author for
// every row of a column.
const fixedCurrencyKey = "currency"

// DefaultRowCurrencyColumn is the canonical conventional name of the column
// holding the ISO currency of a row. The vocabulary (this name, the other
// conventions, the CurrencyCodeCellStyle marker) lives in manifest/v3 so the
// validator, the runtime and host tools share one copy.
const DefaultRowCurrencyColumn = v3.DefaultRowCurrencyColumn

// CurrencyCodeCellStyle is the column display an author sets on a text column
// to say "this column holds the ISO currency of the row" whatever its name. A
// plain text renderer shows the code.
const CurrencyCodeCellStyle = v3.CurrencyCodeCellStyle

// RowCurrencyConventions returns the ordered conventional names of a
// row-currency column (currency_code, currency, moneda).
func RowCurrencyConventions() []string { return v3.RowCurrencyConventions() }

// ModelCurrencyField returns the column of def that holds each row's currency:
// the declared Model.currency_field; otherwise a text column marked with
// display "currency_code"; otherwise the first text column named like one of
// RowCurrencyConventions. It returns "" when the model has no per-row currency.
// The column must be a declared text column; anything else (including a
// declared currency_field that is not one) fails closed to "" so a money column
// is never stamped with a currency source that cannot hold a currency code.
func ModelCurrencyField(def manifest.ModelDefinition) string {
	cols := make([]v3.RowCurrencyColumn, len(def.Columns))
	for i, c := range def.Columns {
		cols[i] = v3.RowCurrencyColumn{Name: c.Name, Type: c.Type, Display: c.CellStyle}
	}
	return v3.ResolveRowCurrencyColumns(def.CurrencyField, ModelRowCurrencyOptOut(def), cols)
}

// ModelRowCurrencyOptOut reports Model.row_currency: false: the model's money
// columns are in the scope currency, never a row column.
func ModelRowCurrencyOptOut(def manifest.ModelDefinition) bool {
	return def.RowCurrency != nil && !*def.RowCurrency
}

// ModelRowCurrencySource is what DeriveTableColumns stamps on the money columns
// of def: the row currency column, RowCurrencyScope when the model opted out, or
// "" when there is none.
func ModelRowCurrencySource(def manifest.ModelDefinition) string {
	if ModelRowCurrencyOptOut(def) {
		return RowCurrencyScope
	}
	return ModelCurrencyField(def)
}

// IsMoneyColumn reports whether a column renders as money: its resolved cell
// style is currency (or money) over a numeric storage type.
func IsMoneyColumn(cellStyle, typ string) bool {
	switch strings.ToLower(strings.TrimSpace(cellStyle)) {
	case "currency", "money":
		return ColumnUIType(baseStorageType(typ)) == "number"
	}
	return false
}

// baseStorageType drops a precision suffix: numeric(18,4) is numeric.
func baseStorageType(typ string) string {
	typ = strings.ToLower(strings.TrimSpace(typ))
	if i := strings.IndexByte(typ, '('); i >= 0 {
		typ = strings.TrimSpace(typ[:i])
	}
	return typ
}

// StampRowCurrency returns the StyleConfig a column is served with once the
// model's per-row currency is applied. A money column without its own
// currency_field and without a fixed currency gets RowCurrencyKey = modelField.
// Any other column, a model without a currency field, and a column that
// already declares its own source are returned untouched. The input map is
// never mutated: the stamped result is a clone, so the manifest's declared
// StyleConfig stays exactly as the author wrote it.
func StampRowCurrency(styleConfig map[string]interface{}, cellStyle, typ, modelField string) map[string]interface{} {
	if modelField == "" || !IsMoneyColumn(cellStyle, typ) {
		return styleConfig
	}
	if declaredString(styleConfig, RowCurrencyKey) != "" || declaredString(styleConfig, fixedCurrencyKey) != "" {
		return styleConfig
	}
	out := make(map[string]interface{}, len(styleConfig)+1)
	for k, v := range styleConfig {
		out[k] = v
	}
	out[RowCurrencyKey] = modelField
	return out
}

// MoneyDecimalsKey is the StyleConfig key holding how many decimals a money
// column prints (the SDK reads it; default 2).
const MoneyDecimalsKey = "decimals"

// NumericScale returns the scale s of a numeric(p,s) / decimal(p,s) storage
// type, and false when the type declares none.
func NumericScale(typ string) (int, bool) {
	typ = strings.TrimSpace(typ)
	open, closeIdx := strings.IndexByte(typ, '('), strings.IndexByte(typ, ')')
	if open < 0 || closeIdx < open {
		return 0, false
	}
	parts := strings.Split(typ[open+1:closeIdx], ",")
	if len(parts) != 2 {
		return 0, false
	}
	s, err := strconv.Atoi(strings.TrimSpace(parts[1]))
	if err != nil || s < 0 {
		return 0, false
	}
	return s, true
}

// StampMoneyDecimals serves the scale of a money column declared numeric(p,s)
// with s > 2 as StyleConfig["decimals"], so costs kept to 4 decimals are not
// printed as cents. A column that declares its own decimals, a non-money
// column and a scale of 2 or less are returned untouched; the input map is
// never mutated.
func StampMoneyDecimals(styleConfig map[string]interface{}, cellStyle, typ string) map[string]interface{} {
	if !IsMoneyColumn(cellStyle, typ) {
		return styleConfig
	}
	scale, ok := NumericScale(typ)
	if !ok || scale <= 2 {
		return styleConfig
	}
	if _, declared := styleConfig[MoneyDecimalsKey]; declared {
		return styleConfig
	}
	out := make(map[string]interface{}, len(styleConfig)+1)
	for k, v := range styleConfig {
		out[k] = v
	}
	out[MoneyDecimalsKey] = scale
	return out
}

// ColumnCurrencyField returns the column holding the per-row currency of the
// named column of def, or "" when the column has none: it is not money, it has a
// fixed currency, or the model has no currency field. It applies the same
// precedence as DeriveTableColumns and is the entry point for callers that hold
// a model definition rather than served metadata.
func ColumnCurrencyField(def manifest.ModelDefinition, column string) string {
	for _, c := range def.Columns {
		if !strings.EqualFold(c.Name, column) {
			continue
		}
		style := c.CellStyle
		if style == "" {
			style = inferCellStyle(c.Name, c.Type)
		}
		return rowCurrencyOf(StampRowCurrency(c.StyleConfig, style, c.Type, ModelRowCurrencySource(def)))
	}
	return ""
}

// rowCurrencyOf reads the per-row currency column out of a (stamped)
// StyleConfig; a column that only has a fixed currency has none.
func rowCurrencyOf(styleConfig map[string]interface{}) string {
	if f := declaredString(styleConfig, RowCurrencyKey); f != RowCurrencyScope {
		return f
	}
	return "" // the scope currency: no row column, so no per-currency grouping
}

// columnRowCurrency is rowCurrencyOf over a served column.
func columnRowCurrency(col modelbase.ColumnDef) string {
	return rowCurrencyOf(col.StyleConfig)
}

// declaredString returns the trimmed string at key, or "" when it is absent or
// not a string.
func declaredString(m map[string]interface{}, key string) string {
	if v, ok := m[key].(string); ok {
		return strings.TrimSpace(v)
	}
	return ""
}
