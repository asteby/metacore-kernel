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

La misma decisión del host debe tomarse en las tres capas (scoper, esquema, struct).

## Reglas

- `Mode: legacy` o sin alcance (y sin `RequireOwner`): comportamiento actual intacto, sin consultar el esquema.
- `Mode: tenant`: `data_owner_id IN (Read)`; `Read` vacío = `1 = 0` (falla cerrado); una fila con dueño NULL no se ve (el
  relleno al inscribir la organización es del host); un dueño ajeno responde igual que un ID inexistente.
- La columna se busca en el esquema de la tabla; ante la duda (tabla sin resolver, alias, tipo distinto de `uuid`, esquema
  ilegible) la consulta falla en vez de correr sin filtro. Una tabla sin la columna no tiene dueño que filtrar.
- `Create` estampa `Write` y rechaza un `data_owner_id` enviado por el cliente (`ErrOwnerImmutable`, 422). Los hijos inline
  heredan el dueño del padre (en el alta, el del padre recién estampado; en la edición, el del padre guardado).
- `Update` / `UpdateGuarded` rechazan cambiar el dueño; reenviar el mismo valor se descarta en silencio.
- Clase del modelo (`Model.scope`): `tenant` por omisión (y `merchant` como alias heredado) lleva dueño; `group` queda fuera;
  `market` / `shared` son legado inerte (la validación avisa con `[scope_legacy]`). La decisión sale de
  `ModelDefinition.OwnerManaged()`, un solo punto para el kernel y los hosts.
- La columna es solo catálogo en PostgreSQL 11+; en una tabla ya poblada el índice se crea `CONCURRENTLY` si no hay
  transacción abierta (`EnsureAuditColumnsWith`). Un `CREATE INDEX CONCURRENTLY` fallido deja un índice inválido que
  `IF NOT EXISTS` no reemplaza: bórrelo y reaplique.

## Qué NO cubre todavía

Verificación de FK cruzadas por dueño, unicidades que incluyan al dueño, WASM / `db_query`, importaciones, jobs y las tablas de
extensión 1:1 (`extends`, sin columna de dueño). Una escritura que no pase por `Service.Create` (SQL directo, importación)
deja el dueño en NULL y, en modo tenant, esa fila no se vera: es lo que los siguientes PRs cierran. Puntos de extensión:
`OwnerScopeFromContext` (lo que cada ruta debe consultar), `ApplyOwnerScope` (consultas escritas a mano) y
`Service.stampOwner` / `guardOwnerUpdate` (escrituras).
