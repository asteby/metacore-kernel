# RFC · Addendum: país por sucursal, dueño general de datos y destino de tienda

**Estado propuesto para revisión.** 29 de noviembre de 2026. **Enmienda** a [Tenancy de sucursal y datos compartidos por contrato](2026-11-28-tenancy-de-sucursal-y-datos-compartidos.md) (en adelante «el RFC del 28») y, en lo que toca al mercado, a [RFC 0006 · merchant](0006-merchant-comercio-por-pais.md). Dirigido a Kernel, SDK, Ops, addons de comercio, POS y storefront.

**Corrección posterior sobre traducciones de catálogo:** las propuestas de §2.3 y §5 que vinculan el idioma fuente del contenido o los idiomas editables al perfil de la sucursal quedan sustituidas para catálogos compartidos. El idioma fuente debe ser estable para el contenido; los idiomas de edición pueden proceder de la organización aunque el destino no los ofrezca. `translations.Options.Source` explícito no tiene que figurar en `Locales`. El idioma del destinatario de una operación sigue siendo parte del snapshot `destination` y es otro concepto. Las referencias históricas de este RFC se conservan como propuesta, no como contrato implementado.

Este addendum no repite el RFC del 28: lo que no se sustituye aquí sigue vigente (instalación lógica, membresía, contrato de addon completo, selección de proveedor, experiencia del operador, criterio contra duplicación). Lo que todavía no existe se marca como **propuesto**.

**Cómo se cita el código.** Cada referencia nombra repositorio, archivo y **símbolo** (función, tipo, constante, restricción, trigger o sección), no números de línea, porque las ramas de los PR siguen moviéndose. La revisión exacta de cada cita es la **cabeza verificada** del PR que figura en el mapa de §10, o la cabeza de `main` indicada abajo. Si un PR avanza después de esa cabeza, las citas de ese PR se vuelven a comprobar antes de aprobar este addendum.

**Revisiones de referencia** (verificadas el 29 de noviembre de 2026 a las 21:13 UTC con `gh pr view` y `git fetch`/API de contenidos):

