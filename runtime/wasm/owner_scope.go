package wasm

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"github.com/asteby/metacore-kernel/dynamic"
)

// Data owner wall for guest data access (docs/data-owner.md).
//
// The kernel applies one data dimension on top of organization_id: every row of
// an owner-managed table carries a data_owner_id, and a call sees only the
// owners its dynamic.OwnerScope lists. The generic CRUD routes already honour it
// (dynamic.OwnerScoper). The WASM host is the second door to the same tables:
// a guest names a table and filters, and without this file nothing but the
// organization stands between it and every owner's rows.
//
// The host resolves the scope (the kernel does not know what a branch or a
// shared space is) and carries it in the invocation context with
// dynamic.WithOwnerScope, exactly like EntityScope. data_query, data_mutate and
// data_batch then apply the SAME predicate the CRUD routes apply:
//
//   - read: data_owner_id IN (Read) on a table that has the live column;
//   - create: the row is stamped with Write; a data_owner_id sent by the guest is
//     refused (forbidden);
//   - update: the target is looked up inside Read (an id of another owner answers
//     exactly like a missing one), and the owner can not be changed: a forged
//     value is refused, the stored value sent back unchanged is dropped;
//   - delete: same lookup as update;
//   - child tables without organization_id inherit through the parent link, as
//     they do for the organization (dataquery_orgscope.go): the parent row must
//     also be inside Read when the parent table has the column;
//   - fail CLOSED: tenant mode with an empty Read matches nothing; a host that
//     requires an owner (OwnerScopeOptions.Require) treats a call without a
//     scope as a tenant call with nothing visible and nothing writable.
//
// "Has an owner" is decided by the live column (dynamic.ResolveOwnerFilter, the
// same source the CRUD routes use), never by a second list. A table without the
// column is scoped by organization alone. Legacy mode, or no scope on a host
// that does not require one, is an exact no-op: no schema lookup, no predicate.
//
// Not covered here: db_query / db_exec (per-owner row-level security is its own
// change), cross-record foreign key verification by owner, unique indexes that
// include the owner, and the host-side reads a mutation runs for its own
// bookkeeping (sequences, snapshots, cross-record rules, approvals).

// OwnerScopeOptions configures the data owner wall of a Host.
type OwnerScopeOptions struct {
	// Require makes a call without an owner scope behave as a tenant call with no
	// visible owners: reads of owner-managed tables match nothing and writes to
	// them are refused. An explicit legacy scope is still a no-op.
	Require bool
}

// WithOwnerScope opts the host in to the data owner wall as the manager of the
// data_owner_id column: a value sent by a guest never reaches a statement, even
// in legacy mode. Without it a call is still narrowed and stamped when its
// context carries a tenant OwnerScope, and a forged value is refused in that
// case; a call with no tenant scope is left exactly as before.
func (h *Host) WithOwnerScope(o OwnerScopeOptions) *Host {
	h.ownerEnabled = true
	h.ownerRequire = o.Require
	return h
}

// errOwnerForged reports a guest that tried to set or change data_owner_id.
var errOwnerForged = fmt.Errorf("column %q is assigned by the host and cannot be set or changed by the guest", dynamic.ColDataOwnerID)

// errOwnerWriteMissing reports a tenant call that has no owner to stamp.
var errOwnerWriteMissing = fmt.Errorf("data owner scope is required for this write: %w", dynamic.ErrOwnerScopeRequired)

// ownerPolicy is the owner wall of ONE invocation, resolved once from the
// context. The zero value is "no wall".
type ownerPolicy struct {
	// managed: the kernel owns the data_owner_id column of owner-managed tables.
	managed bool
	// active: tenant mode, reads are narrowed and writes stamped.
	active bool
	scope  dynamic.OwnerScope
}

// ownerPolicyFor derives the wall from the invocation and its context.
func (inv *invocation) ownerPolicyFor(ctx context.Context) ownerPolicy {
	if inv == nil {
		return ownerPolicy{}
	}
	sc, ok := dynamic.OwnerScopeFromContext(ctx)
	switch {
	case ok && !sc.Active():
		return ownerPolicy{managed: inv.ownerEnabled} // legacy: no filter, no stamp
	case !ok && !inv.ownerRequire:
		return ownerPolicy{managed: inv.ownerEnabled}
	case !ok:
		sc = dynamic.OwnerScope{Mode: dynamic.OwnerModeTenant} // required and absent: nothing visible, nothing writable
	}
	return ownerPolicy{managed: true, active: true, scope: sc}
}

// errOwnerSchemaDisagree reports that the zero-row probe of a table and the
// catalog lookup behind dynamic.ResolveOwnerFilter disagree about whether it has
// a live data_owner_id column (a search_path that resolves a bare name to another
// schema than current_schema(), a stale catalog cache, a table altered in
// between). Neither answer can be trusted, so the call fails closed.
var errOwnerSchemaDisagree = errors.New("data owner scope: the table's data_owner_id column is reported differently by the row probe and by the catalog; refusing to guess")

