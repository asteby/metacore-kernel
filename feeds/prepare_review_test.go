package feeds

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"reflect"
	"strings"
	"testing"

	"github.com/asteby/metacore-kernel/dataload"
	v3 "github.com/asteby/metacore-kernel/manifest/v3"
)

type reviewSink struct {
	plans, applies int
	applied        SinkPlan
}

func (*reviewSink) Kind() string { return "inventory.stock_snapshot" }
func (s *reviewSink) Plan(_ context.Context, _ string, _ v3.FeedSpec, rows []SinkRow) (SinkPlan, error) {
	s.plans++
	plan := SinkPlan{Kind: s.Kind(), TotalRows: len(rows), ChangedRows: len(rows)}
	for _, row := range rows {
		plan.Changes = append(plan.Changes, SinkChange{Key: row.Key, Action: "update", New: row.Record["quantity"]})
	}
	return plan, nil
}
func (s *reviewSink) Apply(_ context.Context, _, _ string, _ v3.FeedSpec, plan SinkPlan) (SinkResult, error) {
	s.applies++
	s.applied = plan
	return SinkResult{Applied: len(plan.Changes)}, nil
}

func reviewFixture() (*Runner, *reviewSink, v3.FeedSpec, *string, RunOptions) {
	sink := &reviewSink{}
	profile := dataload.Profile{Name: "synthetic", Version: "1", Entity: "item", Key: []string{"sku"}, Fields: []dataload.Field{
		{Target: "sku", From: []string{"SKU"}, Required: true},
		{Target: "quantity", From: []string{"Quantity"}, Type: "number"},
	}}
	runner := &Runner{Store: NewMemoryRunStore(), Profiles: NewMapProfileResolver(profile), Sinks: func(string) (Sink, bool) { return sink, true }}
	spec := v3.FeedSpec{Key: "stock", Captor: v3.FeedCaptor{Kind: v3.FeedCaptorUpload, Format: "csv"}, Profile: v3.FeedProfile{Ref: "synthetic"}, Sink: v3.FeedSink{Kind: sink.Kind()}}
	body := "SKU,Quantity\nTEST-1,7\n"
	hash := sha256.Sum256([]byte(body))
	artifact := &Artifact{Name: "synthetic.csv", Fingerprint: hex.EncodeToString(hash[:]), Open: func() (io.ReadCloser, error) { return io.NopCloser(strings.NewReader(body)), nil }}
	return runner, sink, spec, &body, RunOptions{Actor: "actor-a", Artifact: artifact}
}

func TestPrepareReviewAppliesExactlySavedPlan(t *testing.T) {
	ctx := context.Background()
	runner, sink, spec, body, opts := reviewFixture()
	run, err := runner.PrepareReview(ctx, "org-a", spec, opts)
	if err != nil {
		t.Fatal(err)
	}
	if run.State != RunStateReview || run.DryRun || run.Plan == nil || !run.Plan.Guards.Passed || sink.applies != 0 || sink.plans != 1 {
		t.Fatalf("unexpected preparation: %+v, sink=%+v", run, sink)
	}
	if run.Fingerprint != opts.Artifact.Fingerprint || run.Plan.InputHash == "" || run.Plan.PlanHash == "" || run.Actor != opts.Actor {
		t.Fatalf("missing review binding: %+v", run)
	}
	if _, err := runner.Store.Get(ctx, "org-b", run.ID); err == nil {
		t.Fatal("cross-organization read succeeded")
	}
	if _, err := runner.Decide(ctx, "org-b", run.ID, spec, ReviewDecision{Approve: true, PlanHash: run.Plan.PlanHash}); err == nil {
		t.Fatal("cross-organization approval succeeded")
	}
	if _, err := runner.Decide(ctx, "org-a", run.ID, spec, ReviewDecision{Approve: true, PlanHash: "wrong"}); err == nil {
		t.Fatal("wrong hash approved")
	}
	changed := spec
	changed.Sink.Reason = "changed"
	if _, err := runner.Decide(ctx, "org-a", run.ID, changed, ReviewDecision{Approve: true, PlanHash: run.Plan.PlanHash}); err == nil {
		t.Fatal("changed spec approved")
	}
	if sink.applies != 0 {
		t.Fatal("invalid decision applied")
	}
	// Neither later source changes nor modification of the returned object can
	// alter the immutable saved plan used for approval.
	saved, err := runner.Store.Get(ctx, "org-a", run.ID)
	if err != nil {
		t.Fatal(err)
	}
	encoded, _ := json.Marshal(saved.Plan.SinkPlan)
	var expected SinkPlan
	if err := json.Unmarshal(encoded, &expected); err != nil {
		t.Fatal(err)
	}
	*body = "SKU,Quantity\nTEST-1,999\n"
	run.Plan.SinkPlan.Changes[0].New = 999
	approved, err := runner.Decide(ctx, "org-a", run.ID, spec, ReviewDecision{Approve: true, Actor: "reviewer", PlanHash: saved.Plan.PlanHash})
	if err != nil {
		t.Fatal(err)
	}
	if approved.State != RunStateApplied || sink.applies != 1 || sink.plans != 1 || !reflect.DeepEqual(sink.applied, expected) {
		t.Fatalf("applied plan differs: applied=%+v expected=%+v", sink.applied, expected)
	}
	if _, err := runner.Decide(ctx, "org-a", run.ID, spec, ReviewDecision{Approve: true, PlanHash: saved.Plan.PlanHash}); err == nil {
		t.Fatal("replayed approval")
	}
	if sink.applies != 1 {
		t.Fatal("replay wrote twice")
	}
}

