# Module Contract v3

`apiVersion: asteby.com/v3`

The Module Contract is the single declarative source of truth for any unit of
extensibility the metacore kernel installs: foundation addons, vertical
presets, themes and connector packs. v3 is the first revision designed end to
end around three principles that v2 only paid lip service to:

1. **Manifest is the contract, code is an implementation detail.** Every
   capability the kernel grants, every event the runtime routes, every
   schema the database materialises and every UI slot the host renders is
   declared in the manifest. The kernel never introspects the addon binary
   to discover behaviour; if it is not in the manifest, it does not exist.
2. **Inter-addon coupling happens through typed events and named slots, never
   through direct imports.** An addon expressing "I want to extend the sales
   order screen" declares a contribution against a published `slot_kind`,
   not a Go/TS import path. An addon reacting to another addon declares an
   `event:subscribe` capability against a published event name, not a
   function call. This is what lets two unrelated vendors ship addons that
   compose without coordinating releases.
3. **Tenant isolation is `shared` + Postgres RLS by default.** Most addons
   should live in the shared schema with a `rls_column` so the kernel can
   inject the org filter for free. Schema-per-tenant and database-per-tenant
   are escape hatches for regulated workloads and must be justified, not
   the default.

The authoritative grammar lives in
[`manifest-v3.schema.json`](./manifest-v3.schema.json) (JSON Schema Draft
2020-12). Anything not expressible in the schema is, by definition, not part
of the contract.

## Kinds

`metadata.kind` selects the top-level shape the kernel installs:

| kind            | what it is                                                  |
| --------------- | ----------------------------------------------------------- |
| `Addon`         | A foundation module that contributes models, events, slots, RBAC and code. |
| `Preset`        | A curated bundle of addons with default settings. Installs other addons in dependency order. |
| `Theme`         | A pure visual contribution (tokens, fonts, icon overrides). No code, no models. |
| `ConnectorPack` | A set of credentials + capability templates for third-party APIs (Stripe, Mercado Pago, …). |

A manifest of `kind: "Addon"` may not use `preset.*`. A manifest of
`kind: "Preset"` must declare `preset.addons[]` and may not declare its own
`models[]`, `contributions[].models[]` or `lifecycle.upgrade[]`. The schema
enforces these mutual exclusions; the kernel rejects mismatched bundles at
install time.

## Top-level layout

```jsonc
{
  "apiVersion": "asteby.com/v3",
  "kind":       "Addon",

  "metadata":        { "key": "...", "version": "...", ... },
  "compatibility":   { "requires": [ ... ] },
  "tenancy":         { "isolation": "shared", "rls_column": "organization_id" },
  "capabilities":    [ { "kind": "db:write", "target": "addon_inventory.*" } ],
  "models":          [ { "key": "Product", ... } ],
  "contributions":   { "navigation": [...], "slots": [...], "actions": [...] },
  "extension_points":{ "events": [...], "slot_kinds": [...], "model_extensions_accepted": [...] },
  "lifecycle":       { "install": "...", "upgrade": [...], "uninstall": "..." },
  "i18n":            { "default_locale": "es-MX", "bundles": [...] },
  "rbac":            { "roles": [...], "permissions": [...] },
  "settings":        [ { "key": "...", "type": "string", ... } ],
  "billing":         { "metered_events": [...] },
  "signature":       { "algorithm": "ed25519", "key_id": "...", "value": "...", "signed_at": "..." }
}
```

Every block is documented in the JSON schema with `description`, `examples`
and `required` arrays. Use a schema-aware editor (VS Code with the JSON
extension, `jsonschema` CLI, `ajv-cli`, etc.) for first-class authoring
support.

## Compatibility model

`compatibility.requires[]` replaces the v2 trio of `kernel`, `requires` and
implicit "must match the host version". Every entry is:

```json
{ "key": "kernel", "version": ">=3.0.0 <4.0.0", "optional": false, "reason": "..." }
```

`key: "kernel"` is reserved and identifies the host kernel itself. Any other
key references another addon by `metadata.key`. `version` is a semver range
parsed by Masterminds/semver. `optional: true` lets the addon enable extra
features when a peer is present without failing the install if it is not.

`compatibility.host_capabilities[]` (optional) names host features the addon
needs before it installs (e.g. `"ui.maps"`). Capabilities implied by what the
manifest declares — a declarative `view_type`, detail panels, frontend pages
and their shares — are added by the host automatically
(`manifest.RequiredHostCapabilities`), so they need not be listed.

## Inter-addon coupling

Two addons coordinate exclusively through `contributions` (the consumer side)
and `extension_points` (the publisher side):

- An addon publishing `extension_points.events[]` declares the event names
  other addons may subscribe to. Each entry has a `payload_schema` ref so
  consumers can validate at compile time.
- An addon publishing `extension_points.slot_kinds[]` declares the UI
  extension surfaces it owns. Consumers contribute via
  `contributions.slots[]` referencing a published `slot_kind`.
- An addon publishing `extension_points.model_extensions_accepted[]` opts
  into letting other addons attach columns to its models via
  `models[].extensions[]`.

The host kernel rejects subscriptions to undeclared events, contributions to
undeclared slot kinds and extensions of models that did not opt in.

## Contribution conditions

A contribution (`navigation` group/item, `actions[]`, `slots[]`,
`dashboard[]`, `routes[]`) may carry a `condition` block: an **org-level**
predicate the HOST resolves at serve time. It is not the same thing as
`visible_when` (a client-side, single-sibling *form* predicate the SDK
evaluates against the record being edited).

```json
"condition": { "addon_installed": "workshop" }
"condition": { "connector_connected": "factura_com" }
"condition": { "connector_connected": "factura_com", "field": "fiscal_uuid", "operator": "falsy" }
```

