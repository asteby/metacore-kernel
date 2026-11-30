// Package dynamic builds tables and GORM-compatible struct types from a
// ModelDefinition at runtime. Each addon gets its own Postgres schema
// (addon_<key>) so table names never collide with core or other addons.
package dynamic

import (
	"database/sql/driver"
	"encoding/json"
	"fmt"
	"reflect"
	"strconv"
	"strings"
	"time"

	"github.com/asteby/metacore-kernel/manifest"
	"github.com/google/uuid"
	"github.com/pgvector/pgvector-go"
	"gorm.io/gorm"
)

// JSONBValue is the Go type a jsonb/json ColumnDef maps onto (see
// columnGoType). It stores the same raw JSON bytes json.RawMessage would,
// but additionally implements driver.Valuer/sql.Scanner so database/sql
// binds it as a STRING parameter on write. That distinction matters only on
// UPDATE: a bare []byte (json.RawMessage has no Valuer) binds as the bytea
// OID, and Postgres refuses to assign bytea into a jsonb column without an
// explicit cast — INSERT happened to dodge this because ops's create path
// pre-marshals jsonb columns itself before the generic write, but
// Service.Update's plain `.Save(instance)` has no such special-casing, so
// every UPDATE touching a jsonb column 500'd. A string parameter binds as
// the text/unknown OID, which Postgres DOES implicitly cast to jsonb in a
// column-typed assignment — same fix class as pq.StringArray/
// datatypes.JSON, kept local here instead of a new dependency.
type JSONBValue json.RawMessage

// Value implements driver.Valuer. An empty/nil value writes SQL NULL rather
// than the empty string (which Postgres would reject as invalid JSON).
func (j JSONBValue) Value() (driver.Value, error) {
	if len(j) == 0 {
		return nil, nil
	}
	return string(j), nil
}

// Scan implements sql.Scanner, accepting whatever the driver hands back for
// a jsonb column ([]byte is typical, string on some paths, nil for NULL).
func (j *JSONBValue) Scan(v any) error {
	switch val := v.(type) {
	case nil:
		*j = nil
	case []byte:
		*j = append(JSONBValue(nil), val...)
	case string:
		*j = JSONBValue(val)
	default:
		return fmt.Errorf("JSONBValue: unsupported Scan source %T", v)
	}
	return nil
}

// MarshalJSON/UnmarshalJSON make JSONBValue behave exactly like
// json.RawMessage in the JSON round-trips the rest of the service layer
// already relies on (mapToStruct merges the request body via
// encoding/json, toMap re-marshals the row back out for canonical events).
func (j JSONBValue) MarshalJSON() ([]byte, error) {
	if len(j) == 0 {
		return []byte("null"), nil
	}
	return j, nil
}

func (j *JSONBValue) UnmarshalJSON(data []byte) error {
	*j = append(JSONBValue(nil), data...)
	return nil
}

// QualifiedTable returns "<schema>.<table>" for the shared-isolation layout.
// For per-tenant addons, callers should build the schema via
// SchemaName(key, orgID, IsolationPerTenant) and join themselves.
func QualifiedTable(addonKey, table string) string {
	return SharedSchemaName(addonKey) + "." + table
}

// BaseFields are always present on an addon table.
type BaseFields struct {
	ID        uuid.UUID  `gorm:"type:uuid;primaryKey;default:gen_random_uuid()" json:"id"`
	CreatedAt time.Time  `gorm:"autoCreateTime" json:"created_at"`
	UpdatedAt time.Time  `gorm:"autoUpdateTime" json:"updated_at"`
	DeletedAt *time.Time `gorm:",omitempty" json:"deleted_at,omitempty"`
}

