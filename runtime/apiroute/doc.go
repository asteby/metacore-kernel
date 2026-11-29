// Package apiroute is the kernel-side gateway for addon HTTP API routes (the
// v3 `contributions.api` block). It is the request/response counterpart of
// runtime/webhookin: where an inbound webhook only hands a POST body to the
// addon and gets an error back, an API route gives the handler the method,
// path parameters, query, an allowlist of request headers and the resolved
// principal, and lets it answer with a real status, an allowlist of response
// headers and a body — cacheable when the route says so.
//
// The pieces, all framework-agnostic except the optional Fiber adapter:
//
//   - Router — the route table shared by every installed addon. Register
//     replaces an addon's routes atomically and refuses a method + path shape
//     another addon already owns; Match resolves a request with deterministic
//     precedence (static segment > :param > *wildcard, left to right).
//   - Request / Response — the JSON envelopes exchanged with the handler.
//     DecodeResponse parses what a WASM export returned.
//   - Dispatcher — the seam the host plugs its runtime into (wasm, compiled).
//   - Gateway — matches, authorizes (auth kind + scopes), invokes and
//     post-processes: status validation, response-header allowlist,
//     Cache-Control derived from the route's cache policy, weak ETag and
//     If-None-Match → 304, request body size limit.
//   - ErrorResponse — maps the typed errors to {"error":{"code","message"}}.
//   - Handler (fiber.go) — mounts the gateway under a prefix given a
//     PrincipalResolver (API token, customer session, staff JWT, domain).
//
// Wiring, in a host:
//
//	router := apiroute.NewRouter()
//	for _, inst := range installed {
//	    if err := router.Register(inst.Key, apiroute.RoutesFromManifest(inst.Manifest.APIRoutes)); err != nil {
//	        return err // a conflicting route: refuse the install
//	    }
//	}
//	gw := apiroute.NewGateway(router, myWasmDispatcher,
//	    apiroute.WithAddonEnabled(isInstalledForOrg))
//	apiroute.NewHandler(gw, resolvePrincipal).Mount(app.Group("/api/gw"))
//
// Organization: every request needs one. Org-scoped credentials carry it in
// the Principal; principals without one — a platform token used by a
// multi-tenant renderer, or an anonymous caller — get it from the request's
// domain (X-Storefront-Domain, else Host) through a host-implemented
// DomainResolver (WithDomainResolver). Unresolved → ErrOrgUnresolved.
//
// Market (H13): a principal may carry Principal.Market (a token bound to a
// market); otherwise a host-implemented MarketResolver (WithMarketResolver)
// maps the domain to one of the organization's markets. It reaches the
// handler as Request.Market ("" = organization level) and scopes capability
// resolution to (organization, market, capability).
//
// Branch: the same way, a principal may carry Principal.Branch (a token bound
// to a branch); otherwise a host-implemented BranchResolver
// (WithBranchResolver) maps (organization, domain, Inbound.Destination) to the
// branch. The destination selector is opaque to the kernel. It reaches the
// handler as Request.Branch (absent = no branch). An unknown or inactive
// destination answers 404 "destination_not_found" / 409 "destination_inactive"
// and never falls back to another branch. A credential bound to a branch plus
// a different explicit destination answers 409 "destination_mismatch". Without
// a resolver nothing changes.
//
// Errors: a missing scope answers 403 with code "insufficient_scope", the
// missing scopes in "required_scopes" (they are part of the route's public
// contract) and "legacy_code": "forbidden" for clients that matched the old
// code. errors.Is(err, ErrForbidden) still holds. Route.Audience ("store" by
// default, or "tooling") lets hosts derive a store credential's scopes from
// the store routes only; it does not change authorization.
//
// A WASM dispatcher marshals the Request, invokes the export named after
// "wasm:" for Request.Addon, and returns DecodeResponse(out).
//
// Back-compat: hosts that never build a Gateway, and addons without an `api`
// block, never reach this package.
package apiroute