- `addon_installed` — a SOFT dependency on another addon: surface this only in
  orgs that installed it, without requiring it at install time.
- `connector_connected` — the contribution talks to a third party and is
  inoperable until that integration is **connected** for the org (credentials
  supplied, integration healthy). The key must name one of **this** manifest's
  own `connectors[]`; a foreign key can never become connected, so the
  validator rejects it. This is what stops a "Timbrar" / "Enviar por WhatsApp"
  / "Cobrar con tarjeta" button from looking operational on an org that never
  configured the PAC, the gateway or the device.
- `field`/`operator`/`value` — the record-level gate, evaluated per row by the
  client. It composes with the org-level predicates above.

### `unmet`: hide or disable

`unmet` selects what the host does when an org-level predicate fails:

| value | behaviour |
| --- | --- |
| `hide` | the contribution is not served at all |
| `disable` | the contribution is served but marked inert, carrying a machine-readable reason the SDK renders as a tooltip |

The default is **per predicate**, and it encodes a UX rule rather than a
technical one: an unmet `connector_connected` gate is *remediable* — the
operator can go connect it — so it defaults to `disable`, because a button
that silently vanishes teaches nothing while a disabled one names the fix. An
unmet `addon_installed` gate is not something the operator can act on from
that screen, so it defaults to `hide`.

A host that cannot resolve a predicate (an older host that does not know
`connector_connected`) treats it as **met**: an upgrade must never make every
button vanish. See `v3.Condition.SatisfiedBy` and `UnmetPolicy`.

## Organization-level fields: `visible_for`

A column (`models[].columns[]`) or a form section
(`models[].form_layout.sections[]`) may declare `visible_for`: it is relevant
only when the organization has **any** of the listed addons enabled **or any**
of the listed capabilities provided. Example: a catalog addon keeps the parcel
dimensions of a product in one section, useful only to organizations that ship.

```json
"columns": [
  { "name": "ships_alone", "type": "boolean", "default": false, "section": "shipping",
    "visible_when": { "field": "kind", "equals": "physical" } },
  { "name": "weight_kg", "type": "numeric", "section": "shipping" },
  { "name": "bin_location", "type": "text",
    "visible_for": { "addons": ["warehouse"] } }
],
"form_layout": {
  "mode": "sections",
  "sections": [
    { "key": "shipping", "title": "products.sections.shipping", "collapsed": true,
      "visible_for": { "addons": ["warehouse"], "capabilities": ["commerce.shipping.rates"] } }
  ]
}
```

A field is shown when its own `visible_for` **and** its section's `visible_for`
**and** its own `visible_when` **and** its section's `visible_when` all hold.
Each layer resolves a different part:

| layer | what it does |
| --- | --- |
| manifest | declares the predicate; keys are soft references, so an addon or capability this manifest does not declare is allowed |
| kernel | validates it and carries it to `manifest.ColumnDef` / `manifest.FormSectionDef` under the same key; it does **not** evaluate it nor add it to the served metadata. The DDL and write planes ignore it: the column always exists |
| host | resolves it per organization with `v3.VisibleFor.SatisfiedBy` and marks the served fields. If it cannot answer (no resolver, lookup error) the predicate counts as **met** |
| client (SDK) | never evaluates `visible_for`; it only honours the host's mark. It does evaluate `visible_when`, against the live form values |

Existing data is never hidden by it: a field that already holds a value stays
visible in an organization that does not meet the predicate.

The validator rejects `visible_for` when it is empty or has blank or repeated
keys; on a `not_null` column without `default` (unless `readonly`), and on a
section containing one, because hiding it would block the create form; in
`connectors[].form_layout` and `edge_devices[].form_layout`; on a section of a
`form_layout` with `mode: "steps"`; and on the columns or sections of a model
with `extends` and on `models[].extensions[].columns[]`, which already appear
only when their addon is enabled.

A kernel that predates this key rejects the whole manifest, so an addon that
uses it must raise its `kernel` floor in `compatibility.requires`.

## View profiles: `view_profiles`

An addon may ship **presentation templates**, one per kind of business, so an
organization opens short lists and short forms without configuring anything.
Each field of each model has one of three levels per surface:

| level | meaning |
| ----- | ------- |
| `main` | shown |
| `secondary` | one tap away ("more fields", the column chooser) |
| `off` | not offered to the organization, not even in the column chooser; only the configuration brings it back |

```jsonc
"view_profiles": {
  "standard": {                               // base: applies to every organization
    "label": "shop.view_profile.standard",    // i18n key or text
    "models": {
      "shop.Product": {                       // always "<addon_key>.<ModelKey>"
        "table": { "main": ["name", "sku", "price"], "rest": "secondary", "order": ["name", "sku", "price"] },
        "form":  { "main": ["name", "sku", "price"], "rest": "secondary" }
      }
    }
  },
  "online_store": {                           // on top of "standard", only for that kind of business
    "models": { "shop.Product": { "all": { "off": ["shelf", "relation:packs"] }, "form": { "main": ["published"] } } }
  }
}
```

**Keys.** The profile key matches `^[a-z][a-z0-9_]{1,39}$` and is open: a new
kind of business needs no kernel or host change. `standard` is the base and
`complete` ("everything, as without profiles") is reserved for the host. By
convention addons use `grocery`, `retail_pos`, `online_store`, `workshop` and
`messaging`, so one choice reaches every addon.

**Surfaces and blocks.** A model has the optional blocks `all`, `table`, `card`,
`form` and `detail`; a block has the optional keys `main`, `secondary`, `off`
(lists of fields), `order` (fields that go first) and `rest` (`main` by default,
or `secondary`: the level of the fields nobody names). Within one document a
surface uses the first block that names the field:

