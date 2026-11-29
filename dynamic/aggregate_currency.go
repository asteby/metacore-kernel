package dynamic

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"gorm.io/gorm"

	"github.com/asteby/metacore-kernel/modelbase"
	"github.com/asteby/metacore-kernel/money"
	"github.com/asteby/metacore-kernel/query"
)

// AggregateColumn names one column to total and, optionally, the column of the
// same row that holds the currency of its values. A column with a CurrencyField
// is totalled PER CURRENCY: amounts in different currencies are never added
// together and never converted into one.
type AggregateColumn struct {
	// Key is the column to sum.
	Key string
	// CurrencyField is the column holding each row's ISO currency code. Empty =
	// the column has no per-row currency and is summed as one figure.
	CurrencyField string
}

// AggregateTotals is the result of Service.AggregateTotals.
type AggregateTotals struct {
	// Totals maps a column to its total. For a column with a per-row currency the
	// value is the total of the single currency group when there is exactly one,
	// and nil otherwise (several currencies, no rows, or a currency column the
	// caller cannot read), so a client that ignores ByCurrency shows "no figure"
	// and never a mix of currencies.
	Totals map[string]any
	// ByCurrency holds, for every column that has a per-row currency and a
	// readable currency column, its total per currency. Keys are the ISO code
	// upper-cased and trimmed; rows with a NULL or blank currency are one group
	// under "". Columns without a per-row currency, and columns whose currency
	// column is not readable, have no entry (fail closed).
	ByCurrency map[string]map[string]any
}

// Aggregate runs a single SELECT SUM(col) ... over the FILTERED set for each
// column in `columns`, applying the SAME relation filters, column filters,
// search and tenant scope as List — but NO sort, pagination or preloads. It
// returns one map keyed by column name to the summed value, so the host can
// render a table footer whose totals match the filtered list (not the visible
// page). Columns that are unknown or unsafe are dropped by the builder's
// whitelist (applyAggregations) exactly like a garbage sort param, so the
// caller never has to pre-validate the column set.
//
// It is the currency-unaware form of AggregateTotals: every column is summed as
// one figure. Use AggregateTotals for money columns that carry a per-row
// currency.
func (s *Service) Aggregate(ctx context.Context, model string, user modelbase.AuthUser, params query.Params, columns []string) (map[string]any, error) {
	cols := make([]AggregateColumn, 0, len(columns))
	for _, c := range columns {
		cols = append(cols, AggregateColumn{Key: c})
	}
	res, err := s.AggregateTotals(ctx, model, user, params, cols)
	if err != nil {
		return nil, err
	}
	return res.Totals, nil
}

