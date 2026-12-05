package dynamic

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/asteby/metacore-kernel/metadata"
	"github.com/asteby/metacore-kernel/modelbase"
	"github.com/google/uuid"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

type guardedBatchFixtureRow struct {
	modelbase.BaseUUIDModel
	Name         string     `json:"name"`
	Revision     string     `json:"revision"`
	GuardVersion *string    `json:"guard_version"`
	Qty          int        `json:"qty"`
	UpdatedByID  *uuid.UUID `json:"updated_by_id" gorm:"type:uuid"`
}

func (guardedBatchFixtureRow) TableName() string { return "qa_guarded_batch_rows" }
func (guardedBatchFixtureRow) DefineTable() modelbase.TableMetadata {
	return modelbase.TableMetadata{Title: "fixture"}
}
func (guardedBatchFixtureRow) DefineModal() modelbase.ModalMetadata {
	return modelbase.ModalMetadata{Title: "fixture"}
}

func TestGuardedBatchPostgres(t *testing.T) {
	dsn := os.Getenv("TEST_GUARDED_BATCH_PG_DSN")
	if dsn == "" {
		t.Skip("TEST_GUARDED_BATCH_PG_DSN not set")
	}
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	var dbName string
	if err := db.Raw(`SELECT current_database()`).Scan(&dbName).Error; err != nil || dbName != "codex_dynamic_batch_test" {
		t.Fatal("refusing non-disposable database")
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	for _, stmt := range []struct{ create, drop string }{
		{GuardedBatchReceiptSchema, `DROP TABLE kernel_dynamic_guarded_batch_receipts`},
		{`CREATE TABLE qa_guarded_batch_rows (id uuid PRIMARY KEY, organization_id uuid NOT NULL, name text CHECK (name <> 'reject'), qty integer, revision text, guard_version text, created_at timestamptz DEFAULT now(), updated_at timestamptz DEFAULT now(), deleted_at timestamptz, created_by_id uuid, updated_by_id uuid, deleted_by_id uuid)`, `DROP TABLE qa_guarded_batch_rows`},
		{`CREATE TABLE qa_batch_fences (organization_id uuid NOT NULL, actor_id uuid NOT NULL, lease_owner text NOT NULL, fence bigint NOT NULL, lease_until timestamptz NOT NULL, PRIMARY KEY (organization_id,actor_id))`, `DROP TABLE qa_batch_fences`},
		{`CREATE TABLE qa_batch_hook_writes (id uuid NOT NULL)`, `DROP TABLE qa_batch_hook_writes`},
		{`CREATE SEQUENCE qa_batch_version_seq NO CYCLE`, `DROP SEQUENCE qa_batch_version_seq`},
		{`CREATE FUNCTION qa_batch_increment() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN IF OLD.name <> 'legacy' AND OLD.guard_version IS NULL THEN NEW.revision := (OLD.revision::bigint + 1)::text; END IF; IF OLD.name = 'legacy' OR OLD.guard_version IS NOT NULL THEN NEW.guard_version := 'g:' || nextval('qa_batch_version_seq')::text; END IF; IF NEW.name = 'triggered' THEN NEW.name := 'modified'; END IF; IF NEW.name = 'touch-other' THEN NEW.qty := 42; END IF; RETURN NEW; END $$`, `DROP FUNCTION qa_batch_increment()`},
		{`CREATE TRIGGER qa_batch_increment BEFORE UPDATE ON qa_guarded_batch_rows FOR EACH ROW EXECUTE FUNCTION qa_batch_increment()`, `DROP TRIGGER qa_batch_increment ON qa_guarded_batch_rows`},
	} {
		if err := db.Exec(stmt.create).Error; err != nil {
			t.Fatal(err)
		}
		drop := stmt.drop
		t.Cleanup(func() { _ = db.Exec(drop).Error })
	}
	modelbase.Register("GuardedBatchFixture", func() modelbase.ModelDefiner { return &guardedBatchFixtureRow{} })
	bus := &gwBus{}
	hooks := NewHookRegistry()
	var after atomic.Int32
	hooks.RegisterAfterUpdate("GuardedBatchFixture", func(context.Context, HookContext, any) error { after.Add(1); return nil })
	s := New(Config{DB: db, Metadata: metadata.New(metadata.Config{CacheTTL: -1}), Bus: bus, DisableEventOutbox: true, Hooks: hooks, AllowUnconfiguredPermissions: true,
		ModelResolver: func(_ context.Context, name string) (any, bool) {
			return &guardedBatchFixtureRow{}, name == "GuardedBatchFixture"
		},
		TableNameResolver: func(_ context.Context, name string) (string, bool) {
			return "qa_guarded_batch_rows", name == "GuardedBatchFixture"
		},
	})
	orgA, orgB := uuid.New(), uuid.New()
	userA, userB := newUser(orgA), newUser(orgB)
	for _, u := range []*fakeUser{userA, userB} {
		if err := db.Exec(`INSERT INTO qa_batch_fences VALUES (?,?,'owner',1,clock_timestamp()+interval '1 hour')`, u.orgID, u.id).Error; err != nil {
			t.Fatal(err)
		}
	}
	a, b, foreign := uuid.New(), uuid.New(), uuid.New()
	for _, r := range []struct{ id, org uuid.UUID }{{a, orgA}, {b, orgA}, {foreign, orgB}} {
		if err := db.Exec(`INSERT INTO qa_guarded_batch_rows (id,organization_id,name,revision) VALUES (?,?,'before','0')`, r.id, r.org).Error; err != nil {
			t.Fatal(err)
		}
	}
	var allowed atomic.Bool
	allowed.Store(true)
	policy := GuardedBatchPolicy{
		CheckTransaction: func(ctx context.Context, tx *gorm.DB, u modelbase.AuthUser, _, _ string) error {
			if tx == nil || !allowed.Load() {
				return ErrForbidden
			}
			// #747's fence checker accepts *sql.Tx. Prove that this GORM
			// configuration exposes the very same underlying transaction.
			sqlTx, ok := tx.Statement.ConnPool.(*sql.Tx)
			if !ok {
				return ErrGuardedBatchUnsupported
			}
			var current bool
			if err := sqlTx.QueryRowContext(ctx, `SELECT lease_owner='owner' AND fence=1 AND lease_until>clock_timestamp() FROM qa_batch_fences WHERE organization_id=$1 AND actor_id=$2 FOR UPDATE`, u.GetOrganizationID(), u.GetID()).Scan(&current); err != nil || !current {
				return ErrGuardedBatchUnsupported
			}
			return nil
		},
		AuthorizeRow: func(_ context.Context, tx *gorm.DB, u modelbase.AuthUser, _ string, id uuid.UUID, _ []string, proposed map[string]any, _ bool) error {
			if !allowed.Load() {
				return ErrForbidden
			}
			if proposed != nil {
				proposed["name"] = "callback-mutation"
			}
			var n int64
			if err := tx.Table("qa_guarded_batch_rows").Where("id=? AND organization_id=?", id, u.GetOrganizationID()).Count(&n).Error; err != nil {
				return err
			}
			if n != 1 {
				return ErrForbidden
			}
			return nil
		},
	}
	apply := func(user modelbase.AuthUser, op string, rows []GuardedBatchChange) (bool, error) {
		return s.UpdateGuardedBatch(context.Background(), "GuardedBatchFixture", user, op, "revision", rows, policy)
	}
	get := func(id uuid.UUID) (string, string) {
		var r guardedBatchFixtureRow
		if err := db.Table("qa_guarded_batch_rows").First(&r, "id=?", id).Error; err != nil {
			t.Fatal(err)
		}
		return r.Name, r.Revision
	}
	rows := []GuardedBatchChange{{ID: a, ExpectedVersion: "0", Patch: map[string]any{"name": "new-a"}}, {ID: b, ExpectedVersion: "0", Patch: map[string]any{"name": "new-b"}}}
	// A host callback cannot replace the kernel's own model authorization.
	strict := New(Config{DB: db, Metadata: metadata.New(metadata.Config{CacheTTL: -1}),
		ModelResolver: func(_ context.Context, name string) (any, bool) {
			return &guardedBatchFixtureRow{}, name == "GuardedBatchFixture"
		},
		TableNameResolver: func(_ context.Context, name string) (string, bool) {
			return "qa_guarded_batch_rows", name == "GuardedBatchFixture"
		}})
	if _, err := strict.UpdateGuardedBatch(context.Background(), "GuardedBatchFixture", userA, "kernel-denial", "revision", rows, policy); !errors.Is(err, ErrPermissionServiceMissing) {
		t.Fatalf("kernel authorization missing: %v", err)
	}
	// A stale second row rolls back the first and does not record a receipt.
	stale := append([]GuardedBatchChange(nil), rows...)
	stale[1].ExpectedVersion = "old"
	if _, err := apply(userA, "stale", stale); !errors.Is(err, ErrStaleWrite) {
		t.Fatalf("stale: %v", err)
	}
	if name, rev := get(a); name != "before" || rev != "0" {
		t.Fatalf("partial write: %s %s", name, rev)
	}
	if bus.count(".updated") != 0 || after.Load() != 0 {
		t.Fatal("rollback emitted effects")
	}
	for _, tc := range []struct {
		name  string
		patch map[string]any
		want  error
	}{
		{"unknown", map[string]any{"not_a_column": "x"}, ErrGuardedBatchUnsupported},
		{"null", map[string]any{"name": nil}, ErrGuardedBatchUnsupported},
		{"event number precision", map[string]any{"qty": json.Number("9007199254740993")}, ErrGuardedBatchUnsupported},
		{"invalid typed value", map[string]any{"qty": "not-a-number"}, ErrGuardedBatchMismatch},
		{"removed audit value", map[string]any{"updated_by_id": uuid.NewString()}, ErrGuardedBatchMismatch},
		{"trigger changed value", map[string]any{"name": "triggered"}, ErrGuardedBatchMismatch},
		{"trigger changed other field", map[string]any{"name": "touch-other"}, ErrGuardedBatchMismatch},
	} {
		_, err := apply(userA, "reject-"+tc.name, []GuardedBatchChange{{ID: a, ExpectedVersion: "0", Patch: tc.patch}})
		if !errors.Is(err, tc.want) {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if name, rev := get(a); name != "before" || rev != "0" {
			t.Fatalf("%s wrote: %s/%s", tc.name, name, rev)
		}
	}
	// Host row/field authorization is mandatory and denies the whole batch.
	deniedPolicy := policy
	deniedPolicy.AuthorizeRow = func(_ context.Context, _ *gorm.DB, _ modelbase.AuthUser, _ string, id uuid.UUID, _ []string, _ map[string]any, _ bool) error {
		if id == b {
			return ErrForbidden
		}
		return nil
	}
	if _, err := s.UpdateGuardedBatch(context.Background(), "GuardedBatchFixture", userA, "denied", "revision", rows, deniedPolicy); !errors.Is(err, ErrForbidden) {
		t.Fatalf("host denial: %v", err)
	}
	if _, err := s.UpdateGuardedBatch(context.Background(), "GuardedBatchFixture", userA, "no-policy", "revision", rows, GuardedBatchPolicy{}); !errors.Is(err, ErrGuardedBatchUnsupported) {
		t.Fatalf("missing host policy: %v", err)
	}
	lastID := a
	if b.String() > a.String() {
		lastID = b
	}
	seen := map[uuid.UUID]int{}
	lateDenial := policy
	lateDenial.AuthorizeRow = func(_ context.Context, _ *gorm.DB, _ modelbase.AuthUser, _ string, id uuid.UUID, _ []string, _ map[string]any, _ bool) error {
		seen[id]++
		if id == lastID && seen[id] == 2 {
			return ErrForbidden
		}
		return nil
	}
	if _, err := s.UpdateGuardedBatch(context.Background(), "GuardedBatchFixture", userA, "late-denial", "revision", rows, lateDenial); !errors.Is(err, ErrForbidden) {
		t.Fatalf("normalized authorization: %v", err)
	}
	for _, id := range []uuid.UUID{a, b} {
		if name, rev := get(id); name != "before" || rev != "0" {
			t.Fatalf("late denial wrote %s: %s/%s", id, name, rev)
		}
	}
	if bus.count(".updated") != 0 || after.Load() != 0 {
		t.Fatal("late denial emitted effects")
	}
	// Fail after the first save, proving that both writes and the receipt roll
	// back and that the after-effects queued by the first save are discarded.
	bad := []GuardedBatchChange{{ID: a, ExpectedVersion: "0", Patch: map[string]any{"name": "ok"}}, {ID: b, ExpectedVersion: "0", Patch: map[string]any{"name": "ok"}}}
	if a.String() < b.String() {
		bad[1].Patch["name"] = "reject"
	} else {
		bad[0].Patch["name"] = "reject"
	}
	if _, err := apply(userA, "rollback", bad); err == nil {
		t.Fatal("database constraint accepted")
	}
	for _, id := range []uuid.UUID{a, b} {
		if name, rev := get(id); name != "before" || rev != "0" {
			t.Fatalf("failed batch wrote %s: %s/%s", id, name, rev)
		}
	}
	var receipts int64
	if err := db.Table("kernel_dynamic_guarded_batch_receipts").Where("organization_id=? AND operation_id=?", orgA, "rollback").Count(&receipts).Error; err != nil || receipts != 0 {
		t.Fatalf("failed receipt: %d %v", receipts, err)
	}
	if bus.count(".updated") != 0 || after.Load() != 0 {
		t.Fatal("failed save emitted effects")
	}
	// The same batch cannot reach a row belonging to another organization.
	if _, err := apply(userA, "foreign", []GuardedBatchChange{{ID: foreign, ExpectedVersion: "0", Patch: map[string]any{"name": "bad"}}}); err == nil {
		t.Fatal("cross-org update accepted")
	}
	if name, _ := get(foreign); name != "before" {
		t.Fatal("foreign row changed")
	}
	if replay, err := apply(userA, "valid", rows); err != nil || replay {
		t.Fatalf("apply: replay=%v err=%v", replay, err)
	}
	if name, rev := get(a); name != "new-a" || rev != "1" {
		t.Fatalf("commit: %s %s", name, rev)
	}
	var qtyNull bool
	if err := db.Raw(`SELECT qty IS NULL FROM qa_guarded_batch_rows WHERE id=?`, a).Scan(&qtyNull).Error; err != nil || !qtyNull {
		t.Fatalf("absent nullable value changed: %v %v", qtyNull, err)
	}
	if bus.count(".updated") != 2 || after.Load() != 2 {
		t.Fatalf("event/hook count: %d/%d", bus.count(".updated"), after.Load())
	}
	var events []gwEv
	bus.mu.Lock()
	events = append(events, bus.evs...)
	bus.mu.Unlock()
	for _, ev := range events {
		if ev.ce == nil || ev.ce.Before["name"] != "before" || ev.ce.ActorID != userA.GetID().String() || ev.ce.Action != "updated" {
			t.Fatalf("canonical event: %+v", ev.ce)
		}
	}
	if replay, err := apply(userA, "valid", rows); err != nil || !replay {
		t.Fatalf("replay: %v %v", replay, err)
	}
	if bus.count(".updated") != 2 || after.Load() != 2 {
		t.Fatal("replay emitted effects")
	}
	changed := append([]GuardedBatchChange(nil), rows...)
	changed[0].ExpectedVersion = "1"
	if _, err := apply(userA, "valid", changed); !errors.Is(err, ErrGuardedBatchConflict) {
		t.Fatalf("different payload: %v", err)
	}
	allowed.Store(false)
	if _, err := apply(userA, "valid", rows); !errors.Is(err, ErrForbidden) {
		t.Fatalf("revoked replay: %v", err)
	}
	allowed.Store(true)
	// Separate organizations may use the same operation ID without sharing receipts.
	if err := db.Exec(`UPDATE qa_batch_fences SET fence=2 WHERE organization_id=? AND actor_id=?`, orgA, userA.id).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := apply(userA, "valid", rows); !errors.Is(err, ErrGuardedBatchUnsupported) {
		t.Fatalf("revoked fence replay: %v", err)
	}
	if err := db.Exec(`UPDATE qa_batch_fences SET fence=1 WHERE organization_id=? AND actor_id=?`, orgA, userA.id).Error; err != nil {
		t.Fatal(err)
	}
	if replay, err := apply(userB, "valid", []GuardedBatchChange{{ID: foreign, ExpectedVersion: "0", Patch: map[string]any{"name": "org-b"}}}); err != nil || replay {
		t.Fatalf("other organization: %v %v", replay, err)
	}
	var updatedBy string
	if err := db.Raw(`SELECT updated_by_id::text FROM qa_guarded_batch_rows WHERE id=?`, a).Scan(&updatedBy).Error; err != nil || updatedBy != userA.GetID().String() {
		t.Fatalf("audit actor: %v %v", updatedBy, err)
	}
	// Concurrent identical callers: one commits and only its effects run.
	c := uuid.New()
	if err := db.Exec(`INSERT INTO qa_guarded_batch_rows (id,organization_id,name,revision) VALUES (?,?,'before','0')`, c, orgA).Error; err != nil {
		t.Fatal(err)
	}
	concurrent := []GuardedBatchChange{{ID: c, ExpectedVersion: "0", Patch: map[string]any{"name": "once"}}}
	var wg sync.WaitGroup
	type outcome struct {
		replay bool
		err    error
	}
	out := make(chan outcome, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); r, e := apply(userA, "concurrent", concurrent); out <- outcome{r, e} }()
	}
	wg.Wait()
	close(out)
	replays := 0
	for r := range out {
		if r.err != nil {
			t.Fatalf("concurrent: %v", r.err)
		}
		if r.replay {
			replays++
		}
	}
	if replays != 1 {
		t.Fatalf("replays=%d", replays)
	}
	if name, rev := get(c); name != "once" || rev != "1" {
		t.Fatalf("concurrent writes: %s/%s", name, rev)
	}
	legacy := uuid.New()
	if err := db.Exec(`INSERT INTO qa_guarded_batch_rows (id,organization_id,name,revision) VALUES (?,?,'legacy','0')`, legacy, orgA).Error; err != nil {
		t.Fatal(err)
	}
	legacyRows := []GuardedBatchChange{{ID: legacy, ExpectedVersionIsNull: true, Patch: map[string]any{"name": "upgraded"}}}
	if replay, err := s.UpdateGuardedBatch(context.Background(), "GuardedBatchFixture", userA, "legacy-null", "guard_version", legacyRows, policy); err != nil || replay {
		t.Fatalf("legacy null: %v %v", replay, err)
	}
	if replay, err := s.UpdateGuardedBatch(context.Background(), "GuardedBatchFixture", userA, "legacy-null", "guard_version", legacyRows, policy); err != nil || !replay {
		t.Fatalf("legacy replay: %v %v", replay, err)
	}
	if _, err := s.UpdateGuardedBatch(context.Background(), "GuardedBatchFixture", userA, "legacy-stale", "guard_version", legacyRows, policy); !errors.Is(err, ErrStaleWrite) {
		t.Fatalf("null must advance: %v", err)
	}
	// Check-only rows retain the version but do not publish or call update hooks.
	if replay, err := apply(userA, "check-only", []GuardedBatchChange{{ID: c, ExpectedVersion: "1"}}); err != nil || replay {
		t.Fatalf("check-only: %v %v", replay, err)
	}
	if name, rev := get(c); name != "once" || rev != "1" {
		t.Fatalf("check-only wrote: %s/%s", name, rev)
	}
	racing := make(chan error, 2)
	// Distinct reviewed operations need not share a fence row. Keep the
	// transaction callback but no common fence lock to exercise the row CAS.
	independent := policy
	independent.CheckTransaction = func(ctx context.Context, tx *gorm.DB, _ modelbase.AuthUser, _, _ string) error {
		sqlTx, ok := tx.Statement.ConnPool.(*sql.Tx)
		if !ok {
			return ErrGuardedBatchUnsupported
		}
		var one int
		if err := sqlTx.QueryRowContext(ctx, `SELECT 1`).Scan(&one); err != nil || one != 1 {
			return ErrGuardedBatchUnsupported
		}
		return nil
	}
	for i := 0; i < 2; i++ {
		op := fmt.Sprintf("race-%d", i)
		go func() {
			_, err := s.UpdateGuardedBatch(context.Background(), "GuardedBatchFixture", userA, op, "revision", []GuardedBatchChange{{ID: c, ExpectedVersion: "1", Patch: map[string]any{"name": op}}}, independent)
			racing <- err
		}()
	}
	err1, err2 := <-racing, <-racing
	if !((err1 == nil && errors.Is(err2, ErrStaleWrite)) || (err2 == nil && errors.Is(err1, ErrStaleWrite))) {
		t.Fatalf("racing versions: %v / %v", err1, err2)
	}
	tooMany := make([]GuardedBatchChange, MaxGuardedBatchRows+1)
	if _, err := apply(userA, "too-many", tooMany); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("limit: %v", err)
	}
	maxRows := make([]GuardedBatchChange, 0, MaxGuardedBatchRows)
	for i := 0; i < MaxGuardedBatchRows; i++ {
		id := uuid.New()
		if err := db.Exec(`INSERT INTO qa_guarded_batch_rows (id,organization_id,name,revision) VALUES (?,?,'before','0')`, id, orgA).Error; err != nil {
			t.Fatal(err)
		}
		maxRows = append(maxRows, GuardedBatchChange{ID: id, ExpectedVersion: "0", Patch: map[string]any{"name": "bulk"}})
	}
	beforeMaxEvents := bus.count(".updated")
	beforeMaxHooks := after.Load()
	if replay, err := apply(userA, "max-rows", maxRows); err != nil || replay {
		t.Fatalf("200 rows: %v %v", replay, err)
	}
	if bus.count(".updated") != beforeMaxEvents+MaxGuardedBatchRows || after.Load() != beforeMaxHooks+MaxGuardedBatchRows {
		t.Fatal("200-row batch missed canonical effects")
	}
	// No hidden service query may wait for a second connection while tx holds
	// the only connection. The context ensures a regression terminates.
	sqlDB.SetMaxOpenConns(1)
	oneCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	_, oneErr := s.UpdateGuardedBatch(oneCtx, "GuardedBatchFixture", userA, "pool-one", "revision", []GuardedBatchChange{{ID: a, ExpectedVersion: "1", Patch: map[string]any{"name": "pool-one"}}}, policy)
	cancel()
	sqlDB.SetMaxOpenConns(0)
	if oneErr != nil {
		t.Fatalf("single connection: %v", oneErr)
	}
	// An explicitly audited hook runs on the batch transaction. Its writes
	// roll back when it changes the reviewed patch.
	var safeCalls atomic.Int32
	hooks.RegisterBeforeUpdateTransactional("GuardedBatchFixture", func(ctx context.Context, hc HookContext, id string, input map[string]any) error {
		safeCalls.Add(1)
		if err := hc.DB.WithContext(ctx).Exec(`INSERT INTO qa_batch_hook_writes (id) VALUES (?)`, id).Error; err != nil {
			return err
		}
		if input["name"] == "hook-mutate" {
			input["name"] = "unexpected"
		}
		return nil
	})
	if _, err := apply(userA, "safe-hook", []GuardedBatchChange{{ID: a, ExpectedVersion: "2", Patch: map[string]any{"name": "guarded-safe"}}}); err != nil {
		t.Fatalf("transactional hook: %v", err)
	}
	if _, err := apply(userA, "mutating-hook", []GuardedBatchChange{{ID: a, ExpectedVersion: "3", Patch: map[string]any{"name": "hook-mutate"}}}); !errors.Is(err, ErrGuardedBatchMismatch) {
		t.Fatalf("mutating hook: %v", err)
	}
	var hookRows int64
	if err := db.Table("qa_batch_hook_writes").Count(&hookRows).Error; err != nil || hookRows != 1 {
		t.Fatalf("hook transaction: %d %v", hookRows, err)
	}
	if name, rev := get(a); name != "guarded-safe" || rev != "3" {
		t.Fatalf("mutating hook wrote: %s/%s", name, rev)
	}
	// OPS projects optional text as a non-pointer string, so SQL NULL and ''
	// both appear as the Go zero value. Compare the physical value under lock.
	nullRevision, emptyRevision := uuid.New(), uuid.New()
	if err := db.Exec(`INSERT INTO qa_guarded_batch_rows (id,organization_id,name,revision) VALUES (?,?,'before',NULL),(?,?,'before','')`, nullRevision, orgA, emptyRevision, orgA).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := s.UpdateGuardedBatch(context.Background(), "GuardedBatchFixture", userA, "null-text", "revision", []GuardedBatchChange{{ID: nullRevision, ExpectedVersionIsNull: true, Patch: map[string]any{"name": "nullable"}}}, policy); err != nil {
		t.Fatalf("SQL NULL as value string: %v", err)
	}
	if _, err := s.UpdateGuardedBatch(context.Background(), "GuardedBatchFixture", userA, "empty-not-null", "revision", []GuardedBatchChange{{ID: emptyRevision, ExpectedVersionIsNull: true, Patch: map[string]any{"name": "must-not-write"}}}, policy); !errors.Is(err, ErrStaleWrite) {
		t.Fatalf("empty string confused with SQL NULL: %v", err)
	}
	// No unknown before-hook can run inside this atomic API. Ordinary Update is unchanged.
	var before atomic.Int32
	hooks.RegisterBeforeUpdate("GuardedBatchFixture", func(context.Context, HookContext, string, map[string]any) error { before.Add(1); return nil })
	if _, err := apply(userA, "before-hook", []GuardedBatchChange{{ID: a, ExpectedVersion: "3", Patch: map[string]any{"name": "forbidden"}}}); !errors.Is(err, ErrGuardedBatchUnsupported) {
		t.Fatalf("before hook: %v", err)
	}
	if before.Load() != 0 {
		t.Fatal("unsafe before hook ran")
	}
	if _, err := s.Update(context.Background(), "GuardedBatchFixture", userA, a, map[string]any{"name": "ordinary"}); err != nil || before.Load() != 1 {
		t.Fatalf("ordinary update degraded: %v %d", err, before.Load())
	}
	ordinary := bus.last(".updated")
	if ordinary == nil || ordinary.Model != events[0].ce.Model || ordinary.Action != events[0].ce.Action || ordinary.ActorID != events[0].ce.ActorID || ordinary.Before["name"] != "guarded-safe" || ordinary.After["name"] != "ordinary" {
		t.Fatalf("ordinary event parity: %+v", ordinary)
	}
}
