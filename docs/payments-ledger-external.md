# Libro de pagos: pagos externos, sucursal y evento `commerce.payments.updated`

Fase 1 del libro único de pagos (`payments/ledger`). Casi todo es **aditivo y retrocompatible**; los cambios de comportamiento que SÍ existen para hosts actuales están en la sección «Cambios de comportamiento» al final. El libro sigue siendo el único escritor de `commerce_payments`, `commerce_refunds` y `commerce_payment_events`; los proveedores reportan con `payments.observe`, y un pago iniciado FUERA del libro entra con `payments.charge.record`.

> **Hueco conocido, fuera de esta fase.** El libro todavía **no es la fuente única de reembolsos**: no hay `RecordExternalRefund`. Un reembolso hecho fuera del libro (panel del proveedor, otro sistema) solo se ve como un `amount_refunded` mayor cuando el proveedor lo reporta con `payments.observe`; no crea una fila en `commerce_refunds`. Se resuelve en un PR aparte.

## Sucursal y dueño de datos

`commerce_payments` y `commerce_refunds` ganan dos columnas `uuid` **nullable, sin default**: `branch_id` y `data_owner_id` (en Postgres, `ADD COLUMN IF NOT EXISTS`: solo catálogo, sin reescribir la tabla).

- Índices **parciales** (`WHERE branch_id IS NOT NULL`): `(organization_id, branch_id, created_at)` en pagos y reembolsos, y `(organization_id, data_owner_id)` en pagos. Son pequeños, pero `CREATE INDEX` (no `CONCURRENTLY`: no puede correr dentro de la transacción de migración) recorre la tabla una vez bajo un candado `SHARE` que **bloquea escrituras mientras dura el recorrido**. `Migrate` solo lo ejecuta si el índice falta (una vez en la vida del esquema). Un host con una tabla muy grande crea los índices a mano con `CREATE INDEX CONCURRENTLY` (mismos nombres y definición que `Schema("postgres")`) y arranca con `SkipMigrate`.
- `Migrate` es idempotente. En Postgres corre bajo el candado asesor de siempre y con `SET LOCAL lock_timeout = '5s'` (`ledger.MigrateLockTimeout`). **No toma ningún candado de tabla cuando ya está al día**: `ALTER TABLE ... ADD COLUMN IF NOT EXISTS` y `CREATE INDEX IF NOT EXISTS` toman el candado antes de comprobar si el objeto existe, así que `Migrate` consulta primero el catálogo (`to_regclass` y `pg_attribute`: sin candado y sin exigir privilegios sobre `information_schema`) y solo ejecuta lo que falta. Si falta algo y otra transacción retiene la tabla, la migración **falla a los 5 s** (el arranque de esa réplica falla y se reintenta) en lugar de encolar el `ALTER` delante de todos los cobros. En SQLite añade las columnas que falten.
- **Hosts con `SkipMigrate`** (esquema propio): copien de `ledger.Schema("postgres")` los `ALTER TABLE ... ADD COLUMN IF NOT EXISTS` y los tres índices nuevos antes de actualizar el kernel.
- Sellado y confianza (`Ledger.resolveTenancy`): el libro NO importa `dynamic`; el host inyecta `Config.Tenancy func(ctx) Tenancy{BranchID, DataOwnerID, Enforced}` y `Config.WithBranch func(ctx, id) ctx` (el paquete `payments/ledger/dyntenancy` los adapta a `dynamic.BranchIDFromContext` / `OwnerScope`: en modo tenant `Enforced=true` y `DataOwnerID = scope.Write`; en modo legacy no sella ni exige nada).
  - Sin valor explícito: se sella con el del llamado; sin tenancy configurado queda `NULL` (el libro no inventa ninguno). Los reembolsos heredan los del pago.
  - Un valor **explícito** (campo `BranchID` / `DataOwnerID` de `ChargeRequest` / `ExternalPayment`, solo desde Go o desde el host) se acepta únicamente si es un uuid **igual al del llamado** o si el host inyectó `Config.TenancyResolver(ctx, org, branchID, ownerID) error` y lo aprueba. En modo tenant (`Enforced`) uno distinto del alcance se rechaza (`forbidden`) aunque el resolver lo aprobara: es la misma regla que `dynamic.ErrOwnerImmutable`.
  - **Modo tenant sin dueño de escritura es `forbidden`** (`tenant scope without write owner`): sellar nada dejaría la fila con `data_owner_id` NULL, invisible para el tenant que la creó (`dynamic` responde `ErrOwnerScopeRequired` en el mismo caso).
  - `Config.TenancyResolver` se consulta **una sola vez** con la pareja `(branchID, ownerID)` que se va a sellar.
  - **Un guest nunca fija `branch_id` ni `data_owner_id`** en `payments.charge.record` (`forbidden`). Es una regla del libro (`RecordExternal` y `StartCharge` con `Caller != ""`), no solo de `HostQuerier`.
  - Un guest (webhook de un proveedor) en una organización **sin `OwnerScope`** (modo legacy o sin tenancy) deja `branch_id` y `data_owner_id` en `NULL`: el host debe rellenarlos (por documento, o con su propio paso) si los necesita. `dyntenancy` adapta `BranchIDFromContext` y `OwnerScope`, pero **no cubre `Config.RequireOwner` de `dynamic`**: un host que lo exige debe validarlo él mismo antes de llamar al libro.
