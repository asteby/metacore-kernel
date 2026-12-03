package wasm

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/asteby/metacore-kernel/dynamic"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

// data_mutate host import limits. Request/deadline/response mirror db_exec
// (docs/wasm-abi.md § 10.5) per the frozen contract — request cap is 64 KiB
// because the payload carries column data, not just SQL text.
const (
	dataMutateMaxReqBytes  = 64 * 1024
	dataMutateMaxRespBytes = 8 * 1024 * 1024
	dataMutateDeadline     = 5 * time.Second
)

// DataMutateEnvelopeVersion is the wire-format version of the JSON envelope
// returned by the `metacore_host.data_mutate` import — the canonical
// `{success, data, meta}` shape documented in docs/wasm-abi.md § 14.
const DataMutateEnvelopeVersion = 1

// dataMutateRequest is the guest-supplied JSON request. `organization_id`
// is deliberately absent: tenant scope ALWAYS comes from the invocation
// context (same rule as event_emit), never from the guest.
type dataMutateRequest struct {
	Op             string                     `json:"op"`              // create | update | delete
	Table          string                     `json:"table"`           // logical, unqualified
	Model          string                     `json:"model"`           // canonical ModelKey → CanonicalEvent.Model
	ID             string                     `json:"id"`              // required for update/delete; optional on create
	Data           map[string]json.RawMessage `json:"data"`            // create: columns; update: absolute SETs
	Inc            map[string]json.RawMessage `json:"inc"`             // update only: SET col = col + delta (atomic)
	Expect         map[string]json.RawMessage `json:"expect"`          // update only: atomic equality preconditions
	RequireFuture  string                     `json:"require_future"`  // PostgreSQL timestamptz column, checked at mutation
	RequireExpired string                     `json:"require_expired"` // PostgreSQL timestamptz column, update only
	Returning      *bool                      `json:"returning"`
}

// dataMutateIdentRe is the shape every logical table / column name must
// match before it is interpolated (quoted) into SQL. Postgres identifiers
// are capped at 63 bytes; lowercase snake_case is the kernel-wide column
// convention (manifest v3 enforces it at publish time — this is the
// runtime twin, defense in depth like SeedForOrg's declared-column gate).
var dataMutateIdentRe = regexp.MustCompile(`^[a-z_][a-z0-9_]{0,62}$`)

// dataMutateReservedCols are host-stamped columns a guest may never supply
// through data/inc: `organization_id` is the tenant boundary, `id` rides on
// the top-level request field, and the timestamps are stamped by the host.
// Before validation, a create's data.id is lifted to the request and a
// data.organization_id equal to the invocation org is dropped (see
// liftGuestCreateID / stripGuestOrgID); what reaches here is rejected.
var dataMutateReservedCols = map[string]bool{
	"id":              true,
	"organization_id": true,
	"created_at":      true,
	"updated_at":      true,
	"deleted_at":      true,
	// Audit who-columns (docs/audit-columns.md): stamped by the host from the
	// invocation actor (dynamic.SystemActorID when there is none), never by the
	// guest.
	"created_by_id": true,
	"updated_by_id": true,
	"deleted_by_id": true,
}

