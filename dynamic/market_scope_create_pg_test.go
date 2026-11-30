package dynamic

// Service.Create no estampa `markets` desde el mercado de la llamada (el
// estampado de #716 se retiro: vivia en Service.Create, despues de
// InjectOnCreate, por eso una prueba sobre el scoper no lo cubre). Corre contra
// Postgres real (TEST_POSTGRES_DSN; se salta sin el), con el filtro 'Postgres'
// del job postgres de ci.yml.

import (
	"context"
	"fmt"
	"reflect"
	"testing"

	"github.com/google/uuid"

	"github.com/asteby/metacore-kernel/manifest"
	"github.com/asteby/metacore-kernel/metadata"
	"github.com/asteby/metacore-kernel/modelbase"
)

func TestPostgres_CreateWithMarketDoesNotStampMarkets(t *testing.T) {
	db, sfx := pgTestDB(t)
	table := "mk_create_" + sfx
	mustExec(t, db, fmt.Sprintf(`CREATE TABLE %s (id uuid PRIMARY KEY, organization_id uuid, label text,
		markets jsonb,
		created_at timestamptz NOT NULL DEFAULT NOW(), updated_at timestamptz NOT NULL DEFAULT NOW(),
		deleted_at timestamptz, created_by_id uuid, updated_by_id uuid, deleted_by_id uuid)`, table))
	t.Cleanup(func() { db.Exec("DROP TABLE IF EXISTS " + table) })

	// El modelo SI carga la columna markets: si el motor estampara, el valor
	// llegaria a la fila (esta prueba falla con el estampado de v0.333.0).
	def := manifest.ModelDefinition{
		TableName: table, ModelKey: "MkCreate" + sfx, OrgScoped: true,
		Columns: []manifest.ColumnDef{{Name: "label", Type: "string"}, {Name: MarketsColumn, Type: "jsonb"}},
	}
	typ, err := BuildStructType(def)
	if err != nil {
		t.Fatal(err)
	}
	model := def.ModelKey
	modelbase.Register(model, func() modelbase.ModelDefiner { return &auditItemsMeta{} })
	svc := New(Config{
		AllowUnconfiguredPermissions: true,
		DB:                           db,
		Metadata:                     metadata.New(metadata.Config{CacheTTL: -1}),
		ModelResolver: func(_ context.Context, name string) (any, bool) {
			if name != model {
				return nil, false
			}
			return reflect.New(typ).Interface(), true
		},
		TableNameResolver: func(_ context.Context, name string) (string, bool) { return table, name == model },
	})
	user := newUser(uuid.New())

	marketsOf := func(id uuid.UUID) *string {
		var got *string
		if err := db.Raw(fmt.Sprintf(`SELECT markets::text FROM %s WHERE id = ?`, table), id).Scan(&got).Error; err != nil {
			t.Fatal(err)
		}
		return got
	}

	// Con mercado en la llamada y sin markets en el alta: la columna queda NULL.
	id := uuid.New()
	ctx := WithMarket(context.Background(), "mx")
	if _, err := svc.Create(ctx, model, user, map[string]any{"id": id.String(), "label": "a"}); err != nil {
		t.Fatalf("create con mercado: %v", err)
	}
	if got := marketsOf(id); got != nil {
		t.Fatalf("markets = %s, quería NULL: el alta no estampa el mercado de la llamada", *got)
	}

	// Control: un markets que el alta trae SI se escribe, de modo que el NULL de
	// arriba prueba ausencia de estampado y no una columna que no se escribe.
	id2 := uuid.New()
	if _, err := svc.Create(ctx, model, user, map[string]any{"id": id2.String(), "label": "b", MarketsColumn: []string{"us"}}); err != nil {
		t.Fatalf("create con markets explícito: %v", err)
	}
	if got := marketsOf(id2); got == nil || *got != `["us"]` {
		t.Fatalf("markets explícito = %v, quería [\"us\"]", got)
	}
}
