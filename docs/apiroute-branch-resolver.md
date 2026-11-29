# Resolución de sucursal en el gateway público (`apiroute.BranchResolver`)

Contrato para hosts. Las rutas WASM de tienda (`storefront_*`) llegan por
`runtime/apiroute`; hasta ahora el gateway solo conocía el **mercado**
(`MarketResolver`). Este mecanismo, aditivo y simétrico, le da la
**sucursal** de la petición. El mercado se retira después: ambos conviven.

## Qué añade

| Pieza | Detalle |
|---|---|
| `apiroute.Branch{ID uuid.UUID, Code string}` | Sucursal tal como la lleva el gateway. `IsZero()` = ninguna. |
| `Principal.Branch` | Un token/sesión ya atado a una sucursal la conserva; el resolver no se consulta. |
| `Inbound.Destination` | Selector de destino **opaco** (valor de una cabecera o un prefijo de ruta). El kernel no lo interpreta. |
| `BranchResolver` / `BranchResolverFunc` | `ResolveBranch(ctx, orgID, host, selector) (Branch, error)`. Lo implementa el host sobre su registro (`org_domains.branch_id`, `org_domain_paths`). |
| `WithBranchResolver(r)` | Opción del `Gateway`. |
| `WithDestinationHeader(name)` | Opción del adaptador Fiber: qué cabecera llena `Inbound.Destination`. Por omisión apagada. Con prefijo de ruta el host llena `Inbound.Destination` él mismo. |
| `Request.Branch` (`"branch": {"id","code"}`) | En el envelope de la ruta WASM, junto a `market`. Ausente si no hay sucursal. |
| `ErrDestinationUnknown` | 404 `destination_not_found`. |
| `ErrDestinationInactive` | 409 `destination_inactive`. |

## Contrato del resolver

El gateway lo llama después de resolver la organización y antes de comprobar
que el addon esté habilitado, solo si `Principal.Branch` está vacío y hay
dominio o selector.

1. Sucursal activa: devolverla con `nil`.
2. Sin sucursal aplicable y **sin selector**: `Branch{}` y `nil` (nivel
   organización, como hoy).
3. Destino desconocido: `ErrDestinationUnknown` (puede ir envuelto con `%w`).
4. Destino existente pero no activo: `ErrDestinationInactive`.
5. Cualquier otro error: 500 `internal`; el detalle no sale al cliente.
6. `Branch{}` con `nil` **habiendo selector** el kernel lo trata como
   `ErrDestinationUnknown`. Un destino explícito nunca cae en silencio a otro
   (ni al destino por omisión del dominio).

Si falla, el dispatcher no se invoca.

## Compatibilidad

- Sin `WithBranchResolver` el comportamiento es idéntico al anterior (el
  envelope no lleva `branch`; `Inbound.Destination` se ignora).
- `MarketResolver`, `Principal.Market` y `Request.Market` no cambian y se
  resuelven de forma independiente.
- Caché: la respuesta depende del destino; el host debe incluir el selector
  en la clave/`Vary` de su caché de borde igual que ya hace con el dominio.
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
            return apiroute.Branch{ID: d.BranchID, Code: d.BranchCode}, nil
        })))
apiroute.NewHandler(gw, resolvePrincipal, apiroute.WithDestinationHeader("X-Storefront-Destination")).
    Mount(app.Group("/api/gw"))
```

Pruebas: `runtime/apiroute/gateway_test.go` (`TestGateway_Branch*`) y
`fiber_test.go` (`TestHandler_DestinationHeader`).
