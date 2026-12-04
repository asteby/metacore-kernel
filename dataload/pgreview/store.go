// Package pgreview provides an opt-in PostgreSQL store for reviewed plans.
// Installing the schema and enforcing retention, encryption, database roles and
// authorization are host responsibilities. It is not wired to OPS routes.
package pgreview

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/asteby/metacore-kernel/dataload"
)

// Schema must be installed by the host's migration system, never at runtime.
// Payloads contain sensitive source data and destination version tokens.
const Schema = `CREATE TABLE dataload_reviewed_plans (
 organization_id text NOT NULL, actor_id text NOT NULL, id text NOT NULL,
 payload bytea NOT NULL, fence bigint NOT NULL DEFAULT 0,
 lease_owner text, lease_until timestamptz, completed_ordinal integer NOT NULL DEFAULT -1,
 created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
 PRIMARY KEY (organization_id, actor_id, id),
 CHECK (octet_length(payload) > 0 AND octet_length(payload) <= 67108864)
);
CREATE FUNCTION dataload_reviewed_immutable() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 IF NEW.organization_id IS DISTINCT FROM OLD.organization_id OR NEW.actor_id IS DISTINCT FROM OLD.actor_id OR NEW.id IS DISTINCT FROM OLD.id OR NEW.payload IS DISTINCT FROM OLD.payload THEN
  RAISE EXCEPTION 'reviewed plan is immutable';
 END IF;
 RETURN NEW;
END $$;
CREATE TRIGGER dataload_reviewed_immutable BEFORE UPDATE ON dataload_reviewed_plans FOR EACH ROW EXECUTE FUNCTION dataload_reviewed_immutable()`

type Store struct {
	DB    *sql.DB
	Auth  dataload.Authorizer
	Lease time.Duration
}

func (s *Store) Authorize(ctx context.Context, req dataload.AuthRequest) error {
	if s == nil || s.Auth == nil {
		return dataload.ErrNoAuthorizer
	}
	return s.Auth.Authorize(ctx, req)
}
func (s *Store) AuthorizeReviewedSource(ctx context.Context, org, actor, entity string, keys, fields []string) error {
	if s == nil {
		return dataload.ErrNoAuthorizer
	}
	a, ok := s.Auth.(dataload.ReviewedSourceAuthorizer)
	if !ok {
		return dataload.ErrUnauthorized
	}
	return a.AuthorizeReviewedSource(ctx, org, actor, entity, keys, fields)
}
func (s *Store) valid() bool {
	return s != nil && s.DB != nil && s.Lease >= time.Second && s.Lease <= 10*time.Minute
}
func (s *Store) PutReviewed(ctx context.Context, org, actor, id string, data []byte) error {
	if !s.valid() || org == "" || actor == "" || id == "" || len(data) == 0 || len(data) > dataload.MaxReviewedManifestBytes {
		return dataload.ErrReviewedInvalid
	}
	_, err := s.DB.ExecContext(ctx, `INSERT INTO dataload_reviewed_plans (organization_id,actor_id,id,payload) VALUES ($1,$2,$3,$4)`, org, actor, id, data)
	return err
}
func (s *Store) GetReviewed(ctx context.Context, org, actor, id string) ([]byte, error) {
	if !s.valid() {
		return nil, dataload.ErrReviewedInvalid
	}
	var b []byte
	err := s.DB.QueryRowContext(ctx, `SELECT payload FROM dataload_reviewed_plans WHERE organization_id=$1 AND actor_id=$2 AND id=$3`, org, actor, id).Scan(&b)
	return b, err
}
func (s *Store) ClaimReviewed(ctx context.Context, org, actor, id, owner string) (int64, error) {
	if !s.valid() || owner == "" {
		return 0, dataload.ErrReviewedInvalid
	}
	var fence int64
	err := s.DB.QueryRowContext(ctx, `UPDATE dataload_reviewed_plans SET fence=fence+1, lease_owner=$4, lease_until=clock_timestamp()+($5 * interval '1 millisecond') WHERE organization_id=$1 AND actor_id=$2 AND id=$3 AND (lease_owner IS NULL OR lease_until <= clock_timestamp()) RETURNING fence`, org, actor, id, owner, s.Lease.Milliseconds()).Scan(&fence)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, dataload.ErrReviewedLease
	}
	return fence, err
}
func (s *Store) RenewReviewed(ctx context.Context, org, actor, id, owner string, fence int64) error {
	if !s.valid() {
		return dataload.ErrReviewedInvalid
	}
	r, err := s.DB.ExecContext(ctx, `UPDATE dataload_reviewed_plans SET lease_until=clock_timestamp()+($6 * interval '1 millisecond') WHERE organization_id=$1 AND actor_id=$2 AND id=$3 AND lease_owner=$4 AND fence=$5 AND lease_until > clock_timestamp()`, org, actor, id, owner, fence, s.Lease.Milliseconds())
	return affected(r, err)
}
func (s *Store) CheckpointReviewed(ctx context.Context, org, actor, id, owner string, fence int64, ordinal int) error {
	if !s.valid() || ordinal < 0 {
		return dataload.ErrReviewedInvalid
	}
	r, err := s.DB.ExecContext(ctx, `UPDATE dataload_reviewed_plans SET completed_ordinal=greatest(completed_ordinal,$6) WHERE organization_id=$1 AND actor_id=$2 AND id=$3 AND lease_owner=$4 AND fence=$5 AND lease_until > clock_timestamp()`, org, actor, id, owner, fence, ordinal)
	return affected(r, err)
}
func (s *Store) ReleaseReviewed(ctx context.Context, org, actor, id, owner string, fence int64) error {
	if !s.valid() {
		return dataload.ErrReviewedInvalid
	}
	r, err := s.DB.ExecContext(ctx, `UPDATE dataload_reviewed_plans SET lease_owner=NULL, lease_until=NULL WHERE organization_id=$1 AND actor_id=$2 AND id=$3 AND lease_owner=$4 AND fence=$5`, org, actor, id, owner, fence)
	return affected(r, err)
}
func affected(r sql.Result, err error) error {
	if err != nil {
		return err
	}
	n, err := r.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return dataload.ErrReviewedLease
	}
	return nil
}

// VerifyFenceTx must be called by the target inside the SAME PostgreSQL
// transaction as row CAS, canonical writes and receipt. Authorization must
// match the host's canonical controls. The
// row lock serializes a new claimant until the target commits or rolls back.
// A separate database, connection or transaction does not satisfy the contract.
func VerifyFenceTx(ctx context.Context, tx *sql.Tx, org, actor, id, owner string, fence int64) error {
	if tx == nil {
		return dataload.ErrReviewedInvalid
	}
	var ok bool
	err := tx.QueryRowContext(ctx, `SELECT lease_owner=$4 AND fence=$5 AND lease_until > clock_timestamp() FROM dataload_reviewed_plans WHERE organization_id=$1 AND actor_id=$2 AND id=$3 FOR UPDATE`, org, actor, id, owner, fence).Scan(&ok)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && !ok) {
		return dataload.ErrReviewedLease
	}
	return err
}
