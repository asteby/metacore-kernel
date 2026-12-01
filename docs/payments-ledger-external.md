# Libro de pagos: pagos externos, sucursal y evento `commerce.payments.updated`

Fase 1 del libro único de pagos (`payments/ledger`). Todo es **aditivo y retrocompatible**: un host que no usa nada de esto ve el mismo comportamiento, salvo dos endurecimientos de estados monótonos (abajo). El libro sigue siendo el único escritor de `commerce_payments`, `commerce_refunds` y `commerce_payment_events`; los proveedores reportan con `payments.observe`, y un pago iniciado FUERA del libro entra con `payments.charge.record`.

## Sucursal y dueño de datos

`commerce_payments` y `commerce_refunds` ganan dos columnas `uuid` **nullable, sin default**: `branch_id` y `data_owner_id` (en Postgres, `ADD COLUMN IF NOT EXISTS`: solo catálogo, sin reescribir la tabla).

- Índices **parciales** (`WHERE branch_id IS NOT NULL`): `(organization_id, branch_id, created_at)` en pagos y reembolsos, y `(organization_id, data_owner_id)` en pagos. Nacen vacíos, así que crearlos no bloquea escrituras.
- `Migrate` es idempotente; en Postgres corre bajo el candado asesor de siempre y con `SET LOCAL lock_timeout = '5s'` (`ledger.MigrateLockTimeout`): si una transacción larga retiene la tabla, el arranque falla y se reintenta en vez de encolar el `ALTER` delante de todos los cobros. En SQLite añade las columnas que falten.
- **Hosts con `SkipMigrate`** (esquema propio): copien de `ledger.Schema("postgres")` los `ALTER TABLE ... ADD COLUMN IF NOT EXISTS` y los tres índices nuevos antes de actualizar el kernel.
- Sellado: el campo explícito (`BranchID`, `DataOwnerID` en `ChargeRequest` / `ExternalPayment`, o `branch_id` / `data_owner_id` en el contrato) gana; si falta, el libro lee el contexto con los helpers que el kernel ya tiene: `dynamic.BranchIDFromContext` y `dynamic.OwnerScopeFromContext` (solo en modo `tenant`, el dueño de escritura). Sin valor, queda `NULL`: el libro no inventa ninguno. Los reembolsos heredan los del pago. `payments.Payment` y `payments.Refund` exponen `branch_id` / `data_owner_id` (`omitempty`).

## `RecordExternal` / `payments.charge.record`

```go
func (l *Ledger) RecordExternal(ctx context.Context, org uuid.UUID, req ExternalPayment) (ExternalResult, error)
```

Registra un pago que ya existe en otro sistema. **Nunca llama al proveedor ni mueve dinero.**

- Idempotente por `(organization_id, provider, provider_ref)` y por `(organization_id, provider, idempotency_key)` (por defecto `external:<provider_ref>`). `INSERT ... ON CONFLICT DO NOTHING`: N llamadas concurrentes son una fila; las demás devuelven el pago existente con `replay: true`, **sin modificarlo**. Los cambios posteriores llegan por `Observe`.
- Mismo `provider_ref` o llave con otro monto, otra moneda u otro `provider_ref` → `idempotency_conflict`.
- Dinero por fila: moneda ISO 4217, monto positivo cuantizado a los decimales de **su** moneda (`payments.MinorUnits`: JPY 0, MXN 2, KWD 3), reembolsado coherente con el estado (`Payment.Validate`). Sin conversión.
- Estado: uno de los 11 normalizados (`status`), o la palabra del proveedor en `provider_status`, mapeada con `payments.NormalizeProviderStatus` (tabla abajo). Una palabra desconocida se **rechaza** (`invalid_input`), no se adivina. `Config.StatusAliases[provider]` la afina por proveedor.
- Autorización: el host (`Caller == ""`) es de confianza; un guest debe ser el propio proveedor y proveer alguna capacidad `commerce.payments.*` (misma regla que `Observe`). Nadie más puede afirmar que entró dinero.
- Publica `commerce.payments.updated` con `change = recorded` y **nunca** `commerce.payments.confirmed`: espejar un pago que otro flujo ya confirma no debe disparar esa confirmación dos veces. Si el pago capturado trae `document_total` y cubre el documento, cierra el hold como cualquier pago.
- Contrato host `payments.charge.record` (consulta). Entrada: `document_type`, `document_id`, `channel`, `provider`, `provider_ref`, `amount`, `currency` (requeridos), `status` | `provider_status`, y opcionales `idempotency_key`, `order_ref`, `session_id`, `device_id`, `document_total`, `amount_refunded`, `fee`, `net_amount`, `method`, `installments`, `card`, `cash`, `seller`, `test_mode`, `paid_at`, `occurred_at`, `branch_id`, `data_owner_id`, `source`. Salida: `{payment, replay?}`.

