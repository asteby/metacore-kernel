package wasm

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/asteby/metacore-kernel/dynamic"
	"github.com/asteby/metacore-kernel/idempotency"
	"github.com/google/uuid"
)

// data_batch host import limits (ABI v1.7). The request cap is the same 64 KiB
// as data_mutate — the ABI's frozen request ceiling — so a batch trades per-row
// headroom for atomicity: many small rows, not a few huge ones. A batch that
// would exceed the cap must be split by the guest. dataBatchMaxMutations bounds
// the row count independently so a pathological all-tiny-rows payload still can
// not open an unbounded transaction. See docs/wasm-abi.md § 16.
const (
	dataBatchMaxReqBytes     = 64 * 1024
	dataBatchMaxRespBytes    = 8 * 1024 * 1024
	dataBatchMaxMutations    = 100
	dataBatchDeadline        = 10 * time.Second
	DataBatchEnvelopeVersion = 1
)

// dataBatchRequest is the guest-supplied JSON request: an ordered list of
// mutations executed under ONE org-scoped transaction. `organization_id` is
// deliberately absent everywhere — tenant scope ALWAYS comes from the
// invocation context, never from the guest (same rule as data_mutate).
type dataBatchRequest struct {
	Mutations            []dataMutateRequest `json:"mutations"`
	OperationKey         string              `json:"operation_key,omitempty"`
	CommerceReservation  json.RawMessage     `json:"commerce_reservation_v1,omitempty"`
	CommerceReservations json.RawMessage     `json:"commerce_reservations_v2,omitempty"`
}

// dataBatchRow is one committed result in the response `results` array, in the
// same order as the request's mutations.
type dataBatchRow struct {
	ID     string         `json:"id"`
	Model  string         `json:"model"`
	Action string         `json:"action"`
	Before map[string]any `json:"before,omitempty"`
	After  map[string]any `json:"after,omitempty"`
}

// preparedMutation is one validated+decoded mutation ready to run under the
// shared transaction, holding everything applyMutation needs so no manifest /
// resolver work happens inside the transaction window.
type preparedMutation struct {
	req  *dataMutateRequest
	data map[string]any
	inc  map[string]any
	tbl  string // already quoted physical table
}

