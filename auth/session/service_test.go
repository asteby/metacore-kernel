package session

import (
	"context"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

var testKey = []byte("0123456789abcdef0123456789abcdef-test-key")

func newSvc(t *testing.T) (*Service, *time.Time) {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "s.db")), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if sd, err := db.DB(); err == nil {
			_ = sd.Close()
		}
	})
	s := New(db).WithKey(testKey)
	if err := s.AutoMigrate(); err != nil {
		t.Fatal(err)
	}
	clock := time.Now()
	s.now = func() time.Time { return clock }
	return s, &clock
}

func issue(t *testing.T, s *Service, user uuid.UUID, remember bool) *Issued {
	t.Helper()
	is, err := s.Issue(context.Background(), IssueInput{UserID: user, Remember: remember}, Policy{})
	if err != nil {
		t.Fatal(err)
	}
	return is
}

func TestRotateRequiresAKey(t *testing.T) {
	s, _ := newSvc(t)
	is := issue(t, s, uuid.New(), false)
	s.key = nil
	if _, err := s.Rotate(context.Background(), is.Token, Meta{}, Policy{}); err != ErrNoKey {
		t.Fatalf("want ErrNoKey, got %v", err)
	}
	s.key = []byte("short")
	if _, err := s.Rotate(context.Background(), is.Token, Meta{}, Policy{}); err != ErrNoKey {
		t.Fatalf("a short key must be refused, got %v", err)
	}
}

func TestRotateSlidesAndChangesToken(t *testing.T) {
	s, clock := newSvc(t)
	is := issue(t, s, uuid.New(), true)
	*clock = clock.Add(10 * 24 * time.Hour)
	n, err := s.Rotate(context.Background(), is.Token, Meta{}, Policy{})
	if err != nil {
		t.Fatal(err)
	}
	if n.Token == is.Token {
		t.Fatal("token not rotated")
	}
	if !n.Session.IdleExpiresAt.After(is.Session.IdleExpiresAt) {
		t.Fatal("idle expiry did not slide")
	}
	if n.Session.IdleExpiresAt.After(n.Session.AbsoluteAt) {
		t.Fatal("idle beyond absolute cap")
	}
}

// (i) A client times out and retries; the first request committed anyway, in
// either order. Both ends of the race must hold the SAME valid secret and
// neither may revoke the session.
func TestLateTimeoutRetryConvergesOnOneSecret(t *testing.T) {
	s, clock := newSvc(t)
	ctx := context.Background()
	is := issue(t, s, uuid.New(), true)
	first, err := s.Rotate(ctx, is.Token, Meta{}, Policy{}) // commits, response never read
	if err != nil {
		t.Fatal(err)
	}
	*clock = clock.Add(2 * time.Second)
	retry, err := s.Rotate(ctx, is.Token, Meta{}, Policy{}) // the timed-out client retries
	if err != nil {
		t.Fatalf("retry inside the grace window must be served: %v", err)
	}
	if retry.Token != first.Token {
		t.Fatal("a retry must return the SAME successor (no forked chain)")
	}
	// Whichever cookie the browser kept, it is the one secret that works.
	if _, err := s.Rotate(ctx, retry.Token, Meta{}, Policy{}); err != nil {
		t.Fatalf("the converged secret must be valid: %v", err)
	}
	if ok, _ := s.IsActive(ctx, is.Session.ID); !ok {
		t.Fatal("no revocation expected")
	}
}

// (ii) Tabs without Web Locks: both rotate the same token, the Set-Cookie
// responses land in the reverse order. Both secrets are the same.
func TestTabsWithoutLocksGetTheSameSecret(t *testing.T) {
	s, _ := newSvc(t)
	ctx := context.Background()
	is := issue(t, s, uuid.New(), false)
	a, err := s.Rotate(ctx, is.Token, Meta{}, Policy{})
	if err != nil {
		t.Fatal(err)
	}
	b, err := s.Rotate(ctx, is.Token, Meta{}, Policy{})
	if err != nil {
		t.Fatal(err)
	}
	if a.Token != b.Token {
		t.Fatal("racing tabs must converge on one secret")
	}
	for _, tok := range []string{b.Token, a.Token} { // reverse order of arrival
		if _, err := s.Rotate(ctx, tok, Meta{}, Policy{}); err != nil {
			t.Fatalf("either arrival order must work: %v", err)
		}
	}
}

