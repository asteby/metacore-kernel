package dynamic

import (
	"reflect"
	"testing"

	"github.com/asteby/metacore-kernel/manifest"
	"github.com/asteby/metacore-kernel/modelbase"
)

func colByKey(t *testing.T, cols []modelbase.ColumnDef, key string) modelbase.ColumnDef {
	t.Helper()
	for _, c := range cols {
		if c.Key == key {
			return c
		}
	}
	t.Fatalf("column %q not derived", key)
	return modelbase.ColumnDef{}
}

func currencyOf(c modelbase.ColumnDef) any { return c.StyleConfig[RowCurrencyKey] }

func TestDeriveTableColumns_RowCurrencyByConvention(t *testing.T) {
	def := manifest.ModelDefinition{Columns: []manifest.ColumnDef{
		{Name: "name", Type: "text"},
		{Name: "total", Type: "decimal"},
		{Name: "currency_code", Type: "text"},
		{Name: "quantity", Type: "integer"},
	}}
	cols := DeriveTableColumns(def)
	if got := currencyOf(colByKey(t, cols, "total")); got != "currency_code" {
		t.Fatalf("total currency_field = %v, want currency_code", got)
	}
	for _, k := range []string{"name", "currency_code", "quantity"} {
		if c := colByKey(t, cols, k); c.StyleConfig != nil {
			t.Fatalf("%s must not be stamped, got %v", k, c.StyleConfig)
		}
	}
}

func TestDeriveTableColumns_RowCurrencyFromModelField(t *testing.T) {
	def := manifest.ModelDefinition{
		CurrencyField: "billing_currency",
		Columns: []manifest.ColumnDef{
			{Name: "unit_price", Type: "decimal"},
			{Name: "billing_currency", Type: "text"},
			{Name: "currency_code", Type: "text"},
			// Declared money style over a precision-suffixed type.
			{Name: "fee", Type: "numeric(18,4)", CellStyle: "currency"},
		},
	}
	cols := DeriveTableColumns(def)
	for _, k := range []string{"unit_price", "fee"} {
		if got := currencyOf(colByKey(t, cols, k)); got != "billing_currency" {
			t.Fatalf("%s currency_field = %v, want billing_currency (model field beats convention)", k, got)
		}
	}
}

func TestDeriveTableColumns_ExplicitColumnSourceWins(t *testing.T) {
	declared := map[string]interface{}{"currency_field": "fee_currency", "aggregate": "sum"}
	def := manifest.ModelDefinition{Columns: []manifest.ColumnDef{
		{Name: "total", Type: "decimal", StyleConfig: declared},
		{Name: "currency_code", Type: "text"},
		{Name: "fee_currency", Type: "text"},
	}}
	cols := DeriveTableColumns(def)
	if got := currencyOf(colByKey(t, cols, "total")); got != "fee_currency" {
		t.Fatalf("explicit currency_field lost: %v", got)
	}
}

func TestDeriveTableColumns_FixedCurrencyIsKept(t *testing.T) {
	def := manifest.ModelDefinition{Columns: []manifest.ColumnDef{
		{Name: "total", Type: "decimal", StyleConfig: map[string]interface{}{"currency": "EUR"}},
		{Name: "currency_code", Type: "text"},
	}}
	c := colByKey(t, DeriveTableColumns(def), "total")
	if _, stamped := c.StyleConfig[RowCurrencyKey]; stamped {
		t.Fatalf("a fixed currency must not be overridden by the row currency: %v", c.StyleConfig)
	}
	if c.StyleConfig["currency"] != "EUR" {
		t.Fatalf("fixed currency lost: %v", c.StyleConfig)
	}
}

func TestDeriveTableColumns_NoCurrencyColumnIsUnchanged(t *testing.T) {
	def := manifest.ModelDefinition{Columns: []manifest.ColumnDef{
		{Name: "total", Type: "decimal"},
		{Name: "name", Type: "text"},
	}}
	if c := colByKey(t, DeriveTableColumns(def), "total"); c.StyleConfig != nil {
		t.Fatalf("model without a currency column must be untouched, got %v", c.StyleConfig)
	}
}

func TestModelCurrencyField_FailsClosed(t *testing.T) {
	cases := map[string]manifest.ModelDefinition{
		"declared column missing": {CurrencyField: "nope", Columns: []manifest.ColumnDef{{Name: "currency_code", Type: "text"}}},
		"declared column numeric": {CurrencyField: "rate", Columns: []manifest.ColumnDef{{Name: "rate", Type: "decimal"}}},
		"conventional not text":   {Columns: []manifest.ColumnDef{{Name: "currency_code", Type: "integer"}}},
	}
	for name, def := range cases {
		if got := ModelCurrencyField(def); got != "" {
			t.Errorf("%s: ModelCurrencyField = %q, want empty", name, got)
		}
	}
	ok := manifest.ModelDefinition{Columns: []manifest.ColumnDef{{Name: "currency_code", Type: "varchar(3)"}}}
	if got := ModelCurrencyField(ok); got != "currency_code" {
		t.Errorf("varchar(3) currency column: %q", got)
	}
}

func TestStampRowCurrency_DoesNotMutateInput(t *testing.T) {
	in := map[string]interface{}{"aggregate": "sum"}
	out := StampRowCurrency(in, "currency", "decimal", "currency_code")
	if _, touched := in[RowCurrencyKey]; touched {
		t.Fatalf("input StyleConfig was mutated: %v", in)
	}
	want := map[string]interface{}{"aggregate": "sum", RowCurrencyKey: "currency_code"}
	if !reflect.DeepEqual(out, want) {
		t.Fatalf("stamped = %v, want %v", out, want)
	}
	if got := StampRowCurrency(in, "text", "text", "currency_code"); !reflect.DeepEqual(got, in) {
		t.Fatalf("non-money column must be returned untouched, got %v", got)
	}
}

