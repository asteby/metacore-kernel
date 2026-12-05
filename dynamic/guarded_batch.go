package dynamic

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"sort"
	"strconv"
	"strings"

	"github.com/asteby/metacore-kernel/modelbase"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// GuardedBatchReceiptSchema is an opt-in host migration, not runtime DDL.
// Retain receipts for at least as long as a reviewed operation can be retried.
// The digest is sensitive metadata and must not be exposed across tenants.
const GuardedBatchReceiptSchema = `CREATE TABLE kernel_dynamic_guarded_batch_receipts (
 organization_id uuid NOT NULL,
 operation_id text NOT NULL CHECK (octet_length(operation_id) BETWEEN 1 AND 256),
 actor_id uuid NOT NULL,
 payload_hash bytea NOT NULL CHECK (octet_length(payload_hash) = 32),
 created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
 PRIMARY KEY (organization_id, operation_id)
)`

const MaxGuardedBatchRows = 200
const maxGuardedBatchBytes = 16 << 20

var ErrGuardedBatchConflict = errors.New("dynamic: guarded batch receipt conflicts")
var ErrGuardedBatchUnsupported = errors.New("dynamic: guarded batch unsupported")
var ErrGuardedBatchMismatch = errors.New("dynamic: guarded batch did not preserve the reviewed patch")

// GuardedBatchChange is an update or a check-only row (empty Patch). Version
// tokens are exact nonempty strings or an explicitly expected SQL NULL in a
// real string column. NULL is useful for untouched rows during a safe rollout.
// The host
// must establish that the field changes on every relevant mutation and cannot
// repeat after deletion/recreation; this API cannot establish that invariant.
type GuardedBatchChange struct {
	ID                    uuid.UUID      `json:"id"`
	ExpectedVersion       string         `json:"expectedVersion"`
	ExpectedVersionIsNull bool           `json:"expectedVersionIsNull,omitempty"`
	Patch                 map[string]any `json:"patch"`
}

// GuardedBatchPolicy is mandatory even when kernel model authorization is
// configured. CheckTransaction must revalidate the reviewed operation and any
// lease/fence using tx; AuthorizeRow must check the live actor's model, row,
// field and organization scope, also using tx. Both run for replay. Callbacks
// may not use an independent DB connection, send messages, or mutate inputs.
type GuardedBatchPolicy struct {
	CheckTransaction func(context.Context, *gorm.DB, modelbase.AuthUser, string, string) error
	AuthorizeRow     func(context.Context, *gorm.DB, modelbase.AuthUser, string, uuid.UUID, []string, map[string]any, bool) error
}

type guardedBatchKey struct{}

// IsGuardedBatch lets audited host hooks require their transaction-safe
// dependencies rather than accidentally falling back to a standalone pool.
func IsGuardedBatch(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	v, _ := ctx.Value(guardedBatchKey{}).(bool)
	return v
}

func guardedBatchVersionMatches(stored map[string]json.RawMessage, field string, row GuardedBatchChange) bool {
	raw, ok := stored[field]
	if !ok {
		return false
	}
	if row.ExpectedVersionIsNull {
		return bytes.Equal(bytes.TrimSpace(raw), []byte("null"))
	}
	var v string
	return json.Unmarshal(raw, &v) == nil && v == row.ExpectedVersion
}

func guardedBatchStoredRow(ctx context.Context, tx *gorm.DB, table string, org, id uuid.UUID) (map[string]json.RawMessage, error) {
	var raw string
	// table is resolved by the host's model resolver, not supplied SQL.
	err := tx.WithContext(ctx).Table(table+" AS batch_snapshot").Select("to_jsonb(batch_snapshot)::text").
		Where("batch_snapshot.id = ? AND batch_snapshot.organization_id = ?", id, org).Row().Scan(&raw)
	if err != nil {
		return nil, err
	}
	var row map[string]json.RawMessage
	if err := json.Unmarshal([]byte(raw), &row); err != nil {
		return nil, err
	}
	return row, nil
}

