package customerpush

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/asteby/metacore-kernel/push"
)

var (
	key65  = base64.RawURLEncoding.EncodeToString(append([]byte{0x04}, make([]byte, 64)...))
	auth16 = base64.RawURLEncoding.EncodeToString(make([]byte, 16))
	ctx    = context.Background()
)

func input(endpoint string) Input {
	return Input{Endpoint: endpoint, P256DH: key65, Auth: auth16, Locale: "es-MX", Market: "MX",
		UAClass: "ios", ConsentTransactional: true}
}

const ep1 = "https://fcm.googleapis.com/fcm/send/abc123"

func alice() Session { return Session{OrganizationID: "org-1", AccountID: "alice"} }
func bob() Session   { return Session{OrganizationID: "org-1", AccountID: "bob"} }

func newSvc(t *testing.T, mut func(*Config)) (*Service, *MemoryStore, *fakeSender) {
	t.Helper()
	st := NewMemoryStore()
	fs := &fakeSender{status: 201}
	cfg := Config{Store: st, Ledger: st, Sender: fs}
	if mut != nil {
		mut(&cfg)
	}
	return New(cfg), st, fs
}

type fakeSender struct {
	mu      sync.Mutex
	status  int
	reason  string
	err     error
	sent    []push.Payload
	targets []string
}

func (f *fakeSender) SendDetailed(_ context.Context, sub *push.PushSubscription, p push.Payload) (push.Result, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sent = append(f.sent, p)
	f.targets = append(f.targets, sub.Endpoint)
	return push.Result{Status: f.status, Reason: f.reason}, f.err
}

func TestSubscribeRequiresSession(t *testing.T) {
	s, _, _ := newSvc(t, nil)
	for _, sess := range []Session{{}, {OrganizationID: "o"}, {AccountID: "a"}} {
		if _, err := s.Subscribe(ctx, sess, input(ep1)); !errors.Is(err, ErrUnauthenticated) {
			t.Fatalf("%+v: got %v", sess, err)
		}
	}
}

// El mismo endpoint con OTRA cuenta no se secuestra.
func TestSubscribeSameEndpointOtherAccountFails(t *testing.T) {
	s, st, _ := newSvc(t, nil)
	a, err := s.Subscribe(ctx, alice(), input(ep1))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Subscribe(ctx, bob(), foreignInput(ep1)); !errors.Is(err, ErrEndpointOwned) {
		t.Fatalf("want ErrEndpointOwned, got %v", err)
	}
	got, _ := st.Get(a.ID)
	if got.CustomerAccountID != "alice" {
		t.Fatalf("owner changed to %q", got.CustomerAccountID)
	}
}

func TestSubscribeSameEndpointOtherOrgFails(t *testing.T) {
	s, _, _ := newSvc(t, nil)
	if _, err := s.Subscribe(ctx, alice(), input(ep1)); err != nil {
		t.Fatal(err)
	}
	other := Session{OrganizationID: "org-2", AccountID: "alice"}
	if _, err := s.Subscribe(ctx, other, foreignInput(ep1)); !errors.Is(err, ErrEndpointOwned) {
		t.Fatalf("want ErrEndpointOwned across orgs, got %v", err)
	}
}

func TestSubscribeSameSessionRefreshes(t *testing.T) {
	s, st, _ := newSvc(t, nil)
	a, _ := s.Subscribe(ctx, alice(), input(ep1))
	in := input(ep1)
	in.ConsentMarketing = true
	in.Locale = "en-US"
	b, err := s.Subscribe(ctx, alice(), in)
	if err != nil || b.ID != a.ID {
		t.Fatalf("refresh: id %v/%v err %v", b, a.ID, err)
	}
	got, _ := st.Get(a.ID)
	if got.Locale != "en-US" || got.ConsentMarketingAt == nil {
		t.Fatalf("not refreshed: %+v", got)
	}
	in.ConsentMarketing = false // withdrawal
	s.Subscribe(ctx, alice(), in)
	got, _ = st.Get(a.ID)
	if got.ConsentMarketingAt != nil {
		t.Fatal("marketing consent not withdrawn")
	}
}

func TestSubscribeReactivatesDeadOwnSubscription(t *testing.T) {
	s, st, fs := newSvc(t, nil)
	a, _ := s.Subscribe(ctx, alice(), input(ep1))
	fs.status = 410
	s.Deliver(ctx, alice(), Message{Kind: KindTransactional, DedupeKey: "t1", OrderRef: "o1", Title: "x"})
	if got, _ := st.Get(a.ID); got.IsActive {
		t.Fatal("410 must deactivate")
	}
	if _, err := s.Subscribe(ctx, alice(), input(ep1)); err != nil {
		t.Fatal(err)
	}
	if got, _ := st.Get(a.ID); !got.IsActive {
		t.Fatal("same owner must reactivate")
	}
}

