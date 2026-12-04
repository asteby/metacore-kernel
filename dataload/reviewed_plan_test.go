package dataload

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
)

var errTestConflict = errors.New("target conflict")

type reviewedMemoryStore struct {
	mu       sync.Mutex
	data     map[string][]byte
	deny     func(AuthRequest) error
	requests []AuthRequest
}

// Deliberately broken scoping verifies that the envelope is checked as well.
type misScopedReviewedStore struct {
	*reviewedMemoryStore
	bytes []byte
}

func (s *misScopedReviewedStore) GetReviewed(context.Context, string, string, string) ([]byte, error) {
	return bytes.Clone(s.bytes), nil
}

func (s *reviewedMemoryStore) Authorize(_ context.Context, req AuthRequest) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.requests = append(s.requests, req)
	if s.deny != nil {
		return s.deny(req)
	}
	return nil
}

func newReviewedMemoryStore() *reviewedMemoryStore {
	return &reviewedMemoryStore{data: map[string][]byte{}}
}
func (s *reviewedMemoryStore) PutReviewed(_ context.Context, org, actor, id string, data []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	k := mk(org, actor, id)
	if _, ok := s.data[k]; ok {
		return errors.New("immutable")
	}
	s.data[k] = bytes.Clone(data)
	return nil
}
func (s *reviewedMemoryStore) GetReviewed(_ context.Context, org, actor, id string) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, ok := s.data[mk(org, actor, id)]
	if !ok {
		return nil, errors.New("not found")
	}
	return bytes.Clone(b), nil
}

type versionedTestRow struct {
	record  map[string]any
	version int
}
type conditionalTestTarget struct {
	mu          sync.Mutex
	rows        map[string]versionedTestRow
	receipts    map[string]string
	writes      int
	lookups     int
	lookupActor string
	applyActor  string
	loseReply   bool
}

func newConditionalTestTarget() *conditionalTestTarget {
	return &conditionalTestTarget{rows: map[string]versionedTestRow{}, receipts: map[string]string{}}
}
func cloneTestMap(in map[string]any) map[string]any {
	out := map[string]any{}
	for k, v := range in {
		out[k] = v
	}
	return out
}
func (t *conditionalTestTarget) put(org, entity, key string, record map[string]any) {
	t.mu.Lock()
	defer t.mu.Unlock()
	k := mk(org, entity, key)
	row := t.rows[k]
	row.version++
	row.record = cloneTestMap(record)
	t.rows[k] = row
}
func (t *conditionalTestTarget) LookupVersioned(_ context.Context, org, entity, actor string, keys, _ []string) (map[string]VersionedExisting, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.lookups++
	t.lookupActor = actor
	out := map[string]VersionedExisting{}
	for _, key := range keys {
		if row, ok := t.rows[mk(org, entity, key)]; ok {
			out[key] = VersionedExisting{Record: cloneTestMap(row.record), Version: []byte(strconv.Itoa(row.version))}
		}
	}
	return out, nil
}

