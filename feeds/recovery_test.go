package feeds

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	v3 "github.com/asteby/metacore-kernel/manifest/v3"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

type recoveryTestSink struct {
	countingSink
	resumes atomic.Int32
}

func (s *recoveryTestSink) Resume(context.Context, string, string, v3.FeedSpec, SinkPlan) (SinkResult, error) {
	s.resumes.Add(1)
	return SinkResult{Applied: 1, RefIDs: []string{"receipt"}}, nil
}

func recoveryFixture(t *testing.T) (*Runner, *GormRecoveryJournal, *recoveryTestSink, FeedRun, v3.FeedSpec) {
	t.Helper()
	db, err := gorm.Open(sqlite.Open("file:"+t.Name()+"?mode=memory&cache=shared"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	sqlDB.SetMaxOpenConns(1)
	t.Cleanup(func() { sqlDB.Close() })
	journal := &GormRecoveryJournal{DB: db}
	if err := journal.Migrate(context.Background()); err != nil {
		t.Fatal(err)
	}
	spec := v3.FeedSpec{Key: "feed", Sink: v3.FeedSink{Kind: "inventory.stock_snapshot"}}
	plan := &RunPlan{ProfileHash: "profile", SinkPlan: SinkPlan{Summary: map[string]any{"cell": "original"}}}
	plan.SpecHash, _ = hashJSON(spec)
	plan.PlanHash, _ = hashJSON(plan)
	run := FeedRun{ID: "run", Org: "org", FeedKey: spec.Key, Actor: "actor", State: RunStateRunning, Fingerprint: "source", ProfileHash: "profile", Plan: plan}
	run.IdempotencyKey = IdempotencyKey(run.Org, run.FeedKey, run.Fingerprint, run.ProfileHash)
	store := NewMemoryRunStore()
	if err := store.Save(context.Background(), run); err != nil {
		t.Fatal(err)
	}
	intent, err := makeRecoveryIntent(run, spec)
	if err != nil {
		t.Fatal(err)
	}
	if err := journal.Begin(context.Background(), intent); err != nil {
		t.Fatal(err)
	}
	sink := &recoveryTestSink{}
	runner := &Runner{Store: store, Sinks: func(string) (Sink, bool) { return sink, true }, Recovery: &RecoveryConfig{Journal: journal, Authorize: func(ctx context.Context, org, actor string) (context.Context, error) {
		if org != "org" || actor != "actor" {
			return nil, errors.New("denied")
		}
		return ctx, nil
	}, Timeout: time.Second}}
	return runner, journal, sink, run, spec
}

func TestRecoveryBindingFailsClosed(t *testing.T) {
	runner, journal, sink, run, spec := recoveryFixture(t)
	ctx := context.Background()
	intent, err := makeRecoveryIntent(run, spec)
	if err != nil {
		t.Fatal(err)
	}
	changed := intent
	changed.Actor = "other"
	if err := journal.Begin(ctx, changed); err == nil {
		t.Fatal("overwrote immutable actor")
	}
	changedSpec := spec
	changedSpec.Sink.Reason = "changed"
	if _, err := runner.Reconcile(ctx, run.Org, run.ID, changedSpec); err == nil {
		t.Fatal("accepted changed configuration")
	}
	altered := run
	altered.Actor = "other"
	if err := runner.Store.Save(ctx, altered); err != nil {
		t.Fatal(err)
	}
	if _, err := runner.Reconcile(ctx, run.Org, run.ID, spec); err == nil {
		t.Fatal("accepted changed identity")
	}
	altered = run
	altered.Plan = &RunPlan{}
	*altered.Plan = *run.Plan
	altered.Plan.SinkPlan.Summary = map[string]any{"cell": "tampered"}
	if err := runner.Store.Save(ctx, altered); err != nil {
		t.Fatal(err)
	}
	if _, err := runner.Reconcile(ctx, run.Org, run.ID, spec); err == nil {
		t.Fatal("accepted changed plan")
	}
	if err := runner.Store.Save(ctx, run); err != nil {
		t.Fatal(err)
	}
	runner.Recovery.Authorize = func(context.Context, string, string) (context.Context, error) { return nil, errors.New("revoked") }
	if _, err := runner.Reconcile(ctx, run.Org, run.ID, spec); err == nil || !strings.Contains(err.Error(), "revoked") {
		t.Fatalf("authorization: %v", err)
	}
	if sink.resumes.Load() != 0 {
		t.Fatal("sink ran before validation")
	}
}

func TestRecoveryReceiptAndConcurrentCalls(t *testing.T) {
	runner, journal, sink, run, spec := recoveryFixture(t)
	ctx := context.Background()
	intent, err := makeRecoveryIntent(run, spec)
	if err != nil {
		t.Fatal(err)
	}
	result := SinkResult{Applied: 2, RefIDs: []string{"original"}}
	if err := journal.Complete(ctx, intent, result); err != nil {
		t.Fatal(err)
	}
	if err := journal.Complete(ctx, intent, SinkResult{Applied: 3}); err == nil {
		t.Fatal("overwrote immutable receipt")
	}
	var wg sync.WaitGroup
	errs := make(chan error, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			got, err := runner.Reconcile(ctx, run.Org, run.ID, spec)
			if err == nil && (got.Result == nil || got.Result.Applied != 2) {
				err = errors.New("wrong receipt")
			}
			errs <- err
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	if sink.resumes.Load() != 0 {
		t.Fatal("called sink despite existing receipt")
	}
}

func TestRecoveryResumeAndBoundedLock(t *testing.T) {
	runner, _, sink, run, spec := recoveryFixture(t)
	ctx := context.Background()
	release, err := runner.Store.LockFeed(ctx, run.Org, run.FeedKey)
	if err != nil {
		t.Fatal(err)
	}
	runner.Recovery.Timeout = 20 * time.Millisecond
	if _, err := runner.Reconcile(ctx, run.Org, run.ID, spec); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("lock was not bounded: %v", err)
	}
	release()
	got, err := runner.Reconcile(ctx, run.Org, run.ID, spec)
	if err != nil || got.State != RunStateApplied || got.Result == nil || got.Result.Applied != 1 {
		t.Fatalf("resume: %+v %v", got, err)
	}
	if sink.resumes.Load() != 1 {
		t.Fatal("sink was not resumed once")
	}
}
func TestRecoveryUsesApprovedExecutionActor(t *testing.T) {
	runner, journal, _, run, spec := recoveryFixture(t)
	ctx := context.Background()
	// The approval and execution identity are part of the immutable intent.
	run.ID = "reviewed"
	run.Decision = &ReviewDecision{Approve: true, PlanHash: run.Plan.PlanHash, Actor: "approver"}
	if err := runner.Store.Save(ctx, run); err != nil {
		t.Fatal(err)
	}
	intent, err := makeRecoveryIntent(run, spec)
	if err != nil {
		t.Fatal(err)
	}
	if err := journal.Begin(ctx, intent); err != nil {
		t.Fatal(err)
	}
	var actorSeen string
	runner.Recovery.Authorize = func(ctx context.Context, org, actor string) (context.Context, error) {
		actorSeen = actor
		return ctx, nil
	}
	if _, err := runner.Reconcile(ctx, run.Org, run.ID, spec); err != nil {
		t.Fatal(err)
	}
	if actorSeen != "approver" {
		t.Fatalf("used actor %q", actorSeen)
	}
}
func TestRecoveryRequiresDurableEvidenceAndSupportedSink(t *testing.T) {
	runner, _, sink, run, spec := recoveryFixture(t)
	ctx := context.Background()
	if _, err := runner.Reconcile(ctx, "other", run.ID, spec); err == nil {
		t.Fatal("cross-organization recovery succeeded")
	}
	missing := run
	missing.ID = "legacy"
	if err := runner.Store.Save(ctx, missing); err != nil {
		t.Fatal(err)
	}
	if _, err := runner.Reconcile(ctx, missing.Org, missing.ID, spec); err == nil {
		t.Fatal("recovered without immutable journal")
	}
	runner.Sinks = func(string) (Sink, bool) { return &countingSink{}, true }
	if _, err := runner.Reconcile(ctx, run.Org, run.ID, spec); err == nil {
		t.Fatal("resumed a sink without a recovery contract")
	}
	if sink.resumes.Load() != 0 {
		t.Fatal("unexpected resume")
	}
}
func TestApprovalChecksReplayAfterReconciliation(t *testing.T) {
	runner, _, sink, run, spec := recoveryFixture(t)
	ctx := context.Background()
	review := run
	review.ID = "review"
	review.State = RunStateReview
	if err := runner.Store.Save(ctx, review); err != nil {
		t.Fatal(err)
	}
	if _, err := runner.Decide(ctx, run.Org, review.ID, spec, ReviewDecision{Approve: true, PlanHash: review.Plan.PlanHash, Actor: "actor"}); err == nil {
		t.Fatal("approved already applied input after recovery")
	}
	original, err := runner.Store.Get(ctx, run.Org, run.ID)
	if err != nil || original.State != RunStateApplied {
		t.Fatalf("original not reconciled: %+v %v", original, err)
	}
	if sink.calls.Load() != 0 || sink.resumes.Load() != 1 {
		t.Fatalf("unexpected applications: %d %d", sink.calls.Load(), sink.resumes.Load())
	}
}
func TestRecoveryEnabledDecisionBoundsLockWait(t *testing.T) {
	runner, _, _, run, spec := recoveryFixture(t)
	ctx := context.Background()
	review := run
	review.ID = "waiting"
	review.State = RunStateReview
	if err := runner.Store.Save(ctx, review); err != nil {
		t.Fatal(err)
	}
	release, err := runner.Store.LockFeed(ctx, run.Org, run.FeedKey)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	runner.Recovery.ExecutionTimeout = 20 * time.Millisecond
	if _, err := runner.Decide(ctx, run.Org, review.ID, spec, ReviewDecision{}); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("unbounded decision lock: %v", err)
	}
}
func TestRecoveryAuthorizerReceivesDecisionIntent(t *testing.T) {
	runner, journal, _, run, spec := recoveryFixture(t)
	ctx := context.Background()
	run.ID = "intent-review"
	run.Decision = &ReviewDecision{Approve: true, PlanHash: run.Plan.PlanHash, Actor: "approver"}
	if err := runner.Store.Save(ctx, run); err != nil {
		t.Fatal(err)
	}
	intent, err := makeRecoveryIntent(run, spec)
	if err != nil {
		t.Fatal(err)
	}
	if err := journal.Begin(ctx, intent); err != nil {
		t.Fatal(err)
	}
	var got RecoveryIntent
	runner.Recovery.AuthorizeIntent = func(ctx context.Context, i RecoveryIntent) (context.Context, error) { got = i; return ctx, nil }
	if _, err := runner.Reconcile(ctx, run.Org, run.ID, spec); err != nil {
		t.Fatal(err)
	}
	if got.Decision == nil || got.Decision.Actor != "approver" || got.Actor != "actor" {
		t.Fatalf("wrong authorization intent: %+v", got)
	}
}
func TestRecoveryValidatesCurrentConfigurationUnderLock(t *testing.T) {
	runner, _, sink, run, spec := recoveryFixture(t)
	ctx := context.Background()
	runner.Recovery.ValidateIntent = func(context.Context, RecoveryIntent) error { return errors.New("configuration changed") }
	if _, err := runner.Reconcile(ctx, run.Org, run.ID, spec); err == nil || !strings.Contains(err.Error(), "configuration changed") {
		t.Fatalf("validation: %v", err)
	}
	if sink.resumes.Load() != 0 {
		t.Fatal("resumed after validation failed")
	}
}
