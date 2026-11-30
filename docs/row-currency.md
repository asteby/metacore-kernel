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

## Excluir una columna o un modelo

Cuando los importes estan en la moneda base/del alcance aunque el modelo tenga una columna que parece de moneda
(p. ej. costes en moneda base junto a la moneda del documento):

- `models[].row_currency: false`: el modelo entero no usa moneda por fila.
- `display_config.currency_field: "@scope"` en una columna: solo esa columna.

El kernel sirve `styleConfig.currency_field: "@scope"` (`dynamic.RowCurrencyScope`): el cliente NO mira la fila
(tampoco la convencion `currency`/`currency_code`/`moneda`) y usa la moneda del alcance. El pie de totales no
agrupa esas columnas por moneda y el validador no avisa de ellas.

## Precision

Una columna de dinero `numeric(p,s)` con `s > 2` se sirve con `styleConfig.decimals = s` (salvo que declare
sus propios `decimals`), para que costes de 4 decimales no se redondeen a centavos.
