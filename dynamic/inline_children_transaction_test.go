package dynamic

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"
)

// Planning must see uncommitted children and must not acquire another pooled
// connection while the caller owns a transaction. Run against both dialects.
func TestInlineChildrenPlanReadsTransaction(t *testing.T) {
	eachGW(t, 1, func(t *testing.T, fx *gwFx) {
		fx.svc.inlineRelations = func(_ context.Context, model string) ([]InlineRelation, bool) {
			if model != "gw_cats" {
				return nil, false
			}
			return []InlineRelation{{Name: "items", Model: "gw_items", ForeignKey: "category_id"}}, true
		}
		parent := gwID(t, fx.create(t, context.Background(), "gw_cats", map[string]any{"name": "parent"}))
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		child := uuid.New()
		// Warm schema metadata before claiming the pool's sole connection.
		_ = fx.svc.hasLiveColumn(ctx, fx.items, ColDeletedAt)
		tx := fx.db.WithContext(ctx).Begin()
		if tx.Error != nil {
			t.Fatal(tx.Error)
		}
		defer tx.Rollback()
		if err := tx.Table(fx.items).Create(map[string]any{
			"id": child.String(), "organization_id": fx.user.orgID.String(),
			"category_id": parent.String(), "name": "uncommitted", "sku": "child",
		}).Error; err != nil {
			t.Fatal(err)
		}
		input := map[string]any{"_children": map[string]any{"items": []any{
			map[string]any{"id": child.String(), "name": "edited"},
		}}}
		plan, validation, err := fx.svc.planInlineChildrenUpdate(withTxHandle(ctx, tx), "gw_cats", fx.user, parent.String(), input)
		if err != nil || validation != nil {
			t.Fatalf("plan: validation=%v error=%v", validation, err)
		}
		if plan == nil || len(plan.rels) != 1 || len(plan.rels[0].update) != 1 || len(plan.rels[0].remove) != 0 {
			t.Fatalf("unexpected plan: %+v", plan)
		}
		if got := fmt.Sprint(plan.rels[0].update[0].before["name"]); got != "uncommitted" {
			t.Fatalf("snapshot name = %q", got)
		}
		if err := tx.Rollback().Error; err != nil {
			t.Fatal(err)
		}
		var count int64
		if err := fx.db.Table(fx.items).Where("id = ?", child).Count(&count).Error; err != nil || count != 0 {
			t.Fatalf("rollback: count=%d error=%v", count, err)
		}
	})
}
