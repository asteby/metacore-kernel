// Package feeds implements the declarative Feed engine: Captor + Profile +
// Sink + Guards + Schedule, reusing dataload, importer, and automation.
package feeds

import (
	"context"
	"time"

	"github.com/asteby/metacore-kernel/dataload"
	"github.com/asteby/metacore-kernel/importer"
	v3 "github.com/asteby/metacore-kernel/manifest/v3"
)

// Authz actions for feed HTTP routes and operations (org-scoped).
const (
	ActionRead   = "feeds.read"
	ActionWrite  = "feeds.write"
	ActionRun    = "feeds.run"
	ActionReview = "feeds.review"
)

// Artifact represents a fetched input file ready to be decoded and fingerprinted.
type Artifact struct {
	Name        string          `json:"name"`
	Format      string          `json:"format,omitempty"` // csv | xlsx | numbers | "" (auto)
	Open        dataload.Opener `json:"-"`
	Fingerprint string          `json:"fingerprint"` // hex-encoded SHA-256
	Size        int64           `json:"size,omitempty"`
	ReceivedAt  time.Time       `json:"received_at"`
	Meta        map[string]any  `json:"meta,omitempty"`
}

// Captor fetches an input Artifact for a feed (upload, email_inbox, http_pull,
// sftp_pull, drive_pull). Implementations are registered via RegisterCaptor.
type Captor interface {
	Kind() string
	Fetch(ctx context.Context, org string, spec v3.FeedSpec) (Artifact, error)
}

// SinkRow is a normalized, validated row produced by the dataload profile stage
// and handed to a domain Sink for diff/planning.
type SinkRow struct {
	Row    int                 `json:"row"`
	Key    string              `json:"key"`
	Record map[string]any      `json:"record"`
	Issues []importer.RowIssue `json:"issues,omitempty"`
}

// SinkChange describes a single domain-level change planned by a Sink (e.g. a
// stock adjustment delta for a SKU in a warehouse).
type SinkChange struct {
	Key       string         `json:"key"`
	Action    string         `json:"action"` // adjust | create | update | zero | unchanged | skip | unknown_sku
	Warehouse string         `json:"warehouse,omitempty"`
	Field     string         `json:"field,omitempty"`
	Old       any            `json:"old,omitempty"`
	New       any            `json:"new,omitempty"`
	Delta     *float64       `json:"delta,omitempty"`
	Reason    string         `json:"reason,omitempty"`
	Meta      map[string]any `json:"meta,omitempty"`
}

// SinkPlan is the dry-run output of a Sink: what would change without writing.
type SinkPlan struct {
	Kind          string         `json:"kind"`
	TotalRows     int            `json:"total_rows"`
	ChangedRows   int            `json:"changed_rows"`
	UnchangedRows int            `json:"unchanged_rows"`
	UnknownSKUs   []string       `json:"unknown_skus,omitempty"`
	MissingSKUs   []string       `json:"missing_skus,omitempty"`
	Changes       []SinkChange   `json:"changes,omitempty"`
	Summary       map[string]any `json:"summary,omitempty"`
	PlanHash      string         `json:"plan_hash,omitempty"`
}

// SinkResult is the output of applying a SinkPlan.
type SinkResult struct {
	Applied int            `json:"applied"`
	Skipped int            `json:"skipped"`
	Failed  int            `json:"failed,omitempty"`
	RefIDs  []string       `json:"ref_ids,omitempty"`
	Summary map[string]any `json:"summary,omitempty"`
}

// Sink reconciles normalized rows against a domain (e.g. inventory.stock_snapshot).
type Sink interface {
	Kind() string
	Plan(ctx context.Context, org string, spec v3.FeedSpec, rows []SinkRow) (SinkPlan, error)
	Apply(ctx context.Context, org, runID string, spec v3.FeedSpec, plan SinkPlan) (SinkResult, error)
}

// ReversibleSink optionally supports reversing an applied run.
type ReversibleSink interface {
	Reverse(ctx context.Context, org, runID, notes string) (SinkResult, error)
}