| surface | looks in |
| ------- | -------- |
| `table` | `table`, `all` |
| `card` | `card`, `table`, `all` |
| `form` | `form`, `all` |
| `detail` | `detail`, `form`, `all` |

**Field names.** A column of the model by its `name`; an embedded relation
(`embed: true`) as `relation:<name>`, which only counts in `form` and `detail`;
a relation summary by its `key`, which only counts in `table` and `card`. For a
model of another addon that this one extends (`models[].extends` or
`models[].extensions[]`), only the fields this manifest contributes, by their own
name and without `rest` or `order`.

**Who does what.**

| Layer | Role |
| ----- | ---- |
| manifest | ships the templates |
| kernel | validates them and resolves them in the pure package `viewprofile` (`Resolve`, `ValidateModels`); it does not serve them |
| preset | chooses one with `preset.defaults.view_profile` = `{ "profile": "...", "models": { ... } }`; `models` is optional and has the same shape. An overlay is applied as a merge patch (lists are replaced whole); an overlay that changes `profile` sets `models: null` to drop the adjustments of its base |
| host | picks the profile of each organization and applies, later wins: `standard` -> the chosen profile -> preset -> organization |
| client (SDK) | draws the levels it receives |

**Guarantees.** It is presentation only: it never deletes or clears data and
never grants access (permissions, `visibility` and `hidden` win); a `not_null`
column without `default` (unless `readonly`) is always `main` in the form; a
field that shows or feeds others (`visible_when`, `depends_on`) is at least as
visible as they are; a column with `card_role: "hidden"` enters the card only
when a `card` block names it. An unknown profile, model or field is ignored.

**Validation.** Always an error, in every mode:

| rule | when |
| ---- | ---- |
| `view_profiles.key` | malformed profile key, `complete`, or the block on a manifest that is not an `Addon` |
| `view_profiles.model` | neither a model of the addon nor one it extends |
| `view_profiles.field` | the field does not exist there; `id`, `organization_id` and `deleted_at` are never allowed |
| `view_profiles.duplicate` | the same field in two lists of a block, or twice in one |
| `view_profiles.standard_off` | `standard` uses `off` |
| `view_profiles.required` | a `not_null` column without `default` that the form shows is named `secondary` or `off` there, directly or through `all`. To turn it off elsewhere, also name it in `form.main` |
| `view_profiles.foreign_block` | `rest` or `order` on a model of another addon |
| `view_profiles.rest` | a value other than `main` or `secondary` |

A kernel that predates this key rejects the whole manifest, so the addon must
raise its kernel floor in `compatibility.requires`, and the marketplace must run
this kernel before the addon is published.

## Tenancy

```json
"tenancy": {
  "isolation":  "shared",
  "rls_column": "organization_id"
}
```

- `shared` (default): all tenants share the addon schema; every row carries
  `rls_column` and the kernel installs a Postgres RLS policy that filters
  by the current org. This is correct for ~95% of addons.
- `schema`: the kernel creates `addon_<key>_<orgshort>` per installation and
  drops it on uninstall.
- `database`: reserved; the kernel validates the value but currently fails
  the install with `tenancy_not_implemented`.

## Capabilities

The runtime enforces capabilities by injecting a scoped `AddonContext`. The
closed set of `kind`s is:

```
db:read         db:write         http:fetch
event:emit      event:subscribe  fs:read
secrets:read    cron:register    queue:produce
queue:consume   file-storage:write
time:wallclock  ctx:user         ctx:roles
ctx:org_config
```

`target` syntax depends on `kind` (a glob for db, a URL prefix for
http:fetch, an event name for event:*, a cron expression for cron:register,
etc.). The schema documents each.

## Lifecycle

```json
"lifecycle": {
  "install":   "Install",
  "uninstall": "Uninstall",
  "enable":    "Enable",
  "disable":   "Disable",
  "upgrade":   [
    { "from": ">=1.0.0 <1.3.0", "type": "wasm",     "function": "MigrateTo_1_3" },
    { "from": ">=1.3.0 <2.0.0", "type": "sql",      "function": "migrations/1_3_to_2_0.sql" }
  ]
}
```

Each `lifecycle.upgrade[]` entry describes a migration the installer runs
when upgrading an existing installation whose recorded version falls inside
`from`. `type: "wasm"` calls a function exported by the addon's wasm
backend; `type: "sql"` runs a goose-compatible SQL file from the bundle.

## Signature

```json
"signature": {
  "algorithm": "ed25519",
  "key_id":    "marketplace:asteby:2026Q1",
  "value":     "base64-ed25519-signature",
  "signed_at": "2026-05-21T15:04:05Z"
}
```

The kernel verifies the signature against the public key registered for
`key_id` before unpacking the bundle. Unsigned manifests are accepted only
in development mode (`KERNEL_ALLOW_UNSIGNED=1`).

## Migration policy

- Kernel **3.x** is **dual-read**: it accepts both v2 manifests (no
  `apiVersion`) and v3 manifests (`apiVersion: asteby.com/v3`). The
  installer transparently maps v2 fields into the v3 in-memory shape so
  downstream code only sees v3.
- Kernel **4.x** drops v2 support. Foundation addons must publish a v3
  manifest before the 4.x release train opens.

The full field-by-field mapping lives in
[`migration-v2-to-v3.md`](./migration-v2-to-v3.md).

## Examples

- [`examples/addon-example.json`](./examples/addon-example.json) — a
  foundation `Addon` (inventory) exercising models, capabilities,
  extension points, RBAC, billing and signature.
