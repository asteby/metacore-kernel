# Moneda de la fila

Un importe solo significa algo junto a su moneda. El kernel resuelve, por modelo, la columna de texto que
trae la moneda ISO de cada fila y la sirve en la metadata; el cliente solo la lee.

## Resolucion (un solo primitivo)

`manifest/v3.ResolveRowCurrency` (el runtime la usa como `dynamic.ModelCurrencyField`), por orden:

1. `models[].currency_field` declarado (debe ser columna de texto declarada; si no lo es, el validador falla y
   la resolucion queda vacia: NO cae en la convencion);
2. una columna de texto con `display: currency_code` (nombre libre);
3. la primera columna de texto llamada `currency_code`, `currency` o `moneda`;
4. ninguna.

Una columna de dinero con su propio `style_config.currency_field` o una moneda fija (`style_config.currency`) las
conserva. La lista de nombres vive solo en `manifest/v3` (`RowCurrencyConventions`); validadores, hosts y SDK
no deben tener la suya.

## Que se sirve

- `ColumnDef.StyleConfig["currency_field"]` en cada columna de dinero (display `currency`/`money`, o nombre
  `price|amount|total|cost|subtotal|balance|paid` y sufijos `_price|_amount|_total|...` sobre tipo numerico,
  tolerando `numeric(18,2)`).
- `GET /data/:model/aggregate`: `meta.by_currency` por columna, una linea por moneda, nunca una suma mezclada.
- Exportacion: si se pide un subconjunto con un importe, se agrega su columna de moneda.

## Validador (solo avisos)

- `[currency_field_unresolved]`: hay dinero y una columna que parece su moneda (`base_currency`...) que no se
  resuelve. Declara `currency_field`.
- `[money_without_currency]`: modelo de sucursal con dinero y sin columna de moneda.

## Red de escala

`dynamic/row_currency_scale_test.go` recorre manifests reales (fixtures y, con `METACORE_ADDONS_DIR`, el repo de
addons): toda columna de dinero resuelve su moneda o su modelo esta en
`dynamic/testdata/row_currency/exceptions.json` con un motivo. No hay conversion de monedas en ningun punto.
