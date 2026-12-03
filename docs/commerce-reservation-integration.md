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

The existing logical checkout has an internal, off-by-default invocation gate
`logical_reservation_barrier_v1`. When explicitly supplied it submits a single
variant hold through this barrier and rejects unsupported tracked carts without
creating a checkout. Untracked-only carts and the default mode keep their
existing path. This gate is not declared as an operator setting and is not a
production activation mechanism: an omitted setting selects the legacy path,
and the host settings resolver falls back to the caller-supplied base on error.
A durable, downgrade-resistant policy is required before this can enforce
participation across instances. Do not enable a physical route on this basis.
The legacy post-write verification reads holds without trusting physical
markers; it can double-count a physical reservation and reject a valid logical
checkout. Integrate an authoritative snapshot before mixing the two routes.

## Writer inventory in the reviewed addon checkout

The paths below identify families and shared mutation builders, rather than
claiming that a text search proves every runtime call site has been covered.
All remain outside this opt-in contract unless explicitly noted.

| Writer | Relevant paths | Integration work |
| --- | --- | --- |
| Cart checkout | `storefront_cart/backend/wasm/cartsvc/checkout.go`, `logical_reservation.go`, `stockhold.go` | The protected single-variant path is integrated behind an internal off-by-default gate; support multi-line, pooled and preorder policies, plus durable enforcement, before migration. |
| Late payment/refund | `cartsvc/refund.go`, `pay.go`, `physical_payment_review.go` | Late holds and payment review need lifecycle-safe decisions and explicit reconciliation; never recreate an unprotected hold. |
| Cart release/conversion | `cartsvc/admin.go`, `stockhold.go`, `quota.go`, `cancel.go` | Existing logical and physical lifecycle guards need the same lock ordering and atomic handoff; preserve idempotence and expiry rules. |
| Warehouse allocation and reassignment | `warehouse/backend/wasm/allocate.go`, `stock_cells.go`, `reservation_policy.go`, `warehouse_plan.go` | `bumpReserved` uses an unbounded standalone increment and can create a cell; other reservation/reassignment batches also modify `reserved`. Scope, permissions, backorder and whole-order atomicity must be resolved. |
| Warehouse release, pick, sweep | `warehouse/backend/wasm/sweep.go`, `picking_domain.go`, `actions.go` | Couple status, stock decrement/pick, movement and handoff under a shared lock; avoid freeing or consuming a physical hold twice. |
| Inventory reserve/release/move/transfer | `inventory/backend/wasm/pro_domain.go`, `pro_ledger.go`, `main.go`, `transfer_receive_domain.go` | The shared stock-leg builder writes quantity, reserved and transit in multiple paths; multi-leg, fractional and backorder behavior is not covered by v1. |
| Inventory corrections and incoming stock | `record_stock_domain.go`, `adjustment_apply_domain.go`, `variant_distribution_domain.go`, `feed_stock_snapshot_domain.go`, `feed_snapshot_batch.go`, `returns.go`, `lots.go`, `transit_reconcile_domain.go` | Quantity, variant, lots, feed and transit writes can change sellable capacity. Coordinate all reductions and cell creation, including stock ledger and unique-cell constraints. |
| Other sales channels | `pos`, sales-order events consumed by inventory and warehouse, imports, external addons | Trace the deployed manifests, event subscriptions, CRUD permissions, SQL callers and third-party writers; none becomes safe merely by upgrading this host. |

Before enabling physical checkout, enforce one compatible locking protocol
across every writer that changes live claims or sellable stock, implement
warehouse/order adoption, cancellation, expiry and paid-after-expiry handling,
then run concurrent end-to-end tests on the deployed schema and permissions.
