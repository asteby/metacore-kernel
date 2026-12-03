# Contrato mínimo: instantánea autorizada de stock y holds

**Estado: implementado en el host de kernel del worktree aislado; no
desplegado ni conectado al checkout.** La variante cerrada de `data_query` no
crea permisos, migraciones ni reservas y no modifica el ciclo de vida del
carrito. Requiere un esquema que incluya la columna física propuesta.

## Por qué hace falta

`data_query` recibe una tabla lógica por llamada y consulta esa tabla; sus
extensiones son 1:1 declaradas, no relaciones 1:N arbitrarias. Consultar
`stock` y después `stock_holds` mediante dos llamadas no garantiza una
instantánea común. Un host antiguo ignora claves JSON desconocidas: añadir
`include` y recibir `success` no demuestra que se haya leído la otra tabla.

`db_query` puede ejecutar un SELECT con JOIN, pero usa nombres físicos y
`search_path`, no el `TableResolver` de `data_query`; exige capacidades sobre
relaciones calificadas y no inyecta automáticamente las mismas paredes de
organización, entidad, propietario y borrado. En OPS hay esquemas sombra y
tablas declarativas materializadas en `public`. Hardcodear esa topología o
suponer que los filtros del guest sustituyen las paredes del host no es un
contrato portable ni seguro. `/api/q` es otro transporte y tampoco promete
que sus partes compartan instantánea.

## Superficie

Se amplía el **mismo import** `data_query`, sin añadir una dependencia WASM que
impida instanciar guests en hosts antiguos. Se introduce una solicitud cerrada
para un único caso de uso, no SQL, JOIN ni columnas arbitrarias:

```json
{"snapshot_query":"commerce_stock_holds_v1","product_ids":["<uuid>"]}
```

`product_ids` contiene entre 1 y 100 UUID distintos. Rechazar tablas,
proyecciones, filtros, organización y opciones adicionales que no pertenezcan
al esquema del contrato. El host antiguo, al faltar `table`, responde error;
un consumidor nuevo además exige la marca exacta de la respuesta y falla
cerrado si no existe. La sonda `{"abi_probe":"commerce_stock_holds_v1"}`
devuelve `data.probe` con ese nombre y `data.limits`; anuncia soporte, no
concede acceso a datos ni sustituye la autorización de cada lectura.

Una respuesta exitosa tiene, conceptualmente:

```json
{
  "success":true,
  "data":{
    "contract":"commerce_stock_holds_v1",
    "observed_at":"2026-12-03T12:00:00Z",
    "stock":[], "holds":[], "warehouses":[]
  },
  "meta":{"snapshot_contract":"commerce_stock_holds_v1","complete":true}
}
```

La marca es parte de la respuesta del host, no un token de autorización ni
una prueba criptográfica. El guest solo puede fijar
`PhysicalSnapshotConsistent=true` si la respuesta tiene ambas marcas exactas,
`complete=true`, todas las secciones y un `observed_at` válido. Un error, campo
ausente o contrato desconocido bloquea el modo estricto; nunca cae a dos
consultas separadas con la opción de consistencia activada.

## Datos y límites

- `stock`: todas las celdas no borradas de los productos pedidos, con `id`,
  `product_id`, `variant_id`, `warehouse_id`, `quantity`, `reserved` y
  `outgoing_transit`. No se filtra a una variante elegida: el alcance de
  fondos comunes y la política legacy requieren conocer las otras celdas.
- `holds`: todos los holds `active` no borrados de esos productos, incluyendo
  los vencidos que aún figuren activos; proyectar `id`, `cart_id`,
  `checkout_session_id`, `product_id`, `variant_id`, `quantity`, `status`,
  `expires_at`, `created_at` y `physical_stock_cell_id`. La última columna
  exige la migración y el contrato de escritura protegido, que aún no existen.
  Los valores de cantidad deben viajar como decimal exacto, no `float64`.
- `warehouses`: `id` y `kind` de todos los almacenes referidos por las celdas.
  Un almacén ilegible o ausente, campo requerido ausente o proyección
  incompleta falla cerrado; no se asume que una celda sea vendible. Como en
  inventory, `kind` nulo o vacío representa almacén ordinario; `stock` y
  `quarantine` son los valores explícitos admitidos. Otro valor falla cerrado.