// StructOptions controls optional, opt-in additions to the runtime struct
// projected by BuildStructTypeWithOptions / SchemaEngine.ToReflectTypeWithOptions.
// The ZERO value reproduces BuildStructType's historical shape EXACTLY, so the
// default projection is unchanged; each field is independently opt-in.
//
// The options exist so a host (ops) can delegate its runtime struct to the
// kernel without losing two behaviors its own BaseUUIDModel provides today:
// real GORM soft-delete (gorm.DeletedAt, which emits `WHERE deleted_at IS NULL`
// and soft-deletes instead of hard-deleting) and a framework-managed
// created_by_id column the kernel's Create path stamps by reflection.
type StructOptions struct {
	// SoftDeleteGorm makes the DeletedAt field a gorm.DeletedAt (instead of the
	// default *time.Time), so GORM performs real soft-delete and filters
	// soft-deleted rows automatically. When set the DeletedAt field is present
	// unconditionally (matching a host whose base model always soft-deletes),
	// regardless of def.SoftDelete.
	SoftDeleteGorm bool

	// IncludeCreatedBy adds a nullable `created_by_id` uuid column as
	// CreatedByID *uuid.UUID, so the kernel Create path (which stamps
	// input["created_by_id"] by reflection) populates it instead of silently
	// dropping the value.
	IncludeCreatedBy bool

	// AlwaysOrgField forces an OrganizationID field (json:"organization_id")
	// regardless of def.OrgScoped — matching SingleSchemaDDLOptions.AlwaysOrgColumn,
	// which always emits the physical column. Without this, a v3 manifest that
	// omits organization_id derives OrgScoped=false, the reflect struct lacks the
	// field, and hosts that gate tenant filters on modelHasField(organization_id)
	// silently list every org's rows (cross-tenant leak).
	AlwaysOrgField bool

	// DataOwnerField añade el campo DataOwnerID (*uuid.UUID, json data_owner_id) a los modelos de clase tenant con organization_id
	// (ModelDefinition.OwnerManaged). Es la misma decisión del host que DDLOptions.DataOwnerColumn y Config.EnableOwnerScope: sin el
	// campo, Create no estampa el dueño ni el motor lo trata como modelo con dueño.
	DataOwnerField bool
}

// OpsCompatStructOptions returns the StructOptions preset that aligns with
// SingleSchemaDDLOptions (the ops-compatibility DDL profile): real GORM
// soft-delete, created_by_id, and an unconditional organization_id field so the
// runtime struct matches the managed DDL column. It lets a host delegate BOTH
// its struct projection and its DDL to the kernel with matching semantics.
func OpsCompatStructOptions() StructOptions {
	return StructOptions{
		SoftDeleteGorm:   true,
		IncludeCreatedBy: true,
		AlwaysOrgField:   true,
	}
}

// BuildStructType assembles a runtime struct type for a ModelDefinition.
// The result is suitable for GORM AutoMigrate and reflect.New for CRUD.
//
// It is exactly BuildStructTypeWithOptions with the zero-value StructOptions.
func BuildStructType(def manifest.ModelDefinition) (reflect.Type, error) {
	return BuildStructTypeWithOptions(def, StructOptions{})
}

