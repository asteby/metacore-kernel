# Experimental: compare-and-set of one variant stock cell

## Experimental durable stock freeze

`InstallFreezeBarrier` and `FreezeStockProduct` provide a PostgreSQL-only,
opt-in **maintenance freeze**, not a reservation or a way to activate sales.
Installation is transactional, starts with an empty policy and rejects an
unknown or privileged runtime role, runtime membership in the table owner,
an unsupported table shape, and an existing barrier schema. The migration
connection must own the `stock` table. A separate owner-only schema stores
the durable `(organization_id, product_id)` entries; its row triggers reject
all inserts, updates and deletes affecting a frozen product, including moving
an ordinary row into it. A statement trigger rejects truncation while any
product is frozen. Ordinary rows continue to work under READ COMMITTED.

`InstallFreezeBarrierForConnections` additionally checks the actual owner and
runtime connections before installation: different pools, a runtime login that
has not been masked with `SET ROLE`, an unprivileged role that cannot assume
the owner, and a shared PostgreSQL advisory-lock namespace. The latter detects
connections to different databases, including databases with the same name on
different servers. These are point-in-time checks of two connections, not a
guarantee about later pool connections, role grants, privileged functions, or
other processes. The older name-based installer remains for compatibility and
does not validate a runtime connection.

Publishing a freeze takes an ACCESS EXCLUSIVE lock on stock: in-flight writers
finish first, and later writers observe the committed policy. It verifies the
target binding and enabled triggers. The transition operator must reconcile
existing stock and claims after draining writers and before creating any hold;
the freeze itself does not reconcile, validate capacity, transfer ownership,
or prevent direct creation of logical holds. It is deliberately conservative:
it blocks legitimate stock changes for frozen products and rejects all stock
writes in stronger isolation levels, including ordinary products, because a
stale transaction snapshot cannot safely enforce a newly published policy.
There is intentionally no automatic unfreeze or application wiring.

This is only a boundary when **every** effective writer uses a role unable to
alter protected objects or assume their owner, and cannot call a privileged
function that changes them. Installation checks one named runtime role only;
other roles, inherited/PUBLIC privileges, external connections, SECURITY
DEFINER functions, owner connections, later grants and deployment topology
must be audited separately. A table owner or superuser can bypass this
boundary; migration and application connections currently share a DB handle,
so the current host architecture does not satisfy this requirement. A role
change or schema tampering after installation is not automatically detected.
Do not deploy or use this prototype as a no-oversell guarantee.

`TestFreezeBarrierPostgres` checks restricted-role direct SQL, PUBLIC-facing
escape attempts, normal products, trigger tampering, isolation and draining an
in-flight writer. `TestPhysicalRealManifestPostgres/legacy_writer_blocked_by_freeze`
uses actual addon manifests and the real warehouse `data_mutate` host path: a
hold commits while the writer waits, then the trigger rejects its increment.
The real-manifest test requires a private addon checkout; the standalone
PostgreSQL test is mandatory in CI.

`AuditDirectStockAccess` is a read-only PostgreSQL diagnostic for planning a
separate runtime role. It checks an ordinary stock table for ownership, direct
or inherited table/column writes, PUBLIC grants, and membership in privileged
roles. Missing roles or tables and unsupported relation kinds fail closed.
It does not install a barrier or authorize activation: callable functions,
schema privileges, other connections and roles, future grants, triggers,
role changes, and transaction races still need an independent audit. Its
result is only a point-in-time observation, not proof of safe operation.

This package is an unconnected building block. It does not enable launch sales
or change the behavior of any addon. `StrictVariant` builds one kernel
`data_batch` update for an existing exact `(product, variant, warehouse)`
stock row. It rejects the entire quantity unless
`quantity - reserved - outgoing_transit` covers it. The host's `expect`
checks those counters and the cell identity while holding the row lock; a
concurrent change fails the batch with `condition_failed`. The caller must
reread and rebuild after a conflict, then recheck capacity.