// executeDataBatch runs a list of create/update/delete mutations across one or
// more models in a SINGLE org-scoped transaction, publishing one
// *dynamic.CanonicalEvent per row AFTER the commit. It is the atomic multi-row
// sibling of executeDataMutate: it reuses the same per-row machinery
// (applyMutation) but owns the commit boundary itself, so "sale decrements
// stock + writes the ledger + updates the weighted cost" either all lands or
// none of it does. All failures surface inside the JSON envelope — the function
// never returns an error (wire shape `{success, data, meta}`, docs/wasm-abi.md
// § 16). A failure names the offending mutation index so the guest can locate
// the bad row.
func executeDataBatch(ctx context.Context, inv *invocation, reqJSON []byte) []byte {
	start := time.Now()
	addonKey := ""
	orgID := uuid.Nil
	if inv != nil {
		addonKey = inv.addonKey
		orgID = inv.orgID
	}
	// classifiedFail marks EVERY db_error / constraint_violation of this
	// function (details.classified), not only those that went through the
	// SQLSTATE classifier.
	fail := classifiedFail(func(code, msg string) []byte {
		return dataBatchErr(addonKey, code, msg, orgID, start, dynamic.CorrelationIDFromContext(ctx))
	})

	if inv == nil {
		return fail("invalid_request", "invocation context missing")
	}
	if len(reqJSON) == 0 {
		return fail("invalid_request", "empty request")
	}
	if len(reqJSON) > dataBatchMaxReqBytes {
		return fail("invalid_request",
			fmt.Sprintf("request exceeds %d byte cap", dataBatchMaxReqBytes))
	}

	// Older hosts reject an empty batch, so this probe cannot execute writes.
	var probe map[string]json.RawMessage
	if json.Unmarshal(reqJSON, &probe) == nil && len(probe) == 2 {
		var name string
		var mutations []json.RawMessage
		if json.Unmarshal(probe["abi_probe"], &name) == nil && name == "data_batch_capabilities_v1" &&
			json.Unmarshal(probe["mutations"], &mutations) == nil && mutations != nil && len(mutations) == 0 {
			future := inv.db != nil && inv.db.Dialector != nil && inv.db.Dialector.Name() == "postgres"
			return []byte(fmt.Sprintf(`{"success":true,"data":{"probe":"data_batch_capabilities_v1","capabilities":{"expect":true,"operation_key":true,"require_future":%t,"require_expired":%t,"assert_row":%t,"commerce_reservation_v1":%t,"commerce_reservations_v2":%t}}}`, future, future, future, future, future))
		}
	}

	var req dataBatchRequest
	if err := json.Unmarshal(reqJSON, &req); err != nil {
		return fail("invalid_request", "malformed request JSON: "+err.Error())
	}
	if len(req.Mutations) == 0 {
		return fail("invalid_request", "mutations is empty")
	}
	if len(req.Mutations) > dataBatchMaxMutations {
		return fail("invalid_request",
			fmt.Sprintf("batch of %d exceeds %d mutation cap", len(req.Mutations), dataBatchMaxMutations))
	}
	if len(req.OperationKey) > 200 || (req.OperationKey != "" && strings.TrimSpace(req.OperationKey) == "") {
		return fail("invalid_request", "operation_key must be at most 200 bytes and not blank")
	}
	var reservation *commerceReservationV1
	var reservations []commerceReservationV1
	if req.CommerceReservation != nil && req.CommerceReservations != nil {
		return fail("invalid_request", "reservation versions cannot be combined")
	}
	if req.CommerceReservation != nil || req.CommerceReservations != nil {
		fields, err := snapshotObject(reqJSON)
		if err != nil || len(fields) > 3 {
			return fail("invalid_request", "invalid guarded batch envelope")
		}
		for k := range fields {
			if k != "mutations" && k != "operation_key" && k != "commerce_reservation_v1" && k != "commerce_reservations_v2" {
				return fail("invalid_request", "unknown guarded batch field")
			}
		}
		if req.CommerceReservation != nil {
			reservation, err = prepareCommerceReservation(req.CommerceReservation, req.Mutations)
		} else {
			reservations, err = prepareCommerceReservationsV2(req.CommerceReservations, req.Mutations)
		}
		if err != nil {
			return fail("invalid_request", err.Error())
		}
		if err := commerceReservationScope(ctx, inv); err != nil {
			return fail("reservation_unavailable", err.Error())
		}
	}

	// The canonical events are the reason this import exists — without a bus
	// the batch must not run at all (fail-fast, before any DB work).
	if inv.bus == nil {
		return fail("bus_unavailable", "host has no events.Bus configured")
	}
	if orgID == uuid.Nil {
		return fail("invalid_request", "invocation has no bound orgID")
	}
	if inv.db == nil {
		return fail("db_error", "host has no *gorm.DB configured")
	}

	// Validate + capability-gate + decode EVERY mutation up front so a bad row
	// is rejected before we open the transaction (no half-open tx on a
	// validation error). The capability gate is db:write on each LOGICAL table,
	// the same enforcer as data_mutate — a batch touching N tables needs the
	// grant for all N.
	prepared := make([]preparedMutation, len(req.Mutations))
	for i := range req.Mutations {
		m := req.Mutations[i]
		if err := canonicalizeModel(inv, &m); err != nil {
			return fail("invalid_request", fmt.Sprintf("mutations[%d]: %s", i, err.Error()))
		}
		mExts := extensionsFor(inv, m.Table, m.Model)
		if err := explodeExtensionObjects(mExts, m.Data); err != nil {
			return fail("invalid_request", fmt.Sprintf("mutations[%d]: %s", i, err.Error()))
		}
		if err := explodeExtensionObjects(mExts, m.Inc); err != nil {
			return fail("invalid_request", fmt.Sprintf("mutations[%d]: %s", i, err.Error()))
		}
		if err := validateDataMutateRequest(&m, mExts); err != nil {
			return fail("invalid_request", fmt.Sprintf("mutations[%d]: %s", i, err.Error()))
		}
		if inv.enforcer != nil {
			kind := "db:write"
			if m.Op == "assert" {
				kind = "db:read"
			}
			if err := inv.enforcer.CheckCapability(addonKey, kind, m.Table); err != nil {
				return fail("forbidden", fmt.Sprintf("mutations[%d]: %s", i, err.Error()))
			}
		}
		if m.Op != "assert" {
			if code, aErr := refuseAppendOnly(inv, &m); aErr != nil {
				return fail(code, appendOnlyBatchMsg(i, aErr))
			}
		}
		physical := m.Table
		if inv.resolveTable != nil {
			physical = inv.resolveTable(m.Table)
		}
		tbl, err := quoteQualifiedTable(physical)
		if err != nil {
			return fail("invalid_request", fmt.Sprintf("mutations[%d]: %s", i, err.Error()))
		}
		data, err := decodeDataMutateCols(m.Data)
		if err != nil {
			return fail("invalid_request", fmt.Sprintf("mutations[%d]: data: %s", i, err.Error()))
		}
		inc, err := decodeDataMutateCols(m.Inc)
		if err != nil {
			return fail("invalid_request", fmt.Sprintf("mutations[%d]: inc: %s", i, err.Error()))
		}
		for col, v := range inc {
			switch v.(type) {
			case int64, float64:
			default:
				return fail("invalid_request",
					fmt.Sprintf("mutations[%d]: inc.%s must be a number", i, col))
			}
			if _, dup := data[col]; dup {
				return fail("invalid_request",
					fmt.Sprintf("mutations[%d]: column %q present in both data and inc", i, col))
			}
		}
		prepared[i] = preparedMutation{req: &req.Mutations[i], data: data, inc: inc, tbl: tbl}
	}

	execCtx, cancel := context.WithTimeout(ctx, dataBatchDeadline)
	defer cancel()

	work, rollbackScope, commitScope, bErr := beginMutationScope(inv, execCtx)
	if bErr != nil {
		return fail("db_error", bErr.Error())
	}

	var keyHash, requestHash string
	if req.OperationKey != "" {
		identity, _ := json.Marshal([]string{"data_batch/v1", orgID.String(), addonKey, req.OperationKey})
		keyHash = fmt.Sprintf("batch:%x", sha256.Sum256(identity))
		// Hash the complete JSON request, normalized for object key order and whitespace.
		var canonical any
		decoder := json.NewDecoder(strings.NewReader(string(reqJSON)))
		decoder.UseNumber()
		if err := decoder.Decode(&canonical); err != nil {
			rollbackScope()
			return fail("invalid_request", err.Error())
		}
		owner, ownerSet := dynamic.OwnerScopeFromContext(ctx)
		entity, entitySet := dynamic.EntityScopeFromContext(ctx)
		body, _ := json.Marshal([]any{canonical, dynamic.ActorIDFromContext(ctx), dynamic.BranchIDFromContext(ctx), ownerSet, owner, entitySet, entity})
		requestHash = fmt.Sprintf("%x", sha256.Sum256(body))
		now := time.Now().UTC()
		claim := work.Exec(`INSERT INTO `+idempotency.GormStoreTable+` (key_hash,status,status_code,content_type,body,lock_token,expires_at,created_at,updated_at) VALUES (?, 'pending', 0, ?, NULL, '', ?, ?, ?) ON CONFLICT (key_hash) DO NOTHING`, keyHash, requestHash, time.Date(9999, 1, 1, 0, 0, 0, 0, time.UTC), now, now)
		if claim.Error != nil {
			rollbackScope()
			return fail("db_error", claim.Error.Error())
		}
		if claim.RowsAffected == 0 {
			var saved struct {
				Status      string
				ContentType string
				Body        []byte
			}
			q := work.Raw(`SELECT status, content_type, body FROM `+idempotency.GormStoreTable+` WHERE key_hash = ?`, keyHash).Scan(&saved)
			if q.Error != nil || q.RowsAffected != 1 {
				rollbackScope()
				return fail("db_error", "cannot read operation result")
			}
			if saved.ContentType != requestHash {
				rollbackScope()
				return fail("idempotency_conflict", "operation_key already used with different content")
			}
			if saved.Status != "done" || len(saved.Body) == 0 {
				rollbackScope()
				return fail("db_error", "operation result is unavailable")
			}
			if err := commitScope(); err != nil {
				return fail("db_error", err.Error())
			}
			return saved.Body
		}
	}

	if reservation != nil {
		if code, err := lockCommerceReservation(work, inv, reservation); err != nil {
			rollbackScope()
			return fail(code, err.Error())
		}
	}
	if reservations != nil {
		if code, err := lockCommerceReservationsV2(work, inv, reservations); err != nil {
			rollbackScope()
			return fail(code, err.Error())
		}
	}
	ownerPol := inv.ownerPolicyFor(ctx)
	now := time.Now().UTC()
	results := make([]*mutationResult, len(prepared))
	for i, p := range prepared {
		if p.req.Op == "create" && p.data == nil {
			p.data = map[string]any{}
		}
		if code, sErr := stampCreateSequences(execCtx, inv, work, orgID, p.req, p.data); sErr != nil {
			rollbackScope()
			return fail(code, fmt.Sprintf("mutations[%d]: %s", i, sErr.Error()))
		}
		if code, sErr := stampCreate(execCtx, inv, work, orgID, p.req, p.data); sErr != nil {
			rollbackScope()
			return fail(code, fmt.Sprintf("mutations[%d]: %s", i, sErr.Error()))
		}
		if code, cErr := checkCreate(execCtx, inv, work, orgID, p.req, p.data); cErr != nil {
			rollbackScope()
			return fail(code, fmt.Sprintf("mutations[%d]: %s", i, cErr.Error()))
		}
		res, code, mErr := applyMutation(work, p.req, p.data, p.inc, orgID, p.tbl, now, dynamic.ActorIDFromContext(ctx), dynamic.BranchIDFromContext(ctx), stageFor(inv, p.req.Table, p.req.Model), stagePolicyFor(execCtx, inv, addonKey, orgID, p.req), extensionsFor(inv, p.req.Table, p.req.Model), updateStampFor(execCtx, inv, work, orgID, p.req), ownerPol)
		if mErr != nil {
			rollbackScope()
			return withApprovalDetail(dataMutateFailDB(inv, addonKey, code, p.req.Table, mErr, orgID, start, dynamic.CorrelationIDFromContext(ctx), true, fmt.Sprintf("mutations[%d]: ", i), fail), mErr)
		}
		// Declarative guards (Host.WithMutationGuard) check the post-mutation
		// row inside the shared transaction — one violated constraint rolls the
		// ENTIRE batch back. Deletes are exempt (no resulting row state).
		if inv.mutationGuard != nil && res.action != "deleted" && res.action != "asserted" {
			if gErr := inv.mutationGuard(WithOrgID(execCtx, orgID), p.req.Table, res.after); gErr != nil {
				rollbackScope()
				return withApprovalDetail(fail(guardErrCode(gErr), fmt.Sprintf("mutations[%d]: %s", i, gErr.Error())), gErr)
			}
		}
		// Declarative compute (Host.WithMutationCompute): maintain the
		// manifest-declared aggregates over the mutated table in the shared
		// transaction. Runs for deletes too, with the pre-delete row (see
		// data_mutate). A failure rolls the ENTIRE batch back.
		if inv.mutationCompute != nil && res.action != "asserted" {
			computeRow := res.after
			if res.action == "deleted" {
				computeRow = res.before
			}
			computeCtx := execCtx
			if res.action != "deleted" {
				computeCtx = dynamic.WithBeforeRow(execCtx, res.before) // so cross-record rules see what changed
			}
			if cErr := inv.mutationCompute(computeCtx, work, orgID, p.req.Table, res.action, computeRow); cErr != nil {
				rollbackScope()
				return fail(computeErrCode(cErr), fmt.Sprintf("mutations[%d]: %s", i, cErr.Error()))
			}
		}
		results[i] = res
	}

	// Persist the exact success response before commit, together with the writes.
	rows := make([]dataBatchRow, len(results))
	for i, res := range results {
		m := prepared[i].req
		rows[i] = dataBatchRow{ID: res.rowID, Model: m.Model, Action: res.action, Before: res.before, After: res.after}
		if m.Returning != nil && !*m.Returning {
			rows[i].After = nil
		}
	}
	env, _ := json.Marshal(map[string]any{"success": true, "data": map[string]any{"count": len(rows), "results": rows}, "meta": dataBatchMeta(addonKey, orgID, start, dynamic.CorrelationIDFromContext(ctx))})
	if len(env) > dataBatchMaxRespBytes {
		slim := make([]dataBatchRow, len(rows))
		for i, r := range rows {
			slim[i] = dataBatchRow{ID: r.ID, Model: r.Model, Action: r.Action}
		}
		meta := dataBatchMeta(addonKey, orgID, start, dynamic.CorrelationIDFromContext(ctx))
		meta["truncated"] = true
		env, _ = json.Marshal(map[string]any{"success": true, "data": map[string]any{"count": len(slim), "results": slim}, "meta": meta})
	}
	if keyHash != "" {
		result := work.Exec(`UPDATE `+idempotency.GormStoreTable+` SET status = 'done', status_code = 200, body = ?, updated_at = ? WHERE key_hash = ? AND status = 'pending'`, env, time.Now().UTC(), keyHash)
		if result.Error != nil || result.RowsAffected != 1 {
			rollbackScope()
			return fail("db_error", "cannot persist operation result")
		}
	}
	if err := commitScope(); err != nil {
		return fail("db_error", err.Error())
	}

	// Post-commit canonical events — the bus sees only committed state. One
	// event per row; namespace prefers model owner (see data_mutate).
	// Publish errors are logged and swallowed: the data is committed, its
	// side-effects must not undo it.
	for i, res := range results {
		if res.action == "asserted" {
			continue
		}
		m := prepared[i].req
		eventAddon := canonicalEventAddon(inv, m.Model, addonKey)
		event := fmt.Sprintf("%s.%s.%s", eventAddon, m.Model, res.action)
		payload := &dynamic.CanonicalEvent{
			ID: res.rowID,
			// Un uuid por publicación, mismo motivo que en datamutate.go: sin
			// él el despachador cae a la huella del payload, y en un batch el
			// riesgo es mayor porque dos entradas del MISMO lote pueden tocar
			// filas distintas con contenido idéntico salvo el id — que sí
			// entra en la huella, pero no es una garantía que este camino
			// deba apoyar en el contenido. Ver #325.
			OccurrenceID:  uuid.NewString(),
			Model:         m.Model,
			Action:        res.action,
			ActorID:       dynamic.ActorIDFromContext(ctx),
			BranchID:      dynamic.EventBranchID(ctx, res.before, res.after),
			AddonKey:      eventAddon,
			CorrelationID: dynamic.CorrelationIDFromContext(ctx),
			Before:        projectEventRow(inv, m.Table, res.before),
			After:         projectEventRow(inv, m.Table, res.after),
		}
		if err := inv.bus.Publish(dynamic.WithoutStageAuthority(ctx), "kernel", event, orgID, payload); err != nil && inv.logger != nil {
			inv.logger.Printf("metacore.wasm data_batch publish_error addon=%s event=%s err=%v",
				eventAddon, event, err)
		}
	}
	return env
}