### Mapeo de estados de proveedor (por defecto)

| Estado normalizado | Palabras |
|---|---|
| `pending` | pending, created, new, open, processing, in_process, unpaid, requires_payment_method, requires_confirmation, waiting_payment |
| `requires_action` | requires_action, action_required, requires_authentication |
| `authorized` | authorized, requires_capture |
| `paid` | paid, succeeded, success, approved, captured, completed, complete, settled |
| `failed` | failed, rejected, declined, refused, error |
| `cancelled` | cancelled, canceled, voided |
| `expired` | expired |
| `refunded` / `partially_refunded` | refunded / partially_refunded, partial_refund |
| `at_device`, `cancelling` | las mismas palabras |

Se normaliza a minúsculas y `-`/espacio a `_`. Contracargos y disputas **no** son un estado del pago (son eventos `kind: dispute`).

## Estados monótonos

`Observe` ya clasificaba contra el estado guardado (`payments.ObserveOutcome`); esta fase cierra dos huecos:

1. Un `refunded` / `partially_refunded` que el proveedor reporta como `paid` o con menos reembolsado es anomalía `refund_reversed`. Antes, una **segunda lectura consistente de conciliación** la aplicaba como corrección auditada (`refunded` a `paid`). Ahora `refund_reversed` está entre las anomalías que nunca se corrigen solas (junto a monto, moneda, `provider_ref`): decide una persona.
2. `amount_refunded = max(guardado, observado)` (exacto, `payments.Max`), y una actualización de reembolso/disputa nunca reescribe `fee`, `net`, `method`, `installments`, `card`, `cash` ni `test_mode`.

`partially_refunded` nunca sustituye a `refunded` (la tabla de transiciones ya lo impedía; hay prueba).

## Evento `commerce.payments.updated` (contrato v1)

`capability.CommercePaymentsUpdated`, registrado con `EventContract.Version = 1` (campo nuevo, `0` = 1; `ContractVersion()`). Dominio reservado `commerce.payments`: solo proveedores de `commerce.payments.*` lo emiten; el host estampa emisor y `branch_id` (el libro pone la sucursal del pago en el contexto con `dynamic.WithBranchID`). Es una **señal**: el suscriptor relee el pago por `payment_id`.

Requeridos: `provider`, `payment_id`, `document_type`, `document_id`, `status`, `change` (`recorded` | `status_changed` | `refund_changed` | `details_changed`), `amount`, `currency`. Opcionales: `organization_id`, `previous_status`, `amount_refunded`, `provider_ref`, `order_ref`, `data_owner_id`, `source`, `occurred_at`. Se emite en cada cambio aplicado de `Observe` (también estados abiertos, que `confirmed` no cubre) y al registrar un pago externo. No se emite al crear con `StartCharge` ni al crear/liquidar reembolsos (fuera de esta fase).

`commerce.payments.confirmed` y `commerce.payments.refund_created` **no cambian** de contrato ni de emisores (hay una prueba de que el payload que publica el libro valida contra el contrato). Los publicadores del libro ahora corren con `recover`: un `Publish` que entra en pánico ya no tumba al libro después del commit.

## Disyuntor (`capability.Breaker`)

Observador, no bloqueador: `Executor.Breaker` (nil por defecto = comportamiento idéntico) recibe cada resultado. Tras `Threshold` fallos consecutivos de salud (`timeout`, `panic`, `invalid_output`, `provider_error`) el proveedor queda *degradado* (`Breaker.Degraded(addon)`); un éxito lo restablece, o pasado `Cooldown` sin fallos queda semiabierto (un solo fallo lo degrada de inmediato). `canceled` y los códigos declarados por el contrato (`not_found`, ...) son respuestas, no caídas. Reloj inyectable (`Breaker.Now`), `OnChange(provider, degraded)` opcional. **No salta llamadas ni cambia resultados**: el host decide qué hacer con el estado.

## Ayudas para adaptadores

`payments.AmountFromMinor(units, currency)` convierte enteros de unidad menor a decimal exacto con la tabla ISO del kernel (`149900` MXN a `1499.00`; JPY a entero).
