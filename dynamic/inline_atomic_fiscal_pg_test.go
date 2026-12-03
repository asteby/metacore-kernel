package dynamic

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"testing"

	"github.com/asteby/metacore-kernel/manifest"
	"github.com/asteby/metacore-kernel/metadata"
	"github.com/asteby/metacore-kernel/modelbase"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

// A failed child must not leave any parent field, including fiscal_data JSONB,
// changed. The legacy compensation skipped JSON values.
func TestInlineAtomic_PostgresRollbackFiscalJSON(t *testing.T) {
	db, suffix := pgTestDB(t)
	products, items := "price_atomic_products_"+suffix, "price_atomic_items_"+suffix
	for _, q := range []string{
		fmt.Sprintf(`CREATE TABLE %s (id uuid PRIMARY KEY, organization_id uuid, name text, fiscal_data jsonb, created_at timestamptz, updated_at timestamptz, deleted_at timestamptz, created_by_id uuid, updated_by_id uuid, deleted_by_id uuid)`, products),
		fmt.Sprintf(`CREATE TABLE %s (id uuid PRIMARY KEY, organization_id uuid, product_id uuid, market text, price numeric, created_at timestamptz, updated_at timestamptz, deleted_at timestamptz, created_by_id uuid, updated_by_id uuid, deleted_by_id uuid)`, items),
	} {
		if err := db.Exec(q).Error; err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() { db.Exec("DROP TABLE IF EXISTS " + items); db.Exec("DROP TABLE IF EXISTS " + products) })
	defs := map[string]manifest.ModelDefinition{
		"PriceAtomicProduct": {ModelKey: "PriceAtomicProduct", TableName: products, OrgScoped: true,
			Columns:   []manifest.ColumnDef{{Name: "name", Type: "text"}, {Name: "fiscal_data", Type: "jsonb"}},
			Relations: []manifest.RelationDef{{Name: "prices", Kind: "one_to_many", Through: "PriceAtomicItem", ForeignKey: "product_id", Embed: true, CreateInline: true}}},
		"PriceAtomicItem": {ModelKey: "PriceAtomicItem", TableName: items, OrgScoped: true,
			Columns: []manifest.ColumnDef{{Name: "product_id", Type: "uuid"}, {Name: "market", Type: "text"}, {Name: "price", Type: "numeric"}}},
	}
	types := make(map[string]reflect.Type)
	for name, def := range defs {
		typ, err := BuildStructType(def)
		if err != nil {
			t.Fatal(err)
		}
		types[name] = typ
		table := def.TableName
		modelbase.Register(name, func() modelbase.ModelDefiner { return dlMeta{table: table} })
	}
	hooks := NewHookRegistry()
	childFailure := errors.New("forced child failure")
	hooks.RegisterBeforeUpdate("PriceAtomicItem", func(context.Context, HookContext, string, map[string]any) error {
		return childFailure
	})
	svc := New(Config{
		DB: db, Metadata: metadata.New(metadata.Config{CacheTTL: -1}), Hooks: hooks,
		AllowUnconfiguredPermissions: true,
		ModelResolver: func(_ context.Context, name string) (any, bool) {
			typ, ok := types[name]
			if !ok {
				return nil, false
			}
			return reflect.New(typ).Interface(), true
		},
		TableNameResolver: func(_ context.Context, name string) (string, bool) { d, ok := defs[name]; return d.TableName, ok },
		InlineRelationsResolver: func(_ context.Context, name string) ([]InlineRelation, bool) {
			d, ok := defs[name]
			if !ok {
				return nil, false
			}
			rels := DeriveInlineRelations(d)
			return rels, len(rels) > 0
		},
	})
	user := newUser(uuid.New())
	product, item := uuid.New(), uuid.New()
	if err := db.Exec(`INSERT INTO `+products+` (id,organization_id,name,fiscal_data) VALUES (?,?,?,?::jsonb)`, product, user.orgID, "before", `{"tax":"before"}`).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec(`INSERT INTO `+items+` (id,organization_id,product_id,market,price) VALUES (?,?,?,?,?)`, item, user.orgID, product, "us", 42).Error; err != nil {
		t.Fatal(err)
	}
	guard := &WriteGuard{Field: "name", Stale: func(any) (bool, error) { return false, nil }}
	_, err := svc.UpdateGuardedWithTx(context.Background(), "PriceAtomicProduct", user, product, map[string]any{
		"name": "after", "fiscal_data": map[string]any{"tax": "after"},
		"_children": map[string]any{"prices": []any{map[string]any{"id": item.String(), "market": "us", "price": 49.99}}},
	}, guard, func(context.Context, *gorm.DB) error { return nil })
	if !errors.Is(err, childFailure) {
		t.Fatalf("expected forced child failure, got %v", err)
	}
	var got struct{ Name, Tax string }
	if err := db.Raw(`SELECT name, fiscal_data->>'tax' AS tax FROM `+products+` WHERE id=?`, product).Scan(&got).Error; err != nil {
		t.Fatal(err)
	}
	if got.Name != "before" || got.Tax != "before" {
		t.Fatalf("child failure left parent modified: name=%q fiscal_data.tax=%q; error=%v", got.Name, got.Tax, err)
	}
}