// executeDataMutate is the inner pure-Go path the `metacore_host.data_mutate`
// import calls into. It performs ONE org-scoped row mutation (create / update
// / delete) on the logical table named by the guest and — after the commit —
// publishes the matching *dynamic.CanonicalEvent on the host bus. All
// failures surface inside the JSON envelope; the function never returns an
// error (wire shape: `{success, data, meta}` — docs/wasm-abi.md § 14).
//
// Transaction shape: data_mutate ALWAYS opens its own short-lived transaction
// on inv.db — it never piggy-backs on an action handler's open tx (unlike
// db_exec). The canonical event must describe COMMITTED state; publishing
// from inside a caller-owned transaction would emit phantom events when the
// surrounding action rolls back, so the import owns its commit boundary.
//
// Table resolution: the physical table comes from the host-injected
// TableResolver (Host.WithTableResolver) — the same resolution the embedding
// host's dynamic CRUD runtime uses (in ops: unqualified → public.*). It
// deliberately does NOT use the addon-schema search_path that db_exec sets:
// writing into addon_<key>.* would be invisible to the live UI data.
func executeDataMutate(ctx context.Context, inv *invocation, reqJSON []byte) []byte {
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
		return dataMutateErr(addonKey, code, msg, orgID, start, dynamic.CorrelationIDFromContext(ctx))
	})

	if inv == nil {
		return fail("invalid_request", "invocation context missing")
	}
	if len(reqJSON) == 0 {
		return fail("invalid_request", "empty request")
	}
	if len(reqJSON) > dataMutateMaxReqBytes {
		return fail("invalid_request",
			fmt.Sprintf("request exceeds %d byte cap", dataMutateMaxReqBytes))
	}

	var req dataMutateRequest
	if err := json.Unmarshal(reqJSON, &req); err != nil {
		return fail("invalid_request", "malformed request JSON: "+err.Error())
	}
	if req.Op == "assert" {
		return fail("invalid_request", "assert is only available within data_batch")
	}
	// Guests used to put the deterministic row id in data.id. The contract
	// stamps id on the request field (and rejects it in data). Lift it so a
	// create does not die as invalid_request after a marketplace upgrade —
	// that failure used to be marked delivered and left no work order in prod.
	if liftGuestCreateID(&req) && inv.logger != nil {
		inv.logger.Printf("metacore.wasm data_mutate WARN host_stamped_ignored addon=%s table=%s col=id reason=lifted_to_request",
			addonKey, req.Table)
	}
	// organization_id is the tenant boundary and is always stamped from the
	// invocation. A guest echoing its OWN org is harmless: drop it with a
	// warning instead of failing the whole write (that failure killed caja's
	// AR queue, addons#1735). A DIFFERENT org is a cross-tenant attempt and is
	// refused; the guest value is never used either way.
	stripped, oErr := stripGuestOrgID(&req, orgID)
	if oErr != nil {
		if inv.logger != nil {
			inv.logger.Printf("metacore.wasm data_mutate WARN cross_tenant_rejected addon=%s table=%s org=%s err=%v",
				addonKey, req.Table, orgID, oErr)
		}
		return fail("forbidden", oErr.Error())
	}
	if stripped && inv.logger != nil {
		inv.logger.Printf("metacore.wasm data_mutate WARN host_stamped_ignored addon=%s table=%s col=organization_id reason=matches_invocation_org",
			addonKey, req.Table)
	}
	if err := canonicalizeModel(inv, &req); err != nil {
		return fail("invalid_request", err.Error())
	}
	exts := extensionsFor(inv, req.Table, req.Model)
	if err := explodeExtensionObjects(exts, req.Data); err != nil {
		return fail("invalid_request", err.Error())
	}
	if err := explodeExtensionObjects(exts, req.Inc); err != nil {
		return fail("invalid_request", err.Error())
	}
	if err := validateDataMutateRequest(&req, exts); err != nil {
		return fail("invalid_request", err.Error())
	}

	// The canonical event is the reason this import exists — without a bus
	// the mutation must not run at all (fail-fast, before any DB work).
	if inv.bus == nil {
		return fail("bus_unavailable", "host has no events.Bus configured")
	}
	if orgID == uuid.Nil {
		return fail("invalid_request", "invocation has no bound orgID")
	}

	// Capability gate: db:write on the LOGICAL table name, same enforcer as
	// db_exec. A nil-lookup (unregistered addon) is denied in enforce mode.
	if inv.enforcer != nil {
		if err := inv.enforcer.CheckCapability(addonKey, "db:write", req.Table); err != nil {
			return fail("forbidden", err.Error())
		}
	}

	// Resolve logical → physical via the embedder's resolver; identity when
	// none was injected.
	physical := req.Table
	if inv.resolveTable != nil {
		physical = inv.resolveTable(req.Table)
	}
	tbl, err := quoteQualifiedTable(physical)
	if err != nil {
		return fail("invalid_request", err.Error())
	}

	// Decode column values with the same driver-friendly conversion db_exec
	// args use (json.Number → int64/float64, $uuid/$ts/$bytes markers).
	data, err := decodeDataMutateCols(req.Data)
	if err != nil {
		return fail("invalid_request", "data: "+err.Error())
	}
	inc, err := decodeDataMutateCols(req.Inc)
	if err != nil {
		return fail("invalid_request", "inc: "+err.Error())
	}
	for col, v := range inc {
		switch v.(type) {
		case int64, float64:
		default:
			return fail("invalid_request",
				fmt.Sprintf("inc.%s must be a number", col))
		}
		if _, dup := data[col]; dup {
			return fail("invalid_request",
				fmt.Sprintf("column %q present in both data and inc", col))
		}
	}

	if inv.db == nil {
		return fail("db_error", "host has no *gorm.DB configured")
	}
	if code, aErr := refuseAppendOnly(inv, &req); aErr != nil {
		return fail(code, aErr.Error())
	}

	execCtx, cancel := context.WithTimeout(ctx, dataMutateDeadline)
	defer cancel()

	work, rollback, commit, bErr := beginMutationScope(inv, execCtx)
	if bErr != nil {
		return fail("db_error", bErr.Error())
	}

	now := time.Now().UTC()
	if req.Op == "create" && data == nil {
		data = map[string]any{}
	}
	if code, sErr := stampCreateSequences(execCtx, inv, work, orgID, &req, data); sErr != nil {
		rollback()
		return fail(code, sErr.Error())
	}
	if code, sErr := stampCreate(execCtx, inv, work, orgID, &req, data); sErr != nil {
		rollback()
		return fail(code, sErr.Error())
	}
	if code, cErr := checkCreate(execCtx, inv, work, orgID, &req, data); cErr != nil {
		rollback()
		return fail(code, cErr.Error())
	}
	if code, eErr := checkEntityWrite(ctx, inv, addonKey, req.Table, orgID, data); eErr != nil {
		rollback()
		return fail(code, eErr.Error())
	}
	res, code, mErr := applyMutation(work, &req, data, inc, orgID, tbl, now, dynamic.ActorIDFromContext(ctx), dynamic.BranchIDFromContext(ctx), stageFor(inv, req.Table, req.Model), stagePolicyFor(execCtx, inv, addonKey, orgID, &req), exts, updateStampFor(execCtx, inv, work, orgID, &req), inv.ownerPolicyFor(ctx))
	if mErr != nil {
		rollback()
		// A write to an absent table/column is `source_unavailable`, never a
		// silent no-op (DISENO-DEGRADACION §B.1); every other failure is as before.
		return withApprovalDetail(dataMutateFailDB(inv, addonKey, code, req.Table, mErr, orgID, start, dynamic.CorrelationIDFromContext(ctx), false, "", fail), mErr)
	}
	action, rowID, before, after := res.action, res.rowID, res.before, res.after

	// Declarative guards (Host.WithMutationGuard) evaluate the post-mutation
	// row INSIDE the transaction, so a violated constraint (stock.quantity >= 0)
	// rolls the write back exactly like on the Service.Create/Update path.
	// Deletes are exempt: guards predicate over resulting row state.
	if inv.mutationGuard != nil && action != "deleted" {
		if gErr := inv.mutationGuard(WithOrgID(execCtx, orgID), req.Table, after); gErr != nil {
			rollback()
			return withApprovalDetail(fail(guardErrCode(gErr), gErr.Error()), gErr)
		}
	}

	// Declarative compute (Host.WithMutationCompute): maintain the aggregates
	// the manifest declares over this table — same pass dynamic.Service runs on
	// its CRUD — inside the transaction, so the parent rollup commits with the
	// child write instead of drifting (ops#1403). Deletes DO run it, with the
	// pre-delete row: the row is already gone from `work`, so the recomputed
	// aggregate excludes it and a removed child correctly lowers the parent.
	if inv.mutationCompute != nil {
		computeRow := after
		if action == "deleted" {
			computeRow = before
		}
		computeCtx := execCtx
		if action != "deleted" {
			computeCtx = dynamic.WithBeforeRow(execCtx, before) // so cross-record rules see what changed
		}
		if cErr := inv.mutationCompute(computeCtx, work, orgID, req.Table, action, computeRow); cErr != nil {
			rollback()
			return fail(computeErrCode(cErr), cErr.Error())
		}
	}

	if err := commit(); err != nil {
		return fail("db_error", err.Error())
	}

	// Post-commit canonical event — the bus sees only committed state.
	// Producer is "kernel" (trusted host bookkeeping). Namespace prefers the
	// MODEL OWNER (Host.WithModelOwner) so cross-addon writes — e.g. warehouse
	// updating customers.SalesReturn — still fire `<owner>.Model.action`
	// subscribers, matching dynamic.Service.publishCanonical. Falls back to
	// the CALLER addon when no owner is resolved. The write was already gated
	// by db:write; requiring a separate event:emit would break the import.
	// Publish errors are logged and swallowed: the data is committed,
	// side-effects must not undo it.
	eventAddon := canonicalEventAddon(inv, req.Model, addonKey)
	event := fmt.Sprintf("%s.%s.%s", eventAddon, req.Model, action)
	payload := &dynamic.CanonicalEvent{
		ID: rowID,
		// Un uuid por PUBLICACIÓN, igual que dynamic.publishCanonical (#322).
		// Sin él, el despachador cae a su huella sha256 del payload, que
		// distingue dos escrituras sólo porque `after` trae `updated_at`: una
		// garantía por CONTENIDO, no por diseño. El guest no está obligado a
		// que su `after` cambie, así que dos data_mutate convergentes podrían
		// colapsar en una sola entrega — el bug de #321 otra vez, por este
		// camino. Con el id explícito la idempotencia es incondicional.
		// Esto NO da durabilidad: este camino sigue sin outbox (ver #325).
		OccurrenceID: uuid.NewString(),
		Model:        req.Model,
		Action:       action,
		// ActorID rides in from the delivery ctx (the dispatcher re-attaches
		// the originating event's actor): the human whose action caused this
		// chain, so the audit trail never shows an anonymous system actor for
		// a user-driven side effect.
		ActorID:       dynamic.ActorIDFromContext(ctx),
		BranchID:      dynamic.EventBranchID(ctx, before, after),
		AddonKey:      eventAddon,
		CorrelationID: dynamic.CorrelationIDFromContext(ctx),
		Before:        projectEventRow(inv, req.Table, before),
		After:         projectEventRow(inv, req.Table, after),
	}
	if err := inv.bus.Publish(dynamic.WithoutStageAuthority(ctx), "kernel", event, orgID, payload); err != nil && inv.logger != nil {
		inv.logger.Printf("metacore.wasm data_mutate publish_error addon=%s event=%s err=%v",
			eventAddon, event, err)
	}

	dataOut := map[string]any{
		"id":     rowID,
		"before": before,
		"after":  after,
	}
	if req.Returning != nil && !*req.Returning {
		// `returning:false` trims the (potentially large) after row from the
		// RESPONSE only — the canonical event always carries the full rows.
		dataOut["after"] = nil
	}
	env, _ := json.Marshal(map[string]any{
		"success": true,
		"data":    dataOut,
		"meta":    dataMutateMeta(addonKey, orgID, start, dynamic.CorrelationIDFromContext(ctx)),
	})
	if len(env) > dataMutateMaxRespBytes {
		return fail("db_error", "response exceeds size cap")
	}
	return env
}

