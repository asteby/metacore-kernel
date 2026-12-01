// Package customerpush es la capa de Web Push del CLIENTE FINAL de una tienda
// (PWA de la storefront): suscripciones propias, entrega con topes y limpieza
// de endpoints muertos. Paquete nuevo, solo stdlib + `push` (el transporte
// VAPID/aes128gcm que ya existe) + `netguard` + `redact`; aditivo.
//
// # Por que NO reutiliza push.Service.Subscribe / Unsubscribe
//
// El Subscribe del personal (push/service.go) hace upsert por endpoint y
// REASIGNA el dueno (existing.UserID = userID), y su Unsubscribe borra por
// endpoint sin comprobar dueno. Con cuentas de cliente eso permitiria a quien
// conozca un endpoint secuestrar o borrar la suscripcion de otra persona. Este
// paquete NO toca la tabla push_subscriptions ni esos metodos; solo reutiliza
// push.Service.Send (cifrado + JWT VAPID) a traves de la interfaz Sender.
//
// # Reglas
//
//   - Subscribe exige una Session valida (organizacion + cuenta); la
//     autenticacion de la sesion la hace el host y llega ya resuelta.
//   - Un endpoint ya registrado con OTRO dueno (otra cuenta u otra
//     organizacion) se rechaza (ErrEndpointOwned); el mismo dueno lo refresca.
//   - Unsubscribe solo borra si la sesion es la duena (ErrNotFound en otro caso,
//     igual que si no existiera: sin oraculo de existencia).
//   - El endpoint debe ser HTTPS de un servicio de push conocido (FCM, Mozilla,
//     Apple, WNS), sin credenciales, puerto 443 y sin IP literal (SSRF).
//     Ademas el host debe enviar con un http.Client de netguard.NewClient.
//   - No se guarda IP ni User-Agent: solo una clase gruesa (ios, android...).
//   - Entrega: consentimiento por tipo, dedupe (tag, suscripcion), tope de
//     transaccionales por pedido/hora, ventana silenciosa y tope de 1 promo/72 h
//     (fase 2), 404/410 desactivan, 401/403 repetidos desactivan con disyuntor.
//   - El payload sale solo de campos explicitos y pasa por redact (correo,
//     telefono, tarjeta); la URL de apertura debe ser una ruta relativa.
//
// El almacenamiento es del host: Store y Ledger son interfaces. MemoryStore
// las implementa para pruebas y para hosts sin base.
package customerpush