// filter resolves the owner predicate of tbl (quote-qualified). The zero filter
// is returned, without touching the schema, when the wall is not active.
//
// In tenant mode the catalog is ALWAYS consulted (dynamic.ResolveOwnerFilter, the
// single source of truth shared with the CRUD routes), whatever the probe saw.
// probed is what the zero-row probe saw of the column; a different answer from
// the catalog is an error, never an unfiltered read or an unstamped write.
func (p ownerPolicy) filter(work *gorm.DB, tbl string, probed bool) (dynamic.OwnerFilter, error) {
	if !p.active {
		return dynamic.OwnerFilter{}, nil
	}
	f, err := dynamic.ResolveOwnerFilter(work, tbl, p.scope)
	if err != nil {
		return dynamic.OwnerFilter{}, err
	}
	if f.Live != probed {
		return dynamic.OwnerFilter{}, fmt.Errorf("%w (table %s)", errOwnerSchemaDisagree, tbl)
	}
	return f, nil
}

// hasOwnerColumn reports whether the guest-input guard applies to tbl: the wall
// manages the column and the table has it. In tenant mode the answer comes from
// the live catalog (through filter), not from the probe alone.
func (p ownerPolicy) hasOwnerColumn(work *gorm.DB, tbl string, cols map[string]bool) (bool, error) {
	if !p.managed {
		return false, nil
	}
	if !p.active {
		return cols[ownerColumn], nil
	}
	f, err := p.filter(work, tbl, cols[ownerColumn])
	return f.Live, err
}

// ownerColumn is the managed column name, for readability at call sites.
const ownerColumn = dynamic.ColDataOwnerID

// guardOwnerInput enforces what a guest may send for data_owner_id on a table
// whose probed columns are cols. It must run before the statement is built.
//
//   - not managed, or the table has no such column: untouched;
//   - any value in `inc` is refused;
//   - tenant mode: in `data`, a create refuses it and an update accepts only the
//     stored value (before != nil), dropping it;
//   - otherwise (managed, legacy or no scope): the value is dropped silently.
func (p ownerPolicy) guardOwnerInput(work *gorm.DB, tbl string, cols map[string]bool, data, inc map[string]any, before map[string]any) error {
	has, err := p.hasOwnerColumn(work, tbl, cols)
	if err != nil || !has {
		return err
	}
	if _, sent := inc[ownerColumn]; sent {
		return errOwnerForged
	}
	v, sent := data[ownerColumn]
	if !sent {
		return nil
	}
	if p.active && (before == nil || !sameOwner(v, before[ownerColumn])) {
		return errOwnerForged
	}
	delete(data, ownerColumn)
	return nil
}

// stampOwner returns the owner a create must carry, or "" when the table has no
// live owner column or the wall is not active. A tenant call without a Write
// owner fails closed.
func (p ownerPolicy) stampOwner(work *gorm.DB, tbl string, cols map[string]bool) (string, error) {
	if !p.active {
		return "", nil
	}
	f, err := p.filter(work, tbl, cols[ownerColumn])
	if err != nil {
		return "", err
	}
	if !f.Live {
		return "", nil
	}
	if p.scope.Write == uuid.Nil {
		return "", errOwnerWriteMissing
	}
	return p.scope.Write.String(), nil
}

// sameOwner compares an owner value sent by a guest with the stored one,
// tolerating the representations a driver returns (string or bytes) and case.
func sameOwner(sent, stored any) bool {
	a, okA := ownerUUID(sent)
	b, okB := ownerUUID(stored)
	return okA && okB && a == b
}

func ownerUUID(v any) (uuid.UUID, bool) {
	var s string
	switch x := v.(type) {
	case string:
		s = x
	case []byte:
		if len(x) == 16 { // raw uuid bytes, as some drivers return a uuid column
			id, err := uuid.FromBytes(x)
			return id, err == nil && id != uuid.Nil
		}
		s = string(x)
	case [16]byte:
		return uuid.UUID(x), uuid.UUID(x) != uuid.Nil
	case uuid.UUID:
		return x, x != uuid.Nil
	case fmt.Stringer:
		s = x.String()
	default:
		return uuid.Nil, false
	}
	id, err := uuid.Parse(strings.TrimSpace(s))
	return id, err == nil && id != uuid.Nil
}

// ownerCode maps an owner-wall error to the envelope error code.
func ownerCode(err error) string {
	if errors.Is(err, errOwnerForged) || errors.Is(err, dynamic.ErrOwnerScopeRequired) {
		return "forbidden"
	}
	return "db_error"
}
