# customerpush: Web Push del cliente final de la tienda

Paquete nuevo `github.com/asteby/metacore-kernel/customerpush` (aditivo, minor). Solo stdlib + `push` (transporte VAPID/aes128gcm ya existente) + `netguard` + `redact`. El almacenamiento es del host (interfaces `Store` y `Ledger`; `MemoryStore` para pruebas).

## Por que no se reutiliza `push.Service.Subscribe/Unsubscribe`

`push.Service.Subscribe` hace upsert por endpoint y REASIGNA el dueno (`existing.UserID = userID`); `Unsubscribe` borra por endpoint sin comprobar dueno. Con cuentas de cliente, quien conozca un endpoint podria secuestrar o borrar la suscripcion de otra persona. `customerpush` no toca `push_subscriptions`: solo usa `push.Service.SendDetailed` mediante la interfaz `Sender`.

## API

```go
svc := customerpush.New(customerpush.Config{Store: st, Ledger: st, Sender: kernelPushSvc, Logf: log.Printf})

// sess sale de una X-Customer-Token YA validada por el host (org + cuenta).
sub, err := svc.Subscribe(ctx, customerpush.Session{OrganizationID: org, AccountID: acct}, customerpush.Input{...})
err = svc.Unsubscribe(ctx, sess, endpoint, rateKey)
rep, err := svc.Deliver(ctx, sess, customerpush.Message{
    Kind: customerpush.KindTransactional, DedupeKey: "order-123-shipped", Tag: "order-123",
    OrderRef: "123", Title: "...", Body: "...", URL: "/orders/123"})
n, err := svc.PurgeAccount(ctx, org, acct) // cuenta borrada
n, err = svc.PurgeStale(ctx)                // retencion
```

