# RFC · Addendum: país por sucursal, dueño general de datos y destino de tienda

**Estado propuesto para revisión.** 29 de noviembre de 2026. **Enmienda** a [Tenancy de sucursal y datos compartidos por contrato](2026-11-28-tenancy-de-sucursal-y-datos-compartidos.md) (en adelante «el RFC del 28») y, en lo que toca al mercado, a [RFC 0006 · merchant](0006-merchant-comercio-por-pais.md). Dirigido a Kernel, SDK, Ops, addons de comercio, POS y storefront.

Este addendum no repite el RFC del 28: lo que no se sustituye aquí sigue vigente (instalación lógica, membresía, contrato de addon completo, selección de proveedor, experiencia del operador, criterio contra duplicación). Cada afirmación sobre el código cita archivo y línea en la revisión indicada; lo que todavía no existe se marca como **propuesto**.

Revisado en: Kernel `origin/main` f542e8f (= tag `v0.333.0`), ramas de los PR #717, #718, #719 y #720; trabajo local sin publicar de dueño de datos en la rama `feat/owner-scope`; Ops `origin/main` y rama `feat/sucursal-tenant` (PR #2477); addons `origin/main`.

## 1. Decisión y alcance de la enmienda

**El mercado deja de ser el eje de visibilidad.** Cada sucursal es un tenant con un **país**. El país define las monedas y los idiomas permitidos; la sucursal puede acotarlos. Toda fila de negocio tiene **un dueño de datos** (`data_owner_id`) que el kernel aplica a todo modelo de todo addon. El dinero es importe + moneda de la sucursal, sin conversión implícita. En las tiendas la noción es el **destino** (organización, sucursal), resuelto por Ops a partir del dominio o del prefijo.

### 1.1 Qué queda sustituido

| Pieza anterior | Dónde está | Sustitución |
| --- | --- | --- |
| `org_markets` como directorio de mercado (moneda, idioma, lista de precios, dominios, proveedores) | Ops `backend/models/org_market.go:23-64` | El perfil de país de la sucursal (§2). `org_markets` se conserva solo para organizaciones en modo legacy y para la migración. |
| `branches.market_code` como atadura sucursal → mercado | addons `packages/locations/manifest.json:308`; Ops `backend/services/market_scope.go:83` | `branches.country_code` + overrides (§2). |
| `markets` jsonb por fila (vacío = todos) | addons `packages/products/manifest.json:386`, `:1279`; `packages/customers/manifest.json:800`, `:2334` | El dueño de la fila (§3). Publicar en otra sucursal es compartir el addon completo, no listar códigos. |
| `MarketScoper` / `ApplyMarketScope` / `stampMarketOnCreate` como filtro de lectura y estampado | Kernel `dynamic/market_scope.go:72`, `:110`, `:177-196`; envoltura obligatoria en `dynamic/service.go:598-600` y estampado en `:1136` | `OwnerScoper` (§3), compuesto solo cuando el host lo habilita. PR #718 devuelve `MarketScoper` a opt-in; el código se retira cuando ya no quede ninguna organización que lo componga. |
| `Model.scope: market` y `shared` como clases de visibilidad | Kernel `manifest/v3/scope_validate.go:5-17` | Clase única `tenant` (por omisión, alias `merchant`) con dueño; `group` es la única excepción. `market` y `shared` quedan como **legado inerte con aviso** (rama `feat/owner-scope`). |
| Precio por mercado y modo `converted` con `fx_rates` | Ops `backend/services/market_pricing_status.go:20-38`, `backend/models/org_market.go:50-58` | Lista `tenant_base` por moneda (§4). `converted` queda prohibido en tenants. |
| Idiomas de traducción derivados del mercado (`MarketLanguages`) | Ops `backend/services/market_locales.go:93`; política en `backend/handlers/record_translations.go:23` (rama `feat/sucursal-tenant`) | `region.Profile.Languages` de la sucursal (§5). |
| `X-Storefront-Domain: host#mercado` y `org_domains.market_code` | RFC 0006 §Tiendas; Ops `backend/models/org_branding.go:106-110` | Destino (organización, sucursal) por `org_domains.branch_id` y `org_domain_paths` (§7). |
| RFC 0006 D1 «merchant = entidad legal × mercado» | `docs/rfc/0006-merchant-comercio-por-pais.md:16` | **Entidad legal × país de la sucursal.** `loc_merchants.market_code` (RFC 0006 línea 60) pasa a derivarse del `country_code` de las sucursales del merchant. Fiscalidad y cobro siguen en el merchant. |
| RFC 0006 D5 `scope: merchant \| market \| shared \| group` | `0006-merchant-comercio-por-pais.md:20`, `:86-87` | Ver la fila de `Model.scope`. La prueba de aislamiento obligatoria de RFC 0006 (línea 91) se conserva y se extiende a todos los modelos con dueño. |

