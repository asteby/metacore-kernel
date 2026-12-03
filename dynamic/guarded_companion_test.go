package dynamic

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// The fixture uses one SQLite connection and also runs against Postgres when
// TEST_POSTGRES_DSN is supplied. The companion mimics host custom-field rows.
func TestGuardedCompanionCommitsAndRollsBack(t *testing.T) {
	eachGW(t, 2, func(t *testing.T, fx *gwFx) {
		ctx := context.Background()
		table := fx.items + "_custom"
		mustExec(t, fx.db, "CREATE TABLE "+table+" (record_id TEXT PRIMARY KEY, value TEXT)")
		t.Cleanup(func() { fx.db.Exec("DROP TABLE IF EXISTS " + table) })
		id := gwID(t, fx.create(t, ctx, "gw_items", map[string]any{"name": "before", "sku": "atomic"}))
		updated := fx.bus.count(".updated")
		abort := errors.New("custom field refused")
		called := 0
		write := func(err error) func(context.Context, *gorm.DB) error {
			return func(ctx context.Context, tx *gorm.DB) error {
				called++
				if e := tx.WithContext(ctx).Table(table).Create(map[string]any{"record_id": id.String(), "value": "value"}).Error; e != nil {
					return e
				}
				return err
			}
		}
		_, err := fx.svc.UpdateGuardedWithTx(ctx, "gw_items", fx.user, id, map[string]any{"name": "after"}, gwNever, write(abort))
		if !errors.Is(err, abort) {
			t.Fatalf("callback error: %v", err)
		}
		var count int64
		if err := fx.db.Table(table).Count(&count).Error; err != nil || count != 0 {
			t.Fatalf("companion not rolled back: %d %v", count, err)
		}
		if fx.row(t, id).Name != "before" || fx.bus.count(".updated") != updated || fx.afterUpd.Load() != 0 {
			t.Fatal("parent or event escaped rollback")
		}
		if _, err := fx.svc.UpdateGuardedWithTx(ctx, "gw_items", fx.user, id, map[string]any{"name": "after"}, gwNever, write(nil)); err != nil {
			t.Fatal(err)
		}
		if err := fx.db.Table(table).Count(&count).Error; err != nil || count != 1 || fx.row(t, id).Name != "after" {
			t.Fatalf("commit: count %d, error %v", count, err)
		}
		if fx.bus.count(".updated") != updated+1 || fx.afterUpd.Load() != 1 {
			t.Fatal("committed update must publish once")
		}
		_, err = fx.svc.UpdateGuardedWithTx(ctx, "gw_items", fx.user, id, map[string]any{"name": "stale"}, gwAlways, write(nil))
		if !errors.Is(err, ErrStaleWrite) || called != 2 {
			t.Fatalf("stale guard invoked callback: %d, %v", called, err)
		}
		_, err = fx.svc.UpdateGuardedWithTx(ctx, "gw_items", fx.user, id, map[string]any{"tags": []any{uuid.NewString()}}, gwNever, write(nil))
		if !errors.Is(err, ErrAtomicRelatedWritesUnsupported) || called != 2 {
			t.Fatalf("pivot not refused: %d, %v", called, err)
		}
		_, err = fx.svc.UpdateGuardedWithTx(ctx, "gw_items", fx.user, id, map[string]any{"_children": map[string]any{}}, gwNever, func(context.Context, *gorm.DB) error { called++; return nil })
		if err != nil || called != 3 {
			t.Fatalf("empty children: %d, %v", called, err)
		}
	})
}