// canonicalEventAddon picks the addon namespace for a data_mutate/data_batch
// post-commit event. Prefers Host.WithModelOwner(model) when set so cross-addon
// writes fire the owning addon's lifecycle subscribers; otherwise the caller.
func canonicalEventAddon(inv *invocation, model, callerAddon string) string {
	if inv != nil && inv.modelOwner != nil && model != "" {
		if owner := inv.modelOwner(model); owner != "" {
			return owner
		}
	}
	return callerAddon
}

// mutationResult is the committed-state snapshot applyMutation hands back so
// the caller can build the canonical event (data_mutate) or accumulate a
// per-row result set (data_batch).
type mutationResult struct {
	action string // created | updated | deleted
	rowID  string
	before map[string]any
	after  map[string]any
}

// applyMutation executes ONE decoded mutation (create/update/delete) on the
// already-open transaction `work`. It NEVER commits or rolls back — the caller
// owns the transaction boundary, which is what lets data_batch run many
// mutations under a single commit. On failure it returns a stable error code
// (db_error | not_found) alongside the error so the caller can surface it in
// the JSON envelope; `data`/`inc` are the pre-decoded column maps and `tbl` is
// the already-quoted physical table. `actorID` is the acting user carried by
// the invocation context ("" for pure system work): a create stamps it into
// created_by_id when the table has that column, so rows born from a
// user-driven side effect (a transfer's destination stock row) show the human
// behind the chain instead of a permanent "N/A". `branchID` is the caller's
// active branch (dynamic.BranchIDFromContext, "" when none): a create into a
// table with a branch_id column that the guest left empty takes it, the same
// stamp the host's CRUD create applies from the branch switcher.
// stageFor resolves the invocation's stage machine for this write. A nil
// resolver (host did not call WithStageMachine) leaves the write ungated.
func stageFor(inv *invocation, table, model string) *dynamic.StageMachine {
	if inv == nil || inv.stageMachine == nil {
		return nil
	}
	return inv.stageMachine(table, model)
}

