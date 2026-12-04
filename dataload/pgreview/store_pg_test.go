package pgreview_test

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/asteby/metacore-kernel/dataload"
	"github.com/asteby/metacore-kernel/dataload/pgreview"
	_ "github.com/jackc/pgx/v5/stdlib"
)

var conflict = errors.New("synthetic CAS conflict")

type sourceTestAuth struct{}

func (sourceTestAuth) Authorize(context.Context, dataload.AuthRequest) error { return nil }
func (sourceTestAuth) AuthorizeReviewedSource(context.Context, string, string, string, []string, []string) error {
	return nil
}

func testDB(t *testing.T) *sql.DB {
	t.Helper()
	raw := os.Getenv("DATALOAD_REVIEWED_TEST_PG_DSN")
	if raw == "" {
		t.Skip("set DATALOAD_REVIEWED_TEST_PG_DSN to a disposable codex_reviewed_batches_test database")
	}
	u, err := url.Parse(raw)
	if err != nil || strings.TrimPrefix(u.Path, "/") != "codex_reviewed_batches_test" {
		t.Fatal("test requires database named codex_reviewed_batches_test")
	}
	base, err := sql.Open("pgx", raw)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = base.Close() })
	schema := fmt.Sprintf("reviewed_%d", time.Now().UnixNano())
	if _, err := base.Exec(`CREATE SCHEMA ` + schema); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = base.Exec(`DROP SCHEMA ` + schema + ` CASCADE`) })
	q := u.Query()
	q.Set("search_path", schema)
	u.RawQuery = q.Encode()
	db, err := sql.Open("pgx", u.String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	for _, stmt := range []string{pgreview.Schema, `CREATE TABLE synthetic_rows (org text NOT NULL, sku text NOT NULL, name text NOT NULL, price numeric NOT NULL, metadata text NOT NULL, version bigint NOT NULL, PRIMARY KEY(org,sku))`, `CREATE TABLE synthetic_receipts (org text NOT NULL, op text NOT NULL, payload bytea NOT NULL, PRIMARY KEY(org,op))`} {
		if _, err := db.Exec(stmt); err != nil {
			t.Fatal(err)
		}
	}
	return db
}

type target struct {
	db       *sql.DB
	loseOnce atomic.Bool
	calls    atomic.Int64
}

type failCheckpointStore struct {
	*pgreview.Store
	once atomic.Bool
}

func (s *failCheckpointStore) CheckpointReviewed(ctx context.Context, org, actor, id, owner string, fence int64, ordinal int) error {
	if s.once.CompareAndSwap(true, false) {
		return context.DeadlineExceeded
	}
	return s.Store.CheckpointReviewed(ctx, org, actor, id, owner, fence, ordinal)
}

