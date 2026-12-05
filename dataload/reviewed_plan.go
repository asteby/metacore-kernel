package dataload

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strings"
)

// This first stage supports one bounded atomic batch. Review rows, media and
// streaming are deliberately rejected until their durable lifecycle is wired.
const MaxReviewedRows = 200
const MaxReviewedPlanBytes = 16 << 20
const MaxTargetVersionBytes = 1024

var (
	ErrReviewedRequired    = newErr(CodeReviewedRequired)
	ErrReviewedInvalid     = newErr(CodeReviewedInvalid)
	ErrReviewedUnsupported = newErr(CodeReviewedUnsupported)
)

// TargetVersion is a precondition on the actual destination, not Existing.Hash.
// An absent row is represented by Exists=false and an empty token. Tokens for
// existing rows must change on every relevant mutation, deletion and recreation.
type TargetVersion struct {
	Exists bool   `json:"exists"`
	Token  []byte `json:"token,omitempty"`
}

type VersionedExisting struct {
	Record  map[string]any
	Version []byte
}

type ConditionalChange struct {
	Key           string            `json:"key"`
	Action        Action            `json:"action"` // unchanged checks the precondition without writing
	Record        map[string]any    `json:"record"`
	Hash          string            `json:"hash"`
	Diffs         []FieldDiff       `json:"diffs,omitempty"`
	PreviewSource map[string]string `json:"previewSource,omitempty"`
	Expected      TargetVersion     `json:"expected"`
}

// ConditionalTarget is implemented by the host. ApplyConditional MUST compare
// all preconditions, apply the whole batch, and persist a durable receipt for
// (org, operationID) atomically. Exact repeats return success without writing;
// repeats with a different payload must fail. Actor is trusted host context,
// not a field from the imported source. The host must enforce authorization,
// canonical mutations, events and auditing before implementing this interface.
type ConditionalTarget interface {
	LookupVersioned(ctx context.Context, org, entity, actor string, keys, fields []string) (map[string]VersionedExisting, error)
	ApplyConditional(ctx context.Context, org, entity, actor, operationID string, changes []ConditionalChange) error
}

// ReviewedPlanStore is server-owned and organization/actor scoped. Put must be
// immutable and durable before returning; Get must return the exact saved bytes
// only for the owning actor and organization, without disclosing other plans.
// These bytes contain source data and version tokens and are not API responses.
type ReviewedPlanStore interface {
	Authorizer
	PutReviewed(ctx context.Context, org, actor, id string, data []byte) error
	GetReviewed(ctx context.Context, org, actor, id string) ([]byte, error)
}

// ReviewedSourceAuthorizer is required when a host opts into previewing raw
// source fields. It must authorize those fields separately from target fields.
type ReviewedSourceAuthorizer interface {
	AuthorizeReviewedSource(ctx context.Context, org, actor, entity string, keys, fields []string) error
}

func authorizeReviewedSource(ctx context.Context, store ReviewedPlanStore, org, actor, entity string, keys, fields []string) error {
	if len(fields) == 0 {
		return nil
	}
	a, ok := store.(ReviewedSourceAuthorizer)
	if !ok {
		return ErrUnauthorized
	}
	if err := a.AuthorizeReviewedSource(ctx, org, actor, entity, append([]string(nil), keys...), append([]string(nil), fields...)); err != nil {
		return ErrUnauthorized
	}
	return nil
}

func validatePreviewFields(fields []string) error {
	if len(fields) > 16 {
		return ErrReviewedInvalid
	}
	seen := map[string]bool{}
	for _, f := range fields {
		if strings.TrimSpace(f) == "" || len(f) > 256 || seen[f] {
			return ErrReviewedInvalid
		}
		seen[f] = true
	}
	return nil
}

// ReviewedOnlyTarget opts an existing Target out of legacy Start and review
// application. Routers must forward this capability for each entity.
type ReviewedOnlyTarget interface{ RequiresReviewedPlan(entity string) bool }