func applyMutation(work *gorm.DB, req *dataMutateRequest, data, inc map[string]any, orgID uuid.UUID, tbl string, now time.Time, actorID, branchID string, stage *dynamic.StageMachine, stagePol stagePolicyFn, exts []dynamic.ExtensionTable, updStamp func(before, data, inc map[string]any) (string, error), own ownerPolicy) (*mutationResult, string, error) {
	out := &mutationResult{rowID: req.ID}
	if (req.RequireFuture != "" || req.RequireExpired != "") && work.Dialector.Name() != "postgres" {
		return nil, "invalid_request", fmt.Errorf("time preconditions require PostgreSQL")
	}
	// "<Ext>.<col>" leaves the owner INSERT/UPDATE and is written to the
	// extension table after the owner row exists. Validation already proved
	// each prefixed name is a declared writable column.
	extData, extInc := partitionExtensionCols(exts, data, inc)
	switch req.Op {
	case "assert":
		if work.Dialector.Name() != "postgres" {
			return nil, "invalid_request", fmt.Errorf("assert requires PostgreSQL")
		}
		columns, err := tableColumns(work, tbl)
		if err != nil {
			return nil, "db_error", baseProbeErr(err)
		}
		scope, err := resolveOrgScope(work, tbl, columns, own)
		if err != nil {
			return nil, "db_error", err
		}
		expected, err := decodeDataMutateCols(req.Expect)
		if err != nil {
			return nil, "invalid_request", err
		}
		stmt := fmt.Sprintf("SELECT * FROM %s WHERE id = $1 AND %s", tbl, scope.predicate("$2"))
		args := []any{out.rowID, orgID}
		for _, col := range sortedRawCols(req.Expect) {
			if expected[col] == nil {
				stmt += " AND " + quoteIdent(col) + " IS NULL"
			} else {
				args = append(args, expected[col])
				stmt += fmt.Sprintf(" AND %s = $%d", quoteIdent(col), len(args))
			}
		}
		matched, err := queryOneRow(work, stmt+" FOR UPDATE", args...)
		if err != nil {
			return nil, "db_error", err
		}
		if matched == nil {
			return nil, "condition_failed", fmt.Errorf("assert precondition did not match")
		}
		out.action = "asserted"
		return out, "", nil
	case "create":
		// Placement into the lifecycle: an undeclared initial stage is the
		// same refusal Update would return. Runs before any INSERT.
		if err := dynamic.GateWrite(stage, nil, data, nil); err != nil {
			return nil, "invalid_transition", err
		}
		out.action = "created"
		if out.rowID == "" {
			out.rowID = uuid.NewString()
		}
		cols := make([]string, 0, len(data)+5)
		vals := map[string]any{
			"id":         out.rowID,
			"created_at": now,
			"updated_at": now,
		}
		// ONE zero-row probe drives both host-stamped columns below. It used to
		// run only when an actor was present (for created_by_id); the tenant
		// column needs it too, so it is hoisted and shared rather than probed
		// twice.
		columns, err := tableColumns(work, tbl)
		if err != nil {
			return nil, "db_error", baseProbeErr(err)
		}

		// Data owner wall: a guest never sets data_owner_id (owner_scope.go).
		if err := own.guardOwnerInput(work, tbl, columns, data, inc, nil); err != nil {
			return nil, ownerCode(err), err
		}

		// Tenant column, when the table has one. A CHILD table (a document's
		// line items) does not: inserting organization_id there died with 42703.
		// Omitting it is only half the fix — a row with no tenant column of its
		// own belongs to an organization solely through its parent, so that link
		// is verified before the INSERT (datamutate_orgscope.go). Tables WITH the
		// column keep exactly the behaviour they had.
		if columns["organization_id"] {
			vals["organization_id"] = orgID
		} else if err := verifyChildCreateTenancy(work, tbl, data, orgID, own); err != nil {
			var unverifiable *errChildCreateUnverifiable
			if errors.As(err, &unverifiable) {
				return nil, "forbidden", err
			}
			return nil, "db_error", err
		}

		// Audit columns: when/who of the creation, only for the columns the
		// table has (an append-only ledger has no updated_*). The actor is the
		// invocation's user, or dynamic.SystemActorID for unattended work
		// (schedules, webhooks, connectors).
		actor := dynamic.ActorOrSystem(actorID)
		// An append-only ledger table has created_at but no updated_at (audit
		// standard): drop the stamp instead of failing the INSERT. A probe that
		// shows neither column is treated as "unknown" and keeps the legacy
		// stamp.
		if columns[dynamic.ColCreatedAt] && !columns[dynamic.ColUpdatedAt] {
			delete(vals, dynamic.ColUpdatedAt)
		}
		for _, c := range []string{dynamic.ColCreatedByID, dynamic.ColUpdatedByID} {
			if columns[c] {
				vals[c] = actor
			}
		}
		if _, err := uuid.Parse(branchID); err == nil && columns["branch_id"] && blankValue(data["branch_id"]) {
			vals["branch_id"] = branchID
		}
		for c, v := range data {
			if _, stamped := vals[c]; stamped && c == "branch_id" {
				continue
			}
			vals[c] = v
		}
		ownerID, oErr := own.stampOwner(work, tbl, columns)
		if oErr != nil {
			return nil, ownerCode(oErr), oErr
		}
		if ownerID != "" {
			vals[ownerColumn] = ownerID
		}
		for c := range vals {
			cols = append(cols, c)
		}
		sort.Strings(cols)
		quoted := make([]string, len(cols))
		marks := make([]string, len(cols))
		args := make([]any, len(cols))
		for i, c := range cols {
			quoted[i] = quoteIdent(c)
			marks[i] = fmt.Sprintf("$%d", i+1)
			args[i] = vals[c]
		}
		stmt := fmt.Sprintf("INSERT INTO %s (%s) VALUES (%s) RETURNING *",
			tbl, strings.Join(quoted, ", "), strings.Join(marks, ", "))
		after, err := queryOneRow(work, stmt, args...)
		if err != nil {
			return nil, "db_error", err
		}
		if after == nil {
			return nil, "db_error", fmt.Errorf("INSERT returned no row")
		}
		if req.RequireFuture != "" {
			col := quoteIdent(req.RequireFuture)
			check := fmt.Sprintf("SELECT * FROM %s WHERE id = $1 AND pg_typeof(%s) = 'timestamp with time zone'::regtype AND %s > clock_timestamp()", tbl, col, col)
			matched, err := queryOneRow(work, check, out.rowID)
			if err != nil {
				return nil, "db_error", err
			}
			if matched == nil {
				return nil, "condition_failed", fmt.Errorf("future time precondition did not match")
			}
		}
		if err := writeExtensions(work, exts, extData, extInc, out.rowID, orgID); err != nil {
			return nil, "db_error", err
		}
		mergeExtensionFields(after, extData, extInc)
		out.after = after

	case "update":
		out.action = "updated"
		// Tenant predicate. A child table has no organization_id of its own —
		// splicing it in died with 42703 — so it is scoped through its parent
		// exactly like the read path (dataquery_orgscope.go). A row whose parent
		// belongs to another organization simply does not match, so it reports
		// not_found: the same answer a foreign row already gets on a table WITH
		// the column, and it leaks no existence.
		columns, err := tableColumns(work, tbl)
		if err != nil {
			return nil, "db_error", baseProbeErr(err)
		}
		scope, err := resolveOrgScope(work, tbl, columns, own)
		if err != nil {
			return nil, "db_error", err
		}
		selectStmt := fmt.Sprintf("SELECT * FROM %s WHERE id = $1 AND %s", tbl, scope.predicate("$2"))
		if (len(req.Expect) > 0 || req.RequireFuture != "" || req.RequireExpired != "") && work.Dialector.Name() == "postgres" {
			selectStmt += " FOR UPDATE"
		}
		before, err := queryOneRow(work,
			selectStmt,
			out.rowID, orgID)
		if err != nil {
			return nil, "db_error", err
		}
		if before == nil {
			return nil, "not_found",
				fmt.Errorf("row %s not found in %s for this organization", out.rowID, req.Table)
		}
		if len(req.Expect) > 0 {
			expected, e := decodeDataMutateCols(req.Expect)
			if e != nil {
				return nil, "invalid_request", e
			}
			check := fmt.Sprintf("SELECT * FROM %s WHERE id = $1 AND %s", tbl, scope.predicate("$2"))
			args := []any{out.rowID, orgID}
			for _, col := range sortedRawCols(req.Expect) {
				if expected[col] == nil {
					check += " AND " + quoteIdent(col) + " IS NULL"
				} else {
					args = append(args, expected[col])
					check += fmt.Sprintf(" AND %s = $%d", quoteIdent(col), len(args))
				}
			}
			matched, e := queryOneRow(work, check, args...)
			if e != nil {
				return nil, "db_error", e
			}
			if matched == nil {
				return nil, "condition_failed", fmt.Errorf("update precondition did not match")
			}
		}
		out.before = before
		if err := own.guardOwnerInput(work, tbl, columns, data, inc, before); err != nil {
			return nil, ownerCode(err), err
		}
		// Stamp phase: snapshots follow a changed source, a changed covered
		// column drops the supervisor authorization. Before the UPDATE so the
		// stamped columns ride the same statement.
		if updStamp != nil {
			if code, sErr := updStamp(before, data, inc); sErr != nil {
				return nil, code, sErr
			}
		}
		// Same transition list Service.Update enforces. A disallowed move
		// never reaches the UPDATE.
		if err := dynamic.GateWrite(stage, before, data, inc); err != nil {
			return nil, "invalid_transition", err
		}
		// K3b: roles / approval / guard / requires_fields / locked stage, the
		// same policy Service.Update applies (Config.WasmStagePolicy).
		if err := stagePol.check("update", req.ID, before, data, inc); err != nil {
			return nil, stagePolicyCode(err), err
		}
		guardCol := req.RequireFuture
		if guardCol == "" {
			guardCol = req.RequireExpired
		}
		if guardCol != "" {
			if _, changed := data[guardCol]; changed {
				return nil, "invalid_request", fmt.Errorf("time guard column cannot be changed by update")
			}
			if _, changed := inc[guardCol]; changed {
				return nil, "invalid_request", fmt.Errorf("time guard column cannot be incremented")
			}
		}
		sets := make([]string, 0, len(data)+len(inc)+1)
		args := make([]any, 0, len(data)+len(inc)+3)
		n := 0
		for _, c := range sortedCols(data) {
			n++
			sets = append(sets, fmt.Sprintf("%s = $%d", quoteIdent(c), n))
			args = append(args, data[c])
		}
		for _, c := range sortedCols(inc) {
			n++
			q := quoteIdent(c)
			sets = append(sets, fmt.Sprintf("%s = %s + $%d", q, q, n))
			args = append(args, inc[c])
		}
		n++
		sets = append(sets, fmt.Sprintf(`"updated_at" = $%d`, n))
		args = append(args, now)
		if columns[dynamic.ColUpdatedByID] {
			n++
			sets = append(sets, fmt.Sprintf(`"updated_by_id" = $%d`, n))
			args = append(args, dynamic.ActorOrSystem(actorID))
		}
		stmt := fmt.Sprintf("UPDATE %s SET %s WHERE id = $%d AND %s",
			tbl, strings.Join(sets, ", "), n+1, scope.predicate(fmt.Sprintf("$%d", n+2)))
		args = append(args, out.rowID, orgID)
		expected, err := decodeDataMutateCols(req.Expect)
		if err != nil {
			return nil, "invalid_request", err
		}
		for _, col := range sortedRawCols(req.Expect) {
			value := expected[col]
			if value == nil {
				stmt += " AND " + quoteIdent(col) + " IS NULL"
			} else {
				args = append(args, value)
				stmt += fmt.Sprintf(" AND %s = $%d", quoteIdent(col), len(args))
			}
		}
		if req.RequireFuture != "" {
			col := quoteIdent(req.RequireFuture)
			stmt += fmt.Sprintf(" AND pg_typeof(%s) = 'timestamp with time zone'::regtype AND %s > clock_timestamp()", col, col)
		}
		if req.RequireExpired != "" {
			col := quoteIdent(req.RequireExpired)
			stmt += fmt.Sprintf(" AND pg_typeof(%s) = 'timestamp with time zone'::regtype AND %s <= clock_timestamp()", col, col)
		}
		stmt += " RETURNING *"
		after, err := queryOneRow(work, stmt, args...)
		if err != nil {
			return nil, "db_error", err
		}
		if after == nil {
			if len(req.Expect) > 0 || req.RequireFuture != "" || req.RequireExpired != "" {
				return nil, "condition_failed", fmt.Errorf("update precondition did not match")
			}
			return nil, "not_found",
				fmt.Errorf("row %s vanished during update in %s", out.rowID, req.Table)
		}
		if err := writeExtensions(work, exts, extData, extInc, out.rowID, orgID); err != nil {
			return nil, "db_error", err
		}
		mergeExtensionFields(after, extData, extInc)
		out.after = after

	case "delete":
		out.action = "deleted"
		// Same tenant predicate as update: plain column when the table has one,
		// parent EXISTS when it does not.
		columns, err := tableColumns(work, tbl)
		if err != nil {
			return nil, "db_error", baseProbeErr(err)
		}
		scope, err := resolveOrgScope(work, tbl, columns, own)
		if err != nil {
			return nil, "db_error", err
		}
		before, err := queryOneRow(work,
			fmt.Sprintf("SELECT * FROM %s WHERE id = $1 AND %s", tbl, scope.predicate("$2")),
			out.rowID, orgID)
		if err != nil {
			return nil, "db_error", err
		}
		if before == nil {
			return nil, "not_found",
				fmt.Errorf("row %s not found in %s for this organization", out.rowID, req.Table)
		}
		out.before = before
		if err := stagePol.check("delete", req.ID, before, nil, nil); err != nil {
			return nil, stagePolicyCode(err), err
		}
		// Soft delete when the table carries a deleted_at column — detected
		// from the snapshot's column set, so no information_schema round-trip.
		if deletedAt, soft := before["deleted_at"]; soft {
			if deletedAt != nil {
				return nil, "not_found",
					fmt.Errorf("row %s in %s is already deleted", out.rowID, req.Table)
			}
			// deleted_at + deleted_by_id (+ updated_*) in one statement; the
			// who-columns only when the table has them.
			actor := dynamic.ActorOrSystem(actorID)
			sets := []string{`"deleted_at" = $1`, `"updated_at" = $2`}
			args := []any{now, now}
			add := func(col string, v any) {
				args = append(args, v)
				sets = append(sets, fmt.Sprintf(`%s = $%d`, quoteIdent(col), len(args)))
			}
			if columns[dynamic.ColDeletedByID] {
				add(dynamic.ColDeletedByID, actor)
			}
			if columns[dynamic.ColUpdatedByID] {
				add(dynamic.ColUpdatedByID, actor)
			}
			args = append(args, out.rowID, orgID)
			res := work.Exec(fmt.Sprintf(
				`UPDATE %s SET %s WHERE id = $%d AND %s`,
				tbl, strings.Join(sets, ", "), len(args)-1, scope.predicate(fmt.Sprintf("$%d", len(args)))), args...)
			if res.Error != nil {
				return nil, "db_error", res.Error
			}
			if res.RowsAffected == 0 {
				return nil, "not_found",
					fmt.Errorf("row %s vanished during delete in %s", out.rowID, req.Table)
			}
		} else {
			res := work.Exec(fmt.Sprintf(
				"DELETE FROM %s WHERE id = $1 AND %s", tbl, scope.predicate("$2")),
				out.rowID, orgID)
			if res.Error != nil {
				return nil, "db_error", res.Error
			}
			if res.RowsAffected == 0 {
				return nil, "not_found",
					fmt.Errorf("row %s vanished during delete in %s", out.rowID, req.Table)
			}
		}
	}
	return out, "", nil
}

