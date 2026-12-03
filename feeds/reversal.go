package feeds

import (
	"context"
	"errors"
	"fmt"
	"strings"

	v3 "github.com/asteby/metacore-kernel/manifest/v3"
)

// Reverse records an intent before invoking the sink and persists its result.
// An unknown outcome is retried only when the sink explicitly guarantees it.
func (r *Runner) Reverse(ctx context.Context, org, id string, spec v3.FeedSpec, actor, notes string) (FeedRun, error) {
	if r.Store == nil || strings.TrimSpace(org) == "" || strings.TrimSpace(id) == "" {
		return FeedRun{}, newErr(CodeRequestIncomplete)
	}
	run, err := r.Store.Get(ctx, org, id)
	if err != nil {
		return FeedRun{}, err
	}
	release, err := r.Store.LockFeed(ctx, org, run.FeedKey)
	if err != nil {
		return FeedRun{}, err
	}
	defer release()
	run, err = r.Store.Get(ctx, org, id)
	if err != nil {
		return FeedRun{}, err
	}
	if run.Reversal != nil && run.Reversal.State == "completed" {
		return run, nil
	}
	if run.State != RunStateApplied || run.DryRun || run.ReplayOf != "" || run.Plan == nil || run.FeedKey != spec.Key {
		return run, fmt.Errorf("feed run %s cannot be reversed", id)
	}
	hash, err := hashJSON(spec)
	if err != nil {
		return run, err
	}
	if hash != run.Plan.SpecHash {
		return run, newErr(CodeSpecInvalid, "key", spec.Key)
	}
	sink, ok := r.lookupSink(spec.Sink.Kind)
	if !ok {
		return run, newErr(CodeSinkNotFound, "kind", spec.Sink.Kind)
	}
	reverse, ok := sink.(ReversibleSink)
	if !ok {
		return run, fmt.Errorf("sink %s does not support reversal", spec.Sink.Kind)
	}
	runs, err := r.Store.List(ctx, org, run.FeedKey, 0)
	if err != nil {
		return run, err
	}
	for _, other := range runs {
		if other.ID != id && (other.State == RunStateRunning || (other.Reversal != nil && other.Reversal.State == "running")) {
			return run, fmt.Errorf("feed %s has unresolved execution %s", run.FeedKey, other.ID)
		}
	}
	if run.Reversal != nil {
		retryable, ok := sink.(RetryableReversibleSink)
		if !ok || !retryable.ReverseIsIdempotent() {
			return run, fmt.Errorf("reversal outcome unknown for %s; reconcile before retry", id)
		}
	} else {
		run.Reversal = &Reversal{State: "running", Actor: actor, Notes: notes, StartedAt: r.now()}
		if err := r.Store.Save(ctx, run); err != nil {
			return run, err
		}
	}
	result, err := reverse.Reverse(ctx, org, id, run.Reversal.Notes)
	if err != nil {
		run.Reversal.Error = err.Error()
		if saveErr := r.Store.Save(ctx, run); saveErr != nil {
			return run, errors.Join(err, saveErr)
		}
		return run, err
	}
	run.Reversal.State = "completed"
	run.Reversal.Error = ""
	run.Reversal.Result = &result
	run.Reversal.FinishedAt = r.now()
	if err := r.Store.Save(ctx, run); err != nil {
		return run, fmt.Errorf("reversal of %s succeeded but ledger update failed: %w", id, err)
	}
	return run, nil
}
