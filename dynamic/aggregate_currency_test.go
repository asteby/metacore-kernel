package dynamic

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"math"
	"os"
	"strconv"
	"testing"

	"github.com/google/uuid"
	"gorm.io/driver/postgres"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/asteby/metacore-kernel/metadata"
	"github.com/asteby/metacore-kernel/modelbase"
	"github.com/asteby/metacore-kernel/query"
)

// permViewCurrency gates the currency column in the masked scenario.
const permViewCurrency = "test.view_currency"

type TestCurOrder struct {
	modelbase.BaseUUIDModel
	CurrencyCode *string `json:"currency_code" gorm:"size:8"`
	Amount       float64 `json:"amount"`
	Cost         float64 `json:"cost"`
	BranchID     string  `json:"branch_id"`
}

func (TestCurOrder) TableName() string { return "test_cur_orders" }
func (TestCurOrder) DefineTable() modelbase.TableMetadata {
	return modelbase.TableMetadata{
		Title: "Currency orders",
		Columns: []modelbase.ColumnDef{
			{Key: "currency_code", Label: "Currency", ReadPermission: permViewCurrency},
			{Key: "amount", Label: "Amount", CellStyle: "currency",
				StyleConfig: map[string]interface{}{"aggregate": "sum", RowCurrencyKey: "currency_code"}},
			{Key: "cost", Label: "Cost", CellStyle: "currency",
				StyleConfig: map[string]interface{}{"aggregate": "sum"}},
			{Key: "branch_id", Label: "Branch"},
		},
	}
}
func (TestCurOrder) DefineModal() modelbase.ModalMetadata {
	return modelbase.ModalMetadata{Title: "Currency order"}
}

// branchTestScoper stands in for a host's branch / owner / market scoper: any
// scoper the service holds must narrow the totals exactly as it narrows List.
type branchTestScoper struct{ branch string }

func (b branchTestScoper) ScopeQuery(db *gorm.DB, user modelbase.AuthUser) *gorm.DB {
	return db.Where("organization_id = ?", user.GetOrganizationID()).Where("branch_id = ?", b.branch)
}
func (branchTestScoper) InjectOnCreate(map[string]any, modelbase.AuthUser) {}

type curFixture struct {
	t     *testing.T
	db    *gorm.DB
	exact bool // the dialect keeps exact decimals (numeric); sqlite stores REAL
	org   uuid.UUID
}

func (f *curFixture) service(scoper TenantScoper, holdsCurrency bool) *Service {
	f.t.Helper()
	modelbase.Register("test_cur_orders", func() modelbase.ModelDefiner { return &TestCurOrder{} })
	return New(Config{
		AllowUnconfiguredPermissions: true,
		DB:                           f.db,
		Metadata:                     metadata.New(metadata.Config{CacheTTL: -1}),
		Scoper:                       scoper,
		ColumnReadChecker: func(_ context.Context, _ modelbase.AuthUser, perm string) bool {
			return perm != permViewCurrency || holdsCurrency
		},
	})
}

// insert adds a row; cur == nil stores NULL.
func (f *curFixture) insert(org uuid.UUID, branch string, cur *string, amount, cost float64) {
	f.t.Helper()
	var c any
	if cur != nil {
		c = *cur
	}
	err := f.db.Exec(`INSERT INTO test_cur_orders (id, organization_id, branch_id, currency_code, amount, cost) VALUES (?, ?, ?, ?, ?, ?)`,
		uuid.NewString(), org.String(), branch, c, amount, cost).Error
	if err != nil {
		f.t.Fatalf("insert: %v", err)
	}
}

func sp(s string) *string { return &s }

var amountByCurrency = []AggregateColumn{{Key: "amount", CurrencyField: "currency_code"}}

func (f *curFixture) totals(svc *Service, org uuid.UUID, cols []AggregateColumn) AggregateTotals {
	f.t.Helper()
	res, err := svc.AggregateTotals(context.Background(), "test_cur_orders", newUser(org), query.Params{Page: 1, PerPage: 10}, cols)
	if err != nil {
		f.t.Fatalf("AggregateTotals: %v", err)
	}
	return res
}

func num(t *testing.T, v any) float64 {
	t.Helper()
	switch x := unwrapScanned(v).(type) {
	case json.Number:
		f, err := strconv.ParseFloat(x.String(), 64)
		if err != nil {
			t.Fatalf("not a number %q", x)
		}
		return f
	case float64:
		return x
	case int64:
		return float64(x)
	}
	t.Fatalf("value %#v (%T) is not a number", v, v)
	return 0
}