// validateDataMutateRequest applies the structural rules of the contract:
// op enum, identifier-shaped logical table, non-empty model, uuid ids, and
// the data/inc field matrix per op. Reserved (host-stamped) columns are
// rejected so the tenant boundary and the timestamps stay host-owned.
func validateDataMutateRequest(req *dataMutateRequest, exts []dynamic.ExtensionTable) error {
	if req.RequireExpired != "" {
		col := req.RequireExpired
		if req.RequireFuture != "" || req.Op != "update" || !dataMutateIdentRe.MatchString(col) || dataMutateReservedCols[col] || col == ownerColumn {
			return fmt.Errorf("require_expired requires one non-reserved column on update")
		}
		if _, changes := req.Data[col]; changes {
			return fmt.Errorf("require_expired column cannot be changed")
		}
		if _, changes := req.Inc[col]; changes {
			return fmt.Errorf("require_expired column cannot be incremented")
		}
	}
	if req.RequireFuture != "" {
		col := req.RequireFuture
		if (req.Op != "create" && req.Op != "update") || !dataMutateIdentRe.MatchString(col) || dataMutateReservedCols[col] || col == ownerColumn {
			return fmt.Errorf("require_future requires a non-reserved column on create or update")
		}
		if req.Op == "create" {
			var value string
			if json.Unmarshal(req.Data[col], &value) != nil {
				return fmt.Errorf("require_future create requires a timestamp string in data")
			}
			if _, err := time.Parse(time.RFC3339Nano, value); err != nil {
				return fmt.Errorf("require_future create requires an RFC3339 timestamp")
			}
		} else if _, changes := req.Data[col]; changes {
			return fmt.Errorf("require_future column cannot be changed by update")
		} else if _, changes := req.Inc[col]; changes {
			return fmt.Errorf("require_future column cannot be incremented")
		}
	}
	if req.Expect != nil {
		if (req.Op != "update" && req.Op != "assert") || len(req.Expect) == 0 {
			return fmt.Errorf("expect requires a non-empty object on update or assert")
		}
		for col, raw := range req.Expect {
			if !dataMutateIdentRe.MatchString(col) || (dataMutateReservedCols[col] && col != "deleted_at") || col == ownerColumn {
				return fmt.Errorf("invalid expect column %q", col)
			}
			var value any
			if err := json.Unmarshal(raw, &value); err != nil {
				return fmt.Errorf("invalid expect value for %q", col)
			}
			switch value.(type) {
			case nil, string, bool, float64:
			default:
				return fmt.Errorf("expect.%s must be a scalar or null", col)
			}
		}
	}
	switch req.Op {
	case "create", "update", "delete", "assert":
	default:
		return fmt.Errorf("op must be create|update|delete|assert (got %q)", req.Op)
	}
	if !dataMutateIdentRe.MatchString(req.Table) {
		return fmt.Errorf("table must be a logical unqualified identifier (got %q)", req.Table)
	}
	if strings.TrimSpace(req.Model) == "" {
		return fmt.Errorf("model is required")
	}
	switch req.Op {
	case "create":
		if req.ID != "" {
			if _, err := uuid.Parse(req.ID); err != nil {
				return fmt.Errorf("id is not a valid uuid: %v", err)
			}
		}
		if len(req.Inc) > 0 {
			return fmt.Errorf("inc is only valid on update")
		}
	case "update":
		if _, err := uuid.Parse(req.ID); err != nil {
			return fmt.Errorf("id is required and must be a valid uuid: %v", err)
		}
		if len(req.Data) == 0 && len(req.Inc) == 0 {
			return fmt.Errorf("update requires data and/or inc")
		}
	case "delete":
		if _, err := uuid.Parse(req.ID); err != nil {
			return fmt.Errorf("id is required and must be a valid uuid: %v", err)
		}
		if len(req.Data) > 0 || len(req.Inc) > 0 {
			return fmt.Errorf("delete takes no data/inc")
		}
	case "assert":
		if _, err := uuid.Parse(req.ID); err != nil {
			return fmt.Errorf("assert id is required and must be a valid uuid")
		}
		if len(req.Expect) == 0 || len(req.Data) > 0 || len(req.Inc) > 0 {
			return fmt.Errorf("assert requires expect and takes no data/inc")
		}
	}
	for col := range req.Data {
		if err := validateDataMutateCol(col, exts); err != nil {
			return err
		}
	}
	for col := range req.Inc {
		if err := validateDataMutateCol(col, exts); err != nil {
			return err
		}
	}
	return nil
}

