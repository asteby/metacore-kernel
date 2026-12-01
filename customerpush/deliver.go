package customerpush

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/asteby/metacore-kernel/push"
	"github.com/asteby/metacore-kernel/redact"
)

// Message is one notification for ONE shopper account. Title and Body arrive
// already localized by the producer (the addon template); they are scrubbed of
// e-mails, phones and card numbers here as defense in depth.
//
// DedupeKey and Tag are different things. DedupeKey identifies the FACT being
// notified and drives the per-device dedupe and the ledger ("order-123-shipped");
// it never reaches the browser. Tag only groups/replaces notifications on the
// screen of the device (the Notification API tag) and may be empty.
type Message struct {
	Kind      string // KindTransactional | KindPromo
	OrderRef  string // opaque order reference (cap per order); "" for promos
	DedupeKey string // required, <= 128 chars of [A-Za-z0-9_.:-]
	Tag       string // optional, same alphabet and size
	Title     string
	Body      string
	URL       string // relative path opened on click ("/orders/123")
	Lang      string
	Market    string
}

// Report is the outcome of one Deliver.
type Report struct {
	Sent      int
	Failed    int // transient: the caller may retry
	Expired   int // 404/410: deactivated
	Rejected  int // 401/403 attributed to the subscription
	Dropped   int // permanent for this message (413, invalid stored endpoint): never retry
	Deduped   int
	Capped    int
	NoConsent int
	Deferred  int       // promo held by the quiet window
	NotBefore time.Time // earliest time to retry the Deferred ones
	// LastReason is the bounded, scrubbed reason of the last rejection.
	LastReason string
}

// Limits of the message fields. maxPlaintext is what Web Push guarantees: 4096
// bytes per message minus the aes128gcm record overhead, with margin.
const (
	maxKeyLen    = 128
	maxRefLen    = 64
	maxPlaintext = 3500
)

// validToken is the alphabet of keys, tags and refs: no spaces, no controls,
// no path or markup characters.
func validToken(s string, max int) bool {
	if len(s) > max {
		return false
	}
	for _, r := range s {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_' || r == '.' || r == ':') {
			return false
		}
	}
	return true
}

// Validate checks a message WITHOUT touching any store. Every error it returns
// is permanent: a queue must not retry it.
func (m Message) Validate() error {
	if m.Kind != KindTransactional && m.Kind != KindPromo {
		return ErrInvalidKind
	}
	if m.DedupeKey == "" || !validToken(m.DedupeKey, maxKeyLen) || !validToken(m.Tag, maxKeyLen) || !validToken(m.OrderRef, maxRefLen) {
		return ErrInvalidMessage
	}
	return validRelativeURL(m.URL)
}