// BuildStructTypeWithOptions is BuildStructType with opt-in StructOptions. With
// the zero-value opts the output is byte-for-byte identical to BuildStructType's
// historical shape.
func BuildStructTypeWithOptions(def manifest.ModelDefinition, opts StructOptions) (reflect.Type, error) {
	fields := []reflect.StructField{
		{
			Name: "ID",
			Type: reflect.TypeOf(uuid.UUID{}),
			Tag:  `json:"id" gorm:"type:uuid;primaryKey;default:gen_random_uuid()"`,
		},
	}
	if def.OrgScoped || opts.AlwaysOrgField {
		fields = append(fields, reflect.StructField{
			Name: "OrganizationID",
			Type: reflect.TypeOf(uuid.UUID{}),
			Tag:  `json:"organization_id" gorm:"type:uuid;not null;index"`,
		})
	}
	for _, c := range def.Columns {
		rf, err := columnToField(c)
		if err != nil {
			return nil, fmt.Errorf("column %q: %w", c.Name, err)
		}
		fields = append(fields, rf)
	}
	// Audit-column standard (see audit.go): the kernel adds every standard
	// column the manifest does not declare itself. deleted_at is ALWAYS a
	// gorm.DeletedAt so GORM filters tombstoned rows on reads and
	// Service.Delete soft-deletes instead of removing the row.
	owner := dataOwnerWanted(def, opts.DataOwnerField, def.OrgScoped || opts.AlwaysOrgField)
	for _, c := range auditColumnsFor(def, opts.SoftDeleteGorm, opts.IncludeCreatedBy, owner) {
		switch c.Name {
		case ColDataOwnerID:
			fields = append(fields, reflect.StructField{Name: "DataOwnerID", Type: reflect.PtrTo(uuidType), Tag: `json:"data_owner_id" gorm:"type:uuid"`})
		case ColCreatedAt:
			fields = append(fields, reflect.StructField{Name: "CreatedAt", Type: reflect.TypeOf(time.Time{}), Tag: `json:"created_at" gorm:"autoCreateTime"`})
		case ColUpdatedAt:
			fields = append(fields, reflect.StructField{Name: "UpdatedAt", Type: reflect.TypeOf(time.Time{}), Tag: `json:"updated_at" gorm:"autoUpdateTime"`})
		case ColDeletedAt:
			fields = append(fields, reflect.StructField{
				Name: "DeletedAt",
				Type: reflect.TypeOf(gorm.DeletedAt{}),
				Tag:  `json:"deleted_at,omitempty" gorm:"index"`,
			})
		case ColCreatedByID:
			fields = append(fields, reflect.StructField{Name: "CreatedByID", Type: reflect.PtrTo(uuidType), Tag: `json:"created_by_id" gorm:"type:uuid;index"`})
		case ColUpdatedByID:
			fields = append(fields, reflect.StructField{Name: "UpdatedByID", Type: reflect.PtrTo(uuidType), Tag: `json:"updated_by_id" gorm:"type:uuid"`})
		case ColDeletedByID:
			fields = append(fields, reflect.StructField{Name: "DeletedByID", Type: reflect.PtrTo(uuidType), Tag: `json:"deleted_by_id" gorm:"type:uuid"`})
		}
	}
	return reflect.StructOf(fields), nil
}

