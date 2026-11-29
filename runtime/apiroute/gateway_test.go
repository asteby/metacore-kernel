package apiroute

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"
)

// recorder is a Dispatcher that records the last request and answers with a
// canned response or error.
type recorder struct {
	calls  int
	org    uuid.UUID
	target string
	req    Request
	resp   Response
	err    error
}

func (r *recorder) Invoke(_ context.Context, org uuid.UUID, target string, req Request) (Response, error) {
	r.calls++
	r.org, r.target, r.req = org, target, req
	return r.resp, r.err
}

var testOrg = uuid.MustParse("11111111-1111-1111-1111-111111111111")

func tokenPrincipal(scopes ...string) Principal {
	return Principal{OrgID: testOrg, Kind: AuthToken, Scopes: scopes, TokenID: uuid.MustParse("22222222-2222-2222-2222-222222222222")}
}

func newTestGateway(t *testing.T, d Dispatcher, opts ...Option) *Gateway {
	t.Helper()
	r := NewRouter()
	mustRegister(t, r, "storefront_api",
		Route{Key: "product_get", Method: "GET", Path: "/storefront/products/:handle", Auth: AuthToken,
			Scopes: []string{"catalog:read"}, Cache: &Cache{MaxAge: 60, SWR: 600}, Do: "wasm:product_get"},
		Route{Key: "cart_get", Method: "GET", Path: "/storefront/carts/:id", Auth: AuthToken,
			Scopes: []string{"cart:write"}, Cache: &Cache{Private: true}, Do: "wasm:cart_get"},
		Route{Key: "cart_create", Method: "POST", Path: "/storefront/carts", Auth: AuthToken,
			Scopes: []string{"cart:write"}, Do: "wasm:cart_create"},
		Route{Key: "me", Method: "GET", Path: "/storefront/customer", Auth: AuthCustomer,
			Scopes: []string{"customer:read"}, Do: "wasm:me"},
		Route{Key: "admin", Method: "GET", Path: "/admin/stats", Auth: AuthStaff, Do: "wasm:admin"},
		Route{Key: "sitemap", Method: "GET", Path: "/sitemap.xml", Auth: AuthNone, Do: "wasm:sitemap"},
	)
	opts = append([]Option{WithLogger(slog.New(slog.NewTextHandler(io.Discard, nil)))}, opts...)
	return NewGateway(r, d, opts...)
}

func get(path string, p Principal) Inbound {
	return Inbound{Method: "GET", Path: path, Headers: http.Header{}, Principal: p}
}

func TestGateway_BuildsRequestEnvelope(t *testing.T) {
	d := &recorder{resp: Response{Body: json.RawMessage(`{"ok":true}`)}}
	gw := newTestGateway(t, d)
	in := Inbound{
		Method: "POST",
		Path:   "/storefront/carts",
		Query:  map[string][]string{"sku": {"A", "B"}},
		Headers: http.Header{
			"Accept":          {"application/json"},
			"Authorization":   {"Bearer sk_secret"},
			"Cookie":          {"session=1"},
			"X-Request-Id":    {"req-1"},
			"Accept-Language": {"es-MX"},
		},
		Body:      []byte(`{"lines":[]}`),
		Principal: tokenPrincipal("cart:write"),
	}
	if _, err := gw.Handle(context.Background(), in); err != nil {
		t.Fatal(err)
	}
	req := d.req
	if d.org != testOrg || d.target != "wasm:cart_create" || req.Addon != "storefront_api" || req.Route != "cart_create" {
		t.Fatalf("dispatch target wrong: org=%s target=%s req=%+v", d.org, d.target, req)
	}
	if req.Headers["authorization"] != "" || req.Headers["cookie"] != "" {
		t.Fatalf("non-allowlisted headers leaked: %v", req.Headers)
	}
	if req.Headers["accept"] != "application/json" || req.Headers["x-request-id"] != "req-1" || req.Headers["accept-language"] != "es-MX" {
		t.Fatalf("allowlisted headers missing: %v", req.Headers)
	}
	if string(req.Body) != `{"lines":[]}` || strings.Join(req.Query["sku"], ",") != "A,B" {
		t.Fatalf("body/query wrong: %s %v", req.Body, req.Query)
	}
	if req.Auth.Kind != AuthToken || req.Auth.TokenID == "" || req.Auth.Scopes[0] != "cart:write" {
		t.Fatalf("auth wrong: %+v", req.Auth)
	}
	raw, _ := json.Marshal(req)
	for _, want := range []string{`"org":"11111111-1111-1111-1111-111111111111"`, `"params":{}`, `"method":"POST"`} {
		if !strings.Contains(string(raw), want) {
			t.Fatalf("envelope %s missing %s", raw, want)
		}
	}

	// Non-JSON body travels as a JSON string.
	in.Body = []byte("a=1&b=2")
	if _, err := gw.Handle(context.Background(), in); err != nil {
		t.Fatal(err)
	}
	var form string
	if err := json.Unmarshal(d.req.Body, &form); err != nil || form != "a=1&b=2" {
		t.Fatalf("form body = %s", d.req.Body)
	}
}