func (t *target) LookupVersioned(ctx context.Context, org, entity, actor string, keys, fields []string) (map[string]dataload.VersionedExisting, error) {
	rows, err := t.db.QueryContext(ctx, `SELECT sku,name,version FROM synthetic_rows WHERE org=$1 AND sku=ANY($2)`, org, keys)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]dataload.VersionedExisting{}
	for rows.Next() {
		var sku, name string
		var v int64
		if err := rows.Scan(&sku, &name, &v); err != nil {
			return nil, err
		}
		out[sku] = dataload.VersionedExisting{Record: map[string]any{"sku": sku, "name": name}, Version: []byte(strconv.FormatInt(v, 10))}
	}
	return out, rows.Err()
}
func (*target) ApplyConditional(context.Context, string, string, string, string, []dataload.ConditionalChange) error {
	return errors.New("unfenced call")
}
func (t *target) ApplyFenced(ctx context.Context, org, entity, actor, planID, planHash, owner string, fence int64, ordinal int, op string, changes []dataload.ConditionalChange) error {
	t.calls.Add(1)
	tx, err := t.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = pgreview.VerifyFenceTx(ctx, tx, org, actor, planID, owner, fence); err != nil {
		return err
	}
	raw, err := json.Marshal(struct {
		Entity, Actor, Plan, Hash string
		Ordinal                   int
		Changes                   []dataload.ConditionalChange
	}{entity, actor, planID, planHash, ordinal, changes})
	if err != nil {
		return err
	}
	digest := sha256.Sum256(raw)
	var old []byte
	err = tx.QueryRowContext(ctx, `SELECT payload FROM synthetic_receipts WHERE org=$1 AND op=$2`, org, op).Scan(&old)
	if err == nil {
		if string(old) != string(digest[:]) {
			return conflict
		}
		return tx.Commit()
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	type entry struct {
		SKU     string `json:"sku"`
		Name    string `json:"name"`
		Version int64  `json:"version"`
	}
	entries := make([]entry, 0, len(changes))
	for _, c := range changes {
		if len(c.PreviewSource) != 0 {
			return errors.New("preview leaked to target")
		}
		if c.Action != dataload.ActionUpdate || !c.Expected.Exists {
			return conflict
		}
		v, e := strconv.ParseInt(string(c.Expected.Token), 10, 64)
		if e != nil {
			return e
		}
		name, ok := c.Record["name"].(string)
		if !ok {
			return conflict
		}
		entries = append(entries, entry{SKU: c.Key, Name: name, Version: v})
	}
	b, _ := json.Marshal(entries)
	r, err := tx.ExecContext(ctx, `UPDATE synthetic_rows r SET name=x.name,version=r.version+1 FROM jsonb_to_recordset($2::jsonb) AS x(sku text,name text,version bigint) WHERE r.org=$1 AND r.sku=x.sku AND r.version=x.version`, org, string(b))
	if err != nil {
		return err
	}
	n, err := r.RowsAffected()
	if err != nil {
		return err
	}
	if n != int64(len(changes)) {
		return conflict
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO synthetic_receipts(org,op,payload) VALUES($1,$2,$3)`, org, op, digest[:]); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	if t.loseOnce.CompareAndSwap(true, false) {
		return context.DeadlineExceeded
	}
	return nil
}

func setup(t *testing.T, n int) (*sql.DB, *pgreview.Store, *target, dataload.PlanRequest) {
	t.Helper()
	db := testDB(t)
	auth := sourceTestAuth{}
	store := &pgreview.Store{DB: db, Auth: auth, Lease: 30 * time.Second}
	dst := &target{db: db}
	if _, err := db.Exec(`INSERT INTO synthetic_rows SELECT 'org-a', 'S'||lpad(n::text,5,'0'),'old',19.95,'keep',1 FROM generate_series(1,$1) n`, n); err != nil {
		t.Fatal(err)
	}
	p, err := dataload.ParseProfile([]byte(`{"name":"synthetic","version":"1","entity":"item","key":["sku"],"fields":[{"target":"sku","from":["sku"],"required":true},{"target":"name","from":["name"],"required":true}]}`))
	if err != nil {
		t.Fatal(err)
	}
	rows := make([]map[string]any, n)
	for i := range rows {
		rows[i] = map[string]any{"sku": fmt.Sprintf("S%05d", i+1), "name": "new"}
	}
	return db, store, dst, dataload.PlanRequest{Org: "org-a", Profile: p, Source: dataload.NewRowsSource("synthetic", rows)}
}

func TestPostgresReviewedBatchesRecoveryAndReplay(t *testing.T) {
	ctx := context.Background()
	db, store, dst, req := setup(t, 5201)
	if _, err := db.Exec(`INSERT INTO synthetic_rows VALUES ('org-b','S00001','other',42,'private',1)`); err != nil {
		t.Fatal(err)
	}
	input, err := req.Source.Rows(ctx)
	if err != nil {
		t.Fatal(err)
	}
	input[0]["note"] = "synthetic observation"
	input[5200]["note"] = "another synthetic observation"
	plan, err := dataload.PrepareReviewedBatches(ctx, "actor", req, dst, store, dataload.ReviewedPlanOptions{PreviewFields: []string{"note"}})
	if err != nil {
		t.Fatal(err)
	}
	if plan.Rows != 5201 || plan.Batches != 27 {
		t.Fatalf("plan shape: %+v", plan)
	}
	if _, _, err = dataload.ReadReviewedBatch(ctx, "org-b", "actor", plan.ID, 0, store); err == nil {
		t.Fatal("other org read")
	}
	if _, _, err = dataload.ReadReviewedBatch(ctx, "org-a", "other", plan.ID, 0, store); err == nil {
		t.Fatal("other actor read")
	}
	summary, page, err := dataload.ReadReviewedBatch(ctx, "org-a", "actor", plan.ID, 26, store)
	if err != nil || summary.Hash != plan.Hash || page.Rows != 1 {
		t.Fatalf("read page %v %+v", err, page)
	}
	if page.Preview[0].PreviewSource["note"] != "another synthetic observation" {
		t.Fatal("missing reviewed annotation")
	}
	allSummary, allPages, err := dataload.ReadReviewedBatches(ctx, "org-a", "actor", plan.ID, store)
	if err != nil || allSummary.Hash != plan.Hash || len(allPages) != 27 || allPages[26].Preview[0].PreviewSource["note"] != "another synthetic observation" {
		t.Fatalf("all reviewed pages: %v", err)
	}
	store.Auth = dataload.AuthorizerFunc(func(context.Context, dataload.AuthRequest) error { return nil })
	if _, _, err = dataload.ReadReviewedBatch(ctx, "org-a", "actor", plan.ID, 0, store); !errors.Is(err, dataload.ErrUnauthorized) {
		t.Fatalf("source authorization: %v", err)
	}
	store.Auth = sourceTestAuth{}
	dst.loseOnce.Store(true)
	result, err := dataload.ApplyReviewedBatches(ctx, "org-a", "actor", plan.ID, dst, store)
	if !errors.Is(err, context.DeadlineExceeded) || result.Completed != 0 {
		t.Fatalf("lost reply: %+v %v", result, err)
	}
	if !result.OutcomeUnknown {
		t.Fatal("lost response must report uncertain outcome")
	}
	// Resume in a separate OS process, using only the durable plan and receipts.
	var schema string
	if err = db.QueryRow(`SELECT current_schema()`).Scan(&schema); err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(os.Getenv("DATALOAD_REVIEWED_TEST_PG_DSN"))
	if err != nil {
		t.Fatal(err)
	}
	q := u.Query()
	q.Set("search_path", schema)
	u.RawQuery = q.Encode()
	child := exec.Command(os.Args[0], "-test.run=^TestReviewedResumeChild$")
	child.Env = append(os.Environ(), "DATALOAD_REVIEWED_CHILD_DSN="+u.String(), "DATALOAD_REVIEWED_CHILD_ID="+plan.ID)
	if output, err := child.CombinedOutput(); err != nil {
		t.Fatalf("child resume failed: %v %s", err, output)
	}
	store2 := &pgreview.Store{DB: db, Auth: store.Auth, Lease: 30 * time.Second}
	dst2 := &target{db: db}
	result, err = dataload.ApplyReviewedBatches(ctx, "org-a", "actor", plan.ID, dst2, store2)
	if err != nil || result.Completed != 27 {
		t.Fatalf("replay: %+v %v", result, err)
	}
	var rows, receipts, other int
	if err = db.QueryRow(`SELECT count(*),count(*) FILTER(WHERE name='new' AND version=2 AND price=19.95 AND metadata='keep') FROM synthetic_rows WHERE org='org-a'`).Scan(&rows, &other); err != nil {
		t.Fatal(err)
	}
	if err = db.QueryRow(`SELECT count(*) FROM synthetic_receipts`).Scan(&receipts); err != nil {
		t.Fatal(err)
	}
	if rows != 5201 || other != 5201 || receipts != 27 {
		t.Fatalf("rows=%d preserved=%d receipts=%d", rows, other, receipts)
	}
	if err = db.QueryRow(`SELECT count(*) FROM synthetic_rows WHERE org='org-b' AND name='other' AND version=1 AND price=42 AND metadata='private'`).Scan(&other); err != nil || other != 1 {
		t.Fatalf("other org changed: %d %v", other, err)
	}
}

func TestPostgresCheckpointFailureAndRevocation(t *testing.T) {
	ctx := context.Background()
	db, store, dst, req := setup(t, 201)
	plan, err := dataload.PrepareReviewedBatches(ctx, "actor", req, dst, store, dataload.ReviewedPlanOptions{})
	if err != nil {
		t.Fatal(err)
	}
	wrapped := &failCheckpointStore{Store: store}
	wrapped.once.Store(true)
	result, err := dataload.ApplyReviewedBatches(ctx, "org-a", "actor", plan.ID, dst, wrapped)
	if !errors.Is(err, context.DeadlineExceeded) || result.Completed != 0 || !result.OutcomeUnknown {
		t.Fatalf("checkpoint failure %+v %v", result, err)
	}
	store.Auth = dataload.AuthorizerFunc(func(_ context.Context, r dataload.AuthRequest) error {
		if r.Action == dataload.ActionReviewedApply {
			return errors.New("revoked")
		}
		return nil
	})
	if _, err = dataload.ApplyReviewedBatches(ctx, "org-a", "actor", plan.ID, dst, store); !errors.Is(err, dataload.ErrUnauthorized) {
		t.Fatalf("revocation: %v", err)
	}
	var n int
	if err = db.QueryRow(`SELECT count(*) FROM synthetic_rows WHERE name='new'`).Scan(&n); err != nil || n != 200 {
		t.Fatalf("revoked progress %d %v", n, err)
	}
	store.Auth = dataload.AuthorizerFunc(func(context.Context, dataload.AuthRequest) error { return nil })
	result, err = dataload.ApplyReviewedBatches(ctx, "org-a", "actor", plan.ID, dst, store)
	if err != nil || result.Completed != 2 {
		t.Fatalf("resume %+v %v", result, err)
	}
	if err = db.QueryRow(`SELECT count(*) FROM synthetic_rows WHERE version=2`).Scan(&n); err != nil || n != 201 {
		t.Fatalf("replayed update %d %v", n, err)
	}
}

func TestPostgresFenceHoldsLockUntilCommit(t *testing.T) {
	ctx := context.Background()
	db, store, dst, req := setup(t, 1)
	store.Lease = time.Second
	plan, err := dataload.PrepareReviewedBatches(ctx, "actor", req, dst, store, dataload.ReviewedPlanOptions{})
	if err != nil {
		t.Fatal(err)
	}
	fence, err := store.ClaimReviewed(ctx, "org-a", "actor", plan.ID, "old")
	if err != nil {
		t.Fatal(err)
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if err = pgreview.VerifyFenceTx(ctx, tx, "org-a", "actor", plan.ID, "old", fence); err != nil {
		t.Fatal(err)
	}
	time.Sleep(1100 * time.Millisecond)
	done := make(chan error, 1)
	go func() { _, e := store.ClaimReviewed(ctx, "org-a", "actor", plan.ID, "new"); done <- e }()
	select {
	case e := <-done:
		t.Fatalf("claim bypassed transaction lock: %v", e)
	case <-time.After(150 * time.Millisecond):
	}
	if err = tx.Commit(); err != nil {
		t.Fatal(err)
	}
	select {
	case e := <-done:
		if e != nil {
			t.Fatal(e)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("claim did not resume")
	}
}

func TestPostgresRejectsCrossPageDuplicateBeforePublishing(t *testing.T) {
	ctx := context.Background()
	db, store, dst, req := setup(t, 201)
	rows, err := req.Source.Rows(ctx)
	if err != nil {
		t.Fatal(err)
	}
	rows[200]["sku"] = rows[0]["sku"]
	if _, err = dataload.PrepareReviewedBatches(ctx, "actor", req, dst, store, dataload.ReviewedPlanOptions{}); err == nil {
		t.Fatal("accepted duplicate across pages")
	}
	var n int
	if err = db.QueryRow(`SELECT count(*) FROM dataload_reviewed_plans`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("published incomplete plan %d %v", n, err)
	}
}

func TestReviewedResumeChild(t *testing.T) {
	raw := os.Getenv("DATALOAD_REVIEWED_CHILD_DSN")
	if raw == "" {
		t.Skip("subprocess helper")
	}
	u, err := url.Parse(raw)
	if err != nil || strings.TrimPrefix(u.Path, "/") != "codex_reviewed_batches_test" || !strings.HasPrefix(u.Query().Get("search_path"), "reviewed_") {
		t.Fatal("invalid disposable database")
	}
	db, err := sql.Open("pgx", raw)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	store := &pgreview.Store{DB: db, Auth: sourceTestAuth{}, Lease: 30 * time.Second}
	result, err := dataload.ApplyReviewedBatches(context.Background(), "org-a", "actor", os.Getenv("DATALOAD_REVIEWED_CHILD_ID"), &target{db: db}, store)
	if err != nil || result.Completed != 27 {
		t.Fatalf("resume: %+v %v", result, err)
	}
}

func TestPostgresBatchConflictAndFencing(t *testing.T) {
	ctx := context.Background()
	db, store, dst, req := setup(t, 401)
	plan, err := dataload.PrepareReviewedBatches(ctx, "actor", req, dst, store, dataload.ReviewedPlanOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(`UPDATE synthetic_rows SET version=version+1 WHERE sku='S00201'`); err != nil {
		t.Fatal(err)
	}
	result, err := dataload.ApplyReviewedBatches(ctx, "org-a", "actor", plan.ID, dst, store)
	if !errors.Is(err, conflict) || result.Completed != 1 {
		t.Fatalf("partial conflict %+v %v", result, err)
	}
	var changed int
	if err = db.QueryRow(`SELECT count(*) FROM synthetic_rows WHERE name='new'`).Scan(&changed); err != nil || changed != 200 {
		t.Fatalf("partial count %d %v", changed, err)
	}
	result, err = dataload.ApplyReviewedBatches(ctx, "org-a", "actor", plan.ID, dst, store)
	if !errors.Is(err, conflict) || result.Completed != 1 {
		t.Fatalf("retry conflict %+v %v", result, err)
	}
	fence, err := store.ClaimReviewed(ctx, "org-a", "actor", plan.ID, "first")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = store.ClaimReviewed(ctx, "org-a", "actor", plan.ID, "second"); !errors.Is(err, dataload.ErrReviewedLease) {
		t.Fatalf("simultaneous claim %v", err)
	}
	if _, err = db.Exec(`UPDATE dataload_reviewed_plans SET lease_until=clock_timestamp()-interval '1 second' WHERE id=$1`, plan.ID); err != nil {
		t.Fatal(err)
	}
	fence2, err := store.ClaimReviewed(ctx, "org-a", "actor", plan.ID, "second")
	if err != nil || fence2 <= fence {
		t.Fatalf("claim %d %v", fence2, err)
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err = pgreview.VerifyFenceTx(ctx, tx, "org-a", "actor", plan.ID, "first", fence); !errors.Is(err, dataload.ErrReviewedLease) {
		t.Fatalf("stale fence %v", err)
	}
	_ = tx.Rollback()
	if err = store.ReleaseReviewed(ctx, "org-a", "actor", plan.ID, "first", fence); !errors.Is(err, dataload.ErrReviewedLease) {
		t.Fatalf("stale release %v", err)
	}
	if err = store.ReleaseReviewed(ctx, "org-a", "actor", plan.ID, "second", fence2); err != nil {
		t.Fatal(err)
	}
}

func TestPostgresConcurrentClaimAndTamper(t *testing.T) {
	ctx := context.Background()
	db, store, dst, req := setup(t, 201)
	plan, err := dataload.PrepareReviewedBatches(ctx, "actor", req, dst, store, dataload.ReviewedPlanOptions{})
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	results := make(chan error, 2)
	for _, owner := range []string{"a", "b"} {
		wg.Add(1)
		go func(o string) {
			defer wg.Done()
			_, e := store.ClaimReviewed(ctx, "org-a", "actor", plan.ID, o)
			results <- e
		}(owner)
	}
	wg.Wait()
	close(results)
	wins := 0
	for e := range results {
		if e == nil {
			wins++
		} else if !errors.Is(e, dataload.ErrReviewedLease) {
			t.Fatal(e)
		}
	}
	if wins != 1 {
		t.Fatalf("claims won %d", wins)
	}
	if _, err = db.Exec(`UPDATE dataload_reviewed_plans SET payload=payload || decode('20','hex') WHERE id=$1`, plan.ID); err == nil {
		t.Fatal("payload update must be rejected")
	}
	// Simulate a privileged database corruption after verifying immutability.
	if _, err = db.Exec(`ALTER TABLE dataload_reviewed_plans DISABLE TRIGGER dataload_reviewed_immutable`); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(`UPDATE dataload_reviewed_plans SET payload=set_byte(payload,10,65) WHERE id=$1`, plan.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = dataload.ApplyReviewedBatches(ctx, "org-a", "actor", plan.ID, dst, store); err == nil {
		t.Fatal("accepted altered manifest")
	}
	if dst.calls.Load() != 0 {
		t.Fatal("target called for altered manifest")
	}
}
