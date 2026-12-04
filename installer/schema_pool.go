package installer

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"fmt"

	"gorm.io/gorm"
)

// WithSchemaDB configures a separately authenticated PostgreSQL pool for the
// installer's schema and migration work. Installation records and lifecycle
// hooks remain on DB. It does not separate the host's other DDL or prove stock
// safety. The host must configure it before serving concurrent requests and
// keep both pools homogeneous; validation observes one connection from each.
func (i *Installer) WithSchemaDB(ctx context.Context, schema *gorm.DB) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := validateSchemaDB(ctx, i.DB, schema); err != nil {
		return err
	}
	i.schemaDB = schema
	return nil
}

func (i *Installer) schemaConnection() *gorm.DB {
	if i.schemaDB != nil {
		return i.schemaDB
	}
	return i.DB
}

func (i *Installer) validateSchemaConnection(ctx context.Context) error {
	if i.schemaDB == nil {
		return nil
	}
	return validateSchemaDB(ctx, i.DB, i.schemaDB)
}

func validateSchemaDB(ctx context.Context, runtime, schema *gorm.DB) error {
	if runtime == nil || schema == nil || runtime.Dialector == nil || schema.Dialector == nil || runtime.Dialector.Name() != "postgres" || schema.Dialector.Name() != "postgres" {
		return fmt.Errorf("installer: separate schema pool requires PostgreSQL")
	}
	rdb, err := runtime.DB()
	if err != nil {
		return err
	}
	sdb, err := schema.DB()
	if err != nil {
		return err
	}
	if rdb == sdb {
		return fmt.Errorf("installer: schema and runtime pools must differ")
	}
	owner, err := sdb.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer owner.Rollback()
	worker, err := rdb.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer worker.Rollback()
	var schemaRole, runtimeRole, login, schemaPath, runtimePath string
	if err = owner.QueryRowContext(ctx, `SELECT current_user, current_schemas(false)::text`).Scan(&schemaRole, &schemaPath); err != nil {
		return err
	}
	if err = worker.QueryRowContext(ctx, `SELECT current_user, session_user, current_schemas(false)::text`).Scan(&runtimeRole, &login, &runtimePath); err != nil {
		return err
	}
	if runtimeRole != login || runtimeRole == schemaRole {
		return fmt.Errorf("installer: runtime must use a distinct authenticated login")
	}
	if schemaPath == "{}" || schemaPath != runtimePath {
		return fmt.Errorf("installer: schema and runtime search paths differ or are empty")
	}
	var privileged bool
	err = worker.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM pg_catalog.pg_roles r WHERE (r.rolname=current_user OR pg_catalog.pg_has_role(current_user,r.oid,'MEMBER')) AND (r.rolname=$1 OR r.rolsuper OR r.rolcreaterole OR r.rolbypassrls OR r.rolreplication))`, schemaRole).Scan(&privileged)
	if err != nil {
		return err
	}
	if privileged {
		return fmt.Errorf("installer: runtime can assume a privileged or schema role")
	}
	var nonce [8]byte
	if _, err = rand.Read(nonce[:]); err != nil {
		return err
	}
	key := int64(binary.BigEndian.Uint64(nonce[:]))
	if _, err = owner.ExecContext(ctx, `SELECT pg_catalog.pg_advisory_xact_lock($1)`, key); err != nil {
		return err
	}
	var acquired bool
	if err = worker.QueryRowContext(ctx, `SELECT pg_catalog.pg_try_advisory_xact_lock($1)`, key).Scan(&acquired); err != nil {
		return err
	}
	if acquired {
		return fmt.Errorf("installer: schema and runtime pools reach different databases")
	}
	return nil
}