func authorizeGuardedBatchRow(ctx context.Context, tx *gorm.DB, policy GuardedBatchPolicy, user modelbase.AuthUser, model string, id uuid.UUID, patch map[string]any, write bool) error {
	fields := make([]string, 0, len(patch))
	for field := range patch {
		fields = append(fields, field)
	}
	sort.Strings(fields)
	encoded, err := json.Marshal(patch)
	if err != nil {
		return ErrInvalidInput
	}
	var copy map[string]any
	decoder := json.NewDecoder(bytes.NewReader(encoded))
	decoder.UseNumber()
	if err := decoder.Decode(&copy); err != nil {
		return ErrInvalidInput
	}
	return policy.AuthorizeRow(ctx, tx, user, model, id, fields, copy, write)
}

// Model callbacks can do arbitrary work outside the supplied transaction.
// Until their safety can be established, reject rather than skip them.
func guardedBatchHasUnknownModelCallbacks(instance any) bool {
	if _, ok := instance.(modelbase.Validatable); ok {
		return true
	}
	if _, ok := instance.(modelbase.WriteValidator); ok {
		return true
	}
	if _, ok := instance.(interface{ BeforeSave(*gorm.DB) error }); ok {
		return true
	}
	if _, ok := instance.(interface{ BeforeUpdate(*gorm.DB) error }); ok {
		return true
	}
	if _, ok := instance.(interface{ AfterUpdate(*gorm.DB) error }); ok {
		return true
	}
	if _, ok := instance.(interface{ AfterSave(*gorm.DB) error }); ok {
		return true
	}
	if _, ok := instance.(interface{ AfterFind(*gorm.DB) error }); ok {
		return true
	}
	return false
}

