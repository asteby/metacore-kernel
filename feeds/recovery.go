package feeds

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	v3 "github.com/asteby/metacore-kernel/manifest/v3"
)

// RecoverableSink is an explicit guarantee by a sink and its host adapter.
// Resume must safely complete an interrupted Apply using the same organization,
// run ID, actor, spec and plan, including partial commits and intervening
// domain writers. It must use durable idempotency receipts or equivalent atomic
// evidence, enforce the original preconditions, and fail closed on ambiguity.
// Returning success asserts that every intended effect is durably accounted for.
type RecoverableSink interface {
	Sink
	Resume(ctx context.Context, org, runID string, spec v3.FeedSpec, plan SinkPlan) (SinkResult, error)
}

// RecoveryJournal persists immutable intent independently of the mutable run
// ledger and stores a completed result after the sink returns successfully.
// Implementations must not overwrite a different intent for the same org/run.
type RecoveryJournal interface {
	Begin(context.Context, RecoveryIntent) error
	Get(context.Context, string, string) (RecoveryIntent, *SinkResult, error)
	Complete(context.Context, RecoveryIntent, SinkResult) error
}

// RecoveryIntent binds the saved plan and configuration to the original actor
// and organization. The journal is host-owned trusted storage.
type RecoveryIntent struct {
	Org            string          `json:"org"`
	RunID          string          `json:"run_id"`
	FeedKey        string          `json:"feed_key"`
	Actor          string          `json:"actor"`
	IdempotencyKey string          `json:"idempotency_key"`
	Fingerprint    string          `json:"fingerprint"`
	ProfileHash    string          `json:"profile_hash"`
	Spec           v3.FeedSpec     `json:"spec"`
	Plan           RunPlan         `json:"plan"`
	Decision       *ReviewDecision `json:"decision,omitempty"`
}

// RecoveryConfig is opt-in. Authorize must revalidate the original actor in the
// original organization and return a context bound to that trusted identity.
// It must reject revoked access, disabled addons, and untrusted actor claims.
type RecoveryConfig struct {
	Journal   RecoveryJournal
	Authorize func(context.Context, string, string) (context.Context, error)
	// AuthorizeIntent receives the immutable decision as well as identity, so
	// hosts can distinguish execute from review permissions. When set it takes
	// precedence over Authorize.
	AuthorizeIntent func(context.Context, RecoveryIntent) (context.Context, error)
	// ValidateIntent runs under the feed lock before the initial apply and
	// before recovery. Hosts use it to check their current locked configuration.
	ValidateIntent func(context.Context, RecoveryIntent) error
	// Timeout bounds lock acquisition and cooperative host/sink operations.
	// A sink must itself honor cancellation and bound its own transactions.
	Timeout time.Duration
	// ExecutionTimeout bounds a Run or Decide with recovery enabled, including
	// acquisition of the feed lock. Zero defaults to five minutes.
	ExecutionTimeout time.Duration
}

func (r *Runner) recoveryConfigured() bool {
	return r.Recovery != nil && r.Recovery.Journal != nil && (r.Recovery.AuthorizeIntent != nil || r.Recovery.Authorize != nil)
}

func (r *Runner) authorizeRecovery(ctx context.Context, intent RecoveryIntent) (context.Context, error) {
	if r.Recovery.AuthorizeIntent != nil {
		return r.Recovery.AuthorizeIntent(ctx, intent)
	}
	actor := intent.Actor
	if intent.Decision != nil {
		actor = intent.Decision.Actor
	}
	return r.Recovery.Authorize(ctx, intent.Org, actor)
}

func (r *Runner) recoveryContext(ctx context.Context) (context.Context, context.CancelFunc) {
	d := r.Recovery.Timeout
	if d <= 0 {
		d = 30 * time.Second
	}
	return context.WithTimeout(ctx, d)
}

func (r *Runner) executionContext(ctx context.Context) (context.Context, context.CancelFunc) {
	d := r.Recovery.ExecutionTimeout
	if d <= 0 {
		d = 5 * time.Minute
	}
	return context.WithTimeout(ctx, d)
}