func TestReviewedPlanAuthorizationBeforeLookupAndOnRetry(t *testing.T) {
	ctx := context.Background()
	store := newReviewedMemoryStore()
	target := newConditionalTestTarget()
	target.put("a", "item", "A", map[string]any{"sku": "A", "name": "old"})
	req := reviewedReq(t, "a", "sku,name\nA,new\n")
	store.deny = func(r AuthRequest) error {
		if r.Action == ActionReviewedPrepare && len(r.Keys) > 0 {
			return errors.New("denied")
		}
		return nil
	}
	if _, err := PrepareReviewedPlan(ctx, "actor", req, target, store, ReviewedPlanOptions{}); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("prepare denial: %v", err)
	}
	if target.lookups != 0 {
		t.Fatal("read target before row and field authorization")
	}
	last := store.requests[len(store.requests)-1]
	if last.Org != "a" || last.Entity != "item" || len(last.Keys) != 1 || len(last.Fields) != 2 || last.Fields[0] != "name" || last.Fields[1] != "sku" {
		t.Fatalf("authorization scope: %+v", last)
	}
	store.deny = nil
	plan, err := PrepareReviewedPlan(ctx, "actor", req, target, store, ReviewedPlanOptions{})
	if err != nil {
		t.Fatal(err)
	}
	store.deny = func(r AuthRequest) error {
		if r.Action == ActionReviewedRead || r.Action == ActionReviewedApply {
			return errors.New("revoked")
		}
		return nil
	}
	if _, err := ReadReviewedPlan(ctx, "a", "actor", plan.ID, store); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("read denial: %v", err)
	}
	if err := ApplyReviewedPlan(ctx, "a", "actor", plan.ID, target, store); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("apply denial: %v", err)
	}
	if target.writes != 0 {
		t.Fatal("wrote after permission revoked")
	}
	store.deny = func(r AuthRequest) error {
		if r.Action == ActionReviewedCreate {
			return errors.New("no create permission")
		}
		return nil
	}
	if _, err := PrepareReviewedPlan(ctx, "actor", req, target, store, ReviewedPlanOptions{AllowCreate: true}); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("create authorization: %v", err)
	}
}
func (t *conditionalTestTarget) ApplyConditional(_ context.Context, org, entity, actor, op string, changes []ConditionalChange) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.applyActor = actor
	b, err := json.Marshal(changes)
	if err != nil {
		return err
	}
	receipt := mk(org, op)
	if prior, ok := t.receipts[receipt]; ok {
		if prior != string(b) {
			return errTestConflict
		}
		return nil
	}
	if actor == "" {
		return errTestConflict
	}
	for _, change := range changes {
		if len(change.Diffs) != 0 {
			return errors.New("review diff leaked to writer")
		}
		row, exists := t.rows[mk(org, entity, change.Key)]
		if exists != change.Expected.Exists || (exists && string(change.Expected.Token) != strconv.Itoa(row.version)) {
			return errTestConflict
		}
	}
	for _, change := range changes {
		if change.Action == ActionUnchanged {
			continue
		}
		k := mk(org, entity, change.Key)
		row := t.rows[k]
		row.version++
		row.record = cloneTestMap(change.Record)
		t.rows[k] = row
		t.writes++
	}
	t.receipts[receipt] = string(b)
	if t.loseReply {
		t.loseReply = false
		return context.DeadlineExceeded
	}
	return nil
}

func reviewedTestProfile(t *testing.T) Profile {
	t.Helper()
	p, err := ParseProfile([]byte(`{"name":"test","version":"1","entity":"item","key":["sku"],"fields":[{"target":"sku","from":["sku"],"required":true},{"target":"name","from":["name"],"required":true}]}`))
	if err != nil {
		t.Fatal(err)
	}
	return p
}
func reviewedReq(t *testing.T, org, body string) PlanRequest {
	return PlanRequest{Org: org, Profile: reviewedTestProfile(t), Source: NewCSVSource("synthetic.csv", []byte(body))}
}