func TestUnsubscribeForeignFails(t *testing.T) {
	s, st, _ := newSvc(t, nil)
	a, _ := s.Subscribe(ctx, alice(), input(ep1))
	if err := s.Unsubscribe(ctx, bob(), ep1, ""); !errors.Is(err, ErrNotFound) {
		t.Fatalf("foreign unsubscribe: %v", err)
	}
	if err := s.Unsubscribe(ctx, Session{OrganizationID: "org-2", AccountID: "alice"}, ep1, ""); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cross-org unsubscribe: %v", err)
	}
	if _, ok := st.Get(a.ID); !ok {
		t.Fatal("row was deleted by a foreign session")
	}
	if err := s.Unsubscribe(ctx, alice(), ep1, ""); err != nil {
		t.Fatal(err)
	}
	if _, ok := st.Get(a.ID); ok {
		t.Fatal("owner unsubscribe did not delete")
	}
	if err := s.Unsubscribe(ctx, Session{}, ep1, ""); !errors.Is(err, ErrUnauthenticated) {
		t.Fatalf("anonymous: %v", err)
	}
}

func TestEndpointValidation(t *testing.T) {
	ok := []string{
		"https://fcm.googleapis.com/fcm/send/x",
		"https://updates.push.services.mozilla.com/wpush/v2/x",
		"https://web.push.apple.com/QAbc",
		"https://wns2-par02p.notify.windows.com/w/?token=x",
		"https://fcm.googleapis.com:443/fcm/send/x",
	}
	bad := []string{
		"", "http://fcm.googleapis.com/fcm/send/x", "https://evil.example.com/x",
		"https://127.0.0.1/x", "https://[::1]/x", "https://10.0.0.1/x",
		"https://fcm.googleapis.com.evil.com/x", "https://user:pw@fcm.googleapis.com/x",
		"https://fcm.googleapis.com:8443/x", "https://localhost/x", "https://metadata.google.internal/x",
		"https://fcm.googleapis.com/", "https://fcm.googleapis.com/x#frag", "ftp://fcm.googleapis.com/x",
		"https://evilfcm.googleapis.com.attacker.io/x", "https://" + strings.Repeat("a", 3000) + ".push.apple.com/x",
	}
	for _, u := range ok {
		if err := ValidateEndpoint(u, nil); err != nil {
			t.Errorf("%s should pass: %v", u, err)
		}
	}
	for _, u := range bad {
		if err := ValidateEndpoint(u, nil); !errors.Is(err, ErrInvalidEndpoint) {
			t.Errorf("%q should fail, got %v", u, err)
		}
	}
	s, _, _ := newSvc(t, nil)
	if _, err := s.Subscribe(ctx, alice(), input("https://169.254.169.254/latest")); !errors.Is(err, ErrInvalidEndpoint) {
		t.Fatalf("SSRF endpoint accepted: %v", err)
	}
}

func TestKeysAndConsentValidation(t *testing.T) {
	s, _, _ := newSvc(t, nil)
	in := input(ep1)
	in.P256DH = "short"
	if _, err := s.Subscribe(ctx, alice(), in); !errors.Is(err, ErrInvalidKeys) {
		t.Fatalf("keys: %v", err)
	}
	in = input(ep1)
	in.ConsentTransactional = false
	if _, err := s.Subscribe(ctx, alice(), in); !errors.Is(err, ErrConsentRequired) {
		t.Fatalf("consent: %v", err)
	}
}

