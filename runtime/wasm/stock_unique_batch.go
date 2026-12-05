package wasm

import (
	"fmt"

	"gorm.io/gorm"
)

// requireUniqueStockCells is called inside the batch transaction on the exact
// quoted physical relation selected by the mutation resolver. It deliberately
// recognizes only inventory migration 017's index: other valid indexes fail
// closed until their equivalence has been separately proven. The table lock
// blocks index DROP/CREATE CONCURRENTLY and DDL through transaction end while
// permitting normal row writers. It also serializes other guarded batches.
func requireUniqueStockCells(tx *gorm.DB, quotedTable string) error {
	if tx.Dialector.Name() != "postgres" {
		return fmt.Errorf("stock uniqueness requires PostgreSQL")
	}
	if err := tx.Exec("LOCK TABLE " + quotedTable + " IN SHARE UPDATE EXCLUSIVE MODE").Error; err != nil {
		return fmt.Errorf("cannot lock stock relation")
	}
	var safe bool
	err := tx.Raw(`SELECT EXISTS (
		SELECT 1 FROM pg_catalog.pg_index i
		JOIN pg_catalog.pg_class t ON t.oid = i.indrelid AND t.relkind = 'r'
		JOIN pg_catalog.pg_class x ON x.oid = i.indexrelid AND x.relkind = 'i'
		JOIN pg_catalog.pg_am am ON am.oid = x.relam AND am.amname = 'btree'
		WHERE i.indrelid = pg_catalog.to_regclass(?)
		  AND i.indisunique AND i.indisvalid AND i.indisready AND i.indislive AND i.indimmediate
		  AND i.indnkeyatts = 4 AND i.indnatts = 4
		  AND pg_catalog.pg_get_indexdef(i.indexrelid, 1, true) = 'organization_id'
		  AND pg_catalog.pg_get_indexdef(i.indexrelid, 2, true) = 'product_id'
		  AND pg_catalog.pg_get_indexdef(i.indexrelid, 3, true) = 'warehouse_id'
		  AND pg_catalog.pg_get_indexdef(i.indexrelid, 4, true) = 'COALESCE(variant_id, ''00000000-0000-0000-0000-000000000000''::uuid)'
		  AND pg_catalog.pg_get_expr(i.indpred, i.indrelid, true) = 'deleted_at IS NULL'
		  AND i.indclass[0] = (SELECT o.oid FROM pg_catalog.pg_opclass o
		       JOIN pg_catalog.pg_namespace n ON n.oid = o.opcnamespace
		       WHERE n.nspname = 'pg_catalog' AND o.opcname = 'uuid_ops' AND o.opcmethod = am.oid)
		  AND i.indclass[1] = i.indclass[0] AND i.indclass[2] = i.indclass[0] AND i.indclass[3] = i.indclass[0]
		  AND (SELECT count(*) FROM pg_catalog.pg_attribute a
		       WHERE a.attrelid = t.oid AND a.attname IN ('organization_id','product_id','warehouse_id')
		         AND a.atttypid = 'pg_catalog.uuid'::pg_catalog.regtype AND a.attnotnull AND NOT a.attisdropped) = 3
		  AND EXISTS (SELECT 1 FROM pg_catalog.pg_attribute a WHERE a.attrelid = t.oid
		       AND a.attname = 'variant_id' AND a.atttypid = 'pg_catalog.uuid'::pg_catalog.regtype AND NOT a.attisdropped)
	)`, quotedTable).Scan(&safe).Error
	if err != nil || !safe {
		return fmt.Errorf("verified live stock uniqueness unavailable")
	}
	return nil
}
