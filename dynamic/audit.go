package dynamic

import (
	"context"
	"fmt"
	"strings"

	"github.com/asteby/metacore-kernel/manifest"
	"github.com/asteby/metacore-kernel/modelbase"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

// Audit-column standard. Every model answers "when and who" for each change,
// whether or not its manifest declares the columns:
//
//	created_at, updated_at, deleted_at, created_by_id, updated_by_id, deleted_by_id
//
// See docs/audit-columns.md. This file is the single source of truth for which
// columns a model gets (AuditColumns) and for the DDL that adds them to a table
// that already exists (EnsureAuditColumns).

// Names of the standard audit columns.
const (
	ColCreatedAt   = "created_at"
	ColUpdatedAt   = "updated_at"
	ColDeletedAt   = "deleted_at"
	ColCreatedByID = "created_by_id"
	ColUpdatedByID = "updated_by_id"
	ColDeletedByID = "deleted_by_id"
)

// auditInputKeys are the keys the runtime owns: Service.Create/Update drop them
// from a caller payload so a client cannot forge who/when.
var auditInputKeys = []string{ColCreatedAt, ColUpdatedAt, ColDeletedAt, ColCreatedByID, ColUpdatedByID, ColDeletedByID}

// stripAuditInput removes the audit keys from a client payload (in place).
func stripAuditInput(input map[string]any) {
	for _, k := range auditInputKeys {
		delete(input, k)
	}
}

// AuditPlan says which standard audit columns a model carries.
type AuditPlan struct {
	CreatedAt, UpdatedAt, DeletedAt bool
	CreatedBy, UpdatedBy, DeletedBy bool
	// DataOwner: columna gestionada data_owner_id (owner_scope.go). Solo la enciende el host (DDLOptions.DataOwnerColumn y
	// equivalentes) para un modelo con organization_id cuya clase efectiva es tenant (ModelDefinition.OwnerManaged).
	DataOwner bool
}

// dataOwnerWanted decide si un modelo lleva la columna data_owner_id: el host la habilitó, la tabla tiene organization_id (la
// frontera dura; sin ella no hay dueño dentro de una organización), el modelo no es una vista, su clase efectiva es tenant (group
// queda fuera; market/shared son legado inerte) y no es una tabla de extensión 1:1 (hereda el dueño de su destino y se escribe por
// otro camino; ver «no cubre» en owner_scope.go).
func dataOwnerWanted(def manifest.ModelDefinition, enabled, hasOrg bool) bool {
	return enabled && hasOrg && def.View == "" && def.Extends == "" && def.OwnerManaged()
}

// AuditPlanFor resolves the audit plan of def.
//
//   - default: all six columns;
//   - def.AppendOnly: created_at + created_by_id only (a ledger row is never
//     updated or deleted); updated_at is dropped too;
//   - def.NoAudit (v3 `audit: false`): the historical created_at/updated_at pair
//     only, plus deleted_at when def.SoftDelete.
//
// alwaysSoftDelete / includeCreatedBy are the legacy host switches
// (DDLOptions.AlwaysSoftDelete / IncludeCreatedBy, StructOptions.*): they force
// the corresponding column on regardless of the mode and are now redundant with
// the default, but stay honoured.
func AuditPlanFor(def manifest.ModelDefinition, alwaysSoftDelete, includeCreatedBy bool) AuditPlan {
	return auditPlanFor(def, alwaysSoftDelete, includeCreatedBy, false)
}

// auditPlanFor is AuditPlanFor plus the host-gated data_owner_id column (owner: ya decidido con dataOwnerWanted).
func auditPlanFor(def manifest.ModelDefinition, alwaysSoftDelete, includeCreatedBy, owner bool) AuditPlan {
	if def.View != "" {
		// A view carries exactly the columns its SELECT exposes.
		return AuditPlan{}
	}
	p := AuditPlan{CreatedAt: true, UpdatedAt: true}
	switch {
	case def.AppendOnly:
		p.UpdatedAt = false
		p.CreatedBy = true
	case def.NoAudit:
		// historical shape
	default:
		p.DeletedAt, p.CreatedBy, p.UpdatedBy, p.DeletedBy = true, true, true, true
	}
	if def.SoftDelete || alwaysSoftDelete {
		p.DeletedAt = true
	}
	if includeCreatedBy {
		p.CreatedBy = true
	}
	p.DataOwner = owner
	return p
}

// declared reports which standard names the manifest itself declares as
// ordinary columns (the manifest declaration wins; the kernel only adds what is
// missing).
func declaredColumns(def manifest.ModelDefinition) map[string]struct{} {
	out := make(map[string]struct{}, len(def.Columns))
	for _, c := range def.Columns {
		out[c.Name] = struct{}{}
	}
	return out
}

// auditColumn is one standard column to materialize.
type auditColumn struct {
	Name string
	// Timestamp reports a timestamp column; otherwise it is a uuid.
	Timestamp bool
	// NotNullNow marks created_at/updated_at (NOT NULL DEFAULT NOW()).
	NotNullNow bool
}

// AuditColumns returns the standard columns def must have that its manifest
// does not already declare, in a stable order. created_at/updated_at are always
// kernel-owned (the manifest cannot redeclare them: FromV3 strips them), the
// deleted_at / *_by_id declared in the manifest are skipped.
func AuditColumns(def manifest.ModelDefinition, alwaysSoftDelete, includeCreatedBy bool) []auditColumn {
	return auditColumnsFor(def, alwaysSoftDelete, includeCreatedBy, false)
}

// auditColumnsFor is AuditColumns plus the host-gated data_owner_id column (owner: ya decidido con dataOwnerWanted).
func auditColumnsFor(def manifest.ModelDefinition, alwaysSoftDelete, includeCreatedBy, owner bool) []auditColumn {
	p := auditPlanFor(def, alwaysSoftDelete, includeCreatedBy, owner)
	decl := declaredColumns(def)
	var out []auditColumn
	add := func(on bool, c auditColumn) {
		if !on {
			return
		}
		if _, ok := decl[c.Name]; ok {
			return
		}
		out = append(out, c)
	}
	add(p.CreatedAt, auditColumn{Name: ColCreatedAt, Timestamp: true, NotNullNow: true})
	add(p.UpdatedAt, auditColumn{Name: ColUpdatedAt, Timestamp: true, NotNullNow: true})
	add(p.DeletedAt, auditColumn{Name: ColDeletedAt, Timestamp: true})
	add(p.CreatedBy, auditColumn{Name: ColCreatedByID})
	add(p.UpdatedBy, auditColumn{Name: ColUpdatedByID})
	add(p.DeletedBy, auditColumn{Name: ColDeletedByID})
	// Nullable y sin default: ADD COLUMN solo toca el catálogo (sin reescribir la tabla). El relleno es del host.
	add(p.DataOwner, auditColumn{Name: ColDataOwnerID})
	return out
}

// ddl renders the column body for CREATE TABLE / ADD COLUMN.
func (c auditColumn) ddl(tsType string) string {
	switch {
	case c.NotNullNow:
		return fmt.Sprintf(`%q %s NOT NULL DEFAULT NOW()`, c.Name, tsType)
	case c.Timestamp:
		return fmt.Sprintf(`%q %s`, c.Name, tsType)
	default:
		return fmt.Sprintf(`%q uuid`, c.Name)
	}
}

// auditIndexStatements returns the indexes that accompany the audit columns the
// model carries (declared or kernel-added): deleted_at (+ org/deleted_at when
// the table is org-scoped) and created_by_id. updated_by_id / deleted_by_id are
// deliberately unindexed (write-amplification for a rarely-filtered column).
func auditIndexStatements(schema string, def manifest.ModelDefinition, plan AuditPlan, hasOrg, concurrent bool) []string {
	var stmts []string
	if plan.DeletedAt {
		stmts = append(stmts, fmt.Sprintf(`CREATE INDEX IF NOT EXISTS %q ON %q.%q ("deleted_at")`,
			"idx_"+def.TableName+"_deleted", schema, def.TableName))
		if hasOrg {
			stmts = append(stmts, fmt.Sprintf(`CREATE INDEX IF NOT EXISTS %q ON %q.%q ("organization_id", "deleted_at")`,
				"idx_"+def.TableName+"_org_deleted", schema, def.TableName))
		}
	}
	if plan.CreatedBy {
		stmts = append(stmts, fmt.Sprintf(`CREATE INDEX IF NOT EXISTS %q ON %q.%q ("created_by_id")`,
			"idx_"+def.TableName+"_created_by", schema, def.TableName))
	}
	if plan.DataOwner && hasOrg {
		// El filtro del dueño siempre va tras organization_id. En una tabla ya poblada, CONCURRENTLY no bloquea las escrituras
		// (solo fuera de transacción; lo decide el llamador con concurrent).
		kw := "CREATE INDEX IF NOT EXISTS"
		if concurrent {
			kw = "CREATE INDEX CONCURRENTLY IF NOT EXISTS"
		}
		stmts = append(stmts, fmt.Sprintf(`%s %q ON %q.%q ("organization_id", "data_owner_id")`,
			kw, "idx_"+def.TableName+"_org_owner", schema, def.TableName))
	}
	return stmts
}

// AuditColumnsDDL returns the idempotent statements that bring an existing
// table up to the audit standard: one `ALTER TABLE … ADD COLUMN IF NOT EXISTS`
// per missing standard column (existing = the table's current column names; nil
// means "assume none exist" and emits all of them), followed by the audit
// indexes. Adding a nullable column without a default — and created_at /
// updated_at with the STABLE default NOW() — is a catalog-only change on
// PostgreSQL 11+ (no table rewrite), so it is cheap on large tables; the index
// builds are the only cost proportional to table size. Hosts that own their DDL
// (ops' SyncDynamicTableSchema) call this to delegate the audit step.
func (SchemaEngine) AuditColumnsDDL(schema string, def manifest.ModelDefinition, existing map[string]struct{}, opts DDLOptions) []string {
	tsType := "timestamptz"
	if opts.TimestampWithoutZone {
		tsType = "timestamp"
	}
	return auditColumnsDDL(schema, def, existing, tsType, opts.AlwaysSoftDelete, opts.IncludeCreatedBy, opts.AlwaysOrgColumn || def.OrgScoped || opts.Isolation == IsolationShared,
		ownerDDL{Enabled: opts.DataOwnerColumn, Concurrent: opts.ConcurrentOwnerIndex})
}

// ownerDDL son las decisiones del host sobre data_owner_id en una tabla que ya existe: Enabled (DDLOptions.DataOwnerColumn y
// equivalentes) y Concurrent (índice sin bloquear escrituras; solo válido fuera de una transacción).
type ownerDDL struct{ Enabled, Concurrent bool }

func auditColumnsDDL(schema string, def manifest.ModelDefinition, existing map[string]struct{}, tsType string, alwaysSoft, includeCreatedBy, hasOrg bool, od ownerDDL) []string {
	var stmts []string
	orgOK := hasOrg && hasColumn(existing, "organization_id", true)
	owner := dataOwnerWanted(def, od.Enabled, orgOK)
	for _, c := range auditColumnsFor(def, alwaysSoft, includeCreatedBy, owner) {
		if _, ok := existing[c.Name]; ok {
			continue
		}
		stmts = append(stmts, fmt.Sprintf(`ALTER TABLE %q.%q ADD COLUMN IF NOT EXISTS %s`, schema, def.TableName, c.ddl(tsType)))
	}
	plan := auditPlanFor(def, alwaysSoft, includeCreatedBy, owner)
	// Index only the columns that exist after the ALTERs: a declared-by-manifest
	// deleted_at / created_by_id is indexed too (as ToDDL always did), but a
	// declared column of a foreign type is left alone.
	stmts = append(stmts, auditIndexStatements(schema, def, plan, orgOK, od.Concurrent)...)
	return stmts
}

func hasColumn(existing map[string]struct{}, name string, whenNil bool) bool {
	if existing == nil {
		return whenNil
	}
	_, ok := existing[name]
	return ok
}

// EnsureAuditColumns brings an ALREADY-MATERIALIZED table in `schema` up to the
// audit standard: adds the missing audit columns and their indexes. It is a
// no-op when the table does not exist in that schema (a host serving the models
// from another schema calls it once per schema). Idempotent. The timestamp type
// of kernel-added columns follows the table's own created_at (timestamp vs
// timestamptz) so a host-managed `public` table stays homogeneous.
func EnsureAuditColumns(db *gorm.DB, schema string, def manifest.ModelDefinition) error {
	return EnsureAuditColumnsWith(db, schema, def, AuditOptions{})
}

// AuditOptions son las decisiones del host que EnsureAuditColumnsWith respeta además del modelo.
type AuditOptions struct {
	// DataOwnerColumn añade la columna gestionada data_owner_id (+ índice organization_id, data_owner_id) a los modelos de clase
	// tenant con organization_id (ver owner_scope.go). Aditivo: la columna es NULL y sin default (solo catálogo); el índice se crea
	// CONCURRENTLY cuando db no está en una transacción. Apagado por omisión: sin esto, EnsureAuditColumns es idéntico a antes.
	DataOwnerColumn bool
}

// EnsureAuditColumnsWith is EnsureAuditColumns with host options (AuditOptions).
func EnsureAuditColumnsWith(db *gorm.DB, schema string, def manifest.ModelDefinition, ao AuditOptions) error {
	// The columns the runtime stamps are about to change: drop cached sets.
	defer InvalidateTableColumns()
	types, err := columnTypesOf(db, schema, def.TableName)
	if err != nil {
		return err
	}
	if len(types) == 0 {
		return nil // table not materialized in this schema
	}
	existing := make(map[string]struct{}, len(types))
	for n := range types {
		existing[n] = struct{}{}
	}
	tsType := "timestamptz"
	if types[ColCreatedAt] == "timestamp without time zone" {
		tsType = "timestamp"
	}
	hasOrg := hasColumn(existing, "organization_id", false)
	for _, stmt := range auditColumnsDDL(schema, def, existing, tsType, false, false, hasOrg, ownerDDLFor(db, ao.DataOwnerColumn)) {
		if err := db.Exec(stmt).Error; err != nil {
			return fmt.Errorf("audit columns %s.%s: %w", schema, def.TableName, err)
		}
	}
	return nil
}

// ownerDDLFor arma las decisiones de data_owner_id sobre una tabla existente: el índice es CONCURRENTLY salvo dentro de una
// transacción (donde Postgres lo prohíbe).
func ownerDDLFor(db *gorm.DB, enabled bool) ownerDDL {
	if !enabled {
		return ownerDDL{}
	}
	_, inTx := db.Statement.ConnPool.(gorm.TxCommitter)
	return ownerDDL{Enabled: true, Concurrent: !inTx}
}

// columnTypesOf maps a table's column names to their information_schema
// data_type. Empty when the table does not exist.
func columnTypesOf(db *gorm.DB, schema, table string) (map[string]string, error) {
	rows, err := db.Raw(
		`SELECT column_name, data_type FROM information_schema.columns
		 WHERE table_schema = ? AND table_name = ?`, schema, table).Rows()
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[string]string)
	for rows.Next() {
		var name, typ string
		if err := rows.Scan(&name, &typ); err != nil {
			return nil, err
		}
		out[name] = strings.ToLower(typ)
	}
	return out, rows.Err()
}

