package wasm

import (
	"context"
	"fmt"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
)

// A database ceiling must abort the marker and every increment in the batch.
func TestQuotaBatchRollsBackOnDatabaseCeiling(t *testing.T) {
	db, mock, cleanup := newMockGorm(t)
	defer cleanup()
	org, product, marker := uuid.New(), uuid.NewString(), uuid.NewString()
	bus, events, _ := captureBus(t, "inventory.*")
	mock.ExpectBegin()
	mock.ExpectQuery(`SELECT \* FROM "claims" LIMIT 0`).WillReturnRows(sqlmock.NewRows([]string{"id", "organization_id"}))
	mock.ExpectQuery(`INSERT INTO "claims" .* RETURNING \*`).WillReturnRows(sqlmock.NewRows([]string{"id", "organization_id"}).AddRow(marker, org.String()))
	mock.ExpectQuery(`SELECT \* FROM "products" LIMIT 0`).WillReturnRows(sqlmock.NewRows([]string{"id", "organization_id"}))
	mock.ExpectQuery(`SELECT \* FROM "products" WHERE id = \$1 AND organization_id = \$2`).WithArgs(product, org).WillReturnRows(sqlmock.NewRows([]string{"id", "organization_id", "preorder_sold"}).AddRow(product, org.String(), 1))
	mock.ExpectQuery(`UPDATE "products" SET "preorder_sold" = "preorder_sold" \+ \$1, "updated_at" = \$2 WHERE id = \$3 AND organization_id = \$4 RETURNING \*`).WithArgs(int64(1), sqlmock.AnyArg(), product, org).WillReturnError(&pgconn.PgError{Code: "23514", Message: "quota exceeded"})
	mock.ExpectRollback()
	inv := testInvocation(db, bus, org, multiWriteEnforcer("claims", "products"), nil)
	out := executeDataBatch(context.Background(), inv, []byte(fmt.Sprintf(`{"mutations":[{"op":"create","table":"claims","model":"Claim","id":%q},{"op":"update","table":"products","model":"Product","id":%q,"inc":{"preorder_sold":1}}]}`, marker, product)))
	if env := unmarshalBatch(t, out); env.Success {
		t.Fatalf("expected rollback: %s", out)
	}
	if len(events()) != 0 {
		t.Fatal("rolled back batch published events")
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
