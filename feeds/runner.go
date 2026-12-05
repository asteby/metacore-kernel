package feeds

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/asteby/metacore-kernel/dataload"
	"github.com/asteby/metacore-kernel/feeds/decode"
	"github.com/asteby/metacore-kernel/importer"
	v3 "github.com/asteby/metacore-kernel/manifest/v3"
)

// Runner executes declarative feeds end-to-end:
// Fetch -> decode -> dataload plan (dry-run) -> Sink.Plan -> evaluate guards ->
// (apply | review | stop) -> RunStore ledger.
type Runner struct {
	// Recovery enables explicit, bounded reconciliation for opted-in sinks.
	Recovery *RecoveryConfig
	Store    RunStore
	Profiles ProfileResolver
	// Captors overrides LookupCaptor when non-nil (useful in tests / scoped hosts).
	Captors func(kind string) (Captor, bool)
	// Sinks overrides LookupSink when non-nil.
	Sinks func(kind string) (Sink, bool)
	// Now overrides time.Now when non-nil.
	Now func() time.Time
	// MaxArtifactBytes bounds memory used when reading an artifact. Zero uses 25 MiB.
	MaxArtifactBytes int64
}

func (r *Runner) now() time.Time {
	if r.Now != nil {
		return r.Now()
	}
	return time.Now().UTC()
}

func (r *Runner) lookupCaptor(kind string) (Captor, bool) {
	if r.Captors != nil {
		return r.Captors(kind)
	}
	return LookupCaptor(kind)
}

func (r *Runner) lookupSink(kind string) (Sink, bool) {
	if r.Sinks != nil {
		return r.Sinks(kind)
	}
	return LookupSink(kind)
}

// IdempotencyKey computes the deterministic idempotency key for a feed run:
// sha256(org | feedKey | artifactFingerprint | effectiveProfileHash).
func IdempotencyKey(org, feedKey, fingerprint, profileHash string) string {
	h := sha256.New()
	h.Write([]byte(org))
	h.Write([]byte{0})
	h.Write([]byte(feedKey))
	h.Write([]byte{0})
	h.Write([]byte(fingerprint))
	h.Write([]byte{0})
	h.Write([]byte(profileHash))
	return hex.EncodeToString(h.Sum(nil))
}

// DryRun executes the full fetch -> decode -> dataload plan -> sink plan ->
// guards pipeline without writing to the Sink.
func (r *Runner) DryRun(ctx context.Context, org string, spec v3.FeedSpec, opts RunOptions) (FeedRun, error) {
	opts.DryRun = true
	return r.Run(ctx, org, spec, opts)
}

// PrepareReview plans a caller-supplied frozen artifact without applying or
// reconciling any sink effects. Artifact.Fingerprint must be the lowercase
// SHA-256 of its bytes. The host must authenticate/authorize the actor and
// retain the artifact and reviewed plan according to its own policy. A stop
// guard remains stopped; already applied artifacts remain idempotent.
// Sink.Plan must itself be read-only. Only the run ledger is written.
func (r *Runner) PrepareReview(ctx context.Context, org string, spec v3.FeedSpec, opts RunOptions) (FeedRun, error) {
	if opts.Artifact == nil || strings.TrimSpace(opts.Actor) == "" || opts.DryRun || opts.Force {
		return FeedRun{}, newErr(CodeRequestIncomplete)
	}
	decoded, err := hex.DecodeString(opts.Artifact.Fingerprint)
	if err != nil || len(decoded) != sha256.Size || opts.Artifact.Fingerprint != strings.ToLower(opts.Artifact.Fingerprint) {
		return FeedRun{}, newErr(CodeRequestIncomplete)
	}
	return r.run(ctx, org, spec, opts, true)
}

// Run executes a feed according to spec and opts.
func (r *Runner) Run(ctx context.Context, org string, spec v3.FeedSpec, opts RunOptions) (FeedRun, error) {
	return r.run(ctx, org, spec, opts, false)
}