// (iii) The attacker holding a stolen token rotates twice to erase the trail;
// the victim's (already rotated, no longer "previous") token then revokes the
// whole session.
func TestStolenTokenRotatedTwiceStillTriggersReuseDetection(t *testing.T) {
	s, clock := newSvc(t)
	ctx := context.Background()
	is := issue(t, s, uuid.New(), true)
	t0 := is.Token
	a1, err := s.Rotate(ctx, t0, Meta{}, Policy{}) // attacker, first refresh
	if err != nil {
		t.Fatal(err)
	}
	*clock = clock.Add(time.Minute)
	a2, err := s.Rotate(ctx, a1.Token, Meta{}, Policy{}) // attacker, second refresh
	if err != nil {
		t.Fatal(err)
	}
	*clock = clock.Add(time.Minute)
	if _, err := s.Rotate(ctx, t0, Meta{}, Policy{}); err != ErrReused { // the victim comes back
		t.Fatalf("a historic secret must revoke the session, got %v", err)
	}
	if _, err := s.Rotate(ctx, a2.Token, Meta{}, Policy{}); err != ErrRevoked {
		t.Fatalf("the attacker's newest token must die too, got %v", err)
	}
}

func TestReuseOutsideGraceRevokesFamily(t *testing.T) {
	s, clock := newSvc(t)
	ctx := context.Background()
	is := issue(t, s, uuid.New(), false)
	n, err := s.Rotate(ctx, is.Token, Meta{}, Policy{})
	if err != nil {
		t.Fatal(err)
	}
	*clock = clock.Add(time.Minute)
	if _, err := s.Rotate(ctx, is.Token, Meta{}, Policy{}); err != ErrReused {
		t.Fatalf("want ErrReused, got %v", err)
	}
	if _, err := s.Rotate(ctx, n.Token, Meta{}, Policy{}); err != ErrRevoked {
		t.Fatalf("want ErrRevoked, got %v", err)
	}
	if ok, _ := s.IsActive(ctx, is.Session.ID); ok {
		t.Fatal("session must be inactive")
	}
}

// (iv) A legitimate retry inside the grace window never revokes, however many.
func TestLostResponseRetriesInsideGraceNeverRevoke(t *testing.T) {
	s, clock := newSvc(t)
	ctx := context.Background()
	is := issue(t, s, uuid.New(), true)
	first, _ := s.Rotate(ctx, is.Token, Meta{}, Policy{})
	for i := 0; i < 3; i++ {
		*clock = clock.Add(time.Second)
		r, err := s.Rotate(ctx, is.Token, Meta{}, Policy{})
		if err != nil || r.Token != first.Token {
			t.Fatalf("retry %d: %v", i, err)
		}
	}
	*clock = clock.Add(time.Minute) // grace over: now it IS theft
	if _, err := s.Rotate(ctx, is.Token, Meta{}, Policy{}); err != ErrReused {
		t.Fatalf("want ErrReused after grace, got %v", err)
	}
}

func TestGraceIsMeasuredFromTheFirstRotation(t *testing.T) {
	s, clock := newSvc(t)
	ctx := context.Background()
	pol := Policy{ReuseGrace: 10 * time.Second}
	is := issue(t, s, uuid.New(), false)
	if _, err := s.Rotate(ctx, is.Token, Meta{}, pol); err != nil {
		t.Fatal(err)
	}
	// Retries keep landing; the window must NOT slide with them.
	for i := 0; i < 3; i++ {
		*clock = clock.Add(4 * time.Second)
		_, err := s.Rotate(ctx, is.Token, Meta{}, pol)
		if i < 2 && err != nil {
			t.Fatalf("retry %d inside the window: %v", i, err)
		}
		if i == 2 && err != ErrReused {
			t.Fatalf("12s after the first rotation the replay is theft, got %v", err)
		}
	}
}