func sortedRawCols(cols map[string]json.RawMessage) []string {
	keys := make([]string, 0, len(cols))
	for key := range cols {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

// liftGuestCreateID moves data.id onto the top-level request id on create.
// The host still stamps the column; the guest may only propose the uuid.
// Reports whether data carried an id.
func liftGuestCreateID(req *dataMutateRequest) bool {
	if req == nil || req.Op != "create" || req.Data == nil {
		return false
	}
	raw, ok := req.Data["id"]
	if !ok {
		return false
	}
	delete(req.Data, "id")
	if strings.TrimSpace(req.ID) != "" {
		return true
	}
	var id string
	if err := json.Unmarshal(raw, &id); err != nil {
		return true
	}
	req.ID = strings.TrimSpace(id)
	return true
}

// stripGuestOrgID removes data.organization_id when it names the invocation's
// org (reports true) and errors when it names any other org or is not a uuid
// string. Without a bound org nothing can match, so any value is refused.
// inc.organization_id is left for validateDataMutateCol to reject.
func stripGuestOrgID(req *dataMutateRequest, orgID uuid.UUID) (bool, error) {
	if req == nil || req.Data == nil {
		return false, nil
	}
	raw, ok := req.Data["organization_id"]
	if !ok {
		return false, nil
	}
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		return false, fmt.Errorf("data.organization_id must be the invocation org uuid")
	}
	guest, err := uuid.Parse(strings.TrimSpace(s))
	if err != nil || orgID == uuid.Nil || guest != orgID {
		return false, fmt.Errorf("data.organization_id does not match the invocation org (cross-tenant write refused)")
	}
	delete(req.Data, "organization_id")
	return true, nil
}

func validateDataMutateCol(col string, exts []dynamic.ExtensionTable) error {
	if _, _, ok := extColumn(exts, col); ok {
		if !extColumnWritable(exts, col) {
			return fmt.Errorf("column %q is host-managed", col)
		}
		return nil
	}
	if strings.Contains(col, ".") {
		return fmt.Errorf("unknown extension column %q", col)
	}
	if !dataMutateIdentRe.MatchString(col) {
		return fmt.Errorf("invalid column name %q", col)
	}
	if dataMutateReservedCols[col] {
		return fmt.Errorf("column %q is host-stamped and cannot be set by the guest", col)
	}
	return nil
}

// decodeDataMutateCols converts the raw JSON column map into driver-friendly
// Go values using the same scalar rules as db_exec args (docs/wasm-abi.md
// § 9.6): numbers ride as int64/float64 and the $uuid / $ts / $bytes markers
// decode to typed values. Any other object or array is a jsonb document and is
// bound as its JSON text.
func decodeDataMutateCols(raw map[string]json.RawMessage) (map[string]any, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	out := make(map[string]any, len(raw))
	for col, rv := range raw {
		dec := json.NewDecoder(strings.NewReader(string(rv)))
		dec.UseNumber()
		var v any
		if err := dec.Decode(&v); err != nil {
			return nil, fmt.Errorf("column %q: %w", col, err)
		}
		// A plain JSON object or array is a jsonb value: bind its JSON text
		// (Postgres casts text to jsonb on insert/update). Only the typed
		// markers ($uuid / $ts / $bytes) are decoded as scalars. Rejecting
		// nested values dead-lettered every channel_orders import with
		// `column "payload": unsupported object arg`.
		if isJSONBValue(v) {
			out[col] = string(rv)
			continue
		}
		dv, err := decodeOneDBArg(v)
		if err != nil {
			return nil, fmt.Errorf("column %q: %w", col, err)
		}
		out[col] = dv
	}
	return out, nil
}

// isJSONBValue reports whether a decoded data value is a JSON document to bind
// verbatim: any array, or an object that is not one of the typed-arg markers.
func isJSONBValue(v any) bool {
	switch t := v.(type) {
	case []any:
		return true
	case map[string]any:
		for _, marker := range []string{"$uuid", "$ts", "$bytes"} {
			if _, ok := t[marker]; ok && len(t) == 1 {
				return false
			}
		}
		return true
	}
	return false
}

// quoteQualifiedTable quotes a resolver-produced physical table name. The
// resolver may return either an unqualified name ("stock") or a
// schema-qualified one ("public.stock"); each part is quoted independently.
func quoteQualifiedTable(physical string) (string, error) {
	physical = strings.TrimSpace(physical)
	if physical == "" {
		return "", fmt.Errorf("table resolver returned an empty physical name")
	}
	parts := strings.Split(physical, ".")
	if len(parts) > 2 {
		return "", fmt.Errorf("invalid physical table name %q", physical)
	}
	for i, p := range parts {
		if p == "" {
			return "", fmt.Errorf("invalid physical table name %q", physical)
		}
		parts[i] = quoteIdent(p)
	}
	return strings.Join(parts, "."), nil
}

// queryOneRow runs stmt expecting zero or one row and returns it as a JSON
// friendly map (nil when no row matched). More than one row is a programming
// error upstream (ids are primary keys) — the extra rows are ignored.
func queryOneRow(work *gorm.DB, stmt string, args ...any) (map[string]any, error) {
	rows, err := work.Raw(stmt, args...).Rows()
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	row, err := scanSingleRow(rows)
	if err != nil {
		return nil, err
	}
	return row, rows.Err()
}

func scanSingleRow(rows *sql.Rows) (map[string]any, error) {
	if !rows.Next() {
		return nil, nil
	}
	cols, err := rows.Columns()
	if err != nil {
		return nil, err
	}
	vals := make([]any, len(cols))
	ptrs := make([]any, len(cols))
	for i := range vals {
		ptrs[i] = &vals[i]
	}
	if err := rows.Scan(ptrs...); err != nil {
		return nil, err
	}
	out := make(map[string]any, len(cols))
	for i, c := range cols {
		out[c] = jsonifyDBVal(vals[i])
	}
	return out, nil
}

func sortedCols(m map[string]any) []string {
	out := make([]string, 0, len(m))
	for c := range m {
		out = append(out, c)
	}
	sort.Strings(out)
	return out
}

func dataMutateMeta(addonKey string, orgID uuid.UUID, start time.Time, correlationID string) map[string]any {
	meta := map[string]any{
		"addon":           addonKey,
		"durationMs":      time.Since(start).Milliseconds(),
		"envelopeVersion": DataMutateEnvelopeVersion,
	}
	if orgID != uuid.Nil {
		meta["orgId"] = orgID.String()
	}
	if id := strings.TrimSpace(correlationID); id != "" {
		meta["correlation_id"] = id
	}
	return meta
}

// dataMutateErr builds the failure envelope per docs/wasm-abi.md § 14.5.
// `code` is one of: forbidden | not_found | invalid_request |
// bus_unavailable | db_error | constraint_violation | invalid_transition.
// correlationID is copied onto error and meta only when the caller already
// has one; this helper does not mint an id.
func dataMutateErr(addonKey, code, message string, orgID uuid.UUID, start time.Time, correlationID string) []byte {
	errBody := hostErrorBody(code, message)
	if id := strings.TrimSpace(correlationID); id != "" {
		errBody["correlation_id"] = id
	}
	b, _ := json.Marshal(map[string]any{
		"success": false,
		"error":   errBody,
		"meta":    dataMutateMeta(addonKey, orgID, start, correlationID),
	})
	return b
}

// SequenceStampFn fills the declared sequence-bound columns of `row` (the
// decoded `data` of a create on `model`) on the open transaction `tx`, leaving
// any column the caller already supplied untouched. It mutates `row` in place.
type SequenceStampFn func(ctx context.Context, tx *gorm.DB, orgID uuid.UUID, model string, row map[string]any) error

// stampCreateSequences is the data_mutate / data_batch analogue of
// dynamic.Service's assignSequences: a create through the wasm ABI used to skip
// it, so folio columns (work-order, sales-order, ...) came out empty unless the
// guest minted them by hand with sequence_next. It runs on the SAME transaction
// as the INSERT, so a failed or rolled-back create (constraint violation, a
// retry hitting the deterministic id) also rolls the counter back: no burnt
// folios, and an idempotent replay never advances the sequence.
func stampCreateSequences(ctx context.Context, inv *invocation, work *gorm.DB, orgID uuid.UUID, req *dataMutateRequest, data map[string]any) (string, error) {
	// data is never nil here: callers hand a non-nil map for creates (a create
	// with no columns is legitimate when every column is sequence-stamped).
	if inv.sequenceStamp == nil || req.Op != "create" || req.Model == "" {
		return "", nil
	}
	if err := inv.sequenceStamp(ctx, work, orgID, req.Model, data); err != nil {
		return "db_error", fmt.Errorf("sequence stamp: %w", err)
	}
	return "", nil
}

// CreateStampFn runs the declarative stamp phase (snapshots copied from a
// related row, supervisor-grant redemption, the formulas that read them) on the
// row of a create, on the open transaction. See Host.WithCreateStamp.
type CreateStampFn func(ctx context.Context, tx *gorm.DB, orgID uuid.UUID, model string, row map[string]any) error

// UpdateStampFn re-stamps an UPDATE of row `id` of `model` on the open
// transaction: before is the persisted row, data the patch and inc the additive
// deltas (both mutated in place). See Host.WithUpdateStamp.
type UpdateStampFn func(ctx context.Context, tx *gorm.DB, orgID uuid.UUID, model, id string, before, data, inc map[string]any) error

// stampErrCode maps a stamp failure to its envelope code.
func stampErrCode(err error) string {
	switch {
	case errors.Is(err, dynamic.ErrApprovalConsume) || errors.Is(err, dynamic.ErrApprovalGrantRequired):
		return "approval_invalid"
	case errors.Is(err, dynamic.ErrInvalidInput):
		return "validation_error"
	}
	return "db_error"
}

// updateStampFor binds the host's UpdateStampFn to one update, or nil.
func updateStampFor(ctx context.Context, inv *invocation, work *gorm.DB, orgID uuid.UUID, req *dataMutateRequest) func(before, data, inc map[string]any) (string, error) {
	if inv.updateStamp == nil || req.Op != "update" || req.Model == "" {
		return nil
	}
	return func(before, data, inc map[string]any) (string, error) {
		if err := inv.updateStamp(ctx, work, orgID, req.Model, req.ID, before, data, inc); err != nil {
			return stampErrCode(err), err
		}
		return "", nil
	}
}

// stampCreate runs the embedder's CreateStampFn for a create. A refused grant
// (dynamic.ErrApprovalConsume) answers `approval_invalid`; anything else
// `db_error`. ("", nil) when unset or not a create.
func stampCreate(ctx context.Context, inv *invocation, work *gorm.DB, orgID uuid.UUID, req *dataMutateRequest, data map[string]any) (string, error) {
	if inv.createStamp == nil || req.Op != "create" || req.Model == "" {
		return "", nil
	}
	if err := inv.createStamp(ctx, work, orgID, req.Model, data); err != nil {
		if code := stampErrCode(err); code != "db_error" {
			return code, err
		}
		return "db_error", fmt.Errorf("create stamp: %w", err)
	}
	return "", nil
}

// CreateCheckFn validates the row of a create on `model` (logical table
// `table`) on the open transaction before the INSERT. See Host.WithCreateCheck.
type CreateCheckFn func(ctx context.Context, tx *gorm.DB, orgID uuid.UUID, model, table string, row map[string]any) error

// checkCreate runs the embedder's CreateCheckFn for a create; ("", nil) when
// unset or not a create.
func checkCreate(ctx context.Context, inv *invocation, work *gorm.DB, orgID uuid.UUID, req *dataMutateRequest, data map[string]any) (string, error) {
	if inv.createCheck == nil || req.Op != "create" {
		return "", nil
	}
	if err := inv.createCheck(ctx, work, orgID, req.Model, req.Table, data); err != nil {
		if errors.Is(err, dynamic.ErrDeletedRef) {
			return "invalid_reference", err
		}
		return "validation_error", err
	}
	return "", nil
}

// computeErrCode classifies an error from the embedder's MutationComputeFn: a
// declarative cross-record rule violation (dynamic.EvalCrossRecordRules) is the
// same stable `constraint_violation` the row guard reports; anything else is a
// db_error.
func computeErrCode(err error) string {
	if errors.Is(err, dynamic.ErrConstraintViolation) {
		return "constraint_violation"
	}
	return "db_error"
}

// blankValue reports whether a guest-supplied value is absent for stamping
// purposes: missing, JSON null or an empty/whitespace string. A guest that
// copies an optional modal field verbatim sends "" for "not chosen", which
// must not beat the host's active branch (nor reach a uuid column as "").
func blankValue(v any) bool {
	switch t := v.(type) {
	case nil:
		return true
	case string:
		return strings.TrimSpace(t) == ""
	}
	return false
}

// beginMutationScope abre el ámbito atómico de un data_mutate / data_batch.
//
// Cuando la invocación corre dentro de una transacción real (Host.InvokeInTx:
// las rutas de escritura del gateway y las acciones), db_exec ya se acopla a
// ella. data_mutate abría en cambio una transacción NUEVA sobre el pool: si el
// guest había tocado antes la misma fila con db_exec (p. ej. un UPDATE ...
// SET version = version + 1 de concurrencia optimista), la transacción
// externa conservaba el bloqueo de fila sin confirmar y la nueva esperaba a
// que la liberara — un auto-bloqueo que sólo terminaba por el plazo de 5 s
// (context deadline exceeded) sin ninguna consulta visible en pg_stat_activity
// del lado de la que espera. Con transacción en vuelo el ámbito pasa a ser un
// SAVEPOINT de esa misma transacción: se mantiene la atomicidad por llamada
// (rollback parcial) y se comparte la conexión y sus bloqueos. Sin
// transacción en vuelo, se conserva el comportamiento anterior (Begin/Commit).
func beginMutationScope(inv *invocation, execCtx context.Context) (work *gorm.DB, rollback func(), commit func() error, err error) {
	if inv.tx != nil && isTx(inv.tx) {
		work = inv.tx.WithContext(execCtx)
		sp := "dm_" + strings.ReplaceAll(uuid.NewString(), "-", "")
		if e := work.SavePoint(sp).Error; e != nil {
			return nil, nil, nil, e
		}
		rollback = func() { _ = work.RollbackTo(sp).Error }
		commit = func() error { return work.Exec("RELEASE SAVEPOINT " + sp).Error }
		return work, rollback, commit, nil
	}
	work = inv.db.WithContext(execCtx).Begin()
	if work.Error != nil {
		return nil, nil, nil, work.Error
	}
	return work, func() { _ = work.Rollback() }, func() error { return work.Commit().Error }, nil
}

// projectEventRow protects the event bus without altering the response or DB row.
func projectEventRow(inv *invocation, table string, row map[string]any) map[string]any {
	if row == nil || inv.eventRowProjector == nil {
		return row
	}
	return inv.eventRowProjector(table, row)
}