// RetryableReversibleSink guarantees repeated calls for an org and run ID are idempotent.
type RetryableReversibleSink interface {
	ReversibleSink
	ReverseIsIdempotent() bool
}

type Reversal struct {
	State      string      `json:"state"`
	Actor      string      `json:"actor,omitempty"`
	Notes      string      `json:"notes,omitempty"`
	StartedAt  time.Time   `json:"started_at"`
	FinishedAt time.Time   `json:"finished_at,omitempty"`
	Result     *SinkResult `json:"result,omitempty"`
	Error      string      `json:"error,omitempty"`
}

// RunState describes the lifecycle state of a FeedRun.
type RunState string

const (
	RunStateDryRun   RunState = "dry_run"
	RunStatePending  RunState = "pending"
	RunStateRunning  RunState = "running"
	RunStateReview   RunState = "review"
	RunStateApplied  RunState = "applied"
	RunStateSkipped  RunState = "skipped"
	RunStateStopped  RunState = "stopped"
	RunStateRejected RunState = "rejected"
	RunStateFailed   RunState = "failed"
)

// RunPlan captures the combined dataload normalization, sink plan, and guard
// evaluation for a feed run.
type RunPlan struct {
	PlanHash       string              `json:"plan_hash"`
	SpecHash       string              `json:"spec_hash"`
	Profile        string              `json:"profile"`
	ProfileVersion string              `json:"profile_version"`
	ProfileHash    string              `json:"profile_hash"`
	OverridesHash  string              `json:"overrides_hash,omitempty"`
	InputHash      string              `json:"input_hash"`
	Headers        []string            `json:"headers,omitempty"`
	RowCount       int                 `json:"row_count"`
	ValidRows      int                 `json:"valid_rows"`
	InvalidRows    int                 `json:"invalid_rows"`
	DuplicateRows  int                 `json:"duplicate_rows"`
	Issues         []importer.RowIssue `json:"issues,omitempty"`
	SinkPlan       SinkPlan            `json:"sink_plan"`
	Guards         GuardResult         `json:"guards"`
}

// ReviewDecision records a human approve/reject decision on a run in review.
type ReviewDecision struct {
	Approve   bool      `json:"approve"`
	PlanHash  string    `json:"plan_hash"`
	Actor     string    `json:"actor"`
	Reason    string    `json:"reason,omitempty"`
	DecidedAt time.Time `json:"decided_at"`
}

// FeedRun is the persistent record of a single feed execution.
type FeedRun struct {
	ID             string          `json:"id"`
	Org            string          `json:"org"`
	FeedKey        string          `json:"feed_key"`
	Actor          string          `json:"actor,omitempty"`
	State          RunState        `json:"state"`
	DryRun         bool            `json:"dry_run,omitempty"`
	IdempotencyKey string          `json:"idempotency_key"`
	Fingerprint    string          `json:"fingerprint"`
	ProfileHash    string          `json:"profile_hash"`
	ArtifactName   string          `json:"artifact_name,omitempty"`
	ArtifactAt     time.Time       `json:"artifact_at,omitempty"`
	ReplayOf       string          `json:"replay_of,omitempty"`
	Plan           *RunPlan        `json:"plan,omitempty"`
	Result         *SinkResult     `json:"result,omitempty"`
	Decision       *ReviewDecision `json:"decision,omitempty"`
	Reversal       *Reversal       `json:"reversal,omitempty"`
	Error          string          `json:"error,omitempty"`
	ErrorCode      Code            `json:"error_code,omitempty"`
	ErrorParams    Params          `json:"error_params,omitempty"`
	CreatedAt      time.Time       `json:"created_at"`
	StartedAt      time.Time       `json:"started_at,omitempty"`
	FinishedAt     time.Time       `json:"finished_at,omitempty"`
}

// RunOptions configures a single Runner.Run or Runner.DryRun invocation.
type RunOptions struct {
	Actor    string
	DryRun   bool
	Force    bool      // allows an older artifact; already-applied inputs remain idempotent
	Artifact *Artifact // optional override (e.g. direct multipart upload)
}