func TestReviewedPlanCASRecoveryAndIsolation(t *testing.T) {
	ctx := context.Background()
	store := newReviewedMemoryStore()
	target := newConditionalTestTarget()
	target.put("a", "item", "A", map[string]any{"sku": "A", "name": "old"})
	target.put("b", "item", "A", map[string]any{"sku": "A", "name": "other"})
	req := reviewedReq(t, "a", "sku,name\nA,new\n")
	first, err := PrepareReviewedPlan(ctx, "actor", req, target, store, ReviewedPlanOptions{})
	if err != nil {
		t.Fatal(err)
	}
	second, err := PrepareReviewedPlan(ctx, "actor", req, target, store, ReviewedPlanOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if first.ID == second.ID || first.Hash != second.Hash {
		t.Fatal("fingerprint must be deterministic and reference unique")
	}
	if len(first.Preview) != 1 || len(first.Preview[0].Diffs) == 0 {
		t.Fatal("review view omitted the planned diff")
	}
	view, _ := json.Marshal(first)
	if bytes.Contains(view, []byte(`"token"`)) {
		t.Fatal("target token exposed in review view")
	}
	if _, err := store.GetReviewed(ctx, "b", "actor", first.ID); err == nil {
		t.Fatal("another organization read a plan")
	}
	stored, err := store.GetReviewed(ctx, "a", "actor", first.ID)
	if err != nil {
		t.Fatal(err)
	}
	broken := &misScopedReviewedStore{reviewedMemoryStore: store, bytes: stored}
	if _, err := ReadReviewedPlan(ctx, "b", "actor", first.ID, broken); !errors.Is(err, ErrReviewedInvalid) {
		t.Fatalf("cross-organization envelope: %v", err)
	}
	if _, err := ReadReviewedPlan(ctx, "a", "other-actor", first.ID, broken); !errors.Is(err, ErrReviewedInvalid) {
		t.Fatalf("cross-actor envelope: %v", err)
	}
	if err := ApplyReviewedPlan(ctx, "a", "other-actor", first.ID, target, store); err == nil {
		t.Fatalf("actor: %v", err)
	}
	// Same content, different destination version: plan hash and CAS both change.
	target.put("a", "item", "A", map[string]any{"sku": "A", "name": "old"})
	third, err := PrepareReviewedPlan(ctx, "actor", req, target, store, ReviewedPlanOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if third.Hash == first.Hash {
		t.Fatal("target version omitted from plan hash")
	}
	if err := ApplyReviewedPlan(ctx, "a", "actor", first.ID, target, store); !errors.Is(err, errTestConflict) {
		t.Fatalf("stale plan: %v", err)
	}
	// Commit succeeds but response is lost: reloading the stored plan reuses the
	// operation ID and the durable receipt, without a second mutation.
	target.loseReply = true
	if err := ApplyReviewedPlan(ctx, "a", "actor", third.ID, target, store); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("lost response: %v", err)
	}
	resumed := struct{ *conditionalTestTarget }{target} // a new adapter over the same durable backing
	if err := ApplyReviewedPlan(ctx, "a", "actor", third.ID, resumed, store); err != nil {
		t.Fatal(err)
	}
	if target.writes != 1 || target.rows[mk("b", "item", "A")].record["name"] != "other" {
		t.Fatal("recovery duplicated a write or crossed organizations")
	}
	if target.lookupActor != "actor" || target.applyActor != "actor" {
		t.Fatal("actor not propagated to target")
	}
}

func TestReviewedPlanAtomicConflictAcrossRows(t *testing.T) {
	ctx := context.Background()
	store, target := newReviewedMemoryStore(), newConditionalTestTarget()
	target.put("a", "item", "A", map[string]any{"sku": "A", "name": "old-a"})
	target.put("a", "item", "B", map[string]any{"sku": "B", "name": "old-b"})
	plan, err := PrepareReviewedPlan(ctx, "actor", reviewedReq(t, "a", "sku,name\nA,new-a\nB,new-b\n"), target, store, ReviewedPlanOptions{})
	if err != nil {
		t.Fatal(err)
	}
	target.put("a", "item", "B", map[string]any{"sku": "B", "name": "concurrent"})
	if err := ApplyReviewedPlan(ctx, "a", "actor", plan.ID, target, store); !errors.Is(err, errTestConflict) {
		t.Fatalf("conflict: %v", err)
	}
	if target.writes != 0 || target.rows[mk("a", "item", "A")].record["name"] != "old-a" {
		t.Fatal("conflict partially applied batch")
	}
}

func TestReviewedPlanConcurrentDistinctPlansOnlyOneCommits(t *testing.T) {
	ctx := context.Background()
	store := newReviewedMemoryStore()
	target := newConditionalTestTarget()
	target.put("a", "item", "A", map[string]any{"sku": "A", "name": "old"})
	a, err := PrepareReviewedPlan(ctx, "actor", reviewedReq(t, "a", "sku,name\nA,first\n"), target, store, ReviewedPlanOptions{})
	if err != nil {
		t.Fatal(err)
	}
	b, err := PrepareReviewedPlan(ctx, "actor", reviewedReq(t, "a", "sku,name\nA,second\n"), target, store, ReviewedPlanOptions{})
	if err != nil {
		t.Fatal(err)
	}
	start := make(chan struct{})
	results := make(chan error, 2)
	for _, id := range []string{a.ID, b.ID} {
		go func(id string) { <-start; results <- ApplyReviewedPlan(ctx, "a", "actor", id, target, store) }(id)
	}
	close(start)
	first, second := <-results, <-results
	if !((first == nil && errors.Is(second, errTestConflict)) || (second == nil && errors.Is(first, errTestConflict))) {
		t.Fatalf("concurrent results: %v / %v", first, second)
	}
	if target.writes != 1 {
		t.Fatal("both concurrent plans wrote")
	}
}

func TestReviewedPlanUnchangedStillChecksVersion(t *testing.T) {
	ctx := context.Background()
	store := newReviewedMemoryStore()
	target := newConditionalTestTarget()
	target.put("a", "item", "A", map[string]any{"sku": "A", "name": "same"})
	req := reviewedReq(t, "a", "sku,name\nA,same\n")
	plan, err := PrepareReviewedPlan(ctx, "actor", req, target, store, ReviewedPlanOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if plan.Preview[0].Action != ActionUnchanged {
		t.Fatal("expected unchanged")
	}
	target.put("a", "item", "A", map[string]any{"sku": "A", "name": "same"})
	if err := ApplyReviewedPlan(ctx, "a", "actor", plan.ID, target, store); !errors.Is(err, errTestConflict) {
		t.Fatalf("stale unchanged: %v", err)
	}
	updated, err := PrepareReviewedPlan(ctx, "actor", req, target, store, ReviewedPlanOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if err := ApplyReviewedPlan(ctx, "a", "actor", updated.ID, target, store); err != nil {
		t.Fatal(err)
	}
	if err := ApplyReviewedPlan(ctx, "a", "actor", updated.ID, target, store); err != nil {
		t.Fatal(err)
	}
	if target.writes != 0 {
		t.Fatal("unchanged plan modified data")
	}
}

func TestReviewedPlanConcurrentRetriesAndTamper(t *testing.T) {
	ctx := context.Background()
	store := newReviewedMemoryStore()
	target := newConditionalTestTarget()
	target.put("a", "item", "A", map[string]any{"sku": "A", "name": "old"})
	s, err := PrepareReviewedPlan(ctx, "actor", reviewedReq(t, "a", "sku,name\nA,new\n"), target, store, ReviewedPlanOptions{})
	if err != nil {
		t.Fatal(err)
	}
	s.Preview[0].Record["name"] = "client-forgery"
	persisted, err := ReadReviewedPlan(ctx, "a", "actor", s.ID, store)
	if err != nil || persisted.Preview[0].Record["name"] != "new" {
		t.Fatal("client modified the persisted plan")
	}
	var wg sync.WaitGroup
	errs := make(chan error, 10)
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); errs <- ApplyReviewedPlan(ctx, "a", "actor", s.ID, target, store) }()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	if target.writes != 1 {
		t.Fatalf("duplicate writes: %d", target.writes)
	}
	if target.rows[mk("a", "item", "A")].record["name"] != "new" {
		t.Fatal("applied client-modified preview")
	}
	store.mu.Lock()
	data := store.data[mk("a", "actor", s.ID)]
	store.data[mk("a", "actor", s.ID)] = bytes.Replace(data, []byte(`"name":"new"`), []byte(`"name":"bad"`), 1)
	store.mu.Unlock()
	if err := ApplyReviewedPlan(ctx, "a", "actor", s.ID, target, store); !errors.Is(err, ErrReviewedInvalid) {
		t.Fatalf("tamper: %v", err)
	}
}

func TestReviewedPlanFailsClosedForUnsupportedInputs(t *testing.T) {
	ctx := context.Background()
	store := newReviewedMemoryStore()
	target := newConditionalTestTarget()
	missing := reviewedReq(t, "a", "sku,name\nA,new\n")
	if _, err := PrepareReviewedPlan(ctx, "actor", missing, target, store, ReviewedPlanOptions{}); !errors.Is(err, ErrReviewedUnsupported) {
		t.Fatalf("create default: %v", err)
	}
	plan, err := PrepareReviewedPlan(ctx, "actor", missing, target, store, ReviewedPlanOptions{AllowCreate: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := ApplyReviewedPlan(ctx, "a", "actor", plan.ID, target, store); err != nil {
		t.Fatal(err)
	}
	if _, err := PrepareReviewedPlan(ctx, "actor", reviewedReq(t, "a", "sku,name\nA,x\nA,y\n"), target, store, ReviewedPlanOptions{}); !errors.Is(err, ErrReviewedUnsupported) {
		t.Fatalf("duplicates: %v", err)
	}
	stream := missing
	stream.Source = NewCSVStreamSource("s", func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewBufferString("sku,name\nA,x\n")), nil })
	if _, err := PrepareReviewedPlan(ctx, "actor", stream, target, store, ReviewedPlanOptions{}); !errors.Is(err, ErrReviewedUnsupported) {
		t.Fatalf("stream: %v", err)
	}
	media := reviewedReq(t, "a", "sku,name,image\nA,x,https://example.com/x.png\n")
	media.Profile.Fields = append(media.Profile.Fields, Field{Target: "image", From: []string{"image"}, Media: true})
	if _, err := PrepareReviewedPlan(ctx, "actor", media, target, store, ReviewedPlanOptions{}); !errors.Is(err, ErrReviewedUnsupported) {
		t.Fatalf("media: %v", err)
	}
	var big bytes.Buffer
	big.WriteString("sku,name\n")
	for i := 0; i <= MaxReviewedRows; i++ {
		fmt.Fprintf(&big, "X%d,x\n", i)
	}
	if _, err := PrepareReviewedPlan(ctx, "actor", reviewedReq(t, "a", big.String()), target, store, ReviewedPlanOptions{AllowCreate: true}); !errors.Is(err, ErrReviewedInvalid) {
		t.Fatalf("limit: %v", err)
	}
}

type emptyVersionTarget struct{ *conditionalTestTarget }

func (t emptyVersionTarget) LookupVersioned(ctx context.Context, org, entity, actor string, keys, fields []string) (map[string]VersionedExisting, error) {
	rows, err := t.conditionalTestTarget.LookupVersioned(ctx, org, entity, actor, keys, fields)
	for k, v := range rows {
		v.Version = nil
		rows[k] = v
	}
	return rows, err
}

func TestReviewedPlanRejectsMissingTargetVersion(t *testing.T) {
	ctx := context.Background()
	store := newReviewedMemoryStore()
	target := newConditionalTestTarget()
	target.put("a", "item", "A", map[string]any{"sku": "A", "name": "old"})
	if _, err := PrepareReviewedPlan(ctx, "actor", reviewedReq(t, "a", "sku,name\nA,new\n"), emptyVersionTarget{target}, store, ReviewedPlanOptions{}); !errors.Is(err, ErrReviewedInvalid) {
		t.Fatalf("missing version: %v", err)
	}
}

func TestReviewedPlanRejectsUnauthorizedTargetProjection(t *testing.T) {
	ctx := context.Background()
	store := newReviewedMemoryStore()
	target := newConditionalTestTarget()
	target.put("a", "item", "A", map[string]any{"sku": "A", "name": "old", "private": "not requested"})
	if _, err := PrepareReviewedPlan(ctx, "actor", reviewedReq(t, "a", "sku,name\nA,new\n"), target, store, ReviewedPlanOptions{}); !errors.Is(err, ErrReviewedInvalid) {
		t.Fatalf("extra target field: %v", err)
	}
}

type reviewedLegacyTarget struct {
	*MemoryTarget
	required atomic.Bool
}

type reviewOnLookupTarget struct{ *reviewedLegacyTarget }

func (t *reviewOnLookupTarget) Lookup(ctx context.Context, org, entity string, keys []string) (map[string]Existing, error) {
	result, err := t.MemoryTarget.Lookup(ctx, org, entity, keys)
	t.required.Store(true)
	return result, err
}

func (t *reviewedLegacyTarget) RequiresReviewedPlan(entity string) bool {
	return entity == "item" && t.required.Load()
}

func TestReviewedOnlyBlocksLegacyStartReviewAndRecovery(t *testing.T) {
	ctx := context.Background()
	rig := newRig(t)
	target := &reviewedLegacyTarget{MemoryTarget: rig.target}
	target.required.Store(true)
	runner := leased(t, rig, "guard", target, -1)
	runner.Reviews = NewMemoryReviewStore()
	req := RunRequest{Org: "a", Actor: "actor", Profile: catalogProfile(), Source: NewRowsSource("synthetic", syntheticRows(1))}
	if _, err := runner.Start(ctx, req); !errors.Is(err, ErrReviewedRequired) {
		t.Fatalf("legacy start: %v", err)
	}
	if _, err := runner.ApplyApproved(ctx, "a", "actor", "item"); !errors.Is(err, ErrReviewedRequired) {
		t.Fatalf("legacy review: %v", err)
	}
	if _, err := runner.RecoverApplying(ctx, "a", "actor", "item", 0); !errors.Is(err, ErrReviewedRequired) {
		t.Fatalf("legacy review recovery: %v", err)
	}
	if _, _, err := runner.rebuild(ctx, Run{Org: "a"}, sameRequest(req)); !errors.Is(err, ErrReviewedRequired) || !errors.Is(err, ErrNotResumable) {
		t.Fatalf("legacy recovery: %v", err)
	}
	if target.Batches() != 0 {
		t.Fatal("legacy path wrote a batch")
	}
}

func TestReviewedOnlyRecheckedBeforeLegacyBatch(t *testing.T) {
	ctx := context.Background()
	rig := newRig(t)
	guard := &reviewedLegacyTarget{MemoryTarget: rig.target}
	target := &reviewOnLookupTarget{guard}
	runner := leased(t, rig, "change-during-plan", target, -1)
	req := RunRequest{Org: "a", Actor: "actor", Profile: catalogProfile(), Source: NewRowsSource("synthetic", syntheticRows(1))}
	run, err := runner.Start(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	finished, err := runner.Wait(ctx, "a", run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if finished.State != RunFailed || target.Batches() != 0 {
		t.Fatal("legacy batch ran after target required reviewed plans")
	}
}
