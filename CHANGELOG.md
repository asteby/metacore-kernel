# Changelog — metacore-kernel

All notable changes to this module are documented here.
Format follows [Keep a Changelog](https://keepachangelog.com/en/1.0.0/).

---

## [Unreleased]

### Fixed
- `textsearch`: un sinónimo puede ser una frase («pastillas de freno = balatas»); se aplica la más larga primero.

### Added
- `manifest/v3`, `viewprofile`, `preset` (**`view_profiles`: plantillas de presentacion por giro, para listas y formularios cortos; ESTRICTAMENTE aditivo y opcional, por eso minor**): clave raiz `view_profiles` (solo `kind: Addon`) = perfil -> `{label?, description?, models}`, y por modelo (`<addon>.<Modelo>`) los bloques `all|table|card|form|detail` con `main` (se ve), `secondary` (a un toque), `off` (apagado), `order` y `rest`. La clave del perfil es abierta; `standard` es la base y `complete` queda reservada al host. Tipos `v3.ViewProfile`/`ViewModel`/`ViewSurface`. Validacion (siempre error): `view_profiles.key|model|field|duplicate|standard_off|required|foreign_block|rest`. Paquete nuevo `viewprofile`, puro: `Resolve(layers, fields)` (gana la ultima capa que nombra el campo; un obligatorio sin default siempre es `main` en el formulario; el campo que controla a otro sube con el; `card_role: hidden` solo entra a la tarjeta si se nombra ahi) y `ValidateModels` para la configuracion del preset o de la empresa. `preset.MergeStrategies["view_profile"]` = merge-patch. Es solo presentacion: no borra datos, no da permisos, no toca DDL, escrituras ni `modelbase`; un manifest sin la clave produce el mismo JSON. Un kernel anterior rechaza el manifest completo: subir primero el kernel del hub y el piso de `kernel` del addon. Doc: `docs/spec/v3/README.md`. Pruebas: `manifest/v3/view_profiles_test.go`, `viewprofile/viewprofile_test.go`, `preset/flatten_test.go`.
- `manifest/v3`, `manifest` (**`visible_for`: visibilidad a nivel organizacion en columnas y secciones de formulario; ESTRICTAMENTE aditivo y opcional, por eso minor**): `models[].columns[].visible_for` y `models[].form_layout.sections[].visible_for` = `{addons?, capabilities?}`, relevante solo si la organizacion tiene ALGUNO de esos addons habilitado o ALGUNA de esas capacidades provista; se combina con `visible_when` por AND. Tipo `v3.VisibleFor` con `SatisfiedBy(addon, capability)` (nil o vacio = se cumple; lista sin resolver = se cumple). El kernel lo valida y lo lleva a `manifest.ColumnDef`/`manifest.FormSectionDef` con el mismo tag; lo resuelve el HOST, nunca el cliente: no se sirve en `modelbase` ni toca DDL o escrituras, y nunca debe ocultar datos existentes. Se rechaza vacio o con claves en blanco/repetidas, en una columna `not_null` sin default (salvo `readonly`) o una seccion que la contenga, en `connectors[]`/`edge_devices[]`, en modo `steps`, en un modelo con `extends` y en `models[].extensions[].columns[]`. Un kernel anterior rechaza el manifest completo: el addon que lo use debe subir su piso de `kernel`. Doc: `docs/spec/v3/README.md`. Pruebas: `manifest/v3/visible_for_test.go`, `manifest/from_v3_visible_for_test.go`.
- `textsearch` (nuevo, sin dependencias, importable desde addons WASM; aditivo, por eso minor): `Singular`, `Widen` (superset para una frase con ILIKE) y sinonimos `ParseSynonyms`/`Synonyms.Apply`. Motivo: en la tienda «balatas» y «discos» no encontraban nada. Ningun comportamiento del kernel cambia.

### Added
- `hub`, `marketplace` (**el cliente del Hub dice que kernel corre y el upgrade rechaza antes de descargar; aditivo, por eso minor**): `hub.Client` manda siempre `runtime=<manifest.HostRuntimeVersion()>` en catalogo, ficha del addon y bundle (`WithHostRuntime` lo fija; vacio = no se envia), asi el Hub solo ofrece la ultima version que ESE host puede correr (incidente 15/16-dic-2026: un OPS con kernel 0.333.0 listaba customers 0.110.0, que exige >=0.343, y «Actualizar todo» fallaba en cada modulo). `core`/`sdk` no se mandan: son del motor/SDK del host, no del kernel. `hub.AddonVersion.RuntimeRange`; `hub.CheckRuntime`, `Client.CheckUpgradeCompat`, `RuntimeSatisfied`, `MinRuntime` y el error tipado `*RequiresNewerKernelError` (`errors.Is(err, hub.ErrRequiresNewerKernel)`, codigo `requires_newer_kernel`). `marketplace.WithHubClient(c)`: `POST /marketplace/upgrade` consulta el requires del catalogo ANTES de bajar el bundle y contesta 422 `{code:"requires_newer_kernel", requires, min_kernel, host_runtime, addon_key, version}`; una caida del catalogo no bloquea el upgrade. Pruebas: `hub/runtime_test.go`, `marketplace/handler_test.go` (`TestUpgrade_RejectsRequiresNewerKernelBeforeDownload`).

- `runtime/schedule` (**los schedules de addons ya no se quedan parados en silencio**): (1) `Register` con el mismo `every`/`do` conserva el ticker en marcha en vez de reiniciarlo (un host que re-registra en cada arranque/instalacion/actualizacion con menos separacion que el periodo dejaba el schedule sin disparar jamas); (2) `SetFireTimeout(d)` acota cada disparo (un handler colgado congelaba el goroutine del job para siempre; sin valor por omision, lo pone el host); (3) estado por job: `Status()`, `ActiveCount()`, `Late(factor)` y `JobStatus.Late`; (4) `Watchdog` (`NewWatchdog`, `Check`, `Run`) reporta por transicion (atrasado/recuperado) los jobs con mas de `factor` periodos (3 por omision) sin iniciar un disparo, para que el host notifique una vez por incidente. Pruebas en `runtime/schedule/status_test.go` (mismo spec no reinicia, sobrevive a Stop/Start, timeout destraba, watchdog atrasado/recuperado).

### Changed

- `dynamic` (**el alcance por mercado vuelve a ser OPT-IN; revierte lo obligatorio de #716, publicado en v0.333.0**): `dynamic.New` YA NO envuelve el scoper del host con `MarketScoper` y `Service.Create` YA NO estampa `markets=[<mercado>]` en las altas (se retiran el envoltorio siempre activo y `stampMarketOnCreate`/`emptyMarketsValue`, ambos no exportados). Motivo: la decision de producto retira el mercado como eje de separacion (la separacion pasa a sucursal-tenant con pais, #717, y dueno de datos `data_owner_id`, #721). Alcance real: para tenants sin `market_code` (Protek, 7Leguas) el estampado ya era no-op porque solo actuaba si la llamada traia mercado, asi que nada cambia; el cambio recae en organizaciones con mercados (Gods, mx/us) y es a proposito. En Gods, las altas que llegan a `dynamic.Create` con `WithMarket` por gateway, agente o acciones vuelven a nacer sin `markets` (como antes de v0.333.0); las del panel de Ops siguen estampandose por las inyecciones del propio Ops, y la lectura sigue filtrada por el scoper de Ops. Si Gods necesita el estampado en gateway o agente durante la transicion, el host lo inyecta de forma explicita, no el kernel. Al subir Ops a esta version hay que corregir sus comentarios que dicen que la ruta del kernel estampa `markets` (`handlers/dynamic.go`, `handlers/market_scope.go`). Se conserva todo lo aditivo y opt-in: `MarketScoper`, `ApplyMarketScope`, `WithMarket`, `WithMarketAccess`/`ApplyMarketAccessScope` (#713) y `ScopeKind.Effective`/`Model.EffectiveScope` (clase declarada, el silencio vale merchant; hoy sin consumidor en tiempo de ejecucion del kernel, no depende del mercado). Un host que quiera el alcance compone `MarketScoper{Inner: …}` y escribe `markets` por su cuenta. Pruebas: `dynamic/market_scope_kernel_test.go` (`TestServiceDoesNotWrapMarketScoperByDefault`, `TestServiceKeepsHostScoperUntouched`) y `dynamic/market_scope_create_pg_test.go` (`TestPostgres_CreateWithMarketDoesNotStampMarkets`, Postgres real: `Service.Create` con `WithMarket` deja `markets` NULL y un `markets` explicito si se escribe; reemplazan las de estampado de #716 porque el comportamiento que probaban se retira).

### Added
- `payments/ledger`, `payments`, `capability` (**libro unico de pagos, fase 1: pagos externos, sucursal, evento `commerce.payments.updated`, estados monotonos y disyuntor; aditivo para quien no usa lo nuevo, con los cambios de comportamiento listados abajo; por eso minor**; guia y lista completa en `docs/payments-ledger-external.md`): (1) `commerce_payments` y `commerce_refunds` ganan `branch_id` y `data_owner_id` (uuid nullable, sin default; indices parciales; hosts con `SkipMigrate` copian el DDL de `Schema`); `Migrate` consulta el catalogo y solo ejecuta el `ALTER`/`CREATE INDEX` que falta, con `lock_timeout` de 5 s. El libro NO importa `dynamic`: el host inyecta `Config.Tenancy` / `Config.WithBranch` (`payments/ledger/dyntenancy` los adapta a `dynamic`) y `Config.TenancyResolver`; un valor explicito solo se acepta si es el del llamado o lo aprueba el resolver (consultado una vez con la pareja rama-dueno), un tenant sin dueno de escritura es `forbidden` (no sella NULL), los webhooks de guests en orgs sin OwnerScope quedan NULL (el host rellena) y dyntenancy no cubre `Config.RequireOwner`; en modo tenant uno distinto se rechaza, y un guest nunca fija sucursal ni dueno; los reembolsos heredan los del pago. (2) `Ledger.RecordExternal` y el contrato host `payments.charge.record` (`Idempotent: false`, se reintenta con el mismo `provider_ref`): registra un cobro iniciado FUERA del libro, nunca llama al proveedor, serializado por documento, idempotente por `(organization_id, provider, provider_ref)` y por `idempotency_key` con `ON CONFLICT DO NOTHING` (otro monto, moneda, documento o canal en el replay = `idempotency_conflict`), moneda y decimales por fila, un documento se paga en una sola moneda (`currency_mismatch` para un pago NUEVO, tambien en `StartCharge`, despues de la rama de replay: replay, already_paid e in_progress contestan como antes), estado normalizado o `provider_status` mapeado solo con palabras inequivocas (`approved`, `complete`, `success`... se declaran en `Config.StatusAliases`, cuyas claves se normalizan), un guest solo puede registrar como su propio proveedor, con la confianza de `Observe` (cualquier estado en un solo paso, `source` forzado a webhook/poll, nunca fija sucursal ni dueno) y sin publicar `confirmed`; publica `commerce.payments.updated`, nunca `confirmed`. El libro todavia NO es la fuente unica de reembolsos (no hay `RecordExternalRefund`, PR aparte). (3) Evento canonico `capability.CommercePaymentsUpdated` (`commerce.payments.updated`, contrato v1, campo nuevo `EventContract.Version`) con la sucursal de la fila; `confirmed` y `refund_created` no cambian. (4) `capability.Breaker` y `Executor.Breaker`: llaves `(provider, capability, org)` configurables, memoria acotada por `IdleTTL`, `OnChange` asincrono, sin salto de llamadas; sin configurar el Executor se comporta igual. (5) Estados monotonos y cambios de comportamiento para hosts existentes: `Observe` publica un `commerce.payments.updated` por cada cambio aplicado (mas eventos); un reembolso/disputa ya no reescribe fee/net/method/card/cash/test_mode; `refund_reversed` y `capture_reversed` ya no se corrigen solos con una segunda lectura de conciliacion (antes `refunded` a `paid` podia aplicarse); un reembolso con total menor al guardado es `stale` y un `Apply` consistente limpia la anomalia previa; en `payments.observe` el `source` de un guest se fuerza a `webhook`/`poll`; `Migrate` falla a los 5 s si la tabla esta retenida; el grant `payments.charge.*` ya incluye `record`; `card.brand/auth_code/entry_mode/type` topados a 64 bytes; `amount_refunded = max(guardado, observado)`; los publicadores del libro corren con `recover`. `payments.AmountFromMinor` (tabla ISO del kernel) y `AmountFromMinorExp(units, exponent)` (el exponente de SU proveedor: Stripe MGA/ISK/UGX/KWD difieren de ISO). Pruebas: SQLite y Postgres real (job `postgres`, paso sin saltos), concurrencia (16 goroutines = 1 fila; RecordExternal vs StartCharge), migracion sobre esquema viejo y con candado retenido, y el libro contra el simulador de `payments/conformance` (CONF-PAYMENTS@1).

- `query`, `manifest/v3` (**filtro global de tablero: periodo, comparativo y sucursales, generico para toda la plataforma; ESTRICTAMENTE aditivo y opcional, un Ops/manifest/SDK viejo da los mismos numeros, por eso minor**): `query.DashboardFilter{preset, from, to, compare, branches, tz, week_start}` con `Validate()` (presets `today|last_7_days|last_30_days|this_week|last_week|this_month|last_month|this_year|custom`; fechas ISO inclusivas; `from<=to`; tope de 400 dias; comparativo `none|previous_period|same_period_last_year`; uuids de sucursal; errores `ErrFilter*` sin corregir nada en silencio) y `query.ResolveWindow(filter, loc, now) (Window, error)`: dias, semanas, meses y anios en la ZONA DEL NEGOCIO convertidos a UTC (un pedido a las 23:30 locales cae en su dia local; DST da dias de 23/25 h; meses 28-31 y bisiestos), previo = mismos dias de calendario contiguos inmediatamente anteriores, `last_month` = mes calendario anterior completo, `same_period_last_year` con 29-feb -> 28-feb. `Window.Apply/ApplyPrevious` escriben la ventana en el spec. Motor: `AggregateSpec.From/To` explicitos `[From,To)` con PRIORIDAD sobre `Range` (solo uno de los dos, o `To<=From`, es error), `WindowField` (columna que acotan en escalar y `group_by`, que no tienen `DateField`) y `Location` (la serie agrupa por dia/semana/mes local, solo PostgreSQL; sqlite devuelve error en vez de agrupar en UTC sin avisar). Sin `From/To` el motor es identico a antes; los tokens `query.range` siguen resolviendose en UTC (`resolveRange`) como atajo del widget y el filtro manda cuando llega. `AggregateResult.Truncated` avisa cuando un `group_by` recorto grupos por el tope 1..24 (antes en silencio). Manifest: `DashboardWidget.params{period_override (defecto true; false = fijo a su query.range), compare[previous_period|same_period_last_year], branch_scope (defecto true), currency auto|by_row}` en las dos copias del schema, validador (errores de coherencia y avisos `[widget_compare_unknown]`, `[widget_period_without_date_field]`; un widget sin `params` no genera nada nuevo), helpers nil-safe `WidgetParams.AllowsPeriodOverride/AllowsBranchScope` y `DashboardWidget.SupportsCompare`; `WidgetCompare.to` admite `same_period_last_year`. Modo «a la fecha» (el delta compara la misma duracion: el 5 de marzo, 1-5 de marzo contra 1-5 de febrero; `Window.ToDate/CurrentToDateEnd/ComparableStart/ComparableEnd`, `ApplyCurrentToDate/ApplyComparable`); `previous_period` en presets de calendario es el periodo de calendario anterior; zona del host validada (`ValidateLocation`: rechaza time.Local, zonas fijas y rutas); columnas tipo date con `AggregateSpec.DateOnly/FromDate/ToDate` y `Window.StartDate/EndDate`; `DashboardWidget.HonoursPeriod()`; tope de 405 dias en series con ventana explicita; desempate estable del top-N; `params.compare` ya no exige `query.range`. Extra sobre lo pedido: presets `this_week`/`last_week` para dar efecto a `week_start`. Ops/SDK: el SDK regenera `manifest-v3.ts` (tygo) y declara `DashboardFilter` a mano; Ops lee el filtro, resuelve con la zona del negocio y aplica `Window.Apply` por widget (ver contrato en el doc). NO cubre: conversion de moneda, `last_hour`/`last_24_hours` en `resolveRange`, aplicacion del alcance de sucursal (lo hace el host). Doc: `docs/dashboard-filter.md`. Pruebas: `query/window_test.go`, `query/aggregate_window_test.go`, `query/aggregate_tz_pg_test.go` (`TestPostgres_AggregateSeriesLocalDays`, Postgres real en el job `postgres`, que exige que no se salte), `manifest/v3/widget_params_test.go`.
- `customerpush` (**Web Push del cliente final de la tienda; paquete nuevo, solo stdlib + `push` + `netguard` + `redact`, ESTRICTAMENTE aditivo, por eso minor**): `Service.Subscribe` (solo con `Session` valida; un endpoint ya registrado con otra cuenta u organizacion se rechaza con `ErrEndpointOwned`, nunca se reasigna), `Unsubscribe` con comprobacion de dueno (ajeno = `ErrNotFound`, sin oraculo), `Deliver` (consentimiento por tipo, dedupe por (tag, suscripcion), tope de transaccionales por pedido/hora, tope de 1 promo/72 h y ventana silenciosa preparados para la fase 2, 404/410 desactivan, 401/403 repetidos desactivan con disyuntor de falla del servidor, payload sin PII y URL relativa), `ValidateEndpoint` (HTTPS de FCM/Mozilla/Apple/WNS, sin IP literal ni puerto raro: SSRF), `WindowLimiter`, interfaces `Store`/`Ledger`/`Sender` (el almacenamiento es del host; `*push.Service` es el `Sender`) y `MemoryStore`. NO reutiliza `push.Service.Subscribe/Unsubscribe` (reasignan dueno y borran sin comprobarlo). Doc: `docs/customerpush.md`. Pruebas: `customerpush/customerpush_test.go`, `push/send_detailed_test.go`. Revision de seguridad: `DedupeKey` (hecho, nunca al navegador) separado de `Tag` (solo agrupa en pantalla); mensajes invalidos y `ErrPayloadTooLarge` son PERMANENTES (`IsPermanent`), tamano medido sobre el JSON serializado y 413 permanente; `Ledger.Claim` atomico con topes (por pedido/hora y nuevo tope por CUENTA y dia); falla de servidor (401/403 masivo) libera el claim y reintenta; endpoint revalidado antes de cada envio; reasignacion de un endpoint solo con prueba de posesion (`p256dh` y `auth`), sin heredar consentimiento; `PurgeAccount` y `PurgeStale`. En `push` (aditivo): `Payload.TTL`/`Payload.Urgency` (por defecto 86400/high, sin cambio) y `Service.SendDetailed`/`Result` con la razon acotada y sin secretos de un rechazo.
- `manifest/v3`, `manifest` (**semillas: `models[].seed.only_if_empty` y contrato de no resurreccion; aditivo, por eso minor**): campo opcional `only_if_empty` (por defecto `false`, en las dos copias del schema, `v3.Seed` y `manifest.SeedDef`, y llevado por `FromV3`) para que el host siembre el modelo solo si la organizacion no tiene ninguna fila (viva o borrada logicamente); evita crear la "Sucursal Principal" de `locations` en organizaciones que ya tienen sucursales. Se documenta ademas que la busqueda por clave de la semilla cuenta las filas con `deleted_at` para no resucitar lo que el usuario elimino (el ejecutor es Ops `AddonService.SeedForOrg`; el kernel no siembra). SDK: regenerar `manifest-v3.ts` (tygo). Doc: `docs/seed-contract.md`. Pruebas: `manifest/from_v3_seed_test.go` (`TestFromV3_CarriesSeedOnlyIfEmpty`).og — metacore-kernel
- `manifest/v3`, `manifest`, `modelbase`, `metadata`, `dynamic`, `relsummary` (**columna de resumen de relacion en la lista: `models[].relations[].summary`**; ESTRICTAMENTE aditivo y sin DDL: una relacion sin `summary` se sirve igual, campos y paquete nuevos, por eso minor): columna virtual del padre que muestra un resumen corto de las filas hijas de una relacion `one_to_many` (productos de un pedido, lineas de una cotizacion). Declaracion `{key, label, template "{quantity} x {product_name}", limit (3, tope 10), order_by, order, separator, read_permission, card_role}`, en las dos copias del schema y validada (relacion one_to_many, clave sin choque, placeholders = columnas del hijo, limites). `metadata` la sirve como columna `relation_summary` (solo lectura, sin ordenar ni filtrar) y `Service.List` la llena con UNA consulta por resumen por pagina (ventana `ROW_NUMBER`/`COUNT OVER` por padre en subconsulta, maximo `limit` filas por padre, total en el mismo recorrido), nunca una por fila. Valor servido: `{items, total, more, text}`. Se lee como lo listaria quien llama sobre el modelo hijo: permiso de lista, alcance de organizacion/sucursal/dueno (`scopeRead`), soft delete, `scope` estatico de la relacion y `read_permission` de columnas del hijo (un placeholder u `order_by` sobre una columna ilegible no da resumen). Falla CERRADO: hijo no instalado, sin acceso, columna desconocida/ilegible, identificador inseguro o error de consulta omiten la clave en toda la pagina y la lista sigue. Paquete nuevo `relsummary` (solo stdlib: limites, gramatica de la plantilla, valor servido). **Los hosts que compilan relaciones a `modelbase.RelationDef` deben copiar `Summary`** (OPS: pendiente). **Superficie publica nueva: `Config.RelatedReadAuthorizer`** (con `PermissionsEnforcedByHost` y sin el hook el resumen falla CERRADO: el hijo no se lee; las columnas del hijo con `read_permission` exigen `ColumnReadChecker`), `Service.FillRelationSummaries(ctx, model, user, fields, rows)` (para listas propias del host, mismas reglas) y `metadata.SummaryColumns/SummaryColumn/AppendSummaryColumns` (para metadata propia). La columna virtual no se puede ordenar, filtrar ni buscar (`query` no la admite: un filtro da `ErrUnknownFilter`, antes 500). La `read_permission` del PROPIO resumen se evalua aunque la columna no este en la metadata y, con permisos del host, exige `ColumnReadChecker` (si no, no se sirve); un resumen cuya clave es una columna fisica se omite; un panico o error del hook cuenta como denegacion (log una vez); el export no ejecuta la consulta del resumen. Plantilla `{col|respaldo}` para NULL; un hijo que se pinta vacio no cuenta en `more`; `through` calificado (`addon.Model`); aviso del validador `[relation_summary_fk_unindexed]` y claves reservadas (`created_at`, `data_owner_id`, ...). Numericos sin locale, fechas en UTC, `Get/Create/Update` sin resumen y relaciones de cardinalidad muy alta leen todos los hijos de la pagina (ver doc). SDK: regenerar `manifest-v3.ts` (tygo). Doc: `docs/relation-summary.md`. Pruebas: `relsummary/relsummary_test.go`, `manifest/v3/relation_summary_validate_test.go`, `dynamic/relation_summary_test.go` (SQLite: sin hijos, muchos hijos, tope, orden, otra organizacion, alcance de sucursal del host, soft delete, columna protegida, sin permiso, fallo cerrado, una sola consulta) y `dynamic/relation_summary_pg_test.go` (`TestRelationSummaryPostgres_*`, Postgres real con alcance de dueno).
- `notifications`, `manifest/v3` (**eleccion de notificaciones por usuario con techo derivado de permisos; contrato opt-in del host, solo stdlib, ESTRICTAMENTE aditivo, por eso minor**): `Filter`/`FilterDetailed`/`FilterMany(ctx, store, Scope{TenantID, BranchID}, reglas, destinatarios)` calcula `capacidad (roles/permisos) ∩ eleccion del usuario ∩ miembro de la sucursal`; solo QUITA destinatarios, deduplica y hace una llamada `Choices`/`Members` y una `Capable` por regla (sin N+1). El techo NO es una tabla de negaciones por rol: cada regla es la capacidad `notifications.<addon>.<key>` (`Capability`) que el host resuelve con `ChoiceStore.Capable` (union de roles RBAC y rol legado; por defecto conceder solo a quien lee el modelo de la regla). FAIL-CERRADO: cualquier error del store devuelve `(nil, err)` envuelto con contexto; usuario sin capacidades conocidas no recibe nada; modo desconocido se niega; `Scope` sin tenant da `ErrNoTenant`. `ErrNotProvisioned` solo lo honra `Choices` (ventana migracion-despliegue; los destinatarios pasan clonados); de `Capable`/`Members` no abre la puerta. Sucursal: `BranchMembership`; con `BranchID` y un store que no la implementa falla cerrado (`ErrBranchUnsupported`). Ids: `<addon>.<key>` partido por el PRIMER punto, ambos `^[a-z][a-z0-9_]{1,63}$` (solo minusculas; no se normaliza), total <= 128; `RuleID`, `SplitRuleID`, `ValidRuleID`, `ValidConcreteRuleID`, `AddonOf`, `IsWildcard`, y `Catalog(manifests)` deriva los ids de `contributions.notifications[].key`. Eleccion unica `UserChoice{Mode all|custom, Rules, Except}`: `all` + `Except` expresa «todo menos X» y las reglas nuevas siguen llegando; `custom` no las activa solas. `Untick`/`Tick`/`Expand`/`FromMuted` validan contra el catalogo vivo, devuelven error (`ErrEmptyCatalog`, `ErrInvalidRule`, `ErrInvalidMode`) sin cambiar la eleccion, `Untick` en `custom` solo expande el comodin del addon de la regla, `Tick(Untick(all,x),x)==all`, y `FromMuted` migra el `is_muted` legado a `all`+`Except` una sola vez. Motivos auditables: `Result.Dropped` (agrupado por etapa) con `ReasonNotMember|NoCapability|NotChosen|InvalidChoice`. `manifest/v3`: aviso `notification_key_invalid` (warn-only en ambos modos, `warnOnlyWindow`) cuando `contributions.notifications[].key` no cumple 2-64 caracteres (el schema ya rechaza puntos, guiones y mayusculas); `ValidNotificationKey`. NO incluye seleccion por canal (push/campana): el JSON queda extensible. Pruebas: `notifications/choice_test.go`, `notifications/choice_helpers_test.go`, `manifest/v3/notification_key_test.go`. Doc: `docs/notification-choice.md`.
- `destination` (**snapshot inmutable del destino de una operacion; paquete nuevo, solo stdlib + `money` + `region`, aditivo, por eso minor**): `Destination` (pais, moneda, idioma elegido, idiomas permitidos, idioma fuente, zona IANA, entidad legal, tienda, contacto, marca, `captured_at`, `profile_revision`) con `New`, JSON estable y `Validate()` cerrado con errores tipados (`ErrVersion`, `ErrIncomplete`, `ErrCountry`, `ErrCurrency`, `ErrLanguage`, `ErrTimeZone`, `ErrStorefront`); `PickLanguage` (etiqueta completa -> idioma base -> idioma fuente del destino, nunca uno global); `FormatMoney` (decimales ISO por moneda, sin asumir `$`) y `FormatTime` (zona del destino) con tablas de locale extensibles y fallback a `en`. No toca runtime/wasm ni apiroute. Guia: `docs/destination.md`. Pruebas: `destination/destination_test.go`.
- `runtime/wasm`, `dynamic` (**dueño de datos `data_owner_id` en las importaciones WASM `data_query`, `data_mutate` y `data_batch`; T2.6; aditivo y OPT-IN, por eso minor**): los guests WASM aplican el MISMO `dynamic.OwnerScope` que viaja en el contexto de la invocación (como `EntityScope`). Lectura: `data_owner_id IN (Read)` en tablas con la columna viva (filas y agregados); `Read` vacío = `1 = 0`. Alta: estampa `Write` y rechaza (`forbidden`) un `data_owner_id` del guest en `data` o `inc`. Edición/borrado: el id se busca dentro de `Read` (uno de otro dueño responde `not_found` igual que uno inexistente) y el dueño no se puede cambiar. `data_batch` sigue siendo atómico. Las tablas hijas sin `organization_id` heredan por la FK al padre. Fallo CERRADO: esquema ilegible o columna no uuid falla la llamada; `OwnerScopeOptions{Require}` hace que una llamada sin alcance no vea ni escriba filas con dueño. Legacy / sin alcance sin `Require` es no-op exacto (sin consultar el esquema). API nueva: `Host.WithOwnerScope(OwnerScopeOptions{Require})` y, en `dynamic`, `ResolveOwnerFilter`/`OwnerFilter` (una sola fuente para «tiene dueño»; `applyOwnerPredicate` ahora la usa). Sin `WithOwnerScope`, un alcance tenant en el contexto igual se aplica. **NO cubre**: `db_query`/`db_exec` (RLS por dueño, PR aparte), FK cruzadas por dueño, unicidades con dueño ni las lecturas internas de las mutaciones (secuencias, snapshots, reglas entre registros). Fallo cerrado si la sonda y el catálogo discrepan sobre `data_owner_id` (el catálogo se consulta siempre en modo tenant; probado con catálogo cacheado y con `search_path`). Pruebas: `runtime/wasm/owner_scope_test.go`, `runtime/wasm/owner_scope_pg_test.go` (`TestOwnerWasmPostgres_*`; el CI las corre por su prefijo y falla si alguna se salta), `dynamic/owner_filter_test.go`. Doc: `docs/data-owner.md`.
- `dynamic`, `manifest`, `manifest/v3`, `installer` (**dueño de datos `data_owner_id`: una sola dimensión aplicada por el kernel a todo modelo; T2.1-T2.3 del plan de tenancy; ESTRICTAMENTE aditivo y OPT-IN del host, por eso minor**): `organization_id` sigue siendo la frontera dura y dentro de ella cada fila tiene UN dueño (sucursal en modo Individual, espacio compartido en modo Compartido); el kernel no sabe qué es una sucursal, la resuelve el host como `EntityScope`. API nueva: `dynamic.OwnerScope{Mode legacy|tenant, Write, Read, Revision}` con `WithOwnerScope`/`OwnerScopeFromContext`, `OwnerScoper{Inner, Require}` (compuesto sobre el scoper del host; cubre todo lo que pasa por `Service.scope`: lista, conteo, get, agregados, opciones, búsqueda, facetas, update, update/delete guardados, validaciones), `ApplyOwnerScope` para SQL escrito a mano, `ErrOwnerScopeRequired` (403) y `ErrOwnerImmutable` (422). **Nada cambia hasta que el host lo habilita**: `Config.EnableOwnerScope` (compone el scoper y activa el estampado) y `Config.RequireOwner` (una llamada sin alcance no ve ni escribe filas con dueño); para el esquema, `DDLOptions.DataOwnerColumn` / `TableOptions.DataOwnerColumn` (+ `SyncSchemaWithOptions`) / `AuditOptions.DataOwnerColumn` (`EnsureAuditColumnsWith`; `EnsureAuditColumns` queda igual) / `StructOptions.DataOwnerField` / `Installer.DataOwnerColumn` (`WithDataOwnerColumn`). Una llamada con `Mode: legacy` o sin alcance (y sin `RequireOwner`) es no-op TOTAL: las organizaciones no inscritas no notan nada. En `Mode: tenant`: `data_owner_id IN (Read)`, `Read` vacío = `1 = 0` (falla cerrado), un dueño ajeno es indistinguible de un ID inexistente, una fila con dueño NULL no se ve (el relleno es del host), la columna se consulta en el esquema de la tabla (no en `current_schema()`) y ante la duda (tabla sin resolver, tipo inesperado, esquema ilegible) la consulta falla en vez de correr sin filtro. `Service.Create` estampa el `Write` y rechaza un `data_owner_id` del cliente; `Update`/`UpdateGuarded` rechazan cambiarlo (reenviar el mismo se descarta en silencio); los hijos inline heredan el dueño del padre, también al editar. La columna gestionada `data_owner_id uuid NULL` + índice `(organization_id, data_owner_id)` se añade con el mecanismo de columnas de auditoría a todo modelo con `organization_id` de clase tenant; es solo catálogo en PostgreSQL 11+ y, en una tabla ya poblada, el índice se crea `CONCURRENTLY` cuando no hay transacción abierta. `manifest/v3`: `Model.scope` acepta `tenant` (por omisión: `ScopeKind.Effective()` de lo no declarado pasa de `merchant` a `tenant`; `merchant` queda como alias heredado con el mismo tratamiento y su validación de `branch_id` intacta); `ScopeKind.OwnerManaged()`, `Model.OwnerManaged()` y `manifest.ModelDefinition.OwnerManaged()` son el único consumo de la clase efectiva (`group` queda fuera); `market`/`shared` se aceptan como legado inerte y la validación emite el aviso `[scope_legacy]` (no falla). Refactor: `qualifiedColumn` extraído de `MarketScoper` (mismo SQL). **NO cubre (siguientes PRs)**: verificación de FK cruzadas por dueño, unicidades con dueño, WASM/`db_query`, importaciones, jobs y tablas de extensión 1:1 (`extends`: sin columna de dueño todavía); tampoco retira nada de mercado.
- `dynamic`, `manifest/v3` (**dueño de datos: endurecimiento tras la revisión de #721**; aditivo): `data_owner_id` se saca SIEMPRE del cuerpo del cliente (Create/Update, también en legacy y antes de la copia de aprobaciones) cuando `EnableOwnerScope` y el campo existen; lectura y escritura deciden «tiene dueño» con la columna viva (campo sin columna: el INSERT lo omite; columna sin campo en modo tenant: falla cerrado); la herencia del padre no llega a los hooks del hijo; aviso `[scope_owner_column]`; las pruebas Postgres se renombran a `TestOwnerScopePostgres_*` y el CI falla si alguna se salta.
- `manifest/v3`, `manifest`, `modelbase`, `dynamic` (**moneda por fila y totales por moneda**; ESTRICTAMENTE aditivo: un modelo sin columna de moneda se sirve y se suma igual que antes; API exportada nueva, por eso minor, sin tag): `models[].currency_field` (columna de texto con el código ISO de la moneda de cada fila; el validador exige que exista y sea texto; ambas copias del schema) viaja en `ModelDefinition.CurrencyField` y `TableMetadata.CurrencyField`. Por convención, sin declararlo vale la columna de texto `currency_code`. `dynamic.DeriveTableColumns` estampa `styleConfig.currency_field` en cada columna de dinero (estilo de celda `currency` sobre tipo numérico) que no traiga `currency_field` ni `currency` fija, DESPUÉS de inferir el estilo y sobre un clon (el `StyleConfig` del manifest no se muta; lo explícito siempre gana). La regla vive solo en Go, en `dynamic/row_currency.go` (`RowCurrencyKey`, `DefaultRowCurrencyColumn`, `ModelCurrencyField`, `IsMoneyColumn`, `StampRowCurrency`, `ColumnCurrencyField`); el cliente solo la lee. Nuevo `Service.AggregateTotals(ctx, model, user, params, []AggregateColumn{Key, CurrencyField}) (AggregateTotals{Totals, ByCurrency}, error)`: una consulta `GROUP BY` por columna de moneda, con todos los alcances del servicio (organización, sucursal/dueño, mercado) y suma decimal exacta (`money`, sin float); claves de moneda `upper(trim())` con NULL y vacío juntos en `""`; una columna de moneda que el usuario no puede leer da `null` sin `by_currency` (falla cerrado). `Service.Aggregate` queda como envoltorio compatible. `GET /data/:model/aggregate` añade `meta.by_currency` (`{<col>:{<ISO o "">:<número>}}`) solo para columnas con moneda por fila; `data[col]` es el valor del único grupo si hay exactamente uno y `null` si no, así un cliente viejo muestra «—» y nunca un total mezclado. NO hay conversión de moneda en ningún punto. Pruebas: `dynamic/row_currency_test.go`, `dynamic/aggregate_currency_test.go` (SQLite y `TestPostgres_AggregateTotalsByCurrency`, que el job `postgres` ejecuta y verifica que no se salta), `manifest/v3/currency_field_test.go`.
- `runtime/apiroute` (**resolución de sucursal en el gateway público, `BranchResolver`**; ESTRICTAMENTE aditivo y simétrico a `MarketResolver`, que no cambia; sin resolver configurado el comportamiento y el envelope son idénticos; API exportada nueva, por eso minor): `Branch{ID, Code}`, `Principal.Branch`, `Inbound.Destination` (selector opaco: el kernel no lo interpreta), `BranchResolver`/`BranchResolverFunc`, `WithBranchResolver`, `WithDestinationHeader` (adaptador Fiber, apagada por omisión), `Request.Branch` (`branch` en el envelope WASM, junto a `market`) y los errores tipados `ErrDestinationUnknown` (404 `destination_not_found`), `ErrDestinationInactive` (409 `destination_inactive`) y `ErrDestinationMismatch` (409 `destination_mismatch`: credencial atada a una sucursal + selector explícito de otra; nunca se ignora el selector). `Branch.ID` es obligatorio (un `Code` solo responde 500) y `Branch.OrgID` opcional (no viaja al envelope) permite al gateway rechazar sucursales de otra organización; `WithDestinationHeader` añade la cabecera a `Vary`. Un destino inválido responde error y nunca cae en silencio a otra sucursal (tampoco un selector sin resultado). Contrato para hosts: `docs/apiroute-branch-resolver.md`. Pruebas: `TestGateway_BranchNoResolverIsIdentical`, `TestGateway_BranchResolution`, `TestGateway_BranchInvalidDestinationNeverFallsBack`, `TestGateway_BranchCoexistsWithMarket`, `TestGateway_BranchBoundVsExplicitDestination`, `TestGateway_BranchOrgAndIDValidation`, `TestHandler_DestinationHeader`, `TestHandler_DestinationHeaderVary`.
- `manifest/v3`, `manifest`, `translations` (**columnas traducibles por metadata y mezcla de parches de traduccion en el kernel**; ESTRICTAMENTE aditivo, `models[].translation_fields` sigue valido y produce el mismo conjunto; campo y paquete nuevos, por eso minor): `columns[].translatable: true` es la declaracion canonica (schema en ambas copias, misma validacion: columna `translations` jsonb y campos text/varchar); `translation_fields` queda como alias de compatibilidad. Helper unico `v3.Model.TranslatableFields()`, que usa `FromV3` para `ModelDefinition.TranslationFields`. Paquete nuevo solo stdlib `translations` (compila en Windows y desde WASM): `Patch`, `Options`, `Apply` (omitir / borrar / actualizar con compare-and-set por `Expected`), `ConflictError` (`translation_conflict`), `LocaleNotAllowedError`, `FieldNotTranslatableError`, `ErrNotMultilingual`, `ErrInvalidPatch`, `ErrInvalidStored` y `Language` (BCP-47 a lengua en minusculas); la politica de idiomas la inyecta el host. Port fiel de `handlers/record_translations.go` de OPS (diferencias en `docs/translations.md`); OPS no se migra todavia. SDK: regenerar `manifest-v3.ts` (tygo). Doc: `docs/translations.md`. Pruebas: `translations/translations_test.go`, `manifest/v3/translatable_test.go`, `manifest/from_v3_translatable_test.go`.
- `region` (**catalogo de paises y perfil de sucursal; paquete nuevo, solo stdlib + `money`, aditivo, por eso minor**): `Lookup`/`All` (130 paises, fuente unica trasladada de Ops, con monedas e idiomas permitidos; el primero es el de omision), `ResolveProfile(country, currencyOverrides, languageOverrides)` (override vacio hereda; si se da debe ser subconjunto sin duplicados y conserva el orden; errores tipados `ErrUnknownCountry`, `ErrCurrencyNotAllowed`, `ErrLanguageNotAllowed`, `ErrDuplicate`; monedas validadas con `money.ISO`), `Profile.TranslationsEnabled/DefaultCurrency/SourceLanguage` y `NormalizeLanguage` (`es-MX` -> `es`). Base para reemplazar el contrato de mercado (`org_markets`; la migracion pendiente en Ops es retirar `system.Countries` y `MarketLanguage`, sin lo cual el catalogo sigue duplicado); BG usa EUR (BGN retirado el 2026-01-01); el catalogo se valida al arrancar (codigo A-Z unico, monedas ISO en mayuscula sin duplicados, idiomas normalizados, sin campos desconocidos); `ErrDuplicate` indica campo y pais; criterio de idiomas «comerciales soportados» con US=[en,es] como excepcion comercial explicita; las excepciones de moneda (USD en MX) quedan como gancho documentado sin implementar. Guia: `docs/region.md`. Pruebas: `region/region_test.go`.
- `support/contract` (**modos de presentacion del embed en `PublicProfile`**; ESTRICTAMENTE aditivo y opcional: un perfil existente sigue valido y se re-codifica igual, `ContractCurrent` sigue en 2; campos y constantes exportados nuevos, por eso minor): `display_mode` (`DisplayFloating|DisplayInline|DisplayPush`, vacio = floating), `inline_target` (selector CSS simple con lista cerrada de caracteres, maximo 120, sin comillas, `<`, `;`, barra invertida ni `javascript:`; solo lo resuelve el loader del cliente), `inline_height` (320-1200), `panel_width` (280-720), `offset` (0-120), `launcher_shape` (`LauncherRound|LauncherRounded|LauncherSquare`) y `launcher_label` (<= 60). Errores agregados en `ProfileErrors`. Fixtures `public_profile_inline` y `public_profile_push`. Pruebas: `TestPublicProfileValidate`, `TestPublicProfileDisplayModes`.
- `support/contract` (**contrato de canales de soporte, WP-15 del diseno de canales**; ESTRICTAMENTE aditivo dentro del contrato v2, `ContractCurrent` sigue en 2, fixtures v1/v2 sin cambios; solo stdlib): `DeskCase.case_id/channel/requester` (`ChannelRef`, `Requester`), `InstanceContext.plan/last_heartbeat`, `CaseView`, `MessageView` y `ProjectEvent` (proyeccion pura de los 6 eventos de callback mas `visitor_erased` a un hilo), `VisitorErasedEvent` y `EventVisitorErased` (evento de mesa), `PublicProfile` con `Validate()` (color, URL https, limites de texto y tamano), `EmbedSessionClaims` y `EmbedSessionPurpose`, ocho codigos de error de canal con su HTTP canonico y razones de `channel_inactive`. Fixtures nuevos: `thread_case`, `thread_message`, `desk_case_opened_channel`, `embed_session_claims`, `public_profile`, `visitor_erased`, `error_channel_inactive`. Pruebas: `support/contract/channels_test.go`.
- `support/dedupe`, `support/contract/contracttest`, `idempotency` (**deduplicación durable de entregas del contrato de soporte**; aditivo, paquetes y método nuevos, por eso minor): `dedupe.New(store, Options{Namespace, TTL, MaxEntries})` es un `contract.DeliveryDeduper` sobre `idempotency.GormStore` (sin tabla nueva: filas `dedupe:<namespace>:<id>` de `metacore_idempotency_keys`), atómico entre réplicas (`INSERT … ON CONFLICT`), con TTL (7 días del contrato por defecto), purga (`Purge`), límite opcional (`contract.ErrDedupeFull`), `Forget`/`Confirm` y un namespace por consumidor para reutilizarlo en otros receptores. `contracttest.RunDedupe` es la suite de conformidad compartida que corre contra `MemoryDeduper` y contra el adaptador GORM. Nuevo `GormStore.CountLive(ctx, prefix)`. Guía y migración de `hubsupport.Deduper` de OPS: `docs/support-dedupe.md`. Pruebas: `support/dedupe/gorm_test.go`, `support/contract/dedupe_conformance_test.go`, `TestGormStore_CountLive`.
- `redact` (**primitivo de redaccion de PII y secretos; paquete nuevo, solo stdlib, aditivo, por eso minor**): `redact.String(s, ...Option)`, `redact.New(...) *Engine` (inmutable, seguro para uso concurrente), interfaz `Redactor`, `Func`, `AsFunc(r) func(string) string` (compatible con `agent.WithHandoffRedactor` sin importar `agent`). Reglas componibles (`Only`, `Without`, `With`, `WithIP`, `WithRule`, `WithMarker`) con marcador tipado `[redacted:<regla>]`: correos, telefonos, tokens/Bearer/JWT/Basic, claves de API y de proveedores, cadenas de conexion, URLs con credenciales o firma, PEM, tarjetas con Luhn, IP opcional, hex y base64 largos. `WithStripControls`, `WithTrim`, `WithMaxInput`, `WithMaxBytes`, `WithMaxRunes` y `TruncateRunes`/`TruncateBytes` (truncado seguro tras redactar). Todo RE2: tiempo lineal, sin backtracking catastrofico. `Legacy()` reproduce byte a byte la lista duplicada de `fleetevents.Redact` (OPS) y `fleet.Redact` (Hub), con prueba de paridad contra una copia de la original y de superconjunto del motor por defecto. Fixtures portables para PHP/TS en `redact/testdata/{vectors,rules}.json` (`go test ./redact -run TestFixtures -update`). Guia de migracion y de portado: `docs/redact.md`. OPS y Hub no se migran todavia.
- `agent` (**puerto opcional `HandoffSink` para `handoff_to_human`, WP-04 del plan de soporte unificado**; aditivo, API nueva, por eso minor): `NewHandoffToHumanTool(opts ...HandoffOption)` (sin opciones = comportamiento identico) con `WithHandoffSink`, `WithHandoffDescription`, `WithHandoffRedactor` y `WithHandoffTranscriptLimits`. `HandoffSink.Handoff(ctx, HandoffRequest{ConversationID, Reason, Severity, Transcript []contract.Turn}) (HandoffResult{Reference, Status}, error)` se llama una vez con el transcript acotado y redactado; error o panico del sink = resultado `handoff_failed` sin apagar el bot; contexto cancelado = `ctx.Err()`. No hay herramienta nueva `escalate_to_support`. Doc: `docs/agent-handoff.md`. Pruebas: `agent/handoff_sink_test.go`.
- `support/contract` (**contrato compartido de soporte escalado Hub/OPS/clientes, WP-02 del plan de soporte unificado**; paquete nuevo, solo stdlib, aditivo, por eso minor): tipos de `POST /v1/support/escalate`, `/message`, `/link` y `/link/ack` (v1 congelado, v2 = v1 + campos opcionales: `contract`, `severity`, `source`, `attachments`, `case`, `link`, `callback_secret`, `client_message_id`), eventos de callback (`issue_commented`, `issue_closed`, `desk_message`, `desk_resolved`, `desk_reopened`, `ai_action`) y de ingesta de la mesa (`case_opened`, `message`, `case_resolved`) con `InstanceContext`, códigos de error estables (`not_linked` + `reason`, `contract_upgrade_required`, `callback_mismatch`, …) con su HTTP canónico, negociación `X-Support-Contract` (`ParseContract`/`EffectiveContract`). Utilidades puras: `SignBody`/`SignCallback`/`VerifyCallback` (HMAC-SHA256 del cuerpo crudo, `X-Hub-Timestamp` igual al `timestamp` firmado y ventana ±300 s; idéntico byte a byte al worker del Hub y al ejemplo PHP), `DeliveryDeduper` (puerto) con `MemoryDeduper` y `AcceptCallback` (verifica y luego deduplica por `delivery_id`, 7 días), `AckProof`/`VerifyAckProof`, y `ValidFolio`/`ValidMessageID`/`ValidPriority` con las mismas expresiones regulares del Hub. Fixtures dorados en `support/contract/testdata/` (incluye vectores de firma calculados con openssl y PHP). Política de versiones: `support/contract/README.md`. Pruebas: `support/contract/contract_test.go`.
- `apitoken` (**espacio de nombres y pimienta de despliegue**; ESTRICTAMENTE aditivo y apagado por defecto: un `Service` sin opciones escribe y verifica exactamente igual que antes; opciones y API exportadas nuevas, por eso minor): `WithNamespace(ns)` (prefijo `<ns>_<kind>_`, p. ej. `sup_sk_`), `WithPepper(func() []byte)` (hash `hmac-sha256$<hex>`; sin pimienta el token no verifica; `ErrPepperUnavailable` si la fuente no entrega llave), `WithSchemedHash()` (`sha256$<hex>`). La columna `token_hash` pasa a `size:96` y el verificador lee TAMBIEN el hash sin esquema (tokens ya emitidos autentican igual); busqueda en una consulta (`HashesStore`) y recomparacion en tiempo constante. Nuevos `KindOfIn`, `HashTokenSchemed`, `HashTokenHMAC`, `SchemeSHA256`, `SchemeHMACSHA256`. Rotacion con gracia sin cambios y funcional bajo namespace. Guia de adopcion para OPS `apigateway` y el Hub: `docs/apitoken.md`.
- `manifest`, `dynamic` (**índices declarados construidos con `CONCURRENTLY`, apagado por defecto**; aditivo, API exportada nueva, por eso minor): `FromV3` ya no descarta los índices compuestos no únicos sin `where` de `models[].indices[]`; viajan en `ModelDefinition.Indices` (`Name`, `Columns`, `Method`) y el plano DDL transaccional (`indexStatementsWithPrefix`, `CreateTable`, `ToDDL`) **sigue sin emitirlos** (`ToDDL` idéntico). Nuevo `dynamic.EnsureDeclaredIndexes(ctx, db, defs, DeclaredIndexOptions{Schema, OnlyIndexes, CoreTables, LockTimeout, StatementTimeout, DryRun, Logger}) DeclaredIndexReport` y `dynamic.DeclaredIndexPlan(def)`: construye cada uno con `CREATE INDEX CONCURRENTLY IF NOT EXISTS`, uno a la vez, fuera de transacción (en una transacción devuelve `ErrDeclaredIndexInTx` y nunca cae en un `CREATE INDEX` normal), en una conexión dedicada con `lock_timeout` (5 s) y `statement_timeout` (0) que se restauran, candado consultivo por índice (`busy` si lo tiene otra réplica), tabla buscada solo en `Schema` y con todas sus columnas, `CoreTables` nunca se tocan, identificadores validados y citados, INVALID → `DROP INDEX CONCURRENTLY` y recrear, dry-run con el plan; nunca falla al que llama (informe por índice: `planned|exists|built|rebuilt|busy|skipped|failed|canceled`). Ningún host lo llama todavía: ops debe integrarlo apagado por defecto (`METACORE_DECLARED_INDEXES=off`). Decisión, bloqueos, límites y rollback: `docs/adr/0007-indices-declarados-concurrentes.md`. Pruebas: `dynamic/declared_index_test.go`, `dynamic/declared_index_pg_test.go` (Postgres), `TestFromV3CompositeNonUniqueIndexCarried`, `TestIndexStatementsSkipCompositeNonUnique`.
- `manifest/v3`, `manifest`, `navigation`, `capability`, `installer` (**«dueño + enchufes»: anchors de navegación y dependencia por contrato, RFC SDK-0001 F1**; ESTRICTAMENTE aditivo, un manifest sin los campos nuevos valida igual —solo puede ganar el aviso `nav_target_unknown`— y `navigation.BuildFor` da el mismo árbol, con prueba golden; campos y API exportados nuevos, por eso minor): `compatibility.requires[].contract` (excluyente con `key`; `Requirement.key` pasa a `omitempty`), `extension_points.nav_anchors[]` (`NavAnchor`), `NavGroup.{key,section,order}`, `NavItem.{key,attach_to,as,fallback,order}`, en las dos copias del schema y proyectados en `manifest.Manifest` (`ContractRequires`, `NavAnchors`). Registro cerrado de 8 secciones + `settings` y tabla `target`→`section` (`v3.NavSections`, `NavSectionForTarget`), defaults de `fallback` por `as` (A4), validación por manifest y aviso `contract_conformance_missing` (`CheckContractConformance` para el hub). `navigation.Resolve`: resolvedor puro anchors → attach → dedupe por recurso (A5) → orden → fallback; `navigation.CheckInstalled` (dos dueños definitivos, `as` no aceptado) corre en el instalador con `EnforceAddonRequires`. `capability.Registry.Selectable/Owner` y `Declared.Cardinality` para elegir proveedor por mercado de un contrato declarado. `installer.PlanContractInstall` (instala al dueño, nunca al proveedor; A6), `ErrMissingContract`/`ErrIncompatibleContract` en `CheckInstallable`/`CheckUpgradable`, consumidores por contrato en `Dependents` y aristas de contrato en `ResolveOrder`. Proyecciones N-1 `Manifest.ProvidesCapabilitiesForN1` e `InferImplements` (no corren en `FromV3`). Decisiones y desviaciones: `docs/adr/0006-duenos-y-enchufes.md`. SDK: regenerar `manifest-v3.ts` y `manifest.ts` (tygo).
- `capability` (**evento canónico `commerce.payments.refund_created`**; aditivo): nuevo `EventContract` en el dominio reservado `commerce.payments` (solo un proveedor de `commerce.payments.*` puede emitirlo). Payload `{provider, refund_id, status (RefundStatuses), amount (decimal), currency, order_id?, order_ref?, payment_id?, provider_ref?, occurred_at?, source?, refund?}`; los suscriptores deduplican por emisor + `refund_id` y tratan `manual_required` como «aún no emitido». Lo consume `storefront_notifications`. Ver `docs/adr/0006-duenos-y-enchufes.md`.
- `manifest`, `dynamic` (**widgets de campo de un addon**; aditivo): `columns[].widget` acepta, además de los integrados, `<clave_del_addon>.<nombre>` (p. ej. `products.market_picker`): un widget que el frontend del propio addon registra con `registerFieldWidget` de runtime-react. El espacio de nombres es la clave del manifiesto, así no tapa un integrado ni el de otro addon, y un integrado mal escrito sigue fallando. `DeriveFormFields` lleva ese nombre solo en `widget` y conserva el `type` del almacenamiento: un host sin el widget pinta el campo de siempre. Nuevos `manifest.IsAddonFieldWidget` / `manifest.IsNamespacedWidget`. Schema v3 (ambas copias) documenta la forma.

### Fixed

- `query` (**fix: el comparable de `this_week`/`this_month`/`this_year` se recorta por tiempo transcurrido, no por dia completo; cambio de comportamiento menor, sin cambio de API**): `ResolveWindow` calculaba `ComparableEnd` como el fin del DIA comparable, de modo que el 1-dic a las 10:00 el tramo actual (1-dic hasta ahora) se comparaba contra el 1-nov COMPLETO y el delta salia sesgado a la baja todo el dia (-100% antes de la primera venta). Ahora `ComparableEnd` = inicio local del ultimo dia civil comparable + lo transcurrido del dia de hoy (previous_period: el dia N del previo, cuenta dias; same_period_last_year: la misma fecha un anio atras; con `this_*` el 29-feb cae en 1-mar y el tope deja el 28-feb-2027 completo, con `today` es el 28-feb a la misma hora), con tope en el fin del comparable por dias (mes corto -> previo completo); anclado al dia civil para que ni el 29-feb ni un cambio de horario desplacen la hora. En `this_*` en curso `CurrentToDateEnd` pasa a ser AHORA (como `today`; `CurrentToDateEndDate` sigue de dia completo). Con `now == Start` exacto no hay recorte. Tambien aplica el ultimo dia del periodo (`ToDate` pasa a ser true mientras hoy cae dentro de un `this_*`). Sin cambios en `last_*`, rodantes, `custom` ni `today`; `ComparableStartDate/EndDate` (columnas `date`) siguen de dia completo. Ver `docs/dashboard-filter.md`.

- `httpx/metacore` (**`ServeAddonFrontend` respondia 403 en Windows**): con un `FrontendBasePath` absoluto, la ruta lleva la letra de unidad (`C:`) y el servidor de archivos de fasthttp la rechaza con 403 (su guarda contra flujos alternos de NTFS), asi que ningun `remoteEntry.js` de addon cargaba. Ahora se envia el archivo ya validado con `SendStream`; cabeceras (tipo, `nosniff`, no-cache del entry) y la guarda de traversal sin cambios. Prueba: `TestServeAddonFrontend_AbsoluteBasePath` (403 antes, 200 despues en Windows).

### Added

- `manifest/v3`, `manifest`, `modelbase`, `metadata`, `dynamic` (**relaciones inline hacia el modelo de OTRO addon + `widget` de relación**; ESTRICTAMENTE aditivo, un manifest sin los campos nuevos se valida y se sirve IDENTICO; campos exportados nuevos, por eso minor): `models[].relations[].addon` (clave del addon dueño del modelo hijo `through`; con `create_inline` el padre y las filas de ESE addon se escriben en el mismo crear todo-o-nada, con la validación, hooks, permisos y scope de organización del propio hijo; el addon debe estar en `compatibility.requires` y, con `addon`, `through`/`foreign_key` ya no se comprueban contra el manifiesto propio) y `models[].relations[].widget` (clave de un widget de relación del frontend que sustituye la sub-tabla; metadata de UI pura, patrón `^[a-z][a-z0-9_.-]*# Changelog — metacore-kernel

All notable changes to this module are documented here.
Format follows [Keep a Changelog](https://keepachangelog.com/en/1.0.0/).

---

## [Unreleased]

### Fixed

- `httpx/metacore` (**`ServeAddonFrontend` respondia 403 en Windows**): con un `FrontendBasePath` absoluto, la ruta lleva la letra de unidad (`C:`) y el servidor de archivos de fasthttp la rechaza con 403 (su guarda contra flujos alternos de NTFS), asi que ningun `remoteEntry.js` de addon cargaba. Ahora se envia el archivo ya validado con `SendStream`; cabeceras (tipo, `nosniff`, no-cache del entry) y la guarda de traversal sin cambios. Prueba: `TestServeAddonFrontend_AbsoluteBasePath` (403 antes, 200 despues en Windows).

). Ambos viajan por `RelationDef`, `v3.ModelRelation`, `modelbase.RelationDef/RelationMeta` y `/api/metadata/table/:model` (`relations[].addon` / `.widget`) y están en las dos copias del schema. `dynamic` (**`_children` también en `Update`**, mismo contrato `{relación: [filas]}`): cada relación nombrada se SINCRONIZA con las filas enviadas (con `id` de un hijo existente actualiza, sin `id` crea, el hijo que falta se borra; lista vacía borra todos; relación no nombrada no se toca, ni exige `min`); cada hijo pasa por el Create/Update/Delete de SU modelo (otro addon incluido: misma validación, hooks, permisos y scope) y `foreign_key`/`scope` los pone el runtime. Todo lo rechazable se rechaza ANTES de escribir el padre (forma, `min`, `id` desconocido → `not_found`, modelo ausente → `child_unavailable`, permiso por operación); si un hijo falla al escribir se deshace todo (creados borrados, actualizados restaurados desde su snapshot, borrados revividos) y se restauran las columnas del padre (best effort, directo a tablas, sin hooks/eventos; no restaura columnas JSON ni los efectos de pivotes/extensiones/líneas de documento). El parseo de forma/`min` se compartió con Create (`parseInlineChildren`) y el sellado de filas hijas es único (`stampChild`). `dynamic`: si el modelo hijo no está registrado (addon no instalado) el crear se rechaza ANTES de escribir nada con el error de campo `_children.<relación>` código `child_unavailable` (params `model`, `addon`) en vez de un 500. Docs: `docs/inline-relations.md`. Ops debe copiar `addon`/`widget` al proyectar relaciones a `RelationMeta` en su `services/metadata.go`.

- `installer`, `capability` (**X-R2: rehidratar la version INSTALADA de cada org + consulta de implementadores**; aditivo; API exportada nueva, por eso minor): `Installer.InstalledContracts(org)` ya no entrega a una org el manifest cargado de OTRA version (el registro de lifecycles guarda un manifest por clave para todo el proceso, mientras cada org persiste la version que instalo): si `Installation.Version` difiere del manifest cargado, salta ese addon con el aviso `installer.contracts_rehydrate_version_mismatch` y el siguiente install/upgrade registra la verdad. Nuevo en `capability.Registry`: `RegisterImplements(owner, ...Implemented{Contract, Range})`, `Implementers(contractKey) []Implementer{Owner, Range}` (quien implementa X en este alcance, ordenado por dueno; lo necesitan la seleccion de proveedor y los guardas de desinstalar/actualizar), `InstalledContracts.Implements`, y `Rehydrate`/`Unregister` los incluyen; `Manifest.RegisterDeclaredContracts(reg)` e Install/Upgrade registran tambien `implements[]`. Un upgrade que QUITA `contracts[]` o `implements[]` limpia las entradas viejas del dueno (siempre se llama a `Register`/`RegisterImplements`, aunque la lista este vacia), y `Uninstall` da de baja al addon en el registro de ESA org (`Installer.ContractRegistry(org).Unregister`; otras orgs conservan el suyo). NOTA para la fase 2 (registro cerrado): una org cuya version instalada no es la cargada se SALTA con aviso al rehidratar, y con el registro cerrado sus claves declaradas fallarian hasta que el host cargue el manifest de CADA version instalada. Pruebas: `installer/declared_contracts_test.go` (2 orgs con versiones distintas: falla sin el arreglo), `capability/declared_test.go`.

- `capability`, `manifest/v3`, `manifest`, `installer` (**Ola X · X-R2: registro cerrado y versionado de capacidades, fase 1 = AVISO**; aditivo, ningun manifest existente deja de validar): `capability.Contract.Version` (semver, `Semver()` da 1.0.0 por defecto) y `Family()` (primer segmento de la key). Los contratos DECLARADOS por addons con rol `contract` viven en una INSTANCIA `capability.Registry` (`NewRegistry()`; `Register`, `Unregister`, `Lookup`, `Known`, `Keys`, `ContractVersion`, `Rehydrate`), sin estado global de paquete: el host posee un Registry por organizacion o instalacion, para que la subida de version de un tenant o un addon privado no cambie la respuesta de otro. `capability.KnownBuiltin` (solo lectura) responde por los contratos del kernel y `capability.Satisfies(version, rango)` compara semver (una prerelease como `1.1.0-beta` NO satisface `^1.0`). `Register` registra `<contrato>.<operacion>` con su version, es atomico, el mismo dueno reemplaza (upgrade) y rechaza claves o versiones mal formadas, colision con el kernel y otro dueno. Rehidratacion: el registro es memoria, asi que el host lo reconstruye al arrancar con `registry.Rehydrate(installer.InstalledContracts(org))` (filas de instalacion persistidas + manifests cargados; reemplaza el contenido, el primer dueno conserva la clave, un dueno que falla se reporta sin abortar). `Installer.ContractRegistry func(org) *capability.Registry` (opcional) hace que Install registre DESPUES del commit y Upgrade tras confirmarse (un install fallido no deja claves colgadas; un fallo se loguea, nunca rompe); desinstalar un dueno de contratos con implementadores cargados avisa `installer.contract_removed_with_implementers`. Regla `capability_key_unknown` (v3 y legacy; warn-only): una `provides_capabilities[].key` o `handler.capability` fuera del kernel, de los `contracts[]` del propio manifest y de `Options.CapabilityCatalog` (un Registry lo implementa) AVISA con la clave y el sitio; una release posterior la sube a error. `implements[].version` se comprueba contra la version que sirve el catalogo del host (interfaz opcional `ContractVersioned` sobre el `RoleCatalog`, sin fallback global): error con rol declarado, aviso si inferido; sin fuente de version AVISA `implements_version_unchecked`. Corpus real (98 manifests, strict y tolerante): 0 errores, identicos a main; solo 3 avisos (`fx.rate.current`, `fx.rate.refresh`, `mercadopago.payments.brick_submit`). Pruebas: `capability/declared_test.go` (-race), `manifest/v3/capability_known_test.go`, `manifest/role_infer_test.go`, `installer/declared_contracts_test.go` e `installer/contracts_pg_test.go` (postgres).

- `manifest/v3`, `manifest` (**Ola X · X-R1 (1/2): roles de addon y contratos, tipos y schema**; ESTRICTAMENTE aditivo, un manifest sin los campos nuevos se valida IDENTICO): `metadata.role` (`foundation|contract|provider|extension|localization|vertical|app|preset`), `metadata.deprecated` (`{since, replacement, sunset}`, tambien en contrato y operacion), y en la raiz `contracts[]` (operaciones, eventos versionados, estados, `writable_models`, ajustes de proveedor, seleccion, health, conformance), `implements[]` (`contract`, `version`, `scope`, `countries`, `operations`), `extends_addon` y `replaces[]` (`failover` de operacion: `never|allowed|before_effect`; la familia de un contrato es el primer segmento de su key, `Contract.Family()`); esquema JSON en sus 2 copias; `FromV3` proyecta los campos al `manifest.Manifest` legacy, cuyo validador rechaza un rol invalido. Sin `metadata.role` el rol se infiere (`v3.InferRole`: preset, contracts, extends_addon, implements o `provides_capabilities`) y aparece el aviso `role_missing` (en `legacyTolerated` y `warnOnlyWindow`); un manifest sin ninguna senal queda silencioso; `provides_capabilities` se sigue leyendo. Las reglas R-A a R-D llegan en la parte 2/2. Pruebas: `manifest/v3/role_infer_test.go` (incluye 4 manifests reales de addons como regresion), `manifest/role_infer_test.go`, `TestGoSchemaParity`, `TestSchemaCopiesIdentical`.

- `manifest/v3`, `manifest` (**Ola X · X-R1 (2/2): reglas R-A a R-D de roles**; aditivo): `v3.CheckRoles` (funciones puras en `role_validate.go`, compartidas por el validador v3 y por `manifest.Manifest.CheckRoles`/`validateStrict` legacy): estructura de cada rol (`contracts[]` solo con `contract`, `implements[]` con `provider|extension`, `extends_addon` si y solo si `extension` y en `requires`, un preset sin modelos, contratos coherentes), R-B (un provider solo escribe en su namespace `addon_<key>.` o en las TABLAS de los modelos que su contrato abre en `writable_models`; `RoleCatalog.WritableTables` sirve tablas; el cotejo es por nombre de tabla sin calificador `public.` ni `addon_<x>.` y `ContractWritableTables` las deriva del manifest del dueño), R-C (un provider solo publica capacidades de los contratos que implementa), R-D (provider/extension sin navegacion propia). ERROR solo con rol DECLARADO; con rol inferido son avisos `role_inferred`; `role_provider_foreign_write` avisa si no hay catalogo. `Options.RoleCatalog` (`RoleOf`, `WritableTables`; un puntero nil tipado equivale a no pasar catalogo) completa R-A (solo una extension requiere un provider), R-B contra `writable_models` y contratos desconocidos; nil los omite y no panica. Pruebas: `manifest/v3/role_validate_test.go`, `manifest/role_validate_test.go`.

- `manifest/v3` (**`models[].import` en el schema**; aditivo, un manifest sin el campo se valida IDENTICO): el schema de `Model` declara `import` (`ImportSpec`: `columns[]`, `max_rows`, `sheet_name`, `instructions[]`; `ImportColumn`: `key`, `header`, `aliases`, `required`, `type`, `example`, `hint`, `generator`, `transform`), en sus 2 copias, alineado con el struct Go que ya existia pero que ningun manifest podia usar (bug B1 de la auditoria; se borra su entrada de `knownParityGaps`). Pruebas: `manifest/v3/import_spec_validate_test.go`, `TestGoSchemaParity`.

- `manifest/v3`, `loom` (**Loom: `needs.device`**; aditivo, un manifest sin el campo se sirve IDENTICO): `ui.exposes[].needs.device` y `ui.contributions[].device` declaran los dispositivos del navegador que usa la Part (`camera`, `microphone`, `geolocation`; esquema en sus 2 copias, sin repetidos). `loom.Resolve` los sirve en `PartRef.device` y `Graft.device`; el SDK solo deja pedir los declarados. Pruebas: `manifest/v3/loom_test.go`, `loom/resolve_test.go`.

- `manifest/v3`, `loom` (**Loom: `ui.exposes[].needs.records.find`**; aditivo): busquedas de solo lectura MEDIADAS por el anfitrion para una Part sin red (p. ej. el lector de constancia comprueba si el RFC ya existe). El anfitrion las ejecuta con los permisos del usuario: campo exacto, resultados acotados, sin listados; los datos son clase `pii`. `loom.Resolve` lo sirve en `PartRef.records_find`. Esquema JSON en sus 2 copias. Pruebas: `loom/resolve_test.go`, `manifest/v3/loom_test.go`.

- `capability`, `manifest/v3`, `manifest` (**`documents.enrich` y `DocumentDef.kind`**; aditivo, P11): nuevo contrato `documents.enrich` (consulta, cardinalidad one, 5s; entrada `doc_kind`/`model`/`record`/`children`/`branding`/`locale`; salida cerrada con parche `record`, `children` por nombre, parche `branding` (p. ej. el emisor que nombra un comprobante ya timbrado) y `line_items`; errores `invalid_input`, `not_applicable`) para que un paquete de region enriquezca el documento antes de hidratar la plantilla y el host no lleve codigo de ningun pais. `DocumentDef.kind` opcional (snake_case) en el tipo v3, la proyeccion `manifest.DocumentDef` y las 2 copias del esquema JSON, con validacion dual. Un manifest sin `kind` se comporta como antes. Pruebas: `capability/documents_test.go`, `manifest/v3/document_kind_test.go`. Doc: `docs/capabilities-region.md`.

- `preset` (**Loom: `Resolved.UI`**; aditivo): los `ui.contributions[]` de un preset (RFC 0005) viajan en `Resolved.UI`; `Flatten` conserva el orden de la base, el overlay reemplaza por `id` y anade los suyos. El host lo persiste por organizacion y lo pasa a `loom.Resolve`. Pruebas: `preset/ui_test.go`.

- `manifest/v3`, `loom` (**Loom: `ui.exposes[].self_review`**; aditivo): la Part declara que tiene su propio paso de revision campo a campo; `loom.Resolve` lo sirve en `PartRef.self_review`. El SDK solo aplica directo (`apply: auto`, con deshacer) una propuesta de una Part con `self_review` y nunca si toca un campo `secret`; en otro caso, diff revisable (decision del RFC 0005). Esquema JSON en sus 2 copias. Pruebas: `loom/resolve_test.go`, `manifest/v3/loom_test.go`.

- `manifest/v3`, `loom` (**Loom, RFC 0005: bloque `ui` y resolvedor de injertos en servidor**; aditivo, un manifest sin `ui` se sirve IDENTICO): nuevo `ui` opcional con `exposes[]` (Parts: componente expuesto con `id` calificado, `version`, `expose`, `needs.network none|org|hosts`, `offline`), `seams[]` (seams publicados con `version` semver, `lenses` nombre→clase `public|internal|money|pii|pii.fiscal|secret`, `writable`, `intents`; generaliza `extension_points.slot_kinds`) y `contributions[]` (injertos Part→Seam: `requires` semver, `kind view|action|transform|source`, `mode contribute|wrap|replace`, `order`, `when {model, mode, permission, any_permission, flag, setting, condition}`, `reads`, `writes`, `emits`, `network`, `props`). Esquema JSON en sus 2 copias. Validacion: ids `<addon_key>.<nombre>` unicos y con el prefijo del addon, Part propio declarado, `requires`/`version` semver, `writes`/`writable` sin columnas gestionadas (`id`, `organization_id`, `created_*`, `updated_*`, `deleted_at`), `mode: replace` solo en Presets, `hosts` solo con `network: hosts`; un seam fuera de `ops.host/v1`, de `v3.SDKSeamCatalogV1` y de los propios es el aviso tolerado `slot_kind_unknown`. Nuevo paquete puro `loom`: `Resolve(installed, subject, presetUI, opts)` decide por usuario y organizacion que injertos se sirven (permisos, ajuste efectivo, flag, `condition` con `unmet` hide/disable, desactivados y orden del preset, filtro por seam), proyecta `contributions.slots[]` como injertos `legacy` (aplicando su `permission`/`condition`, que hasta hoy nadie evaluaba en servidor), resuelve el Part con el digest fijado al instalar, deja al cliente solo `when.model/mode` y explica cada descarte (`skipped[]`). El host lo sirve como `GET /api/ui/grafts`. SDK: `@asteby/metacore-runtime-react` con `LoomProvider` (`grafts`, `serverAuthoritative`). Pruebas: `manifest/v3/loom_test.go`, `loom/resolve_test.go`.

- `query` (**listados de modelos de solo lectura**): con `TableMetadata.ReadOnly` el constructor ya no permite ordenar por `created_at`/`updated_at` (una vista no los tiene) y, sin otra opcion, ordena por `id`. Prueba: `query/readonly_sort_test.go`.

- `manifest/v3`, `manifest`, `dynamic`, `modelbase` (**modelos basados en vista: `Model.view {sql}`**; aditivo): el modelo se respalda en una vista SQL de solo lectura. El kernel emite `CREATE OR REPLACE VIEW` (sin tabla, indices, RLS ni seed; `SyncSchema` y el plan de auditoria no agregan columnas), valida un unico SELECT sin `;` ni comentarios que exponga `id` y `organization_id` (incompatible con append_only, stage machine, extends y seed) y expone `dynamic.Config.ReadOnlyResolver`: Create/Update/Delete/Restore/borrado masivo se rechazan con `dynamic.ErrReadOnly` (HTTP 405, codigo `read_only`). `modelbase.TableMetadata.ReadOnly` lo proyecta el host para que el SDK oculte crear/editar/borrar. Uso: agregados por producto (existencias totales) como tabla dinamica con busqueda, orden y filtros. Pruebas: `manifest/v3/view_test.go`, `dynamic/read_only_test.go`, `dynamic/view_pg_test.go`.

- `dynamic` (**`display_config.storage_key` + `Config.MediaURLResolver`: columnas de imagen con llave de almacenamiento relativa reciben URL**; aditivo, sin resolver o sin la marca la respuesta sale IDENTICA): una columna `image`/`file` que declara `display_config.storage_key: true` guarda una llave RELATIVA (`products/a.jpg`) y `Service.List` la devuelve ya convertida a URL con el resolver del host (`func(ctx, user, key) string`; el host decide la base, por organizacion si quiere: el kernel no fija ningun host ni ruta). `display_config.storage_prefix` declara la carpeta de la columna (el resolver recibe `<prefix>/<valor>`). Solo se reescriben valores relativos (sin esquema, sin `/` inicial, sin `..`); una URL absoluta, una ruta con `/` o un valor que el resolver rechaza (`""`) quedan tal cual. `Get` conserva la llave cruda para que el formulario de edicion no guarde de vuelta una URL derivada. Pruebas: `dynamic/media_url_test.go`.

- `modelbase`, `manifest`, `manifest/v3`, `dynamic` (**`FieldDef.searchable`: selector con buscador**; aditivo, un manifest sin el campo se sirve IDENTICO): nuevo `searchable` opcional y tri-estado (`*bool`, `omitempty`) en `modelbase.FieldDef`, `manifest.FieldDef` y `v3.ActionField` (esquema JSON en sus 2 copias): `true` fuerza el combobox con busqueda (insensible a mayusculas y acentos, por etiqueta, valor y descripcion de la opcion), `false` fuerza el select plano, ausente deja decidir al SDK. `DeriveFormFields` lo emite en `true` para un `select` estatico con mas de `modelbase.SearchableSelectThreshold` (8) opciones (`modelbase.SearchableFor`); un select corto, un `ref`/`dynamic_select` (ya buscable por su endpoint) y cualquier otro campo no lo llevan. No confundir con `Column.searchable` (indice/busqueda del modelo), que no cambia y NO se proyecta al campo. Limite: una columna v3 no puede forzar/desactivar el combobox (solo `ActionField`); el listado `options_source` materializado por el host no se cuenta aqui y cae al umbral del SDK. SDK: `@asteby/metacore-runtime-react` >= la version que consume `searchable`; un SDK anterior ignora el campo y sigue con el select plano. Pruebas: `dynamic/derive_searchable_test.go`.

- `manifest/v3`, `manifest`, `dynamic`, `runtime/wasm` (**`contributions.rules[].enabled_setting`: regla opt-in por organizacion**; aditivo, un manifest sin el campo se comporta y se proyecta IDENTICO): nombra un setting **booleano y de alcance org** del propio `settings[]` del addon dueño; la regla `request_approval` (K5) solo se evalua mientras ese setting sea `true` para la org. **Apagado por defecto y falla cerrado hacia apagado**: setting falso/ausente, resolver no cableado, org nula o resolver con error => la regla NO se evalua. Validacion v3 (error tipado: la clave debe existir en `settings[]`, ser `boolean`, alcance org, y solo se admite con `then.kind: request_approval`; esquema JSON en sus 2 copias; el validador legacy exige `addonKey` con `enabledSetting`). Proyeccion: `ConstraintDef.EnabledSetting` + `AddonKey` (`omitempty`). Evaluacion: `dynamic.Config.SettingResolver func(ctx, orgID, addonKey, key) (bool, error)`; `ResolveEnabledGuards` memoiza por (addon, key) dentro de la escritura y nunca muta `ModelConstraints`; aplica en `Service.Create/Update` (y por tanto en el replay de aprobaciones) y, para el camino wasm, `dynamic.EvalRowConstraintsFor(ctx, orgID, mc, row, resolver)` (`EvalRowConstraints` a secas trata esos guards como apagados). `data_mutate`/`data_batch` ahora etiquetan el ctx del `WithMutationGuard` con la org (`wasm.OrgIDFromContext`). **Accion para hosts**: cablear `SettingResolver` (ops: leer `metacore_installations.settings` de org+addon, con cache corta) y, si usan `WithMutationGuard`, llamar `EvalRowConstraintsFor`. El setting referido debe ser booleano, org y con `default` false o ausente (error de validacion v3 si no; el resolver debe devolver el valor EFECTIVO, ver `manifest.ResolveSetting`). Aprobar una solicitud tras apagar el setting aplica la escritura ya aprobada una vez. **Antes de publicar addons#2849 (cableado en ops, no incluido aqui)**: `backend/services/dynamic_erp_primitives.go:~441` (MutationGuard) debe pasar de `EvalRowConstraints` a `EvalRowConstraintsFor(ctx, wasm.OrgIDFromContext(ctx), mc, row, resolver)` en el mismo bump; resolver con valor efectivo leyendo `metacore_installations.settings`; cache 30-60 s por (org, addon, key) invalidada en `PUT /addons/:key/settings`; metrica/alerta `enabled_setting.resolve_failed`; auditar los otros escritores de settings (presets, capability_dispatch/apiconn, copiloto, tokens de API) para que un cajero no apague el piso, y auditar quien cambia el toggle. Docs: `docs/spec/v3/README.md`. Pruebas: `dynamic/rule_enabled_setting_test.go`, `runtime/wasm/enabled_setting_guard_test.go`.

### Security

- `inbound` (**seguridad**, endurece el dry-run de #626 tras su revisión adversarial; **cambio de comportamiento observable**): (1) **la redacción es DENEGAR POR DEFECTO**: un valor se muestra solo si la columna es de un tipo que no lleva texto libre (número, booleano, `date`/`datetime`, `uuid`/`ref`, valor entre las `options` declaradas) y el valor tiene esa forma, no es `protected`/`hidden`/`readPermission`/`generated`, el nombre no parece personal (lista ampliada es/en: `razon_social`, `cliente`, `contacto`, `ciudad`, `lat`/`lng`, `nss`, `pin`, `cvv`, `api_key`…; el nombre NO es la garantía) y `DryRunRedact` no la veta; todo texto (`text`, `string`, `textarea`, `email`, `phone`…) o tipo desconocido sale `{redacted:true}` salvo que el host lo permita con la nueva `DynamicExecutor.DryRunAllow(model, column) bool`. (2) **`from` ya no se devuelve** en la respuesta HTTP a un evento firmado, ni se guarda en `Receipt.Progress`, ni sale en `replayed`/`Handler.Receipts` (invariante «solo ids y códigos»): solo `Handler.DryRun` (panel) lo trae, con la misma redacción y **solo si el host cableó `DynamicExecutor.Authorize` y este responde `true` a la acción `"read"`** (nueva acción que `Authorize` debe conocer; sin ella el panel ve solo nombres y `to`). Los recibos sombra de #626 pueden conservar `from`: se purgan o se leen ya sin él. (3) El almacén que recibe `DynamicExecutor.Execute` con `Operation.DryRun` es de SOLO LECTURA (`dry_run_write_blocked` ante cualquier escritura), defensa en profundidad aunque una rama olvide `op.DryRun`; `DryRunSupporter` es autodeclarativo (documentado: no incrustar `*DynamicExecutor` para envolver `Execute`).
- `inbound`: **despliegue y claves** del dry-run. Un contrato con `dry_run` se serializa (`json.Marshal(Contract)`) con `schema_version: 2` y una marca de compuerta que una réplica SIN soporte rechaza al cargar (antes ignoraba `dry_run` y habría ejecutado el contrato de verdad: doble escritura); `Contract.UnmarshalJSON` la quita y rechaza un `schema_version` mayor y cualquier `requires:*` desconocido. **Orden: actualizar TODAS las réplicas antes de activar un `dry_run`.** Nuevos `Handler.SetDryRun(ctx, key, version, bool)` (recompila y revalida; antes un cambio sin re-registro dejaba el contrato compilado con el modo viejo) y `Handler.ContractStates()` (modo efectivo por contrato). `shadowKeyHash` pasa a `sha256("shadow\x00" + campos con longitud)`: ya no puede colisionar con una llave real `shadow|K`; los recibos sombra anteriores quedan huérfanos (solo historia; un reintento se evalúa de nuevo). `runChain.save` solo omite el guardado en la ejecución efímera del panel (`dry && rid == uuid.Nil`): una ejecución REAL con un `ReceiptStore` propio que devuelva ID cero vuelve a abortar por la cerca, como antes de #626.

- `dynamic`, `runtime/wasm`, `manifest/v3`, `manifest` (**seguridad, K3b: paridad de la máquina de etapas en wasm**; retrocompatible: **modo aviso un release**): `data_mutate` / `data_batch` solo aplicaban la lista blanca from→to (`GateWrite`), de modo que un guest podía cancelar una venta sin la aprobación, roles, guard o campos requeridos que `Service.Update` exige (riesgo aceptado en K3). Ahora el host cablea `Host.WithStagePolicy(svc.EnforceWasmStageWrite)` y, para UPDATE y DELETE de modelos con máquina, se aplican con las MISMAS funciones de la ruta REST (`CheckStageLock`, `CheckStageLockDelete`, `CheckTransitionPolicy`, `transitionApproval`): `locked` / `editable_when_locked` (`record_locked`), `requires_fields` (`validation_failed`), `guard` (`invalid_transition`), `roles` (`forbidden`) y `approval`. **`approval` se aparca**: misma `ApprovalRequest` (kind constraint, clave `transition:<from>-><to>`, mismos roles/etiqueta/expiración), el guest recibe el sobre `approval_required` con `error.policy`, `error.context` (ya existentes) y el nuevo `error.approval_request_id`, y la transacción del guest (incluido todo el `data_batch`) se revierte entera: nada se aplica dos veces. Al aprobar, el replay corre como el solicitante por `Service.Update` (applier `update`); un reintento del mismo handler reutiliza la solicitud pendiente (mismo registro, transición y solicitante). **Roles**: el guest corre con el actor del contexto (`WithActorID`); sus roles salen de `Config.ApprovalRequesterResolver` + `principalRoles` (JWT, `RolesProvider`, `Config.ActorRolesResolver`), igual que REST. Sin actor / `SystemActorID` / actor irresoluble = principal de sistema, que **NO se salta `roles` ni `approval`** (falla cerrado; a diferencia de `NewSystemCaller`, que es código de confianza del host). **Camino explícito para acciones que cancelan a propósito** (p. ej. cancel_sale de customers): `Action.stage_authority {authority: "action_permission", transitions: ["from->to"]}` (validado en v3 + esquema JSON en sus 2 copias; incompatible con `ingest`; cada par debe existir en la máquina del modelo): mientras corre esa acción (el kernel lo deja en el contexto desde `ExecAction`, el guest no puede fijarlo), esas transiciones exactas saltan `roles` y `approval`; `guard`, `requires_fields` y `locked` SIEMPRE aplican. `Config.WasmStagePolicy off|warn|enforce` (default **warn**: evalúa, registra `stage_policy.wasm_bypass addon= model= op= record= move= reason=` y deja pasar; `enforce` bloquea/aparca; `off` = comportamiento anterior; un valor desconocido cae a warn). Un host que no llame `WithStagePolicy` no cambia. **Acción requerida**: antes de pasar a `enforce`, revisar los `stage_policy.wasm_bypass` del log y declarar `stage_authority` en las acciones wasm que cancelan/cierran a propósito; en enforce el replay de una aprobación wasm aplica SOLO el parche de la fila (los demás efectos del handler se revirtieron al aparcar: moverlos a `on_transition` hooks). Fuera de alcance (sin cambio): crear directamente en etapa final/locked sigue regido por `StrictStageCreate`. Endurecimiento tras la revisión: (1) `Host.WithTableModel(fn)`: el modelo canónico se deriva de la TABLA y un `model` del guest que no corresponde es `invalid_request` (el guest ya no elige máquina, política, `stage_authority` ni el modelo del replay); sin cablearlo rige el `model` del guest (legacy), así que ops debe cablearlo. (2) La autoridad de `stage_authority` se retira del contexto en cada publicación de eventos del runtime wasm (`dynamic.WithoutStageAuthority`; los suscriptores corren síncronos con el ctx del publicador) y `ApprovalReplay` ahora lleva `RecordID`: el bypass del replay vale para UN registro. `dynamic.WithActionStageAuthority` queda exportado para que el host la propague. **Antes de activar `enforce`**: (a) puntos 1 y 2 anteriores (hecho); (b) ops propaga la autoridad en su contexto de invocación de acciones (`WithActionStageAuthority`); (c) ops configura `ApprovalRequesterResolver` y `ActorRolesResolver`, y llama `WithStagePolicy` y `WithTableModel` con el mismo `Service` que registra los appliers de aprobación; (d) cerrar `db_exec` con SQL crudo sobre tablas con máquina de etapas; (e) leer con `FOR UPDATE` o condicionar el UPDATE a la etapa leída (TOCTOU) y dedupe de aprobaciones con índice único; (f) mecanismo de autoridad para suscripciones/eventos; (g) correr en `warn` en prod y vaciar el log `stage_policy.wasm_bypass`; (h) accounting-lite: declarar `editable_when_locked` en JournalEntry (posting_stamp_wasm.go:123, posting_rebuild_wasm.go:232, posting_wasm.go:418). Acciones que deberán declarar `stage_authority`: customers cancel_sale / cancel_layaway / settle_layaway / cancel / settle / cancel_return; purchases cancel_purchase_order / close_purchase_order; pos close_session; inventory transfer_actions; product_reviews moderate; y los handlers de evento afectados. Docs: `docs/wasm-abi.md` § 14.11.

### Changed

- `dynamic` (secuencias): el kernel ya no invoca `Config.SequenceClock` para secuencias sin fecha. Antes llamaba al reloj del host en TODA secuencia (create, update con `assign_on: transition:*`, `sequence_next`/`StampSequences`); un host que lo cablea con la zona horaria de la org (consulta a la base, otra conexion del pool) lo pagaba en cada folio. Ahora el reloj se consulta solo si la secuencia declara `period` distinto de `none`, y como mucho UNA vez por operacion aunque el modelo tenga varias secuencias con period. Semantica de folios intacta: los tokens `{yyyy} {yy} {mm} {dd}` ya solo se renderizaban con `period` (sin el, quedan literales), asi que una secuencia sin period nunca necesitaba el instante. Pruebas: `TestSequencesV2_ClockLazyAndOncePerOperation`.
- `dynamic`, `importer`, `automation`, `legacybridge`, `query`, `capability`, `agent` (**neutralidad multiindustria**; mensajes de error del kernel pasan a inglés neutro con el código estable existente como llave i18n; sin cambio en la forma del sobre de error): (1) `dynamic.FieldError.Message` de `source_not_found` / `source_not_eligible` / `source_line_not_found` / `exceeds_remaining` y `lineError` ahora es un respaldo en inglés (el host/SDK traduce por `code` + `params`, que no cambian). (2) `ApprovalRequest.DefineTable/DefineModal` usan llaves `models.approval_requests.*` y publican su catálogo es/en vía `DefineTranslations` (`dynamic/locales/approval_requests.json`). (3) Errores de `importer` (celdas, topes, URL, números), `automation` (centinelas `Err*`, validación, cron, notas del runner), `legacybridge` y `query.Aggregate` en inglés. (4) Descripciones de `capability` sin nicho (`tax id (e.g. RFC, VAT, NIT)`, clasificación fiscal de producto/servicio genérica, CFDI solo como un ejemplo entre varios); prompts del agente sin MXN. **Acción para hosts**: quien comparaba el texto en español de estos errores debe usar `code`. Pendiente (deuda en el baseline): prompts del agente, vistas de `automation` y motivos de `payments/inbox`.
- CI: nuevo gate `scripts/check-kernel-neutrality.sh` (paso en `ci.yml`): falla si aparece vocabulario de nicho (CFDI, SAT, MXN, llanta, placa de vehículo, folio fiscal, RFC como id fiscal, es-MX) o prosa en español en código no-test; `scripts/kernel-neutrality-baseline.txt` lista excepciones justificadas por archivo y solo puede bajar.

- `dynamic` (**P1-F1 tenancy, aditivo; solo cambia con `Config.RequireTenantScope: true`**): `RequireTenantScope` ahora cubre TODOS los lectores con alcance de tenant: `List`, `Aggregate`, `Get`, `Facets` (`facetOwnerScope` pasa por `scopeOrDeny`, antes omitia el alcance sin usuario o sin `organization_id`), `Options` y `Search`. Un modelo sin `organization_id`, o un modelo de org sin usuario, responde `ErrTenantScopeUnavailable` (403) en vez de leer entre organizaciones (o fallar con un error SQL). Documentado en `Config.RequireTenantScope`: los hosts multi-tenant deben activarlo (RLS no es frontera hoy); no hay allowlist por modelo aun, asi que los modelos globales quedan ilegibles con el flag. Las escrituras no estan cubiertas. Pruebas: `dynamic/require_tenant_scope_test.go`.

- **Action required** (P5 / K5, hosts): quien arma `dynamic.ModelConstraints` a mano (ops, hub) DEBE pasar a `dynamic.BuildModelConstraints(md)`; si no, las reglas `request_approval` se declaran pero NO se aplican (falla abierta, sin error). Tras instalar/actualizar un addon llamar `Service.UnwiredRuleGuards` para detectarlo. Brecha wasm conocida: las reglas viajan por `Host.WithMutationGuard` (evalua la fila resultante, sin saber el `before`), asi que en `data_mutate`/`data_batch` NO aplica la excepcion de "columna no cambiada" y el guard no aparca la peticion (solo responde `approval_required`).
- **Action required** (P3 / K3, `dynamic`, `manifest/v3`): (1) los hosts que leen bundles con `Strict` (hub: catalog.go, entitlements.go, seed.go, preset_composition.go) ahora reciben el aviso `final_stage_outgoing` en `warnings`, NUNCA error; no necesitan cambios, pero conviene marcar las reaperturas/archivados legitimos con `reopen: true`. (2) **Limite conocido, tarea K3b (paridad wasm, no implementada)**: `data_mutate`/`data_batch` solo aplican la lista blanca (from -> to) de `GateWrite`; NO aplican `roles`, `approval`, `guard`, `requires_fields` de la transicion, ni `locked`/`editable_when_locked`, ni `StrictStageCreate`. Las politicas de P3 rigen solo la ruta generica (REST/`Service.Update`). Una accion wasm sigue siendo el camino que las salta.
- `query`, `dynamic` (**cambio de comportamiento, minor; P2 filtros estrictos / SEG-01**): un filtro de lista/agregado que no se puede aplicar (columna desconocida o insegura, operador no soportado, valor mal formado para su operador, relacion o campo de relacion desconocido) ya NO se ignora en silencio —lo que devolvia todas las filas— sino que `Service.List`/`Aggregate` responden `query.ErrUnknownFilter` (HTTP 400, `code: "unknown_filter"`). Nuevo `Builder.CheckFilters(params)` (`Apply*` conserva firma y sigue descartando; el valor vacio `f_col=` sigue siendo "sin filtro"). **Salida por un release**: `dynamic.Config.LenientFilters` / `query.WithLenientFilters()` restauran el descarte y registran cada filtro con `filter.dropped`; se retirara. Pruebas: `dynamic/strict_filters_test.go`, `query/builder_test.go`.

### Fixed

- `inbound` (dry-run): la respuesta lleva `fidelity: "partial"` (la sombra NO evalúa columnas protegidas/generadas, unicidad, referencias, hooks, aprobaciones; ver docs) y un `record.update` sobre el id de una fila que un paso previo solo habría creado ya no da un falso `would_fail`: el id simulado es un uuid válido reservado y el paso se reporta con `on_simulated_row: true`.

### Added

- `industries` (**gate de multiindustria, solo pruebas; el kernel no cambia**): `industries/industries_test.go` + manifests v3 de prueba en `testdata/industries/` (restaurante: Comanda; consultorio: Cita y Expediente). Valida con v3 `Strict` y el legacy, y ejecuta el `dynamic.Service` real (SQLite en memoria): K3 (roles, requires_fields, guard, approval con motivo, reopen, locked/editable_when_locked), K4 (scope column, period day, gapless, assign_on transition, concurrencia) y K5 (request_approval aparcada + replay). Los flujos no expresables quedan como `t.Skip("backlog: ...")`. Docs: `docs/industries.md`.

- `orgconfig` (nuevo, aditivo): config de la org (`currency_code`, `tax_rate`, `tax_included`, `locale`, `timezone`) para handlers NATIVOS. `bridge.ActionContext.OrgConfig(ctx)` y `lifecycle.ActionContext.OrgConfig()` resuelven la org desde `OrgID` del contexto (nunca del input) con el `orgconfig.Provider` que el host pone en el ctx (`orgconfig.WithProvider(ctx, wasm.OrgConfigProvider(ctxProviderFn))`): MISMA `ContextProviderFn` que alimenta `ctx_get` scope `org_config` (una sola fuente; `wasm.OrgConfig` ahora es alias de `orgconfig.Config`). Sin provider => `orgconfig.ErrUnavailable`; sin org => `ErrNoOrg`; sin moneda configurada devuelve vacio (sin default regional, decide el llamador). Permite retirar el `'MXN'` hardcodeado de accounting-lite y pos. Pruebas: `orgconfig/orgconfig_test.go`.
- `installer`, `manifest` (aditivo; **H11 resolucion de dependencias entre pares**; modo por defecto `warn`, no rompe instancias existentes): el kernel ahora aplica los `compatibility.requires` que nombran a otro addon (antes solo proyectaba kernel/sdk/runtime y cada host re-parseaba el bundle). `manifest.Manifest.AddonRequires []AddonRequirement{Key,Range,Optional}` se proyecta en `FromV3` (clave `mercadopago?` u `optional:true` = opcional; las claves reservadas kernel/sdk/runtime no cuentan). Nuevo `installer/requires.go`: funciones PURAS reutilizables por hub y manifestcheck: `CheckInstallable(installed, candidate)`, `CheckUpgradable` (matriz de compat: el candidato cumple sus requires Y ningun dependiente instalado queda fuera de rango), `CheckUninstallable`, `Dependents`, `UninstallOrder` (cascada en orden inverso), `ResolveOrder(manifests) ([]key, error)` (topologico determinista; un `provides` satisface el require; arista opcional que cerraria un ciclo se descarta) y `ResolveInstall(installed, batch)` para presets. Errores tipados (usar `errors.As`; varios se devuelven con `errors.Join`): `ErrMissingDependency{Addon,Required,Range,Have}`, `ErrIncompatibleVersion{Addon,Required,Range,Have}` (en un upgrade de un base, `Addon` es el dependiente que quedaria fuera de rango), `ErrDependencyCycle{Path}`, `ErrHasDependents{Addon,Dependents}`. Los opcionales nunca bloquean. `Installer.EnforceAddonRequires` = `RequiresOff|RequiresWarn|RequiresEnforce` (vacio = `warn`; `ParseRequiresMode`): `warn` solo loguea `installer.requires_unmet` (op, addon_key, err) y sigue; `enforce` rechaza en `Install`/`Upgrade` (en `Upgrade` como `*UpgradeError` fase validate) y en `Uninstall`. `Install` usa la matriz de upgrade porque tambien es la ruta de "Actualizar" del marketplace. **Desinstalar con dependientes**: sin cascada implicita nunca; `UninstallWithOptions(org, key, UninstallOptions{DropSchema, Cascade})` con `Cascade:true` (explicito, vale en cualquier modo) desinstala dependientes primero. **Limites conocidos (leer antes de activar `enforce`)**: (a) el instalador conoce los requires de lo ya instalado SOLO por el registro de lifecycle del proceso; un addon con fila en `metacore_installations` pero sin lifecycle cargado cuenta como instalado (key+version) pero sin requires/provides: no bloquea una desinstalacion ni una actualizacion de su base (falso negativo, no falso positivo). (b) `inRange` da por cumplido un rango o una version que no parsea (intencional: los validadores son dueños de la sintaxis) y aplica la tolerancia de pre-release a CUALQUIER rango (`1.3.0-rc.1` cumple `>=1.3.0` y `^1.2.0`), distinto del `Check` estricto de `preset/flatten.go` y `chain.go`. (c) Si el require se cumple via `provides`, la version NO se valida. (d) check-then-act sin lock por org: dos operaciones concurrentes pueden pasar ambas el chequeo. (e) La cascada NO es atomica (si falla a mitad quedan desinstalados los dependientes ya procesados y se conserva el resto) y aplica `DropSchema` a TODOS los dependientes (borra sus datos): previsualizar con `UninstallOrder` y confirmar aparte antes de exponerla. (f) Un error de BD al leer los instalados no bloquea en `warn`/`off` (solo loguea `installer.requires_lookup_failed`); en `enforce` falla cerrado. **Action required (ops)**: en ops el registro de lifecycle se llena en el boot con `convertLegacyManifest` (`backend/services/metacore_ports.go`), que copia `Provides` pero NO `AddonRequires`; tras un reinicio o en otra replica `Dependents()` devuelve vacio, asi que `enforce` dejaria desinstalar `customers` con sus dependientes y `Cascade` dejaria huerfanos. Ademas `mirrorKernelInstallStatus` (`addon_service.go`) inserta filas con version `0.0.0` que daran falsos `ErrIncompatibleVersion`, ops no usa `ResolveInstall` para ordenar presets y su Uninstall propio (`handlers/addon.go`) no pasa por el instalador del kernel. **Antes de activar `enforce`**: (1) el resolutor debe ver los requires tras un reinicio (fuente persistida, o que ops proyecte `AddonRequires` en `convertLegacyManifest`); (2) arreglar las filas `0.0.0` de ops; (3) confirmado por test: un error de BD no bloquea en `warn`; (4) advisory lock por org alrededor de chequeo+operacion; (5) orden topologico de presets en ops con `ResolveInstall`; (6) previsualizacion y confirmacion de la cascada. El `manifest_hash` sale del `manifest.json` del bundle, asi que el nuevo campo `addon_requires` NO provoca hot-swap masivo. Pruebas: `installer/requires_test.go` (diamante, ciclo, opcional, rango, provides, cascada, modos).
- `manifest/v3`, `manifest`, `dynamic`, `runtime/wasm` (aditivo; **P4 / K4 secuencias v2**, ABI 1.21): `Sequence` gana `scope: "column"` + `scope_column` (un contador por valor de columna: serie por emisor, expediente por consultorio), `period: none|year|month|day` (reinicio por periodo UTC), `gapless` (el contador sube DENTRO de la transaccion que inserta la fila: un INSERT fallido libera el numero; el `sequence_next` suelto lo rechaza) y `assign_on: create|transition:<stage>` (el folio se emite al entrar a la etapa; el Update corre en transaccion). Tokens de formato `{yyyy} {yy} {mm} {dd} {scope}` (`FormatSequenceAt`). Host: `sequence_next` acepta `scope_value` (`Host.WithSequenceNextScoped` / `Service.NextSequenceScoped`; un host solo con el backend viejo rechaza un `scope_value` con `scope_unsupported`). Validacion en v3 + legacy (`ValidateSequenceShape`) y proyeccion `from_v3`. Las secuencias existentes no cambian de comportamiento ni de particion. Reglas y limites: `{scope}` con columna de scope vacia responde 422 (nunca `{scope}-001`); un scope+periodo > 64 caracteres se sustituye por un hash estable (varchar(64) de Postgres); crear directo en la etapa de `assign_on` numera al crear; en `gapless` un folio explicito del cliente se rechaza (`protected_field`, el system principal queda exento); el corte de periodo es UTC por defecto y `Config.SequenceClock` lo corta en el calendario de la org (NO usar `period` en series fiscales sin cablearlo); `assign_on: transition` solo lo emite `Service.Update` (no `data_mutate`/`data_batch`). Test CON-01: 50 creaciones concurrentes => 50 folios unicos (gapless: 1..50), en SQLite y en Postgres (`TEST_POSTGRES_DSN`).
- `manifest/v3`, `manifest`, `dynamic`, `runtime/wasm` (aditivo; **P5 / K5 reglas que piden aprobacion**): `contributions.rules[].then.kind: "request_approval"` + `then.approval{roles,reason_required,expires_hours,label}`. La regla es un guard PRE-escritura: cuando su `when` se cumple sobre la fila a escribir, la escritura no se aplica; se aparca como `ApprovalRequest` y la superficie responde `approval_required` (REST: `ApprovalRequiredError` con el id; wasm `data_mutate`/`data_batch`: el sobre lleva `error.code = approval_required` y ahora `error.policy{key,label,roles,reason_required,expires_hours}` + `error.context{expr,values}`). Al aprobar, la MISMA escritura se repite saltando solo esa regla. Diseno unico con las restricciones de columna (`on_violation: request_approval`): `ConstraintDef.Invert` invierte la polaridad (la regla dice que dispara, la restriccion que debe cumplirse), `ModelDefinition.RuleGuards` las proyecta desde `from_v3` y **`dynamic.BuildModelConstraints(md)`** las junta con las restricciones de columna, `rules` y `locking` para el `ConstraintResolver` del host (los hosts que armaban `ModelConstraints` a mano deben usarlo para recibir las reglas). Validacion: `approval` obligatorio con `request_approval` y prohibido con otros kinds; `event_types` no se admite (el guard revisa todo create/update); el modelo debe ser propio. Una regla solo vuelve a pedir aprobacion en un UPDATE si la fila ANTES no la disparaba o si el patch cambia una columna que su `when` lee (renombrar un registro aprobado no la repite). `Service.UnwiredRuleGuards(ctx, defs)` lista (y loguea `rule_guards.unwired`) las reglas que el `ConstraintResolver` del host no devuelve: llamarlo tras instalar/actualizar un addon. El pre-write de reglas `flag`/`notify` y `CrossRule` quedan igual (P6 invariantes y `sum_lte` iran como efectos del mismo motor).
- `manifest/v3`, `manifest`, `dynamic`, `runtime/wasm` (aditivo; **P4 / K4 secuencias v2**, ABI 1.21): `Sequence` gana `scope: "column"` + `scope_column` (un contador por valor de columna: serie por emisor, expediente por consultorio), `period: none|year|month|day` (reinicio por periodo UTC), `gapless` (el contador sube DENTRO de la transaccion que inserta la fila: un INSERT fallido libera el numero; el `sequence_next` suelto lo rechaza) y `assign_on: create|transition:<stage>` (el folio se emite al entrar a la etapa; el Update corre en transaccion). Tokens de formato `{yyyy} {yy} {mm} {dd} {scope}` (`FormatSequenceAt`). Host: `sequence_next` acepta `scope_value` (`Host.WithSequenceNextScoped` / `Service.NextSequenceScoped`; un host solo con el backend viejo rechaza un `scope_value` con `scope_unsupported`). Validacion en v3 + legacy (`ValidateSequenceShape`) y proyeccion `from_v3`. Las secuencias existentes no cambian de comportamiento ni de particion. Test CON-01: 50 creaciones concurrentes => 50 folios unicos (gapless: 1..50), en SQLite y en Postgres (`TEST_POSTGRES_DSN`).
- `manifest/v3`, `manifest`, `dynamic` (aditivo salvo lo marcado; **P3 / K3 máquina de etapas estricta**): (1) `Transition` gana `guard` (predicado `<arit> <op> <arit>` sobre la fila fusionada), `roles` (403 si el actor no los tiene), `requires_fields` (422 `required` por columna), `approval` (la transición queda como `ApprovalRequest` pendiente y se aplica al aprobar; reutiliza la maquinaria de aprobaciones por constraint con clave `transition:<from>-><to>`; el replay salta solo esa compuerta) y `sla{hours,on_breach}` (metadato, el kernel no ejecuta la brecha). (2) `Stage.editable_when_locked[]`: columnas que siguen editables en una etapa `locked` (`CheckStageLock`). (3) Validación en las dos superficies (v3 + legacy) y proyección `from_v3`; esquema JSON actualizado en sus 2 copias. (4) **Modo aviso de un release**: regla `final_stage_outgoing` (una transición que sale de una etapa `is_final` sin bloque `approval`, es decir sin "reopen" explícito) es aviso en install/upgrade y error al publicar (`Strict`); y `Config.StrictStageCreate` (por defecto apagado: crear directamente en una etapa final/locked solo se registra como `stage.create_in_final`; encendido responde 422 `invalid_transition`). Tests: VEN-01 (final no se revive), VEN-04 (entregado de solo lectura), TAL-01 (roles/campos requeridos), reapertura con aprobación.
- `dynamic`, `manifest`, `manifest/v3`, `metadata`, `modelbase` (aditivo y retrocompatible; sin `_children` el Create es idéntico): **crear un registro padre con sus filas hijas en una sola llamada**. Las relaciones `one_to_many` aceptan `create_inline` (exige `embed: true`, sin `readonly`; `through` debe ser un modelo del manifiesto y `foreign_key` columna suya) y `min` (>= 0, solo con `create_inline`) en `RelationDef` y `v3.ModelRelation`, en los dos esquemas JSON, en `FromV3`, en `v3.Validate` y en la validación legada; ambos viajan en `RelationMeta` (`modelbase.RelationDef` los lleva del host a los metadatos). `Service.Create` acepta `input["_children"] = {"<relación>": [filas]}`: lo saca antes de validar (el input original conserva `_children`, así que el replay de una aprobación lo incluye), responde 422 por campo (`_children.<relación>` con `invalid_relation` / `invalid_type` / `min`, `_children.<relación>.<i>` para una fila que no es objeto), verifica el permiso de crear de los hijos antes de escribir el padre, y tras crear el padre crea cada hijo con el `Create` del modelo hijo (fórmulas, rollups, hooks, eventos) inyectando `foreign_key`, `id` y el `scope` de la relación. Si una fila falla se deshacen padre, renglones e hijos escritos (`undoDocument` + nuevo `hardDeleteRows`) y el error cae en `_children.<relación>.<i>.<campo>`. **El host debe cablear `Config.InlineRelationsResolver` (con `dynamic.DeriveInlineRelations(def)`)**; sin él `_children` se rechaza. Docs: `docs/inline-relations.md`. Pruebas: `dynamic/inline_children_test.go`, `manifest/v3/inline_relations_validate_test.go`, `manifest/inline_relations_validate_test.go`, `manifest/dyntest/from_v3_relation_create_inline_test.go`, `metadata/relations_test.go`. Versión sugerida: v0.283.0.
- `manifest/v3`, `manifest`, `dynamic` (aditivo; sin cambio para los manifiestos existentes): **columnas gestionadas visibles en tablas** con el flag declarativo `columns[].show_in_table: true`, valido solo en `id`, `created_at` y `updated_at` (el kernel las inyecta, asi que declararlas solo documenta la forma fisica y NO se muestran por defecto, como hasta ahora). Con el flag, `DeriveTableColumns` agrega la columna (ordenable, con `label`/`display`/`visibility`/`read_permission`) despues de las declaradas; vive en `ModelDefinition.DisplayColumns`, nunca en `Columns`, asi que DDL, validacion y formularios no la ven. Rechazado en cualquier otra columna y con `visibility` `modal`/`list`. Documentado en `docs/audit-columns.md`. (El nombre `display` ya era el renderer de celda y `list` un valor de `visibility`.)
- `manifest/v3`, `manifest`, `dynamic` (aditivo, retrocompatible): **condicion por fila como dato** para acciones y CRUD. `v3.RowCondition` (`eq neq in not_in gt gte lt lte truthy falsy` + grupos `all`/`any` anidables, mismos nombres que `ActionCondition` del SDK; los alias legacy `equals`, `==`, `!=`, `notin`, `present`, `set`, `blank`, `empty` siguen evaluando) con `Eval`/`Validate`; `Condition.conditions` y `RecordFieldCondition.conditions` aceptan grupos y `ConditionDef.RowMatches` es el evaluador compartido. Nuevo `models[].row_conditions {update, delete}` (cada uno con `error_key`) que el servidor evalua contra la FILA PERSISTIDA, no contra el body: `Service.Update`/`Delete` rechazan con 409 `row_condition_failed` (`RowConditionError`, `Config.RowConditionResolver`) y `Service.ExecAction` rechaza con 409 `action_condition_not_met` (`ActionConditionError`) antes de despachar, aunque el boton se oculte. Validacion de forma, operadores y columnas existentes; incompatible con `append_only`. Esquema v3 y `docs/spec/v3/README.md` actualizados.
- `runtime/wasm`, `runtime/compiled`, `manifest`, `lifecycle`, `dynamic`, `dispatch` (aditivo; **paridad addon declarativo / modulo nativo**, un solo nucleo): (1) `Host.LoadNative`/`NativeCall`: un modulo compilado en el binario registra exports Go que entran por el MISMO seam que un export wasm (`Invoke*`), con la misma invocacion (tenant, capabilities, guards, emit-on-commit) y los imports de datos/eventos expuestos por las mismas funciones `execute*`; un export Go gana al wasm homonimo. (2) Paquete nuevo `runtime/compiled`: UN `Dispatcher` sobre `Host.InvokeForInTx` con adaptadores para cada tier (`Actions` = `dynamic.ActionDispatcher` para acciones y `on_transition compiled:`, `Schedule` = `schedule.Dispatcher`/`webhookin.ResultDispatcher`, `APIRoute`, `Hook` = `lifecycle.HookDispatcher`, `Formula` = `dynamic.FormulaInvoker`, `CallRaw`/`Call` para backfills). Falla cerrado: sin ejecutor, addon no instalado, simbolo invalido o salida malformada es un error, nunca un OK falso; un `{success:false}` es rechazo (accion/hook) o error (schedule/webhook). Como `Actions` es un `ActionDispatcher` normal, la idempotencia, aprobaciones, supervisor, motivo y `requires_state` de `Service.ExecAction` aplican a handlers compiled (prueba e2e con sqlite). (3) Gramatica: `handler.type=compiled` se proyecta como `wasm` (acciones, tools, suscripciones); formulas Tier-3 aceptan `compiled:<fn>` (esquema + validadores v3 y legacy; sin ejecutor una formula compiled falla en vez de omitirse); `HookTarget` `compiled` (`lifecycle.HookTargetCompiled`); los simbolos compiled no crean un backend wasm por si solos y solo entran al whitelist de `backend.exports` si ya hay handlers wasm; `dispatch` resuelve una suscripcion `compiled` sin registro por el invoker en vez de dead-letter; los hooks `on_transition` de `compiled:` pasan el simbolo en `Trigger.Export`.
- `manifest/v3`, `manifest`, `modelbase`, `dynamic` (aditivo, retrocompatible): **`columns[].write_permission`**, gemelo de `read_permission` para escritura. Solo los titulares del permiso pueden CAMBIAR la columna por el create/update generico; los demas reciben 403 (`ColumnWriteDeniedError`, codigo `column_write_denied`, modelo y columna); el valor que un formulario reenvia sin cambios se descarta en vez de fallar el guardado; un llamador de sistema no se filtra y las acciones declaradas escriben por su propio camino. Misma decision de permiso que la lectura (`Config.ColumnReadChecker`/`Permissions`). Validacion: clave con forma de permiso y declarada en `rbac.permissions` si es del propio addon, incompatible con `protected` y `generated`. Se deriva en `modelbase.ColumnDef.WritePermission` (`writePermission`) y `Service.ColumnWriteMask(ctx, model, user)` lista las columnas que el llamador no puede cambiar para servirlas de solo lectura. Requiere `ValidationSchemaResolver` como `protected`. Docs: `docs/spec/v3/README.md`.
- `colorx` (nuevo paquete, aditivo, solo stdlib): espejo en Go del primitivo de contraste del SDK. `ParseColor` (hex, rgb, hsl, oklch), `RelativeLuminance`, `ContrastRatio`, `OnColor` (texto legible, objetivo WCAG AA 4.5:1), `EnsureContrast` (ajuste de luminosidad OKLCH), `PickBacking` (mejor fondo para un logo) e `ImageTone` (color medio, luminancia y `light|dark|mid` de PNG/JPEG/GIF; WebP/SVG: `ErrUnsupportedImage`). Vectores de conformidad compartidos con el SDK en `colorx/testdata/contrast-vectors.json` (tolerancia 0.01). Docs: `docs/colorx-contrast.md`.
- `genui/v2` (aditivo y retrocompatible; una tabla sin estas propiedades valida y se ve igual): **presentación de `table` para feeds (widget «En vivo»)**. Bloque: `max_height` (`sm|md|lg`, alto máximo con scroll interno y cabecera fija; la medida la define el SDK) y `density` (`compact|comfortable`). Columna: `variant` (`text|badge|icon_text`), `tones` (valor -> `$defs/tone`, el mismo enum que `status_tones`), `labels` (valor -> texto o `{"$t"}`, nuevo `$defs/i18nLabel`) e `icons` (valor -> `$defs/iconName`); máximo 32 entradas por mapa, claves de 1 a 64 caracteres. Regla en Go: `tones`/`labels`/`icons` solo con `variant` `badge` o `icon_text` (`genui.invalid_block`). Descripciones del esquema para la IA, ejemplo en `docs/agent-show-ui.md`, vectores `table-*` y `conformance.lock` actualizados. `format: "relative_date"` ya era válido; lo aplica el SDK. Versión sugerida: v0.282.0.
- `agent`, `genui/v2`, `manifest/v3` (aditivo; `show_chart` y el embed `ui` v1 siguen igual): **herramienta `show_ui` del agente, un solo camino para lo que la IA muestra**. (1) `genuiv2.Profile` + `Options.Profile` + `genuiv2.AgentProfile()`: perfil de validación por superficie que SOLO estrecha el contrato (rechaza, nunca arregla): lista blanca de bloques (chart, metric, stats, table, map, timeline, text/markdown, section/grid/tabs, kpi_card, ref…; `ext`/`slot`/`settings`/form/wizard/confirm/media y `component` fuera), de verbos de acción (navegación interna y estado; sin `invoke`/`submit`; `emit` solo de los ids que inyecta el host), de tipos de fuente (`q` solo `t:`/`r:`, `widget`, `inline`; sin `plan`; hook `SourceAllow` del host), `SourceOnlyBlocks` (chart/table/stats/map/metric/kpi_card no admiten `rows`/`items`/`points`/`spark` ni un `value` tecleado: la cifra viene de una fuente) y límites propios (64 KB, 24 bloques, profundidad 4, 4 fuentes, 12 acciones, 20 filas inline, 3 gráficas); enlaces externos apagados (`Profile.Options()`). Códigos estables nuevos `genui.profile.*` (`genuiv2.ProfileCodes()`, fuera de `AllCodes()`: no son del contrato). El perfil corre ANTES del esquema para que un bloque prohibido se reporte como tal. (2) `agent.ShowUITool` (`show_ui`): recibe `doc` genui/v2 (+ `fallback`, `inline_sources`), expande refs con el catálogo del host, valida con el perfil, exige que el modelo declare sus `inline`, autoriza CADA fuente con la identidad de la conversación, audita (hash sha256 del documento + fuentes) y devuelve `*ShowUIResult` con la clave `ui`; un documento no aceptado devuelve `*agent.UIRejection` (JSON con `code`, `path`, `message`, `hint`, `retryable`, `max_retries: 2`: el host cuenta los reintentos). Falla cerrado: sin `SourceResolver` no hay fuentes, y si el audit falla no se muestra. `list_blocks` y `list_widgets` (`NewListBlocksTool`/`NewListWidgetsTool`) son de solo lectura y dejan al modelo COMPONER con `{type:"ref"}` y `{widget}` en vez de reinventar. (3) Puertos del host sin acoplarse a Ops (`agent/ui_host.go`): `SourceResolver`, `UICatalog` (`ListBlocks`/`ListWidgets`/`ExpandRefs`), `UIAuditor`, `UIAuthorizer` (los tres juntos), `UIHost`, `UIIdentity` (org/usuario/conversación/scope desde `ConversationContext`, nunca de parámetros del modelo). (4) `manifest/v3.ExpandDocBlockRefs(doc, catalog)`: la misma expansión de `ExpandBlockRefs` para UN documento (un mensaje del chat) contra el catálogo que el host ya filtró por addons habilitados y permisos del usuario. (5) `ChatEmbed`: `type:"ui"` con `version:"genui/v2"` y el documento en `ui_v2` (el v1 sigue en `ui`; el cliente lee el campo que `version` nombra), `fallback` de texto y `DowngradeEmbeds(embeds, caps)` (usa `genuiv2.Downgrade`: bloque sin soporte → su `fallback`; cliente solo v1 → spec v1; sin salida posible → embed `type:"text"` con el fallback). Un `ui` v2 de OTRA herramienta se revalida con el perfil del agente (`EmbedBuilder.SetUIOptions` lo cambia). (6) `tools.OutcomeSatisfier`: un `show_ui` exitoso respalda la afirmación «aquí está el gráfico» de `show_chart` y viceversa. **Deprecado**: `ShowChartTool`/`NewShowChartTool` (cifras tecleadas por el modelo; sin fuente verificable). Sigue funcionando igual; `ShowChartTool.EmitUI()` y `ChartSpec.UIDoc()` lo traducen a un documento v2 con fuente `inline` (bar/line/area/pie/donut; el resto de tipos conserva el embed `chart`) solo mientras se migra, y el embed pasa a `ui` v2. Docs: `docs/agent-show-ui.md`. Pruebas table-driven en `genui/v2/profile_test.go`, `agent/show_ui_tool_test.go`, `manifest/v3/block_refs_doc_test.go`.
- `manifest/v3` (aditivo y retrocompatible; los widgets existentes validan igual): **widgets de tablero `kind: "block"` y bloques con nombre reutilizables**. (1) `contributions.dashboard[]` acepta `kind: "block"` con `ui` (documento genui/v2 validado con la MISMA funcion que `PageDef.ui`, `i18n: "keys"`, tope 64 KB; prohibe `query`/`expose`; los demas kinds no pueden llevar `ui`) y `refresh_s` (entero >= 10, cualquier kind, poll de respaldo). (2) `contributions.blocks[]` (`{key,title?,permission?,ui}`): un bloque se define UNA vez y se referencia desde un widget (`block: "<key>"` o `"<addon>.<key>"` de un addon en `requires`; exclusivo con `ui`) o desde cualquier cuerpo genui con el nodo `{"type":"ref","ref":"..."}`. (3) `ExpandBlockRefs(m, foreign)` expande las referencias (idempotente, ciclos y profundidad > 3 son error, los `data` se fusionan, el `permission` del bloque se conserva envolviendolo en `section`); la validacion expande primero y luego valida con genui/v2, asi que el esquema genui y el SDK no conocen `ref`: **el host debe expandir al servir catalogo y paginas**. Esquemas actualizados en sus dos copias (paridad verificada) y pruebas en `manifest/v3/dashboard_block_test.go`. Docs: `docs/spec/v3/README.md`.
- `genui/v2` y `manifest/v3` (retrocompatible, aditivo, sin codigos de error nuevos): imagen y color de marca por punto en el mapa, para que el renderer muestre el logo de cada tienda, sucursal, dependencia o vehiculo en vez de un numero. El bloque `map` acepta `image_field` (columna de la fuente con la URL de la imagen/logo), `subtitle_field` (segunda linea bajo el nombre en popups y listas) y `color_field` (columna con el color de marca `#RGB`/`#RRGGBB`; solo tinta el anillo/iniciales del avatar, el color por estado sigue siendo `status`/`status_tones`); ambos solo con `source` (`genui.invalid_block` con `points`) y son claves de campo (`genui.pattern` si no lo son, nunca una URL literal). `MapView` (nav y panel de detalle) suma `image_field`, `color_field` y `subtitle_field` con los mismos nombres; el validador exige que sean columnas del modelo (`color_by` no cambia). La URL es dato no confiable: el renderer acepta solo https o ruta del mismo origen. Vectores de conformidad nuevos (1 valido, 3 invalidos), pruebas en `genui/v2/page_blocks_test.go` y `manifest/v3/ui_validate_test.go`, schemas actualizados en sus tres copias y `conformance.lock` recalculado (el SDK debe sincronizarse con este esquema).
- `genui/v2` (retrocompatible, sin codigos de error nuevos): `icon` en las opciones de `tabs` acepta el conjunto base (`map|cards|table|dashboard|list|calendar|chart`) **o** un nombre de icono que resuelve el host (p. ej. `MapPin` de lucide), con patron `^[A-Za-z][A-Za-z0-9]{0,63}# Changelog — metacore-kernel

All notable changes to this module are documented here.
Format follows [Keep a Changelog](https://keepachangelog.com/en/1.0.0/).

---

## [Unreleased]

### Security

- `inbound` (**seguridad**, endurece el dry-run de #626 tras su revisión adversarial; **cambio de comportamiento observable**): (1) **la redacción es DENEGAR POR DEFECTO**: un valor se muestra solo si la columna es de un tipo que no lleva texto libre (número, booleano, `date`/`datetime`, `uuid`/`ref`, valor entre las `options` declaradas) y el valor tiene esa forma, no es `protected`/`hidden`/`readPermission`/`generated`, el nombre no parece personal (lista ampliada es/en: `razon_social`, `cliente`, `contacto`, `ciudad`, `lat`/`lng`, `nss`, `pin`, `cvv`, `api_key`…; el nombre NO es la garantía) y `DryRunRedact` no la veta; todo texto (`text`, `string`, `textarea`, `email`, `phone`…) o tipo desconocido sale `{redacted:true}` salvo que el host lo permita con la nueva `DynamicExecutor.DryRunAllow(model, column) bool`. (2) **`from` ya no se devuelve** en la respuesta HTTP a un evento firmado, ni se guarda en `Receipt.Progress`, ni sale en `replayed`/`Handler.Receipts` (invariante «solo ids y códigos»): solo `Handler.DryRun` (panel) lo trae, con la misma redacción y **solo si el host cableó `DynamicExecutor.Authorize` y este responde `true` a la acción `"read"`** (nueva acción que `Authorize` debe conocer; sin ella el panel ve solo nombres y `to`). Los recibos sombra de #626 pueden conservar `from`: se purgan o se leen ya sin él. (3) El almacén que recibe `DynamicExecutor.Execute` con `Operation.DryRun` es de SOLO LECTURA (`dry_run_write_blocked` ante cualquier escritura), defensa en profundidad aunque una rama olvide `op.DryRun`; `DryRunSupporter` es autodeclarativo (documentado: no incrustar `*DynamicExecutor` para envolver `Execute`).
- `inbound`: **despliegue y claves** del dry-run. Un contrato con `dry_run` se serializa (`json.Marshal(Contract)`) con `schema_version: 2` y una marca de compuerta que una réplica SIN soporte rechaza al cargar (antes ignoraba `dry_run` y habría ejecutado el contrato de verdad: doble escritura); `Contract.UnmarshalJSON` la quita y rechaza un `schema_version` mayor y cualquier `requires:*` desconocido. **Orden: actualizar TODAS las réplicas antes de activar un `dry_run`.** Nuevos `Handler.SetDryRun(ctx, key, version, bool)` (recompila y revalida; antes un cambio sin re-registro dejaba el contrato compilado con el modo viejo) y `Handler.ContractStates()` (modo efectivo por contrato). `shadowKeyHash` pasa a `sha256("shadow\x00" + campos con longitud)`: ya no puede colisionar con una llave real `shadow|K`; los recibos sombra anteriores quedan huérfanos (solo historia; un reintento se evalúa de nuevo). `runChain.save` solo omite el guardado en la ejecución efímera del panel (`dry && rid == uuid.Nil`): una ejecución REAL con un `ReceiptStore` propio que devuelva ID cero vuelve a abortar por la cerca, como antes de #626.

### Fixed

- `inbound` (dry-run): la respuesta lleva `fidelity: "partial"` (la sombra NO evalúa columnas protegidas/generadas, unicidad, referencias, hooks, aprobaciones; ver docs) y un `record.update` sobre el id de una fila que un paso previo solo habría creado ya no da un falso `would_fail`: el id simulado es un uuid válido reservado y el paso se reporta con `on_simulated_row: true`.

 y sin claves de prototipo (`genui.forbidden_key`). Nuevo `$defs/iconName` y `tabIcon` pasa a `anyOf` (enum | `iconName`); un nombre invalido da `genui.pattern`. Todo documento valido hoy sigue valido; el vector invalido `tabs-option-icon-unknown` pasa a usar `rocket-ship` (un nombre sin guiones como `rocket` ahora es valido). 4 vectores validos y 7 invalidos nuevos, casos en `genui/v2/page_blocks_test.go` y `testdata/conformance.lock` actualizado. El validador Go no cambia (ya interpreta `anyOf` y `x-no-proto`; el patron no usa lookahead). El SDK debe sincronizar el esquema y los vectores.

- `genui/v2` (retrocompatible, sin codigos de error nuevos): el bloque `map` acepta `popup` (lista de nombres de columna de la fuente que se muestran al seleccionar un punto, maximo 8; misma semantica que `popup` de la vista `map` de `manifest/v3`), `precision` (`exact|city|country`, constante para todos los puntos), `precision_field` (columna con la precision por fila; excluyente con `precision`, `genui.invalid_block`) y `area_field` (columna con el area o codigo, p. ej. `country_iso`, que agrupa y rotula la burbuja). Mismos nombres y enum que `MapView` (#632). `popup`, `precision_field` y `area_field` solo aplican con `source` (como `fields`); `precision` constante tambien con `points`. Los nombres son claves de campo (`$defs/key`); no se verifica su existencia en la fuente porque el documento no declara su esquema. Vectores de conformidad nuevos (2 validos, 5 invalidos), pruebas table-driven en `genui/v2/page_blocks_test.go` y `testdata/conformance.lock` recalculado con el algoritmo de `scripts/sync-genui-vectors.sh` (nota: el SDK debe sincronizarse con este esquema).
- `manifest/v3` (retrocompatible, vista `map`): campos opcionales `precision` (`exact|city|country`, constante para todos los puntos del modelo), `precision_field` (columna con la precisión por fila; excluyente con `precision`) y `area_field` (columna con el nombre/código del área que rotula la burbuja, p. ej. `country_iso`) en `MapView` (nav y panel de detalle), con el mismo significado que el renderer de mapas del SDK (asteby/metacore-sdk#1493). Validación: enum, columnas existentes en el modelo y exclusión mutua. Schema JSON actualizado en las dos copias. Los manifiestos que no los declaran no cambian. Seguimiento: el bloque `map` de genui/v2 (puntos `points`/`source` + `fields`) tiene otra forma que la vista y no se ha tocado; añadirle precisión requiere antes soporte en el renderer genui del SDK.

- `genui/v2` (retrocompatible: todo documento v2 valido hoy sigue valido; sin codigos de error nuevos): el esquema y el validador aceptan los bloques de pagina que ya implementan los renderers del SDK (genui 2.3.0 y PR asteby/metacore-sdk#1487). (1) `tabs` extendido: `variant` (`tabs`|`segmented`), `default`, `keep_alive`, `chrome` (`card`|`bare`), `label`, `mobile` (`select`|`scroll`) y, por opcion, `icon` (conjunto cerrado `map|cards|table|dashboard|list|calendar|chart`), `permission` y `component`+`props` (bloque custom) como alternativa a `blocks`: exactamente uno de los dos (`genui.invalid_block` si vienen ambos, `genui.required` si ninguno; `props` exige `component`). (2) `section`: `area`, `mode` (`declarative`|`hybrid`|`custom`), `permission`, `on_denied` (`hide`|`notice`), `chrome`, `source`, `empty` y `component`+`props`; `title` deja de ser obligatorio; `mode:custom` <=> `component` (sin `blocks`), `declarative`/`hybrid` usan `blocks`. (3) `grid.areas`/`rows`/`mobile` y `columns` como lista de pistas (`auto`, `Nfr`, `Npx`, `minmax(Npx, Nfr|Npx)`, sin CSS libre): plantilla rectangular, cada hijo declara `area` (propiedad nueva en todos los bloques) y debe existir en `areas`; `rows`/`mobile`/`columns` en lista requieren `areas`. (4) Bloque `kpi_card` (`label`, `value`, `format`, `trend`, `tone`, `hint`, `cta`) y `action` por item de `stats`. (5) `map.select` (ruta `state.*` donde se escribe el punto seleccionado). `component` se valida con `<addon>.<nombre>@<n>` (misma definicion que `ext`, ahora `$defs/extName`/`extProps`, y sin segmentos de prototipo). Limites intactos (profundidad 6, 200 bloques, 128 KB) y un bloque desconocido sigue dando `genui.unknown_block`. `Downgrade` ya no falla con una opcion de `tabs` que solo tiene `component`. 77 vectores de conformidad nuevos (valid/invalid) y pruebas Go table-driven (`genui/v2/page_blocks_test.go`, casos de pagina en `manifest/v3`). **El esquema y los vectores se ampliaron en el kernel, no en el SDK**: `testdata/conformance.lock` se recalculo con el mismo algoritmo de `scripts/sync-genui-vectors.sh` y lleva la nota de que el SDK debe sincronizarse con este esquema tras el release (copia en `packages/genui/schema` con el job `genui-codegen`/paridad y su validador TS). NO incluido (el SDK aun no lo implementa): `params` con `$ref` a estado en fuentes, `ranking`, `range`, `filter_bar`, `badge`, verbo `notify`, `split`.
- `manifest/v3` (retrocompatible, fase 1 de páginas declarativas del sidebar): `contributions.pages[]` (`PageDef`: `key` snake_case único, `title` clave i18n, `icon`, `permission` con formato de clave con puntos, `ui` = documento genui/v2 con `i18n:"keys"`) y `NavItem.page` (referencia a una `key`; no se combina con `url`, `model`, `view_type`, `view` ni `group_by`). El cuerpo se valida con `genui/v2.Parse` (catálogo cerrado de bloques, `genui.unknown_block` para los desconocidos, profundidad, nº de bloques y bytes; tope previo de 128 KB y 32 páginas); no se duplica el esquema genui. Schema JSON actualizado en las dos copias (`PageDef`, `contributions.pages`, `NavItem.page`). Los manifiestos sin `pages` no cambian. TODO: los bloques propuestos que aún no están en `genui-v2.schema.json` (`grid.areas`, `section` custom, `map`, `ranking`, `range`, `filter_bar`, `params` con `$ref` a estado) se rechazan hasta que el esquema los incluya; sin validación cruzada cuerpo-manifiesto (widgets, modelos, acciones) ni `path`/`layout`/`requires`/`url_state`/`refresh` todavía.
- `inbound`: **modo dry-run (sombra)**. `Contract.DryRun` (`dry_run` en JSON, junto a `log`/`on_error`) hace que un contrato evalúe eventos firmados reales con la misma firma, esquema, idempotencia y alcance y registre en el recibo (`Receipt.Shadow`, pasos `would_*`) qué habría hecho SIN escribir: el `Handler` pone `Operation.DryRun` en todas las operaciones y `DynamicExecutor` (interfaz opcional `DryRunSupporter`; un ejecutor propio que no la implemente falla cerrado al registrar) resuelve `match`, tipos (#625), `when`, guarda de orden y lápidas sin llamar a `Create/Update/Delete/Restore/ExecAction/UpdateGuarded/DeleteSealed` ni tomar candados, y devuelve `Outcome.Would` (`create|update|upsert-create|upsert-update|delete|restore|transition|action`, filas, `changes {columna: {from,to}}`). `event.emit`, `notify`, `automation.enqueue` y `command.run` no se ejecutan (`would_emit|would_notify|would_enqueue|would_command`). Nunca salen los valores de columnas protegidas, ocultas, con `readPermission`, no declaradas o de nombre personal (más `DynamicExecutor.DryRunRedact`): solo el nombre de la columna. La reserva de idempotencia de la sombra vive en otro espacio de llaves, así que no impide aplicar de verdad el mismo evento; un reintento es `replayed` con el mismo resultado. Nueva API `Handler.DryRun(ctx, DryRunRequest)` para «probar con un evento de ejemplo» (sin firma, sin recibo, sin reserva), `ReceiptFilter.Shadow` y la cabecera `X-Inbound-Shadow`. Nueva columna `shadow` (bool, default false) en `metacore_inbound_receipts` (la crea el `AutoMigrate`). Los contratos sin `dry_run` no cambian. Docs: `docs/inbound-events.md`, «Modo sombra / dry-run».
- `dynamic` + `inbound` (endurecimiento de la guarda de orden, parte B, tras la revisión adversarial de #622; solo la ruta con guarda: `Update` y `Delete` públicos NO cambian): (1) **Cambio de comportamiento observable de `DeleteSealed`** (y por tanto de `record.delete` con `guard`): ahora publica SOLO el evento canónico `deleted` (antes `updated` + `deleted`) y no corre el hook after-update; el sello es un detalle de implementación y, al publicar, la fila ya está borrada (un suscriptor que releía la fila por id tras el `updated` no la encontraba). El `deleted` lleva como `before` la fila ya sellada y sin `after`; los hooks before-update, la validación y la auditoría del sello siguen corriendo dentro de la transacción. Quien se suscribía a `updated` para ver los borrados con guarda debe suscribirse a `deleted`. (2) Los pasos que `update` hace tras el `COMMIT` en el sello (pivotes, extensiones, líneas de documento) son de mejor esfuerzo: si fallan se registra en el log y el borrado sigue (`deleted`, limpieza de archivos y pivotes, hooks after-delete); `mergeExtensions`/`redactFor` no corren (no hay valor de retorno). (3) Sin inanición de conexiones: mientras la transacción de una escritura con guarda está abierta, TODA consulta (unicidad y referencias de la validación, `extensionBefore`, introspección de columnas, `tableHasDeletedAt`) usa la conexión de la transacción (`Service.queryDB`, handle en el `ctx` de la ruta con guarda; el `Update` público no lo establece y sigue en `s.db`): con un pool de una conexión ya no se bloquea y con concurrencia ≥ `MaxOpenConns` ya no hay inanición. (4) `claimRow` toma el candado con `SELECT id … FOR UPDATE` (filtro de organización intacto: otra organización = `ErrRecordNotFound` sin candado) en Postgres y MySQL/MariaDB, sin escribir una versión nueva de la fila (sin triggers de `UPDATE`/CDC ni `40001` por `SET col = col`); el `UPDATE` sin cambio queda solo para SQLite. (5) Nuevo `Service.CheckGuardField(ctx, model, field)`: la columna guardada no puede llevar `omitempty`/`omitzero` (salvo puntero) ni `json:"-"` en el struct del modelo (con `omitempty` y valor 0 desaparecía de la fila, se leía como `NULL` y nunca bloqueaba); `DynamicExecutor.CheckContract` falla al registrar con `guard_field_not_comparable` y `UpdateGuarded`/`DeleteSealed` lo verifican en cada llamada (`ErrInvalidInput`). (6) `DeleteSealed` juzga la guarda con una lectura previa antes de `runBeforeDelete`/`checkDeletable`: un borrado ya viejo responde `ErrStaleWrite` sin correr los hooks before-delete; el juicio que vale sigue siendo el hecho bajo el candado (si otra réplica la envejece entre ambos, los hooks ya corrieron y el borrado se rechaza igual; documentado). Docs en `docs/inbound-events.md`. **Para quien implemente `dynStore` propio:** sin cambios de interfaz (`CheckGuardField` es opcional y se detecta por aserción de tipo).
- `dynamic` + `inbound` (cambio ADITIVO de API; guarda de orden, parte B: atomicidad y varias réplicas): `dynamic.Service` gana `UpdateGuarded(ctx, model, user, id, input, *WriteGuard)` y `DeleteSealed(ctx, model, user, id, seal, *WriteGuard)`, con `WriteGuard{Field, Stale func(current any) (bool, error)}` y `ErrStaleWrite`. Hacen lo mismo que `Update`/`Delete` (validaciones, hooks, eventos canónicos `updated`/`deleted`, auditoría, permisos) pero la decisión "¿está viejo?" y la escritura ocurren bajo UN candado de fila en UNA transacción (un `UPDATE` sin cambio de la columna guardada toma el candado; luego se relee y se juzga el valor confirmado), de modo que vale entre réplicas: un evento viejo que leyó antes de que otra réplica escribiera uno más nuevo ya no lo pisa (`stale_event`, sin escribir ni publicar). `DeleteSealed` hace el sello y el borrado lógico en la misma transacción (rollback conjunto; un `updated` y un `deleted` tras el `COMMIT`): ya no queda una fila viva con el valor del evento si el proceso muere entre ambos, y el reintento converge también con `gt`. `Update` y `Delete` no cambian de comportamiento (su cuerpo se reutiliza). `inbound`: el ejecutor usa los métodos nuevos solo cuando la acción trae `guard`; el candado en proceso queda como optimización (la garantía es la BD, también cuando un delete y un upsert tienen `match` distinto); si la fila desaparece entre la lectura y la escritura se vuelve a juzgar (hasta 3 veces, luego `409 concurrent_modification`). **Para quien implemente `dynStore` propio (tests, fakes):** el puerto gana `UpdateGuarded` y `DeleteSealed`. Docs en `docs/inbound-events.md`.

- `manifest/v3` + `manifest` (retrocompatible, primer paso de `record.action` de `inbound`): campo opcional `Action.ingest` (`ingest: true`, por omisión `false`), proyectado a `manifest.ActionDef.Ingest`. Es la lista blanca cerrada de las acciones que un evento entrante podrá ejecutar; se exige el opt-in porque entre las acciones declaradas hay capturas de pago y operaciones destructivas. El manifest v3 rechaza `ingest: true` combinado con `approval`, `supervisor_policy`, `confirm_typed` o `placement` `table`/`create`. Schema editado en las dos copias. Nada cambia para las acciones existentes.

- `inbound` + `dynamic` (retrocompatible): acciones `record.action`, `record.transition` y `record.restore` para llevar un registro a cualquier estado o acción que el modelo ya declara, sin una acción nueva por caso. Mismos muros que `record.delete` (selección SOLO por `match` obligatorio y no vacío, `mapping` solo con claves del `match`, `max_rows` 1 por omisión y techo 100 con `409 too_many_matches`, organización y alcance de la ruta, idempotencia por recibo, `Condition`). `record.action {action, params, on_ineligible}` llama a `dynamic.Service.ExecAction` y solo corre acciones con `ingest: true` (PR anterior: nunca las que llevan `approval`, `supervisor_policy`, `confirm_typed` ni placement `table`/`create`); `RequiresState` no cumplido = paso `noop` con `reason: state_not_eligible` (o `409` con `on_ineligible: fail`); si la acción declara `idempotency` el kernel pasa `<recibo>:<acción>:<fila>`. `record.transition {to}` escribe el `stage_field` del modelo y deja que `Service.Update` valide la transición (`422 invalid_transition`; `from == to` = `noop`); `record.restore` usa `Service.Restore` sobre las lápidas (`TombstoneFinder`/`GormTombstones`). `DynamicExecutor.Authorize` recibe `action:<key>`, `transition:<to>` o `restore`. `CheckContract` rechaza al registrar una acción inexistente o sin `ingest: true`, un `to` fuera de la máquina, `transition` sobre un modelo sin máquina y `params` fuera de los `Fields`. `ActionStep` gana `noop`/`reason`; `result.noop` y `result.affected` para los pasos siguientes. `Target` (`/targets`) gana `actions_available`, `stage`, `restorable` e `ingest_cursor` (helpers `IngestActions`, `StageOf`, `Restorable`; fixture `inbound/testdata/targets.json`). `dynamic.Service` gana `ActionDef` y `ActiveStageMachine` (accesores de solo lectura; `ExecAction` y la máquina de estados no cambian). Dry-run: `Operation.DryRun`/`Outcome.WouldDispatch` quedan listos en el ejecutor (resuelve fila, estado y parámetros sin despachar nunca); `inbound` aún no tiene modo dry-run. **Para quien implemente `Executor` propio:** declarar `OpAction`, `OpTransition` y `OpRestore` en `OpSupporter` (si no, el contrato se rechaza al registrar) y manejar `Operation.ActionKey/Params/OnIneligible/To/DryRun`. **Para quien implemente `dynStore` propio (tests, fakes):** el puerto gana `ExecAction`, `Restore`, `ActionDef` y `ActiveStageMachine`. Docs en `docs/inbound-events.md`.

- `inbound` (retrocompatible): la condición `when` de las acciones gana `ne` e `in` (`Condition.Ne`, `Condition.In`), con la semántica de `webhooks.Condition` (solo escalares): ruta ausente → `eq`/`in` falsos y `ne` verdadero; números por valor, nunca iguales a una cadena. Exactamente un operador entre `eq|ne|in|exists`; `in` de 1 a `MaxConditionIn` (50) valores. Se valida al registrar con error `invalid_condition` e índice de la acción (`ErrInvalidContract`). Los contratos con `eq`/`exists` se comportan igual. Docs en `docs/inbound-events.md`.


- `inbound` (RFC 0003 §2.4, retrocompatible): guarda de orden declarativa `guard {field, path, op}` (`gte`|`gt`) por acción `record.*`, contra eventos firmados tardíos o reintentados. El valor del evento (`payload.*`, RFC 3339 o entero; se compara con `ingest.CompareCursor`) debe cumplir `evento op fila[field]`; si no, el paso queda `skipped` con `error_code: "stale_event"` y el recibo sigue `applied` sin escribir nada. Un `updated` atrasado no resucita una fila borrada (con borrado lógico busca la lápida más reciente por el mismo `match`, organización y alcance) y un `deleted` viejo no borra una fila recreada más nueva; un `record.delete` con guarda escribe `fila[field]` = fecha del evento y luego hace el borrado lógico, sellando la lápida (no es una sola transacción: `dynamic.Service` no la ofrece). Valor ausente o `null` = se aplica (uno presente que no parsea falla con `guard_value_invalid`; ver Fixed). `CheckContract`: `field` columna escribible y mapeada (`guard_field_not_mapped`; en `record.delete` solo escribible) y, para upsert/create en modelos con borrado lógico, `DynamicExecutor.Tombstones` (`TombstoneFinder`, `GormTombstones` incluido; `guard_tombstones_unavailable`). `Operation` gana `Guard`, `Outcome` gana `Stale`. **Para quien implemente `Executor` propio:** implementar `GuardSupporter` y honrar `Operation.Guard`. Docs en `docs/inbound-events.md`.

- `inbound` + `modelbase` + `dynamic` + `manifest` (retrocompatible): fuente única de las columnas escribibles por una entrada y metadatos de destinos para el constructor de la UI. `inbound.SystemFields` (unión de la lista del kernel y la del host OPS: añade `branch_id`, `entity_id`, `created_by`, `updated_by`), `WritableColumns(meta)`, `MatchCandidates(meta)` (únicos e índices únicos compuestos/parciales, ignorando `organization_id`), tipo `Target` y `TargetSource`; fixture `inbound/testdata/targets.json` para el SDK. `CheckContract` valida ahora también las claves de `mapping` contra `WritableColumns` (antes solo `match`): un contrato que mapea una columna de sistema/readonly/generada/protegida falla al registrar. `modelbase.ColumnDef` gana `Required/Unique/Generated/Protected/Default` y `TableMetadata.UniqueIndexes` (opcionales; `dynamic.DeriveTableColumns` y `dynamic.DeriveUniqueIndexes` los pueblan; los únicos compuestos de un manifest v3 viajan en `ModelDefinition.Indices` sin `where`, informativos, sin DDL). Docs en `docs/inbound-events.md`.
- `webhooks` (retrocompatible, apagado hasta configurar `Config.HostID`): anti-bucle saliente. `Declarative.PropagateOrigin *bool` (nil = true) estampa en la raíz del cuerpo (también con `transform.body` propio y `payload_fields`) `_origin = "<host_id>:sub:<key>"` y `_hop = _hop entrante + 1` (el `_hop` del payload del evento, que `inbound` ya deja en `event.emit`; 0 si no nació de una entrada), sin pisar lo que el mapeo defina; nuevo `Config.HostID` (vacío = no se estampa nada). Cada entrega declarativa envía `X-Correlation-Id` (`event.correlation_id` o, si falta, `event.id`) y lo copia a `event.correlation` en el cuerpo por omisión (campo opcional). Prueba OPS→X→OPS contra `inbound` real (`origin_loop`, `_hop` creciente). No toca `inbound/`. Docs en `docs/webhooks-declarative.md`.

- `inbound` (RFC 0003 §2.4, retrocompatible): acción `record.delete` en la cadena, para que un `<modelo>.deleted` del sistema origen retire el registro en el destino. Selección SOLO por `match` (columnas declaradas; sin id ni sin filtro), mismo muro que `record.update` (organización de la ruta, alcance entidad/sucursal) más el gate opcional `DynamicExecutor.Authorize` (lista blanca de modelos escribibles y permiso `<modelo>.delete`; también cubre create/update/upsert cuando se configura). `mode` `soft` (por omisión, `dynamic.Service.Delete`, exige `deleted_at`) o `hard` (deshabilitado salvo `HardDeleter` + `HardDeleteModels` del host); `max_rows` (1 por omisión, techo 100, `MaxDeleteRows`): más coincidencias que el tope = `409 too_many_matches` sin borrar nada. Idempotente: sin coincidencias el paso queda `done` con `not_found` y el recibo `applied`. Respeta `when`; `result.id`/`result.affected` disponibles para pasos siguientes. `Operation` gana `DeleteMode`/`MaxRows` (`Route.Op = OpDelete`), `Outcome` gana `Affected`/`NotFound`, `ActionStep` gana `affected`/`not_found`. **Para quien implemente `Executor` propio:** manejar `OpDelete`. Docs en `docs/inbound-events.md`.

- `genui/v2` (ADR 0001 del SDK, retrocompatible, paquete nuevo; `genui` v1 intacto): validador Go del contrato `genui/v2`. **Fuente única: el JSON Schema** (`genui/v2/schema/genui-v2.schema.json`, embebido con `//go:embed`; hoy se edita en el SDK `packages/genui/schema` y se copia con `scripts/sync-genui-vectors.sh <sdk>`, que fija el hash en `testdata/conformance.lock`; `go test` falla si esquema o vectores no coinciden con el lock). El paquete interpreta el mismo subconjunto cerrado de JSON Schema que el validador TS (patrones con lookahead traducidos a guardas en código; `\s` de JS) y solo escribe a mano lo que el esquema no expresa (gramática de `$ref`, profundidad/totales, ids únicos, destinos de `open`/`submit`, enlaces seguros). API: `Parse(v, Options)`, `ParseAny` (v1 o v2 -> v2 normalizado), `Upgrade`/`UpgradeV1`, `Downgrade(doc, *Caps)`, `SchemaJSON()`, `Error{Code}` con 37 códigos estables (`genui.*`) y límites 128 KB / profundidad 6 / 200 bloques. Bloques nuevos `map` (puntos/fuente, tono por estado, leyenda, cluster, tooltip, panel de detalle), `metric` (KPI con tendencia, umbrales por severidad y sparkline) y `diagram` (nodos+aristas cerrados, sin mermaid ni HTML). 238 vectores de conformidad compartidos con `@asteby/metacore-genui` corren en `go test ./genui/v2`. No toca `manifest/v3` ni los esquemas del manifest (cero bumps).

- `manifest/v3` (RFC 0003, retrocompatible, minor): bloque opcional `events` (`emits[]` con `name`, `description` clave i18n, `aggregate`, `payload_schema` acotado sin `$ref` remotos, `sensitivity` public|internal|personal, `since`; `consumes[]` informativo), validado al cargar (`validateEvents`; límites 200 eventos, 16 KiB, profundidad 8, 500 nodos) y `v3.Catalog(manifests, CatalogFilter)`, función pura que agrega los eventos emitidos con filtro por addon y sensibilidad. **El nombre es EXACTAMENTE el que publica el bus (sin mapeo):** 1 a 3 segmentos, primero y último en minúsculas/snake, el del medio (solo con 3) PascalCase o snake; valen `stock.moved`, `checkout_paid`, `customers.invoice_paid`, `inventory.Transfer.created`. Un nombre CRUD canónico (`<addon>.<Modelo>.<acción>`, 3 segmentos con el medio en mayúscula) solo puede declararlo el addon dueño (primer segmento = `metadata.key`); el resto debe estar cubierto por una capability `event:emit` del propio addon (nombre exacto, `prefijo.*` o `*`), regla `event_emit_capability` solo de aviso en ambos modos durante esta minor. Schema editado en las dos copias; documentado en `docs/events-bus.md`. Es dato para la pantalla de integraciones: no concede capacidad ni toca el bus. Los addons existentes no cambian.

- `webhooks` + `webhooks/signing` + `runtime/webhookout` + `migrations` (RFC 0003 F2+F3, retrocompatible, **apagado por omisión**): suscripciones de emisión declarativas. `Webhook.Declarative` (nulo = webhook clásico, sin cambios) declara filtro (`all`/`any` con `eq|ne|in|exists` sobre `event.*`/`payload.*`), transformación del cuerpo (rutas `{{payload.x}}`, constantes, tablas `map:` y funciones cerradas `lower|upper|trim|default|map`; validada AL GUARDAR contra `Config.Schemas`: ruta inexistente = `ErrUnknownPath`), perfil de firma, llave de idempotencia (plantilla, estable entre reintentos, `X-Idempotency-Key` + huella `X-Metacore-Body-SHA256`), `ordering: none|per_aggregate` y `enabled` (apagado: los eventos se RETIENEN y salen con `SetEnabled(true)`). `webhooks.NewBridge(svc, opts).Attach(bus)` conecta el bus (router durable, dedupe por `event.id`) y solo alimenta suscripciones declarativas. Perfiles de firma en `webhooks/signing` (`hmac_simple`, `hmac_canonical_v1` = firma de V2 con `X-7L-Timestamp|Nonce|Signature` y ventana ±300 s, `bearer`, `bearer+hmac_canonical_v1`; vector de V2 en pruebas) con secretos por referencia (`Config.Secrets`, nunca guardados ni registrados) y verificación simétrica `signing.Verifier.Verify(ctx, VerifyRequest)` (rotación con solape, nonce por organización) para `inbound`. Salud: contadores, `consecutive_failures`, autodesactivación al umbral (`auto_disable_threshold`, 10 por omisión; `Config.OnAutoDisable`) y reanudación manual; 4xx salvo 408/409/423/425/429 = dead-letter, el resto reintenta con backoff y jitter; `Service.Requeue` (`POST /logs/:id/requeue`) y `POST /:id/enable|disable`. Seguridad: destino validado con la política de `runtime/webhookout` (nuevos `Policy.CheckURL`, `Policy.NewClient`, `RedactJSON`, sobre `netguard`: https, dominio, nunca IP ni redes internas), respuestas con claves secretas redactadas, payload retenido borrado al entregarse (`PurgeDeadPayloads` para los muertos). Migración `0012_webhooks_declarative` aditiva (columnas nulas/vacías/falsas; los webhooks existentes siguen igual sin configuración). Guía en `docs/webhooks-declarative.md`. **Endurecido tras revisión:** rutas del handler acotadas al propietario (404) con lista blanca de campos; `SecretResolver.ResolveSecret(ctx, ownerType, ownerID, ref)` por propietario (validado al guardar, `ErrSecretRef`); cuerpo mínimo (`transform` o `payload_fields`, rutas escalares, 256 KB); worker por lotes con topes por suscripción/propietario y bloqueados excluidos en SQL; `Delete` cancela y borra payloads; entregas declarativas siempre por el cliente protegido con destino revalidado (`Config.AllowInternalHosts`, `Config.EgressTLS`); índice único parcial de deduplicación; texto UTF-8 saneado; salud solo por fallos del destino con `UPDATE` atómicos; retención de payloads (`HeldRetention`/`DeadRetention`, `PurgeExpired`).

- `inbound` (RFC 0003 F4, paquete nuevo, retrocompatible, nada cambia hasta que un host lo monte): recepción genérica `POST /api/inbound/{org}/{contract}`. Contratos declarativos (`Contract`: clave, versión, JSON Schema sin `$ref` remotos, ruta `model|command` + `create|update|upsert`, `mapping` campo→ruta, `match`, `defaults`, plantilla de idempotencia, perfil de autenticación) cargados con `Registry.Register`/`LoadJSON`: un evento nuevo es un dato más un comando ya registrado, sin ruta por tipo. `Handler` (`net/http`) con puerto mínimo `Verifier` (los perfiles de producción los publica `webhooks`) e implementación local `HMACCanonicalV1` (`"{ts}.{nonce}.{METHOD}.{path}.{sha256hex(body)}"`, ±300 s, nonce 10 min por organización, rotación de secretos). `DynamicExecutor` aplica sobre `dynamic.Service` como principal de sistema de la organización de la ruta (nunca del cuerpo), con sucursal/entidad (RFC 0001). Idempotencia atómica por organización+contrato+llave (`replayed`, `409` si cambia el cuerpo, arriendo para reclamar procesos caídos) y bitácora `metacore_inbound_receipts` consultable sin cuerpo ni datos personales en claro (llave hasheada salvo `log.key_in_clear`). Errores uniformes (401/404/413/415/422/409/429/500; los 422 solo traen ruta y palabra clave, jamás valores; los 500 son genéricos), límite de tamaño y `TokenBucket` opcional. Endurecido tras revisión adversarial (nonces por organización con expiración amortizada y consumo diferido hasta pasar limitador/esquema, `TokenBucket` LRU y `TrustedProxies`, alcance entidad/sucursal obligatorio y fail-closed, `match` validado al registrar, cerca por intento en recibos, tope de rechazos). Docs en `docs/inbound-events.md`.

- `inbound` (RFC 0003 §2.4, retrocompatible): cadena de acciones por contrato. `Contract.Actions` (lista cerrada: `record.create|update|upsert` sobre el `Executor`, `event.emit` vía `EventEmitter`, `notify` vía `Notifier`, `automation.enqueue` vía `AutomationIngester`, `command.run` sobre `CommandRegistry`), plantillas `{{payload.*|event.*|result.*}}` validadas al registrar contra el esquema, `when` (eq/exists), `on_error` stop|continue. Corren dentro del mismo recibo idempotente: duplicado = `replayed`; fallo = recibo `failed` con `error.failed_action` y el reintento reanuda sin repetir (`Receipt.Progress`, `ReceiptStore.SaveProgress`; sin guardar el cuerpo). Marca de origen `inbound:<contrato>` y contador de saltos (`_origin`/`_hop` dentro del cuerpo firmado del evento emitido, `Config.MaxHops`, `OriginExcluded`, `Contract.IgnoreOrigins`) para cortar bucles. `record.create` exige `idempotency_field` (no duplica en reintentos). `defaults` solo al crear (`Operation.CreateDefaults`; antes se aplicaban también al actualizar, también en `route`). `Operation` gana `Hop`, `IdempotencyKey`, `CreateDefaults`. `SaveProgress` con cerca por intento (`409 lease_lost`), alcance exigido por acción `record.*`, `CheckContract` valida `match`/`idempotency_field` de las acciones. Un contrato sin `actions` no cambia. **Cambio para quien implemente `ReceiptStore` propio:** nuevo método `SaveProgress`.
- `runtime/wasm` + `runtime/entityscope` + `dynamic` + `settings` + `manifest` (RFC 0001, retrocompatible, **apagado por omisión**): muro de **entidad** (razón social) dentro de una organización. `Host.WithEntityScope(resolver, mode)` con `mode` off|log|enforce (`entityscope.ParseMode`; todo valor desconocido = off). El host deriva el alcance `{entidad, sucursales}` de la sucursal/entidad del contexto (`dynamic.WithEntityID`, `dynamic.BranchIDFromContext`; los eventos reproducidos ya traen la sucursal del evento) mediante `EntityScopeResolver` (lo implementa el embedder; el kernel no sabe qué es una entidad). `data_query` en enforce acota las tablas con `branch_id` a las sucursales de la entidad (`branch_id IN (…)`, tras el predicado de organización; las filas sin sucursal son de la entidad por defecto); en log solo cuenta lo que se habría ocultado (`wasm.entity_scope_would_filter`). `data_mutate` rechaza (`forbidden`) un create/update que nombre una sucursal de otra entidad. Un resolver caído nunca ensancha el muro (alcance `Unresolved`: en enforce no se lee nada de tablas con sucursal). Ajustes: nueva capa `entity` (`manifest.SettingScopeEntity`, `ResolveSettingScopedEntity`; precedencia `default < org < entidad < sucursal < mercado`; una clave `scope: branch` hereda el valor de su entidad), `settings.Scope.EntityID`, `settings.SourceEntity`, `ErrNotEntityScoped`, migración `0011` (el CHECK de `scope_kind` admite `entity`; reversible) y `entity` en el enum `Setting.scope` de las dos copias del schema (**el hub debe actualizar su copia del schema antes de publicar un addon con `scope: entity`**). Nada cambia mientras el host no llame a `WithEntityScope` ni un manifest declare `scope: entity`. Diseño, política (tablas sin `branch_id`, filas sin sucursal), despliegue off→log→enforce, rendimiento y lista de adopción por addon en `docs/entity-scope.md`. Sin cerrar aún: update/delete por id de una fila de otra entidad dentro del host WASM (lo cubre hoy la comprobación por registro de Ops).

- `agent` (Aby 2, fase 0+1, "dieta del prompt"): el prefijo cacheable del copiloto (system + tools) queda estable entre turnos y baja de ~16.7k a ~3.6k tokens estimados en el fixture de regresión (19 tools, 60 guías, 40 modelos). Cambios: (A) las tools ya no se escriben como texto en el system prompt (van nativas); `OrchestratorConfig.ToolsInPrompt` restaura la sección `AppendToolsSection` — esto aplica a todos los agentes del orquestador, también WhatsApp, que siguen recibiendo las tools nativas. (B) el reloj sale del system prompt: `Turn.TurnContext` va pegado al mensaje del usuario en lo que se envía (no se guarda en historial); el copiloto manda `TodayClause` (fecha a nivel día + zona; `CopilotConfig.ClockTimeOfDay` añade HH:MM; `ClockInSystemPrompt` vuelve al `NowClause` anterior). (C) la cláusula de capacidades ya no se inyecta por omisión ni se calcula (`CopilotConfig.InjectCapabilities`). (D) `start_guide` tiene definición fija (sin catálogo ni `enum`) y llega con la nueva `search_guides` (búsqueda por palabras sin acentos sobre id/título/descripción, máx. 8); un id desconocido devuelve sugerencias. Las dos se registran siempre que el turno trae `WithGuideTurn`, aun con catálogo vacío. (F) tope de resultado por turno (`Turn.MaxToolResultBytes`; copiloto 8 KB por omisión, `CopilotConfig.MaxToolResultBytes`) y aviso de truncado que dice cómo acotar. (G) presupuesto de historial (`Turn.HistoryTokenBudget`; copiloto 4k tokens, `CopilotConfig.HistoryTokenBudget`, negativo = sin tope). (H) telemetría: cada llamada al LLM registra `slog.Info("agent prompt budget", …)` con tokens estimados por sección y llama `OrchestratorConfig.OnPromptBudget` (`PromptBudget`, sin contenido). `EstimateTokens` (caracteres/3.5) exportado.

- `manifest/v3` (retrocompatible): segundo valor conocido de `Setting.auto`, `webhook_signing` (`v3.SettingAutoWebhookSigning`): secreto que el HOST genera para firmar/verificar webhooks entrantes con `verify: hmac-sha256` (`secret_ref` `<connector>.<key>`). Mismas reglas que `storefront_bearer`: solo `connectors[].credentials[]` de tipo `secret`, sin `default` ni `visible_when`; schema editado en las dos copias.
- `runtime/webhookout` (RFC-01 fase 2, retrocompatible, paquete nuevo): `Client.Do` convierte una accion `handler.type: webhook` con `signing.scheme: instance-ed25519-v1` en UNA peticion firmada `asteby-req-v1` (mensaje ligado a metodo, ruta, query, `Idempotency-Key`, `X-Actor`, hora y hash del cuerpo; cabeceras `X-Signature*`, `X-Instance-Pubkey`) con cuerpo JSON plano. `Signer` lo inyecta el host (el kernel no guarda llaves). `Idempotency-Key` estable por invocacion (`DeriveIdempotencyKey`) y reutilizada en los reintentos. Politica de salida `Policy`: por omision solo https y destinos publicos (loopback/privadas/metadatos denegadas tambien al conectar); el host autoriza destinos internos concretos con `AllowInternal`. Sin redirecciones, presupuesto total (`timeout_ms`), cuerpo de respuesta acotado a 64 KiB, fail-closed (todo error o no-2xx es `*ActionError`; nunca falso exito) y cuerpo devuelto con `license_key`/`license_token`/tokens redactados. `VerifyConfirmTyped` aplica `confirm_typed` en servidor. Algoritmo documentado en `docs/spec/v3/webhook-signing.md`; pruebas con verificador de referencia, golden y mutaciones adversariales. No toca `runtime/wasm` ni `installer`.
- `manifest/v3` (retrocompatible): `Setting.auto` (credencial de conector que el HOST genera, valor `storefront_bearer`): solo en `connectors[].credentials[]` de tipo `secret`, sin `default` ni `visible_when`. Proyectado a `manifest.CredentialDef.Auto`, validado por `ValidateSettingExtras` y en las dos copias del schema. `v3.GenerateAutoSecret()` (256 bits, prefijo `mcs_`) para que el host provisione la clave sin que nadie la invente y la pegue. Ver docs/DISENO-CONEXION-AUTOMATICA-TIENDA-ADDON.md en el repo addons.
- `manifest/v3` (contrato C1, retrocompatible): `contributions.slots[]` acepta `props` (JSON estatico), `timeout_ms` (1000..30000) y `fallback` (`hide` por omision | `notice`), todos opcionales; schema editado en las dos copias. Catalogo de slots del host `ops.host/v1` (`v3.HostSlotCatalogOpsV1`, documentado en `docs/spec/v3/slots.md`). Tres reglas toleradas, solo aviso en ambos modos durante una minor: `slot_kind_unknown`, `private_frontend_integrity` (privado con `frontend` sin `integrity`) y `private_explicit_capabilities` (privado con handler `wasm` y sin `capabilities[]`). Un addon ya publicado nunca se rechaza por ellas.
- `agent` (Aby 2, fase 2, pista A, opt-in): catálogo semántico del copiloto con un solo interruptor, `CopilotConfig.SemanticCatalog` (requiere `CRUD`). Notación ERP-Card (`RenderCard`, leyenda fija `ERPCardLegend` en el prefijo cacheable vía `CatalogPromptClause`), `CatalogIndex` con recuperador léxico BM25 sin acentos (`LexicalRetriever`) e híbrido con embeddings + RRF (`Embedder`, `HybridRetriever`, `OllamaEmbedder` para bge-m3; caché de embeddings por hash de tarjeta), prefetch de las tarjetas relevantes en el bloque de contexto del turno (k=3, ~800 tokens; nunca en el system prompt), tools del kernel `catalog_search`, `list_models` (una línea por modelo), `describe_model` (tarjeta + filtros + operadores) y `query_data` con árbol de consulta estricto (`QueryTree`, `ParseQueryTree`, `ValidateQueryTree` con sugerencias "¿quisiste decir…?", `CRUDService.QueryTree`, conversión a los puertos previos `ToQueryRequest`/`ToAggregateRequest`) y resultados compactos en Markdown (`RenderRowsTable`, `RenderRecordKV`, `RenderAggregateTable`; many2one como "Nombre [id]", `next: offset=N`). `tools.LLMTexter`: un resultado puede dar su propio texto al modelo sin perder el valor estructurado de los embeds. Apagado no cambia nada.
- `runtime/setfields` y `runtime/ingest`: ejecutores neutrales al host de `handler.type: set_fields` (RFC-02) y del sumidero `Model.ingest` (RFC-04). Firma estable; el host solo los cablea (transaccion, org de la ruta, principal de sistema).
- `capability`: `commerce.shipping.rates` acepta `purpose` (`checkout` por omisión | `label`) y el contrato declara `PurposeTimeouts`. Una cotización para comprar la guía de un pedido ya pagado (`purpose: "label"`) espera hasta `ShippingLabelQuoteTimeout` (15 s) en vez de los 4 s del checkout: en God's un transportista lento (`provider timeout: emissary after 4s`) retrasaba la guía ~1 min hasta el reintento del horario. Retrocompatible: sin `purpose` el plazo es el de siempre (4 s) y `Provider.Timeout` sigue ganando. Para aprovecharlo, el addon que cotiza la guía debe enviar `purpose: "label"` (addon `warehouse`, cambio aparte).

### Fixed
- `inbound` (retrocompatible): los valores del `match` se convierten al tipo de la columna. Un `record.upsert` sobre una columna de texto (p. ej. `external_id`) cuyo mapeo `"{{payload.external_id}}"` conserva el tipo y llega como número JSON fallaba en Postgres con `500 internal` (`unable to encode 7 into text format for text (OID 25)`) en la consulta de lápidas de `GormTombstones` (SQLite, de tipado flexible, no lo mostraba). Ahora el ejecutor (`normalizeMatch`) convierte cada valor de `match`/`guard.match` según el tipo de columna del metadato antes de buscar, comparar, consultar lápidas o escribir: texto recibe la cadena canónica, numérica un número (acepta cadenas numéricas), booleana un booleano, fecha un instante. Cubre `record.update|upsert|create`, `record.delete`, `record.restore` y `record.action|transition`, la búsqueda de la fila viva, la comparación tipada con la fila (`matchEqual`, que además lee el valor con el tipo del valor guardado cuando el metadato no declara el tipo) y el fallback de carrera por índice único. Un valor no convertible falla cerrado con `422 match_value_invalid` (antes un 500 o una coincidencia silenciosa de ninguna fila). `valuesEqual` sigue siendo estricto. Docs en `docs/inbound-events.md`.


- `inbound` (seguridad, parte A de la revisión adversarial de #617; **cambio de API** en el puerto `TombstoneFinder`, aún sin release): endurece la guarda de orden. (1) Un valor PRESENTE de `payload.<path>` que no es instante RFC 3339 ni entero (`""`, `"N/A"`, `"2024-01-01"`, `"5"`, `1.5`, bool) ya no salta la guarda: `422 guard_value_invalid` antes de cualquier efecto; solo ausente o `null` sigue aplicando. (2) Un instante mayor que ahora+`DynamicExecutor.GuardMaxSkew` (24 h por omisión, negativo desactiva) falla con `422 guard_value_future`; los enteros no se acotan (usa `maximum` en el JSON Schema). (3) La búsqueda de lápidas filtra en SQL, antes del `Limit`, por organización, sucursal de la operación (`op.Branch` o `branch_id` mapeado) y alcance de entidad, y ordena por borrado más reciente: `TombstoneFinder.Tombstones(ctx, TombstoneQuery)` (antes recibía `model, org, where, limit`); `GormTombstones` toma la columna `deleted_at` del metadato (`Audit.DeletedAt`), admite `OrgColumn`, valida identificadores y cita las columnas. (4) Los valores leídos de la BD se normalizan antes de comparar (`[]byte`, uuid `[16]byte`/mayúsculas, offsets cortos `+00`, instantes con zona, microsegundos); un valor de fila no nulo e ilegible o de otro tipo (entero vs instante) falla cerrado con `409 guard_row_value_unreadable` en vez de aplicarse. (5) El fallback de carrera por índice único en `upsert` pasa por la guarda y por las lápidas. (6) El sello de `record.delete` con guarda exige además `Authorize(..., "update")`. Pendiente (parte B): atomicidad sello+borrado y candado multi-réplica.

- `host` + `installer` (patch): `Host.InstalledManifests` (lo que sirve `/api/metacore/manifests` y con lo que la UI decide el aviso "Actualizar") ahora toma `Version` SIEMPRE de la fila de `metacore_installations` (fuente de verdad) y no del registro de lifecycles en memoria. Si difieren devuelve una copia del manifest con la versión de la tabla (no muta el registro compartido) y registra un `slog.Warn` una sola vez por addon+versión de tabla+versión de memoria. Una instalación `enabled` sin lifecycle en memoria se sigue omitiendo (no hay manifest que servir; igual que `Navigation`) pero ahora se registra un aviso una vez por addon. Causa raíz cerrada en `installer.Upgrade`: con la misma versión que la fila devolvía `ErrSameVersionUpgrade` antes de `refreshDeclarativeLifecycle`, dejando la memoria vieja (p. ej. 0.5.1 con la tabla en 0.5.2) hasta reiniciar; ahora refresca el lifecycle declarativo antes de devolver el error (los lifecycles compilados se respetan). Además, un `Upgrade` de la misma versión (no-op) ya no se registra como `addon.upgrade.failed` ni hace bump de coherencia de caché; los demás fallos siguen haciéndolo.

### Security

- `inbound` (**fix de seguridad**, parche): un valor de `match` vacío o `null` ya no llega a la consulta. La capa de consulta descarta el filtro `eq` sobre `""`, de modo que un `record.delete` (y `update`/`upsert`) con `match` vacío listaba filas sin filtrar y podía retirar una fila arbitraria de la organización. Ahora `""`/solo espacios = `422 match_value_empty` y `null` = `422 match_value_missing`, antes de consultar (cero y `false` siguen permitidos). Además `DynamicExecutor.CheckContract` exige `MaxDeleteRows <= 199` y rechaza `record.delete` sobre modelos `append_only` al registrar. **Compatibilidad:** nueva interfaz opcional `OpSupporter` (`SupportsOp(Op) bool`); un `Executor` propio que no la implemente deja de aceptar contratos con `record.delete` (error al registrar) hasta que la implemente declarando `OpDelete`. `DynamicExecutor` la implementa y soporta todo.

- `dynamic` (**cambio de comportamiento**): sin `Config.Permissions` el CRUD dinámico ahora DENIEGA (fail-closed) en vez de permitir todo. Salidas explícitas: `Config.PermissionsEnforcedByHost` (el host autoriza en su capa; ahora SÍ cambia la decisión) o `Config.AllowUnconfiguredPermissions` (comportamiento histórico, con advertencia en el log). `AccessPolicy` solo estrecha y no se cambia: un modelo sin política sigue regido por el chequeo de capacidades.

- `dynamic`: `Update` descarta `id` y `organization_id` del body (mass assignment: mover una fila de tenant o cambiar su id) y `Config.UpdateDenyFields` (modelo o `"*"` -> campos) permite vedar más, p. ej. `role`/`email` en modelos de usuario. Las columnas de auditoría (`created_by_id`, `deleted_at`…) ya se descartaban.

- `runtime/flow` y `runtime/wasm`: el nodo `http_request` y el `http` de los addons wasm usan `netguard.NewClient` (bloquea loopback/privadas/link-local/metadata sobre la IP resuelta en cada conexión y limita redirects). `runtime/flow.httpClientFactory` permite a un host con red interna legítima sustituirlo. (El importador de medios ya usaba netguard y solo acepta image/* sniffed.)

- `httpx/metacore`: `ServeAddonFrontend` envía `X-Content-Type-Options: nosniff` y, para `.html`/`.svg`, `Content-Security-Policy: sandbox …`. `Deps.Authorizer` (opcional) restringe Install/Upgrade (403); sin él, el comportamiento histórico se mantiene.
- `marketplace`: `WithAuthorizer(fn)` restringe install/uninstall/upgrade/rollback (403); se elimina el log verboso de claims/email en `install`. Nuevo `auth.HasAnyRole(c, roles...)`.
- `installer`: `ALLOW_UNSIGNED_BUNDLES` se ignora (con aviso) cuando `APP_ENV`/`GO_ENV`/`ENV`/`ENVIRONMENT` es `production`/`prod`, salvo `ALLOW_UNSIGNED_BUNDLES_IN_PRODUCTION=true`.

### Fixed

- `runtime/wasm`: la espera de `capability_query` ya no consume el presupuesto de la invocación del guest (10 s por omisión), igual que la de HTTP saliente; queda acotada por el plazo del contrato y por el tope duro (`maxGuestHTTPWait`). Antes, un guest que cotizaba la guía (hasta 15 s) y luego la compraba (hasta 30 s) era desmontado a los 10 s en mitad de la compra: la fila del intento quedaba en `purchasing` sin respuesta y la guía solo llegaba minutos después, cuando el horario la retomaba (God's SO-00020: ~12 min; SO-00022: más de 10 min sin guía). Sin cambio de contrato ni de ABI.
- `payments` / `payments/ledger`: `commerce.payments.confirmed` republicado por el ledger conserva el `x_environment` (`sandbox` | `production`) que el proveedor verificó (`Outcome.XEnvironment`). Antes el evento se reconstruía solo con las columnas canónicas y la extensión se perdía, así que un consumidor (warehouse) no podía leer el entorno del pago en el evento. Solo viajan las palabras exactas `sandbox` / `production`; `production` nunca junto a `test_mode`. Aditivo: sin el campo el evento queda igual.
- `capability`: `commerce.shipping.label` declara los rechazos definitivos de la paquetería (`ShippingLabelErrors`: `invalid_input`, `address_incomplete`, `rejected`, `insufficient_credits`, `insufficient_balance`, `carta_porte_missing`, `origin_not_configured`, `not_configured`, `no_coverage`, `environment_mismatch`), que ahora llegan tal cual en `Result.ErrorCode()` y en `errors[].code` del sobre. Antes el contrato no declaraba ninguno y todo error del proveedor llegaba como `provider_error`; warehouse lo leía como respuesta dudosa y reintentaba hasta 8 veces (ProtekAuto SO-00020: Skydropx sin créditos). El mensaje conserva la misma forma (`capability <key>: provider <addon>: <code>: <mensaje>`). Cualquier otro código (`provider_unavailable`, `http_error`, `in_progress`, `not_found`, `auth_failed`…), un error sin código y el tiempo agotado del kernel siguen igual (`provider_error` / `timeout` indeterminado). `rates`, `cancel` y `track` no cambian. Un proveedor que no reporta estos códigos no se ve afectado.
- `dynamic`: un booleano opcional (sin `required`) conserva NULL en el CRUD genérico aunque declare `default`. Se construye como `*bool`: antes era `bool` cuando tenía `default: false`, así que un NULL se leía como `false`, salía `false` en el JSON de Get/List, y `Update` (First + Save reescribe todas las columnas) lo guardaba como `false` en la siguiente edición o cambio de etapa de la fila. Caso real: `mp_payments.sandbox` usa NULL para «modo desconocido»; editar el pago en el panel lo volvía un pago real. Ahora un NULL se lee y se serializa como `null` y una edición que no trae la llave no lo toca; `true`/`false` explícitos se escriben; un `null` explícito deja la columna en NULL. En el INSERT, sin valor (o con `null`) sigue aplicando el DEFAULT de la columna, como antes. Los booleanos `required` no cambian (siguen `bool`, salvo el caso `default: true` de abajo). Además, `writeDB` omite un puntero escalar (`*bool`, `*float64`, `*time.Time`) en nil cuando la columna real es NOT NULL (una migración del addon la endureció): un `null` en el payload ya no termina en 23502; el UPDATE conserva el valor guardado y el INSERT aplica el DEFAULT, igual que hacía la forma valor. **Cambio de forma de lectura:** una fila con NULL en un booleano opcional con default ahora devuelve `null` en vez de `false`. Un host que convierta `""` en `null` para punteros nullable (ops `dynamic_empty_typed_input`) ahora limpia la columna en vez de ignorar el valor.
- `dynamic`: una columna bool con `default: true` (o numérica con default distinto de cero) se construye ahora como puntero. Como valor, GORM trata `false`/`0` como «sin valor» y lo omite del INSERT, así que crear un registro por la API con `requires_review=false` lo guardaba como `true` (el PUT sí lo guardaba). Sin valor sigue aplicando el DEFAULT de la columna; un `false`/`0` explícito se escribe tal cual.

### Added

- `dynamic`: `Config.PermissionsEnforcedByHost` (bool, por omisión `false`). Un host que autoriza en su propia capa (middlewares/handlers) antes del runtime dinámico lo declara y, sin `Permissions` ni `RequirePermissions`, `New` registra una línea informativa `dynamic: authorization delegated to the host` en vez del aviso `WARNING — authorization DISABLED`. Solo cambia el log: la decisión de autorización (`Permissions` nil permite, `RequirePermissions` deniega) es idéntica, y los hosts que no ponen la marca siguen viendo la advertencia igual que antes. Aditivo (minor).
- `capability`: `commerce.shipping.tracking_updated` gana `eta` (RFC 3339, fecha de entrega que promete la paquetería) y `commerce.fulfillment.updated` gana `location` y `eta`, todos opcionales: un payload anterior sigue validando y un tipo equivocado se rechaza. Permite que la tienda y el panel muestren el recorrido del paquete con lugar y fecha estimada sin que cada paquetería invente campos `x_`.

### Docs

- `manifest/v3`: `NotificationRule.When` y su descripción en `manifest-v3.schema.json` (y la copia de `docs/spec/v3`) documentan la semántica real que evalúa ops: rutas `after.`/`before.`/campo suelto de un nivel, valores solo texto exacto sin distinguir mayúsculas, lista = O, varias claves = Y, booleano como `"true"`, sin negación.

### Fixed

- `dynamic`: las migraciones de un addon se serializan entre conexiones, procesos e instancias. `ApplyWithOptions` y `ReplayAfterModels` toman, dentro de cada transacción que aplica o reaplica un archivo, `pg_advisory_xact_lock(hashtextextended('metacore.addon-migrations:'||<addon>, 0))` (se libera al confirmar o revertir; otros addons no se bloquean; no-op en SQLite y otros dialectos). Antes, dos re-registros simultáneos del mismo addon (dos rutas de arranque de ops, una instalación contra el replay de arranque o dos instancias en blue-green) reaplicaban a la vez `inventory@020_kardex_trigger_replay` y Postgres abortaba uno con `tuple concurrently updated` (SQLSTATE XX000; Protek 22/10, 27/10, 29/10; God's 28/10), y en el peor caso el replay de la 020 podía confirmarse después del de la 024, que redefine la misma función, y dejar el cuerpo viejo sin error. Tras obtener el candado, `ApplyWithOptions` relee el ledger y salta el archivo si otro runner ya lo aplicó mientras esperaba. Sin cambios de API.
- `apiroute`: `X-Storefront-Market` entra en `ResponseHeaders`. El gateway descartaba la cabecera que los handlers ponen según el contrato storefront 1.22.0 (mercado con el que se resolvió la respuesta), así que nunca llegaba al cliente en ninguna ruta aunque el mercado sí viajara en `Request.Market` y ops la expusiera por CORS. Sin mercado el handler no la pone y nada cambia.
- `wasm`/`dynamic`: las reglas entre registros (`Model.rules`, `ref_state`) ya no rechazan en `data_mutate`/`data_batch` un UPDATE que no toca la relación. La ruta wasm no pasaba la fila anterior (`before`), así que cada escritura a la factura volvía a evaluar «la venta debe estar en none/requested/failed» contra el estado ACTUAL de la venta: con la venta ya `issued`, escribir `fiscal_uuid`, el estado o el saldo de su propia factura fallaba con `customers.invoice.sale_already_invoiced` y `fiscal.document_settled` terminaba en dead-letter (FAC-00002: timbrada, sin `fiscal_uuid`). Ahora el UPDATE lleva la fila previa en el contexto (`dynamic.WithBeforeRow` / `BeforeRowFromContext`, sin cambiar la firma de `MutationComputeFn`) y `CrossRecordCompute` la usa como en `dynamic.Service.Update`: relación sin cambios = no se reevalúa (salvo `enforce: always`). Un create, un cambio de relación o un embedder que no pone `before` siguen evaluándose igual.

### Added

- `manifest`/`settings`/`wasm`: ajustes dinamicos y por mercado de los addons (aditivo, compatible hacia atras; minor). (1) `SettingDef` gana `Description`, `OptionsSource` y `Ref` (`ref: "<Modelo>"`, `type: dynamic_select`, alternativa declarativa a `options_source` sin export WASM); `mapSettings` (v3 -> legado) los propaga y el schema v3 declara `settings[].ref`. Validacion v3: `ref` solo con `dynamic_select` y excluyente con `options_source` (la existencia del modelo no se valida aqui). (2) Nuevo scope `market` junto a `branch` (schema v3, `Validate`, `settings.ScopeMarket`, `Scope.MarketID`, `SourceMarket`, `ErrNotMarketScoped`, migracion `0010` que amplia el CHECK de `scope_kind` recreando la tabla, portable Postgres/SQLite). Nueva `manifest.ResolveSettingScoped(def, org, branch, market)` con precedencia market > branch > org > default (cada ajuste tiene un solo scope: solo se consulta su capa); `ResolveSetting(def, org, branch)` queda con su firma y es identica a la nueva sin mercado. (3) `env_get`: `dynamic.WithMarket`/`MarketFromContext` y la interfaz opcional `wasm.MarketSettingsResolver` (`settings.WasmResolver` la implementa); el host la usa si la llamada trae mercado y, sin mercado o con un resolver antiguo, llama a `ResolveSettings` como antes. El host de OPS debe poner el mercado en el contexto (`dynamic.WithMarket`) para que aplique.

- `capability`: `geo.address.suggest` (consulta, cardinalidad `one`, plazo 1 s): autocompletado de calle y número de un formulario de dirección. Entrada `query` (mín. 3 caracteres recortados), `country`, `postal_code`, `near{lat,lng}`, `limit` (≤ 8, constantes `MaxAddressSuggestResults` / `MinAddressSuggestQuery`), `locale`; salida `results[GeoPlace]`. Separada de `geo.geocode`. Solo contrato: el kernel no trae proveedor. `GeoPlace` gana `street`, `house_number` y `place_id` opcionales (también para `geo.geocode`).
- `capability`: `region.postal.locate` gana salida opcional `neighborhoods[]`, `cities[]`, `state_code` y `country`, y entrada opcional `country`. **Cambio de comportamiento de la entrada:** se quita el patrón `^[0-9]{5}$` (era de México): el host solo exige una cadena y el formato lo valida cada paquete de región (`invalid_input`). Los proveedores que ya existen siguen siendo válidos; un proveedor que empiece a emitir los campos nuevos necesita un kernel con este cambio (su salida es cerrada).

- `capability`: `commerce.payments.status` declara el error tipado `not_found` (`PaymentsStatusNotFound`), con
  sentido **autoritativo**: el proveedor no tiene ningún pago para esa referencia tras una búsqueda exhaustiva.
  Antes el código del proveedor llegaba al consumidor como `provider_error`. Una búsqueda no exhaustiva usa otro
  código y sigue llegando como `provider_error`. Lo usa `storefront_cart` para vencer, con varias confirmaciones,
  un intento de pago con la respuesta perdida. Aditivo, pero ojo: los proveedores que ya contestaban `not_found` (stripe, conekta, clip, payments_manual, openpay, paypal, cash-recycler) ahora llegan tipados sin auditar si su búsqueda es exhaustiva; ningún consumidor actual decide con ese código salvo `storefront_cart`, que solo lo usa con proveedores listados explícitamente.

- `wasm`: marca de host clasificador `error.details.classified: true` en TODOS los sobres con
  `code == "db_error"` o `"constraint_violation"` de `data_query`/`data_mutate`/`data_batch` (ABI 1.19; se
  aplica en el cierre `fail` de las tres funciones, así que también cubre commit, escaneo, orgscope y
  lectura de extensiones; ningún otro código la lleva), también los que no son ausencia, para que el guest no reinterprete
  un 42P01 posterior al probe. Un 42703 servido como vacío con `on_absent=empty` ahora se registra
  (`slog` warn `wasm.on_absent_schema_mismatch_served_empty`). Documentado en § 15.5.2: contrato de la
  regla por org (`Installed` completo, tablas del núcleo sin dueños, datos ocultos tras desinstalar),
  `SourceOwnersFn` en la ruta caliente y la limitación del 42703. `meta.absent.message` (texto del driver) solo con `reason=schema_mismatch`. La ausencia por regla por org ya no
  usa un SQLSTATE 42P01 ficticio (`Synthetic`).

- `wasm`: `data_query` acepta `on_absent` (`""`/`"error"`/`"empty"`; otro valor = `invalid_request`), ABI
  v1.19, DG1.2 de DISENO-DEGRADACION. Con `"empty"`, una ausencia degradable (42P01 del probe de la
  tabla pedida, 42703 fuera de transacción) responde éxito con `data: {"rows":[],"truncated":false}`
  (igual con y sin `aggregate`) y `meta.absent{source,reason,owners}`. Además aplica la regla por org:
  tras el gate `db:read` y antes del probe, si `WithSourceOwners` da dueños y ninguno está instalado y
  habilitado en la org, responde ausente sin consultar la BD aunque la tabla exista. Dentro de
  `InvokeInTx` la tabla base se comprueba con `to_regclass`, de modo que la transacción no se aborta.
  42501, timeouts y un 42P01 posterior al probe siguen siendo `db_error`; `data_mutate`/`data_batch`
  ignoran el campo. Sin el flag, nada cambia. Documentado en `docs/wasm-abi.md` § 15.5.2.
- `guest`: `Query`, `QueryOptional` y `ClassifyHostError` (DG1.4 de DISENO-DEGRADACION). `Query` envuelve
  `data_query` (import que el host ya ofrecía y el guest no exponía) con paginación por cursor
  (`order_by id` + `id > último`, 200 por página, `Q.MaxRows` explícito y `ErrTruncated`: nunca
  truncado silencioso). `QueryOptional` manda `on_absent:"empty"` y devuelve `Optional{Rows, Absent}`:
  una fuente ausente es un valor tipado, no un error. `ClassifyHostError` (puro, sin import de host)
  reconoce `source_unavailable` (ABI 1.18) y la forma vieja `db_error` con SQLSTATE 42P01
  (`table_missing`) / 42703 (`schema_mismatch`), sin buscar texto libre; también `meta.absent` en éxito.
  Funciona contra el host actual y contra el que implemente `on_absent`. Sin cambios de ABI, de
  `importpolicy` ni de host.
- `guest`: `ClassifyReadError` (como `ClassifyHostError` pero para `data_query`: la forma vieja sale
  con `Degradable:true`; lo usan `Query`/`QueryOptional`). Marca `error.details.classified:true`: si el
  sobre la trae, el host ya clasificó y un `db_error` con SQLSTATE no se reinterpreta como ausencia
  (hosts >= 1.19; antes aplica la heurística vieja). La forma vieja solo se reconoce por el sufijo
  `(SQLSTATE XXXXX)` estricto del mensaje, no por texto libre. Si un `schema_mismatch` llega por
  `meta.absent` sin `message`, `Query` repite una página sin `on_absent` para detectar la tabla sin `id`.
- `guest`: **cambio visible para autores de addons:** los números de `Row` (`Query`/`QueryOptional`)
  son `json.Number`, no `float64`, para conservar ids por encima de 2^53; ajusta las aserciones de tipo.
- `wasm`: código de host `source_unavailable` (ABI v1.18, DG1.1 de DISENO-DEGRADACION). `data_query`,
  `data_mutate` y `data_batch` clasifican por SQLSTATE (`pgconn`, nunca por texto) la ausencia
  estructural de una fuente: 42P01 → `addon_not_installed` / `addon_disabled` / `table_missing`,
  42703 → `schema_mismatch`, con `error.details{source,reason,owners,installed_owners,sqlstate,
  degradable}`, `legacy_code: "db_error"` y el `message` original intacto (un guest que busca
  `42P01` por texto sigue funcionando). Todo otro error de BD sigue siendo `db_error`. Opción
  `Host.WithSourceOwners(func(org, table) SourceInfo)` para distinguir «no instalado» de «tabla
  ausente»; sin ella solo `table_missing` / `schema_mismatch`. Una escritura nunca degrada, ni una
  lectura sobre la transacción abierta del llamador (queda abortada). Un 42P01 solo se clasifica si
  lo dio el probe de la tabla pedida (extensión/trigger siguen `db_error`). Minor aditivo, sin
  cambios de manifest.
- `capability`: `fiscal.invoice.status` y `fiscal.invoice.document` (KindQuery, cardinalidad `one`,
  ruteo por mercado/país con `Priority` y `not_configured`): lectura de facturas y notas de crédito y
  descarga de PDF/XML sin depender del PAC. Salida normalizada sin URLs del proveedor; archivo en
  base64 (≤ 5 MiB) o URL relativa firmada ≤ 15 min; errores `not_found`, `not_ready`,
  `provider_unavailable`, `not_configured`; `CheckInvoiceDocument` y `CheckInvoiceStatus`; golden de
  esquema. Sin campos nuevos de manifest v3. Minor aditivo. Ver ADR 0005.
- `capability`: `Contract.MaxOutputBytes` (tope de la salida cruda de un proveedor, rechazada como
  `invalid_output` antes de decodificar) y `Contract.CheckOutput` (verificación del contrato que el
  `Executor` aplica tras `ValidateOutput`). Las facturas los usan: las reglas que el esquema no expresa
  (uno-de, tamaño real, URL relativa estricta, sin enlaces en `x_`, sin claves duplicadas) las aplica el
  host, no cada consumidor.
- `events`: `Bus.PublishDurableOnly` (publica solo a los routers durables), `events.DurableError`
  (`SiblingsRan()`; `errors.Is(err, ErrDurableDelivery)`), `SubscribeDurableRouting`,
  `ErrDurableDelivery`. **Cambio de contrato:** `Publish`/`PublishWithCount` ahora pueden
  devolver el error de un router durable. `dynamic`: `EventOutbox.FannedOut` y `NextAttemptAt`
  (columnas aditivas; filas viejas = sin marca, a tiempo), `Config.OnOutboxExhausted`,
  `MaxEventNameLen`, `DurableOnlyPublisher`. Backoff exponencial del relay, log
  `kernel.outbox.exhausted`, rechazo de nombres >512 antes de persistir. Minor.

### Fixed

- **Bus durable: el outbox ya no estampa `published_at` sobre un evento que el libro de
  entregas no registró (pérdida silenciosa).** Antes `dispatch.handle` devolvía `(0, nil)` si
  `SubscriptionsForOrg` fallaba, `enqueue` devolvía `false` sin error si fallaba el INSERT del
  libro y `events.Bus` tragaba cualquier error de handler: el outbox lo daba por publicado.
  Nuevo `events.Bus.SubscribeDurableRouting` (lo usa `dispatch.Wire`) y `events.ErrDurableDelivery`:
  el error de un router durable lo devuelven `PublishWithCount` / `Publish` (agregado con
  `errors.Join`, tras correr a los demás suscriptores); `enqueue` devuelve error cuando falla el
  INSERT. `publishCanonical`, `OutboxPublisher` y el relay no estampan `published_at` en ese caso y
  el relay reintenta (el libro deduplica lo que sí entró por id estable). Los handlers/suscriptores
  planos y los taps siguen sin poder bloquear la publicación. Un emisor que llame
  `Publish` ahora puede recibir un error que antes era siempre `nil`.
  El relay no vuelve a ejecutar a los suscriptores planos (tap de auditoría, puentes): si el
  intento en línea ya los alcanzó, la fila se marca `fanned_out` y el reintento va solo a los
  routers durables (`PublishDurableOnly`); una fila sin marca (caída del proceso) sigue
  recibiendo la publicación completa.
- **wasm: `flushEmits` ya no trata un pool como transacción.** Las acciones Native invocan con
  `actx.DB` = pool; los eventos de `event_emit` quedaban esperando un commit hook que nunca llegaba
  (~40 s vía el relay, o descartados sin outbox armado). Con un handle que no es una transacción
  (`isTx`) se persiste y publica por el camino normal.
- **dispatch: el índice `..._due` del libro se crea con `CREATE INDEX CONCURRENTLY` en Postgres**
  (fuera de transacción y fuera del arranque de `Wire`, en una goroutine) para no bloquear los
  INSERT del libro; un índice que quedó inválido (`pg_index.indisvalid = false`) se borra y se
  recrea. SQLite conserva el `CREATE INDEX IF NOT EXISTS`. `dispatch.Migrate` sigue siendo
  síncrona. Un candado de aviso (`pg_try_advisory_lock`) evita que una réplica borre el índice
  que otra está construyendo; la goroutine de `Wire` reintenta con backoff y se cancela con él.
- wasm: `edge_command` y `approval_consume` usan `isTx` (con un pool ya no se rechaza por
  `in_transaction`); `flushEmits` avisa si recibe un handle que no es transacción; el camino
  legado de `event_emit` devuelve `durable_delivery_failed` (no `forbidden`).

### Added

- `capability` (X1.4 + X1.5, aditivo, sin cambios de manifest ni de schema): campo oficial opcional `test_mode` en la salida de `commerce.shipping.rates[]`, `commerce.shipping.label` y `commerce.fulfillment.create` (compatible con la extensión `x_environment` que ya emite skydropx; el anfitrión lee `test_mode` y cae a `x_environment`); evento `commerce.shipments.updated` (contrato v1, `ShipmentUpdatedSchema`, `ShipmentStatuses`, `ShipmentModes`, dominio reservado `commerce.shipments`); `incidents.DomainShipping`. `Provider.Priority` / `Provider.Status` (`ProviderStatus`: ready, not_configured, unhealthy), `Select` v2 con respaldo (dentro del nivel que decide se salta `not_configured` y gana la mejor prioridad; empate = `ErrAmbiguousProvider`, falla cerrado), `ErrNotConfigured` (código `not_configured` en `capability_query`), `Eligible` (misma resolución que `Select`), `Engine.ListProviders` y la implementación `executeCapabilityProviders` del import `capability_providers` (el registro del import en la tabla de capacidades del host va aparte). Sin prioridades ni estado el resultado es idéntico al anterior (prueba de equivalencia exhaustiva contra una copia del `Select` previo). Minor.

- Bus de eventos duradero (R1 del plan de extensibilidad, X1.1-X1.3; `docs/events-bus.md`). Minor.
  - **Emitir al confirmar**: `event_emit` del guest ya no publica al llamar. Valida y acumula en un
    buffer por invocación; solo si la invocación termina bien se escribe en `kernel_event_outbox` y
    se publica (`dynamic.OutboxPublisher`, `Host.WithEventPublisher`). Un guest que emite y luego
    falla o hace trap no genera entregas; una caída entre el outbox y la publicación la recupera el
    relay con la misma identidad. Tope: 256 eventos / 4 MiB por invocación.
  - **Libro de entregas duradero**: `dispatch_deliveries` pasa de registro + goroutine a cola
    (`payload`, `next_attempt_at`, lease, reclamo `FOR UPDATE SKIP LOCKED`, latido, escrituras
    protegidas por token). Se elimina el bucle de reintentos en memoria; lo `pending` se retoma al
    arrancar y en cada barrido (`WithPollInterval`, `WithLease`, `WithAttemptTimeout`). Estado
    nuevo `cancelled` (suscripción desinstalada). Columnas nuevas por AutoMigrate (aditivas).
  - **Envelope `metacore.event/1`** bajo la clave `envelope` del payload (`aggregate`, `sequence`,
    `causation_id`, `generation`, …) y tabla `kernel_event_sequences`; `dynamic.Meta` / `WithMeta`.
    Los eventos CRUD canónicos también lo llevan. `retryable` / `retry_after_ms` en la respuesta
    del guest; `dispatch.Replay` con generación.
  - Dentro de `InvokeInTx` / `InvokeForInTx` el evento se persiste en la transacción del llamador
    y **no se publica en línea**; se publica tras el commit con `wasm.WithCommitHook` +
    `Host.PublishCommitted` (sin gancho, lo publica el relay). Un rollback no entrega nada.
  - `data.subscribers` de `event_emit` es una estimación (`events.Bus.EstimateSubscribers`; `-1` si
    no se sabe; los taps del dispatcher y audit no cuentan). Nuevos `events.SubscribeTap`,
    `SubscribeRoutingEstimated`, `Estimator`.
  - `aggregate.type` / `aggregate.id` del guest se validan (1-128 bytes, `[A-Za-z0-9_.:-]`,
    `invalid_payload`) y su secuencia se cuenta por emisor (`<addon>:<tipo>`);
    `kernel_event_sequences.aggregate_type` pasa a 256.
  - El outbox del host wasm se arma al cablear (`WithBus`/`WithDB`), con reintento y backoff;
    `Host.WithDurableEmits(bool)` (alinear con `DisableEventOutbox`; ver `docs/events-bus.md`).
  - **Aviso para hosts:** `dispatch.Wire` arranca un barrido de entregas cada 5 s y `Migrate`
    ejecuta SQL adicional (columnas del libro, `kernel_event_outbox`/`kernel_event_sequences` al
    cablear el host wasm): los tests de hosts con `sqlmock` estricto pueden romper y deben
    esperar esas sentencias (o usar `WithPollInterval` alto y `WithDurableEmits(false)`).

- `diag` (revisión 3 del PR #545): saneado de breadcrumbs acotado (borrado por valor sobre la línea completa y corte a 640 bytes antes de las regex; caso adverso 1,28 s -> 45 ms), limitador de tasa antes de `Sanitize`, URL recortadas antes del borrado por valor (sin fuga con secreto en query/ruta/userinfo/fragmento), deduplicación solo con correlación igual y no vacía, claves en español (`contraseña`, `clave`, `llave`, `pass`, `sid`, `refresh`, `session_id`), email Unicode y `%40`, prefiltro del sobre sin distinguir mayúsculas; se elimina `WithScrubber`/`ScrubberFrom`. `BenchmarkInvokeOK_*` corre con el benchtime por defecto.

- Paquete `diag` (ADR 0003, F0, aditivo): diagnostico saneado de addons. `diag.Sanitize`
  (allowlist por campo, borrado por valor de secretos, sin extraer valores; vectores
  dorados + fuzz), `Recorder` asincrono (agregado, token bucket por org x addon,
  retencion 14/90 dias), `Store` con org obligatorio, `Handler.Mount` (issues, events,
  resolve/mute, export; falla cerrado sin middleware), alertas inyectables
  (`IncidentsAlerter`). Migracion 0009 (`addon_diagnostic_groups`,
  `addon_diagnostic_events`). `wasm.Host.WithDiagnostics`: captura automatica de
  trap/timeout/pool/memoria/panic, sobre `{success:false}`, llamadas salientes fallidas
  y breadcrumbs, sin cambiar el addon. `capability.Executor.OnFailure` + `Failure`.
  Apagable con `KERNEL_DIAGNOSTICS=off`; sin `WithDiagnostics` nada cambia. Minor.
  Endurecido tras revision: el recorte de breadcrumbs ocurre despues de sanear (un
  secreto conocido ya no puede quedar partido), la extraccion de rutas solo mira
  claves de mensaje/ruta y `provider_code` exige forma de codigo, `ScrubText` cubre
  PAN con separadores y ancho completo (NFKC), URL sin esquema, IP, telefonos,
  `clave=valor` sensibles, caracteres de formato y secretos hex/base64url/partidos;
  `Scrubber` perezoso y prefiltro de sobre (ruta exitosa ≈78 µs vs ≈160 µs antes);
  `Recorder.Close`/`Flush` con plazo (`Options.FlushTimeout`); resolver/mute exigen
  `platform.diagnostics.manage` (`HandlerOptions.Manage`, falla cerrado); 500 generico
  en errores internos; indice `(org_id, diag_ref)` en 0009; export sin N+1; sin doble
  registro de un addon wasm que es proveedor de capacidad.
- Paquete `settings` (ADR 0002, F1, aditivo): `Store` (`Read`/`Write` con
  revision optimista, validacion por tipo contra el manifest instalado, rechazo
  de secretos y claves `_`, evento `settings.changed`) y `Resolver` (precedencia
  default del manifest < org < sucursal, reutiliza `manifest.ResolveSetting`).
  Migracion 0008 `metacore_addon_settings`. `wasm.SettingsResolver` +
  `Host.WithSettingsResolver`: opcional; sin el, el comportamiento no cambia.
  Nada lee ni escribe la tabla hasta que el host lo cablee. Minor.
- `apitoken.Service.SetScopes(ctx, id, scopes)` cambia los alcances de un token
  existente sin rotarlo (mismas reglas que `Issue`, incluida la lista permitida
  de `pk_`; falla con `ErrNotFound`/`ErrRevoked`/`ErrExpired`; atomico via la
  interfaz opcional `apitoken.ScopeStore`, implementada por `MemoryStore` y
  `GormStore`). Ruta opcional `PATCH /:id/scopes` en `apitoken.Handler`.
- `apiroute.ErrInsufficientScope` / `apiroute.InsufficientScope(missing...)`:
  el 403 por alcance faltante lleva `code: "insufficient_scope"`,
  `required_scopes: [...]` y `legacy_code: "forbidden"`. `errors.Is(err,
  ErrForbidden)` sigue siendo cierto. `apiroute.Error` gana `LegacyCode` y
  `RequiredScopes`. Los clientes que leen `error.code == "forbidden"` deben
  pasar a `insufficient_scope` (o leer `legacy_code`); `legacy_code` se
  mantiene al menos un minor.
- `contributions.api[].audience` (`"store"` por omision | `"tooling"`),
  aditivo y opcional; `apiroute.Route.Audience` / `EffectiveAudience()`.
  Esquema (`manifest-v3.schema.json`, ambas copias) y validador lo aceptan.

### Changed (incompatible)

Validado con la herramienta de manifests contra los 93 manifests de
`asteby/addons` `origin/main` (incluido `packages/storefront`, que declara
`network.egress: ["localhost:8080","localhost:8787"]`) y contra
`packages/mail`/`connector_email` del worktree del addon de correo: 0
regresiones respecto a kernel main (resultados idénticos). Lo que SÍ puede
afectar a un manifest o host fuera de ese conjunto:

- `ingress` NO lleva `listeners` ni `kind: "tcp"` (se retiraron antes de
  publicarse): los listeners son `Spec.Listeners`. `native.Ingress` sigue siendo
  comparable con `==` y `Ingress != nil` sigue significando HTTP.
- `wasm.DNSAuthorizeFunc` pasa de `(ctx, org, addon, name)` a
  `(ctx, DNSAuthRequest)`.
- `ParseEgress`/`Spec.Validate` ahora aplican una gramatica estricta a
  `network.egress`: etiquetas DNS ASCII, sin IP literales, sin `*.localhost`,
  sin sufijos de uso especial (`.internal`, `.local`, `.arpa`, `.svc`, ...); un
  punto final se normaliza. Se admiten `localhost:<puerto>` y `127.0.0.1:<puerto>`
  EXACTOS como grants de servicio del host (los usa el manifest publicado del
  storefront); `NetworkPolicy.DialContext` nunca marca loopback (netguard) y ops
  decide si los honra (`NetworkPolicy.LoopbackGrants`).
- `Spec.Listeners` solo admite puertos de correo por defecto
  (`AllowedListenerPorts`: 25 110 143 465 587 993 995 4190); otro puerto exige
  aprobacion del hub (`ValidateWithApprovedPorts`, `ListenerRegistry.ClaimApproved`).
- `domains.WithCloudflareBaseURL` ya no existe (solo tests del paquete);
  `Cloudflare.UpdateRecord` usa PATCH (no PUT) y no toca comment/tags/proxied.
- `ProviderApplier.Apply` rechaza planes ajenos (`ErrInvalidPlan`) y falla un
  update si el registro cambio (`ErrPlanChanged`); `Plan.Fingerprint()` cambia
  de valor (incluye TTL/Unique/Match/Needle y metadatos del existente).
  Un TXT `Unique` ya no reemplaza TXT ajenos y el SPF se fusiona.
- `setupflow.Executor` ya no hereda el contexto del llamador (usar
  `BaseContext`), `Request.Scope` y `OrgID` son obligatorios en flujos de org;
  `Principal` incompleto = `ErrNoPrincipal`.
- Un setting/credential `type: "secret"` con `default` se rechaza en los dos
  validadores (antes se aceptaba y el default viajaba en el manifest firmado).

### Added

- **`webhookin`: alias `raw_body`** (`PayloadRawBody`) en el payload de
  `BuildPayload`: el cuerpo exacto como texto, solo si es UTF-8 válido (ausente
  en cuerpos binarios). Corrige `raw_body_missing` en addons (skydropx,
  noventa9minutos, stripe_tax) que leen `raw_body`. `raw_body_b64` sigue siendo
  la fuente canónica, siempre presente; verificar firmas sobre ella.
- **Bloques de configuración del conector** (`connectors[].form_layout.sections[].blocks`,
  `manifest/v3/connector_blocks.go`): elementos no-input de un paso del
  asistente de conexión. `webhook_url` (URL pública del webhook `webhooks[].key`
  para la organización actual, la calcula el host, con copiar),
  `instructions` (texto + enlaces https al panel del proveedor) y `action`
  (botón de verificación ligado a un export wasm que el host corre con las
  credenciales guardadas; resultado `{ok,status,message,details[]}`).
  Aditivo: un `form_layout` sin `blocks` se comporta igual. Ambos validadores
  usan `v3.ValidateConnectorBlocks`; `blocks` fuera de un conector (modelos,
  edge devices) se rechaza; los `export` de acciones se suman a
  `backend.exports`. Ejemplo: `docs/spec/v3/examples/addon-connector-blocks-example.json`.

- **Vocabulario de UI móvil en manifests y metadata servida (PR K-1; todo
  aditivo y opcional, `omitempty`).** Un manifest sin estos campos valida y se
  sirve byte a byte igual que antes.
  - `Action.priority` admite ahora `"overflow"` (siempre tras el menú «⋯»)
    además de `primary`/`secondary` (schema v3 en sus dos copias, tipos v3,
    `manifest.ActionDef.Priority` y `modelbase.ActionDef.Priority`); el
    validador legacy también rechaza un valor fuera del conjunto.
  - `Action.destructive` (bool): `v3.Action` → `manifest.ActionDef.Destructive`
    → `modelbase.ActionDef.Destructive` (clave JSON `destructive`). Convive con
    `tone: "danger"`; ninguno implica al otro.
  - `Column.display_for` (columna `ref` de la que esta es el texto
    desnormalizado) y `Column.card_role` (`title|subtitle|metric|status|hidden`):
    v3 → `manifest.ColumnDef` → `dynamic.DeriveTableColumns` →
    `modelbase.ColumnDef`. Validados en AMBOS planos: `display_for` debe nombrar
    otra columna del modelo con `ref`.
  - `Model.title_field` / `subtitle_field`: v3 → `manifest.ModelDefinition` y
    `modelbase.TableMetadata.TitleField/SubtitleField` (el host los copia al
    servir). Deben ser columnas declaradas.
  - Nota: el kernel no genera las acciones CRUD (`enableCRUDActions` las
    materializa el SDK), así que el `destructive` por defecto del `delete`
    CRUD se aplica en el SDK/ops, no aquí.

- **Ola 0 de plataforma para el addon de correo (UNA release de schema, todo
  aditivo y opcional).** Manifests existentes validan igual; los hosts que no
  usan lo nuevo no cambian.
  - **Manifest v3** (en AMBOS validadores, con una sola función
    `v3.ValidateSetup`): `contributions.setup[]` (`SetupFlow`/`SetupStep`:
    `check|form|action|records|custom`, `depends_on` sin ciclos, `skip_when`,
    `poll`), `contributions.health` (`HealthProbe`), `Setting.visible_when` y
    `Setting.write_only` (también en `connectors[].credentials[]`). Referencias
    cruzadas: `action`, `custom.slot`, `form.settings|connector`, handlers
    wasm/native; los handlers wasm de checks/records/health entran a
    `backend.exports`. Proyección legacy: `Manifest.Setup`, `Manifest.Health`,
    `SettingDef/CredentialDef.VisibleWhen|WriteOnly`. Ejemplo y schema
    (`docs/spec/v3/`) actualizados. Ver `docs/setup-flows.md`.
  - **Paquete `setupflow`**: contrato del handler (`status` pending|running|ok|
    warn|error|blocked, `message_key`, `params`, `detail`, `retry_after_s`,
    `fix`), `HealthResult`, ejecutor de checks (principal del usuario, timeout,
    poll con backoff, dedupe de ejecuciones concurrentes) y `Plan`.
  - **Native services**: `runtime.native_service.listeners[]`
    (`Spec.Listeners`: `name`, `port`, `proxy_protocol` v1|v2; FUERA de
    `ingress`, que sigue siendo solo HTTP y comparable con `==`; el sidecar
    escucha el socket unix por listener que asigna el supervisor en
    `METACORE_NATIVE_LISTENER_<NAME>`; puertos sensibles prohibidos
    `ForbiddenListenerPorts`; `ListenerRegistry` detecta colisiones entre
    addons) y egress por patrón de puerto `*:25`, `host:587` (comodín de host
    solo con puerto y solo en 25/110/143/465/587/993/995; IP literales y
    `localhost` rechazados; `NetworkPolicy.Allows`, `ParseEgress`,
    `NetworkPolicy.DialContext` con netguard). `*:<port>` exige aprobación
    explícita del hub y que ops lo aplique antes de instalar el addon de correo.
    Ver `docs/rfcs/002-native-service-runtime.md`.
  - **Capability `domain:manage`** (target = propósito del dominio) con
    `Capabilities.CanManageDomain`.
  - **Paquete `domains`**: `OrgDomain` genérico (host, purposes, verify_token,
    status, dns_provider), prueba de propiedad TXT `_asteby-verify.`
    (equivalente a la del flujo de la tienda), `RecordSet` requerido vs
    observado (`ok|missing|wrong_value|propagating` + `unknown` cuando la
    consulta falla) con diagnósticos, `DNSResolver`/`DNSApplier`, y Cloudflare
    detrás de interfaz (Plan de solo lectura, upsert idempotente que nunca
    borra, `Fingerprint` + `ApplyConfirmed`). Ver `docs/org-domains.md`.
  - **ABI wasm 1.17 `dns_resolve`** (import nuevo, aditivo): consulta DNS de
    solo lectura de un dominio de la organización; exige `domain:manage` y la
    política `Host.WithDNS(resolver, authorize)` (cerrado por defecto).
    `DNSAuthorizeFunc(ctx, DNSAuthRequest)` recibe `CanManage(purpose)`;
    autorizador de referencia `wasm.NewOrgDomainDNSAuthorizer` (dominio
    pendiente = solo `TXT _asteby-verify.<host>`, sufijos/IP prohibidos),
    presupuesto por organización (`WithDNSOrgLimit`) cobrado antes de autorizar,
    errores genéricos hacia el guest y `domains.NewPublicResolver()` como
    resolvedor recomendado.
  - **Contrato de capability `messaging.email.send`** (acción, patrón de
    `messaging.whatsapp.send`; entrada tipada con `idempotency_key`).

- **Contrato v3 de los primitivos del Hub sobre OPS (v0.230.0, solo contrato, sin
  runtime).** Un solo cambio con todos los campos nuevos del manifest, validados
  en los dos planos (`manifest/v3` y `manifest.Manifest.Validate`) y con
  round-trip completo v3 -> `manifest.*Def` -> `modelbase.*` (mismas etiquetas
  JSON). Los PR de runtime (despachador webhook, `set_fields`, `ingest`, rangos
  de agregación) salen después como v0.231.0. RFC en
  `docs/rfcs/2026-10-22-hub-primitivos/`.
  - **RFC-01 acción webhook firmada.** `Handler.url_ref | url_setting | path |
    method | signing | send_record | timeout_ms | retries | on_success`.
    `handlerToTrigger` ya no pierde la URL: `ActionTrigger` (manifest y
    modelbase) los lleva. Reglas: una sola fuente de URL, `url_ref` exige
    `http:fetch connector:<ref>`, `url_setting` exige un `http:fetch` de host
    fijo, `signing.secret_ref` apunta a una credencial `secret`, `path` valida
    `{record.x}` / `{payload.x}`. Regla tolerada `webhook_action_signing`
    (destino https + `signing`).
  - **RFC-02 `set_fields`.** `Handler.type: set_fields` + `Handler.set` (escalar,
    `null` o tokens `$now`, `$actor.id`, `$payload.<campo>`, `$record.<col>`;
    `$$` escapa), `Action.confirm_typed {field}` y `Action.tone`. Helpers
    exportados `ParseSetValue` y `ManagedColumn`. `Action.confirm_typed` implica
    `confirm` al convertir.
  - **RFC-04 sumidero `ingest`.** `Model.ingest {key, cursor, fields, exclusive,
    on_delete, max_batch}` (exige índice único sobre `organization_id` + la llave),
    `webhooks[].verify: metacore-hmac-v1` y `webhooks[].do: upsert:<Model>`
    (solo webhooks entrantes; exige verificación del kernel).
  - **RFC-06 §A** regla tolerada `rbac_permission_resolves`: una clave
    `<addon>.<recurso>.<verbo>` en `rbac.roles[].permissions` que no está
    declarada ni resuelve a un modelo propio.
  - **RFC-07** `Branding.login` (copy del login por marca: `eyebrow`, `title`,
    `title_accent`, `subtitle`, `highlights`, `stats`, `signup`, `i18n`) y el
    esquema de `preset.defaults.branding.login` (`null` lo quita).
  - **RFC-08 §3** `WidgetQuery.range: last_hour | last_24_hours`, `$now` /
    `$now-<n>(m|h|d)` (máx. 400d) en `where` con `gt|gte|lt|lte` sobre columnas
    de fecha, y `DashboardWidget.link {model, filter} | {url}` (solo rutas
    internas).
  - `modelbase.ActionTrigger.Served()` devuelve solo el tipo de despacho: los
    campos de despacho (destino, ruta, firma, `set`) no deben llegar al navegador.
- Las dos reglas nuevas (`webhook_action_signing`, `rbac_permission_resolves`) se
  reportan como **aviso en ambos modos** durante su primera minor (ver
  `docs/validation-compat-window.md`); la siguiente las promueve a error.

### Fixed

- **licensing: el ancla de revocación que solo vivía en memoria ahora se
  persiste.** Si el primer 403 `license_revoked` llegaba con `LoadRevokeAnchor`
  fallando (o `SaveRevokeAnchor` fallaba), el ancla quedaba solo en el espejo
  en proceso y un reinicio reiniciaba la gracia. `markRevoked` ahora la guarda
  en el primer ciclo en que la lectura del canal lateral funciona y devuelve
  nil, y lo reintenta en ciclos posteriores hasta que se persiste. Pruebas
  nuevas cubren este caso, `LICENSING_REVOKE_GRACE_HOURS=0` (solo lectura
  inmediata; no puesto = 72 h) y una revocación sin token instalado (`missing`).
- **licensing: advertencia de compatibilidad de `LICENSING_REQUIRE_V2`
  (documentación).** El `/activate` del hub (OPS `exchangeKey`) no envía
  `token_formats` y entrega el token legado de dos partes; con el flag
  encendido ese token se rechaza y una instalación nueva no puede activarse.
  No encender el flag en hosts ya vendidos ni en instalaciones nuevas hasta que
  la activación también anuncie `token_formats`. (`Activate` del kernel solo
  recibe el token pegado; no hace la llamada al hub, por lo que el anuncio debe
  hacerse en el host/hub.)

- **Migraciones multi-sentencia con `staleplan` (regresión de OPS 0.1.18).**
  `dynamic.execScript` solo desenvolvía `PreparedStmtTX`/`PreparedStmtDB`; el
  envoltorio de `database/staleplan` hacía que el archivo llegara como
  sentencia preparada y Postgres lo rechazaba con
  `cannot insert multiple commands into a prepared statement (SQLSTATE 42601)`
  en cualquier install/upgrade con más de un comando (p. ej. `inventory@1.31.0`,
  `026_adjustment_source_kind_import_key.up`). Ahora desenvuelve en bucle
  cualquier envoltura mediante la nueva interfaz `dynamic.ConnPoolUnwrapper`
  (`UnwrapConnPool()`), implementada por `staleplan.pool` y `staleplan.txPool`
  (este último deja de ser reiniciable). Los scripts de migración no pasan por
  el reintento de planes; ver `docs/CACHE-COHERENCE.md`.

### Added

- **licensing: gracia de revocación persistente (`RevokeAnchorStore`, opcional) y
  política `LICENSING_REVOKE_ENFORCE` / `LICENSING_REVOKE_GRACE_HOURS` (apagada
  por defecto).** Un 403 `license_revoked` del renew fija el ancla de la primera
  revocación; con el flag encendido, pasada la gracia (72 h) el estado pasa a
  `revoked` (solo lectura con `Enforce`). `RevokeAnchorStore` es opcional: un
  store que solo implementa `LicenseStore` funciona igual que antes. Un error de
  lectura del ancla no la levanta ni la reinicia; el ancla no queda antes del
  `iat` del token vigente. `State.Revoked` lleva `omitempty`: con todo apagado el
  JSON de `State` no cambia.

- **Contratos de envíos, evolución aditiva (`capability`).** Ver
  `docs/capabilities-commerce.md`, «Cotización y guía de envíos», y
  `docs/adr/0001-contratos-envios-aditivos.md`. Solo campos opcionales: ningún
  esquema, llave ni evento existente cambia (`commerce.shipping.tracking_updated`
  y `commerce.fulfillment.updated` intactos); un proveedor anterior sigue válido.
  - `commerce.shipping.rates`, entrada: `market`, `subtotal_basis`, `origins[]`,
    `delivery_types[]`, `origin_configured`; `items[]` gana `weight_kg`,
    `length_cm`, `width_cm`, `height_cm`, `requires_shipping`.
  - `commerce.shipping.rates`, salida `rates[]`: `list_cost`, `free_reason`
    (`ShippingRateFreeReasons`), `rule_ref`, `delivery_window`, `pickup_point`,
    `insurance`, `fallback`, `quote_ref`, `quoted_at`, `quote_hash`,
    `origin_location_id`, `billable_weight_kg`, `parcels[]`.
  - `commerce.shipping.label`, entrada: `purpose` (`outbound|return`),
    `shipment_ref`, `insurance_value`, `quote_ref`, `quote_hash`,
    `origin_location_id`; salida: `cost_tax`, `estimated_delivery`,
    `insurance_cost`, `billable_weight_kg`, `parcels[]`.
  - Nuevas listas `DeliveryTypes`, `ShippingFreeReasons`,
    `ShippingRateFreeReasons`, `ShippingPurposes` y esquemas
    `ShippingOriginSchema`, `ShippingRuleRefSchema`, `DeliveryWindowSchema`,
    `PickupPointSchema`, `RateInsuranceSchema`. Propuesta de versión:
    **v0.226.0** (minor).

- **Contratos del pago integrado (`capability`).** Ver
  `docs/capabilities-commerce.md`, «Pago integrado». Aditivo y retrocompatible:
  no cambia ningún campo requerido de `commerce.payments.session/confirm/status/
  refund/cancel/reconcile`.
  - `commerce.payments.submit`: cobro idempotente, fijado al proveedor de la
    sesión (`IdempotentContracts` + `PinnedContracts`, plazo 30 s). Entrada con
    `session_id`, `order_ref`, `amount`, `currency`, `method`
    (`card|cash|bank_transfer`), `provider_data` opaco e `idempotency_key`
    (+ `device_session_id`, `buyer`, `shipping_address`, `lines`, `market`,
    `metadata`, `expires_at`, `return_url`, `notify_url`). Salida = `confirm` +
    `action` (`none|challenge|voucher|redirect`), `decline_code`
    (`DeclineCodes`) y `retryable`.
  - `commerce.payments.client` (consulta fijada, sin efectos): opciones
    (`card|cash|wallet|credits`), `public_key`, `sdk_url`, puntos de efectivo,
    `csp` por origen, `market`, `test_mode`. Sin campo alguno para secretos.
  - `commerce.payments.session`: entrada `flow` (`redirect|embedded`),
    `method_hint` documenta `card|cash|wallet|credits`; salida `flow` y `client`.
  - `commerce.payments.notification.inspect`, `.notification.resolve` y
    `.health` (contratos para el diario y la salud del conector de DPF; el
    diario vive en `payments/inbox`). `status`/`confirm`/`reconcile` ganan la
    salida opcional `also_captured`.
  - `PaymentEventSources` añade `submit`, `hint` y `return` al final; nuevas
    listas `PaymentFlows`, `SubmitMethods`, `PaymentActionTypes`,
    `DeclineCodes`, `ClientOptionKeys`, `ClientPointGroups`,
    `NotificationAuths`, `HealthLevels` y esquemas `ClientSchema`,
    `PaymentActionSchema`. Propuesta de versión: **v0.225.0** (minor).

- **Pagos a prueba de fallos, ola 0 (`payments/inbox`, `incidents`,
  `payments/incidents`, `webhookin`).** Ver
  `docs/DISENO-PAGOS-A-PRUEBA-DE-FALLOS-2026-10-20.md`.
  - `payments/inbox`: diario durable `commerce_payment_notifications` (solo
    anexar en las columnas de entrada, con trigger en Postgres), `Record` antes
    de verificar (503 si no se guarda), `Resolve` con reintentos escalonados y
    dead letter, redacción de firma y de datos personales, deduplicación,
    purga (90 días el cuerpo, 24 meses el resultado) y export CSV/NDJSON.
    `FromDispatch` traduce el resultado del handler a estado y respuesta HTTP.
  - `incidents`: incidencias de plataforma (`platform_incidents`) separadas por
    dominio, con huella, agrupación, ciclo abierta/reconocida/resuelta, puente a
    `notifications` y evento `kernel.<dominio>.incident_opened`.
    `payments/incidents` es la fachada del dominio `payments`.
  - `webhookin`: `Route.Kind="payments"`; un `{"success":false}` del handler se
    responde 503 (antes 200 y la pasarela no reintentaba). `Receiver.Lookup`.
- **Coherencia de cachés (`cachecoherence`, `database/staleplan`).** Ver
  `docs/CACHE-COHERENCE.md`.
  - `cachecoherence.Bump(reason, WithOrg, WithAddon)`: épocas por
    global/organización/addon, invalidadores ordenados (`Register`), publicación
    de la época tras el vaciado, `Watcher`, `Status` y `ApplyRemote`. El
    instalador la llama en install/upgrade/enable/disable/uninstall antes de
    anunciar el cambio (`ManifestChangeEvent.CacheEpoch`).
  - `staleplan`: reintento único y seguro ante SQLSTATE 0A000 «cached plan must
    not change result type» / 26000 / 42P05 (envoltura del `ConnPool` de GORM con
    reinicio de transacciones cuyo prefijo es solo `SET LOCAL`, `RetryTx`,
    `RetryEnvelope`), reset de handles preparados en cada `Bump`, `Dialector`
    con `DEALLOCATE ALL` por conexión y métricas
    `metacore_staleplan_*`. Los imports de datos del host wasm lo instalan solos.
  - Capas existentes registradas: `dynamic.schema` (columnas vivas y flags
    `deleted_at`/`organization_id`, antes eternos), `permission.capabilities`,
    `metadata.tables`.
  - wasm: `Host.MissingExports/ExportDrift/Reload`; el instalador verifica los
    `exports` declarados tras cargar, recarga una vez y avisa
    (`wasm_export_drift_total`, `Installer.StrictBackendExports`).
  - `bridge.WireCacheEpochBroadcast`: mensaje WS `CACHE_EPOCH_CHANGED`.

- **licensing: base de firma v2 (sobre `asteby1.`, key set, lista de estado, contador de lease).**
  Todo aditivo y apagado por defecto: un token actual sigue verificando igual.
  - Paquete nuevo `licensing/sigv2`: sobre `asteby1.<header>.<payload>.<sig>` con
    `kid` y separación de dominio por tipo de mensaje (grant, lease, release,
    revocaciones, estado); `Open` acepta AMBOS formatos (el actual sin `kid` se
    trata como `kid` legado) y `Policy.RequireV2` rechaza el formato viejo
    (anti-downgrade). Key set estilo TUF (`root.json`: claves por rol, umbral,
    caducidad, versión monótona, rotación encadenada) con `Bootstrap`/`Update`
    y SIN ceremonia ni claves reales. Lista de revocaciones firmada con `seq` y
    `valid_until` más `Tracker` que rechaza listas viejas o caducadas y aplica
    una política configurable sin lista fresca (`warn` por defecto, `readonly`,
    `block`, `ignore`) con margen offline configurable.
  - `licensing`: `VerifyWith` y `Config.Keys`/`RequireV2`/`LeaseCounter`
    (`LICENSING_REQUIRE_V2`, `LICENSING_LEASE_COUNTER`); claim opcional `ctr`
    (contador de lease) que el renew devuelve como `lease_ctr` solo con el flag
    encendido, para que el hub detecte clonado en modo solo alerta.
    `StatusTrackerConfigFromEnv` lee `LICENSING_STATUS_STALE_POLICY` y
    `LICENSING_STATUS_MARGIN_HOURS`.
  - El renew ANUNCIA `token_formats: ["asteby1"]` (aditivo): el hub solo emite
    el sobre v2 a quien lo anuncia; un kernel sin este campo sigue recibiendo el
    token de dos partes. `Config.RetireLegacyKey` / `LICENSING_RETIRE_LEGACY_KEY`
    (con `Keys`) deja de confiar en la clave legada del hub para que una
    rotación por key set pueda retirarla. `Tracker.Restore` ya no baja el piso
    anti-rollback y `IsRevoked` acepta ids publicados como `sigv2.HashedID`.
  - Bajar de versión el kernel tras recibir un token `asteby1.` lo deja en
    `invalid` (no lo lee ni renueva solo). Recuperación: reactivar con la `lic_`
    desde el kernel anterior (la activación sin `token_formats` devuelve el token
    legado). Documentado en el paquete `licensing`; el kernel no guarda una copia
    legada para no imponer una columna nueva a cada `LicenseStore`.

- **legacybridge: motor genérico de coexistencia con un sistema legado.**
  Paquete nuevo (`bridge/` ya es la costura host-kernel). Sirve para operar el
  host y el ERP anterior a la vez durante una migración por fases, sin nada de
  un legado concreto:
  - `Envelope` (agregado completo: raíz, hijos, facetas y dependencias),
    `Batch` y `ParseNDJSON`; `SourceVersion` monótona por fila
    (`CompareVersions`) y huella de contenido (`Hash`).
  - `Applier.Ingest`/`Apply`: idempotencia por versión y huella, orden por fila
    (lo viejo se descarta), espera de dependencias con backoff y revisión tras
    `MaxWait` (nunca filas fantasma), propiedad por (entidad, sucursal, fase) con
    conflictos a `dataload.ReviewStore`, supresión del eco de los comandos
    propios y cursor guardado en el host.
  - `bridge_refs` (mapa de ids por sistema, únicos por external_id y por
    local_id), `bridge_cursors`, `bridge_ownership` (+ bitácora y fase activa),
    `bridge_pending` y `bridge_commands`: `GormStore` (Postgres/SQLite, `Migrate`)
    y `MemoryStore`.
  - `Outbound`: comandos con clave de idempotencia, entregados por el outbox del
    kernel en orden por agregado, con backoff propio y cola de muertos que
    bloquea su agregado hasta `RetryDead`/`Discard`; `Run` barre los agregados
    vencidos.
  - `Router`: `CanonicalEvent` → comandos según el mapa de propiedad (hacia el
    dueño legado, o réplica cuando el dueño es el host); ignora las escrituras
    del propio puente (`CorrelationPrefix`).
  - `HTTPConnector` (Bearer, `X-Idempotency-Key`, firma HMAC-SHA256
    `Sign`/`Verify`; 4xx de validación = permanente, 5xx/429 = reintento).
  - Concurrencia: cada envelope se aplica con su fila tomada (candado de
    proceso + `Locker`, que en Postgres es `pg_advisory_xact_lock`) y el cursor
    se avanza bajo candado con `CompareCursors` (orden total; nunca retrocede).
    Probado con dos aplicadores a la vez sobre Postgres.
  - Límites: `MaxBatchEnvelopes`, `MaxFacets`, `MaxRequires` y largo de ids,
    versión, stream y cursor.
  - `RefStore.ListRefs` (paginado por external_id, para la reconciliación).
  - `Invalid(err)`: el Sink marca un error del dato (no de infraestructura); el
    envelope va a revisión y el cursor sigue, sin quedar atorado en una fila
    envenenada.
  - `Outbound.RetryDead`/`Discard` reciben la organización: un comando de otra
    org responde `ErrCommandNotFound`.

### Fixed

- **Un grant gastado se limpia con `NULL`, no con `""`, en el update (`StampUpdate` / `UpdateStamper` / `Host.WithUpdateStamp`).** Al re-estampar un update, la columna `columns[].grant` cuyo id ya se gastó recibía una cadena vacía: en una columna `uuid` fallaba (`invalid UUID length: 0` en `mapToStruct`; en Postgres el UPDATE del camino wasm lo rechazaba con `invalid input syntax for type uuid`). Ahora el patch lleva `nil`, y `dynamic.Service.Update` también pone en cero el campo del modelo (un `null` JSON no toca un campo no puntero). El create no estaba afectado. Cubierto con pruebas unitarias y una con columna `uuid` real en Postgres.
- **Reenviar el grant guardado ya no cuenta como grant nuevo en el update (`StampUpdate`).** Un formulario completo que reenvía el `columns[].grant` con el que se creó la línea (ya gastado) intentaba canjearlo otra vez y el update fallaba. Ahora un id igual al guardado, vacío o el UUID cero no es un grant presentado: no se canjea; la autorización se conserva si no cambia lo que cubría y cae (hace falta un grant nuevo) si cambia.

### Added

- **`money/`: tipo `Money` exacto (solo biblioteca estándar).** Importe en
  unidades menores `int64` + `Spec` (código, `MinorUnits`, `CashIncrementMinor`,
  `Scope`) con tabla ISO 4217 (`ISO`), `Decimal` sobre `math/big`
  (`ParseDecimal` sin exponentes, separadores ni NaN), seis `RoundingMode`
  (`HalfAwayFromZero` por defecto = `math.Round`), `Parse` (`ErrPrecision`),
  `ParseRound`, `Add/Sub/Neg/Cmp` (`ErrCurrencyMismatch`, `ErrOverflow` con
  `math/bits`), `MulDecimal`, `Allocate` por resto mayor (las partes suman el
  total), `RoundCash`, `Rate` (QUOTE por 1 de BASE) con `Inverse` (escala 12,
  `HalfEven`) y `Convert`. JSON `{"amount":"1899.00","currency_code":"MXN"}`.
  Vectores compartidos con `@asteby/metacore-lib` en `money/testdata/golden.json`
  (fijado por sha256) y pruebas de propiedades y fuzz.
- **Permisos de lectura por columna** ([docs](docs/access-policies.md#permisos-de-lectura-por-columna)). Una columna del manifest declara `read_permission: "<permiso>"` (v3 `columns[].read_permission` → `manifest.ColumnDef.ReadPermission` → `modelbase.ColumnDef.ReadPermission`, también declarable en modelos Go). Si el usuario no tiene el permiso, el servidor quita la columna de list, get, respuestas de create/update/restore, export, relaciones embebidas (`?with=`), extensiones, source lines, `/options` (etiqueta, descripción, imagen, `extra_columns`, `option_display`, métricas) y `/search`, no busca por ella (búsqueda libre y por relación) ni la suma en el pie, y rechaza con 403 `column_read_denied` un filtro, orden, `group_by`, `aggregate` o facet sobre ella. Todo pasa por una sola máscara: `dynamic.Service.ColumnReadMask`. Para el host: `RedactEvent` (eventos que se reenvían a clientes), `RedactRecord`, `ReadMask.TableMeta` y `Config.ColumnReadChecker`. El copiloto (`agent.CRUDService`) aplica lo mismo con `ModelMeta.ReadPermissions` y `CRUDConfig.ColumnPermissions` (sin checker, falla cerrado). Validación: llave de permiso con puntos; si es del propio addon, declarada en `rbac.permissions`. Esquema JSON v3 actualizado. La máscara no distingue mayúsculas, falla cerrada si la metadata no se lee, rechaza un `value` con permiso en `/options` y `/search` y enmascara aprobaciones (`Service.ApprovalView`, eventos `approval.*`). El manifest exige que fórmulas, columnas `generated`, rollups y snapshots declaren el mismo `read_permission` que sus fuentes y prohíbe `search_keys` sobre columnas con permiso. `audit.QueryParams.Redact`/`RedactEntries` enmascaran la bitácora. El copiloto rechaza búsquedas vectoriales cuyos `VectorFields` incluyen una columna oculta.
- **Import wasm `edge_command` (ABI 1.16) y capacidad `edge:command <device_key>.<command_kind>`.** Un guest manda un comando a un dispositivo físico de su organización (un CashDro, una impresora…) por la conexión de su `ops-edge-agent` y recibe la respuesta que el host transportó. Así ya no tiene que confiar en una copia que reenvió el navegador. Solo aplica a clases de dispositivo del propio addon (`edge_devices[]`, el validador del manifest lo exige) y a los kinds concedidos. Es idempotente por llave, con timeout de 10 s por omisión y tope de 60 s, y la espera no consume el presupuesto del guest. El embebedor lo conecta con `Host.WithEdgeCommander` (`Device` + `Send`, auditoría e idempotencia de su lado). docs/wasm-abi.md § 25. Hay límites de tasa: 50 por invocación y 120 por dispositivo por minuto (`rate_limited`, configurable con `Host.WithEdgeCommandLimits`). El timeout se acota a lo que queda del hard cap, el import se rechaza dentro de `InvokeInTx` (`in_transaction`), y cada entrega lleva un `nonce` (firmable junto con `command_id`) y el tope de respuesta (`MaxResponseBytes`).
- **`payments.settle`, contrato implementado por el host** (RFC §16). Es `payments.Settle` detrás del import `capability_query`, con la concesión `capability:query payments.settle`. Es puro: no usa ledger ni organización y no escribe nada. Los errores van con código (`exceeds_total`, `nothing_due`, `invalid_tolerance`...). Con esto, POS, caja y kiosko usan una sola implementación del cobro mixto (solo el efectivo da cambio, tolerancia y tope relativo de redondeo) en lugar de copiarla en cada guest.
- **Estándar de pagos, fases K2 (ledger) y K3 (conciliación)** ([RFC §16](docs/RFC-PAYMENTS-STANDARD.md)).
  Paquete nuevo `payments/ledger`: escritor único de `commerce_payments`,
  `commerce_payment_events` (dedupe único por proveedor + evento),
  `commerce_refunds`, `commerce_payment_holds` (un hold vivo por documento,
  token guardado como hash) y `commerce_payment_reconcile_leases`, con
  `Migrate`/`Schema` idempotentes (Postgres y SQLite). `StartCharge` (hold +
  replay bajo bloqueo del documento, luego `terminal.create` o `session` del
  proveedor, o efectivo de cajón), `Refresh`, `Cancel` (siempre re-lee),
  `Observe` (solo el proveedor dueño del pago; `payments.Observe`, dedupe,
  monto distinto = anomalía, corrección auditada con una segunda lectura),
  `CreateRefund`/`SettleRefund` y `Document`. Cada cambio aplicado publica
  `commerce.payments.confirmed` con el proveedor como emisor; cada anomalía va
  a un `AnomalySink` y al evento `kernel.payments.anomaly`.
  `HostQuerier` expone el ledger a los addons como contratos `payments.*`
  sobre el import `capability_query` existente (sin cambio de ABI ni de
  esquema del manifest). `Reconciler` (K3): re-lee pagos abiertos, cancela y
  marca `stuck` los vencidos, confirma anomalías, lista
  `commerce.payments.reconcile` por proveedor (huérfanos), re-consulta los
  reembolsos `pending` al proveedor con su llave, con lease por org que se
  renueva durante la corrida. El estado del reembolso es monótono (un
  `pending` tardío no regresa un `succeeded`), un reintento con la misma llave
  vuelve a consultar (solo lectura con el contrato nuevo
  `commerce.payments.refund.status` si el proveedor ya lo numeró; re-POST con
  la misma llave solo dentro de `RefundRepostWindow`, 12 h por omisión;
  después `needs_review` con anomalía `refund_needs_review`; backoff
  exponencial entre intentos), un webhook de reembolso ya no da por hecho un
  reembolso propio por cobertura (encola la re-consulta), los eventos duplicados
  concurrentes se insertan con `ON CONFLICT DO NOTHING` y el pago guarda
  `cancelled_from`.
- `capability.Query.Caller`: la llave del addon que consulta, estampada por el
  host (el import `capability_query` la toma de la invocación, nunca del guest).

### Added

- **Estándar de pagos de la plataforma, fase K1: contrato** ([RFC](docs/RFC-PAYMENTS-STANDARD.md)).
  Paquete nuevo `payments` (Go puro, sin base de datos): los registros canónicos
  `Payment`, `Refund` y `PaymentEvent`, el ciclo de vida normalizado con la
  tabla de transiciones válidas (`Transition` para comandos locales,
  `Observe` para estados re-leídos del proveedor: aplicar, ignorar un
  duplicado o una lectura fuera de orden, o anomalía como `late_capture`), el
  hold de cobro por documento con TTL y token (`Acquire`, `CheckCharge`,
  `Release`, `Consume`), el replay idempotente (`CheckReplay`), las reglas del
  cobro (`CheckTenders`, `CheckLinesTotal`, `Settle` con tolerancia de
  redondeo de efectivo por organización), lo reembolsable (`Refundable`,
  `CheckRefund`, `ApplySucceededRefunds`, nota de crédito obligatoria en
  `Refund.Complete`) y `DecodeConfirmed`, que exige `emitter == provider` en
  `commerce.payments.confirmed`. El dinero se opera con `math/big`, nunca con
  `float64`.
  `capability`: los estados `at_device` y `cancelling` (al final del enum), los
  vocabularios `PaymentChannels` (`terminal|online|qr|link|cash`), `CardTypes`,
  `RefundStatuses`, `CancelOutcomes` y `PaymentEventSources`, las formas
  `Card`, `Seller` (marketplace) y `CashTender`, y los contratos
  `commerce.payments.cancel`, `.capabilities`, `.reconcile`,
  `.terminal.create` y `.terminal.devices` (todos fijados al proveedor;
  `cancel` y `terminal.create` mutantes). Campos opcionales nuevos en
  `session`, `confirm`/`status`, `refund` y en el payload del evento neutral
  (`organization_id`, `occurred_at`, `source`, `payment_id`, documento).
  `ValidCurrency`. Retrocompatible: los 4 contratos de pago conservan sus
  requeridos de entrada y salida (prueba incluida).
  Reglas de dinero endurecidas en la revisión: `Settle(Collection)` separa
  la parte no efectivo (nunca excede lo debido) del efectivo (el único que da
  cambio, nunca mayor que lo entregado) y acota la tolerancia de redondeo a
  `MaxCashTolerance` (menos de una unidad de la moneda); `Refundable` respeta
  el `amount_refunded` del proveedor; `CheckRefund` da
  `ErrIdempotencyConflict` si la llave se reusa con otros datos;
  `ObserveOutcome` compara monto, moneda, `provider_ref` y total reembolsado;
  la máquina de estados es monótona (`authorized → at_device` es `stale`) y
  `Command` limita los comandos locales por canal; montos cuantizados por
  moneda (`ParseMoney`) con escala máxima `MaxScale`; `NewHoldToken` y
  `Consume` solo sobre un hold vigente; `DecodeConfirmed` exige `isProvider` y
  `ConfirmedFor`; `EmitPolicy` aplica `commerce.payments` como enforce aun en
  modo warn; el manifest rechaza `seller`/`refund_application_fee` desde
  `payload.*`; `cash.rounding` en el contrato. `DerivedEventID` incluye moneda
  y monto (dos reembolsos parciales sin `event_id` no colisionan);
  `Payment.CancelledFrom` evita que una cancelación rechazada pierda el
  `authorized`; `ObserveOutcome` no aplica una captura sin monto; el redondeo
  de efectivo tiene además un tope relativo (constante `MaxRoundingPercent`).

- **manifest v3: `contributions.guides[]` (ayuda in-app por rol).** Guías cortas
  y tours guiados declarables por addon o preset: `key`, `title`, `roles[]`,
  `permission`, `trigger` (`manual` | `first_visit`), `route` (obligatoria con
  `first_visit`), `order` y `steps[]` (reusa `AgentGuideStep`: `target` de UI o
  paso `concept`). Validación de claves y pasos únicos en `v3.Validate`.
- **preset: presets que extienden a otro (`preset.extends`) y visibilidad
  privada.** Base del RFC `docs/rfcs/RFC-PRESETS-DE-EMPRESA-Y-DISTRIBUCION.md`.
  - Manifest v3: `metadata.visibility` (`public|private`), `metadata.owner`,
    `preset.extends {key, version}` y `preset.remove_addons`. `preset.addons`
    puede ir vacío cuando hay `extends`. El schema embebido lo acepta, así que
    hub y manifestcheck deben subir a esta versión antes de publicar un preset
    que lo use.
  - `preset.Flatten(base, overlay)` une un preset con su base. Los addons se
    unen por clave, con rangos combinados (deben cumplirse los dos), `optional`
    del overlay y `requires` unidos; `remove_addons` se aplica al final. Los
    `defaults` se unen con la tabla `preset.MergeStrategies` (merge-patch,
    reemplazo, listas por identidad con `_remove` y unión de `permissions`, y
    `records` por modelo).
  - `Resolved.Lineage` registra la cadena (base primero). `ResolveFromManifest`
    devuelve `ErrNeedsBase` para un overlay, así un host viejo falla en vez de
    instalar solo las diferencias.
  - `preset.InlineFiles` resuelve las claves `*_file` de `preset.defaults`
    desde el bundle. Hoy nadie las lee, por eso los roles, categorías, branding
    y dashboards de los presets por archivo no se aplican en SaaS.
- **preset: brand kit tipado y archivos del bundle de un preset.**
  - `bundle.Bundle.PresetFiles` conserva todo `defaults/**` y `assets/**` (antes
    `Read` los descartaba) y `Write` los emite. `(*Bundle).ReadPresetFile` lee
    uno por ruta (acepta `./`).
  - `v3.Branding` tipa `preset.defaults.branding` con los campos de hoy
    (`platform_name`, `logo_url`, `favicon_url`, `primary_color`,
    `accent_color`, `support_email`, `support_url`, `mascot_name`,
    `mascot_skin`) más `logo_dark_url`, `logo_mark_url`, `login_background_url`,
    `theme_key`, `font`, `density`, `pwa_name`, `pwa_short_name` y
    `email_from_name`. Todos son opcionales. Los colores deben ser hex y los
    assets una URL http(s) o una ruta `./assets/...`. Las claves desconocidas
    son error. Los helpers son `ParseBranding`, `Validate`, `AssetPaths`,
    `WithAssetURLs` y `ToMap`.
  - Validación: el branding inline se valida en `v3.Validate` (y en el schema).
    `bundle.Read` estricto además resuelve los `*_file`, valida el branding que
    viene de `branding_file` y exige que cada `./assets/...` exista en el bundle.
    En modo no estricto, esto queda como `ValidationWarnings`.
  - `preset.ResolveWithFiles` y `preset.FlattenWithFiles` hacen inline de los
    `*_file` desde los archivos del bundle y llenan `Resolved.Files`. El
    branding del overlay se une por merge-patch y sus assets ganan en la misma
    ruta. `Resolved.Branding()` devuelve el kit efectivo (con `theme_key`,
    `font` y `density` de `ui_theme` como respaldo) y reporta los assets que
    faltan.
  - `InlineFiles` desenvuelve un archivo cuyo único campo es su propio nombre
    (`{"roles": [...]}` en `roles.json`, la forma del appliance), y los `roles`
    se unen por `name`, la identidad que usa ops.
  - `v3.Branding.Fonts`: familias de fuente adicionales (nombres de Google
    Fonts, por ejemplo `Barlow`) que el host carga para las superficies propias
    de la org (kiosko, pantalla de cliente, documentos), aparte del token `font`
    de la UI.
  - `preset.AssetRefs(defaults)` y `preset.RewriteAssetRefs(defaults, urls)`:
    las referencias `./assets/...` de cualquier default (por ejemplo los assets
    del tema de un `kiosk_profile`) se materializan y se reescriben igual que
    las de branding. `bundle.Read` estricto exige que todas existan.
- **preset: endurecimiento del overlay (revisión r1 de #508).**
  - **Escalada por overlay:** `Flatten` rechaza (`ErrRoleEscalation`) los roles
    del overlay con comodines, con campos fuera del contrato del rol (flags de
    sistema o admin) o que tocan roles de sistema: quitarlos con `_remove`,
    cambiar sus permisos o crear uno con nombre reservado
    (`SystemRoleNames`, comodín o flag `system`/`is_system`/`admin`).
    `FlattenWithOptions(..., FlattenOptions{KnownPermission})` exige además que
    cada permiso agregado lo declare el set resuelto
    (`preset.DeclaredPermissions(addons...)`).
  - `preset.ResolveChain(top, files, fetch, opts)` resuelve la cadena
    `extends` de arriba abajo, acotada por `MaxLineage`, con detección de
    visitados (A→B→A da `ErrCyclicExtends`) y verificación de clave y rango de
    cada base.
  - **SVG:** `preset.ValidateSVG` (allowlist portada de ops#1977) y
    `bundle.Read` valida cada `assets/**.svg`. El host además debe servir los
    assets con `Content-Security-Policy: sandbox` y
    `X-Content-Type-Options: nosniff`.
  - **Cadena de versiones:** `manifest.APIVersion` pasa a `3.1.0`. Un manifest
    con `metadata.visibility` o `preset.extends` debe requerir
    `kernel >=3.1.0` (`v3.OverlayMinKernel`), así un host 3.0.x lo rechaza en
    la compatibilidad. `docs/spec/v3/manifest-v3.schema.json` vuelve a ser
    idéntico al embebido.
  - **Menores:** `combineRanges` rechaza rangos sin versión en común;
    `DefaultsWarnings` avisa de un `extends` sin tope y de una clave inline
    que tapa su `*_file` (van a `ValidationWarnings`); `Write`,
    `FlattenWithOptions` y `Read` rechazan rutas de preset sucias, con `\` o
    con `%`, y `Read` rechaza `\` en cualquier entrada; las refs
    `./assets/...` sucias se reportan; `mergeKeyed` usa identidad estable
    (campo + JSON), identidad alternativa para roles (`key`, `name`, `slug`),
    no copia `-perm` a un ítem nuevo y un `_remove` seguido de la misma
    identidad crea un ítem nuevo en vez de revivir el de la base.
- **Columnas snapshot y autorizaciones declarativas (`models[].snapshots`,
  `columns[].grant`; docs/snapshots.md).** Al crear, el servidor copia columnas
  desde una fila relacionada (costo y piso del producto al vender, sucursal y
  vendedor del pedido) a columnas `protected`, y canjea una autorización PIN
  de un solo uso estampando un flag protegido que leen las fórmulas y los
  guards (`price_shortfall`). Corre igual en `/data`, `data_mutate`/`data_batch`
  (`Host.WithCreateStamp`, ABI § 24) y acciones; el valor del servidor pisa lo
  que mande el cliente o el guest. `dynamic.Config.StampResolver`,
  `Service.StampCreate` / `CreateStamper`. La lectura SIEMPRE filtra por
  `organization_id` (falla cerrado sin org o sin esa columna) e ignora filas
  con `deleted_at`; un origen inexistente rechaza la escritura
  (`ErrSnapshotSource`). El stamp también corre en update (`StampUpdate`,
  `UpdateStamper`, `Host.WithUpdateStamp`): re-snapshot si cambia la fuente y
  una autorización cae si cambia lo que cubría (hace falta una grant nueva).
  El canje se hace con el INSERT/UPDATE, en su transacción y después de los
  guards (`StampPending.Redeem`).

- **runtime/wasm: import `approval_consume` y `Host.WithApprovalConsumer`
  (docs/wasm-abi.md § 23).** Un handler que escribe una línea bajo una
  autorización de supervisor (precio bajo el piso, descuento fuera de regla)
  canjea el grant PIN de un solo uso en un paso atómico del host, sin necesitar
  escritura sobre la tabla `approval_requests`. `dynamic.Service.ConsumeApproval`
  valida org, política, solicitante, vigencia, uso único y el contexto
  autorizado (`context_eq` / `context_gte`); un intento rechazado no quema el
  grant. Org y usuario salen de la invocación, nunca del guest.
- **runtime/wasm: un guard `on_violation: request_approval` que falla en
  `data_mutate` / `data_batch` responde `approval_required`** (antes
  `constraint_violation`), para que el guest distinga "requiere supervisor" de
  "dato inválido". Sigue haciendo rollback y no estaciona nada (no hay applier
  que reejecute una escritura wasm).

### Fixed

- **dataload: correcciones de la revisión de la integración con ops.**
  (1) Una fila aprobada (o rechazada) y sin aplicar pasa a `superseded` cuando
  una corrida posterior ya cargó esa identidad sin revisión; `ApplyApproved` ya
  no regresa el destino a la versión de un archivo anterior. Además cada entrada
  guarda `BaseHash` (la huella del destino al planificar, `RowPlan.TargetHash`)
  y `ApplyApproved` no escribe si el destino cambió después: la entrada pasa a
  `superseded` y se cuenta en `Progress.Superseded`. Una decisión solo se
  conserva entre corridas si la fila y el destino siguen iguales.
  (2) `ApplyApproved` encola los medios ANTES de marcar `applied`; si encolar
  falla, las filas vuelven a `approved` y el siguiente intento solo encola.
  (3) `ApplyApproved` guarda la corrida `apply_reviewed` al empezar (con
  arrendamiento y latidos si el ledger es `LeaseLedger`); `ClaimStale` también
  toma estas corridas y `Recover` las cierra como fallidas
  (`dataload.recover.review_run`) sin llamar al resolver.
  (4) Medios: el conjunto vigente de cada campo (`MediaSetStore`,
  `MediaQueue.Sets`, `MediaQueue.Sync`) manda sobre el historial de la cola:
  una URL quitada deja de ligarse y un cambio de orden se respeta. Sync vuelve a
  ligar si el conjunto cambió, si el registro se reescribió (p. ej. `Force` tras
  borrar en el destino) o si nunca se ligó; `MediaSink.Attach` puede devolver
  `ErrAttachDeferred` (dueño aún no listo) y un fallo de `Attach` regresa el
  trabajo a la cola sin tocar la red. Sin `Sets`, comportamiento anterior.
  (5) Un original dañado se repara: con la extensión opcional `RepairingStore`
  (`RepairHashed`) el almacén restaura el objeto con los bytes recién bajados
  del mismo sha256.
  (6) `Recover` distingue errores definitivos (`ErrNotResumable`,
  `NotResumable(err)`) de transitorios: ante uno transitorio suelta el
  arrendamiento sin pasar a terminal (`RecoverReport.Deferred`,
  `dataload.recover.deferred`).
  (7) Identidad repetida: por omisión (`Profile.Duplicates`/`Overrides.Duplicates`
  = `review`) ninguna fila se carga sola; la primera va a revisión con el motivo
  `duplicate_key` y las demás quedan `duplicate` (`dataload.row.duplicate_held`).
  `duplicates: "first"` conserva el comportamiento anterior.
  (8) `WithRunID`/`RunIDFrom`: el Runner deja en el contexto la corrida que
  escribe (Start y ApplyApproved) para que el destino asocie sus avisos a la
  corrida y no a la organización.
  (9) importer: `ParseCSV` ya no reserva un mapa del tamaño del encabezado por
  fila (un CSV de 1.5 MB pedía ~600 MB); nuevos `ParseCSVLimited`,
  `ParseJSONLimited` y `EachCSV` con `ParseLimits` (filas, columnas contando el
  encabezado, bytes por celda) revisados mientras se lee.

### Added

- **capability: eventos de contrato `commerce.shipping.tracking_updated` y
  `commerce.fulfillment.updated`** — reservan `commerce.shipping.*` a quien
  provee una capacidad `commerce.shipping.*` (paqueterías) y
  `commerce.fulfillment.*` a quien provee `commerce.fulfillment.*` (almacenes,
  3PL); `security.EmitPolicy` (regla `contract_namespace`) ya los aplica sin
  cambios. Payloads cerrados `TrackingUpdatedSchema` (`provider`, `event_id`,
  `status` ∈ `TrackingStatuses`, `occurred_at`, y opcionales `order_ref`,
  `shipment_id`, guía y rastreo) y `FulfillmentUpdatedSchema` (`provider`,
  `event_id`, `fulfillment_id`, `order_ref`, `status` ∈ `FulfillmentStatuses`
  nuevo = estados de `commerce.fulfillment.create` + `TrackingStatuses`).
  Cierra la falsificación de avisos de «entregado»: el nombre heredado
  `shipping.tracking_updated` no está reservado.

- **dataload: escritura condicional de revisiones** — extensión opcional
  `ConditionalReviewStore` (`PutIf(ctx, entry, ReviewExpect{Missing, State,
  Hash})`, compare-and-swap atómico; `MemoryReviewStore` la implementa) y estado
  `ReviewApplying`. Con ella `ApplyApproved` reserva cada fila (`approved` →
  `applying`) antes de escribir al destino y la marca `applied` con otro
  `PutIf`; `Decide` escribe con `PutIf`, niega las filas reservadas
  (`ErrReviewBusy`, `dataload.review.busy`) y deshace sus decisiones si pierde
  la carrera (`ErrReviewConflict`, `dataload.review.conflict`). Una fila escrita
  ya no puede quedar `rejected`. `Runner.RecoverApplying` cierra las reservas
  huérfanas leyendo el destino (applied si ya tiene la huella, approved si no)
  sin escribir en él; necesita la extensión (`dataload.review.no_conditional`).
  Sin la extensión, comportamiento anterior (la carrera solo se acota,
  documentado en `dataload/README.md`).

- **dataload: pulido para producción** — (1) Archivos grandes en streaming:
  `StreamSource` con `NewCSVStreamSource` y `NewJSONLinesSource` (sobre un
  `Opener`, `FileOpener`) y `StreamPlan` (dos pasadas, páginas con
  `StreamOptions.OnPage`), con la misma semántica que `BuildPlan` (acciones,
  diffs, motivos, `Counts`, `InputHash`, `PlanHash`); `Runner.Start`/`DryRun`/
  `Recover` lo usan solos con una `StreamSource` (escritura por páginas,
  `Runner.PageSize`, una pasada por rango de `ApplyOrder`, fuente que cambia
  entre pasadas = error) y `Profile.MaxStreamRows` (5 000 000 por omisión).
  (2) `OrgMediaLimits.MaxConcurrentGlobal`: tope de medios por organización
  entre procesos con la extensión opcional `LimitedJobStore.ClaimLimited`
  (`MemoryJobStore` la implementa; sin ella vale por proceso). (3)
  `PartialStore` (opcional, `Backuper.Partials`, `MemoryPartialStore`) y
  `importer.FetchOptions.Resume`/`OnPartial`/`importer.Partial`: los bytes de
  una descarga cortada sobreviven al reintento de la cola y se continúan con
  `Range` + `If-Range`. (4) `MarkingTarget` + `ApplyMark` (opcional,
  `MemoryMarkingTarget`): marca por lote en la misma transacción; al reanudar se
  recupera el conteo exacto de `Created`/`Updated` aunque el proceso muriera
  entre `Target.Apply` y el checkpoint (`Checkpoint.Recovered`). (5)
  `Authorizer` (`AuthorizerFunc`, `AuthRequest`) en `Runner.Decide` y
  `Runner.ApplyApproved` con las acciones nombradas `ActionReviewDecide` y
  `ActionReviewApply`; `ErrUnauthorized`, `ErrNoAuthorizer` y
  `Runner.AllowAnyActor` (solo pruebas). (6) Códigos de mensaje estables:
  `Code`, `Message`, `Error` (con `errors.Is` por código), `ErrorCode`,
  `ErrorMessage`, `Localize`, `LocalizeIssue`, `ReviewItem.Localize` y el
  catálogo embebido `Messages()` (`locales/es.json`, `locales/en.json`);
  `Run.ErrorCode`/`ErrorParams`, `MediaJob.LastErrorCode`,
  `ReviewItem.DetailCode`/`DetailParams`, `importer.RowIssue.Code`/`Params` e
  `importer.IssueCodes`. (7) `dataload/README.md`, perfil genérico de ejemplo
  (`dataload/examples/`), `Example` ejecutable y nota de release
  (`docs/releases/v0.211.0-dataload.md`).

- **dataload: escala, extracción y registro de perfiles** — (1) `importer`:
  transformación `number_mixed` para números con separadores de miles y
  decimales mezclados (`$1.059,32`, `1,059.32`, `99,9`, `1.059.32`); lo ambiguo
  (`1.059`) es error de fila, nunca se adivina; se registra con
  `importer.RegisterRawTransform`, que corre antes de la coerción de tipo de su
  columna. (2) Etapa `extract` (`ParseExtract`, `PlanRequest.Extract`,
  `RunRequest.Extract`): un documento declarativo `metacore.dataload.extract/v1`,
  hermano del `Profile` y enlazado por nombre y versión, con reglas en orden
  sobre RE2 (`capture`, `entity`, `tokens`, `prefix`, `set`), vocabularios,
  categorías, comprobaciones por fila (`sum`, `greater`, `rawPattern`, `range`,
  `when`...) y por archivo (`unique`), plantillas de salida (etiquetas, tablas) y
  códigos de revisión con severidad; entra en la huella y en la llave de
  idempotencia. (3) Filas `revisar`: un motivo bloqueante saca la fila de la carga
  automática (`ActionReview`, con `Outcome`), se reporta en el plan y en el
  ledger (`Progress.Review`, `Run.Review`) con su motivo y se guarda en un
  `ReviewStore`; `Runner.Decide` registra la decisión de una persona atada a la
  huella de la fila y `Runner.ApplyApproved` escribe lo aprobado (`ModeReview`).
  (4) `ProfileStore` + `MemoryProfileStore` y `Registry` (`Publish`/`Resolve`):
  versiones inmutables por organización, perfiles completos o derivados (base a
  versión exacta + `Overrides`), catálogo base compartido, versión y huella de lo
  resuelto, que la corrida guarda (`Run.Registry`). (5) Lotes grandes:
  `Run.Checkpoint` por lote, `LeaseLedger` (arrendamiento con latido y cerco
  `SaveLeased`) y `Runner.Recover`, que reanuda las corridas que quedaron en
  `running` comprobando las huellas de perfil, extracción y entrada, sin
  duplicar; `Start` no duplica una corrida activa en otro proceso y el plan
  consulta el destino por tandas (`LookupChunk`). (6) Medios: `MediaQueue.Limits`
  (tope de concurrencia y de reintentos por organización, con reparto por turnos),
  `Backuper.Ensure`/`Refetch` y `RevalidatePolicy` (ETag/Last-Modified con 304 o
  descarga explícita; si el contenido cambia se guarda un nuevo original con otro
  sha256 y el anterior queda en `ManifestEntry.Revisions`), `MediaQueue.Revalidate`,
  y `importer.FetchMedia` reanuda descargas cortadas con `Range` + `If-Range`
  (solo con validador fuerte) y admite peticiones condicionales
  (`FetchMediaWith`). `golang.org/x/text` pasa a dependencia directa.

- **dataload: campos derivados, listas y limpieza de HTML** — `Field.Derive`
  calcula un campo desde otras columnas de la fila (`first`, `extract` con
  regex de un grupo y `gtin` con dígito verificador GS1; `when` condiciona),
  `Field.Split` produce listas, `Overrides.CleanAdd` y `Overrides.ValuesAdd` agregan
  reglas de limpieza y traducciones de valores a un campo (`Field.Finish` corre siempre después), y las reglas nuevas `sanitize_html` (lista blanca, sin atributos
  salvo `href` http/https), `collapse_blank_lines`, `auto_paragraphs` y la
  parametrizada `drop_lines:<regex>`. Todo declarativo: ningún origen concreto
  vive en el kernel. `dataload.IsGTIN` se exporta. `Profile.ApplyOrder` escribe en el destino
  en un orden por rangos (p. ej. padres antes que variantes) sin alterar el orden
  del plan.

- **dataload: carga masiva genérica con respaldo de medios** — nuevo paquete
  `dataload`. `Profile` declarativo (JSON, rechaza campos desconocidos): mapeo
  de columnas con alias, tipos, valores traducidos, reglas de limpieza
  (`trim`, `collapse_spaces`, `unescape_newlines`, `strip_html`, `trim_quotes`,
  `null_if_emptyish`, `lower`, `upper`), transformaciones registradas con
  `importer.RegisterTransform` y `Overrides` por organización (ignorar
  encabezados por prefijo, renombrar, quitar o agregar campos, defaults) que
  entran en la huella del perfil. Fuentes tras la interfaz `Source`: CSV, JSON y
  bundle por ruta. `BuildPlan` hace dry-run y diff (create/update/unchanged/
  invalid/duplicate, con diff por campo) sin escribir ni descargar. `Runner`
  aplica de forma asíncrona por lotes con estado y progreso, `Cancel` y
  `Wait`; el `Ledger` guarda el historial y la llave de idempotencia
  `(org, perfil resuelto, huella de la entrada, modo)`: repetir la misma
  entrada registra un replay sin escribir. `MediaQueue` descarga con
  `netguard`/`MediaPolicy`, reintenta con espera creciente (2s, 8s, 30s, 2min,
  10min), distingue errores definitivos, arrienda trabajos y respalda cada
  original sin tocarlo en un `BackupStore` (`HashedMediaStore` + lectura)
  direccionado por sha256, con `Manifest` (url origen, sha256, bytes, tipo,
  fecha, estado), verificación al guardar y `VerifyAll`; los derivados los
  genera aparte un `Deriver` opcional. Interfaces de persistencia para ops y
  addons: `Target`, `Ledger`, `MediaJobStore`, `Manifest`, `BackupStore`,
  `MediaSink`; hay versiones en memoria `NewMemory*` para pruebas.
- **importer: `FetchMedia` e `IsRetryable`** — la descarga validada de
  `media_url` (política, reintentos, magic bytes) queda disponible sin guardar
  en ningún almacén; `media_url` la usa internamente, sin cambio de comportamiento.

- **netguard + importer: descargas de medios endurecidas (SPEC-B)** — nuevo
  paquete `netguard`, la fuente única de la regla de salida: `IsBlockedIP`
  (loopback completo 127/8, privadas, link-local/metadata, CGNAT, 0/8,
  reservadas e IPv6 que incrustan IPv4: mapeada, NAT64 y 6to4), `DialControl`
  (corre tras el DNS, cubre rebinding y redirecciones), `NewClient` (sin proxy,
  con `AllowHosts`, `MaxRedirects` y `AllowPrivate` solo para pruebas) y
  `HostAllowed` (rechaza `*` y `*.com`). `agent.NewGuardedHTTPClient`,
  `security.isBlockedEgressHost` (ahora evalúa IPs literales como `127.0.0.2` o
  `[::ffff:127.0.0.1]`, que antes pasaban), `security.matchHTTPHost` y el
  `blockedIP` de `marketplace` delegan en él; `agent.ErrBlockedEgress` es ahora
  `netguard.ErrBlockedEgress`. `importer`: `TransformDeps` gana `Policy
  MediaPolicy` (`MaxBytes` 15 MiB, `AllowedTypes`, `AllowHosts`, `MaxAttempts`,
  `BaseBackoff`) y `Sleep`; `media_url`/`media_url_list` reintentan con backoff
  exponencial y jitter solo errores de red, 408/425/429 y 5xx (respetan
  `Retry-After` hasta 30 s), fallan con `ErrMediaTooLarge` en vez de guardar un
  archivo truncado, verifican el tipo por magic bytes (jpeg, png, webp, gif,
  avif; SVG excluido) y sugieren la extensión del tipo detectado, deduplican
  URLs repetidas en la celda y, si el `Store` implementa la interfaz opcional
  `HashedMediaStore` (`Lookup` + `PutHashed`), deduplican por sha256. Errores
  tipados: `ErrMediaTooLarge`, `ErrMediaType`, `ErrMediaHost`, `ErrMediaHTTP`.
  Cambios de comportamiento a tener en cuenta: con `HTTPClient == nil` el
  cliente ahora bloquea destinos internos; el tope por defecto sube de 5 a
  15 MiB; un archivo que no es imagen permitida ya no se guarda. Un host que
  pase su propio `HTTPClient` asume su guarda. **ops debe conectar
  `PrepareWithDeps` con un `MediaStore`** (hoy no lo hace) en una tarea aparte.

- **runtime/wasm + manifest: concurrencia del pool WASM por addon (A1)** — el
  pool tenía UNA instancia por (addon, instalación) salvo que el operador fijara
  `WASM_POOL_SIZE`, así que todas las lecturas de una tienda se atendían en
  serie y una operación lenta bloqueaba a los demás compradores de la
  organización. Ahora el manifiesto la declara: `backend.concurrency` (1..64) o,
  en v3, `runtime.wasm.concurrency`; un addon v3 con `contributions.api` que no
  declara nada recibe `manifest.DefaultAPIConcurrency` (4)
  (`manifest.WasmConcurrencyFromV3` para hosts que arman su propio
  `BackendSpec`). Precedencia: `WithAddonPoolSize` del operador > manifiesto >
  `WithPoolSize`/`WASM_POOL_SIZE` (1). Tope por memoria nuevo:
  `WithPoolMemoryBudget` / `WASM_POOL_MEMORY_MB` (1024 MiB) divide entre el
  techo del addon (`memory_limit_mb`, o 256 MiB si no lo declara), nunca menos
  de 1, y se aplica también a los overrides del operador. El pool sigue siendo
  por instalación (organización): nunca se comparten instancias entre
  organizaciones. Cambiar la concurrencia con el mismo binario reconstruye los
  pools. `BenchmarkPoolBlockingHostImport` mide el efecto (docs/wasm-abi.md § 22.2).

### Fixed

- **runtime/webhookin y runtime/apiroute: el cuerpo llega byte a byte al
  handler** — el cuerpo viajaba como `json.RawMessage` y al serializarse Go lo
  compactaba y escapaba HTML (`<` → `\u003c`), rompiendo firmas calculadas
  sobre los bytes exactos (Stripe `t.payload`, PayPal CRC32, Conekta RSA). El
  payload del webhook gana `raw_body_b64` y `apiroute.Request` gana `RawBody`
  (`raw_body_b64`), ambos base64 estándar de los bytes exactos; `body` se
  conserva como copia de conveniencia. `webhookin.EncodePayload` y
  `apiroute.Request.Encode` serializan sin escape HTML, y un cuerpo no JSON ya
  no se escapa al envolverlo en string.

- **manifest: un host fijado a un commit sin etiqueta cumple los rangos de
  runtime** — `HostRuntimeVersion` reportaba la pseudoversión de Go
  (`0.203.2-0.20261016164255-…`), que semver ordena como prerelease y falla
  todo `>=x`: ninguna instalación con `runtime` pasaba. Ahora se reporta la
  versión base sobre la que se construyó el commit (`0.203.1`); una
  pseudoversión sin etiqueta ancestra sigue sin poder demostrarse.
- **installer: `EnsureSchema` al arrancar** — la columna `last_error` se
  agregaba con DDL dentro de la primera instalación; en hosts con
  `PrepareStmt` cada conexión del pool conservaba el plan viejo y toda
  instalación posterior fallaba con `cached plan must not change result type`
  hasta reiniciar. `installer.EnsureSchema` (tabla, índice único y columna)
  corre una vez al arrancar; `host.New` la usa y los hosts que arman su propio
  `Installer` deben llamarla.

- **agent/claude: no enviar temperature/top_p a Claude 5.x** — langchaingo
  serializa `temperature` siempre (y `top_p` si no es cero) y los modelos Claude
  de generación ≥5 responden 400 (`'temperature' is deprecated`). Nuevo
  `ModelAcceptsSampling` (regla por familia ≥5, con registro por capacidad vía
  `SetModelSamplingSupport`), `StripUnsupportedSampling` y el RoundTripper
  `NewSamplingSanitizer`, que retira `temperature`/`top_p`/`top_k` del cuerpo
  JSON. `NewCodeHTTPClient` lo aplica automáticamente.

### Added

- **manifest: páginas federadas, vistas declarativas y paneles de detalle** —
  contrato aditivo (v3 y portador legacy), sin cambios para manifests ya
  publicados:
  - `frontend.pages[]` (`key`, `path`, `expose`, `layout` `shell|immersive`
    —sin alias—, `title`, `icon`, `permission`, `requires`, `shares` cerrado a
    maps/charts, `budget_kb` ≤ 150, `breadcrumbs`) y `frontend.sdk` (rango de
    `@asteby/metacore-sdk`). Requiere `format: federation`; un expose por
    página distinto de `frontend.expose`. `FrontendPage.EffectiveLayout` y
    `FrontendSpec.Page(path)` para el ruteo del host.
  - `view_type` cerrado gana `map`, `timeline`, `calendar`, `chart` y `split`,
    configurados por `NavItem.view` (exactamente el bloque del tipo). `chart`
    reutiliza `WidgetQuery` y las reglas del tablero.
  - `models[].detail.panels[]`: `map` (con `route` por relación), `timeline`
    (por relación o por consulta de capacidad con `input` del registro e
    `items` verificados contra el contrato), `chart` (acotada a una relación),
    `relation`, `stats` y `custom` (`expose` federado).
  - JSON Schema por tipo (`FrontendPage`, `NavView`, `MapView`,
    `TimelineView`, `CalendarView`, `ChartView`, `SplitView`, `ModelDetail`,
    `DetailPanel`…) y reglas cruzadas en Go con rutas exactas (columnas y
    relaciones de los modelos propios, bloques que no corresponden al tipo,
    duplicados, límites).
  - Capacidades de host inferidas (`Manifest.RequiredHostCapabilities`):
    `ui.pages`, `ui.embedded_pages`, `ui.views.<tipo>`, `ui.detail_panels`,
    `ui.maps`, `ui.charts`. `EvaluateCompatibility` las exige junto con las
    declaradas (nuevo `compatibility.host_capabilities` en v3) y revisa
    `frontend.sdk` contra `SDKVersion`. `Manifest.CheckHostCapabilities` e
    `installer.Installer.HostCapabilities` (opcional; nil = sin cambio)
    rechazan instalar/actualizar en un host sin ellas.
  - `Lite` lleva `pages[]` recortado (≤ 300 B por página) y quita `view` de la
    navegación; `Manifest.NavView(model, viewType)` para servir la vista con la
    metadata de tabla.
  Ver `docs/ui-pages-and-views.md` y `docs/spec/v3/examples/addon-ui-example.json`.

- **capability: contratos `geo.geocode` y `geo.route` (solo contrato) y
  coordenadas en el rastreo** — contratos `query` de cardinalidad `one` sin
  implementación en el kernel: `geo.geocode` (texto y/o CP → `results[]` con
  `lat`, `lng`, `precision` normalizada `rooftop…country`, `label`, CP, ciudad,
  `bbox`; 3 s) y `geo.route` (`waypoints[]` ordenados → `distance_m`,
  `duration_s`, `legs[]`, `geometry` GeoJSON opcional, `approximate`; 5 s).
  Nuevos tipos de campo `latitude` y `longitude` (número en rango; una cadena o
  un valor fuera de rango es salida inválida). `TrackingEventSchema` gana
  `lat`/`lng` opcionales: los proveedores que no los mandan siguen validando.
  Ver `docs/capabilities-geo.md`.

- **runtime/webhookin: petición completa, `verify: "addon"` y respuesta del
  addon** — `Receiver.DispatchRequest(ctx, org, Inbound{Path, Method, Query,
  Headers, Body}) (Response, error)`; `Dispatch` sigue igual. El payload gana
  `method`, `query` (`map[string][]string`), `headers` (lista permitida
  documentada en `webhookin.DefaultHeaders`: firmas de Stripe, PayPal, Mercado
  Pago, Standard Webhooks, `x-kueski-*`, `x-aplazo-*`…; `authorization` sólo en
  rutas sin verificación del kernel), `raw_body_b64` y `received_at`. El
  manifiesto acepta `webhooks[].headers` para ampliar la lista y `verify:
  "addon"` (el handler verifica; `secret_ref` opcional). Un despachador que
  implemente `ResultDispatcher` devuelve la salida del handler; si es un sobre
  `{status, headers, body}` el host responde con él (acks de Aplazo, Kueski,
  Openpay o un 401 del guest). Ver `docs/rfcs/2026-10-16-webhook-raw-envelope.md`.
- **runtime/native: ingress HTTP para native services** — `Spec.Ingress`
  opcional (`kind: http`, `path_prefix` por omisión `/`, `max_body_bytes` por
  omisión 10 MiB y máximo 64 MiB, `timeout` de cabeceras por omisión 30 s y
  máximo 5 min) permitido con `scope` `instance` e `installation`. El sidecar
  sirve HTTP/1.1 en un tercer socket Unix asignado por el supervisor
  (`METACORE_NATIVE_INGRESS_SOCKET`), nunca en un puerto TCP; el host decide
  qué dominios públicos llegan al servicio. Nuevo `IngressProxy`
  (`NewIngressProxy`) reutilizable por cualquier host: quita cabeceras
  hop-by-hop y las `Forwarded`/`X-Forwarded-*`/`X-Metacore-*`/de confianza del
  cliente, fija `X-Forwarded-For/Host/Proto` y `X-Request-Id`, admite un hook
  para cabeceras de confianza (p. ej. `X-Storefront-Domain`), transmite en
  streaming y responde 413/504/502/501/404. `Status.AcceptsIngress` expresa
  "sin salud no hay tráfico". Esquema v3, proyección `FromV3` y RFC 002
  (sección "Ingress plane") actualizados.

- **capability: consultas con respuesta, fan-out y contratos de comercio** —
  un contrato puede ser `Kind: query` con esquema de salida (`Output`) y
  cardinalidad `one` (el proveedor elegido) o `all` (todos en paralelo, con
  tiempo límite por proveedor y resultados parciales; un proveedor caído,
  lento, que entra en pánico o que responde fuera de contrato nunca tumba la
  llamada). API neutral al host: `Querier`, `Engine` (`ProviderSource` +
  `Select` + `Executor` + `Invoker`), `QueryResult` con `Outputs()`,
  `Failed()`, `One()` y sobre JSON `{results, errors}`. Validación tipada
  (`Schema`, `Field`: string, decimal, currency, country, integer, number,
  boolean, object, array, enums) de entradas (abiertas) y salidas (cerradas,
  extensiones `x_`). Dinero siempre como cadena decimal + moneda. Nuevos
  contratos: `commerce.payments.session|confirm|status|refund`,
  `commerce.tax.calculate|commit|reverse`,
  `commerce.shipping.rates|label|cancel|track`,
  `commerce.fulfillment.create|cancel`, `commerce.search.query`,
  `commerce.discounts.evaluate`, `fiscal.invoice.create|cancel`. Referencia en
  `docs/capabilities-commerce.md`.
- **capability: seguimiento fijado al proveedor e idempotencia obligatoria** —
  `Query.Provider` + `SelectPinned` fijan una llamada al addon que creó el
  pago/envío/factura (instalado, habilitado y que atienda el mercado; si no,
  `ErrNoProvider`). `confirm`, `status`, `refund`, `shipping.cancel|track`,
  `fulfillment.cancel`, `fiscal.invoice.cancel`, `tax.commit|reverse` exigen
  proveedor (`Contract.PinRequired`, `ErrProviderRequired`). Los contratos
  mutantes (`Contract.Idempotent`) exigen `idempotency_key` (también
  `tax.commit|reverse`; `ErrIdempotencyRequired`), la entregan al proveedor
  (`Call.IdempotencyKey`), usan 30 s de plazo y marcan el vencimiento como
  indeterminado (`ErrIndeterminate`, `Result.Indeterminate()`, sobre
  `indeterminate`). Docs: reglas de webhooks y conciliación.
- **capability: resolución por mercado** — `Select` resuelve
  `(organización, mercado, capacidad) → addon`: proveedor elegido para el
  mercado, luego el por omisión de la organización entre los que atienden los
  países del mercado, luego el único elegible. `SelectionFromSettings` lee
  `_capability_defaults` y el nuevo `_capability_markets` de la instalación.
- **manifest: `provides_capabilities[].countries`** — un proveedor declara
  opcionalmente los países ISO que atiende (p. ej. `["MX"]` para CFDI); se
  valida (alfa-2 en mayúsculas, sin duplicados) y se proyecta a
  `CapabilityProviderDef.Countries`.
- **runtime/apiroute: mercado en la petición** — `Principal.Market` y
  `Request.Market` (`"market"` en el sobre, omitido si está vacío). Con
  `WithMarketResolver` el gateway resuelve el mercado del dominio una vez
  conocida la organización; un principal que ya trae mercado no se re-escopa.

- **host: cableado opcional de tokens de API y gateway de addons** —
  `AppConfig.EnableAPITokens` (+ `APITokenOptions`) construye `app.APITokens`,
  crea `metacore_api_tokens` y monta la administración en `/api-tokens` tras
  el JWT; `AppConfig.APIGateway` (+ `APIGatewayFallback`,
  `APIGatewayLimiter`) monta el gateway de `runtime/apiroute` en `/gw`,
  resolviendo el principal por token Bearer. Desactivado por omisión.

- **apitoken: tokens de API con alcances** — paquete nuevo (tabla
  `metacore_api_tokens`, `Migrate`) con tres tipos: `publishable` (`pk_`,
  apto para navegador; solo alcances de la lista permitida,
  `WithPublishableScopes`, por omisión `*:read` y `cart:write`), `secret`
  (`sk_`) y `platform` (`pt_`, sin organización: un renderer multi-tenant cuya
  organización resuelve el host por dominio). Formato prefijo + 32 bytes
  base64url; solo se guarda el SHA-256 (índice único) y un prefijo de 12
  caracteres para mostrar. `Service`: `Issue` (texto plano una sola vez),
  `Authenticate` (estado, expiración, `last_used_at` como máximo una vez por
  minuto), `Rotate` con gracia (dos tokens válidos a la vez), `Revoke`,
  `List`, `Get`; `Store` con implementaciones GORM y en memoria. Limitador por
  token (`Limiter`, `MemoryLimiter` de cubeta). Capa Fiber opcional:
  `NewPrincipalResolver` (Bearer → `apiroute.Principal`, 401/429),
  `Middleware`/`PrincipalFrom` y `Handler` de administración para staff
  (listar, emitir, rotar, revocar).

- **runtime/apiroute: rutas de API de addons (`contributions.api`)** — nuevo
  bloque del manifiesto v3 (`key`, `method` GET|POST|PUT|PATCH|DELETE, `path`
  con `:param` y `*resto` final, `auth` none|token|customer|staff, `scopes`
  `area:verbo`, `cache` {`max_age`, `swr`, `private`} solo en GET y
  `do` `wasm:`/`compiled:`), validado en `manifest/v3` (gramática de ruta
  exportada como `ParseAPIPath`/`APIPathShape`) y proyectado por `FromV3` a
  `Manifest.APIRoutes`. El paquete `runtime/apiroute` aporta `Router`
  (registro atómico por addon con detección de conflictos entre addons,
  precedencia determinista estático > parámetro > comodín), los sobres
  `Request`/`Response` (`DecodeResponse`), la interfaz `Dispatcher` para el
  runtime del host y `Gateway.Handle`: autorización por tipo de principal y
  alcances, cabeceras en lista blanca (entrada y salida), `Cache-Control`
  derivado de la política de la ruta (`no-store` por omisión), ETag débil e
  `If-None-Match` → 304, límite de cuerpo (1 MiB, `WithMaxBodyBytes`),
  `WithAddonEnabled` y errores tipados mapeados por `ErrorResponse` a
  `{"error":{"code","message"}}`. La organización es obligatoria: viene de la
  credencial o, para tokens de plataforma y llamadas anónimas, del dominio
  (`X-Storefront-Domain` o `Host`) vía la interfaz `DomainResolver` que
  implementa el host (`WithDomainResolver`; sin resolver → `ErrOrgUnresolved`).
  Adaptador Fiber opcional (`NewHandler`, `PrincipalResolver`,
  `WithDomainHeader`). Puramente aditivo.

- **provenance: procedencia de primera clase** — paquete `provenance` con
  `Provenance` (`actor_kind` human|agent|system|integration, `actor_id`,
  `on_behalf_of`, `authorized_by`/`authorized_at`, `via`, `origin`, `ref`,
  `session_id`, `summary`, modo manual|assisted|automated y `proposed`),
  transporte por `context.Context` (`WithContext`/`FromContext`/`Ensure`/`DB`),
  callbacks GORM opt-in (`Register`) que sellan `created_by_id`/`updated_by_id`
  solo en modelos que ya tienen esas columnas y guardan una fila por registro y
  cambio en la tabla lateral `metacore_provenance` (bajo savepoint: un fallo no
  aborta la escritura), `Store` (creación por página, historial por registro) y
  `Handler` de lectura. `CanonicalEvent.Provenance` y `audit.Entry.Provenance`
  (columna jsonb omitida cuando es nula). Las corridas de automatizaciones
  escriben como el agente en nombre del dueño (automated); las propuestas del
  copiloto aprobadas con `ApplyProposalContext` quedan assisted; las tool calls
  llevan su referencia. Sin `Register` ni procedencia en el contexto nada
  cambia.

- **agent: política de ejecución de herramientas en el bucle del orquestador** —
  las llamadas de un mismo turno a herramientas de solo lectura (categorías
  data/knowledge/context o `tools.ParallelSafe`) corren en paralelo
  (`MaxParallelTools`, 4 por defecto) y conservan el orden de resultados; las de
  acción siguen secuenciales. Cada llamada tiene timeout (`ToolTimeout`, 30 s, o
  `tools.TimeoutHinter`), recuperación de panics y reintentos con backoff
  exponencial solo para errores transitorios (`tools.Transient` /
  `tools.IsTransient`, `ToolRetries`=1). Los resultados se envían al modelo en
  JSON compacto con tope (`MaxToolResultBytes`, 24 KB) y aviso explícito de
  truncado. `MaxTurnDuration` (150 s) fuerza la respuesta sin herramientas al
  agotarse. Trazas por llamada (`ToolTrace`: duración, intentos, bytes, error,
  truncado) en `Metadata["tool_trace"]`, `TurnStats` en `Metadata["turn_stats"]`
  y gancho `OnToolTrace` para auditoría del host. `tools.ProgressLabeler` permite
  a cada herramienta emitir su propia línea de progreso.

- **capability: eventos de contrato y `commerce.payments.confirmed`** —
  registro `EventContracts` (`RegisterEvent`, `LookupEvent`, `EventNames`,
  `ReservedEventDomain`, `ProvidesDomain`, `EventContract.ValidatePayload`).
  `commerce.payments.confirmed` = `{provider, result}` con `result` = salida
  de `commerce.payments.confirm` (`kind`: payment | refund | dispute); reserva
  `commerce.payments.*` para los proveedores de ese dominio. Ver
  `docs/capabilities-commerce.md`.
- **capability: contrato `region.postal.locate`** — `{postal_code}` (5 dígitos)
  → `{lat, lng, city?, state, precision: "postal_centroid"}`, salida cerrada,
  2 s, errores `invalid_input` y `not_found`. Ver `docs/capabilities-region.md`.
- **capability: errores con código y patrones** — `Contract.Errors` y
  `NewCodedError`: un código declarado llega a `Result.ErrorCode()` y a
  `errors[].code`; uno no declarado queda como `provider_error`.
  `Field.Pattern` (RE2) valida campos de texto y se comprueba al registrar.

### Changed

- **dataload (cambio de comportamiento)** — `Runner.Decide` y
  `Runner.ApplyApproved` niegan (`ErrNoAuthorizer`) si el `Runner` no tiene
  `Authorizer` (antes bastaba un actor no vacío en `Decide` y `ApplyApproved`
  no pedía nada). Las corridas `ModeReview` registran `Source: "review"`
  (`ReviewSourceName`) en vez de un texto en español. Los textos de error
  conservan su redacción en español por omisión, pero salen del catálogo.

- **agent: orden estable de herramientas y parámetros** — `ToolRegistry.List`,
  `ToOpenAIFormat`/`ToLangChainFormat` y `AppendToolsSection` salen ordenados
  por nombre (antes, orden de iteración de map: el prefijo del prompt cambiaba
  en cada llamada e invalidaba la caché de prompt del proveedor). Un esquema
  con `additionalProperties` lo conserva al convertirse.
- **agent: progreso sin relleno** — se elimina el «Pensando… (paso N)» de cada
  iteración; tras ejecutar herramientas se emite «Analizando resultados…».
  `final_answer` ya no aparece como paso en el rastro de actividad.
- **agent: narración diferida** — una respuesta corta que termina en «:» o
  empieza con «ahora traigo…/enseguida…» se trata como intención, no como
  respuesta final.

### Breaking

- **security: capabilities enforce by default (D5)** — `security.ModeFromEnv` /
  `NewEnforcer` now default to `ModeEnforce`. `METACORE_ENFORCE=shadow|0|false|no|off`
  restores log-only shadow; any other value (including typos) enforces. Addons
  with undeclared capability use will now be denied. See `docs/capabilities.md`.
- **marketplace: bundle origin is mandatory and fail-closed (D5)** —
  `NewHandler` with `WithInstaller` returns `ErrNoBundleOrigin` unless
  `WithHubURL`/`MARKETPLACE_URL`, `WithBundleHostAllowlist` or
  `WithAllowLoopbackBundles` is set. http:// and loopback hosts now require
  the new `WithAllowLoopbackBundles()` option (tests/dev only); httptest-based
  tests must opt in.

### Security

- **security/runtime/wasm: política de emisión de eventos (`event:emit`)** —
  `security.EmitPolicy` (`NewEmitPolicy`, `Check`, `EmitFactsSource`) evalúa
  en la frontera del guest: (1) nadie emite `kernel.*`; (2) el espacio de un
  evento de contrato (`commerce.payments.*`) es de quien provee una capacidad
  de ese dominio; (3) el espacio de otro addon instalado requiere estar en sus
  `extension_points.events[].emitters`; (4) lo emitido debe estar declarado en
  `event:emit`. Modos `warn` (por omisión) / `enforce` / `off` por grupo, con
  banderas propias `METACORE_EVENT_EMIT_RESERVED` (1-3) y
  `METACORE_EVENT_EMIT_DECLARED` (4), independientes de `METACORE_ENFORCE`.
  Cada violación se registra, suma `wasm_event_emit_violations_total` y
  publica `kernel.event_emit.violation`. Se conecta con
  `wasm.Host.WithEmitPolicy(policy.Check)`; sin conectarla nada cambia. Los
  eventos CRUD que publica el host (con la clave del dueño o como `kernel`) no
  pasan por ella. Ver `docs/capabilities.md`.
- **events/dispatch: emisor estampado por el host** — `PublishWithCount`
  registra la clave con la que se llamó al bus (`events.EmitterFromContext`);
  el despachador la escribe como `emitter` en todo payload objeto JSON
  (sobrescribe la del guest), en el ctx de la entrega y en la columna aditiva
  `event_deliveries.emitter`. Un guest ya no puede hacerse pasar por otro addon
  ante sus suscriptores.

- **marketplace: connect-time IP guard (anti DNS-rebinding)** — bundle downloads
  use a dialer that validates the connected IP and refuses loopback, private,
  link-local (incl. 169.254.169.254), CGNAT and multicast addresses even for
  allowlisted hosts; redirects are re-validated; the default bundle client no
  longer uses a forward proxy.

- **wasm: per-addon `memory_limit_mb` enforced** — rejected at `Load` when the
  module's declared initial memory exceeds it, and checked after every
  invocation (instance evicted, call fails). Capped by the 256 MiB global
  ceiling; 0/absent = global ceiling. wazero's limit is per-runtime, so the
  host check was chosen over a runtime-per-limit (avoids recompiles).
- **marketplace: SSRF guard on `fetchBundle`** — `bundleURL` must be https
  (http only for loopback), no credentials, and redirects are re-validated.
  New options `WithHubURL` and `WithBundleHostAllowlist`; `MARKETPLACE_URL`
  is honoured by default when set, restricting bundle origins to it.

- **hub/installer: marketplace revocation list (C1)** — `hub.Client.NewRevocationChecker`
  fetches `GET /v1/marketplace/revocations`, verifies the Ed25519 signature
  against the central marketplace key (`installer.Installer.PublicKeys`, same
  trust anchor as bundles), caches with ETag + TTL (optional on-disk copy,
  re-verified on load) and rejects forged, unsigned and older (replayed) lists.
  `Installer.Install`/`Upgrade` return `ErrRevoked` for a revoked
  `addon@version` (`"*"` = all), `Enable` refuses a revoked installed version,
  and `Installer.CheckRevocations(ctx)` disables installed addons whose version
  was revoked (for a periodic host job). Fail-safe: with the hub down the last
  valid list keeps being enforced; Install/Upgrade fail closed when no list was
  ever obtained (opt out: `WithRevocationsFailOpenWhenUnknown`). Wire with
  `inst.UseHubRevocations(hubClient)`.

### Changed

- **runtime/wasm: hard per-addon memory limit inside the call** — the host now
  keeps one wazero runtime per distinct `memory_limit_mb` (lazily created,
  sharing one compilation cache, so no extra compiles). `memory.grow` past the
  limit fails mid-call and the guest traps (instance evicted) instead of
  growing to the 256 MiB ceiling and being caught after the call. The
  post-call size check and the wall-clock timeout remain as backstops.
- **runtime/wasm: instance pool per (addon, installation)** — the single
  mutex-serialised instance became a bounded pool (default size 1 = unchanged
  semantics). A saturated pool now sheds load after one `timeout_ms` of
  waiting; the guest budget starts only once an instance is acquired.
  `Module.mu` is gone. Guest state is NOT shared across pool instances; see
  `docs/wasm-abi.md` § 22 before setting a size above 1.
- `wasm.NewHost` and `host.EnableWASM` take variadic `wasm.Option`s
  (source compatible).

- **installer: Install compensates on failure** — evaluated wrapping
  schema+tables+migrations in one Postgres transaction and rejected it (the
  migration ledger commits per migration, gorm cannot nest `Begin`, and hooks,
  frontend files, WASM and native sidecars cannot join a SQL transaction).
  Install now records a compensation per step and undoes them in reverse
  order: native service, WASM backend (optional `BackendRuntimeUnloader`),
  frontend dir (previous one restored from a backup on re-install), i18n,
  manifest hooks, OnEnable (`OnDisable`), lifecycle registry, and finally the
  installation row (`status=failed` + diagnostic on a fresh install; previous
  row restored on re-install). Schema/tables/migrations are intentionally kept
  (additive, idempotent, ledgered) so a retry resumes. Diagnostics live in a
  best-effort `last_error` column (`Installer.LastInstallError`). See
  `installer/compensation.go`.

### Fixed

- webhooks: outbound requests now carry `X-Metacore-Delivery` (the delivery id, stable across retries) as documented, so receivers can dedupe.

- `docs/wasm-abi.md`: corrected "fresh module instance per invocation" — the
  instance is reused per addon/installation, so guest state persists.

### Added

- **dates: lenient `Date` / `Time` column types** — accept `YYYY-MM-DD`,
  `YYYY-MM-DDTHH:MM[:SS]` and RFC 3339 on JSON decode and DB scan; serialize
  as `YYYY-MM-DD` / RFC 3339 UTC; zero ⇄ JSON null ⇄ SQL NULL. Lets compiled
  models take the SDK form's bare dates through `/api/data/:model` without
  "invalid request body". Upstreamed from gobiernos-ops `core/dates`.
- **metakit: partial-update guard + metadata shorthands for compiled models** —
  `metakit.Install(db)` registers GORM callbacks that validate `Updates(map)`
  and map inserts (the writes `BeforeSave` cannot see): loads the target rows,
  applies the map, refuses changes outside `DefineModal` fields (code
  `protected_field`) unless the session is `metakit.Trusted(tx)`, and runs the
  rule registered with `metakit.Guard[T](table, check, opts...)`. Also
  `Opts`, `Col`, `DateCol`, `StatusCol`, `SelectCol`, `Text`, `Area`,
  `Select`, `Date`, `Number`, `Bool`, `MapUpdate`, `Validation`. Opt-in: no
  effect until `Install` is called. Upstreamed from gobiernos-ops `core/metakit`.
- **modelbase/query: declared default list order** —
  `TableMetadata.DefaultSortBy` / `DefaultSortOrder` (JSON `defaultSortBy` /
  `defaultSortOrder`, omitempty) set the order `query.Builder` applies when the
  request names no valid `sortBy` (e.g. runs by `started_at`). Only allowed,
  safe columns are honored; otherwise the newest-first fallback stays.
- **runtime/wasm: persistent compilation cache** — `wasm.WithCompileCacheDir` /
  `WASM_COMPILE_CACHE_DIR` (wazero `NewCompilationCacheWithDir`, dir created
  0700, falls back to memory if unusable). Processes and replicas that mount
  the same volume share compiled code: restart and scale-out stop recompiling.
- **runtime/wasm: `Host.Unload(ctx, addonKey, installation)` / `UnloadAddon`** —
  closes instances and (for `uuid.Nil`) removes the module from the compiled
  map; `host.UnloadWASM` and the `BackendRuntimeUnloader` adapter on the wasm
  loader expose it to the installer. `Installer.Uninstall` unloads the addon's WASM runtime when its last installation is removed.
- **runtime/wasm: metrics** via `wasm.WithMetrics(*metrics.Registry)`:
  `wasm_invocations_total`, `wasm_invocation_duration_seconds`,
  `wasm_pool_wait_seconds`, `wasm_instance_evictions_total{reason}`,
  `wasm_compilations_total`, `wasm_compile_duration_seconds`,
  `wasm_instantiations_total`, `wasm_instances`.
- Options `wasm.WithPoolSize`, `wasm.WithAddonPoolSize`, env `WASM_POOL_SIZE`.
- Tests (`go test -race ./runtime/...`) for pool bounds, concurrent invoke,
  Unload/Load races, hard memory limit, cache persistence; benchmarks
  `BenchmarkLoad` (cold vs persistent cache) and `BenchmarkInvoke` (cold
  instance vs warm pooled).

- **`agent` runtime package (stage 1)** — reusable, host-agnostic pieces of the
  copilot extracted from ops/gobiernos-ops: `agent/contextmgr`, `agent/tools`
  (registry + calculator), chat embeds (`EmbedBuilder`, `ModelRegistry`),
  provider-error classification, message queue, guides, chart/image tools
  (`ImageGenerator` port), knowledge search over `vector.Store`, egress guard.
  Dependency-inverted contracts in `agent/contracts.go` (`PermissionChecker`,
  `ModuleGate`, `BrandProvider`). Also `vector.SearchResult`. New dependency:
  `github.com/Knetic/govaluate` (calculator tool).

- **`agent` runtime (stage 2)** — the generic runtime that glues stage 1
  together, still host-agnostic: `AgentOrchestrator` (tool loop, `Turn`),
  `SmartOrchestrator` (`AgentDirectory`/`AgentRunner`), `CopilotService`
  (prompt assembly, turn, proposals), `CRUDService`, `CapabilityRegistry`,
  `DynamicTool` (`ToolDefinition`), attachments, `AIServiceAdapter`
  (`ChatModel`), core tools (`final_answer`, `send_image`, `handoff_to_human`,
  `send_audio`, `search_knowledge`, `get_conversation_context`). New ports in
  `agent/contracts.go`: `ModelCatalog`, `SemanticIndex`, `ChatModel`,
  `ConversationStore`, `ClockZone`, `NamedPermissionChecker`,
  `DeclaredCapabilityProvider`; `ModuleGate` is now consumed by CRUD,
  capabilities and the modules context. New packages: `agent/airuntime`
  (per-org AI mode, `Runtime` on the context, fallback `PlanTools`/`PlanSimple`,
  `ProviderStore`), `agent/claude` (direct `claude -p` runner with retry on the
  degenerate envelope, transports, OAuth token, setup-token connect flow,
  local CLI seats), `agent/convruntime` (bus driver), and `vector.Pipeline`
  (polymorphic pgvector embeddings). `tools.ToolRegistry` gained `Clone` and
  `ToOpenAIFormat`. See `agent/MIGRATION.md`. New dependencies:
  `github.com/creack/pty` (darwin), `github.com/UserExistsError/conpty` (windows).

### Fixed

- **Editar un registro sin fila de extensión ya no falla con `protected_field`.**
  El formulario reenvía la llave de búsqueda generada de una extensión (p. ej.
  `size_key` de llantas) vacía; si el registro no tenía fila en esa extensión
  (un producto que no es llanta), `protectedNoop` lo tomaba como un cambio y
  rechazaba el guardado. Un valor vacío contra un valor ausente ahora es no-op;
  cambiar o vaciar un valor persistido se sigue rechazando.

### Added

- **Declarative option display: `models[].option_display` + `option_metrics[]`.**
  A model declares how its rows read as picker options — `title` (column or
  `{a} · {b}` template), `subtitle` parts, `image`, right-aligned `trailing`
  metrics with `format` (money/number/integer/percent/date/relative_date/text)
  and ordered `tones` (`success|warning|danger|info|neutral`, optional
  replacement `text` such as «Agotado», `dim`, `block`), a per-row `when`
  (no stock on a service) and `badges` (column
  value mapped through `values`, or text gated by `when`). Another addon
  CONTRIBUTES computed values through top-level `option_metrics[]` — an
  aggregate (`sum|count|min|max|avg`) over one of its models related by a
  foreign key, narrowed by equality `where` and by the picker context
  (`scope`, directly or `through` another model: stock in the document's
  warehouse or the session's branch). `Service.Options` resolves it into each
  dynamic option's new `display` (listing and `?ids=` alike) with ONE grouped
  query per referenced metric for the whole page, org-scoped, soft-delete
  aware and gated by the aggregated model's access policy; an unprovided
  metric or an unmatchable context value omits the item, never errors. New
  `Config.OptionDisplayResolver` (host-wired, filters metrics to the org's
  enabled addons), `OptionsQuery.Context` + `OptionContextFromQuery(c)`
  (`?ctx.<key>=`), `manifest.ModelDefinition.OptionDisplay`,
  `manifest.Manifest.OptionMetrics` (`OptionMetricDef` with resolved tables; also
  copied onto the aggregated model's `ModelDefinition.OptionMetrics` so a host
  persisting only model definitions keeps them),
  v3 types `OptionDisplay`, `OptionTrailing`, `OptionTone`,
  `OptionDisplayCondition`, `OptionBadge`, `OptionMetric`, schema + validation
  (every column referenced must exist on its model). No resolver wired = options
  unchanged.
- **Options endpoint resolve mode: `?ids=`.** `GET /options/:model?field=…&ids=a,b`
  (comma list, repeated `ids=`, or `ids[]=`) returns exactly the options whose
  value is in the list — same label / image / extra_columns projection
  (LabelRef enrichment included), same tenant scoping, access policy and
  soft-delete filtering as the listing — ignoring `q`, `limit`, `offset` and
  ordering (`filter_value` still applies if sent). Missing, foreign-org or
  soft-deleted ids are simply absent; ids that cannot parse against a uuid value
  column are dropped (no 22P02) and the rest are canonicalized; duplicates
  collapse to one option per value. Capped at `MaxOptionsIDs` (100) — beyond
  that, `ErrInvalidInput` / 400. Works for addon-qualified refs
  (`quotes.Quote`) through the host's `ModelResolver`. New field
  `OptionsQuery.IDs` and exported `OptionIDsFromQuery(c)` so hosts with their
  own options handler (ops' `handlers/lookup.go`) parse it identically. It is
  the lookup a picker needs to label an already-saved value without opening its
  popover (SDK `RecordPicker`).

### Fixed

- **«Crear desde»: the source `option_filter` re-check runs on every write, not
  only the editor's.** It hung off the payload carrying the lines, so a
  header-only API create (an invoice with just `quote_id`) or a PATCH that only
  switched the `link_field` skipped it — and the ops host strips embedded lines
  before `Service.Create`, so even the editor's payload could miss it. Now
  `Service.Create` / `Update` check every source with an `option_filter` whose
  `link_field` the payload names (Update: only when the link changes; a PATCH
  without the type field uses the persisted type). New exported
  `Service.CheckDocumentSources(ctx, user, model, input, before)` lets a host's
  legacy write path apply the same rule (ops' legacy update for models with
  `fiscal_data`). **Not applied to addon wasm writes** (`data_mutate` /
  `data_batch`): they are the addon's own business logic, outside the UI
  picker's contract — e.g. fiscal_mexico's supplier-CFDI import creates a
  `draft` purchase order and, in the same batch, a supplier invoice linked to
  it, which the purchases source filter (`state in [confirmed, partial,
  received, closed]`) would reject. See docs/document-forms.md.

- **«Crear desde»: the server re-checks the picked source against its
  `option_filter`.** The source picker's filter ran only on the client, so a
  payload could still link a document the picker hides — e.g. invoice a quote
  already converted to a sale, then invoice the sale (two links the
  pending-quantity check traces apart: the same goods billed twice).
  `DocumentLineSource.OptionFilter` carries the rule and Create/Update (editor
  path, payload with lines) reject 422 `source_not_eligible` /
  `source_not_found` on the `link_field`; an unchanged link on Update is not
  re-checked. New `modelbase.OptionFilter.Match` mirrors the SDK semantics.
- **Self-listed `ref` pickers return the lifecycle column.** The zero-config
  self-options entry now includes `status` / `state` (when the model has them)
  as `ExtraColumns`, so a source `option_filter` with a positive rule on it no
  longer empties the picker (the purchases «Cargar desde» orden de compra /
  recepción pickers read empty).

- **`Host.Navigation` resolves nav `condition` against the org's enabled
  addons.** It called `navigation.Build` (no installed predicate), so a nav
  group or item gated by `condition.addon_installed` was served to every org —
  e.g. customers' «PPD sin complemento de pago» kept showing with
  `fiscal_mexico` disabled. It now uses `navigation.BuildFor` with the set of
  addons whose installation is `enabled`.

### Added

- **`stages[].locked`: a record in a locked stage is read-only.** New opt-in
  flag on a v3 stage (schema, `manifest.StageDef.Locked`, `FromV3`). With it,
  `Service.Update` refuses (422 `record_locked`, per changed field) any change
  to a row whose current stage is locked except the stage move itself, which
  still has to be a declared transition; fields re-sent unchanged and audit
  columns do not count. `Service.Delete` refuses deleting such a row.
  `dynamic.CheckStageLock` / `CheckStageLockDelete` are exported so a host's
  legacy update path enforces the same rule. Wasm `data_mutate` writes (the
  addon's own actions) are not affected. Use case: a posted journal entry, a
  stamped document. `is_final` alone keeps the record editable.

- **The server enforces static option `when` gates.** A select option gated
  by a sibling field (`options[].when`, e.g. forma de pago «99» only
  with método PPD and, with PPD, only «99») was filtered only by the SDK while
  rendering. Now the kernel rejects with `invalid_option` (params `allowed` =
  the options that apply) an option its `when` rules out for the current
  sibling value: in action payloads (`validateActionPayload`) and in the
  header of a `document_forms` type on Create/Update (dotted json-column keys
  such as `fiscal_data.metodo_pago` are read flat or nested; an Update falls
  back to the persisted row). `DocumentLinesType.Fields` carries the gated
  fields, derived by `DeriveDocumentLines`.

- **«Crear desde» para documentos con renglones en columna json** (see
  `docs/document-forms.md#crear-desde`). `DeriveDocumentLines` now derives a
  type whose lines field is a json/jsonb column of the model (no one_to_many
  line model, e.g. a credit note written by its addon's `submit_action`):
  the lines stay in the payload as a column and `SourceLines` computes the
  pending quantity from the live documents linked by the source's
  `link_field`, summing their json lines per `line_link_field`. Before, such
  types were skipped and `source-lines` answered 404, so the editor preloaded
  the whole source instead of what was left.

- **«Crear desde» con cantidad pendiente y renglones persistidos** (see
  `docs/document-forms.md#crear-desde`). `document_forms.types[].sources[]`
  gains `qty_field`, `line_link_field`, `remaining_qty_field`,
  `remaining_endpoint` and `exclude_states` (schema + validation + served).
  With the new `Config.DocumentLinesResolver` (host-wired, built by
  `dynamic.DeriveDocumentLines`) the generic Create/Update write the lines a
  document type posts under its lines field as rows of the one_to_many line
  model (they used to be dropped), `GET /dynamic/:model/source-lines?source=&id=`
  (`Service.SourceLines`) serves each source line with
  `remaining_quantity` = source quantity − what live documents already
  consumed, and a save over the pending quantity is rejected 422
  (`exceeds_remaining`, message in Spanish) — no double invoicing by editing
  the payload. Opt-in: no resolver = unchanged.
- **`document_forms`, `option_filter` and `extra_columns`** (see
  `docs/document-forms.md`). The runtime-react SDK 47.x already renders a guided
  per-document-type create flow and hides relation-picker options client-side;
  the kernel now declares, validates and serves both, opt-in and
  retro-compatible. v3 `Model.document_forms` (types, per-type fields in the
  action-field vocabulary, optional line-items step) is carried by
  `FromV3` onto `ModelDefinition.DocumentForms`, projected by
  `dynamic.DeriveDocumentForms` / `modelbase.HasDocumentForms` onto
  `TableMetadata.document_forms` and localized by the table transformer.
  `option_filter` (rule `{field, equals|not_equals|in|not_in}` or a list) is
  accepted on columns and action fields and served on `ColumnDef` / `FieldDef`.
  `options.extra_columns` makes `GET /options/:model` return extra scalar
  source columns (e.g. `status`) on every option
  (`FieldOptionsConfig.ExtraColumns`, `dynamic.Option.Extra`). JSON schema and
  validators updated.
- **Audit-column standard** (see `docs/audit-columns.md`). Every model now
  answers "when and who" for each change, declared in the manifest or not:
  `created_at`, `updated_at`, `deleted_at`, `created_by_id`, `updated_by_id`,
  `deleted_by_id`. Added by default in `ToDDL` / `CreateTable` / the runtime
  struct (`BuildStructType`), and on upgrade by `SyncSchema` + new
  `dynamic.EnsureAuditColumns` / `SchemaEngine.AuditColumnsDDL`
  (`ADD COLUMN IF NOT EXISTS` + indexes, before the migrations, also over the
  host's primary schema, covered by the Upgrade pre-flight) so a migration may
  assume `deleted_at` (the customers@037 `UPDATE OF deleted_at` trigger).
  Opt-out: `append_only` keeps `created_at` + `created_by_id` only; new v3
  `Model.audit: false` (`ModelDefinition.NoAudit`) keeps the historical
  `created_at`/`updated_at` pair. A manifest-declared column wins; the v3
  validator rejects a wrong type (`audit_column_type`, warning inside the
  compat window, error for publish).
  Runtime: `Service.Create/Update/Delete` stamp actor + dates from the
  `AuthUser` and discard client-sent audit values; `Delete` is now a real soft
  delete that records `deleted_at` + `deleted_by_id`; new `Service.Restore`;
  wasm `data_mutate` / `data_batch` stamp the invocation actor, or
  `dynamic.SystemActorID` for unattended work, and reject guest-supplied audit
  columns. Served `TableMetadata.audit` (`modelbase.AuditMeta`) names the row
  keys for "Creado por / Modificado por".
  Changed behaviour to review: the default runtime struct now soft-deletes
  (`gorm.DeletedAt`) instead of hard-deleting; `DDLOptions.IncludeCreatedBy` /
  `AlwaysSoftDelete` and `StructOptions.SoftDeleteGorm` / `IncludeCreatedBy`
  are redundant but still accepted. Hosts that register the new struct over an
  existing table must run `EnsureAuditColumns` first (docs/audit-columns.md).
- **Validation compatibility window + Upgrade pre-flight** (see
  `docs/validation-compat-window.md`). Policy: tightening validation is a
  warning for one minor release before it becomes a hard error. New
  `v3.ValidateWithOptions` / `ParseWithOptions` (`Options{Strict}`) and
  `bundle.ReadWithOptions`; `Validate` / `Parse` / `bundle.Read` stay strict.
  The `requires_state` ⊂ stages rule from #453 is the first tolerated rule:
  non-strict (install/upgrade) returns it as a warning in
  `Bundle.ValidationWarnings`, strict (hub publish) still errors. Hosts that
  install already-published bundles (ops) must read them non-strictly.
- **`installer.Upgrade` pre-flight.** Schema + pending migrations are
  rehearsed in a transaction that is always rolled back before anything is
  touched; failures return a typed `*installer.UpgradeError` (addon, versions,
  phase `fetch|validate|schema|migrations`, original error) with the installed
  version intact. New `dynamic.DryRunMigrations`.

### Fixed

- **Audit columns no longer break writes on pre-existing tables** (regression in
  v0.188.0: `dynamic: create: table … has no column named updated_by_id`,
  SQLSTATE 42703). The runtime only stamps the audit columns present in the
  table: `Service.Create/Update/Delete/Restore` introspect the table's columns
  (Postgres and SQLite; cached per table, invalidated by `EnsureAuditColumns` / `SyncSchema` /
  `dynamic.InvalidateTableColumns`) and omit the absent ones; a table with no
  `deleted_at` is read unscoped and hard-deleted as before the standard. A host
  no longer needs `EnsureAuditColumns` to avoid breaking its writes.

- **Self-options label a record by `plate` (then `vin`) when it has no name.**
  A Vehicle picker and any `label_ref` onto that model used to fall through to
  the id, so the cell read as the model plus a uuid. `plate` and `vin` now sit
  in `selfOptionsLabelPreference` after the name-like columns and before `code`.

### Added

- **`correlation_id` on kernel errors.** HTTP middleware now keeps the request
  context and stamps `X-Request-ID` with `dynamic.WithCorrelationID`, so a
  dynamic CRUD error and the `data_mutate` / `data_query` / `data_batch`
  envelopes (meta, and the error object on failure) carry the same id as the
  request log and the canonical event. The field is omitted when no id was
  supplied; the helpers do not mint one. See #455.
- **Extension columns on `data_query` / `data_mutate` / column checks.** `Host.WithExtensions`
  routes `"<Ext>.<column>"` (and a nested object under the extension key) to the
  1:1 extension table on wasm create/update, and `data_query` can filter on that
  column and returns it under the same prefix as the REST dynamic service. A
  dotted name with no wired extension is `invalid_request` and never reaches
  SQL. The manifest column check accepts those prefixed fields on public-route
  columns, `enabled_when`, rule `when` and approval `when` when the extension
  is declared in the same manifest. Physical columns (indexes, `stage_field`,
  formula targets) stay on the owner table. See #452.
- **Single stage gate (`dynamic.GateTransition` / `GateWrite`, `Host.WithStageMachine`).**
  Create, Update, action `requires_state` and the wasm `data_mutate` /
  `data_batch` imports share one lifecycle rule. When a model declares a stage
  machine, `requires_state` reads `stage_field` (not a hard-coded `status` /
  `state`), a create cannot land on an undeclared stage, and a wasm write that
  the machine does not allow rolls back with `invalid_transition`. A manifest
  whose target model has stages rejects a `requires_state` value that is not
  one of them. Hosts that do not wire `WithStageMachine`, and models without a
  machine, keep the previous behaviour. See #451.
- **`Installer.MaterializeModels` / `WithModelMaterializer` — fresh-tenant install.** A
  host that serves addon models from a schema other than `addon_<key>` (ops:
  `public`, its own table shape) can now create them BEFORE the addon's SQL
  migrations run, on Install and Upgrade. Before, on an empty tenant the
  migrations found no `public.<table>`: pos@011 aborted (42P01), customers@024 /
  products@007 (42703) and an unmarked trigger migration (inventory@019, kardex
  `seq`/`balance_after`) attached to the empty `addon_<key>` twin. Hook must be
  idempotent; an error aborts the install. Fixes #446 (ops wires it with
  `CreateDynamicTable` + `SyncDynamicTableSchema`).
- **Search key `match: "normalized_prefix"`.** Same folding as `normalized`, but the
  typed text matches the START of the stored key (`LIKE 'term%'`) in both the list
  search and the options picker, so a partly typed «205/55» already finds
  «205/55R16» while the cashier is still typing. `normalized` (equality) stays the
  default. Schema enum, validator and both query paths updated.
- **Manifest v3 `PrefillFromRecord.fromField`.** A line-items action field whose
  `default` is a `$prefillFromRecord` directive can now name a sibling ref field
  (`fromField`) as the source document. Row actions keep seeding from the record
  they open on; a `create`-placed action (no record) seeds its grid when the user
  picks the source (e.g. «Recibir OC» picking its purchase order), and
  `$prefillFromRecord` names a one_to_many relation of the referenced model.
  Interpreted by the SDK action modal; the host only round-trips it.
- **`dynamic.ReplayAfterModels` + `-- metacore: replay-after-models` migration marker.**
  A migration whose effect needs the host's model table (a trigger, a default, a
  sequence) ran on a first install before the host (ops) materialised the table
  in `public`, found nothing to attach to, and the ledger recorded it as applied
  (inventory@019 kardex balance trigger). Hosts now call `ReplayAfterModels`
  once the model tables exist (install, upgrade, boot re-register); it re-runs,
  outside the ledger and with the same `search_path` a first Apply would get,
  only the migrations carrying the marker. The marked SQL must be idempotent.
- **Inbound webhooks: `verify: "bearer"`.** A `webhooks[]` route can authenticate a
  provider that sends a STATIC token instead of signing the body (factura.com's
  autofacturación webhooks send `Authorization: Token <token>`): the receiver
  accepts the `Bearer` and `Token` schemes, compares against the `secret_ref`
  credential in constant time and never authenticates an empty secret. Weaker
  than `hmac-sha256` (it does not bind the body) — TLS only.
- **Public actions: static `select` fields and `show_message`.** A
  `public_routes[].actions[]` action may now collect a `select` field over a
  static `options` list next to free text (the page renders a dropdown and the
  host refuses a value outside the list), and the route entry may set
  `show_message: true` so the result page shows the handler's own message (the
  confirmation, or the reason of a business refusal) instead of the generic
  copy. Needed by self-service forms such as a ticket's autofactura (RFC,
  régimen, uso CFDI). Dynamic sources, refs and non-text types stay rejected.
- **Manifest v3 `models[].append_only` — append-only ledger primitive.** A
  model flagged `append_only: true` accepts creates and reads but refuses every
  UPDATE and DELETE with the stable code `append_only`: on the REST path
  (`dynamic.Config.AppendOnlyResolver`, HTTP 409 + `code: "append_only"`, typed
  `*dynamic.AppendOnlyError`) and on the wasm write tier
  (`Host.WithAppendOnly`, covering `data_mutate`, `data_batch` and the `inc`
  form). A payment book, stock or audit ledger can no longer be rewritten after
  the fact; a mistake is fixed with a reversing row. Declaring it together with
  a stage machine, or on an extension table, is a validation error.
  `modelbase.TableMetadata.AppendOnly` lets the host tell the UI to hide the
  edit/delete affordances. Declarative backfills and raw `db_exec` are not
  covered: they are migration/system paths, not row writes by users.
- **`data_query` `aggregate` — grouped sum/count/min/max/avg for wasm guests.**
  An optional `aggregate: {group_by, select}` block turns the org-scoped
  logical-table read into one row per group (`{rows, truncated}`), so a handler
  can ask for the overdue balance per customer without paging rows through the
  200-row clamp. Same tenant scope, soft-delete filter and `db:read` grant as
  the row form; identifiers are allowlisted and `fn` is a closed set. No new
  host import: existing guests and the import policy are untouched. See
  `docs/wasm-abi.md` § 15.8.

- **Manifest v3 `contributions.public_routes[].actions[]`.** A public route of
  kind `html` can expose declared one-click row actions of its model
  (`{action, label?, confirm?, style?}`) that the token holder runs without a
  login: `POST /p/<orgRef>/<addon>/<key>/<token>/actions/<action>`. Validation
  requires the action to target the route's model, declare `requires_state`
  and declare only free-text fields, no steps or modal. New `v3.PublicRouteAction`.
  Hosts run the addon handler as the organization's system actor.

- **Manifest v3 `compatibility.requires[].enables`.** An optional require
  lists the capabilities of the declaring addon that only work while the
  required addon is installed, e.g. `"enables":
  ["action:Device.connect_device"]` on an optional `connector_whatsapp`. Items
  are `action:<ModelKey>.<action_key>` (must name a `contributions.actions`
  entry of the same manifest by `target_model` and `key`); `nav:<key>` and
  `widget:<key>` are reserved and accepted. `enables` on a mandatory require is
  a validation error. Hosts read it through
  `(*v3.Manifest).OptionalRequirements() []v3.OptionalRequirement` and parse
  items with `v3.ParseEnableRef`. Both the embedded schema and the Go
  validator check it.

- **Manifest v3 `Column.visibility`.** A column declares where it renders,
  with the closed set the legacy `ColumnDef.visibility` already used: `all`
  (default), `table` (list table only), `modal` (create/edit form only) or
  `list` (API payloads only). It rides `FromV3` onto the legacy column, then
  onto the served `modelbase.ColumnDef.visibility` that the SDK's
  column-visibility helpers read. `DeriveFormFields` drops `table` and `list`
  columns. The value is still stored, read and written. Typical use: hide a
  minor-units mirror (`total_cents`) that sits next to its currency column.

### Fixed

- **A decimal literal in a generated column or rollup expression keeps its
  spelling in SQL.** `computeexpr.RenderSQL` re-emitted `100.0` as `100`, so a
  peso mirror of a cents column (`total_amount_cents / 100.0`) did integer
  division in Postgres and dropped the cents (990997 became 9909). Literals
  are now emitted as written. Columns created before this fix keep their old
  expression, and the owning addon must rebuild them.

- **Accept-Language reaches the metadata translator.** `i18n.FiberMiddleware`
  stored the language only in `c.Context()`, while the metadata handlers pass
  the `fiber.Ctx` itself to the service, so `LanguageFromContext` saw `""`:
  every request was translated (and cached) with no language. The tag is now
  stored in the request locals too, so both `c` and `c.Context()` carry it.
  `host.App.Mount` installs the middleware unconditionally (the tag is inert
  until a translator reads it).

- **A Tier-2 formula writing an integer column rounds its result.** The
  arithmetic evaluator works in float64, so `unit_price_cents = unit_price *
  100` over 19.99 gave 1998.9999999999998 and the create failed with a 400
  (`cannot unmarshal number … into int64`). Formula targets declared `int`,
  `integer`, `bigint` or `smallint` are now rounded half away from zero
  before the write, and later formulas see the rounded value. Numeric targets
  are unchanged.

- **Stage machine: a record without a stage can be given one.** A record whose
  stage is empty, or holds a value that is not one of the machine's stages (a
  value written before the machine existed), is placed, not moved: any
  declared stage takes it. Before, every such update was a 422, because a
  transition's `from` must be a declared stage, so the record could never
  get a stage.
- **Stage hooks: an empty `to` matches any stage**, like `*` and like an empty
  `from`. Hosts had to rewrite `""` to `"*"` to get "any stage".
- **Builtin validator `year.model`.** A dotted alias of `model_year`. Manifest
  validation only accepts `<ns>.<symbol>` custom slugs, so a manifest could
  not declare `model_year` (the hub preflight rejects it). Addons declare
  `validation: {"custom": "year.model"}`.

### Added

- **`unique` rules: partial UNIQUE index and duplicates report.** After
  Install/Upgrade the installer backs each `unique` rule with
  `uq_<table>_<hash>` — `CREATE UNIQUE INDEX CONCURRENTLY … (organization_id,
  <columns>) WHERE deleted_at IS NULL AND <columns set> AND <where>` — only
  when the table holds no duplicates. With duplicates the upgrade still
  succeeds, the rule stays enforced by the pre-write check and the groups are
  logged. An INVALID index left by an interrupted build is rebuilt; inside a
  transaction it is built under a SAVEPOINT. `GET
  /dynamic/:model/unique-violations` lists the organization's duplicate
  groups (values, count, ids) and each rule's enforcement (`index`/`app`);
  `POST /dynamic/:model/unique-violations/materialize` retries the index. A
  23505 raised by the index maps to the rule's field error.

- **Cross-record rule `unique`: composite uniqueness validated on write.** A
  v3 model declares `rules: [{kind: "unique", error_key, columns: ["branch_id",
  "code"], where: {active: true}, field?}]`. Create and Update (dynamic CRUD
  and wasm `data_mutate`/`data_batch`) reject a row when another live row of
  the same organization, matching `where`, holds the same values: 422 with
  `errors.<field>: [{code: "duplicate", params: {error_key, columns}}]`, so
  the form marks the field. No DDL index, so installing the rule never fails
  on a tenant that already holds duplicates; an edit that leaves `columns` and
  `where` untouched is not re-checked. On Postgres, concurrent writers of the
  same tuple are serialized with a transaction advisory lock.
- **i18n catalogs for model metadata.** `i18n.Catalog` is an in-memory
  `Translator` built from `lang → key → text`, with a fallback chain
  (`es-MX → es → <fallback langs>`, default `en`), simple `{name}`
  interpolation (map or name/value pairs) and concurrent `Add`/`Merge`.
  `i18n.Compose(translators...)` layers translators (first hit wins; a result
  equal to the key or empty is a miss). Models declare their own messages with
  `DefineTranslations() map[string]map[string]string`
  (`modelbase.HasTranslations`) or are registered with
  `host.WithTranslations(msgs)`; keys relative to the model (`table.title`,
  `modal.fields.name`) expand to `models.<key>.…`, and `RegisterModel` merges
  them into the app translator, wiring the metadata transformers on first
  use. `app.AddTranslations(msgs)` adds app-wide messages and
  `app.Translator()` exposes the effective translator
  (`AppConfig.Translator` → catalogs → humanizer). The catalog falls back to
  `I18nDefaultLanguage`, then `en`. `i18n.LoadCatalogFS(fsys, patterns...)`
  loads `.json`/`.yaml`/`.yml` files (language from the file name, or a
  multi-language document; nested objects flattened with dots).
  `AppConfig.I18nHumanizeMissing` (and `i18n.HumanizeMissing` /
  `i18n.Humanize`) turns untranslated keys into readable labels — Spanish
  from a dictionary of common field names ("Código postal"), English
  sentence case otherwise — so metadata never shows raw keys. See
  `docs/i18n-catalogs.md`.

- **`(*dynamic.StageMachine).Allows(from, to)`, `.MatchingHooks(from, to)` and
  `dynamic.StageValue(v)`.** The move rule, the hook match and the stage
  comparison the Update gate uses, exported so a host's own update path and
  its board serve the same answer instead of keeping copies.
- **Per-model access policies for the dynamic CRUD.** A model declares
  `DefineAccess() modelbase.AccessPolicy` (or is registered with
  `app.RegisterModel(key, f, host.WithAccess(p))`, or supplied by
  `dynamic.Config.AccessPolicyResolver`). A policy has one rule for each of
  list / get / create / update / delete, plus `Default`. A rule admits a
  request when it is `Public` (any authenticated user), when the user holds
  one of its `Roles` (case-insensitive, no super-role bypass), or when the
  user has one of its `Capabilities`. Presets: `AccessPublicReadStaffWrite`,
  `AccessStaffOnly`, `AccessReadOnly`. The policy only narrows: the
  `<model>.<verb>` capability check still runs. It covers list, get,
  aggregate, facets, export, options, search, create, import, update, row
  actions and delete. A denial returns 403
  `{code: "access_denied", model, action}` (`*dynamic.AccessDeniedError`).
  `host.AppConfig.RoleResolver func(fiber.Ctx) []string` adds platform roles
  that are not in the JWT (e.g. `store.admin`). It is lazy, runs once per
  request, and is carried by `modelbase.WithRoles` / `RolesProvider`;
  `dynamic.Config.ActorRolesResolver` is also consulted. `Service.Can`
  answers without side effects. Models without a policy behave as before.
  See `docs/access-policies.md`.

- **Singleton models (one row per organization).** A model marks itself by
  embedding `modelbase.SingletonModel`, or is registered with
  `host.AsSingleton()` / `modelbase.MarkSingleton`, or sets
  `TableMetadata.Singleton`. A second `POST /dynamic/:model` returns 409
  `{code: "singleton_exists", data: {id}}` instead of a 500.
  `GET /dynamic/:model/current` returns the org's row. If the row does not
  exist and the caller may create it, the row is created from
  `SingletonDefaults(ctx)`; otherwise the defaults are returned unsaved
  (`meta.persisted: false`). `PUT /dynamic/:model/current` upserts. Served
  metadata carries `singleton: true`, so UIs render a settings form.

- **Per-field validation from Go code.** `dynamic.NewValidationError()`
  with the exported, chainable `Add(field, code, params)`,
  `AddMessage(field, msg)` and `Err()`. `FieldError` gains an optional
  `message`. Models may implement `modelbase.Validatable`
  (`Validate() map[string]string`) or `modelbase.WriteValidator`
  (`ValidateWrite(ctx, op) error`); both run on the merged instance right
  before the write. Hooks may return `modelbase.FieldErrors`. All of these
  map to 422 `{errors: {field: [{code, message}]}}`.
  `dynamic.MetadataValidationSchema(meta)` (enabled with
  `host.AppConfig.ValidateModelMetadata`) enforces the `FieldDef` rules of
  Go models server-side: `Required`, select `Options`, `number`, and
  `Validation`, falling back to `ColumnDef.Validation`.
  `dynamic.ChainValidationSchemas` composes resolvers. New rule helpers:
  `modelbase.Range`, `MinValue`, `MaxValue`, `Pattern`, `WithPattern`,
  `WithCustom`.

- **Dynamic resolvers reachable from `host.AppConfig`.** New fields:
  `Scoper`, `ValidationSchemaResolver`, `CustomValidatorResolver`,
  `AccessPolicyResolver`, `ValidateModelMetadata`, and the escape hatch
  `ConfigureDynamic func(*dynamic.Config)`.

- **Durable idempotency store: `idempotency.NewGormStore`.** Table
  `metacore_idempotency_keys` (Postgres; SQLite for tests), shared by every
  replica, survives restarts, deletes expired keys every hour (`Cleanup`,
  `Close`). It implements the new optional `idempotency.Locker` interface
  (`Reserve` / `Release`), which the middleware detects by type assertion:
  the key is claimed with a unique "pending" row before the handler runs,
  so a concurrent duplicate never executes the handler. The duplicate waits
  up to `Config.InFlightWait` and replays the first response, or gets 409
  `idempotency_key_in_flight` with `Retry-After: 1` (immediately when the
  wait is zero). A failed, panicking or non-2xx first request releases the
  key; a dead replica's claim expires after `Config.LockTimeout` (1m). The
  store fails closed (503) when unreachable. `Store` is unchanged, and
  `InMemoryStore` keeps its behaviour. `host.AppConfig.IdempotencyDurable`
  selects the durable store.

- **New package `outbox`: durable background jobs for integrations.**
  `outbox.New(db, cfg)`, `Register(kind, handler)`, `Enqueue` /
  `EnqueueTx(tx, …)`. `EnqueueTx` commits the job atomically with the
  business rows. Options: `WithDedupeKey`, `WithDelay`, `WithRunAt`,
  `WithMaxAttempts`, `WithOrg`. `Start(ctx)` runs N workers. They claim
  with `FOR UPDATE SKIP LOCKED`, so replicas never run the same job, and
  hold a heartbeat-renewed lease. A token fences each claim, and stuck jobs
  are recovered when their lease expires. A failure retries with
  exponential backoff and jitter (`RetryAfter` overrides the delay). After
  `MaxAttempts`, or on a `Permanent` error, the job is dead-lettered. Also
  `Retry(id)`, `List(filter)`, `Get`, retention cleanup, graceful
  `Shutdown` (a job interrupted by shutdown gets its attempt back), metric
  `Hooks`, and an optional Fiber `Handler` (`GET /jobs`, `GET /jobs/:id`,
  `POST /jobs/:id/retry`, org-scoped). Table `metacore_outbox_jobs` is
  created by `outbox.Migrate` (idempotent, advisory-locked; `Schema`
  returns the DDL). `host.AppConfig.EnableOutbox` builds `app.Outbox`. See
  `docs/background-jobs.md`.

- **Builtin validator `model_year`.** `validation: {"custom": "model_year"}`
  accepts an integer year from 1900 through next calendar year and fails with
  `min` / `max` (kind=value) otherwise. The upper bound follows the clock, so
  a vehicle or equipment year is never capped by a stale static `max`.

- **`http:fetch` target `connector:<connector>.<credential>`.** Grants egress
  only to the exact host of that connector credential as configured by the
  invoking org (e.g. `connector:woocommerce.store_url`). A generic connector no
  longer has to hardcode a customer's host. The addon still needs
  `connector:read` on the connector. Scheme checks and the SSRF guard apply
  unchanged. `Validate` checks that the credential is declared.

### Fixed

- **A protected column that changes nothing no longer fails the save.** An
  edit form posts every field back, managed ones included, so re-sending the
  persisted value of a `protected` column (e.g. `status` of a work order,
  `state` of a return) made every edit fail with 422 `protected_field`. Now
  `validateWrite` drops the column from the input when the value would leave
  the row unchanged: on update, the persisted value (empty matches NULL); on
  create, an empty value or the declared default. Changing the value is still
  rejected with `protected_field`. `DeriveFormFields` also marks a
  `protected` column `readonly`, so the create form no longer offers an input
  that can never be saved.

- **The guest now sees the actor in hook and domain-event payloads.**
  The envelope of manifest CRUD hooks (`before_*` / `after_*`) now carries
  `actor_id` and `user_id` at its root. The value is the ctx actor
  (`WithActorID`), or else the request user. With no actor, or with the
  system principal, neither key is written. The dispatcher now writes the
  ctx actor into the top-level `actor_id` of a domain event (`event_emit`),
  replacing the value the emitter wrote. Before this, the actor rode only on
  the delivery ctx. A canonical event keeps the `actor_id` the host already
  built. This matches ops#1661. See `docs/wasm-abi.md` § 21.

- **`webhookin`: signatures in the real format of each provider, and an empty
  secret never authenticates.** `hmac-sha256` now accepts the digest as hex
  (`sha256=<hex>`) or as base64, and also reads `X-WC-Webhook-Signature`
  (WooCommerce) and `X-Shopify-Hmac-Sha256`. Before this, every real
  WooCommerce delivery got 401. A route whose org has an empty signing secret
  now fails with `ErrSecretNotConfigured`, joined with `ErrSignatureInvalid`
  so existing hosts answer 401. Before this, an HMAC keyed with `""` was
  accepted.

- **`data_mutate` binds nested JSON objects/arrays as `jsonb` text** instead
  of rejecting the whole write with `unsupported object arg` (channel_orders
  imports dead-lettered on their `payload`). The `$uuid` / `$ts` / `$bytes`
  markers keep their typed decoding.

- **`db_exec` accepts `INSERT … ON CONFLICT … DO NOTHING | DO UPDATE`.**
  The banned-keyword scan matched the bare word `DO`, so every idempotent
  upsert died as `invalid_sql: banned keyword: DO` (tire_warranty: 41 dead
  deliveries). Conflict actions are now exempt; the `DO $$…$$` statement and
  multi-statement payloads stay rejected.

- **Dead event deliveries now say why they died.** Every wasm host import
  error carries `message_key` (`wasm.host.error.<code>`) next to `code` and
  `message`. The dispatcher unwraps a raw host envelope that a guest pasted
  into its error message, appends the `message_key`, and a subscriber whose
  module never loaded dead-letters with "never became ready within …" plus
  the likely causes instead of a bare `addon "x" not loaded`.

- **`data_mutate` no longer fails a whole write because the guest echoed
  its own `organization_id`.** A `data.organization_id` equal to the
  invocation org is dropped with a `WARN host_stamped_ignored` log (as
  `data.id` on create already was, now also logged); a different org, a
  non-uuid or a call without a bound org is refused as `forbidden`
  (cross-tenant). The host keeps stamping the org from the invocation. Caja's
  AR-to-cash-desk queue died on this (addons#1735).

- **A record whose legacy value breaks a newer column rule can be edited
  again.** An edit form posts every field back, so once a column gained a
  declarative `validation` (regex / min / max / custom) — e.g. an RFC pattern
  over customers imported with `abc-010101` — renaming such a customer failed
  422 on the tax_id nobody touched (QA pitsline LIVE-19). On UPDATE,
  `dynamic.Service` now skips the ValidationRule for a value re-sent unchanged
  from the persisted row (numbers compared numerically). Changing the value,
  and every create, is validated as before; required / enum / ref / unique /
  protected are unaffected.

- **Events published while a wasm module is still loading are no longer
  lost.** After a restart the runtime reloads every addon module (1–2 min);
  deliveries in that window failed with `wasm: addon "x" not loaded`, spent
  their 3 attempts in ~1.5 s and dead-lettered — a sale made during the boot
  never got its invoice or CFDI (QA 7Leguas 0922 AUTO-F01). The runtime now
  returns `*wasm.AddonNotLoadedError` (same message) implementing the new
  `dispatch.NotReadyError`, and the dispatcher waits for such a subscriber
  without consuming attempts, up to `WithNotReadyWait` (default 5 min).
- **A guest waiting on a slow third party is no longer killed by its own
  budget.** `BackendSpec.TimeoutMs` (10 s default) was a plain context
  deadline, so the seconds a guest spent blocked in `http_fetch` /
  `http_request` counted against it: a PAC taking 12 s to stamp a CFDI killed
  fiscal_mexico after the stamp and before persisting it, leaving the document
  `pending` until a sweep recovered it (QA 7Leguas 0922 ROL-FIS-01). The budget
  now pauses during outbound HTTP (each call is still bounded by its 30 s client
  timeout) under an absolute ceiling of budget + 2 min.

### Added

- **Cross-record rules: `enforce: "always"` freezes a child row.** A
  `ref_state` rule was only checked on create and when its `ref` changed, so
  the lines of an ACCEPTED quote could still be edited or deleted and the
  quote total drifted away from the sales order it had become (QA pitsline
  LIVE-10). With `"enforce": "always"` the rule is also checked on every update
  (even one that keeps the ref) and on delete — in `dynamic.Service` and on the
  wasm `data_mutate` / `data_batch` path (`CrossRecordCompute`). Opt-in and
  `ref_state` only; the default behaviour is unchanged. Hosts need no change
  beyond bumping the kernel (ops already passes `CrossRuleDef` through).

- **Capability contracts (`provides_capabilities[]` + handler `type: "capability"`).**
  A consumer requires a provider-neutral contract (`messaging.whatsapp.send`)
  instead of naming a connector; the host dispatches to whichever installed
  addon provides it in the org. New package `capability` (well-known contracts,
  `Resolve` input mapping `record.`/`payload.`/`const:`, `MissingRequired`),
  v3 `ProvidedCapability`, `Handler.Capability/Input`, host projections
  `manifest.CapabilityProviderDef` and `ActionTrigger.Capability/Input` (also on
  `modelbase.ActionTrigger`), both JSON schemas and validation.
- **List search reaches through foreign keys (`TableMetadata.SearchRefs`).**
  A host lists FK columns (with `ColumnDef.Ref`) in `searchRefs`; `Service.List`
  (and the footer aggregate) resolve each ref to the referenced model's table
  and its own search columns, and the builder adds
  `<table>.<fk> IN (SELECT __rs.id FROM <ref_table> __rs WHERE <match>)` to the
  free-text OR-clause (new `query.RefSearch` / `Builder.WithRefSearch`, using the
  host `SearchClause`). An order is found by its customer's name, a work order by
  its vehicle's plate. Unset = today's behaviour; unresolvable refs are skipped.
  Refs QA-0922 UI-N12.

- **`runtime/wasm/importpolicy`: una sola fuente de los imports que un guest
  puede declarar.** `HostFunctions` (lo que este runtime registra en
  `metacore_host`), `WASIFunctions` (el plumbing del runtime de Go en wasip1),
  `Allowed`, `FunctionImports` y `Check` (lee la sección import del binario,
  sin wazero). El hub (scanner de publicación) y el CI de addons (preflight de
  PR) mantenían copias; el preflight ni siquiera revisaba imports, y
  fiscal_mexico@0.32.0 (`path_open` vía `time.LoadLocation`) pasó el CI y murió
  en el Release con `scan_failed`. `TestHostFunctionsMatchRegisteredModule`
  falla si la lista y el módulo registrado divergen.

### Changed

- **Deleted-ref rejection is now opt-in per column (`reject_deleted_ref`).**
  #383 made every create refuse a ref to a soft-deleted row, which would also
  break documents that legitimately point at history (a return line for a
  product deleted after the sale). Now only columns declaring
  `reject_deleted_ref: true` (manifest v3 Column → `ColumnDef.RejectDeletedRef`)
  get the check, on `Service.Create` and in `dynamic.CheckNoDeletedRefs`
  (wasm `WithCreateCheck`). Without the flag behaviour is the pre-#383 one.

### Fixed

- **No new records pointing at soft-deleted rows:** `Service.Create`'s ref
  check now ignores soft-deleted targets (`deleted_at` set), so a create that
  references a deleted product/customer is a 422 `not_found`. Updates keep
  accepting an existing link to a since-deleted row. For the wasm write tier,
  `wasm.Host.WithCreateCheck` runs an embedder check inside the data_mutate /
  data_batch create transaction before the INSERT, and
  `dynamic.CheckNoDeletedRefs` is the ready-made check (rejects with
  `invalid_reference` / `dynamic.ErrDeletedRef`). QA 7Leguas VEN-N08: a sale
  line for a deleted product went through, moved stock and opened a warranty.

### Fixed

- **Folio counters keyed by a canonical model name:** `dynamic.ModelSequences`
  gains `Model`, the identity `metacore_sequences` rows are keyed by. When the
  host resolver sets it, `POST /data` (`assignSequences`), wasm `sequence_next`
  (`NextSequence`) and wasm `data_mutate` (`StampSequences`) share one counter
  no matter which alias the caller used (model key vs table name). Before, a
  model reached as `SalesOrder` and as `sales_orders` owned two counters and
  handed out duplicate folios. Empty `Model` keeps the previous behaviour.

### Added

- **`wasm.Host.IsCompiled` / `CompiledKeys`:** process-wide readiness signal — has
  an addon's wasm module been compiled into this process since boot? Right
  after a restart the compile cache is empty and every wasm action 422s
  ("module not loaded") until each addon's `Load` catches up (the embedder
  loads them one at a time, several seconds apart); an embedder can now expose
  a real `/ready` instead of guessing a fixed sleep or racing `/health`, which
  answers 200 before any module is loaded. Read-only, no behavior change:
  scoped to the process-wide compile cache, not per-org instances (`modules`).
  Reached through the already-public `host.Host.WASM` field, no new wiring.

- **`data_query` operators + ordering (backward compatible):** a `where` value may be an object with `gt|gte|lt|lte|ne` (scalar) or `in` (1..200 scalars), and the request accepts `order_by`/`order_dir`. Lets a guest page a table with a stable cursor (`id > last ORDER BY id`) instead of re-reading the same 200 rows. Scalars stay equality; `organization_id`/`deleted_at` remain host-managed.
- **`desktop_clients[]` on Module Contract v3:** declare per-user desktop/mobile
  agents (Tauri/Electron) that authenticate as Ops users (`auth: ops_user`) and
  point at an https Hub/CDN `download_url`. Distinct from `edge_devices` (store
  hardware + pairing). Hub and Ops surface download CTAs from this block so new
  product agents do not require a landing hardcode. Projected onto the host
  `Manifest.DesktopClients`.

- **Cross-record rules: `on_missing_parent: "skip"`.** `ref_state` / `sum_lte`
  rules may opt in to being skipped (instead of rejected with `error_key`) when
  the referenced parent row does not exist yet, for flows that write children
  before the parent (POS tenders before the sales order). Default stays
  `reject` (fail closed). Closed enum in the v3 schema and both validators;
  the hub validator needs the kernel bump. Rule is unenforced until the parent
  exists; no re-evaluation on parent writes. See
  docs/rfcs/2026-09-20-cross-record-rules.md.

- **wasm ABI 1.11: `ctx_get` host import + capabilities `ctx:user` / `ctx:roles` /
  `ctx:org_config`.** A guest can now read who is acting (`user_id`,
  `user_email`, role keys) and the org's `currency_code` / `tax_rate` /
  `tax_included` / `locale` / `timezone` — the `env.user` / `env.company` of an
  Odoo module — instead of finding `approved_by` NULL, tax 0 and an empty
  currency because a guest cannot read `organizations`. Least privilege: one
  capability per slice, hard-enforced, closed allow-list (not the org row),
  provider port `Host.WithContextProvider`. The three kinds join the closed
  v3 capability enum (hub validator needs the kernel bump). See
  docs/wasm-abi.md § 20 and docs/rfcs/2026-09-20-wasm-execution-context.md.

- **wasm `data_mutate` / `data_batch` create now stamps declared sequences
  (folios)** when the embedder wires `Host.WithSequenceStamp(svc.StampSequences)`:
  same semantics as `POST /data` (explicit value wins), run inside the write
  transaction so a rolled-back or replayed create never burns a folio.
  Previously `create_work_order` / `create_sales_order` / a sale born from
  `deliver` came out without folio. `dynamic.Service.StampSequences` is the new
  public entry point.

- **Reglas declarativas entre registros (`models[].rules`, kinds `ref_state` y
  `sum_lte`):** validan contra la fila padre referenciada por FK dentro de la
  MISMA transacción del create/update (CRUD y wasm `data_mutate`/`data_batch`),
  con 422/`constraint_violation` + `error_key`. `sum_lte` bloquea el padre
  `FOR UPDATE`. Primitivo de manifest: el hub valida con el schema embebido, así
  que basta subir el kernel en hub y ops. Ver `docs/rfcs/2026-09-20-cross-record-rules.md`.

### Fixed

- **`ParseOpsFilterValue` capped the whole raw `f_<col>` value at 255 bytes
  before parsing, so an `IN`/`NOT_IN` list of 7+ UUIDs lost the tail of its
  last element and every element after it:** on a uuid column the sliced id
  failed the whole request (`invalid input syntax for type uuid`, 22P02 — the
  POS price-list lookup 500'd on every grid page of ≥7 products); on a text
  column the list just silently matched fewer rows. `MaxFilterValueLength` is
  now enforced per value — each scalar argument and each list element — and
  a new `MaxFilterListLength` (500) bounds the element count, dropping
  surplus elements whole rather than mid-value.

- **`v3.ActionField` (and its host projection `manifest.FieldDef`) had no
  `readonly` property:** the JSON schema's `ActionField` def sets
  `additionalProperties: false` and never declared `readonly`, so any addon
  using it on an `item_fields` column (a display-only computed value
  alongside `total`, e.g. a line-item subtotal) failed strict v3 validation
  outright — not silently dropped like the `DocumentDef` gap below, a hard
  parse error. Added `Readonly bool` to both the v3 and host `ActionField`
  structs, the schema, and `mapActionFields`' projection, mirroring `Total`.

- **`manifest.FromV3` dropped `DocumentDef.RequiresState`/`.Condition`:**
  `v3.DocumentDef` has accepted `requires_state` and `condition` since the
  print-lifecycle-gate feature shipped, and `manifest/v3/validate.go`
  correctly validates them — but `mapDocuments` (the v3 → host projection)
  never copied them onto the host `manifest.DocumentDef`, so any consumer
  reading the host `Manifest.Documents` slice (rather than re-parsing the
  raw manifest JSON) saw the gate silently vanish. Hosts that resolve
  documents by parsing the bundle's `manifest.json` directly were never
  affected; this only fixes the Go-struct projection path.

### Added

- **`EdgeDevice.capabilities`:** replaces `kind` as the discriminator an
  addon uses to describe what a paired device class can do. `kind` was a
  closed enum hardcoded in the kernel (`cash_recycler | card_terminal |
  scale | fiscal_printer | receipt_printer`) — every new hardware category
  needed a kernel release to add its `kind` to the enum before an addon
  could declare it. `capabilities` is an open `[]string` (`print`, `scan`,
  `weigh`, `pay_terminal`, `open_cash_drawer`, ...), the same
  free-list-of-strings primitive `Manifest.capabilities` /
  `NavItem.requires_capabilities` already use, so a new device class ships
  entirely from the addon side. `kind` is now optional legacy/UI metadata
  (drives the pairing wizard's copy/icon when it matches the old closed
  set) and is no longer validated against that set — any value, or none,
  is accepted. `capabilities` is required and must be non-empty.
  Backward-compatible for manifests already declaring `kind`: they now
  also need to add `capabilities` to pass v3 validation. Downstream: ops'
  edge gateway / pairing UI and the POS device picker should move from
  filtering by `kind` to filtering by `capabilities.includes(...)` (already
  the pattern the runtime `hello` frame uses); the SDK's device-resolver
  helpers need the same follow-up. Not done in this PR.

- **`dynamic.NewSystemCaller(orgID)`:** a system-caller `modelbase.AuthUser`
  principal for background workers, scheduled jobs and migrations that need
  to call `Service.Create/Update/Delete/Get/List/Aggregate` without an HTTP
  request to authorize against. It skips the permission gate entirely
  (`checkPerm` bypasses on the concrete unexported type, never on role or an
  exported interface, so it cannot be forged by a claim or a request field)
  while keeping every other behaviour unchanged — tenant scoping, field
  validation, hooks, guards, canonical events, sequences and relation sync
  all still run scoped to `orgID`, exactly as for a real user. See the
  `NewSystemCaller` doc comment for the security contract (never derive
  `orgID` from request input, never wire it into an `AuthUserExtractor` /
  `UserResolver`). Replaces the pattern of workers reaching past `dynamic`
  straight to `db.Table("addon_x.tabla")`, which skipped tenant scoping and
  the manifest-driven table resolution along with the (correctly skipped)
  permission gate.

- **`Connector.scopes`:** declares the OAuth scopes a connector needs
  (e.g. `calendar.readonly`, `mail.send`) as a typed `[]string` instead of
  free-text documentation inside a credential's `help`. Optional and
  backward-compatible — manifests without it validate unchanged. Consuming
  this field to pre-arm the authorize URL's `scope=` query param is a
  follow-up in the hub/connector-broker repo, not done here; existing
  manifests (e.g. calendar/mail addons) that documented the scope as free
  text still need to be migrated to use it.

- **`NavItem.locked_scope`:** when `true`, the item's `filter` is a
  server-enforced authorization view scope gated by `permission` (not a
  removable UI chip / cosmetic deep-link). Projected from v3 → host NavItem
  and documented in the manifest schema so hosts can stop stripping the field
  before schema.Parse.

- **`runtime/native`: canal de eventos sidecar → host (`POST /v1/events`).**
  El protocolo `metacore.native/v1` solo permitía host → sidecar
  (`/v1/operations`). Esta es la pata simétrica para que un sidecar (por
  ejemplo el futuro conector de WhatsApp) publique eventos entrantes sin un
  bridge HTTP ad hoc por addon.

  Reusa exactamente las mismas garantías de identidad que ya existían: un
  segundo socket `unix_http` por instalación (`EnvEventSocket` +
  `EnvEventTokenFile`, asignados por el supervisor igual que
  `EnvSocket`/`EnvTokenFile`), y el `Event` publicado **no** trae
  `organization_id`/`installation_id`/`addon_key` — el host los resuelve de
  qué socket/token autenticado recibió la llamada, nunca del payload.

  Incluye límite de payload (4 MiB, mismo tope que operations), validación
  de forma del evento (`type` namespaced, `trace_id` y `idempotency_key`
  obligatorios, `data` JSON válido), un código de error sancionado
  `backpressure` (siempre `retryable`, para que el host nunca tenga que
  tumbar el sidecar cuando no da abasto) y semántica de deduplicación
  (`accepted:true, duplicate:true` en un replay de la misma
  `idempotency_key`). Ver `docs/rfcs/002-native-service-runtime.md` § "Event
  plane: sidecar → host" para el contrato de wire completo.

- **`runtime/native.Artifact.DownloadURL`: fetch de artifact fuera de banda.**
  El bundle tar.gz tiene un tope de 64 MiB descomprimidos
  (`bundle.Read`), y un binario nativo real (p. ej. `connector_whatsapp`
  compilado con Bun: 107 MB) no entra ahí — el parser de bundle rechaza el
  bundle completo antes siquiera de leer el manifest. `Artifact` ahora acepta
  un campo opcional `download_url` (debe ser `https://`, validado en
  `Spec.Validate`): cuando está presente, el binario no viaja dentro del
  tar.gz firmado — el host lo descarga aparte y **verifica el SHA256 después
  de la descarga completa**, nunca confiando en la URL como límite de
  confianza. `VerifyArtifact` deja de exigir el payload embebido cuando hay
  `download_url` (el SBOM sigue siendo obligatorio dentro del bundle), y la
  nueva `VerifyDownloadedArtifact`/`FetchArtifact` (con un tope de 256 MiB
  para el fetch out-of-band) implementan esa verificación para que cada host
  la reutilice en vez de reinventarla. Este es un cambio de contrato
  aditivo — los artifacts embebidos existentes (sin `download_url`) siguen
  verificándose exactamente igual que antes.

### Fixed

- **`installer.New`: `ALLOW_UNSIGNED_BUNDLES` no longer silently defeated by
  the central trust-anchor auto-fetch.** `New()` always tried to fetch the
  hub's marketplace pubkey from `MARKETPLACE_URL` (defaulting to
  `hub.asteby.com`) when no key was pinned via env, even when the operator
  had explicitly set `ALLOW_UNSIGNED_BUNDLES=true`. A successful fetch
  populated `PublicKeys`, and `Installer.verifySignature`'s `AllowUnsigned`
  branch only fires when `PublicKeys` is empty — so any host reachable over
  the network got the escape hatch silently overridden, rejecting every
  unsigned dev/sideload bundle through `Install`/`Upgrade` regardless of the
  env var. Verified live against a real local `ops` instance: `POST
  /api/kernel/marketplace/install` always failed with `"installer: bundle
  signature rejected: security: bundle has no signature"` (see
  asteby-hq/addons PR #1409, `packages/connector_whatsapp/AUDIT.md` §12).
  `loadCentralPubKeyIfNeeded` now skips the fetch when
  `ALLOW_UNSIGNED_BUNDLES=true` and no key is pinned, restoring the
  documented matrix in `installer/central_trust.go`. An explicitly pinned
  `MARKETPLACE_PUBKEY`/`MARKETPLACE_PUBKEYS` still wins over
  `ALLOW_UNSIGNED_BUNDLES` — production hosts that configure real trust
  anchors are unaffected, and a bundle that legitimately fails signature
  verification against a pinned key is still rejected.

- **`db_exec`: pasar el pool a `InvokeInTx` ya no degrada en silencio a
  autocommit.** La elección entre "uso la transacción del caller" y "abro la
  mía" era un `nil`-check, así que un embebedor que pasaba su handle del *pool*
  en la posición del `tx` obtenía lo peor de los dos mundos: no-nil se leía como
  "hay una transacción en curso", se salteaba el `Begin`, y cada sentencia corría
  en autocommit. Sin rollback, sin error, y con `SET LOCAL search_path`
  degradado a no-op de paso (sólo liga dentro de un bloque de transacción).

  Pasar el pool era por lo tanto **estrictamente peor que pasar `nil`**, que al
  menos ganaba una transacción corta. ops hacía exactamente eso en su ruta de
  dispatch de eventos/schedules/webhooks (#270) y nada lo delató, porque el
  kernel no tenía forma de distinguir un pool de un tx.

  Ahora lo pregunta en vez de creerle al caller: `Statement.ConnPool` es el
  `*sql.Tx` (que satisface `gorm.TxCommitter`) sólo después de un `Begin`. Un
  handle que no está en transacción recibe una.

  El propio suite del kernel no distinguía tampoco: nueve tests pasaban el pool
  en la posición del `tx` y afirmaban "no se emite Begin", sin probar nada de la
  ruta transaccional real. Ahora usan una transacción de verdad
  (`newMockGormTx`).

### Changed

- **`docs/wasm-abi.md` § 10 decía lo que el kernel no hace.** Prometía que
  `db_exec` sin transacción devuelve `{code:"no_active_tx"}` — un código que el
  kernel **nunca emite**; la implementación cae a una transacción corta por
  llamada. Y § 10.6 especificaba un `SAVEPOINT` por llamada que **nunca se
  construyó**, del que deducía que el guest puede capturar un
  `constraint_violation` y seguir. Sobre la transacción del caller no puede: un
  error la deja en estado abortado (25P02) y toda sentencia posterior falla.

  § 10 ahora describe las dos garantías que existen de verdad —atómico con la
  acción, o atómico por llamada— y § 11 queda marcada como registro de diseño,
  no como especificación de lo embarcado.

### Added

- **`null` / `not_null` en el `where` de una agregación.** Un widget puede por
  fin contar las filas de una columna vacía —"productos sin categoría
  asignada"—, que era justo lo que no se podía expresar: `{"col": {"null":
  true}}`.

  Los operadores ya existían en el builder (`OpNull` / `OpNotNull`); lo que
  faltaba era exponerlos acá. Se usan **los mismos nombres**, no un vocabulario
  nuevo: dos sintaxis para lo mismo dentro del mismo motor es cómo se empieza a
  diferir.

  Semántica estrecha y deliberada: opera sobre **la columna**. Sobre una columna
  jsonb, `null` significa que LA COLUMNA es SQL NULL — que no es `'{}'`, ni
  `'null'::jsonb`, ni que la clave no exista dentro de la bolsa. Preguntar por un
  campo dentro de la bolsa tiene su propio operador (`OpJSONBEq`) y así debe
  seguir.

  El error de `{"col": null}` ahora **enseña la forma correcta** en vez de sólo
  rechazarla: es la sintaxis que escribe quien cree estar usando la forma obvia.

### Changed

- **`query.Aggregate` rechaza un `where` que no sabe aplicar, en vez de
  aplicarlo mal.** Un operador desconocido no se descartaba: `{"col":
  {"is_null": true}}` caía por el camino de igualdad y terminaba comparando la
  columna contra la cadena `"map[is_null:true]"` — cero filas, sin un solo
  aviso. El comentario de `applyWhereMap` afirmaba que los operadores no
  soportados "se descartan silenciosamente", y no era cierto.

  Peor: el ejecutor espejo del host hacía lo **contrario**. Donde este motor
  devolvía cero, aquél ignoraba la cláusula y contaba **todo**. El mismo widget,
  dos números distintos, ninguno verdadero, y los dos con cara de dato — y como
  una de las dos rutas alimenta el delta contra el período previo, la
  discrepancia se mostraba junta en la misma tarjeta.

  Un tablero existe para que alguien decida a partir de él: un número inventado
  que nadie puede distinguir de uno bueno es peor que una tarjeta en error,
  porque el error obliga a mirar y el número tranquiliza. Ahora `Aggregate`
  falla con el nombre de la columna y del operador en el mensaje.

  Se rechazan también tres formas que fallaban igual de calladas: `{"col":
  null}`, que *lee* como "donde la columna es NULL" pero se resolvía como
  igualdad contra cadena vacía; `{"col": {"gt": 1, "lt": 9}}`, que aplicaba uno
  solo de los dos operadores sin orden garantizado y perdía el otro; y una
  columna que no pasa la regla de identificador, que se saltaba dejando la
  consulta sin filtrar.

  Ningún widget declarado en el ecosistema usa hoy un operador fuera del
  conjunto soportado (barridos los 26 widgets de los manifests del monorepo de
  addons), así que el cambio no rompe nada existente: hace visible lo que
  hubiera fallado en silencio.

### Removed

- **`dispatch.ForgetOccurrences`.** Se va porque su único patrón de uso quedó
  inválido tras #322 y dejarla es una invitación a reintroducir el bug.

  La función borraba filas del ledger reconstruyendo
  `hash(evento, ocurrencia, subscripción)` a partir de una lista de ids. Pero
  **el ledger no guarda el id de la fila en ninguna columna** (sólo org,
  evento, addon_key, handler_type, export, status), así que la única manera de
  expresar *"olvidá las entregas de esta fila"* era pasarle row ids y confiar
  en que el hash se armara igual — exactamente la clave por fila que #322
  eliminó. Su propio test nombraba las variables `saleA`/`saleB`: el uso
  previsto siempre fue por row id.

  Tras #322 el discriminador es el `occurrence_id` de la publicación, que hoy
  sólo existe dentro del payload de `kernel_event_outbox`. Ningún host lo
  consulta, y de hecho la función no tenía **ningún** caller en todo el
  ecosistema. Lo que quedaba era API exportada que, alimentada con row ids,
  borraba cero filas y devolvía `nil` — indistinguible del éxito, el mismo
  fallo silencioso que #322 vino a arreglar.

  `ForgetDeliveries` (por addon + evento) sigue existiendo y es lo que los
  hosts usan de verdad; no depende del hash. **Si algún día hace falta un
  forget por fila, el camino honesto es agregar una columna `row_id` al
  ledger, no reconstruir hashes.**

### Fixed

### Fixed

- **`<Model>.updated` se entregaba UNA SOLA VEZ por fila, para siempre.** El
  `delivery_id` del ledger de dispatch se calculaba con
  `hash(nombre del evento, id de la FILA, subscripción)` — nada por ocurrencia.
  Como el insert usa `ON CONFLICT(delivery_id) DO NOTHING`, la **primera**
  actualización de una fila consumía la única entrega posible y **toda
  actualización posterior se descartaba en silencio** como si fuera una
  re-publicación. No había error, ni log, ni fila muerta: el handler
  simplemente no corría nunca más para esa fila.

  El daño medido en producción: una venta a crédito cuyo `PUT` a
  `credit_pending` quemaba la entrega jamás alcanzaba `on_sales_order_settled`
  al pasar a `delivered`, y la reserva de crédito quedaba colgada; y una
  factura con tres cobros parciales dejaba el `AccountStatement` congelado en
  el saldo posterior al **primer** cobro. Las ventas de contado se salvaban por
  casualidad, porque su primer update ya es el definitivo.

  `CanonicalEvent` gana ahora `occurrence_id`: un uuid por **publicación**,
  estampado en `publishCanonical`. Dos actualizaciones distintas son dos
  ocurrencias y por tanto dos entregas; una re-entrega de la misma publicación
  conserva su id y sigue colapsando a una sola, que es justo para lo que existe
  el `ON CONFLICT` — el relay del outbox re-publica los **bytes persistidos**,
  así que el id viaja intacto en el replay. Un evento canónico sin
  `occurrence_id` (fila de outbox sin publicar escrita por un kernel anterior,
  o un host que arma el envelope a mano) cae a una huella sha256 del payload
  serializado, que conserva las dos propiedades.

  El cambio en el wire es **aditivo** — los guests que deserializan con su
  propio struct ignoran la clave nueva — y **no requiere migración**: los
  `delivery_id` nuevos no colisionan con los viejos, así que la próxima
  actualización de cada fila vuelve a entregar por sí sola, sin backfill.

  **Ojo para hosts:** `dispatch.ForgetOccurrences` espera ids de **ocurrencia**,
  no ids de fila. Un caller que le pase ids de fila ya no borra nada.

- **`http_fetch` / `http_request` corrompían silenciosamente toda respuesta
  binaria.** El host entregaba el body al guest metiéndolo como *string* en un
  JSON, y `encoding/json` sustituye cada byte UTF-8 inválido por U+FFFD al
  serializar. Cualquier PDF, ZIP, imagen o XLSX llegaba al guest **corrupto**,
  con status 200 y sin error en ninguna parte: el peor tipo de fallo, porque
  los datos parecen correctos hasta que alguien abre el archivo, quizá años
  después. El caso que lo destapó fue la copia del CFDI que el SAT obliga a
  conservar cinco años — guardar el PDF corrupto es peor que no guardarlo,
  porque aparenta cumplimiento; por eso `fiscal_mexico` acabó persistiendo
  sólo el XML.

  Ahora el host mira el **contenido** del body (`utf8.Valid`, no el header
  `Content-Type`, que los upstreams etiquetan mal de forma rutinaria) y, si no
  es UTF-8 válido, lo manda en base64 estándar: el envelope suma
  `body_base64` (string) y `body_is_base64` (bool) y deja `body` **vacío**.
  El cambio es **aditivo**: para todo body UTF-8 el envelope es idéntico byte
  a byte al anterior — las dos claves nuevas ni siquiera aparecen en el wire —
  así que ningún guest existente cambia de comportamiento. Un guest antiguo
  que siga leyendo `body` en una respuesta binaria recibe cero bytes, que
  falla ruidosa e inmediatamente, en lugar de basura verosímil; los bytes que
  recibía antes en esa rama ya eran incorrectos. El body vacío sigue siendo
  UTF-8 válido y no cambia de vía (un 204 o un HEAD nunca parece binario).

  El helper `guest.HttpFetch` decodifica la vía nueva de forma transparente:
  `HttpResponse.Body` siempre trae los bytes del upstream tal cual, y el nuevo
  `HttpResponse.BodyIsBase64` informa qué transporte se usó. ABI 1.10,
  documentado en `docs/wasm-abi.md` § 3.1. Cierra #319.

### Added

- **`provides_options[]`: catálogos de opciones declarativos.** Un addon
  PUBLICA uno de sus modelos como catálogo reutilizable y cualquier otro
  addon lo consume nombrando su `key` en el `options_source` de una columna o
  de un campo de acción — sin código en el host y sin `options` hardcodeadas
  en el consumidor. Era la mitad que faltaba del contrato: la mitad
  consumidora ya existía, pero todos los providers eran funciones Go
  compiladas en el host, así que publicar un catálogo nuevo (formas de pago,
  almacenes, centros de costo, series fiscales) exigía un PR contra el host.
  La declaración lleva `key` / `model` / `value` / `label`, un `where`
  equality-only, un `order_by` y `extras[]` (columnas extra que viajan con
  cada opción bajo un objeto anidado `extras`, para que el consumidor actúe
  sobre el catálogo sin una segunda consulta a una tabla que no es suya). El
  poder expresivo está topado a propósito al del import `data_query` del
  propio guest: un addon no debe poder publicar un catálogo que no habría
  podido leer él mismo. La validación exige que `model` sea un modelo del
  manifest y que toda columna nombrada exista; las colisiones de `key` entre
  addons no son resolubles aquí (la validación sólo ve un manifest) y se
  desempatan en el host, regla documentada en `docs/spec/v3/README.md`.
  Proyección legacy `manifest.OptionCatalogDef`, que además resuelve el
  `model` a su tabla física.

- **`dynamic.Backfill`: batched recompute of the declarative compute
  engine.** Rows written straight into the tables — a raw/ETL import, a
  migration ledger — bypass the CRUD hooks `RegisterComputeHooks` wires, so
  their Tier-1 rollup and Tier-2 formula columns are left at their default
  (typically 0) forever. `dynamic.Backfill(ctx, db, reg, manifest,
  BackfillOptions{OrgID, ModelKey, Fields, BatchSize, DryRun})` walks one or
  every model, org-scoped, in keyset-paginated batches (default 500 rows),
  recomputing Tier-2 formulas before Tier-1 rollups (same ordering guarantee
  as the incremental hooks) and reusing the exact aggregate/formula logic
  `compute.go` already has — it does not duplicate it. A row is written only
  when its recomputed value actually differs from what is stored, so a
  fully-consistent org backfills to zero writes; `DryRun` reports what would
  change without writing. Returns one `BackfillModelReport{Model, Tier,
  RowsScanned, RowsUpdated, Duration, Errors}` per (model, tier) unit. See
  `dynamic/backfill.go` and `dynamic/backfill_test.go`.

### Fixed

- **WASM host: reinstantiate after a closed module.** A timed-out or cancelled
  Invoke closes the wazero instance but used to leave the dead `Module` in the
  per-installation cache. The next call (e.g. warehouse `dispatch` after a
  background event delivery timed out) failed instantly with
  `wasm: alloc(…): module closed with context deadline exceeded` until process
  restart. Closed instances are now dropped and rebuilt on the next Invoke.

- **`data_mutate` create: lift `data.id` onto the request `id`.** Guests that
  propose a deterministic uuid in `data` (sale → work order) used to get
  `invalid_request: column "id" is host-stamped`. The host still stamps the
  column; the guest may only propose the uuid.
- **Dispatcher treats `{success:false}` as a failed delivery.** A guest error
  envelope is retried and stored in `event_deliveries.last_error` instead of
  being marked delivered with an empty error. Intentional skips stay
  `{success:true, data.skipped}`.
- **`dispatch.ForgetDeliveries` / `ForgetOccurrences`.** Hosts can drop a
  wrongly-delivered ledger pair so the next PATCH of the same sale is not a
  no-op.

### Added

- **`contributions.public_routes[]` — public, token-addressed views of a
  record.** An addon can now declare login-less, org-scoped URLs the host
  serves at `GET /p/<orgRef>/<addon>/<key>/<token>[.pdf|.json]` (shareable
  quote, order tracking, customer statement, waiting-room screen). Each entry
  binds `{key, model, token_column, kind: document|json|html, document?,
  columns?, relations?, expires_column?, label?, enabled_when?}`. New
  `v3.PublicRoute` type; schema + struct-level dual validation (model owned or
  extended, text token column, document bound to the same model, allowlist
  never exposes the token, `enabled_when` parses); host projection
  `manifest.Manifest.PublicRoutes` via `FromV3` with a mirrored legacy
  validator. New `v3.ParseRecordExpr` / `RecordExpr.Eval` — a tiny record
  predicate grammar (`status in ('sent','accepted') && total > 0`) hosts
  evaluate per request.

- **`brand` — product identity HTTP contract.** Every metacore host exposes
  a stable public surface at `GET /api/brand` (JSON: spec, key, name, color,
  assets) plus `/api/brand/icon`, `/logo`, `/og`. This is PRODUCT identity
  (Link / Ops / Pitsline / Hub), not tenant white-label (`/api/platform/branding`).
  Handler is `net/http` so Fiber and chi mount the same bytes; SVG is served
  under a sandboxed CSP so consumers can `<img src>` it. Hub cards and
  OG/Google must use this URL instead of copying artwork.

- **Laravel-style field validator (`validate` package + write/action path).**
  Manifest `Column.validation` / `ActionField.validation` (`regex`, `min`,
  `max`, `custom`) are now *executed* before create/update and before action
  dispatch — not just author-checked. Failures collect into one
  `*ValidationError` (HTTP 422 `{ message: "validation.failed", errors: {
  field: [{code, params}] } }`). Codes stay locale-agnostic (`required`,
  `min`, `max`, `regex`, `email`, `uuid`, `url`, …); the SDK localizes them
  to the operator's language with the field label. `validate.ParseRuleString`
  also accepts Laravel pipes (`required|min:2|email`) and go-playground
  strings (`required,min=2`). Hosts register named checks via
  `validate.Register` / `Config.CustomValidatorResolver`. Line-items use
  dotted keys (`items.0.qty`). `DeriveTableColumns` / `DeriveFormFields`
  project the rule onto served metadata so the SDK pre-flights the same
  codes.   Additive: columns/actions without `validation` behave as before.

### Changed

- **`modelbase.FieldDef.Validation` is `*ValidationRule`, not a string.**
  JSON still accepts Laravel / go-playground strings (`"required,min=2"`) via
  `UnmarshalJSON`. Go literals that assigned a string must switch to
  `&ValidationRule{Min, Max, Regex, Custom}`. Wire format for served metadata
  is now the object the SDK already expected.

### Fixed

- **dynamic: `metacore_addon_migrations.version` widened to `varchar(100)`** —
  was `varchar(40)`, tight enough that a normal descriptive migration filename
  (`pos@017_sale_payment_organization_id_tenant_schema`, 49 chars) blew past
  it and aborted the whole addon upgrade with `SQLSTATE 22001` before running
  any SQL. `AutoMigrate` widens the column on existing installs, no manual
  step needed.

- **marketplace uninstall: optional `requires` are not blockers** — `extractRequires`
  skipped only `kernel`; POS's `caja` (`optional: true`) was snapshotted as a hard
  reverse-dep, so uninstalling Caja demanded removing POS. Optional peers are
  omitted, upgrades refresh the snapshot, and duplicate install rows are
  de-duplicated in the 409 dependents list.

- **bundle: retain `templates/*.html`** — `Read` hashed printable HTML (POS
  tickets, cash cuts, POs) into `EntryDigests` then dropped the bytes. Hosts
  that persist only typed fields (`manifest` + `backend` + `locales`) 500 on
  Plantillas. `Templates` now round-trips through Read/Write like `Locales`.

### Added

- **manifest v3: `NavItem.requires` + `requires_capabilities`** — screens declare
  their public data surface as `requires: [{model, actions}]` (Product + index →
  host projects `product.index`); flat `requires_capabilities` remains as an
  escape hatch / table-path aliases. FromV3 unions both into the host expand
  list. Schema + types + ProjectNavRequires; additive / `additionalProperties`-safe.

- **modelbase: `ActionDef.Trigger`** — la forma servida de la acción ahora conserva
  el `trigger` (incl. `type:connector` + `connector`/`export`) en el round-trip
  manifest→host, para que el dispatch cross-addon de connector llegue al registro de
  acciones del host. Completa el primitivo `handler.type=connector`.
- **manifest v3: action `handler.type: "connector"`** — una acción de un addon puede
  invocar el `export` de un connector de OTRO addon (`handler:{type:connector,
  connector,export}`) sin duplicar su cliente. El export corre en el addon dueño del
  connector, org-scoped, con el payload de los campos de la acción. Schema + from_v3 +
  validación (no cross-checkea el export contra los `backend.exports` del consumidor).
  El dispatch en el host es la slice siguiente.
- **manifest v3: dynamic connector credentials (`dynamic_select` + `options_source`,
  `form_layout`/`section`, `test_export`).** A connector credential (`Setting`)
  can now declare `type: "dynamic_select"` with an `options_source` naming a WASM
  export the host invokes at config time to fetch its options live (running with
  the org's connector context, so `connector_get` resolves the same connector —
  e.g. list factura.com's series from `/v4/series`). A `Connector` can group its
  credentials into `form_layout` sections/wizard steps (credentials bind via the
  new `Setting.section`, mirroring `Column.section`) and declare a `test_export`
  for a config-UI "test connection" health-check. The generic WASM invoker
  (`runtime/wasm` `Host.InvokeFor`) already dispatches any whitelisted export
  org-scoped with connectors bound, so NO runtime change is needed — this release
  is the manifest CONTRACT (v3 types + embedded JSON schema + host projection
  `ConnectorDef`/`CredentialDef`) that lets a host render the `dynamic_select`,
  know which export feeds it, and which export validates the connection. The host
  (ops) performs the invocation. Additive + `additionalProperties`-safe.
  `deriveBackend` collects a connector's `test_export` and each `dynamic_select`
  credential's `options_source` into `Backend.Exports` so the wasm runtime
  whitelists them at dispatch (v0.86.1).

- **licensing: instance-licensing primitive (`licensing.Service`, § docs/licensing.md).**
  A new embedder-agnostic package that moves the whole enforcement half of
  metacore's instance licensing to the base of the kernel, so every product —
  ops, the verticals, self-contained appliances — is licensed for free and
  identically. The hub (the marketplace trust anchor) mints Ed25519-signed
  instance license tokens carrying an entitlement set (presets ∪ addons, or
  `*`), a validity window, a grace period and an optional lease (max hours
  between check-ins); `licensing.Verify` checks them fully OFFLINE against the
  hub public key (same wire format as the hub's `internal/license`, ported
  faithfully from the ops consumer). `licensing.Service` loads/caches the
  entitlement snapshot, re-derives the posture (`valid → stale → grace →
  expired`, plus `missing`/`invalid`), and — when the instance is linked +
  online — auto-renews the token; the renew IS the mandatory check-in that
  keeps a leased license from going stale and makes remote revocation
  effective. Persistence is an embedder-supplied `LicenseStore` interface
  (`MemoryStore` + a JSON `FileStore` included; ops keeps its GORM singleton);
  config is a plain `Config` struct with a `NewConfigFromEnv()` helper reading
  the same env vars ops already uses, for a frictionless migration. Pure
  decision helpers (`State.WritesBlocked`, `State.InstallBlocked`,
  `State.Operable`, `State.Entitles`) let hosts wire the gate into their
  request pipeline. `dynamic/` and `runtime/` are untouched. The license
  authorizes the instance to EXIST; it never limits what you may install
  beyond the entitlements the hub granted.
- **runtime/wasm: declarative guards on the wasm write path
  (`Host.WithMutationGuard`, ABI v1.8, § 14.9).** `data_mutate` and
  `data_batch` bypass `dynamic.Service`, so declared `Column.constraints`
  guards (e.g. `stock.quantity >= 0`) did not apply to wasm-driven writes. The
  host now accepts an embedder-injected guard that runs INSIDE the open
  transaction after each applied create/update, against the post-mutation
  `RETURNING *` row keyed by the LOGICAL table; a non-nil error rolls the
  mutation — for `data_batch`, the entire batch — back and surfaces as a
  `constraint_violation` envelope with no canonical events published. Deletes
  are exempt (no resulting row state). New exported
  `dynamic.EvalRowConstraints(mc, row)` lets embedders reuse the exact
  Service-path guard evaluator.
- **manifest: declarative action wizards (`Action.steps`).** A v3 action may
  declare `steps: [{title, description?, fields[]}]` instead of a flat
  `fields[]`: the SDK renders a multi-step wizard (one page per step, per-step
  validation) and submits the union of all steps' values on finish — the
  middle ground between the flat action modal and a fully federated component
  (SDK support shipped in metacore-sdk#556, which reads `steps` off the served
  action metadata as-is). Steps and fields are mutually exclusive; every step
  needs a title and at least one field (dual validation). New `ActionStep` (v3),
  `ActionStepDef` (`manifest` + `modelbase`, JSON key `steps`) so the
  host→SDK round-trip preserves the wizard; step fields ride the same
  `mapActionFields` projection as the flat form (line-items, cascades, uploads
  all work per step).

- **manifest+dynamic: Tier-3 wasm-backed formulas (`Formula.tier: 3`).** A v3
  formula may now declare `{target, tier: 3, handler: "wasm:<export>"}` instead
  of an arithmetic `expr`: on every create/update the kernel invokes the addon's
  wasm export with the merged row (existing ⊕ incoming) as payload and writes
  the returned value into `target`, before the DB write — the primitive for
  computations an arithmetic expression cannot express (price-list resolution,
  tiered margins, rounding policies). The invocation backend is host-wired via
  the new `dynamic.HookRegistry.SetFormulaInvoker` (`FormulaInvoker`); with no
  invoker configured Tier-3 formulas are skipped, never a hard failure, and an
  invoker error aborts the write. A Tier-3 result is visible to subsequent
  Tier-2 formulas in declared order. Dual validation: tier ∈ {2,3}, Tier-3
  requires a `wasm:`-prefixed handler and an empty expr, Tier-2 keeps the strict
  arithmetic allowlist.

- **manifest+dynamic+wasm: declarative folio sequences (`Model.sequences`).** A
  v3 model may declare `sequences: [{key, scope, format}]` — atomic counters the
  kernel maintains per org (default) or per branch, formatted through a template
  (`"A-{seq:06}"` → `"A-000042"`). A column binds to one via `sequence: <key>`
  and the dynamic engine stamps the next value automatically on create when the
  caller left it empty (an explicit value wins, so ETL imports keep historical
  folios and do not consume the counter). Counters live in the kernel-owned
  `metacore_sequences` table (lazily auto-migrated); the increment is a single
  `INSERT … ON CONFLICT … DO UPDATE … RETURNING`, race-free without explicit
  locks. New `SequenceResolver` on `dynamic.Config` (host-wired, mirrors
  `ConstraintResolver`), `Service.NextSequence` as the public entry point, and a
  new wasm host import `sequence_next` (ABI v1.7, `Host.WithSequenceNext`,
  docs/wasm-abi.md § 17) so action handlers can mint folios outside a plain
  create. Dual validation (v3 lenient + strict): unique keys, `org|branch`
  scope, exactly one `{seq}`/`{seq:0N}` placeholder, and column bindings must
  reference a declared key.

- **manifest+dynamic: declarative column guards (`Column.constraints`) +
  `Model.locking`.** A v3 column may declare `constraints: [{expr, error_key}]`
  — boolean guard predicates (`quantity >= 0`, `price >= cost`) the kernel
  evaluates INSIDE the create/update transaction before writing; a false
  predicate aborts with HTTP 422 carrying the `error_key` (typed
  `*ConstraintError` / `ErrConstraintViolation`). Each side of the comparison
  reuses the exact Tier-2 arithmetic allowlist (`computeexpr`), with a thin
  comparison layer added in `dynamic` — so a guard can never inject SQL. A model
  may declare `locking: "row"`: `Service.Update` then wraps the whole update in a
  transaction and loads the target row with `SELECT … FOR UPDATE` before
  evaluating, making an increment-then-check guard (stock-never-negative under
  concurrent decrements) race-free. New `ConstraintResolver` on `dynamic.Config`
  (host-wired, mirrors `StageMachineResolver`). Fields on `manifest/v3.Column`
  (`Constraint`) + `manifest/v3.Model` (`locking`), projected to
  `manifest.ColumnDef`/`ModelDefinition`, with dual validation (v3 lenient +
  strict, both checking the `<arith> <op> <arith>` grammar) and JSON-schema
  coverage.

- **manifest+dynamic: declarative action idempotency (`Action.idempotency`).** A
  v3 action may declare `idempotency: {key_field}`; the client supplies a stable
  unique value in that payload field and the kernel keys a stored response by
  `(org, model, action, key)` in the new kernel-owned `metacore_action_idempotency`
  table (lazily auto-migrated, same pattern as `metacore_addon_migrations`). A
  repeat invocation replays the first stored response WITHOUT re-dispatching the
  handler (meta `idempotent_replay: true`), so a payment capture or fiscal stamp
  survives a client retry without double-execution. Only SUCCESSFUL results are
  cached — a declined/failed action stays retryable. The guarantee is
  persisted-replay dedup, not a distributed lock (documented). New field on
  `manifest/v3.Action` + `manifest.ActionDef` with dual validation (v3 lenient +
  strict) and JSON-schema coverage; wired into `dynamic.Service.ExecAction`.

- **wasm: `data_batch` host import (ABI v1.7).** The atomic multi-row sibling of
  `data_mutate`: a list of create/update/delete mutations across one or more
  models, executed under ONE org-scoped transaction, each followed (post-commit)
  by its own `*dynamic.CanonicalEvent`. It is the primitive that lets a wasm
  handler perform "sale decrements stock + writes the ledger + updates the
  weighted cost" atomically — either every row lands or none does. Gated by
  `db:write <logical table>` for every table the batch touches; tenant scope
  comes from the invocation context, never from the guest. Limits: 64 KiB
  request (the frozen ABI ceiling — many small rows, not a few huge ones), 100
  mutations, 10 s deadline, 8 MiB response. A per-row failure rolls back the
  whole batch and publishes no events; the error names the offending
  `mutations[i]` index. The per-row engine (`applyMutation`) is now shared with
  `data_mutate`. Implementation `runtime/wasm/databatch.go`; contract
  documented in `docs/wasm-abi.md § 16`.
- **manifest: printable documents (`contributions.documents[]`).** A new v3
  contribution binds a bundle-relative HTML template to one of the addon's
  models so the host can render a per-record PDF (delivery notes, POS tickets,
  invoices). Each `DocumentDef` carries `{key, model, template, paper, filename?}`
  where `paper` is `A4|letter|ticket80` and `template` is a `.html` path packaged
  in the addon bundle. The template body uses `{{record.<col>}}`,
  `{{org.branding.<field>}}`, `{{line_items}}` and `{{now}}` tokens the host
  substitutes at render time. Dual validation (v3 lenient + strict/install
  surface): keys unique within the addon, `model` must exist among the addon's
  own models or the models it extends, `paper` in the enum, non-empty `.html`
  template. `FromV3` projects the entries onto `manifest.Manifest.Documents`
  (`[]DocumentDef`) so the host render engine reads them off the installed
  manifest. JSON schema updated (`$defs/DocumentDef`).

---

## [0.63.0] - 2026-07-01

### Added

- **dynamic: column facets endpoint (`GET /:model/facets`).** A new read path
  returns the distinct values of a column together with their row counts,
  org/branch scoped, so a text-column filter can offer the values that actually
  exist in the table (e.g. the real `repo` / `assignee` values in the
  `github_issues` addon) instead of only a free-text "contains…" match. New
  `Service.Facets(ctx, user, FacetsQuery) ([]FacetBucket, error)` runs
  `SELECT <col> AS value, COUNT(*) AS count FROM <table> WHERE <org scope> AND
  <col> IS NOT NULL [AND <col> <> ''] [AND <col> ILIKE <q>] GROUP BY <col>
  ORDER BY count DESC, value ASC LIMIT <n>`. `FacetsQuery{Model,Field,Q,Limit}`
  and `FacetBucket{Value,Label,Count}` (json `value`/`label`/`count`). The
  column must exist on the model and pass `safeColumn` (`ErrOptionsFieldNotFound`
  / `ErrInvalidInput` otherwise, mapped to 404/400 like options); the empty-string
  guard is applied only for text columns; the `q` filter reuses the configured
  `SearchMatchClause` (unaccent/ILIKE on Postgres) with the same `%`/`_` escaping
  as `Service.Options`; `Limit` defaults to `DefaultOptionsLimit` (50) and clamps
  to `MaxOptionsLimit` (200). Tenant scoping fires only when the model carries an
  `organization_id` column (`hasOrgColumn`). The handler emits the standard
  `{success, data:[…], meta:{count,field}}` envelope. Additive — hosts that do
  not mount the route are unaffected.

## [0.62.0] - 2026-06-26

### Added

- **manifest/v3: stage machine on models (`stage_field`, `stages[]`,
  `transitions[]`, `on_transition[]`).** A model can now declare a Bitrix-style
  pipeline: `stage_field` names the lifecycle column, `stages[]` enumerates its
  ordered stages (`{key,label,color,order,is_final}`), `transitions[]`
  whitelists the allowed `{from,to}` moves, and `on_transition[]` declares hooks
  (`{from,to,do,required}`, `*` = wildcard) the kernel fires on a valid move.
  New v3 types `Stage`, `Transition`, `TransitionHook` on `v3.Model`; mirrored
  on the host `manifest.ModelDefinition` as `StageDef`/`TransitionDef`/
  `TransitionHookDef` and projected by `FromV3`. Both the embedded
  `manifest/v3/schema/manifest-v3.schema.json` and the published
  `docs/spec/v3/manifest-v3.schema.json` gained the `Stage`/`Transition`/
  `TransitionHook` definitions so the hub's strict publish-gate accepts the
  block. Additive — a model without `stages` keeps the legacy unrestricted
  behaviour.

- **manifest/v3: kanban view-type on nav (`view_type`, `group_by`).** A
  `NavItem` can declare `view_type: "kanban"` + `group_by` so the SDK renders a
  board grouped by a column (default stays `table`). The same model can have a
  table nav and a kanban nav. Mapped through `FromV3` onto `manifest.NavItem`
  for the host to project into served `TableMetadata`.

- **dynamic: stage-transition enforcement + hooks in `Service.Update`.** When a
  host wires the new `Config.StageMachineResolver`, an `Update` that changes a
  model's `stage_field` is validated against the declared `transitions[]` BEFORE
  any write — a non-whitelisted move is rejected with the new
  `ErrInvalidTransition` (HTTP 422 `invalid_transition`). After a valid move is
  persisted and before the canonical event, the matching `on_transition` hooks
  fire: each hook's `do` (`wasm:<export>` | `webhook:<key>` | `compiled:<fn>`)
  is split on its prefix and routed through the existing `ActionDispatchers`
  with a `{before, after, actor, org}` payload. A failing hook is logged and
  skipped unless `required: true`, in which case the save + hooks (run together
  in a transaction) roll back. `stages` empty = no restriction (full
  back-compat).

- **dynamic: `status` display derived from `stages[]`.** `DeriveTableColumns`
  now sets the `stage_field` column's `CellStyle` to `status` and materialises
  its options (`value/label/color`, ordered by `Stage.Order`) straight from
  `stages[]`, so a board / status badge renders without a separate `options`
  declaration. An explicit column `display`/`options` still wins.

- **Validation (dual surface):** `v3.Validate` (lenient) and the strict
  `manifest.Validate` both enforce the stage-machine cross-field rules
  (`stage_field` names a real column; unique stage keys; transitions/hooks
  reference declared stages or `*`; `do` carries a known `wasm|webhook|compiled`
  prefix) and the kanban rule (`view_type:kanban ⇒ group_by`), so a manifest
  fails identically on both the publish and install paths.

- **manifest/v3: addon-level pipeline-runtime primitives (`connectors[]`,
  `schedules[]`, `webhooks[]`).** An addon can now declare, alongside its models:
  `connectors[]` (`{key,label,auth,credentials[]}`) — third-party credential
  providers the host stores per org (encrypted); `schedules[]` (`{key,every,do}`)
  — declarative cron jobs; and `webhooks[]`
  (`{key,path,verify,secret_ref,do}`) — inbound webhook routes. New v3 types
  `Connector`/`Schedule`/`InboundWebhook` (credentials reuse `Setting`, which
  gained an optional `validation` field) projected by `FromV3` onto host
  `ConnectorDef`/`ScheduleDef`/`InboundWebhookDef` (a `secret`-typed credential
  maps to `Secret:true`). Both JSON schemas gained the `Connector`/`Schedule`/
  `InboundWebhook` definitions. Dual validation (`v3.Validate` + strict
  `manifest.Validate`) enforces: unique connector keys; a schedule's `every`
  parses as a positive Go duration and its `do` carries a known dispatch prefix;
  a webhook's `do` carries a known prefix and, when it declares a `verify`, its
  `secret_ref` resolves (`<connector>.<credential>`) to a declared connector
  credential. Additive — an addon with none of these blocks is unaffected.

- **connectors/ (new): credential-resolution runtime.** `connectors.Store` is a
  host-implemented per-org credential backend (ops owns the encryption);
  `connectors.Resolver` resolves a connector key → credential map (`Get`) and a
  `secret_ref` → a single value (`Secret`). A nil Resolver/Store is the
  feature-off state (every lookup returns `ErrNoStore`).

- **runtime/schedule/ (new): declarative cron scheduler.** `schedule.Scheduler`
  runs one ticker per `(orgID, scheduleKey)` and fires the schedule's `do`
  through a prefix-keyed `Dispatcher` set (the same `wasm|webhook|compiled`
  mechanism as the stage-machine hooks), with a `{org, schedule}` payload. API:
  `New`, `Register`, `Unregister`, `Start`, `Stop`. Idempotent on boot
  (re-registering a key replaces its ticker, never duplicates). Time is injected
  via the `Clock` interface (`SystemClock` in prod) so fires are testable
  without sleeping.

- **runtime/webhookin/ (new): inbound-webhook receiver.** `webhookin.Receiver`
  registers the routes from `webhooks[]` and exposes
  `Dispatch(ctx, orgID, path, headers, body)` for the host's HTTP layer to call.
  It verifies the signature (`hmac-sha256`: HMAC of the raw body with the secret
  resolved from `secret_ref` via a `SecretResolver` — `connectors.Resolver`
  satisfies it; accepts a `sha256=`-prefixed or bare-hex signature in
  `X-Hub-Signature-256` / `X-Signature-256` / `X-Signature`) and routes the body
  to `do`. Returns typed errors (`ErrRouteNotFound`, `ErrSignatureInvalid`,
  `ErrSignatureMissing`, `ErrUnsupportedVerify`, …) for the host to map to HTTP
  status. An empty `verify` skips verification.

- **runtime/wasm: `connector_get` host import + `connector:read` capability.**
  Guests resolve one of their declared connector's credentials for the
  invocation's org via `connector_get(keyPtr,keyLen) -> i64` (JSON object
  envelope), gated by the new `connector:read <key>` capability
  (`security.Capabilities.CanReadConnector`) and wired through
  `Host.WithConnectors(*connectors.Resolver)`. Unconfigured resolver →
  `connector_unavailable` envelope (feature-off).

- **runtime/wasm: `http_request` host import (headers).** New
  `http_request(urlPtr,urlLen, methodPtr,methodLen, headersPtr,headersLen,
  bodyPtr,bodyLen) -> i64` sends outbound HTTP with caller-supplied request
  headers (JSON object, e.g. `{"Authorization":"token …"}`), enabling
  authenticated third-party calls. Same `http:fetch` capability, SSRF guard, 30s
  timeout and 8 MiB response cap as `http_fetch`, which is **unchanged** (it now
  delegates to the shared path with empty headers) — existing guests keep
  working. ABI bumped to 1.6 (purely additive).

## [0.59.0] - 2026-06-13

### Added

- **manifest/v3: `contributions.dashboard[]` — declarative + federated dashboard
  widgets.** Addons can now contribute tiles to the host's modular dashboard
  without per-app code. New types `DashboardWidget`, `WidgetQuery` and
  `WidgetCompare` on `v3.Contributions.Dashboard`. Two flavours coexist in one
  grid: DECLARATIVE kinds (`stat|bar|line|area|pie|donut|list|progress`) carry a
  `query` the host aggregates; the FEDERATED `custom` kind references a frontend
  `expose`. `v3.Validate` enforces the §1 cross-field rules (key/title/kind
  required; kind enum; `kind!=custom ⇒ query+query.model`; `aggregate!=count ⇒
  field`; `bar/pie/donut/list ⇒ group_by`; `line/area ⇒ date_field+interval`;
  `custom ⇒ expose+frontend`; size/format enums; unique keys; compare needs
  date_field+range). The JSON schema (both the embedded
  `manifest/v3/schema/manifest-v3.schema.json` and the published
  `docs/spec/v3/manifest-v3.schema.json`) gained the matching `dashboard`
  definitions so the hub's strict jsonschema publish-gate accepts the block.
  Dashboard is pure host/SDK UI metadata — `FromV3` does not project it into the
  legacy `manifest.Manifest`, so the legacy strict validator is unaffected.

- **query: host-side aggregation engine for the dashboard.** New
  `query.Aggregate(ctx, db, AggregateSpec) (AggregateResult, error)`, always
  org-scoped (`organization_id = ?`) and soft-delete aware
  (`deleted_at IS NULL`). Supports `count` (`COUNT(*)`) and `sum/avg/min/max`
  over a field; scalar, `group_by` (ordered by value, clamped to 1..24) and
  `date_field`+`interval` time series (`date_trunc`, dialect-aware, empty
  buckets back-filled to 0 inside the resolved `TimeRange`). The `where` map
  reuses the list builder's filter operators (`eq/neq/gt/gte/lt/lte/contains`).
  An optional `LabelResolver` turns foreign-key bucket keys into readable
  labels. Exported helpers: `AggregateBucket`, `AggregateResult`, `TimeRange`
  (+ range tokens), `Interval`, `PreviousRange` (for `compare`). No CGO — the
  engine lives in `query`, not `runtime/wasm`.

## [0.58.4] - 2026-06-12

### Fixed

- **query: delegated lists still came back in heap order.** v0.58.2 added a
  newest-first default sort, but it only fired when `created_at` was in the
  column whitelist — and the whitelist is built from the manifest, which never
  declares the framework columns `CreateDynamicTable` stamps. So `created_at`
  was absent, `defaultSort` found no timestamp, and lists (e.g. sales orders)
  rendered unsorted. `buildAllowed` now always whitelists `id`/`created_at`/
  `updated_at` — the default sort fires and users can sort by them too.

## [0.58.3] - 2026-06-12

### Fixed

- **dispatch + runtime/wasm: subscription side effects lost their actor.**
  The dispatcher detaches deliveries onto a background context (correct — the
  source request may die first), but that dropped the originating event's
  identity: every canonical event a wasm handler emitted via `data_mutate`
  surfaced as an anonymous actor in the audit trail. The dispatcher now
  re-attaches the event's `actor_id` + `correlation_id` to the delivery
  context (`dynamic.WithActorID`, new), and `data_mutate` stamps
  `CanonicalEvent.ActorID` from it.

## [0.58.2] - 2026-06-12

### Fixed

- **query: delegated lists rendered in heap order.** `applySort` was a no-op
  when `SortBy` was empty or unknown, trusting "the caller's default ordering"
  — which no caller applied. Lists served through `dynamic.Service.List`
  (every delegated addon model) now default to newest-first on the first
  timestamp column the model has (`created_at` → `occurred_at` →
  `updated_at`); models with none stay unordered as before.

## [0.58.1] - 2026-06-12

### Fixed

- **runtime/wasm: WASI reactors never initialized.** Guest modules built with
  `GOOS=wasip1 -buildmode=c-shared` export `_initialize` (reactor model), but
  module instantiation used wazero's default start list (`_start` only) — the
  Go runtime init never ran and the first `alloc` host call crashed with
  "out of bounds memory access". `WithStartFunctions("_initialize", "_start")`
  now invokes whichever entry point the module exports.

## [Unreleased]

### Fixed

- **dataload: correcciones de la revisión de la integración con ops.**
  (1) Una fila aprobada (o rechazada) y sin aplicar pasa a `superseded` cuando
  una corrida posterior ya cargó esa identidad sin revisión; `ApplyApproved` ya
  no regresa el destino a la versión de un archivo anterior. Además cada entrada
  guarda `BaseHash` (la huella del destino al planificar, `RowPlan.TargetHash`)
  y `ApplyApproved` no escribe si el destino cambió después: la entrada pasa a
  `superseded` y se cuenta en `Progress.Superseded`. Una decisión solo se
  conserva entre corridas si la fila y el destino siguen iguales.
  (2) `ApplyApproved` encola los medios ANTES de marcar `applied`; si encolar
  falla, las filas vuelven a `approved` y el siguiente intento solo encola.
  (3) `ApplyApproved` guarda la corrida `apply_reviewed` al empezar (con
  arrendamiento y latidos si el ledger es `LeaseLedger`); `ClaimStale` también
  toma estas corridas y `Recover` las cierra como fallidas
  (`dataload.recover.review_run`) sin llamar al resolver.
  (4) Medios: el conjunto vigente de cada campo (`MediaSetStore`,
  `MediaQueue.Sets`, `MediaQueue.Sync`) manda sobre el historial de la cola:
  una URL quitada deja de ligarse y un cambio de orden se respeta. Sync vuelve a
  ligar si el conjunto cambió, si el registro se reescribió (p. ej. `Force` tras
  borrar en el destino) o si nunca se ligó; `MediaSink.Attach` puede devolver
  `ErrAttachDeferred` (dueño aún no listo) y un fallo de `Attach` regresa el
  trabajo a la cola sin tocar la red. Sin `Sets`, comportamiento anterior.
  (5) Un original dañado se repara: con la extensión opcional `RepairingStore`
  (`RepairHashed`) el almacén restaura el objeto con los bytes recién bajados
  del mismo sha256.
  (6) `Recover` distingue errores definitivos (`ErrNotResumable`,
  `NotResumable(err)`) de transitorios: ante uno transitorio suelta el
  arrendamiento sin pasar a terminal (`RecoverReport.Deferred`,
  `dataload.recover.deferred`).
  (7) Identidad repetida: por omisión (`Profile.Duplicates`/`Overrides.Duplicates`
  = `review`) ninguna fila se carga sola; la primera va a revisión con el motivo
  `duplicate_key` y las demás quedan `duplicate` (`dataload.row.duplicate_held`).
  `duplicates: "first"` conserva el comportamiento anterior.
  (8) importer: `ParseCSV` ya no reserva un mapa del tamaño del encabezado por
  fila (un CSV de 1.5 MB pedía ~600 MB); nuevos `ParseCSVLimited`,
  `ParseJSONLimited` y `EachCSV` con `ParseLimits` (filas, columnas contando el
  encabezado, bytes por celda) revisados mientras se lee.

### Added

- **feat(runtime/wasm): `metacore_host.data_query` — org-scoped logical-table
  read, the read sibling of `data_mutate` (ABI v1.5, § 15 of
  docs/wasm-abi.md).** The guest sends `{table, where?, limit?}` and gets
  `{success, data: {rows}, meta}` back: ONE equality-filtered SELECT against
  a LOGICAL table resolved through the SAME `Host.WithTableResolver` hook
  `data_mutate` writes through — NOT the addon-schema search_path `db_query`
  scopes to, whose shadow schemas exist but hold no live rows in embedding
  hosts like ops (a guest reading bare `stock` via db_query would see an
  empty table; data_query keeps the addon portable without hardcoding
  `public.*`). The host injects `organization_id = ?` (from the invocation
  context, never the guest) as the first predicate of every query, and
  appends `deleted_at IS NULL` when the table is soft-deletable — detected
  via a zero-row probe (`SELECT * FROM <tbl> LIMIT 0`) whose result-set
  metadata yields the column set (deterministic, no 42703 error-sniffing).
  `where` values are scalars only (string/number/bool/null; null compiles to
  `IS NULL`); guest filters on `organization_id`/`deleted_at` are rejected.
  `limit` defaults to 50, clamps at 200. Gated by `db:read <logical table>`
  through the same `security.Enforcer` (a `db:write` grant implies read);
  limits mirror `data_mutate` (request 64 KiB, deadline 5 s, response
  8 MiB); same v1 envelope and error codes. Pure read: no transaction, no
  events.

- **feat(runtime/wasm): `metacore_host.data_mutate` — structured org-scoped
  row mutation + post-commit canonical event (ABI v1.4, § 14 of
  docs/wasm-abi.md).** The guest sends `{op, table, model, id?, data?, inc?,
  returning?}` (op: create/update/delete; `inc` compiles to atomic
  `col = col + delta` SETs); the host owns tenant scope (`organization_id`
  ALWAYS from the invocation context, never the guest), id/timestamp stamps,
  soft-delete when the row carries `deleted_at`, and the transaction. After
  COMMIT the host publishes the matching `*dynamic.CanonicalEvent`
  (`<addonKey>.<Model>.<created|updated|deleted>`, with `CorrelationID` from
  the context) on the events.Bus, so guest mutations feed the same event
  stream as the host's dynamic CRUD. The physical table comes from the new
  embedder hook `Host.WithTableResolver(func(table string) string)` (identity
  by default) — NOT from the addon-schema search_path `db_exec` uses, because
  writes must land in the live host data (in ops: `public.*`). Gated by
  `db:write <logical table>` through the same `security.Enforcer` as
  `db_exec`; limits mirror `db_exec` (request 64 KiB, deadline 5 s, response
  8 MiB); envelope `{success, data: {id, before, after}, meta}` v1. Unlike
  `db_exec`, the import always opens its own short-lived transaction (never
  the action handler's tx) so the event can only ever describe committed
  state.

- **feat(manifest/v3): `options_source` — declarative DYNAMIC options on a
  column.** A column names a host-registered provider key (e.g.
  `"registered_models"`, `"installed_addons"`) instead of hardcoding an
  `options` list; the HOST resolves the provider at metadata-serve time and
  materialises the localized value/label list onto the served `options`. Open
  enum (pattern `^[a-z][a-z0-9_]*$`): the kernel only carries the key — no
  providers in the kernel. Full passthrough: v3 `Column.options_source` →
  `manifest.ColumnDef.OptionsSource` (FromV3) → served
  `modelbase.ColumnDef.OptionsSource` / `modelbase.FieldDef.OptionsSource`
  (DeriveTableColumns / DeriveFormFields; the form field derives as a
  `select`). Both validation planes agree: the strict v3 jsonschema gates the
  pattern and the legacy `Manifest.Validate` enforces the same alphabet.

---

## [0.51.0] - 2026-06-09

### Added

- **feat(dynamic): table footer totals — a declarative per-column SUM over the
  FILTERED set.** A column opts in via its manifest `display_config.aggregate:
  "sum"` (mapped by the kernel to `styleConfig.aggregate = "sum"` at runtime —
  no contract change, `display_config` is free-form). New read route
  `GET /dynamic/:model/aggregate?<same query as the list>` returns
  `{success, data: {<col>: <number>}}` — the SUM of each aggregate-flagged column
  over the same `f_*`, search and org/branch scope as the list, with NO sort and
  NO pagination (so the footer matches the filtered set, not the visible page).
  - `Builder.ApplyForAggregate` mirrors `ApplyForCount` (relation filters +
    filters + search) and adds the aggregation SELECT + GROUP BY, deliberately
    omitting sort/pagination/preloads (a non-grouped aggregate ordered by a
    column 42803s, same hazard as count).
  - `dynamic.Service.Aggregate(ctx, model, user, params, columns)` builds one
    `SUM(col) AS col` per requested column, reusing the SAME scope and table
    resolution as `List`. Columns flow through the builder's existing whitelist
    (`applyAggregations`: allowed-set + `isSafeIdent`), so a raw column name can
    never be interpolated.
  - The `aggregate` handler reads the model's `TableMetadata` and selects the
    columns whose `StyleConfig["aggregate"]` is a non-empty string.

## [0.50.1] - 2026-06-09

### Fixed

- **fix(query): `Count` no longer applies the `ORDER BY`.** `Builder.Apply`
  chains `applySort`, and `dynamic.Service.List` reused it to build the COUNT(*)
  query — so a sorted list emitted `SELECT count(*) ... ORDER BY <col>`, which
  Postgres rejects for a non-grouped column ("must appear in the GROUP BY
  clause", SQLSTATE 42803), 500ing the whole list. New `Builder.ApplyForCount`
  applies only the WHERE-shaping clauses (relation filters, column filters,
  search); `List` uses it for the count. Sorted/filtered declarative lists now
  count correctly.

## [0.50.0] - 2026-06-08

### Added

- **feat(compute): declarative compute engine — Tier-1 ROLLUP and Tier-2 FORMULA
  fields, recomputed automatically by a generic, domain-agnostic kernel engine
  with ZERO addon code (Salesforce Roll-Up Summary + Odoo stored-computed
  parity).** Two new OPTIONAL manifest blocks (every existing manifest keeps
  validating):

  - **Tier-1 rollup** — declared on a PARENT model's relation:
    `models[].relations[].rollups[] = [{ "target": "<parent col>", "fn":
    "sum|count|avg|min|max", "from": "<child col>" }]`, or with an arithmetic
    expression aggregated over the children:
    `{ "target": "total", "fn": "sum", "expr": "subtotal + tax_amount" }`. On
    every CHILD create/update/delete the engine recomputes every rollup target
    on the affected parent via ONE `UPDATE … SET col = COALESCE((SELECT <FN>(…)
    FROM child WHERE fk = ?), 0) … WHERE id = ? AND organization_id = ?`. The
    child subquery is scoped ONLY by the FK (child tables are not org-scoped);
    the parent UPDATE is org-scoped. Delete uses a `BeforeDelete` recompute with
    an `AND id <> ?` exclusion (no `AfterDelete` state handoff). `count` →
    `COUNT(*)`; empty child set zeroes the parent via `COALESCE(…,0)`.

  - **Tier-2 formula** — declared on the model:
    `models[].formulas[] = [{ "target": "<col>", "expr": "quantity *
    unit_price - discount" }]`. Evaluated on that model's own `BeforeCreate` /
    `BeforeUpdate` against the incoming input (merged with the existing row on
    update) and written into the input map BEFORE the DB write, so a line item
    self-computes and the parent rollup sums correct values within one write.

  - **Tier-3 (reserved)** — wasm-backed computed fields; contract reserved, not
    implemented here.

  Engine lives in `dynamic/compute.go` (+ `dynamic.RegisterComputeHooks`, wired
  in `installer.go` right after `RegisterManifestHooks`), with a small, safe
  numeric expression engine in the new leaf package `manifest/computeexpr`
  (recursive-descent parser shared by the runtime and both validators —
  `Eval`/`RenderSQL`/`Validate`). SECURITY: rollup/formula `expr` is parsed with
  a strict allowlist (identifiers resolving to real child/own columns, decimal
  numbers, `+ - * /` and parentheses only — no quotes, semicolons, comments,
  function calls or SQL keywords); every identifier is double-quoted when SQL is
  built, so the raw-SQL Tier-1 `expr` path cannot inject. Types
  (`Rollup`/`Formula`) land on BOTH the v3 (`Rollup`, `Formula`) and legacy
  (`manifest.Rollup`, `manifest.Formula`) contracts and are carried through
  `FromV3` (`mapRollups`, `mapModelFormulas`). Validation added to ALL THREE
  surfaces — the v3 JSON schema (`manifest-v3.schema.json`: `Rollup`/`Formula`
  defs + `rollups`/`formulas` arrays, `fn` enum), v3 `Validate` (cross-field:
  rollup target on the parent, `from` on the child, formula target/identifiers
  on the model), and the legacy/install `validateStrict` (same checks, the one
  the hub enforces) — so a manifest cannot pass v3 yet 400 on install.

- **feat(v3): column `ref` (FK → dynamic_select) and `options` (static select)
  so the NATIVE create/edit form of any addon renders a relation picker / select
  with no custom action.** The v3 `Column` gains two OPTIONAL fields (every
  existing manifest keeps validating):

  - `ref` — names the FK target model/table the column points at. The host
    projects it onto `modelbase.ColumnDef.Ref` / `modelbase.FieldDef.Ref` so the
    SDK renders a searchable `dynamic_select` resolving against
    `/api/options/:ref`. It is the explicit, declarative twin of the host's
    belongs_to auto-derivation (no relation or name heuristic required).
  - `options` — a static value/label choice list (reusing `FieldOption`, so each
    option carries the optional `icon`/`color`/`image` visuals from the prior
    release). Projected onto `modelbase.ColumnDef.Options` /
    `modelbase.FieldDef.Options` so the SDK renders a plain `select`.

  Projection path: `FromV3` carries both onto `manifest.ColumnDef` (`Ref`
  already existed; `Options []Option` is new), and `dynamic.DeriveTableColumns`
  + `dynamic.DeriveFormFields` forward them to the served metadata —
  `DeriveFormFields` additionally sets the field `type` to `dynamic_select`
  (when `ref` is set) or `select` (when `options` is set) so the native modal
  picks the right widget. Both are pure UI metadata; the DDL/install plane
  ignores them. Schema (`manifest-v3.schema.json`, `additionalProperties:false`)
  and the docs spec mirror gain the two Column props.

- **feat(v3): generic select/option visuals, dynamic_select remote-label
  mapping, image/upload form widget, and column display i18n round-trip
  (audit S5 + S6).**
  Extends the v3 contract with GENERIC (non-niche) visual + localization hints,
  all OPTIONAL so every existing manifest keeps validating:

  - **S5.1 — static option visuals.** `FieldOption` gains `icon` / `color` /
    `image` so a static `select` option list can render a coloured status dot, a
    brand icon or a thumbnail. `FromV3` forwards them onto `manifest.Option` and
    they land on the served `modelbase.OptionDef` (which gains `image`;
    `color`/`icon` already existed).
  - **S5.2 — dynamic_select remote-label mapping.** `ActionField` gains
    `label_image` / `label_icon` / `label_color`, each naming a column on the
    REMOTE model a relation picker resolves against, so a product thumbnail /
    brand icon / status colour renders beside each option without hardcoding
    per-option visuals. Forwarded verbatim onto `manifest.FieldDef` and
    `modelbase.FieldDef`.
  - **S5.3 — image / upload form widget.** The v3 `Column` gains `widget` (the
    DDL-agnostic FORM input plane, distinct from the read-only `display` cell
    plane): a `text` column can declare `widget: "image"` / `"upload"` so a
    photo/logo/attachment renders a file picker. `FromV3` carries it onto
    `manifest.ColumnDef.Widget`, which `dynamic.DeriveFormFields` already honours.
  - **S6 — column display i18n.** The v3 `Column.label` (documented as an i18n
    KEY) now survives the v3 → host conversion: `FromV3` carries it onto a new
    `manifest.ColumnDef.Label`, and `dynamic.DeriveTableColumns` /
    `DeriveFormFields` prefer the declared label over the humanized column name.
    When the label is an i18n key (host-configured prefix, e.g. `models.`) the
    host's `metadata.NewLocalizedTableTransformer` resolves it to the browsed
    locale at serve time instead of the SDK rendering the raw key. The two-stage
    DERIVE→LOCALIZE contract is documented on `DeriveTableColumns`. Previously
    the declared label was dropped entirely.

  Both the embedded JSON schema and the `docs/spec/v3` copy permit the new
  properties (the schema is `additionalProperties:false` + `DisallowUnknownFields`,
  so without this a manifest using them was rejected at publish/install).

- **feat(installer): bootstrap validation of `handler.type=compiled` symbols
  (audit S7).** Addons can declare `handler: { type: "compiled", function:
  "<symbol>" }` on actions / tools / subscriptions, but the Go implementation
  lives in the HOST (e.g. ops). The installer now extracts every declared
  compiled handler from the bundle's v3 manifest and, when the host wires a
  `CompiledHandlerRegistry` (via `Installer.WithCompiledHandlers`), HARD-FAILS
  the install with a clear, per-handler error if a symbol is unregistered —
  instead of installing "successfully" and 403-ing on first dispatch. When no
  registry is wired (the default) it SOFT-WARNS one log line per declared
  compiled handler, so hosts that have not adopted the registry are not blocked.
  The gate runs before any DB/schema state is created, symmetric in Install and
  Upgrade, and is zero-cost for wasm/webhook/declarative addons.

- **feat(v3): column display hints (`display` / `display_config` / `tooltip` /
  `description`) + auto-detected cell styles.**
  The v3 `Column` contract gains four OPTIONAL display fields so declarative
  addon tables can express how a column RENDERS (a clickable URL, the creator's
  avatar, a currency, a status badge) instead of always falling back to plain
  text. They are pure UI metadata — the DDL/installer plane ignores them exactly
  like `label`/`comment`.

  - `manifest/v3` `Column` adds `display`, `display_config`, `tooltip`,
    `description`. The embedded JSON schema (and the `docs/spec` copy) now permit
    them on a column (the schema is `additionalProperties:false` +
    `DisallowUnknownFields`, so without this a manifest using `display` was
    rejected at publish/install).
  - `FromV3` projects them onto the legacy `manifest.ColumnDef` carrier
    (`display→CellStyle`, `display_config→StyleConfig`, `tooltip→Tooltip`,
    `description→Description`, and `display_config.base_path→BasePath`), which
    `dynamic.DeriveTableColumns` copies onto the served `modelbase.ColumnDef`.
  - `dynamic.DeriveTableColumns` AUTO-DETECTS a cell style by column name/type
    when none is declared: `*_url`/`url`/`website`→`url`, `email`→`email`,
    `phone`→`phone`, `*_by`/`created_by`/`owner`→`creator`, money names on a
    numeric type→`currency`, `status`/`estado`→`status`, `color`→`color`,
    `*_at`/date type→`date`, boolean→`boolean`, image names→`image`. An
    author-declared cell style always wins; the plain `text` fallback is kept.

## [0.24.0] - 2026-05-28

### Fixed

- **fix(bundle): hydrate `Manifest.I18n` from `locales/*.json` in v3 bundles.**
  v3 manifests carry only file PATHS in `i18n.bundles[*]`; `FromV3.mapI18n`
  emitted empty inner maps so `Manifest.I18n[locale]` was always `{}`. The
  hub's `/v1/addons/{key}/i18n/{lang}.json` returned that empty payload, and
  every consumer (sidebars, dashboards, action labels) rendered the raw i18n
  keys — `accounting.nav.group` instead of `Contabilidad`.

  `bundle.Read` now post-processes the archive: for each declared
  `i18n.bundles[*]` entry it looks up the matching `locales/<file>.json`
  among the tar entries, parses it (nested objects supported), and flattens
  every string leaf into `Manifest.I18n[<locale>]` as dotted keys. A
  base-language alias is also written (e.g. `es-MX` → `es`) so hosts
  normalizing browser tags to the bare language code still resolve. The new
  `Bundle.Locales` map exposes the raw file bytes for callers that want them.

  Adds `bundle.Write` symmetry: locales round-trip through Read → Write so
  in-memory bundle builders (CLI / tests) preserve i18n payloads.

  Hub republish is required for the addons whose bundles already shipped —
  the locales files are in the tarball, this change just teaches the parser
  to inline them on Read.

### Added

- **feat(marketplace): dep-block + cascade on uninstall.** The uninstall
  handler now refuses to remove an addon some OTHER active installation in
  the same org declares under `compatibility.requires[]`; without the gate
  the dependent silently broke. The 409 response carries a
  `data.dependents[]` list so the UI can render "primero desinstalá X".

  Two escape hatches let the operator push through:

    - `force: true`   — skip the dep-block. Admin override; the dependent
      will be left in a broken state.
    - `cascade: true` — walk the reverse dep graph and uninstall every
      dependent leaf-first before the requested addon. Returns the full
      uninstall list under `data.uninstalled` plus `data.primary` pointing
      at the requested addon.

  Implementation notes:

    - New `Installation.Requires` column (`AddonKeyList`, JSON-serialised)
      captures the addon-level dep keys at install time from the bundle's
      preserved v3 `RawManifest`. Existing rows that pre-date the column
      stay empty (legacy installs are never the source of a 409 — only the
      target). The reserved `"kernel"` requirement is filtered: it is a
      runtime range, not an addon dep.
    - Dep lookup is a single query (`organization_id`, `status='installed'`)
      followed by an in-Go scan to dodge JSON `LIKE` substring collisions
      (e.g. `customers` vs `customers_pro`).
    - Cascade is BFS over the reverse-dep tree, then reversed for
      leaf-first execution. Cycles are tolerated (visited set); planned
      victims that vanished mid-flight are skipped silently.
    - Five new tests cover: dep-block fires + lists dependents, no-deps
      case still passes, force-override bypasses, cascade uninstalls
      leaf-first with the primary last, and cascade on a leaf still
      uninstalls just the requested addon.

## [0.23.0] - 2026-05-28

### Fixed

- **fix(marketplace): inject central counter-signature from response header.**
  v0.22.0 landed the trust anchor end (hub counter-signs, kernel auto-fetches
  the pubkey) but the marketplace install/upgrade HTTP path threw away the
  signature: `fetchBundle` parsed the tarball through `bundle.Read` and
  ignored the `X-Asteby-Marketplace-Signature` response header. The bundle
  reached `installer.Install` with `Manifest.Signature == nil`, the security
  gate fired `ErrUnsignedBundle`, and every install via the iframe embed
  failed with **"installer: bundle signature rejected: security: bundle has
  no signature"** even though the hub had signed correctly.

  Now `fetchBundle` calls `injectCentralSignature` to hoist
  `X-Asteby-Marketplace-Signature` (+ optional `X-Bundle-Checksum`) into the
  in-memory `manifest.Signature` before returning. Publisher-embedded
  signatures still take precedence — the multi-key trust model in
  `security.VerifyBundle` accepts either.

  Two new public constants under `installer.HeaderMarketplaceSignature` /
  `HeaderBundleChecksum` lock the header names against hub drift; a unit
  test (`TestInjectCentralSignature_HeaderConstantsMatchHub`) trips before
  a real install fails in prod.

## [0.22.0] - 2026-05-28

### Added

- **feat(installer): central marketplace trust anchor (Let's Encrypt style).**
  The installer's `New()` constructor now resolves trusted Ed25519 keys in
  this priority order:

    1. `MARKETPLACE_PUBKEY` / `MARKETPLACE_PUBKEYS` env (operator-pinned).
    2. `GET {MARKETPLACE_URL}/v1/marketplace/pubkey` (best-effort fetch
       at boot — fail-closed if both are empty and `ALLOW_UNSIGNED_BUNDLES`
       isn't set).

  `MARKETPLACE_URL` defaults to `https://hub.asteby.com` so SaaS hosts
  (ops, link, future apps) get the central anchor with zero env config.
  Customer-on-VPS deployments inherit the same behaviour when they have
  network reachability to a hub; air-gapped or pinned deployments set
  `MARKETPLACE_PUBKEY` explicitly to bypass the fetch.

  The previous model required listing every developer pubkey in env
  (impractical: the hub has many publishing developers, and the set
  changes on every new registration). Trusting ONE central
  hub-counter-signed key replaces that.

  Hosts that rotate keys at runtime call `Installer.AppendTrustedPubKey(hex)`
  on the live installer — the kernel's "verify under ANY trusted key"
  semantics keep in-flight bundles signed by the previous key valid until
  the host drops it on the next deploy. New exported helper
  `installer.FetchCentralPubKey(ctx, baseURL)` drives the same fetch from
  application code (refresh on a rotation event without a restart).

  The hub-side counter-sign and `/v1/marketplace/pubkey` endpoint ship in
  hub's matching PR.

## [0.21.0] - 2026-05-28

### Added

- **feat(installer): cover the fullstack install pipeline (#93).** The
  installer now drives the four artifact families a v3 bundle ships, not
  just SQL + lifecycle hooks. Closes the gaps that historically forced
  each host (ops, link) to reimplement post-install glue.

  - **i18n catalog persisted kernel-side.** New `metacore_addon_i18n`
    table (migration 0007) + `i18n.RegisterAddonI18n` / `GetAddonI18n` /
    `UnregisterAddonI18n` collapse what ops had as a workaround in
    `services/addonbundle/loader.go` (lines ~189-212) into the kernel.
    Both source shapes (`manifest.I18n[lang][key]` and v0.19.0's
    `metadata.i18n[lang]`) project into the persisted table — `metadata.i18n`
    unfolds to `catalog.name`/`catalog.description`/`catalog.features.<i>`
    dotted keys so the existing flat-key translator picks them up
    transparently. Install / Upgrade upsert (purge-then-upsert so renamed
    keys disappear in lockstep with the new version); Uninstall drops the
    rows. Every host (ops, link, future apps) inherits the registration
    path for free.

  - **WASM backend runtime auto-materialised.** The bundle reader has
    populated `Bundle.Backend` since the early iterations and v0.18.0
    validates wasm action triggers without a backend block, but nothing
    connected those to the installer — `host.LoadWASMFromBundle` had to
    be called by hand. New `installer.BackendRuntimeLoader` interface
    (kernel layer) with `NoopBackendRuntimeLoader` default; Install /
    Upgrade fire `LoadFromBundle` whenever `manifest.Backend.Runtime`
    selects an in-process runtime (predicate excludes nil + "webhook").
    `host.EnableWASM` now wires the existing `host.LoadWASMFromBundle`
    helper into `Installer.BackendRuntime` automatically — apps that opt
    into WASM get the integration with zero extra boot wiring. The
    declared-exports cross-check from v0.18.0 is honoured by the existing
    `wasm.Host.Load` path; the installer just hands the bundle across.

  - **Preset orchestration: topo-sort on `requires`.** `InstallPreset`
    already drove an idempotent per-addon install through a host-supplied
    `InstallAddonFunc`, but it walked the manifest in declared order.
    v3 `PresetAddon` now grows an optional `requires []string`; the
    resolver topologically sorts the merged required+optional list
    (Kahn's algorithm; preserves manifest order as the tie-breaker so
    legacy presets keep working unchanged) before handing it to
    `InstallPreset`. Cycles surface as `ErrCyclicDependency`; references
    to addons not in the preset surface as `ErrUnknownDependency` (the
    kernel does not model cross-preset deps — those are a host
    marketplace concern). Schema (both `manifest/v3/schema` and
    `docs/spec/v3`) accepts `requires` as an array of unique strings.
    The `POST /marketplace/install/preset` HTTP surface stays host-side
    — bundle download is a host concern (ops talks to hub, link has its
    own registry); the kernel only owns the orchestration primitive.

  - **Frontend hot-reload signal: structured asset payload.**
    `ManifestChangeEvent` grows three fields the SDK can drive a
    structured reload off: `Action` (`install`/`upgrade`/`uninstall`),
    `AssetPaths` (bundle-relative paths of every frontend asset
    materialised; SDK invalidates exact URLs without guessing) and
    `ContentHash` (SHA-256 over concatenated frontend bytes in
    sorted-path order, so "manifest hash flipped but the user-facing
    bundle didn't" — e.g. only `backend.wasm` rotated — skips a full
    federation reload). The `bridge` payload now carries the same trio
    over the existing `ADDON_MANIFEST_CHANGED` WebSocket topic, so the
    SDK consumer reads `evt.assetPaths.forEach(p => invalidate(p))`
    instead of guessing what to bust. Uninstall now also broadcasts so
    frontends drop their cached federated module.

### Migration notes

- Hosts embedding the kernel pick up i18n persistence automatically on
  next install — no code change required. The migration
  `0007_addon_i18n.up.sql` runs through whichever migration runner the
  host already uses; AutoMigrate keeps sqlite-backed tests working.
- Hosts that want WASM addons to be auto-loaded by the installer call
  `host.EnableWASM(ctx, caps)` exactly once at boot (no longer need to
  thread `host.LoadWASMFromBundle` through their install handler).
- Hosts wiring a custom `ManifestChangeBroadcaster` (anything other than
  the bridge's `WSManifestBroadcaster`) inherit the new event fields
  additively — legacy reducers that only read `oldHash`/`newHash`/`addonKey`
  continue to work.

## [0.20.0] - 2026-05-26

### Added

- **feat(manifest): `metadata.countries` regional catalog scoping (#92).**
  v3 manifests may declare `metadata.countries` (ISO 3166-1 alpha-2, e.g.
  `["MX"]`; empty = global). Schema + `v3.Metadata.Countries` +
  internal `Manifest.Countries` + `FromV3` mapping. The hub filters the
  catalog by the user's country so regional addons (fiscal: Carta Porte,
  SAT) do not surface where they don't apply. Round-trip test included.
  Additive.

## [0.19.0] - 2026-05-25

### Added

- **feat(manifest): `metadata.i18n` catalog localization (#91).** v3 manifests
  may declare `metadata.i18n` (a map `locale → {name, description, features}`).
  Distinct from the top-level `manifest.i18n` block (pointers to the app's
  string bundles) — `metadata.i18n` carries the marketplace copy inline so the
  hub can store and serve catalog metadata per locale. Schema +
  `v3.MetadataLocale` + internal `Manifest.MetadataI18n` + `mapMetadataI18n`
  in `FromV3`. Flat `name`/`description`/`features` remain the per-field
  fallback. Json tag is `metadata_i18n` internally to avoid collision with
  `Manifest.I18n`. Round-trip test included. Additive.

## [0.18.0] - 2026-05-25

### Fixed

- **fix(manifest): wasm action triggers validate without a `backend` block
  (v3) (#90).** `validateActionTrigger` required a wasm trigger's export to be
  present in `backend.exports` *always*, even when no backend block was
  declared. v3 manifests carry no backend block — their wasm handlers ARE the
  export surface — so an empty export set means "nothing authoritative to
  cross-check", not "the backend exports nothing". The membership check now
  runs only when a list is declared (`len(exports) > 0`), matching the
  pre-existing lenient behaviour of `validateLifecycleHooks`. Legacy manifests
  with explicit `Backend.Exports` keep the strict typo-check. Unblocks
  publishing first-party addons with native actions (pos:
  `open_session → OnSessionOpen`, etc.).

## [0.17.0] - 2026-05-25

### Added

- **feat(preset): resolve + install `kind: "Preset"` verticals as a unit
  (#89).** New `preset/` package that turns a `kind: "Preset"` v3 manifest
  (e.g. Pitsline) into an ordered addon list and drives an idempotent,
  per-addon install via a host-supplied `InstallAddonFunc` — the kernel never
  reinvents the single-addon installer, it only resolves the list and collects
  per-addon results. `ResolveFromManifest` / `Resolve` extract addons
  (required-first, optional flagged) + defaults from a parsed/raw v3 preset
  manifest. `InstallPreset` drives install per addon: idempotent (install func
  returns `false` ⇒ skipped "already installed"), optional addons gated by a
  caller selection set, optional failures reported but non-fatal, required
  failures abort by default (`ContinueOnRequiredError` opts out). Returns a
  `Summary` with `installed[]` / `skipped[]` / `failed[]`. Tests parse the real
  Pitsline manifest. Also: `bundle.Bundle.RawManifest` preserves verbatim
  `manifest.json` bytes. Additive.

## [0.16.0] - 2026-05-25

### Added

- **feat(v3): declarative line-items (repeatable group) action field (#88).**
  `ActionField` grows `ItemFields []ActionField` so a field with `type: "array"`
  can declare the columns of a repeatable line-items group (e.g. the item rows
  of a "Recibir mercancía" modal, or the debit/credit lines of a journal entry)
  directly in the manifest instead of needing a custom federated modal. Both
  schema copies (embedded + `docs/spec`) allow `item_fields` as an array of
  `ActionField` refs in the `ActionField` `$def`. `item_fields` has no legacy
  flat `FieldDef` slot, so it does NOT round-trip through `FromV3` — the SDK
  reads it off the v3-served action metadata (same pattern as
  widget/validation). Additive; flat-field rendering and the strict schema are
  unaffected.

## [0.15.0] - 2026-05-25

### Added

- **feat(manifest/v3): accept `Setting.description`, `Setting.type "number"`,
  `Column.comment`, handler `"compiled"` (#87).** The strict v3 contract
  (`additionalProperties:false` + `DisallowUnknownFields`) rejected legitimate
  optional metadata fields used by real addon manifests, making them
  un-installable. Added as additive/optional: `Setting.description` (human
  description of a tenant setting), `Setting.type` enum gains `"number"` (for
  decimal settings, e.g. a tax rate), `Column.comment` (column-level doc string
  on `models[].columns[]`), handler `type: "compiled"` (first-party native
  handlers) and a subscription `comment`. Both schema copies (embedded + docs)
  updated in sync. The new strings intentionally do NOT round-trip through
  `FromV3` (legacy structs have no slot — consumers read them off the v3-served
  metadata). Additive.

## [0.14.0] - 2026-05-25

### Added

- **feat(v3): action modals (fields/modal/confirm) + frontend federation
  (#86).** The v3 `Action` was a thin `{key, label, handler, target_model}` and
  the v3 `Manifest` had no frontend block, even though the legacy types, SDK
  and installer already supported rich declarative action modals, custom
  federated modals and federated frontends. This additively exposes them in the
  v3 contract:
  - v3 `Action` grows `Icon`, `Fields []ActionField`, `Modal`, `Confirm`,
    `ConfirmMessage`.
  - New `ActionField` (mirrors the SDK `ActionFieldDef` 1:1), `FieldOption`,
    `FieldValidation`.
  - v3 `Manifest` grows `Frontend *Frontend` (mirrors legacy `FrontendSpec`).
  - `FromV3.mapActions` copies `Icon`/`Confirm`/`ConfirmMessage`/`Modal` and
    folds each `ActionField` into a legacy `FieldDef`;
    `widget`/`validation`/`ref`/`placeholder`/`search_endpoint` have no
    `FieldDef` slot and intentionally do not round-trip (the SDK reads them off
    the raw manifest-served action metadata).
  - Embedded + docs JSON schema extended (`additionalProperties:false` +
    `DisallowUnknownFields` require declaring the new fields). Strictly
    additive — no existing field changed.

## [0.13.0] - 2026-05-25

### Added

- **feat(bundle): dual-read v2 and v3 manifests on ingestion (#85).**
  `bundle.Read` unmarshalled `manifest.json` directly into the legacy
  `manifest.Manifest`, so any v3-authored addon (all of `asteby-hq/addons`)
  failed to load. The reader now peeks the raw JSON for `apiVersion`: v3
  manifests are validated via `v3.Parse` and mapped into the legacy shape by a
  new `manifest.FromV3`, keeping `bundle.Bundle.Manifest` as `manifest.Manifest`
  so the ~14 existing consumers stay untouched. The legacy v2 path is
  unchanged. Adds a focused test loading the real inventory v3 manifest fixture.
- **feat(manifest): advertise kernel contract 3.0.0 now that v3 is ingested
  (#85).** The bundle path dual-reads Module Contract v3, so the kernel
  satisfies v3 addons' `kernel: ">=3.0.0 <4.0.0"` requirement. Bumped
  `manifest.APIVersion` 2.0.0 → 3.0.0. Legacy v2 addons declaring no kernel
  range are unaffected (`checkKernelRange` skips empty ranges).
- **feat(spec): freeze Module Contract v3 (#73).** The v3 manifest schema,
  migration guide and examples landed under `docs/spec/v3/`.
- **feat(auth): `AuthUserProvider` contract + adapters (modelbase, uuid-locals,
  jwt) (#76).** A pluggable provider so hosts that keep their own user index
  can drive the kernel's auth surface without registering each model in the
  package-init registry.
- **feat(query): relation filters, group_by, aggregations, preloads (#77).**
- **feat(marketplace): uninstall, upgrade, rollback, discovery endpoints (#74).**
- **feat(config,database): `OrgCurrencyGetter` + `WithFiberContext` helpers
  (#82).**
- **feat(database): `RegisterCurrencyDefaultCallback` BeforeCreate hook
  (#84).**
  Apps now wire a single callback on their root `*gorm.DB` that
  populates any model's `CurrencyCode` (or `Moneda`) string field at
  INSERT time from `config.OrgCurrencyGetter` resolved via the request
  context's `config.CurrencyGetterFromContext`. The hook reads
  `OrganizationID` (matching `modelbase.BaseUUIDModel`), resolves the
  per-org currency, and falls back to `database.CurrencyHookFallback`
  ("USD" — geography-agnostic) when no getter is wired or the org has
  no currency configured. Detection is by reflection of two recognised
  field names (`CurrencyCode`, `Moneda` — the latter for the SAT
  carta-porte CFDI model) and a struct-type cache keeps the hot path
  to a single `sync.Map` lookup per row. Explicit caller-supplied
  values are always preserved; batch inserts are handled per element.
  Motivation: the addon monorepo carried 18 `gorm:"default:'MXN'"`
  tags across customers / purchases / accounting-lite / waybill, kept
  as a DB-level fallback after Wave 2.5d's getter migration left no
  INSERT-time resolver. The hook lets addons drop the tag entirely,
  eliminating the MXN bias from a platform that ships in COP, USD,
  EUR, MXN, etc. New coverage in `database/currency_hook_test.go`
  exercises (a) getter resolves, (b) fallback when no getter, (c)
  fallback when getter reports miss, (d) explicit caller value wins,
  (e) `Moneda` field name, (f) no-op on models without a currency
  field, (g) batch insert with per-row org lookup, (h)
  `RegisterCurrencyDefaultCallback("")` defaults to USD, (i)
  idempotent registration.

### Fixed

- **fix(dynamic): `resolveModel` respects `Config.ModelResolver`.** The
  service's internal `resolveModel` helper (used by `List`, `Get`,
  `Create`, `Update`, `Delete`) called `modelbase.Get` directly,
  bypassing the configurable `ModelResolver` field. Hosts that keep
  their own model index (e.g. Ops via `meta-core/models`) could not
  drive dynamic CRUD without also registering each model in the
  package-init `modelbase` registry. `resolveModel` now routes
  through `Service.lookupModel`, which honours
  `Config.ModelResolver` when wired and falls back to `modelbase.Get`
  otherwise — so existing hosts keep working unchanged. New
  regression coverage in `dynamic/service_test.go` asserts (a) the
  custom resolver is invoked on every CRUD path, (b) the
  `modelbase.Get` fallback still works when no resolver is wired,
  and (c) a resolver returning `(nil, false)` surfaces
  `ErrModelNotFound` without silently falling through.

## [0.12.0] - 2026-05-18

### Security

- **fix(security): extend AST gating to `RangeTblFunc` (XMLTABLE /
  JSON_TABLE).** PR #61 / PR #63 closed cross-schema reads through
  `RangeVar` and `RangeFunction`, but libpg_query exposes the
  `XMLTABLE` and `JSON_TABLE` SQL constructs as their own
  `RangeTableFunc` and `JsonTable` nodes — distinct from both. A
  guest writing
  `SELECT * FROM XMLTABLE('//row' PASSING (SELECT data FROM other.audit_log) COLUMNS …)`
  (or the `JSON_TABLE` counterpart) could therefore read another
  schema through the PASSING subquery without the walker ever
  surfacing the reference. The `runtime/wasm` AST walker now descends
  through `RangeTableFunc` (`Docexpr` / `Rowexpr` / namespaces /
  `RangeTableFuncCol` `Colexpr` + `Coldefexpr`), `JsonTable`
  (`ContextItem` / `Passing` / `Columns`), `JsonTableColumn` (nested
  `NESTED PATH` children plus `OnEmpty` / `OnError` DEFAULT
  expressions), `JsonValueExpr`, `JsonArgument`, `JsonBehavior` and
  `RangeTableSample` so any nested `RangeVar` / `RangeFunction` /
  `RangeTableFunc` / `JsonTable` reachable from those constructs
  trips the surrounding capability gate. The XML/JSON constructs
  themselves are SQL syntax (not user-defined functions) so there's
  no function name to gate at the construct level — only the
  expression children carry attackable references. Inside a DML
  scope (`INSERT … SELECT … XMLTABLE(…)`) the read entries are gated
  under `db:read` exactly like an `UPDATE … FROM` source; unlike
  `RangeFunction` the XML/JSON constructs do not also trigger the
  defensive both-axes gate because they're built-in SQL, not
  arbitrary `setof`-returning code. New coverage in
  `runtime/wasm/dbquery_rangetblfunc_test.go` (14 cases — extractor
  unit tests plus full-stack `executeDBQuery` / `executeDBExec`
  integration tests with sqlmock). Doc: `docs/wasm-abi.md` § 9.3 and
  § 10.3 list `RangeTableFunc` / `JsonTable` in the enforcement
  contract. Patch bump — purely additive defence-in-depth, no ABI
  change.

### Added

- **feat(guest): complete TinyGo helpers for `db_query`, `db_exec`,
  `http_fetch`, `env_get`, `log`.** Closes out the helper matrix the
  initial `EmitEvent` PR (#66) called out as roadmap in
  `docs/guest-go.md` § 5. Each helper ships in the same two-file
  pattern as `EmitEvent`: a host-runnable `<name>.go` with the typed
  result struct, typed error and envelope decoder + a
  `//go:build wasm || wasip1` `<name>_wasm.go` carrying the
  `//go:wasmimport metacore_host <name>` stub and the (ptr, len)
  marshalling. `Log(level, msg)` adds a guest-side `[<level>]` prefix
  so the host's existing single-string log import surfaces severity
  without an ABI change. `EnvGet(key)` returns `(value, found, err)`
  and folds "missing key" + "empty value" into a single
  `found == false` (mirrors `runtime/wasm/capabilities.go` line
  134-137); the third slot is reserved for a future typed envelope.
  `HttpFetch(req)` decodes the flat `{status, body}` success shape
  and the `{error, message}` failure shape the host emits via
  `jsonError`, and surfaces `forbidden` as a dedicated
  `*HttpCapabilityDeniedError` for `errors.As` branching. `DbQuery`
  and `DbExec` share the `{success, data, meta}` decoder skeleton —
  `DbExec` adds a `SQLState` field on its typed error so driver-
  level violations (`constraint_violation` /
  `serialization_failure`) carry the Postgres SQLSTATE through to
  the guest. Each helper has an envelope-decoder test matrix (happy
  path, typed error paths, empty / null buffer, malformed JSON) —
  all run host-side with `go test ./guest/...` (no WASM required).
  `docs/guest-go.md` is updated to document all six helpers with
  sample usage; the "roadmap" section is removed. Purely additive —
  addons that hand-rolled the raw ABI keep working.

- **`installer.Upgrade` — fire-site for the `upgrade` lifecycle event.**
  Before this release the `upgrade` event existed as a constant
  (`lifecycle.HookEventUpgrade`) and validated as a manifest key, but no
  caller ever fired it: addon authors who declared
  `lifecycle_hooks.upgrade` never saw a dispatch because the installer's
  only path forward was `Install` (which treats every call as a fresh
  install). The new `Installer.Upgrade(ctx, orgID, newBundle)` method
  drives a full upgrade transition:
  1. Verifies the new bundle's signature and re-runs manifest
     `ValidateAdvisory`.
  2. Loads the existing `metacore_installations` row; returns
     `ErrNotInstalled`, `ErrSameVersionUpgrade`, or `ErrCannotDowngrade`
     before any DB mutation when the preconditions fail.
  3. Dispatches `lifecycle_hooks.upgrade` with `phase: "before"` and a
     payload that carries `from_version` / `to_version`. A non-nil error
     aborts: the row is untouched and no schema work runs.
  4. Calls `dynamic.EnsureSchema` → `dynamic.Apply` → CreateTable /
     SyncSchema on the new manifest (additive; old columns survive).
     `dynamic.Apply` is idempotent — already-recorded migrations are
     skipped and only new files execute.
  5. Re-projects manifest CRUD hooks into `dynamic.HookRegistry`
     (same `UnregisterAddon` + `RegisterManifestHooks` round-trip that
     `Install` uses, so the new before_*/after_* shape replaces the old
     one without doubling up).
  6. Persists the version bump with a settings merge — user-tuned values
     win; new defaults declared by the new manifest are added.
  7. Dispatches `lifecycle_hooks.upgrade` with `phase: "after"`, a
     `migrations_applied` counter, and the same `from_version` /
     `to_version` payload. AFTER errors are logged and swallowed (the
     upgrade has committed; DDL rollback is unsafe).
  8. Broadcasts a `ManifestChangeEvent` so SDK frontends drop their
     metadata cache without polling.
  Companion HTTP endpoint: `PUT /api/metacore/installations/:key/version`
  on `httpx/metacore/handler.go`, mirroring the existing `Install` route
  shape (multipart bundle upload, key match check, sentinel-to-HTTP-code
  mapping for the three guard errors). Companion doc:
  [`docs/lifecycle-hooks.md` § 3](docs/lifecycle-hooks.md) now documents
  the enriched payload and the guard rails. Minor bump — purely additive.

## [0.11.0] - 2026-05-14

### Added

- **ABI WASM v1.0 contract frozen + documented (PR #56).** The full host
  import / export contract, manifest schema, capability axes, and host
  envelope shapes are now codified in
  [`docs/wasm-abi.md`](docs/wasm-abi.md) as the v1.0 stable surface that
  third-party addon authors can target. The audit pass that produced the
  freeze flagged seven follow-up inconsistencies (resolved across PRs
  #58 / #61 / #62 / #63 / #64 / #65 in this release) so the doc and the
  runtime line up byte-for-byte for v1.0. Future ABI versions will bump
  `meta.envelopeVersion` (host envelopes) and `wasm.ABIVersion` (kernel
  Go constant) in lockstep; v1 stays the supported floor for the
  foreseeable future.
- **`hub/` package — kernel-side Hub HTTP client for ecosystem consumers
  (PR #57).** New `github.com/asteby/metacore-kernel/hub` package that
  speaks the Hub catalog/bundle contract end-to-end so every kernel
  consumer (ops, link, custom apps embedding the kernel) gets browse →
  fetch → install with one import path. API: `hub.NewClient(baseURL,
  token, opts...)`, `hub.FromEnv(opts...)` (reads `HUB_BASE_URL` /
  `HUB_LICENSE_TOKEN`), `c.FetchCatalog(ctx, params) → CatalogResult`,
  `c.FetchAddon(ctx, key) → *AddonDetail` (`errors.Is(err,
  ErrNotFound)`), `c.DownloadBundle(ctx, key, version) → io.ReadCloser`
  (streamed, never buffers — wires directly into `kernel/bundle.Read`),
  and `c.FetchSpec(ctx) → *Spec` (`ErrSpecUnavailable` when `/v1/spec`
  404s). Bearer auth is optional: public catalogs browse anonymously,
  license token is sent as Bearer when configured. Zero kernel-internal
  dependencies so non-kernel Go services (Hub admin tooling, CI bots)
  can import the package standalone. Tests in `hub/client_test.go` are
  fully self-contained — httptest server speaks the Hub contract,
  covers happy paths, 404 → `ErrNotFound`, `/v1/spec` →
  `ErrSpecUnavailable`, header / query forwarding, and a 1 MiB stream
  regression for `DownloadBundle`. Minor bump — purely additive, no
  kernel-internal changes.
- **`metacore_host.event_emit` now returns the canonical
  `{success, data, meta}` envelope documented in
  [`docs/wasm-abi.md` § 12.4](docs/wasm-abi.md).** Prior to this release
  the host import returned literal `0` on success and a bare
  `{"error","message"}` JSON on failure (`runtime/wasm/capabilities.go:202`),
  diverging from the doc — the divergence was the inconsistency #4 of the
  ABI v1.0 freeze audit. The new envelope adds `data.event`,
  `data.subscribers`, `meta.addon`, `meta.orgId`, `meta.emittedAt`,
  `meta.durationMs`, and a versioned `meta.envelopeVersion` (`1` today,
  exposed in Go as `wasm.EventEmitEnvelopeVersion`). The change is
  **wire-compatible** with legacy guests that ignored the `i64` return
  value: the publish side-effect runs before the host writes the envelope,
  so dropping the return packs into a `drop; i64.const 0` body keeps
  working (regression test `TestHost_InvokeEventEmitLegacyGuestIgnoresReturn`).
- **`events.Bus.PublishWithCount(ctx, addonKey, event, orgID, payload)
  (int, error)`** — count-returning sibling of `Publish`. The wasm host
  import uses it to populate `data.subscribers`; `Publish` is kept as a
  thin one-line wrapper for source compatibility.
- **`manifest.ValidateAdvisory(kernelVersion) ([]string, error)` — non-fatal
  warnings alongside the strict error.** The ABI v1.0 freeze audit
  (PR #56 § 12) flagged three manifest fields that validate but either
  duplicate a now-canonical surface or are reserved for a future runtime.
  The advisory entry-point surfaces those cases without breaking existing
  manifests: `Validate` keeps its current signature and error contract,
  `ValidateAdvisory` returns the same first error and an extra slice of
  warnings. The installer now calls the advisory path and logs each
  warning via `slog.Warn("manifest.advisory", …)` so operators see the
  drift in the boot trail. See `docs/wasm-abi.md` § 13 for the full
  catalogue of advisory cases.
- **`db_exec` now surfaces `RETURNING` rows on the success envelope.**
  Prior to v0.11.0 every mutation routed through `gorm.Exec`, which
  discards the rows a `RETURNING` clause produces — the guest only saw
  `rowsAffected` even though `docs/wasm-abi.md` § 10.4 advertised
  `data.rows`. The kernel now detects `RETURNING` (regex over stripped
  literals, same rules as `validateMutationOnly`) and routes the
  statement through `gorm.Raw().Rows()` so every returned row reaches the
  guest. Envelope shape mirrors `db_query`: `data.rows`, `data.columns`,
  `data.rowsAffected = len(rows)`. Statements without `RETURNING` keep
  the legacy envelope (`rowsAffected` only) verbatim — the change is
  purely additive and ABI-compatible. The kernel row cap
  (`dbQueryMaxRows = 10_000`) applies to `RETURNING` results too;
  exceeding it returns `row_limit_exceeded`. Covered by
  `TestExecuteDBExec_InsertReturningIncludesRows`,
  `TestExecuteDBExec_UpdateReturningStarIncludesRows`,
  `TestExecuteDBExec_InsertWithoutReturningOmitsRows`,
  `TestExecuteDBExec_ReturningLiteralDoesNotTrigger` and
  `TestContainsReturning`.
- **`host.ErrRuntimeNotImplemented` — clear failure for
  `backend.runtime = "binary"`.** The reserved runtime value validated
  silently but `host.LoadWASMFromBundle` returned `nil` for any non-wasm
  runtime, which let a binary-runtime addon install as a dead bundle.
  v0.11.0 surfaces a wrapped sentinel error so call sites can branch with
  `errors.Is(err, host.ErrRuntimeNotImplemented)` and `ValidateAdvisory`
  flags the same case at authoring time.
- **`manifest.lifecycle_hooks` is now functional.** The field was declared
  in `manifest/manifest.go` and validated structurally, but no consumer
  read it — addons could declare hooks that never fired (flagged by the
  ABI v1 freeze audit as inconsistency #1 / "reserved"). v0.11.0
  implements the read + dispatch path end-to-end so the contract matches
  the addon authoring docs:
  - New `lifecycle.HookRunner` (`lifecycle/hooks.go`) reads
    `manifest.LifecycleHooks`, sorts each event's `HookDef` slice by
    `Priority` ascending, and dispatches through registered
    `HookDispatcher`s keyed by `HookTarget.Type` (`wasm` | `webhook` |
    `prompt`). Mirrors the `dynamic.ActionDispatcher` pattern that
    already ships for `manifest.actions`.
  - `installer.Installer.HookRunner` and `installer.Installer.DynamicHooks`
    are new optional fields. `Install` fires the `install` and `enable`
    hooks; `Enable` fires `enable`; `Disable` fires `disable`;
    `Uninstall` fires `disable` + `uninstall`. The reserved `upgrade`
    event is recognised by validation today and will be fired by future
    upgrade flows.
  - `dynamic.HookRegistry.RegisterManifestHooks(addonKey, manifest, invoker)`
    projects every `before_*` / `after_*` declaration into the existing
    per-model hook chains so `dynamic.Service.Create/Update/Delete`
    fires them automatically. `UnregisterAddon` rips the registration
    out wholesale on uninstall so reinstalls stay idempotent.
  - `manifest.Validate` now enforces the closed set of events (`install`
    | `uninstall` | `enable` | `disable` | `upgrade` | `before_create`
    | `after_create` | `before_update` | `after_update` | `before_delete`
    | `after_delete`), the closed set of target types, the wasm-export
    cross-check, the webhook-URL requirement, and the
    `async`-forbidden-on-before-events rule.
  - `host.AppConfig.EnableLifecycleHooks` opts a host in. When true,
    `NewApp` constructs the runner and registry, exposes them on
    `app.HookRunner` / `app.DynamicHooks`, and wires the registry into
    `dynamic.Service`. `host.Config.HookRunner` / `host.Config.DynamicHooks`
    forward the same instances into the installer so `Install` /
    `Enable` / `Disable` / `Uninstall` dispatch the lifecycle hooks
    automatically. Hosts still register their wasm + webhook
    dispatchers explicitly because those depend on the host's wazero
    instance and signed webhook dispatcher.

  Error semantics are documented at
  [`docs/lifecycle-hooks.md`](docs/lifecycle-hooks.md): lifecycle events
  and `before_*` hooks abort the operation on error; `after_*` hooks log
  and continue so a flaky notification never strands a committed row.
  `async: true` is allowed only on after-events because before-events
  must block on the result to honour a veto.

  Existing apps are unaffected — `LifecycleHooks` is opt-in by manifest
  authors and the host runner is opt-in by app config. Apps that do not
  declare hooks or do not enable the runner keep their pre-v0.11.0
  behaviour byte-for-byte.

  Tests: `lifecycle/hooks_test.go`, `manifest/validate_test.go`
  (TestValidate_LifecycleHooks_*), `dynamic/hooks_test.go`,
  `installer/lifecycle_hooks_test.go`. Minor bump — additive feature, no
  breaking changes.

- **New `runtime/flow` package — generic workflow engine extracted from
  link.** The kernel now ships a DAG executor with a pluggable node
  registry, template interpolation, optional persistence (`Store` interface),
  optional progress notifications (`ProgressSink`), and a `TriggerService`
  coordinator that routes incoming events to matching flows. Built-in
  domain-free node executors cover HTTP, Webhook, Condition, Switch, Delay,
  Loop, Filter, SetVariable, TransformData, Split, Merge, ErrorHandler,
  Note, and Trigger. Apps register their own domain nodes
  (`message`, `ai_chat`, `create_ticket`, …) via `Engine.RegisterNode`.
  An optional Fiber `Handler` exposes the runtime endpoints
  (`POST /:id/run`, `POST /:id/test`, `POST /:id/cancel`); flow CRUD stays
  with the host because flows live in host-specific tables. The kernel
  does NOT persist flows, expose CRUD, or know about contacts / tickets /
  messaging / AI — those remain app-side concerns. See
  [`docs/flow.md`](docs/flow.md) for the DSL spec. This is the additive
  half of the flow extraction; link will migrate to consume
  `runtime/flow` in a follow-up PR and delete its `internal/flow`
  vendor copy then. Additive, no breaking changes.

- **`guest/` package — TinyGo-compatible helpers for addon authors
  (PR #66).** New package `github.com/asteby/metacore-kernel/guest`
  consumable from any wasm backend (TinyGo target `wasi` /
  `wasm-unknown`). The first helper, `guest.EmitEvent(event, payload)`,
  wraps the `metacore_host.event_emit` import: marshals the payload via
  `encoding/json`, calls the host, unpacks the `(ptr<<32)|len` return
  value, reads the response buffer out of guest memory, and decodes the
  `{success, data, meta}` envelope documented in
  [`docs/wasm-abi.md` § 12.4](docs/wasm-abi.md#124-response-envelope)
  into a typed `EmitEventResult` plus typed `*EmitEventError`.
  Forward-compatible decoder: unknown `meta.envelopeVersion` values are
  tolerated (known fields populated, unknown fields ignored) so guests
  authored against v1 keep working when the host bumps to v2. Empty-
  buffer return (`packed == 0`) is preserved as a zero-value success so
  the helper is also compatible with hosts on the pre-PR-#62 contract
  that returned literal `0` on success. The package additionally ships
  an opt-in default `alloc` export (build tag `metacore_guest_alloc`)
  for addons that don't already define their own bump allocator. Only
  stdlib used (`encoding/json`, `errors`, `unsafe`); no kernel-runtime
  dependencies pulled in, so TinyGo can compile the helpers cleanly.
  See [`docs/guest-go.md`](docs/guest-go.md) for usage. Follow-up to
  PR #62 (`event_emit` rich envelope) which called out "guest SDK
  helpers, not the kernel" as the next step. Purely additive.

### Fixed

- **`runtime/wasm` now propagates `orgID` end-to-end into `event_emit`
  publishes (PR #58).** The `invocation.orgID` field declared on
  `runtime/wasm/capabilities.go` was never populated by `invokeImpl`, so
  every guest call to `event_emit` reached `events.Bus.Publish` with
  `uuid.Nil`. Subscribers filtering by tenant (the documented contract,
  see `events/events.go:Handler`) silently saw cross-org bleed because
  the bus does not differentiate publishers — it forwards whatever
  `orgID` the caller passed. Audit item #5 of the ABI v1 freeze flagged
  this. Resolution: a new `runtime/wasm.WithOrgID(ctx, orgID)` context
  helper carries the tenant id without changing any public Invoke
  signature, and two ergonomic siblings
  (`Host.InvokeFor(ctx, orgID, ...)`, `Host.InvokeInTxFor(ctx, tx,
  orgID, ...)`) make the binding explicit at call sites. `invokeImpl`
  reads the orgID off ctx when building the per-invocation bag, so any
  caller that wraps with `WithOrgID` lights up automatically.
  `host.Host.InvokeWASMFor` mirrors the new entry at the kernel-facade
  layer. `event_emit` now also enforces the documented `no_active_org`
  guard — a publish without a bound orgID returns the JSON error
  envelope instead of silently fanning out under `uuid.Nil`. The full
  contract lives at `docs/wasm-abi.md` § 12.6. Additive and backwards
  compatible: legacy callers that go through `Host.Invoke` keep working
  for every non-tenant import (log, env_get, http_fetch, db_query,
  db_exec); only `event_emit` from a tenantless context surfaces
  `no_active_org`, which is the correct behaviour.
- **`runtime/wasm.db_query` now enforces the documented cross-schema
  capability gate via an AST walk (PR #61).** The pre-fix path only ran
  `Enforcer.CheckCapability(addonKey, "db:read", "addon_<key>.*")` against
  the addon's own implicit schema. `SET LOCAL search_path TO addon_<key>,
  public` did scope bare names back into the addon schema, but a guest
  writing `SELECT * FROM public.users` or `SELECT * FROM other_addon.foo`
  bypassed the gate entirely — capability declarations like
  `db:read public.invoices` were optional in practice. Documented as a
  soft-guarantee in [`docs/wasm-abi.md`](docs/wasm-abi.md) § 9.3; flagged
  as hallazgo #6 of the ABI v1 audit and closed before opening the kernel
  to third-party addons. Resolution: every `db_query` payload is now
  parsed with libpg_query (via `github.com/pganalyze/pg_query_go/v6`) and
  the walker pulls every `RangeVar` reachable from the AST — top-level
  FROM tables, JOIN arms, CTE bodies, `RangeSubselect` derived tables,
  `IN(SELECT …)` SubLinks, UNION / INTERSECT / EXCEPT arms and `VALUES`
  rows. Each reference is then gated individually against the addon's
  compiled capability list (`db:read <schema>.<rel>` or
  `db:read <schema>.*`); the `pg_catalog` / `information_schema` /
  `pg_*` meta-schemas are denied at the AST layer regardless of grants,
  giving us a defence-in-depth twin to the string-level filter in
  `validateSelectOnly`. A parse failure rejects the statement with
  `invalid_sql` instead of silently bypassing the gate. The `db_query`
  host import signature is unchanged — this is purely an internal
  hardening, ABI v1 stays stable. New test file
  `runtime/wasm/dbquery_xschema_test.go` covers bare-name still allowed,
  own-schema qualified still allowed, cross-schema without cap denied,
  cross-schema with `<schema>.*` cap allowed, cross-schema with
  per-relation cap allowed, mixed cross-schema joins (partial cap =
  deny, full cap = allow), CTE / SubLink / RangeSubselect-hidden
  references denied, and a parse-error regression that asserts we
  reject instead of degrade. Only new dep is
  `github.com/pganalyze/pg_query_go/v6` (CGO, already required for
  `mattn/go-sqlite3`); the sole new transitive is
  `google.golang.org/protobuf` which we already pull through
  `prometheus/client_golang`. Security hardening, no consumer-facing
  changes.
- **`runtime/wasm.db_exec` now enforces the documented cross-schema
  capability gate via the same AST walk introduced for `db_query`
  (PR #63).** The pre-fix `db_exec` path only ran
  `Enforcer.CheckCapability(addonKey, "db:write", "addon_<key>.*")`
  against the addon's own implicit schema. `SET LOCAL search_path TO
  addon_<key>, public` did scope bare names back into the addon schema,
  but a guest writing `UPDATE public.users SET role = 'admin'` (or any
  other cross-schema `INSERT` / `DELETE` / `MERGE`, or a CTE-hidden
  mutation like `WITH x AS (UPDATE other.t SET …) …`) bypassed the gate
  entirely — declarations like `db:write public.users` were optional in
  practice. Documented as the soft-guarantee twin of § 9.3 in
  [`docs/wasm-abi.md`](docs/wasm-abi.md) § 10.3; flagged as a hallazgo
  follow-up to PR #61 before opening the kernel to third-party addons.
  Resolution: the `extractRelations` walker from PR #61 is generalised
  into `extractMutationRelations`, which still parses with libpg_query
  but now tags each relation reference by the capability axis it must
  satisfy. DML targets (the `Relation` field of an `InsertStmt` /
  `UpdateStmt` / `DeleteStmt` / `MergeStmt` at any nesting depth,
  including inside a `WITH … <DML>` CTE body) emit a `db:write` ref;
  read-only sources (`UPDATE.FROM`, `DELETE.USING`, `MERGE` source,
  `INSERT.SELECT`, `RETURNING` / `WHERE` subqueries, CTE bodies that
  are themselves SELECTs) emit `db:read` refs. Each is gated
  individually against the addon's compiled capability list. The
  `validateMutationOnly` string-level check is loosened to accept a
  leading `WITH` (Postgres allows `WITH cte AS (…) INSERT / UPDATE /
  DELETE / MERGE`); the AST-layer top-level check inside
  `extractMutationRelations` enforces that the top-level statement
  after the WITH is a DML so `db_exec` can't be used as a SELECT bypass.
  Parse failure rejects with `invalid_sql` instead of degrading to
  "permit".
- **`db_query` and `db_exec` walkers now gate `RangeFunction` references
  (function-as-table — `SELECT * FROM other.fn(args)`) (PR #63).** The
  PR #61 walker only reached `RangeVar` nodes, so libpg_query's split
  between table references (`RangeVar`) and function references
  (`FuncCall` wrapped in `RangeFunction.Functions[]`) left an open
  vector: a guest could read or call `other_addon.my_func()` without
  declaring any capability for `other_addon.*`. The walker now recurses
  into `RangeFunction.Functions[]`, pulls the schema-qualified function
  name out of `FuncCall.Funcname` (Postgres lists this as `[schema, fn]`
  or `[catalog, schema, fn]` — we collapse to `schema.fn`), and gates
  the reference exactly like a relation: bare names ride the implicit
  own-schema grant through `SET LOCAL search_path`; cross-schema names
  require an explicit `<cap> <schema>.<fn>` (or `<cap> <schema>.*`)
  declaration. Inside a mutation scope a `setof`-returning function may
  read AND write state, and the AST gives us no way to tell which, so
  the function name is gated **defensively under both axes** —
  declared caps must cover `db:read <schema>.<fn>` and
  `db:write <schema>.<fn>` to let the call through.
- **Tests.** New file `runtime/wasm/dbexec_xschema_test.go` covers the
  PR #63 regressions end-to-end: bare-table allowed, own-schema
  qualified allowed, `UPDATE public.users` without cap denied,
  `UPDATE public.users` with `db:write public.*` allowed, with
  `db:write public.users` allowed, `INSERT` / `DELETE` / `MERGE` into
  another schema without cap denied, `UPDATE … FROM cross.schema`
  source side gated under `db:read`, CTE-hidden DML cross-schema
  denied, `WITH … SELECT` rejected at the AST layer, parse-error
  regression (`invalid_sql` not "permit"), `db_query`
  `SELECT * FROM other.my_func()` without cap denied / with cap
  allowed, and `db_exec`'s defensive function-as-table dual-axis gate.
  `extractMutationRelations` also gets a focused unit-test layer for
  every DML node shape so the cap tagging stays explicit. No
  public-API changes — `executeDBExec` / `executeDBQuery` signatures
  and the host-import wire shape are byte-for-byte identical, and the
  `db_exec` envelope is unchanged.

### Deprecated

- **`manifest.events`** — kept for back-compat; will be derived from
  `Capabilities[event:emit]` in v2. `ValidateAdvisory` emits a warning
  for every entry that has no matching `event:emit` capability so
  addon authors can migrate before v2 removes the field. The runtime
  authoritative gate has been the capability set since v0.8 — the array
  itself was never consulted.

### Notes

- No breaking changes to the `event_emit` import signature. ABI v1
  remains intact — only the return-value semantics changed (from "0 on
  success" to "ptr|len of envelope always"), and the publish side-effect
  ordering is unchanged.
- The audit cross-reference at
  [`docs/audits/2026-05-04-host-functions-gap.md`](docs/audits/2026-05-04-host-functions-gap.md)
  has been amended with the resolution note.

## [0.10.1] - 2026-05-11

### Added

- **`host.App` now wires the in-process `events.Bus` into `dynamic.Service`
  so canonical CRUD events fan out to subscribers post-commit.** Previously
  `host.NewApp` constructed `dynamic.New(...)` without a `Bus`, which turned
  every `publishCanonical` call inside the dynamic engine into a silent
  no-op — the bus support landed in `dynamic.Service` in v0.10.0 but was
  never reached by hosts going through `host.NewApp`. The audit at
  [`docs/audits/2026-05-04-dynamic-events.md`](docs/audits/2026-05-04-dynamic-events.md)
  flagged the missing wire-in; this change closes it. `host.App` now owns
  a single `*events.Bus` (exposed as `app.Bus`) constructed inside
  `NewApp` and shared with `dynamic.Service` via the existing
  `dynamic.Config.Bus` field. Two new optional fields on `AppConfig` let
  hosts tune the wiring without touching the kernel:
  `EventsEnforcer *security.Enforcer` (capability gate; nil disables
  enforcement, kernel-originated publishes bypass it regardless) and
  `AddonKeyForModel func(ctx, model) string` (namespaces the canonical
  event under `<addonKey>.<model>.<action>`; nil falls back to
  `"kernel"`). Both default to nil so existing apps upgrade transparently
  and immediately gain the canonical event stream under the `kernel.*`
  namespace. Tests in `host/app_test.go` cover the regression
  (`TestApp_BusWiredIntoDynamic`) and the resolver path
  (`TestApp_AddonKeyForModelResolverFlowsThrough`). Minor bump — additive
  and backwards compatible.

## [0.10.0] - 2026-05-11

### Breaking

- **`GET /api/options/:model?field=…` now returns the canonical
  `{success, data, meta}` envelope (v0.9.0).** The previous shape was
  `{success, data, type}` — the static/dynamic discriminator rode at the
  envelope root which forced consumers to special-case this single route.
  As of v0.9.0 the discriminator is nested under `meta.type` (alongside
  `meta.count`) so the response matches every other dynamic handler. Any
  client reading `response.type` must now read `response.meta.type`.
  See SDK ≥ next-minor (`@asteby/metacore-runtime-react useOptionsResolver`)
  for the upgraded consumer; bridge clients must adjust the unmarshal
  target.

### Added

- **`installer.ManifestChangeBroadcaster` — push hot-swap signals over the
  WebSocket hub without polling.** The installer now snapshots a manifest's
  SHA-256 fingerprint on every install and, when it differs from the
  previously persisted hash (or when no row existed yet, signalled by an
  empty `OldHash`), invokes the configured broadcaster with a
  `ManifestChangeEvent`. The kernel ships a `NoopBroadcaster` default so
  hosts that do not surface a real-time channel keep working unchanged;
  `Installer.WithBroadcaster` swaps the implementation following the Law 2
  pluggable-default pattern. A new `Installation.ManifestHash` column is
  populated on every install (legacy rows pre-dating the column are
  auto-populated on the first reinstall). Broadcast errors are logged and
  never roll back the install — the WebSocket fan-out is best-effort. The
  installer never imports `kernel/ws` directly: the seam lives in
  `bridge/installer_broadcaster.go`, which wraps a `*ws.Hub` into the
  interface and emits `ws.MessageType("ADDON_MANIFEST_CHANGED")` per-user
  for every operator of the affected org. Frontends consuming
  `@asteby/metacore-runtime-react` can drop the payload straight into
  their metadata-cache invalidation reducer. Minor bump — additive,
  backwards compatible.
- **`FrontendSpec.Layout` — opt-in immersive (full-page) addon UI.** Manifests
  can now declare how the host should frame the federated module on screen.
  Two values are recognised: `"shell"` (the default chrome — sidebar + topbar
  + content slot, identical to today's behaviour) and `"immersive"` (the
  addon owns the entire viewport, no sidebar or topbar). Empty / unset is
  interpreted as `"shell"` so every manifest published before this release
  validates and renders unchanged. `manifest.Validate` rejects any other
  value so typos surface at install time rather than at first paint. The
  field unlocks kiosk-style surfaces (POS terminals, kitchen-display
  screens, customer-facing waiting-room displays) on top of the same kernel
  contract that powers chrome-wrapped admin pages. This is a minor bump —
  the field is additive, optional and backwards compatible.
- **`ColumnDef.Ref` auto-derivation from `belongs_to` relations.** Models
  that implement `modelbase.HasRelations` (compiled core models) and addon
  manifests that declare `RelationDef{Kind: "belongs_to", …}` now get
  `Ref` stamped on every FK column whose name matches the relation's
  `ForeignKey`. Author-provided `Ref` values always win — the inference is
  purely additive. Compiled models go through `metadata.Service` (runs
  inline in `computeTable`, no extra `modelbase.Get` round-trip per
  request); addon manifests can call `manifest.AutoDeriveColumnRefs(def)`
  during install if the host wants the same behaviour pre-projection. New
  relation kind `"belongs_to"` is whitelisted by `manifest.Validate` —
  `Pivot` is rejected for it (same shape as `one_to_many`).
- **Locale-aware validators via `$org.<key>` references.** `ColumnDef.Validation.Custom`
  and `FieldDef.Validation` now accept a `$org.<key>` token in addition to
  the legacy dotted identifier. The metadata service resolves the
  reference at request time through an app-supplied `OrgConfigResolver`
  registered with `metadata.Service.WithOrgConfigResolver`. Unresolved
  references pass through untouched so the SDK can decide between
  fallback validators and surfacing the missing config to operators.
  This is the contract that keeps fiscal/regional rules (RFC México, NIT
  Colombia, RUC Perú, etc.) out of core: the kernel only knows how to
  swap a token for the validator identifier the org actually wants
  applied. Cache is bypassed when an org resolver is registered because
  resolution varies per-request.
- **`modelbase.RelationDef` and `modelbase.HasRelations`.** Mirrors of the
  manifest types so compiled core models and declarative addons share one
  vocabulary. The metadata service consumes `HasRelations` to power the
  Ref auto-derivation described above.
- **`modelbase.ColumnDef.Ref`, `modelbase.ColumnDef.Validation`,
  `modelbase.FieldDef.Ref`.** New optional fields exposed through the
  `/api/metadata/table/:model` payload so the SDK's `<DynamicForm>` and
  `<DynamicRelation>` can build reference-aware selects without per-page
  wiring.

### Added (pre-existing)

- **Per-file SHA-256 verification on bundle install
  (`installer.verifySignature` / `security.VerifyBundle`).** When the
  publisher stamps `manifest.Signature.Checksums` (a map keyed by in-archive
  path), the kernel now compares each declared digest against the SHA-256 of
  the corresponding entry as it was actually read from the tarball. The check
  runs only after the global Ed25519 signature already verifies — Ed25519
  remains the load-bearing supply-chain guarantee, the per-file pass adds the
  granularity the audit
  [`docs/audits/2026-05-04-bundle-checksums.md`](docs/audits/2026-05-04-bundle-checksums.md)
  flagged as missing (post-mortem diagnostics, partial / streaming
  verification, per-asset rotation). Mismatch, missing entry (declared in
  `Checksums` but not present in the bundle) and extra entry (present but
  not declared) all surface as the new `security.ErrChecksumMismatch` with
  the offending path in the message. `manifest.json` is excluded from the
  per-file check on both sides because it carries the `Checksums` map and
  cannot self-checksum without a fixpoint cycle — its integrity is covered
  transitively by the Ed25519 over the full tarball. Bundles published
  before this release leave `Checksums` empty and are accepted unchanged
  (legacy compat). `bundle.Bundle` gains an `EntryDigests map[string]string`
  field, populated transparently by `bundle.Read` for every regular entry.
  Tests cover happy path with checksums populated, single-entry tampering
  (named offender in error), missing checksum target, undeclared extra entry
  and the legacy empty-map path; an installer-level test exercises the same
  flow through `verifySignature` end-to-end.
- **`POST /dynamic/:model/:id/action/:key` — per-row action endpoint.** The
  dynamic handler now mounts an action route alongside the CRUD verbs.
  `Service.ExecAction` runs the four-step contract from
  [`docs/dynamic-actions.md`](docs/dynamic-actions.md): load the row through
  `service.Get` (org-scoped) → optionally open `db.Transaction` when
  `Trigger.Type=="wasm" && Trigger.RunInTx` → dispatch to a registered
  `ActionDispatcher` keyed by `Trigger.Type` → commit on `Success=true` /
  rollback on `Success=false` (sentinel error consumed inside the call) →
  reply with the kernel envelope `{success, data, meta}` (`error` block on
  failure). Wired via three new `dynamic.Config` fields:
  `ActionResolver func(ctx, model, key) (*manifest.ActionDef, bool)` (the
  kernel does not own a global Actions index — hosts plug their addon
  registry here), `ActionDispatchers map[string]ActionDispatcher` (one per
  `Trigger.Type`; `wasm` and `webhook` must be wired by the host to keep
  `dynamic` free of `runtime/wasm` / `net/http` imports), and an
  auto-registered built-in `NoopDispatcher` for `Trigger.Type=="noop"`
  (UI-only confirmations) that emits `meta.no_op:true`. Kernel-managed meta
  keys (`model`, `action`, `trigger_type`, `rolled_back`) are merged on
  top of dispatcher-supplied meta and always win on collision so guests
  cannot fake them. Status codes: `200` on success, `422` when the
  dispatcher returned `Success=false` (action declined for business
  reasons), `404` on `ErrActionNotFound` / `ErrRecordNotFound` /
  `ErrModelNotFound`, `400` on `ErrInvalidID`, `501` on
  `ErrNoActionResolver` / `ErrUnsupportedTriggerType`. Tests cover the
  noop happy path (built-in dispatcher), wasm + RunInTx commit (mutation
  visible after commit), wasm + RunInTx rollback on `Success=false`
  (mutation reverted), webhook (no tx handle threaded), dispatcher
  returning a Go error (500 bubble), action-not-found (404),
  record-not-found (404), invalid id (400), no resolver wired (501) and
  unknown trigger type (501). New errors: `ErrActionNotFound`,
  `ErrNoActionResolver`, `ErrUnsupportedTriggerType` — wired through
  `handler.handleError` so the action endpoint shares the existing CRUD
  status mapping.
- **`dynamic.Service` emits canonical CRUD events post-commit.** Every
  `Create / Update / Delete` routed through the dynamic engine now publishes
  `<addonKey>.<model>.<created|updated|deleted>` on the in-process
  `events.Bus`, with payload `*dynamic.CanonicalEvent`
  (JSON shape `{id, before?, after?}`). `created` carries `{id, after}`,
  `updated` carries `{id, before, after}` (snapshot loaded before the input
  merge), `deleted` carries `{id, before}` (best-effort snapshot — `before`
  is `nil` if the row was already gone or out of tenant scope at publish
  time). Wired via two new optional `dynamic.Config` fields:
  `Bus dynamic.Publisher` (`*events.Bus` satisfies the interface; an
  internal `Publisher` interface decouples `dynamic` from `events` to avoid
  a `dynamic → events → security → bundle → dynamic` cycle) and
  `AddonKeyForModel func(ctx, model) string` (returns the addon owner of a
  model; defaults to `"kernel"` for core models). Apps that do not wire a
  `Bus` keep the previous behaviour — the publish step is a no-op. Bus
  errors are swallowed because the DB has already committed; the bus logs
  failures itself. `BulkExport / Import` paths in
  `dynamic/handler_export.go` do **not** route through `Service.Create` and
  therefore do not emit events — subscribers that need to track imported
  rows must subscribe to the bulk handler separately. Tests cover happy-path
  fan-out (`TestEvents_FanOut`), no-bus no-op (`TestEvents_NoBusIsNoop`),
  and the default `kernel` namespace fallback
  (`TestEvents_DefaultAddonKeyKernel`).
- **`metacore_host.db_query` host import (WASM ABI v1.1, runtime/wasm).**
  Read-only SQL surface for in-process addons. Each call opens a transaction,
  issues `SET LOCAL search_path TO addon_<key>, public`, runs a single
  `SELECT` (or `WITH … SELECT`), and returns the kernel `{success, data, meta}`
  envelope to the guest. Mutations / multi-statement payloads /
  `information_schema` lookups are rejected at the host layer. Capability
  enforcement runs through `security.Enforcer.CheckCapability(addonKey,
  "db:read", "addon_<key>.*")`. Wired via two new optional `Host` setters:
  `WithDB(*gorm.DB)` and `WithEnforcer(*security.Enforcer)`. Tests cover the
  happy path, mutation rejection, multi-statement rejection, introspection
  rejection, capability denial, driver error rollback, typed args, and
  literal-quoted keywords with `sqlmock`.

### Removed

- **`flow` package — extracted to consumer (link).** The workflow DAG engine
  was domain-specific to link's conversation routing (no other host imported
  it). Cross-repo recon confirmed link was the only consumer; the engine is
  now part of `link/backend/internal/flow` (asteby-hq/link#129). Hosts that
  need a similar primitive should fork from link or implement their own.
  **Breaking change** — consumers upgrading past this version must remove
  any import of `github.com/asteby/metacore-kernel/flow`.

---

## [0.2.0] - 2026-04-24

Major feature release. Consolidates the second wave of ecosystem migration:
anything two or more apps were reimplementing is now owned by the kernel.

### feat(dynamic): Options + Search

- `Service.Options(ctx, user, OptionsQuery) *OptionsResult` and
  `Service.Search(ctx, user, SearchQuery) []Option` replace the
  hand-rolled handlers every app kept in `backend/handlers/options.go`
  and `backend/handlers/search.go`.
- Configurable via `OptionsConfigResolver`, `SearchConfigResolver`,
  `ModelResolver` and `SearchMatchClause` hooks. Default matcher is
  portable (`<col> LIKE ?`); Postgres apps override with
  `unaccent(<col>) ILIKE unaccent(?)`.
- `Handler.MountOptions(r)` exposes `/options/:model` and `/search/:model`
  with the same response envelope legacy handlers returned.
- Option projection DTO (id/value/label/name/description/image/color/icon)
  unified so `DynamicSelect` frontend components consume one shape.
- Model lookup falls back to `gorm.Statement.Parse` when a model does
  not override `TableName()` — no more forcing every gorm model to
  implement `modelbase.ModelDefiner`.

### feat(modelbase): SearchConfig / OptionsConfig types

- `SearchConfig`, `OptionsConfig`, `FieldOptionsConfig` and
  `StaticOption` now live in `modelbase` alongside `TableMetadata`,
  `ModalMetadata`, `FieldDef`, `ActionDef` and friends. Apps alias them
  the same way — `type SearchConfig = modelbase.SearchConfig` — and
  drop their parallel struct definitions.
- Re-exported from `kernel/dynamic` for service callers that prefer the
  behavioural package path.

### feat(httpx): framework-agnostic context extraction

- New `kernel/httpx` package with `ContextLookup` interface (single
  `Locals(key string) any` method) + `ExtractOrgID`, `ExtractUserID`
  and a reflection-based `GetFieldValue`. Apps plug their framework via
  a minimal adapter (`fiberLookup{c}.Locals`) and drop ~60 LOC of
  duplicated extraction helpers.

### feat(push): BroadcastToOrg + OnExpiredEndpoint hook

- `Service.BroadcastToOrg(ctx, tenantID, TenantResolver, Payload)`
  drives concurrent fanout when the resolver returns org-scoped
  subscriptions; apps stop reimplementing WaitGroup loops.
- `Config.OnExpiredEndpoint` hook fires when the provider returns
  404/410, replacing the legacy per-app post-Send `isExpiredEndpoint`
  check that never actually fired (status was returned separately from
  the error). Soft-delete semantics are now the app's choice.
- `IsExpiredStatus(status int) bool` exported helper.

### feat(strings): TitleCase helper

- New `kernel/strings` package with `TitleCase`, replacing a 96-LOC
  `utils/helpers.go` that was byte-for-byte identical across multiple
  host applications.

### feat(migrations): AutoMigrate + toposort + reset

- `AutoMigrate(db, models)` two-pass FK-safe migration,
  `AutoMigrateSorted(db, map)` with topological sort by `foreignKey:`
  gorm tags, `TopoSort(map) []any` exposed for inspection, and
  `ResetDatabase(db)` DESTRUCTIVE drop-all (Postgres CASCADE / SQLite
  per-table). All library-only, CLI-invoked from the app — never at
  boot time.
- Apps' `cmd/seed/main.go` shrinks by ~60% after adoption.

### docs(architecture): Law 0

- Codifies the criterion for kernel vs SDK vs app: "would a fresh
  e-commerce/CRM/SaaS app need this on day one?" Yes → kernel.
  "Nice to have" → SDK. "Only this app" → app.

---

## [0.1.0] - 2026-04-17

### feat(migrations): configurable Dialect field

- `Runner` now has a `Dialect goose.Dialect` field. Defaults to
  `goose.DialectSQLite3` when zero-value for full backward compatibility.
- Consumers can set `Runner{Dialect: goose.DialectPostgres}` without any
  other change.
- New unit test `TestRunnerDialect_SQLite3Explicit` covers explicit dialect.
- New integration test `TestRunnerDialect_Postgres` (build tag `integration`,
  skipped unless `TEST_POSTGRES_DSN` is set) covers a real Postgres round-trip.

### feat(log): net/http HTTPMiddleware

- Added `log.HTTPMiddleware(logger *slog.Logger) func(http.Handler) http.Handler`
  for chi / net/http consumers. Mirrors FiberMiddleware behaviour:
  reads/generates `X-Request-ID`, injects child logger via `WithLogger`, logs
  method/path/status/duration/request_id after each request.
- Package docstring updated to note Fiber and net/http middlewares coexist.
- New unit tests in `log/http_middleware_test.go`.

### feat(metrics): net/http HTTPMiddleware

- Added `metrics.HTTPMiddleware(reg *Registry) func(http.Handler) http.Handler`
  for net/http consumers. Increments `http_requests_total` and observes
  `http_request_duration_seconds` exactly like FiberMiddleware.
- Package docstring updated.
- New unit tests in `metrics/http_middleware_test.go`.

### feat(auth): extensible JWT claims (Option B)

- Added `GenerateTokenWithClaims(claims jwt.Claims, secret []byte, ttl time.Duration) (string, error)`
  and `ValidateTokenWithClaims(token string, secret []byte, claims jwt.Claims) error`
  for domain-specific claim structs (e.g. marketplace Plan/Features).
- Default `Claims` struct and `GenerateToken`/`ValidateToken` are unchanged —
  zero breaking changes.
- Package docstring documents the custom-claims pattern.
- New tests: roundtrip, empty secret, wrong secret, missing token with custom claims.

### feat(migrations): versioned runner replacing AutoMigrate

- New `migrations/` package with `Runner` struct exposing `Up`, `UpTo`, `Down`,
  and `Status` methods backed by `pressly/goose v3` with an embedded `fs.FS`
  source — migration SQL is compiled into the binary.
- `migrations.Migration` struct for version/name/applied introspection.
- Initial SQL migrations for all kernel-owned tables: `users`, `organizations`,
  `webhooks`, `webhook_deliveries`, `push_subscriptions`,
  `metacore_installations` (files under `migrations/sqlfiles/`).
- `AppConfig.RunMigrations bool` in `host`: when `true`, `NewApp` calls
  `Runner.Up` instead of GORM `AutoMigrate`; the old path is retained as a
  deprecated fallback for backward compatibility.
- New dependency: `github.com/pressly/goose/v3 v3.27.0`.

### feat(log): structured slog logger + Fiber middleware

- New `log/` package: `log.New(opts)` returns `*slog.Logger` with JSON (production)
  or text (dev) handler selected via `log.Format`; `log.Default()` convenience
  constructor for zero-config production use.
- `log.WithLogger(ctx, l)` / `log.FromContext(ctx)` propagate the request-scoped
  logger through `context.Context`; falls back to `slog.Default()` if absent.
- `log.WithRequestID`, `log.WithUserID`, `log.WithOrgID` attach standard attrs to
  a child logger.
- `log.FiberMiddleware(logger)` Fiber handler: generates/reads `X-Request-ID`,
  injects child logger into `c.Locals("logger")` and `c.UserContext()`, and logs
  every request with method, path, status, duration, and request_id on completion.
- `log.FromFiberCtx(c, fallback)` retrieves the injected logger from Fiber context.
- `AppConfig.Logger *slog.Logger` added to `host.AppConfig`; auto-initialized to
  `log.Default()` if nil.

### feat(metrics): Prometheus registry + /metrics endpoint

- New `metrics/` package: `metrics.NewRegistry()` returns a `*Registry` with a
  private `prometheus.Registry` and pre-registered metrics:
  `http_requests_total` (counter, labels: method/path/status),
  `http_request_duration_seconds` (histogram, labels: method/path),
  `ws_connections` (gauge), `webhook_deliveries_total` (counter, label: status),
  `push_sends_total` (counter, label: status). Go runtime + process collectors included.
- `metrics.FiberMiddleware(reg)` increments counters and observes latency per request.
- `metrics.Handler(reg)` exposes the registry at `/metrics` in Prometheus text format.
- `AppConfig.EnableMetrics bool` added to `host.AppConfig`; when true, mounts the
  middleware and `GET /metrics` handler via `host.App.Mount()`.
- Added `github.com/prometheus/client_golang v1.23.2` to `go.mod`.

### feat(push): real AES128GCM encryption and proper VAPID JWT

- `push.Service.Send` now performs full RFC 8291 payload encryption (HKDF +
  AES-GCM) and signs the Authorization header with a proper ES256 VAPID JWT
  (RFC 8292).  When no VAPID private key is configured the method falls back to
  plain JSON delivery, preserving backwards compatibility for tests.
- New `push/crypto.go` package-private helper: `encryptPayload` implements the
  `aes128gcm` content-encoding used by all modern push services.
- `push.GenerateVAPIDKeys` migrated to `crypto/ecdh`; the public key is now
  the canonical 65-byte uncompressed P-256 point browsers expect from
  `PushManager.subscribe`.
- `push.Payload` extended with `Image`, `Actions []Action`, `Vibrate`,
  `Silent`, `Renotify` — matching the full Web Notification API surface
  required by typical host applications.
- New `push.Action` type in `models.go`.
- New unit tests: `TestGenerateVAPIDKeys`, `TestVAPIDJWT`, `TestEncryptPayload`
  (all in `push/crypto_test.go`).
- **Decision**: completed `push/` in-place — no separate `webpush/` package
  needed.  The existing package already had VAPID key-gen, subscribe/unsubscribe,
  handler and service tests; only the crypto layer was missing.

### feat(ws): hub confirmed generic; SendConditional added

- `ws.Hub` already used `MessageType string` (not a hardcoded enum), so each
  app can declare its own message-type constants without any kernel change.
  This was confirmed correct and documented in the package-level docstring.
- Added `Hub.SendConditional(userID, predicate, primary, fallback)`: delivers
  different messages to a user's connections based on a per-connection
  predicate.  This is the generic equivalent of a conversation-aware
  "smart broadcast" — the predicate receives `Client.Context` (any), which
  apps set via `Client.SetContext(v any)`.
- Added `Client.Context any` field + `SetContext` / `GetContext` helpers
  (mutex-protected) for per-connection app state.
- `Hub.SendToUsers([]uuid.UUID, msg)` is the generic equivalent of an
  org-scoped broadcast — callers query their own DB for user IDs and pass
  the slice; the hub stays ORM-free.
- `OnNotification` hook covers notification persistence (the kernel delegates
  it; hosts handle persistence inline against their own models).
- Keepalive: `client.go` ping/pong with 60 s pong-wait + (54 s) ping-period
  matches typical browser-friendly defaults.
- **Coverage verdict**: the kernel ws hub covers all routing patterns host
  applications typically require (user routing, batch/org broadcast,
  keepalive, custom message types, persistence hook, conditional routing).

### Stable packages (no API changes this cycle)

`modelbase`, `metadata`, `permission`, `dynamic`, `query`, `webhooks`,
`security`, `host`, `installer`, `lifecycle`, `navigation`, `runtime/wasm`.

---

## [v0.2.0-alpha.1] — previous release

_(see git tags for history)_
