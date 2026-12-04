package stockguard

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/binary"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
)

// InstallFreezeBarrier installs an initially empty, opt-in maintenance
// boundary. The caller must be the stock table owner on a separate migration
// connection; runtimeRole must be unprivileged and unable to become that
// owner. This is not a reservation interface and must not enable sales.
// Installation takes an exclusive table lock and is atomic. Existing schema or
// trigger names, unsupported table shapes, and ambiguous roles fail closed.
func InstallFreezeBarrier(ctx context.Context, db *sql.DB, stockSchema, runtimeRole string) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := installFreezeBarrier(ctx, tx, stockSchema, runtimeRole); err != nil {
		return err
	}
	return tx.Commit()
}

// InstallFreezeBarrierForConnections checks the actual runtime login before
// installing the freeze on a separate owner connection. It checks that both
// checked transactions reach the same PostgreSQL advisory-lock namespace,
// and that the runtime session has not hidden its login via SET ROLE. This
// validates these connections, not every future pooled or external session.
// It does not enable protected sales.
func InstallFreezeBarrierForConnections(ctx context.Context, ownerDB, runtimeDB *sql.DB, stockSchema string) error {
	if ownerDB == nil || runtimeDB == nil || ownerDB == runtimeDB {
		return fmt.Errorf("stock freeze requires distinct database pools")
	}
	owner, err := ownerDB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer owner.Rollback()
	runtime, err := runtimeDB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer runtime.Rollback()
	var role, login string
	if err := runtime.QueryRowContext(ctx, `SELECT current_user, session_user`).Scan(&role, &login); err != nil {
		return err
	}
	if role != login {
		return fmt.Errorf("runtime current role differs from authenticated login")
	}
	var nonce [8]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return err
	}
	key := int64(binary.BigEndian.Uint64(nonce[:]))
	if _, err := owner.ExecContext(ctx, `SELECT pg_catalog.pg_advisory_xact_lock($1)`, key); err != nil {
		return err
	}
	var acquired bool
	if err := runtime.QueryRowContext(ctx, `SELECT pg_catalog.pg_try_advisory_xact_lock($1)`, key).Scan(&acquired); err != nil {
		return err
	}
	if acquired {
		return fmt.Errorf("owner and runtime do not share a database lock namespace")
	}
	if err := installFreezeBarrier(ctx, owner, stockSchema, role); err != nil {
		return err
	}
	return owner.Commit()
}

