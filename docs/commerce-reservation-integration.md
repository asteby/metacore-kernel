# Staged common reservation barrier

This contract is experimental and does not enable physical checkout. The
PostgreSQL barrier is opt-in; it cannot stop a writer that omits it, direct SQL,
dynamic CRUD, a database trigger, an older host, or an external integration.
Capability negotiation is mandatory before sending the new batch field because
older hosts ignore unknown JSON fields. A positive probe only means the host
implements the operation, not that permissions, schema or deployment are ready.

`data_batch` accepts `commerce_reservation_v1` with nonzero `product_id` and
`variant_id` UUIDs and an optional `cell_id`. Its other mutations may contain:

```json
{
  "operation_key": "reserve:request-id",
  "commerce_reservation_v1": {"product_id": "PRODUCT-UUID", "variant_id": "VARIANT-UUID", "cell_id": "CELL-UUID"},
  "mutations": [{"op": "update", "table": "stock", "model": "Stock", "id": "CELL-UUID", "inc": {"reserved": 1}}]
}
```

* With `cell_id`, exactly one stock update incrementing only `reserved` by a
  positive whole number; optionally one active, future-guarded physical hold
  for the same product, variant, cell and quantity.
* Without `cell_id`, exactly one active, future-guarded logical hold create for
  the same product and variant, with no physical marker or quota owner.

Session/cart/ledger rows may be in the same transaction. At READ COMMITTED the
host locks a canonical organization/product advisory key, then stock cells and
warehouses, reads current active holds with PostgreSQL time, and rejects a
request exceeding either variant availability net of holds or the selected
cell's free amount. Every logical hold for the product counts conservatively
against each variant, because legacy policies can share stock across variants.
Any live physical marker currently fails closed: a marker and a
large enough `reserved` counter alone do not prove that the hold owns that
counter. Converted or unknown hold states also fail closed: the current schema
cannot prove that a converted hold's order has already changed inventory. The
barrier requires strict read permission for stock, holds and warehouses, plus
the ordinary write permission for each mutation, and rejects restricted
owner, entity or branch contexts. Committed operation keys replay without new
mutations. Rows in other organizations are excluded.

This first contract intentionally rejects multi-line or multi-cell batches,
fractional quantities, pooled or missing variants, quota holds, and other stock
or hold mutations in the same batch. Expiry must be a `timestamptz`. Missing or
ambiguous schema, duplicate cells, invalid active holds, missing warehouses and
live physical and converted holds fail closed until durable ownership and
handoff can be verified. No permission is added to an addon by
this contract. In particular the current cart manifest does not grant stock
write access. The private cart physical-creation adapter negotiates the barrier,
but no production checkout calls it.

`commerce_reservations_v2` is a separately negotiated batch field for up to
50 logical holds. Each entry supplies `product_id`, `variant_id` and `hold_id`;
the host verifies a one-to-one match with the actual hold creates, aggregates
quantities for identical variants, and takes product locks in UUID order before
checking any capacity. All checks and writes share one transaction. Each
variant must have its own stock cells; existing holds are counted conservatively
across the whole product. Physical mutations, quota holds, pooled variants and
unknown host versions fail closed. The protected mode is off by default and
the physical route remains disabled. This contract alone cannot enforce
participation by other writers.

The existing logical checkout has an internal, off-by-default invocation gate
`logical_reservation_barrier_v1`. When explicitly supplied it submits a single
variant hold through v1 or multiple holds through v2, and rejects unsupported tracked carts without
creating a checkout. Untracked-only carts and the default mode keep their
existing path. This gate is not declared as an operator setting and is not a
production activation mechanism: an omitted setting selects the legacy path,
and the host settings resolver falls back to the caller-supplied base on error.
A durable, downgrade-resistant policy is required before this can enforce
participation across instances. Do not enable a physical route on this basis.
The legacy post-write verification reads holds without trusting physical
markers; it can double-count a physical reservation and reject a valid logical
checkout. Integrate an authoritative snapshot before mixing the two routes.

