package dataload

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"slices"
	"time"
)

// The first multi-batch stage is intentionally bounded and memory-backed while
// preparing. No page is executable until the entire manifest is persisted.
const MaxReviewedBatchRows = 10000
const MaxReviewedManifestBytes = 64 << 20

// ReviewedBatchStore must atomically persist immutable manifest bytes. Claim
// grants an incrementing fence for an exclusive lease; expired owners cannot
// renew, checkpoint or release a newer claim. A target MUST lock and validate
// that same claim within its mutation/receipt transaction, holding the lock
// until commit. Merely checking the lease before calling the target is unsafe.
type ReviewedBatchStore interface {
	ReviewedPlanStore
	ClaimReviewed(ctx context.Context, org, actor, id, owner string) (int64, error)
	RenewReviewed(ctx context.Context, org, actor, id, owner string, fence int64) error
	CheckpointReviewed(ctx context.Context, org, actor, id, owner string, fence int64, ordinal int) error
	ReleaseReviewed(ctx context.Context, org, actor, id, owner string, fence int64) error
}

// FencedConditionalTarget implements atomic target CAS, canonical authorization
// parity, fence validation and durable operation receipt. Replaying identical
// operations must return their prior result without repeating side effects.
// The receipt and row mutation must share the transaction. Hosts must preserve
// canonical hooks, events and cache behavior, including documented post-commit
// limitations; callers must not use targets unable to meet these invariants.
type FencedConditionalTarget interface {
	ConditionalTarget
	ApplyFenced(ctx context.Context, org, entity, actor, planID, planHash, owner string, fence int64, ordinal int, operationID string, changes []ConditionalChange) error
}

type reviewedManifest struct {
	Version   string            `json:"version"`
	ID        string            `json:"id"`
	Org       string            `json:"org"`
	Actor     string            `json:"actor"`
	InputHash string            `json:"inputHash"`
	Rows      int               `json:"rows"`
	Pages     []json.RawMessage `json:"pages"`
}
type reviewedManifestEnvelope struct {
	Manifest reviewedManifest `json:"manifest"`
	Hash     string           `json:"hash"`
}
type ReviewedBatchSummary struct {
	ID      string
	Hash    string
	Rows    int
	Batches int
}
type ReviewedBatchResult struct {
	Completed int
	Total     int
	// OutcomeUnknown means a target or checkpoint call failed after it could
	// have committed. Resume must reconcile via the target's durable receipt.
	OutcomeUnknown bool
}

type stagedReviewed struct {
	Authorizer
	data map[string][]byte
}

func (s *stagedReviewed) AuthorizeReviewedSource(ctx context.Context, org, actor, entity string, keys, fields []string) error {
	a, ok := s.Authorizer.(ReviewedSourceAuthorizer)
	if !ok {
		return ErrUnauthorized
	}
	return a.AuthorizeReviewedSource(ctx, org, actor, entity, keys, fields)
}

