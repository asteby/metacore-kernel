package dynamic

import (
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
	if field := strings.TrimSpace(def.CurrencyField); field != "" {
		return textColumnNamed(def, field)
	}
	for _, c := range def.Columns {
		if strings.EqualFold(strings.TrimSpace(c.CellStyle), CurrencyCodeCellStyle) && isCurrencyHolder(c) {
			return c.Name
		}
	}
	for _, conv := range v3.RowCurrencyConventions() {
		if name := textColumnNamed(def, conv); name != "" {
			return name
		}
	}
	return ""
}

// textColumnNamed returns the declared name of the text column called field
// (case-insensitive), or "".
func textColumnNamed(def manifest.ModelDefinition, field string) string {
	for _, c := range def.Columns {
		if strings.EqualFold(c.Name, field) && isCurrencyHolder(c) {
			return c.Name
		}
	}
	return ""
}

// isCurrencyHolder reports whether a column can hold an ISO currency code: a
// text-typed column.
func isCurrencyHolder(c manifest.ColumnDef) bool {
	return ColumnUIType(c.Type) == "text" && isTextColumnType(c.Type)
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
		return rowCurrencyOf(StampRowCurrency(c.StyleConfig, style, c.Type, ModelCurrencyField(def)))
	}
	return ""
}

// rowCurrencyOf reads the per-row currency column out of a (stamped)
// StyleConfig; a column that only has a fixed currency has none.
func rowCurrencyOf(styleConfig map[string]interface{}) string {
	return declaredString(styleConfig, RowCurrencyKey)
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
