# Resolución de sucursal en el gateway público (`apiroute.BranchResolver`)

Contrato para hosts. Las rutas WASM de tienda (`storefront_*`) llegan por
`runtime/apiroute`; hasta ahora el gateway solo conocía el **mercado**
(`MarketResolver`). Este mecanismo, aditivo y simétrico, le da la
**sucursal** de la petición. El mercado se retira después: ambos conviven.

## Qué añade

| Pieza | Detalle |
|---|---|
| `apiroute.Branch{ID, Code, OrgID}` | Sucursal tal como la lleva el gateway. `ID` es obligatorio (un `Code` sin `ID` no es sucursal: 500). `OrgID` es opcional, no viaja al envelope y, si el host lo llena, el gateway rechaza sucursales de otra organización. `IsZero()` = ninguna. |
| `Principal.Branch` | Un token/sesión ya atado a una sucursal la conserva (no se re-escopa por dominio). Si la petición además trae selector, se resuelve y debe ser esa misma sucursal (por ID); si no, `ErrDestinationMismatch`. |
| `Inbound.Destination` | Selector de destino **opaco** (valor de una cabecera o un prefijo de ruta). El kernel no lo interpreta. |
| `BranchResolver` / `BranchResolverFunc` | `ResolveBranch(ctx, orgID, host, selector) (Branch, error)`. Lo implementa el host sobre su registro (`org_domains.branch_id`, `org_domain_paths`). |
| `WithBranchResolver(r)` | Opción del `Gateway`. |
| `WithDestinationHeader(name)` | Opción del adaptador Fiber: qué cabecera llena `Inbound.Destination`. Por omisión apagada. Con prefijo de ruta (`/us/...`) el host o la tienda lo traduce a esa cabecera antes de llegar al gateway; sin Fiber, llena `Inbound.Destination` al llamar `Gateway.Handle`. El adaptador añade esa cabecera a `Vary` (fusionada con la del handler). |
| `Request.Branch` (`"branch": {"id","code"}`) | En el envelope de la ruta WASM, junto a `market`. Ausente si no hay sucursal. |
| `ErrDestinationUnknown` | 404 `destination_not_found`. |
| `ErrDestinationInactive` | 409 `destination_inactive`. |
| `ErrDestinationMismatch` | 409 `destination_mismatch`: el selector explícito no es la sucursal a la que está atada la credencial. |

## Contrato del resolver

El gateway lo llama después de resolver la organización y antes de comprobar
que el addon esté habilitado, cuando hay dominio o selector y, o bien
`Principal.Branch` está vacío, o bien trae sucursal **y** la petición manda un
selector explícito (ver punto 8).

1. Sucursal activa: devolverla con `nil`.
2. Sin sucursal aplicable y **sin selector**: `Branch{}` y `nil` (nivel
   organización, como hoy).
3. Destino desconocido: `ErrDestinationUnknown` (puede ir envuelto con `%w`).
4. Destino existente pero no activo: `ErrDestinationInactive`.
5. Cualquier otro error: 500 `internal`; el detalle no sale al cliente.
6. `Branch{}` con `nil` **habiendo selector** el kernel lo trata como
   `ErrDestinationUnknown`. Un destino explícito nunca cae en silencio a otro
   (ni al destino por omisión del dominio).
7. **Organización.** La sucursal devuelta DEBE pertenecer a `orgID`: un
   selector o dominio de otra organización devuelve `ErrDestinationUnknown`,
   nunca la sucursal ajena. El kernel no ve el registro del host, así que solo
   puede comprobarlo si el resolver rellena `Branch.OrgID` (entonces una
   sucursal de otra organización responde 404 `destination_not_found`); sin
   `OrgID` la garantía es del host. Lo mismo vale para el host que ata un
   token/sesión a una sucursal (`Principal.Branch`): debe atarla a una de
   `Principal.OrgID`; si además declara `OrgID`, el gateway lo contrasta.
8. **Credencial atada + selector.** Con `Principal.Branch` fijado y un
   `Inbound.Destination` no vacío (y resolver configurado), el selector se
   resuelve igual (puntos 1-7) y su sucursal debe tener el mismo `ID` que la
   atada; si no, 409 `destination_mismatch`. Sin selector se conserva la
   sucursal atada y el resolver no se consulta.
9. **ID obligatorio.** `ID` no puede ser `uuid.Nil`: una `Branch` con solo
   `Code` (resolver o `Principal.Branch`) es un error de configuración del host
   y responde 500, nunca llega al envelope con un id nulo. La comparación del
   punto 8 es por `ID`.

Si falla, el dispatcher no se invoca.

## Compatibilidad

- Sin `WithBranchResolver` el comportamiento es idéntico al anterior (el
  envelope no lleva `branch`; `Inbound.Destination` se ignora).
- `MarketResolver`, `Principal.Market` y `Request.Market` no cambian y se
  resuelven de forma independiente.
- Caché: la respuesta depende del destino. El adaptador Fiber con `WithDestinationHeader` añade esa cabecera a `Vary` por sí mismo; el host sigue incluyendo el dominio (y el selector, si lo lee por otra vía) en la clave/`Vary` de su caché de borde.
- Los hosts que no fijan `Principal.Branch` ni configuran resolver no notan
  nada.

## Ejemplo (host)

```go
gw := apiroute.NewGateway(router, dispatcher,
    apiroute.WithDomainResolver(domains),
    apiroute.WithBranchResolver(apiroute.BranchResolverFunc(
        func(ctx context.Context, org uuid.UUID, host, sel string) (apiroute.Branch, error) {
            d, err := registry.Destination(ctx, org, host, sel) // org_domains / org_domain_paths
            switch {
            case errors.Is(err, registry.ErrNotFound):
                return apiroute.Branch{}, apiroute.ErrDestinationUnknown
            case errors.Is(err, registry.ErrInactive):
                return apiroute.Branch{}, apiroute.ErrDestinationInactive
            case err != nil:
                return apiroute.Branch{}, err
            }
            return apiroute.Branch{ID: d.BranchID, Code: d.BranchCode, OrgID: d.OrgID}, nil
        })))
apiroute.NewHandler(gw, resolvePrincipal, apiroute.WithDestinationHeader("X-Storefront-Destination")).
    Mount(app.Group("/api/gw"))
```

Pruebas: `runtime/apiroute/gateway_test.go` (`TestGateway_Branch*`) y
`fiber_test.go` (`TestHandler_DestinationHeader`, `TestHandler_DestinationHeaderVary`).
