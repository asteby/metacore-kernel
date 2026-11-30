# Notification choice (per user, ceiling from permissions)

Opt-in contract in `notifications/choice.go`. The host plugs a `ChoiceStore`
and calls `notifications.Filter` / `FilterDetailed` (one rule) or `FilterMany`
(several rules, batched) where it resolves recipients; nil store = behaviour
unchanged.

    effective = capability held (roles/permissions) ∩ user choice ∩ branch member

## Rule ids

`<addon>.<key>`, split at the FIRST dot. Both parts match
`^[a-z][a-z0-9_]{1,63}$` (same shape as an addon key: lowercase only, no dots,
hyphens or spaces) and the whole id is at most 128 bytes. `Shop.order` is
rejected, never normalised silently. Build ids with `RuleID(addonKey, ruleKey)`.
`<addon>.*` covers every rule of an addon. The manifest validator warns
(`notification_key_invalid`, warn-only) when a `contributions.notifications[].key`
is outside 2-64 chars; the schema already rejects dots, hyphens and uppercase.
All 18 manifests in `addons-sucursal-tenant` that declare notifications comply.

`Catalog(manifests)` derives the sorted ids from the installed manifests; the
catalog is never stored. Hosts should use it instead of rebuilding it.

## Ceiling = permissions

Every rule is the capability `notifications.<addon>.<key>` (`Capability(rule)`).
The host resolves it in ONE batch call per rule (`ChoiceStore.Capable`), as the
union of all roles (RBAC plus the legacy `users.role`). Recommended default:
grant it only to whoever can read the model the rule is `on`. A user absent
from the answer holds nothing.

## The user's choice (single source of truth)

`UserChoice{Mode, Rules, Except}`, read through `ChoiceStore.Choices`:

- `{all}`: everything, new rules included.
- `{all, except: [..]}`: everything but those (concrete ids or `addon.*`). New
  rules still arrive.
- `{custom, rules: [..]}`: only those (concrete ids or `addon.*`). New rules do
  not arrive until ticked.

Absent = `all`. Unknown mode = denied. The legacy per-rule `is_muted` is
migrated once with `FromMuted(catalog, muted)` (becomes `all` + `except`, so
whoever muted a rule keeps receiving new ones, as today) and then no longer read.

Helpers `Untick`/`Tick(choice, rule, catalog)` are validated against the live
catalog and return `(UserChoice, error)`; on error the choice is untouched:
`ErrEmptyCatalog`, `ErrInvalidRule` (invalid or not in the catalog),
`ErrInvalidMode`. Under `all` they edit `Except` (`Tick(Untick(all, x), x) ==
all`); under `custom` only the wildcard of the rule's own addon is expanded and
every other entry is kept; `Tick` adds nothing when an entry already covers the
rule. `Expand` is the read primitive. Never remove strings from `Rules` by hand.

## Branch

`Scope{TenantID, BranchID}`; `TenantID` is required (`ErrNoTenant`). With a
`BranchID` the store must also implement `BranchMembership`; non-members are
dropped. If it does not, the call fails closed (`ErrBranchUnsupported`).

## Fail-closed and the migration window

Any store error returns `(nil, err)` (wrapped with context, `errors.Is` works).
Only `Choices` may return `ErrNotProvisioned` (table/column missing), meant for
the migrate-to-deploy window: recipients then pass unchanged
(`Result.Unprovisioned`). From `Members` or `Capable` it is a plain error.
Recipients are de-duplicated (first position kept) before reaching the store.

## Audit

`Result.Dropped` lists `{User, Reason}`: `not_branch_member`, `no_capability`,
`not_chosen`, `invalid_choice`, grouped by stage in that order. `FilterMany`
returns a `Result` per rule with one `Choices`, one `Members` and one `Capable`
per distinct rule.

## Not included

Per-channel (push vs bell) selection: the owner asked for choice per addon. The
JSON shape is extensible (new optional fields), so channels can be added later
without a migration.