func TestHistoryIsBounded(t *testing.T) {
	s, clock := newSvc(t)
	ctx := context.Background()
	is := issue(t, s, uuid.New(), true)
	tok := is.Token
	for i := 0; i < maxUsedHashes+5; i++ {
		*clock = clock.Add(time.Minute)
		n, err := s.Rotate(ctx, tok, Meta{}, Policy{})
		if err != nil {
			t.Fatal(err)
		}
		tok = n.Token
	}
	var row Session
	s.db.First(&row, "id = ?", is.Session.ID)
	if got := len(splitHist(row.UsedHashes)); got != maxUsedHashes {
		t.Fatalf("history must be capped at %d, got %d", maxUsedHashes, got)
	}
}

func splitHist(h string) []string {
	var out []string
	for _, e := range strings.Split(h, ",") {
		if e != "" {
			out = append(out, e)
		}
	}
	return out
}

func TestKeyChangeBetweenRotationAndRetryDoesNotStrand(t *testing.T) {
	s, _ := newSvc(t)
	ctx := context.Background()
	is := issue(t, s, uuid.New(), false)
	if _, err := s.Rotate(ctx, is.Token, Meta{}, Policy{}); err != nil {
		t.Fatal(err)
	}
	s.key = []byte("a-different-key-a-different-key-a-different-key")
	r, err := s.Rotate(ctx, is.Token, Meta{}, Policy{})
	if err != nil {
		t.Fatalf("a retry across a key change must still be served: %v", err)
	}
	if _, err := s.Rotate(ctx, r.Token, Meta{}, Policy{}); err != nil {
		t.Fatalf("the fallback secret must be valid: %v", err)
	}
}

func TestExpiry(t *testing.T) {
	s, clock := newSvc(t)
	is := issue(t, s, uuid.New(), false)
	*clock = clock.Add(13 * time.Hour) // idle 12h
	if _, err := s.Rotate(context.Background(), is.Token, Meta{}, Policy{}); err != ErrExpired {
		t.Fatalf("want ErrExpired, got %v", err)
	}
	r := issue(t, s, uuid.New(), true)
	*clock = clock.Add(31 * 24 * time.Hour) // remember 30d idle
	if _, err := s.Rotate(context.Background(), r.Token, Meta{}, Policy{}); err != ErrExpired {
		t.Fatalf("want ErrExpired, got %v", err)
	}
}

func TestAbsoluteCap(t *testing.T) {
	s, clock := newSvc(t)
	ctx := context.Background()
	pol := Policy{RememberTTL: 30 * 24 * time.Hour}
	is, _ := s.Issue(ctx, IssueInput{UserID: uuid.New(), Remember: true}, pol)
	tok := is.Token
	for i := 0; i < 3; i++ { // 3 x 29d keeps sliding alive but hits the 90d cap
		*clock = clock.Add(29 * 24 * time.Hour)
		n, err := s.Rotate(ctx, tok, Meta{}, pol)
		if err != nil {
			t.Fatalf("rotation %d: %v", i, err)
		}
		tok = n.Token
	}
	*clock = clock.Add(29 * 24 * time.Hour)
	if _, err := s.Rotate(ctx, tok, Meta{}, pol); err != ErrExpired {
		t.Fatalf("want ErrExpired past absolute cap, got %v", err)
	}
}

func TestMalformedAndUnknown(t *testing.T) {
	s, _ := newSvc(t)
	for _, raw := range []string{"", "x", "mrt_", "mrt_zz.aaaa", "Bearer abc", "mrt_" + uuid.New().String() + ".x"} {
		if _, err := s.Rotate(context.Background(), raw, Meta{}, Policy{}); err != ErrInvalid {
			t.Fatalf("%q: want ErrInvalid, got %v", raw, err)
		}
	}
	is := issue(t, s, uuid.New(), false)
	bad := formatToken(is.Session.ID, "A0000000000000000000000000000000000000000000")
	if _, err := s.Rotate(context.Background(), bad, Meta{}, Policy{}); err != ErrInvalid {
		t.Fatalf("got %v", err)
	}
	if _, err := s.Rotate(context.Background(), is.Token, Meta{}, Policy{}); err != nil {
		t.Fatalf("real token must survive a guess: %v", err)
	}
}

