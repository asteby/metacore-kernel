package session

import (
	"context"
	"net/http"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/uuid"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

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
	s := New(db)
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

func TestReuseOutsideGraceRevokesFamily(t *testing.T) {
	s, clock := newSvc(t)
	ctx := context.Background()
	is := issue(t, s, uuid.New(), false)
	n, err := s.Rotate(ctx, is.Token, Meta{}, Policy{})
	if err != nil {
		t.Fatal(err)
	}
	// Inside grace the old token is a retry (lost response): served, not revoked.
	if _, err := s.Rotate(ctx, is.Token, Meta{}, Policy{}); err != nil {
		t.Fatalf("grace retry must be served, got %v", err)
	}
	*clock = clock.Add(time.Minute)
	if _, err := s.Rotate(ctx, is.Token, Meta{}, Policy{}); err != ErrReused {
		t.Fatalf("want ErrReused, got %v", err)
	}
	// Family dead: even the newest token fails.
	if _, err := s.Rotate(ctx, n.Token, Meta{}, Policy{}); err != ErrRevoked {
		t.Fatalf("want ErrRevoked, got %v", err)
	}
	if ok, _ := s.IsActive(ctx, is.Session.ID); ok {
		t.Fatal("session must be inactive")
	}
}

func TestLostResponseDoesNotRevoke(t *testing.T) {
	s, clock := newSvc(t)
	ctx := context.Background()
	is := issue(t, s, uuid.New(), true)
	// The server rotates T0 -> T1 but the response is lost: the client keeps T0.
	if _, err := s.Rotate(ctx, is.Token, Meta{}, Policy{}); err != nil {
		t.Fatal(err)
	}
	// It retries with T0 three times inside the grace window: every retry is served.
	var last *Issued
	for i := 0; i < 3; i++ {
		*clock = clock.Add(time.Second)
		r, err := s.Rotate(ctx, is.Token, Meta{}, Policy{})
		if err != nil {
			t.Fatalf("retry %d must not fail or revoke: %v", i, err)
		}
		last = r
	}
	if ok, _ := s.IsActive(ctx, is.Session.ID); !ok {
		t.Fatal("session must survive a lost response")
	}
	if last == nil || last.Token == is.Token {
		t.Fatal("a retry must hand out a fresh token")
	}
	// But replaying T0 after the grace window is theft.
	*clock = clock.Add(time.Minute)
	if _, err := s.Rotate(ctx, is.Token, Meta{}, Policy{}); err != ErrReused {
		t.Fatalf("want ErrReused after grace, got %v", err)
	}
}

func TestRacingTabsNeitherIsStranded(t *testing.T) {
	s, _ := newSvc(t)
	ctx := context.Background()
	is := issue(t, s, uuid.New(), false)
	a, err := s.Rotate(ctx, is.Token, Meta{}, Policy{}) // tab 1 wins
	if err != nil {
		t.Fatal(err)
	}
	b, err := s.Rotate(ctx, is.Token, Meta{}, Policy{}) // tab 2 raced with the same token
	if err != nil {
		t.Fatal(err)
	}
	// Whichever Set-Cookie the browser kept, both must still be accepted in grace.
	if _, err := s.Rotate(ctx, a.Token, Meta{}, Policy{}); err != nil {
		t.Fatalf("tab1 token stranded: %v", err)
	}
	if _, err := s.Rotate(ctx, b.Token, Meta{}, Policy{}); err != nil {
		t.Fatalf("tab2 token stranded: %v", err)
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
	// Right id, wrong secret: invalid, and the session is NOT revoked.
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

func TestLogoutByToken(t *testing.T) {
	s, _ := newSvc(t)
	ctx := context.Background()
	u := uuid.New()
	a := issue(t, s, u, false)
	if err := s.RevokeByToken(ctx, a.Token, ReasonLogout); err != nil {
		t.Fatal(err)
	}
	if l, _ := s.List(ctx, u); len(l) != 0 {
		t.Fatalf("list: %d", len(l))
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