Warehouse's sale-line allocation has a separate internal, off-by-default gate
`warehouse_reservation_barrier_v1`. With it requested, an existing cell and a
whole-unit variant reservation are submitted with the v1 barrier; old hosts and
unsupported reservations fail closed. The stock update also asserts its
product, variant and selected warehouse inside the transaction. A new partial backorder is refused before
the reservation batch because it is not yet atomic with that batch. The guard
does not adopt an existing cart hold. When the gate is requested, warehouse
reassignment, picking, and dispatch that would reassign or pick lines fail before their
first stock mutation; the default path is unchanged. Atomic reassignment and dispatch,
backorder promotion and stock-reduction writers remain unintegrated. This
invocation setting is not a durable policy and cannot safely enable checkout.

## Writer inventory in the reviewed addon checkout

The paths below identify families and shared mutation builders, rather than
claiming that a text search proves every runtime call site has been covered.
All remain outside this opt-in contract unless explicitly noted.

| Writer | Relevant paths | Integration work |
| --- | --- | --- |
| Cart checkout | `storefront_cart/backend/wasm/cartsvc/checkout.go`, `logical_reservation.go`, `stockhold.go` | Single and multi-variant paths are integrated behind an internal off-by-default gate; support pooled and preorder policies, plus durable enforcement, before migration. |
| Late payment/refund | `cartsvc/refund.go`, `pay.go`, `physical_payment_review.go` | Late holds and payment review need lifecycle-safe decisions and explicit reconciliation; never recreate an unprotected hold. |
| Cart release/conversion | `cartsvc/admin.go`, `stockhold.go`, `quota.go`, `cancel.go` | Existing logical and physical lifecycle guards need the same lock ordering and atomic handoff; preserve idempotence and expiry rules. |
| Warehouse allocation and reassignment | `warehouse/backend/wasm/allocate.go`, `stock_cells.go`, `reservation_policy.go`, `warehouse_plan.go` | Sale-line allocation has an off-by-default guarded variant path. `bumpReserved` still uses an unbounded standalone increment and can create a cell; other reservation/reassignment batches also modify `reserved`. Scope, permissions, backorder and whole-order atomicity must be resolved. |
| Warehouse release, pick, sweep | `warehouse/backend/wasm/sweep.go`, `picking_domain.go`, `actions.go` | Couple status, stock decrement/pick, movement and handoff under a shared lock; avoid freeing or consuming a physical hold twice. |
| Inventory reserve/release/move/transfer | `inventory/backend/wasm/pro_domain.go`, `pro_ledger.go`, `main.go`, `transfer_receive_domain.go` | The shared stock-leg builder writes quantity, reserved and transit in multiple paths; multi-leg, fractional and backorder behavior is not covered by v1. |
| Inventory corrections and incoming stock | `record_stock_domain.go`, `adjustment_apply_domain.go`, `variant_distribution_domain.go`, `feed_stock_snapshot_domain.go`, `feed_snapshot_batch.go`, `returns.go`, `lots.go`, `transit_reconcile_domain.go` | Quantity, variant, lots, feed and transit writes can change sellable capacity. Coordinate all reductions and cell creation, including stock ledger and unique-cell constraints. |
| Other sales channels | `pos`, sales-order events consumed by inventory and warehouse, imports, external addons | Trace the deployed manifests, event subscriptions, CRUD permissions, SQL callers and third-party writers; none becomes safe merely by upgrading this host. |

Before enabling physical checkout, enforce one compatible locking protocol
across every writer that changes live claims or sellable stock, implement
warehouse/order adoption, cancellation, expiry and paid-after-expiry handling,
then run concurrent end-to-end tests on the deployed schema and permissions.

The PostgreSQL CI job explicitly runs the standalone reservation contract
tests with a URL and fails on skips. The separate real-manifest integration
test also needs `PHYSICAL_ADDONS_ROOT` pointing to the matching private addons
checkout; the public kernel job does not fetch that repository, so its green
status alone does not establish that the real-manifest test ran.

## Durable policy still required

