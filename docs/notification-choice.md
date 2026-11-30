# Notification choice (per user, ceiling from permissions)

Opt-in contract in `notifications/choice.go`. The host plugs a `ChoiceStore`
and calls `notifications.Filter` (or `FilterDetailed` for audit reasons) where
it resolves recipients; nil store = behaviour unchanged.

    effective = capability held (roles/permissions) ∩ user choice ∩ branch member

- Rule id: `<addon>.<key>` (key = last segment); `<addon>.*` covers the addon.
  The catalog is read live by the host from installed manifests; never stored.
- Ceiling: every rule is the capability `notifications.<addon>.<key>`
  (`Capability(rule)`). The host resolves it in ONE batch call
  (`ChoiceStore.Capable`), as the union of all roles (RBAC plus the legacy
  `users.role`). Recommended default: grant it only to whoever can read the
  model the rule is `on`. Unknown user = no capability = denied.
- Choice: `UserChoice{Mode: all|custom, Rules}`; absent = all. `all` includes
  new rules; `custom` does not until ticked. Unknown mode = denied.
- Single source of truth: `Choices`. The legacy per-rule `is_muted` is migrated
  once with `FromMuted(catalog, muted)` and then no longer read.
- Wildcards: never remove a rule from `Rules` by hand; use
  `Untick(choice, rule, catalog)` (expands `shop.*`/`all` against the live
  catalog) and `Tick`. `Expand` is the primitive.
- Branch: `Scope{TenantID, BranchID}`. With a BranchID the store must also
  implement `BranchMembership`; non-members are dropped. If it does not, the
  call fails closed (`ErrBranchUnsupported`).
- Fail-closed: any store error returns `(nil, err)`. Only `Choices` may return
  `ErrNotProvisioned` (table/column missing), meant for the migrate-to-deploy
  window; recipients then pass unchanged (`Result.Unprovisioned`).
- Audit: `Result.Dropped` lists `{User, Reason}` with `ReasonNotMember`,
  `ReasonNoCapability`, `ReasonNotChosen`, `ReasonInvalidChoice`.