// AggregateTotals totals the given columns over the filtered set, applying the
// same filters, search and every tenant scoper (organization, branch / owner,
// market) as List. Columns with no CurrencyField are summed exactly as
// Aggregate does. Columns with one are summed in a single GROUP BY query on the
// currency column, then merged per normalized currency code with exact decimal
// arithmetic (no floating point), so two spellings of one code ("usd", " USD ")
// and NULL / blank currencies collapse into one group each. A currency column
// the caller may not read (or that the model does not expose) yields a nil
// total and no ByCurrency entry rather than a figure of unknown currency.
func (s *Service) AggregateTotals(ctx context.Context, model string, user modelbase.AuthUser, params query.Params, columns []AggregateColumn) (AggregateTotals, error) {
	out := AggregateTotals{Totals: map[string]any{}}
	instance, tableMeta, err := s.resolveModel(ctx, model)
	if err != nil {
		return out, err
	}
	if err := s.authorize(ctx, user, model, instance, modelbase.AccessList); err != nil {
		return out, err
	}
	// Column read gate: a footer total over a hidden column (the sum of the
	// costs) is dropped like an unknown column; a client filter over one is
	// refused.
	mask := s.readMask(ctx, model, tableMeta, user, 0)
	if err := mask.CheckParams(params); err != nil {
		return out, err
	}
	tableMeta = mask.TableMeta(tableMeta)

	// Split the readable columns into those summed as one figure and those
	// summed per currency, grouped by their currency column.
	var plain []string
	perCurrency := map[string][]string{} // currency column → amount columns
	var order []string                   // currency columns, first-seen order
	seen := map[string]struct{}{}
	for _, c := range columns {
		key := strings.TrimSpace(c.Key)
		if key == "" || mask.Denied(key) {
			continue
		}
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		cf := strings.TrimSpace(c.CurrencyField)
		if cf == "" {
			plain = append(plain, key)
			continue
		}
		// An amount column the model does not expose is dropped, like in the
		// legacy path. A currency column that is hidden, unexposed or not a
		// plain identifier leaves the total without a figure.
		if !metaHasColumn(tableMeta, key) {
			continue
		}
		if mask.Denied(cf) || !metaHasColumn(tableMeta, cf) || !safeColumn.MatchString(cf) {
			out.Totals[key] = nil
			continue
		}
		if _, ok := perCurrency[cf]; !ok {
			order = append(order, cf)
		}
		perCurrency[cf] = append(perCurrency[cf], key)
	}
	if len(plain) == 0 && len(perCurrency) == 0 {
		return out, nil
	}

	tableName, err := s.tableNameFor(ctx, model, instance)
	if err != nil {
		return out, err
	}
	exts := s.resolveExtensions(ctx, model)
	builder := query.New(tableMeta, s.listBuilderOpts()...).WithTableName(tableName).
		WithRefSearch(s.refSearchFor(ctx, tableMeta, params.Search, user)).
		WithUUIDColumns(uuidColumnsOf(instance)).
		WithExtensions(queryExtensions(mask.extensions(exts)))
	if rels, ok := instance.(modelbase.HasRelations); ok {
		builder = builder.WithRelations(rels.DefineRelations())
	}
	if err := builder.CheckFilters(params); err != nil {
		return out, err
	}

	// run builds a fresh scoped query (every call re-applies the tenant scope)
	// with the given SUM columns and GROUP BY over the filtered set.
	run := func(sumCols []string, groupBy []string) (*gorm.DB, error) {
		aggs := make([]query.Aggregation, 0, len(sumCols))
		for _, col := range sumCols {
			aggs = append(aggs, query.Aggregation{Func: query.AggSum, Field: col, Alias: col})
		}
		p := params
		// Overlay the aggregations onto the parsed list params so the footer
		// carries the SAME relation filters / column filters / search the list
		// does. A total is never sorted; and an inbound group_by is replaced by
		// ours so the grouping can only be the currency column.
		p.Aggregations = aggs
		p.GroupBy = groupBy
		p.SortBy = ""
		db := s.tableDB(ctx, s.db.WithContext(ctx), tableName, instance)
		db, err := s.scopeRead(db, instance, user)
		if err != nil {
			return nil, err
		}
		// The footer scans into a map (no schema) — mirror Find's soft-delete
		// filter or totals include rows the list never shows.
		db = scopeSoftDelete(db, instance)
		return builder.ApplyForAggregate(db, p), nil
	}

	if len(plain) > 0 {
		db, err := run(plain, nil)
		if err != nil {
			return out, err
		}
		row := map[string]any{}
		if err := db.Take(&row).Error; err != nil {
			return out, fmt.Errorf("dynamic: aggregate: %w", err)
		}
		for k, v := range row {
			out.Totals[k] = v
		}
	}

	for _, cf := range order {
		amounts := perCurrency[cf]
		db, err := run(amounts, []string{cf})
		if err != nil {
			return out, err
		}
		var rows []map[string]any
		if err := db.Find(&rows).Error; err != nil {
			return out, fmt.Errorf("dynamic: aggregate by currency: %w", err)
		}
		sums, ok := sumByCurrency(rows, cf, amounts)
		for _, col := range amounts {
			if !ok {
				out.Totals[col] = nil
				continue
			}
			if out.ByCurrency == nil {
				out.ByCurrency = map[string]map[string]any{}
			}
			byCur := make(map[string]any, len(sums[col]))
			for cur, d := range sums[col] {
				byCur[cur] = plainNumber(d)
			}
			out.ByCurrency[col] = byCur
			out.Totals[col] = nil
			if len(byCur) == 1 {
				for _, v := range byCur {
					out.Totals[col] = v
				}
			}
		}
	}
	return out, nil
}