func (r *Runner) run(ctx context.Context, org string, spec v3.FeedSpec, opts RunOptions, prepareReview bool) (FeedRun, error) {
	if r.Recovery != nil {
		var cancel context.CancelFunc
		ctx, cancel = r.executionContext(ctx)
		defer cancel()
	}
	if strings.TrimSpace(org) == "" || strings.TrimSpace(spec.Key) == "" || r.Store == nil {
		return FeedRun{}, newErr(CodeRequestIncomplete)
	}
	if err := v3.ValidateFeedSpec(spec); err != nil {
		return FeedRun{}, wrapErr(err, CodeSpecInvalid, "key", spec.Key)
	}
	release, err := r.Store.LockFeed(ctx, org, spec.Key)
	if err != nil {
		return FeedRun{}, err
	}
	defer release()
	if !opts.DryRun {
		if prepareReview {
			// Preparation must not resume an earlier sink operation implicitly.
			if err := r.checkUnresolved(ctx, org, spec.Key); err != nil {
				return FeedRun{}, err
			}
		} else if r.recoveryConfigured() {
			recoveryCtx, cancel := r.recoveryContext(ctx)
			err := r.reconcileUnresolvedLocked(recoveryCtx, org, spec)
			cancel()
			if err != nil {
				return FeedRun{}, err
			}
		} else if err := r.checkUnresolved(ctx, org, spec.Key); err != nil {
			return FeedRun{}, err
		}
	}

	sink, ok := r.lookupSink(spec.Sink.Kind)
	if !ok {
		return FeedRun{}, newErr(CodeSinkNotFound, "kind", spec.Sink.Kind)
	}

	if r.Profiles == nil {
		return FeedRun{}, newErr(CodeProfileNotFound, "ref", spec.Profile.Ref)
	}
	baseProf, err := r.Profiles.ResolveProfile(ctx, org, spec.Profile.Ref)
	if err != nil {
		return FeedRun{}, err
	}
	ov, err := DecodeOverrides(spec.Profile.Overrides)
	if err != nil {
		return FeedRun{}, err
	}
	effProf, err := baseProf.Resolve(ov)
	if err != nil {
		return FeedRun{}, wrapErr(err, CodeOverridesInvalid)
	}

	// 1. Fetch artifact (or use direct upload override).
	var art Artifact
	if opts.Artifact != nil {
		art = *opts.Artifact
	} else {
		capImpl, ok := r.lookupCaptor(spec.Captor.Kind)
		if !ok {
			return FeedRun{}, newErr(CodeCaptorNotFound, "kind", spec.Captor.Kind)
		}
		art, err = capImpl.Fetch(ctx, org, spec)
		if err != nil {
			return FeedRun{}, wrapErr(err, CodeCaptorFetchFailed, "kind", spec.Captor.Kind)
		}
	}
	if art.Open == nil {
		return FeedRun{}, newErr(CodeArtifactEmpty, "name", art.Name)
	}

	// Read artifact bytes once to compute SHA-256 fingerprint if absent and
	// pass cleanly to decode.
	rc, err := art.Open()
	if err != nil {
		return FeedRun{}, wrapErr(err, CodeArtifactEmpty, "name", art.Name)
	}
	maxBytes := r.MaxArtifactBytes
	if maxBytes <= 0 {
		maxBytes = 25 << 20
	}
	body, readErr := io.ReadAll(io.LimitReader(rc, maxBytes+1))
	_ = rc.Close()
	if readErr != nil {
		return FeedRun{}, wrapErr(readErr, CodeArtifactEmpty, "name", art.Name)
	}
	if int64(len(body)) > maxBytes {
		return FeedRun{}, fmt.Errorf("feed artifact exceeds %d bytes", maxBytes)
	}
	if len(body) == 0 {
		return FeedRun{}, newErr(CodeArtifactEmpty, "name", art.Name)
	}
	// Idempotency must identify the actual bytes, not unverified metadata.
	sum := sha256.Sum256(body)
	art.Fingerprint = hex.EncodeToString(sum[:])
	if prepareReview && art.Fingerprint != opts.Artifact.Fingerprint {
		return FeedRun{}, fmt.Errorf("feeds: frozen artifact fingerprint mismatch")
	}
	if art.Size == 0 {
		art.Size = int64(len(body))
	}

	now := r.now()
	if art.ReceivedAt.IsZero() {
		art.ReceivedAt = now
	}

	profileHash := effProf.Hash()
	idemKey := IdempotencyKey(org, spec.Key, art.Fingerprint, profileHash)

	run := FeedRun{
		ID:             newRunID(),
		Org:            org,
		FeedKey:        spec.Key,
		Actor:          opts.Actor,
		State:          RunStateRunning,
		DryRun:         opts.DryRun,
		IdempotencyKey: idemKey,
		Fingerprint:    art.Fingerprint,
		ProfileHash:    profileHash,
		ArtifactName:   art.Name,
		ArtifactAt:     art.ReceivedAt,
		CreatedAt:      now,
		StartedAt:      now,
	}

	// 2. Idempotency check (same org + feed + fingerprint + profileHash).
	if !opts.DryRun {
		if prev, found, err := r.Store.FindAppliedByKey(ctx, org, idemKey); err != nil {
			return FeedRun{}, err
		} else if found {
			run.State = RunStateSkipped
			run.ReplayOf = prev.ID
			run.FinishedAt = r.now()
			if err := r.Store.Save(ctx, run); err != nil {
				return FeedRun{}, err
			}
			return run, nil
		}

		// 3. Reject stale artifact older than the latest applied artifact.
		if latest, found, err := r.Store.LatestApplied(ctx, org, spec.Key); err != nil {
			return FeedRun{}, err
		} else if !opts.Force && found && !latest.ArtifactAt.IsZero() && art.ReceivedAt.Before(latest.ArtifactAt) {
			staleErr := newErr(
				CodeArtifactStale,
				"name", art.Name,
				"received_at", art.ReceivedAt.UTC().Format(time.RFC3339),
				"latest_at", latest.ArtifactAt.UTC().Format(time.RFC3339),
			)
			run.State = RunStateFailed
			run.setError(staleErr)
			run.FinishedAt = r.now()
			if err := r.Store.Save(ctx, run); err != nil {
				return run, errors.Join(staleErr, err)
			}
			return run, staleErr
		}
	}

	// 4. Decode CSV / XLSX / Numbers.
	format := art.Format
	if format == "" {
		format = spec.Captor.Format
	}
	decoded, err := decode.Decode(art.Name, format, bytes.NewReader(body))
	if err != nil {
		var feedErr *Error
		if errors.Is(err, decode.ErrNumbersUnsupported) {
			feedErr = wrapErr(err, CodeNumbersUnsupported)
		} else {
			feedErr = wrapErr(err, CodeDecodeFailed, "name", art.Name)
		}
		run.State = RunStateFailed
		run.setError(feedErr)
		run.FinishedAt = r.now()
		if err := r.Store.Save(ctx, run); err != nil {
			return run, errors.Join(feedErr, err)
		}
		return run, feedErr
	}

	// 5. Run dataload.BuildPlan (dry-run) for normalization, cleaning,
	// number_mixed / value mapping, validation, and duplicate detection.
	dlPlan, err := dataload.BuildPlan(ctx, dataload.PlanRequest{
		Org:     org,
		Profile: effProf,
		Source:  dataload.NewRowsSource(art.Name, decoded.Rows),
		Target:  dataload.NewMemoryTarget(),
	})
	if err != nil {
		feedErr := wrapErr(err, CodePlanFailed, "name", art.Name)
		run.State = RunStateFailed
		run.setError(feedErr)
		run.FinishedAt = r.now()
		if err := r.Store.Save(ctx, run); err != nil {
			return run, errors.Join(feedErr, err)
		}
		return run, feedErr
	}

	var (
		sinkRows      []SinkRow
		allIssues     []importer.RowIssue
		validRows     int
		invalidRows   int
		duplicateRows int
		errorCellRows int
	)
	for _, rp := range dlPlan.Rows {
		if len(rp.Issues) > 0 {
			errorCellRows++
			allIssues = append(allIssues, rp.Issues...)
		}
		switch rp.Action {
		case dataload.ActionInvalid:
			invalidRows++
		case dataload.ActionDuplicate:
			duplicateRows++
		default:
			validRows++
			sinkRows = append(sinkRows, SinkRow{
				Row:    rp.Row,
				Key:    rp.Key,
				Record: rp.Record,
				Issues: rp.Issues,
			})
		}
	}

	// 6. Sink dry-run plan.
	sinkPlan, err := sink.Plan(ctx, org, spec, sinkRows)
	if err != nil {
		feedErr := wrapErr(err, CodeSinkPlanFailed, "kind", spec.Sink.Kind)
		run.State = RunStateFailed
		run.setError(feedErr)
		run.FinishedAt = r.now()
		if err := r.Store.Save(ctx, run); err != nil {
			return run, errors.Join(feedErr, err)
		}
		return run, feedErr
	}

	// 7. Evaluate guards.
	totalRows := len(dlPlan.Rows)
	metrics := ComputeMetrics(totalRows, sinkPlan.ChangedRows, len(sinkPlan.UnknownSKUs), errorCellRows)
	guardRes := EvaluateGuards(spec.Guards, metrics)

	run.Plan = &RunPlan{
		Profile:        effProf.Name,
		ProfileVersion: effProf.Version,
		ProfileHash:    profileHash,
		OverridesHash:  ov.Hash(),
		InputHash:      dlPlan.InputHash,
		Headers:        decoded.Headers,
		RowCount:       totalRows,
		ValidRows:      validRows,
		InvalidRows:    invalidRows,
		DuplicateRows:  duplicateRows,
		Issues:         allIssues,
		SinkPlan:       sinkPlan,
		Guards:         guardRes,
	}
	run.Plan.SpecHash, err = hashJSON(spec)
	if err != nil {
		return FeedRun{}, err
	}
	run.Plan.PlanHash, err = hashJSON(run.Plan)
	if err != nil {
		return FeedRun{}, err
	}

	if opts.DryRun {
		run.State = RunStateDryRun
		run.FinishedAt = r.now()
		if err := r.Store.Save(ctx, run); err != nil {
			return FeedRun{}, err
		}
		return run, nil
	}
	if prepareReview {
		// An explicit stop is a hard guard, not an approval override.
		if !guardRes.Passed && guardRes.Action == v3.FeedGuardStop {
			run.State = RunStateStopped
		} else {
			run.State = RunStateReview
		}
		run.FinishedAt = r.now()
		if err := r.Store.Save(ctx, run); err != nil {
			return FeedRun{}, err
		}
		return run, nil
	}

	// 8. Act on guard result.
	if !guardRes.Passed {
		switch guardRes.Action {
		case v3.FeedGuardStop:
			run.State = RunStateStopped
			run.FinishedAt = r.now()
			if err := r.Store.Save(ctx, run); err != nil {
				return FeedRun{}, err
			}
			return run, nil
		case v3.FeedGuardReview:
			run.State = RunStateReview
			run.FinishedAt = r.now()
			if err := r.Store.Save(ctx, run); err != nil {
				return FeedRun{}, err
			}
			return run, nil
		case v3.FeedGuardApply:
			// Explicitly configured to apply despite breaches.
		default:
			run.State = RunStateReview
			run.FinishedAt = r.now()
			if err := r.Store.Save(ctx, run); err != nil {
				return FeedRun{}, err
			}
			return run, nil
		}
	}

	// Bind the immutable intent before recording the run and before side effects.
	applyCtx, err := r.prepareRecovery(ctx, run, spec, sink)
	if err != nil {
		return FeedRun{}, err
	}
	// Record intent before the side effect. A leftover running record requires
	// reconciliation by the host before another execution is allowed.
	if err := r.Store.Save(ctx, run); err != nil {
		return FeedRun{}, err
	}
	// 9. Apply sink plan.
	sinkRes, err := sink.Apply(applyCtx, org, run.ID, spec, sinkPlan)
	if err != nil {
		feedErr := wrapErr(err, CodeSinkApplyFailed, "kind", spec.Sink.Kind)
		// Apply may have partially succeeded; require reconciliation.
		run.State = RunStateRunning
		run.setError(feedErr)
		run.FinishedAt = r.now()
		if err := r.Store.Save(ctx, run); err != nil {
			return run, errors.Join(feedErr, err)
		}
		return run, feedErr
	}

	if r.Recovery != nil {
		if sinkRes.Failed != 0 {
			return run, errors.New("feeds: sink reported incomplete effects; reconcile before retry")
		}
		if err := r.completeRecovery(applyCtx, run, spec, sinkRes); err != nil {
			return run, fmt.Errorf("feeds: sink applied but recovery receipt failed: %w", err)
		}
	}
	run.Result = &sinkRes
	run.State = RunStateApplied
	run.FinishedAt = r.now()
	if err := r.Store.Save(ctx, run); err != nil {
		return run, fmt.Errorf("sink applied for run %s but ledger update failed; reconcile before retry: %w", run.ID, err)
	}
	return run, nil
}