func legacyWriteAllowed(target Target, entity string) error {
	if t, ok := target.(ReviewedOnlyTarget); ok && t.RequiresReviewedPlan(entity) {
		return ErrReviewedRequired
	}
	return nil
}

type reviewedPayload struct {
	Version        string              `json:"version"`
	ID             string              `json:"id"`
	Org            string              `json:"org"`
	Actor          string              `json:"actor"`
	Entity         string              `json:"entity"`
	Profile        string              `json:"profile"`
	ProfileVersion string              `json:"profileVersion"`
	ProfileHash    string              `json:"profileHash"`
	ExtractHash    string              `json:"extractHash,omitempty"`
	Source         string              `json:"source"`
	InputHash      string              `json:"inputHash"`
	AllowCreate    bool                `json:"allowCreate"`
	PreviewFields  []string            `json:"previewFields,omitempty"`
	Changes        []ConditionalChange `json:"changes"`
}

type reviewedEnvelope struct {
	Payload reviewedPayload `json:"payload"`
	Hash    string          `json:"hash"`
}

// ReviewedPlanRow is an authorized review view. It contains source data but
// excludes target version tokens and must not be logged.
type ReviewedPlanRow struct {
	Key           string            `json:"key"`
	Action        Action            `json:"action"`
	Record        map[string]any    `json:"record"`
	Diffs         []FieldDiff       `json:"diffs,omitempty"`
	PreviewSource map[string]string `json:"previewSource,omitempty"`
}

// ReviewedPlanSummary contains no target tokens. Preview contains potentially
// sensitive fields and requires host authorization before it is returned.
type ReviewedPlanSummary struct {
	ID      string            `json:"id"`
	Hash    string            `json:"hash"`
	Rows    int               `json:"rows"`
	Preview []ReviewedPlanRow `json:"preview"`
}

type versionLookup struct {
	target     ConditionalTarget
	versions   map[string]TargetVersion
	authorized map[string]bool
	fields     []string
	actor      string
}

func reviewedAuthorize(ctx context.Context, store ReviewedPlanStore, org, actor string, action Code, entity string, keys, fields []string) error {
	if store == nil {
		return ErrNoAuthorizer
	}
	r := &Runner{Authorizer: store}
	return r.authorize(ctx, AuthRequest{Org: org, Actor: actor, Action: action, Entity: entity, Keys: append([]string(nil), keys...), Fields: append([]string(nil), fields...)})
}

func cloneReviewedInput(value any, depth int) (any, error) {
	if depth > 32 {
		return nil, ErrReviewedInvalid
	}
	switch v := value.(type) {
	case nil, string, bool, float64, float32, int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64, json.Number:
		return v, nil
	case []byte:
		return bytes.Clone(v), nil
	case []any:
		out := make([]any, len(v))
		for i, x := range v {
			c, err := cloneReviewedInput(x, depth+1)
			if err != nil {
				return nil, err
			}
			out[i] = c
		}
		return out, nil
	case map[string]any:
		out := make(map[string]any, len(v))
		for k, x := range v {
			c, err := cloneReviewedInput(x, depth+1)
			if err != nil {
				return nil, err
			}
			out[k] = c
		}
		return out, nil
	default:
		return nil, ErrReviewedInvalid
	}
}

