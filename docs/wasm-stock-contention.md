# Stock batch contention: synthetic local experiment

This is a synthetic engineering experiment, not a production capacity estimate.
No customer data or production database was used. The opt-in PostgreSQL test
`TestStockContentionBenchmark` requires a separately confirmed disposable local
database and is skipped during ordinary CI.

For an isolated local test instance, run from the kernel checkout with
`SNAPSHOT_BENCH_DSN` pointing to the scratch database named
`snapshot_e2e_disposable`:

```sh
SNAPSHOT_CONTENTION_BENCH=1 SNAPSHOT_BENCH_CONFIRM_DISPOSABLE=1 \
  go test ./runtime/wasm -run '^TestStockContentionBenchmark$' -count=3 -v
SNAPSHOT_CONTENTION_BENCH=1 SNAPSHOT_BENCH_CONFIRM_DISPOSABLE=1 SNAPSHOT_BENCH_REVERSE=1 \
  go test ./runtime/wasm -run '^TestStockContentionBenchmark$' -count=3 -v
```

Set `SNAPSHOT_BENCH_WAREHOUSES=2` to create two cells for each synthetic
product instead of one.

## Method

Two separate OS processes, each representing a different organization, execute
5,105 synthetic absent-cell creates through the real `data_batch` host. Each
batch contains up to 40 stock creates and 40 associated ledger creates, with an
operation key. A third process repeatedly performs an ordinary stock update and
ledger insert in a separate transaction, pausing 10 ms between iterations. All
use the same physical stock table and its verified live-cell unique index.

Compare the current guarded path to a test-only control that omits the schema
guard while the index is known to exist and no concurrent DDL is allowed. The
control is **not safe for deployment**: it does not preserve the guarantee if
the index changes. The benchmark excludes feed parsing, WASM invocation,
network hops, authorization and durable feed storage. PostgreSQL 18 ran on a
local shared Windows host; other work on the machine was not controlled. Three
paired runs used guard first and three used control first. Times include the
two batch workers and ordinary writer, but not fixture creation.

| Order | Guarded wall time | Control wall time | Guarded batch p95 (both workers) | Control batch p95 (both workers) |
| --- | ---: | ---: | ---: | ---: |
| Guard first | 5.96 s | 5.67 s | 50–51 ms | 66 ms |
| Guard first | 7.55 s | 4.53 s | 92–94 ms | 46–48 ms |
| Guard first | 14.31 s | 11.24 s | 212–235 ms | 196–215 ms |
| Control first | 9.15 s | 14.56 s | 97–98 ms | 289–335 ms |
| Control first | 28.61 s | 7.83 s | 625–706 ms | 100–104 ms |
| Control first | 10.56 s | 6.22 s | 145–149 ms | 62–65 ms |

All six pairs completed 10,210 creates and their ledger entries without
errors. The ordinary writer completed 376–1,378 transactions per scenario,
with no errors; its p95 was 2–31 ms under the guard and 3–18 ms in the control.
An additional paired run with Go's race detector passed; its instrumented
timings are excluded from the table.
The guard serializes the two batch workers across organizations; ordinary row
writers remain compatible. The spread and reversal in one pair show substantial
noise, so neither a precise overhead multiplier nor a service-level objective
can be inferred from these samples. The slowest observed guarded batch p99 was
approximately 1.16 s, below the host's 10 s batch deadline in this experiment;
that does not rule out production timeouts or longer enclosing transactions.

### Two synthetic warehouses

The same test also ran with two cells per product: 10,210 cells and 256
batches per organization, or 20,420 cells total. Two pairs ran guard first and
two ran control first; each included the separate ordinary writer.

| Order | Guarded wall time | Control wall time | Guarded batch p95 (both workers) | Control batch p95 (both workers) |
| --- | ---: | ---: | ---: | ---: |
| Guard first | 23.06 s | 11.42 s | 206–207 ms | 58–62 ms |
| Guard first | 26.05 s | 20.89 s | 167–169 ms | 163–165 ms |
| Control first | 13.82 s | 11.85 s | 76 ms | 75–76 ms |
| Control first | 13.20 s | 9.05 s | 70–73 ms | 49–50 ms |

All four pairs completed with no batch or writer errors. The ordinary writer's
p95 ranged from 1.7–9.3 ms guarded and 3.1–9.4 ms in the control. The same
shared-host and incomplete-path limitations apply; these are synthetic counts,
not observations of any installation.

## Decision and remaining work

Retain the fail-closed guard as a temporary tradeoff for the draft: removing it
solely for performance would allow the required unique index to change between
validation and commit. Guarded batches on the same physical stock table serialize
across organizations, and long transactions or competing schema changes can delay
other batches or reach the host deadline. Ordinary row writers remain compatible.
This known limitation does not block review or integration testing, but these local
results do not establish deployment capacity. Before enabling, compare the complete
path and contention against the target deployment’s throughput and tail-latency
needs. Consider chunk scheduling and fairness across organizations. A replacement
guard is future work only when its safety is demonstrated.

An opt-in research probe tested a PostgreSQL `INSERT ... ON CONFLICT` with index
inference: different organizations inserted concurrently while one transaction
remained open. In one interrupted `DROP INDEX CONCURRENTLY`, the index became
invalid while still ready. This observation does not establish a safe
replacement: such a design must prove DDL races, constraint semantics, retries,
tenant scoping and all existing host mutation hooks before it can replace the
current guard. The probe is not wired into the host.
