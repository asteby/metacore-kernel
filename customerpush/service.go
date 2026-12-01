package customerpush

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/asteby/metacore-kernel/push"
	"github.com/asteby/metacore-kernel/redact"
)

// Config wires the Service. Store is required; Ledger and Sender are required
// only by Deliver. Zero values of the numeric knobs take the defaults below.
type Config struct {
	Store  Store
	Ledger Ledger
	Sender Sender

	// Hosts overrides DefaultPushHosts (nil = defaults).
	Hosts []string

	// SubscribeLimiter / UnsubscribeLimiter bound the write endpoints per
	// account and per RateKey. nil = 20 per hour each.
	SubscribeLimiter   Limiter
	UnsubscribeLimiter Limiter

	// MaxPerAccount caps the ACTIVE subscriptions of one account (default 10);
	// the oldest ones are deactivated when a new one exceeds it.
	MaxPerAccount int
	// TransactionalPerOrderHour caps transactional pushes per subscription per
	// order per rolling hour (default 6).
	TransactionalPerOrderHour int
	// TransactionalPerAccountDay caps the DISTINCT transactional notices per
	// account per rolling 24 h across all its devices (default 20); it stops the
	// per-order cap from being dodged by changing the order ref or the key.
	TransactionalPerAccountDay int
	// PromoInterval is the minimum gap between promos per subscription
	// (default 72h). Phase 2.
	PromoInterval time.Duration
	// QuietStart/QuietEnd (local hour 0-23) hold promos back; both 0 = off.
	// Zone maps a subscription market to its time zone (nil = UTC). Phase 2.
	QuietStart, QuietEnd int
	Zone                 func(market string) *time.Location

	// InactiveRetention (default 30 d) and NoSuccessRetention (default 90 d) drive
	// PurgeStale: dead devices and devices that never confirm a delivery do not
	// keep their endpoint and keys forever.
	InactiveRetention  time.Duration
	NoSuccessRetention time.Duration

	// Logf, when set, receives one bounded line per push-service rejection
	// (status + scrubbed reason; never the endpoint, keys or account).
	Logf func(format string, args ...any)

	// AuthFailLimit consecutive 401/403 answers AND AuthFailMinSpan since the
	// first one deactivate a subscription (defaults 3 and 24h). BreakerRatio of
	// the last BreakerWindow sends being 401/403 means the SERVER is
	// misconfigured (VAPID keys, clock): nothing is counted (default 0.8 over 20,
	// min 5 samples).
	AuthFailLimit   int
	AuthFailMinSpan time.Duration
	BreakerRatio    float64
	BreakerWindow   int

	Now func() time.Time
}

// Service is the customer push API.
type Service struct {
	cfg     Config
	engine  *redact.Engine
	mu      sync.Mutex
	recent  []bool // ring of "was 401/403"
	recentI int
}