func reviewedFields(records []map[string]any) []string {
	set := map[string]bool{}
	var visit func(string, map[string]any)
	visit = func(prefix string, m map[string]any) {
		for key, value := range m {
			path := key
			if prefix != "" {
				path = prefix + "." + key
			}
			if child, ok := value.(map[string]any); ok && len(child) > 0 {
				visit(path, child)
			} else {
				set[path] = true
			}
		}
	}
	for _, record := range records {
		visit("", record)
	}
	out := make([]string, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func (v *versionLookup) Lookup(ctx context.Context, org, entity string, keys []string) (map[string]Existing, error) {
	for _, key := range keys {
		if !v.authorized[key] {
			return nil, ErrUnauthorized
		}
	}
	got, err := v.target.LookupVersioned(ctx, org, entity, v.actor, append([]string(nil), keys...), append([]string(nil), v.fields...))
	if err != nil {
		return nil, err
	}
	allowed := make(map[string]bool, len(keys))
	for _, k := range keys {
		allowed[k] = true
	}
	for k := range got {
		if !allowed[k] {
			return nil, ErrReviewedInvalid
		}
	}
	out := make(map[string]Existing, len(got))
	for _, key := range keys {
		item, ok := got[key]
		if !ok {
			v.versions[key] = TargetVersion{}
			continue
		}
		if len(item.Version) == 0 || len(item.Version) > MaxTargetVersionBytes || item.Record == nil {
			return nil, ErrReviewedInvalid
		}
		allowedFields := make(map[string]bool, len(v.fields))
		for _, field := range v.fields {
			allowedFields[field] = true
		}
		for _, field := range reviewedFields([]map[string]any{item.Record}) {
			if !allowedFields[field] {
				return nil, ErrReviewedInvalid
			}
		}
		v.versions[key] = TargetVersion{Exists: true, Token: append([]byte(nil), item.Version...)}
		// Never reuse an earlier import hash as a live destination version.
		out[key] = Existing{Record: item.Record}
	}
	return out, nil
}

func (*versionLookup) Apply(context.Context, string, string, []Change) error {
	return ErrReviewedRequired
}

func reviewedHash(payload reviewedPayload) (string, error) {
	// The opaque reference does not affect the semantic plan fingerprint.
	payload.ID = ""
	b, err := json.Marshal(payload)
	if err != nil || len(b) > MaxReviewedPlanBytes {
		return "", ErrReviewedInvalid
	}
	h := sha256.New()
	_, _ = h.Write([]byte("dataload-reviewed-plan/v1\x00"))
	_, _ = h.Write(b)
	return hex.EncodeToString(h.Sum(nil)), nil
}

// ReviewedPlanOptions defaults to existing rows only. AllowCreate requires a
// destination that can atomically assert absence and explicitly permits it.
type ReviewedPlanOptions struct {
	AllowCreate bool
	// PreviewFields are exact raw source column names, selected by trusted host
	// configuration. Only text is supported; they are never sent to the writer.
	PreviewFields []string
}

// PrepareReviewedPlan uses the existing kernel profile/plan engine, captures
// live destination versions, and persists an immutable server-owned plan.
// The host must authorize the actor and resolve any private profile first.
func PrepareReviewedPlan(ctx context.Context, actor string, req PlanRequest, target ConditionalTarget, store ReviewedPlanStore, opt ReviewedPlanOptions) (ReviewedPlanSummary, error) {
	opt.PreviewFields = append([]string(nil), opt.PreviewFields...)
	if err := ctx.Err(); err != nil {
		return ReviewedPlanSummary{}, err
	}
	if req.Org == "" || actor == "" || req.Source == nil || target == nil || store == nil {
		return ReviewedPlanSummary{}, ErrReviewedInvalid
	}
	if _, ok := req.Source.(StreamSource); ok {
		return ReviewedPlanSummary{}, ErrReviewedUnsupported
	}
	profile, err := req.Profile.Resolve(req.Overrides)
	if err != nil {
		return ReviewedPlanSummary{}, err
	}
	if err := reviewedAuthorize(ctx, store, req.Org, actor, ActionReviewedPrepare, profile.Entity, nil, nil); err != nil {
		return ReviewedPlanSummary{}, err
	}
	if err := validatePreviewFields(opt.PreviewFields); err != nil {
		return ReviewedPlanSummary{}, err
	}
	if err := authorizeReviewedSource(ctx, store, req.Org, actor, profile.Entity, nil, opt.PreviewFields); err != nil {
		return ReviewedPlanSummary{}, err
	}
	if opt.AllowCreate {
		if err := reviewedAuthorize(ctx, store, req.Org, actor, ActionReviewedCreate, profile.Entity, nil, nil); err != nil {
			return ReviewedPlanSummary{}, err
		}
	}
	rows, err := req.Source.Rows(ctx)
	if err != nil {
		return ReviewedPlanSummary{}, err
	}
	if len(rows) == 0 || len(rows) > MaxReviewedRows {
		return ReviewedPlanSummary{}, ErrReviewedInvalid
	}
	cloned := make([]map[string]any, len(rows))
	for i, row := range rows {
		c, err := cloneReviewedInput(row, 0)
		if err != nil {
			return ReviewedPlanSummary{}, err
		}
		cloned[i] = c.(map[string]any)
	}
	encoded, err := json.Marshal(cloned)
	if err != nil || len(encoded) > MaxReviewedPlanBytes {
		return ReviewedPlanSummary{}, ErrReviewedInvalid
	}
	rows = cloned
	req.Source = NewRowsSource(req.Source.Name(), rows)
	// Parse with the real profile without reading the destination. This lets the
	// host authorize every key and field before LookupVersioned reveals data.
	pre := req
	pre.Target = NewMemoryTarget()
	parsed, err := BuildPlan(ctx, pre)
	if err != nil {
		return ReviewedPlanSummary{}, err
	}
	var keys []string
	var records []map[string]any
	for _, row := range parsed.Rows {
		if row.Action != ActionCreate || len(row.Media) != 0 {
			return ReviewedPlanSummary{}, ErrReviewedUnsupported
		}
		keys = append(keys, row.Key)
		records = append(records, row.Record)
	}
	fields := reviewedFields(records)
	if err := authorizeReviewedSource(ctx, store, req.Org, actor, profile.Entity, keys, opt.PreviewFields); err != nil {
		return ReviewedPlanSummary{}, err
	}
	if err := reviewedAuthorize(ctx, store, req.Org, actor, ActionReviewedPrepare, profile.Entity, keys, fields); err != nil {
		return ReviewedPlanSummary{}, err
	}
	if opt.AllowCreate {
		if err := reviewedAuthorize(ctx, store, req.Org, actor, ActionReviewedCreate, profile.Entity, keys, fields); err != nil {
			return ReviewedPlanSummary{}, err
		}
	}
	allowed := make(map[string]bool, len(keys))
	for _, key := range keys {
		allowed[key] = true
	}
	lookup := &versionLookup{target: target, versions: map[string]TargetVersion{}, authorized: allowed, fields: fields, actor: actor}
	req.Target = lookup
	plan, err := BuildPlan(ctx, req)
	if err != nil {
		return ReviewedPlanSummary{}, err
	}
	if len(plan.Rows) != len(parsed.Rows) {
		return ReviewedPlanSummary{}, ErrReviewedInvalid
	}
	for i, row := range plan.Rows {
		if row.Key != parsed.Rows[i].Key || row.Hash != parsed.Rows[i].Hash {
			return ReviewedPlanSummary{}, ErrReviewedInvalid
		}
	}
	if len(plan.Rows) == 0 || len(plan.Rows) > MaxReviewedRows {
		return ReviewedPlanSummary{}, ErrReviewedInvalid
	}
	for _, row := range plan.Rows {
		if (row.Action != ActionCreate && row.Action != ActionUpdate && row.Action != ActionUnchanged) || len(row.Media) != 0 {
			return ReviewedPlanSummary{}, ErrReviewedUnsupported
		}
		if row.Action == ActionCreate && !opt.AllowCreate {
			return ReviewedPlanSummary{}, ErrReviewedUnsupported
		}
	}
	var id [16]byte
	if _, err := rand.Read(id[:]); err != nil {
		return ReviewedPlanSummary{}, err
	}
	payload := reviewedPayload{Version: "1", ID: hex.EncodeToString(id[:]), Org: req.Org, Actor: actor, Entity: plan.Entity,
		Profile: plan.Profile, ProfileVersion: plan.ProfileVersion, ProfileHash: plan.ProfileHash, ExtractHash: plan.ExtractHash, Source: plan.Source, InputHash: plan.InputHash, AllowCreate: opt.AllowCreate, PreviewFields: append([]string(nil), opt.PreviewFields...)}
	byKey := make(map[string]RowPlan, len(plan.Rows))
	for _, row := range plan.Rows {
		byKey[row.Key] = row
	}
	add := func(key string, action Action, record map[string]any, hash string) error {
		version, ok := lookup.versions[key]
		if !ok {
			return ErrReviewedInvalid
		}
		var preview map[string]string
		raw := rows[byKey[key].Row-1]
		for _, field := range opt.PreviewFields {
			v, present := raw[field]
			if !present || v == nil {
				continue
			}
			s, ok := v.(string)
			if !ok || len(s) > 65536 {
				return ErrReviewedInvalid
			}
			if strings.TrimSpace(s) == "" {
				continue
			}
			if preview == nil {
				preview = map[string]string{}
			}
			preview[field] = s
		}
		payload.Changes = append(payload.Changes, ConditionalChange{Key: key, Action: action, Record: record, Hash: hash, Diffs: byKey[key].Diffs, PreviewSource: preview, Expected: version})
		return nil
	}
	for _, c := range plan.Changes() {
		if err := add(c.Key, c.Action, c.Record, c.Hash); err != nil {
			return ReviewedPlanSummary{}, err
		}
	}
	for _, r := range plan.Rows {
		if r.Action == ActionUnchanged {
			if err := add(r.Key, r.Action, r.Record, r.Hash); err != nil {
				return ReviewedPlanSummary{}, err
			}
		}
	}
	hash, err := reviewedHash(payload)
	if err != nil {
		return ReviewedPlanSummary{}, err
	}
	b, err := json.Marshal(reviewedEnvelope{Payload: payload, Hash: hash})
	if err != nil || len(b) > MaxReviewedPlanBytes {
		return ReviewedPlanSummary{}, ErrReviewedInvalid
	}
	if err := store.PutReviewed(ctx, req.Org, actor, payload.ID, b); err != nil {
		return ReviewedPlanSummary{}, err
	}
	return ReadReviewedPlan(ctx, req.Org, actor, payload.ID, store)
}

func loadReviewedPlan(ctx context.Context, org, actor, id string, store ReviewedPlanStore) (reviewedEnvelope, error) {
	var empty reviewedEnvelope
	if err := ctx.Err(); err != nil {
		return empty, err
	}
	idBytes, idErr := hex.DecodeString(id)
	if org == "" || actor == "" || len(id) != 32 || idErr != nil || len(idBytes) != 16 || store == nil {
		return empty, ErrReviewedInvalid
	}
	b, err := store.GetReviewed(ctx, org, actor, id)
	if err != nil {
		return empty, err
	}
	if len(b) == 0 || len(b) > MaxReviewedPlanBytes {
		return empty, ErrReviewedInvalid
	}
	var envelope reviewedEnvelope
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	dec.DisallowUnknownFields()
	if err := dec.Decode(&envelope); err != nil {
		return empty, ErrReviewedInvalid
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		return empty, ErrReviewedInvalid
	}
	p := envelope.Payload
	if p.Version != "1" || p.ID != id || p.Org != org || p.Actor != actor || p.Entity == "" || p.ProfileHash == "" || p.InputHash == "" || len(p.Changes) == 0 || len(p.Changes) > MaxReviewedRows {
		return empty, ErrReviewedInvalid
	}
	if err := validatePreviewFields(p.PreviewFields); err != nil {
		return empty, err
	}
	previewFields := map[string]bool{}
	for _, f := range p.PreviewFields {
		previewFields[f] = true
	}
	seen := map[string]bool{}
	for _, c := range p.Changes {
		for field, value := range c.PreviewSource {
			if !previewFields[field] || len(value) > 65536 || strings.TrimSpace(value) == "" {
				return empty, ErrReviewedInvalid
			}
		}
		if c.Key == "" || seen[c.Key] || c.Record == nil || c.Hash == "" || (c.Action != ActionCreate && c.Action != ActionUpdate && c.Action != ActionUnchanged) || (c.Expected.Exists && (len(c.Expected.Token) == 0 || len(c.Expected.Token) > MaxTargetVersionBytes)) || (!c.Expected.Exists && len(c.Expected.Token) != 0) {
			return empty, ErrReviewedInvalid
		}
		if (c.Action == ActionCreate && c.Expected.Exists) || (c.Action != ActionCreate && !c.Expected.Exists) {
			return empty, ErrReviewedInvalid
		}
		if c.Action == ActionCreate && !p.AllowCreate {
			return empty, ErrReviewedInvalid
		}
		if recordHash(c.Record, nil) != c.Hash {
			return empty, ErrReviewedInvalid
		}
		seen[c.Key] = true
	}
	hash, err := reviewedHash(p)
	if err != nil || hash != envelope.Hash {
		return empty, ErrReviewedInvalid
	}
	return envelope, nil
}

// ReadReviewedPlan returns the same preview that was persisted, without tokens.
// The host must authorize each request before calling it.
func ReadReviewedPlan(ctx context.Context, org, actor, id string, store ReviewedPlanStore) (ReviewedPlanSummary, error) {
	envelope, err := loadReviewedPlan(ctx, org, actor, id, store)
	if err != nil {
		return ReviewedPlanSummary{}, err
	}
	var keys []string
	var records []map[string]any
	for _, c := range envelope.Payload.Changes {
		keys = append(keys, c.Key)
		records = append(records, c.Record)
	}
	if err := reviewedAuthorize(ctx, store, org, actor, ActionReviewedRead, envelope.Payload.Entity, keys, reviewedFields(records)); err != nil {
		return ReviewedPlanSummary{}, err
	}
	if err := authorizeReviewedSource(ctx, store, org, actor, envelope.Payload.Entity, keys, envelope.Payload.PreviewFields); err != nil {
		return ReviewedPlanSummary{}, err
	}
	preview := make([]ReviewedPlanRow, 0, len(envelope.Payload.Changes))
	for _, c := range envelope.Payload.Changes {
		preview = append(preview, ReviewedPlanRow{Key: c.Key, Action: c.Action, Record: c.Record, Diffs: c.Diffs, PreviewSource: c.PreviewSource})
	}
	return ReviewedPlanSummary{ID: id, Hash: envelope.Hash, Rows: len(preview), Preview: preview}, nil
}

// ApplyReviewedPlan reloads the server-owned plan by organization and ID. The
// actor must be reauthorized by the host for every call, including recovery.
// Retrying this method after an interruption uses the same operation ID; the
// target's atomic receipt determines whether it already committed.
func ApplyReviewedPlan(ctx context.Context, org, actor, id string, target ConditionalTarget, store ReviewedPlanStore) error {
	if target == nil {
		return ErrReviewedInvalid
	}
	envelope, err := loadReviewedPlan(ctx, org, actor, id, store)
	if err != nil {
		return err
	}
	p := envelope.Payload
	var keys []string
	var records []map[string]any
	for _, c := range p.Changes {
		keys = append(keys, c.Key)
		records = append(records, c.Record)
	}
	if err := reviewedAuthorize(ctx, store, org, actor, ActionReviewedApply, p.Entity, keys, reviewedFields(records)); err != nil {
		return err
	}
	if p.AllowCreate {
		if err := reviewedAuthorize(ctx, store, org, actor, ActionReviewedCreate, p.Entity, keys, reviewedFields(records)); err != nil {
			return err
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	op := fmt.Sprintf("dataload-reviewed-v1:%s:%s", p.ID, envelope.Hash)
	changes := append([]ConditionalChange(nil), p.Changes...)
	for i := range changes {
		changes[i].Diffs = nil
		changes[i].PreviewSource = nil
	} // review-only old values do not travel to the writer
	return target.ApplyConditional(ctx, org, p.Entity, actor, op, changes)
}