// ActorOrSystem returns actorID when it is a valid uuid, else the reserved
// SystemActorID (rendered). It is the single rule every write path uses to fill
// created_by_id / updated_by_id / deleted_by_id: a request with a user stamps
// the user; a schedule, webhook, connector or any invocation with no actor
// stamps SystemActorID, so the column answers "who" even for unattended work.
func ActorOrSystem(actorID string) string {
	if id, err := uuid.Parse(actorID); err == nil && id != uuid.Nil {
		return id.String()
	}
	return SystemActorID.String()
}

// ActorFromContext is ActorOrSystem over the ctx actor (WithActorID).
func ActorFromContext(ctx context.Context) string {
	return ActorOrSystem(ActorIDFromContext(ctx))
}

// AuditMetaFor projects the audit columns a model carries onto the served
// metadata (modelbase.AuditMeta): each field names the row key a UI reads.
func AuditMetaFor(def manifest.ModelDefinition, alwaysSoftDelete, includeCreatedBy bool) *modelbase.AuditMeta {
	p := AuditPlanFor(def, alwaysSoftDelete, includeCreatedBy)
	m := &modelbase.AuditMeta{}
	if p.CreatedAt {
		m.CreatedAt = ColCreatedAt
	}
	if p.UpdatedAt {
		m.UpdatedAt = ColUpdatedAt
	}
	if p.DeletedAt {
		m.DeletedAt = ColDeletedAt
	}
	if p.CreatedBy {
		m.CreatedBy = ColCreatedByID
	}
	if p.UpdatedBy {
		m.UpdatedBy = ColUpdatedByID
	}
	if p.DeletedBy {
		m.DeletedBy = ColDeletedByID
	}
	return m
}