Submit the mutation in the **same** `data_batch` as a durable reservation or
claim with a stable ID. The caller must ensure the claim refers to the same
tenant, cell, product, variant, warehouse and quantity as the guarded update;
this helper does not validate the other mutations. For safe replay, use a stable `operation_key` and the
exact same serialized request on an uncertain outcome; a confirmed conflict
may be re-read and rebuilt. Require the host capabilities `expect` and
`operation_key` before attempting it. Numeric preconditions and the new
reserved value are decimal strings, avoiding conversion through the host's
JSON floating-point decoder. Callers must parse database quantities exactly
into thousandths and reject unknown values and nonzero extra precision.

This is not a complete stock invariant. It does not protect against existing
writers that bypass this guard, aggregate availability across warehouses,
product-level pools, existing checkout holds, quarantine or lot eligibility,
nor payment, handoff or fulfillment. The experimental release builder below
also requires every participant to follow its ownership contract. It
must not be used to advertise a no-oversell guarantee until all competing
writers and the complete reservation lifecycle share a compatible protocol.
The guard relies on the kernel's tenant-scoped PostgreSQL execution and does
not provide that guarantee on other storage backends.

`runtime/wasm/stockguard_variant_pg_test.go` uses the actual kernel batch host
and an isolated temporary schema in `TEST_DATABASE_URL`. It tests two
concurrent claims against one unit, rollback of the losing reservation,
concurrent idempotent replay, a changed transit counter, variant and tenant
isolation, operation-key conflicts, and a 5-of-6 physical claim. It also
reproduces the missing stock-write grant and the fact that the current soft
hold expiry mutation does not release a physical reservation. It does not exercise real addon
manifests or the full checkout-to-fulfillment path.

## Experimental physical hold lifecycle

`CreateHold` builds a single batch containing the stock CAS and an active hold
whose proposed `physical_stock_cell_id` identifies the exact cell. The hold is
already included in `stock.reserved`; it must not be subtracted a second time.
Storefront holds have integer quantities: the builder rejects fractional units
and writes an integer, while the stock counter retains exact decimal precision.
The storefront worktree has a nullable migration and a preparatory snapshot
reader, neither of which connects this builder to checkout.
One hold corresponds to one cell; a multi-cell allocation needs a separate,
atomic design.

`ReleaseHold` builds a batch that decreases that cell's `reserved` and changes
the same hold from `active` to `released`. It conditions the stock update on
cell identity and the observed counter, and conditions the hold update on its
identity, amount, status and exact expiration. A simultaneous expiry, cancel,
extension, conversion or stock-counter change causes a conflict and rolls back
both writes. Expiry uses `require_expired` on the locked hold row, comparing
`expires_at <= clock_timestamp()`; the supplied clock is only an early
rejection. The caller must probe and require `require_expired`, `expect`, and
`operation_key`; old hosts may ignore the new field. Cancel does not require
expiry. Expired holds occupy the physical counter until release commits.

Create also requires the PostgreSQL-only `require_future` capability: the host
checks the stored expiry against `clock_timestamp()` after inserting the hold,
in the same transaction as the stock CAS. Every caller must probe the actual
host and fail closed if this capability is absent, since old hosts ignore the
new field. Every release requires `expect` and `operation_key`; expiry also
requires `require_expired`.
Use a stable key and the exact same request for uncertain retries. A replay of
that operation is idempotent; two different release operations race, so the
loser receives `condition_failed` and must reread and reconcile. A hold seen
as `released` or `converted` alone does not prove who changed the counter.
All counter writers and the hold marker must respect the same ownership
invariant; checking a shared counter cannot prove that a particular reservation
was not already released by some uncoordinated writer.

The PostgreSQL `TestPhysicalHoldLifecyclePostgres` uses the real host with a
temporary schema representing the proposed field. It covers a 5-of-6 claim,
same-key replay, concurrent cancel/expiry, an extended expiry and a converted
hold, and competing claims for the last unit. The schema is a test fixture,
not a migration or an installed storefront model.

These lifecycle builders do not integrate payment or warehouse: warehouse
currently makes its own reservation, and a late payment can arrive after
expiry. Ownership transfer, recovery and reconciliation need end-to-end work.
Stock lots, quarantine, aggregate cells, clock skew, other channels and
nonparticipating stock writers are also outside their proof.