// New returns a Service. It panics without a Store (programming error).
func New(cfg Config) *Service {
	if cfg.Store == nil {
		panic("customerpush: Config.Store is required")
	}
	if cfg.SubscribeLimiter == nil {
		cfg.SubscribeLimiter = NewWindowLimiter(20, time.Hour)
	}
	if cfg.UnsubscribeLimiter == nil {
		cfg.UnsubscribeLimiter = NewWindowLimiter(20, time.Hour)
	}
	if cfg.MaxPerAccount <= 0 {
		cfg.MaxPerAccount = 10
	}
	if cfg.TransactionalPerOrderHour <= 0 {
		cfg.TransactionalPerOrderHour = 6
	}
	if cfg.TransactionalPerAccountDay <= 0 {
		cfg.TransactionalPerAccountDay = 20
	}
	if cfg.InactiveRetention <= 0 {
		cfg.InactiveRetention = 30 * 24 * time.Hour
	}
	if cfg.NoSuccessRetention <= 0 {
		cfg.NoSuccessRetention = 90 * 24 * time.Hour
	}
	if cfg.PromoInterval <= 0 {
		cfg.PromoInterval = 72 * time.Hour
	}
	if cfg.AuthFailLimit <= 0 {
		cfg.AuthFailLimit = 3
	}
	if cfg.AuthFailMinSpan <= 0 {
		cfg.AuthFailMinSpan = 24 * time.Hour
	}
	if cfg.BreakerRatio <= 0 {
		cfg.BreakerRatio = 0.8
	}
	if cfg.BreakerWindow <= 0 {
		cfg.BreakerWindow = 20
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	return &Service{
		cfg:    cfg,
		engine: redact.New(redact.Only(redact.RuleEmail, redact.RulePhone, redact.RuleCard)),
	}
}

func (s *Service) allow(l Limiter, sess Session, rateKey string) bool {
	if !l.Allow("acct:" + sess.OrganizationID + ":" + sess.AccountID) {
		return false
	}
	return rateKey == "" || l.Allow("ip:"+rateKey)
}

// Subscribe registers (or refreshes) a device of the session's account.
// An endpoint registered to another owner is NEVER taken over: ErrEndpointOwned.
func (s *Service) Subscribe(ctx context.Context, sess Session, in Input) (*Subscription, error) {
	if !sess.valid() {
		return nil, ErrUnauthenticated
	}
	if !s.allow(s.cfg.SubscribeLimiter, sess, in.RateKey) {
		return nil, ErrRateLimited
	}
	if err := ValidateEndpoint(in.Endpoint, s.cfg.Hosts); err != nil {
		return nil, err
	}
	if err := ValidateKeys(in.P256DH, in.Auth); err != nil {
		return nil, err
	}
	if !in.ConsentTransactional {
		return nil, ErrConsentRequired
	}
	now := s.cfg.Now().UTC()

	existing, err := s.cfg.Store.FindByEndpoint(ctx, in.Endpoint)
	if err != nil && !errors.Is(err, ErrNotFound) {
		return nil, err
	}
	if existing == nil {
		sub := &Subscription{
			ID: newID(), OrganizationID: sess.OrganizationID, CustomerAccountID: sess.AccountID,
			Endpoint: in.Endpoint, CreatedAt: now, IsActive: true,
		}
		applyInput(sub, in, now)
		switch err := s.cfg.Store.Insert(ctx, sub); {
		case err == nil:
			s.prune(ctx, sess, sub.ID)
			return sub, nil
		case errors.Is(err, ErrDuplicate):
			// Lost a race: re-read and fall through to the owner check.
			if existing, err = s.cfg.Store.FindByEndpoint(ctx, in.Endpoint); err != nil {
				return nil, err
			}
		default:
			return nil, err
		}
	}
	if existing.OrganizationID != sess.OrganizationID || existing.CustomerAccountID != sess.AccountID {
		// Another owner. The endpoint URL alone is a capability anyone who saw it
		// holds; the p256dh and auth secrets are known only to the browser. Only
		// a caller that presents BOTH (same device, e.g. a shared browser whose
		// previous session expired without an unsubscribe) takes the row over.
		if !sameKeys(existing, in) {
			return nil, ErrEndpointOwned
		}
		fromOrg := existing.OrganizationID
		existing.OrganizationID, existing.CustomerAccountID = sess.OrganizationID, sess.AccountID
		existing.ConsentTransactionalAt, existing.ConsentMarketingAt = nil, nil // consent is personal: never inherited
		existing.LastSuccessAt = nil
		applyInput(existing, in, now)
		existing.IsActive = true
		existing.FailCount, existing.FirstFailureAt = 0, nil
		if err := s.cfg.Store.Rebind(ctx, existing, fromOrg); err != nil {
			return nil, err
		}
		s.prune(ctx, sess, existing.ID)
		return existing, nil
	}
	applyInput(existing, in, now)
	existing.IsActive = true
	existing.FailCount, existing.FirstFailureAt = 0, nil
	if err := s.cfg.Store.Update(ctx, existing); err != nil {
		return nil, err
	}
	s.prune(ctx, sess, existing.ID)
	return existing, nil
}

func sameKeys(sub *Subscription, in Input) bool {
	a := subtle.ConstantTimeCompare([]byte(sub.P256DH), []byte(in.P256DH))
	b := subtle.ConstantTimeCompare([]byte(sub.Auth), []byte(in.Auth))
	return a&b == 1
}

// PurgeAccount deletes every device of an account (account deleted).
func (s *Service) PurgeAccount(ctx context.Context, org, account string) (int64, error) {
	if org == "" || account == "" {
		return 0, ErrUnauthenticated
	}
	return s.cfg.Store.DeleteByAccount(ctx, org, account)
}

// PurgeStale applies the retention (InactiveRetention / NoSuccessRetention).
func (s *Service) PurgeStale(ctx context.Context) (int64, error) {
	now := s.cfg.Now().UTC()
	return s.cfg.Store.DeleteStale(ctx, now.Add(-s.cfg.InactiveRetention), now.Add(-s.cfg.NoSuccessRetention))
}

// applyInput copies the device data and merges consent: transactional is set
// once; marketing is granted when asked and WITHDRAWN when no longer asked.
func applyInput(sub *Subscription, in Input, now time.Time) {
	sub.P256DH, sub.Auth = in.P256DH, in.Auth
	sub.Locale = cleanToken(in.Locale, 16)
	sub.Market = strings.ToLower(cleanToken(in.Market, 32))
	sub.BranchID = cleanToken(in.BranchID, 64)
	sub.UAClass = uaClass(in.UAClass)
	sub.ConsentVersion = cleanToken(in.ConsentVersion, 32)
	if sub.ConsentTransactionalAt == nil {
		sub.ConsentTransactionalAt = &now
	}
	switch {
	case in.ConsentMarketing && sub.ConsentMarketingAt == nil:
		sub.ConsentMarketingAt = &now
	case !in.ConsentMarketing:
		sub.ConsentMarketingAt = nil
	}
}

// prune deactivates the oldest active devices beyond MaxPerAccount, never keep.
func (s *Service) prune(ctx context.Context, sess Session, keep string) {
	subs, err := s.cfg.Store.ActiveForAccount(ctx, sess.OrganizationID, sess.AccountID)
	if err != nil || len(subs) <= s.cfg.MaxPerAccount {
		return
	}
	over := len(subs) - s.cfg.MaxPerAccount
	for i := range subs {
		if over == 0 {
			break
		}
		if subs[i].ID == keep {
			continue
		}
		subs[i].IsActive = false
		if s.cfg.Store.Update(ctx, &subs[i]) == nil {
			over--
		}
	}
}

// Unsubscribe deletes the subscription of endpoint if, and only if, it belongs
// to the session's account. Anything else (absent, another account, another
// organization) is the same ErrNotFound and leaves the row untouched.
func (s *Service) Unsubscribe(ctx context.Context, sess Session, endpoint, rateKey string) error {
	if !sess.valid() {
		return ErrUnauthenticated
	}
	if !s.allow(s.cfg.UnsubscribeLimiter, sess, rateKey) {
		return ErrRateLimited
	}
	sub, err := s.cfg.Store.FindByEndpoint(ctx, endpoint)
	if err != nil {
		return ErrNotFound
	}
	if sub.OrganizationID != sess.OrganizationID || sub.CustomerAccountID != sess.AccountID {
		return ErrNotFound
	}
	ok, err := s.cfg.Store.Delete(ctx, sess.OrganizationID, sub.ID, sess.AccountID)
	if err != nil {
		return err
	}
	if !ok {
		return ErrNotFound
	}
	return nil
}

func newID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:])
}

// cleanToken keeps [A-Za-z0-9_-] (and '.') up to n bytes: locale/market/branch
// codes, never free text.
func cleanToken(s string, n int) string {
	s = strings.TrimSpace(s)
	var b strings.Builder
	for _, r := range s {
		if b.Len() >= n {
			break
		}
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_' || r == '.' {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func uaClass(s string) string {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "ios", "android", "desktop":
		return strings.ToLower(strings.TrimSpace(s))
	}
	return "other"
}

// push re-export so hosts can build a Sender without importing push twice.
var _ Sender = (*push.Service)(nil)