No durable activation policy is implemented by these batches. A future policy
must bind an organization and product/variant to an authoritative database
record, serialize transitions with the same product lock, and remain effective
across process restarts, old hosts and failed settings resolution. Before an
activation can succeed, the database must reject writes that do not participate
in the protocol, including dynamic CRUD, `db_exec`, migrations and external
SQL. A caller-controlled transaction setting or capability probe alone cannot
enforce that boundary. Role separation or an equivalently enforced database
interface, an audited migration of existing claims, and atomic order/payment
handoff must be designed and verified before any policy can be activated.

### Evidence and required database boundary

This is a deployment-architecture limitation, not an assertion about the
privileges of a particular production database:

* `host/app.go` passes the same `cfg.DB` to the migration runner and dynamic
  CRUD. `runtime/wasm/wasm.go` takes a caller-provided DB, and `dbexec.go`
  executes capability-authorized DML through that handle. In the reviewed Ops
  checkout, `backend/services/dispatch_wire.go` passes its `db` to WASM and
  points SQL execution at `public`; `backend/handlers/dynamic_create_kernel.go`
  passes `db` to dynamic CRUD. The actual deployed roles, inherited grants,
  external connections, and topology have not been audited here.
* `TestPhysicalRealManifestPostgres/legacy_writer_bypass_evidence` installs
  actual addon schemas and grants, then commits a guarded logical hold for the
  last unit. A concurrent warehouse `data_mutate` waits for the stock row lock,
  resumes after that commit and increments `reserved` without consulting the
  hold. Both claims commit for one unit. This is an intentionally adversarial
  regression demonstration in a disposable database, not a successful
  no-oversell test. A later enforced boundary must invert this expectation.
* A PostgreSQL table owner can change its triggers and grants; superusers and
  applicable role memberships can bypass a purported application boundary.
  A guest-set transaction variable or a capability probe is not a credential.
  An unconditional revoke in the current migration would also remove the
  privileges needed by existing CRUD, addon migrations and legacy channels.

The safe transition needs a separately provisioned migration/owner role and a
runtime role that cannot own or alter protected objects, inherit their owner,
disable triggers, assume a privileged role or bypass the write interface.
An independently owned, schema-qualified interface must validate tenant,
product/variant, quantity and lifecycle ownership under a shared transaction
lock; all effective direct grants (including inherited and PUBLIC grants)
must be audited. Its durable policy and protected writes must be serialized
with activation, in-flight old writers and reconciliation. Installation must
fail closed when the role/trigger/function state or schema is ambiguous, and
must preserve unprotected products and ordinary deployments. Only after each
writer, external integration and payment/warehouse handoff is adapted and
tested under the restricted role can the policy permit protected sales.
`experimental/stockguard` now contains a disconnected, opt-in PostgreSQL
maintenance freeze that rejects direct stock writes for enrolled products. Its
real-manifest regression test demonstrates the waiting legacy mutation being
rejected after a hold commits. It deliberately freezes legitimate writes too,
does not reconcile existing claims or guard hold creation, and requires a
separately provisioned owner and restricted runtime role. It is not the
reservation policy, production privilege transition, or activation mechanism.

The installer now has an optional `WithSchemaDB` for a distinct PostgreSQL
schema pool. It checks the two observed logins, memberships, database lock
namespace and effective search paths, then rechecks before Install and Upgrade.
The schema pool is used for model/host materialization, audit columns, migrations,
unique-rule DDL and i18n schema creation; installation records, hooks and i18n
rows stay on the runtime pool. A real PostgreSQL test installs with distinct
logins, rejects runtime ALTER, verifies i18n writes, and proves a failed upgrade
dry run rolls back its DDL while the prior installation remains in place.

This does not make Install or Upgrade a single transaction: the existing kernel
runner commits migrations individually and later filesystem, lifecycle and
runtime effects use compensation. Install failure may leave additive schema and
committed migrations. Other host DDL, external connections and dynamic writers
are untouched. Validation is a point-in-time check of two pool connections;
privilege changes during an operation, heterogeneous pools, SECURITY DEFINER
functions and unverified external writers remain outside its guarantee. OPS
does not wire this option at boot. No sales activation follows from it.