func wantGroups(t *testing.T, res AggregateTotals, col string, want map[string]float64) {
	t.Helper()
	got, ok := res.ByCurrency[col]
	if !ok {
		t.Fatalf("by_currency[%s] missing: %#v", col, res.ByCurrency)
	}
	if len(got) != len(want) {
		t.Fatalf("by_currency[%s] = %#v, want keys %v", col, got, want)
	}
	for k, w := range want {
		g, ok := got[k]
		if !ok {
			t.Fatalf("by_currency[%s][%q] missing: %#v", col, k, got)
		}
		if math.Abs(num(t, g)-w) > 1e-9 {
			t.Fatalf("by_currency[%s][%q] = %v, want %v", col, k, g, w)
		}
	}
}

type curScenario struct {
	name string
	run  func(t *testing.T, f *curFixture)
}

func curScenarios() []curScenario {
	return []curScenario{
		{"MixedCurrenciesAreNeverAdded", func(t *testing.T, f *curFixture) {
			f.insert(f.org, "mx", sp("USD"), 100.5, 1)
			f.insert(f.org, "mx", sp("USD"), 200.25, 1)
			f.insert(f.org, "mx", sp("MXN"), 1000.5, 1)
			f.insert(f.org, "mx", sp("EUR"), 50, 1)
			res := f.totals(f.service(nil, true), f.org, amountByCurrency)
			wantGroups(t, res, "amount", map[string]float64{"USD": 300.75, "MXN": 1000.5, "EUR": 50})
			if v, ok := res.Totals["amount"]; !ok || v != nil {
				t.Fatalf("data.amount must be null with several currencies, got %#v", res.Totals["amount"])
			}
		}},
		{"SingleCurrencyDataEqualsLegacy", func(t *testing.T, f *curFixture) {
			f.insert(f.org, "mx", sp("MXN"), 100.5, 3)
			f.insert(f.org, "mx", sp("MXN"), 200.25, 4)
			svc := f.service(nil, true)
			res := f.totals(svc, f.org, amountByCurrency)
			wantGroups(t, res, "amount", map[string]float64{"MXN": 300.75})
			legacy, err := svc.Aggregate(context.Background(), "test_cur_orders", newUser(f.org), query.Params{Page: 1, PerPage: 10}, []string{"amount"})
			if err != nil {
				t.Fatal(err)
			}
			if math.Abs(num(t, res.Totals["amount"])-num(t, legacy["amount"])) > 1e-9 {
				t.Fatalf("single-currency data %v differs from legacy %v", res.Totals["amount"], legacy["amount"])
			}
		}},
		{"NullAndBlankCurrencyShareOneGroup", func(t *testing.T, f *curFixture) {
			f.insert(f.org, "mx", nil, 10, 1)
			f.insert(f.org, "mx", sp(""), 5.5, 1)
			f.insert(f.org, "mx", sp("  "), 1, 1)
			res := f.totals(f.service(nil, true), f.org, amountByCurrency)
			wantGroups(t, res, "amount", map[string]float64{"": 16.5})
			if math.Abs(num(t, res.Totals["amount"])-16.5) > 1e-9 {
				t.Fatalf("one (blank) group is the single group: %#v", res.Totals["amount"])
			}
		}},
		{"CaseAndWhitespaceFold", func(t *testing.T, f *curFixture) {
			f.insert(f.org, "mx", sp("usd"), 1, 1)
			f.insert(f.org, "mx", sp("USD"), 2, 1)
			f.insert(f.org, "mx", sp(" Usd "), 4, 1)
			f.insert(f.org, "mx", sp("mxn"), 8, 1)
			res := f.totals(f.service(nil, true), f.org, amountByCurrency)
			wantGroups(t, res, "amount", map[string]float64{"USD": 7, "MXN": 8})
		}},
		{"UnreadableCurrencyColumnFailsClosed", func(t *testing.T, f *curFixture) {
			f.insert(f.org, "mx", sp("USD"), 100, 7)
			f.insert(f.org, "mx", sp("MXN"), 200, 8)
			res := f.totals(f.service(nil, false), f.org, []AggregateColumn{
				{Key: "amount", CurrencyField: "currency_code"},
				{Key: "cost"},
			})
			if v, ok := res.Totals["amount"]; !ok || v != nil {
				t.Fatalf("data.amount must be null when the currency column is masked, got %#v", res.Totals["amount"])
			}
			if _, leaked := res.ByCurrency["amount"]; leaked {
				t.Fatalf("by_currency must not exist for a masked currency column: %#v", res.ByCurrency)
			}
			if math.Abs(num(t, res.Totals["cost"])-15) > 1e-9 {
				t.Fatalf("a column without per-row currency is still summed: %#v", res.Totals["cost"])
			}
		}},
		{"EmptySet", func(t *testing.T, f *curFixture) {
			res := f.totals(f.service(nil, true), f.org, amountByCurrency)
			if v, ok := res.Totals["amount"]; !ok || v != nil {
				t.Fatalf("empty set data.amount must be null, got %#v", res.Totals["amount"])
			}
			wantGroups(t, res, "amount", map[string]float64{})
		}},
		{"OrganizationScope", func(t *testing.T, f *curFixture) {
			other := uuid.New()
			f.insert(f.org, "mx", sp("USD"), 10, 1)
			f.insert(other, "mx", sp("USD"), 1000, 1)
			f.insert(other, "mx", sp("EUR"), 5, 1)
			res := f.totals(f.service(nil, true), f.org, amountByCurrency)
			wantGroups(t, res, "amount", map[string]float64{"USD": 10})
		}},
		{"HostScoperNarrowsTotals", func(t *testing.T, f *curFixture) {
			f.insert(f.org, "mx", sp("MXN"), 10, 1)
			f.insert(f.org, "us", sp("USD"), 20, 1)
			f.insert(f.org, "us", sp("USD"), 22, 1)
			res := f.totals(f.service(branchTestScoper{branch: "us"}, true), f.org, amountByCurrency)
			wantGroups(t, res, "amount", map[string]float64{"USD": 42})
		}},
		{"FilteredSetOnly", func(t *testing.T, f *curFixture) {
			f.insert(f.org, "mx", sp("USD"), 10, 1)
			f.insert(f.org, "us", sp("USD"), 20, 1)
			f.insert(f.org, "us", sp("EUR"), 40, 1)
			svc := f.service(nil, true)
			p := query.Params{Page: 1, PerPage: 10, Filters: map[string]query.Filter{"branch_id": {Op: query.OpEq, Value: "us"}}}
			res, err := svc.AggregateTotals(context.Background(), "test_cur_orders", newUser(f.org), p, amountByCurrency)
			if err != nil {
				t.Fatal(err)
			}
			wantGroups(t, res, "amount", map[string]float64{"USD": 20, "EUR": 40})
		}},
		{"DecimalSumIsExact", func(t *testing.T, f *curFixture) {
			if !f.exact {
				t.Skip("dialect stores REAL, not numeric")
			}
			for i := 0; i < 3; i++ {
				f.insert(f.org, "mx", sp("USD"), 0.1, 1)
				f.insert(f.org, "mx", sp("usd"), 0.2, 1)
			}
			res := f.totals(f.service(nil, true), f.org, amountByCurrency)
			if got := res.ByCurrency["amount"]["USD"]; got != json.Number("0.9") {
				t.Fatalf("exact decimal sum = %v, want 0.9", got)
			}
			if got := res.Totals["amount"]; got != json.Number("0.9") {
				t.Fatalf("data.amount = %v, want 0.9", got)
			}
		}},
	}
}