// Decide approves or rejects a FeedRun currently in RunStateReview.
// Approving applies the saved SinkPlan; rejecting transitions to RunStateRejected.
func (r *Runner) Decide(ctx context.Context, org, runID string, spec v3.FeedSpec, decision ReviewDecision) (FeedRun, error) {
	if r.Recovery != nil {
		var cancel context.CancelFunc
		ctx, cancel = r.executionContext(ctx)
		defer cancel()
	}
	if strings.TrimSpace(org) == "" || strings.TrimSpace(runID) == "" || r.Store == nil {
		return FeedRun{}, newErr(CodeRequestIncomplete)
	}
	run, err := r.Store.Get(ctx, org, runID)
	if err != nil {
		return FeedRun{}, err
	}
	release, err := r.Store.LockFeed(ctx, org, run.FeedKey)
	if err != nil {
		return FeedRun{}, err
	}
	defer release()
	run, err = r.Store.Get(ctx, org, runID)
	if err != nil {
		return FeedRun{}, err
	}
	if run.State != RunStateReview {
		return FeedRun{}, newErr(CodeRunNotInReview, "id", runID, "state", string(run.State))
	}
	if run.FeedKey != spec.Key || run.Plan == nil {
		return FeedRun{}, newErr(CodeSpecInvalid, "key", spec.Key)
	}
	if decision.DecidedAt.IsZero() {
		decision.DecidedAt = r.now()
	}
	dec := decision
	run.Decision = &dec

	if !decision.Approve {
		run.State = RunStateRejected
		run.FinishedAt = r.now()
		if err := r.Store.Save(ctx, run); err != nil {
			return FeedRun{}, err
		}
		return run, nil
	}

	// A review may remain open while a newer artifact is applied. Do not let
	// an old review silently overwrite it, or apply an already-applied input.
	if _, found, err := r.Store.FindAppliedByKey(ctx, org, run.IdempotencyKey); err != nil {
		return FeedRun{}, err
	} else if found {
		return FeedRun{}, newErr(CodeSpecInvalid, "key", spec.Key)
	}
	if latest, found, err := r.Store.LatestApplied(ctx, org, run.FeedKey); err != nil {
		return FeedRun{}, err
	} else if found && !latest.ArtifactAt.IsZero() && run.ArtifactAt.Before(latest.ArtifactAt) {
		return FeedRun{}, newErr(CodeArtifactStale, "name", run.ArtifactName, "received_at", run.ArtifactAt.UTC().Format(time.RFC3339), "latest_at", latest.ArtifactAt.UTC().Format(time.RFC3339))
	}

	specHash, err := hashJSON(spec)
	if err != nil {
		return FeedRun{}, err
	}
	planCopy := *run.Plan
	savedHash := planCopy.PlanHash
	planCopy.PlanHash = ""
	computedHash, err := hashJSON(&planCopy)
	if err != nil {
		return FeedRun{}, err
	}
	if savedHash == "" || decision.PlanHash != savedHash || computedHash != savedHash || specHash != run.Plan.SpecHash {
		return FeedRun{}, newErr(CodeSpecInvalid, "key", spec.Key)
	}
	if r.recoveryConfigured() {
		recoveryCtx, cancel := r.recoveryContext(ctx)
		err := r.reconcileUnresolvedLocked(recoveryCtx, org, spec)
		cancel()
		if err != nil {
			return FeedRun{}, err
		}
	} else if err := r.checkUnresolved(ctx, org, run.FeedKey); err != nil {
		return FeedRun{}, err
	}
	if r.Recovery != nil {
		// A review may remain open while a newer artifact is applied. Do not let
		// an old review silently overwrite it, or apply an already-applied input.
		if _, found, err := r.Store.FindAppliedByKey(ctx, org, run.IdempotencyKey); err != nil {
			return FeedRun{}, err
		} else if found {
			return FeedRun{}, newErr(CodeSpecInvalid, "key", spec.Key)
		}
		if latest, found, err := r.Store.LatestApplied(ctx, org, run.FeedKey); err != nil {
			return FeedRun{}, err
		} else if found && !latest.ArtifactAt.IsZero() && run.ArtifactAt.Before(latest.ArtifactAt) {
			return FeedRun{}, newErr(CodeArtifactStale, "name", run.ArtifactName, "received_at", run.ArtifactAt.UTC().Format(time.RFC3339), "latest_at", latest.ArtifactAt.UTC().Format(time.RFC3339))
		}
	}

	sink, ok := r.lookupSink(spec.Sink.Kind)
	if !ok {
		return FeedRun{}, newErr(CodeSinkNotFound, "kind", spec.Sink.Kind)
	}
	var sinkPlan SinkPlan
	if run.Plan != nil {
		sinkPlan = run.Plan.SinkPlan
	}
	run.State = RunStateRunning
	run.FinishedAt = time.Time{}
	applyCtx, err := r.prepareRecovery(ctx, run, spec, sink)
	if err != nil {
		return FeedRun{}, err
	}
	if err := r.Store.Save(ctx, run); err != nil {
		return FeedRun{}, err
	}
	res, err := sink.Apply(applyCtx, org, run.ID, spec, sinkPlan)
	if err != nil {
		feedErr := wrapErr(err, CodeSinkApplyFailed, "kind", spec.Sink.Kind)
		// Apply may have partially succeeded; require reconciliation.
		run.State = RunStateRunning
		run.setError(feedErr)
		run.FinishedAt = r.now()
		if err := r.Store.Save(ctx, run); err != nil {
			return run, errors.Join(feedErr, err)
		}
		return run, feedErr
	}
	if r.Recovery != nil {
		if res.Failed != 0 {
			return run, errors.New("feeds: sink reported incomplete effects; reconcile before retry")
		}
		if err := r.completeRecovery(applyCtx, run, spec, res); err != nil {
			return run, fmt.Errorf("feeds: sink applied but recovery receipt failed: %w", err)
		}
	}
	run.Result = &res
	run.State = RunStateApplied
	run.FinishedAt = r.now()
	if err := r.Store.Save(ctx, run); err != nil {
		return run, fmt.Errorf("sink applied for run %s but ledger update failed; reconcile before retry: %w", run.ID, err)
	}
	return run, nil
}

func (run *FeedRun) setError(err *Error) {
	if err == nil {
		return
	}
	run.Error = err.Error()
	run.ErrorCode = err.Code
	run.ErrorParams = err.Params
}

func newRunID() string {
	var b [12]byte
	_, _ = rand.Read(b[:])
	return "frun_" + hex.EncodeToString(b[:])
}

func hashJSON(value any) (string, error) {
	b, err := json.Marshal(value)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:]), nil
}

func (r *Runner) checkUnresolved(ctx context.Context, org, feedKey string) error {
	runs, err := r.Store.List(ctx, org, feedKey, 0)
	if err != nil {
		return err
	}
	for _, run := range runs {
		if run.State == RunStateRunning || (run.Reversal != nil && run.Reversal.State == "running") {
			return fmt.Errorf("feed %s has unresolved running execution %s", feedKey, run.ID)
		}
	}
	return nil
}
