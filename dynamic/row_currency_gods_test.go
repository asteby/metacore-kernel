package dynamic

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"

	"github.com/asteby/metacore-kernel/manifest"
	"github.com/asteby/metacore-kernel/metadata"
	"github.com/asteby/metacore-kernel/modelbase"
	"github.com/asteby/metacore-kernel/query"
)

// The Gods Nutrition scenario, end to end through the kernel: the model
// `channel_orders` names its currency column `currency` (not currency_code) and
// declares no currency_field. The footer totals must come out per row currency
// (USD for the US branch, MXN for the MX one), one line per currency in
// "Todas", never one blended figure and never a currency the rows do not carry.
// Before the convention learned `currency`, nothing stamped the money columns,
// so the totals had no currency and the client fell back to the organization's.

type godsChannelOrder struct {
	modelbase.BaseUUIDModel
	Currency string  `json:"currency" gorm:"size:8"`
	Subtotal float64 `json:"subtotal"`
	Total    float64 `json:"total"`
	BranchID string  `json:"branch_id"`
}

func (godsChannelOrder) TableName() string { return "gods_channel_orders" }
func (godsChannelOrder) DefineTable() modelbase.TableMetadata {
	// Exactly what a host serves for the manifest: DeriveTableColumns over the
	// declared columns (no currency_field anywhere).
	sum := func() map[string]interface{} { return map[string]interface{}{"aggregate": "sum"} }
	def := manifest.ModelDefinition{Columns: []manifest.ColumnDef{
		{Name: "currency", Type: "text"},
		{Name: "subtotal", Type: "numeric", StyleConfig: sum()},
		{Name: "total", Type: "numeric", StyleConfig: sum()},
		{Name: "branch_id", Type: "text"},
	}}
	return modelbase.TableMetadata{Title: "Pedidos online", CurrencyField: ModelCurrencyField(def), Columns: DeriveTableColumns(def)}
}
func (godsChannelOrder) DefineModal() modelbase.ModalMetadata {
	return modelbase.ModalMetadata{Title: "Pedido online"}
}

func TestGods_ChannelOrdersTotalsPerRowCurrency(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{DisableForeignKeyConstraintWhenMigrating: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Exec(`CREATE TABLE gods_channel_orders (id TEXT PRIMARY KEY, organization_id TEXT, created_by_id TEXT,
		created_at DATETIME, updated_at DATETIME, deleted_at DATETIME,
		currency TEXT, subtotal REAL, total REAL, branch_id TEXT)`).Error; err != nil {
		t.Fatal(err)
	}
	org := uuid.New()
	ins := func(branch, cur string, sub, total float64) {
		if err := db.Exec(`INSERT INTO gods_channel_orders (id, organization_id, branch_id, currency, subtotal, total) VALUES (?,?,?,?,?,?)`,
			uuid.NewString(), org.String(), branch, cur, sub, total).Error; err != nil {
			t.Fatal(err)
		}
	}
	ins("us", "USD", 111.98, 119.98)
	ins("us", "USD", 10, 12)
	ins("mx", "MXN", 500, 580)

	modelbase.Register("gods_channel_orders", func() modelbase.ModelDefiner { return &godsChannelOrder{} })
	meta := godsChannelOrder{}.DefineTable()
	if meta.CurrencyField != "currency" {
		t.Fatalf("root currency_field = %q, want currency", meta.CurrencyField)
	}
	specs := aggregateColumnSpecs(&meta)
	if len(specs) != 2 || specs[0].CurrencyField != "currency" || specs[1].CurrencyField != "currency" {
		t.Fatalf("footer specs must follow the row currency: %+v", specs)
	}

	svcFor := func(scoper TenantScoper) *Service {
		return New(Config{AllowUnconfiguredPermissions: true, DB: db, Metadata: metadata.New(metadata.Config{CacheTTL: -1}), Scoper: scoper})
	}
	run := func(scoper TenantScoper) AggregateTotals {
		res, err := svcFor(scoper).AggregateTotals(context.Background(), "gods_channel_orders", newUser(org), query.Params{Page: 1, PerPage: 10}, specs)
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	t.Run("Todas: one line per currency", func(t *testing.T) {
		res := run(nil)
		wantGroups(t, res, "total", map[string]float64{"USD": 131.98, "MXN": 580})
		wantGroups(t, res, "subtotal", map[string]float64{"USD": 121.98, "MXN": 500})
		if res.Totals["total"] != nil {
			t.Fatalf("a mixed-currency total must not be one figure: %v", res.Totals["total"])
		}
	})
	t.Run("only US: USD, no MXN", func(t *testing.T) {
		res := run(branchTestScoper{branch: "us"})
		wantGroups(t, res, "total", map[string]float64{"USD": 131.98})
	})
	t.Run("only MX: MXN", func(t *testing.T) {
		res := run(branchTestScoper{branch: "mx"})
		wantGroups(t, res, "total", map[string]float64{"MXN": 580})
	})
}
