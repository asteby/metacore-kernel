package feeds

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"

	v3 "github.com/asteby/metacore-kernel/manifest/v3"
)

type reverseSink struct {
	countingSink
	calls atomic.Int32
	fail  atomic.Bool
}

type unsafeReverseSink struct {
	countingSink
	calls int
}

func (s *unsafeReverseSink) Reverse(context.Context, string, string, string) (SinkResult, error) {
	s.calls++
	return SinkResult{}, errors.New("unknown outcome")
}

func TestReverseUnknownRequiresReconciliation(t *testing.T) {
	ctx := context.Background()
	store := NewMemoryRunStore()
	sink := &unsafeReverseSink{}
	spec := v3.FeedSpec{Key: "stock", Sink: v3.FeedSink{Kind: sink.Kind()}}
	hash, _ := hashJSON(spec)
	if err := store.Save(ctx, FeedRun{ID: "one", Org: "org", FeedKey: spec.Key, State: RunStateApplied, Plan: &RunPlan{SpecHash: hash}}); err != nil {
		t.Fatal(err)
	}
	runner := Runner{Store: store, Sinks: func(string) (Sink, bool) { return sink, true }}
	if _, err := runner.Reverse(ctx, "org", "one", spec, "actor", "notes"); err == nil {
		t.Fatal("expected error")
	}
	if _, err := runner.Reverse(ctx, "org", "one", spec, "actor", "notes"); err == nil || sink.calls != 1 {
		t.Fatalf("unsafe retry: calls=%d err=%v", sink.calls, err)
	}
	if err := runner.checkUnresolved(ctx, "org", spec.Key); err == nil {
		t.Fatal("unresolved reversal did not block")
	}
}

func (s *reverseSink) ReverseIsIdempotent() bool { return true }
func (s *reverseSink) Reverse(context.Context, string, string, string) (SinkResult, error) {
	s.calls.Add(1)
	if s.fail.Swap(false) {
		return SinkResult{}, errors.New("unknown outcome")
	}
	return SinkResult{Applied: 2}, nil
}

func TestReverseRetryAndConcurrency(t *testing.T) {
	ctx := context.Background()
	store := NewMemoryRunStore()
	sink := &reverseSink{}
	spec := v3.FeedSpec{Key: "stock", Sink: v3.FeedSink{Kind: sink.Kind()}}
	hash, err := hashJSON(spec)
	if err != nil {
		t.Fatal(err)
	}
	run := FeedRun{ID: "one", Org: "org", FeedKey: spec.Key, State: RunStateApplied, Plan: &RunPlan{SpecHash: hash}}
	if err = store.Save(ctx, run); err != nil {
		t.Fatal(err)
	}
	runner := Runner{Store: store, Sinks: func(string) (Sink, bool) { return sink, true }}
	sink.fail.Store(true)
	if _, err = runner.Reverse(ctx, "org", "one", spec, "actor", "reason"); err == nil {
		t.Fatal("expected error")
	}
	saved, err := store.Get(ctx, "org", "one")
	if err != nil || saved.Reversal == nil || saved.Reversal.State != "running" {
		t.Fatalf("intent: %+v %v", saved.Reversal, err)
	}
	var wg sync.WaitGroup
	errs := make(chan error, 12)
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := runner.Reverse(ctx, "org", "one", spec, "other", "other")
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
	saved, err = store.Get(ctx, "org", "one")
	if err != nil || saved.Reversal.State != "completed" || saved.Reversal.Result.Applied != 2 || saved.Reversal.Notes != "reason" || sink.calls.Load() != 2 {
		t.Fatalf("reversal=%+v calls=%d err=%v", saved.Reversal, sink.calls.Load(), err)
	}
}
