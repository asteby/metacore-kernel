package ledger

import (
	"context"
	"fmt"
	"hash/fnv"
	"regexp"

	"gorm.io/gorm"
)

// Tables the ledger owns. The commerce_ prefix keeps them apart from the
// receivables `payments` table of the customers addon.
const (
	TablePayments = "commerce_payments"
	TableEvents   = "commerce_payment_events"
	TableRefunds  = "commerce_refunds"
	TableHolds    = "commerce_payment_holds"
	TableLeases   = "commerce_payment_reconcile_leases"
)

// Migrate creates the ledger tables and indexes if they do not exist. It is
// idempotent and safe from every replica at boot: on Postgres the DDL runs
// under a transaction-scoped advisory lock. New calls it unless
// Config.SkipMigrate; hosts that own their schema copy the DDL from Schema.
func Migrate(ctx context.Context, db *gorm.DB) error {
	err := db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if isPostgres(tx) {
			if err := tx.Exec("SELECT pg_advisory_xact_lock(?)", lockKey("migrate:"+TablePayments)).Error; err != nil {
				return err
			}
			// ALTER TABLE needs a brief ACCESS EXCLUSIVE lock: queue behind a
			// long transaction for a few seconds at most, then fail the boot
			// (retried by the next replica / restart) instead of stalling every
			// payment write behind the queued ALTER.
			if err := tx.Exec("SET LOCAL lock_timeout = '" + MigrateLockTimeout + "'").Error; err != nil {
				return err
			}
		} else if err := addMissingColumns(tx); err != nil {
			return err
		}
		for _, q := range Schema(tx.Dialector.Name()) {
			if isPostgres(tx) {
				// ALTER TABLE ... IF NOT EXISTS and CREATE INDEX ... IF NOT EXISTS
				// take their table lock BEFORE checking the object exists, and
				// every replica would repeat that at every boot. The catalog is
				// read without a lock instead: nothing present, nothing run.
				if present, err := alreadyThere(tx, q); err != nil {
					return err
				} else if present {
					continue
				}
			}
			if err := tx.Exec(q).Error; err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("payments ledger: migrate: %w", err)
	}
	return nil
}

