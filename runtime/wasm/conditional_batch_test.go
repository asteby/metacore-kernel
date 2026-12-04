package wasm

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/google/uuid"
)

func TestConditionalBatch(t *testing.T) {
	for _, matches := range []bool{true, false} {
		t.Run(fmt.Sprint(matches), func(t *testing.T) {
			db, mock, cleanup := newMockGorm(t)
			defer cleanup()
			org, hold, marker := uuid.New(), uuid.NewString(), uuid.NewString()
			bus, events, _ := captureBus(t, "inventory.*")
			mock.ExpectBegin()
			mock.ExpectQuery(`SELECT \* FROM "claims" LIMIT 0`).WillReturnRows(sqlmock.NewRows([]string{"id", "organization_id"}))
			mock.ExpectQuery(`INSERT INTO "claims" .* RETURNING \*`).WillReturnRows(sqlmock.NewRows([]string{"id", "organization_id"}).AddRow(marker, org.String()))
			mock.ExpectQuery(`SELECT \* FROM "holds" LIMIT 0`).WillReturnRows(sqlmock.NewRows([]string{"id", "organization_id"}))
			mock.ExpectQuery(`SELECT \* FROM "holds" WHERE id = \$1 AND organization_id = \$2 FOR UPDATE`).WithArgs(hold, org).WillReturnRows(sqlmock.NewRows([]string{"id", "organization_id", "status"}).AddRow(hold, org.String(), "active"))
			mock.ExpectQuery(`SELECT \* FROM "holds" WHERE id = \$1 AND organization_id = \$2 AND "status" = \$3`).WithArgs(hold, org, "active").WillReturnRows(sqlmock.NewRows([]string{"id", "organization_id", "status"}).AddRow(hold, org.String(), "active"))
			rows := sqlmock.NewRows([]string{"id", "organization_id", "status"})
			if matches {
				rows.AddRow(hold, org.String(), "confirmed")
			}
			mock.ExpectQuery(`UPDATE "holds" SET "status" = \$1, "updated_at" = \$2 WHERE id = \$3 AND organization_id = \$4 AND "status" = \$5 RETURNING \*`).WithArgs("confirmed", sqlmock.AnyArg(), hold, org, "active").WillReturnRows(rows)
			if matches {
				mock.ExpectCommit()
			} else {
				mock.ExpectRollback()
			}
			inv := testInvocation(db, bus, org, multiWriteEnforcer("claims", "holds"), nil)
			out := executeDataBatch(context.Background(), inv, []byte(fmt.Sprintf(`{"mutations":[{"op":"create","table":"claims","model":"Claim","id":%q},{"op":"update","table":"holds","model":"Hold","id":%q,"expect":{"status":"active"},"data":{"status":"confirmed"}}]}`, marker, hold)))
			env := unmarshalBatch(t, out)
			if env.Success != matches {
				t.Fatalf("unexpected result: %s", out)
			}
			if !matches && (env.Error.Code != "condition_failed" || !strings.Contains(env.Error.Message, "mutations[1]")) {
				t.Fatalf("unexpected error: %s", out)
			}
			if !matches && len(events()) != 0 {
				t.Fatal("rollback published events")
			}
			if matches && len(events()) != 2 {
				t.Fatal("missing events")
			}
			if err := mock.ExpectationsWereMet(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestConditionalBatchRejectsInvalidExpect(t *testing.T) {
	db, mock, cleanup := newMockGorm(t)
	defer cleanup()
	org := uuid.New()
	bus, _, _ := captureBus(t, "inventory.*")
	inv := testInvocation(db, bus, org, multiWriteEnforcer("holds"), nil)
	for _, expect := range []string{`{}`, `{"status":[]}`, `{"organization_id":"x"}`, `{"status.bad":"x"}`} {
		out := executeDataBatch(context.Background(), inv, []byte(fmt.Sprintf(`{"mutations":[{"op":"update","table":"holds","model":"Hold","id":%q,"expect":%s,"data":{"status":"confirmed"}}]}`, uuid.NewString(), expect)))
		env := unmarshalBatch(t, out)
		if env.Success || env.Error.Code != "invalid_request" {
			t.Fatalf("expect %s: %s", expect, out)
		}
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestFutureGuardRejectsInvalidRequests(t *testing.T) {
	db, mock, cleanup := newMockGorm(t)
	defer cleanup()
	org := uuid.New()
	bus, _, _ := captureBus(t, "inventory.*")
	inv := testInvocation(db, bus, org, multiWriteEnforcer("holds"), nil)
	for _, mutation := range []string{
		fmt.Sprintf(`{"op":"delete","table":"holds","model":"Hold","id":%q,"require_future":"expires_at"}`, uuid.NewString()),
		fmt.Sprintf(`{"op":"update","table":"holds","model":"Hold","id":%q,"require_future":"expires_at;drop","data":{"status":"done"}}`, uuid.NewString()),
		fmt.Sprintf(`{"op":"update","table":"holds","model":"Hold","id":%q,"require_future":"expires_at","data":{"expires_at":"2030-01-01T00:00:00Z"}}`, uuid.NewString()),
		fmt.Sprintf(`{"op":"update","table":"holds","model":"Hold","id":%q,"require_future":"organization_id","data":{"status":"done"}}`, uuid.NewString()),
		`{"op":"create","table":"holds","model":"Hold","require_future":"expires_at","data":{"status":"active"}}`,
		`{"op":"create","table":"holds","model":"Hold","require_future":"expires_at","data":{"expires_at":"tomorrow"}}`,
		`{"op":"create","table":"holds","model":"Hold","require_expired":"expires_at","data":{"expires_at":"2030-01-01T00:00:00Z"}}`,
		fmt.Sprintf(`{"op":"update","table":"holds","model":"Hold","id":%q,"require_expired":"expires_at","require_future":"expires_at","data":{"status":"released"}}`, uuid.NewString()),
		fmt.Sprintf(`{"op":"update","table":"holds","model":"Hold","id":%q,"require_expired":"expires_at","data":{"expires_at":"2030-01-01T00:00:00Z"}}`, uuid.NewString()),
		fmt.Sprintf(`{"op":"update","table":"holds","model":"Hold","id":%q,"require_expired":"organization_id","data":{"status":"released"}}`, uuid.NewString()),
	} {
		out := executeDataBatch(context.Background(), inv, []byte(`{"mutations":[`+mutation+`]}`))
		if e := unmarshalBatch(t, out); e.Success || e.Error.Code != "invalid_request" {
			t.Fatalf("invalid guard %s: %s", mutation, out)
		}
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