// metaHasColumn reports whether meta exposes a column with this key.
func metaHasColumn(meta *modelbase.TableMetadata, key string) bool {
	if meta == nil {
		return false
	}
	for _, c := range meta.Columns {
		if c.Key == key {
			return true
		}
	}
	return false
}

// NormalizeCurrencyKey is the canonical group key of a currency code: trimmed
// and upper-cased. NULL and blank both give "".
func NormalizeCurrencyKey(v any) string {
	switch x := unwrapScanned(v).(type) {
	case nil:
		return ""
	case string:
		return strings.ToUpper(strings.TrimSpace(x))
	case []byte:
		return strings.ToUpper(strings.TrimSpace(string(x)))
	default:
		return strings.ToUpper(strings.TrimSpace(fmt.Sprint(x)))
	}
}

// sumByCurrency folds grouped rows (one per raw currency value) into one exact
// decimal sum per normalized currency and amount column. It reports false when
// the result cannot be trusted: a row without the currency column, or an amount
// that is not a number. NULL sums contribute nothing.
func sumByCurrency(rows []map[string]any, currencyCol string, amounts []string) (map[string]map[string]money.Decimal, bool) {
	sums := make(map[string]map[string]money.Decimal, len(amounts))
	for _, a := range amounts {
		sums[a] = map[string]money.Decimal{}
	}
	for _, row := range rows {
		raw, present := row[currencyCol]
		if !present {
			return nil, false
		}
		cur := NormalizeCurrencyKey(raw)
		for _, a := range amounts {
			v, present := row[a]
			if !present {
				return nil, false
			}
			if unwrapScanned(v) == nil {
				continue
			}
			d, err := toDecimal(v)
			if err != nil {
				return nil, false
			}
			if prev, ok := sums[a][cur]; ok {
				d = prev.Add(d)
			}
			sums[a][cur] = d
		}
	}
	return sums, true
}

// toDecimal converts a database numeric (driver-dependent Go type) to an exact
// decimal.
func toDecimal(v any) (money.Decimal, error) {
	v = unwrapScanned(v)
	switch x := v.(type) {
	case money.Decimal:
		return x, nil
	case string:
		return money.ParseDecimal(strings.TrimSpace(x))
	case []byte:
		return money.ParseDecimal(strings.TrimSpace(string(x)))
	case json.Number:
		return money.ParseDecimal(x.String())
	case float64:
		return money.ParseDecimal(strconv.FormatFloat(x, 'f', -1, 64))
	case float32:
		return money.ParseDecimal(strconv.FormatFloat(float64(x), 'f', -1, 32))
	case int:
		return money.ParseDecimal(strconv.FormatInt(int64(x), 10))
	case int32:
		return money.ParseDecimal(strconv.FormatInt(int64(x), 10))
	case int64:
		return money.ParseDecimal(strconv.FormatInt(x, 10))
	case fmt.Stringer:
		return money.ParseDecimal(x.String())
	}
	return money.Decimal{}, fmt.Errorf("dynamic: aggregate: %T is not a number", v)
}

// plainNumber renders a decimal as a JSON number without trailing fractional
// zeros ("575.9000" → 575.9), so a single-currency total reads the same as the
// float the legacy footer returned while staying exact.
func plainNumber(d money.Decimal) json.Number {
	s := d.String()
	if strings.Contains(s, ".") {
		s = strings.TrimRight(s, "0")
		s = strings.TrimSuffix(s, ".")
	}
	if s == "-0" || s == "" {
		s = "0"
	}
	return json.Number(s)
}

// unwrapScanned dereferences the *interface{} some drivers hand back for the
// values of a map scan, so a value is judged by what it holds.
func unwrapScanned(v any) any {
	for {
		p, ok := v.(*any)
		if !ok {
			return v
		}
		if p == nil {
			return nil
		}
		v = *p
	}
}
