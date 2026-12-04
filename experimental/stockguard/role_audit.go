package stockguard

import (
	"context"
	"database/sql"
	"fmt"
)

// AuditDirectStockAccess reports dangerous effective privileges for a named
// runtime role and ordinary stock table. It is a diagnostic, not an activation
// gate: functions, other connections, schema privileges and future grants also
// require independent review. The caller needs catalog visibility.
func AuditDirectStockAccess(ctx context.Context, db *sql.DB, role, schema, table string) ([]string, error) {
	const query = `
WITH target AS (
  SELECT c.oid, c.relowner, c.relkind
  FROM pg_catalog.pg_class c JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
  WHERE n.nspname = $2 AND c.relname = $3
), runtime AS (SELECT oid FROM pg_catalog.pg_roles WHERE rolname = $1),
reachable AS (
  SELECT r.* FROM pg_catalog.pg_roles r, runtime u
  WHERE r.oid = u.oid OR pg_catalog.pg_has_role(u.oid, r.oid, 'MEMBER')
)
SELECT t.relkind::text,
  EXISTS (SELECT 1 FROM reachable r WHERE r.rolsuper OR r.rolbypassrls OR r.rolcreaterole OR r.rolreplication),
  EXISTS (SELECT 1 FROM reachable r WHERE r.oid = t.relowner),
  EXISTS (SELECT 1 FROM reachable r WHERE
    pg_catalog.has_table_privilege(r.oid, t.oid, 'INSERT, UPDATE, DELETE, TRUNCATE, TRIGGER')),
  EXISTS (SELECT 1 FROM reachable r JOIN pg_catalog.pg_attribute a ON a.attrelid = t.oid
    WHERE a.attnum > 0 AND NOT a.attisdropped AND
      (pg_catalog.has_column_privilege(r.oid, t.oid, a.attnum, 'INSERT') OR
       pg_catalog.has_column_privilege(r.oid, t.oid, a.attnum, 'UPDATE')))
FROM target t, runtime u`
	var kind string
	var privileged, owner, tableWrite, columnWrite bool
	if err := db.QueryRowContext(ctx, query, role, schema, table).Scan(&kind, &privileged, &owner, &tableWrite, &columnWrite); err != nil {
		return nil, fmt.Errorf("stock role audit: %w", err)
	}
	if kind != "r" {
		return nil, fmt.Errorf("stock role audit: unsupported relation kind %q", kind)
	}
	var findings []string
	if privileged {
		findings = append(findings, "privileged role or membership")
	}
	if owner {
		findings = append(findings, "table owner or membership")
	}
	if tableWrite {
		findings = append(findings, "table write or trigger privilege")
	}
	if columnWrite {
		findings = append(findings, "column write privilege")
	}
	return findings, nil
}