// UpdateGuardedBatch is a deliberately opt-in primitive; it is not a dataload
// target or an authorization substitute. The host must install the receipt
// schema, implement the policy, bind the operation to a reviewed plan and
// establish a real version invariant. Only PostgreSQL, one model and up to 200
// scalar/ordinary rows are supported. Unsupported model features fail closed.
//
// The receipt and all row writes commit together. Exact authorized replays do
// not write, call hooks, or publish events. Canonical after-hooks and events
// use the regular post-commit path: a crash between commit and publication can
// lose them, and replay does not republish. Before-update hooks must be
// explicitly registered as transactional by the host after auditing them.
func (s *Service) UpdateGuardedBatch(ctx context.Context, model string, user modelbase.AuthUser, operationID, versionField string, changes []GuardedBatchChange, policy GuardedBatchPolicy) (bool, error) {
	if ctx == nil || s == nil || s.db == nil || s.db.Dialector == nil || s.db.Dialector.Name() != "postgres" || inlineScope(ctx) != nil || policy.CheckTransaction == nil || policy.AuthorizeRow == nil {
		return false, ErrGuardedBatchUnsupported
	}
	if user == nil || (reflect.ValueOf(user).Kind() == reflect.Ptr && reflect.ValueOf(user).IsNil()) || user.GetID() == uuid.Nil || user.GetOrganizationID() == uuid.Nil || strings.TrimSpace(model) == "" || strings.TrimSpace(operationID) != operationID || len(operationID) == 0 || len(operationID) > 256 || strings.TrimSpace(versionField) != versionField || versionField == "" || len(changes) == 0 || len(changes) > MaxGuardedBatchRows {
		return false, ErrInvalidInput
	}
	// Copy the input; callers must not mutate it while the copy is made.
	// UseNumber keeps JSON integers precise during that copy.
	raw, err := json.Marshal(changes)
	if err != nil || len(raw) > maxGuardedBatchBytes {
		return false, ErrInvalidInput
	}
	var rows []GuardedBatchChange
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&rows); err != nil {
		return false, ErrInvalidInput
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].ID.String() < rows[j].ID.String() })
	for i, row := range rows {
		if row.ID == uuid.Nil || (row.ExpectedVersion == "" && !row.ExpectedVersionIsNull) || (row.ExpectedVersion != "" && row.ExpectedVersionIsNull) || len(row.ExpectedVersion) > 1024 || (i > 0 && rows[i-1].ID == row.ID) {
			return false, ErrInvalidInput
		}
		for field := range row.Patch {
			if strings.EqualFold(field, versionField) {
				return false, ErrInvalidInput
			}
		}
	}
	canonical, err := json.Marshal(struct {
		Org, Actor          uuid.UUID
		Model, VersionField string
		Rows                []GuardedBatchChange
	}{user.GetOrganizationID(), user.GetID(), model, versionField, rows})
	if err != nil {
		return false, ErrInvalidInput
	}
	digest := sha256.Sum256(canonical)
	instance, _, err := s.resolveModel(ctx, model)
	if err != nil {
		return false, err
	}
	if !hasOrgColumn(instance) {
		return false, ErrGuardedBatchUnsupported
	}
	if guardedBatchHasUnknownModelCallbacks(instance) {
		return false, ErrGuardedBatchUnsupported
	}
	if err = checkGuardColumn(instance, versionField); err != nil {
		return false, err
	}
	table, err := s.tableNameFor(ctx, model, instance)
	if err != nil {
		return false, err
	}
	// Warm schema metadata before taking a connection, including on a pool of one.
	live := s.liveColumns(ctx, table)
	if _, ok := live["organization_id"]; !ok {
		return false, ErrGuardedBatchUnsupported
	}
	columns := structColumnSet(instance)
	for _, row := range rows {
		for field, value := range row.Patch {
			if _, ok := columns[field]; !ok {
				return false, ErrGuardedBatchUnsupported
			}
			if _, ok := live[field]; !ok {
				return false, ErrGuardedBatchUnsupported
			}
			switch n := value.(type) {
			case string, bool:
			case json.Number:
				// Canonical event snapshots are decoded as float64 by the
				// existing CRUD path. Refuse values that would be changed there.
				f, err := strconv.ParseFloat(string(n), 64)
				if err != nil {
					return false, ErrGuardedBatchUnsupported
				}
				encoded, err := json.Marshal(f)
				if err != nil || string(encoded) != string(n) {
					return false, ErrGuardedBatchUnsupported
				}
			default:
				return false, ErrGuardedBatchUnsupported
			}
		}
	}
	effects := &inlineTxScope{postCtx: ctx}
	replay := false
	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		tctx := context.WithValue(withTxHandle(ctx, tx), inlineTxScopeKey{}, effects)
		tctx = context.WithValue(tctx, guardedBatchKey{}, true)
		if err := policy.CheckTransaction(tctx, tx, user, model, operationID); err != nil {
			return err
		}
		insert := tx.WithContext(tctx).Exec(`INSERT INTO kernel_dynamic_guarded_batch_receipts (organization_id,operation_id,actor_id,payload_hash)
VALUES (?,?,?,?) ON CONFLICT (organization_id,operation_id) DO NOTHING`, user.GetOrganizationID(), operationID, user.GetID(), digest[:])
		if insert.Error != nil {
			return insert.Error
		}
		if insert.RowsAffected == 0 {
			var r struct {
				ActorID     uuid.UUID
				PayloadHash []byte
			}
			q := tx.WithContext(tctx).Raw(`SELECT actor_id,payload_hash FROM kernel_dynamic_guarded_batch_receipts WHERE organization_id=? AND operation_id=?`, user.GetOrganizationID(), operationID).Scan(&r)
			if q.Error != nil {
				return q.Error
			}
			if q.RowsAffected != 1 || r.ActorID != user.GetID() || !bytes.Equal(r.PayloadHash, digest[:]) {
				return ErrGuardedBatchConflict
			}
			replay = true
		}
		before := make(map[uuid.UUID]map[string]json.RawMessage, len(rows))
		for _, row := range rows {
			// Policy receives a separate copy, including proposed values for
			// value-dependent authorization. Mutating it cannot change the
			// fingerprint or what the kernel later saves.
			if !replay {
				// Even a host's permissive/global scoper cannot turn this API into
				// a cross-organization write. Never lock a foreign row.
				var found map[string]any
				q := s.scope.ScopeQuery(s.tableDB(tctx, tx.WithContext(tctx), table, instance), user).
					Model(instance).Select("id").Clauses(clause.Locking{Strength: "UPDATE"}).
					Where("id = ? AND organization_id = ?", row.ID, user.GetOrganizationID()).Take(&found)
				if errors.Is(q.Error, gorm.ErrRecordNotFound) {
					return ErrRecordNotFound
				}
				if q.Error != nil {
					return q.Error
				}
				if err := s.claimRow(tctx, tx, table, instance, user, row.ID, versionField); err != nil {
					return err
				}
			}
			if err := authorizeGuardedBatchRow(tctx, tx, policy, user, model, row.ID, row.Patch, len(row.Patch) != 0); err != nil {
				return err
			}
			fresh, _, err := s.resolveModel(tctx, model)
			if err != nil {
				return err
			}
			if err := s.authorize(tctx, user, model, fresh, modelbase.AccessUpdate); err != nil {
				return err
			}
			if replay {
				continue
			}
			if err := s.scope.ScopeQuery(s.tableDB(tctx, tx.WithContext(tctx), table, fresh), user).First(fresh, "id = ? AND organization_id = ?", row.ID, user.GetOrganizationID()).Error; err != nil {
				if errors.Is(err, gorm.ErrRecordNotFound) {
					return ErrRecordNotFound
				}
				return err
			}
			before[row.ID], err = guardedBatchStoredRow(tctx, tx, table, user.GetOrganizationID(), row.ID)
			if err != nil {
				return err
			}
			if !guardedBatchVersionMatches(before[row.ID], versionField, row) {
				return ErrStaleWrite
			}
		}
		if replay {
			return nil
		}
		for _, row := range rows {
			if len(row.Patch) == 0 {
				continue
			}
			reviewed, err := json.Marshal(row.Patch)
			if err != nil {
				return ErrInvalidInput
			}
			// Read the physical value under the same row lock: a dynamic Go
			// struct can decode SQL NULL into a non-nullable zero value. Re-read
			// again here in case an earlier in-transaction hook changed this row.
			guard := &WriteGuard{Field: versionField, Stale: func(_ any) (bool, error) {
				stored, err := guardedBatchStoredRow(tctx, tx, table, user.GetOrganizationID(), row.ID)
				if err != nil {
					return false, err
				}
				return !guardedBatchVersionMatches(stored, versionField, row), nil
			}}
			checkNormalized := func(c context.Context, tx *gorm.DB, patch map[string]any) error {
				normalized, err := json.Marshal(patch)
				if err != nil || !bytes.Equal(reviewed, normalized) {
					return fmt.Errorf("%w: normalized patch changed", ErrGuardedBatchMismatch)
				}
				return authorizeGuardedBatchRow(c, tx, policy, user, model, row.ID, patch, true)
			}
			if _, err := s.update(tctx, model, user, row.ID, row.Patch, &updateOpts{guard: guard, batchAuthorize: checkNormalized, batchPatchOnly: true}); err != nil {
				return err
			}
			// Re-read under the same locks and transaction: struct decoding or a
			// database trigger must not silently change the reviewed values.
			fresh, _, err := s.resolveModel(tctx, model)
			if err != nil {
				return err
			}
			if err := s.scope.ScopeQuery(s.tableDB(tctx, tx.WithContext(tctx), table, fresh), user).First(fresh, "id = ? AND organization_id = ?", row.ID, user.GetOrganizationID()).Error; err != nil {
				return err
			}
			actualJSON, err := json.Marshal(fresh)
			if err != nil {
				return err
			}
			var actual, wanted map[string]json.RawMessage
			if json.Unmarshal(actualJSON, &actual) != nil || json.Unmarshal(reviewed, &wanted) != nil {
				return ErrGuardedBatchMismatch
			}
			for field, value := range wanted {
				if !bytes.Equal(value, actual[field]) {
					return fmt.Errorf("%w: patched column %s", ErrGuardedBatchMismatch, field)
				}
			}
			stored, err := guardedBatchStoredRow(tctx, tx, table, user.GetOrganizationID(), row.ID)
			if err != nil {
				return err
			}
			old := before[row.ID]
			for field := range wanted {
				delete(old, field)
				delete(stored, field)
			}
			for _, field := range []string{versionField, "updated_at", "updated_by_id"} {
				delete(old, field)
				delete(stored, field)
			}
			if !reflect.DeepEqual(old, stored) {
				for field, before := range old {
					if !bytes.Equal(before, stored[field]) {
						return fmt.Errorf("%w: unpatched column %s", ErrGuardedBatchMismatch, field)
					}
				}
				return fmt.Errorf("%w: unpatched columns changed", ErrGuardedBatchMismatch)
			}
		}
		return nil
	})
	if err != nil {
		return false, err
	}
	if !replay {
		for _, fn := range effects.after {
			fn(effects.postCtx)
		}
	}
	return replay, nil
}