func TestRevocationAndOwnership(t *testing.T) {
	s, _ := newSvc(t)
	ctx := context.Background()
	u := uuid.New()
	a, b := issue(t, s, u, false), issue(t, s, u, true)
	other := issue(t, s, uuid.New(), false)
	if err := s.Revoke(ctx, u, other.Session.ID, ReasonUser); err == nil {
		t.Fatal("must not revoke another user's session")
	}
	n, err := s.RevokeAll(ctx, u, a.Session.ID, ReasonPassword)
	if err != nil || n != 1 {
		t.Fatalf("revoke all: %d %v", n, err)
	}
	if _, err := s.Rotate(ctx, b.Token, Meta{}, Policy{}); err != ErrRevoked {
		t.Fatalf("want ErrRevoked, got %v", err)
	}
	if _, err := s.Rotate(ctx, a.Token, Meta{}, Policy{}); err != nil {
		t.Fatalf("excepted session must live: %v", err)
	}
	if ok, _ := s.IsActive(ctx, uuid.New()); ok {
		t.Fatal("unknown sid must not be active")
	}
}

func TestSecretIsVerifiedBeforeStateAnswers(t *testing.T) {
	s, _ := newSvc(t)
	ctx := context.Background()
	u := uuid.New()
	is := issue(t, s, u, false)
	if err := s.Revoke(ctx, u, is.Session.ID, ReasonUser); err != nil {
		t.Fatal(err)
	}
	bad := formatToken(is.Session.ID, "B0000000000000000000000000000000000000000000")
	if _, err := s.Rotate(ctx, bad, Meta{}, Policy{}); err != ErrInvalid {
		t.Fatalf("a wrong secret must not learn the session is revoked: %v", err)
	}
	if _, err := s.Rotate(ctx, is.Token, Meta{}, Policy{}); err != ErrRevoked {
		t.Fatalf("right secret on revoked session: %v", err)
	}
}

func TestRevokeByTokenNeedsTheSecret(t *testing.T) {
	s, _ := newSvc(t)
	ctx := context.Background()
	is := issue(t, s, uuid.New(), false)
	bad := formatToken(is.Session.ID, "C0000000000000000000000000000000000000000000")
	_ = s.RevokeByToken(ctx, bad, ReasonLogout)
	if ok, _ := s.IsActive(ctx, is.Session.ID); !ok {
		t.Fatal("logging out by id alone must not revoke")
	}
	_ = s.RevokeByToken(ctx, is.Token, ReasonLogout)
	if ok, _ := s.IsActive(ctx, is.Session.ID); ok {
		t.Fatal("the real token must revoke")
	}
	if err := s.RevokeByToken(ctx, "garbage", ReasonLogout); err != nil {
		t.Fatal("garbage must be a no-op")
	}
}

func TestDeviceLimit(t *testing.T) {
	s, clock := newSvc(t)
	ctx := context.Background()
	u := uuid.New()
	pol := Policy{MaxDevices: 2}
	var first *Issued
	for i := 0; i < 3; i++ {
		*clock = clock.Add(time.Minute)
		is, err := s.Issue(ctx, IssueInput{UserID: u}, pol)
		if err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			first = is
		}
	}
	l, _ := s.List(ctx, u)
	if len(l) != 2 {
		t.Fatalf("want 2 active, got %d", len(l))
	}
	if _, err := s.Rotate(ctx, first.Token, Meta{}, pol); err != ErrRevoked {
		t.Fatalf("oldest must be revoked, got %v", err)
	}
}

func TestPolicyClamps(t *testing.T) {
	p := Policy{AccessTTL: 48 * time.Hour, IdleTTL: 999 * time.Hour, RememberTTL: 9999 * time.Hour, MaxDevices: 9999}.Normalize()
	if p.AccessTTL != MaxAccessTTL || p.IdleTTL != MaxIdleTTL || p.RememberTTL != MaxRememberTTL || p.MaxDevices != MaxDevicesLimit {
		t.Fatalf("not clamped: %+v", p)
	}
	if p := (Policy{AccessTTL: time.Second}).Normalize(); p.AccessTTL != MinAccessTTL {
		t.Fatalf("access TTL below the minimum: %v", p.AccessTTL)
	}
	if d := (Policy{}).Normalize(); d != DefaultPolicy() {
		t.Fatalf("defaults: %+v", d)
	}
}