func columnToField(c manifest.ColumnDef) (reflect.StructField, error) {
	goType, gormType, err := columnGoType(c)
	if err != nil {
		return reflect.StructField{}, err
	}
	// A NULLABLE uuid column (an optional FK such as products.category_id) must be
	// a POINTER type. As a non-pointer uuid.UUID its zero value is the nil UUID
	// "00000000-…", which GORM writes verbatim on INSERT/UPDATE instead of NULL —
	// so leaving the picker empty violates the foreign key ("insert ... violates
	// foreign key constraint" / SQLSTATE 23503). No client-side normalization can
	// fix this: even an explicit JSON `null` unmarshals into a non-pointer
	// uuid.UUID as the nil UUID. As *uuid.UUID an unset value stays nil → GORM
	// writes NULL. Required uuids keep the value (NOT NULL) form.
	if goType == uuidType && !c.Required {
		goType = reflect.PtrTo(uuidType)
	}
	// The uuid "family of nullability": every OPTIONAL scalar column whose Go type
	// is a NON-POINTER value (timestamp → time.Time, numeric → float64, bool →
	// bool) has the exact same latent bug as the nullable uuid above. Their zero
	// values (0001-01-01T00:00:00Z / 0 / false) are indistinguishable from a real
	// "unset" and GORM writes them verbatim instead of NULL — so an empty optional
	// timestamp persists a bogus year-1 date, an empty numeric persists 0, an empty
	// bool persists false. Making them POINTERS lets an unset value stay nil → GORM
	// writes NULL.
	//
	// CONTRACT: pointer-ize ONLY when the column is !Required AND declares no
	// Default. When a Default is declared the VALUE form is kept: the column DEFAULT
	// covers "unset", preserving the semantics addons chose when they declared it
	// (a bool defaulting to false, a numeric defaulting to 0, etc.). string/text/
	// json/jsonb/int/bigint/vector are intentionally left as-is (empty string is a
	// legitimate value, jsonb has its own handling, ints have no ambiguous NULL vs
	// zero need here).
	lit, hasLit := manifest.DefaultLiteral(c.Default)
	declared := hasLit && lit != ""
	if !c.Required && !declared {
		switch goType {
		case timeType, float64Type, boolType:
			goType = reflect.PtrTo(goType)
		}
	}
	// An OPTIONAL bool is a pointer EVEN WHEN it declares a Default. The column
	// is created nullable (only Required adds NOT NULL), so NULL is a value the
	// row can hold — an addon may store it on purpose as a third state
	// (mp_payments.sandbox: NULL = "mode unknown"). As a value type a NULL loads
	// as false, reads back as `false` in the JSON, and the generic Update
	// (First + Save rewrites every column) persists that false on the next edit
	// or stage move of the row — so an unknown-mode payment silently became a
	// real one. As *bool: NULL loads as nil, serializes as null and Save writes
	// it back as NULL; an explicit true/false is written verbatim; a JSON null
	// in the payload clears the column; an unset field on INSERT is nil, which
	// GORM omits so the column DEFAULT still applies (same as the value form,
	// where false was the zero GORM also omitted). Required bools keep the value
	// form (NOT NULL), unless the non-zero-default rule below applies.
	if goType == boolType && !c.Required {
		goType = reflect.PtrTo(goType)
	}
	// The mirror case: a bool/numeric whose declared Default is NOT the Go zero
	// value (bool default true, numeric default 5). As a value, GORM treats the
	// zero value (false / 0) as "unset" and OMITS it from the INSERT, so the
	// column DEFAULT wins and an explicit `false` / `0` posted through the API is
	// silently stored as true / 5 (UPDATE does write it). As a POINTER an unset
	// field stays nil → the column DEFAULT applies, and an explicit false / 0 is
	// a non-nil pointer → written verbatim. Holds for required columns too (the
	// DEFAULT already satisfies NOT NULL).
	if declared && nonZeroDefault(goType, lit) {
		goType = reflect.PtrTo(goType)
	}
	name := exportName(c.Name)
	tags := []string{fmt.Sprintf(`json:"%s"`, c.Name)}
	// column:<name> pins the physical column to the manifest name. Without it
	// GORM's NamingStrategy re-derives the column from the Go field name, and
	// exportName is lossy for segments that start with a digit: aging_1_30 ->
	// Aging130 -> "aging130" (SQLSTATE 42703 on INSERT; Pitsline customers 500).
	gormParts := []string{"column:" + c.Name, "type:" + gormType}
	// A Postgres STORED generated column is maintained by the database on every
	// write, so it MUST be excluded from INSERT/UPDATE — otherwise GORM sends the
	// field's zero value in the column list and Postgres rejects the write with
	// "cannot insert a non-DEFAULT value into column ...". GORM's read-only
	// permission ("->") keeps the column in SELECT/scan (so it still surfaces in
	// list/detail/export) while omitting it from every write. Generated columns
	// carry no NOT NULL / DEFAULT / index (validation forbids them), so we return
	// here before those parts are appended. A search-key column (SearchKey) is
	// a STORED generated column too.
	if c.Generated != "" || c.SearchKey != nil {
		gormParts = append(gormParts, "->")
		tags = append(tags, fmt.Sprintf(`gorm:"%s"`, strings.Join(gormParts, ";")))
		return reflect.StructField{
			Name: name,
			Type: goType,
			Tag:  reflect.StructTag(strings.Join(tags, " ")),
		}, nil
	}
	if c.Required {
		gormParts = append(gormParts, "not null")
	}
	if c.Index {
		gormParts = append(gormParts, "index")
	}
	if c.Unique {
		gormParts = append(gormParts, "uniqueIndex")
	}
	if lit, ok := manifest.DefaultLiteral(c.Default); ok && lit != "" {
		gormParts = append(gormParts, "default:"+lit)
	}
	tags = append(tags, fmt.Sprintf(`gorm:"%s"`, strings.Join(gormParts, ";")))
	return reflect.StructField{
		Name: name,
		Type: goType,
		Tag:  reflect.StructTag(strings.Join(tags, " ")),
	}, nil
}