func TestGateway_ExtraRequestHeaders(t *testing.T) {
	d := &recorder{}
	gw := newTestGateway(t, d, WithRequestHeaders("Idempotency-Key"))
	in := get("/storefront/products/x", tokenPrincipal("catalog:read"))
	in.Headers.Set("Idempotency-Key", "k1")
	if _, err := gw.Handle(context.Background(), in); err != nil {
		t.Fatal(err)
	}
	if d.req.Headers["idempotency-key"] != "k1" || d.req.Params["handle"] != "x" {
		t.Fatalf("headers = %v params = %v", d.req.Headers, d.req.Params)
	}
}

func TestGateway_AuthAndScopes(t *testing.T) {
	d := &recorder{}
	gw := newTestGateway(t, d)
	ctx := context.Background()
	cases := []struct {
		name string
		in   Inbound
		want error
	}{
		{"anonymous on token route", get("/storefront/products/x", Principal{OrgID: testOrg}), ErrUnauthorized},
		{"no org", get("/storefront/products/x", Principal{Kind: AuthToken, Scopes: []string{"catalog:read"}}), ErrOrgUnresolved},
		{"no org on public route", get("/sitemap.xml", Principal{}), ErrOrgUnresolved},
		{"missing scope", get("/storefront/products/x", tokenPrincipal("cart:write")), ErrForbidden},
		{"token on customer route", get("/storefront/customer", tokenPrincipal("*")), ErrUnauthorized},
		{"token on staff route", get("/admin/stats", tokenPrincipal("*")), ErrUnauthorized},
		{"customer missing scope", get("/storefront/customer", Principal{OrgID: testOrg, Kind: AuthCustomer}), ErrForbidden},
		{"unknown path", get("/nope", tokenPrincipal("*")), ErrNotFound},
	}
	for _, tc := range cases {
		if _, err := gw.Handle(ctx, tc.in); !errors.Is(err, tc.want) {
			t.Fatalf("%s: got %v, want %v", tc.name, err, tc.want)
		}
	}
	if d.calls != 0 {
		t.Fatalf("dispatcher must not run on rejected requests, ran %d", d.calls)
	}
	ok := []struct {
		name string
		in   Inbound
	}{
		{"exact scope", get("/storefront/products/x", tokenPrincipal("catalog:read"))},
		{"area wildcard", get("/storefront/products/x", tokenPrincipal("catalog:*"))},
		{"customer on token route", get("/storefront/products/x", Principal{OrgID: testOrg, Kind: AuthCustomer, Scopes: []string{"catalog:read"}, CustomerID: "c1"})},
		{"customer route", get("/storefront/customer", Principal{OrgID: testOrg, Kind: AuthCustomer, Scopes: []string{"customer:read"}, CustomerID: "c1"})},
		{"staff route", get("/admin/stats", Principal{OrgID: testOrg, Kind: AuthStaff, UserID: uuid.New()})},
		{"public route anonymous", get("/sitemap.xml", Principal{OrgID: testOrg})},
	}
	for _, tc := range ok {
		if _, err := gw.Handle(ctx, tc.in); err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
	}
	if d.req.Auth.Kind != AuthNone {
		t.Fatalf("anonymous kind = %q", d.req.Auth.Kind)
	}
}

func TestGateway_MethodNotAllowed(t *testing.T) {
	gw := newTestGateway(t, &recorder{})
	_, err := gw.Handle(context.Background(), Inbound{Method: "DELETE", Path: "/storefront/carts", Principal: tokenPrincipal("*")})
	if !errors.Is(err, ErrMethodNotAllowed) {
		t.Fatalf("got %v", err)
	}
	resp := ErrorResponse(err)
	if resp.Status != 405 || resp.Headers["Allow"] != "POST" {
		t.Fatalf("405 response wrong: %+v", resp)
	}
}

func TestGateway_BodyLimit(t *testing.T) {
	d := &recorder{}
	gw := newTestGateway(t, d, WithMaxBodyBytes(8))
	in := Inbound{Method: "POST", Path: "/storefront/carts", Body: []byte(`{"lines":[1,2]}`), Principal: tokenPrincipal("cart:write")}
	if _, err := gw.Handle(context.Background(), in); !errors.Is(err, ErrPayloadTooLarge) {
		t.Fatalf("got %v", err)
	}
	if NewGateway(nil, d).MaxBodyBytes() != DefaultMaxBodyBytes {
		t.Fatal("default limit must be 1 MiB")
	}
}

func TestGateway_AddonEnabled(t *testing.T) {
	d := &recorder{}
	enabled := false
	gw := newTestGateway(t, d, WithAddonEnabled(func(_ context.Context, org uuid.UUID, addon string) (bool, error) {
		if org != testOrg || addon != "storefront_api" {
			t.Fatalf("enabled called with %s %s", org, addon)
		}
		return enabled, nil
	}))
	in := get("/storefront/products/x", tokenPrincipal("catalog:read"))
	if _, err := gw.Handle(context.Background(), in); !errors.Is(err, ErrNotFound) {
		t.Fatalf("disabled addon: %v", err)
	}
	enabled = true
	if _, err := gw.Handle(context.Background(), in); err != nil {
		t.Fatal(err)
	}
}