func TestCookie(t *testing.T) {
	c := CookieConfig{Secure: true}
	r := c.Build("t", true, time.Hour)
	if !r.HttpOnly || !r.Secure || r.SameSite != http.SameSiteStrictMode || r.MaxAge != 3600 || r.Path != "/api/auth" {
		t.Fatalf("remember cookie: %+v", r)
	}
	if p := c.Build("t", false, time.Hour); p.MaxAge != 0 || !p.Expires.IsZero() {
		t.Fatalf("plain cookie must be a browser-session cookie: %+v", p)
	}
	if cl := c.Clear(); cl.MaxAge >= 0 || cl.Value != "" {
		t.Fatalf("clear: %+v", cl)
	}
	if !SecureFor(false, "", true) || !SecureFor(false, "https", false) || SecureFor(false, "http", false) {
		t.Fatal("SecureFor")
	}
}

func TestSetOrganizationChecksOwnership(t *testing.T) {
	s, _ := newSvc(t)
	ctx := context.Background()
	u := uuid.New()
	a := issue(t, s, u, false)
	org := uuid.New()
	if err := s.SetOrganization(ctx, u, a.Session.ID, org); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.Get(ctx, u, a.Session.ID); got.OrganizationID != org {
		t.Fatal("org not stored")
	}
	if err := s.SetOrganization(ctx, uuid.New(), a.Session.ID, org); err == nil {
		t.Fatal("another user must not change it")
	}
}

func TestLabelFromUserAgent(t *testing.T) {
	cases := map[string]string{
		"Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 Chrome/120 Safari/537.36 Edg/120": "Edge / Windows",
		"Mozilla/5.0 (iPhone; CPU iPhone OS 17 like Mac OS X) AppleWebKit Version/17 Safari/604":        "Safari / iPhone",
		"": "",
	}
	for ua, want := range cases {
		if got := LabelFromUserAgent(ua); got != want {
			t.Fatalf("%q: got %q want %q", ua, got, want)
		}
	}
}

func TestNotAfterBoundsTheSession(t *testing.T) {
	s, clock := newSvc(t)
	ctx := context.Background()
	limit := clock.Add(2 * time.Hour)
	is, err := s.Issue(ctx, IssueInput{UserID: uuid.New(), Remember: true, NotAfter: limit}, Policy{})
	if err != nil {
		t.Fatal(err)
	}
	if !is.Session.AbsoluteAt.Equal(limit) || is.Session.IdleExpiresAt.After(limit) {
		t.Fatalf("not bounded: %+v", is.Session)
	}
	*clock = clock.Add(3 * time.Hour)
	if _, err := s.Rotate(ctx, is.Token, Meta{}, Policy{}); err != ErrExpired {
		t.Fatalf("want ErrExpired past NotAfter, got %v", err)
	}
	if _, err := s.Issue(ctx, IssueInput{UserID: uuid.New(), NotAfter: clock.Add(-time.Minute)}, Policy{}); err != ErrExpired {
		t.Fatalf("a past NotAfter must be refused, got %v", err)
	}
}

func TestRememberAbsoluteCapIs90Days(t *testing.T) {
	s, _ := newSvc(t)
	is, _ := s.Issue(context.Background(), IssueInput{UserID: uuid.New(), Remember: true}, Policy{RememberTTL: 90 * 24 * time.Hour})
	if got := is.Session.AbsoluteAt.Sub(is.Session.CreatedAt); got > MaxRememberAbsoluteTTL {
		t.Fatalf("absolute cap %v exceeds 90d", got)
	}
}

func TestPeekVerifiesTheSecret(t *testing.T) {
	s, _ := newSvc(t)
	ctx := context.Background()
	is := issue(t, s, uuid.New(), false)
	if row, err := s.Peek(ctx, is.Token); err != nil || row.ID != is.Session.ID {
		t.Fatalf("a valid token peeks: %v", err)
	}
	bad := formatToken(is.Session.ID, "D0000000000000000000000000000000000000000000")
	if _, err := s.Peek(ctx, bad); err != ErrInvalid {
		t.Fatalf("a wrong secret must not reveal the session: %v", err)
	}
}