func columnGoType(c manifest.ColumnDef) (reflect.Type, string, error) {
	switch strings.ToLower(c.Type) {
	case "string":
		size := c.Size
		if size == 0 {
			size = 255
		}
		return reflect.TypeOf(""), fmt.Sprintf("varchar(%d)", size), nil
	case "text":
		return reflect.TypeOf(""), "text", nil
	case "uuid":
		return reflect.TypeOf(uuid.UUID{}), "uuid", nil
	case "int", "integer":
		return reflect.TypeOf(int(0)), "integer", nil
	case "bigint":
		return reflect.TypeOf(int64(0)), "bigint", nil
	case "decimal", "numeric", "float", "double":
		return reflect.TypeOf(float64(0)), "numeric(18,4)", nil
	case "bool", "boolean":
		return reflect.TypeOf(false), "boolean", nil
	case "timestamp", "timestamptz", "datetime", "timestamp with time zone":
		return reflect.TypeOf(time.Time{}), "timestamptz", nil
	case "date":
		return reflect.TypeOf(time.Time{}), "date", nil
	case "jsonb", "json":
		// JSONBValue (not map[string]any, not bare json.RawMessage): a jsonb
		// column must accept ANY JSON value — an OBJECT (e.g. address,
		// display_config) OR an ARRAY (e.g. transfer/adjust line-items
		// items[]/lines[], PriceList.segment_ids). map[string]any makes
		// json.Unmarshal reject arrays ("cannot unmarshal array into map"),
		// which surfaced as a 400 "invalid request body" on every line-items
		// create.
		//
		// A bare json.RawMessage ([]byte with no driver.Valuer) looked
		// right — GORM/pgx DOES pass its bytes straight through on INSERT —
		// but Service.Update's generic `.Save(instance)` binds it as the
		// bytea OID (the natural inference for an unadorned []byte), and
		// Postgres refuses to assign bytea to a jsonb column without an
		// explicit cast: every UPDATE touching a jsonb column 500'd with a
		// swallowed "column is of type jsonb but expression is of type
		// bytea" (SQLSTATE 42804) — reproduced live trying to save
		// PriceList.segment_ids from the SDK's new multi-select field.
		// JSONBValue.Value() returns the bytes as a STRING instead: a
		// string parameter binds as the text/unknown OID, which Postgres
		// DOES implicitly cast to jsonb in a column-typed assignment.
		return reflect.TypeOf(JSONBValue{}), "jsonb", nil
	case "vector":
		// pgvector embedding column. pgvector.Vector implements GORM's
		// Valuer/Scanner and driver serialization, so GORM reads/writes the
		// column natively. Dimension comes from ColumnDef.Size (a bare "vector"
		// leaves it unconstrained); the verbatim vector(N) form is handled below.
		if c.Size > 0 {
			return reflect.TypeOf(pgvector.Vector{}), fmt.Sprintf("vector(%d)", c.Size), nil
		}
		return reflect.TypeOf(pgvector.Vector{}), "vector", nil
	default:
		// Parameterized Postgres-native forms (e.g. numeric(6,2), varchar(120),
		// vector(768)) that v3 manifests declare verbatim — pass the validated
		// form through.
		if sqlType, ok := parameterizedColumnType(c.Type); ok {
			switch {
			case strings.HasPrefix(sqlType, "varchar"):
				return reflect.TypeOf(""), sqlType, nil
			case strings.HasPrefix(sqlType, "vector"):
				return reflect.TypeOf(pgvector.Vector{}), sqlType, nil
			default:
				return reflect.TypeOf(float64(0)), sqlType, nil
			}
		}
		return nil, "", fmt.Errorf("unknown column type %q", c.Type)
	}
}

// exportName converts snake_case to PascalCase for the Go struct field name.
func exportName(s string) string {
	parts := strings.Split(s, "_")
	for i, p := range parts {
		if p == "" {
			continue
		}
		parts[i] = strings.ToUpper(p[:1]) + p[1:]
	}
	return strings.Join(parts, "")
}

// nonZeroDefault reports whether a declared column default differs from the Go
// zero value of its (non-pointer) type, i.e. whether GORM would swallow an
// explicit zero on INSERT. Only bool and float64 are in scope: time defaults are
// expressions (now()) whose zero time is never a meaningful explicit value.
func nonZeroDefault(t reflect.Type, lit string) bool {
	switch t {
	case boolType:
		return strings.EqualFold(lit, "true")
	case float64Type:
		n, err := strconv.ParseFloat(lit, 64)
		return err != nil || n != 0
	}
	return false
}