func TestGateway_CacheDerivationAndETag(t *testing.T) {
	d := &recorder{resp: Response{Body: json.RawMessage(`{"handle":"x"}`)}}
	gw := newTestGateway(t, d)
	ctx := context.Background()

	resp, err := gw.Handle(ctx, get("/storefront/products/x", tokenPrincipal("catalog:read")))
	if err != nil {
		t.Fatal(err)
	}
	if resp.Status != 200 || resp.Headers["Cache-Control"] != "public, max-age=60, stale-while-revalidate=600" {
		t.Fatalf("derived cache-control wrong: %+v", resp)
	}
	etag := resp.Headers["ETag"]
	if !strings.HasPrefix(etag, `W/"`) || resp.Headers["Content-Type"] != "application/json; charset=utf-8" {
		t.Fatalf("etag/content-type wrong: %+v", resp.Headers)
	}

	// If-None-Match → 304 with no body, keeping cache validators.
	in := get("/storefront/products/x", tokenPrincipal("catalog:read"))
	in.Headers.Set("If-None-Match", `"other", `+strings.TrimPrefix(etag, "W/"))
	resp, err = gw.Handle(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	if resp.Status != 304 || len(resp.Body) != 0 || resp.Headers["ETag"] != etag || resp.Headers["Content-Type"] != "" ||
		resp.Headers["Cache-Control"] == "" {
		t.Fatalf("304 wrong: %+v", resp)
	}
	in.Headers.Set("If-None-Match", "*")
	if resp, _ = gw.Handle(ctx, in); resp.Status != 304 {
		t.Fatalf("* must match: %d", resp.Status)
	}
	in.Headers.Set("If-None-Match", `W/"stale"`)
	if resp, _ = gw.Handle(ctx, in); resp.Status != 200 {
		t.Fatalf("stale etag must not 304: %d", resp.Status)
	}

	// Private cache policy.
	resp, _ = gw.Handle(ctx, get("/storefront/carts/c1", tokenPrincipal("cart:write")))
	if resp.Headers["Cache-Control"] != "private, no-store" {
		t.Fatalf("private cache-control = %q", resp.Headers["Cache-Control"])
	}

	// Handler-provided Cache-Control and ETag win.
	d.resp = Response{Headers: map[string]string{"cache-control": "public, max-age=5", "etag": `"v1"`}, Body: json.RawMessage(`{}`)}
	resp, _ = gw.Handle(ctx, get("/storefront/products/x", tokenPrincipal("catalog:read")))
	if resp.Headers["Cache-Control"] != "public, max-age=5" || resp.Headers["ETag"] != `"v1"` {
		t.Fatalf("handler headers must win: %+v", resp.Headers)
	}

	// Non-2xx on a cacheable route is not cached.
	d.resp = Response{Status: 404, Body: json.RawMessage(`{"error":{"code":"not_found","message":"x"}}`)}
	resp, _ = gw.Handle(ctx, get("/storefront/products/x", tokenPrincipal("catalog:read")))
	if resp.Status != 404 || resp.Headers["Cache-Control"] != "no-store" || resp.Headers["ETag"] != "" {
		t.Fatalf("404 must not be cached: %+v", resp)
	}

	// Routes without a cache policy default to no-store, POST gets no ETag.
	d.resp = Response{Status: 201, Body: json.RawMessage(`{"id":"c1"}`)}
	resp, _ = gw.Handle(ctx, Inbound{Method: "POST", Path: "/storefront/carts", Principal: tokenPrincipal("cart:write")})
	if resp.Status != 201 || resp.Headers["Cache-Control"] != "no-store" || resp.Headers["ETag"] != "" {
		t.Fatalf("POST response wrong: %+v", resp)
	}
}

func TestGateway_ResponseHeaderAllowlistAndStatus(t *testing.T) {
	d := &recorder{}
	gw := newTestGateway(t, d)
	ctx := context.Background()
	in := Inbound{Method: "POST", Path: "/storefront/carts", Principal: tokenPrincipal("cart:write")}

	d.resp = Response{Status: 201, Headers: map[string]string{
		"Location":                    "/storefront/carts/c1",
		"Set-Cookie":                  "evil=1",
		"Access-Control-Allow-Origin": "*",
		"Vary":                        "Accept-Language",
		"X-Powered-By":                "addon",
		"Retry-After":                 "bad\r\nX-Injected: 1",
	}, Body: json.RawMessage(`{"id":"c1"}`)}
	resp, err := gw.Handle(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	for _, h := range []string{"Set-Cookie", "Access-Control-Allow-Origin", "X-Powered-By", "Retry-After"} {
		if _, ok := resp.Headers[h]; ok {
			t.Fatalf("header %s must be dropped: %+v", h, resp.Headers)
		}
	}
	if resp.Headers["Location"] != "/storefront/carts/c1" || resp.Headers["Vary"] != "Accept-Language" {
		t.Fatalf("allowlisted headers lost: %+v", resp.Headers)
	}

	// 204 drops the body.
	d.resp = Response{Status: 204, Body: json.RawMessage(`{"x":1}`)}
	if resp, _ = gw.Handle(ctx, in); resp.Status != 204 || resp.Body != nil {
		t.Fatalf("204 wrong: %+v", resp)
	}
	// Out-of-range status is a bad response.
	for _, s := range []int{42, 600, -1} {
		d.resp = Response{Status: s}
		if _, err := gw.Handle(ctx, in); !errors.Is(err, ErrBadResponse) {
			t.Fatalf("status %d: got %v", s, err)
		}
	}
}

func TestGateway_DispatcherErrors(t *testing.T) {
	d := &recorder{err: errors.New("wasm trap: unreachable")}
	gw := newTestGateway(t, d)
	in := Inbound{Method: "POST", Path: "/storefront/carts", Principal: tokenPrincipal("cart:write")}
	_, err := gw.Handle(context.Background(), in)
	if !errors.Is(err, ErrHandlerFailed) {
		t.Fatalf("got %v", err)
	}
	resp := ErrorResponse(err)
	if resp.Status != 502 || strings.Contains(string(resp.Body), "trap") {
		t.Fatalf("internal detail leaked or wrong status: %d %s", resp.Status, resp.Body)
	}

	d.err = &Error{Status: 409, Code: "insufficient_stock", Message: "not enough stock", Field: "lines"}
	_, err = gw.Handle(context.Background(), in)
	resp = ErrorResponse(err)
	if resp.Status != 409 || string(resp.Body) != `{"error":{"code":"insufficient_stock","field":"lines","message":"not enough stock"}}` {
		t.Fatalf("typed handler error wrong: %d %s", resp.Status, resp.Body)
	}

	if _, err := NewGateway(gw.Router(), nil).Handle(context.Background(), in); !errors.Is(err, ErrNoDispatcher) {
		t.Fatalf("nil dispatcher: %v", err)
	}
}

func TestErrorResponse(t *testing.T) {
	resp := ErrorResponse(errors.New("db password is hunter2"))
	if resp.Status != 500 || strings.Contains(string(resp.Body), "hunter2") || resp.Headers["Cache-Control"] != "no-store" {
		t.Fatalf("untyped error: %d %s", resp.Status, resp.Body)
	}
	resp = ErrorResponse(RateLimited(30))
	if resp.Status != 429 || resp.Headers["Retry-After"] != "30" || !errors.Is(RateLimited(30), ErrRateLimited) {
		t.Fatalf("rate limited: %+v", resp)
	}
	var body struct {
		Error struct{ Code, Message string } `json:"error"`
	}
	if err := json.Unmarshal(ErrorResponse(ErrUnauthorized).Body, &body); err != nil || body.Error.Code != "unauthorized" {
		t.Fatalf("body = %+v %v", body, err)
	}
}

func TestDecodeResponse(t *testing.T) {
	r, err := DecodeResponse([]byte(`{"status":201,"headers":{"Location":"/x"},"body":{"id":1}}`))
	if err != nil || r.Status != 201 || r.Headers["Location"] != "/x" || string(r.Body) != `{"id":1}` {
		t.Fatalf("decode: %+v %v", r, err)
	}
	if r, err := DecodeResponse(nil); err != nil || r.Status != 204 {
		t.Fatalf("empty: %+v %v", r, err)
	}
	for _, bad := range []string{`{"id":1}`, `not json`, `{"status":200} {}`, `[1]`} {
		if _, err := DecodeResponse([]byte(bad)); !errors.Is(err, ErrBadResponse) {
			t.Fatalf("%s: got %v", bad, err)
		}
	}
}

func TestResponse_BodyBytes(t *testing.T) {
	r := Response{Headers: map[string]string{"Content-Type": "application/xml"}, Body: json.RawMessage(`"<urlset/>"`)}
	if string(r.BodyBytes()) != "<urlset/>" {
		t.Fatalf("xml body = %s", r.BodyBytes())
	}
	r = Response{Body: json.RawMessage(`"plain json string"`)}
	if string(r.BodyBytes()) != `"plain json string"` {
		t.Fatalf("json string body must stay quoted: %s", r.BodyBytes())
	}
	r = Response{Headers: map[string]string{"Content-Type": "application/problem+json"}, Body: json.RawMessage(`"x"`)}
	if string(r.BodyBytes()) != `"x"` {
		t.Fatalf("+json body = %s", r.BodyBytes())
	}
}

func TestGateway_DomainResolution(t *testing.T) {
	d := &recorder{}
	shopOrg := uuid.MustParse("33333333-3333-3333-3333-333333333333")
	gw := newTestGateway(t, d, WithDomainResolver(DomainResolverFunc(func(_ context.Context, domain string) (uuid.UUID, error) {
		if domain == "mitienda.mx" {
			return shopOrg, nil
		}
		return uuid.Nil, nil
	})))
	ctx := context.Background()
	platform := Principal{Kind: AuthToken, Scopes: []string{"*"}, TokenID: uuid.New()} // no org

	in := get("/storefront/products/x", platform)
	in.Domain = "MiTienda.mx"
	if _, err := gw.Handle(ctx, in); err != nil {
		t.Fatal(err)
	}
	if d.org != shopOrg || d.req.Org != shopOrg {
		t.Fatalf("org not resolved from domain: %s / %s", d.org, d.req.Org)
	}

	in.Domain = "unknown.example"
	if _, err := gw.Handle(ctx, in); !errors.Is(err, ErrOrgUnresolved) {
		t.Fatalf("unknown domain: %v", err)
	}
	in.Domain = ""
	if _, err := gw.Handle(ctx, in); !errors.Is(err, ErrOrgUnresolved) {
		t.Fatalf("missing domain: %v", err)
	}

	// An org-scoped principal is never re-scoped by the domain.
	in = get("/storefront/products/x", tokenPrincipal("catalog:read"))
	in.Domain = "mitienda.mx"
	if _, err := gw.Handle(ctx, in); err != nil || d.org != testOrg {
		t.Fatalf("org-scoped token re-scoped: %s %v", d.org, err)
	}

	// Anonymous callers resolve the org for public routes; auth still applies
	// before the domain lookup on protected ones.
	in = get("/sitemap.xml", Principal{})
	in.Domain = "mitienda.mx"
	if _, err := gw.Handle(ctx, in); err != nil || d.org != shopOrg || d.req.Auth.Kind != AuthNone {
		t.Fatalf("anonymous public route: %s %v", d.org, err)
	}
	in.Path = "/storefront/products/x"
	if _, err := gw.Handle(ctx, in); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("anonymous protected route: %v", err)
	}
	if ErrorResponse(ErrOrgUnresolved).Status != 404 {
		t.Fatal("unresolved org must answer 404")
	}
}

func TestGateway_DefaultHeadersIncludeCustomerTokenAndIdempotencyKey(t *testing.T) {
	d := &recorder{}
	gw := newTestGateway(t, d)
	in := Inbound{Method: "POST", Path: "/storefront/carts", Headers: http.Header{}, Principal: tokenPrincipal("cart:write")}
	in.Headers.Set("X-Customer-Token", "cust-jwt")
	in.Headers.Set("Idempotency-Key", "idem-1")
	if _, err := gw.Handle(context.Background(), in); err != nil {
		t.Fatal(err)
	}
	if d.req.Headers["x-customer-token"] != "cust-jwt" || d.req.Headers["idempotency-key"] != "idem-1" {
		t.Fatalf("headers = %v", d.req.Headers)
	}
}

func TestGateway_MarketResolution(t *testing.T) {
	d := &recorder{}
	shopOrg := uuid.MustParse("33333333-3333-3333-3333-333333333333")
	gw := newTestGateway(t, d,
		WithDomainResolver(DomainResolverFunc(func(_ context.Context, domain string) (uuid.UUID, error) {
			switch domain {
			case "godsnutrition.mx", "godsnutrition.com", "boom.example":
				return shopOrg, nil
			}
			return uuid.Nil, nil
		})),
		WithMarketResolver(MarketResolverFunc(func(_ context.Context, org uuid.UUID, domain string) (string, error) {
			switch {
			case org == shopOrg && domain == "godsnutrition.mx":
				return "mx", nil
			case org == shopOrg && domain == "godsnutrition.com":
				return "us", nil
			case domain == "boom.example":
				return "", errors.New("registry down")
			}
			return "", nil
		})))
	ctx := context.Background()
	platform := Principal{Kind: AuthToken, Scopes: []string{"*"}, TokenID: uuid.New()}

	for domain, want := range map[string]string{"godsnutrition.mx": "mx", "GodsNutrition.com": "us"} {
		in := get("/storefront/products/x", platform)
		in.Domain = domain
		if _, err := gw.Handle(ctx, in); err != nil {
			t.Fatal(err)
		}
		if d.req.Market != want || d.req.Org != shopOrg {
			t.Fatalf("%s: market = %q org = %s, want %q", domain, d.req.Market, d.req.Org, want)
		}
	}

	// A principal bound to a market keeps it.
	bound := platform
	bound.Market = "us"
	in := get("/storefront/products/x", bound)
	in.Domain = "godsnutrition.mx"
	if _, err := gw.Handle(ctx, in); err != nil || d.req.Market != "us" {
		t.Fatalf("bound market re-scoped: %q %v", d.req.Market, err)
	}

	// No domain: organization level, market absent from the JSON envelope.
	in = get("/storefront/products/x", tokenPrincipal("catalog:read"))
	if _, err := gw.Handle(ctx, in); err != nil || d.req.Market != "" {
		t.Fatalf("org-level market: %q %v", d.req.Market, err)
	}
	raw, _ := json.Marshal(d.req)
	if strings.Contains(string(raw), `"market"`) {
		t.Fatalf("empty market must be omitted: %s", raw)
	}

	in = get("/storefront/products/x", platform)
	in.Domain = "boom.example"
	if _, err := gw.Handle(ctx, in); err == nil {
		t.Fatal("market resolver error must fail the request")
	}
}

func TestGateway_InsufficientScopeBody(t *testing.T) {
	gw := newTestGateway(t, &recorder{})
	_, err := gw.Handle(context.Background(), get("/storefront/products/x", tokenPrincipal("cart:write")))
	if !errors.Is(err, ErrInsufficientScope) || !errors.Is(err, ErrForbidden) {
		t.Fatalf("err = %v, want insufficient_scope that still matches ErrForbidden", err)
	}
	resp := ErrorResponse(err)
	var body struct {
		Error struct {
			Code           string   `json:"code"`
			LegacyCode     string   `json:"legacy_code"`
			Message        string   `json:"message"`
			RequiredScopes []string `json:"required_scopes"`
		} `json:"error"`
	}
	if err := json.Unmarshal(resp.Body, &body); err != nil {
		t.Fatal(err)
	}
	e := body.Error
	if resp.Status != 403 || e.Code != "insufficient_scope" || e.LegacyCode != "forbidden" ||
		e.Message != "insufficient scope" || len(e.RequiredScopes) != 1 || e.RequiredScopes[0] != "catalog:read" {
		t.Fatalf("response = %d %s", resp.Status, resp.Body)
	}
	// The unknown-auth guard and plain ErrForbidden keep the old shape.
	plain := ErrorResponse(ErrForbidden)
	if strings.Contains(string(plain.Body), "legacy_code") || strings.Contains(string(plain.Body), "required_scopes") {
		t.Fatalf("plain forbidden changed: %s", plain.Body)
	}
}

// X-Storefront-Market (contrato storefront 1.22.0): el handler nombra el
// mercado con el que resolvió la respuesta; el gateway no debe descartarlo
// (antes no estaba en ResponseHeaders y se perdía en todas las rutas, así que
// el cliente no podía distinguir «sin mercado» de «mercado ignorado»).
func TestGateway_KeepsStorefrontMarketHeader(t *testing.T) {
	d := &recorder{resp: Response{
		Headers: map[string]string{"Vary": "Authorization, X-Storefront-Domain", "x-storefront-market": "us"},
		Body:    json.RawMessage(`{"ok":true}`),
	}}
	gw := newTestGateway(t, d)
	resp, err := gw.Handle(context.Background(), get("/storefront/products/x", tokenPrincipal("catalog:read")))
	if err != nil {
		t.Fatal(err)
	}
	if got := resp.Headers["X-Storefront-Market"]; got != "us" {
		t.Fatalf("X-Storefront-Market = %q, want us (headers %v)", got, resp.Headers)
	}
	// Sin mercado el handler no lo pone y el gateway no lo inventa.
	d.resp.Headers = map[string]string{"Vary": "Authorization, X-Storefront-Domain"}
	resp, err = gw.Handle(context.Background(), get("/storefront/products/x", tokenPrincipal("catalog:read")))
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := resp.Headers["X-Storefront-Market"]; ok {
		t.Fatalf("X-Storefront-Market sin mercado: %v", resp.Headers)
	}
}

// --- Branch resolution (additive, symmetric to MarketResolver) ---

var (
	branchMX = Branch{ID: uuid.MustParse("44444444-4444-4444-4444-444444444444"), Code: "mx"}
	branchUS = Branch{ID: uuid.MustParse("55555555-5555-5555-5555-555555555555"), Code: "us"}
)

// testBranchResolver: shop.example + "" → mx (default destination),
// shop.example + "us" → us, "off" → inactive, "weird" → zero branch with a nil
// error, "boom" → registry failure, anything else → unknown.
func testBranchResolver(calls *int) BranchResolver {
	return BranchResolverFunc(func(_ context.Context, _ uuid.UUID, host, selector string) (Branch, error) {
		if calls != nil {
			*calls++
		}
		switch selector {
		case "":
			if host == "shop.example" {
				return branchMX, nil
			}
			return Branch{}, nil
		case "us":
			return branchUS, nil
		case "off":
			return Branch{}, fmt.Errorf("registry: %w", ErrDestinationInactive)
		case "weird":
			return Branch{}, nil
		case "boom":
			return Branch{}, errors.New("registry down")
		}
		return Branch{}, ErrDestinationUnknown
	})
}

func TestGateway_BranchNoResolverIsIdentical(t *testing.T) {
	d := &recorder{}
	gw := newTestGateway(t, d)
	in := get("/storefront/products/x", tokenPrincipal("catalog:read"))
	in.Domain = "shop.example"
	in.Destination = "us" // ignored: nothing resolves it
	if _, err := gw.Handle(context.Background(), in); err != nil {
		t.Fatal(err)
	}
	if d.req.Branch != nil {
		t.Fatalf("branch without resolver: %+v", d.req.Branch)
	}
	raw, err := d.req.Encode()
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), `"branch"`) {
		t.Fatalf("branch must be omitted from the envelope: %s", raw)
	}
}

