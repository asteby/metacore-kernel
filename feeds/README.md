# Feed execution and persistence

`RunStore` is supplied by the host. Its `LockFeed` must serialize runs and
decisions for the same organization and feed across every process sharing the
store, including the complete sink application and ledger update. `List` with
limit 0 must include all runs. The in-memory implementation is for a single
process and is not durable.

Before calling a sink, the runner saves a `running` record containing the plan
and, for reviews, the decision. Another apply for that feed is blocked while a
running record exists. A crash, an apply error, or an unsuccessful final save
can leave the outcome unknown. The host must reconcile that run with the sink
and update its ledger state before retrying. This is not an atomic transaction
between the ledger and sink; a production sink should support idempotency by
run ID. Optional recovery and its host obligations are described in [RECOVERY.md](RECOVERY.md); it is disabled by default.

For approval, clients submit the `plan_hash` shown in the saved run as
`ReviewDecision.plan_hash`. The runner checks it against the complete saved
plan and the current feed specification. Changing the plan or specification
requires a new run and review. Sink implementations remain responsible for
detecting changes to their domain state since planning.

`PrepareReview` accepts an explicitly supplied frozen artifact and its expected
SHA-256, computes the fingerprint from the bytes, and saves a review without
calling `Apply` or resuming an earlier operation. It refuses unresolved runs,
requires an actor, and preserves hard stop guards and idempotency. Only the run
ledger is written; sink planning must be read-only. The host must authenticate
and authorize the actor, ensure artifact provenance and retention, and use the
returned hash with `Decide`. Preparation alone does not guarantee a source's
business cutoff or freeze domain state. A subsequent decision revalidates the
saved plan, current spec, idempotency and freshness under the feed lock.

`Runner.Reverse` uses the same per-feed lock and stores the reversal intent,
actor, notes, error and result on the original applied run. A completed
reversal is returned on repeat calls. Applied history remains applied for
deduplication and freshness purposes. An unresolved reversal blocks new applies.
After an unknown outcome it is retried only when the sink implements
`RetryableReversibleSink` and guarantees idempotency for the organization and
run ID. Otherwise the host must reconcile the outcome before retrying. The
sink must also protect domain state against subsequent changes. Ledger and sink
are not one transaction; a failed final save leaves the outcome unknown.