func TestSubscribeRateLimit(t *testing.T) {
	s, _, _ := newSvc(t, func(c *Config) {
		c.SubscribeLimiter = NewWindowLimiter(2, time.Hour)
	})
	for i := 0; i < 2; i++ {
		if _, err := s.Subscribe(ctx, alice(), input(ep1)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.Subscribe(ctx, alice(), input(ep1)); !errors.Is(err, ErrRateLimited) {
		t.Fatalf("account limit: %v", err)
	}
	// Per client key (IP hash), across accounts.
	s2, _, _ := newSvc(t, func(c *Config) { c.SubscribeLimiter = NewWindowLimiter(2, time.Hour) })
	in := input(ep1)
	in.RateKey = "iphash"
	for i, sess := range []Session{{"o", "a1"}, {"o", "a2"}} {
		in.Endpoint = ep1 + string(rune('a'+i))
		if _, err := s2.Subscribe(ctx, sess, in); err != nil {
			t.Fatal(err)
		}
	}
	in.Endpoint = ep1 + "z"
	if _, err := s2.Subscribe(ctx, Session{"o", "a3"}, in); !errors.Is(err, ErrRateLimited) {
		t.Fatalf("ip limit: %v", err)
	}
}

func TestMaxPerAccountDeactivatesOldest(t *testing.T) {
	now := time.Now()
	s, st, _ := newSvc(t, func(c *Config) {
		c.MaxPerAccount = 2
		c.Now = func() time.Time { now = now.Add(time.Minute); return now }
	})
	var ids []string
	for _, e := range []string{"a1", "a2", "a3"} {
		sub, err := s.Subscribe(ctx, alice(), input(ep1+e))
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, sub.ID)
	}
	if got, _ := st.Get(ids[0]); got.IsActive {
		t.Fatal("oldest should be deactivated")
	}
	if got, _ := st.Get(ids[2]); !got.IsActive {
		t.Fatal("newest must stay active")
	}
}

func TestDeliver410Deactivates(t *testing.T) {
	s, st, fs := newSvc(t, nil)
	a, _ := s.Subscribe(ctx, alice(), input(ep1))
	fs.status = 404
	rep, err := s.Deliver(ctx, alice(), Message{Kind: KindTransactional, DedupeKey: "t", OrderRef: "o1", Title: "x"})
	if err != nil || rep.Expired != 1 {
		t.Fatalf("rep=%+v err=%v", rep, err)
	}
	if got, _ := st.Get(a.ID); got.IsActive {
		t.Fatal("404 must deactivate")
	}
	rep, _ = s.Deliver(ctx, alice(), Message{Kind: KindTransactional, DedupeKey: "t2", OrderRef: "o1", Title: "x"})
	if rep.Sent+rep.Expired+rep.Failed != 0 {
		t.Fatalf("inactive device still targeted: %+v", rep)
	}
}

func TestDeliverDedupeAndRetryAfterTransientFailure(t *testing.T) {
	s, _, fs := newSvc(t, nil)
	s.Subscribe(ctx, alice(), input(ep1))
	m := Message{Kind: KindTransactional, DedupeKey: "order-1-created", OrderRef: "1", Title: "Pedido", Body: "ok"}
	if rep, _ := s.Deliver(ctx, alice(), m); rep.Sent != 1 {
		t.Fatalf("first: %+v", rep)
	}
	if rep, _ := s.Deliver(ctx, alice(), m); rep.Deduped != 1 || rep.Sent != 0 {
		t.Fatalf("second must dedupe: %+v", rep)
	}
	if len(fs.sent) != 1 {
		t.Fatalf("sent %d times", len(fs.sent))
	}
	// A transient failure releases the claim so the queue retry resends.
	fs.status = 503
	m2 := Message{Kind: KindTransactional, DedupeKey: "order-1-shipped", OrderRef: "1", Title: "Enviado"}
	rep, err := s.Deliver(ctx, alice(), m2)
	if err == nil || rep.Failed != 1 {
		t.Fatalf("503: rep=%+v err=%v", rep, err)
	}
	fs.status = 201
	if rep, _ := s.Deliver(ctx, alice(), m2); rep.Sent != 1 {
		t.Fatalf("retry after 503 must send: %+v", rep)
	}
}

func TestDeliverTransactionalCapPerOrderHour(t *testing.T) {
	s, _, fs := newSvc(t, func(c *Config) { c.TransactionalPerOrderHour = 2 })
	s.Subscribe(ctx, alice(), input(ep1))
	for i, tag := range []string{"a", "b", "c"} {
		rep, _ := s.Deliver(ctx, alice(), Message{Kind: KindTransactional, DedupeKey: tag, OrderRef: "o1", Title: "x"})
		if (i < 2) != (rep.Sent == 1) || (i == 2 && rep.Capped != 1) {
			t.Fatalf("i=%d rep=%+v", i, rep)
		}
	}
	// Another order has its own budget.
	if rep, _ := s.Deliver(ctx, alice(), Message{Kind: KindTransactional, DedupeKey: "d", OrderRef: "o2", Title: "x"}); rep.Sent != 1 {
		t.Fatalf("other order: %+v", rep)
	}
	if len(fs.sent) != 3 {
		t.Fatalf("sent %d", len(fs.sent))
	}
}

func TestDeliverPromoRules(t *testing.T) {
	now := time.Date(2026, 12, 1, 15, 0, 0, 0, time.UTC)
	s, _, fs := newSvc(t, func(c *Config) {
		c.Now = func() time.Time { return now }
		c.QuietStart, c.QuietEnd = 22, 8
	})
	// Without marketing consent: nothing.
	s.Subscribe(ctx, alice(), input(ep1))
	rep, _ := s.Deliver(ctx, alice(), Message{Kind: KindPromo, DedupeKey: "p1", Title: "x"})
	if rep.NoConsent != 1 || len(fs.sent) != 0 {
		t.Fatalf("promo without consent: %+v", rep)
	}
	in := input(ep1)
	in.ConsentMarketing = true
	s.Subscribe(ctx, alice(), in)
	if rep, _ = s.Deliver(ctx, alice(), Message{Kind: KindPromo, DedupeKey: "p1", Title: "x"}); rep.Sent != 1 {
		t.Fatalf("promo with consent: %+v", rep)
	}
	// 1 promo / 72 h.
	if rep, _ = s.Deliver(ctx, alice(), Message{Kind: KindPromo, DedupeKey: "p2", Title: "x"}); rep.Capped != 1 {
		t.Fatalf("second promo within 72h: %+v", rep)
	}
	now = now.Add(73 * time.Hour) // 16:00 UTC, outside quiet hours
	if rep, _ = s.Deliver(ctx, alice(), Message{Kind: KindPromo, DedupeKey: "p3", Title: "x"}); rep.Sent != 1 {
		t.Fatalf("promo after 72h: %+v", rep)
	}
	// Quiet window: held, transactional unaffected.
	now = now.Add(80 * time.Hour).Add(7 * time.Hour) // 23:00 UTC
	rep, _ = s.Deliver(ctx, alice(), Message{Kind: KindPromo, DedupeKey: "p4", Title: "x"})
	if rep.Deferred != 1 || rep.Sent != 0 || rep.NotBefore.Hour() != 8 || !rep.NotBefore.After(now) {
		t.Fatalf("quiet window: %+v", rep)
	}
	if rep, _ = s.Deliver(ctx, alice(), Message{Kind: KindTransactional, DedupeKey: "t1", OrderRef: "o", Title: "x"}); rep.Sent != 1 {
		t.Fatalf("transactional must ignore quiet hours: %+v", rep)
	}
}

func TestDeliverPayloadHasNoPII(t *testing.T) {
	s, _, fs := newSvc(t, nil)
	s.Subscribe(ctx, alice(), input(ep1))
	_, err := s.Deliver(ctx, alice(), Message{
		Kind: KindTransactional, DedupeKey: "t", OrderRef: "10432",
		Title: "Hola juan@example.com", Body: "Llama al +52 55 1234 5678 o paga con 4111 1111 1111 1111. Pedido #10432",
		URL: "/orders/10432", Lang: "es",
	})
	if err != nil {
		t.Fatal(err)
	}
	p := fs.sent[0]
	blob := p.Title + "|" + p.Body
	for _, leak := range []string{"juan@example.com", "5678", "4111"} {
		if strings.Contains(blob, leak) {
			t.Fatalf("PII %q leaked: %q", leak, blob)
		}
	}
	if !strings.Contains(p.Body, "10432") {
		t.Fatalf("order number must survive: %q", p.Body)
	}
	for k := range p.Data {
		switch k {
		case "kind", "order_ref", "lang":
		default:
			t.Fatalf("unexpected data key %q", k)
		}
	}
	if strings.Contains(strings.ToLower(p.URL+p.Tag), "alice") {
		t.Fatal("account id in payload")
	}
}

func TestDeliverRejectsExternalURL(t *testing.T) {
	s, _, _ := newSvc(t, nil)
	s.Subscribe(ctx, alice(), input(ep1))
	for _, u := range []string{"https://evil.com", "//evil.com", "javascript:alert(1)", "/\\evil.com", "/a\r\nb"} {
		if _, err := s.Deliver(ctx, alice(), Message{Kind: KindTransactional, DedupeKey: "t", URL: u}); !errors.Is(err, ErrInvalidURL) {
			t.Errorf("%q accepted: %v", u, err)
		}
	}
}

func TestDeliverOrgIsolation(t *testing.T) {
	s, _, fs := newSvc(t, nil)
	s.Subscribe(ctx, alice(), input(ep1))
	other := Session{OrganizationID: "org-2", AccountID: "alice"} // same account id, other org
	rep, _ := s.Deliver(ctx, other, Message{Kind: KindTransactional, DedupeKey: "t", OrderRef: "o", Title: "x"})
	if rep.Sent != 0 || len(fs.sent) != 0 {
		t.Fatalf("leaked across orgs: %+v", rep)
	}
}

func TestAuthRejectionPolicyAndBreaker(t *testing.T) {
	now := time.Now()
	s, st, fs := newSvc(t, func(c *Config) { c.Now = func() time.Time { return now } })
	a, _ := s.Subscribe(ctx, alice(), input(ep1))
	fs.status = 403
	// Three rejections in a burst do NOT kill it (min span 24h)...
	for _, tag := range []string{"a", "b", "c"} {
		s.Deliver(ctx, alice(), Message{Kind: KindTransactional, DedupeKey: tag, OrderRef: tag, Title: "x"})
	}
	if got, _ := st.Get(a.ID); !got.IsActive || got.FailCount == 0 {
		t.Fatalf("burst must not deactivate: %+v", got)
	}
	// ...but a persistent rejection does. The breaker needs a healthy window
	// of other sends first, otherwise 100% rejection reads as a server fault.
	fs.status = 201
	for i := 0; i < 20; i++ {
		s.noteResult(201, nil)
	}
	fs.status = 403
	now = now.Add(25 * time.Hour)
	s.Deliver(ctx, alice(), Message{Kind: KindTransactional, DedupeKey: "d", OrderRef: "d", Title: "x"})
	if got, _ := st.Get(a.ID); got.IsActive {
		t.Fatalf("persistent 403 must deactivate: %+v", got)
	}
}

func TestBreakerStopsPenalisingOnServerFault(t *testing.T) {
	now := time.Now()
	s, st, fs := newSvc(t, func(c *Config) { c.Now = func() time.Time { return now } })
	a, _ := s.Subscribe(ctx, alice(), input(ep1))
	fs.status = 401
	for i := 0; i < 10; i++ { // everything is rejected: the server is at fault
		s.Deliver(ctx, alice(), Message{Kind: KindTransactional, DedupeKey: string(rune('a' + i)), OrderRef: string(rune('a' + i)), Title: "x"})
	}
	now = now.Add(25 * time.Hour) // span and count would now deactivate it
	s.Deliver(ctx, alice(), Message{Kind: KindTransactional, DedupeKey: "z", OrderRef: "z", Title: "x"})
	if got, _ := st.Get(a.ID); !got.IsActive {
		t.Fatal("subscription must survive a server-side VAPID fault")
	}
}

func TestSenderIsPushService(t *testing.T) {
	var _ Sender = (*push.Service)(nil)
	if http.StatusGone != 410 {
		t.Fatal()
	}
}

// foreignInput carries the keys of a DIFFERENT browser: whoever only knows the
// endpoint URL does not have them.
func foreignInput(endpoint string) Input {
	in := input(endpoint)
	in.P256DH = base64.RawURLEncoding.EncodeToString(append([]byte{0x04}, filled(64, 7)...))
	in.Auth = base64.RawURLEncoding.EncodeToString(filled(16, 9))
	return in
}

func filled(n int, b byte) []byte {
	x := make([]byte, n)
	for i := range x {
		x[i] = b
	}
	return x
}

// Shared browser: the previous session expired without an unsubscribe. The new
// account proves it holds the device by presenting the SAME p256dh and auth.
func TestSubscribeRebindWithProofOfPossession(t *testing.T) {
	s, st, fs := newSvc(t, nil)
	in := input(ep1)
	in.ConsentMarketing = true
	a, _ := s.Subscribe(ctx, alice(), in)
	b, err := s.Subscribe(ctx, bob(), input(ep1))
	if err != nil || b.ID != a.ID {
		t.Fatalf("rebind with the same keys: %v", err)
	}
	got, _ := st.Get(a.ID)
	if got.CustomerAccountID != "bob" || got.ConsentMarketingAt != nil {
		t.Fatalf("owner/consent after rebind: %+v", got)
	}
	s.Deliver(ctx, alice(), Message{Kind: KindTransactional, DedupeKey: "x", OrderRef: "o", Title: "x"})
	if len(fs.sent) != 0 {
		t.Fatal("previous owner still receives on the device")
	}
	s.Deliver(ctx, bob(), Message{Kind: KindTransactional, DedupeKey: "x", OrderRef: "o", Title: "x"})
	if len(fs.sent) != 1 {
		t.Fatal("new owner does not receive")
	}
	// Only ONE of the two secrets is not enough.
	half := foreignInput(ep1)
	half.P256DH = input(ep1).P256DH
	if _, err := s.Subscribe(ctx, alice(), half); !errors.Is(err, ErrEndpointOwned) {
		t.Fatalf("half proof accepted: %v", err)
	}
}

func TestDedupeKeyIsNotTheBrowserTag(t *testing.T) {
	s, _, fs := newSvc(t, nil)
	s.Subscribe(ctx, alice(), input(ep1))
	m := Message{Kind: KindTransactional, DedupeKey: "order-1-shipped", Tag: "order-1", OrderRef: "1", Title: "x"}
	s.Deliver(ctx, alice(), m)
	if fs.sent[0].Tag != "order-1" {
		t.Fatalf("browser tag = %q", fs.sent[0].Tag)
	}
	m.DedupeKey = "order-1-delivered"
	if rep, _ := s.Deliver(ctx, alice(), m); rep.Sent != 1 {
		t.Fatalf("same tag, new fact: %+v", rep)
	}
	m.DedupeKey, m.Tag = "order-1-invoiced", ""
	if rep, _ := s.Deliver(ctx, alice(), m); rep.Sent != 1 {
		t.Fatalf("no tag: %+v", rep)
	}
}

func TestInvalidMessageIsPermanent(t *testing.T) {
	s, _, fs := newSvc(t, nil)
	s.Subscribe(ctx, alice(), input(ep1))
	long := strings.Repeat("a", 129)
	for name, m := range map[string]Message{
		"no dedupe key":    {Kind: KindTransactional},
		"long dedupe key":  {Kind: KindTransactional, DedupeKey: long},
		"long tag":         {Kind: KindTransactional, DedupeKey: "k", Tag: long},
		"long order ref":   {Kind: KindTransactional, DedupeKey: "k", OrderRef: strings.Repeat("o", 65)},
		"unsafe key":       {Kind: KindTransactional, DedupeKey: "a b"},
		"unsafe tag":       {Kind: KindTransactional, DedupeKey: "k", Tag: "<script>"},
		"unsafe order ref": {Kind: KindTransactional, DedupeKey: "k", OrderRef: "o'; drop"},
		"bad kind":         {Kind: "spam", DedupeKey: "k"},
		"external url":     {Kind: KindTransactional, DedupeKey: "k", URL: "https://evil.com"},
	} {
		_, err := s.Deliver(ctx, alice(), m)
		if err == nil || !IsPermanent(err) {
			t.Errorf("%s: want a permanent error, got %v", name, err)
		}
	}
	if len(fs.sent) != 0 {
		t.Fatal("an invalid message was sent")
	}
	if IsPermanent(errors.New("boom")) || IsPermanent(nil) {
		t.Fatal("IsPermanent over-matches")
	}
}

func TestPayloadSizeIsMeasuredSerialized(t *testing.T) {
	s, _, fs := newSvc(t, nil)
	s.Subscribe(ctx, alice(), input(ep1))
	// '<' and '&' take 6 bytes each once JSON-escaped.
	body := strings.Repeat("<&", 200)
	url := "/o?" + strings.Repeat("&", 300)
	rep, err := s.Deliver(ctx, alice(), Message{Kind: KindTransactional, DedupeKey: "big", OrderRef: "1", Title: strings.Repeat("<", 80), Body: body, URL: url})
	if err != nil {
		t.Fatalf("a trimmed payload should fit: %v", err)
	}
	if rep.Sent != 1 {
		t.Fatalf("%+v", rep)
	}
	raw, _ := json.Marshal(fs.sent[0])
	if len(raw) > maxPlaintext {
		t.Fatalf("sent %d bytes, limit %d", len(raw), maxPlaintext)
	}
}

func TestPayloadTooLargeEvenAfterTrimming(t *testing.T) {
	s, _, _ := newSvc(t, nil)
	// Validate caps the URL at 512 bytes, so this is the defense-in-depth path:
	// a URL is never trimmed, and when it alone does not fit the message is
	// permanently invalid.
	_, err := s.payload(Message{Kind: KindTransactional, DedupeKey: "big", Title: "x", Body: "y", URL: "/" + strings.Repeat("&", 700)})
	if !errors.Is(err, ErrPayloadTooLarge) || !IsPermanent(err) {
		t.Fatalf("want permanent ErrPayloadTooLarge, got %v", err)
	}
}

func TestStatus413IsPermanent(t *testing.T) {
	s, _, fs := newSvc(t, nil)
	s.Subscribe(ctx, alice(), input(ep1))
	fs.status = 413
	rep, err := s.Deliver(ctx, alice(), Message{Kind: KindTransactional, DedupeKey: "k", OrderRef: "o", Title: "x"})
	if err != nil || rep.Dropped != 1 || rep.Failed != 0 {
		t.Fatalf("413 must be dropped, not retried: %+v %v", rep, err)
	}
	fs.status = 201
	if rep, _ := s.Deliver(ctx, alice(), Message{Kind: KindTransactional, DedupeKey: "k", OrderRef: "o", Title: "x"}); rep.Deduped != 1 {
		t.Fatalf("%+v", rep)
	}
}

func TestAccountDailyCapCannotBeDodged(t *testing.T) {
	s, _, fs := newSvc(t, func(c *Config) { c.TransactionalPerAccountDay = 3; c.TransactionalPerOrderHour = 100 })
	s.Subscribe(ctx, alice(), input(ep1))
	s.Subscribe(ctx, alice(), input(ep1+"b")) // two devices: one notice counts ONCE
	for i := 0; i < 5; i++ {
		// a fresh order ref and key every time: the per-order cap never trips
		k := string(rune('a' + i))
		s.Deliver(ctx, alice(), Message{Kind: KindTransactional, DedupeKey: "k" + k, OrderRef: "o" + k, Title: "x"})
	}
	if len(fs.sent) != 6 {
		t.Fatalf("sent %d, want 6 (3 notices x 2 devices)", len(fs.sent))
	}
	s.Subscribe(ctx, bob(), foreignInput(ep1+"c"))
	if rep, _ := s.Deliver(ctx, bob(), Message{Kind: KindTransactional, DedupeKey: "z", OrderRef: "z", Title: "x"}); rep.Sent != 1 {
		t.Fatalf("other account blocked: %+v", rep)
	}
}

func TestClaimIsAtomicUnderConcurrency(t *testing.T) {
	st := NewMemoryStore()
	var wg sync.WaitGroup
	var mu sync.Mutex
	ok := 0
	for i := 0; i < 50; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			r, _ := st.Claim(ctx, LedgerEntry{OrganizationID: "o", SubscriptionID: "s", AccountID: "a", Kind: KindTransactional,
				DedupeKey: fmt.Sprintf("k%d", i), At: time.Now()},
				[]Cap{{Scope: CapSubscription, Since: time.Now().Add(-time.Hour), Max: 5}})
			if r == ClaimOK {
				mu.Lock()
				ok++
				mu.Unlock()
			}
		}(i)
	}
	wg.Wait()
	if ok != 5 {
		t.Fatalf("%d claims passed a cap of 5", ok)
	}
}