func TestGateway_BranchResolution(t *testing.T) {
	d := &recorder{}
	var calls int
	gw := newTestGateway(t, d, WithBranchResolver(testBranchResolver(&calls)))
	ctx := context.Background()

	cases := []struct {
		name, domain, dest string
		want               *Branch
	}{
		{"default destination of the domain", "Shop.Example", "", &branchMX},
		{"selector picks another branch", "shop.example", " us ", &branchUS},
		{"no domain and no selector: org level", "", "", nil},
		{"domain without branch: org level", "other.example", "", nil},
	}
	for _, c := range cases {
		in := get("/storefront/products/x", tokenPrincipal("catalog:read"))
		in.Domain, in.Destination = c.domain, c.dest
		if _, err := gw.Handle(ctx, in); err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		switch {
		case c.want == nil && d.req.Branch != nil:
			t.Fatalf("%s: branch = %+v, want none", c.name, d.req.Branch)
		case c.want != nil && (d.req.Branch == nil || *d.req.Branch != *c.want):
			t.Fatalf("%s: branch = %+v, want %+v", c.name, d.req.Branch, *c.want)
		}
	}

	// The envelope carries id and code.
	in := get("/storefront/products/x", tokenPrincipal("catalog:read"))
	in.Domain, in.Destination = "shop.example", "us"
	if _, err := gw.Handle(ctx, in); err != nil {
		t.Fatal(err)
	}
	raw, _ := d.req.Encode()
	var env struct {
		Branch struct{ ID, Code string } `json:"branch"`
	}
	if err := json.Unmarshal(raw, &env); err != nil || env.Branch.ID != branchUS.ID.String() || env.Branch.Code != "us" {
		t.Fatalf("envelope branch = %+v err %v (%s)", env.Branch, err, raw)
	}

	// A principal bound to a branch keeps it and the resolver is not asked.
	calls = 0
	bound := tokenPrincipal("catalog:read")
	bound.Branch = branchUS
	in = get("/storefront/products/x", bound)
	in.Domain = "shop.example"
	if _, err := gw.Handle(ctx, in); err != nil || d.req.Branch == nil || *d.req.Branch != branchUS || calls != 0 {
		t.Fatalf("bound branch re-scoped: %+v calls=%d err=%v", d.req.Branch, calls, err)
	}
}

