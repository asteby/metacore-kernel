package dynamic

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"testing"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"github.com/asteby/metacore-kernel/manifest"
	"github.com/asteby/metacore-kernel/metadata"
	"github.com/asteby/metacore-kernel/modelbase"
)

// Estampado de dueño sobre registros con hijos inline (SQLite: el alta no consulta el esquema; el alcance de LECTURA y la edición
// de hijos se prueban contra Postgres en owner_scope_pg_test.go). Mismos modelos que inline_children_test.go.

func newOwnerInlineService(t *testing.T, enable, require bool) (*Service, *gorm.DB) {
	t.Helper()
	db := setupTestDB(t)
	defs := icDefs()
	types := map[string]reflect.Type{}
	for name, def := range defs {
		cols := "id TEXT PRIMARY KEY, organization_id TEXT, data_owner_id TEXT, created_at DATETIME, updated_at DATETIME, deleted_at DATETIME, created_by_id TEXT, updated_by_id TEXT, deleted_by_id TEXT"
		for _, c := range def.Columns {
			sqlType := "TEXT"
			if c.Type == "decimal" {
				sqlType = "REAL"
			}
			cols += ", " + c.Name + " " + sqlType
		}
		mustExec(t, db, fmt.Sprintf("CREATE TABLE %s (%s)", def.TableName, cols))
		typ, err := BuildStructTypeWithOptions(def, StructOptions{DataOwnerField: true})
		if err != nil {
			t.Fatal(err)
		}
		types[name] = typ
		table := def.TableName
		modelbase.Register(name, func() modelbase.ModelDefiner { return dlMeta{table: table} })
	}
	return New(Config{
		AllowUnconfiguredPermissions: true,
		DB:                           db,
		Metadata:                     metadata.New(metadata.Config{CacheTTL: -1}),
		EnableOwnerScope:             enable,
		RequireOwner:                 require,
		ModelResolver: func(_ context.Context, name string) (any, bool) {
			typ, ok := types[name]
			if !ok {
				return nil, false
			}
			return reflect.New(typ).Interface(), true
		},
		TableNameResolver: func(_ context.Context, name string) (string, bool) {
			d, ok := defs[name]
			return d.TableName, ok
		},
		InlineRelationsResolver: func(_ context.Context, model string) ([]InlineRelation, bool) {
			d, ok := defs[model]
			if !ok {
				return nil, false
			}
			rels := DeriveInlineRelations(d)
			return rels, len(rels) > 0
		},
	}), db
}

func ownerRuleInput(id string) map[string]any {
	return map[string]any{
		"id": id, "name": "Mayoreo",
		"_children": map[string]any{
			"tiers": []any{
				map[string]any{"min_amount": 1000.0, "percent": 5.0},
				map[string]any{"min_amount": 5000.0, "percent": 10.0},
			},
			"notes": []any{map[string]any{"body": "hola"}},
		},
	}
}

func ownersOf(t *testing.T, db *gorm.DB, table string) []any {
	t.Helper()
	var rows []map[string]any
	if err := db.Raw("SELECT data_owner_id FROM " + table).Scan(&rows).Error; err != nil {
		t.Fatal(err)
	}
	out := make([]any, len(rows))
	for i, r := range rows {
		out[i] = r["data_owner_id"]
	}
	return out
}

func TestOwnerCreate_StampsParentAndInheritsInChildren(t *testing.T) {
	svc, db := newOwnerInlineService(t, true, false)
	user := newUser(uuid.New())
	a, b := uuid.New(), uuid.New()
	out, err := svc.Create(tenantCtx(a, a, b), "IcRule", user, ownerRuleInput(uuid.NewString()))
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if out["data_owner_id"] != a.String() {
		t.Fatalf("el padre debe volver estampado con el Write: %v", out["data_owner_id"])
	}
	for _, table := range []string{"ic_rules", "ic_tiers", "ic_notes"} {
		owners := ownersOf(t, db, table)
		if len(owners) == 0 {
			t.Fatalf("%s sin filas", table)
		}
		for _, o := range owners {
			if o != a.String() {
				t.Fatalf("%s: dueño %v, quería %s (los hijos heredan el del padre)", table, o, a)
			}
		}
	}
}

func TestOwnerCreate_ClientOwnerRejectedAndNothingLeftBehind(t *testing.T) {
	svc, db := newOwnerInlineService(t, true, false)
	user := newUser(uuid.New())
	a := uuid.New()
	ctx := tenantCtx(a, a)

	in := ownerRuleInput(uuid.NewString())
	in["data_owner_id"] = uuid.NewString()
	if _, err := svc.Create(ctx, "IcRule", user, in); !errors.Is(err, ErrOwnerImmutable) {
		t.Fatalf("padre con dueño del cliente: err = %v", err)
	}

	// Un hijo que intenta fijar su dueño aborta el alta completa (se deshace el padre).
	in = ownerRuleInput(uuid.NewString())
	in["_children"].(map[string]any)["tiers"].([]any)[1].(map[string]any)["data_owner_id"] = uuid.NewString()
	if _, err := svc.Create(ctx, "IcRule", user, in); !errors.Is(err, ErrOwnerImmutable) {
		t.Fatalf("hijo con dueño del cliente: err = %v", err)
	}
	for _, table := range []string{"ic_rules", "ic_tiers", "ic_notes"} {
		if n := icCount(t, db, table); n != 0 {
			t.Fatalf("%s quedó con %d filas tras el alta rechazada", table, n)
		}
	}
}

