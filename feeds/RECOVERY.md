# Recovering interrupted feed applications

Recovery is opt-in. Without `Runner.Recovery`, the existing behavior remains:
a running execution blocks subsequent applications until the host reconciles it.
A host enabling recovery must provide all of the following:

* A durable `RecoveryJournal` in host-owned trusted storage. `GormRecoveryJournal`
  has an explicit `Migrate` method; constructing it never changes the schema.
  Back up and retain the journal together with the feed ledger and sink receipts.
* A `RecoverableSink` whose `Resume` accounts for all previously committed and
  remaining effects under the same run ID. It must use durable, atomic receipt
  or equivalent evidence, preserve domain preconditions in the presence of
  ordinary writers, and return an error rather than guessing when evidence is
  missing or inconsistent. Its successful result describes the complete run.
* An `AuthorizeIntent` callback that authenticates the initiating caller on
  initial application, rechecks the saved execution actor's current organization
  and operation-specific permissions on recovery, and returns a context bound
  to that actor. The older `Authorize` callback remains supported for hosts that
  can enforce this distinction independently. For a
  reviewed plan the approver is the execution actor. The host must authorize
  the caller and supply the current trusted feed configuration to `Reconcile`.
* A cross-process `RunStore.LockFeed`, and bounded, cancellation-aware database
  and sink operations. `Reconcile` bounds lock acquisition and cooperative work
  using `RecoveryConfig.Timeout` (30 seconds by default). Recovery-enabled
  `Run` and `Decide` use `ExecutionTimeout` (five minutes by default) for the
  complete operation, including lock acquisition; shorter caller deadlines
  still apply. The lock must remain held until its release callback even if
  the context expires. Never release a lock while an uncooperative sink
  continues to write in another goroutine.

The journal records the original organization, actor, run ID, fingerprint,
idempotency key, complete configuration, plan and review decision before any
sink side effect. Recovery checks the saved plan and spec hashes, compares the
entire immutable intent and reauthorizes the execution actor under the feed
lock. A completed journal receipt is reused without invoking the sink. If the
process died before that receipt was saved, the opted-in sink resumes the same
run. The journal receipt is saved before finalizing the ledger, so another
interruption can reuse it. Both operations are retried safely after a failure.

`Run` attempts one reconciliation pass before applying the next input; a host
may call `Reconcile` explicitly (for example on startup or via a bounded worker)
without waiting for a new upload. There is no unbounded internal retry loop.
Unknown older runs without a journal, changed configuration, missing permission,
invalid evidence, partial failure or timeout return an actionable error and
remain closed; operators need a separately authorized resolution path rather
than an automatic unsafe unblock. Reversal recovery has its own contract.

This primitive does not register a sink, grant access, schedule recovery,
deploy a migration or activate feed writes. Integrating a host requires a trusted
adapter implementing the guarantees above, including immutable identity and
complete-run result semantics; implementing `Resume` by blindly calling an
arbitrary sink is unsafe.