- `payments.Payment` y `payments.Refund` exponen `branch_id` / `data_owner_id` (`omitempty`).

## `RecordExternal` / `payments.charge.record`

```go
func (l *Ledger) RecordExternal(ctx context.Context, org uuid.UUID, req ExternalPayment) (ExternalResult, error)
```

Registra un pago que ya existe en otro sistema. **Nunca llama al proveedor ni mueve dinero.**

- Serializado por documento con `lockDocument`, igual que `StartCharge`: un cobro concurrente lo ve y el hold del documento se cierra de forma consistente.
- Idempotente por `(organization_id, provider, provider_ref)` y por `(organization_id, provider, idempotency_key)` (por defecto `external:<provider_ref>`). `INSERT ... ON CONFLICT DO NOTHING`: N llamadas concurrentes son una fila; las demás devuelven el pago existente con `replay: true`, **sin modificarlo**. Los cambios posteriores llegan por `Observe`. Un replay con otro `status` se registra en el log y responde con el guardado.
- Mismo `provider_ref` o llave con otro monto, otra moneda, otro `document_type`/`document_id`, otro `channel` u otro `provider_ref` → `idempotency_conflict`.
- Dinero por fila: moneda ISO 4217, monto positivo cuantizado a los decimales de **su** moneda (`payments.MinorUnits`: JPY 0, MXN 2, KWD 3), reembolsado coherente con el estado (`Payment.Validate`). Sin conversión. **Un documento se paga en una sola moneda**: registrar (o cobrar con `StartCharge`) en otra moneda distinta de la de los pagos vivos del documento falla con `currency_mismatch` (`Document` y `DocumentPaid` suman montos; sumar MXN con USD no es dinero). Los pagos `failed`/`cancelled`/`expired` no cuentan. En `StartCharge` la comprobación va **después** de la rama de replay por llave: un replay de la misma llave, `already_paid`, `in_progress` y `retry_with_new_key` contestan exactamente como antes; solo un pago **nuevo** en otra moneda es `currency_mismatch`.
- Estado: uno de los 11 normalizados (`status`), o la palabra del proveedor en `provider_status`, mapeada con `payments.NormalizeProviderStatus`. **El mapeo por defecto solo trae palabras inequívocas** (tabla abajo); una palabra ambigua o desconocida se **rechaza** (`invalid_input`), no se adivina. El host declara las suyas por proveedor en `Config.StatusAliases[provider]` (claves normalizadas: mayúsculas, guion y espacio dan igual).
- `x_environment` (`sandbox` | `production`), como `Outcome.XEnvironment`: `sandbox` fuerza `test_mode`; `production` con `test_mode` se rechaza por contradictorio. Los campos libres de `card` (`brand`, `auth_code`, `entry_mode`, `type`) tienen tope de 64 bytes (`payments.MaxCardField`).
- Autorización: el host (`Caller == ""`) es de confianza. Un guest debe ser el propio proveedor y proveer alguna capacidad `commerce.payments.*` (misma regla que `Observe`; sin `Config.IsPaymentsProvider` es `forbidden`), el proveedor sale del campo `provider`/del `Caller`, **nunca de `q.Provider`**, y tiene **la misma confianza que `Observe`**: su `source` se fuerza a `webhook` o `poll`, puede registrar **cualquier estado** (no se exige relectura), y nunca fija sucursal ni dueño. Así un webhook `payment_intent.succeeded` de un checkout iniciado fuera del libro entra **en un solo paso como `paid`**, sin un `pending` falso intermedio. Lo que un guest registrado NO obtiene es un `commerce.payments.confirmed` (siguiente punto). Un pago capturado registrado por un guest cuenta para el documento y cierra el hold igual que uno de `Observe`; el host que no quiera esa confianza no concede el grant `payments.charge.record` al addon.
- Publica `commerce.payments.updated` con `change = recorded` y **nunca** `commerce.payments.confirmed`: espejar un pago que otro flujo ya confirma no debe disparar esa confirmación dos veces. Si el pago capturado trae `document_total` y cubre el documento, cierra el hold como cualquier pago.
- Contrato host `payments.charge.record` (consulta, **`Idempotent: false`**: la llave es opcional y el reintento seguro es repetir la llamada con el mismo `provider_ref`). Entrada: `document_type`, `document_id`, `channel`, `provider`, `provider_ref`, `amount`, `currency` (requeridos), `status` | `provider_status`, y opcionales `idempotency_key`, `order_ref`, `session_id`, `device_id`, `document_total`, `amount_refunded`, `fee`, `net_amount`, `method`, `installments`, `card`, `cash`, `seller`, `test_mode`, `x_environment`, `paid_at`, `occurred_at`, `source`, y solo para el host `branch_id`, `data_owner_id`. Salida: `{payment, replay?}`. Un `grant` `capability:query payments.charge.*` ahora **incluye `record`**: revísenlo al conceder ese comodín a un addon.

