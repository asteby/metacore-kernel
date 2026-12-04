# WASM ABI (v1.10 — proposal, kernel-side)

The metacore kernel can run addon backends as sandboxed WebAssembly modules
via [wazero](https://wazero.io). This document is the kernel-side contract
between the guest (the addon) and the host (this kernel). The addon-author
view lives in [`metacore-sdk/docs/wasm-abi.md`](https://github.com/asteby/metacore-sdk/blob/main/docs/wasm-abi.md);
keep them in sync.

> Looking for Go / TinyGo helpers that consume these imports without
> hand-rolling the ABI? See [`docs/guest-go.md`](./guest-go.md) — the
> `github.com/asteby/metacore-kernel/guest` package wraps `event_emit`
> (and, over time, the rest of the host surface) behind typed Go APIs.

> ABI version: **1.10** (proposal — the `http_fetch` / `http_request` response
> envelope gains `body_base64` + `body_is_base64` for bodies that are not valid
> UTF-8; guests built against 1.0 – 1.9 keep working, the envelope for a UTF-8
> body is byte-identical to before).
> Bundled via `manifest.backend.runtime = "wasm"`.
> Implementation: `runtime/wasm/abi.go`, `runtime/wasm/capabilities.go`.

### Version history

| Version | Status   | Changes |
|---------|----------|---------|
| 1.0     | shipped  | initial surface: `log`, `env_get`, `http_fetch`. |
| 1.1     | proposal | adds `db_query` host import; guests built against 1.0 keep working. |
| 1.2     | proposal | adds `db_exec` host import (writes, scoped to `addon_<key>.*`, auto-rollback on error); requires the action handler to invoke the guest with `Host.InvokeInTx` so the guest's writes piggy-back on the action's `*gorm.DB` transaction. |
| 1.3     | proposal | adds `event_emit` host import; guests publish a `<name>, <payload>` pair through the kernel's in-process `events.Bus`. Capability gated by `event:emit <name>` and tenant-scoped by the per-invocation `orgID` the host carries on the context bag. |
| 1.4     | proposal | adds `data_mutate` host import; ONE org-scoped row mutation (`create` / `update` / `delete` with atomic `inc`) against a LOGICAL table resolved through the embedder-injected `TableResolver` (NOT the addon-schema `search_path`), followed by a post-commit `*dynamic.CanonicalEvent` on the host bus. Gated by `db:write <logical table>`. |
| 1.5     | proposal | adds `data_query` host import; read-only sibling of `data_mutate`: ONE org-scoped, equality-filtered SELECT against a LOGICAL table resolved through the SAME `TableResolver` (NOT the addon-schema `search_path` of `db_query`, whose shadow schemas hold no live rows in embedding hosts). Soft-delete aware (`deleted_at IS NULL` auto-appended). Gated by `db:read <logical table>`. No events. |
| 1.11    | proposal | adds `ctx_get` (read-only execution context: acting user id/email, role keys, the org's currency/tax/locale/timezone — the `env.user` / `env.company` of an Odoo module), each slice gated by a `ctx:user` / `ctx:roles` / `ctx:org_config` manifest capability, and makes `data_mutate` / `data_batch` **create** stamp the model's declared sequence-bound columns (folios) exactly like `POST /data` when the embedder wires `Host.WithSequenceStamp`. Additive: guests built against 1.0 – 1.10 keep working; a guest that already passes the folio (or mints it with `sequence_next`) is unaffected. See § 20 and § 14.10. |
| 1.12    | proposal | when the embedder wires `Host.WithStageMachine`, `data_mutate` / `data_batch` refuse a create or update that is not a declared stage transition (`invalid_transition`), the same rule as `dynamic.Service` Create/Update. Incrementing the lifecycle column is refused. Unwired hosts keep the previous behaviour. See § 14.11. |
| 1.13    | proposal | when the embedder wires `Host.WithExtensions`, `data_mutate` / `data_batch` / `data_query` accept `"<Ext>.<column>"` (and a nested object under the extension key) and read or write the 1:1 extension table instead of the owner table. Unwired hosts still reject a dotted column name. See § 14.12 and § 15.9. |
| 1.14    | proposal | `data_mutate` / `data_query` / `data_batch` copy `dynamic.CorrelationIDFromContext` onto `meta.correlation_id` and, on failure, onto `error.correlation_id`. The field is absent when the invocation context has no id. `envelopeVersion` stays `1`. See § 14.13. |
| 1.15    | proposal | adds `approval_consume` (redeem a supervisor PIN grant in one atomic host step), `approval_required` from `data_mutate` / `data_batch` guards, and the create stamp phase (`Host.WithCreateStamp`: snapshots and grant columns). See § 23 and § 24. |
| 1.16    | proposal | adds `edge_command`: a guest sends a command to a physical device of its org (CashDro, printer...) and gets back the answer the host carried over the device agent's authenticated connection, not a copy relayed by the browser. It is gated by `edge:command <device_key>.<command_kind>`, and only for device classes from the addon's own `edge_devices[]`. Idempotent per key, with a timeout capped at 60 s, and the device wait does not count against the guest's budget. See § 25. |
| 1.17    | proposal | adds `dns_resolve`: read-only DNS lookup (A/AAAA/CNAME/MX/TXT) of a name under a domain the invoking organization owns, for ownership proofs and record verification. Gated by a `domain:manage` capability AND the host policy `Host.WithDNS(resolver, authorize)` (fail-closed without it). Guests built against 1.0 – 1.16 keep working. See § 26. |
| 1.18    | proposal | `data_query` / `data_mutate` / `data_batch` classify a structural absence by SQLSTATE (42P01 on the requested table, 42703) as `source_unavailable` with `legacy_code: "db_error"`, `details{source,reason,owners,installed_owners,sqlstate,degradable}` and the driver `message` untouched; optional `Host.WithSourceOwners`. Every other DB error stays `db_error`. Guests built against 1.0 – 1.17 keep working (a `42P01` text match still matches). See § 15.5.1. |
| 1.19    | proposal | `data_query` accepts `on_absent` (`""` / `"error"` / `"empty"`; anything else is `invalid_request`). With `"empty"` a degradable structural absence is an empty SUCCESS (`data: {"rows":[],"truncated":false}`, identical with and without `aggregate`) carrying `meta.absent{source,reason,owners}` (plus `message` only for `schema_mismatch`), and the host applies the per-org install rule (owners known, none installed in the org => absent without querying the database). Without the flag nothing changes. `data_mutate` / `data_batch` ignore it. A host older than 1.19 ignores the key and answers the 1.18 error. See § 15.5.2. |
| 1.20    | proposal | adds `smtp_send`: deliver ONE ready-made RFC 5322 message over SMTP through the organization's own mail server (company mailbox, Office 365, Google Workspace, a relay). Gated by the `smtp:send` capability (a fixed host glob, or `connector:<connector>.<credential>` so the host comes from the org's connector, never from the guest), the SSRF rules of `http_request` (plus a connect-time IP check), submission ports only (25/465/587/2525), mandatory TLS (implicit TLS or a STARTTLS that must succeed), bounded recipients (50) / size (25 MiB) / time (60 s, not counted against the guest's budget). Guests built against 1.0 – 1.19 keep working. See § 27. |
| 1.21    | proposal | `sequence_next` (§ 17) accepts an optional `scope_value` (the partition of a `scope: column` sequence: issuer, clinic) and the host formats the v2 tokens `{yyyy}` `{yy}` `{mm}` `{dd}` `{scope}`; `Host.WithSequenceNextScoped` wires it (`dynamic.Service.NextSequenceScoped`). Additive: a request without `scope_value` is the 1.11 request; a host wired only with `WithSequenceNext` refuses a request that carries one (`scope_unsupported`). `assign_on: transition:<stage>` sequences are issued by `Service.Update` only: a stage move made through `data_mutate`/`data_batch` update does NOT number the row (K3b-class parity gap), and a create through them numbers only `assign_on: create` or a row created directly in the assign_on stage. The `approval_required` failure of `data_mutate`/`data_batch` also carries `error.policy` and `error.context` (the guard's approval policy and the values that triggered it). A `gapless` sequence is refused by `sequence_next` (its guarantee only holds through its bound column). `data_mutate`/`data_batch` create honours `scope_column`, `period` and `assign_on: create` through `WithSequenceStamp`. |
| 1.10    | proposal | `http_fetch` / `http_request` responses whose body is **not valid UTF-8** now travel as `body_base64` (standard base64) with `body_is_base64: true` and an EMPTY `body`; UTF-8 bodies are unchanged. Fixes silent corruption of every binary response (PDF / ZIP / image / XLSX): `encoding/json` rewrites each invalid byte as U+FFFD, so guests received corrupt bytes with a 200 status and no error. See § 3.1. |
| 1.6     | proposal | adds `http_request` (outbound HTTP with caller-supplied request headers as a JSON object — enables `Authorization`/`Accept` for authenticated third-party calls; same `http:fetch` capability + SSRF guard + 30 s timeout + 8 MiB cap as `http_fetch`, which is left unchanged and now delegates to the shared path with empty headers) and `connector_get` (resolves one org's credentials for a declared connector — the v3 `connectors` block — returning a JSON object; gated by `connector:read <key>` and tenant-scoped by the invocation `orgID`). Guests built against 1.0 – 1.5 keep working. |

## 1. Declaration

```json
"backend": {
  "runtime": "wasm",
  "entry": "backend/backend.wasm",
  "exports": ["resolve_ticket", "ping"],
  "memory_limit_mb": 64,
  "timeout_ms": 10000
}
```

Only symbols listed in `exports` can be dispatched by the host. Limits
default to 64 MiB and 10 s.

## 2. Required guest exports

Every WASM module MUST export:

### `memory`

The module's linear memory (default name `memory`). The host reads and
writes buffers through it.

### `alloc(size: i32) -> i32`

A bump (or pool) allocator the host calls to reserve `size` bytes in guest
memory before copying the request payload in. Return value is the guest
pointer. Must succeed for any size up to the configured memory limit.

### `<action_key>(ptr: i32, len: i32) -> i64`

One per entry in `exports`. `(ptr, len)` is the request body (JSON, by
convention). The return value is a **packed (ptr, len)** response:

```
result_i64 = (uint64(ptr) << 32) | uint64(len)
```

A return of `0` means "empty success". To signal an error, the guest writes
a JSON envelope of the form `{"error": "..."}` and the host-side surface
layer interprets it. Exceeding `timeout_ms` aborts the instance.

## 3. Host imports (module `metacore_host`)

The host module exposes these functions; all pointer arguments are i32 and
reference guest memory:

```
log(msgPtr i32, msgLen i32)
  -> void. Writes a structured log line tagged with the addon key.

env_get(keyPtr i32, keyLen i32) -> i64
  -> packed (ptr, len) in guest memory of the setting value, or 0 if missing.
     Backed by the installation's `settings` map; secrets are allowed.

http_fetch(urlPtr, urlLen, methPtr, methLen, bodyPtr, bodyLen i32) -> i64
  -> packed (ptr, len) of the response body. Subject to the addon's
     `http:fetch` capabilities and the egress SSRF guard (see capabilities.md).
     Response envelope: see § 3.1 — BINARY bodies arrive base64-encoded.

db_query(sqlPtr i32, sqlLen i32, argsPtr i32, argsLen i32) -> i64   [v1.1]
  -> packed (ptr, len) of a JSON envelope with rows. Scoped to the addon's
     own schema (`SET LOCAL search_path TO addon_<key>, public` per call) and
     gated by `db:read` capabilities for any cross-schema reference. Read-only
     in v1.1 — see § 9 for the full contract.

db_exec(sqlPtr i32, sqlLen i32, argsPtr i32, argsLen i32) -> i64    [v1.2]
  -> packed (ptr, len) of a JSON envelope reporting `rowsAffected` and the
     `lastInsertId` (when applicable). Mutating SQL only (`INSERT`, `UPDATE`,
     `DELETE`, `MERGE`). Scoped to `addon_<key>.*` and gated by the implicit
     `db:write addon_<key>.*` capability — cross-schema writes require an
     explicit `db:write <schema>.<table>` grant. **Requires** the host to have
     entered `Host.InvokeInTx`: the call piggy-backs on the action handler's
     `*gorm.DB` transaction so a non-zero error from the guest (or any
     panic / timeout) auto-rolls back the entire action. See § 10 for the
     full contract.

event_emit(eventPtr i32, eventLen i32, payloadPtr i32, payloadLen i32) -> i64 [v1.3]
  -> packed (ptr, len) of a JSON envelope reporting how many subscribers the
     payload reached. Publishes `<event>` + `<payload>` through the kernel's
     in-process `events.Bus`. Gated by the addon's `event:emit <name>`
     capability (wildcards `prefix.*` honoured) and tenant-scoped by the
     per-invocation `orgID` the host stashed on the context bag. Delivery is
     synchronous and best-effort: subscriber errors are logged but do not
     surface to the publisher. See § 12 for the full contract.

data_mutate(reqPtr i32, reqLen i32) -> i64                          [v1.4]
  -> packed (ptr, len) of a JSON envelope carrying `{id, before, after}`.
     One org-scoped row mutation (`create` / `update` / `delete`, with
     atomic `inc` deltas on update) against a LOGICAL table the embedding
     host resolves via `Host.WithTableResolver` — deliberately NOT the
     addon-schema search_path `db_exec` uses, so the write lands in the
     same physical rows the host's dynamic CRUD runtime serves. Gated by
     `db:write <logical table>`. After commit the host publishes the
     matching `*dynamic.CanonicalEvent` (`<addonKey>.<Model>.<action>`)
     on the events.Bus. See § 14 for the full contract.

data_query(reqPtr i32, reqLen i32) -> i64                           [v1.5]
  -> packed (ptr, len) of a JSON envelope carrying `{rows}`. Read-only
     sibling of data_mutate: one org-scoped, equality-filtered SELECT
     against a LOGICAL table resolved via the SAME `Host.WithTableResolver`
     hook — deliberately NOT the addon-schema search_path `db_query` scopes
     to, whose shadow schemas hold no live rows in embedding hosts (ops).
     The host injects `organization_id = ?` on every query and appends
     `deleted_at IS NULL` when the table is soft-deletable. Gated by
     `db:read <logical table>` (a `db:write` grant implies read). Limit
     default 50, max 200. Publishes nothing. See § 15 for the full
     contract.
```

The host allocates response buffers inside guest memory via `alloc`, writes
into them, and returns the packed pointer. The guest is responsible for
reading before triggering another allocation.

### 3.1 `http_fetch` / `http_request` response envelope

Both outbound-HTTP imports write the same flat JSON object into guest memory
on a completed request (failures use the `{error, message}` shape of § 7):

```json
{ "status": 200, "body": "<upstream body as text>" }
```

**Binary responses (ABI 1.10).** The `body` field is a JSON string, and Go's
`encoding/json` replaces every byte that is not valid UTF-8 with U+FFFD when
it serialises one. A PDF, ZIP, image or XLSX carried that way reaches the
guest **corrupt**, with a `200` status and no error anywhere — the worst kind
of failure, because the data looks fine until someone opens the file, possibly
years later. (The case that surfaced it: the SAT-mandated CFDI copy an addon
must retain for five years.)

So the host inspects the CONTENT of the body — not the `Content-Type` header,
which upstreams mislabel routinely — and, when it is **not** valid UTF-8,
switches transport:

```json
{ "status": 200, "body": "", "body_base64": "JVBERi0xLjcK...", "body_is_base64": true }
```

| Field            | Type   | Present when                                       |
|------------------|--------|----------------------------------------------------|
| `status`         | number | always                                             |
| `body`           | string | always — **empty** when `body_is_base64` is true   |
| `body_base64`    | string | only when the body is not valid UTF-8 (std base64) |
| `body_is_base64` | bool   | only when the body is not valid UTF-8 (always true)|

Rules for guests:

- **Read `body_is_base64` first.** When it is true, decode `body_base64` with
  standard base64 (`encoding/base64.StdEncoding`) and ignore `body`.
- The `guest` helper package does this for you: `HttpResponse.Body` always
  holds the upstream bytes verbatim, and `HttpResponse.BodyIsBase64` reports
  which transport was used. See [`docs/guest-go.md`](./guest-go.md).
- A guest that predates 1.10 and keeps reading `body` now receives **zero
  bytes** for a binary response instead of corrupt ones. That is deliberate:
  an empty PDF fails immediately and visibly, corrupt bytes do not. No correct
  guest can regress, since the bytes it used to receive on that branch were
  already wrong.
- An **empty** body is valid UTF-8 and stays on the plain `body` path, so a
  `204` or a `HEAD` never looks binary.

Sizes: the 8 MiB response cap applies to the RAW upstream bytes, before
encoding. Base64 inflates what the guest must hold by ~33% (≈10.7 MiB worst
case), well inside the 64 MiB default guest memory limit — the cap is
deliberately not lowered, since that would penalise text responses this
contract does not affect.

## 4. Minimal TinyGo example

```go
// backend/main.go — stub que recibe payload y devuelve eco.
package main

import (
	"encoding/json"
	"unsafe"
)

//go:wasmimport metacore_host log
func hostLog(ptr, length uint32)

// alloc es el bump allocator que el host llama antes de escribir el payload.
//
//go:export alloc
func alloc(size uint32) uint32 {
	buf := make([]byte, size)
	return uint32(uintptr(unsafe.Pointer(&buf[0])))
}

// ping recibe (ptr, len) y devuelve un i64 packeado (ptr<<32)|len.
//
//go:export ping
func ping(ptr, length uint32) uint64 {
	in := unsafe.Slice((*byte)(unsafe.Pointer(uintptr(ptr))), length)
	var req struct{ Message string `json:"message"` }
	_ = json.Unmarshal(in, &req)

	msg := []byte("hello from wasm: " + req.Message)
	hostLog(uint32(uintptr(unsafe.Pointer(&msg[0]))), uint32(len(msg)))

	resp, _ := json.Marshal(map[string]string{"reply": "pong", "echo": req.Message})
	p := uint32(uintptr(unsafe.Pointer(&resp[0])))
	return (uint64(p) << 32) | uint64(len(resp))
}

func main() {} // requerido por tinygo
```

## 5. Building

### With TinyGo directly

```bash
tinygo build -target=wasi -opt=z -no-debug -o backend/backend.wasm ./backend/
```

Flags explained:

- `-target=wasi` — enables WASI stdlib shims needed for `encoding/json`.
- `-opt=z` — optimize for size. Typical backends end up 100-400 KiB.
- `-no-debug` — drops DWARF sections; the host does not need them.

### With the CLI wrapper

```bash
metacore compile-wasm .
```

Equivalent to the command above, but with the correct flags and output path
derived from `manifest.backend.entry`.

## 6. Memory & reentrancy rules

- The host **reuses one module instance per (addon, installation)**
  (`getOrInstantiate` caches it). Globals, the guest heap and allocator state
  **persist between calls** of the same installation; do not rely on a clean
  slate and do not keep tenant-specific data in globals across installations
  (each installation has its own instance, but a single one serves all of its
  calls). Never treat guest memory as durable storage: the instance is
  discarded and re-created after a trap, a timeout/cancel that closes the
  module, a memory-limit eviction, an addon reload/upgrade, or a host restart.
- Because the instance persists, a bump allocator that never frees will grow
  across calls; free or reset in the guest. `memory_limit_mb` (0/absent =
  256 MiB global ceiling, never higher) is a HARD limit enforced inside the
  call: `memory.grow` past it fails (the guest traps / OOMs, the instance is
  evicted); a post-call size check remains as backstop and a module whose
  declared initial memory exceeds it is rejected at load. See § 22.3.
- Callbacks into host imports are synchronous. With the default pool size (1)
  the host serializes invocations per installation; with a larger pool (§ 22)
  invocations of one installation may run in parallel on distinct instances.

## 7. Error surface

Return packed pointer to a JSON object. The recommended shape is:

```json
{ "error": { "code": "not_found", "message": "ticket 42 missing" } }
```

The host forwards this verbatim to the caller (webhook response, action
result, tool invocation). Panics and abort traps are reported as
`{"code": "runtime_error"}`.

## 8. Capability enforcement

Host imports check the addon's compiled capabilities before execution:

- `http_fetch` calls `Capabilities.CanFetch(url)`.
- `db_query` (v1.1) parses the SQL, walks every referenced relation, and
  calls `Capabilities.CanReadModel(<schema>.<table>)` for any reference
  that resolves outside `addon_<key>`. The owning addon's own schema is
  always permitted (implicit `addon_<key>.*`).
- `db_exec` (v1.2) parses the SQL, asserts the top-level statement is a
  mutation (`INSERT` / `UPDATE` / `DELETE` / `MERGE`), and walks every target
  relation. `Capabilities.CanWriteModel(<schema>.<table>)` is called for any
  target outside `addon_<key>`; the addon's own schema is always permitted
  via the implicit `db:write addon_<key>.*` capability. Pure subquery
  references in `WHERE` / `RETURNING` go through the `db_query` read path
  (`CanReadModel`).
- `event_emit` (v1.3) does **not** re-implement the capability scan inline:
  it forwards directly to `events.Bus.Publish(ctx, addonKey, event, orgID,
  payload)`, which already gates publication through the same
  `security.Enforcer.CheckCapability(addonKey, "event:emit", event)` path —
  i.e. `Capabilities.CanEmit(event)`. The host's only added enforcement is
  validating the event name (§ 12.2) and ensuring an `orgID` is bound to the
  invocation (§ 12.6).

If an import is denied, the host returns a packed buffer whose JSON payload
contains `{"error":{"code":"forbidden","message":"..."}}`.

## 9. `db_query` — scoped read-only SQL (v1.1)

`db_query` is the dedicated database import. It is intentionally narrow: a
single read-only statement, scoped to the addon's schema, parameterised, and
capability-checked. Mutating SQL belongs to a separate `db_exec` import that
will land in a future minor version.

### 9.1 Signature

```
db_query(sqlPtr i32, sqlLen i32, argsPtr i32, argsLen i32) -> i64
```

| Param      | Type | Meaning                                                                |
|------------|------|------------------------------------------------------------------------|
| `sqlPtr`   | i32  | Guest pointer to the SQL text.                                         |
| `sqlLen`   | i32  | Length in bytes (UTF-8). Hard cap: 16 KiB.                             |
| `argsPtr`  | i32  | Guest pointer to a JSON array of positional arguments. May be `0`.     |
| `argsLen`  | i32  | Length of the JSON array buffer. `0` if the query has no parameters.   |
| **return** | i64  | Packed `(ptr<<32)\|len` of the response envelope (see § 9.4).          |

A return of `0` is reserved and currently never produced — `db_query` always
allocates an envelope, even for zero-row results.

### 9.2 SQL contract

- **Read-only**: only `SELECT` (and `WITH … SELECT`) is accepted in v1.1.
  Any other top-level statement (`INSERT`, `UPDATE`, `DELETE`, `MERGE`,
  `CREATE`, `DROP`, `ALTER`, `TRUNCATE`, `COPY`, `GRANT`, `SET`, `CALL`,
  `DO`, `LISTEN`, `NOTIFY`, `BEGIN`, `COMMIT`) is rejected with
  `invalid_sql`.
- **Single statement**: the input is parsed into a statement list and must
  contain exactly one node. Trailing `;` is tolerated; multi-statement
  payloads are rejected with `invalid_sql`.
- **Parameters**: positional placeholders use Postgres syntax (`$1`, `$2`,
  …). The arg count must equal the highest placeholder index — otherwise
  `arg_count_mismatch`.
- **No `SET search_path`**: the host issues `SET LOCAL search_path` on
  every call and rejects guest-side overrides at parse time.
- **No `pg_*` / `information_schema`** lookups in v1.1 — these are
  filtered to keep the surface explainable. (Schema introspection has its
  own dedicated import on the roadmap.)

### 9.3 Schema scope & capability check

The host wraps every invocation in a transaction-scoped `SET LOCAL
search_path TO addon_<key>, public`. Bare table names therefore resolve
against the addon's own schema first.

For each parsed relation reference the host computes a fully-qualified
`<schema>.<table>` and decides:

| Reference                         | Outcome                                                                  |
|-----------------------------------|--------------------------------------------------------------------------|
| Bare name resolved into `addon_<key>` | Allowed. Implicit `addon_<key>.*` capability.                        |
| `addon_<key>.<table>` (qualified) | Allowed.                                                                 |
| `public.<table>` or other schema  | Requires `db:read <schema>.<table>` or `db:read <schema>.*`.             |
| `pg_*` / `information_schema.*`   | Always denied (`forbidden`, `reason: "introspection_disabled"`).         |

> **Enforcement contract (since v0.10.2, extended in v0.10.3 and again in
> v0.11.x):** the rules above are **enforced at the AST layer**, not
> soft-guaranteed by `SET LOCAL search_path`. Every `db_query` payload is
> parsed with libpg_query (`github.com/pganalyze/pg_query_go`) and the
> walker pulls every relation reference reachable from the statement:
> `RangeVar` nodes in top-level FROM tables, JOIN arms, CTE bodies,
> RangeSubselect derived tables, `IN(SELECT …)` SubLinks,
> UNION/INTERSECT/EXCEPT arms and `VALUES` rows; `RangeFunction` nodes
> (function-as-table — `SELECT * FROM other.fn(args)`) whose
> schema-qualified function name is gated like any other relation;
> `RangeTableFunc` nodes (the `XMLTABLE` SQL construct — the SQL
> construct itself isn't user-defined so there's no function name to
> gate, but the walker descends through its `PASSING` document
> expression, namespace declarations and per-column `PATH` / `DEFAULT`
> expressions so any nested cross-schema read trips the gate); and
> `JsonTable` nodes (the `JSON_TABLE` SQL construct — same idea, the
> walker descends through `context_item` / `PASSING` arguments / nested
> `NESTED PATH` columns / `ON EMPTY` / `ON ERROR` `DEFAULT` expressions).
> Each reference is then matched against the addon's compiled `db:read`
> capability list individually — a partial grant (e.g. `db:read public.*`
> while a join also references `billing.invoices`) denies the call before
> the driver is touched. A parse failure rejects the statement with
> `invalid_sql` rather than degrading to "permit". Prior to v0.10.2 this
> was a soft-guarantee: `SET LOCAL search_path` masked bare names but a
> guest writing `SELECT * FROM public.users` or another addon's schema
> explicitly slipped past the gate. v0.10.3 closed the function-as-table
> vector that the v0.10.2 walker missed because libpg_query exposes
> `FuncCall` nodes separately from `RangeVar`. v0.11.x closes the
> XML/JSON-based table function vector (`XMLTABLE` / `JSON_TABLE`) that
> the v0.10.3 walker missed because libpg_query exposes those as their
> own `RangeTableFunc` / `JsonTable` nodes. See commits
> [`fix(security): enforce cross-schema gating in db_query via AST walk`](https://github.com/asteby/metacore-kernel/commit/HEAD),
> [`fix(security): apply AST gating to db_exec + RangeFunction cross-schema`](https://github.com/asteby/metacore-kernel/commit/HEAD)
> and
> [`fix(security): extend AST gating to RangeTblFunc (XMLTABLE / JSON_TABLE)`](https://github.com/asteby/metacore-kernel/commit/HEAD)
> for the fixes.

Cross-tenant scoping (org filters) is **orthogonal** and applied by the
host transparently for any model that carries an `org_id` column — see
[`permissions.md`](./permissions.md) for the row-level rules.

### 9.4 Response envelope

The response follows the kernel `{success, data, meta}` convention:

```json
{
  "success": true,
  "data": {
    "rows":    [ { "id": 1, "title": "..." }, … ],
    "rowCount": 42,
    "columns": [
      { "name": "id",    "type": "int8" },
      { "name": "title", "type": "text" }
    ]
  },
  "meta": {
    "schema":     "addon_tickets",
    "durationMs": 7,
    "truncated":  false
  }
}
```

Errors share the same outer shape:

```json
{
  "success": false,
  "error":   { "code": "forbidden", "message": "addon \"tickets\" lacks db:read \"billing.invoices\"", "message_key": "wasm.host.error.forbidden" },
  "meta":    { "schema": "addon_tickets", "durationMs": 1 }
}
```

Every host import (`db_query`, `db_exec`, `data_query`, `data_mutate`,
`data_batch`, `sequence_next`, `ctx_get`, `event_emit`, `routing_resolve`,
`approval_request`) returns this `error` object on failure: `code` is the
stable machine code, `message` the concrete cause, and `message_key`
(`wasm.host.error.<code>`) the i18n key. A guest handler that fails because
of a host error should return that object (or at least its `code` and
`message`) in its own `{success:false,error}` envelope instead of a generic
code such as `order_create_failed`: the event dispatcher copies it into
`event_deliveries.last_error` and the `dispatch.delivery_dead` log. The
dispatcher also unwraps a host envelope a guest pasted verbatim into its
message (`upsert x: {"error":{…}}` → `upsert x: host <code>: <message>`),
appends `[message_key]` when present, and marks a delivery whose module never
loaded as such instead of a bare "not loaded".

Defined error codes:

| Code                  | When                                                                |
|-----------------------|---------------------------------------------------------------------|
| `invalid_sql`         | Parse failure, multi-statement, non-`SELECT`, banned construct.     |
| `arg_count_mismatch`  | Highest `$N` placeholder ≠ JSON args length.                        |
| `arg_decode`          | `argsPtr/argsLen` is not valid JSON or contains an unsupported type.|
| `forbidden`           | Capability check failed for one of the referenced relations.        |
| `query_timeout`       | Statement exceeded the per-call DB deadline (default 5 s, see § 9.5).|
| `row_limit_exceeded`  | Result set exceeded the configured row cap (default 10 000).        |
| `db_error`            | Underlying driver/SQL error (message redacted, code preserved).     |

### 9.5 Limits

| Knob                | Default | Configurable via                                  |
|---------------------|---------|---------------------------------------------------|
| Max SQL length      | 16 KiB  | host-side (`runtime/wasm` config).                |
| Max args            | 64      | host-side.                                        |
| Per-call deadline   | 5 s     | bounded by `manifest.backend.timeout_ms` (lower wins). |
| Max rows            | 10 000  | host-side; emits `row_limit_exceeded` past it.    |
| Max response bytes  | 8 MiB   | host-side; mirrors the `http_fetch` cap.          |

### 9.6 Allowed argument types

JSON args are decoded into the driver's native types as follows:

| JSON                      | Postgres parameter type    |
|---------------------------|----------------------------|
| `null`                    | `NULL`                     |
| `true` / `false`          | `bool`                     |
| integer literal           | `int8`                     |
| floating literal          | `float8`                   |
| string                    | `text`                     |
| `{"$bytes": "<base64>"}`  | `bytea`                    |
| `{"$uuid":  "<uuid>"}`    | `uuid`                     |
| `{"$ts":    "<RFC3339>"}` | `timestamptz`              |

Plain JSON arrays/objects are rejected with `arg_decode` — the driver-level
`jsonb` round-trip is intentionally explicit (`{"$jsonb": …}` is reserved
for v1.2 once nested encoding is finalised).

### 9.7 Out of scope for v1.1

These are deliberately **not** in v1.1 and will land as separate proposals
once the read path is exercised in production:

- `db_exec` for `INSERT`/`UPDATE`/`DELETE` — **lifted in v1.2**, see § 10.
- Streaming cursors. v1.1 buffers the full result set in host memory; large
  reports should pre-aggregate in SQL.
- Prepared-statement caching across invocations. Each call re-prepares.
- Schema introspection (`information_schema`). A dedicated import will
  expose a curated subset.

## 10. `db_exec` — addon-scoped writes (v1.2)

`db_exec` is the dedicated mutation import. It is intentionally narrow: a
single mutating statement, scoped to the addon's own schema, parameterised,
capability-checked, and **always executed inside a transaction**.

Which transaction depends on how the host entered, and this determines how
much atomicity the guest actually gets:

| Entry point | Transaction | Guarantee the guest can rely on |
|---|---|---|
| `Host.InvokeInTx` / `InvokeForInTx` with an **open transaction** | The caller's | Every `db_exec` in the invocation shares the surrounding action's commit/rollback fate. An error inside the guest rolls back the whole action atomically (manifest record write + side-effects + audit row). |
| `Host.Invoke` / `InvokeFor`, or `InvokeInTx` with a nil / non-transaction handle | One the kernel opens per call | Each `db_exec` call is atomic **on its own**. There is **no** atomicity *between* two calls: if the second fails, the first stays committed. |

> **The second row is the one that bites.** A guest that groups several
> writes expecting them to land together only gets that on the first row.
> On the second, a partial failure leaves partial data with no error and no
> rollback — so a guest that may run outside an action must either express
> its change as a single statement (a conditional `UPDATE … WHERE` is atomic
> by itself) or compensate explicitly on every error path. The `customers`
> addon's credit gate is the worked example.
>
> The kernel determines which row applies by **inspecting the handle**, not
> by trusting the caller: a `*gorm.DB` that is not actually in a transaction
> gets one opened for it. Before v0.94.0 this was a nil-check, so an
> embedder passing its connection *pool* to `InvokeInTx` silently got
> neither row — autocommit, no rollback, and `SET LOCAL search_path`
> degraded to a no-op. See metacore-kernel#270.

Action triggers wired with `Trigger.Type="wasm"` + `RunInTx=true` satisfy the
first row (see audit
[`docs/audits/2026-05-04-action-trigger-gap.md`](audits/2026-05-04-action-trigger-gap.md)).

### 10.1 Signature

```
db_exec(sqlPtr i32, sqlLen i32, argsPtr i32, argsLen i32) -> i64
```

| Param      | Type | Meaning                                                                |
|------------|------|------------------------------------------------------------------------|
| `sqlPtr`   | i32  | Guest pointer to the SQL text.                                         |
| `sqlLen`   | i32  | Length in bytes (UTF-8). Hard cap: 16 KiB.                             |
| `argsPtr`  | i32  | Guest pointer to a JSON array of positional arguments. May be `0`.     |
| `argsLen`  | i32  | Length of the JSON array buffer. `0` if the statement has no parameters.|
| **return** | i64  | Packed `(ptr<<32)\|len` of the response envelope (see § 10.4).         |

A return of `0` is reserved and currently never produced — `db_exec` always
allocates an envelope, even for zero-row mutations.

### 10.2 SQL contract

- **Mutating only**: only `INSERT`, `UPDATE`, `DELETE` and `MERGE` (and a
  leading `WITH … <mutation>` whose final statement is one of those four)
  are accepted. Any other top-level statement (`SELECT`, `CREATE`, `DROP`,
  `ALTER`, `TRUNCATE`, `COPY`, `GRANT`, `SET`, `CALL`, `DO`, `LISTEN`,
  `NOTIFY`, `BEGIN`, `COMMIT`, `ROLLBACK`, `SAVEPOINT`) is rejected with
  `invalid_sql`. Read-only queries belong to `db_query`. Conflict actions
  inside the statement are not the `DO` utility statement and are allowed:
  `INSERT … ON CONFLICT … DO NOTHING | DO UPDATE SET …` and MERGE's
  `THEN DO NOTHING`.
- **Single statement**: parsed into a statement list and must contain
  exactly one top-level node. Trailing `;` is tolerated; multi-statement
  payloads are rejected with `invalid_sql`.
- **Transaction control is forbidden**: `BEGIN`, `COMMIT`, `ROLLBACK`,
  `SAVEPOINT`, `RELEASE` and `SET TRANSACTION` are rejected at parse time.
  The host owns the transaction; the guest only contributes statements to
  it.
- **Parameters**: positional placeholders use Postgres syntax (`$1`, `$2`,
  …). The arg count must equal the highest placeholder index — otherwise
  `arg_count_mismatch`. JSON arg encoding matches § 9.6 verbatim.
- **No `SET search_path`**: the host issues `SET LOCAL search_path` on
  every call and rejects guest-side overrides at parse time.
- **No `pg_*` / `information_schema` writes** — always denied
  (`forbidden`, `reason: "introspection_disabled"`).
- **`RETURNING` is allowed.** As of kernel v0.11.0 the returned rows are
  projected into `data.rows` (same shape as `db_query.data.rows`) and
  `data.columns` carries the column metadata. Earlier kernels accepted the
  clause at parse time but discarded the rows — only `rowsAffected` reached
  the guest. The row cap from § 9.5 applies; exceeding it triggers
  `row_limit_exceeded` and rolls back the action (see § 10.7). When the
  statement does not include a `RETURNING` clause the response envelope
  omits `rows` and `columns` entirely (back-compat with the pre-v0.11
  shape).

### 10.3 Schema scope & capability check

The host issues `SET LOCAL search_path TO addon_<key>, public` once when it
opens the action transaction, so bare table names resolve against the
addon's own schema first (mirrors `db_query`).

For each parsed **target** relation reference (the relation being mutated)
the host computes a fully-qualified `<schema>.<table>` and decides:

| Reference                              | Outcome                                                                              |
|----------------------------------------|--------------------------------------------------------------------------------------|
| Bare name resolved into `addon_<key>`  | Allowed. Implicit `db:write addon_<key>.*` capability.                               |
| `addon_<key>.<table>` (qualified)      | Allowed.                                                                             |
| `public.<table>` or other schema       | Requires explicit `db:write <schema>.<table>` or `db:write <schema>.*`.              |
| `pg_*` / `information_schema.*`        | Always denied (`forbidden`, `reason: "introspection_disabled"`).                     |

`USING` / `FROM` source relations in `UPDATE` / `DELETE` and subqueries in
`WHERE` / `RETURNING` go through the **read** capability check
(`db:read`), since the guest is only inspecting them — same rules as
`db_query` (§ 9.3).

> **Enforcement contract (since v0.10.3, extended in v0.11.x):** the rules
> above are **enforced at the AST layer**, paralleling the `db_query`
> walk in § 9.3. The pre-v0.10.3 path only checked the implicit
> `db:write addon_<key>.*` capability and trusted `SET LOCAL search_path`
> to scope bare names — a guest writing
> `UPDATE public.users SET role = 'admin'` (or any other cross-schema
> mutation) bypassed the gate entirely. Every `db_exec` payload is now
> parsed with libpg_query and the walker tags each reference by the
> capability axis it needs: the DML target (the `Relation` field of an
> `InsertStmt` / `UpdateStmt` / `DeleteStmt` / `MergeStmt` at any nesting
> depth, including inside a `WITH … <DML>` CTE body) gets gated under
> `db:write`; read-only sources (`UPDATE.FROM`, `DELETE.USING`, `MERGE`
> source, `INSERT.SELECT`, `RETURNING` / `WHERE` subqueries, CTE bodies
> that are themselves SELECTs) get `db:read`. A function-as-table
> reached from within a DML scope
> (`INSERT INTO t SELECT * FROM other.fn()`) is gated under **both**
> axes — a `setof`-returning function can read and write state and the
> AST gives us no way to tell which, so the declared capabilities must
> cover both `db:read <schema>.<fn>` and `db:write <schema>.<fn>` to let
> the call through. The XML/JSON table-function constructs (`XMLTABLE`,
> `JSON_TABLE`) are SQL constructs rather than callable functions, so
> there's no function name to gate at the construct level — but any
> nested `RangeVar` / `RangeFunction` reached through their `PASSING`
> document expression, named PASSING arguments, namespace declarations,
> per-column `PATH` / `DEFAULT` expressions, or `NESTED PATH` children
> still trips the surrounding capability axis. The `db_exec` host import
> signature is unchanged. Parse failure rejects with `invalid_sql`; the
> AST top-level check also rejects a `WITH … SELECT` payload so
> `db_exec` can't be used as a SELECT bypass. See commits
> [`fix(security): apply AST gating to db_exec + RangeFunction cross-schema`](https://github.com/asteby/metacore-kernel/commit/HEAD)
> and
> [`fix(security): extend AST gating to RangeTblFunc (XMLTABLE / JSON_TABLE)`](https://github.com/asteby/metacore-kernel/commit/HEAD)
> for the fixes.

Cross-tenant scoping (`org_id` row-level filters) is **orthogonal** and
applied transparently by the host for any model that carries an `org_id`
column — see [`permissions.md`](./permissions.md). For mutations the host
also rejects `UPDATE` / `DELETE` whose `WHERE` clause does not constrain
`org_id` to the principal's org (`forbidden`, `reason: "missing_org_filter"`).

### 10.4 Response envelope

Success follows the kernel `{success, data, meta}` convention:

```json
{
  "success": true,
  "data": {
    "rowsAffected": 3,
    "rows": [
      { "id": "8b1f…", "status": "refunded", "amount_cents": 4200 }
    ],
    "columns": [
      { "name": "id",           "type": "uuid" },
      { "name": "status",       "type": "text" },
      { "name": "amount_cents", "type": "int8" }
    ]
  },
  "meta": {
    "schema":     "addon_refunds",
    "durationMs": 11
  }
}
```

- `rows` / `columns` are present **only** when the statement includes a
  `RETURNING` clause (v0.11.0+). The shape mirrors `db_query` so guests can
  use the same decoder for read and write results. Statements without
  `RETURNING` keep the legacy envelope (`rowsAffected` only) verbatim —
  back-compat with consumers written before v0.11.0.
- When `rows` is present, `rowsAffected` equals `len(rows)` so a guest can
  read either without checking which shape it received.

Errors share the same outer shape and **always** roll back the action (see
§ 10.7):

```json
{
  "success": false,
  "error":   { "code": "forbidden", "message": "addon \"refunds\" lacks db:write \"billing.invoices\"" },
  "meta":    { "schema": "addon_refunds", "durationMs": 1, "txId": "tx_01HXY…" }
}
```

Defined error codes (in addition to those shared with `db_query`):

| Code                  | When                                                                  |
|-----------------------|-----------------------------------------------------------------------|
| `invalid_sql`         | Parse failure, multi-statement, non-mutation, banned tx-control verb. |
| `arg_count_mismatch`  | Highest `$N` placeholder ≠ JSON args length.                          |
| `arg_decode`          | `argsPtr/argsLen` is not valid JSON or contains an unsupported type.  |
| `forbidden`           | Capability check failed for one of the target / source relations.     |
| `missing_org_filter`  | `UPDATE` / `DELETE` did not constrain `org_id` to the principal's org.|
| `query_timeout`       | Statement exceeded the per-call DB deadline (default 5 s, see § 10.5).|
| `row_limit_exceeded`  | `RETURNING` produced more rows than the configured cap (default 10 000).|
| `constraint_violation`| Underlying SQLSTATE 23xxx (FK / unique / check). Driver detail redacted; SQLSTATE preserved in `error.sqlstate`. |
| `serialization_failure`| Underlying SQLSTATE 40001 / 40P01 (concurrent-update conflict). Caller is expected to retry the whole action. |
| `db_error`            | Any other driver/SQL error (message redacted, SQLSTATE preserved).    |

### 10.5 Limits

| Knob                | Default | Configurable via                                       |
|---------------------|---------|--------------------------------------------------------|
| Max SQL length      | 16 KiB  | host-side (`runtime/wasm` config). Mirrors `db_query`. |
| Max args            | 64      | host-side. Mirrors `db_query`.                         |
| Per-call deadline   | 5 s     | bounded by `manifest.backend.timeout_ms` (lower wins). |
| Max `db_exec` calls per invocation | 32 | host-side. Caps blast radius of a runaway guest. |
| Max `RETURNING` rows | 10 000 | host-side; emits `row_limit_exceeded` past it.         |
| Max response bytes  | 8 MiB   | host-side; mirrors `db_query` and `http_fetch`.        |

The per-call deadline is enforced by `SET LOCAL statement_timeout` inside
the action transaction. The action-level deadline (`Trigger.TimeoutMs` or
`BackendSpec.TimeoutMs`) still bounds the total wall time of the guest;
the lower of the two wins.

### 10.6 Transaction reuse — the `*gorm.DB` contract

`db_exec` is the only host import whose *atomicity* depends on how the
host entered (§ 10). It is safe to call either way — via `Host.Invoke` it
runs in a transaction the kernel opens per call — but only the `InvokeInTx`
path shares the caller's commit/rollback fate. The entry point:

```go
// runtime/wasm/wasm.go (sketch — implementation lives in v1.2 PR)
func (h *Host) InvokeInTx(
    ctx context.Context,
    tx *gorm.DB,                 // <- the action handler's open transaction
    installation uuid.UUID,
    addonKey, funcName string,
    payload []byte,
    settings map[string]string,
    principal Principal,         // org_id, user_id, locale
) ([]byte, error)
```

`InvokeInTx` stashes `tx` (alongside `principal`) on the per-invocation
context bag (`runtime/wasm/capabilities.go:invocation`). When the guest
calls `db_exec`, the host import:

1. Reads `inv := invocationFrom(ctx)`.
2. Selects the transaction to run on: `inv.tx` when it is genuinely an
   open transaction, otherwise one opened per call on `inv.db` (§ 10).
3. Parses + validates the SQL (§ 10.2) and capability-checks each target
   relation (§ 10.3).
4. Decodes the JSON args (§ 9.6).
5. Issues `SET LOCAL search_path` (§ 10.2) to scope bare table names.
6. Executes the statement on `WithContext(callCtx)` so the per-call
   statement timeout and the cancellation bound by `Trigger.TimeoutMs`
   are honoured.
7. On driver error, surfaces the JSON error envelope to the guest. When
   the kernel opened the transaction itself it also rolls it back; when
   running on the **caller's** transaction it does not — see the warning
   below.

> **No per-call savepoint.** Earlier revisions of this section specified a
> `SAVEPOINT addon_<key>_exec_<n>` around each call, so that a failed
> statement would unwind only that call and the guest could recover and
> keep going. **That was never implemented.** On the caller's-transaction
> path a driver error leaves the surrounding transaction in Postgres'
> aborted state (SQLSTATE 25P02), where every subsequent statement fails
> until someone rolls back. A guest that catches `constraint_violation`
> and continues issuing `db_exec` calls inside an action will therefore
> see every one of them fail. Treat any `db_exec` error inside an action
> as terminal for that invocation: return `{success:false}` and let the
> host roll back.

Reusing the *same* `*gorm.DB` handle (rather than opening a sibling
session) is load-bearing for two reasons:

- **Atomicity with the action mutation.** The action handler typically
  performs its own write (e.g. `db.Save(record)`) inside `tx`; pairing the
  guest's `db_exec` writes with the **same** `tx` is what makes the whole
  action atomic.
- **Org filter inheritance.** The host installs an `org_id` GORM scope on
  the action transaction at open time; reusing `tx` means every `db_exec`
  inherits the filter without the guest having to pass `org_id` itself.

The host **never** spawns goroutines that touch `inv.tx` — wazero already
never shares an instance between two concurrent calls (pool slot exclusivity,
`runtime/wasm/pool.go`), so the
single-writer contract of `*gorm.DB` is preserved.

### 10.7 Auto-rollback contract

The transaction lifecycle is owned entirely by the host. The guest cannot
issue `BEGIN` / `COMMIT` / `ROLLBACK` (rejected by § 10.2) and cannot
escape the savepoint window (rejected by the host import).

The host commits the action transaction **iff** all of the following hold
when the top-level guest call returns:

1. The exported function returned a packed pointer to a JSON envelope
   with `"success": true`.
2. No `db_exec` call returned an error envelope to the guest **that the
   guest then re-surfaced** (i.e. the final envelope is `success:true`).
   Note that "recover and continue" is NOT available on the caller's
   transaction: there is no per-call savepoint, so a failed `db_exec`
   poisons the transaction (§ 10.6). A guest may only recover by doing no
   further `db_exec` work in that invocation.
3. The guest did not panic, abort-trap, exceed `timeout_ms`, exceed
   `memory_limit_mb`, or exceed any of the per-call db limits (§ 10.5).

If **any** of those conditions fails, the host issues `tx.Rollback()` and
surfaces the failure to the action caller as a kernel envelope with
`success:false`. Specifically:

| Trigger                                                                 | Action tx outcome | Envelope returned to caller                                      |
|-------------------------------------------------------------------------|-------------------|-----------------------------------------------------------------|
| Guest returns `{success:true, …}`                                       | **Commit**        | `{success:true, data: …}`                                       |
| Guest returns `{success:false, error: …}`                               | Rollback          | `{success:false, error: <guest's error>, meta:{rolled_back:true}}` |
| Guest panics / abort-traps                                              | Rollback          | `{success:false, error:{code:"runtime_error"}, meta:{rolled_back:true}}` |
| Guest exceeds `timeout_ms`                                              | Rollback          | `{success:false, error:{code:"timeout"}, meta:{rolled_back:true}}` |
| Guest exceeds `memory_limit_mb`                                         | Rollback          | `{success:false, error:{code:"memory_exhausted"}, meta:{rolled_back:true}}` |
| `db_exec` returns `row_limit_exceeded` and guest re-surfaces it         | Rollback          | `{success:false, error:{code:"row_limit_exceeded"}, …}`         |
| `db_exec` returns `serialization_failure` and guest re-surfaces it      | Rollback          | `{success:false, error:{code:"serialization_failure"}, meta:{retryable:true, rolled_back:true}}` — the bridge MAY retry the entire action up to `Trigger.RetryPolicy.MaxAttempts` (default 0). |
| Host context cancelled (request aborted upstream)                       | Rollback          | `{success:false, error:{code:"canceled"}, meta:{rolled_back:true}}` |

Rollback is **always** safe to repeat: the host invokes `tx.Rollback()`
even if a previous error already caused the driver to abort the
transaction, and treats the resulting `sql: transaction has already been
committed or rolled back` as a no-op.

### 10.8 Side-effect ordering

`db_exec` is synchronous and serialised per module instance (one call owns an
instance at a time; with pool size > 1 other calls run on OTHER instances, in
their own transactions). Within a
single guest call:

1. Statements execute in the order the guest calls `db_exec`.
2. Each call observes its own and all previous mutations (read-your-writes
   inside the same tx).
3. The host does **not** flush an outbox / event-bus emit until the host
   commits the action tx. Guests that emit domain events via `db_exec`
   (e.g. `INSERT INTO addon_<key>.outbox …`) get the right semantics for
   free: rolled-back actions never publish.

### 10.9 Allowed argument types

Identical to `db_query` (§ 9.6). The same `arg_decode` rule applies to
nested objects/arrays.

### 10.10 Out of scope for v1.2

These are deliberately **not** in v1.2 and will land as separate proposals:

- `COPY FROM STDIN` bulk loads. The streaming surface needs its own ABI.
- `LISTEN` / `NOTIFY`. Guests should publish via the event bus
  (`Trigger.Type="event"`) instead of holding a long-lived notify channel.
- DDL (`CREATE TABLE`, `ALTER TABLE`, …). Schema migrations stay in the
  manifest's `migrations/` directory and are applied by the installer
  (`dynamic/migration.go`). The guest never touches DDL at runtime.
- Cross-installation writes. A guest can only mutate rows belonging to
  its own `installation_id` (enforced by the same `org_id` scope as reads).

### 10.11 Tests (proposed coverage)

- `INSERT INTO addon_<key>.tickets …` resolved bare → runs and commits.
- `INSERT INTO addon_<key>.tickets … RETURNING id` → `data.rows` populated
  with the returned columns, `rowsAffected` equals `len(rows)`. Covered by
  `TestExecuteDBExec_InsertReturningIncludesRows` and
  `TestExecuteDBExec_UpdateReturningStarIncludesRows` (v0.11.0).
- Single-row `INSERT` without `RETURNING` → envelope carries `rowsAffected`
  only; `rows` / `columns` are absent (back-compat shape). Covered by
  `TestExecuteDBExec_InsertWithoutReturningOmitsRows`.
- `UPDATE billing.invoices` without explicit `db:write billing.invoices`
  → `forbidden`.
- `UPDATE addon_<key>.tickets SET …` without `WHERE org_id = $N` → first
  rejected with `missing_org_filter`; same statement with the filter →
  runs.
- `SELECT 1` → `invalid_sql`.
- `BEGIN` / `COMMIT` / `SAVEPOINT foo` → `invalid_sql`.
- Guest invoked via `Host.Invoke` (no tx) → the call runs in its own
  short-lived transaction; a second call does NOT share its fate.
- A connection *pool* handed to `InvokeInTx` → treated as "no tx", per
  the row above, instead of silently running in autocommit (#270).
- Guest returns `{success:false}` after a successful `db_exec` →
  `tx.Rollback()`, no row visible after the action.
- Guest panics inside an exported function after `db_exec` → rollback.
- 33rd `db_exec` call inside one invocation → `db_exec_limit_exceeded`
  (rejected before parse).
- `db_exec` inside an `UPDATE` whose `RETURNING` produces 10 001 rows →
  `row_limit_exceeded`, action rolled back.
- Concurrent action that triggers SQLSTATE 40001 → `serialization_failure`,
  bridge retries when `Trigger.RetryPolicy.MaxAttempts > 0`.

## 11. Implementation notes (kernel-side)

> **Status: design record, not a specification of shipped behaviour.** This
> section captures the original v1.2 implementation plan and has drifted
> from the kernel. Where it disagrees with § 10, § 10 is normative. The
> known divergence is § 11.4 (per-call savepoints), which was never built —
> see the warning in § 10.6.


These are non-normative pointers for whoever lands the implementation; they
do not form part of the ABI itself.

### 11.1 Wiring

- New host imports go in `runtime/wasm/capabilities.go` next to
  `http_fetch`. The same `invocationFrom(ctx)` bag carries `addonKey`,
  `caps`, settings, and — for v1.2 — `tx *gorm.DB` plus `principal`.
- `Host` (in `runtime/wasm/wasm.go`) gains a `db DBQuerier` dependency for
  v1.1 (`db_query`) and a `txProvider TxProvider` hook for v1.2 callers
  that prefer to inject a transactional handle from outside the action
  bridge. The runtime stays driver-agnostic so the unit tests can pass an
  in-memory fake.
- The `invocation` struct in `capabilities.go` (`runtime/wasm/capabilities.go:22`)
  grows two new fields: `db DBQuerier` (v1.1, read path) and
  `tx *gorm.DB` (v1.2, write path). `tx` is populated only by the
  `Host.InvokeInTx` entry point — the legacy `Host.Invoke` leaves it nil,
  and `db_exec` then opens its own short-lived transaction on `db`.
- The action bridge (audit
  [`docs/audits/2026-05-04-action-trigger-gap.md`](audits/2026-05-04-action-trigger-gap.md))
  is the canonical caller of `InvokeInTx`. It opens the transaction,
  installs the `org_id` GORM scope, calls the guest, and commits/rolls
  back per § 10.7.

### 11.2 Parsing

- Use the existing `query/` package's parser if it can be adapted; otherwise
  add a thin wrapper around `pg_query_go` (already an indirect dep via
  `query/builder.go`). Either way the parser must:
  1. Reject if `Stmts` length ≠ 1.
  2. For `db_query`: walk the AST and collect every `RangeVar` (and CTE
     references); reject if the top-level statement is not `SELECT` /
     `WITH … SELECT`.
  3. For `db_exec`: assert the top-level statement is `INSERT` / `UPDATE` /
     `DELETE` / `MERGE` (or `WITH … <mutation>`); reject any tx-control
     verb (`BEGIN`, `COMMIT`, `ROLLBACK`, `SAVEPOINT`, `RELEASE`,
     `SET TRANSACTION`); collect the **target** relation separately from
     **source** relations (the latter only need read capabilities).
  4. For each `RangeVar`, resolve the schema: explicit `schemaname` wins,
     otherwise default to `addon_<key>` (mirrors the `SET LOCAL`
     search_path).
  5. Hand the qualified `<schema>.<table>` to
     `Capabilities.CanReadModel` (sources, db_query) or
     `Capabilities.CanWriteModel` (targets, db_exec).
  6. For `db_exec` mutations on tables that carry an `org_id` column, walk
     the `WHERE` clause and reject when no `org_id = $N` predicate (or
     equivalent equality) is present (`missing_org_filter`).

### 11.3 Transaction shape

For `db_query` (v1.1) the host opens its own short-lived read-only tx:

```sql
BEGIN READ ONLY;
SET LOCAL statement_timeout = '5s';
SET LOCAL search_path TO addon_<key>, public;
-- prepared statement bound to the validated SQL + decoded args
ROLLBACK;  -- always; v1.1 is read-only by contract
```

`READ ONLY` is belt-and-braces against a parser bypass: even if a malicious
addon coaxes a write statement through, the transaction will refuse it.

For `db_exec` (v1.2) the host **does not open a new tx** — it reuses the
action handler's. The action bridge runs:

```go
err := db.Transaction(func(tx *gorm.DB) error {
    // SET LOCAL once at tx open time so every db_query/db_exec the guest
    // issues inherits the right search_path and statement_timeout.
    if err := tx.Exec("SET LOCAL search_path TO addon_" + key + ", public").Error; err != nil {
        return err
    }
    if err := tx.Exec("SET LOCAL statement_timeout = '5s'").Error; err != nil {
        return err
    }
    // Persist the action's own row mutation.
    if err := tx.Save(record).Error; err != nil {
        return err
    }
    // Hand control to the guest. db_exec calls inside this scope land on
    // savepoints owned by `tx`; a returned error rolls back everything.
    out, err := host.WASM.InvokeInTx(ctx, tx, install, addonKey, fn, payload, settings, principal)
    if err != nil {
        return err
    }
    return interpretGuestEnvelope(out) // returns non-nil on success:false
})
```

The `db.Transaction` closure form is preferred over manual `Begin`/`Commit`
because it normalises panic recovery: GORM converts a panic into a
rollback before re-raising, which dovetails with § 10.7.

### 11.4 Savepoint per `db_exec` call — NOT IMPLEMENTED

> Never built. `grep -rn SAVEPOINT runtime/wasm/` finds it only in the
> banned-keyword lists that reject guest-issued transaction control.
> Retained as a record of the intended design; see § 10.6 for what the
> kernel actually does on a `db_exec` error.

```sql
SAVEPOINT addon_<key>_exec_<n>;
-- prepared statement bound to validated SQL + decoded args
-- on success:
RELEASE SAVEPOINT addon_<key>_exec_<n>;
-- on driver error:
ROLLBACK TO SAVEPOINT addon_<key>_exec_<n>;
```

Use `tx.SavePoint(name)` / `tx.RollbackTo(name)` from GORM rather than raw
SQL so the in-memory tx state matches the wire state. The savepoint name
embeds the addon key and a per-invocation counter to keep nested action
chains debuggable.

### 11.5 Envelope construction

Reuse `httpx.Envelope` (or whatever the `{success, data, meta}` helper is
named in `httpx/`) so the wire shape matches every other kernel handler.
Do not re-roll the JSON encoding inline. The same helper writes both the
`db_query` and `db_exec` envelopes; only the `data` payload differs.

### 11.6 Tests (proposed coverage — `db_query`)

- Bare table → resolves to `addon_<key>` and runs.
- `addon_<key>.tickets` (qualified) → runs.
- `users` with `db:read users` → runs; without → `forbidden`.
- `pg_class` → `forbidden` regardless of capabilities.
- `INSERT INTO …` → `invalid_sql` (also verified by the `READ ONLY` tx).
- `SELECT 1; SELECT 2` → `invalid_sql`.
- `$1` placeholder with empty args → `arg_count_mismatch`.
- 10 001-row result set → `row_limit_exceeded`.
- Statement that sleeps past 5 s → `query_timeout`.

### 11.7 Tests (proposed coverage — `db_exec`)

See § 10.11 for the functional matrix. Additional kernel-side tests:

- `Host.Invoke` (no tx) + guest calls `db_exec` → runs in a per-call
  transaction; module instance survives so subsequent calls within the
  same invocation still work.
- Two `db_exec` calls on the same `tx`: first succeeds, second hits
  `constraint_violation` → savepoint rollback leaves the first call's
  effects visible to a third call within the same invocation.
- Guest returns `{success:true}` after a recovered `constraint_violation`
  → action commits, only the first call's effects persist.
- Action handler panics **after** `InvokeInTx` returns successfully →
  `db.Transaction` closure rolls back, no rows committed.
- Concurrent action triggering SQLSTATE 40001 → `serialization_failure`
  surfaced; bridge retries when `Trigger.RetryPolicy.MaxAttempts > 0`.

## 12. `event_emit` — domain-event publish (v1.3)

`event_emit` is the dedicated publish import. It is the WASM equivalent of a
host-side `events.Bus.Publish(ctx, addonKey, event, orgID, payload)` call —
intentionally narrow: one event name, one JSON payload, fan-out to whatever
subscribers the kernel has registered. The host owns the bus, the capability
check, and the tenant scoping; the guest only contributes name + bytes.

### 12.1 Signature

```
event_emit(eventPtr i32, eventLen i32, payloadPtr i32, payloadLen i32) -> i64
```

| Param        | Type | Meaning                                                              |
|--------------|------|----------------------------------------------------------------------|
| `eventPtr`   | i32  | Guest pointer to the event name (UTF-8).                             |
| `eventLen`   | i32  | Event-name length in bytes. Hard cap: 256.                           |
| `payloadPtr` | i32  | Guest pointer to the payload buffer. May be `0` for empty payloads.  |
| `payloadLen` | i32  | Payload length in bytes. `0` for empty. Hard cap: 256 KiB (§ 12.5).  |
| **return**   | i64  | Packed `(ptr<<32)\|len` of the response envelope (§ 12.4).           |

A return of `0` is reserved and never produced under the v1 envelope —
`event_emit` always allocates an envelope, even when the publish fanned
out to zero subscribers. Legacy guests written against kernels ≤ v0.10
that ignored the return value remain wire-compatible: the publish
side-effect runs before the host writes the envelope into guest memory,
so dropping the i64 result is harmless (see audit ABI v1.0 § 12
inconsistency #4, resolved in kernel v0.11.0).

### 12.2 Event-name contract

The event name is the same string the addon would use in
`manifest.capabilities[].target` for an `event:emit` declaration. The host
parses it under the rules below before any capability check runs:

- **Non-empty.** Empty buffer → `invalid_event` (`reason: "empty_name"`).
- **UTF-8.** Invalid encoding → `invalid_event` (`reason: "not_utf8"`).
- **Length ≤ 256 bytes.** Over-long names → `invalid_event`
  (`reason: "name_too_long"`).
- **Shape.** Lowercase ASCII identifier segments separated by dots:
  `^[a-z][a-z0-9_]*(\.[a-z][a-z0-9_]*)*$`. The bus matcher only honours
  trailing `.*` wildcards on **subscribe** patterns; publishing a wildcard
  (`tickets.*`) is rejected with `invalid_event` (`reason:
  "wildcard_publish"`) so a single rogue addon cannot fan out to every
  subscriber of a prefix.
- **No leading / trailing dot, no double dots.** Rejected with
  `invalid_event` (`reason: "malformed"`).

### 12.3 Payload contract

The payload is opaque bytes from the host's point of view. We document a
canonical shape so subscribers (kernel handlers, other addons, action
bridges) can decode without prior arrangement:

- **Recommended JSON.** When the payload is non-empty the guest SHOULD send
  a UTF-8 JSON document. The host does not parse it — it is forwarded
  verbatim — but tooling (event log, audit, replay) assumes JSON.
- **Empty payload allowed.** `payloadPtr = payloadLen = 0` is valid and
  delivered as an explicit `nil` to subscriber handlers.
- **Binary blobs.** If a guest needs to publish raw bytes, wrap them in
  `{"$bytes": "<base64>"}` to mirror the `db_query` arg encoding (§ 9.6).
- **Size cap.** Payloads larger than the limit in § 12.5 are rejected with
  `payload_too_large` before any capability check runs.

The host materialises the call to `events.Bus.PublishWithCount` as:

```go
var payload any
if len(buf) > 0 {
    payload = json.RawMessage(buf) // forwarded verbatim; subscribers decode
}
subscribers, err := bus.PublishWithCount(ctx, addonKey, eventName, orgID, payload)
```

`json.RawMessage` keeps the bytes immutable for the synchronous fan-out and
lets subscribers either treat the payload as opaque or `json.Unmarshal` it
into a typed struct. `PublishWithCount` is the count-returning sibling of
`events.Bus.Publish` (kept as a thin wrapper for source-compat callers)
and is the reason `data.subscribers` can ride in the success envelope —
prior to kernel v0.11.0 the bus exposed only the `error`-returning
`Publish` (see audit ABI v1.0 § 12 inconsistency #4, resolved in v0.11.0).

### 12.4 Response envelope

Success follows the kernel `{success, data, meta}` convention. The wire
shape is versioned via `meta.envelopeVersion` (currently `1`); subscribers
that need to gate on future shape evolutions should branch on that field
rather than sniffing keys:

```json
{
  "success": true,
  "data": {
    "event":       "tickets.resolved",
    "subscribers": 3
  },
  "meta": {
    "addon":           "tickets",
    "orgId":           "11111111-1111-1111-1111-111111111111",
    "emittedAt":       "2026-05-14T08:12:33.124Z",
    "durationMs":      1,
    "envelopeVersion": 1
  }
}
```

- `data.subscribers` is the number of DELIVERIES
  `events.Bus.PublishWithCount` produced. Returns `0` when nothing
  received the event — that is a successful publish, not an error.
  A direct subscriber counts as `1`; a routing subscriber such as the
  dispatcher (which forwards to every matching addon subscription of the
  org) contributes the number of deliveries it enqueued, so it adds `0`
  when the event matched no subscription. Before kernel v0.73 this was
  the count of bus *taps* that matched, which meant a guest emitting a
  domain event always saw `1` — the dispatcher's wildcard tap — even
  when the event was dropped and no handler ever ran.
- `meta.orgId` is the tenant id the host bound to the invocation (§ 12.6).
  It is informational; it is **not** part of the addon's per-call surface
  and cannot be overridden from the guest. Omitted on error envelopes
  where `orgID == uuid.Nil` (e.g. `no_active_org`) so telemetry doesn't
  ingest the all-zero UUID as a tenant.
- `meta.emittedAt` is the RFC 3339 UTC instant the host started building
  the envelope (i.e. the moment `event_emit` entered the host import).
- `meta.durationMs` covers the synchronous fan-out (every subscriber
  handler runs serially inside `PublishWithCount`).
- `meta.envelopeVersion` is `1` for kernels ≥ v0.11.0. Mirrors the Go
  constant `wasm.EventEmitEnvelopeVersion` so guest SDK helpers can
  branch on it without hard-coding magic numbers.

Errors share the same outer shape and never propagate subscriber failures —
those are logged by the bus itself:

```json
{
  "success": false,
  "error":   { "code": "forbidden",
               "message": "addon \"tickets\" lacks event:emit \"orders.refunded\"" },
  "meta":    { "addon": "tickets", "durationMs": 0 }
}
```

Defined error codes:

| Code                | When                                                                |
|---------------------|---------------------------------------------------------------------|
| `invalid_event`     | Event-name parse failure (see § 12.2 sub-reasons).                  |
| `payload_too_large` | Payload exceeded the cap from § 12.5.                               |
| `forbidden`         | The bus capability check (`Capabilities.CanEmit`) or the host's emit policy (`Host.WithEmitPolicy`, `security.EmitPolicy` in `enforce`; see docs/capabilities.md "Política de emisión de eventos") denied the publish. |
| `no_active_org`     | Invocation reached the host import without an `orgID` (§ 12.6).     |
| `bus_unavailable`   | Host was constructed without an `events.Bus` (deployment misconfig).|
| `durable_delivery_failed` | Legacy immediate-publish path only (hand-built invocations): the durable router (dispatch ledger) could not record the event (`events.ErrDurableDelivery`). Siblings already ran. |

Subscriber-side errors do not appear here. `events.Bus.Publish` already
swallows handler errors and logs them; the publisher is decoupled from
delivery failures by design. The one exception is a durable router (the
dispatch ledger): its failure is surfaced to durable publishers (the outbox),
see docs/events-bus.md.

**Emitter stamp.** Subscribers do not have to trust who a payload says it
comes from. The bus records the publishing addon key in the delivery context
(`events.EmitterFromContext`) and the dispatcher writes it into every JSON-object
payload as `"emitter"`, replacing any `emitter` field the guest sent. A guest
cannot publish as another addon.

**Emit on commit (kernel ≥ the release that adds `runtime/wasm/emitbuffer.go`).**
`event_emit` no longer publishes at call time. It validates (bus capability,
emit policy, size) and appends the event to a per-invocation buffer; the
guest still gets its success/`forbidden` envelope immediately. When the
invocation ENDS:

- trap, host error or an answer with `"success": false` → the buffer is
  discarded: no outbox row, no delivery, the event never happened;
- success (an explicit `"success": true`, or an answer that is not a JSON
  envelope at all, as legacy guests return) → the events are written to
  `kernel_event_outbox` and then published in emission order. A crash between
  the write and the publication is recovered by the outbox relay.

Consequences for guests: `data.subscribers` is now an ESTIMATE taken at emit
time (the real fan-out happens after the invocation): the number of the org's
addon subscriptions that match the event (the dispatcher's and the audit
trail's `*` taps do not count), or `-1` when the host cannot tell (a router
without an estimator, or the subscription lookup failed). And a subscriber no longer runs *before* the emitting
invocation finishes. A guest may name the entity an event is about with a
top-level `"aggregate": {"type": "...", "id": "..."}` in its payload; the host
then allocates the per-aggregate `sequence` of the `metacore.event/1`
envelope (docs/events-bus.md). `aggregate.type` and `aggregate.id` must each be
1-128 bytes of `[A-Za-z0-9_.:-]`, otherwise the call fails with
`invalid_payload`; the counter is namespaced by the emitting addon, so no addon
can advance another's sequence. At most 256 events / 4 MiB per invocation
(`too_many_events`).

### 12.5 Limits

| Knob                    | Default | Configurable via                                  |
|-------------------------|---------|---------------------------------------------------|
| Max event-name length   | 256 B   | host-side (`runtime/wasm` config).                |
| Max payload size        | 256 KiB | host-side. Tighter than the 8 MiB `http_fetch`/`db_query` cap because the bus fan-out is synchronous and in-memory. |
| Max `event_emit` calls per invocation | 64 | host-side. Caps blast radius of a runaway publisher. |
| Max response bytes      | 1 KiB   | host-side. Envelope is tiny by construction; cap is just a guard. |

The per-call deadline of the surrounding invocation (`Trigger.TimeoutMs` /
`BackendSpec.TimeoutMs`) still bounds the total wall time of the fan-out,
but `event_emit` does not impose its own statement timeout — handlers that
need to bound their own work do so themselves.

### 12.6 Tenant scope (`orgID` from the context bag)

> **Resolved in v0.10.2 — orgID propagates end-to-end.** Audit item #5 of the
> ABI v1 freeze flagged that the `invocation.orgID` field existed on
> `runtime/wasm/capabilities.go` but was never populated by `invokeImpl`,
> so every guest publish reached the bus with `uuid.Nil` and subscribers
> filtering by tenant saw cross-org bleed. The fix landed in v0.10.2:
> callers thread the tenant id through `runtime/wasm.WithOrgID(ctx, orgID)`
> (or the ergonomic `Host.InvokeFor` / `Host.InvokeInTxFor` siblings, with
> `host.Host.InvokeWASMFor` at the kernel-facade layer); `invokeImpl` reads
> it back when building the per-invocation context bag, and `event_emit`
> rejects the publish with `no_active_org` if it is still `uuid.Nil`.

`event_emit` always carries an `orgID uuid.UUID` to `events.Bus.Publish`.
The guest cannot supply it: the host stashes it on the per-invocation
context bag (`runtime/wasm/capabilities.go:invocation`) at `Host.Invoke`
entry time and the import reads it back via `invocationFrom(ctx)`.

```go
inv := invocationFrom(ctx)
if inv == nil || inv.orgID == uuid.Nil {
    return writeToGuest(ctx, mod, jsonError("no_active_org",
        "invocation has no bound orgID"))
}
```

The lookup mirrors what HTTP handlers do via `httpx.ExtractOrgID` — the
caller of `Host.Invoke` (action bridge, webhook adapter, dynamic CRUD hook)
is responsible for resolving `LocalOrganizationID` from its own context and
forwarding it via `WithOrgID` (or `Host.InvokeFor`). Calling `Host.Invoke`
without an `orgID` is a wiring bug; we surface it as `no_active_org`
instead of letting the bus publish under a nil tenant.

**When `uuid.Nil` is legitimate.** A small set of callers have no active
tenant by design: kernel boot probes, installer dry runs, fixture tests
exercising imports other than `event_emit`. They may use plain
`Host.Invoke` without `WithOrgID` and every non-tenant import (log,
env_get, http_fetch, db_query, db_exec) continues to work — only
`event_emit` returns `no_active_org`, which is the correct behaviour for
that path (publishing into a tenant-aware bus from a tenantless context is
exactly the bug the v0.10.2 fix prevents).

The bus itself does not filter handlers by `orgID` — it only matches on
event-name patterns. Subscribers receive `(ctx, orgID, payload)` and are
expected to use `orgID` for their own scoping (e.g. only act on rows that
belong to that tenant). That contract is unchanged from `events.Bus`.

### 12.7 Capability enforcement

Capability check is delegated to the bus, not duplicated in the import:

```go
err := bus.Publish(ctx, addonKey, eventName, orgID, payload)
// Publish internally calls:
//   enforcer.CheckCapability(addonKey, "event:emit", eventName)
//   → Capabilities.CanEmit(eventName)
```

Consequences:

- **Wildcards in declarations work as documented.** An addon that declared
  `event:emit tickets.*` may publish `tickets.created`, `tickets.resolved`,
  etc., because `Capabilities.CanEmit` already walks the same matcher used
  for subscribe patterns.
- **Shadow / enforce mode is consistent.** When the enforcer is in
  `ModeShadow`, a missing capability logs the violation but does not block
  the publish — same behaviour the addon would observe from any host-side
  caller. The `event_emit` envelope still reports `success: true` in that
  case, mirroring the bus.
- **Kernel-trusted publishes are still possible.** When the kernel itself
  needs to fan out (e.g. from `dynamic.Service.publishCanonical`, see audit
  [`docs/audits/2026-05-04-dynamic-events.md`](audits/2026-05-04-dynamic-events.md)),
  it calls the bus directly with `addonKey="kernel"`; that path bypasses
  the capability check on purpose. `event_emit` never sets `addonKey =
  "kernel"` — the host import always passes `inv.addonKey`.

### 12.8 Side-effect ordering

`event_emit` is synchronous and serialised per module instance — a call owns
its pool instance exclusively (§ 22; no two calls ever share one), so:

1. Statements within a single guest call execute in the order the guest
   issues `event_emit`. There is no batching, no async dispatch.
2. Each call observes the side effects of every prior call (subscriber
   handlers ran before the next `event_emit` returns).
3. The bus has **no outbox semantics today** — publishes are not bound to
   any database transaction. A guest that wants
   "publish-on-commit" semantics must publish via `db_exec INSERT INTO
   addon_<key>.outbox` and rely on the bridge's outbox flusher (out of
   scope for v1.3; see § 12.10).
4. Publishes from inside an `InvokeInTx` action handler are NOT held until
   commit. If the surrounding action rolls back, subscribers may have
   already reacted to the event. Treat publish from inside an action as
   "fire-and-forget"; if you need the rollback guarantee, use the outbox
   pattern.

### 12.9 Wiring (landed in v0.11.0)

The implementation lives in `runtime/wasm/capabilities.go` next to
`http_fetch`, with the envelope helpers split out into
`runtime/wasm/eventemit.go`. It carries the same shape as the existing
imports:

- `Host` (in `runtime/wasm/wasm.go`) gains a `bus *events.Bus` dependency
  injected at construction time. `NewHost` grows an `events.Bus` parameter
  (or accepts a functional option to keep the legacy constructor intact —
  see § 12.10).
- The `invocation` struct (`runtime/wasm/capabilities.go:22`) grows an
  `orgID uuid.UUID` field. `Host.Invoke` is extended (or paired with a
  `Host.InvokeFor(ctx, orgID, …)` sibling) so callers always thread the
  tenant id through.
- `registerHostModule` registers a new `event_emit` builder that:
  1. Reads `inv := invocationFrom(ctx)`; returns `bus_unavailable` if
     `inv == nil` or `inv.bus == nil`.
  2. Reads + validates the event name (§ 12.2). Rejects wildcards.
  3. Reads + size-checks the payload (§ 12.3, § 12.5).
  4. Returns `no_active_org` if `inv.orgID == uuid.Nil`.
  5. Calls `inv.bus.Publish(ctx, inv.addonKey, eventName, inv.orgID,
     json.RawMessage(payload))`.
  6. Builds the success envelope (with `data.subscribers` taken from a
     `Bus.PublishWithCount` helper — see § 12.10) and writes it back to
     the guest via `writeToGuest`.

The `event_emit` import does NOT need access to `inv.tx`. Publish is
purely an in-process, in-memory fan-out; it never opens a DB transaction.

### 12.10 Out of scope for v1.3

- **Subscribe from inside a guest.** No `event_subscribe` host import in
  v1.3. Guests register subscriptions declaratively via `manifest.handlers`
  (event triggers); a runtime `event_subscribe` would have to deal with
  guest-side handler lifetimes across instance recycling and is not
  required by the current ecosystem.
- **Publish-on-commit (outbox).** When `event_emit` is called from an
  `InvokeInTx` guest, the publish fires synchronously. A future minor
  version may stage publishes on `inv.tx` and flush them only after the
  bridge commits.
- **Cross-process bus.** v1.3 still targets the in-process `events.Bus`.
  When the bus grows a NATS / Kafka transport, the host import surface
  stays the same — only the receiving end changes.
- ~~**`Bus.PublishWithCount` helper.** `events.Bus.Publish` currently
  returns only `error` — landing the v1.3 envelope's `data.subscribers`
  cleanly needs a sibling method (or a `(int, error)` return).~~ Landed
  in kernel v0.11.0 as `events.Bus.PublishWithCount(ctx, addonKey, event,
  orgID, payload) (int, error)`. `Publish` is kept as a thin wrapper for
  source compatibility.

### 12.11 Tests (proposed coverage — `event_emit`)

Functional matrix to be exercised once the import lands. All cases assume
the guest is invoked through the proposed `Host.Invoke(..., orgID, ...)`
entry point unless otherwise noted.

- **Happy path, declared capability.** Addon declares `event:emit
  tickets.*`. Guest emits `tickets.resolved` with a JSON payload; one
  subscriber registered → envelope `{success:true, data:{event:
  "tickets.resolved", subscribers:1}}`, subscriber receives the right
  `(orgID, payload)`.
- **Happy path, no subscribers.** Same capability, no subscriber for
  `tickets.archived` → envelope `{success:true, data:{subscribers:0}}`.
- **Wildcard publish denied.** Guest emits `tickets.*` (literal asterisk in
  the name) → `invalid_event` (`reason: "wildcard_publish"`).
- **Empty event name.** `eventLen=0` → `invalid_event` (`reason:
  "empty_name"`).
- **Malformed event name.** Capital letters / leading dot / double dot →
  `invalid_event` (`reason: "malformed"`).
- **Over-long event name.** 257-byte name → `invalid_event` (`reason:
  "name_too_long"`).
- **Non-UTF-8 event name.** Random bytes that fail `utf8.Valid` →
  `invalid_event` (`reason: "not_utf8"`).
- **Capability missing in enforce mode.** Addon declares no event
  capabilities; enforcer in `ModeEnforce` → `forbidden`,
  `data.subscribers` not populated.
- **Capability missing in shadow mode.** Same setup with
  `ModeShadow` → `success:true, data.subscribers:0`, log line records the
  violation. Mirrors the bus's existing behaviour.
- **No active org.** Caller forgot to thread `orgID` — `Host.Invoke` is
  invoked with `uuid.Nil` → `no_active_org`. Module instance survives so
  later imports keep working.
- **Bus unavailable.** `Host` constructed without a `*events.Bus` →
  `bus_unavailable`. Mirrors the deployment-misconfig path the dynamic
  audit calls out (`docs/audits/2026-05-04-dynamic-events.md`).
- **Payload too large.** `payloadLen = 256 KiB + 1` → `payload_too_large`.
- **Empty payload.** `payloadPtr=payloadLen=0`, declared capability →
  envelope `success:true`; subscriber's `payload any` parameter is `nil`.
- **Binary payload.** Guest emits with `{"$bytes":"<base64>"}` body —
  forwarded verbatim, subscriber decodes.
- **Concurrency.** Two installations of the same addon publish on the same
  pattern simultaneously; subscriber ordering is FIFO per installation,
  mutual ordering is not guaranteed. The test asserts both publishes
  reach every subscriber and `data.subscribers` per envelope is correct.
- **Call cap.** 65th `event_emit` call within one invocation →
  `event_emit_limit_exceeded` (rejected before any name validation).
- **Subscriber error swallowed.** Subscriber handler returns an error →
  publisher still sees `{success:true, data:{subscribers:N}}`; bus logs
  the handler error.
- **Kernel trusted-path unaffected.** Independent test asserts that direct
  `bus.Publish(ctx, "kernel", evt, orgID, payload)` continues to bypass
  the capability check (regression guard for § 12.7).

## 13. Reserved / advisory fields (ABI v1.0 audit follow-up)

The ABI v1.0 freeze audit (PR #56 § 12) flagged a small set of manifest
fields that validate but either duplicate a now-canonical surface or are
reserved for a future runtime. None of them are breaking changes; v0.11.0
clarifies their status without altering the wire format.

`manifest.ValidateAdvisory(kernelVersion) ([]string, error)` is the
non-fatal counterpart of `Validate` — it returns warnings for every case
documented below alongside the same strict error. The installer logs each
warning (`slog.Warn("manifest.advisory", …)`) so operators see them in
the boot trail without aborting the install.

### 13.1 `manifest.events` — deprecated documentation field

The top-level `events: ["ticket.created", …]` array predates the
capability-based gate. The runtime authoritative check is the addon's
`Capabilities[event:emit <name>]` set; `events` itself is never consulted
when a guest calls `event_emit` and was effectively dead documentation by
v0.8.

- **v0.11.0** — `ValidateAdvisory` cross-checks `events` against
  `event:emit` capabilities and emits a warning for any name that has no
  matching capability. The field stays accepted by the strict `Validate`
  for back-compat with manifests already published.
- **v2 (planned)** — the field is removed from the type and the JSON
  schema. The `event:emit` capability set is the only declaration surface.

Recommendation for addon authors: declare `event:emit` capabilities and
delete the redundant `events` array.

### 13.2 `manifest.backend.runtime = "binary"` — reserved value

The strict validator accepts the literal `"binary"` so addon authors can
opt in to the reserved value ahead of time, but the kernel ships no
executor for it. Until the native side-car runtime lands:

- **`manifest.Validate`** — accepts the value, same as today (no breaking
  change).
- **`manifest.ValidateAdvisory`** — emits a warning naming the value as
  reserved and pointing at `runtime_not_implemented`.
- **`host.LoadWASMFromBundle`** — refuses to install a `binary` bundle and
  returns `host.ErrRuntimeNotImplemented` (wrapped with the addon key in
  the error message). Call sites can branch with
  `errors.Is(err, host.ErrRuntimeNotImplemented)`.

When the native runtime lands the validator gains an executor lookup and
the install-time gate flips automatically.

### 13.3 `db_exec` `RETURNING` rows

The pre-v0.11.0 behaviour was: any mutation routed through `gorm.Exec`,
which discards rows produced by a `RETURNING` clause. The guest only saw
`rowsAffected` even though the doc (§ 10.4) advertised `data.rows`.

v0.11.0 closes the gap inside `runtime/wasm/dbexec.go`:

1. The host detects `RETURNING` on the parsed statement
   (`containsReturning` — regex over stripped literals, identical
   stripping rules to `validateMutationOnly`).
2. When present, the statement is routed through `gorm.Raw().Rows()` so
   every returned row is scanned into the success envelope.
3. The envelope shape mirrors `db_query`: `data.rows`, `data.columns`,
   `data.rowsAffected = len(rows)`. Statements without `RETURNING` keep
   the legacy envelope (`rowsAffected` only) verbatim — the change is
   purely additive.

The kernel row cap (`dbQueryMaxRows`) applies to `RETURNING` results too;
exceeding it triggers `row_limit_exceeded` and rolls back the action.

## 14. `data_mutate` — org-scoped row mutation + canonical event (v1.4)

`data_mutate` is the structured sibling of `db_exec`: instead of raw SQL the
guest sends an operation descriptor (`create` / `update` / `delete`) for ONE
row of a LOGICAL table, and the host owns everything dangerous — tenant
scoping, table resolution, identifier quoting, timestamps, the transaction,
and (the reason this import exists) the post-commit publish of the matching
`*dynamic.CanonicalEvent` on the host `events.Bus`. A guest that mutates
live host data through `data_mutate` produces exactly the same event stream
the host's dynamic CRUD runtime produces, so downstream subscribers
(activity bridges, other addons) cannot tell the difference.

### 14.1 Signature

```
data_mutate(reqPtr i32, reqLen i32) -> i64
```

| Param      | Type | Meaning                                                    |
|------------|------|------------------------------------------------------------|
| `reqPtr`   | i32  | Guest pointer to the UTF-8 JSON request (§ 14.2).          |
| `reqLen`   | i32  | Request length in bytes. Hard cap: 64 KiB (§ 14.6).        |
| **return** | i64  | Packed `(ptr<<32)\|len` of the response envelope (§ 14.5). |

### 14.2 Request contract

```jsonc
{
  "op": "create" | "update" | "delete",
  "table": "stock",              // LOGICAL table name (unqualified)
  "model": "Stock",              // canonical ModelKey → CanonicalEvent.Model
  "id": "<uuid>",                // required for update/delete; optional on create (host generates)
  "data": { "col": value },      // create: columns; update: absolute SETs
  "inc": { "col": delta },       // update only: SET col = col + delta (atomic). data/inc columns must be disjoint
  "returning": true              // default true: response carries the full after row
}
```

- `organization_id` NEVER comes from the guest: the host reads it from the
  invocation context (same rule as `event_emit`, § 12.6). Every operation is
  org-scoped by construction — `WHERE organization_id = ?` on update/delete,
  stamp on create. The guest value is never used:
  - `data.organization_id` equal to the invocation org is dropped with a
    `WARN host_stamped_ignored` log line; any other value (another org, not a
    uuid string, no bound org) is refused with `forbidden` (cross-tenant).
  - `data.id` on **create** is lifted to the request `id` (same WARN).
  - Any other host-stamped column (`created_at`, `updated_at`, `deleted_at`,
    `id` outside create, anything in `inc`) is rejected with `invalid_request`.
- **create** — the host stamps `id` (when absent), `organization_id`,
  `created_at` and `updated_at` — plus `created_by_id` from the invocation
  actor and `branch_id` from the caller's active branch
  (`dynamic.WithBranchID`) when the table has those columns and the guest
  left them empty (absent, `null` or `""`; a branch the guest names wins) —
  then `INSERT … RETURNING *`. Column names
  must match `^[a-z_][a-z0-9_]{0,62}$`; unknown columns surface as
  `db_error` from the driver (only declared model columns exist — defense
  mirrors the host's seeding path).
- **update** — `WHERE id = ? AND organization_id = ?`; the host stamps
  `updated_at`. `inc` deltas compile to `col = col + $n` so concurrent
  increments never lose updates (no read-modify-write). Zero matching rows →
  `not_found`.
- **delete** — soft delete (`SET deleted_at = now()`) when the table carries
  a `deleted_at` column — detected from the pre-delete snapshot, no
  `information_schema` round-trip — physical `DELETE` otherwise. A row whose
  `deleted_at` is already non-null answers `not_found`.
- Values follow the `db_query` argument rules (§ 9.6): JSON scalars ride
  natively, `{"$uuid": …}` / `{"$ts": …}` / `{"$bytes": …}` markers cover
  the non-JSON-native Postgres types. Any other JSON object or array is a
  `jsonb` document and is bound as its JSON text (a pre-serialised string
  keeps working).

### 14.3 Table resolution (CRITICAL — not the `db_exec` search_path)

The host resolves the physical table with the SAME resolution the embedding
host's dynamic CRUD runtime uses (in ops: unqualified → `public.*`), via the
resolver injected with `Host.WithTableResolver(func(table string) string)`.
Default (no resolver) is the identity mapping.

`data_mutate` deliberately does NOT use the `SET LOCAL search_path TO
addon_<key>` scoping `db_exec` applies: an addon's bundle schema
(`addon_<key>.*`) and the live host data are dual — a write landing in
`addon_<key>.stock` would be invisible to the UI serving `public.stock`.
The resolver may return an unqualified (`stock`) or schema-qualified
(`public.stock`) name; each part is quoted independently before
interpolation.

### 14.4 Security

- Capability `db:write <logical table>` (e.g. `db:write stock`), enforced by
  the same `security.Enforcer` that gates `db_exec`. The implicit
  `addon_<key>.*` grant does NOT cover logical tables — the manifest must
  declare the capability explicitly. No new manifest field is involved
  (no v3-schema / hub change).
- Tenant scope comes exclusively from the invocation context (`InvokeFor` /
  `InvokeForInTx`); a missing org answers `invalid_request` before any DB
  work.
- Logical table and column names are validated against
  `^[a-z_][a-z0-9_]{0,62}$` before quoting — the request shape leaves no
  raw-SQL surface.

### 14.5 Response envelope

```jsonc
{ "success": true,
  "data": { "id": "<uuid>", "before": {...}|null, "after": {...}|null },
  "meta": { "addon": "...", "orgId": "...", "durationMs": N, "envelopeVersion": 1 } }
// error:
{ "success": false,
  "error": { "code": "forbidden|not_found|invalid_request|bus_unavailable|db_error|constraint_violation", "message": "..." },
  "meta": { ... } }
```

`constraint_violation` is returned when the embedder's mutation guard
(`Host.WithMutationGuard`, § 14.9) rejects the post-mutation row — the
transaction is rolled back and no canonical event is published.

`append_only` is returned, before any DB work, when an `update` (including the
`inc` form) or `delete` targets a table the embedder reports as an append-only
ledger (`Host.WithAppendOnly`, manifest `models[].append_only`). In a
`data_batch` one such mutation refuses the whole batch. `create` is never
affected.

- `create`: `before` is `null`, `after` is the `RETURNING *` row.
- `update`: `before` is the pre-update snapshot (SELECT inside the same
  transaction), `after` the `RETURNING *` row.
- `delete`: `before` is the snapshot, `after` is `null`.
- `returning: false` trims `after` from the RESPONSE only — the canonical
  event always carries the full rows.

### 14.6 Limits

| Limit            | Value  | On violation               |
|------------------|--------|----------------------------|
| Request bytes    | 64 KiB | `invalid_request`          |
| Deadline         | 5 s    | `db_error` (ctx timeout)   |
| Response bytes   | 8 MiB  | `db_error`                 |

Deadline and response cap mirror `db_exec` (§ 10.5).

### 14.7 Transaction shape & event ordering

`data_mutate` ALWAYS opens its own short-lived transaction on the host's
standalone `*gorm.DB` — unlike `db_exec` it never piggy-backs on an action
handler's open transaction, even under `InvokeInTx`. Rationale: the
canonical event must describe COMMITTED state; publishing from inside a
caller-owned transaction would emit phantom events whenever the surrounding
action rolls back. The before-snapshot, the mutation and (for soft deletes)
the stamp all run inside that one transaction; the publish happens strictly
after `COMMIT`.

The event is `<addonKey>.<Model>.<created|updated|deleted>` with payload
`*dynamic.CanonicalEvent{ID, Model, Action, AddonKey, CorrelationID, Before,
After}`; `CorrelationID` rides in from the invocation context
(`dynamic.WithCorrelationID` / `dynamic.CorrelationIDFromContext`). The host
publishes as the trusted `"kernel"` producer: the event name is
host-constructed under the calling addon's own namespace (no spoofing
surface) and the mutation was already gated by `db:write` — requiring a
separate `event:emit` declaration would silently break the import's purpose.
Publish errors after commit are logged and swallowed (same policy as
`dynamic.Service.publishCanonical`): committed data must never be undone by
a side-effect failure. A nil bus, however, fails the call up-front with
`bus_unavailable` — without the event the mutation must not run at all.

### 14.8 Wiring

```go
host, _ := wasm.NewHost(ctx, caps, logger)
host.WithBus(bus).
     WithDB(db).
     WithEnforcer(enforcer).
     WithTableResolver(func(table string) string {
         return "public." + table // ops: logical → live host data
     })
```

Implementation: `runtime/wasm/datamutate.go`; tests:
`runtime/wasm/datamutate_test.go`.

### 14.9 Declarative guards on the wasm write path (v1.8)

The dynamic CRUD path (`Service.Create`/`Update`) evaluates the model's
declared `Column.constraints` guards before committing. `data_mutate` and
`data_batch` bypass `Service`, so the host closes the gap with an
embedder-injected guard:

```go
host.WithMutationGuard(func(ctx context.Context, logicalTable string, row map[string]any) error {
    mc := lookupConstraintsForLogicalTable(logicalTable) // embedder-side model registry
    return dynamic.EvalRowConstraints(mc, row)
})
```

The guard runs INSIDE the open transaction, after each applied `create` /
`update`, against the post-mutation row (the `RETURNING *` snapshot) keyed by
the LOGICAL table name. A non-nil error rolls the mutation — for `data_batch`,
the ENTIRE batch — back and surfaces to the guest as `constraint_violation`.
`delete` is exempt: guards predicate over the row's resulting state and a
deleted row has none. When no guard is injected the imports behave as before
(no declarative enforcement on the wasm path — embedding hosts SHOULD wire
one).

### 14.10 Declared sequences are stamped on create (v1.11)

`Service.Create` (`POST /data`) fills every sequence-bound column the caller
left empty (`dynamic/sequence.go`, `assignSequences`). `data_mutate` /
`data_batch` bypass `Service`, so a create through the ABI used to leave folio
columns (`work_orders.folio`, `sales_orders.folio`, …) empty unless the guest
minted the value by hand with `sequence_next` (§ 17). With

```go
host.WithSequenceStamp(dynamicService.StampSequences)
```

every `create` runs the stamper INSIDE the write transaction, before the
INSERT, keyed by the request's `model` (the ModelKey — same key `sequence_next`
takes). Rules:

- A column the guest supplied (non-null, non-empty) is left untouched — an
  explicit folio wins, so guests that already call `sequence_next` or import
  historical numbers keep working and do not consume the counter.
- Idempotent by construction: the counter UPSERT shares the transaction of the
  INSERT, so a rolled-back create (constraint violation, PK conflict on a
  replayed deterministic id) rolls the counter back too — no burnt folios and a
  retry never advances the series.
- `scope: branch` sequences take the partition from the row's own `branch_id`;
  a row without one falls back to org scope (same fallback as a branch-less
  user on `POST /data`).
- `update` / `delete` are never stamped. Models with no declared sequences are
  a no-op. Without `WithSequenceStamp` the behaviour is the pre-1.11 one.
- The counter row is keyed by `ModelSequences.Model` when the embedder's
  `SequenceResolver` sets it, so a guest passing the table name
  (`sales_orders`) and `POST /data` passing the model key (`SalesOrder`) share
  one series instead of issuing the same folio twice.

### 14.11 Stage machine on the wasm write path (v1.12)

`Service.Create` / `Service.Update` refuse a lifecycle move that
`StageMachine.Allows` does not list (`dynamic.GateWrite`). `data_mutate` and
`data_batch` bypass `Service`, so a guest could set `status` (or whichever
column `stage_field` names) to any string. With

```go
host.WithStageMachine(func(logicalTable, model string) *dynamic.StageMachine {
    return machines[model] // nil when the model has no machine
})
```

every create and update runs that gate inside the write transaction, before
the INSERT or UPDATE. A refused move rolls the transaction back and returns
`invalid_transition`. Rules:

- The lookup is keyed by the request's logical table and ModelKey. A nil
  machine (or a host that never calls `WithStageMachine`) leaves the column
  unrestricted.
- A create whose payload names the lifecycle column must land on a declared
  stage. Omitting the column is not a transition.
- An update that does not mention the column is not a transition, even when
  the row already has a stage.
- `inc` on the lifecycle column is refused: a stage is a declared move, not
  a numeric delta.
- Actions keep their own `requires_state` check, which reads this same
  `stage_field` when the dynamic service has a machine for the model.

#### Per-transition policy (K3b)

The whitelist above is only the first gate. A transition may also declare
`roles`, `requires_fields`, `guard` and `approval`, and a stage may be `locked`
(with `editable_when_locked`); `Service.Update` enforces all of it. With

```go
host.WithStageMachine(machines).WithStagePolicy(svc.EnforceWasmStageWrite)
```

`data_mutate` / `data_batch` UPDATE and DELETE apply the same checks, with the
same functions, inside the write transaction (before the UPDATE/DELETE). Creates
are not covered (`Config.StrictStageCreate` governs a create in a final stage).
`Config.WasmStagePolicy` selects the mode:

| mode | effect |
|------|--------|
| `warn` (default for one release) | evaluates the policy, logs `stage_policy.wasm_bypass addon= model= op= record= move= reason=` and lets the write through; nothing is parked |
| `enforce` | refuses or parks, below |
| `off` | whitelist only (pre-K3b) |

Refusals (`enforce`), all rolling the transaction (the whole `data_batch`) back:

| check | `error.code` |
|-------|--------------|
| locked stage (any column but `editable_when_locked`, or a delete) | `record_locked` |
| `requires_fields` empty on the merged row | `validation_failed` |
| `guard` false | `invalid_transition` |
| `roles` not held by the acting user | `forbidden` |
| `approval` | `approval_required` (parked, below) |

`inc` deltas are folded into absolute values for these checks.

**Actor.** The guest runs as the actor of the invocation context
(`dynamic.WithActorID`): roles resolve through `Config.ApprovalRequesterResolver`
plus `Config.ActorRolesResolver` / `RolesProvider`, like REST. No actor, the
`SystemActorID`, or an actor that cannot be resolved is the system principal and
**does not skip `roles` or `approval`** (fail closed). An approved replay of the
very same transition passes.

**Approval is parked.** The move is stored as the same `ApprovalRequest` the REST
path creates (constraint key `transition:<from>-><to>`; the system principal
parks it as `SystemActorID`). The envelope is the existing `approval_required`
one:

```json
{"success": false, "error": {
  "code": "approval_required", "message": "...",
  "policy":  {"key": "transition:posted->void", "label": "...", "roles": ["manager"], "reason_required": false, "expires_hours": 0},
  "context": {"expr": "posted -> void", "values": {"from": "posted", "to": "void"}},
  "approval_request_id": "<uuid>"}}
```

`approval_request_id` is new and additive. Nothing the guest did in the call
was committed; on approval the kernel replays the row patch through
`Service.Update` as the original requester, so it is applied exactly once.
Other effects the handler would have had in the same transaction are NOT
replayed: put them in `on_transition` hooks. A retry of the same handler while
the request is pending reuses it.

**Actions that cancel on purpose.** An action declares in the manifest
`stage_authority: {authority: "action_permission", transitions: ["posted->void"]}`.
While that action runs (set by `ExecAction`, never by the guest), exactly those
transitions skip `roles` and `approval`; `guard`, `requires_fields` and `locked`
still apply. The authority is dropped from the context handed to event
subscribers. With `Host.WithTableModel` the model is derived from the table and
a mismatching `model` is `invalid_request`. It is invalid together with `ingest` and each pair must be a
declared transition of the action's target model.

### 14.12 Extension columns (v1.13)

A 1:1 extension (`Model.extends`) stores its columns in its own table, with
`id` equal to the owner row. The REST dynamic service already accepts
`"TireSpec.width"` and `{"TireSpec": {"width": 205}}`. With

```go
host.WithExtensions(func(logicalTable, model string) []dynamic.ExtensionTable {
    return extensionsOf(logicalTable, model)
})
```

`data_mutate` and `data_batch` do the same: those fields are removed from the
owner INSERT/UPDATE and upserted into the extension table (`ON CONFLICT (id)`).
The canonical event's `after` carries the prefixed fields. Search-key,
generated and sequence columns of the extension are host-managed and rejected.
Without `WithExtensions`, a dotted column name is `invalid_request`.

### 14.13 Correlation id (v1.14)

When the invocation context carries a correlation id
(`dynamic.WithCorrelationID`, normally the HTTP `X-Request-ID`), success and
failure envelopes of `data_mutate`, `data_query` and `data_batch` include
`meta.correlation_id`. A failure also sets `error.correlation_id` to the same
value, next to `code`, `message` and `message_key`. An empty id omits both
keys, so an envelope from a context that never had one stays the same shape.
The host import does not generate an id.

## 15. `data_query` — org-scoped logical-table read (v1.5)

`data_query` is the read-only sibling of `data_mutate` (§ 14). It exists
because `db_query` resolves bare table names through `SET LOCAL search_path
TO addon_<key>, public` — and in embedding hosts like ops the addon shadow
schemas exist but hold no live rows, so a guest reading `stock` through
`db_query` would see an empty table. `data_query` routes the read through
the SAME embedder-injected `TableResolver` `data_mutate` writes through, so
an addon reads exactly the rows the host's dynamic CRUD runtime serves —
without hardcoding `public.*` and giving up portability.

Filters: a scalar `where` value is equality (`null` → `IS NULL`). An object value takes operators `gt|gte|lt|lte|ne` (non-null scalar) or `in` (1..200 scalars), e.g. `{"id": {"gt": "<last>"}}`. `order_by` (column) + `order_dir` (`asc`|`desc`) give a stable order for cursor paging; `limit` is still clamped to 200. Guests on older kernels reject the object form with `invalid_request`.

It is deliberately a lookup primitive, not a SQL surface: equality filters
only, no joins, no projections, no ordering, hard row cap. Guests that need
richer reads keep using `db_query` with explicit qualified names and
`db:read <schema>.<table>` grants.

An additive, closed `snapshot_query: "commerce_stock_holds_v1"` request is
implemented on this import for an authorized, single-statement PostgreSQL
snapshot of stock, holds and warehouses. It requires explicit capabilities on
all three logical tables, rejects unsupported restricted scopes and missing
schema, and never changes the legacy request. Probe with
`{"abi_probe":"commerce_stock_holds_v1"}` and require the exact response
markers before using its results. See the full contract and limitations in
[`rfc/stock-hold-snapshot-v1.md`](rfc/stock-hold-snapshot-v1.md). It is not
wired to checkout and does not reserve or release inventory.

### 15.1 Signature

```
data_query(reqPtr i32, reqLen i32) -> i64
```

| Param      | Type | Meaning                                                    |
|------------|------|------------------------------------------------------------|
| `reqPtr`   | i32  | Guest pointer to the UTF-8 JSON request (§ 15.2).          |
| `reqLen`   | i32  | Request length in bytes. Hard cap: 64 KiB (§ 15.6).        |
| **return** | i64  | Packed `(ptr<<32)\|len` of the response envelope (§ 15.5). |

### 15.2 Request contract

```jsonc
{
  "table": "stock",                  // LOGICAL table name (unqualified)
  "where": { "col": value, ... },    // equality-only; scalars (string/number/bool/null)
  "limit": 50                        // default 50, hard max 200 (clamped)
}
```

- `organization_id` NEVER comes from the guest: the host injects
  `organization_id = ?` (from the invocation context) as the FIRST predicate
  of every query. A missing org answers `invalid_request` before any DB
  work. Guest filters on `organization_id` or `deleted_at` (host-managed)
  are rejected with `invalid_request`.
- `where` values are scalars only — string, number, bool or `null`. A
  `null` value compiles to `col IS NULL` (an `= NULL` predicate never
  matches in SQL). Objects/arrays — including the `$uuid`/`$ts`/`$bytes`
  markers `db_query` args accept — are rejected: uuids and timestamps ride
  as plain strings in equality predicates.
- Table and column names are validated against `^[a-z_][a-z0-9_]{0,62}$`
  before quoting (same rule as `data_mutate`); guest filters append in
  alphabetical order, so the generated SQL is deterministic.
- `limit` ≤ 0 is rejected (`invalid_request`) when negative and defaults to
  50 when absent/zero; values above 200 clamp to 200. The limit is a
  host-validated integer literal — never guest text.

### 15.3 Table resolution & soft-delete filter

The physical table comes from `Host.WithTableResolver` — identical to
`data_mutate` (§ 14.3), identity mapping when no resolver is injected, and
deliberately NOT the addon-schema search_path.

When the table carries a `deleted_at` column the host appends
`deleted_at IS NULL` so guests only ever see live rows — the read mirror of
`data_mutate`'s soft delete. Detection runs through a zero-row probe
(`SELECT * FROM <tbl> LIMIT 0`) whose result-set metadata yields the column
set. The probe was chosen over try-with-filter-and-retry on a 42703
(undefined column) error because it is deterministic, requires no
error-string sniffing across drivers, and mocks cleanly in tests; the extra
round-trip is noise next to the 5 s budget. No transaction wraps the two
statements — there is no session state (no `SET LOCAL`) to contain, and a
column added between probe and query is not a coherence concern for a
bounded lookup.

### 15.4 Security

- Capability `db:read <logical table>` (e.g. `db:read warehouses`), enforced
  by the same `security.Enforcer` as `db_exec` / `data_mutate`. A declared
  `db:write` on the table satisfies the read gate
  (`security.CanReadModel` semantics) — the `data_mutate` consumer reads
  back what it writes without a second declaration. The implicit
  `addon_<key>.*` grant does NOT cover logical tables.
- Tenant scope comes exclusively from the invocation context
  (`InvokeFor` / `InvokeForInTx`).
- Identifier validation + quoting leave no raw-SQL surface; the only
  non-parameterised fragment is the host-clamped integer limit.

### 15.5 Response envelope

```jsonc
{ "success": true,
  "data": { "rows": [ {...}, ... ] },
  "meta": { "addon": "...", "orgId": "...", "durationMs": N, "envelopeVersion": 1 } }
// error:
{ "success": false,
  "error": { "code": "forbidden|invalid_request|db_error", "message": "..." },
  "meta": { ... } }
```

Same v1 envelope family as `data_mutate` (§ 14.5). Zero matching rows is a
SUCCESS with `rows: []` — `not_found` is not used by this import (it has no
single-row contract to violate). `bus_unavailable` never occurs: data_query
publishes nothing.

### 15.5.1 `source_unavailable` — structural absence of a source (v1.18)

`data_query`, `data_mutate` and `data_batch` classify a database error by its
SQLSTATE (`pgconn.PgError.Code`, never by text). Only two are a *structural
absence*; every other driver error (timeout 57014, connection loss 08xxx,
permission 42501, constraint 23xxx, ...) stays `db_error` exactly as before and
**must never be degraded** — a money/stock guard keeps failing closed.

| SQLSTATE | `details.reason` | Meaning |
|----------|------------------|---------|
| 42P01 (undefined_table) | `addon_not_installed` | no owner of the table is installed in the org |
| 42P01 | `addon_disabled` | an owner is installed in the org but disabled |
| 42P01 | `table_missing` | owner unknown (uncatalogued table), or an owner IS installed (broken install: an anomaly) |
| 42703 (undefined_column) | `schema_mismatch` | the table exists but lacks a column the request names |

```jsonc
{ "success": false,
  "error": {
    "code": "source_unavailable",
    "legacy_code": "db_error",                       // what older clients matched
    "message": "ERROR: relation \"fiscal_documents\" does not exist (SQLSTATE 42P01)", // driver text, UNTOUCHED
    "message_key": "wasm.host.error.source_unavailable",
    "details": { "source": "fiscal_documents", "reason": "addon_not_installed",
                 "owners": ["fiscal_mexico"], "installed_owners": [],
                 "sqlstate": "42P01", "degradable": true } },
  "meta": { ... } }
```

- `details.source` is the LOGICAL table the guest asked for. `owners` /
  `installed_owners` come from the embedder's `Host.WithSourceOwners`
  (resolved at most once per table per invocation); without it both are `[]` and
  the reason is `table_missing` / `schema_mismatch`.
- `details.degradable` is `true` for reads (outside a transaction, see below)
  and `false` for `data_mutate` / `data_batch`: the host never turns a write into a silent no-op, whatever the
  reason. `schema_mismatch` is only tolerable on an *optional read*.
- **Compatibility.** A guest published before v1.18 keeps working unchanged:
  `message` still carries the driver text including `SQLSTATE 42P01`, so a
  `strings.Contains(raw, "42P01")` match keeps matching, and `legacy_code` is the
  old `db_error`. A guest that decodes `error` into a struct reads `code` and
  `message` as before (unknown keys, including the nested `details` object, are
  ignored); a guest that decodes `error` into `map[string]string` would fail on
  `details` and must switch to a struct. New guests should compare
  `code == "source_unavailable"` (or `legacy_code`) instead of grepping text.
- `data_batch` keeps its `mutations[i]: ` message prefix.
- **Attribution.** A 42P01 is classified only when the zero-row probe of the
  *requested* table raised it. A 42P01 later in the same call (an extension table
  in the `EXISTS` / `LEFT JOIN`, a trigger, a parent) names another relation and
  stays `db_error` (text intact, as before) — the host never blames the requested
  table for it.
- **Inside a transaction.** `data_query` has no savepoint of its own: on the
  caller's open transaction (`Host.InvokeInTx`) an absence aborts it (every later
  statement fails with 25P02), so there `degradable` is `false` even for a read.

### 15.5.2 `on_absent` — optional read served as empty (v1.19)

`data_query` takes one more request field:

```jsonc
{ "table": "fiscal_documents", "where": {...}, "on_absent": "empty" }   // "" | "error" (default) | "empty"
```

`""` and `"error"` keep § 15.5.1 exactly. Any other value is `invalid_request`
(validated before the database is touched). With `"empty"`, an absence that
§ 15.5.1 marks `degradable` is answered as a success:

```jsonc
{ "success": true,
  "data": { "rows": [], "truncated": false },        // the SAME with and without "aggregate"
  "meta": { "absent": { "source": "fiscal_documents", "reason": "addon_not_installed",
                        "owners": ["fiscal_mexico"] }, "...": "..." } }
```

- **Per-org install rule (only with the flag).** After the `db:read` gate and
  BEFORE the zero-row probe: if `WithSourceOwners` reports owners for the table
  and none is installed and enabled in the org (`Owners > 0`, `Installed == 0`),
  the source is absent for that org even if the physical table exists (another
  org installed the addon), and the database is not queried. `reason` is
  `addon_disabled` if an owner is installed but disabled, else `addon_not_installed`.
  Uncatalogued tables, and embedders without `WithSourceOwners`, fall through to
  the physical behaviour. Without the flag the physical behaviour of 1.18 is
  unchanged (rows of the org, possibly none, as a success).
- **Physical absence.** Otherwise the read runs; a 42P01 from the requested
  table's probe or a 42703, both degradable, is served as empty
  (`table_missing` when an owner is installed or unknown, `schema_mismatch`).
- **Inside a transaction (`Host.InvokeInTx`).** A failed statement would abort the
  caller's tx, so with `on_absent: "empty"` the base table is first checked with
  `SELECT to_regclass(<quoted physical name>) IS NULL`, which raises nothing: a
  missing table is answered as empty and the tx stays usable. A 42703 there still
  aborts the tx and is NOT degradable (`degradable: false`, source_unavailable error).
- **Never degraded** (stay `db_error` exactly as before): 42501 permission, 57014
  timeout, connection loss, constraints, and a 42P01 raised AFTER the probe of the
  requested table (extension table, trigger, parent): it names another relation.
- **Contract of the per-org rule (embedder).** `SourceOwnersFn` runs on EVERY
  successful read with `on_absent: "empty"` (once per table per invocation, memoised),
  not only on failures: the implementation is on the hot path and must be cheap
  (cache per org). `Installed` must list EVERY effective install of an owner for
  the org, instance-level installs included, or live data is hidden. Core tables
  (declared by no addon) have no `Owners`, so the rule never touches them. After
  the addon is uninstalled its data is hidden (absent) even if rows remain.
- **42703 served as empty: known limitation.** A 42703 with `on_absent: "empty"` is
  a silent empty success. It may hide a misspelt column in `where` / `order_by` /
  `aggregate`, and it is attributed to the requested table even if it came from an
  extension table. The base probe is `SELECT * ... LIMIT 0`, so a 42703 can never
  come from the probe itself and the host cannot require that origin. Mitigation:
  the host logs every such case (`slog` warn `wasm.on_absent_schema_mismatch_served_empty`
  with addon, org, table and the driver text) so it can be counted as an anomaly.
  Guests should treat `reason: "schema_mismatch"` in `meta.absent` as suspicious
  and test their column names against the owner's schema. To tell a misused
  column/table apart, `meta.absent` carries `message` (the driver text, the same
  one `db_error` would expose) ONLY when `reason == "schema_mismatch"`; other
  reasons never have the key.
- **`details.classified` (host marker).** EVERY error envelope with
  `error.code == "db_error"` or `"constraint_violation"` emitted by `data_query` /
  `data_mutate` / `data_batch` carries `error.details.classified: true`, wherever
  it comes from (probe, org-scope, row scan, extension read, commit, size cap,
  missing `*gorm.DB`), including plain ones that are NOT an absence (those have no
  other `details` key). `source_unavailable` carries it too. It means "the host
  already classified this error": a `42P01` in the `message` of such an envelope
  (e.g. raised after the base-table probe, from an extension table: `read extension
  X: ... (SQLSTATE 42P01)`) is NOT an absent source and a guest must not re-derive
  one from the text. The rule is exactly that and no more: every other code
  (`forbidden`, `not_found`, `invalid_transition`, `invalid_request`, ...) never
  carries the marker. Older hosts do not send it.
- `data_mutate` / `data_batch` ignore the field; a write is never a silent no-op.
- **Compatibility.** Opt-in per call. A host older than 1.19 ignores the key and
  returns the 1.18 `source_unavailable` (or the old `db_error`); guests must still
  recognise that form.

### 15.6 Limits

| Limit            | Value  | On violation             |
|------------------|--------|--------------------------|
| Request bytes    | 64 KiB | `invalid_request`        |
| Deadline         | 5 s    | `db_error` (ctx timeout) |
| Rows             | 200    | silently clamped `limit` |
| Response bytes   | 8 MiB  | `db_error`               |

Request/deadline/response mirror `data_mutate` (§ 14.6).

### 15.8 Aggregates

Paging rows to add them up hits the 200-row clamp, so a guest cannot answer
"how much is overdue" or "how many open orders does this customer have" with
the row form. An optional `aggregate` block turns the same request — same
org scope, same `where`, same soft-delete filter, same `db:read` grant — into
grouped aggregates:

```jsonc
{
  "table": "invoices",
  "where": { "amount_due": { "gt": 0 }, "due_date": { "lt": "2026-09-29" } },
  "order_by": "overdue", "order_dir": "desc",
  "limit": 50,
  "aggregate": {
    "group_by": ["customer_id"],                       // 0..3 plain columns
    "select": [                                        // 1..8 aggregates
      { "fn": "sum",   "col": "amount_due", "as": "overdue" },
      { "fn": "count",                      "as": "n" },
      { "fn": "min",   "col": "due_date",   "as": "oldest" }
    ]
  }
}
```

- `fn` is one of `sum|count|min|max|avg`; `col` is required except for `count`
  (row count). `sum` and `avg` come back as JSON numbers (cast to `float64`);
  `sum` over an empty set is `null`.
- `as` aliases must be identifiers and unique among the group columns and each
  other. `order_by` must then be a `group_by` column or an alias.
- Columns follow the same identifier rule as `where`; `organization_id` and
  `deleted_at` cannot be grouped or aggregated.
- The response is `{ "rows": [ { <group cols>, <aliases> } ], "truncated": bool }`:
  one row per group, cut at `limit` (default 50, max 200) with `truncated: true`
  when more groups exist — order by an output column to make the cut stable.
  Without `group_by` the whole set folds into a single row.
- There are no joins, expressions or `HAVING`: it stays a lookup primitive.
  Guests on older kernels reject the unknown `aggregate` field silently (it is
  ignored and rows come back) — check `truncated` presence to detect support.

### 15.7 Wiring

Same host setup as `data_mutate` (§ 14.8) — `WithDB`, `WithEnforcer` and
`WithTableResolver`; no bus required. Optionally `WithSourceOwners` (§ 15.5.1).

Implementation: `runtime/wasm/dataquery_records.go` (named to avoid
colliding with `dbquery.go`); tests:
`runtime/wasm/dataquery_records_test.go`.

### 15.9 Extension columns (v1.13)

With `Host.WithExtensions` (see § 14.12), a `where` or `order_by` of
`"<Ext>.<column>"` is compiled against that extension table (an `EXISTS`
predicate, or a `LEFT JOIN` when ordering). Each returned owner row also
gains `"<Ext>.<column>"` for the extension's declared columns. Aggregates
stay on the owner table. Without the hook a dotted filter is
`invalid_request`.

## 16. `data_batch` — atomic multi-row mutation + canonical events (v1.7)

`data_batch` is the atomic multi-row sibling of `data_mutate` (§ 14): a list of
create/update/delete mutations, across one or more models, executed under **one
org-scoped transaction**, each followed (post-commit) by its own
`*dynamic.CanonicalEvent` on the host bus. It is the primitive that lets a wasm
handler perform "sale decrements stock + writes the ledger + updates the
weighted cost" **atomically** — either every row lands or none does.

### 16.1 Signature

```
data_batch(reqPtr i32, reqLen i32) -> i64   // (ptr<<32)|len of the JSON envelope
```

### 16.2 Request contract

#### Capability discovery for conditional and idempotent batches

Before relying on `expect` or `operation_key`, call the existing `data_batch`
import with exactly `{"abi_probe":"data_batch_capabilities_v1","mutations":[]}`.
The host returns `{"success":true,"data":{"probe":"data_batch_capabilities_v1",
"capabilities":{"expect":true,"operation_key":true,"require_future":true,"require_expired":true,"assert_row":true,"commerce_reservation_v1":true,"commerce_reservations_v2":true}}}` without opening a
transaction or executing mutations. `expect` covers both `data_mutate` and
`data_batch`. A host predating the probe rejects the empty batch. A missing,
malformed or unsuccessful response, missing marker, or absent/false required
capability must stop the dependent operation. `guest.RequireDataBatchCapabilities`
implements this check; pass it the raw response and the capabilities required.
Probe the host serving the invocation, not a different instance. This indicates
implementation support, not configuration readiness: a keyed call still fails
if its idempotency table is unavailable. Ordinary batches remain compatible.
`require_future`, `require_expired`, `assert_row`, `commerce_reservation_v1`, and `commerce_reservations_v2` are true only when the invocation uses PostgreSQL. The staged reservation contracts and their current limitations are described in [commerce-reservation-integration.md](./commerce-reservation-integration.md).

```json
{
  "mutations": [
    { "op": "update", "table": "stock",  "model": "Stock",  "id": "…", "inc": {"quantity": -3} },
    { "op": "create", "table": "ledger", "model": "Ledger", "data": {"delta": -3} }
  ]
}
```

Except for the batch-only `assert` operation described below, each element is
the `data_mutate` request object (§ 14.2) — same
`op`/`table`/`model`/`id`/`data`/`inc`/`returning` fields, same rules (reserved
host-stamped columns rejected, `inc` numeric-only, uuid ids, soft-delete aware).
`organization_id` is absent everywhere: tenant scope ALWAYS comes from the
invocation context, never from the guest. Mutations run in array order, so a row
created earlier in the batch is visible to a later mutation in the same
transaction.

An update may include `"expect":{"status":"active"}` to require equality
before changing the row. All entries must match; values are JSON strings,
numbers, booleans or null (`IS NULL`), and keys are ordinary base-table column
identifiers (not host-stamped, owner, or extension columns; `deleted_at` is
allowed for an `IS NULL` live-row check). The object must
be nonempty and is valid on updates and batch assertions. The update predicate is part of the SQL
UPDATE, scoped to the same organization and owner; a mismatch returns
`condition_failed` and rolls back the entire batch without publishing events.
A missing or inaccessible row returns `not_found`. PostgreSQL locks the row
before evaluating update policies. The same `expect` field is accepted by
`data_mutate`. Existing requests without it retain their previous behavior.

For a hold, both confirmation and release must use `expect` against the same
current state, and all related quota changes must be in the same batch. Deploy
the upgraded host before enabling this field: older hosts ignore unknown JSON
fields and therefore cannot enforce the condition. Callers must not treat an
older host as safe for conditional writes.

A batch may include `{"op":"assert","table":"warehouses","model":"Warehouse",
"id":"…","expect":{"kind":"stock","deleted_at":null}}`. The host requires
`db:read` for the table, checks the tenant and owner scope, and uses PostgreSQL
`SELECT ... FOR UPDATE` in the batch transaction. The row remains locked until
commit or rollback. A missing or mismatched row returns `condition_failed` and
rolls back the batch. Assertions do not mutate rows, invoke mutation hooks, emit
events, or return row contents; `data_mutate` does not accept this operation.
The caller must probe and require `assert_row` before relying on it. This guards
the stated row only: it does not protect a missing row, prevent inserts into a
different table, or make uncooperative writers obey stock capacity.

For a PostgreSQL `timestamptz` base column, a create or update may include
`"require_future":"expires_at"`. The host checks the stored value against
`clock_timestamp()` within the mutation transaction: after the insert for a
create and in the locked SQL UPDATE for an update. NULL, a non-future value,
or a different column type fails the condition; an incompatible SQL type or
missing column fails the operation. A create must supply an RFC3339 timestamp;
an update cannot change that column. Only ordinary, non-reserved base columns
are allowed. A failed condition rolls back the whole batch. The check is the
decision point, not a promise that commit finishes before the deadline. The
same option is supported by `data_mutate`. Callers MUST first require the
`require_future` capability on the host serving the request: older hosts may
silently ignore the field. A replay of an already committed keyed batch returns
the saved result even if the deadline has since passed; it performs no writes.

An update may instead require `"require_expired":"expires_at"`: the locked
PostgreSQL update requires the stored `timestamptz` value to be non-NULL and
`<= clock_timestamp()`. It cannot be combined with `require_future`, and the
guarded column cannot be changed by the same update. The same identifier,
tenant, rollback and old-host rules apply. Probe and require `require_expired`
before submitting it; older hosts can silently ignore the field. This is the
database decision point, not a commitment to a particular commit time. In an
idempotent batch, a committed operation replays its saved response, while a
rejected operation does not consume its key and can be retried.

`data_batch` also accepts an optional top-level `operation_key` (nonblank,
at most 200 bytes). The key is scoped by organization and addon. The first
successful batch stores its complete response in the same database transaction
as its writes. A retry with the same JSON content (object key order and
whitespace do not matter) and the same actor, branch, owner and entity scope
returns that response without repeating writes or events. A changed request or
security context returns `idempotency_conflict`. Failed batches do not reserve
the key; they may be retried. Records do not expire automatically. The host
must provision `metacore_idempotency_keys` using `idempotency.GormStore.Migrate`
before using this option; without the table, keyed calls fail closed. The key
is optional and calls without it keep their prior behavior. Deploy the host
upgrade before using the field: older hosts silently ignore it. Event delivery
remains best effort, not a durable outbox. When the host invokes a guest inside
an outer transaction, its eventual commit or rollback also governs the saved
result and writes.

#### Inventory feed `BatchSnapshot` integration

For each existing stock cell, attach the snapshot to its stock update, for
example `{"op":"update","table":"stock","model":"Stock","id":"<stock_row_id>","expect":{"product_id":"<product_id>","warehouse_id":"<warehouse_id>","variant_id":null,"quantity":12,"deleted_at":null},"inc":{"quantity":-2}}`.
Use the variant UUID instead of null for a variant cell. The ID selects the
same physical row; the four other predicates verify the cell identity,
balance and live status at update time. Include every stock update and its
corresponding movement creates in the same batch. A missing, inaccessible,
changed, replaced or soft-deleted row aborts the batch (`not_found` or
`condition_failed`); the caller must replan rather than apply a stale delta.

For a snapshot of an absent cell, create the stock row in the same batch as
its movement, with the exact product, warehouse and variant identity. This is
safe against concurrent inserts only when the live stock table has an enforced
unique constraint on `(organization_id, product_id, warehouse_id, variant_id)`
that treats null variants as equal and excludes soft-deleted rows. Inventory
migration 017 can skip its index when duplicates exist, so the integration must
verify the actual live index before allowing absent-cell creates; fail closed
if it is missing. An insert uniqueness error means replan. A zero-balance
existing row must use the guarded update, never the absent-cell create path.
These rules require one stock mutation per expected cell and depend on every
writer respecting the database constraint. `expect` alone cannot lock absence.
The addon host must translate `BatchSnapshot` into these mutations; the kernel
does not automatically translate the addon's in-memory `snapshotPrecondition`.

To audit the deployed schema, resolve the physical stock relation through the
same table resolver used for the write, then inspect its `pg_index` rows joined
to `pg_class`/`pg_namespace` and `pg_get_indexdef(indexrelid)`, including
`indisunique`, `indisvalid`, `indisready`, `indislive`, and
`pg_get_expr(indpred, indrelid)`. Check the actual key expressions and predicate,
not the index name or migration version. Migration 017 uses a `COALESCE` UUID
sentinel expression and `WHERE deleted_at IS NULL`; earlier migration 009 can
also provide uniqueness through two complementary partial indexes. Verify all
identity columns and NULL semantics, including nullable non-variant columns,
against the actual schema. A catalog snapshot alone is not a durable runtime
guarantee: DDL could drop an index between inspection and insertion. Runtime
enforcement must validate under a lock that prevents relevant DDL through commit,
or rely on an operational invariant preventing index changes; reject an absent
cell if that guarantee cannot be established. The generic ABI does not expose
catalog inspection to guests and does not assert this inventory-specific rule.

### 16.3 Security

Gated by `db:write <logical table>` for **every** table the batch touches — a
batch spanning N tables needs the grant for all N. Each table is resolved
through the host `TableResolver` exactly like `data_mutate` (§ 14.3); the
addon-schema `search_path` is NOT used.

### 16.4 Response envelope

```json
{
  "success": true,
  "data": {
    "count": 2,
    "results": [
      { "id": "…", "model": "Stock",  "action": "updated", "before": {…}, "after": {…} },
      { "id": "…", "model": "Ledger", "action": "created", "after": {…} }
    ]
  },
  "meta": { "addon": "…", "orgId": "…", "durationMs": 1, "envelopeVersion": 1 }
}
```

`results` is in request order. A per-mutation `"returning": false` trims that
row's `after` from the RESPONSE only — the canonical event always carries the
full rows. On failure the envelope is `{success:false, error:{code,message}}`
with the message prefixed by the offending `mutations[i]` index; `code` is one
of `forbidden | not_found | invalid_request | bus_unavailable | db_error |
constraint_violation`. `constraint_violation` comes from the embedder's
mutation guard (§ 14.9): the guard checks every applied create/update's
post-mutation row inside the shared transaction, and one violation rolls the
ENTIRE batch back with no events published.

### 16.5 Limits

| Limit            | Value  | On violation                     |
|------------------|--------|----------------------------------|
| Request bytes    | 64 KiB | `invalid_request`                |
| Mutations        | 100    | `invalid_request`                |
| Deadline         | 10 s   | `db_error` (ctx timeout)         |
| Response bytes   | 8 MiB  | `db_error`                       |

The request cap is the same 64 KiB frozen ABI request ceiling as `data_mutate`,
so a batch trades per-row headroom for atomicity — **many small rows, not a few
huge ones**. A payload that would exceed the cap must be split by the guest
(which forfeits cross-split atomicity). The mutation count is bounded
independently so an all-tiny-rows payload still cannot open an unbounded
transaction.

### 16.6 Transaction shape & event ordering

The batch opens ONE transaction on `inv.db`, applies every mutation in order,
and commits. Any per-row failure rolls back the WHOLE batch and publishes NO
events. Canonical events are published only AFTER the commit (the bus sees only
committed state), one per row, in request order, under the caller's addon
namespace (`<addon>.<model>.<action>`). Publish errors are logged and swallowed
— the data is committed and its side-effects must not undo it. Validation,
capability checks and column decoding all happen BEFORE the transaction opens,
so a malformed row never leaves a half-open transaction.

### 16.7 Wiring

Same host setup as `data_mutate` (§ 14.8) — `WithDB`, `WithEnforcer`,
`WithTableResolver`, and a bus (`WithBus`). Implementation:
`runtime/wasm/databatch.go` (the per-row engine `applyMutation` is shared with
`data_mutate` in `runtime/wasm/datamutate.go`); tests:
`runtime/wasm/databatch_test.go`.

## 17. `sequence_next` — atomic folio counters (v1.7)

Issues the next formatted value of a folio sequence declared on a model
(manifest v3 `Model.sequences`) — invoice folios, remission numbers, service
tickets. Counters increment atomically per org (or per branch when the
sequence declares `scope: "branch"`), so concurrent callers never collide.

### 17.1 Signature

```
sequence_next(reqPtr: u32, reqLen: u32) -> u64   // ptr|len envelope
```

### 17.2 Request contract

```json
{ "model": "sales_orders", "key": "folio", "scope_value": "<issuer id>" }
```

`scope_value` (v1.21, optional) is the partition of a `scope: "column"`
sequence (one series per issuer / clinic) and is required for those; it is
ignored for org/branch sequences. A `gapless` sequence cannot be drawn here
(`sequence_error`): its number is issued inside the numbered row's transaction.

`organization_id` is deliberately absent — tenant scope ALWAYS comes from the
invocation context, same rule as `data_mutate` (§ 14). The `(model, key)` pair
must reference a sequence declared on the installed manifest; unknown pairs
fail with `sequence_error`.

### 17.3 Response envelope

```json
{ "success": true,
  "data": { "value": "A-000042" },
  "meta": { "addon": "sales", "orgId": "…", "durationMs": 1, "envelopeVersion": 1 } }
```

Failure codes: `invalid_request` (malformed JSON, missing model/key, no bound
org), `sequence_unavailable` (host has no sequence backend configured),
`sequence_error` (unknown sequence or storage failure).

### 17.4 Semantics & wiring

The counter lives in the kernel-owned `metacore_sequences` table (lazily
auto-migrated), one row per `(org, scope_value, model, seq_key)`; the increment
is a single `INSERT … ON CONFLICT … DO UPDATE … RETURNING`, so no explicit
lock is taken. Formatting applies the sequence's `format` template —
`"A-{seq:06}"` → `"A-000042"`.

Note that the dynamic engine ALREADY auto-stamps sequence-bound columns
(`Column.sequence`) on create; a guest only needs this import when it mints
folios outside a plain create (e.g. a document produced by an action handler).

Hosts wire the backend with `Host.WithSequenceNext(...)`, normally pointing at
`dynamic.Service.NextSequence`. Implementation: `runtime/wasm/sequencenext.go`,
`dynamic/sequence.go`; tests: `dynamic/sequence_test.go`.

## 18. `routing_resolve` — declarative routing tables (v1.9)

Answers "which handler wins this decision domain for this org, given these
attributes?" against the table the embedder builds from
`contributions.routes[]` of every INSTALLED addon. Guests that would otherwise
act unconditionally ask first and stand down when another addon won.

### 18.1 Signature

```
routing_resolve(reqPtr: u32, reqLen: u32) -> u64   // ptr|len envelope
```

### 18.2 Request contract

```json
{ "domain": "order_fulfillment", "attrs": { "product_type": "storable" } }
```

`organization_id` is deliberately absent — the table is always the one of the
invocation's org. `domain` is required; `attrs` may be empty / omitted.

### 18.3 Response envelope

```json
{ "success": true,
  "data": {
    "resolved": true,
    "handler": "stock_allocate",
    "addon_key": "warehouse",
    "is_self": false,
    "handlers": ["stock_allocate", "stock_direct"]
  },
  "meta": { "addon": "inventory", "orgId": "…", "durationMs": 0, "envelopeVersion": 1 } }
```

When no route matches: `resolved: false`, `is_self: false`, no `handler` /
`addon_key`. The guest decides what that means; the kernel does not invent a
default it does not own.

Failure codes: `invalid_request`, `routing_unavailable` (host has no table
backend), `routing_error` (table builder failed).

### 18.4 Semantics & wiring

Read-only: no transaction, no writes — safe from a subscriber as much as from
an action handler. Hosts wire `Host.WithRoutingTable(...)` to
`routing.Build` over the routes of every installed addon for the org
(typically via `installer.Installer.InstalledSet` + lifecycle manifests).
Embedders SHOULD cache the table per org alongside their manifest projection
and invalidate on install/uninstall/upgrade.

Implementation: `runtime/wasm/routingresolve.go`; package: `routing/`.

## 19. `approval_request` — explicit human-approval parking (v1.10)

Sibling of `data_mutate` for the case a wasm handler decides, on its own
business logic (not a declarative `Column.constraints` guard — those are
handled automatically by the declarative approvals primitive on the
`Service.Create`/`Update` path, and via `Host.WithMutationGuard` +
`dynamic.EvalRowConstraints` on the wasm write path, § 14.9), that a mutation
it is about to make needs a human approver before it runs. The import never
performs a mutation itself: it parks a pending `dynamic.ApprovalRequest` of
kind `explicit` and hands the guest back its id + status. The guest's own
`payload.op` is the replay discriminator an embedder-registered
`dynamic.ApprovalApplier` re-executes once an approver decides
(`Service.RegisterApprovalApplier("wasm_callback", ...)`); the kernel does not
ship a default applier for guest-defined ops — an embedder wiring
`approval_request` MUST also register the applier(s) its addons' `op` values
name, or approving the request will fail with no registered applier.

### 19.1 Signature

```
approval_request(reqPtr i32, reqLen i32) -> i64   // ptr<<32 | len (envelope)
```

### 19.2 Request contract

```json
{
  "model": "PriceOverride",
  "record_id": "sku-123",
  "label": "Below floor price",
  "roles": ["sales_manager"],
  "reason_required": true,
  "expires_hours": 24,
  "payload": {"op": "wasm_callback", "sku": "sku-123", "price": 9.99},
  "snapshot": {"price": 12.50},
  "violation": {"floor": 10.00, "requested": 9.99}
}
```

`roles` (non-empty) and `payload.op` (non-empty) are required; every other
field is optional. `organization_id` and the requesting addon are deliberately
absent — tenant scope (orgID) and `addon_key` ALWAYS come from the invocation
context, never from the guest, exactly like `data_mutate`. There is no
capability gate: any addon backend may request an approval, the same way any
handler may already fail its own action outright.

### 19.3 Response envelope

Success:

```json
{"success": true, "data": {"id": "<uuid>", "status": "pending"}, "meta": {...}}
```

Failure:

```json
{"success": false, "error": {"code": "invalid_request", "message": "..."}, "meta": {...}}
```

### 19.4 Limits

- Request: 32 KiB. Response: 32 KiB. Deadline: 5s.

### 19.5 Error codes

- `invalid_request` — malformed JSON, empty `roles`, or missing `payload.op`.
- `approvals_unavailable` — the host has no `Host.WithApprovals(...)` injected.
- `db_error` — the underlying `RequestApproval` call failed (e.g. DB error).

### 19.6 Wiring

```go
host.WithApprovals(func(ctx context.Context, in dynamic.ApprovalInput) (*dynamic.ApprovalRequest, error) {
    return dynamicService.RequestApproval(ctx, in)
})
```

Embedders that expose `approval_request` to their addons SHOULD also register
an `ApprovalApplier` for every `op` those addons' handlers pass in `payload`,
e.g.:

```go
dynamicService.RegisterApprovalApplier("wasm_callback", func(ctx context.Context, svc *dynamic.Service, req *dynamic.ApprovalRequest, actor modelbase.AuthUser) (any, error) {
    // re-invoke the originating wasm handler / action with req.Payload,
    // skipping only the check that raised the approval.
})
```

Implementation: `runtime/wasm/approvalrequest.go`; package: `dynamic/approvals.go`.

## 20. `ctx_get` — execution context (v1.11)

Read-only view of WHO is acting and the org's settings, so a guest stops
hard-coding `NULL` approvers, `0` taxes or an empty currency. Odoo analogue:
`env.user` / `env.company`.

```
ctx_get(reqPtr i32, reqLen i32) -> i64          [v1.11]
```

Request (optional, may be empty): `{"scopes": ["user", "org_config"]}`.
Empty / omitted = every scope the addon declared. Asking for a scope the addon
did not declare is `forbidden` (loud on purpose); an unknown scope is
`invalid_request`.

### 20.1 Capabilities (manifest v3 `capabilities[]`)

| kind             | unlocks                                   |
|------------------|-------------------------------------------|
| `ctx:user`       | `user_id`, `user_email`, `branch_id`      |
| `ctx:roles`      | `roles` (role keys of the acting user)    |
| `ctx:org_config` | `org` (currency, tax, locale, timezone)   |

`target` is ignored (use `"*"`). There is no implicit grant and no wildcard
between kinds. The gate is hard-enforced (independent of the enforcer's shadow
mode), like `connector_get`. `org_id` is always returned (the guest already
receives it in every invocation).

### 20.2 Response

```jsonc
{ "success": true,
  "data": {
    "org_id": "<uuid>",
    "user_id": "<uuid>" | null,          // null: system-driven work (no actor on the ctx)
    "user_email": "ana@example.com",
    "branch_id": "<uuid>" | null,        // caller's active branch; null when none
    "roles": ["admin", "warehouse"],     // sorted
    "org": { "currency_code": "MXN", "tax_rate": 16, "tax_included": true,
             "locale": "es-MX", "timezone": "America/Mexico_City" }
  },
  "meta": { "addon": "...", "orgId": "...", "durationMs": N, "envelopeVersion": 1 } }
```

Keys of a slice the addon did not declare are absent. `tax_rate` /
`tax_included` are `null` when the org has not configured them (0 is a real
value). Errors: `forbidden`, `invalid_request`, `no_active_org`,
`context_unavailable` (host wired no provider), `context_error`.

`user_id` is the acting user already carried on the context
(`dynamic.WithActorID`, the same value `data_mutate` stamps into
`created_by_id`); the guest cannot choose it. `branch_id` is the active
branch the host put on the context (`dynamic.WithBranchID`, or the user's
`GetBranchID()` on an action invocation) — the same value a create stamps.

### 20.3 Embedder port

```go
host.WithContextProvider(func(ctx context.Context, orgID, userID uuid.UUID,
    want wasm.HostContextScopes) (*wasm.HostContext, error) { ... })
```

The provider receives only the slices the guest is entitled to and asked for
(skip the queries for the rest) and SHOULD cache per (org, user) within the
invocation. `OrgConfig` is a closed allow-list, not the organization row.

Implementation: `runtime/wasm/ctxget.go`; capability: `security.Capabilities.CanReadContext`.

## 21. Actor in hook and event payloads

The acting user reaches the guest in the payload itself, not only through
`ctx_get`. The host always sets the value. A key the client or an emitting
guest wrote is never trusted.

- **Manifest CRUD hooks** (`before_create` … `after_delete`, `dynamic/hooks.go`).
  The envelope `{event, model, input|record|id}` gets `actor_id` and
  `user_id` at its root, both with the same uuid. The row stays under
  `input` / `record`, so a client field named `actor_id` there does not
  touch the root. Source: the ctx actor (`dynamic.WithActorID`), or else the
  request user. With no real actor (no user, zero uuid, or
  `dynamic.SystemActorID`), neither key is written.
- **Canonical events** (`<addon>.<Model>.<action>`). `actor_id` is part of
  the envelope that `publishCanonical` builds. The dispatcher fills it from
  the ctx actor only when it is missing.
- **Domain events** (`event_emit`). The payload is written by a guest, so the
  dispatcher overwrites its top-level `actor_id` with the ctx actor of the
  emitting invocation. With no ctx actor, the payload is delivered unchanged.
  A non-object payload is never modified.

Implementation: `dynamic/hooks.go` (`withHookActor`) and
`dispatch/dispatcher.go` (`stampActorID`).

### 21.1 Branch in event payloads

Events also carry `branch_id`, so a subscriber's writes land in the branch
of the document or user that started the chain. Unlike the actor, a branch
the payload already names wins:

- **Canonical events.** `branch_id` is the mutated row's own `branch_id`
  (`after`, else `before`), else the caller's active branch
  (`dynamic.WithBranchID`, or the user's `GetBranchID()`). Helper:
  `dynamic.EventBranchID`.
- **Domain events** (`event_emit`). A top-level `branch_id` uuid the emitter
  wrote is kept. When it is absent, blank or not a uuid, the dispatcher
  writes the emitting invocation's active branch there (when it has one).
- **Delivery.** The dispatcher puts the event's `branch_id` on the
  subscriber's ctx (`dynamic.WithBranchID`). `data_mutate` / `data_batch`
  then stamp it on creates the subscriber leaves without `branch_id`, and
  `ctx_get` returns it.

## 22. Runtime operations: compile cache, instance pool, unload, memory (v1.14)

Host-side behaviour; guests are unchanged. Implementation: `runtime/wasm`
(`options.go`, `pool.go`, `metrics.go`, `wasm.go`).

### 22.1 Persistent compilation cache

Compiling a Go guest takes seconds. `wasm.WithCompileCacheDir(dir)` or the
env `WASM_COMPILE_CACHE_DIR` stores wazero's compiled native code on disk
(`wazero.NewCompilationCacheWithDir`). Every process / replica that mounts the
same directory reuses it, so a restart or a scale-out loads instead of
recompiling (`BenchmarkLoad`: cold vs `warm_persistent_cache`). The cache is
keyed by the wasm bytes' content and the engine version, so upgrades never
serve stale code. One cache is shared by all runtimes of the Host (§ 22.3).

- The directory is created `0700`. Its content is executed as native code:
  only the service account may write it (treat the volume like the binary).
- An unusable directory logs a warning and degrades to the in-memory cache;
  it never blocks boot.
- `wasm_compile_duration_seconds` shows hits (ms) vs cold compiles (s).

### 22.2 Instance pool per (addon, installation)

`wasm.WithPoolSize(n)` / `WASM_POOL_SIZE` (default **1**, max 64) and
`wasm.WithAddonPoolSize(fn)` bound the instances per installation. Size 1 keeps
the historical semantics: one instance, calls serialised.

With size > 1, concurrent calls run on distinct instances up to the bound;
excess callers wait up to one `timeout_ms` for a free instance and then fail
(`all N pooled instances busy`) — the guest budget starts only after the
instance is acquired. Instances are created on demand and returned after the
call; trapped, timed-out or over-memory instances are discarded.

**Where the size comes from** (first match wins, then capped by memory):

1. `WithAddonPoolSize(fn)` — the operator's override for an addon.
2. The manifest: `backend.concurrency` (1..64) or, in a v3 manifest,
   `runtime.wasm.concurrency`. A v3 addon that contributes `contributions.api`
   routes and declares nothing gets `manifest.DefaultAPIConcurrency` (4): its
   routes serve a store's shoppers in parallel.
3. `WithPoolSize(n)` / `WASM_POOL_SIZE` (default 1).

**Memory cap.** `WithPoolMemoryBudget(mb)` / `WASM_POOL_MEMORY_MB` (default
1024) bounds one installation's pool: size <= budget / the addon's memory
ceiling (`memory_limit_mb`, or 256 MiB when undeclared), never below 1. So an
undeclared addon gets at most 4 instances; one declared at 64 MiB up to 16.
Pools are per installation, so organizations never share an instance whatever
the size; instances are created on demand, only under concurrent load. Changing
the concurrency of an already loaded addon (same binary) rebuilds its pools.

`go test ./runtime/wasm -run '^$' -bench PoolBlockingHostImport` models calls
that spend their time inside a host import (16 concurrent callers, one
installation): ~2.4 ms/call with 1 instance, 1.2 ms with 2, 0.62 ms with 4 and
0.33 ms with 8 (4 vCPU).

**Guest state is NOT shared across pool instances**: each has its own linear
memory, Go heap and globals. A call may land on any instance, so consecutive
calls of one caller may see different state. Use size > 1 only when handlers
are stateless between calls (or keep state in the database). Keep 1 for
guests that cache in memory, hold counters, or rely on call ordering. Memory
cost is `size x` the instance footprint (bounded by `memory_limit_mb`), plus
`size` cold starts per installation.

### 22.3 Hard memory limit

wazero fixes `WithMemoryLimitPages` per runtime, so the Host keeps a runtime
per distinct `memory_limit_mb` (map limit-pages -> runtime, created lazily,
all sharing the compilation cache, so no extra compilation). The limit is
enforced inside the call by the engine: a refused `memory.grow` makes the guest
trap (Go guests: out-of-memory), the instance is evicted and the call fails.
The post-call size check stays as a backstop; the wall-clock `timeout_ms`
(outbound HTTP waits excluded, hard-capped) is the second barrier against a
guest that burns CPU without growing. Mapping in the error envelope is
unchanged (`memory_exhausted` / `timeout`).

### 22.4 Unload

`Host.Unload(ctx, addonKey, installation)`:

- installation != `uuid.Nil`: closes that installation's instances; the
  compiled module stays (other installations share it).
- `uuid.Nil` (or `UnloadAddon`): closes all instances and removes the addon
  from the compiled map; later calls fail closed with `AddonNotLoadedError`
  until `Load` runs again.

In-flight calls finish and then discard their instance. Idempotent. Embedders
reach it as `kernelhost.UnloadWASM`; the host's loader also implements
`installer.BackendRuntimeUnloader.UnloadAddon`.

### 22.5 Metrics

Registered with `wasm.WithMetrics(*metrics.Registry)` (label `addon`):
`wasm_invocations_total{result}`, `wasm_invocation_duration_seconds`,
`wasm_pool_wait_seconds`, `wasm_instance_evictions_total{reason=trap|memory_limit|closed|unload|replaced|host_close}`,
`wasm_compilations_total`, `wasm_compile_duration_seconds`,
`wasm_instantiations_total`, `wasm_instances`.

## 21. `capability_query` — consultas de capacidad (v1.12)

```
capability_query(reqPtr i32, reqLen i32) -> i64          [v1.12]
```

Pide una capacidad (`commerce.shipping.rates`, `commerce.tax.calculate`, …) sin nombrar al proveedor: el host resuelve `(organización, mercado, capacidad) -> addon`, llama a uno o a todos según el contrato y devuelve el resultado. Petición: `{"capability":"…","market":"mx","provider":"","input":{…}}` (`provider` solo para dar seguimiento a un registro que ese proveedor creó). Respuesta: sobre v1 `{success, data, meta}` con `data = {capability, market, results:[{provider,output}], errors:[{provider,code,message}]}`.

- Capacidad requerida: `capability:query <clave>` (admite glob, p. ej. `commerce.*`). Sin ella: `forbidden`.
- Errores: `no_provider`, `ambiguous_provider`, `validation_error`, `provider_required`, `idempotency_required`, `not_query`, `capability_unavailable` (el host no lo configuró), `capability_depth` (anidamiento > 3), `capability_error`.
- El anfitrión lo activa con `Host.WithCapabilityQuerier`.

## 23. `approval_consume` — redeem a supervisor PIN grant (v1.15)

A handler that writes a document line under a supervisor authorization (a sale
line under the price floor, a discount over the cap) must not trust the
`approval_id` the caller sent: it redeems it. `approval_consume` does that in
one atomic host step, so the addon needs no write capability on the core
`approval_requests` table.

```
approval_consume(reqPtr i32, reqLen i32) -> i64   // ptr<<32 | len (envelope)
```

Request (max 8 KiB):

```json
{
  "approval_id": "<uuid of the kind=pin grant>",
  "policy": "price_below_min",
  "context_eq":  {"product_id": "<uuid>"},
  "context_gte": {"unit_shortfall": 5.0}
}
```

`organization_id` and the acting user are NEVER read from the guest: they come
from the invocation. The grant is redeemable only when it is in the caller's
org, `kind=pin` for `policy`, authorized (`applied`), requested by the acting
user, unused, fresher than `dynamic.PINGrantMaxAge`, every `context_eq` key
equals the context the supervisor authorized (numbers compare as numbers) and
every `context_gte` key is >= the amount (one-cent tolerance; an absent key
covers nothing). At least one `context_eq` / `context_gte` key is required.
The request carries `model` (required) and optionally `record_id`: a grant
issued with `addon_key`, `model_key` or `record_id` only redeems for the same
addon / model / record. A grant that is not the acting user's answers
`unknown grant` whatever its state. The redemption is a
single conditional UPDATE: a second call, or two racing calls, lose, and a
refused attempt does not burn the grant.

Success: `{"success": true, "data": {"consumed": true}}`. Errors:
`invalid_request`, `approvals_unavailable` (no `Host.WithApprovalConsumer`),
`forbidden` (no `db:write` on `model`), `approval_invalid` (message names the
failed condition: unknown grant, wrong policy, already used, expired, context
mismatch, does not cover), `db_error` (database failure, never reported as
`unknown grant`). Capability gate: `db:write` on `model`. Under
`InvokeInTx` the redemption runs on the invocation's transaction, so a rollback
leaves the grant unspent; outside it the redemption commits on its own (prefer
a `columns[].grant` column, which redeems inside the write's transaction). Implementation: `runtime/wasm/approvalconsume.go`,
`dynamic.Service.ConsumeApproval`.

```go
host.WithApprovalConsumer(dynamicService.ConsumeApproval)
```

All conditions (org, `kind=pin`, policy, `applied`, requester, freshness and the
unused marker) are part of the WHERE of the single UPDATE that redeems the
grant, not only checked on the row that was read, so a grant that changes
between the read and the redemption cannot be consumed. A non-finite amount
(`Infinity`, `NaN`) recorded in the grant's context covers nothing, and a
non-finite required amount is refused.

> **Requirement for the PIN UI (SDK modal).** `context_gte` / `context_eq` are
> only a control if the supervisor SEES what they authorize: the PIN dialog
> must show the product and the amount (the shortfall or discount) it is
> granting, and the context recorded with the grant must be the one displayed.
> A dialog that records a context the supervisor never saw turns the amount
> check into a formality.

### 23.1 `approval_required` from `data_mutate` / `data_batch`

A declarative guard declared `on_violation: request_approval` that fails on the
wasm write path still rolls the mutation (or the whole batch) back, but the
envelope code is `approval_required` instead of `constraint_violation`, so the
guest can tell "this needs a supervisor" from "this data is invalid" and ask
for the authorization (PIN grant, redeemed with `approval_consume`) before
retrying. Nothing is parked: a wasm write has no applier that could replay it.

## 24. Create stamp phase on `data_mutate` / `data_batch` (Host.WithCreateStamp)

Creates through the wasm ABI run the same declarative stamp phase as
`dynamic.Service.Create`, inside the write transaction, after the folio stamp
and before the create check and the INSERT:

1. **Snapshots** (`Model.snapshots`): columns copied from a related row
   (`from` = a `ref` column of the model, `fields` = source column -> target).
   The targets are `protected` and the server value ALWAYS overwrites what the
   guest sent. A missing source row or an empty ref clears the targets.
2. **Grants** (`Column.grant`): the column carries a PIN-grant id; when the
   authorization is needed (a `context_gte` expression is positive) the kernel
   redeems it (see § 23) and stamps the protected flag column `sets` with 1.
   A refused grant answers `approval_invalid` and nothing is written.
3. The Tier-2 formulas that read a stamped column are re-evaluated (so
   `price_shortfall = (min_price_at_sale - unit_price) * (1 - price_authorized)`
   is correct on this path too).

The guest must name the `model` in the mutation (a table-only create is not
stamped). Wire with `host.WithCreateStamp(dynamicService.CreateStamper())`.

## 25. `edge_command`: commands to edge devices (v1.16)

```
edge_command(reqPtr i32, reqLen i32) -> i64          [v1.16]
```

Sends a command to a physical device of the organization (for example a CashDro on the store LAN) through the connection of its `ops-edge-agent`, and returns the answer **the host transported**. With this, the guest gets the device's answer directly, without trusting a copy that a browser relayed.

**Request** (≤ 64 KiB):

```json
{"device_id":"<uuid>","kind":"cashdro","payload":{"operation":"askOperation","params":{"operationId":"812"}},
 "idempotency_key":"op-1:ask:3","timeout_ms":10000}
```

- `kind` is the agent's command kind (`cashdro`, `print`, `terminal`, ...). `payload` is any JSON.
- `idempotency_key` (optional, ≤ 200 characters) makes delivery at-most-once per (org, addon, device, key): a repeat returns the recorded answer with `replay:true` and does not send the command again. The same key with another `kind`/`payload` returns `idempotency_conflict`. Use one key per logical step, not per poll.
- `timeout_ms`: 10 s by default, capped at 60 s. The device wait does not count against the guest's CPU budget, but it does count against the invocation's hard cap.

**Response:** envelope v1 `{success, data, meta}` with `data = {command_id, device_id, ok, error?, data?, replay?, received_at, nonce}`. `nonce` is a random value per delivery that the host passes to the embedder (`EdgeCommandRequest.Nonce`) to carry in the command frame. Together with `command_id`, it is what a future device signature would cover (option B). `ok:false` is the agent's error (the device answered with a failure). `data` is the agent's answer verbatim, capped at 1 MiB.

**Authorization**, both checks before sending anything:
1. The device belongs to the invocation's org, and its class (`edge_devices[].key`) is declared by **the calling addon** (`forbidden` otherwise; one addon does not drive another addon's devices).
2. Capability `edge:command <device_key>.<command_kind>`, glob allowed on the kind (`cashdro.*`). The manifest validator requires `device_key` to be one of the addon's `edge_devices`.

**Limits:**
- 50 commands per invocation and 120 per (org, addon, device) per minute (`Host.WithEdgeCommandLimits`). Beyond that: `rate_limited`.
- The timeout is the lowest of the requested value, 60 s, and what is left of the invocation's hard cap minus 1 s. When not even 1 s is left: `timeout` without sending.
- Inside a transactional invocation (`InvokeInTx`) the import answers `in_transaction`: waiting for a device never holds an action's locks.
- `EdgeCommandRequest.MaxResponseBytes` (1 MiB) tells the embedder not to store more than that.

**Errors:** `invalid_request`, `in_transaction`, `rate_limited`, `no_active_org`, `forbidden`, `device_not_found`, `device_offline`, `timeout` (the command MAY have run: retry with the same key), `idempotency_conflict`, `response_too_large`, `edge_unavailable` (the host does not configure it), `edge_error`.

**Embedder:** `Host.WithEdgeCommander(EdgeCommander)` with `Device(ctx, org, id)` (resolves the device's class) and `Send(ctx, EdgeCommandRequest)` (delivers through the agent's session, records the audit row and applies idempotency). Org and addon always come from the invocation.

**Trust:** the answer is as trustworthy as the agent's connection (device token issued at pairing, TLS). The agent does not sign the device answers; that is an open decision (see the PR).

## 26. `dns_resolve`: DNS lookups of the organization's domains (v1.17)

```
dns_resolve(reqPtr i32, reqLen i32) -> i64          [v1.17]
```

Read-only lookup used to prove domain ownership (`_asteby-verify.<host>` TXT)
and to verify the DNS records a purpose requires (MX, SPF, DKIM, DMARC) from a
wasm handler, without giving the guest raw network access.

**Request:** `{"name":"_asteby-verify.acme.mx","type":"TXT"}`; `type` is one of
`A`, `AAAA`, `CNAME`, `MX`, `TXT` (case-insensitive); `name` is lower-cased and a
trailing dot ignored.

**Response (envelope v1):** `{"success":true,"data":{"name","type","values":[...],"no_records":bool},"meta":{...}}`.
Values are canonical: TXT text unquoted; MX `"<priority> <host>"`; CNAME target;
IP text. An authoritative empty answer (NXDOMAIN / no data) is **success** with
`no_records: true`. A lookup that FAILED is the error `dns_lookup_failed`; a
guest must never treat it as "the record does not exist".

**Gates**, all required:

1. The addon declares a `domain:manage` capability (`Capabilities.CanResolveDNS`).
2. The embedder wires `Host.WithDNS(resolver, authorize)`. `authorize(ctx, DNSAuthRequest{OrgID, AddonKey, Name, Type, CanManage})`
   must return nil only when `name` equals or is under a domain of the invoking
   organization AND the addon holds `domain:manage` for one of that domain's
   purposes (`CanManage(purpose)`). `wasm.NewOrgDomainDNSAuthorizer` is the
   reference policy: it also denies IP literals and private/special-use suffixes
   (`.local`, `.internal`, `.arpa`, `cluster.local`, ...) and, while a domain is
   pending, allows only `TXT _asteby-verify.<host>`. Without `authorize` the
   import answers `forbidden` (an unscoped resolver would be an open DNS oracle
   and a data-exfiltration channel via query names); without a resolver,
   `dns_unavailable`.

**Budgets** are charged BEFORE authorization (denied calls count): 64 per
invocation and `DefaultDNSOrgLimit` per organization per `DefaultDNSOrgWindow`
(`Host.WithDNSOrgLimit`). **Error messages are generic**: the guest never sees
the authorizer's or resolver's error text (it goes to the audit log).

**Resolver:** pass a PUBLIC recursive resolver (`domains.NewPublicResolver()`),
not the system one, which may answer internal names.

**Errors:** `invalid_request`, `no_active_org`, `forbidden`, `dns_unavailable`,
`dns_lookup_failed`, `rate_limited` (64 lookups per invocation, plus the per-organization budget; 5 s per lookup).
Implementation: `runtime/wasm/dnsresolve.go`; resolver interface and the
record logic: package `domains` (docs/org-domains.md).


## 27. `smtp_send`: SMTP through the organization's own mail server (v1.20)

```
smtp_send(reqPtr i32, reqLen i32) -> i64          [v1.20]
```

Request (JSON): `{host, port, security: "tls"|"starttls", username, password, helo, from, to: [..], message_base64, verify_only, timeout_ms}`. `message_base64` is the complete RFC 5322 message (headers + body, already MIME-encoded by the guest). `verify_only: true` connects, negotiates TLS and authenticates, then quits without sending (a "test connection").

Response: `{"ok":true,"message":"..."}`, or the standard error envelope with one of `bad_request`, `forbidden` (capability / SSRF), `transport`, `smtp_tls`, `smtp_auth`, `smtp_rejected` (plus `smtp_code` when the server answered).

Policy:

- **Capability.** The addon declares `{ "kind": "smtp:send", "target": "connector:email.smtp_host" }` (host taken from the org's connector credential) and/or a fixed host. A guest can never choose an arbitrary host.
- **SSRF.** Loopback, private ranges and cloud metadata are refused even when granted; `netguard.DialControl` re-checks the resolved IP when connecting.
- **TLS is mandatory.** `security` is `tls` (implicit, usually 465) or `starttls` (usually 587; if the server does not offer STARTTLS the session aborts before any command or credential is sent). There is no plaintext mode.
- **Auth.** `AUTH PLAIN` or `AUTH LOGIN`, only over TLS. The password is registered with the diagnostics bag so it is scrubbed from logs, and is never returned.
- **Limits.** Ports 25/465/587/2525; at most 50 recipients; message up to 25 MiB; timeout default 30 s, cap 60 s (the wait does not count against the guest's execution budget, like `http_request`). CR/LF/NUL are refused in `host`, `username`, `helo`, `from` and every recipient (header/command injection).

Implementation: `runtime/wasm/smtp.go` (gate + envelope) and `runtime/wasm/smtpsend` (the session).
