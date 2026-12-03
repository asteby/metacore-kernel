package dynamic

import (
	"context"
	"errors"
	"testing"

	"github.com/asteby/metacore-kernel/modelbase"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

func TestInlineAtomicCRUDAndCompanion(t *testing.T) {
	eachGW(t, 1, func(t *testing.T, fx *gwFx) {
		ctx := context.Background()
		fx.svc.relations = nil
		fx.svc.inlineRelations = func(_ context.Context, model string) ([]InlineRelation, bool) {
			if model != "gw_cats" {
				return nil, false
			}
			return []InlineRelation{{Name: "items", Model: "gw_items", ForeignKey: "category_id"}}, true
		}
		parent := gwID(t, fx.create(t, ctx, "gw_cats", map[string]any{"name": "before"}))
		kept := gwID(t, fx.create(t, ctx, "gw_items", map[string]any{"name": "old", "sku": "kept", "category_id": parent.String()}))
		removed := gwID(t, fx.create(t, ctx, "gw_items", map[string]any{"name": "remove", "sku": "remove", "category_id": parent.String()}))
		table := fx.cats + "_companion"
		mustExec(t, fx.db, "CREATE TABLE "+table+" (value TEXT)")
		t.Cleanup(func() { fx.db.Exec("DROP TABLE IF EXISTS " + table) })
		abort := errors.New("companion failed")
		childAbort := errors.New("child failed")
		failChild := false
		afterCreate := 0
		fx.hooks.RegisterBeforeCreate("gw_items", func(_ context.Context, hc HookContext, _ map[string]any) error {
			if hc.DB == fx.db {
				t.Error("before hook did not receive transaction")
			}
			if failChild {
				return childAbort
			}
			return nil
		})
		fx.hooks.RegisterAfterCreate("gw_items", func(context.Context, HookContext, any) error { afterCreate++; return nil })
		baseCreated, baseUpdated, baseDeleted := fx.bus.count(".created"), fx.bus.count(".updated"), fx.bus.count(".deleted")
		guard := &WriteGuard{Field: "name", Stale: func(any) (bool, error) { return false, nil }}
		input := func() map[string]any {
			return map[string]any{"name": "after", "_children": map[string]any{"items": []any{
				map[string]any{"id": kept.String(), "name": "changed"},
				map[string]any{"name": "new", "sku": "new"},
			}}}
		}
		check := func(committed bool) {
			t.Helper()
			var name string
			if err := fx.db.Table(fx.cats).Select("name").Where("id = ?", parent).Scan(&name).Error; err != nil {
				t.Fatal(err)
			}
			var rows []struct {
				ID   uuid.UUID
				Name string
			}
			if err := fx.db.Table(fx.items).Select("id, name").Where("category_id = ? AND deleted_at IS NULL", parent).Order("name").Scan(&rows).Error; err != nil {
				t.Fatal(err)
			}
			var n int64
			if err := fx.db.Table(table).Count(&n).Error; err != nil {
				t.Fatal(err)
			}
			wantName, wantKept, wantN, wantEvents := "before", "old", int64(0), 0
			if committed {
				wantName, wantKept, wantN, wantEvents = "after", "changed", 1, 1
			}
			if name != wantName || len(rows) != 2 || fx.row(t, kept).Name != wantKept || n != wantN {
				t.Fatalf("state: parent=%s children=%v companion=%d", name, rows, n)
			}
			var deleted int64
			if err := fx.db.Table(fx.items).Where("id = ? AND deleted_at IS NOT NULL", removed).Count(&deleted).Error; err != nil {
				t.Fatal(err)
			}
			if deleted != int64(wantEvents) || afterCreate != wantEvents || int(fx.afterUpd.Load()) != wantEvents || int(fx.afterDel.Load()) != wantEvents {
				t.Fatalf("hooks/deletion: deleted=%d create=%d update=%d delete=%d", deleted, afterCreate, fx.afterUpd.Load(), fx.afterDel.Load())
			}
			if fx.bus.count(".created") != baseCreated+wantEvents || fx.bus.count(".updated") != baseUpdated+2*wantEvents || fx.bus.count(".deleted") != baseDeleted+wantEvents {
				t.Fatal("event escaped rollback or was not published")
			}
		}
		write := func(fail bool) func(context.Context, *gorm.DB) error {
			return func(ctx context.Context, tx *gorm.DB) error {
				if err := tx.WithContext(ctx).Exec("INSERT INTO "+table+" (value) VALUES (?)", "saved").Error; err != nil {
					return err
				}
				if fail {
					return abort
				}
				return nil
			}
		}
		if _, err := fx.svc.UpdateGuardedWithTx(ctx, "gw_cats", fx.user, parent, input(), guard, write(true)); !errors.Is(err, abort) {
			t.Fatalf("companion failure: %v", err)
		}
		check(false)
		failChild = true
		if _, err := fx.svc.UpdateGuardedWithTx(ctx, "gw_cats", fx.user, parent, input(), guard, write(false)); !errors.Is(err, childAbort) {
			t.Fatalf("child failure: %v", err)
		}
		check(false)
		failChild = false
		fx.svc.accessPolicies = func(_ context.Context, model string) (modelbase.AccessPolicy, bool) {
			if model == "gw_items" {
				return modelbase.AccessPolicy{Create: modelbase.AccessNobody()}, true
			}
			return modelbase.AccessPolicy{}, false
		}
		var denied *AccessDeniedError
		if _, err := fx.svc.UpdateGuardedWithTx(ctx, "gw_cats", fx.user, parent, input(), guard, write(false)); !errors.As(err, &denied) {
			t.Fatalf("permission: %v", err)
		}
		check(false)
		fx.svc.accessPolicies = nil
		hostDenied := errors.New("host child update denied")
		_, err := fx.svc.UpdateGuardedWithTxAndInlineAuth(ctx, "gw_cats", fx.user, parent, input(), guard, write(false), func(_ context.Context, _ modelbase.AuthUser, model string, action modelbase.AccessAction) error {
			if model == "gw_items" && action == modelbase.AccessUpdate {
				return hostDenied
			}
			return nil
		})
		if !errors.Is(err, hostDenied) {
			t.Fatalf("host permission: %v", err)
		}
		check(false)
		invalid := input()
		invalid["_children"].(map[string]any)["items"].([]any)[1].(map[string]any)["sku"] = "kept"
		var validation *ValidationError
		if _, err := fx.svc.UpdateGuardedWithTx(ctx, "gw_cats", fx.user, parent, invalid, guard, write(false)); !errors.As(err, &validation) {
			t.Fatalf("validation: %v", err)
		}
		check(false)
		nested := input()
		nested["_children"].(map[string]any)["items"].([]any)[1].(map[string]any)["_children"] = map[string]any{}
		if _, err := fx.svc.UpdateGuardedWithTx(ctx, "gw_cats", fx.user, parent, nested, guard, write(false)); !errors.As(err, &validation) {
			t.Fatalf("nested: %v", err)
		}
		check(false)
		if _, err := fx.svc.UpdateGuardedWithTx(ctx, "gw_cats", fx.user, parent, input(), guard, write(false)); err != nil {
			t.Fatalf("commit: %v", err)
		}
		check(true)
	})
}
