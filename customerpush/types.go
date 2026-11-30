package customerpush

import (
	"context"
	"errors"
	"time"

	"github.com/asteby/metacore-kernel/push"
)

// Kinds of notification.
const (
	KindTransactional = "transactional"
	KindPromo         = "promo"
)

// Errors. The host maps them to HTTP (see the Ops handler).
var (
	ErrUnauthenticated = errors.New("customerpush: a valid customer session is required")
	ErrInvalidEndpoint = errors.New("customerpush: endpoint is not an https URL of a known push service")
	ErrInvalidKeys     = errors.New("customerpush: invalid p256dh/auth keys")
	ErrConsentRequired = errors.New("customerpush: transactional consent is required to subscribe")
	ErrEndpointOwned   = errors.New("customerpush: endpoint is registered to another owner")
	ErrNotFound        = errors.New("customerpush: subscription not found")
	ErrRateLimited     = errors.New("customerpush: too many requests")
	ErrDuplicate       = errors.New("customerpush: duplicate endpoint") // Store.Insert on a unique violation
	ErrInvalidKind     = errors.New("customerpush: unknown notification kind")
	ErrInvalidURL      = errors.New("customerpush: url must be a relative path")
)

// Session is the already-authenticated shopper. The host builds it from a
// validated X-Customer-Token; both fields are mandatory.
type Session struct {
	OrganizationID string
	AccountID      string
}

func (s Session) valid() bool { return s.OrganizationID != "" && s.AccountID != "" }

// Subscription is one browser/device of a shopper. It carries no PII: no IP,
// no User-Agent, no name or e-mail (the account is an opaque id).
type Subscription struct {
	ID                     string
	OrganizationID         string
	CustomerAccountID      string // "" when the account was deleted (row is then inert)
	Endpoint               string
	P256DH                 string
	Auth                   string
	Market                 string
	Locale                 string
	BranchID               string
	UAClass                string // ios | android | desktop | other
	ConsentTransactionalAt *time.Time
	ConsentMarketingAt     *time.Time
	ConsentVersion         string
	IsActive               bool
	LastSuccessAt          *time.Time
	FailCount              int // consecutive 401/403 rejections
	FirstFailureAt         *time.Time
	CreatedAt              time.Time
}

// Input is what the browser sends plus what the host derived.
type Input struct {
	Endpoint string
	P256DH   string
	Auth     string
	Locale   string
	Market   string
	BranchID string
	UAClass  string

	ConsentTransactional bool
	ConsentMarketing     bool
	ConsentVersion       string

	// RateKey is an opaque, already-hashed per-client key (e.g. a salted hash
	// of the IP) used ONLY for the in-memory limiter; it is never stored.
	RateKey string
}

// Store persists subscriptions. Implementations must enforce a UNIQUE endpoint
// (Insert returns ErrDuplicate) and scope Update/Delete by organization.
type Store interface {
	// FindByEndpoint looks across ALL organizations (the endpoint is unique);
	// ErrNotFound when absent.
	FindByEndpoint(ctx context.Context, endpoint string) (*Subscription, error)
	Insert(ctx context.Context, s *Subscription) error
	// Update writes s by (organization, id).
	Update(ctx context.Context, s *Subscription) error
	// Delete removes by (organization, id, account): a row of another account
	// is untouched. Returns whether a row was deleted.
	Delete(ctx context.Context, org, id, account string) (bool, error)
	// ActiveForAccount lists the active subscriptions of one account, oldest first.
	ActiveForAccount(ctx context.Context, org, account string) ([]Subscription, error)
}

// LedgerEntry is one delivered (claimed) notification.
type LedgerEntry struct {
	OrganizationID string
	SubscriptionID string
	AccountID      string
	Kind           string
	OrderRef       string
	Tag            string
	At             time.Time
}

// Ledger records deliveries: dedupe by (subscription, tag) and the counters of
// the caps. Claim must be atomic (unique (subscription, tag)).
type Ledger interface {
	// Claim records the entry; false (nil error) when (subscription, tag) exists.
	Claim(ctx context.Context, e LedgerEntry) (bool, error)
	// Release forgets a claim (the send failed transiently, a retry must resend).
	Release(ctx context.Context, subscriptionID, tag string) error
	// CountSince counts claims of a subscription of that kind since t; orderRef
	// narrows it when non-empty.
	CountSince(ctx context.Context, subscriptionID, kind, orderRef string, since time.Time) (int, error)
}

// Sender is the transport. *push.Service satisfies it.
type Sender interface {
	Send(ctx context.Context, sub *push.PushSubscription, p push.Payload) (int, error)
}