- [`examples/preset-example.json`](./examples/preset-example.json) — a
  vertical `Preset` bundling foundation addons with default settings.
- [`examples/addon-setup-example.json`](./examples/addon-setup-example.json) — an
  `Addon` (mailer) exercising `contributions.setup` / `health`, write-only and
  conditional settings, TCP listeners and port-scoped egress.
- [`examples/addon-ui-example.json`](./examples/addon-ui-example.json) — an
  `Addon` (shipping) exercising federated pages (`frontend.pages[]`),
  declarative views (`view_type` map/timeline/calendar/chart/split + `view`)
  and detail panels (`models[].detail.panels[]`).

## Additive revisions inside v3

v3 was frozen in kernel v0.13.0 and has since grown additively (all backwards
compatible — existing v3 manifests validate unchanged). The
[`manifest-v3.schema.json`](./manifest-v3.schema.json) in this folder tracks
the authoritative embedded schema; the table below summarises what each kernel
release added:

| Kernel | Field(s) added                                                                                          |
| ------ | ------------------------------------------------------------------------------------------------------- |
| v0.14.0 | `contributions.actions[]` modals: `Action.icon`, `Action.fields[]`, `Action.modal`, `Action.confirm`, `Action.confirm_message`; new `ActionField` / `FieldOption` / `FieldValidation`; top-level `frontend` block (federated UI). |
| v0.15.0 | `settings[].description`, `settings[].type: "number"`, `models[].columns[].comment`, handler `type: "compiled"`. |
| v0.16.0 | `ActionField.item_fields[]` — declarative repeatable line-items group (a `type: "array"` field whose cell columns are themselves `ActionField`s). |
| v0.17.0 | `kind: "Preset"` resolution + install (see [Kinds](#kinds)); `preset.addons[]` + `preset.defaults`. |
| v0.18.0 | wasm action triggers validate without a `backend` block (their handlers are the export surface). |
| v0.19.0 | `metadata.i18n` — marketplace catalog localizations keyed by locale (`{ "es": { name, description, features }, … }`). Distinct from the top-level `i18n` block (app string-bundle pointers); the flat `metadata.name`/`description`/`features` are the per-field fallback. |
| v0.20.0 | `metadata.countries[]` — ISO 3166-1 alpha-2 codes the addon targets (empty = global). The hub filters the catalog by the user's country. |
| v0.111.0 | `contributions.public_routes[]` — org-scoped, token-addressed public views of a record served by the host without a login (see [Public routes](#public-routes)). New `PublicRoute` type; `enabled_when` record predicates parsed by `v3.ParseRecordExpr`. |
| unreleased | `contributions.public_routes[].actions[]` — a public page can run declared one-click row actions (accept / reject a quote) as the org system actor, gated by `requires_state`, `enabled_when` and `expires_column`. New `PublicRouteAction` type; fields may be a static `select`, and `show_message` surfaces the handler's message on the result page. |
| unreleased | `models[].append_only` — the model is an append-only ledger: rows are created, never updated or deleted (REST and the wasm `data_mutate`/`data_batch` imports refuse with `append_only`). |
| unreleased | `data_query` `aggregate` (wasm ABI, no manifest change) — grouped `sum`/`count`/`min`/`max`/`avg` over an org-scoped logical table so a guest asks "how much is overdue" without paging rows (see `docs/wasm-abi.md` § 15.8). |
| v0.117.0 | Top-level `provides_options[]` — publish a model as a reusable option **catalog** any other addon consumes through `options_source` (see [Published option catalogs](#published-option-catalogs)). New `OptionCatalog` type. |
| next | Top-level `provides_capabilities[]` + handler `type: "capability"` — provider-neutral capability contracts (see [Capability contracts](#capability-contracts)). New `ProvidedCapability` type; `Handler.capability` / `Handler.input`; kernel package `capability`. |
| unreleased | `frontend.pages[]` (federated pages: key, path, expose, layout `shell`\|`immersive`, title, permission, requires, shares, budget_kb, breadcrumbs) + `frontend.sdk`; `NavItem.view_type` gains `map`\|`timeline`\|`calendar`\|`chart`\|`split` configured by `NavItem.view`; `models[].detail.panels[]`; `compatibility.host_capabilities`. UI host capabilities (`ui.pages`, `ui.embedded_pages`, `ui.views.*`, `ui.detail_panels`, `ui.maps`, `ui.charts`) are implied by use. See [`docs/ui-pages-and-views.md`](../../ui-pages-and-views.md). New `FrontendPage` / `PageBreadcrumb` / `NavView` / `MapView` / `MapPoint` / `MapLayer` / `MapRoute` / `TimelineView` / `TimelineSource` / `CalendarView` / `ChartView` / `SplitView` / `ModelDetail` / `DetailPanel` / `RelationPanel` / `StatsPanel` / `StatItem` types. |
| unreleased | `models[].option_display` + top-level `option_metrics[]` — declarative picker presentation (title, subtitle, image, trailing metrics with format and tone, badges) and computed values other addons contribute to it (see [Option display](#option-display)). New `OptionDisplay` / `OptionTrailing` / `OptionTone` / `OptionDisplayCondition` / `OptionBadge` / `OptionMetric` types. |
| next | Mail-platform wave 0 (one schema release, all optional): `contributions.setup[]` (guided resumable setup flows: `SetupFlow`/`SetupStep` kind `check\|form\|action\|records\|custom`, `depends_on`, `skip_when`, `poll`), `contributions.health` (`HealthProbe`), `settings[].visible_when` + `settings[].write_only` (also on `connectors[].credentials[]`), `runtime.native_service.ingress.kind: "tcp"` + `ingress.listeners[]` (public TCP ports, `proxy_protocol`), `network.egress` `*:<port>` for ports 25/110/143/465/587/993/995, capability kind `domain:manage`. See `docs/setup-flows.md`, `docs/org-domains.md`, `docs/rfcs/002-native-service-runtime.md`. Example: `examples/addon-setup-example.json`. |
| unreleased | `models[].columns[].visible_for` + `models[].form_layout.sections[].visible_for` — organization-level visibility by enabled addon or provided capability, resolved by the host (see [Organization-level fields](#organization-level-fields-visible_for)). New `VisibleFor` type. |
| unreleased | Top-level `view_profiles` — presentation templates per kind of business: which fields are shown, one tap away or off, per surface (see [View profiles](#view-profiles-view_profiles)). New `ViewProfile` / `ViewModel` / `ViewSurface` types; kernel package `viewprofile`; `preset.defaults.view_profile` merges as a patch. |

`metadata.i18n` and `metadata.countries` slot into the `metadata` block:

```jsonc
"metadata": {
  "key": "waybill", "version": "1.2.0", "name": "Carta Porte",
  "countries": ["MX"],
  "i18n": {
    "es": { "name": "Carta Porte", "description": "Complemento SAT" },
    "en": { "name": "Waybill",     "description": "SAT complement"  }
  }
}
```

## Public routes

`contributions.public_routes[]` lets an addon publish a **login-less, org-scoped
view of a single record** addressed by a per-record secret token: a shareable
quote, an order-tracking page, a customer statement, a waiting-room screen. The
host serves every entry at

```
GET /p/<orgRef>/<addon>/<key>/<token>[.pdf|.json]
```

(`<orgRef>` is omitted when the request arrives on the org's own custom domain.)
The lookup is always scoped to the resolved organization — a token never
resolves across tenants — and the host answers `404` for an unknown token,
`410` once `expires_column` is in the past and `404` when `enabled_when` does
not hold for the record.

```jsonc
"contributions": {
  "documents": [
    { "key": "quote", "model": "Quote", "template": "templates/quote.html", "paper": "A4" }
  ],
  "public_routes": [
    {
      "key": "quote_public",              // <key> path segment, unique in the addon
      "model": "Quote",                   // own model (or one this addon extends)
      "token_column": "public_token",     // text column holding the per-record secret
      "kind": "document",                 // document | json | html
      "document": "quote",                // documents[] key (required for kind document)
      "expires_column": "valid_until",    // optional date/timestamp → 410 once past
      "enabled_when": "status != 'draft'",// optional record predicate
      "label": "quotes.public.link"       // i18n key (or literal) for the UI affordance
    },
    {
      "key": "order_tracking",
      "model": "Order",
      "token_column": "tracking_token",
      "kind": "json",
      "columns": ["folio", "status", "eta"],   // allowlist — nothing else is serialised
      "relations": ["customer"]                // refs → {value,label}; children → rows
    }
  ]
}
```

| Field            | Rule                                                                                                   |
| ---------------- | ------------------------------------------------------------------------------------------------------ |
| `key`            | Required, snake_case, unique within the addon.                                                        |
| `model`          | Required. A model the addon owns, or one it extends (`models[].extensions[].target_model`).          |
| `token_column`   | Required. A `text` / `varchar(n)` column of `model`. The host generates and rotates it (32 random bytes, base64url) and compares it in constant time. |
| `kind`           | Required. `document` streams the PDF of `document`; `json` returns only `columns` (+ `relations`); `html` serves a minimal branded page with an optional PDF button. |
| `document`       | A `contributions.documents[]` key bound to the same model. Required for `document`; optional for `html` / `json`. |
| `columns`        | Allowlist for `json` / `html`. Required for `json`; for `html` may be empty only when `document` is set. The token column is never allowed. |
| `relations`      | Allowlist of `models[].relations[].name` or ref column stems (`customer` for `customer_id`).          |
| `expires_column` | Optional `date` / `timestamp` / `timestamptz` column; once in the past the host answers `410 Gone`.    |
| `enabled_when`   | Optional predicate: comparisons `<column> <op> <literal>` (`== != < <= > >= in not_in`) joined by `&&` / `\|\|`, parentheses allowed. Parsed at validation time by `v3.ParseRecordExpr`; evaluated by the host on every request. |
| `actions`        | Optional, `html` only. Row actions the token holder may run from the page without a login (see below). |

### Public actions

`actions[]` lets the holder of the link **act** on the record: accept or reject
a quote, approve a work order. Each entry is `{action, label?, confirm?,
style?}` and names a `contributions.actions[]` row action of the same model. The
host renders one button per entry on the `html` page and serves

```
POST /p/<orgRef>/<addon>/<key>/<token>/actions/<action>
```

which runs the addon's own handler as the organization's system actor (there is
no session). The action keeps its guards: it must declare `requires_state` (so a
link can never fire it outside its window), it must declare only free-text fields or `select` fields over a static
`options` list (the page renders a text input / dropdown per field, enforces
`required` and refuses a select value outside its options) and no steps/modal, and the route's `enabled_when` and
`expires_column` gate the POST exactly like the GET.

By default the result page carries generic copy ("answer recorded" / "no longer
possible") and never echoes handler output. An action entry with
`show_message: true` opts in to showing the handler's own message instead — the
confirmation on success and the reason of a business refusal (an invalid RFC, a
régimen that does not fit the uso) — so a form-style action (self-invoicing a
ticket) can tell the visitor what to fix. The addon vouches the text is safe for
anyone holding the link.

Column-level checks run for models the addon owns; for extended models they are
deferred to the host at serve time (their columns live in another manifest).


## Opt-in rules: `rules[].enabled_setting`

A `contributions.rules[]` guard (`then.kind: request_approval`) can be made
opt-in per organization. `enabled_setting` names a **boolean, org-scoped**
entry of the addon's own `settings[]`; the rule is evaluated only while that
setting is `true` for the acting org.

```json
"settings": [{"key": "enforce_price_floor", "type": "boolean"}],
"contributions": {"rules": [{
  "key": "price_floor", "model": "Product", "when": "price < cost",
  "enabled_setting": "enforce_price_floor",
  "then": {"kind": "request_approval", "message": "pricing.below_floor",
           "approval": {"roles": ["manager"]}}
}]}
```

Semantics: **off by default**. A false/missing setting, a host without a
`SettingResolver`, or a resolver error all skip the rule (fail closed toward
off; the failure is logged). Omitting the field keeps today's always-on
behaviour. Validation rejects an unknown key, a non-boolean or branch/market
scoped setting, a setting whose `default` is anything but `false`/absent
(opt-in rules are OFF by default), and use with `flag`/`notify` rules. The
referenced setting must be boolean, org-scoped and default to false or none.
The host resolver must return the EFFECTIVE value (the stored one, else the
manifest default, i.e. false; see `manifest.ResolveSetting(def, orgValues,
nil)`), never the raw stored value. Approving a parked request after the
setting was turned off still applies the approved write once. The host wires
`dynamic.Config.SettingResolver(ctx, orgID, addonKey, key)`; it runs at most
once per (addon, key) per write, so hosts should cache the org's settings.

## Capability contracts

A consumer that needs "send a WhatsApp message" should not care whether the org
runs WhatsApp through Link (a wasm connector) or through a local Baileys
sidecar (a native service). A **capability contract** is a dotted key with a
fixed input shape (kernel package `capability`, e.g.
`messaging.whatsapp.send` = `to` required; `message`, `media_url`,
`media_type`, `device_id` optional).

**Provider** — declares which of its own handlers implements the contract and
how to build that handler's payload from the contract input:

```jsonc
"provides_capabilities": [{
  "key": "messaging.whatsapp.send",
  "label": "connector_whatsapp.capability.send",
  "handler": { "type": "native", "operation": "whatsapp_message_send" },
  "input": { "device_id": "payload.device_id" }
}]
```

**Consumer** — requires the contract, mapping each contract field from the
acted-on row, the action form, or a constant:

```jsonc
"handler": {
  "type": "capability",
  "capability": "messaging.whatsapp.send",
  "input": { "to": "record.phone", "message": "payload.text" }
}
```

Mapping sources: `record.<column>`, `payload.<field>`, `const:<literal>`;
unmapped fields pass through from the payload under their own name. The host
resolves, per org, the enabled addon that provides the key (the org's default
provider when several are installed), rejects a dispatch that misses a
required contract field, and answers a typed "no provider installed" error
when none is. For a well-known contract the validator rejects mappings to
fields the contract does not have.

**Queries and markets.** A contract may be a *query* (it declares an output
schema and the consumer gets the provider's normalized output back) with
cardinality `one` (the selected provider) or `all` (parallel fan-out with a
per-provider deadline and partial results). A provider may restrict itself to
countries with `"countries": ["MX"]`. Resolution is
`(organization, market, capability) → addon`: a provider the org selected for
the market, else the org default among providers serving the market's
countries, else the only one. See `capability.Select` and
[`docs/capabilities-commerce.md`](../../capabilities-commerce.md) for the
commerce/fiscal contracts.

## Published option catalogs

`provides_options[]` is the **producer** half of the `options_source`
contract. The consumer half already existed: a column or an action field names
a provider key and the host materialises the localized `{value,label}` list at
metadata-serve time.

```jsonc
"columns": [
  { "name": "payment_method", "type": "text", "options_source": "payment_methods" }
]
```

What was missing was a way to *publish* such a list without a pull request
against the host: every provider was a Go function compiled into it. An addon
now declares one of its own models as a catalog:

```jsonc
"provides_options": [
  {
    "key":      "payment_methods",
    "model":    "POSPaymentMethod",
    "value":    "code",
    "label":    "name",
    "where":    { "is_active": true },
    "order_by": "sort_order",
    "extras":   ["is_cash", "sat_payment_form"]
  }
]
```

and any other installed addon consumes it by key. Neither side knows about the
other: the consumer never queries the producer's table and never learns its
schema.

**What the host guarantees.** The query is always scoped to the invoking org;
soft-deleted rows are skipped; the catalog is served only while the owning
addon is installed and **enabled** for that org, so a consumer's select is
empty — never wrong — when the producer is absent. The row count is capped and
the ordering is total (`order_by`, then `value`), so the list is deterministic.

**Expressive power is capped on purpose.** `where` is equality-only and there
is a single ascending order column — the same contract as the guest's own
`data_query` import (see [`docs/wasm-abi.md`](../../wasm-abi.md) §15.2). An
addon must not be able to publish a catalog it could not have read itself.

**`extras`.** Additional columns travel with each option under a nested
`extras` object:

```jsonc
{ "value": "cash", "label": "Efectivo",
  "extras": { "is_cash": true, "sat_payment_form": "01" } }
```

This is what lets a consumer act on the catalog without a second round-trip
into a table it does not own — a fiscal addon reads the SAT configuration of
the selected payment method straight off the option it was handed. `extras` is
nested rather than flattened so a column named `value` or `label` can never
shadow the two fields the SDK requires.

**Key collisions.** `key` is global across the installed set — that is the
point, a fiscal addon consumes `payment_methods` without naming the POS — so
two addons may declare the same one. Validation cannot catch it: it only ever
sees one manifest. The tie-break therefore lives in the host and is fixed:

1. a provider **compiled into the host** always wins over a declared catalog;
2. among declared catalogs, the **alphabetically first owning addon key** wins.

Deterministic and independent of install order. The host logs the shadowed
catalog so the conflict is discoverable rather than silent.

## Option display

`models[].option_display` declares how the model's rows read as **picker
options** everywhere: a form's `dynamic_select`, the document editor's product
cell, any addon screen built on the SDK `RecordPicker`. The options endpoint
resolves it server-side into each option's `display`, so the client only
paints.

```jsonc
"option_display": {
  "title": "name",                                  // column or "{a} · {b}" template
  "subtitle": ["sku", "Medida {size_code}"],         // parts joined " · ", empty parts dropped
  "image": "image",
  "trailing": [
    { "key": "price", "label": "Precio", "field": "unit_price", "format": "money" },
    { "key": "stock", "label": "Disp.", "metric": "stock_available", "format": "number",
      "when": { "field": "product_type", "op": "neq", "value": "service" },
      "tones": [
        { "when": { "op": "lte", "value": 0 }, "tone": "danger", "text": "Agotado", "dim": true },
        { "when": { "op": "lte", "ref_metric": "stock_min" }, "tone": "warning" },
        { "when": { "op": "gt", "value": 0 }, "tone": "success" }
      ] }
  ],
  "badges": [
    { "field": "product_type", "when": { "op": "eq", "value": "service" }, "text": "Servicio", "tone": "info" },
    { "field": "status", "values": { "accepted": { "text": "Aceptada", "tone": "success" } } }
  ]
}
```

- **format**: `money` (with `currency_field`, else the org currency) ·
  `number` · `integer` · `percent` · `date` · `relative_date` · `text`.
- **tones**: evaluated in order against the item's value; the first match sets
  `tone` (`success|warning|danger|info|neutral`), may replace the text
  (`"Agotado"`), dim the row (`dim`, still selectable) or block it (`block`,
  not selectable — a UI hint, not a write guard). A condition compares against
  a literal (`value`), a column (`ref`) or a contributed metric (`ref_metric`).
- **when** (trailing): shows the item only on rows where the condition holds
  (`field` = column tested) — no stock column on a service.
- **badges**: a column value mapped through `values`, or a fixed `text` gated
  by `when` (`when.field` tests another column).

### Contributed metrics: `option_metrics[]`

A value computed by **another addon** is contributed, not hardcoded in the
consumer. Inventory publishes the stock of a product:

```jsonc
"option_metrics": [{
  "key": "stock_available", "target": "products.Product",
  "model": "Stock", "foreign_key": "product_id",
  "aggregate": "sum", "column": "available",
  "scope": [
    { "context": "warehouse_id", "column": "warehouse_id" },
    { "context": "branch_id", "column": "warehouse_id",
      "through": { "model": "Warehouse", "column": "branch_id" } }
  ]
}]
```

The products addon's display references `"metric": "stock_available"` and knows
nothing about inventory's tables. Without inventory installed (or disabled for
the org) the item is simply absent; nothing breaks.

**Resolution.** One grouped `SELECT fk, AGG(col) … WHERE fk IN (<page ids>)
GROUP BY fk` per referenced metric for the whole page (never per option),
org-scoped, soft-delete aware, subject to the aggregated model's access policy;
`sum`/`count` read 0 for an option with no rows. `scope` narrows by the
request's context (`?ctx.warehouse_id=…`, or what the host injects such as the
session branch); an absent context key leaves that scope out, a value that
cannot match the column (bad uuid) omits the metric instead of widening it.
`where` is equality-only (`null` = `IS NULL`).

## Validating a manifest

```go
import "github.com/asteby/metacore-kernel/manifest/v3"

if err := v3.Validate(raw); err != nil {
    return fmt.Errorf("invalid manifest: %w", err)
}
```

`v3.Validate` runs the JSON schema check and a small set of cross-field
invariants the schema cannot express (e.g. `kind: "Preset"` forbids
`models`). It is the same validator the kernel installer calls.

## Dashboard block widgets and named blocks

`contributions.dashboard[]` accepts `kind: "block"`: the tile body is a
genui/v2 document, so a widget can show a map, a live list or a health strip
without a federated bundle or an aggregation `query`.

- A block widget has exactly **one origin**: `ui` (inline genui/v2, validated
  exactly like `contributions.pages[].ui`, `i18n: "keys"`, at most 64 KB) **or**
  `block` (a reference, below). It forbids `query` and `expose`; every other
  kind forbids `ui` and `block`.
- `refresh_s` (integer >= 10, any kind) is the backup poll interval in seconds.
- `params` (optional) declares what the widget supports of the dashboard global filter (period, comparison, branches): `period_override` (default `true`; `false` pins it to its own `query.range`), `compare` (`previous_period`|`same_period_last_year`), `branch_scope` (default `true`) and `currency` (`auto`|`by_row`). `compare.to` also accepts `same_period_last_year`. A widget without `params` behaves exactly as before. See [docs/dashboard-filter.md](../../dashboard-filter.md).

To avoid defining the same UI twice (a sidebar page and a dashboard tile),
declare it ONCE in `contributions.blocks[]` (`{key, title?, permission?, ui}`;
`key` snake_case and unique per addon, `ui` validated like a page body, 64 KB
cap) and reference it:

- from a widget: `"block": "<key>"` or `"<addon>.<key>"` (the addon must be in
  `compatibility.requires`);
- from a page body, a named block or a widget `ui`: a node
  `{"type": "ref", "ref": "<key>"}` placed where a block goes. It takes nothing
  but `type` and `ref`.

`ref` exists only in the manifest. `v3.ExpandBlockRefs(m, foreign)` returns the
manifest with every reference replaced: the node is spliced with the block's
top-level blocks, the block's `data` sources are merged into the document's
(same name, different definition = error), a block with `permission` is wrapped
in a `section` carrying it, and a widget gets the block as its `ui`. Nesting is
limited to 3 levels and cycles are errors. Validation expands first and then
validates the result with genui/v2, so the genui schema, the SDK and the browser
never see a `ref`. References to another addon are expanded only when the host
passes that addon's (already expanded) catalog as `foreign`; the validator
checks the addon is required and substitutes a placeholder. The host MUST
expand when it serves the catalog and pages. Expansion is idempotent.

## Native (compiled) modules and one core

An addon and a module compiled into the host binary declare their contributions
with the SAME manifest; only the handler's packaging differs. A handler is
`{type: "wasm"|"compiled", function: "X"}`; both project to the same trigger.
The host registers the Go exports of a compiled module with
`wasm.Host.LoadNative(addonKey, map[string]NativeFunc)` and the export is
dispatched through the same `Host.Invoke*` seam, with the same tenant scope,
capability policy and write guards, because `NativeCall` calls the same
`execute*` functions the wasm imports call.

`runtime/compiled.Dispatcher` is the single executor every tier reuses, so the
host wires it once:

| Tier | `do` / handler | Adapter |
|---|---|---|
| actions, `on_transition compiled:<fn>` | `handler`, `do` | `Dispatcher.Actions(owner)` as `dynamic.ActionDispatcher` for `wasm` and `compiled` |
| schedules, inbound webhooks | `do: compiled:<fn>` | `Dispatcher.Schedule(addonOf)` (`schedule.Dispatcher`, `webhookin.ResultDispatcher`) |
| `contributions.api` routes | `do: compiled:<fn>` | `Dispatcher.APIRoute()` |
| lifecycle and CRUD hooks | `HookTarget{type: compiled}` | `Dispatcher.Hook()` registered under `lifecycle.HookTargetCompiled` |
| Tier-3 formulas | `handler: compiled:<fn>` | `Dispatcher.Formula(owner, orgOf)` |
| backfills | `do: compiled:<fn>` | `Dispatcher.Call(...)` |

The executor fails closed: no invoker, addon not installed for the org (the
`Resolver` says so), malformed symbol, unknown export or non-JSON output are
errors, never a false OK. `{success:false}` is a decline: carried by actions,
vetoing for `before_*`/lifecycle hooks, an error for schedules and webhooks.
Because `Actions` is an ordinary `dynamic.ActionDispatcher`, `Service.ExecAction`
applies idempotency, approvals, supervisor policy, mandatory reason and
`requires_state` to compiled handlers exactly as to any other trigger. A host
with its own legacy action path must delegate to `ExecAction` to get them.

A pure compiled module derives no wasm `backend`; if the manifest also declares
wasm handlers, the compiled symbols join `backend.exports`.

## Column write permission

`columns[].write_permission` (dotted permission key, like `read_permission`)
restricts who may CHANGE a column through the generic create/update. A caller
without it gets 403 `column_write_denied` for a changed value; an unchanged
echo (an edit form re-posting every field) is dropped. Reads are unaffected,
declared actions write through their own path, `protected` and `generated`
columns cannot carry it. `dynamic.Service.ColumnWriteMask` lists the columns a
caller cannot change so the host can serve them read-only. It is enforced in the
field-validation pass, so it needs `Config.ValidationSchemaResolver` (as
`protected` does) and uses the same permission decision as `read_permission`
(`Config.ColumnReadChecker` or `Permissions`).

## Row conditions as data

One declarative per-row predicate (`RowCondition`) gates actions, printable
documents and the generic CRUD of a model. Leaf: `{field, operator, value}`;
group: `{operator: "all"|"any", conditions: [...]}` (nestable, an empty list
passes). Operators (the SDK `ActionCondition` vocabulary): `eq` `neq` `in`
`not_in` `gt` `gte` `lt` `lte` `truthy` `falsy`, plus `all` / `any`. `gt`..`lte`
compare numerically (a non-numeric side never matches); `truthy`/`falsy` take no
`value`. Legacy aliases (`equals`, `==`, `!=`, `notin`, `present`, `set`,
`blank`, `empty`) still evaluate.

```json
{ "key": "collect", "target_model": "Customer",
  "handler": { "type": "compiled", "function": "Collect" },
  "condition": { "operator": "all", "conditions": [
    { "field": "debt", "operator": "gt", "value": 0 },
    { "field": "id",   "operator": "neq", "value": "00000000-0000-0000-0000-000000000001" } ] } }
```

```json
"row_conditions": {
  "update": { "field": "id", "operator": "neq", "value": "...", "error_key": "customers.default_locked" },
  "delete": { "field": "debt", "operator": "lte", "value": 0 } }
```

The server enforces both against the PERSISTED row (never the request body), so
a hidden button is not the only gate: `Service.ExecAction` refuses with 409
`action_condition_not_met`; `Service.Update`/`Delete` refuse with 409
`row_condition_failed` (plus `message_key` when `error_key` is set). Hosts wire
`Config.RowConditionResolver` from `ModelDefinition.RowConditions` (actions need
nothing: `ActionDef.Condition.RowMatches`). A system caller is not gated; create
has no persisted row and is not gated; `row_conditions` cannot be combined with
`append_only`. `Condition.Row()`, `RecordFieldCondition.Row()` and
`RowCondition.Eval` are the shared evaluators; a host's legacy path calls them
instead of re-implementing the operators.
