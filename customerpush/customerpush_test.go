package customerpush

import (
	"context"
	"encoding/base64"
	"errors"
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
	err     error
	sent    []push.Payload
	targets []string
}

func (f *fakeSender) Send(_ context.Context, sub *push.PushSubscription, p push.Payload) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sent = append(f.sent, p)
	f.targets = append(f.targets, sub.Endpoint)
	return f.status, f.err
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
	if _, err := s.Subscribe(ctx, bob(), input(ep1)); !errors.Is(err, ErrEndpointOwned) {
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
	if _, err := s.Subscribe(ctx, other, input(ep1)); !errors.Is(err, ErrEndpointOwned) {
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
	s.Deliver(ctx, alice(), Message{Kind: KindTransactional, Tag: "t1", OrderRef: "o1", Title: "x"})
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
	rep, err := s.Deliver(ctx, alice(), Message{Kind: KindTransactional, Tag: "t", OrderRef: "o1", Title: "x"})
	if err != nil || rep.Expired != 1 {
		t.Fatalf("rep=%+v err=%v", rep, err)
	}
	if got, _ := st.Get(a.ID); got.IsActive {
		t.Fatal("404 must deactivate")
	}
	rep, _ = s.Deliver(ctx, alice(), Message{Kind: KindTransactional, Tag: "t2", OrderRef: "o1", Title: "x"})
	if rep.Sent+rep.Expired+rep.Failed != 0 {
		t.Fatalf("inactive device still targeted: %+v", rep)
	}
}

func TestDeliverDedupeAndRetryAfterTransientFailure(t *testing.T) {
	s, _, fs := newSvc(t, nil)
	s.Subscribe(ctx, alice(), input(ep1))
	m := Message{Kind: KindTransactional, Tag: "order-1-created", OrderRef: "1", Title: "Pedido", Body: "ok"}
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
	m2 := Message{Kind: KindTransactional, Tag: "order-1-shipped", OrderRef: "1", Title: "Enviado"}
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
		rep, _ := s.Deliver(ctx, alice(), Message{Kind: KindTransactional, Tag: tag, OrderRef: "o1", Title: "x"})
		if (i < 2) != (rep.Sent == 1) || (i == 2 && rep.Capped != 1) {
			t.Fatalf("i=%d rep=%+v", i, rep)
		}
	}
	// Another order has its own budget.
	if rep, _ := s.Deliver(ctx, alice(), Message{Kind: KindTransactional, Tag: "d", OrderRef: "o2", Title: "x"}); rep.Sent != 1 {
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
	rep, _ := s.Deliver(ctx, alice(), Message{Kind: KindPromo, Tag: "p1", Title: "x"})
	if rep.NoConsent != 1 || len(fs.sent) != 0 {
		t.Fatalf("promo without consent: %+v", rep)
	}
	in := input(ep1)
	in.ConsentMarketing = true
	s.Subscribe(ctx, alice(), in)
	if rep, _ = s.Deliver(ctx, alice(), Message{Kind: KindPromo, Tag: "p1", Title: "x"}); rep.Sent != 1 {
		t.Fatalf("promo with consent: %+v", rep)
	}
	// 1 promo / 72 h.
	if rep, _ = s.Deliver(ctx, alice(), Message{Kind: KindPromo, Tag: "p2", Title: "x"}); rep.Capped != 1 {
		t.Fatalf("second promo within 72h: %+v", rep)
	}
	now = now.Add(73 * time.Hour) // 16:00 UTC, outside quiet hours
	if rep, _ = s.Deliver(ctx, alice(), Message{Kind: KindPromo, Tag: "p3", Title: "x"}); rep.Sent != 1 {
		t.Fatalf("promo after 72h: %+v", rep)
	}
	// Quiet window: held, transactional unaffected.
	now = now.Add(80 * time.Hour).Add(7 * time.Hour) // 23:00 UTC
	rep, _ = s.Deliver(ctx, alice(), Message{Kind: KindPromo, Tag: "p4", Title: "x"})
	if rep.Deferred != 1 || rep.Sent != 0 || rep.NotBefore.Hour() != 8 || !rep.NotBefore.After(now) {
		t.Fatalf("quiet window: %+v", rep)
	}
	if rep, _ = s.Deliver(ctx, alice(), Message{Kind: KindTransactional, Tag: "t1", OrderRef: "o", Title: "x"}); rep.Sent != 1 {
		t.Fatalf("transactional must ignore quiet hours: %+v", rep)
	}
}

func TestDeliverPayloadHasNoPII(t *testing.T) {
	s, _, fs := newSvc(t, nil)
	s.Subscribe(ctx, alice(), input(ep1))
	_, err := s.Deliver(ctx, alice(), Message{
		Kind: KindTransactional, Tag: "t", OrderRef: "10432",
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
		if _, err := s.Deliver(ctx, alice(), Message{Kind: KindTransactional, Tag: "t", URL: u}); !errors.Is(err, ErrInvalidURL) {
			t.Errorf("%q accepted: %v", u, err)
		}
	}
}

func TestDeliverOrgIsolation(t *testing.T) {
	s, _, fs := newSvc(t, nil)
	s.Subscribe(ctx, alice(), input(ep1))
	other := Session{OrganizationID: "org-2", AccountID: "alice"} // same account id, other org
	rep, _ := s.Deliver(ctx, other, Message{Kind: KindTransactional, Tag: "t", OrderRef: "o", Title: "x"})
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
		s.Deliver(ctx, alice(), Message{Kind: KindTransactional, Tag: tag, OrderRef: tag, Title: "x"})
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
	s.Deliver(ctx, alice(), Message{Kind: KindTransactional, Tag: "d", OrderRef: "d", Title: "x"})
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
		s.Deliver(ctx, alice(), Message{Kind: KindTransactional, Tag: string(rune('a' + i)), OrderRef: string(rune('a' + i)), Title: "x"})
	}
	now = now.Add(25 * time.Hour) // span and count would now deactivate it
	s.Deliver(ctx, alice(), Message{Kind: KindTransactional, Tag: "z", OrderRef: "z", Title: "x"})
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
