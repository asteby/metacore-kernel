# Dueño de datos (`data_owner_id`)

Una sola dimensión de datos, aplicada por el kernel a todo modelo de todo addon sin que el addon la declare.
`organization_id` sigue siendo la frontera dura; dentro de ella cada fila tiene UN dueño: en modo Individual la sucursal,
en modo Compartido (`addon_sharing`) el espacio compartido del addon. El kernel no sabe qué es una sucursal ni un espacio:
el **host** resuelve el alcance (como `EntityScope`, ver `entity-scope.md`) y lo lleva en el contexto.

Es **opt-in del host**: habilitarlo es el único camino a cambios de comportamiento o de esquema.

## Contrato

```go
ctx = dynamic.WithOwnerScope(ctx, dynamic.OwnerScope{
    Mode:     dynamic.OwnerModeTenant, // legacy (o vacío) = no-op total
    Write:    branchOwnerID,           // dueño con el que se estampan las altas
    Read:     []uuid.UUID{branchOwnerID, sharedSpaceID}, // conjunto cerrado de dueños visibles
    Revision: rev,                     // se transporta, el kernel no la interpreta
})
```

| Opción del host | Efecto |
| --- | --- |
| `Config.EnableOwnerScope` | `dynamic.New` compone `OwnerScoper` sobre el scoper del host; `Create` estampa; `Update` blinda. |
| `Config.RequireOwner` | Una llamada **sin** alcance no ve (`1 = 0`) ni escribe (`ErrOwnerScopeRequired`) filas con dueño. `Mode: legacy` explícito sigue siendo no-op. |
| `DDLOptions.DataOwnerColumn`, `TableOptions.DataOwnerColumn`, `AuditOptions.DataOwnerColumn`, `Installer.DataOwnerColumn` | Añaden la columna gestionada `data_owner_id uuid NULL` + índice `(organization_id, data_owner_id)`. |
| `StructOptions.DataOwnerField` | El struct de runtime lleva `DataOwnerID`; sin el campo el motor no trata el modelo como «con dueño». |

La decisión del host es una (`EnableOwnerScope`); el esquema y el struct la materializan. Para que ninguna combinación falle abierta, lectura y
escritura deciden «¿este modelo tiene dueño?» con la MISMA fuente, la columna viva de la tabla:

| Columna viva | Campo en el struct | Lectura | Escritura (Create/Update) |
| --- | --- | --- | --- |
| sí | sí | filtra | estampa y vigila (modo tenant) |
| no | sí o no | sin filtro | sin dueño; el INSERT omite el campo (no hay `42703`) |
| sí | no | filtra | modo tenant: FALLA CERRADO (`ErrOwnerScopeRequired`, pide `StructOptions.DataOwnerField`); legacy: sin cambios |

Con `EnableOwnerScope` apagado el nombre `data_owner_id` no es del kernel (un addon puede declarar su propia columna) y no se toca nada.

## Reglas

- `Mode: legacy` o sin alcance (y sin `RequireOwner`): comportamiento actual intacto, sin consultar el esquema.
- `Mode: tenant`: `data_owner_id IN (Read)`; `Read` vacío = `1 = 0` (falla cerrado); una fila con dueño NULL no se ve (el
  relleno al inscribir la organización es del host); un dueño ajeno responde igual que un ID inexistente.
- La columna se busca en el esquema de la tabla; ante la duda (tabla sin resolver, alias, tipo distinto de `uuid`, esquema
  ilegible) la consulta falla en vez de correr sin filtro. Una tabla sin la columna no tiene dueño que filtrar.
- `data_owner_id` es columna gestionada: con `EnableOwnerScope` y el campo en el struct, el kernel la saca SIEMPRE del cuerpo del cliente
  (también en legacy, sin alcance y antes de la copia que se repite tras una aprobación), de modo que un valor forjado nunca llega al
  INSERT/UPDATE. En modo tenant, además, se rechaza.
- `Create` estampa `Write` y rechaza un `data_owner_id` enviado por el cliente (`ErrOwnerImmutable`, 422). Los hijos inline
  heredan el dueño del padre (en el alta, el del padre recién estampado; en la edición, el del padre guardado).
- `Update` / `UpdateGuarded` rechazan cambiar el dueño; reenviar el mismo valor se descarta en silencio.
- Clase del modelo (`Model.scope`): `tenant` por omisión (y `merchant` como alias heredado) lleva dueño; `group` queda fuera;
  `market` / `shared` son legado inerte (la validación avisa con `[scope_legacy]`). La decisión sale de
  `ModelDefinition.OwnerManaged()`, un solo punto para el kernel y los hosts.
- La columna es solo catálogo en PostgreSQL 11+; en una tabla ya poblada el índice se crea `CONCURRENTLY` si no hay
  transacción abierta (`EnsureAuditColumnsWith`). Un `CREATE INDEX CONCURRENTLY` fallido deja un índice inválido que
  `IF NOT EXISTS` no reemplaza: bórrelo y reaplique.
- Lectura = conjunto de escritura/borrado: una sucursal que *lee* un espacio compartido (`Read`) también puede editar y borrar sus
  filas; los hijos inline heredan el dueño del padre (que puede ser ese espacio), no `Write`. Es deliberado en este PR; un conjunto
  `Writable` aparte es el punto de extensión del siguiente. La herencia se consume en el alta del hijo y no llega a sus hooks.
