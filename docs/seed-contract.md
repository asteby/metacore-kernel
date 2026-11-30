# Contrato de semillas (`models[].seed`)

Una semilla declara datos por defecto de un modelo. El kernel define la forma
(`manifest.SeedDef` / `v3.Seed`, schema `Seed`) y la valida; **la ejecuta el
host** (Ops: `AddonService.SeedForOrg`, en install, upgrade y resync). Este
documento es el contrato que todo ejecutor debe respetar.

```json
"seed": { "key": "code", "only_if_empty": true,
          "rows": [ { "name": "Sucursal Principal", "code": "main", "is_active": true } ] }
```

| Campo | Tipo | Defecto | Significado |
|---|---|---|---|
| `key` | string | requerido | Columna declarada del modelo; clave natural de idempotencia. |
| `rows` | object[] | requerido | Filas por defecto (columna -> valor). |
| `only_if_empty` | boolean | `false` | Sembrar el modelo solo si la organizacion no tiene NINGUNA fila (viva o borrada logicamente). |

Validacion: el schema es `additionalProperties: false` y tipa `only_if_empty`
como booleano; un valor no booleano (p. ej. `"yes"`) rechaza el manifest
(`manifest/from_v3_seed_test.go`). `key` debe ser una columna declarada
(`validateSeed` y el validador v3).

## Cuando se siembra

La siembra corre en cada install, upgrade y resync, por organizacion, y es
idempotente. No es "solo el primer install": lo que garantiza la unicidad y la
no resurreccion son las reglas siguientes, no el momento de ejecucion.

1. **Idempotencia por clave.** Una fila de `rows` se inserta solo si la
   organizacion no tiene ya ninguna fila con ese valor de `key`.
2. **Una fila borrada NO se resucita.** La busqueda por clave cuenta tambien las
   filas con borrado logico (`deleted_at`). Si el usuario elimino una fila
   sembrada, un upgrade o resync no la vuelve a crear. (Antes del arreglo la
   busqueda ignoraba las borradas y cada upgrade reinsertaba la fila: en Gods
   Nutrition la "Sucursal Principal" (`main`) reaparecio tres veces.)
3. **`only_if_empty: true`.** El modelo se siembra solo si la organizacion no
   tiene ninguna fila en la tabla, activa o borrada. Se evalua UNA vez por
   ejecucion, antes de insertar: una semilla de varias filas se siembra completa
   o no se siembra. Una organizacion cuyas unicas filas estan borradas cuenta
   como NO vacia. Si la sonda falla, el modelo se omite (falla cerrado).
   Es para datos "de arranque" que una organizacion que ya tiene los suyos nunca
   debe recibir (p. ej. la sucursal principal en una organizacion con sucursales).
4. **Semillas nuevas de una version posterior** (una clave que antes no estaba
   en `rows`) se siembran una sola vez, salvo que `only_if_empty` lo impida.
5. **Desinstalar y reinstalar.** El host no borra los datos del addon al
   desinstalar (Ops: solo retira el registro de instalacion), asi que las filas,
   vivas o borradas, siguen en la tabla y la reinstalacion no recrea ni duplica
   nada. No hay re-siembra automatica: volver a sembrar exige restaurar o crear
   la fila de forma explicita. El kernel no resucita nada por su cuenta.
6. **Clave igual a la de una fila borrada antigua.** Una clave que coincide con
   la de una fila borrada logicamente (aunque sea de hace meses) NO se siembra.
   Restaurarla o recrearla es una accion explicita de la organizacion.
7. **Fila viva editada.** Si el usuario cambia el valor de `key` de una fila
   sembrada (la renombra), la clave original ya no existe y una semilla sin
   `only_if_empty` la volveria a crear. Para datos de arranque que el usuario
   suele renombrar, declarar `only_if_empty: true`.

## Cuando NO usar `only_if_empty`

- **Tablas compartidas por varios addons.** `region_mx` y `region_us` escriben
  en las mismas tablas `region_*`: con `only_if_empty` el segundo pais nunca se
  sembraria porque la tabla ya tendria filas del primero. En tablas compartidas
  usa solo la regla de clave (sin el flag).
- **Catalogos de referencia** a los que quieres que lleguen claves nuevas en
  versiones posteriores: el flag bloquearia esas claves nuevas.

## Compatibilidad e instalaciones existentes

- **Sin migracion ni DDL.** Ninguna tabla nueva, ningun registro de semillas
  aplicadas: el estado es la propia tabla del modelo.
- Sin `only_if_empty` el unico cambio es la regla 2 (las borradas dejan de
  reinsertarse). Una organizacion con varias filas `main` heredadas (como Gods:
  dos borradas y una viva) no pierde ni duplica nada: la siembra ve la clave,
  la cuenta como existente y no toca las filas. Limpiar las duplicadas es una
  decision de la organizacion (no se hace automaticamente).
- **Hub y kernel anterior.** El schema es `additionalProperties: false`: un
  manifest con `only_if_empty` ante un kernel que no lo conoce lo rechaza el hub
  (400 al publicar) o el instalador. Todo addon que lo declare debe incluir
  `compatibility.requires: [{ "key": "metacore-kernel", "version": ">=<version que lo publica>" }]`
  (el hub no ofrece la version a un host viejo y `manifest.CheckRuntime` la
  rechaza limpio) y publicarse solo despues de liberar el kernel y subir Ops y el hub.
- **Host que no lo lee.** Un host cuyo kernel descarta el campo al convertir el
  manifest (Ops con un kernel anterior) siembra como si no estuviera: la regla de
  no resucitar es independiente y ya aplica.

## Auditoria de addons con `seed` (repo addons, 2026-11-30)

Con la regla 2 ninguna fila borrada reaparece. La columna "accion" indica si
ademas conviene `only_if_empty`.

| Addon | Modelo | Filas | Reaparicion antes del arreglo | Accion |
|---|---|---|---|---|
| locations | Branch (`code`) | 1 (`main`) | Sucursal Principal en cada upgrade; crea una 3a en orgs con sucursales | `only_if_empty: true` (hecho en PR de addons) |
| expenses | ExpenseCategory (`code`) | 6 | Categorias borradas reaparecen | Regla 2 basta |
| pos | POSPaymentMethod (`code`) | 4 | cash/card/transfer/wallet reaparecen | Regla 2 basta; evaluar `only_if_empty` si renombran codigos |
| region_mx / region_us | RegionSettings, Subdivision, AddressField, PostalZone, TaxRule, FiscalCatalog, PaymentMethod, IdentityDocument (`key`) | 1 a 59 por modelo | Catalogos por pais; desactivar/borrar reaparecia | Regla 2 basta (catalogos de referencia: queremos que lleguen claves nuevas) |
| storefront_content | ContentPage (`handle`), ContentMenu (`handle`), SectionType (`type`) | 5 / 2 / 7 | Paginas legales y menus que la tienda borro o reemplazo | Regla 2 basta; menus: evaluar `only_if_empty` |
| workshop | WorkOrderChecklistTemplate (`item_name`), ServiceBay (`code`), LaborItem (`code`) | 7 / 3 / 5 | Plantillas, bahias y mano de obra de ejemplo reaparecen | Recomendado `only_if_empty: true` (son datos de arranque que se renombran) |

## Pruebas

Ops: `backend/services/addon_seed_resurrect_test.go` (SQLite) y
`addon_seed_resurrect_pg_test.go` (Postgres real, incluye el escenario Gods:
`us`, `mx` y una `main` borrada; upgrade de locations no crea ninguna).
Kernel: `manifest/from_v3_seed_test.go`.