func TestGateway_BranchInvalidDestinationNeverFallsBack(t *testing.T) {
	d := &recorder{}
	gw := newTestGateway(t, d, WithBranchResolver(testBranchResolver(nil)))
	cases := []struct {
		dest   string
		status int
		code   string
	}{
		{"nope", http.StatusNotFound, "destination_not_found"},
		{"off", http.StatusConflict, "destination_inactive"},
		{"weird", http.StatusNotFound, "destination_not_found"}, // zero branch + selector
		{"boom", http.StatusInternalServerError, "internal"},
	}
	for _, c := range cases {
		in := get("/storefront/products/x", tokenPrincipal("catalog:read"))
		in.Domain, in.Destination = "shop.example", c.dest // the domain default (mx) must NOT be used
		_, err := gw.Handle(context.Background(), in)
		if err == nil {
			t.Fatalf("%s: want error, got none (branch %+v)", c.dest, d.req.Branch)
		}
		resp := ErrorResponse(err)
		if resp.Status != c.status || !strings.Contains(string(resp.Body), `"`+c.code+`"`) {
			t.Fatalf("%s: %d %s, want %d %s", c.dest, resp.Status, resp.Body, c.status, c.code)
		}
	}
	if d.calls != 0 {
		t.Fatalf("dispatcher invoked %d times despite invalid destinations", d.calls)
	}
	if !errors.Is(fmt.Errorf("x: %w", ErrDestinationInactive), ErrDestinationInactive) || errors.Is(ErrDestinationInactive, ErrDestinationUnknown) {
		t.Fatal("typed errors must be distinct and wrap-matchable")
	}
}