## Experimental single-cell warehouse adoption

`AdoptHold` builds one batch that conditionally changes the exact active hold
to `converted` and creates a `reserved` StockReservation with the same
product, variant, warehouse and quantity. It leaves `stock.reserved` intact.
The reservation ID is the UUIDv5 used by warehouse for the order line, so
normal allocation can recognize it. Only one whole hold/cell per line is
supported. The caller must establish the trusted association with an existing
order, line and warehouse header and prevent fulfillment from racing ahead.
The batch does not reread or lock `stock`; the caller must prove the supplied
snapshot identifies the correct tenant's cell. StockReservation has no cell
ID and warehouse looks it up by product, variant and warehouse: uniqueness
and stable mapping of that tuple to the original cell must be verified before
adoption can be integrated.

The batch requires write capabilities on both logical tables. A stable operation
key and exactly identical bytes are required for uncertain retries; after a
confirmed conflict, reread and reconcile. A cancellation or expiry and an
adoption of the same hold cannot both commit under this protocol. A rejected
or duplicate reservation rolls the hold conversion back. This proof assumes
all writers preserve the physical reservation and does not cover other channels.

At or after the hold expiry the builder returns `ErrHoldExpired`, requiring a
recorded-payment review/refund path instead of a stock promise. The host also
checks `expires_at > clock_timestamp()` inside the locked UPDATE. A batch that
waits past the deadline fails even if the caller's time is stale. The decision
occurs at that SQL update; commit itself can occur later. The caller must probe
and require `expect`, `operation_key`, and `require_future`.
This helper neither records the payment nor sends refunds. The current cart
can emit an order before converting holds, and warehouse may run before this
batch: those flows, stable ownership evidence and crash recovery need an
integrated design and end-to-end tests before any production activation.

## Experimental durable publication intent

`PreparePublication` creates an `awaiting_transfer` intent with an immutable,
single-line order payload bounded to 8 KiB and a hash. The whole serialized
batch must still fit the host's 64 KiB limit. It verifies the storefront session,
cart, variant, quantity and the actual channel/customer order and line ID
algorithms. The input and payment evidence must still come from trusted server
state. `QueueAfterAdoption` converts the hold, creates the warehouse reservation
and moves the intent to `transfer_recorded` in one conditional batch. It does not
change `stock.reserved`. A stale intent or failed reservation rolls back all
three writes. `ReviewUnavailableHold` instead moves the same prior state to
`review_required` on a released or expired hold, with no refund or event. The
verified payment itself must also be recorded for review by the caller.

Intent creation, adoption and review require the host's `operation_key` and
`expect`; adoption also requires `require_future`. For an uncertain outcome, replay exactly the originally serialized
batch and key; after a confirmed conflict, reread and reconcile. Actor, branch
and authorization scopes are part of the host fingerprint, so a change of
context can conflict even on identical bytes. Do not interpret a conflict as
success without verifying the resulting records and ownership.

The publication table and workers exist only as PostgreSQL test fixtures: no
migration, capabilities, checkout route or dispatcher are installed. Payloads
may include buyer data and require strict tenant/role access and retention rules.
`transfer_recorded` is a local precondition, not proof of event publication or
consumer completion. An event retry/ack protocol is still missing. Kernel
`event_emit` normally uses an outbox, but its buffer is flushed at invocation
completion and does not always share the earlier `data_batch` transaction; its
availability also depends on host configuration and the relay. A durable
handoff-to-outbox transaction or an explicit recovery and acknowledgement
contract is necessary before integrating the workflow.

An order can currently be materialized only after `order_placed` crosses the
channel pipeline, whereas the adoption helper requires the order line already
to exist. That cycle remains unresolved. The PostgreSQL host test exercises
creation and adoption blocked until after expiry, plus replay of operations
committed before expiry. Release tests cover a fast caller clock, a wait across
the deadline, an extension holding the row lock, and idempotent retries.
Before activation, prove payment verification, cancellation,
physical release, multi-line orders and other writers end to end. No no-oversell
or complete late-payment guarantee follows from these builders.
