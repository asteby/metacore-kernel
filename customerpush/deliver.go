package customerpush

import (
	"context"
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
type Message struct {
	Kind     string // KindTransactional | KindPromo
	OrderRef string // opaque order reference (caps per order); "" for promos
	Tag      string // dedupe key per subscription (required), e.g. "order-123-shipped"
	Title    string
	Body     string
	URL      string // relative path opened on click ("/orders/123")
	Lang     string
	Market   string
}

// Report is the outcome of one Deliver.
type Report struct {
	Sent      int
	Failed    int // transient: the caller may retry
	Expired   int // 404/410: deactivated
	Rejected  int // 401/403
	Deduped   int
	Capped    int
	NoConsent int
	Deferred  int       // promo held by the quiet window
	NotBefore time.Time // earliest time to retry the Deferred ones
}

// Deliver sends m to every active device of the account. It returns an error
// only when something was deliverable and nothing got through, so a durable
// queue retries without re-alerting devices that already got it (the claim of
// a failed send is released; sent ones stay claimed and dedupe).
func (s *Service) Deliver(ctx context.Context, sess Session, m Message) (Report, error) {
	var rep Report
	if !sess.valid() {
		return rep, ErrUnauthenticated
	}
	if s.cfg.Ledger == nil || s.cfg.Sender == nil {
		return rep, fmt.Errorf("customerpush: Ledger and Sender are required to deliver")
	}
	if m.Kind != KindTransactional && m.Kind != KindPromo {
		return rep, ErrInvalidKind
	}
	if m.Tag == "" {
		return rep, fmt.Errorf("customerpush: Message.Tag is required (dedupe key)")
	}
	if err := validRelativeURL(m.URL); err != nil {
		return rep, err
	}
	payload := s.payload(m)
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
		if s.capped(ctx, sub, m, now) {
			rep.Capped++
			continue
		}
		ok, err := s.cfg.Ledger.Claim(ctx, LedgerEntry{
			OrganizationID: sess.OrganizationID, SubscriptionID: sub.ID, AccountID: sess.AccountID,
			Kind: m.Kind, OrderRef: m.OrderRef, Tag: m.Tag, At: now,
		})
		if err != nil {
			rep.Failed++
			lastErr = err
			continue
		}
		if !ok {
			rep.Deduped++
			continue
		}
		status, err := s.cfg.Sender.Send(ctx, &push.PushSubscription{Endpoint: sub.Endpoint, P256DH: sub.P256DH, Auth: sub.Auth}, payload)
		s.noteResult(status, err)
		switch {
		case err != nil:
			_ = s.cfg.Ledger.Release(ctx, sub.ID, m.Tag)
			rep.Failed++
			lastErr = err
		case status == http.StatusNotFound || status == http.StatusGone:
			sub.IsActive = false
			_ = s.cfg.Store.Update(ctx, sub)
			rep.Expired++
		case status == http.StatusUnauthorized || status == http.StatusForbidden:
			rep.Rejected++
			s.recordRejection(ctx, sub, now)
		case status >= 400:
			_ = s.cfg.Ledger.Release(ctx, sub.ID, m.Tag)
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

func consented(sub *Subscription, kind string) bool {
	if kind == KindPromo {
		return sub.ConsentMarketingAt != nil
	}
	return sub.ConsentTransactionalAt != nil
}

func (s *Service) capped(ctx context.Context, sub *Subscription, m Message, now time.Time) bool {
	if m.Kind == KindPromo {
		n, err := s.cfg.Ledger.CountSince(ctx, sub.ID, KindPromo, "", now.Add(-s.cfg.PromoInterval))
		return err != nil || n >= 1
	}
	n, err := s.cfg.Ledger.CountSince(ctx, sub.ID, KindTransactional, m.OrderRef, now.Add(-time.Hour))
	return err != nil || n >= s.cfg.TransactionalPerOrderHour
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

// noteResult feeds the server-fault breaker with the answer of one send.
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
	if s.serverFault() {
		return
	}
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
// endpoint, no free-form data. Title/body are scrubbed and bounded.
func (s *Service) payload(m Message) push.Payload {
	clean := func(v string, n int) string {
		return redact.TruncateRunes(s.engine.Redact(redact.StripControls(v)), n)
	}
	data := map[string]any{"kind": m.Kind}
	if m.OrderRef != "" {
		data["order_ref"] = cleanToken(m.OrderRef, 64)
	}
	if m.Lang != "" {
		data["lang"] = cleanToken(m.Lang, 16)
	}
	return push.Payload{
		Title: clean(m.Title, 80),
		Body:  clean(m.Body, 240),
		URL:   m.URL,
		Tag:   cleanToken(m.Tag, 128),
		Data:  data,
	}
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