func TestOwnerCreate_WithoutWriteOwnerIsRefused(t *testing.T) {
	svc, db := newOwnerInlineService(t, true, false)
	_, err := svc.Create(tenantCtx(uuid.Nil, uuid.New()), "IcRule", newUser(uuid.New()), ownerRuleInput(uuid.NewString()))
	if !errors.Is(err, ErrOwnerScopeRequired) || !errors.Is(err, ErrForbidden) {
		t.Fatalf("err = %v", err)
	}
	if n := icCount(t, db, "ic_rules"); n != 0 {
		t.Fatalf("filas = %d", n)
	}
}

// Legacy: la organización no inscrita no nota nada. Tampoco con la opción apagada (aunque el contexto traiga alcance).
func TestOwnerCreate_LegacyAndDisabledChangeNothing(t *testing.T) {
	a := uuid.New()
	for name, c := range map[string]struct {
		enable, require bool
		ctx             context.Context
	}{
		"legacy explícito":           {true, false, WithOwnerScope(context.Background(), OwnerScope{Mode: OwnerModeLegacy, Write: a})},
		"legacy con RequireOwner":    {true, true, WithOwnerScope(context.Background(), OwnerScope{Mode: OwnerModeLegacy})},
		"sin alcance":                {true, false, context.Background()},
		"opción apagada con alcance": {false, false, tenantCtx(a, a)},
	} {
		t.Run(name, func(t *testing.T) {
			svc, db := newOwnerInlineService(t, c.enable, c.require)
			if _, err := svc.Create(c.ctx, "IcRule", newUser(uuid.New()), ownerRuleInput(uuid.NewString())); err != nil {
				t.Fatalf("create: %v", err)
			}
			for _, table := range []string{"ic_rules", "ic_tiers", "ic_notes"} {
				for _, o := range ownersOf(t, db, table) {
					if o != nil {
						t.Fatalf("%s: dueño %v, debía quedar NULL", table, o)
					}
				}
			}
		})
	}
}

// RequireOwner: una llamada SIN alcance no escribe filas con dueño.
func TestOwnerCreate_RequireOwnerWithoutScopeIsRefused(t *testing.T) {
	svc, db := newOwnerInlineService(t, true, true)
	_, err := svc.Create(context.Background(), "IcRule", newUser(uuid.New()), ownerRuleInput(uuid.NewString()))
	if !errors.Is(err, ErrOwnerScopeRequired) {
		t.Fatalf("err = %v", err)
	}
	if n := icCount(t, db, "ic_rules"); n != 0 {
		t.Fatalf("filas = %d", n)
	}
}

// Un modelo group no lleva columna de dueño: el alta ni lo estampa ni lo rechaza.
func TestOwnerCreate_GroupModelIsExcluded(t *testing.T) {
	db := setupTestDB(t)
	mustExec(t, db, `CREATE TABLE og_things (id TEXT PRIMARY KEY, organization_id TEXT, created_at DATETIME, updated_at DATETIME, deleted_at DATETIME, created_by_id TEXT, updated_by_id TEXT, deleted_by_id TEXT, name TEXT)`)
	def := manifest.ModelDefinition{ModelKey: "OgThing", TableName: "og_things", OrgScoped: true, Scope: "group",
		Columns: []manifest.ColumnDef{{Name: "name", Type: "string"}}}
	typ, err := BuildStructTypeWithOptions(def, StructOptions{DataOwnerField: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, has := typ.FieldByName("DataOwnerID"); has {
		t.Fatal("group no debe llevar DataOwnerID")
	}
	modelbase.Register("OgThing", func() modelbase.ModelDefiner { return dlMeta{table: "og_things"} })
	svc := New(Config{
		AllowUnconfiguredPermissions: true, DB: db, EnableOwnerScope: true, RequireOwner: true,
		Metadata: metadata.New(metadata.Config{CacheTTL: -1}),
		ModelResolver: func(_ context.Context, name string) (any, bool) {
			return reflect.New(typ).Interface(), name == "OgThing"
		},
		TableNameResolver: func(_ context.Context, name string) (string, bool) { return "og_things", name == "OgThing" },
	})
	// Ni con RequireOwner y sin alcance: no tiene dueño que exigir.
	if _, err := svc.Create(context.Background(), "OgThing", newUser(uuid.New()), map[string]any{"name": "x"}); err != nil {
		t.Fatalf("create en modelo group: %v", err)
	}
	if n := icCount(t, db, "og_things"); n != 1 {
		t.Fatalf("filas = %d", n)
	}
}