// Schema returns the idempotent DDL for a GORM dialect name ("postgres";
// anything else gets the SQLite flavour). Money is NUMERIC on Postgres and
// TEXT on SQLite; the ledger always reads it back as an exact decimal.
func Schema(dialect string) []string {
	uuidT, jsonT, tsT, moneyT, boolT, now := "TEXT", "TEXT", "DATETIME", "TEXT", "BOOLEAN", "CURRENT_TIMESTAMP"
	if dialect == "postgres" {
		uuidT, jsonT, tsT, moneyT, now = "UUID", "JSONB", "TIMESTAMPTZ", "NUMERIC(20,6)", "now()"
	}
	open := `('pending', 'requires_action', 'at_device', 'authorized', 'cancelling')`
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS ` + TablePayments + ` (
			id              ` + uuidT + ` NOT NULL PRIMARY KEY,
			organization_id ` + uuidT + ` NOT NULL,
			document_type   TEXT NOT NULL,
			document_id     TEXT NOT NULL,
			order_ref       TEXT NOT NULL DEFAULT '',
			channel         TEXT NOT NULL,
			provider        TEXT NOT NULL,
			provider_ref    TEXT,
			session_id      TEXT NOT NULL DEFAULT '',
			device_id       TEXT NOT NULL DEFAULT '',
			idempotency_key TEXT NOT NULL,
			status          TEXT NOT NULL,
			amount          ` + moneyT + ` NOT NULL,
			currency        TEXT NOT NULL,
			document_total  ` + moneyT + `,
			amount_refunded ` + moneyT + ` NOT NULL DEFAULT 0,
			fee             ` + moneyT + `,
			net             ` + moneyT + `,
			method          TEXT NOT NULL DEFAULT '',
			installments    INTEGER NOT NULL DEFAULT 0,
			card            ` + jsonT + `,
			cash            ` + jsonT + `,
			seller          ` + jsonT + `,
			test_mode       ` + boolT + ` NOT NULL DEFAULT FALSE,
			status_detail   TEXT NOT NULL DEFAULT '',
			anomaly         TEXT NOT NULL DEFAULT '',
			anomaly_status  TEXT NOT NULL DEFAULT '',
			cancelled_from  TEXT NOT NULL DEFAULT '',
			created_by      TEXT NOT NULL DEFAULT '',
			branch_id       ` + uuidT + `,
			data_owner_id   ` + uuidT + `,
			expires_at      ` + tsT + `,
			last_checked_at ` + tsT + `,
			paid_at         ` + tsT + `,
			created_at      ` + tsT + ` NOT NULL DEFAULT ` + now + `,
			updated_at      ` + tsT + ` NOT NULL DEFAULT ` + now + `
		)`,
		`CREATE UNIQUE INDEX IF NOT EXISTS uq_` + TablePayments + `_key ON ` + TablePayments + ` (organization_id, provider, idempotency_key)`,
		`CREATE UNIQUE INDEX IF NOT EXISTS uq_` + TablePayments + `_ref ON ` + TablePayments + ` (organization_id, provider, provider_ref) WHERE provider_ref IS NOT NULL`,
		`CREATE INDEX IF NOT EXISTS idx_` + TablePayments + `_doc ON ` + TablePayments + ` (organization_id, document_type, document_id)`,
		`CREATE INDEX IF NOT EXISTS idx_` + TablePayments + `_open ON ` + TablePayments + ` (organization_id, last_checked_at) WHERE status IN ` + open,
		`CREATE INDEX IF NOT EXISTS idx_` + TablePayments + `_anomaly ON ` + TablePayments + ` (organization_id) WHERE anomaly <> ''`,

		`CREATE TABLE IF NOT EXISTS ` + TableEvents + ` (
			id              ` + uuidT + ` NOT NULL PRIMARY KEY,
			organization_id ` + uuidT + ` NOT NULL,
			payment_id      ` + uuidT + `,
			provider        TEXT NOT NULL,
			event_id        TEXT NOT NULL,
			kind            TEXT NOT NULL,
			source          TEXT NOT NULL,
			status          TEXT NOT NULL,
			decision        TEXT NOT NULL,
			reason          TEXT NOT NULL DEFAULT '',
			outcome         ` + jsonT + `,
			observed_at     ` + tsT + ` NOT NULL DEFAULT ` + now + `
		)`,
		`CREATE UNIQUE INDEX IF NOT EXISTS uq_` + TableEvents + `_dedupe ON ` + TableEvents + ` (organization_id, provider, event_id)`,
		`CREATE INDEX IF NOT EXISTS idx_` + TableEvents + `_payment ON ` + TableEvents + ` (payment_id, observed_at)`,

		`CREATE TABLE IF NOT EXISTS ` + TableRefunds + ` (
			id                   ` + uuidT + ` NOT NULL PRIMARY KEY,
			organization_id      ` + uuidT + ` NOT NULL,
			payment_id           ` + uuidT + ` NOT NULL,
			destination          TEXT NOT NULL,
			provider             TEXT NOT NULL DEFAULT '',
			provider_refund_id   TEXT NOT NULL DEFAULT '',
			amount               ` + moneyT + ` NOT NULL,
			currency             TEXT NOT NULL,
			status               TEXT NOT NULL,
			reason               TEXT NOT NULL DEFAULT '',
			idempotency_key      TEXT NOT NULL,
			source_type          TEXT NOT NULL DEFAULT '',
			source_id            TEXT NOT NULL DEFAULT '',
			credit_note_required ` + boolT + ` NOT NULL DEFAULT FALSE,
			refund_application_fee ` + boolT + ` NOT NULL DEFAULT FALSE,
			recheck_attempts     INTEGER NOT NULL DEFAULT 0,
			next_recheck_at      ` + tsT + `,
			needs_review         ` + boolT + ` NOT NULL DEFAULT FALSE,
			adjusts_total        ` + boolT + ` NOT NULL DEFAULT FALSE,
			credit_note_id       TEXT NOT NULL DEFAULT '',
			cash_session_id      TEXT NOT NULL DEFAULT '',
			instructions         TEXT NOT NULL DEFAULT '',
			created_by           TEXT NOT NULL DEFAULT '',
			settled_at           ` + tsT + `,
			branch_id            ` + uuidT + `,
			data_owner_id        ` + uuidT + `,
			created_at           ` + tsT + ` NOT NULL DEFAULT ` + now + `,
			updated_at           ` + tsT + ` NOT NULL DEFAULT ` + now + `
		)`,
		`CREATE UNIQUE INDEX IF NOT EXISTS uq_` + TableRefunds + `_key ON ` + TableRefunds + ` (organization_id, payment_id, idempotency_key)`,

		`CREATE TABLE IF NOT EXISTS ` + TableHolds + ` (
			id              ` + uuidT + ` NOT NULL PRIMARY KEY,
			organization_id ` + uuidT + ` NOT NULL,
			document_type   TEXT NOT NULL,
			document_id     TEXT NOT NULL,
			token_hash      TEXT NOT NULL,
			holder          TEXT NOT NULL,
			channel         TEXT NOT NULL DEFAULT '',
			user_id         TEXT NOT NULL DEFAULT '',
			status          TEXT NOT NULL,
			created_by      TEXT NOT NULL DEFAULT '',
			expires_at      ` + tsT + ` NOT NULL,
			created_at      ` + tsT + ` NOT NULL DEFAULT ` + now + `,
			updated_at      ` + tsT + ` NOT NULL DEFAULT ` + now + `
		)`,
		// One live hold per document, whatever the point of sale.
		`CREATE UNIQUE INDEX IF NOT EXISTS uq_` + TableHolds + `_active ON ` + TableHolds + ` (organization_id, document_type, document_id) WHERE status = 'active'`,

		`CREATE TABLE IF NOT EXISTS ` + TableLeases + ` (
			organization_id ` + uuidT + ` NOT NULL PRIMARY KEY,
			locked_by       TEXT NOT NULL DEFAULT '',
			locked_until    ` + tsT + `,
			last_run_at     ` + tsT + `,
			last_report     ` + jsonT + `
		)`,
	}
	// Branch tenancy (additive, phase 1 of the single payments ledger): two
	// nullable columns, no default, so Postgres adds them without rewriting
	// the table. Tables created by an older kernel get them here; on SQLite
	// Migrate adds them (SQLite has no ADD COLUMN IF NOT EXISTS). The indexes
	// are PARTIAL (WHERE branch_id IS NOT NULL): they start empty and stay
	// small, but CREATE INDEX (not CONCURRENTLY: it cannot run in the
	// migration transaction) still scans the table once under a SHARE lock,
	// which blocks writers for that scan. Migrate only runs it when the index
	// is missing (once), bounded by lock_timeout while it waits for the lock;
	// a host with a very large table runs the CONCURRENTLY form by hand and
	// boots with SkipMigrate.
	if dialect == "postgres" {
		for _, t := range []string{TablePayments, TableRefunds} {
			for _, c := range BranchColumns {
				stmts = append(stmts, `ALTER TABLE `+t+` ADD COLUMN IF NOT EXISTS `+c+` UUID`)
			}
		}
	}
	return append(stmts,
		`CREATE INDEX IF NOT EXISTS idx_`+TablePayments+`_branch ON `+TablePayments+` (organization_id, branch_id, created_at) WHERE branch_id IS NOT NULL`,
		`CREATE INDEX IF NOT EXISTS idx_`+TableRefunds+`_branch ON `+TableRefunds+` (organization_id, branch_id, created_at) WHERE branch_id IS NOT NULL`,
		`CREATE INDEX IF NOT EXISTS idx_`+TablePayments+`_owner ON `+TablePayments+` (organization_id, data_owner_id) WHERE data_owner_id IS NOT NULL`,
	)
}

// BranchColumns are the nullable uuid columns added to commerce_payments and
// commerce_refunds for branch tenancy.
var BranchColumns = []string{"branch_id", "data_owner_id"}

// MigrateLockTimeout bounds how long the Postgres migration waits for the
// table lock of an ALTER TABLE (Postgres interval syntax).
const MigrateLockTimeout = "5s"

// addMissingColumns adds BranchColumns to ledger tables an older kernel
// created (SQLite only: Postgres has ADD COLUMN IF NOT EXISTS in Schema).
func addMissingColumns(tx *gorm.DB) error {
	m := tx.Migrator()
	for _, t := range []string{TablePayments, TableRefunds} {
		if !m.HasTable(t) {
			continue // created whole by Schema
		}
		for _, c := range BranchColumns {
			if m.HasColumn(t, c) {
				continue
			}
			if err := tx.Exec("ALTER TABLE " + t + " ADD COLUMN " + c + " TEXT").Error; err != nil {
				return err
			}
		}
	}
	return nil
}

func isPostgres(db *gorm.DB) bool { return db.Dialector.Name() == "postgres" }

// lockKey maps a name to a stable pg_advisory_xact_lock key.
func lockKey(name string) int64 {
	h := fnv.New64a()
	h.Write([]byte("metacore:payments:" + name))
	return int64(h.Sum64())
}

var (
	addColumnRe = regexp.MustCompile(`(?i)^ALTER TABLE (\w+) ADD COLUMN IF NOT EXISTS (\w+) `)
	indexRe     = regexp.MustCompile(`(?i)^CREATE (?:UNIQUE )?INDEX IF NOT EXISTS (\w+) `)
)

// alreadyThere reports whether the column or index a Postgres DDL statement
// would add already exists in the current schema, reading the catalog with to_regclass / pg_attribute (no table lock, and no
// privileges on information_schema views needed). Other statements are never "already there".
func alreadyThere(tx *gorm.DB, stmt string) (bool, error) {
	var n int64
	switch {
	case addColumnRe.MatchString(stmt):
		m := addColumnRe.FindStringSubmatch(stmt)
		err := tx.Raw(`SELECT count(*) FROM pg_attribute WHERE attrelid = to_regclass(?) AND attname = ? AND attnum > 0 AND NOT attisdropped`, m[1], m[2]).Scan(&n).Error
		return n > 0, err
	case indexRe.MatchString(stmt):
		m := indexRe.FindStringSubmatch(stmt)
		err := tx.Raw(`SELECT count(*) FROM (SELECT to_regclass(?) AS r) x WHERE r IS NOT NULL`, m[1]).Scan(&n).Error
		return n > 0, err
	}
	return false, nil
}