- Lecturas sin usuario: sin `RequireTenantScope`, `scopeRead` llama igual a `Scoper.ScopeQuery` (con usuario nulo) y `OwnerScoper` aplica
  `RequireOwner` (1 = 0 en tablas con dueño); con `RequireTenantScope`, un modelo con `organization_id` sin usuario devuelve
  `ErrTenantScopeUnavailable` (falla cerrado). Un modelo sin `organization_id` no tiene dueño que filtrar (queda fuera de la clase tenant).
- Un modelo `group` que declare su propia columna `data_owner_id` será filtrado y estampado igual (el motor decide por la columna
  viva); la validación del manifiesto avisa con `[scope_owner_column]`.

## Qué NO cubre todavía

Verificación de FK cruzadas por dueño, unicidades que incluyan al dueño, (efecto colateral: las validaciones de unicidad y los singletons corren DENTRO del filtro del dueño, mientras los índices únicos siguen siendo por organización: un duplicado entre dueños pasa la validación y falla en la base con error de restricción en vez de 422, y una segunda sucursal que cree un singleton falla igual), `db_query` / `db_exec` (RLS por dueño: PR aparte), importaciones, jobs y las tablas de
extensión 1:1 (`extends`, sin columna de dueño). Una escritura que no pase por `Service.Create` (SQL directo, importación)
deja el dueño en NULL y, en modo tenant, esa fila no se vera: es lo que los siguientes PRs cierran. Puntos de extensión:
`OwnerScopeFromContext` (lo que cada ruta debe consultar), `ApplyOwnerScope` (consultas escritas a mano) y
`Service.stampOwner` / `guardOwnerUpdate` (escrituras).

## Importaciones WASM (`data_query`, `data_mutate`, `data_batch`)

Los guests WASM llegan a las mismas tablas por una segunda puerta. Las tres importaciones de datos aplican el MISMO `OwnerScope` que el
host lleva en el contexto de la invocación (`dynamic.WithOwnerScope`), igual que `EntityScope`:

```go
host.WithOwnerScope(wasm.OwnerScopeOptions{Require: true}) // opt-in del host; Require = fallo cerrado sin alcance
```

| Importación | Modo tenant | Legacy / sin alcance (sin `Require`) |
| --- | --- | --- |
| `data_query` (filas y agregados) | `data_owner_id IN (Read)` en tablas con la columna viva; `Read` vacío = `1 = 0` | sin cambios, sin consultar el esquema |
| `data_mutate` create | estampa `Write`; un `data_owner_id` del guest (en `data` o `inc`) → `forbidden`; sin `Write` → `forbidden` | sin cambios (con `WithOwnerScope`, el valor del guest se descarta) |
| `data_mutate` update / delete | el id se busca dentro de `Read`: un id de otro dueño responde `not_found` igual que uno inexistente; no se puede cambiar el dueño (reenviar el guardado se descarta) | sin cambios |
| `data_batch` | igual que `data_mutate` por entrada; cualquier fallo revierte el lote completo | sin cambios |

- «Tiene dueño» lo decide la columna viva (`dynamic.ResolveOwnerFilter`, la misma fuente que `OwnerScoper`): una tabla sin `data_owner_id`
  se acota solo por organización. Tipo distinto de `uuid` o esquema ilegible → la llamada falla (nunca corre sin filtro).
- En modo tenant el catálogo se consulta SIEMPRE, lo haya visto o no la sonda de cero filas de la importación. Si la sonda y el catálogo
  discrepan sobre la columna (tabla alterada tras cachear la respuesta, nombre sin esquema que el `search_path` resuelve a otro esquema que
  `current_schema()`), la llamada falla (`db_error`): ni lecturas sin filtro ni altas sin dueño. Esto aplica a la tabla, a los padres por FK
  y a la guarda de `data_owner_id` del guest.
- Tablas hijas sin `organization_id` heredan por la FK al padre (patrón de `dataquery_orgscope.go`): la fila es visible solo si su padre
  está en `Read` cuando el padre tiene la columna; un alta solo puede colgarse de un padre visible. Una tabla hija con su propia columna
  de dueño se estampa con `Write` (no hereda el dueño del padre).
- `Require` sin alcance en el contexto equivale a tenant con `Read` vacío y sin `Write`: no se ve ni se escribe en tablas con dueño;
  `Mode: legacy` explícito sigue siendo no-op.
- Los ids del alcance se incrustan como literales uuid en el SQL (son `uuid.UUID` del host, nunca texto del guest).

Pruebas: `runtime/wasm/owner_scope_test.go` (unitarias) y `runtime/wasm/owner_scope_pg_test.go` (`TestOwnerWasmPostgres_*`, Postgres real;
el CI las ejecuta por su prefijo y falla si alguna se salta).

**No cubre todavía**: `db_query` / `db_exec` (RLS por dueño, PR aparte); verificación de FK cruzadas por dueño; unicidades con dueño; las
lecturas internas que una mutación hace por su cuenta (secuencias, snapshots, reglas entre registros, aprobaciones); la ejecución de
acciones y los eventos que republica el kernel con filas ya escritas.
