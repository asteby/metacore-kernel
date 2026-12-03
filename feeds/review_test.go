package feeds

import (
	"context"
	"errors"
	"testing"
	"time"

	v3 "github.com/asteby/metacore-kernel/manifest/v3"
)

func TestDecideRejectsWrongFeedAndStaleReview(t *testing.T) {
	ctx := context.Background()
	store := NewMemoryRunStore()
	t0 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	run := FeedRun{ID: "review", Org: "org", FeedKey: "stock", State: RunStateReview, IdempotencyKey: "old", ArtifactAt: t0, Plan: &RunPlan{}}
	if err := store.Save(ctx, run); err != nil {
		t.Fatal(err)
	}
	runner := Runner{Store: store}
	if _, err := runner.Decide(ctx, "org", run.ID, v3.FeedSpec{Key: "other"}, ReviewDecision{Approve: true}); ErrorCode(err) != CodeSpecInvalid {
		t.Fatalf("wrong feed: %v", err)
	}
	if err := store.Save(ctx, FeedRun{ID: "new", Org: "org", FeedKey: "stock", State: RunStateApplied, ArtifactAt: t0.Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	if _, err := runner.Decide(ctx, "org", run.ID, v3.FeedSpec{Key: "stock"}, ReviewDecision{Approve: true}); !errors.Is(err, ErrArtifactStale) {
		t.Fatalf("stale review: %v", err)
	}
	stored, err := store.Get(ctx, "org", run.ID)
	if err != nil || stored.State != RunStateReview {
		t.Fatalf("review changed: %+v, %v", stored, err)
	}
}