func installFreezeBarrier(ctx context.Context, tx *sql.Tx, stockSchema, runtimeRole string) error {
	stock := pgx.Identifier{stockSchema, "stock"}.Sanitize()
	if _, err := tx.ExecContext(ctx, "LOCK TABLE "+stock+" IN ACCESS EXCLUSIVE MODE"); err != nil {
		return fmt.Errorf("lock stock: %w", err)
	}
	var safe bool
	err := tx.QueryRowContext(ctx, `
SELECT c.relkind = 'r' AND c.relowner = (SELECT oid FROM pg_catalog.pg_roles WHERE rolname=current_user)
 AND NOT EXISTS (SELECT 1 FROM pg_catalog.pg_inherits WHERE inhrelid=c.oid OR inhparent=c.oid)
 AND (SELECT count(*) = 2 FROM pg_catalog.pg_attribute a WHERE a.attrelid=c.oid AND a.attname IN ('organization_id','product_id') AND a.atttypid='uuid'::regtype AND a.attnum>0 AND NOT a.attisdropped AND a.attnotnull)
 AND NOT EXISTS (SELECT 1 FROM pg_catalog.pg_roles x WHERE (x.oid=r.oid OR pg_catalog.pg_has_role(r.oid,x.oid,'MEMBER')) AND (x.oid=c.relowner OR x.rolsuper OR x.rolcreaterole OR x.rolbypassrls OR x.rolreplication))
FROM pg_catalog.pg_class c JOIN pg_catalog.pg_namespace n ON n.oid=c.relnamespace
JOIN pg_catalog.pg_roles r ON r.rolname=$2 WHERE n.nspname=$1 AND c.relname='stock'`, stockSchema, runtimeRole).Scan(&safe)
	if err != nil || !safe {
		return fmt.Errorf("unsafe or ambiguous stock role/table: %v", err)
	}
	stmts := []string{
		`CREATE SCHEMA stockguard_freeze`,
		`REVOKE ALL ON SCHEMA stockguard_freeze FROM PUBLIC`,
		`CREATE TABLE stockguard_freeze.products (organization_id uuid NOT NULL, product_id uuid NOT NULL, PRIMARY KEY (organization_id,product_id))`,
		`CREATE TABLE stockguard_freeze.binding (stock_table oid PRIMARY KEY)`,
		`INSERT INTO stockguard_freeze.binding VALUES ('` + strings.ReplaceAll(stock, "'", "''") + `'::regclass)`,
		`REVOKE ALL ON stockguard_freeze.products FROM PUBLIC`,
		`CREATE FUNCTION stockguard_freeze.check_row() RETURNS trigger LANGUAGE plpgsql SECURITY DEFINER SET search_path=pg_catalog AS $body$
BEGIN
 IF current_setting('transaction_isolation') <> 'read committed' THEN
   RAISE EXCEPTION 'stock freeze requires read committed' USING ERRCODE='55000';
 END IF;
 IF TG_OP <> 'INSERT' THEN
   IF EXISTS (SELECT 1 FROM stockguard_freeze.products p WHERE p.organization_id=OLD.organization_id AND p.product_id=OLD.product_id) THEN
     RAISE EXCEPTION 'stock product frozen' USING ERRCODE='55000';
   END IF;
 END IF;
 IF TG_OP <> 'DELETE' THEN
   IF EXISTS (SELECT 1 FROM stockguard_freeze.products p WHERE p.organization_id=NEW.organization_id AND p.product_id=NEW.product_id) THEN
     RAISE EXCEPTION 'stock product frozen' USING ERRCODE='55000';
   END IF;
 END IF;
 IF TG_OP = 'DELETE' THEN RETURN OLD; ELSE RETURN NEW; END IF;
END $body$`,
		`CREATE FUNCTION stockguard_freeze.check_truncate() RETURNS trigger LANGUAGE plpgsql SECURITY DEFINER SET search_path=pg_catalog AS $body$
BEGIN
 IF EXISTS (SELECT 1 FROM stockguard_freeze.products) THEN RAISE EXCEPTION 'stock products frozen' USING ERRCODE='55000'; END IF;
 RETURN NULL;
END $body$`,
		`REVOKE ALL ON FUNCTION stockguard_freeze.check_row() FROM PUBLIC`,
		`REVOKE ALL ON FUNCTION stockguard_freeze.check_truncate() FROM PUBLIC`,
		`CREATE TRIGGER stockguard_freeze_row BEFORE INSERT OR UPDATE OR DELETE ON ` + stock + ` FOR EACH ROW EXECUTE FUNCTION stockguard_freeze.check_row()`,
		`CREATE TRIGGER stockguard_freeze_truncate BEFORE TRUNCATE ON ` + stock + ` FOR EACH STATEMENT EXECUTE FUNCTION stockguard_freeze.check_truncate()`,
	}
	for _, stmt := range stmts {
		if _, err = tx.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("install stock freeze: %w", err)
		}
	}
	return nil
}

// FreezeStockProduct drains in-flight stock writers before publishing a durable
// freeze. Only the separate migration owner may call it. The target must be
// reconciled before any logical hold is created; this function does not do so.
func FreezeStockProduct(ctx context.Context, db *sql.DB, stockSchema, organizationID, productID string) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	stock := pgx.Identifier{stockSchema, "stock"}.Sanitize()
	if _, err = tx.ExecContext(ctx, "LOCK TABLE "+stock+" IN ACCESS EXCLUSIVE MODE"); err != nil {
		return err
	}
	// Verify the expected enabled triggers still exist on this table before
	// publishing a freeze; object ownership and grants remain a deployment duty.
	var ok bool
	err = tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM stockguard_freeze.binding WHERE stock_table=$1::regclass)
AND EXISTS (SELECT 1 FROM pg_catalog.pg_trigger WHERE tgrelid=$1::regclass AND NOT tgisinternal AND tgenabled IN ('O','A') AND tgname='stockguard_freeze_row' AND tgfoid='stockguard_freeze.check_row()'::regprocedure AND tgtype=31)
AND EXISTS (SELECT 1 FROM pg_catalog.pg_trigger WHERE tgrelid=$1::regclass AND NOT tgisinternal AND tgenabled IN ('O','A') AND tgname='stockguard_freeze_truncate' AND tgfoid='stockguard_freeze.check_truncate()'::regprocedure AND tgtype=34)`, stock).Scan(&ok)
	if err != nil || !ok {
		return fmt.Errorf("stock freeze triggers unavailable: %v", err)
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO stockguard_freeze.products (organization_id,product_id) VALUES ($1,$2)`, organizationID, productID); err != nil {
		return err
	}
	return tx.Commit()
}
