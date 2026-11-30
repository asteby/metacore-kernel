# Relation summary column

A `models[].relations[].summary` declares a VIRTUAL list column of the owner that summarizes the rows of a `one_to_many` relation: the products of an order, the lines of a quote, the items of a transfer. It stores nothing (no DDL, no migration). It is the display sibling of `rollups` (which fold the children into a number on a physical column).

```json
{ "name": "items", "kind": "one_to_many", "through": "SalesOrderItem", "foreign_key": "sales_order_id",
  "summary": { "key": "products", "label": "customers.field.products",
               "template": "{quantity} x {product_name}", "limit": 3, "order_by": "product_name" } }
```

| field | meaning |
|---|---|
| `key` | name of the virtual column (lower_snake_case; must not collide with a column or another summary) |
| `template` | text with `{column}` placeholders over child columns; braces cannot be literals |
| `limit` | visible rows per parent; default 3, hard ceiling 10 |
| `order_by`, `order` | child column and `asc`/`desc`; the id breaks ties |
| `separator` | joins items in the plain-text form (default `, `) |
| `read_permission` | permission to see the column (same gate as a column's) |
| `card_role` | role in the mobile record card |

## What the list serves

Under `key`, each row carries `{ "items": ["2 x Whey", ...], "total": 5, "more": 2, "text": "2 x Whey, 1 x Creatina, ..." }`. A parent without children gets `items: []`. The metadata serves a read-only, non-sortable column of `type`/`cellStyle` `relation_summary`.

## Cost and safety

- One query per summary per page (per chunk of 500 parents), never one per row: a window query (`ROW_NUMBER`/`COUNT OVER (PARTITION BY fk)`) inside a subquery returns at most `limit` rows per parent and the total in the same scan. `?fields=` that drops the key skips the query.
- The children are read as the caller would list the child model: list permission, organization / branch / data owner scope (`Service.scopeRead`), soft delete, the relation's static `scope`, and the child's column read permissions (a placeholder or `order_by` over a column the caller cannot read yields no summary).
- Fail closed: child model missing, no access, unknown or unreadable column, unsafe identifier or a query error omit the key from every row of the page (logged); the list itself is served.

## Authorization when the host enforces permissions

Under `Config.PermissionsEnforcedByHost` (no `Permissions` service; Ops) the kernel cannot tell whether the caller may read the child model, so the summary is **not served unless the host wires `Config.RelatedReadAuthorizer(ctx, user, model) error`** (nil = the caller could list that model). A child column that declares `read_permission` additionally needs `Config.ColumnReadChecker`; without it the summary fails closed. With a `Permissions` service the kernel's own check applies and the hook, if set, can only narrow it. The summary's OWN `read_permission` is evaluated with the same checker and does not depend on the column being present in the served metadata; under host authorization it also needs `ColumnReadChecker` (without it the summary is not served). A summary whose key is also a physical column of the parent is skipped (the column wins). A panic or a non-denial error of the hook counts as a denial and is logged once. The export does not run the summary query. Omissions caused by a denied caller are silent; a misconfiguration (unknown column, missing child model, no hook) is logged once per model and key.

## Template details

- `{column}` renders the value as text: numerics without locale and without trailing zeros (`2.5000` -> `2.5`), dates in UTC (`YYYY-MM-DD`), json/arrays render empty. Each item is cut to 120 characters.
- NULL / empty values: `{column|fallback}` renders the literal fallback (up to 20 characters, no braces) instead of nothing. A child that still renders empty is neither an item nor counted in `more` (`more` = children beyond what was read).
- `limit` bounds the rows RETURNED, but the window query still reads every child of the parents on the page: for relations of very high cardinality (thousands of children per parent) prefer a rollup or a narrower relation `scope`. The foreign key of the child should be indexed (the validator warns `[relation_summary_fk_unindexed]`).
- Only the list carries the summary: `Get`, `Create` and `Update` responses do not. The key cannot be sorted, filtered, searched or aggregated (it is virtual): a filter over it is refused as an unknown column.

## Host wiring (own metadata / own list routes)

Hosts that compile manifest relations into `modelbase.RelationDef` must copy `Summary` (type `modelbase.RelationSummary`, same JSON keys).

- Metadata: if the host builds the table columns itself, append `metadata.SummaryColumns(relations)` with `metadata.AppendSummaryColumns`; `TableMetadata.Relations` must carry the relation with its `Summary`.
- List: `dynamic.Service.List` fills the column. A host list route that does not go through `List` calls `Service.FillRelationSummaries(ctx, model, user, fields, rows)` after building the rows (same authorization and fail-closed rules; the caller must already have authorized the list of the parent).
