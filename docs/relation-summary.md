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

## Host wiring

Hosts that compile manifest relations into `modelbase.RelationDef` must copy `Summary` (type `modelbase.RelationSummary`, same JSON keys). The metadata service then serves the column and `dynamic.Service.List` fills it. Hosts that do not copy it simply have no summary column.