### Mapeo de estados de proveedor (por defecto, solo palabras inequívocas)

| Estado normalizado | Palabras |
|---|---|
| `pending` | pending, processing, in_process, unpaid, requires_payment_method, requires_confirmation |
| `requires_action` | requires_action, action_required, requires_authentication |
| `authorized` | authorized, requires_capture |
| `paid` | paid, succeeded, captured |
| `failed` | failed, rejected, declined, refused |
| `cancelled` | cancelled, canceled, voided |
| `expired` | expired |
| `refunded` / `partially_refunded` | refunded / partially_refunded, partial_refund |
| `at_device`, `cancelling` | las mismas palabras |

Se normaliza a minúsculas y `-`/espacio a `_`. **Fuera a propósito** (dependen del proveedor; decláralas en `Config.StatusAliases`): `approved` (Mercado Pago = capturado; PayPal Orders y Square `APPROVED` = solo autorizado), `complete`/`completed`/`success`/`settled` (una Checkout Session de Stripe queda `complete` con `payment_status=unpaid` en un voucher OXXO), `error`, `new`, `open`, `created`. Contracargos y disputas **no** son un estado del pago (son eventos `kind: dispute`).

## Estados monótonos

`Observe` ya clasificaba contra el estado guardado (`payments.ObserveOutcome`); esta fase cierra varios huecos:

1. Un `refunded` / `partially_refunded` que el proveedor reporta como `paid` o con menos reembolsado es anomalía `refund_reversed`. Antes, una **segunda lectura consistente de conciliación** la aplicaba como corrección auditada (`refunded` a `paid`). Ahora `refund_reversed` y `capture_reversed` (un pago capturado que el proveedor da por `failed`/`cancelled`/`expired`) están entre las anomalías que nunca se corrigen solas (junto a monto, moneda, `provider_ref`): reabrirían la deuda del documento e invitarían a cobrar otra vez, decide una persona. `late_capture` (fallido que resulta capturado) **sigue** corrigiéndose en la segunda lectura del job de conciliación: el dinero existe y el proveedor es la fuente de verdad.
2. Un guest no puede hacerse pasar por el job de conciliación: en `payments.observe` el `source` de un guest se fuerza a `webhook` o `poll` (nunca `reconcile`, `staff`, `hint`, `return`), así que no logra una «segunda lectura consistente».
3. `amount_refunded = max(guardado, observado)` (exacto, `payments.Max`), y una actualización de reembolso/disputa nunca reescribe `fee`, `net`, `method`, `installments`, `card`, `cash` ni `test_mode`.
4. Reembolsos parciales en orden invertido: una actualización `kind: refund` cuyo total es menor al guardado (el reembolso 1 llega después del 2) es `Ignore stale`, no anomalía. Una lectura de estado (`kind: payment`) por debajo del total sigue siendo `refund_reversed`. Un `Apply` consistente **limpia** cualquier anomalía previa del pago (antes quedaba pegada para siempre).
5. `partially_refunded` nunca sustituye a `refunded` (la tabla de transiciones ya lo impedía; hay prueba).

## Evento `commerce.payments.updated` (contrato v1)

`capability.CommercePaymentsUpdated`, registrado con `EventContract.Version = 1` (campo nuevo, `0` = 1; `ContractVersion()`). Dominio reservado `commerce.payments`: solo proveedores de `commerce.payments.*` lo emiten; el host estampa emisor y `branch_id` (el libro pone **siempre la sucursal de la fila** en el contexto con `Config.WithBranch`, no la de quien disparó el cambio). Es una **señal**: el suscriptor relee el pago por `payment_id`.

Requeridos: `provider`, `payment_id`, `document_type`, `document_id`, `status`, `change` (`recorded` | `status_changed` | `refund_changed` | `details_changed`), `amount`, `currency`. Opcionales: `organization_id`, `previous_status`, `amount_refunded`, `provider_ref`, `order_ref`, `data_owner_id`, `source`, `occurred_at`. Se emite en cada cambio aplicado de `Observe` (también estados abiertos, que `confirmed` no cubre) y al registrar un pago externo. No se emite al crear con `StartCharge` ni al crear/liquidar reembolsos (fuera de esta fase).

