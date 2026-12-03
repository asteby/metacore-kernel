package feeds

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"

	v3 "github.com/asteby/metacore-kernel/manifest/v3"
)

type countingSink struct{ calls atomic.Int32 }

func (*countingSink) Kind() string { return "inventory.stock_snapshot" }
func (*countingSink) Plan(context.Context, string, v3.FeedSpec, []SinkRow) (SinkPlan, error) {
	return SinkPlan{}, nil
}
func (s *countingSink) Apply(context.Context, string, string, v3.FeedSpec, SinkPlan) (SinkResult, error) {
	s.calls.Add(1)
	return SinkResult{}, nil
}

func TestReviewBindingAndConcurrentDecision(t *testing.T) {
	ctx := context.Background()
	store := NewMemoryRunStore()
	spec := v3.FeedSpec{Key: "stock", Sink: v3.FeedSink{Kind: "inventory.stock_snapshot"}}
	plan := &RunPlan{SinkPlan: SinkPlan{Summary: map[string]any{"value": "original"}}}
	var err error
	plan.SpecHash, err = hashJSON(spec)
	if err != nil {
		t.Fatal(err)
	}
	plan.PlanHash, err = hashJSON(plan)
	if err != nil {
		t.Fatal(err)
	}
	run := FeedRun{ID: "review", Org: "org", FeedKey: spec.Key, State: RunStateReview, Plan: plan}
	if err := store.Save(ctx, run); err != nil {
		t.Fatal(err)
	}
	// A caller cannot alter the stored plan by keeping a reference to it.
	plan.SinkPlan.Summary["value"] = "modified"
	sink := &countingSink{}
	runner := Runner{Store: store, Sinks: func(string) (Sink, bool) { return sink, true }}
	changed := spec
	changed.Sink.Reason = "different"
	if _, err := runner.Decide(ctx, "org", run.ID, changed, ReviewDecision{Approve: true, PlanHash: plan.PlanHash}); err == nil {
		t.Fatal("accepted changed spec")
	}
	if _, err := runner.Decide(ctx, "org", run.ID, spec, ReviewDecision{Approve: true, PlanHash: "wrong"}); err == nil {
		t.Fatal("accepted wrong plan")
	}
	var wg sync.WaitGroup
	var successes atomic.Int32
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := runner.Decide(ctx, "org", run.ID, spec, ReviewDecision{Approve: true, PlanHash: plan.PlanHash}); err == nil {
				successes.Add(1)
			}
		}()
	}
	wg.Wait()
	if successes.Load() != 1 || sink.calls.Load() != 1 {
		t.Fatalf("successes=%d applies=%d", successes.Load(), sink.calls.Load())
	}
}

func TestRunningExecutionBlocksApply(t *testing.T) {
	store := NewMemoryRunStore()
	if err := store.Save(context.Background(), FeedRun{ID: "orphan", Org: "org", FeedKey: "stock", State: RunStateRunning}); err != nil {
		t.Fatal(err)
	}
	runner := Runner{Store: store}
	if err := runner.checkUnresolved(context.Background(), "org", "stock"); err == nil {
		t.Fatal("unresolved run was ignored")
	}
	if err := runner.checkUnresolved(context.Background(), "other", "stock"); err != nil {
		t.Fatal(err)
	}
}
