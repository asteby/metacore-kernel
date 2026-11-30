package session

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

// The successor is keyed on the RAW secret the client presented. Database
// (hashes) + key must NOT be enough to compute the next secret of a session.
func TestSuccessorIsKeyedOnTheRawSecretNotItsHash(t *testing.T) {
	s, _ := newSvc(t)
	ctx := context.Background()
	is := issue(t, s, uuid.New(), false)
	next, err := s.Rotate(ctx, is.Token, Meta{}, Policy{})
	if err != nil {
		t.Fatal(err)
	}
	var row Session
	s.db.First(&row, "id = ?", is.Session.ID)
	// An attacker with the database row (the stored hashes) and the key tries the
	// "obvious" derivation from the hash of the presented secret.
	_, secret, _ := parseToken(is.Token)
	for _, material := range []string{hashSecret(secret), row.PreviousHash, row.CurrentHash} {
		m := hmac.New(sha256.New, s.key)
		m.Write([]byte("metacore/session/succ/v2"))
		m.Write(is.Session.ID[:])
		m.Write([]byte(material))
		guess := formatToken(is.Session.ID, base64.RawURLEncoding.EncodeToString(m.Sum(nil)))
		if guess == next.Token {
			t.Fatal("the successor must not be derivable from stored hashes")
		}
	}
	// ... while the raw secret does derive it (that is what makes retries converge).
	m := hmac.New(sha256.New, s.key)
	m.Write([]byte("metacore/session/succ/v2"))
	m.Write(is.Session.ID[:])
	m.Write([]byte(secret))
	if formatToken(is.Session.ID, base64.RawURLEncoding.EncodeToString(m.Sum(nil))) != next.Token {
		t.Fatal("the successor must be HMAC(key, label||id||raw presented secret)")
	}
}

// A refresh whose response is lost is retried after the client's own timeout
// (8-12 s): that retry must land INSIDE the default grace window.
func TestRetryAfterAClientTimeoutIsInsideTheDefaultGrace(t *testing.T) {
	s, clock := newSvc(t)
	ctx := context.Background()
	is := issue(t, s, uuid.New(), true)
	first, err := s.Rotate(ctx, is.Token, Meta{}, Policy{}) // committed, response lost
	if err != nil {
		t.Fatal(err)
	}
	for _, wait := range []time.Duration{0, 13 * time.Second, 45 * time.Second} { // timeout + backoffs
		*clock = clock.Add(wait)
		r, err := s.Rotate(ctx, is.Token, Meta{}, Policy{})
		if err != nil || r.Token != first.Token {
			t.Fatalf("a retry %v after the rotation must converge, got %v", wait, err)
		}
	}
	if d := DefaultPolicy().ReuseGrace; d < 60*time.Second {
		t.Fatalf("default grace %v must exceed every client timeout", d)
	}
	*clock = clock.Add(30 * time.Second) // past 60 s from the rotation
	if _, err := s.Rotate(ctx, is.Token, Meta{}, Policy{}); err != ErrReused {
		t.Fatalf("after the window it IS theft: %v", err)
	}
}

func TestPlainSessionCookieIsPersistentCappedAt24h(t *testing.T) {
	s, _ := newSvc(t)
	plain := issue(t, s, uuid.New(), false)
	if plain.CookieTTL != 12*time.Hour { // idle window 12h < 24h
		t.Fatalf("plain cookie ttl: %v", plain.CookieTTL)
	}
	long, _ := s.Issue(context.Background(), IssueInput{UserID: uuid.New()}, Policy{IdleTTL: 72 * time.Hour})
	if long.CookieTTL != 24*time.Hour {
		t.Fatalf("a plain cookie never outlives 24h: %v", long.CookieTTL)
	}
	rem := issue(t, s, uuid.New(), true)
	if rem.CookieTTL != 30*24*time.Hour {
		t.Fatalf("remembered cookie follows its sliding window: %v", rem.CookieTTL)
	}
	if ck := (CookieConfig{}).Build(plain.Token, plain.CookieTTL); ck.MaxAge != int((12 * time.Hour).Seconds()) {
		t.Fatalf("the plain cookie must be persistent (survive closing the browser): %+v", ck)
	}
}

func TestRevokeAllSessionsAndKeyRotationDoesNotEndSessions(t *testing.T) {
	s, _ := newSvc(t)
	ctx := context.Background()
	a, b := issue(t, s, uuid.New(), true), issue(t, s, uuid.New(), false)
	// Rotating the signing key does NOT end sessions (validation is against stored hashes).
	s.key = []byte("rotated-key-rotated-key-rotated-key-rotated")
	if _, err := s.Rotate(ctx, a.Token, Meta{}, Policy{}); err != nil {
		t.Fatalf("a key rotation must not end sessions: %v", err)
	}
	n, err := s.RevokeAllSessions(ctx, "")
	if err != nil || n != 2 {
		t.Fatalf("revoke all: %d %v", n, err)
	}
	for _, is := range []*Issued{a, b} {
		if ok, _ := s.IsActive(ctx, is.Session.ID); ok {
			t.Fatal("RevokeAllSessions must end every session")
		}
	}
	var reason string
	s.db.Raw(`SELECT revoked_reason FROM metacore_auth_sessions WHERE id = ?`, a.Session.ID).Scan(&reason)
	if !strings.Contains(reason, "admin") {
		t.Fatalf("default reason: %q", reason)
	}
}

// A sign-in whose timestamp predates sessions committed while it waited for the
// per-user lock must still count as ONE of the max slots (the cap is never
// exceeded) and must itself survive.
func TestDeviceLimitCountsTheNewSessionEvenWhenItIsTheOldest(t *testing.T) {
	s, clock := newSvc(t)
	ctx := context.Background()
	u := uuid.New()
	pol := Policy{MaxDevices: 3}
	for i := 0; i < 3; i++ {
		*clock = clock.Add(time.Minute)
		issue(t, s, u, false)
	}
	*clock = clock.Add(-time.Hour) // the "late" sign-in carries an older timestamp
	late, err := s.Issue(ctx, IssueInput{UserID: u}, pol)
	if err != nil {
		t.Fatal(err)
	}
	l, _ := s.List(ctx, u)
	if len(l) != 3 {
		t.Fatalf("the cap is 3, got %d active", len(l))
	}
	if ok, _ := s.IsActive(ctx, late.Session.ID); !ok {
		t.Fatal("the session being issued must survive its own cap")
	}
}
