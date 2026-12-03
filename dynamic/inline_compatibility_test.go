package dynamic

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/asteby/metacore-kernel/manifest"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

// A guarded companion opts into stricter atomicity; ordinary Update and the
// older UpdateGuarded must continue accepting stage machines and child guards.
func TestInlineCompatibilityStageAndChildConstraints(t *testing.T) {
	eachGW(t, 2, func(t *testing.T, fx *gwFx) {
		ctx := context.Background()
		fx.svc.relations = nil
		fx.svc.inlineRelations = func(_ context.Context, model string) ([]InlineRelation, bool) {
			if model == "gw_cats" {
				return []InlineRelation{{Name: "items", Model: "gw_items", ForeignKey: "category_id"}}, true
			}
			return nil, false
		}
		parent := gwID(t, fx.create(t, ctx, "gw_cats", map[string]any{"name": "before"}))
		child := gwID(t, fx.create(t, ctx, "gw_items", map[string]any{"name": "item", "sku": "sku", "qty": 2, "category_id": parent.String()}))
		sm := &StageMachine{Field: "name", Stages: []manifest.StageDef{{Key: "before"}, {Key: "after"}, {Key: "again"}}, Transitions: []manifest.TransitionDef{{From: "before", To: "after"}, {From: "after", To: "again"}}}
		fx.svc.stageMachines = func(_ context.Context, model string) (*StageMachine, bool) { return sm, model == "gw_cats" }
		fx.svc.constraints = func(_ context.Context, model string) (*ModelConstraints, bool) {
			return &ModelConstraints{Constraints: []manifest.ConstraintDef{{Expr: "qty >= 1", ErrorKey: "qty.min"}}}, model == "gw_items"
		}
		guard := &WriteGuard{Field: "name", Stale: func(any) (bool, error) { return false, nil }}
		input := func(name string, qty int) map[string]any {
			return map[string]any{"name": name, "_children": map[string]any{"items": []any{map[string]any{"id": child.String(), "qty": qty}}}}
		}
		companionCalled := false
		companion := func(context.Context, *gorm.DB) error { companionCalled = true; return nil }
		_, err := fx.svc.UpdateGuardedWithTx(ctx, "gw_cats", fx.user, parent, input("after", 3), guard, companion)
		if !errors.Is(err, ErrAtomicRelatedWritesUnsupported) || companionCalled {
			t.Fatalf("strict parent stage: %v, callback=%v", err, companionCalled)
		}
		fx.svc.stageMachines = nil
		_, err = fx.svc.UpdateGuardedWithTx(ctx, "gw_cats", fx.user, parent, input("after", 3), guard, companion)
		if !errors.Is(err, ErrAtomicRelatedWritesUnsupported) || companionCalled {
			t.Fatalf("strict child constraint: %v, callback=%v", err, companionCalled)
		}
		fx.svc.stageMachines = func(_ context.Context, model string) (*StageMachine, bool) { return sm, model == "gw_cats" }
		stale := &WriteGuard{Field: "name", Stale: func(any) (bool, error) { return true, nil }}
		_, err = fx.svc.UpdateGuarded(ctx, "gw_cats", fx.user, parent, input("after", 3), stale)
		if !errors.Is(err, ErrStaleWrite) || fx.row(t, child).Qty != 2 {
			t.Fatalf("stale guard must leave children unchanged: %v", err)
		}
		_, err = fx.svc.Update(ctx, "gw_cats", fx.user, parent, input("after", 0))
		if !errors.Is(err, ErrConstraintViolation) {
			t.Fatalf("ordinary child constraint must still run: %v", err)
		}
		var name string
		if err := fx.db.Table(fx.cats).Select("name").Where("id = ?", parent).Scan(&name).Error; err != nil || name != "before" || fx.row(t, child).Qty != 2 {
			t.Fatalf("failed write: parent=%q child=%+v error=%v", name, fx.row(t, child), err)
		}
		if _, err := fx.svc.Update(ctx, "gw_cats", fx.user, parent, input("after", 3)); err != nil {
			t.Fatalf("ordinary update: %v", err)
		}
		if fx.row(t, child).Qty != 3 {
			t.Fatal("ordinary update did not persist child")
		}
		if _, err := fx.svc.UpdateGuarded(ctx, "gw_cats", fx.user, parent, input("again", 4), guard); err != nil {
			t.Fatalf("guarded legacy update: %v", err)
		}
		if fx.row(t, child).Qty != 4 {
			t.Fatal("guarded update did not persist child")
		}
	})
}

func TestInlineCompatibilityChildSequence(t *testing.T) {
	svc, db := newInlineService(t, true)
	ctx, user := context.Background(), newUser(uuid.New())
	parent := uuid.New()
	if _, err := svc.Create(ctx, "IcProduct", user, map[string]any{"id": parent.String(), "name": "before"}); err != nil {
		t.Fatal(err)
	}
	seq := &ModelSequences{Sequences: []manifest.SequenceDef{{Key: "market", Format: "M-{seq:02}"}}, ColumnBindings: map[string]string{"market": "market"}}
	svc.sequences = func(_ context.Context, model string) (*ModelSequences, bool) { return seq, model == "IcPrice" }
	input := func() map[string]any {
		return map[string]any{"name": "after", "_children": map[string]any{"prices": []any{map[string]any{"price": 5.0}}}}
	}
	guard := &WriteGuard{Field: "name", Stale: func(any) (bool, error) { return false, nil }}
	_, err := svc.UpdateGuardedWithTx(ctx, "IcProduct", user, parent, input(), guard, func(context.Context, *gorm.DB) error { t.Error("callback executed"); return nil })
	if !errors.Is(err, ErrAtomicRelatedWritesUnsupported) || icProductName(t, db, parent.String()) != "before" {
		t.Fatalf("strict sequence: %v", err)
	}
	if _, err := svc.Update(ctx, "IcProduct", user, parent, input()); err != nil {
		t.Fatalf("ordinary sequence create: %v", err)
	}
	if rows := icPriceByMarket(t, db, parent.String()); rows["M-01"] == nil {
		t.Fatalf("sequence not assigned: %v", rows)
	}
}

