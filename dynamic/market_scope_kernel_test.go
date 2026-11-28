package dynamic

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"os"
	"reflect"
	"testing"

	"github.com/asteby/metacore-kernel/metadata"
	"github.com/asteby/metacore-kernel/modelbase"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// El alcance por mercado lo aplica el motor, no el host: sin envolverlo aquí,
// Ops entregaba BranchAwareScoper a secas y un modelo `scope: market` se veía
// igual desde todos los mercados (God's Nutrition, 28-nov-2026).
func TestServiceWrapsMarketScoperByDefault(t *testing.T) {
	svc := newScoperOnlyService(t, nil)

	ms, ok := svc.scope.(MarketScoper)
	if !ok {
		t.Fatalf("el scoper del motor debe ser MarketScoper, es %T", svc.scope)
	}
	if _, ok := ms.Inner.(OrganizationScoper); !ok {
		t.Fatalf("sin scoper del host, el interior debe ser OrganizationScoper, es %T", ms.Inner)
	}
}

// Un host que ya envuelve su scoper no se envuelve dos veces.
func TestServiceDoesNotDoubleWrapMarketScoper(t *testing.T) {
	host := MarketScoper{Inner: OrganizationScoper{}}
	svc := newScoperOnlyService(t, host)

	ms, ok := svc.scope.(MarketScoper)
	if !ok {
		t.Fatalf("el scoper del motor debe ser MarketScoper, es %T", svc.scope)
	}
	if _, ok := ms.Inner.(MarketScoper); ok {
		t.Fatalf("MarketScoper envuelto dos veces")
	}
}

// newScoperOnlyService builds a Service whose scoper can be inspected without
// touching a database (New only needs DB and Metadata to be non-nil).
func newScoperOnlyService(t *testing.T, scoper TenantScoper) *Service {
	t.Helper()
	modelbase.Register("test_products", func() modelbase.ModelDefiner { return &TestProduct{} })
	meta := metadata.New(metadata.Config{CacheTTL: -1})
	return New(Config{AllowUnconfiguredPermissions: true, DB: &gorm.DB{}, Metadata: meta, Scoper: scoper})
}

func TestEmptyMarketsValue(t *testing.T) {
	for _, v := range []any{nil, "", "[]", "null", " [] ", []string{}, []any{}} {
		if !emptyMarketsValue(v) {
			t.Fatalf("%#v debería contar como sin mercados", v)
		}
	}
	for _, v := range []any{"mx", []string{"mx"}, []any{"mx"}, []byte(`["mx"]`)} {
		if emptyMarketsValue(v) {
			t.Fatalf("%#v NO debería contar como sin mercados", v)
		}
	}
}

// El alta desde un mercado nace atada a él (la mitad de escritura de la regla).
func TestPostgres_StampMarketOnCreate(t *testing.T) {
	dsn := os.Getenv("TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("TEST_POSTGRES_DSN not set")
	}
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	b := make([]byte, 4)
	_, _ = rand.Read(b)
	schema := "mkstamp_" + hex.EncodeToString(b)
	if err := db.Exec("CREATE SCHEMA " + schema).Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Exec("DROP SCHEMA " + schema + " CASCADE") })
	scoped := schema + ".scoped_rows"
	plain := schema + ".plain_rows"
	if err := db.Exec("CREATE TABLE " + scoped + " (id uuid PRIMARY KEY, markets jsonb)").Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec("CREATE TABLE " + plain + " (id uuid PRIMARY KEY, name text)").Error; err != nil {
		t.Fatal(err)
	}

	svc := &Service{db: db}
	ctx := WithMarket(context.Background(), "MX")

	in := map[string]any{}
	svc.stampMarketOnCreate(ctx, scoped, in)
	if got := in[MarketsColumn]; !reflect.DeepEqual(got, []string{"mx"}) {
		t.Fatalf("markets estampado = %#v, quería []string{\"mx\"}", got)
	}

	// Un markets elegido (varios mercados) se respeta.
	chosen := map[string]any{MarketsColumn: []string{"mx", "us"}}
	svc.stampMarketOnCreate(ctx, scoped, chosen)
	if got := chosen[MarketsColumn]; !reflect.DeepEqual(got, []string{"mx", "us"}) {
		t.Fatalf("markets elegido = %#v, no se debía tocar", got)
	}

	// Sin mercado en la llamada no se estampa nada.
	empty := map[string]any{}
	svc.stampMarketOnCreate(context.Background(), scoped, empty)
	if _, ok := empty[MarketsColumn]; ok {
		t.Fatalf("sin mercado no se estampa: %#v", empty)
	}

	// Tabla sin columna markets: no-op.
	other := map[string]any{}
	svc.stampMarketOnCreate(ctx, plain, other)
	if _, ok := other[MarketsColumn]; ok {
		t.Fatalf("tabla sin markets no se estampa: %#v", other)
	}
}