| Repositorio | `main` |
| --- | --- |
| Kernel `asteby/metacore-kernel` | `f542e8fca` (= tag `v0.333.0`) |
| Ops `asteby-hq/ops` | `9e762111f` (fusiones de #2500 y #2498; ningún archivo de `main` citado aquí cambia: `backend/appserver/server.go` se cita solo en la rama de #2477) |
| Addons `asteby-hq/addons` | `4a4ff2db8` |
| SDK `asteby/metacore-sdk` | `8dcfd2b3a` |
| Tienda base `asteby-hq/local` | `704ae5c36` |

## 1. Decisión y alcance de la enmienda

**El mercado deja de ser el eje de visibilidad.** Cada sucursal es un tenant con un **país**. El país define las monedas y los idiomas permitidos; la sucursal puede acotarlos. Toda fila de negocio tiene **un dueño de datos** (`data_owner_id`) que el kernel aplica a todo modelo de todo addon. El dinero es importe + moneda de la sucursal, sin conversión implícita. En las tiendas la noción es el **destino** (organización, sucursal), resuelto por Ops a partir del dominio o del prefijo.

### 1.1 Qué queda sustituido

| Pieza anterior | Dónde está (`main`) | Sustitución |
| --- | --- | --- |
| `org_markets` como directorio de mercado (moneda, idioma, lista de precios, dominios, proveedores) | Ops `backend/models/org_market.go`, tipo `OrgMarket` | El perfil de país de la sucursal (§2). `org_markets` se conserva solo para organizaciones en modo legacy y para la migración. |
| `branches.market_code` como atadura sucursal → mercado | addons `packages/locations/manifest.json`, modelo `Branch`, campo `market_code`; Ops `backend/services/market_scope.go`, función `MarketOf` | `branches.country_code` + overrides (§2; addons PR #3059). |
| `markets` jsonb por fila (vacío = todos) | addons `packages/products/manifest.json`, modelos `Product` y `Category`; `packages/customers/manifest.json`, modelos `Customer` y `DiscountRule` (campo `markets` en los cuatro) | El dueño de la fila (§3). Publicar en otra sucursal es compartir el addon completo, no listar códigos. |
| `MarketScoper` / `ApplyMarketScope` / `stampMarketOnCreate` como filtro de lectura y estampado | Kernel `dynamic/market_scope.go` (los tres símbolos); envoltura obligatoria en `dynamic.New` (`dynamic/service.go`, `cfg.Scoper = MarketScoper{Inner: cfg.Scoper}`) y estampado en `Service.Create` (llamada a `stampMarketOnCreate`) | `OwnerScoper` (§3), compuesto solo cuando el host lo habilita. PR #718 devuelve `MarketScoper` a opt-in; el código se retira cuando ya no quede ninguna organización que lo componga. |
| `Model.scope: market` y `shared` como clases de visibilidad | Kernel `manifest/v3/scope_validate.go`, comentario de cabecera y tipo `ScopeKind` | Clase única `tenant` (por omisión, alias `merchant`) con dueño; `group` es la única excepción. `market` y `shared` quedan como **legado inerte con aviso** `[scope_legacy]` (kernel PR #721, mismo archivo). |
| Precio por mercado y modo `converted` con `fx_rates` | Ops `backend/services/market_pricing_status.go`, constante `MarketPricingConverted` y `ComputeMarketPricingStatus`; `backend/models/org_market.go`, campos `FxKind`, `FxMaxAgeHours`, `ChargeRoundingStep` | Lista `tenant_base` por moneda (§4). `converted` queda prohibido en tenants. |
| Idiomas de traducción derivados del mercado (`MarketLanguages`) | Ops `backend/services/market_locales.go`, función `MarketLanguages`; política en `backend/handlers/record_translations.go`, función `recordTranslationPolicy` (PR #2477) | `region.Profile.Languages` de la sucursal (§5). |
| `X-Storefront-Domain: host#mercado` y `org_domains.market_code` | RFC 0006 §3.7 «Tiendas»; Ops `backend/models/org_branding.go`, campo `OrgDomain.MarketCode` | Destino (organización, sucursal) por `org_domains.branch_id` y `org_domain_paths` (§7). |
| RFC 0006 D1 «merchant = entidad legal × mercado» | `docs/rfc/0006-merchant-comercio-por-pais.md`, §0, fila D1 | **Entidad legal × país de la sucursal.** `loc_merchants.market_code` (RFC 0006 §3.1, fila `loc_merchants`) pasa a derivarse del `country_code` de las sucursales del merchant. Fiscalidad y cobro siguen en el merchant. |
| RFC 0006 D5 `scope: merchant \| market \| shared \| group` | RFC 0006 §0, fila D5, y §3.3 (filas `market` y `shared`) | Ver la fila de `Model.scope`. La prueba de aislamiento obligatoria de RFC 0006 (§3.3, «Prueba de aislamiento obligatoria») se conserva y se extiende a todos los modelos con dueño. |

En el RFC del 28 cambian, por tanto: la fila «Destino comercial» de §4 (pasa a «sucursal, país, monedas, idiomas»), la fila de Ops de §3 («derivar Market, moneda e idiomas» pasa a «derivar perfil de país»), la decisión de §3 que proponía «lista exclusiva por sucursal con su mercado» (pasa a §4 de este addendum) y la prueba «Provider binding» de §9 («dos sucursales del mismo mercado» pasa a «del mismo país»). El nombre del modo por omisión pasa de «Individual» a **«Independiente»** (§6); es el mismo modo.

### 1.2 Contradicciones encontradas

Se listan para resolverlas, no para ocultarlas. Las referencias a PR se leyeron en la cabeza verificada de §10.

| # | Contradicción | Evidencia | Resolución propuesta |
| --- | --- | --- | --- |
| C1 | El RFC del 28 pide «fallo cerrado», pero el `OwnerScoper` no filtra cuando el contexto no trae alcance, salvo `Require` | Kernel PR #721, `dynamic/owner_scope.go`: comentario de `OwnerScoper` («sin alcance en el contexto: sin filtro, salvo Require») y rama `!ok && !s.Require` de `OwnerScoper.ScopeQuery`; `Config.RequireOwner` opcional en `dynamic/service.go`, compuesto en `dynamic.New` como `OwnerScoper{Inner: cfg.Scoper, Require: cfg.RequireOwner}` | Un host que habilita el dueño **debe** usar `RequireOwner=true` y pasar `Mode: legacy` explícito para las organizaciones no inscritas. Sin alcance en el contexto = sin filas. |
| C2 | §7 del RFC del 28 conserva «catálogo único filtrado por Market» como modo previo; este addendum retira el mercado | RFC del 28, §7, fila «Un catálogo único filtrado por Market» | Se conserva **solo** como modo legacy de organizaciones sin inscribir (God's hasta su corte). Ningún tenant nuevo lo usa. |
| C3 | El kernel `v0.333.0` hace obligatorio el `MarketScoper` y estampa `markets` en cada alta | Kernel `main`: `dynamic.New` y `Service.Create` (ver §1.1); Ops `main` fija esa versión (`backend/go.mod`, `github.com/asteby/metacore-kernel v0.333.0`) | PR #718 lo revierte. Mientras Ops use `v0.333.0`, toda fila nueva de una tabla con `markets` en una sesión con mercado nace atada a él (riesgo R1, §10). |
| C4 | Cuatro normalizadores de idioma con comportamientos distintos (detalle abajo) | `i18n.normalizeLang` (kernel `main`, `i18n/catalog.go`); `region.NormalizeLanguage` (PR #717, `region/region.go`); `translations.Language` (PR #719, `translations/translations.go`, cuyo comentario ya remite al de `i18n`); `services.MarketLanguage` de Ops (`backend/services/market_locales.go`, usado por `MarketLanguages` y, en PR #2491, por `normalizeBranchLocales` de `backend/handlers/create_destinations.go`) | Para claves de idioma (perfil, traducciones) manda **`region.NormalizeLanguage`**. `translations` lo reutiliza en lugar de `Language` (ambos paquetes son aptos para WASM). `i18n.normalizeLang` se conserva porque su tarea es otra. Ops retira `MarketLanguages` al migrar a perfil de país. Es condición de fusión de #719. |
| C5 | PR #2491 de Ops y PR #1674 del SDK siguen tomando idiomas del mercado | Ops PR #2491, `backend/handlers/create_destinations.go`, `normalizeBranchLocales` (llama a `services.MarketLanguages`); SDK PR #1674, `packages/runtime-react/src/locale-code.ts`, `resolveTranslationLocales`, que lee `primary_locale` y `locales` solo de la metadata del modal (la que Ops llena desde el mercado) y no ofrece nada si falta alguno; normaliza con `baseLanguage` (`packages/runtime-react/src/bundled-translation.ts`, ya en `main`) | Son correcciones de contención válidas para el modo actual. Al activar el perfil de país, la fuente es `Profile.Languages`. El SDK conserva un normalizador en TypeScript (otro lenguaje, no redundante), pero `baseLanguage` es laxo como `translations.Language` (`english` → `english`), así que debe seguir la regla de `region.NormalizeLanguage` (C4) para las claves de traducción. |
| C6 | `data_owner_id` tiene hoy **tres dueños**: el kernel lo materializa (PR #721), un addon lo declara y migra por su cuenta (addons PR #3050) y Ops lo filtra con código propio (PR #2477). Además el validador del kernel **exige** que el addon lo declare | Kernel PR #721, `dynamic/owner_scope.go`: `ColDataOwnerID` (comentario «Es el nombre que Ops y los addons ya usan»); `dynamic/audit.go`: `auditColumnsFor` (añade la columna y la omite si el manifiesto ya la declara), índice `idx_<tabla>_org_owner` en el DDL de auditoría, todo gobernado por `DDLOptions.DataOwnerColumn`. Kernel `main` (#714) y también la cabeza de #721: `manifest/v3/shared_datasets.go` rechaza un modelo compartido sin `data_owner_id` `uuid` `readonly` (y `protected` con `addon_sharing`). Addons PR #3050: `packages/catalog_fitment/manifest.json`, modelo `FitmentRule` (columna `data_owner_id` e índice `catalog_fitment_rules_owner_subject_idx`), `packages/catalog_fitment/migrations/001_rule_owner.up.sql` (columna e índice), `packages/products/manifest.json`, modelo `Brand` (columna), `packages/products/migrations/020_brand_owner.up.sql` (columna e índice `brands_org_owner_idx`). Ops PR #2477: `backend/services/record_owner_scope.go`, `backend/handlers/record_owner_scope.go`, `backend/services/whole_addon_sharing.go` | **El kernel es el único dueño de la columna, su índice y su filtro.** (1) Kernel: `shared_datasets.go` deja de exigir la declaración y exige en su lugar `Model.OwnerManaged()` (ya existe en #721, `manifest/v3/scope_validate.go`); un manifiesto que declare `data_owner_id` produce un aviso durante una ventana de transición y después se rechaza. Hoy #721 solo avisa (`[scope_owner_column]`) cuando la declara un modelo que no es de clase tenant. (2) Addons #3050: retira `data_owner_id` de los manifiestos y las migraciones `001_rule_owner` y `020_brand_owner` antes de activar `DataOwnerColumn` en cualquier host. El índice compuesto de fitment (`organization_id, data_owner_id, subject_model, is_active`) se conserva como índice del addon solo si la consulta lo necesita, sin volver a crear la columna. Sin esto, la tabla `brands` acaba con dos índices iguales (`brands_org_owner_idx` e `idx_brands_org_owner`), y el kernel omite su columna porque el manifiesto ya la declara. (3) Ops pasa a consumir `dynamic.OwnerScope` y retira su filtro propio. Es condición para activar #721 en un host. |
| C7 | RFC 0006 P7 enruta tiendas «dominio + mercado → merchant»; Ops #2495 conserva el mercado en todo dominio **sin configurar** y, en ese caso, **ignora** un selector explícito | RFC 0006 §4, fila P7. Ops PR #2495: comentario de `org_domains.branch_id` en `backend/database/migrations/20261129120000_org_domain_branch_destination.sql` («NULL = el dominio no declara destino y se comporta como siempre, por mercado»); `backend/middleware/domain_destination.go`, «COMPATIBILITY RULE» y `DomainResolver.ResolveDestination`, que devuelve `configured=false` (comportamiento de mercado) para un host desconocido, deshabilitado, de otra organización o sin destinos, **aunque la petición traiga `X-Storefront-Destination`** | Un dominio **sin** destino declarado conserva el comportamiento anterior (legacy) **solo si la petición no trae selector**. Un selector explícito en un host sin destinos, o en un host desconocido o de otra organización, es `destination_not_found` y nunca cae al mercado ni al destino por omisión (§7). Ops #2495 debe cambiar `ResolveDestination` en ese punto. |
| C8 | El RLS existente usa `ENABLE` sin `FORCE`, por organización, y `db_query` no fija `app.current_org` | Kernel `main`: `dynamic/schema.go`, `rlsStatements` (política `rls_org_isolation`) y `SetRequestOrg`; `runtime/wasm/dbquery.go`, `executeDBQuery` (solo `SET LOCAL search_path`) | La política por dueño usa `FORCE` y se fija en la misma transacción de `db_query` (§3.6). Sin esto el dueño de la tabla la salta. |
| C9 | `Customer.external_id` es único por organización, no por dueño | addons `main`, `packages/customers/migrations/029_customers_external_id_partial_unique.up.sql`, índice `uidx_customers_external_id_live (organization_id, external_id)` | Decisión abierta D-A5 (§8.2). |
| C10 | Este addendum, addons #3059 y kernel #717 difieren en dos puntos del perfil de país: el arreglo vacío `[]` se acepta como «hereda» (en la base y en el kernel), y `profile_revision` no está protegida en el alta | Addons PR #3059, `packages/locations/migrations/008_branch_country_profile.up.sql`: comentario de cabecera («Listas (monedas/idiomas): NULL o [] = hereda del pais»), restricciones `branches_currency_codes_chk` y `branches_language_codes_chk` (solo exigen arreglo de cadenas no vacías, así que admiten `[]`), y trigger `branches_profile_revision_trg`, que es solo `BEFORE UPDATE`. La prueba `TestCountryProfileMigration` (`packages/locations/tests/pg/country_profile_pg_test.go`, comentario «[] (hereda del pais) y cadenas no vacias son validos») escribe `currency_codes = '[]'` y lo da por bueno. El mismo criterio está en `.changeset/locations-branch-country-profile.md` («vacío = hereda del país»), en `packages/locations/docs/DEVELOPMENT.md` («NULL / `[]` (inherit)») y en la ayuda del campo (`packages/locations/locales/es-MX.json`: «Vacío = las del país»; `packages/locations/locales/en-US.json`: «Empty = the country ones»), mientras que los comentarios de columna del manifiesto solo dicen «NULL inherits». Kernel PR #717, `region/region.go`, `narrow`: `if len(override) == 0` devuelve el conjunto del país, así que `nil` y `[]string{}` heredan igual | **Manda este addendum** en la representación de «hereda» y en la revisión inicial; **#3059 manda** en lo demás (§2.1, «Cuál manda»). La regla es la de §2.1, «Representación de “hereda”»: `NULL` hereda y `[]` es un error de validación en la base, en el kernel y en Ops, **nunca se normaliza a `NULL`**. Los cambios concretos de cada PR son los puntos de acción A1–A4 (§8.3). |
| C11 | Los errores de destino están definidos dos veces y con conjuntos distintos, y el SDK usa otro código | Kernel PR #720, `runtime/apiroute/errors.go`: `ErrDestinationUnknown` (404 `destination_not_found`), `ErrDestinationInactive` (409 `destination_inactive`), `ErrDestinationMismatch` (409 `destination_mismatch`). Ops PR #2495, `backend/middleware/domain_destination.go`: variables propias `ErrDestinationNotFound`, `ErrDestinationInactive` y `ErrDestinationUnavailable` con su mapeo en `DestinationErrorStatus` y `DestinationErrorCode`; añade un cuarto código, 503 `destination_unavailable`, que el kernel no tiene. SDK PR #1676: `packages/storefront/src/destination.ts` (`unknownDestination`, `DestinationErrorKind`) y `src/types.ts` (`StorefrontErrorCode`) usan `unknown_destination` | Los errores de `apiroute` (#720) son la única definición. #720 añade `ErrDestinationUnavailable` (503 `destination_unavailable`: la configuración de destinos no se pudo leer; nunca se degrada a legacy). Ops #2495 devuelve los errores de `apiroute` en vez de sus variables y su mapeo. SDK #1676 reconoce `destination_not_found`, `destination_inactive`, `destination_mismatch` y `destination_unavailable` tal como los emite el servidor; su error local por un destino que no está en el perfil usa el mismo `destination_not_found`, en vez de un código nuevo. |
| C12 | El resolvedor de sucursal de Ops no tiene la forma de la interfaz del kernel | Kernel PR #720, `runtime/apiroute/gateway.go`: `BranchResolver.ResolveBranch(ctx, orgID, host, selector) (Branch, error)`. Ops PR #2495, `DomainResolver.ResolveBranch(ctx, orgID, domain) (uuid.UUID, error)`, cuyo comentario dice que el PR del kernel «no está publicado» y describe la forma de `MarketResolver`; su selector viaja como alias `host#selector` | Ops implementa `apiroute.BranchResolver` tal cual (host y selector separados, devuelve `apiroute.Branch` con `ID`, `Code` y `OrgID`) y retira el alias `host#selector` cuando el SDK envíe `X-Storefront-Destination`. Un solo contrato de resolución, sin adaptadores. |
| C13 | Dos fuentes nuevas de idioma y país fuera del perfil de la sucursal | Addons PR #3062: credencial `source_language` del conector (`packages/connector_email/manifest.json`, opciones fijas `es` y `en`). Tienda base `local` PR #90: `app/lib/shop-region.ts`, `FALLBACK_LOCALE = "es-MX"` y `FALLBACK_COUNTRY = "MX"` cuando Ops no manda el dato | El idioma fuente de un envío es `Profile.SourceLanguage()` de la sucursal (§2.2), no una credencial; #3062 lee el idioma del evento y, si falta, el del perfil, sin lista fija de opciones. En `local`, con destinos, la falta de idioma o país en la respuesta de Ops es un error de configuración visible, no un respaldo a México; el respaldo queda solo para tiendas legacy sin destinos. |

**Detalle de C4.** Los cuatro normalizadores no son equivalentes, así que unificarlos cambia comportamiento (leído en el código de cada cabeza):

| Normalizador | `"es-MX"` | `"pt_BR"` | `"english"` | `"e1"` | Tarea |
| --- | --- | --- | --- | --- | --- |
| `i18n.normalizeLang` (kernel `main`) | `es-mx` | `pt-br` | `english` | `e1` | Búsqueda en catálogos de mensajes: conserva la región. |
| `region.NormalizeLanguage` (#717) | `es` | `pt` | `""` | `""` | Subetiqueta de idioma; rechaza lo que no sean 2 o 3 letras ASCII. |
| `translations.Language` (#719) | `es` | `pt` | `english` | `e1` | Subetiqueta de idioma sin validar. |
| Ops `MarketLanguage` (`main`, expresión `marketLanguageRe`) | `es` | `pt` | `""` | `""` | Igual que `region` (expresión `^[a-z]{2,3}$`). |

Gana el comportamiento estricto de `region.NormalizeLanguage`, porque es el que falla cerrado. Para `translations` el cambio es este: un idioma de parche que hoy se acepta como clave (`"english"`) pasa a normalizarse a `""` y se rechaza con `LocaleNotAllowedError`. **Propuesto:** una clave guardada que no se normaliza se trata como `ErrInvalidStored`. Como #719 no está fusionado, `translations.Apply` no ha guardado datos con la regla laxa. Las traducciones que Ops ya guarda con su propio código (`backend/handlers/record_translations.go`, `mergeRecordTranslations`, PR #2477) se revisan con la regla estricta antes de pasarlas a `translations`. `i18n.normalizeLang` queda fuera de la unificación.

## 2. País por sucursal

### 2.1 Modelo

Las columnas las declara el addon `locations` y están implementadas en **addons PR #3059** (borrador), con la migración `packages/locations/migrations/008_branch_country_profile.up.sql` y cuatro campos nuevos del modelo `Branch` en `packages/locations/manifest.json`. En `main`, `branches` solo trae `market_code` y el núcleo de Ops sigue sin país (`backend/core/base/branch.go`, tipo `Branch`).

**Qué hace la migración 008 en la cabeza verificada** (leída completa):

- Añade, en cada esquema donde exista `branches` con `organization_id` (`public` y `addon_locations`), `country_code varchar(2)`, `currency_codes jsonb`, `language_codes jsonb`, todas `NULL`, y `profile_revision bigint NOT NULL DEFAULT 1`. No hace `NOT NULL` en `country_code` ni retira `market_code` ni el trigger de la migración 007.
- Restricciones de forma: `branches_country_code_chk` (`NULL` o `^[A-Z]{2}$`); `branches_currency_codes_chk` y `branches_language_codes_chk` (`NULL` o arreglo jsonb de cadenas no vacías). No validan duplicados ni pertenencia al catálogo; **admiten `[]`**, que el comentario de cabecera define como «hereda del país». Este addendum no lo acepta (C10, A1).
- País por omisión en **una sola función**, `addon_locations.branch_default_country(org, market)`: primero `org_markets.countries[0]` del mercado de la sucursal (misma organización, `active`, sin borrar, código comparado sin mayúsculas ni espacios, el más antiguo por `created_at`); si no hay o no da dos letras, `organizations.billing_country`; si tampoco, `NULL`. Nunca lanza.
- Esa función la usan **el relleno** (`UPDATE … WHERE country_code IS NULL`, nunca sobrescribe) y **el alta**: el trigger `branches_profile_country_trg` (`BEFORE INSERT`, función `branches_default_country`) da país a la sucursal que nace sin él. Es de mejor esfuerzo: ante cualquier fallo la sucursal nace sin país y el alta no se bloquea. Su nombre ordena después de `branches_default_market_trg` (007), así que ve el `market_code` que ese trigger asignó.
- Revisión: el trigger `branches_profile_revision_trg` (`BEFORE UPDATE`, función `branches_bump_profile_revision`) suma 1 cuando cambia país, monedas o idiomas y, en cualquier otro update, conserva el valor anterior, de modo que no se puede fijar a mano en un update. Se quita antes del relleno y se crea después, así que el relleno no sube la revisión. En el manifiesto, `profile_revision` es `readonly`.

**Cuál manda.** Este reparto sustituye la frase de la versión anterior («manda #3059»), que no era cierta en el punto del arreglo vacío:

| Tema | Manda | Contrato |
| --- | --- | --- |
| Nombres, tipos y nulabilidad de las columnas | **#3059** | Los de la lista anterior. |
| Forma del país | **#3059** | La base solo valida `^[A-Z]{2}$`. La pertenencia al catálogo la valida Ops con `region.Lookup` al escribir y `region.ResolveProfile` al resolver cada llamada. Un país de dos letras que no está en el catálogo (posible por el relleno desde `billing_country`) produce `ErrUnknownCountry` y la llamada falla cerrada. |
| País por omisión, relleno y esquemas | **#3059** | La función `branch_default_country` es la única regla, para relleno y alta. Este addendum no añade otra tabla de equivalencias. **Propuesto** para organizaciones inscritas: el alta de Ops (§6.1) siempre envía el país elegido por el operador, así que el trigger de alta no actúa; una sucursal sin país no opera en modo tenant (Ops no resuelve su perfil y falla cerrado). |
| Revisión en update | **#3059** | La sube la base; Ops solo la lee. Viaja en `OwnerScope.Revision`, junto a la revisión de autorización (§3.1), y en la vista pública del destino (§7). |
| Representación de «hereda» | **Este addendum** (diverge de #3059 y de #717; ver C10) | Regla única, igual en las tres capas y sin normalizaciones (detalle abajo): `NULL` hereda; `[]` es inválido; «ninguna» no existe. |
| Revisión inicial | **Este addendum** | En un alta, `profile_revision` es siempre `1`. Hoy solo la protege el `readonly` del manifiesto; una inserción por SQL puede fijar otro valor porque el trigger de revisión es solo `BEFORE UPDATE`. #3059 lo fija en la función de alta que ya existe (`branches_default_country`), sin crear otro trigger (A4). |
| Duplicados, orden y normalización de las listas | **Este addendum** (Ops, con `region`) | Una lista explícita es un subconjunto **no vacío** y sin duplicados de lo que el país permite, validado con `region.ResolveProfile`; los idiomas se guardan normalizados con `region.NormalizeLanguage` (`es-MX` → `es`). El orden se conserva. La base solo comprueba la forma (y, tras A1, que no esté vacía). El significado de `[0]` está en «Orden y `[0]`», abajo. |

**Representación de «hereda».** Es la regla que manda sobre #3059 y #717 hasta que apliquen A1 y A2 (§8.3):

| Valor | Base (`branches`) | API de Ops (alta y edición de sucursal) | Kernel (`region.ResolveProfile`) | Significado |
| --- | --- | --- | --- | --- |
| `NULL` / campo ausente o `null` / `nil` | Válido | Se escribe `NULL` | Devuelve el conjunto del país | **Hereda** el conjunto del país, y lo sigue si el catálogo cambia. |
| Lista no vacía | Válida si son cadenas no vacías | Válida si `ResolveProfile` la acepta | Subconjunto sin duplicados; si no, `ErrCurrencyNotAllowed`, `ErrLanguageNotAllowed` o `ErrDuplicate` | **Fija** ese conjunto y ese orden. |
| `[]` | **Rechazado** por `branches_currency_codes_chk` / `branches_language_codes_chk` (A1) | **422** con el campo afectado; nunca se convierte en `NULL` ni se omite | **`ErrEmptyOverride`** (A2, **propuesto**) | Inválido. |

- **«Ninguna» no es un valor.** Una sucursal siempre tiene al menos una moneda y un idioma: el catálogo lo garantiza para cada país (`decodeCountries`, `region/countries_data.go`, #717: «needs at least one currency and one language»), una lista explícita no puede estar vacía y `NULL` hereda un conjunto que tampoco lo está. Por eso `[]` no se puede leer ni como «ninguna» ni como «hereda»: cualquiera de las dos lecturas sería adivinar la intención, y adivinar «hereda» amplía en silencio el conjunto, que es fallar abierto.
- **Sin normalizaciones.** Ninguna capa transforma `[]` en `NULL`, ni lo omite al serializar, ni lo trata como ausente. Quien quiera heredar envía `null` u omite el campo. Un formulario que vacía la lista sin elegir «Hereda del país» produce el 422, no una herencia.
- **Lista explícita igual al conjunto del país.** Se guarda tal cual y no se convierte en `NULL`: no son lo mismo, porque `NULL` sigue al catálogo y la lista lo fija. Si una versión posterior del catálogo deja fuera un valor de una lista explícita, `ResolveProfile` falla con `ErrCurrencyNotAllowed` o `ErrLanguageNotAllowed` y la sucursal falla cerrada (no opera en modo tenant) hasta que el operador la corrija.
- **Revisión y catálogo.** `profile_revision` solo cambia cuando cambian las columnas guardadas. El perfil resuelto de una sucursal con `NULL` también cambia si cambia el catálogo (al subir el kernel), sin que suba la revisión. Por eso todo lo que guarde en caché un perfil **resuelto** (vista pública del destino de §7, sesiones) usa como clave la revisión **y** el perfil resuelto, nunca la revisión sola.
- **Defensa en profundidad.** Las tres capas rechazan `[]` por su cuenta: la base cubre escrituras por SQL, por `db_exec` o por el CRUD genérico del manifiesto (el campo es editable, con `display: tags`); Ops cubre su API; el kernel cubre a cualquier otro host. Ninguna de las tres sustituye a las otras.
- **Contraste con lo que hay hoy.** En la cabeza verificada de #3059 la base acepta `[]` y la documentación del PR lo llama «hereda»; en la de #717 `narrow` hereda con `len(override) == 0`. Mientras A1 y A2 no estén aplicados, Ops (A3) es la única capa que rechaza `[]`, y por eso A1 y A2 son condición de fusión de #3059 y #717.

**Orden y `[0]`.** El elemento `[0]` del perfil resuelto (de la lista explícita o, con `NULL`, del país) es la moneda por omisión (`Profile.DefaultCurrency`) y el idioma fuente de los **registros nuevos** (`Profile.SourceLanguage`). Cambiar el orden después no reetiqueta nada que ya exista: cada fila de precio guarda su moneda (§4) y cada registro traducible guarda su `source_language` (§5).

| Columna en `branches` | Tipo (#3059) | Regla |
| --- | --- | --- |
| `country_code` | `varchar(2)` `NULL`, `branches_country_code_chk` | ISO 3166-1 alfa-2 en mayúsculas; ver «Forma del país». |
| `currency_codes` | `jsonb` `NULL`, `branches_currency_codes_chk` | `NULL` = hereda las monedas del país; si se da, lista no vacía (`[]` inválido, A1). |
| `language_codes` | `jsonb` `NULL`, `branches_language_codes_chk` | `NULL` = hereda los idiomas del país; si se da, lista no vacía (`[]` inválido, A1). |
| `profile_revision` | `bigint NOT NULL DEFAULT 1`, `branches_profile_revision_trg` | La sube la base; `1` en el alta. |

### 2.2 Catálogo `region` (kernel, PR #717)

| Pieza | Referencia (`region/`) | Contrato |
| --- | --- | --- |
| `Country{Code, Name, Flag, TaxIDName, Currencies, Languages}` | `region.go`, tipo `Country` | `Currencies` y `Languages` son los conjuntos **permitidos**; `[0]` es el de omisión. |
| `Lookup(code)` / `All()` | `region.go` | Insensible a mayúsculas y espacios; devuelve copias. |
| `ResolveProfile(country, currencyOverrides, languageOverrides)` | `region.go`, con `narrow` | Override `nil` hereda; si se da, debe ser subconjunto sin duplicados y conserva el orden. Valida cada moneda contra `money.ISO`. **Hoy** `narrow` también hereda con un override no `nil` vacío (`len(override) == 0`); con A2 (**propuesto**) eso es `ErrEmptyOverride` (§2.1, «Representación de “hereda”»). |
| Errores tipados | `region.go`: `ErrUnknownCountry`, `ErrCurrencyNotAllowed`, `ErrLanguageNotAllowed`, `ErrDuplicate`; `ErrEmptyOverride` **propuesto** (A2) | El host los traduce a 422 con el campo afectado. |
| `Profile.DefaultCurrency()`, `SourceLanguage()`, `TranslationsEnabled()` | `region.go`, tipo `Profile` | `TranslationsEnabled` = más de un idioma. |
| `NormalizeLanguage(tag)` | `region.go` | Único normalizador de **claves** de idioma en Go (C4). `i18n.normalizeLang` sigue aparte porque conserva la región para los catálogos de mensajes. |
| Datos | `countries.json`, embebido con `go:embed` desde `countries_data.go` (`mustLoadCountries`) | 130 países, una moneda por país; 32 con más de un idioma. MX: `["MXN"]`, `["es"]`. US: `["USD"]`, `["en","es"]`. |

El kernel solo valida y resuelve: Ops guarda las columnas, llama `ResolveProfile` al escribir la sucursal y al resolver cada llamada, y nunca acepta un perfil enviado por el cliente.

### 2.3 Reglas

- **Traducciones solo si la sucursal tiene más de un idioma.** Cuenta el perfil **resuelto** (`Profile.TranslationsEnabled`, más de un idioma), no la columna: una sucursal US con `language_codes` `NULL` hereda `["en","es"]` y traduce; una US con `["en"]` explícito no; una MX no puede llegar a dos idiomas porque su país solo permite `["es"]`. Con un idioma, el control ES / EN no aparece y un parche de traducción responde `ErrNotMultilingual` (PR #719, `translations/translations.go`).
- **El control también exige que el idioma fuente del registro siga en el perfil.** Ops pasa siempre `Options.Source` = `source_language` del registro (§5), nunca vacío: con `Source` vacío, #719 toma `Locales[0]` (comentario del campo `Source` de `Options`), y reordenar los idiomas de la sucursal reetiquetaría en silencio la fuente de los registros existentes. Si el `source_language` de un registro ya no está en el perfil, `Options.AllowedLocales` devuelve vacío («Fail closed: a source language the destination does not offer…») y el parche responde `ErrNotMultilingual`. La interfaz muestra el control solo cuando `TranslationsEnabled` es verdadero **y** el idioma fuente del registro está en `Profile.Languages`; en otro caso el registro se presenta al operador, que decide con una operación explícita, nunca automática.
- **Sin conversión implícita de moneda.** Ninguna ruta convierte un importe a otra moneda para cobrarlo. Una moneda fuera del país (USD en MX) no se admite por omisión; el gancho de excepciones está documentado y sin implementar en `docs/region.md` (§«Excepciones») y `region/doc.go` (PR #717) y es la decisión abierta D-A3.
- **Cambiar el perfil con operaciones abiertas** (carritos, pedidos sin cobrar, cotizaciones) requiere la transición explícita que ya pedía el RFC del 28 (§4, fila «Destino comercial»). Quitar una moneda o idioma que tiene filas de precio o traducciones las conserva y las deja fuera de uso; no las borra.

## 3. Dueño general de datos

### 3.1 Contrato en el contexto

Diseño en el kernel PR #721 (borrador, rama `feat/owner-scope`, apilado sobre #718), `dynamic/owner_scope.go`, tipo `OwnerScope`.

| Campo de `dynamic.OwnerScope` | Significado |
| --- | --- |
| `Mode` | `legacy` (`OwnerModeLegacy`, o vacío): organización no inscrita, no-op total. `tenant` (`OwnerModeTenant`): aplicar `Read` y `Write`. |
| `Write` | Dueño con el que se estampan las altas. Obligatorio para escribir en modo `tenant`. |
| `Read[]` | Conjunto cerrado de dueños visibles: el propio más los espacios compartidos autorizados. Vacío = no se ve nada. |
| `Revision` | Revisión de autorización con la que el host resolvió el alcance. El kernel la transporta para cachés, idempotencia y jobs; no la interpreta. |

El host lo fija con `WithOwnerScope`; el kernel lo lee con `OwnerScopeFromContext`. Es el mismo patrón que `EntityScope` (RFC 0001), que el host WASM ya deriva al empezar cada invocación (kernel `main`, `runtime/wasm/entity_scope.go`, comentario «Entity wall» y `Host.withEntityScope`). Se reutiliza esa fontanería para el dueño en vez de crear otra.

**Quién es el dueño.** En modo Independiente, el dueño de todas las filas de un addon es la sucursal. En modo Compartir, para un addon compartido, el dueño es el espacio de datos del grupo (RFC del 28, §4 «Espacio de datos»). El kernel no distingue sucursal de espacio: solo ve UUIDs.

### 3.2 Composición en `dynamic.New`

- `Config.EnableOwnerScope` compone `OwnerScoper{Inner: cfg.Scoper}` sobre el scoper del host. Apagado (por omisión) el motor se comporta igual que hoy.
- `Config.RequireOwner` es obligatorio cuando el host habilita el dueño (C1). Una llamada sin `OwnerScope` no ve filas con dueño y no puede escribirlas (`ErrOwnerScopeRequired`, que envuelve `ErrForbidden`). Un host con organizaciones legacy pasa `Mode: legacy` explícito.
- `MarketScoper` vuelve a ser composición opcional del host (PR #718). Un host puede componer ambos durante la migración; el orden es `OwnerScoper{Inner: MarketScoper{Inner: host}}`.

### 3.3 Columna gestionada, estampado e inmutabilidad

- **`data_owner_id uuid` + índice** en toda tabla con `organization_id` cuyo `Model.scope` efectivo sea `tenant` o `merchant` (incluye el silencio; `Model.OwnerManaged()`). `scope: group` no lleva columna. La materializa el kernel con la misma decisión del host (`DDLOptions.DataOwnerColumn`, PR #721, `dynamic/audit.go`, `dataOwnerWanted`). Sin `EnableOwnerScope` no se añade ninguna columna. **Ningún addon declara ni migra `data_owner_id`**: la columna, su índice y su filtro son del kernel. Lo que hoy contradice esta regla está en C6.
- **Estampado en Create.** El kernel escribe `Write`. Si el cliente envía `data_owner_id`, responde `ErrOwnerImmutable` (envuelve `ErrInvalidInput`).
- **Inmutable en Update.** Un update ordinario no puede cambiarlo. Reasignar dueño solo ocurre en los planes de copia, desvinculación o unión (§6.3), que son operaciones del host con auditoría.
- **Hijos heredan del padre.** Un hijo inline nace con el dueño del padre, no con el de la llamada (`withOwnerInherit`, `dynamic/owner_scope.go`).
- **Filas sin dueño.** En modo `tenant`, `data_owner_id IS NULL` no es visible. El relleno de lo existente lo hace el host al inscribir la organización (§9).

### 3.4 Integridad de referencias y unicidades (propuesto, no cubierto aún)

PR #721 declara explícitamente que no cubre esto (comentario de paquete de `dynamic/owner_scope.go`, línea «no cubre»: FK cruzadas, unicidades con dueño, WASM/`db_query`, importaciones y jobs).

- **FK al mismo dueño, en la transacción de escritura.** Para cada referencia a una tabla con dueño: el dueño de la fila referida debe estar en `Read`; si la referencia es a un hijo compuesto, debe ser igual al dueño del padre. La lectura se hace con `FOR KEY SHARE` en la misma transacción. Una fila ajena y una inexistente producen la misma respuesta. Las referencias a modelos de otro addon respetan la membresía de ese addon (RFC del 28, §4).
- **Unicidades con dueño.** Una clave comercial local (SKU, código, folio) pasa a `(organization_id, data_owner_id, …)` con `NULLS NOT DISTINCT`. Así las filas legacy, con dueño nulo, siguen colisionando entre sí exactamente como hoy. Condición: Postgres 15 o superior en cada despliegue que active el modo.

### 3.5 WASM: `data_query`, `data_mutate`, `data_batch`

Los tres pasan por el host del kernel (kernel `main`, `runtime/wasm/capabilities.go`, exportaciones `data_query`, `data_mutate` y `data_batch`). Al empezar la invocación el host deriva el `OwnerScope` igual que el `EntityScope` y lo aplica en lectura, estampado, inmutabilidad y verificación de referencias con la misma regla que el motor dinámico. El dispatcher de eventos reproduce el alcance persistido del evento, no uno nuevo.

### 3.6 `db_query` y `db_exec`: RLS forzado por dueño

**Decisión tomada.** `db_query` admite SQL escrito por el addon; su defensa hoy es una lista de solo SELECT (`validateSelectOnly`), un análisis con libpg_query (`extractRelations`) y `SET LOCAL search_path` (kernel `main`, `runtime/wasm/dbquery.go`, comentario «Defense in depth» de `executeDBQuery`). Ninguna de esas capas conoce al dueño. Se añade, en tablas con dueño de una organización inscrita:

```sql
ALTER TABLE <t> ENABLE ROW LEVEL SECURITY;
ALTER TABLE <t> FORCE ROW LEVEL SECURITY;
CREATE POLICY rls_owner ON <t>
  USING (current_setting('app.owner_mode', true) = 'legacy'
         OR data_owner_id = ANY (string_to_array(current_setting('app.owner_read', true), ',')::uuid[]))
  WITH CHECK (current_setting('app.owner_mode', true) = 'legacy'
         OR data_owner_id = nullif(current_setting('app.owner_write', true), '')::uuid);
```

- El host fija `app.owner_mode`, `app.owner_read` y `app.owner_write` con `set_config(…, true)` en la misma transacción que `search_path`, como ya hace `SetRequestOrg` (`dynamic/schema.go`) con `app.current_org`. Sin ajuste, la política evalúa a falso: cero filas (fallo cerrado).
- Aplica igual a `db_exec` (exportación `db_exec` en `capabilities.go`), que es la ruta de escritura con SQL del addon.
- Reutiliza el generador existente `rlsStatements` (`dynamic/schema.go`), que hoy instala `rls_org_isolation` con `ENABLE` y sin `FORCE`.
- **Condición:** el rol de base de datos con el que Ops se conecta no puede ser dueño de las tablas ni superusuario ni tener `BYPASSRLS`. `FORCE` alcanza al dueño, pero un superusuario o `BYPASSRLS` saltan cualquier política. Si hoy el rol de Ops es dueño de las tablas, separar roles es requisito previo.
- **Consecuencia:** con `FORCE`, toda conexión de ese rol a esas tablas necesita los ajustes, no solo `db_query`. El host los fija en una devolución de llamada de transacción común. Es parte de la evidencia de §9.

### 3.7 Idempotencia, jobs y cachés

- **Idempotencia con namespace por destino.** El middleware separa claves por `Config.UserKey` o, si falta, por IP, y las combina en `compositeKey` (kernel `main`, `idempotency/middleware.go`). Se reutiliza ese gancho: el host compone `UserKey` = usuario + organización + sucursal de actuación. No se añade un campo nuevo; si tres hosts repiten la composición, se extrae a un ayudante del paquete.
- **Jobs.** `outbox.Job` solo persiste `OrgID` (kernel `main`, `outbox/job.go`, tipo `Job`). Se propone persistir además sucursal, dueño de escritura y revisión. Al ejecutar, el worker vuelve a resolver el alcance para esa (organización, sucursal). Si la revisión cambió y la autorización ya no cubre la operación, el job termina con un código de error y nunca se ejecuta con un alcance más amplio.
- **Cachés.** Toda clave incluye organización, sucursal, dueño y revisión, como exige el RFC del 28 (§5.5). Ops PR #2492 ya indexa `modalCache` por modelo y sucursal efectiva (`frontend/src/stores/metadata-cache.ts`). Le falta la revisión: un cambio de perfil o de autorización con la misma sucursal reutilizaría la entrada. El caché de destinos de Ops #2495 (`DomainResolver`, sección «CACHES») invalida por eventos solo en la réplica local y converge por TTL en las demás; para el perfil, la clave lleva `profile_revision`.

### 3.8 Fallo cerrado

| Situación | Resultado |
| --- | --- |
| Host con dueño habilitado y sin `OwnerScope` en la llamada | Cero filas en lectura; 403 en escritura. |
| `Mode: tenant` y `Read` vacío | Cero filas. |
| `Mode: tenant` sin `Write` | 403 en cualquier alta. |
| Tabla con columna de dueño que no se puede resolver (alias, subconsulta) | La consulta falla; nunca se ejecuta sin predicado (`statementTable` y `applyOwnerPredicate`, `dynamic/owner_scope.go`). |
| Ajustes de RLS ausentes en la transacción | Cero filas (§3.6). |
| Job con revisión vencida | No se ejecuta (§3.7). |

## 4. Precio

| Regla | Detalle |
| --- | --- |
| Importe + moneda | Todo precio se guarda y se transporta con su código ISO 4217. La UI muestra el código al lado del importe (RFC del 28, §6). |
| Lista `tenant_base` por moneda | Por cada dueño y cada moneda del perfil existe una lista de precios de tipo `tenant_base`. Se reutilizan `PriceList`, `PriceListItem` y `PriceListVariantItem` del addon `customers` (RFC del 28, §3); no se crea otro modelo de oferta. El operador captura un único campo «Precio (MXN)» por moneda. |
| `Product.unit_price` como espejo temporal | `unit_price` (addons `packages/products/manifest.json`, modelo `Product`) refleja la fila de la moneda por omisión (`Profile.DefaultCurrency()`) en la misma transacción. Es de solo lectura para el operador en modo tenant y existe para los consumidores que aún lo leen. Se retira cuando ninguno lo lea. |
| Falta la fila | POS y tienda **bloquean la venta** de ese artículo en esa moneda e indican qué configurar. No toman `unit_price`, otra moneda ni el precio de otra sucursal. |
| Modo `converted` | Prohibido en tenants. Sigue existiendo para legacy (`MarketPricingConverted`, Ops `backend/services/market_pricing_status.go`). |
| Descuentos | Por sucursal (dueño), como el resto de los datos (§8.1). |

## 5. Traducciones

| Pieza | Referencia (PR #719) | Contrato |
| --- | --- | --- |
| Declaración por columna | `manifest/v3/types.go`, campo `Column.Translatable`; alias `Model.TranslationFields`; conjunto efectivo `Model.TranslatableFields()` (`manifest/v3/scope_validate.go`) | `columns[].translatable: true` sobre `text` o `varchar`. Alias de compatibilidad: `models[].translation_fields`. El modelo necesita una columna `translations jsonb`. |
| Parche | `translations/translations.go`: `Patch`, `Options`, `Apply` | `translations.Apply` con omitir (sin parche), actualizar (`Value`) o borrar (`Delete`). `Expected` es lo que vio el cliente; si difiere, `*ConflictError` con código `translation_conflict` (`CodeConflict`), campo, idioma y valor actual (409). Todo o nada. |
| Errores de política | `translations/translations.go` | `LocaleNotAllowedError`, `FieldNotTranslatableError`, `ErrNotMultilingual`, `ErrInvalidPatch`, `ErrInvalidStored` (422). |
| Idioma fuente por registro | propuesto | Cada registro traducible guarda `source_language`, fijado al crear con `Profile.SourceLanguage()`. Se pasa siempre como `Options.Source`, nunca vacío (§2.3). Cambiar después los idiomas o su orden no reetiqueta registros existentes. El idioma fuente nunca se parchea. |
| `translations` protegida | propuesto | En modo tenant la columna `translations` no se escribe con un update ordinario, un import ni un CSV que traiga el JSON completo. Solo se modifica con parches. Esto cierra el riesgo de sobrescritura que el RFC del 28 dejó abierto (§9, «Limitaciones del piloto»). |
| Idiomas permitidos | §2.3 | Los de `Profile.Languages`, normalizados con `region.NormalizeLanguage` (C4). |

## 6. Alta de sucursal

### 6.1 Elección explícita

| Modo | Qué hace | Por omisión |
| --- | --- | --- |
| **Independiente** | La sucursal no comparte datos ni addons. Empieza sin módulos de negocio; el administrador instala lo que necesite. Todas sus filas tienen como dueño a la sucursal. | Sí |
| **Compartir addons completos** | El administrador marca addons completos; cada uno pide un grupo y un permiso de edición (RFC del 28, §4 y §6). Los addons no marcados se comportan como en Independiente. | No |

El país, las monedas y los idiomas se eligen **en el mismo paso** que el nombre y el código, con `region.All()` como catálogo y los overrides limitados a lo que el país permite. Cada lista tiene dos estados explícitos: «Hereda del país» (se envía `null`) o una lista no vacía; vaciar la lista sin elegir «Hereda del país» es un error de validación del formulario y, si llega al servidor, un 422 (§2.1, «Representación de “hereda”»). Los endpoints ya existen en la rama de Ops PR #2477 (`backend/appserver/server.go`): `GET /organization/branch-tenancy/create-options`, `GET /organization/branch-tenancy/preview/:branch` y `POST /organization/branch-tenancy/branches`. Se amplían con el perfil de país; no se crean otros. En una organización inscrita, un alta sin país explícito se rechaza (422); el país por omisión del trigger de #3059 (§2.1) no sustituye la elección del operador.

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
| Por dominio | Ops PR #2495 (borrador), migración `backend/database/migrations/20261129120000_org_domain_branch_destination.sql` | `org_domains.branch_id`: destino por omisión del dominio. `NULL` = el dominio no declara destino (legacy, solo sin selector: C7). |
| Por prefijo | misma migración | `org_domain_paths(domain_id, path_prefix, branch_id, active)`, único por `(domain_id, path_prefix)` entre filas vivas (`idx_org_domain_paths_domain_prefix`). Varios destinos en un dominio (`/mx`, `/us`). Sin FK a `branches`: la pertenencia de la sucursal a la organización del dominio se valida al guardar (`BeforeSave` de `OrgDomain` y `OrgDomainPath`) y en cada resolución. |
| Destino inválido | PR #720 | Selector explícito desconocido = `ErrDestinationUnknown` (404 `destination_not_found`); inactivo = `ErrDestinationInactive` (409 `destination_inactive`); configuración ilegible = `ErrDestinationUnavailable` (503 `destination_unavailable`, **propuesto** en #720, C11). **Nunca hay fallback** al destino por omisión ni al mercado (`runtime/apiroute/gateway.go`, comentario de `BranchResolver` y `Gateway.resolveBranch`). Estos códigos son la única fuente; Ops y el SDK los reutilizan (C11). |
| Gateway | PR #720 | `apiroute.Branch{ID, Code, OrgID}` y `Principal.Branch` (`route.go`), `BranchResolver` y `WithBranchResolver` (`gateway.go`), `WithDestinationHeader` (`fiber.go`) y `Request.Branch` en el envelope WASM (`envelope.go`). Convive con `MarketResolver` hasta retirarlo. Ops implementa esta interfaz tal cual (C12). |
| Cliente de tienda | SDK PR #1676 (borrador) | `@asteby/storefront` `destination`: `resolveDestinationFromUrl` solo calcula el **selector** (host y prefijo) contra la lista que publica Ops. La autoridad sigue siendo Ops. Un segmento de ruta que no es prefijo conocido no es un selector y cae al destino sin prefijo del dominio o, si todos llevan prefijo, al `default_destination` del perfil si es de ese dominio; si ninguno corresponde, error. Un selector explícito (`X-Storefront-Destination`, `DESTINATION_HEADER` en `client.ts`) desconocido para el servidor es error, sin respaldo. Con `destination`, el cliente ignora `market`, que queda como alias para servidores que aún no publican destinos. |
| Instantánea del destino | kernel PR #723 (borrador, sobre #717) | Paquete `destination`: `Destination` inmutable (`New`, `Validate`) con país, moneda, idioma y `profile_revision` para correos y documentos. Reutiliza `region` (`Lookup`, `ResolveProfile`, `NormalizeLanguage`) y `money.ISO`. |
| Perfil público | **propuesto** (el SDK #1676 ya lo consume como `sf.destinations.profile()`) | `GET /storefront/destinations`: por destino, selector (dominio o prefijo), código de sucursal, país, monedas, idiomas, moneda por omisión, idioma fuente y `profile_revision`. Sin UUIDs internos. Respuesta con `ETag` derivado de las revisiones **y** de los perfiles resueltos (§2.1, «Revisión y catálogo»), para que un cambio de catálogo en una sucursal que hereda también invalide; `If-None-Match` responde 304. |
| Cookies | **propuesto** | `sf_cart` y `sf_customer` son **por destino**: `Path` igual al prefijo cuando el destino es por prefijo y cookie de host en otro caso. El servidor ata cada valor a (organización, sucursal); un valor presentado en otro destino se trata como inexistente. |
| `hreflang` | **propuesto** (el SDK #1676 ya lo calcula en `alternateLinks` con alternos confirmados) | Solo con alternos confirmados: el servidor emite un alterno cuando el destino alterno está activo y el mismo recurso es visible allí (su dueño está en el `Read` de ese destino). Nunca se infiere por SKU ni por nombre. |
| Caché de borde | PR #720, `docs/apiroute-branch-resolver.md` | El selector entra en la clave o `Vary`, igual que el dominio; el adaptador Fiber con `WithDestinationHeader` ya añade esa cabecera a `Vary`. |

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
| «Hereda» se representa solo con `NULL`; `[]` es un error de validación en base, Ops y kernel, nunca se normaliza a `NULL` | Fallo cerrado y una sola representación. Convertir `[]` en «hereda» amplía el conjunto sin que nadie lo pida; «ninguna» no es un valor posible (§2.1, C10, A1–A3). |

### 8.2 Abiertas

| # | Decisión | Opciones y qué la desbloquea |
| --- | --- | --- |
| D-A1 | Traducción de variantes | Declarar `translatable` en columnas de `ProductVariant` o heredar del producto. Requiere inventario de qué textos de variante se muestran en tienda. |
| D-A2 | Renombrar `capability.Market` a `Region` | Las capacidades se seleccionan hoy por mercado (kernel `main`, tipo `capability.Market` con `Code` y `Countries`; `docs/capabilities-commerce.md`, §«Resolución por mercado», que `docs/capabilities-region.md` reutiliza). Renombrar sin romper contratos publicados exige alias y ventana de compatibilidad. |
| D-A3 | Excepciones de moneda por país (USD en MX) | Gancho documentado y no implementado en `docs/region.md` y `region/doc.go` (PR #717). Decidir si las aporta el host por organización o el catálogo. |
| D-A4 | Migración de carritos abiertos | Al pasar cookies a destino, invalidar los carritos actuales o migrarlos a la sucursal del dominio. Depende del volumen observado en el ensayo de God's. |
| D-A5 | `Customer.external_id` único por organización | Hoy `(organization_id, external_id)` (C9). Pasar a `(organization_id, data_owner_id, external_id)` o conservarlo si las integraciones externas lo exigen único en la organización. |
| D-A6 | Secuencias de folio por dueño | `metacore_sequences` se indexa por `(org_id, scope_value, model, seq_key)` (kernel `main`, `dynamic/sequence.go`, `SequenceRecord`). Decidir si `scope_value` lleva el dueño por omisión en tenants o si la serie fiscal es del merchant. |

### 8.3 Puntos de acción del perfil de país

Derivan de C10 y de la regla de §2.1. Cada uno nombra dónde se hace y cómo se comprueba; ninguno está aplicado en las cabezas verificadas de §10. Mientras falte uno, el PR que lo tiene asignado no se fusiona.

| # | Dónde | Cambio | Comprobación |
| --- | --- | --- | --- |
| A1 | Addons #3059 | `branches_currency_codes_chk` y `branches_language_codes_chk` añaden `jsonb_array_length(…) > 0`. Se corrigen el comentario de cabecera de `008_branch_country_profile.up.sql`, `.changeset/locations-branch-country-profile.md`, `packages/locations/docs/DEVELOPMENT.md` y la ayuda de `currency_codes` y `language_codes` en `packages/locations/locales/es-MX.json` y `packages/locations/locales/en-US.json` («Sin valor = las del país»; una lista vacía no se admite). La migración 008 no está publicada (el PR es borrador), así que se corrige en su sitio y no con una 009. | `TestCountryProfileMigration` comprueba que `'[]'` en cada lista falla con `check_violation` en los dos esquemas, en lugar de afirmar que es válido. |
| A2 | Kernel #717 | `narrow` distingue `nil` (hereda) de un override no `nil` vacío, que devuelve el nuevo `ErrEmptyOverride`; `docs/region.md` documenta la regla. `destination.Validate` (#723) **conserva** su propia comprobación `len(f.Languages) == 0`: pasa los idiomas de la instantánea como override y una instantánea necesita idiomas explícitos, así que un `nil` ahí no puede heredar. No es redundante. | Pruebas de `ResolveProfile` con `nil` (hereda) y `[]string{}` (`ErrEmptyOverride`) en monedas e idiomas. |
| A3 | Ops (endpoints de alta y edición de sucursal de #2477, §6.1, y el paso de inscripción de §9.3) | El decodificador distingue campo ausente o `null` (escribe `NULL`) de `[]` (422 con el campo, sin escribir). Ninguna ruta convierte `[]` en `NULL`. `Options.Source` siempre es el `source_language` del registro. Las cachés del perfil resuelto usan revisión y perfil resuelto como clave. | Prueba de §9.2, fila «Perfil de país». Sin PR todavía. |
| A4 | Addons #3059 | `branches_default_country` (trigger de alta existente) fija `NEW.profile_revision := 1`. | `TestCountryProfileMigration`: un `INSERT` con `profile_revision = 7` queda en `1`. |
| A5 | SDK (formulario de sucursal) | El campo de lista ofrece «Hereda del país» (`null`) como estado explícito; vaciar la lista sin elegirlo es un error del formulario, no una herencia. | Prueba del componente. **No verificado**: cómo serializa hoy `display: tags` una lista vacía. Sin PR todavía. |

## 9. Migración y criterios de activación

### 9.1 Fases

| Fase | Contenido | Salida |
| --- | --- | --- |
| F0 | Kernel con #718 publicado; Ops sube a esa versión. | Ninguna fila nueva recibe `markets` implícito. |
| F1 | Kernel: `region` (#717, con A2), traducciones (#719, con C4), `BranchResolver` (#720, con `ErrDestinationUnavailable` de C11), dueño (#721, con C1, C6 y §3.4–§3.7), instantánea de destino (#723). | Pruebas unitarias y de Postgres de cada pieza; CI verde en cada PR. |
| F2 | Addons: `locations` con columnas de país (#3059, con A1 y A4 de §8.3); retirar `data_owner_id` declarado por addons (#3050, C6); `products` y `customers` con `translatable`, lista `tenant_base` y unicidades con dueño; congelar el contrato de mercado (#3060); idioma de correo desde el perfil (#3062, C13). | Manifiestos validados por el kernel nuevo; aviso `scope_legacy` atendido; ningún manifiesto declara `data_owner_id`. |
| F3 | Ops: perfil de país en alta y sesión (A3; formulario del SDK, A5), `OwnerScope` en todas las rutas, retirada del filtro propio de dueño (C6), destinos de tienda con los errores y la interfaz del kernel (C7, C11, C12). | Evidencia §9.2 en una instalación de ensayo. |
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
| Agente | Las herramientas de búsqueda y lectura respetan el alcance de la sesión. Hoy hay contención en Ops PR #2493 (`backend/services/agent/product_search.go`, `SearchProductsTool.enrich` con `services.ApplyDataScope`). Esa contención se sustituye por `OwnerScope` y no se extiende. |
| Tienda | Catálogo, carrito, checkout, webhook, envío, cancelación y reembolso por destino; selector inválido = error, también en un host sin destinos (C7); cookie de otro destino = inexistente; `hreflang` solo con alternos confirmados. |
| Precio | Falta de fila bloquea la venta en POS y tienda; `converted` rechazado en tenant. |
| Traducciones | Con un idioma no hay control ni parche; con dos, conflicto tipado y borradores conservados. |
| Perfil de país | `[]` en monedas o idiomas rechazado por la base (A1), por `region.ResolveProfile` (A2) y por la API de Ops con 422 (A3), y en ningún caso guardado como `NULL`; `null` o campo ausente heredan; un país de dos letras fuera del catálogo hace fallar cerrada la resolución; una lista explícita con un valor que el catálogo ya no permite hace fallar cerrada la resolución; `profile_revision` es `1` tras un alta por SQL con otro valor (A4). |

### 9.3 God's Nutrition: `mx`/`us` → MX/US

- **País: la regla de addons #3059** (§2.1, «País por omisión, relleno y esquemas»), sin tabla de códigos escrita a mano. El relleno usa `addon_locations.branch_default_country`: primero `org_markets.countries[0]` del mercado de la sucursal (misma organización, activo y sin borrar; `Countries` es el campo de `OrgMarket` en Ops `backend/models/org_market.go`), después `organizations.billing_country`. Lo que no tiene forma de dos letras queda `NULL`, y el relleno nunca sobrescribe un país ya puesto. Para God's, la verificación previa es que los mercados `mx` y `us` estén activos y tengan `countries[0]` = `MX` y `US`; un mercado inactivo haría caer la sucursal a `billing_country`. Una sucursal que quede en `NULL`, o con un país distinto del esperado, se presenta al operador.
- **Monedas e idiomas: la migración no los rellena** (#3059 deja `currency_codes` y `language_codes` en `NULL`, es decir, hereda del país). El paso de inscripción de Ops compara `org_markets.currency` y `locales` con el perfil del país. Si difieren y son un subconjunto válido según `region.ResolveProfile`, propone el override al operador. Si no son un subconjunto, presenta el caso. Una lista vacía o ausente en `org_markets` no se interpreta (ni como override ni como «hereda»): se presenta también. Ninguna de estas cosas se escribe sin aprobación, y nunca se escribe `[]`.
- Un **mapa de IDs idempotente** (origen, dueño destino, ID destino) permite reejecutar el ensayo. Productos con `markets` vacío o múltiple se copian por sucursal o se resuelven con el negocio (plan de Ops, §5 «Asignación»).
- Prerrequisitos de datos: traspasos atómicos (#3058) y conciliación del tránsito (#3061), aplicada solo con aprobación.
- El **corte es por sucursal y con aprobación** explícita, con captura de delta final o pausa de escrituras. Este addendum no autoriza tocar las bases ni los servidores de God's.

### 9.4 Protek y 7Leguas

Sin cambios. Siguen en modo legacy: el host no las inscribe y pasa `Mode: legacy`. No reciben columna de dueño, perfil de país ni destinos hasta una decisión propia.

## 10. Trabajo existente y riesgos

Estado consultado con `gh pr view` el 29 de noviembre de 2026 a las 21:13 UTC. «Cabeza» es el commit en el que se verificaron las citas de este addendum; «último commit» es su fecha. Ningún PR tiene decisión de revisión (`reviewDecision` vacío); en Ops solo se fusionaron #2494, #2500 y #2498, ajenos al diseño (Ops `main` = `9e762111f`). Desde la verificación anterior (18:48 UTC) avanzaron #717 (endurece la carga del catálogo; las citas de `region` se releyeron en la cabeza nueva), #718 (solo una prueba de Postgres y el CHANGELOG), #1674 (C5 reescrito sobre la cabeza nueva) y #1681. «Base» es la rama sobre la que se apila el PR, cuando no es `main`. «CI» resume los checks en ese momento: «sin checks» significa que el repositorio no los ejecuta sobre esa base.

| Repo | PR · rama (base) | Cabeza · último commit | Qué aporta y relación con el diseño | Estado |
| --- | --- | --- | --- | --- |
| Kernel | #717 `feat/region-catalog` | `dee58c09e` · 20:56Z | Paquete `region` (§2.2). Implementa; pendiente A2 (`ErrEmptyOverride`, C10). | Borrador · CI verde |
| Kernel | #718 `fix/market-scope-opt-in` | `c0b983967` · 20:53Z | Revierte lo obligatorio de #716 (fusionado, `v0.333.0`): `MarketScoper` opt-in y sin estampado de `markets`. Implementa F0. | Borrador · CI verde |
| Kernel | #719 `feat/translatable-columns-and-patch` | `90d0652b3` · 17:31Z | `translatable`, `translation_fields`, `translations.Apply` (§5). Implementa; pendiente C4. | Borrador · CI verde |
| Kernel | #720 `feat/apiroute-branch-resolver` | `a887ee16b` · 17:23Z | `BranchResolver`, `Principal.Branch`, errores de destino (§7). Implementa; pendiente `ErrDestinationUnavailable` (C11). | Borrador · CI verde |
| Kernel | #721 `feat/owner-scope` (base #718) | `63d391588` · 17:58Z | `OwnerScope`, `OwnerScoper`, columna gestionada, estampado, inmutabilidad, herencia, `scope_legacy` (§3). Implementa; pendientes C1, C6 y §3.4–§3.7. | Borrador · CI verde |
| Kernel | #722 `docs/rfc-pais-por-sucursal` | este commit | Este addendum. | Borrador |
| Kernel | #723 `feat/destination-snapshot` (base #717) | `5682cb18e` · 18:24Z | Instantánea inmutable de destino, idioma y formato por locale (§7). Implementa. | Borrador · CI verde |
| Ops | #2477 `feat/sucursal-tenant` | `c1cfe02f9` · 28-nov 19:05Z | Alta con compartición de addons completos y filtro de dueño propio del host. Base del trabajo de Ops; su filtro propio entra en conflicto con C6. | Borrador · CI: `backend (go test + vet)` y `ci gate` fallan |
| Ops | #2491 `fix/create-destinations-locales` (base #2477) | `c9de09b2a` · 16:21Z | Normaliza los locales de `create-destinations` con `MarketLanguages`. Contención (C4, C5). | Borrador · sin checks |
| Ops | #2492 `fix/modal-cache-branch-scope` (base #2477) | `8c6d86d00` · 18:25Z | `modalCache` y peticiones de edición por sucursal dueña (cachés por sucursal, §3.7). Contención en el frontend. | Borrador · sin checks |
| Ops | #2493 `fix/id-routes-scope-and-agent-search` | `a4818eb66` · 18:12Z | Alcance en rutas por ID, export y `search_products` del agente. **Contención**: se sustituye por `OwnerScope` (§9.2, fila «Agente»). | Borrador · CI verde salvo `frontend` sin resultado |
| Ops | #2494 `renovate/fiber-+-gorm` | `43f32f5de` · 17:09Z | Actualización de dependencias. Sin relación con el diseño. | **Fusionado** (`7f43cd099`); después se fusionaron #2500 y #2498 (Ops `main` = `9e762111f`) |
| Ops | #2495 `feat/domain-branch-destination` | `dcf6ef3ff` · 17:50Z | `org_domains.branch_id`, `org_domain_paths` y resolución de destino (§7). Implementa; pendientes C7, C11 y C12. | Borrador · CI verde |
| Ops | #2472 `feat/ops-catalog-market-scope` | `344798e58` · 28-nov 00:40Z | Filtros administrativos por mercado. **En conflicto** con el diseño: cerrar o redefinir sobre país y dueño. | Borrador · CI verde |
| SDK | #1668 `feat/sucursal-tenant-modal` | `391ab38d7` · 28-nov 18:25Z | Altas y búsquedas de fitment acotadas a la sucursal elegida. Base de #1674 y #1677. | Abierto, no borrador · CI verde |
| SDK | #1674 `fix/create-destination-locales` (base #1668) | `f714677b9` · 21:04Z | Idiomas del modal solo desde metadata, con `baseLanguage`; sin metadata no ofrece traducción. Contención (C5). Base de #1675. | Borrador · sin checks |
| SDK | #1675 `feat/translatable-field` (base #1674) | `dea234dc9` · 18:10Z | `TranslatableField` y `useTranslationDrafts` (parches con `expected`, `translation_conflict`). Cliente de §5. | Borrador · sin checks |
| SDK | #1676 `feat/storefront-destination` | `293851265` · 16:59Z | Módulo `destination` de `@asteby/storefront` (§7). Implementa el cliente; el contrato de `/storefront/destinations` sigue propuesto; pendiente C11. | Borrador · CI verde |
| SDK | #1677 `feat/create-destination-gate-exports` (base #1668) | `c59e74243` · 17:38Z | Gate de destino solo en altas y exportación de `CreateDestinationBoundary` y `useCreateDestination`. Cliente de §6. | Borrador · sin checks |
| SDK | #1678 `feat/ui-per-file-primitives-native-select` | `8e25d9902` · 17:21Z | Primitivos de UI por archivo y `NativeSelect`. Sin relación con país ni dueño. | Borrador · CI verde |
| SDK | #1679 `feat/storefront-cart-lifecycle` | `1c0ec373d` · 17:58Z | Ciclo de vida del carrito compartido por las tiendas. No toca destino; los carritos por destino (§7, D-A4) se construyen sobre él. | Borrador · CI verde |
| SDK | #1680 `feat/storefront-parity-cli` | `66dd9ed3d` · 17:26Z | CLI de paridad de tiendas (sitemap, `hreflang`, cookies). Herramienta para verificar el corte a destinos sin cambios observables. | Borrador · CI verde |
| SDK | #1681 `feat/storefront-kit-skeleton` | `506ae5d24` · 18:51Z | Esqueleto de `@asteby/storefront-kit`. Sin relación directa. | Borrador · CI verde |
| SDK | #1682 `feat/storefront-react-shared-pieces` | `5612d7a5e` · 18:05Z | Piezas compartidas de `@asteby/storefront-react` (`Money`, `AnnouncementBar`…). Sin relación directa. | Borrador · CI verde |
| Addons | #3050 `feat/addons-sucursal-tenant` | `2a1ef0916` · 28-nov 17:42Z | Dueño por sucursal en fitment y marcas, y búsquedas del POS por sucursal. **En conflicto** con C6: declara y migra `data_owner_id` por su cuenta. | Abierto, no borrador · CI verde |
| Addons | #3058 `fix/inventory-transfer-transit-atomic` | `e8e20dd5e` · 16:55Z | Traspasos atómicos y tránsito sin negativos con `data_batch`. No implementa país ni dueño; es prerrequisito operativo del ensayo de God's. | Borrador · CI: «manifests válidos con el kernel más reciente» falla |
| Addons | #3059 `feat/locations-branch-country-profile` | `51dab0ff7` · 17:29Z | Perfil de país de la sucursal, migración 008 (§2.1). Implementa; manda en lo que lista §2.1 salvo «hereda» y revisión inicial; pendientes A1 y A4 (§8.3, C10). | Borrador · CI: «manifests válidos con el kernel más reciente» falla |
| Addons | #3060 `feat/ci-freeze-market-contract` | `fa0e9f119` · 18:26Z | Guarda de CI con baseline que impide extender el contrato de mercado (F5); la guarda falla cerrada. | Borrador · CI: «manifests válidos con el kernel más reciente» falla |
| Addons | #3061 `feat/inventory-reconcile-transit` (base #3058) | `97673ffc1` · 18:09Z | Conciliación del tránsito dañado con vista previa y confirmación. Prerrequisito de datos del ensayo de God's; se aplica solo con aprobación. | Borrador · sin checks |
| Addons | #3062 `feat/connector-email-reply-to-language` | `9e73b4d9c` · 18:09Z | `reply_to` e idioma por envío; correo del CFDI por catálogo es/en. **En conflicto** con C13: credencial `source_language` paralela al perfil. | Borrador · CI: «manifests válidos con el kernel más reciente» falla |
| Addons | #3063 `fix/fiscal-mexico-scope-mx-only` | `9adbc44ec` · 18:06Z | `fiscal_mexico` factura solo ventas MXN y, si la sucursal declara `branches.country_code`, solo MX (`fiscal_scope.go`, `saleFiscalScope`). Consumidor de #3059; coherente con la fiscalidad por merchant y país. | Borrador · CI: «manifests válidos con el kernel más reciente» falla |
| Local | #90 `fix/local-no-market-hardcodes` | `b13b27583` · 17:22Z | Un solo ayudante de idioma y país de la tienda (`app/lib/shop-region.ts`). Contención; su respaldo a México entra en C13. | Borrador · CI verde |
| Local | #91 `feat/drift-budget` | `e58606e74` · 17:59Z | Presupuesto de deriva de tiendas. Sin relación directa. | Borrador · CI: `storefront` falla |
| Local | #92 `chore/renovate-asteby` | `e60f70a03` · 17:59Z | Configuración de Renovate. Sin relación. | Borrador · CI verde |

| # | Riesgo | Mitigación |
| --- | --- | --- |
| R1 | **Kernel `v0.333.0` ya está publicado con el `MarketScoper` obligatorio** y el estampado de `markets` en cada alta (`dynamic.New` y `Service.Create`). Ops `main` lo fija en `backend/go.mod` (`github.com/asteby/metacore-kernel v0.333.0`; también la rama de #2495) y lo usa hasta subir a la versión que lo revierta (#718). | Publicar #718 y subir Ops primero (F0). Inventariar las filas creadas con `markets` implícito desde la subida a `v0.333.0` antes del ensayo de God's. |
| R2 | El dueño apagado por omisión y sin `RequireOwner` falla abierto (C1). | `RequireOwner` obligatorio al habilitar; prueba de §9.2. |
| R3 | `FORCE ROW LEVEL SECURITY` deja en cero filas a cualquier conexión que no fije los ajustes. | Devolución de llamada común en el host y prueba de todas las rutas antes de activar por tabla. |
| R4 | `NULLS NOT DISTINCT` requiere Postgres 15. | Verificar versión en cada despliegue en el inventario. |
| R5 | Normalizadores de idioma duplicados (C4). | Consolidar antes de fusionar #719. |
| R6 | `data_owner_id` con tres dueños (C6): índices duplicados y columna que el kernel omite porque el manifiesto la declara. | Ajustar #714/#721 y #3050 antes de activar `DataOwnerColumn` en cualquier host. |
| R7 | Errores de destino definidos dos veces, con un código de más en Ops y otro distinto en el SDK (C11), y resolvedor de Ops con otra forma (C12). | Ops y SDK reutilizan los de `apiroute` y su interfaz antes de publicar #1676 y fusionar #2495. |
| R8 | Selector explícito ignorado en hosts sin destinos (C7). | Cambiar `ResolveDestination` en #2495 y cubrirlo en la prueba «Tienda» de §9.2. |
| R9 | Citas que caducan porque los PR siguen avanzando. | Este addendum cita símbolos y registra la cabeza verificada de cada PR; se vuelve a comprobar contra las cabezas vigentes antes de aprobarlo. |
| R10 | Hasta A1 y A2, la base (#3059) guarda `[]` y `region.ResolveProfile` (#717) lo resuelve como «todas las del país» (C10). | A1 y A2 son condición de fusión de #3059 y #717; mientras tanto, la única barrera es el 422 de Ops (A3), y ninguna organización se inscribe sin él. |

**Criterio de aprobación.** Igual que el RFC del 28: una pieza implementada en una rama no habilita un tenant. La etiqueta «sucursal aislada» en producción requiere la evidencia de §9.2 para todas las rutas habilitadas en esa sucursal.
