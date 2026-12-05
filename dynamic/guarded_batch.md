# Experimental guarded batches

`UpdateGuardedBatch` is an opt-in kernel primitive, not an enabled importer or
a complete implementation of dataload #747. A host must install
`GuardedBatchReceiptSchema` with its normal migration process and must not
discard receipts while the associated operation may still be retried. Only
PostgreSQL is supported; a missing store, policy or organization scope denies.
Receipt rows contain only an org, actor, operation ID and digest, not patches.

The call accepts one model and 1–200 distinct existing IDs; creation is not
supported. A nonempty patch
uses the canonical dynamic update with a column-limited save; this preserves
unrequested nullable columns that would become Go zero values in a full save.
An empty patch checks the target version
without writing. Each precondition is an exact, nonempty string value or an
explicitly expected SQL NULL in a real model column. NULL supports legacy
rows before their first write under a newly installed version trigger. The
kernel cannot establish that a version changes on every
writer or cannot repeat after delete/recreate. The host must prove that model
invariant before registering this primitive as a conditional target.
Patches are restricted to existing scalar columns and non-null string, boolean
or JSON-number values. Normalize values before review: fields dropped or
coerced by canonical CRUD cause a mismatch error, and a transactional re-read
must match each reviewed value before the receipt and writes can commit. This
also detects a trigger that changes a patched field. Nulls, arrays and nested
objects remain unsupported rather than being silently altered. Numbers must
round-trip through the canonical event's float64 representation without a
change in their JSON spelling; for example, an integer above 2^53 that cannot
round-trip is rejected.
Every other persisted column is also compared before/after, except the guard
version and the conventional update audit columns. This prevents an unrelated
JSON bag, trigger-managed field or unmodelled column from being silently
altered by a trigger or model conversion; such a batch is rolled back instead.

`CheckTransaction` and `AuthorizeRow` are mandatory trusted host callbacks.
They must check the reviewed plan and lease/fence, active actor, organization,
model, field and row access, using the provided transaction and without
external side effects. The row callback runs after the scoped row is locked on
new applications; both callbacks run again on replay. The kernel also enforces
the configured dynamic model authorization, requires an organization column,
and locks rows using an explicit organization predicate. A host must supply
real checks; a no-op callback does not establish authorization. #747's
`VerifyFenceTx` needs a verified adapter to the *same* transaction. The new
API does not wire #747, its plan store, or OPS's branch/session policy.
The PostgreSQL fixture proves that its GORM transaction exposes a `*sql.Tx`
through `tx.Statement.ConnPool` and uses it for a synthetic `FOR UPDATE`
fence check. Other database wrappers may differ and must fail closed if they
cannot provide that same transaction to the real fence checker.
For writes, the row callback also runs immediately before the save with a
separate copy of the kernel-normalized input. Host policy must authorize both
the proposed and normalized values; mutating its copy cannot change the write.
Values that require authorization after model-specific conversion remain a
host integration responsibility.

The receipt digest binds org, actor, model, version field, sorted IDs, expected
versions and patches. Receipt insertion and all writes share a transaction;
failure rolls them back. An authorized exact replay returns `true` and performs
no writes or post-commit effects; a different payload for the same org and
operation returns a conflict. The host must authorize replay without exposing
receipt details and must handle ambiguous commit outcomes by retrying the same
operation. Rows are locked in deterministic ID order, not source order.

Unsupported nested/related writes, extensions, stages, constraints, approvals,
stamps and model callbacks are rejected using the existing inline transaction
restrictions. Unknown registered before-update hooks are rejected rather than
silently skipped. Hosts may register audited hooks with
`RegisterBeforeUpdateTransactional`; they must use only `hc.DB` for database
work and have no irreversible external effects. The kernel runs them normally
and then rejects changes to the reviewed patch. Registration is a host
guarantee, not automatic proof. The kernel cannot detect arbitrary side effects in installed
GORM plugins, host callbacks, permission providers or database triggers. Hosts
must audit these before use; this primitive is not enabled in production here.

For supported models, the canonical update stamps audit fields that the model
and table actually declare, and queues the existing canonical `updated` event,
file cleanup and after-update hook until after commit. These are the existing
best-effort semantics, not transactional event durability: a crash after the
commit but before publishing can lose the event and leave event-driven cache
invalidation or other subscribers pending. Replaying the committed receipt
does not publish again. After-hooks may fail without rolling back the committed
rows. Hosts requiring a durable outbox in the mutation transaction or stronger
cache guarantees need additional work before enabling the target.