func TestInlineCompatibilityChildExtension(t *testing.T) {
	svc, db := newInlineService(t, true)
	ctx, user := context.Background(), newUser(uuid.New())
	parent, child := uuid.New(), uuid.New()
	if _, err := svc.Create(ctx, "IcProduct", user, map[string]any{"id": parent.String(), "name": "before", "_children": map[string]any{"prices": []any{map[string]any{"id": child.String(), "market": "us", "price": 5.0}}}}); err != nil {
		t.Fatal(err)
	}
	rows := icPriceByMarket(t, db, parent.String())
	child = uuid.MustParse(fmt.Sprint(rows["us"]["id"]))
	mustExec(t, db, `CREATE TABLE ic_price_extra (id TEXT PRIMARY KEY, organization_id TEXT, note TEXT, created_at DATETIME, updated_at DATETIME)`)
	svc.extensions = func(_ context.Context, model string) []ExtensionTable {
		if model == "IcPrice" {
			return []ExtensionTable{{Key: "Extra", Table: "ic_price_extra", Columns: []manifest.ColumnDef{{Name: "note", Type: "text"}}}}
		}
		return nil
	}
	input := func() map[string]any {
		return map[string]any{"name": "after", "_children": map[string]any{"prices": []any{map[string]any{"id": child.String(), "Extra.note": "kept"}}}}
	}
	guard := &WriteGuard{Field: "name", Stale: func(any) (bool, error) { return false, nil }}
	_, err := svc.UpdateGuardedWithTx(ctx, "IcProduct", user, parent, input(), guard, func(context.Context, *gorm.DB) error { t.Error("callback executed"); return nil })
	if !errors.Is(err, ErrAtomicRelatedWritesUnsupported) || icProductName(t, db, parent.String()) != "before" {
		t.Fatalf("strict extension: %v", err)
	}
	if _, err := svc.Update(ctx, "IcProduct", user, parent, input()); err != nil {
		t.Fatalf("ordinary extension update: %v", err)
	}
	var note string
	if err := db.Raw(`SELECT note FROM ic_price_extra WHERE id = ?`, child.String()).Scan(&note).Error; err != nil || note != "kept" {
		t.Fatalf("extension note=%q error=%v", note, err)
	}
}

func TestInlineCompatibilityChildManyToMany(t *testing.T) {
	eachGW(t, 2, func(t *testing.T, fx *gwFx) {
		ctx := context.Background()
		fx.svc.inlineRelations = func(_ context.Context, model string) ([]InlineRelation, bool) {
			if model == "gw_cats" {
				return []InlineRelation{{Name: "items", Model: "gw_items", ForeignKey: "category_id"}}, true
			}
			return nil, false
		}
		parent := gwID(t, fx.create(t, ctx, "gw_cats", map[string]any{"name": "before"}))
		child := gwID(t, fx.create(t, ctx, "gw_items", map[string]any{"name": "item", "sku": "sku", "category_id": parent.String()}))
		pivot := fx.pivot + "_ok"
		mustExec(t, fx.db, fmt.Sprintf("CREATE TABLE %s (owner_id TEXT NOT NULL, target_id TEXT NOT NULL)", pivot))
		t.Cleanup(func() { fx.db.Exec("DROP TABLE IF EXISTS " + pivot) })
		fx.svc.relations = func(_ context.Context, model string) ([]Relation, bool) {
			if model == "gw_items" {
				return []Relation{{Name: "tags", Kind: "many_to_many", PivotTable: pivot, OwnerColumn: "owner_id", TargetColumn: "target_id"}}, true
			}
			return nil, false
		}
		target := uuid.New()
		input := func() map[string]any {
			return map[string]any{"name": "after", "_children": map[string]any{"items": []any{map[string]any{"id": child.String(), "tags": []any{target.String()}}}}}
		}
		guard := &WriteGuard{Field: "name", Stale: func(any) (bool, error) { return false, nil }}
		_, err := fx.svc.UpdateGuardedWithTx(ctx, "gw_cats", fx.user, parent, input(), guard, func(context.Context, *gorm.DB) error { t.Error("callback executed"); return nil })
		if !errors.Is(err, ErrAtomicRelatedWritesUnsupported) {
			t.Fatalf("strict m2m: %v", err)
		}
		if _, err := fx.svc.Update(ctx, "gw_cats", fx.user, parent, input()); err != nil {
			t.Fatalf("ordinary m2m: %v", err)
		}
		var count int64
		if err := fx.db.Table(pivot).Where("owner_id = ? AND target_id = ?", child.String(), target.String()).Count(&count).Error; err != nil || count != 1 {
			t.Fatalf("pivot count=%d error=%v", count, err)
		}
	})
}