func TestGateway_BranchCoexistsWithMarket(t *testing.T) {
	d := &recorder{}
	gw := newTestGateway(t, d,
		WithMarketResolver(MarketResolverFunc(func(_ context.Context, _ uuid.UUID, domain string) (string, error) {
			return "mx", nil
		})),
		WithBranchResolver(testBranchResolver(nil)))
	in := get("/storefront/products/x", tokenPrincipal("catalog:read"))
	in.Domain, in.Destination = "shop.example", "us"
	if _, err := gw.Handle(context.Background(), in); err != nil {
		t.Fatal(err)
	}
	if d.req.Market != "mx" || d.req.Branch == nil || *d.req.Branch != branchUS {
		t.Fatalf("market=%q branch=%+v", d.req.Market, d.req.Branch)
	}
	// Market only (no branch resolver) is unchanged.
	gw = newTestGateway(t, d, WithMarketResolver(MarketResolverFunc(func(_ context.Context, _ uuid.UUID, _ string) (string, error) {
		return "us", nil
	})))
	if _, err := gw.Handle(context.Background(), in); err != nil || d.req.Market != "us" || d.req.Branch != nil {
		t.Fatalf("market only: %q %+v %v", d.req.Market, d.req.Branch, err)
	}
}

// A credential bound to a branch plus an explicit destination naming another
// branch must fail (never serve the bound one silently); the same branch (by
// ID) is accepted; no selector keeps the bound branch without asking.
func TestGateway_BranchBoundVsExplicitDestination(t *testing.T) {
	d := &recorder{}
	var calls int
	gw := newTestGateway(t, d, WithBranchResolver(testBranchResolver(&calls)))
	bound := tokenPrincipal("catalog:read")
	bound.Branch = branchMX

	in := get("/storefront/products/x", bound)
	in.Domain, in.Destination = "shop.example", "us"
	_, err := gw.Handle(context.Background(), in)
	if resp := ErrorResponse(err); resp.Status != http.StatusConflict || !strings.Contains(string(resp.Body), `"destination_mismatch"`) {
		t.Fatalf("mismatch: %v / %d %s", err, resp.Status, resp.Body)
	}
	if d.calls != 0 {
		t.Fatalf("dispatcher invoked %d times on a destination mismatch", d.calls)
	}

	// The same branch by ID (the code is irrelevant) passes.
	same := bound
	same.Branch = Branch{ID: branchUS.ID, Code: "other-code"}
	in = get("/storefront/products/x", same)
	in.Destination = "us"
	if _, err := gw.Handle(context.Background(), in); err != nil || d.req.Branch == nil || d.req.Branch.ID != branchUS.ID {
		t.Fatalf("matching destination: %+v %v", d.req.Branch, err)
	}

	// Explicit invalid destinations keep their own typed errors.
	for dest, code := range map[string]string{"nope": "destination_not_found", "off": "destination_inactive", "weird": "destination_not_found"} {
		in = get("/storefront/products/x", bound)
		in.Destination = dest
		_, err = gw.Handle(context.Background(), in)
		if resp := ErrorResponse(err); !strings.Contains(string(resp.Body), `"`+code+`"`) {
			t.Fatalf("%s: %d %s", dest, resp.Status, resp.Body)
		}
	}

	// No selector: the bound branch is kept and the resolver is not asked.
	calls = 0
	in = get("/storefront/products/x", bound)
	in.Domain = "shop.example"
	if _, err := gw.Handle(context.Background(), in); err != nil || *d.req.Branch != branchMX || calls != 0 {
		t.Fatalf("no selector: %+v calls=%d err=%v", d.req.Branch, calls, err)
	}

	// Without a resolver the selector stays ignored (unchanged behavior).
	gw = newTestGateway(t, d)
	in = get("/storefront/products/x", bound)
	in.Destination = "us"
	if _, err := gw.Handle(context.Background(), in); err != nil || *d.req.Branch != branchMX {
		t.Fatalf("no resolver: %+v %v", d.req.Branch, err)
	}
}