func makeRecoveryIntent(run FeedRun, spec v3.FeedSpec) (RecoveryIntent, error) {
	if run.ID == "" || run.Org == "" || run.FeedKey == "" || strings.TrimSpace(run.Actor) == "" || run.Plan == nil || run.DryRun || run.FeedKey != spec.Key {
		return RecoveryIntent{}, errors.New("feeds: incomplete recovery identity or plan")
	}
	plan := *run.Plan
	planHash := plan.PlanHash
	plan.PlanHash = ""
	actual, err := hashJSON(plan)
	if err != nil {
		return RecoveryIntent{}, err
	}
	specHash, err := hashJSON(spec)
	if err != nil {
		return RecoveryIntent{}, err
	}
	if planHash == "" || actual != planHash || specHash != run.Plan.SpecHash || run.ProfileHash != run.Plan.ProfileHash || run.IdempotencyKey != IdempotencyKey(run.Org, run.FeedKey, run.Fingerprint, run.ProfileHash) {
		return RecoveryIntent{}, errors.New("feeds: recovery plan, configuration, or identity does not match")
	}
	if run.Decision != nil && (!run.Decision.Approve || run.Decision.PlanHash != planHash || strings.TrimSpace(run.Decision.Actor) == "") {
		return RecoveryIntent{}, errors.New("feeds: invalid recovery approval")
	}
	return RecoveryIntent{Org: run.Org, RunID: run.ID, FeedKey: run.FeedKey, Actor: run.Actor, IdempotencyKey: run.IdempotencyKey, Fingerprint: run.Fingerprint, ProfileHash: run.ProfileHash, Spec: spec, Plan: *run.Plan, Decision: run.Decision}, nil
}

func sameRecoveryIntent(a, b RecoveryIntent) bool {
	x, e1 := json.Marshal(a)
	y, e2 := json.Marshal(b)
	return e1 == nil && e2 == nil && string(x) == string(y)
}

func (r *Runner) prepareRecovery(ctx context.Context, run FeedRun, spec v3.FeedSpec, sink Sink) (context.Context, error) {
	if r.Recovery == nil {
		return ctx, nil
	}
	if !r.recoveryConfigured() {
		return nil, errors.New("feeds: recovery host unavailable")
	}
	if _, ok := sink.(RecoverableSink); !ok {
		return nil, errors.New("feeds: sink does not support safe recovery")
	}
	intent, err := makeRecoveryIntent(run, spec)
	if err != nil {
		return nil, err
	}
	if r.Recovery.ValidateIntent != nil {
		if err := r.Recovery.ValidateIntent(ctx, intent); err != nil {
			return nil, fmt.Errorf("feeds: recovery configuration denied: %w", err)
		}
	}
	authCtx, err := r.authorizeRecovery(ctx, intent)
	if err != nil {
		return nil, fmt.Errorf("feeds: recovery actor denied: %w", err)
	}
	if authCtx == nil {
		return nil, errors.New("feeds: recovery actor context unavailable")
	}
	if err := r.Recovery.Journal.Begin(authCtx, intent); err != nil {
		return nil, err
	}
	return authCtx, nil
}

func (r *Runner) completeRecovery(ctx context.Context, run FeedRun, spec v3.FeedSpec, result SinkResult) error {
	if r.Recovery == nil {
		return nil
	}
	intent, err := makeRecoveryIntent(run, spec)
	if err != nil {
		return err
	}
	return r.Recovery.Journal.Complete(ctx, intent, result)
}