| Regla | Comportamiento |
|---|---|
| Sesion | `Subscribe`/`Unsubscribe`/`Deliver` exigen `Session` con organizacion y cuenta: `ErrUnauthenticated`. |
| Dueno | Un endpoint ya registrado con otra cuenta u otra organizacion: `ErrEndpointOwned`. El mismo dueno lo refresca y reactiva. |
| Dispositivo compartido | La URL del endpoint sola no basta: solo quien presenta ademas el `p256dh` Y el `auth` guardados (secretos del navegador, comparacion en tiempo constante) reasigna la fila; el consentimiento NO se hereda (se reinicia). Con una sola de las dos llaves, `ErrEndpointOwned`. |
| Baja | Solo borra si la sesion es la duena; ausente, ajeno o de otra org dan el mismo `ErrNotFound`. |
| Endpoint | HTTPS, host en `DefaultPushHosts` (FCM, Mozilla, Apple, WNS) o `Config.Hosts`, sin credenciales, puerto 443, sin IP literal ni sufijos internos (`netguard`). Se revalida en `Deliver` antes de cada `Send` (una fila previa o alterada se desactiva y no se usa). Enviar siempre con un `http.Client` de `netguard.NewClient` (DNS rebinding). |
| Llaves | `p256dh` = punto P-256 sin comprimir (65 bytes), `auth` = 16 bytes. |
| Consentimiento | `Subscribe` exige `ConsentTransactional`; marketing se concede, y se retira cuando deja de pedirse. `Deliver` promo exige `ConsentMarketingAt`. |
| Rate limit | `Limiter` por cuenta y por `RateKey` (hash puesto por el host; NUNCA se guarda). Defecto 20/h. |
| Tope de dispositivos | `MaxPerAccount` (10): se desactivan los mas viejos. |
| `DedupeKey` vs `Tag` | `DedupeKey` (obligatorio) identifica el HECHO ("order-123-shipped") y gobierna el dedupe por (suscripcion, DedupeKey); nunca llega al navegador. `Tag` (opcional) solo agrupa/reemplaza notificaciones en pantalla. Ambos <= 128 y `OrderRef` <= 64, alfabeto `[A-Za-z0-9_.:-]`; si no, error PERMANENTE (`ErrInvalidMessage`). |
| Errores permanentes | `IsPermanent(err)`: `ErrInvalidKind`, `ErrInvalidMessage`, `ErrInvalidURL`, `ErrPayloadTooLarge`. Una cola no debe reintentarlos. |
| Tamano | Se mide el JSON SERIALIZADO (`<`, `>` y `&` ocupan 6 bytes) contra 3500 bytes; se recorta el cuerpo y luego el titulo; si la URL sola no cabe, `ErrPayloadTooLarge`. Un 413 del servicio de push es permanente (`Report.Dropped`, sin reintento). |
| Topes (atomicos con el claim) | `Ledger.Claim(entry, caps)` hace dedupe + conteo de topes + insercion como UN paso. Transaccionales: `TransactionalPerOrderHour` (6) por suscripcion y pedido, y `TransactionalPerAccountDay` (20) por CUENTA y dia (avisos distintos, sin importar dispositivos, pedido ni llave: no se esquiva cambiando `OrderRef`/`DedupeKey`). Promo (fase 2): 1 por `PromoInterval` (72 h) por suscripcion y ventana silenciosa `QuietStart`-`QuietEnd` por zona del mercado (`Deferred` + `NotBefore`; los transaccionales la ignoran). |
| TTL y urgencia | Transaccional: TTL 24 h, urgency `high`. Promo: TTL 12 h, urgency `low`. Se pasan en `push.Payload.TTL/Urgency` (no se serializan). |
| Limpieza | 404/410: `is_active=false`. 401/403: `AuthFailLimit` (3) seguidos y `AuthFailMinSpan` (24 h). |
| Disyuntor | Si >= 80% de los ultimos 20 envios son 401/403 es falla del servidor (VAPID, reloj): no se penaliza a nadie, se LIBERA el claim y `Deliver` devuelve error (reintento de la cola); el aviso no se pierde. El estado vive en la memoria de cada proceso (cada replica juzga por lo que ella vio; es conservador y no requiere almacen compartido). |
| Razon de rechazo | `push.Service.SendDetailed` devuelve `Result{Status, Reason}`: el cuerpo de la respuesta (acotado a 512 B, sin controles, pasado por `redact`, <= 200 caracteres) explica p. ej. el 403 de Apple. `Report.LastReason` y `Config.Logf` lo exponen; nunca incluyen endpoint ni llaves. |
| Retencion | `PurgeAccount` (cuenta borrada) borra todos sus dispositivos y su libro. `PurgeStale`: inactivas con >30 dias (`InactiveRetention`) o sin senal de vida en >90 dias (`NoSuccessRetention`; senal = `last_success_at`, o `created_at`). El host las programa. |
| Sin PII | El payload se arma con campos explicitos (`kind`, `order_ref`, `lang`), titulo/cuerpo pasan por `redact` (correo, telefono, tarjeta) y se acotan; la URL debe ser ruta relativa. No se guarda IP ni User-Agent (solo `ua_class`). |

## Aviso para quien construya el `push.Service` del host

`push.New` exige `DB` y, ante 404/410, su comportamiento por defecto hace `Unsubscribe` sobre `push_subscriptions`. Pase `OnExpiredEndpoint` como no-op: `customerpush` desactiva sus propias filas.

## Cambios aditivos en `push`

`Payload.TTL` y `Payload.Urgency` (`json:"-"`; cero = 86400 / `high`, como siempre) y `Service.SendDetailed`/`Result`. `Send` conserva firma y comportamiento.

## Pruebas

`customerpush/customerpush_test.go` y `push/send_detailed_test.go`: secuestro con otra cuenta/organizacion falla; reasignacion solo con prueba de posesion (y no con media prueba); baja ajena falla; 404/410 desactiva; DedupeKey separado de Tag; mensajes invalidos permanentes; tamano serializado; 413 permanente; tope diario por cuenta no se esquiva y el claim es atomico bajo concurrencia; falla de servidor libera el claim y reintenta; endpoint almacenado se revalida; TTL/urgency por tipo; razon de rechazo; purga por cuenta y por retencion.