func TestServerFaultReleasesClaimAndRetries(t *testing.T) {
	s, st, fs := newSvc(t, nil)
	a, _ := s.Subscribe(ctx, alice(), input(ep1))
	fs.status = 403
	fs.reason = "invalid vapid"
	for i := 0; i < 20; i++ { // the whole recent window is rejected: our VAPID is wrong
		s.noteResult(403, nil)
	}
	m := Message{Kind: KindTransactional, DedupeKey: "order-1-created", OrderRef: "1", Title: "x"}
	rep, err := s.Deliver(ctx, alice(), m)
	if err == nil || rep.Failed != 1 || rep.Rejected != 0 {
		t.Fatalf("a server fault must be a transient failure: %+v %v", rep, err)
	}
	if got, _ := st.Get(a.ID); !got.IsActive || got.FailCount != 0 {
		t.Fatalf("device penalised for OUR fault: %+v", got)
	}
	fs.status = 201
	for i := 0; i < 20; i++ {
		s.noteResult(201, nil)
	}
	if rep, _ := s.Deliver(ctx, alice(), m); rep.Sent != 1 {
		t.Fatalf("notice lost after a server fault: %+v", rep)
	}
}

func TestStoredEndpointIsRevalidatedBeforeSend(t *testing.T) {
	s, st, fs := newSvc(t, nil)
	a, _ := s.Subscribe(ctx, alice(), input(ep1))
	row, _ := st.Get(a.ID)
	row.Endpoint = "https://169.254.169.254/latest"
	st.Update(ctx, row)
	rep, _ := s.Deliver(ctx, alice(), Message{Kind: KindTransactional, DedupeKey: "k", OrderRef: "o", Title: "x"})
	if rep.Dropped != 1 || len(fs.sent) != 0 {
		t.Fatalf("an unsafe stored endpoint was used: %+v", rep)
	}
	if got, _ := st.Get(a.ID); got.IsActive {
		t.Fatal("unsafe row must be deactivated")
	}
}