func (s *stagedReviewed) PutReviewed(_ context.Context, org, actor, id string, data []byte) error {
	k := mk(org, actor, id)
	if _, ok := s.data[k]; ok {
		return ErrReviewedInvalid
	}
	s.data[k] = bytes.Clone(data)
	return nil
}
func (s *stagedReviewed) GetReviewed(_ context.Context, org, actor, id string) ([]byte, error) {
	b, ok := s.data[mk(org, actor, id)]
	if !ok {
		return nil, ErrReviewedInvalid
	}
	return bytes.Clone(b), nil
}
func manifestHash(m reviewedManifest) (string, error) {
	b, err := json.Marshal(m)
	if err != nil || len(b) > MaxReviewedManifestBytes {
		return "", ErrReviewedInvalid
	}
	h := sha256.New()
	_, _ = h.Write([]byte("dataload-reviewed-manifest/v1\x00"))
	_, _ = h.Write(b)
	return hex.EncodeToString(h.Sum(nil)), nil
}
func randomReviewedID() (string, error) {
	var id [16]byte
	if _, err := rand.Read(id[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(id[:]), nil
}

// PrepareReviewedBatches captures all pages before persisting the immutable
// manifest. Duplicate identities across pages, invalid rows, media and streams
// fail the entire preparation. No target writes occur during preparation.
func PrepareReviewedBatches(ctx context.Context, actor string, req PlanRequest, target ConditionalTarget, store ReviewedBatchStore, opt ReviewedPlanOptions) (ReviewedBatchSummary, error) {
	opt.PreviewFields = append([]string(nil), opt.PreviewFields...)
	var zero ReviewedBatchSummary
	if store == nil || target == nil || req.Source == nil || req.Org == "" || actor == "" {
		return zero, ErrReviewedInvalid
	}
	if _, ok := req.Source.(StreamSource); ok {
		return zero, ErrReviewedUnsupported
	}
	profile, err := req.Profile.Resolve(req.Overrides)
	if err != nil {
		return zero, err
	}
	if err = reviewedAuthorize(ctx, store, req.Org, actor, ActionReviewedPrepare, profile.Entity, nil, nil); err != nil {
		return zero, err
	}
	if err = validatePreviewFields(opt.PreviewFields); err != nil {
		return zero, err
	}
	if err = authorizeReviewedSource(ctx, store, req.Org, actor, profile.Entity, nil, opt.PreviewFields); err != nil {
		return zero, err
	}
	rows, err := req.Source.Rows(ctx)
	if err != nil {
		return zero, err
	}
	if len(rows) == 0 || len(rows) > MaxReviewedBatchRows || len(rows) > profile.maxRows() {
		return zero, ErrReviewedInvalid
	}
	cloned := make([]map[string]any, len(rows))
	for i, row := range rows {
		if row == nil {
			return zero, ErrReviewedInvalid
		}
		v, e := cloneReviewedInput(row, 0)
		if e != nil {
			return zero, e
		}
		cloned[i] = v.(map[string]any)
	}
	b, err := json.Marshal(cloned)
	if err != nil || len(b) > MaxReviewedManifestBytes {
		return zero, ErrReviewedInvalid
	}
	sum := sha256.Sum256(b)
	id, err := randomReviewedID()
	if err != nil {
		return zero, err
	}
	m := reviewedManifest{Version: "1", ID: id, Org: req.Org, Actor: actor, InputHash: hex.EncodeToString(sum[:]), Rows: len(rows)}
	stage := &stagedReviewed{Authorizer: store, data: map[string][]byte{}}
	seen := map[string]bool{}
	for start := 0; start < len(cloned); start += MaxReviewedRows {
		end := start + MaxReviewedRows
		if end > len(cloned) {
			end = len(cloned)
		}
		pageReq := req
		pageReq.Source = NewRowsSource(req.Source.Name(), cloned[start:end])
		page, e := PrepareReviewedPlan(ctx, actor, pageReq, target, stage, opt)
		if e != nil {
			return zero, e
		}
		for _, row := range page.Preview {
			if seen[row.Key] {
				return zero, ErrReviewedInvalid
			}
			seen[row.Key] = true
		}
		raw, e := stage.GetReviewed(ctx, req.Org, actor, page.ID)
		if e != nil {
			return zero, e
		}
		m.Pages = append(m.Pages, raw)
	}
	hash, err := manifestHash(m)
	if err != nil {
		return zero, err
	}
	b, err = json.Marshal(reviewedManifestEnvelope{Manifest: m, Hash: hash})
	if err != nil || len(b) > MaxReviewedManifestBytes {
		return zero, ErrReviewedInvalid
	}
	if err = store.PutReviewed(ctx, req.Org, actor, id, b); err != nil {
		return zero, err
	}
	return ReviewedBatchSummary{ID: id, Hash: hash, Rows: m.Rows, Batches: len(m.Pages)}, nil
}

func loadReviewedManifest(ctx context.Context, org, actor, id string, store ReviewedBatchStore) (reviewedManifestEnvelope, *stagedReviewed, []reviewedEnvelope, error) {
	var empty reviewedManifestEnvelope
	if store == nil || org == "" || actor == "" || len(id) != 32 {
		return empty, nil, nil, ErrReviewedInvalid
	}
	if b, err := hex.DecodeString(id); err != nil || len(b) != 16 {
		return empty, nil, nil, ErrReviewedInvalid
	}
	b, err := store.GetReviewed(ctx, org, actor, id)
	if err != nil {
		return empty, nil, nil, err
	}
	if len(b) == 0 || len(b) > MaxReviewedManifestBytes {
		return empty, nil, nil, ErrReviewedInvalid
	}
	var env reviewedManifestEnvelope
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if dec.Decode(&env) != nil {
		return empty, nil, nil, ErrReviewedInvalid
	}
	var extra any
	if dec.Decode(&extra) != io.EOF {
		return empty, nil, nil, ErrReviewedInvalid
	}
	m := env.Manifest
	if m.Version != "1" || m.ID != id || m.Org != org || m.Actor != actor || len(m.InputHash) != 64 || m.Rows < 1 || m.Rows > MaxReviewedBatchRows || len(m.Pages) != (m.Rows+MaxReviewedRows-1)/MaxReviewedRows {
		return empty, nil, nil, ErrReviewedInvalid
	}
	h, err := manifestHash(m)
	if err != nil || h != env.Hash {
		return empty, nil, nil, ErrReviewedInvalid
	}
	stage := &stagedReviewed{Authorizer: store, data: map[string][]byte{}}
	pages := make([]reviewedEnvelope, 0, len(m.Pages))
	seen := map[string]bool{}
	total := 0
	var first reviewedPayload
	for i, raw := range m.Pages {
		var peek reviewedEnvelope
		if json.Unmarshal(raw, &peek) != nil {
			return empty, nil, nil, ErrReviewedInvalid
		}
		if err := stage.PutReviewed(ctx, org, actor, peek.Payload.ID, raw); err != nil {
			return empty, nil, nil, err
		}
		page, err := loadReviewedPlan(ctx, org, actor, peek.Payload.ID, stage)
		if err != nil {
			return empty, nil, nil, err
		}
		p := page.Payload
		if i == 0 {
			first = p
		} else if p.Entity != first.Entity || p.ProfileHash != first.ProfileHash || p.ExtractHash != first.ExtractHash || p.AllowCreate != first.AllowCreate || p.Source != first.Source || !slices.Equal(p.PreviewFields, first.PreviewFields) {
			return empty, nil, nil, ErrReviewedInvalid
		}
		if i < len(m.Pages)-1 && len(p.Changes) != MaxReviewedRows {
			return empty, nil, nil, ErrReviewedInvalid
		}
		for _, c := range p.Changes {
			if seen[c.Key] {
				return empty, nil, nil, ErrReviewedInvalid
			}
			seen[c.Key] = true
			total++
		}
		pages = append(pages, page)
	}
	if total != m.Rows {
		return empty, nil, nil, ErrReviewedInvalid
	}
	return env, stage, pages, nil
}

// ReadReviewedBatch returns one authorized page of the frozen review, without
// exposing target tokens. A client never supplies a page or precondition to run.
func ReadReviewedBatch(ctx context.Context, org, actor, id string, ordinal int, store ReviewedBatchStore) (ReviewedBatchSummary, ReviewedPlanSummary, error) {
	env, stage, pages, err := loadReviewedManifest(ctx, org, actor, id, store)
	if err != nil {
		return ReviewedBatchSummary{}, ReviewedPlanSummary{}, err
	}
	if ordinal < 0 || ordinal >= len(pages) {
		return ReviewedBatchSummary{}, ReviewedPlanSummary{}, ErrReviewedInvalid
	}
	page, err := ReadReviewedPlan(ctx, org, actor, pages[ordinal].Payload.ID, stage)
	if err != nil {
		return ReviewedBatchSummary{}, ReviewedPlanSummary{}, err
	}
	return ReviewedBatchSummary{ID: id, Hash: env.Hash, Rows: env.Manifest.Rows, Batches: len(pages)}, page, nil
}

// ReadReviewedBatches returns all authorized pages of the frozen manifest.
// It verifies the entire manifest once, excludes target tokens, and never
// performs a new target lookup. Values in the returned pages are untrusted
// copies and must not be accepted back as authority for an application.
func ReadReviewedBatches(ctx context.Context, org, actor, id string, store ReviewedBatchStore) (ReviewedBatchSummary, []ReviewedPlanSummary, error) {
	env, stage, pages, err := loadReviewedManifest(ctx, org, actor, id, store)
	if err != nil {
		return ReviewedBatchSummary{}, nil, err
	}
	out := make([]ReviewedPlanSummary, 0, len(pages))
	for _, page := range pages {
		view, err := ReadReviewedPlan(ctx, org, actor, page.Payload.ID, stage)
		if err != nil {
			return ReviewedBatchSummary{}, nil, err
		}
		out = append(out, view)
	}
	return ReviewedBatchSummary{ID: id, Hash: env.Hash, Rows: env.Manifest.Rows, Batches: len(pages)}, out, nil
}

type fencedPageTarget struct {
	FencedConditionalTarget
	planID, planHash, owner string
	fence                   int64
	ordinal                 int
}

func (t fencedPageTarget) ApplyConditional(ctx context.Context, org, entity, actor, op string, changes []ConditionalChange) error {
	return t.ApplyFenced(ctx, org, entity, actor, t.planID, t.planHash, t.owner, t.fence, t.ordinal, op, changes)
}

// ApplyReviewedBatches reloads and verifies every page before the first write.
// It replays every page on retry; only target receipts establish a commit. A
// failure leaves prior committed pages intact and reports explicit progress.
func ApplyReviewedBatches(ctx context.Context, org, actor, id string, target FencedConditionalTarget, store ReviewedBatchStore) (ReviewedBatchResult, error) {
	var result ReviewedBatchResult
	if target == nil {
		return result, ErrReviewedInvalid
	}
	env, stage, pages, err := loadReviewedManifest(ctx, org, actor, id, store)
	if err != nil {
		return result, err
	}
	result.Total = len(pages)
	// Authorize the entire manifest before acquiring the lease or writing.
	for _, page := range pages {
		if _, err = ReadReviewedPlan(ctx, org, actor, page.Payload.ID, stage); err != nil {
			return result, err
		}
		var keys []string
		var records []map[string]any
		for _, c := range page.Payload.Changes {
			keys = append(keys, c.Key)
			records = append(records, c.Record)
		}
		if err = reviewedAuthorize(ctx, store, org, actor, ActionReviewedApply, page.Payload.Entity, keys, reviewedFields(records)); err != nil {
			return result, err
		}
		if page.Payload.AllowCreate {
			if err = reviewedAuthorize(ctx, store, org, actor, ActionReviewedCreate, page.Payload.Entity, keys, reviewedFields(records)); err != nil {
				return result, err
			}
		}
	}
	owner, err := randomReviewedID()
	if err != nil {
		return result, err
	}
	fence, err := store.ClaimReviewed(ctx, org, actor, id, owner)
	if err != nil {
		return result, err
	}
	defer func() {
		releaseCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		_ = store.ReleaseReviewed(releaseCtx, org, actor, id, owner, fence)
	}()
	for i, page := range pages {
		if err = store.RenewReviewed(ctx, org, actor, id, owner, fence); err != nil {
			return result, err
		}
		wrapped := fencedPageTarget{FencedConditionalTarget: target, planID: id, planHash: env.Hash, owner: owner, fence: fence, ordinal: i}
		if err = ApplyReviewedPlan(ctx, org, actor, page.Payload.ID, wrapped, stage); err != nil {
			result.OutcomeUnknown = true
			return result, err
		}
		if err = store.CheckpointReviewed(ctx, org, actor, id, owner, fence, i); err != nil {
			result.OutcomeUnknown = true
			return result, err
		}
		result.Completed++
	}
	return result, nil
}

var ErrReviewedLease = newErr(CodeLeaseLost)