// Deliver sends m to every active device of the account. It returns an error
// only when something was deliverable and nothing got through TRANSIENTLY, so a
// durable queue retries without re-alerting devices that already got it (the
// claim of a failed send is released; sent ones stay claimed and dedupe).
// Invalid messages return a permanent error (ErrInvalidKind, ErrInvalidMessage,
// ErrInvalidURL, ErrPayloadTooLarge); see IsPermanent.
func (s *Service) Deliver(ctx context.Context, sess Session, m Message) (Report, error) {
	var rep Report
	if !sess.valid() {
		return rep, ErrUnauthenticated
	}
	if s.cfg.Ledger == nil || s.cfg.Sender == nil {
		return rep, fmt.Errorf("customerpush: Ledger and Sender are required to deliver")
	}
	if err := m.Validate(); err != nil {
		return rep, err
	}
	payload, err := s.payload(m)
	if err != nil {
		return rep, err
	}
	subs, err := s.cfg.Store.ActiveForAccount(ctx, sess.OrganizationID, sess.AccountID)
	if err != nil {
		return rep, err
	}
	var lastErr error
	for i := range subs {
		sub := &subs[i]
		now := s.cfg.Now().UTC()
		if !consented(sub, m.Kind) {
			rep.NoConsent++
			continue
		}
		if m.Kind == KindPromo {
			if until, quiet := s.quiet(sub, now); quiet {
				rep.Deferred++
				if until.After(rep.NotBefore) {
					rep.NotBefore = until
				}
				continue
			}
		}
		// Defense in depth: the row may predate a tighter host list.
		if ValidateEndpoint(sub.Endpoint, s.cfg.Hosts) != nil {
			sub.IsActive = false
			_ = s.cfg.Store.Update(ctx, sub)
			rep.Dropped++
			continue
		}
		res, err := s.cfg.Ledger.Claim(ctx, LedgerEntry{
			OrganizationID: sess.OrganizationID, SubscriptionID: sub.ID, AccountID: sess.AccountID,
			Kind: m.Kind, OrderRef: m.OrderRef, DedupeKey: m.DedupeKey, At: now,
		}, s.caps(m, now))
		if err != nil {
			rep.Failed++
			lastErr = err
			continue
		}
		if res == ClaimDuplicate {
			rep.Deduped++
			continue
		}
		if res == ClaimCapped {
			rep.Capped++
			continue
		}
		out, err := s.cfg.Sender.SendDetailed(ctx, &push.PushSubscription{Endpoint: sub.Endpoint, P256DH: sub.P256DH, Auth: sub.Auth}, payload)
		status := out.Status
		s.noteResult(status, err)
		if out.Reason != "" {
			rep.LastReason = out.Reason
		}
		if s.cfg.Logf != nil && err == nil && status >= 400 {
			s.cfg.Logf("customerpush: push service answered %d: %s", status, out.Reason)
		}
		switch {
		case err != nil:
			_ = s.cfg.Ledger.Release(ctx, sub.ID, m.DedupeKey)
			rep.Failed++
			lastErr = err
		case status == http.StatusNotFound || status == http.StatusGone:
			sub.IsActive = false
			_ = s.cfg.Store.Update(ctx, sub)
			rep.Expired++
		case status == http.StatusUnauthorized || status == http.StatusForbidden:
			if s.serverFault() {
				// Our VAPID setup or clock is the likely culprit, not the device:
				// do not penalise it AND do not lose the notice. Release the claim
				// and report a transient failure so the queue retries later.
				_ = s.cfg.Ledger.Release(ctx, sub.ID, m.DedupeKey)
				rep.Failed++
				lastErr = fmt.Errorf("push services reject our credentials (%d): %s", status, out.Reason)
				continue
			}
			rep.Rejected++
			s.recordRejection(ctx, sub, now)
		case status == http.StatusRequestEntityTooLarge:
			// The message is too big for this service: no retry can fix it.
			rep.Dropped++
		case status >= 400:
			_ = s.cfg.Ledger.Release(ctx, sub.ID, m.DedupeKey)
			rep.Failed++
			lastErr = fmt.Errorf("push service answered %d", status)
		default:
			rep.Sent++
			sub.LastSuccessAt, sub.FailCount, sub.FirstFailureAt = &now, 0, nil
			_ = s.cfg.Store.Update(ctx, sub)
		}
	}
	if rep.Sent == 0 && rep.Failed > 0 {
		return rep, fmt.Errorf("customerpush: no device accepted the push: %w", lastErr)
	}
	return rep, nil
}

// IsPermanent reports whether err can never succeed on retry.
func IsPermanent(err error) bool {
	switch err {
	case ErrInvalidKind, ErrInvalidMessage, ErrInvalidURL, ErrPayloadTooLarge:
		return true
	}
	return false
}

func consented(sub *Subscription, kind string) bool {
	if kind == KindPromo {
		return sub.ConsentMarketingAt != nil
	}
	return sub.ConsentTransactionalAt != nil
}

// caps builds the limits the ledger enforces atomically with the claim.
func (s *Service) caps(m Message, now time.Time) []Cap {
	if m.Kind == KindPromo {
		return []Cap{{Scope: CapSubscription, Since: now.Add(-s.cfg.PromoInterval), Max: 1}}
	}
	return []Cap{
		{Scope: CapSubscription, OrderRef: m.OrderRef, Since: now.Add(-time.Hour), Max: s.cfg.TransactionalPerOrderHour},
		{Scope: CapAccount, Since: now.Add(-24 * time.Hour), Max: s.cfg.TransactionalPerAccountDay},
	}
}