func TestUrgencyAndTTLDependOnKind(t *testing.T) {
	s, _, fs := newSvc(t, nil)
	in := input(ep1)
	in.ConsentMarketing = true
	s.Subscribe(ctx, alice(), in)
	s.Deliver(ctx, alice(), Message{Kind: KindTransactional, DedupeKey: "t", OrderRef: "o", Title: "x"})
	s.Deliver(ctx, alice(), Message{Kind: KindPromo, DedupeKey: "p", Title: "x"})
	tx, promo := fs.sent[0], fs.sent[1]
	if tx.Urgency != "high" || tx.TTL != 86400 || promo.Urgency != "low" || promo.TTL >= tx.TTL {
		t.Fatalf("tx=%q/%d promo=%q/%d", tx.Urgency, tx.TTL, promo.Urgency, promo.TTL)
	}
	raw, _ := json.Marshal(promo)
	if strings.Contains(string(raw), "rgency") || strings.Contains(string(raw), "ttl") {
		t.Fatalf("transport hints leaked into the payload: %s", raw)
	}
}

func TestRejectionReasonIsReported(t *testing.T) {
	var lines []string
	s, _, fs := newSvc(t, func(c *Config) { c.Logf = func(f string, a ...any) { lines = append(lines, fmt.Sprintf(f, a...)) } })
	s.Subscribe(ctx, alice(), input(ep1))
	fs.status, fs.reason = 403, "BadJwtToken"
	rep, _ := s.Deliver(ctx, alice(), Message{Kind: KindTransactional, DedupeKey: "k", OrderRef: "o", Title: "x"})
	if rep.LastReason != "BadJwtToken" || len(lines) != 1 || !strings.Contains(lines[0], "BadJwtToken") {
		t.Fatalf("reason not surfaced: %+v %v", rep, lines)
	}
	if strings.Contains(lines[0], "fcm.googleapis.com") {
		t.Fatal("endpoint in the log line")
	}
}