En el RFC del 28 cambian, por tanto: la fila «Destino comercial» de §4 (pasa a «sucursal, país, monedas, idiomas»), la fila de Ops de §3 («derivar Market, moneda e idiomas» pasa a «derivar perfil de país»), la decisión de §3 que proponía «lista exclusiva por sucursal con su mercado» (pasa a §4 de este addendum) y la prueba «Provider binding» de §9 («dos sucursales del mismo mercado» pasa a «del mismo país»). El nombre del modo por omisión pasa de «Individual» a **«Independiente»** (§6); es el mismo modo.

### 1.2 Contradicciones encontradas

Se listan para resolverlas, no para ocultarlas.

| # | Contradicción | Evidencia | Resolución propuesta |
| --- | --- | --- | --- |
| C1 | El RFC del 28 pide «fallo cerrado», pero el `OwnerScoper` en curso no filtra cuando el contexto no trae alcance, salvo `Require` | rama `feat/owner-scope`, `dynamic/owner_scope.go:107`, `:134`; `RequireOwner` opcional en `dynamic/service.go` | Un host que habilita el dueño **debe** usar `RequireOwner=true` y pasar `Mode: legacy` explícito para las organizaciones no inscritas. Sin alcance en el contexto = sin filas. |
| C2 | §7 del RFC del 28 conserva «catálogo único filtrado por Market» como modo previo; este addendum retira el mercado | RFC del 28, §7 fila 1 | Se conserva **solo** como modo legacy de organizaciones sin inscribir (God's hasta su corte). Ningún tenant nuevo lo usa. |
| C3 | El kernel `v0.333.0` hace obligatorio el `MarketScoper` y estampa `markets` en cada alta | `dynamic/service.go:598-600`, `:1136` | PR #718 lo revierte. Mientras Ops use `v0.333.0`, toda fila nueva de una tabla con `markets` en una sesión con mercado nace atada a él (riesgo R1, §10). |
| C4 | Tres normalizadores de idioma nuevos, cada uno declarando que no existía otro | `region.NormalizeLanguage` (PR #717, `region/region.go:73`); `translations.Language` (PR #719, `translations/translations.go:123`); `services.MarketLanguages` de Ops (`market_locales.go:93`, usado por PR #2491) | Un solo normalizador en Go: `region.NormalizeLanguage`. `translations` lo reutiliza (ambos paquetes son aptos para WASM). Ops retira `MarketLanguages` al migrar a perfil de país. Es condición de fusión de #719. |
| C5 | PR #2491 de Ops y PR #1674 del SDK siguen tomando idiomas del mercado | Ops `handlers/create_destinations.go` (rama `fix/create-destinations-locales`); SDK `runtime-react/src/locale-code.ts` | Son correcciones de contención válidas para el modo actual. Al activar el perfil de país, la fuente es `Profile.Languages`; el SDK conserva `baseLocale` para el cliente TypeScript (otro lenguaje, no redundante). |
| C6 | El comentario del dueño dice que `data_owner_id` «es el nombre que Ops y los addons ya usan» | `dynamic/owner_scope.go:34` | Solo Ops lo usa, en la rama `feat/sucursal-tenant` (`services/record_owner_scope.go`, `services/whole_addon_sharing.go`). Ningún addon en `origin/main` lo usa. Ops debe pasar a consumir `dynamic.OwnerScope` y retirar su filtro propio (cero redundancia). |
| C7 | RFC 0006 P7 enruta tiendas «dominio + mercado → merchant»; la migración de dominios de Ops cae al mercado cuando el dominio no declara sucursal | `0006-merchant-comercio-por-pais.md:128`; Ops `backend/database/migrations/20261129120000_org_domain_branch_destination.sql` (trabajo local) | Un dominio **sin** destino declarado conserva el comportamiento anterior (legacy). Un selector **explícito** inválido es error y nunca cae al mercado ni al destino por omisión (§7). |
| C8 | El RLS existente usa `ENABLE` sin `FORCE`, por organización, y `db_query` no fija `app.current_org` | `dynamic/schema.go:252-265`, `:426-428`; `runtime/wasm/dbquery.go:110-125` | La política por dueño usa `FORCE` y se fija en la misma transacción de `db_query` (§3.6). Sin esto el dueño de la tabla la salta. |
| C9 | `Customer.external_id` es único por organización, no por dueño | addons `packages/customers/migrations/029_customers_external_id_partial_unique.up.sql:60` | Decisión abierta D-A5 (§8.2). |

## 2. País por sucursal

### 2.1 Modelo

| Columna en `branches` (propuesta; la tabla la declara el addon `locations`) | Tipo | Regla |
| --- | --- | --- |
| `country_code` | `varchar(2)` | ISO 3166-1 alfa-2 en mayúsculas. Obligatoria para una sucursal de una organización inscrita. Debe existir en `region.Lookup`. |
| `currency_codes` | lista ordenada | Vacía = hereda las monedas del país. Si se da, es un subconjunto sin duplicados de las permitidas. `[0]` es la moneda por omisión. |
| `language_codes` | lista ordenada | Vacía = hereda los idiomas del país. Subconjunto sin duplicados; se guarda normalizada (`es-MX` → `es`). `[0]` es el idioma fuente. |
| `profile_revision` | `bigint` | Sube en cada cambio de las tres anteriores. Viaja en `OwnerScope.Revision` junto a la revisión de autorización (§3.1) y en la vista pública del destino (§7). |

Ninguna de estas columnas existe hoy: `branches` solo trae `market_code` (addons `packages/locations/manifest.json:308`) y el núcleo de Ops no tiene país (`backend/core/base/branch.go:8-16`).

### 2.2 Catálogo `region` (kernel, PR #717)

| Pieza | Referencia | Contrato |
| --- | --- | --- |
| `Country{Code, Name, Flag, TaxIDName, Currencies, Languages}` | `region/region.go:27-34` | `Currencies` y `Languages` son los conjuntos **permitidos**; `[0]` es el de omisión. |
| `Lookup(code)` / `All()` | `region/region.go:52`, `:61` | Insensible a mayúsculas y espacios; devuelve copias. |
| `ResolveProfile(country, currencyOverrides, languageOverrides)` | `region/region.go:123` | Override vacío hereda; si se da, debe ser subconjunto sin duplicados; conserva el orden. Valida cada moneda contra `money.ISO`. |
| Errores tipados | `region/region.go:12-23` | `ErrUnknownCountry`, `ErrCurrencyNotAllowed`, `ErrLanguageNotAllowed`, `ErrDuplicate`. El host los traduce a 422 con el campo afectado. |
| `Profile.DefaultCurrency()`, `SourceLanguage()`, `TranslationsEnabled()` | `region/region.go:99-118` | `TranslationsEnabled` = más de un idioma. |
| `NormalizeLanguage(tag)` | `region/region.go:73` | Único normalizador de idioma en Go (C4). |
| Datos | `region/countries_data.go` (130 países, una moneda por país) | MX: `MXN`, `["es"]` (línea 98). US: `USD`, `["en","es"]` (línea 138). |

El kernel solo valida y resuelve: Ops guarda las columnas, llama `ResolveProfile` al escribir la sucursal y al resolver cada llamada, y nunca acepta un perfil enviado por el cliente.

### 2.3 Reglas

- **Traducciones solo si la sucursal tiene más de un idioma.** Con un idioma, el control ES / EN no aparece y un parche de traducción responde `ErrNotMultilingual` (PR #719, `translations/translations.go:80`). Una sucursal US con `["en","es"]` traduce; una MX con `["es"]` no.
- **Sin conversión implícita de moneda.** Ninguna ruta convierte un importe a otra moneda para cobrarlo. Una moneda fuera del país (USD en MX) no se admite por omisión; el gancho de excepciones está documentado y sin implementar en `docs/region.md` (PR #717) y es la decisión abierta D-A3.
- **Cambiar el perfil con operaciones abiertas** (carritos, pedidos sin cobrar, cotizaciones) requiere la transición explícita que ya pedía el RFC del 28 (§4, fila «Destino comercial»). Quitar una moneda o idioma que tiene filas de precio o traducciones las conserva y las deja fuera de uso; no las borra.

## 3. Dueño general de datos

### 3.1 Contrato en el contexto

Diseño en la rama local `feat/owner-scope` (`dynamic/owner_scope.go:37-63`), sin PR todavía.

| Campo de `dynamic.OwnerScope` | Significado |
| --- | --- |
| `Mode` | `legacy` (o vacío): organización no inscrita, no-op total. `tenant`: aplicar `Read` y `Write`. |
| `Write` | Dueño con el que se estampan las altas. Obligatorio para escribir en modo `tenant`. |
| `Read[]` | Conjunto cerrado de dueños visibles: el propio más los espacios compartidos autorizados. Vacío = no se ve nada. |
| `Revision` | Revisión de autorización con la que el host resolvió el alcance. El kernel la transporta para cachés, idempotencia y jobs; no la interpreta. |

El host lo fija con `WithOwnerScope`; el kernel lo lee con `OwnerScopeFromContext`. Es el mismo patrón que `EntityScope` (RFC 0001), que el host WASM ya deriva al empezar cada invocación (`runtime/wasm/entity_scope.go:13-30`). Se reutiliza esa fontanería para el dueño en vez de crear otra.

**Quién es el dueño.** En modo Independiente, el dueño de todas las filas de un addon es la sucursal. En modo Compartir, para un addon compartido, el dueño es el espacio de datos del grupo (RFC del 28, §4 «Espacio de datos»). El kernel no distingue sucursal de espacio: solo ve UUIDs.

### 3.2 Composición en `dynamic.New`

- `Config.EnableOwnerScope` compone `OwnerScoper{Inner: cfg.Scoper}` sobre el scoper del host. Apagado (por omisión) el motor se comporta igual que hoy.
- `Config.RequireOwner` es obligatorio cuando el host habilita el dueño (C1). Una llamada sin `OwnerScope` no ve filas con dueño y no puede escribirlas (`ErrOwnerScopeRequired`, 403). Un host con organizaciones legacy pasa `Mode: legacy` explícito.
- `MarketScoper` vuelve a ser composición opcional del host (PR #718). Un host puede componer ambos durante la migración; el orden es `OwnerScoper{Inner: MarketScoper{Inner: host}}`.

### 3.3 Columna gestionada, estampado e inmutabilidad

- **`data_owner_id uuid` + índice** en toda tabla con `organization_id` cuyo `Model.scope` efectivo sea `tenant` o `merchant` (incluye el silencio). `scope: group` no lleva columna. La materializa el kernel con la misma decisión del host (`DDLOptions.DataOwnerColumn` en la rama). Sin `EnableOwnerScope` no se añade ninguna columna.
- **Estampado en Create.** El kernel escribe `Write`. Si el cliente envía `data_owner_id`, responde `ErrOwnerImmutable` (422).
- **Inmutable en Update.** Un update ordinario no puede cambiarlo. Reasignar dueño solo ocurre en los planes de copia, desvinculación o unión (§6.3), que son operaciones del host con auditoría.
- **Hijos heredan del padre.** Un hijo inline nace con el dueño del padre, no con el de la llamada (`withOwnerInherit`, `owner_scope.go:85`).
- **Filas sin dueño.** En modo `tenant`, `data_owner_id IS NULL` no es visible. El relleno de lo existente lo hace el host al inscribir la organización (§9).

### 3.4 Integridad de referencias y unicidades (propuesto, no cubierto aún)

La rama declara explícitamente que no cubre esto (`owner_scope.go:30`).

- **FK al mismo dueño, en la transacción de escritura.** Para cada referencia a una tabla con dueño: el dueño de la fila referida debe estar en `Read`; si la referencia es a un hijo compuesto, debe ser igual al dueño del padre. La lectura se hace con `FOR KEY SHARE` en la misma transacción. Una fila ajena y una inexistente producen la misma respuesta. Las referencias a modelos de otro addon respetan la membresía de ese addon (RFC del 28, §4).
- **Unicidades con dueño.** Una clave comercial local (SKU, código, folio) pasa a `(organization_id, data_owner_id, …)` con `NULLS NOT DISTINCT`. Así las filas legacy, con dueño nulo, siguen colisionando entre sí exactamente como hoy. Condición: Postgres 15 o superior en cada despliegue que active el modo.

### 3.5 WASM: `data_query`, `data_mutate`, `data_batch`

Los tres pasan por el host del kernel (`runtime/wasm/capabilities.go:490`, `:510`, `:531`). Al empezar la invocación el host deriva el `OwnerScope` igual que el `EntityScope` y lo aplica en lectura, estampado, inmutabilidad y verificación de referencias con la misma regla que el motor dinámico. El dispatcher de eventos reproduce el alcance persistido del evento, no uno nuevo.

### 3.6 `db_query` y `db_exec`: RLS forzado por dueño

**Decisión tomada.** `db_query` admite SQL escrito por el addon; su defensa hoy es una lista de solo SELECT, un análisis con libpg_query y `SET LOCAL search_path` (`runtime/wasm/dbquery.go:36-48`, `:115-116`). Ninguna de esas capas conoce al dueño. Se añade, en tablas con dueño de una organización inscrita:

```sql
ALTER TABLE <t> ENABLE ROW LEVEL SECURITY;
ALTER TABLE <t> FORCE ROW LEVEL SECURITY;
CREATE POLICY rls_owner ON <t>
  USING (current_setting('app.owner_mode', true) = 'legacy'
         OR data_owner_id = ANY (string_to_array(current_setting('app.owner_read', true), ',')::uuid[]))
  WITH CHECK (current_setting('app.owner_mode', true) = 'legacy'
         OR data_owner_id = nullif(current_setting('app.owner_write', true), '')::uuid);
```

- El host fija `app.owner_mode`, `app.owner_read` y `app.owner_write` con `set_config(…, true)` en la misma transacción que `search_path`. Sin ajuste, la política evalúa a falso: cero filas (fallo cerrado).
- Aplica igual a `db_exec` (`capabilities.go:470`), que es la ruta de escritura con SQL del addon.
- Reutiliza el generador existente `rlsStatements` (`dynamic/schema.go:252`), que hoy instala `rls_org_isolation` con `ENABLE` y sin `FORCE`.
- **Condición:** el rol de base de datos con el que Ops se conecta no puede ser dueño de las tablas ni superusuario ni tener `BYPASSRLS`. `FORCE` alcanza al dueño, pero un superusuario o `BYPASSRLS` saltan cualquier política. Si hoy el rol de Ops es dueño de las tablas, separar roles es requisito previo.
- **Consecuencia:** con `FORCE`, toda conexión de ese rol a esas tablas necesita los ajustes, no solo `db_query`. El host los fija en una devolución de llamada de transacción común. Es parte de la evidencia de §9.

### 3.7 Idempotencia, jobs y cachés

- **Idempotencia con namespace por destino.** El middleware separa claves por `UserKey` o, si falta, por IP (`idempotency/middleware.go:32-36`, `:89-91`) y las combina en `compositeKey` (`:200`). Se reutiliza ese gancho: el host compone `UserKey` = usuario + organización + sucursal de actuación. No se añade un campo nuevo; si tres hosts repiten la composición, se extrae a un ayudante del paquete.
- **Jobs.** `outbox.Job` solo persiste `OrgID` (`outbox/job.go:38-52`). Se propone persistir además sucursal, dueño de escritura y revisión. Al ejecutar, el worker vuelve a resolver el alcance para esa (organización, sucursal). Si la revisión cambió y la autorización ya no cubre la operación, el job termina con un código de error y nunca se ejecuta con un alcance más amplio.
- **Cachés.** Toda clave incluye organización, sucursal, dueño y revisión, como exige el RFC del 28 (§5.5).

### 3.8 Fallo cerrado

| Situación | Resultado |
| --- | --- |
| Host con dueño habilitado y sin `OwnerScope` en la llamada | Cero filas en lectura; 403 en escritura. |
| `Mode: tenant` y `Read` vacío | Cero filas. |
| `Mode: tenant` sin `Write` | 403 en cualquier alta. |
| Tabla con columna de dueño que no se puede resolver (alias, subconsulta) | La consulta falla; nunca se ejecuta sin predicado (`owner_scope.go:172-194`). |
| Ajustes de RLS ausentes en la transacción | Cero filas (§3.6). |
| Job con revisión vencida | No se ejecuta (§3.7). |

## 4. Precio

| Regla | Detalle |
| --- | --- |
| Importe + moneda | Todo precio se guarda y se transporta con su código ISO 4217. La UI muestra el código al lado del importe (RFC del 28, §6). |
| Lista `tenant_base` por moneda | Por cada dueño y cada moneda del perfil existe una lista de precios de tipo `tenant_base`. Se reutilizan `PriceList`, `PriceListItem` y `PriceListVariantItem` del addon `customers` (RFC del 28, §3); no se crea otro modelo de oferta. El operador captura un único campo «Precio (MXN)» por moneda. |
| `Product.unit_price` como espejo temporal | `unit_price` (addons `packages/products/manifest.json:282`) refleja la fila de la moneda por omisión (`Profile.DefaultCurrency()`) en la misma transacción. Es de solo lectura para el operador en modo tenant y existe para los consumidores que aún lo leen. Se retira cuando ninguno lo lea. |
| Falta la fila | POS y tienda **bloquean la venta** de ese artículo en esa moneda e indican qué configurar. No toman `unit_price`, otra moneda ni el precio de otra sucursal. |
| Modo `converted` | Prohibido en tenants. Sigue existiendo para legacy (`market_pricing_status.go:38`). |
| Descuentos | Por sucursal (dueño), como el resto de los datos (§8.1). |

## 5. Traducciones

| Pieza | Referencia | Contrato |
| --- | --- | --- |
| Declaración por columna | PR #719, `manifest/v3/types.go:1460-1465` | `columns[].translatable: true` sobre `text` o `varchar`. Alias de compatibilidad: `models[].translation_fields` (`types.go:825-827`). El modelo necesita una columna `translations jsonb`. `TranslatableFields()` calcula el conjunto efectivo. |
| Parche | PR #719, `translations/translations.go:47-152` | `translations.Apply` con omitir (sin parche), actualizar (`Value`) o borrar (`Delete`). `Expected` es lo que vio el cliente; si difiere, `*ConflictError{Code: "translation_conflict", Field, Locale, Current}` (409). Todo o nada. |
| Errores de política | `translations.go:78-118` | `LocaleNotAllowedError`, `FieldNotTranslatableError`, `ErrNotMultilingual`, `ErrInvalidPatch`, `ErrInvalidStored` (422). |
| Idioma fuente por registro | propuesto | Cada registro traducible guarda `source_language`, fijado al crear con `Profile.SourceLanguage()`. Se pasa como `Options.Source`. Cambiar después los idiomas de la sucursal no reetiqueta registros existentes. El idioma fuente nunca se parchea. |
| `translations` protegida | propuesto | En modo tenant la columna `translations` no se escribe con un update ordinario, un import ni un CSV que traiga el JSON completo. Solo se modifica con parches. Esto cierra el riesgo de sobrescritura que el RFC del 28 dejó abierto (§9, «Limitaciones del piloto»). |
| Idiomas permitidos | §2.3 | Los de `Profile.Languages`, normalizados con `region.NormalizeLanguage` (C4). |

## 6. Alta de sucursal

### 6.1 Elección explícita

| Modo | Qué hace | Por omisión |
| --- | --- | --- |
| **Independiente** | La sucursal no comparte datos ni addons. Empieza sin módulos de negocio; el administrador instala lo que necesite. Todas sus filas tienen como dueño a la sucursal. | Sí |
| **Compartir addons completos** | El administrador marca addons completos; cada uno pide un grupo y un permiso de edición (RFC del 28, §4 y §6). Los addons no marcados se comportan como en Independiente. | No |

El país, las monedas y los idiomas se eligen **en el mismo paso** que el nombre y el código, con `region.All()` como catálogo y los overrides limitados a lo que el país permite. Los endpoints ya existen en la rama de Ops: `GET /organization/branch-tenancy/create-options`, `GET /organization/branch-tenancy/preview/:branch` y `POST /organization/branch-tenancy/branches` (`backend/appserver/server.go:1903-1906`, rama `feat/sucursal-tenant`). Se amplían con el perfil de país; no se crean otros.

### 6.2 Vista previa

Antes de confirmar, el servidor devuelve el perfil resuelto (país, monedas, idiomas, si habrá traducciones), los addons que se habilitan, los que se comparten con qué grupo y permiso, y las dependencias internas. La confirmación lleva la revisión observada; si cambió, conflicto y recálculo (RFC del 28, §5).

### 6.3 Cambios posteriores

| Cambio | Plan obligatorio |
| --- | --- |
| Compartir → Independiente para un addon | Plan de **copia o desvinculación**: congelar o fijar revisión, copiar lo acordado con dueño nuevo, remapear referencias, conservar snapshots, revocar la membresía. |
| Independiente → Compartir para un addon | **Unión de catálogos**: diferencias por SKU, código, medida e idioma; el operador elige el dueño de cada colisión. Nada se empareja automáticamente por SKU ni por código de barras. |
| Cambiar país o monedas | Transición explícita de §2.3. |

### 6.4 Despliegue dedicado

Un tercer nivel, posterior y aparte: la sucursal en su propio despliegue. No forma parte de esta entrega. Sus requisitos siguen siendo los del RFC del 28 (§9, «Criterio de aprobación») y del plan de Ops (§5, «Aprovisionamiento dedicado»).

## 7. Destino de tienda

| Pieza | Estado | Contrato |
| --- | --- | --- |
| Destino | — | (organización, sucursal). Lo resuelve **Ops**, nunca la tienda. |
| Por dominio | trabajo local de Ops, migración `20261129120000_org_domain_branch_destination.sql` | `org_domains.branch_id`: destino por omisión del dominio. `NULL` = el dominio no declara destino (legacy). |
| Por prefijo | misma migración | `org_domain_paths(domain_id, path_prefix, branch_id, active)`, único por `(domain_id, path_prefix)`. Varios destinos en un dominio (`/mx`, `/us`). La pertenencia de la sucursal a la organización del dominio se valida al guardar y en cada resolución. |
| Destino inválido | PR #720 | Selector explícito desconocido = `ErrDestinationUnknown` (404 `destination_not_found`); inactivo = `ErrDestinationInactive` (409 `destination_inactive`). **Nunca hay fallback** al destino por omisión ni al mercado (`runtime/apiroute/gateway.go:86-87` y `errors.go:100-106` en la rama). |
| Gateway | PR #720 | `apiroute.Branch{ID, Code}` (`route.go:154-164`), `Principal.Branch` (`route.go:145-151`), `BranchResolver` (`gateway.go:88-93`), `WithBranchResolver` (`gateway.go:180`), `WithDestinationHeader` (`fiber.go:46`) y `Request.Branch` en el envelope WASM (`envelope.go:95-98`). Convive con `MarketResolver` hasta retirarlo. |
| Perfil público | **propuesto** | `GET /storefront/destinations`: por destino, selector (dominio o prefijo), código de sucursal, país, monedas, idiomas, moneda por omisión, idioma fuente y `profile_revision`. Sin UUIDs internos. Respuesta con `ETag` derivado de las revisiones; `If-None-Match` responde 304. |
| Cookies | **propuesto** | `sf_cart` y `sf_customer` son **por destino**: `Path` igual al prefijo cuando el destino es por prefijo y cookie de host en otro caso. El servidor ata cada valor a (organización, sucursal); un valor presentado en otro destino se trata como inexistente. |
| `hreflang` | **propuesto** | Solo con alternos confirmados: el servidor emite un alterno cuando el destino alterno está activo y el mismo recurso es visible allí (su dueño está en el `Read` de ese destino). Nunca se infiere por SKU ni por nombre. |
| Caché de borde | PR #720, `docs/apiroute-branch-resolver.md` | El selector entra en la clave o `Vary`, igual que el dominio. |

## 8. Decisiones

### 8.1 Tomadas

| Decisión | Porqué |
| --- | --- |
| `db_query` y `db_exec` con RLS `FORCE` por dueño | El addon escribe SQL arbitrario. Sin una barrera en la base, una consulta puede leer otro dueño aunque el resto del motor esté acotado. Condición: el rol de Ops no es dueño ni superusuario ni tiene `BYPASSRLS` (§3.6). |
| `Product.unit_price` como espejo temporal de la moneda por omisión | Hay consumidores que lo leen (POS, cotizaciones, tiendas). Un espejo escrito en la misma transacción evita romperlos sin mantener dos fuentes editables. |
| Clientes y descuentos por sucursal | En modo Independiente no se comparte nada. Un cliente o un descuento compartidos se obtienen compartiendo el addon completo, con el mismo mecanismo que el resto. |
| Un administrador no muta datos de otra sucursal sin cambiar a ella | Una escritura se acepta para un destino concreto (RFC del 28, §5.6). Desde «Todas las sucursales» se lee la unión; para escribir se elige sucursal primero. |
| Un dominio por sucursal | Simplifica certificados, cookies y caché. Varios destinos en un dominio solo por prefijo explícito (`org_domain_paths`). |
| `sf_customer` por destino | Los clientes son por sucursal; una sesión no puede abrir el cliente de otra sucursal. |

### 8.2 Abiertas

| # | Decisión | Opciones y qué la desbloquea |
| --- | --- | --- |
| D-A1 | Traducción de variantes | Declarar `translatable` en columnas de `ProductVariant` o heredar del producto. Requiere inventario de qué textos de variante se muestran en tienda. |
| D-A2 | Renombrar `capability.Market` a `Region` | Las capacidades se seleccionan hoy por mercado (`docs/capabilities-region.md`). Renombrar sin romper contratos publicados exige alias y ventana de compatibilidad. |
| D-A3 | Excepciones de moneda por país (USD en MX) | Gancho documentado y no implementado en `docs/region.md` (PR #717). Decidir si las aporta el host por organización o el catálogo. |
| D-A4 | Migración de carritos abiertos | Al pasar cookies a destino, invalidar los carritos actuales o migrarlos a la sucursal del dominio. Depende del volumen observado en el ensayo de God's. |
| D-A5 | `Customer.external_id` único por organización | Hoy `(organization_id, external_id)` (C9). Pasar a `(organization_id, data_owner_id, external_id)` o conservarlo si las integraciones externas lo exigen único en la organización. |
| D-A6 | Secuencias de folio por dueño | `metacore_sequences` se indexa por `(org_id, scope_value, model, seq_key)` (`dynamic/sequence.go:121`). Decidir si `scope_value` lleva el dueño por omisión en tenants o si la serie fiscal es del merchant. |

## 9. Migración y criterios de activación

### 9.1 Fases

| Fase | Contenido | Salida |
| --- | --- | --- |
| F0 | Kernel con #718 publicado; Ops sube a esa versión. | Ninguna fila nueva recibe `markets` implícito. |
| F1 | Kernel: `region` (#717), traducciones (#719), `BranchResolver` (#720), dueño (rama `feat/owner-scope` → PR) con §3.4–§3.7. | Pruebas unitarias y de Postgres de cada pieza. |
| F2 | Addons: `locations` con columnas de país; `products` y `customers` con `translatable`, lista `tenant_base` y unicidades con dueño. | Manifiestos validados por el kernel nuevo; aviso `scope_legacy` atendido. |
| F3 | Ops: perfil de país en alta y sesión, `OwnerScope` en todas las rutas, retirada del filtro propio de dueño (C6), destinos de tienda. | Evidencia §9.2 en una instalación de ensayo. |
| F4 | God's: ensayo y corte (§9.3). | Conciliación aprobada. |
| F5 | Retirar `MarketScoper`, `markets` y `org_markets` cuando ninguna organización los use. | Ninguna referencia en código ni datos. |

### 9.2 Evidencia exigida

La tabla de §9 del RFC del 28 se mantiene y se aplica a **todas** las rutas, no solo al motor dinámico.

| Ruta | Prueba con dos sucursales del mismo país y claves iguales |
| --- | --- |
| Motor dinámico | Lista, detalle, update, delete, opciones, búsqueda, facetas, agregados y exportación. Un ID cruzado responde igual que uno inexistente. |
| WASM `data_query` / `data_mutate` / `data_batch` | Mismo resultado que el motor. Una referencia a una fila de otro dueño falla dentro de la transacción. |
| `db_query` / `db_exec` | SQL directo a la tabla con dueño no ve ni escribe filas ajenas; sin ajustes, cero filas; el rol de Ops verificado sin `BYPASSRLS` ni propiedad. |
| Jobs | Un job encolado antes de revocar la membresía no se ejecuta después. |
| Importador y CSV | Estampa el dueño de la sucursal de destino; un archivo con `data_owner_id` o `translations` completo se rechaza. |
| Agente | Las herramientas de búsqueda y lectura respetan el alcance de la sesión. |
| Tienda | Catálogo, carrito, checkout, webhook, envío, cancelación y reembolso por destino; selector inválido = error; cookie de otro destino = inexistente; `hreflang` solo con alternos confirmados. |
| Precio | Falta de fila bloquea la venta en POS y tienda; `converted` rechazado en tenant. |
| Traducciones | Con un idioma no hay control ni parche; con dos, conflicto tipado y borradores conservados. |

### 9.3 God's Nutrition: `mx`/`us` → MX/US

- Cada sucursal con `market_code = mx` recibe `country_code = MX`; con `us`, `US`. Los overrides se fijan desde `org_markets.currency` y `locales` cuando sean un subconjunto válido; si no, el caso se presenta al operador.
- Un **mapa de IDs idempotente** (origen, dueño destino, ID destino) permite reejecutar el ensayo. Productos con `markets` vacío o múltiple se copian por sucursal o se resuelven con el negocio (plan de Ops, §5 «Asignación»).
- El **corte es por sucursal y con aprobación** explícita, con captura de delta final o pausa de escrituras. Este addendum no autoriza tocar las bases ni los servidores de God's.

### 9.4 Protek y 7Leguas

Sin cambios. Siguen en modo legacy: el host no las inscribe y pasa `Mode: legacy`. No reciben columna de dueño, perfil de país ni destinos hasta una decisión propia.

## 10. Trabajo existente y riesgos

| Repo | PR o rama | Qué aporta | Estado |
| --- | --- | --- | --- |
| Kernel | #717 `feat/region-catalog` | Paquete `region` (§2.2). | Borrador |
| Kernel | #718 `fix/market-scope-opt-in` | Revierte lo obligatorio de #716: `MarketScoper` opt-in y sin estampado de `markets`. | Borrador |
| Kernel | #719 `feat/translatable-columns-and-patch` | `translatable`, `translation_fields`, `translations.Apply` (§5). Pendiente C4. | Borrador |
| Kernel | #720 `feat/apiroute-branch-resolver` | `BranchResolver`, `Principal.Branch`, errores de destino (§7). | Borrador |
| Kernel | `feat/owner-scope` (local, sin PR) | `OwnerScope`, `OwnerScoper`, columna, estampado, inmutabilidad, herencia. Pendientes §3.4–§3.7 y C1. | En curso |
| SDK | #1674 `fix/create-destination-locales` | Idiomas del modal desde metadata; `baseLocale`. Contención del modo actual (C5). | Borrador |
| Ops | #2491 `fix/create-destinations-locales` | Normaliza locales de `create-destinations` con `MarketLanguages`. Contención (C4, C5). | Borrador |
| Ops | #2477 `feat/sucursal-tenant` | Alta con compartición de addons completos y filtro de dueño propio del host (C6). | Abierto |
| Ops | `feat/domain-branch-destination` (local) | `org_domains.branch_id`, `org_domain_paths`, resolución de destino (§7). | En curso |
| Addons | #3058 `fix/inventory-transfer-transit-atomic` | Traspasos atómicos de inventario y tránsito sin negativos con `data_batch`. No implementa país ni dueño; es prerrequisito operativo para el ensayo de God's, cuyos datos de tránsito negativo requieren conciliación aparte con aprobación. | Borrador |

Otros PR abiertos que este addendum deja en conflicto con el diseño y conviene cerrar o redefinir: Ops #2472 `feat/ops-catalog-market-scope` (filtros administrativos por mercado).

| # | Riesgo | Mitigación |
| --- | --- | --- |
| R1 | **Kernel `v0.333.0` ya está publicado con el `MarketScoper` obligatorio** y el estampado de `markets` en cada alta (`dynamic/service.go:598-600`, `:1136`). Ops `main` lo usa hasta subir a la versión que lo revierta (#718). | Publicar #718 y subir Ops primero (F0). Inventariar las filas creadas con `markets` implícito desde la subida a `v0.333.0` antes del ensayo de God's. |
| R2 | El dueño apagado por omisión y sin `RequireOwner` falla abierto (C1). | `RequireOwner` obligatorio al habilitar; prueba de §9.2. |
| R3 | `FORCE ROW LEVEL SECURITY` deja en cero filas a cualquier conexión que no fije los ajustes. | Devolución de llamada común en el host y prueba de todas las rutas antes de activar por tabla. |
| R4 | `NULLS NOT DISTINCT` requiere Postgres 15. | Verificar versión en cada despliegue en el inventario. |
| R5 | Normalizadores de idioma duplicados (C4). | Consolidar antes de fusionar #719. |

**Criterio de aprobación.** Igual que el RFC del 28: una pieza implementada en una rama no habilita un tenant. La etiqueta «sucursal aislada» en producción requiere la evidencia de §9.2 para todas las rutas habilitadas en esa sucursal.
