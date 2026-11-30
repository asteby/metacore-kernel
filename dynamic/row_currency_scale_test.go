package dynamic

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/asteby/metacore-kernel/manifest"
	v3 "github.com/asteby/metacore-kernel/manifest/v3"
)

// The scale net: EVERY money column of EVERY model of a set of real manifests
// must resolve its currency (declared currency_field, a marker column, or the
// currency_code / currency / moneda convention) or be named in the explicit
// exception list testdata/row_currency/exceptions.json. A model added tomorrow
// with an amount and no resolvable currency fails here instead of silently
// printing in the organization's currency in production.
//
// Two sources, same assertion:
//   - testdata/row_currency/addons/*.manifest.json: a models-only snapshot of
//     EVERY manifest of the addons repo (see SOURCE.txt). Always runs, so the
//     kernel CI enforces the net with no external checkout. Refresh it when
//     the addons repo changes (and shrink exceptions.json as models gain a
//     currency);
//   - $METACORE_ADDONS_DIR (a checkout of the addons repo): the same assertion
//     over the live manifests (packages/*/manifest.json and
//     verticals/*/manifest.json); the addons CI can run this package's test
//     with the variable set. Skipped when unset.
//
// A manifest that cannot be parsed FAILS (it must never silently leave the net),
// and an exception that no model needs any more FAILS (stale list).

type rowCurrencyExceptions struct {
	// Models lists "<addon id>/<model key>" whose amounts have no currency
	// column yet (single-currency by construction, or pending a currency
	// column). Each needs a reason.
	Models map[string]string `json:"models"`
}

func loadRowCurrencyExceptions(t *testing.T) rowCurrencyExceptions {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", "row_currency", "exceptions.json"))
	if err != nil {
		t.Fatalf("exceptions.json: %v", err)
	}
	var ex rowCurrencyExceptions
	if err := json.Unmarshal(raw, &ex); err != nil {
		t.Fatalf("exceptions.json: %v", err)
	}
	return ex
}

// unresolvedMoney returns, for one manifest file, the "<addon>/<model>" ->
// money columns that have no per-row currency and did not opt out of it
// (row_currency: false / currency_field "@scope" are explicit decisions). A file
// that cannot be read or parsed is an error: it must never silently leave the net.
func unresolvedMoney(path string) (map[string][]string, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var m v3.Manifest
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, fmt.Errorf("%s: manifest does not parse, it would silently leave the row-currency net: %w", path, err)
	}
	addon := m.Metadata.Key
	if addon == "" {
		addon = filepath.Base(filepath.Dir(path))
	}
	out := map[string][]string{}
	defs := manifest.FromV3(&m).ModelDefinitions
	for i, def := range defs {
		if ModelRowCurrencyOptOut(def) {
			continue
		}
		key := def.TableName
		if i < len(m.Models) && m.Models[i].Key != "" {
			key = m.Models[i].Key
		}
		for _, c := range def.Columns {
			style := c.CellStyle
			if style == "" {
				style = inferCellStyle(c.Name, c.Type)
			}
			if !IsMoneyColumn(style, c.Type) {
				continue
			}
			if declaredString(c.StyleConfig, fixedCurrencyKey) != "" || declaredString(c.StyleConfig, RowCurrencyKey) == RowCurrencyScope {
				continue // the author decided: fixed currency or the scope's
			}
			if ColumnCurrencyField(def, c.Name) == "" {
				out[addon+"/"+key] = append(out[addon+"/"+key], c.Name)
			}
		}
	}
	return out, nil
}

// rowCurrencyScaleProblems is the whole assertion: unparsable manifests,
// unexcused offenders and stale exceptions, as printable problems.
func rowCurrencyScaleProblems(ex rowCurrencyExceptions, files []string) []string {
	var problems, offenders []string
	used := map[string]bool{}
	for _, f := range files {
		got, err := unresolvedMoney(f)
		if err != nil {
			problems = append(problems, err.Error())
			continue
		}
		for model, cols := range got {
			if _, ok := ex.Models[model]; ok {
				used[model] = true
				continue
			}
			sort.Strings(cols)
			offenders = append(offenders, model+" ("+strings.Join(cols, ", ")+")")
		}
	}
	sort.Strings(offenders)
	var stale []string
	for model := range ex.Models {
		if !used[model] {
			stale = append(stale, model)
		}
	}
	sort.Strings(stale)
	for _, s := range stale {
		problems = append(problems, "stale exception (the model resolves its currency, opted out, or no longer exists; remove it from exceptions.json): "+s)
	}
	for _, o := range offenders {
		problems = append(problems, "money columns with no resolvable row currency: "+o+". Declare currency_field, add a currency_code/currency/moneda text column, opt out with row_currency:false / display_config.currency_field:\"@scope\", or list the model with a reason in testdata/row_currency/exceptions.json")
	}
	return problems
}

func checkRowCurrencyScale(t *testing.T, files []string) {
	t.Helper()
	for _, p := range rowCurrencyScaleProblems(loadRowCurrencyExceptions(t), files) {
		t.Error(p)
	}
}

func TestRowCurrency_Scale_Fixtures(t *testing.T) {
	files, _ := filepath.Glob(filepath.Join("testdata", "row_currency", "addons", "*.manifest.json"))
	if len(files) == 0 {
		t.Fatal("no fixtures")
	}
	checkRowCurrencyScale(t, files)
}

func TestRowCurrency_Scale_AddonsRepo(t *testing.T) {
	dir := os.Getenv("METACORE_ADDONS_DIR")
	if dir == "" {
		t.Skip("METACORE_ADDONS_DIR not set")
	}
	a, _ := filepath.Glob(filepath.Join(dir, "packages", "*", "manifest.json"))
	b, _ := filepath.Glob(filepath.Join(dir, "verticals", "*", "manifest.json"))
	files := append(a, b...)
	if len(files) == 0 {
		t.Fatalf("no manifests under %s", dir)
	}
	checkRowCurrencyScale(t, files)
}

// The safety net itself must bite: an offender, an unparsable manifest and a
// stale exception are each reported; an explicit opt-out is not.
func TestRowCurrency_Scale_NetBites(t *testing.T) {
	dir := t.TempDir()
	write := func(name, body string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	bad := write("bad.manifest.json", `{"apiVersion":"v3","kind":"Addon","metadata":{"key":"bad"},"models":[{"key":"Invoice","table":"bad_invoices","columns":[{"name":"total","type":"numeric"},{"name":"base_cur","type":"text"}]},{"key":"Ok","table":"bad_ok","columns":[{"name":"total","type":"numeric"},{"name":"currency","type":"text"}]},{"key":"Off","table":"bad_off","row_currency":false,"columns":[{"name":"total","type":"numeric"}]},{"key":"Col","table":"bad_col","columns":[{"name":"total","type":"numeric","display_config":{"currency_field":"@scope"}}]}]}`)
	broken := write("broken.manifest.json", `{not json`)

	got := rowCurrencyScaleProblems(rowCurrencyExceptions{Models: map[string]string{"ghost/Model": "gone"}}, []string{bad, broken})
	joined := strings.Join(got, "\n")
	for _, want := range []string{"bad/Invoice (total)", "does not parse", "stale exception", "ghost/Model"} {
		if !strings.Contains(joined, want) {
			t.Errorf("problems miss %q:\n%s", want, joined)
		}
	}
	for _, not := range []string{"bad/Ok", "bad/Off", "bad/Col"} {
		if strings.Contains(joined, not) {
			t.Errorf("%s must not be reported:\n%s", not, joined)
		}
	}
}