- Los campos constituyen una lista cerrada mínima, sujeta a autorización por
  cada recurso. No se publican nombres de cliente ni otros campos. Las
  cantidades deben recibirse como texto decimal exacto y validarse; timestamps
  como RFC3339. `observed_at` es tiempo de base de datos obtenido dentro de la
  misma transacción que establece la instantánea; para decidir si un hold está
  vivo se usa ese instante, no relojes distintos entre lecturas. Las cantidades
  deben ser representables exactamente en milésimas y no superar 2^60
  milésimas en valor absoluto; no se redondean.
- Límites: 4.000 celdas y 4.000 holds por respuesta, 100 productos,
  5 segundos y 8 MiB. Detectar `límite + 1` y devolver error
  `snapshot_too_large`, sin datos parciales ni `complete=true`. No paginar
  entre llamadas: cada página tendría otra instantánea. La sonda publica los
  límites, incluido el máximo de 4.000 almacenes.

## Garantías que debe cumplir el host

1. Validar toda la solicitud y comprobar explícitamente `db:read` para los
   recursos lógicos `stock`, `stock_holds` y `warehouses` antes de devolver
   cualquier resultado. Revisar el mapeo de las capacidades propias del
   addon a nombres lógicos: el wildcard `addon_storefront_cart.*` no equivale
   automáticamente a `db:read stock_holds` en la compuerta actual. Sin
   enforcer o en modo que solo registra denegaciones, la operación estricta
   debe negarse, salvo una autorización estricta equivalente del embedder.
2. Resolver **cada** tabla con el mismo `TableResolver` de `data_query` y
   aplicar en cada una organización del contexto y borrado lógico. No aceptar
   la organización del guest. Esta primera versión rechaza cualquier alcance
   activo de propietario, entidad restringida o contexto de entidad/sucursal,
   pues todavía no demuestra que no pueda ocultar holds; no trata una
   denegación como cero.
3. Ejecutar todas las lecturas sobre una sola instantánea PostgreSQL mediante
   una sentencia SELECT cerrada del host. Varias sentencias en una
   transacción `READ COMMITTED` no bastan. Si la invocación ya está en una
   transacción, preservar lectura de sus escrituras. Una sentencia única en
   `READ COMMITTED` puede satisfacerlo; si se usan varias sentencias, solo
   proceder cuando el aislamiento de la transacción exterior sea suficiente,
   pues un savepoint no lo eleva. En caso contrario devolver
   `snapshot_unavailable`, no abrir a escondidas otra transacción que pierda
   las escrituras no confirmadas. Dentro de una transacción exterior se usa un
   savepoint para que una fuente ausente no aborte la transacción del llamador.
4. Ante tabla/columna ausente, permisos insuficientes, error, timeout o respuesta
   demasiado grande, devolver error sin datos parciales. No aplicar
   `on_absent=empty` para estos recursos críticos. La lectura no da derecho a
   escribir ni bloquea celdas después de devolver la respuesta.

## Pruebas de aceptación mínimas

- Intercalar una creación física entre lecturas; el resultado solo puede ser
  completamente anterior o posterior, nunca contador antiguo y hold nuevo.
  Repetir con liberación, ampliación de vencimiento y holds físicos/lógicos.
- Con existencia 6 y reserva física 5, publicar 1 disponible y permitir que
  el carrito propietario reconozca sus 5; dos clientes por la última unidad
  deben pasar después por la guarda transaccional de escritura. La instantánea
  por sí sola no reserva ni impide que otro canal cambie el stock.
- Probar ausencia de cada capacidad, enforcer no estricto, organizaciones,
  propietario, sucursales, borrados, cuarentena, resolver hacia esquemas
  distintos, fallo de columna, límites y respuesta mayor a 8 MiB. Ningún error
  puede convertirse en una lista vacía de apariencia válida.
- Probar host anterior que ignora campos, sonda, marca ausente o falsa,
  transacción exterior `READ COMMITTED`, rollback y read-your-writes. Probar
  ruta real del carrito con PostgreSQL y su manifest instalado; una fixture del
  host de kernel aislada no equivale a esa prueba.

## Fuera de alcance

La lectura consistente no transfiere la reserva a `warehouse`, no maneja
cancelación, vencimiento, pago tardío ni la concurrencia con otros canales.
No habilitar la liberación ni el modo de checkout hasta implementar esos
contratos y sus pruebas de extremo a extremo.