`commerce.payments.confirmed` y `commerce.payments.refund_created` **no cambian** de contrato ni de emisores (hay una prueba de que el payload que publica el libro valida contra el contrato). Los publicadores del libro ahora corren con `recover`: un `Publish` que entra en pánico ya no tumba al libro después del commit.

## Disyuntor (`capability.Breaker`)

Observador, no bloqueador: `Executor.Breaker` (nil por defecto = comportamiento idéntico) recibe cada resultado de cada proveedor. Llaves `BreakerKey{Provider, Capability, Org}`; por defecto solo cuenta el proveedor, y `PerCapability` / `PerOrg` añaden capacidad y organización (un proveedor puede caer en `status` y estar bien en `session`, o fallar solo con las credenciales de una organización). Tras `Threshold` fallos consecutivos de salud (`timeout`, `panic`, `invalid_output`, `provider_error`) la llave queda *degradada* (`Degraded(key)`, `DegradedKeys()`); un éxito la restablece, o pasado `Cooldown` sin fallos queda semiabierta (un solo fallo la degrada de inmediato). `canceled` y los códigos declarados por el contrato (`not_found`, ...) son respuestas, no caídas. Reloj inyectable (`Now`).

- Memoria acotada: una llave sin fallos durante `IdleTTL` (por defecto 1 h, `DefaultBreakerIdleTTL`) se olvida con todo y racha, así que `PerOrg` / `PerCapability` no hacen crecer el mapa sin límite; una llave degradada con `Cooldown <= 0` (hasta que tenga éxito) se conserva mientras siga degradada.
- `OnChange(key, degraded)` corre **asíncrono** (una goroutine; un hook lento o bloqueado jamás frena una llamada de pago) y puede llegar desordenado: úsalo para leer `Degraded`, no como bitácora. Se envía al degradarse y al restablecerse por un éxito mientras seguía degradada; no hay aviso al expirar el `Cooldown` ni en un éxito sobre una llave sana.
- `Executor.Breaker` es la **única** vía de alimentación: el Executor ya reporta cada resultado, así que un host **no** debe llamar `Failure` desde `Executor.OnFailure` (contaría cada fallo dos veces).
- **No salta llamadas ni cambia resultados**: el host decide qué hacer con el estado.

## Ayudas para adaptadores

- `payments.AmountFromMinor(units, currency)` usa la tabla ISO **del kernel**. Los proveedores no siempre coinciden con ISO (Stripe: MGA 0 decimales, ISK y UGX ×100, KWD/BHD/JOD/OMR/TND 3 decimales, CLF 2), así que un adaptador debe usar `payments.AmountFromMinorExp(units, exponent)` con el exponente que **su** proveedor documenta; el libro valida después la cuantización con la tabla del kernel.

## Cambios de comportamiento para hosts existentes

Para quien actualiza el kernel sin tocar nada:

- `Observe` publica **más eventos**: además de `commerce.payments.confirmed` (sin cambios), un `commerce.payments.updated` por cada cambio aplicado. Un suscriptor a `commerce.payments.*` o `*` los recibirá.
- Un reembolso/disputa ya **no reescribe** `fee`, `net`, `method`, `installments`, `card`, `cash` ni `test_mode` de la fila.
- `refund_reversed` y `capture_reversed` **ya no se corrigen solos** con una segunda lectura de conciliación (antes sí podían: `refunded` a `paid`).
- Un `kind: refund` con un total menor al guardado ya no es anomalía (es `stale`); un `Apply` consistente limpia la anomalía previa.
- Un guest en `payments.observe` con `source` distinto de `webhook`/`poll` se trata como `webhook`.
- Un guest con `payments.charge.record` registra cualquier estado (con `source` forzado) y sin `confirmed`; un tenant sin dueño de escritura ya no sella NULL: `forbidden`.
- `StartCharge` y `RecordExternal` rechazan un pago NUEVO en una moneda distinta de la de los pagos vivos del documento (`currency_mismatch`); replays, `already_paid` e `in_progress` no cambian.
- `Migrate` en Postgres falla a los 5 s si necesita un `ALTER`/`CREATE INDEX` y la tabla está retenida (antes esperaba sin límite); si el esquema está al día no toca la tabla.
- El grant `capability:query payments.charge.*` ahora cubre `payments.charge.record`.
- Los campos `card.brand`, `auth_code`, `entry_mode` y `type` están topados a 64 bytes en `RecordExternal` y en `Observe` (un resultado con un campo más largo se rechaza como `invalid_input`).