// Reconcile recovers one unresolved execution under the same cross-process feed
// lock used by Run. Callers must authorize access to this feed and pass the
// current trusted spec; the original actor is reauthorized separately.
func (r *Runner) Reconcile(ctx context.Context, org, runID string, spec v3.FeedSpec) (FeedRun, error) {
	if r.Store == nil || !r.recoveryConfigured() || org == "" || runID == "" || spec.Key == "" {
		return FeedRun{}, errors.New("feeds: recovery host unavailable")
	}
	ctx, cancel := r.recoveryContext(ctx)
	defer cancel()
	release, err := r.Store.LockFeed(ctx, org, spec.Key)
	if err != nil {
		return FeedRun{}, err
	}
	defer release()
	return r.reconcileLocked(ctx, org, runID, spec)
}

func (r *Runner) reconcileLocked(ctx context.Context, org, runID string, spec v3.FeedSpec) (FeedRun, error) {
	run, err := r.Store.Get(ctx, org, runID)
	if err != nil {
		return FeedRun{}, err
	}
	if run.Org != org || run.ID != runID || run.FeedKey != spec.Key {
		return FeedRun{}, errors.New("feeds: recovery identity mismatch")
	}
	if run.State == RunStateApplied {
		return run, nil
	}
	if run.State != RunStateRunning || (run.Reversal != nil && run.Reversal.State == "running") {
		return FeedRun{}, errors.New("feeds: run is not recoverable")
	}
	intent, err := makeRecoveryIntent(run, spec)
	if err != nil {
		return run, err
	}
	saved, receipt, err := r.Recovery.Journal.Get(ctx, org, runID)
	if err != nil {
		return run, err
	}
	if !sameRecoveryIntent(intent, saved) {
		return run, errors.New("feeds: immutable recovery intent mismatch")
	}
	if r.Recovery.ValidateIntent != nil {
		if err := r.Recovery.ValidateIntent(ctx, intent); err != nil {
			return run, fmt.Errorf("feeds: recovery configuration denied: %w", err)
		}
	}
	authCtx, err := r.authorizeRecovery(ctx, intent)
	if err != nil {
		return run, fmt.Errorf("feeds: recovery actor denied: %w", err)
	}
	if authCtx == nil {
		return run, errors.New("feeds: recovery actor context unavailable")
	}
	sink, ok := r.lookupSink(spec.Sink.Kind)
	if !ok {
		return run, newErr(CodeSinkNotFound, "kind", spec.Sink.Kind)
	}
	resumable, ok := sink.(RecoverableSink)
	if !ok {
		return run, errors.New("feeds: sink does not support safe recovery")
	}
	if receipt == nil {
		result, err := resumable.Resume(authCtx, org, runID, spec, run.Plan.SinkPlan)
		if err != nil {
			return run, fmt.Errorf("feeds: reconciliation incomplete: %w", err)
		}
		if result.Failed != 0 {
			return run, errors.New("feeds: reconciliation returned failed effects")
		}
		if err := r.Recovery.Journal.Complete(authCtx, intent, result); err != nil {
			return run, err
		}
		receipt = &result
	}
	run.Result = receipt
	run.State = RunStateApplied
	run.FinishedAt = r.now()
	run.Error = ""
	run.ErrorCode = ""
	run.ErrorParams = nil
	if err := r.Store.Save(authCtx, run); err != nil {
		return run, fmt.Errorf("feeds: reconciliation receipt saved but ledger update failed: %w", err)
	}
	return run, nil
}

// reconcileUnresolvedLocked attempts at most one pass. Any mismatch, denial,
// incomplete sink, or storage failure is reported and remains fail-closed.
func (r *Runner) reconcileUnresolvedLocked(ctx context.Context, org string, spec v3.FeedSpec) error {
	runs, err := r.Store.List(ctx, org, spec.Key, 0)
	if err != nil {
		return err
	}
	for _, run := range runs {
		if run.Reversal != nil && run.Reversal.State == "running" {
			return fmt.Errorf("feeds: unresolved reversal %s", run.ID)
		}
		if run.State == RunStateRunning {
			if _, err := r.reconcileLocked(ctx, org, run.ID, spec); err != nil {
				return fmt.Errorf("feeds: unresolved execution %s: %w", run.ID, err)
			}
		}
	}
	return nil
}
