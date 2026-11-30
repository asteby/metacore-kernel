package dynamic

import (
	"encoding/json"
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
//   - testdata/row_currency/*.manifest.json: real manifests kept as fixtures
//     (always run, hermetic);
//   - $METACORE_ADDONS_DIR (a checkout of the addons repo): every
//     packages/*/manifest.json and verticals/*/*/manifest.json (run locally and
//     by the addons CI). Skipped when unset.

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
// money columns that have no per-row currency.
func unresolvedMoney(t *testing.T, path string) map[string][]string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%s: %v", path, err)
	}
	var m v3.Manifest
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Logf("skip %s: %v", path, err)
		return nil
	}
	addon := m.Metadata.Key
	if addon == "" {
		addon = filepath.Base(filepath.Dir(path))
	}
	out := map[string][]string{}
	defs := manifest.FromV3(&m).ModelDefinitions
	for i, def := range defs {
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
			if declaredString(c.StyleConfig, fixedCurrencyKey) != "" {
				continue // fixed currency by the author
			}
			if ColumnCurrencyField(def, c.Name) == "" {
				out[addon+"/"+key] = append(out[addon+"/"+key], c.Name)
			}
		}
	}
	return out
}

func checkRowCurrencyScale(t *testing.T, files []string) {
	ex := loadRowCurrencyExceptions(t)
	var offenders []string
	used := map[string]bool{}
	for _, f := range files {
		for model, cols := range unresolvedMoney(t, f) {
			if _, ok := ex.Models[model]; ok {
				used[model] = true
				continue
			}
			sort.Strings(cols)
			offenders = append(offenders, model+" ("+strings.Join(cols, ", ")+")")
		}
	}
	sort.Strings(offenders)
	if len(offenders) > 0 {
		t.Errorf("%d model(s) have money columns with no resolvable row currency. Declare `currency_field` (or add a currency_code/currency/moneda text column), or list the model with a reason in testdata/row_currency/exceptions.json:\n  %s",
			len(offenders), strings.Join(offenders, "\n  "))
	}
}

func TestRowCurrency_Scale_Fixtures(t *testing.T) {
	files, _ := filepath.Glob(filepath.Join("testdata", "row_currency", "*.manifest.json"))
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
	b, _ := filepath.Glob(filepath.Join(dir, "verticals", "*", "*", "manifest.json"))
	files := append(a, b...)
	if len(files) == 0 {
		t.Fatalf("no manifests under %s", dir)
	}
	checkRowCurrencyScale(t, files)
}

// The safety net itself must bite: a manifest with an amount and no currency is
// reported.
func TestRowCurrency_Scale_DetectsOffender(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "bad.manifest.json")
	bad := `{"apiVersion":"v3","kind":"Addon","metadata":{"key":"bad"},"models":[{"key":"Invoice","table":"bad_invoices","columns":[{"name":"total","type":"numeric"},{"name":"base_cur","type":"text"}]},{"key":"Ok","table":"bad_ok","columns":[{"name":"total","type":"numeric"},{"name":"currency","type":"text"}]}]}`
	if err := os.WriteFile(p, []byte(bad), 0o600); err != nil {
		t.Fatal(err)
	}
	got := unresolvedMoney(t, p)
	if len(got) != 1 || len(got["bad/Invoice"]) != 1 {
		t.Fatalf("unresolvedMoney = %v, want only bad/Invoice(total)", got)
	}
}