func TestAggregateTotals_ByCurrency_SQLite(t *testing.T) {
	for _, sc := range curScenarios() {
		t.Run(sc.name, func(t *testing.T) {
			db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{DisableForeignKeyConstraintWhenMigrating: true})
			if err != nil {
				t.Fatal(err)
			}
			if err := db.Exec(`CREATE TABLE test_cur_orders (id TEXT PRIMARY KEY, organization_id TEXT, created_by_id TEXT,
				created_at DATETIME, updated_at DATETIME, deleted_at DATETIME,
				currency_code TEXT, amount REAL, cost REAL, branch_id TEXT)`).Error; err != nil {
				t.Fatal(err)
			}
			sc.run(t, &curFixture{t: t, db: db, org: uuid.New()})
		})
	}
}

// The scenarios again on the real dialect: numeric sums come back as exact
// decimals and the GROUP BY / scope run as Postgres plans them. The name holds
// "Postgres" so the CI job that runs `-run Postgres ./dynamic/` executes it.
func TestPostgres_AggregateTotalsByCurrency(t *testing.T) {
	dsn := os.Getenv("TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("TEST_POSTGRES_DSN not set")
	}
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	for _, sc := range curScenarios() {
		t.Run(sc.name, func(t *testing.T) {
			b := make([]byte, 4)
			_, _ = rand.Read(b)
			// A private schema per scenario; search_path pins the pool to it.
			schema := "aggcur_" + hex.EncodeToString(b)
			if err := db.Exec(`CREATE SCHEMA ` + schema).Error; err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { db.Exec(`DROP SCHEMA ` + schema + ` CASCADE`) })
			scoped, err := gorm.Open(postgres.Open(dsn+" search_path="+schema), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
			if err != nil {
				t.Fatal(err)
			}
			sqlDB, _ := scoped.DB()
			t.Cleanup(func() { _ = sqlDB.Close() })
			if err := scoped.Exec(`CREATE TABLE test_cur_orders (id uuid PRIMARY KEY, organization_id uuid, created_by_id uuid,
				created_at timestamptz, updated_at timestamptz, deleted_at timestamptz,
				currency_code text, amount numeric(18,4), cost numeric(18,4), branch_id text)`).Error; err != nil {
				t.Fatal(err)
			}
			sc.run(t, &curFixture{t: t, db: scoped, exact: true, org: uuid.New()})
		})
	}
}