// quiet reports whether now falls in the promo quiet window of the
// subscription's market and, if so, when it ends.
func (s *Service) quiet(sub *Subscription, now time.Time) (time.Time, bool) {
	st, en := s.cfg.QuietStart, s.cfg.QuietEnd
	if st == en {
		return time.Time{}, false
	}
	loc := time.UTC
	if s.cfg.Zone != nil {
		if l := s.cfg.Zone(sub.Market); l != nil {
			loc = l
		}
	}
	local := now.In(loc)
	h := local.Hour()
	in := h >= st && h < en
	if st > en { // wraps midnight, e.g. 22 -> 8
		in = h >= st || h < en
	}
	if !in {
		return time.Time{}, false
	}
	end := time.Date(local.Year(), local.Month(), local.Day(), en, 0, 0, 0, loc)
	if !end.After(local) {
		end = end.AddDate(0, 0, 1)
	}
	return end.UTC(), true
}

// noteResult feeds the server-fault breaker with the answer of one send. The
// breaker state lives in the memory of THIS process: with several replicas each
// one judges by its own sends, which is conservative (a replica only trusts
// what it saw) and needs no shared store.
func (s *Service) noteResult(status int, err error) {
	rejected := err == nil && (status == http.StatusUnauthorized || status == http.StatusForbidden)
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.recent) < s.cfg.BreakerWindow {
		s.recent = append(s.recent, rejected)
		return
	}
	s.recent[s.recentI%len(s.recent)] = rejected
	s.recentI++
}

// serverFault: most recent sends were rejected 401/403, which points at the
// VAPID configuration or clock, not at dead subscriptions.
func (s *Service) serverFault() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.recent) < 5 {
		return false
	}
	n := 0
	for _, r := range s.recent {
		if r {
			n++
		}
	}
	return float64(n)/float64(len(s.recent)) >= s.cfg.BreakerRatio
}

func (s *Service) recordRejection(ctx context.Context, sub *Subscription, now time.Time) {
	sub.FailCount++
	if sub.FirstFailureAt == nil {
		sub.FirstFailureAt = &now
	}
	if sub.FailCount >= s.cfg.AuthFailLimit && now.Sub(*sub.FirstFailureAt) >= s.cfg.AuthFailMinSpan {
		sub.IsActive = false
	}
	_ = s.cfg.Store.Update(ctx, sub)
}

// payload builds the envelope from explicit fields only: no account id, no
// endpoint, no free-form data. Title/body are scrubbed and bounded, and the
// SERIALIZED size (JSON escapes make '<' and '&' six bytes) is measured and
// fitted to maxPlaintext; if it cannot fit the message is permanently invalid.
func (s *Service) payload(m Message) (push.Payload, error) {
	clean := func(v string, n int) string {
		return redact.TruncateRunes(s.engine.Redact(redact.StripControls(v)), n)
	}
	data := map[string]any{"kind": m.Kind}
	if m.OrderRef != "" {
		data["order_ref"] = m.OrderRef
	}
	if l := cleanToken(m.Lang, 16); l != "" {
		data["lang"] = l
	}
	p := push.Payload{
		Title: clean(m.Title, 80),
		Body:  clean(m.Body, 240),
		URL:   m.URL,
		Tag:   m.Tag,
		Data:  data,
	}
	if m.Kind == KindPromo {
		p.TTL, p.Urgency = 12*3600, "low"
	} else {
		p.TTL, p.Urgency = 24*3600, "high"
	}
	size := func() int { b, _ := json.Marshal(p); return len(b) }
	for size() > maxPlaintext && len([]rune(p.Body)) > 0 {
		r := []rune(p.Body)
		p.Body = string(r[:len(r)/2])
	}
	for size() > maxPlaintext && len([]rune(p.Title)) > 8 {
		r := []rune(p.Title)
		p.Title = string(r[:len(r)/2])
	}
	if size() > maxPlaintext {
		return push.Payload{}, ErrPayloadTooLarge
	}
	return p, nil
}

func validRelativeURL(u string) error {
	if u == "" {
		return nil
	}
	if !strings.HasPrefix(u, "/") || strings.HasPrefix(u, "//") || strings.HasPrefix(u, "/\\") ||
		strings.ContainsAny(u, "\r\n\t\\") || len(u) > 512 {
		return ErrInvalidURL
	}
	return nil
}