func TestColumnCurrencyField(t *testing.T) {
	def := manifest.ModelDefinition{Columns: []manifest.ColumnDef{
		{Name: "total", Type: "decimal"},
		{Name: "fixed_price", Type: "decimal", StyleConfig: map[string]interface{}{"currency": "EUR"}},
		{Name: "name", Type: "text"},
		{Name: "currency_code", Type: "text"},
	}}
	if got := ColumnCurrencyField(def, "total"); got != "currency_code" {
		t.Errorf("total = %q", got)
	}
	for _, k := range []string{"fixed_price", "name", "currency_code", "missing"} {
		if got := ColumnCurrencyField(def, k); got != "" {
			t.Errorf("%s = %q, want empty", k, got)
		}
	}
}

func TestAggregateColumnSpecs_CarryRowCurrency(t *testing.T) {
	meta := &modelbase.TableMetadata{Columns: []modelbase.ColumnDef{
		{Key: "total", StyleConfig: map[string]interface{}{"aggregate": "sum", RowCurrencyKey: "currency_code"}},
		{Key: "cost", StyleConfig: map[string]interface{}{"aggregate": "sum"}},
		{Key: "name"},
	}}
	got := aggregateColumnSpecs(meta)
	want := []AggregateColumn{{Key: "total", CurrencyField: "currency_code"}, {Key: "cost"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("specs = %v, want %v", got, want)
	}
}

func TestNormalizeCurrencyKey(t *testing.T) {
	cases := []struct {
		in   any
		want string
	}{{nil, ""}, {"", ""}, {"  ", ""}, {"usd", "USD"}, {" Usd ", "USD"}, {[]byte("eur"), "EUR"}}
	for _, c := range cases {
		if got := NormalizeCurrencyKey(c.in); got != c.want {
			t.Errorf("NormalizeCurrencyKey(%#v) = %q, want %q", c.in, got, c.want)
		}
	}
}

// channel_orders names its currency column `currency`, not `currency_code`. The
// money columns of that model must follow it: this is the Gods Nutrition bug
// (a USD order printed as MXN because nothing stamped the row currency).
func TestDeriveTableColumns_RowCurrencyShortName(t *testing.T) {
	def := manifest.ModelDefinition{Columns: []manifest.ColumnDef{
		{Name: "subtotal", Type: "numeric"},
		{Name: "tax_amount", Type: "numeric"},
		{Name: "total", Type: "numeric"},
		{Name: "channel_fee_total", Type: "numeric"},
		{Name: "currency", Type: "text"},
		{Name: "status", Type: "text"},
	}}
	cols := DeriveTableColumns(def)
	for _, k := range []string{"subtotal", "tax_amount", "total", "channel_fee_total"} {
		if got := currencyOf(colByKey(t, cols, k)); got != "currency" {
			t.Errorf("%s currency_field = %v, want currency", k, got)
		}
		if got := ColumnCurrencyField(def, k); got != "currency" {
			t.Errorf("ColumnCurrencyField(%s) = %q, want currency", k, got)
		}
	}
	for _, k := range []string{"currency", "status"} {
		if c := colByKey(t, cols, k); c.StyleConfig != nil {
			t.Errorf("%s must not be stamped: %v", k, c.StyleConfig)
		}
	}
}

func TestModelCurrencyField_Conventions(t *testing.T) {
	text := func(n string) manifest.ColumnDef { return manifest.ColumnDef{Name: n, Type: "text"} }
	cases := []struct {
		name string
		def  manifest.ModelDefinition
		want string
	}{
		{"currency", manifest.ModelDefinition{Columns: []manifest.ColumnDef{text("currency")}}, "currency"},
		{"moneda", manifest.ModelDefinition{Columns: []manifest.ColumnDef{text("moneda")}}, "moneda"},
		{"currency_code first", manifest.ModelDefinition{Columns: []manifest.ColumnDef{text("currency"), text("currency_code")}}, "currency_code"},
		{"marker column", manifest.ModelDefinition{Columns: []manifest.ColumnDef{text("currency"), {Name: "iso", Type: "text", CellStyle: "currency_code"}}}, "iso"},
		{"declared wins", manifest.ModelDefinition{CurrencyField: "billing", Columns: []manifest.ColumnDef{text("currency"), text("billing")}}, "billing"},
		{"declared invalid does NOT fall back", manifest.ModelDefinition{CurrencyField: "nope", Columns: []manifest.ColumnDef{text("currency")}}, ""},
		{"non text currency", manifest.ModelDefinition{Columns: []manifest.ColumnDef{{Name: "currency", Type: "integer"}}}, ""},
	}
	for _, c := range cases {
		if got := ModelCurrencyField(c.def); got != c.want {
			t.Errorf("%s: got %q want %q", c.name, got, c.want)
		}
	}
}

// A precision suffix must not hide a money column from the heuristic.
func TestInferCellStyle_PrecisionMoney(t *testing.T) {
	if got := inferCellStyle("total", "numeric(18,2)"); got != "currency" {
		t.Fatalf("numeric(18,2) total style = %q, want currency", got)
	}
	if got := inferCellStyle("total", "text"); got == "currency" {
		t.Fatalf("text total must not be money")
	}
}