func dataBatchMeta(addonKey string, orgID uuid.UUID, start time.Time, correlationID string) map[string]any {
	meta := map[string]any{
		"addon":           addonKey,
		"durationMs":      time.Since(start).Milliseconds(),
		"envelopeVersion": DataBatchEnvelopeVersion,
	}
	if orgID != uuid.Nil {
		meta["orgId"] = orgID.String()
	}
	if id := strings.TrimSpace(correlationID); id != "" {
		meta["correlation_id"] = id
	}
	return meta
}

// dataBatchErr builds the failure envelope. `code` is one of: forbidden |
// not_found | invalid_request | bus_unavailable | db_error. On a per-row
// failure the message is prefixed with the offending `mutations[i]` index.
// correlationID is copied onto error and meta only when the caller already
// has one; this helper does not mint an id.
func dataBatchErr(addonKey, code, message string, orgID uuid.UUID, start time.Time, correlationID string) []byte {
	errBody := hostErrorBody(code, message)
	if id := strings.TrimSpace(correlationID); id != "" {
		errBody["correlation_id"] = id
	}
	b, _ := json.Marshal(map[string]any{
		"success": false,
		"error":   errBody,
		"meta":    dataBatchMeta(addonKey, orgID, start, correlationID),
	})
	return b
}
