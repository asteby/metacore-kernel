# customerpush: Web Push del cliente final de la tienda

Paquete nuevo `github.com/asteby/metacore-kernel/customerpush` (aditivo, minor). Solo stdlib + `push` (transporte VAPID/aes128gcm ya existente) + `netguard` + `redact`. El almacenamiento es del host (interfaces `Store` y `Ledger`; `MemoryStore` para pruebas).

## Por que no se reutiliza `push.Service.Subscribe/Unsubscribe`

`push.Service.Subscribe` hace upsert por endpoint y REASIGNA el dueno (`existing.UserID = userID`); `Unsubscribe` borra por endpoint sin comprobar dueno. Con cuentas de cliente, quien conozca un endpoint podria secuestrar o borrar la suscripcion de otra persona. `customerpush` no toca `push_subscriptions`: solo usa `push.Service.Send` mediante la interfaz `Sender`.

## API

```go
svc := customerpush.New(customerpush.Config{Store: st, Ledger: st, Sender: kernelPushSvc})

// sess sale de una X-Customer-Token YA validada por el host (org + cuenta).
sub, err := svc.Subscribe(ctx, customerpush.Session{OrganizationID: org, AccountID: acct}, customerpush.Input{...})
err = svc.Unsubscribe(ctx, sess, endpoint, rateKey)
rep, err := svc.Deliver(ctx, sess, customerpush.Message{Kind: customerpush.KindTransactional, Tag: "order-123-shipped", OrderRef: "123", Title: "...", Body: "...", URL: "/orders/123"})
```

| Regla | Comportamiento |
|---|---|
| Sesion | `Subscribe`/`Unsubscribe`/`Deliver` exigen `Session` con organizacion y cuenta: `ErrUnauthenticated`. |
| Dueno | Un endpoint ya registrado con otra cuenta u otra organizacion: `ErrEndpointOwned` (el mismo dueno lo refresca y reactiva). |
| Baja | Solo borra si la sesion es la duena; ausente, ajeno o de otra org dan el mismo `ErrNotFound` y no tocan la fila. |
| Endpoint | HTTPS, host en `DefaultPushHosts` (FCM, Mozilla, Apple, WNS) o `Config.Hosts`, sin credenciales, puerto 443, sin IP literal ni sufijos internos (`netguard`). Enviar siempre con un `http.Client` de `netguard.NewClient` (DNS rebinding). |
| Llaves | `p256dh` = punto P-256 sin comprimir (65 bytes), `auth` = 16 bytes. |
| Consentimiento | `Subscribe` exige `ConsentTransactional`; marketing se concede, y se retira cuando deja de pedirse. `Deliver` promo exige `ConsentMarketingAt`. |
| Rate limit | `Limiter` por cuenta y por `RateKey` (hash de IP puesto por el host; NUNCA se guarda). Defecto 20/h. |
| Tope de dispositivos | `MaxPerAccount` (10): se desactivan los mas viejos. |
| Dedupe | `Ledger.Claim` unico por (suscripcion, tag). Un fallo transitorio libera el claim para que el reintento reenvie. |
| Topes | Transaccionales: `TransactionalPerOrderHour` (6) por suscripcion y pedido. Promo (fase 2): 1 por `PromoInterval` (72 h) y ventana silenciosa `QuietStart`-`QuietEnd` por zona del mercado (`Deferred` + `NotBefore`; los transaccionales la ignoran). |
| Limpieza | 404/410: `is_active=false`. 401/403: `AuthFailLimit` (3) seguidos y `AuthFailMinSpan` (24 h); disyuntor: si >= 80% de los ultimos envios son 401/403 es falla del servidor (VAPID, reloj) y no se penaliza a nadie. |
| Sin PII | El payload se arma con campos explicitos (`kind`, `order_ref`, `lang`), titulo/cuerpo pasan por `redact` (correo, telefono, tarjeta) y se acotan; la URL debe ser ruta relativa. No se guarda IP ni User-Agent (solo `ua_class`). |

## Aviso para quien construya el `push.Service` del host

`push.New` exige `DB` y, ante 404/410, su comportamiento por defecto hace `Unsubscribe` sobre `push_subscriptions`. Pase `OnExpiredEndpoint` como no-op: `customerpush` desactiva sus propias filas.

## Pruebas

`customerpush/customerpush_test.go`: suscribir el mismo endpoint con otra cuenta u otra organizacion falla; baja ajena falla; 404/410 desactiva; topes; dedupe; fases promo; SSRF; sin PII; aislamiento por organizacion; disyuntor 401/403.