func TestPrepareReviewFailsClosed(t *testing.T) {
	ctx := context.Background()
	t.Run("fingerprint and required input", func(t *testing.T) {
		r, s, spec, body, opts := reviewFixture()
		*body = "SKU,Quantity\nTEST-1,8\n"
		if _, err := r.PrepareReview(ctx, "org-a", spec, opts); err == nil {
			t.Fatal("changed artifact accepted")
		}
		if s.plans != 0 || s.applies != 0 {
			t.Fatal("mismatch reached sink")
		}
		runs, _ := r.Store.List(ctx, "org-a", spec.Key, 0)
		if len(runs) != 0 {
			t.Fatal("mismatch saved a run")
		}
		opts.Artifact = nil
		if _, err := r.PrepareReview(ctx, "org-a", spec, opts); err == nil {
			t.Fatal("missing artifact accepted")
		}
		_, _, _, _, opts = reviewFixture()
		opts.Actor = " "
		if _, err := r.PrepareReview(ctx, "org-a", spec, opts); err == nil {
			t.Fatal("missing actor accepted")
		}
	})
	t.Run("hard stop", func(t *testing.T) {
		r, s, spec, _, opts := reviewFixture()
		zero := 0.0
		spec.Guards = &v3.FeedGuards{MaxChangedPct: &zero, OnBreach: v3.FeedGuardStop}
		run, err := r.PrepareReview(ctx, "org-a", spec, opts)
		if err != nil || run.State != RunStateStopped || s.applies != 0 {
			t.Fatalf("stop: %+v %v", run, err)
		}
		if _, err := r.Decide(ctx, "org-a", run.ID, spec, ReviewDecision{Approve: true, PlanHash: run.Plan.PlanHash}); err == nil {
			t.Fatal("approved stopped run")
		}
	})
	t.Run("tampered saved plan", func(t *testing.T) {
		r, s, spec, _, opts := reviewFixture()
		run, err := r.PrepareReview(ctx, "org-a", spec, opts)
		if err != nil {
			t.Fatal(err)
		}
		savedHash := run.Plan.PlanHash
		run.Plan.SinkPlan.Changes[0].New = 999
		if err := r.Store.Save(ctx, run); err != nil {
			t.Fatal(err)
		}
		if _, err := r.Decide(ctx, "org-a", run.ID, spec, ReviewDecision{Approve: true, PlanHash: savedHash}); err == nil {
			t.Fatal("tampered plan approved")
		}
		if s.applies != 0 {
			t.Fatal("tampered plan applied")
		}
	})
	t.Run("unresolved never resumes", func(t *testing.T) {
		r, _, recoverySink, run, _ := recoveryFixture(t)
		_, _, spec, _, opts := reviewFixture()
		spec.Key = run.FeedKey
		if _, err := r.PrepareReview(ctx, run.Org, spec, opts); err == nil {
			t.Fatal("unresolved run accepted")
		}
		if recoverySink.resumes.Load() != 0 || recoverySink.calls.Load() != 0 {
			t.Fatal("prepare resumed a sink")
		}
	})
}