func TestPurge(t *testing.T) {
	now := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	s, st, _ := newSvc(t, func(c *Config) { c.Now = func() time.Time { return now } })
	day := 24 * time.Hour
	mk := func(acct, ep string, age time.Duration, active bool, success time.Duration) string {
		sub, _ := s.Subscribe(ctx, Session{OrganizationID: "org-1", AccountID: acct}, input(ep))
		row, _ := st.Get(sub.ID)
		row.CreatedAt = now.Add(-age)
		row.IsActive = active
		if success > 0 {
			ts := now.Add(-success)
			row.LastSuccessAt = &ts
		}
		st.Update(ctx, row)
		return sub.ID
	}
	deadOld := mk("a1", ep1+"1", 40*day, false, 0)
	deadNew := mk("a2", ep1+"2", 5*day, false, 0)
	silent := mk("a3", ep1+"3", 120*day, true, 0)
	healthy := mk("a4", ep1+"4", 200*day, true, 2*day)
	stale := mk("a5", ep1+"5", 200*day, true, 100*day)
	if n, err := s.PurgeStale(ctx); err != nil || n != 3 {
		t.Fatalf("purged %d, %v", n, err)
	}
	for id, want := range map[string]bool{deadOld: false, deadNew: true, silent: false, healthy: true, stale: false} {
		if _, ok := st.Get(id); ok != want {
			t.Errorf("%s present=%v want %v", id, ok, want)
		}
	}
	// Account deletion erases every device (and its ledger).
	s.Subscribe(ctx, alice(), input(ep1+"x"))
	s.Subscribe(ctx, alice(), input(ep1+"y"))
	if n, err := s.PurgeAccount(ctx, "org-1", "alice"); err != nil || n != 2 {
		t.Fatalf("account purge %d %v", n, err)
	}
	if _, err := st.FindByEndpoint(ctx, ep1+"x"); !errors.Is(err, ErrNotFound) {
		t.Fatal("endpoint survived the account purge")
	}
	if _, err := s.PurgeAccount(ctx, "", "alice"); err == nil {
		t.Fatal("purge without organization accepted")
	}
	s.Subscribe(ctx, Session{OrganizationID: "org-2", AccountID: "alice"}, input(ep1+"z"))
	s.PurgeAccount(ctx, "org-1", "alice")
	if _, err := st.FindByEndpoint(ctx, ep1+"z"); err != nil {
		t.Fatal("purge crossed organizations")
	}
}