// Branch organization and ID validation.
func TestGateway_BranchOrgAndIDValidation(t *testing.T) {
	d := &recorder{}
	foreign := uuid.MustParse("99999999-9999-9999-9999-999999999999")
	br := BranchResolverFunc(func(_ context.Context, _ uuid.UUID, _, sel string) (Branch, error) {
		switch sel {
		case "foreign":
			return Branch{ID: branchUS.ID, Code: "us", OrgID: foreign}, nil
		case "own":
			return Branch{ID: branchUS.ID, Code: "us", OrgID: testOrg}, nil
		case "noid":
			return Branch{Code: "x"}, nil
		}
		return Branch{}, ErrDestinationUnknown
	})
	gw := newTestGateway(t, d, WithBranchResolver(br))
	run := func(p Principal, sel string) Response {
		in := get("/storefront/products/x", p)
		in.Destination = sel
		_, err := gw.Handle(context.Background(), in)
		return ErrorResponse(err)
	}
	p := tokenPrincipal("catalog:read")
	if r := run(p, "foreign"); r.Status != http.StatusNotFound || !strings.Contains(string(r.Body), `"destination_not_found"`) {
		t.Fatalf("foreign org: %d %s", r.Status, r.Body)
	}
	if r := run(p, "noid"); r.Status != http.StatusInternalServerError {
		t.Fatalf("nil id: %d %s", r.Status, r.Body)
	}
	if d.calls != 0 {
		t.Fatalf("dispatcher invoked %d times", d.calls)
	}
	run(p, "own")
	if d.calls != 1 || d.req.Branch == nil || d.req.Branch.ID != branchUS.ID {
		t.Fatalf("own org branch: %d %+v", d.calls, d.req.Branch)
	}
	if raw, _ := d.req.Encode(); !strings.Contains(string(raw), `"branch":{"id":"`+branchUS.ID.String()+`","code":"us"}`) {
		t.Fatalf("branch org leaked into the envelope: %s", raw)
	}

	// A bound branch of another organization, or without ID, is rejected.
	for name, b := range map[string]Branch{
		"foreign": {ID: branchUS.ID, OrgID: foreign},
		"noid":    {Code: "x"},
	} {
		calls := d.calls
		bp := p
		bp.Branch = b
		if _, err := gw.Handle(context.Background(), get("/storefront/products/x", bp)); err == nil || d.calls != calls {
			t.Fatalf("bound %s: want error before dispatch, got %v", name, err)
		}
	}
}
