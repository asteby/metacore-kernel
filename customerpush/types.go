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
	// ErrInvalidMessage and ErrPayloadTooLarge are PERMANENT: retrying the same
	// message can never succeed, so a queue must not retry them.
	ErrInvalidMessage  = errors.New("customerpush: invalid message (dedupe key, tag or order ref)")
	ErrPayloadTooLarge = errors.New("customerpush: payload does not fit a push message")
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
	// Rebind moves the row to a new owner (organization, account) and rewrites
	// its device data and consent. It is only called after the browser proved
	// possession of the subscription keys. fromOrg is the previous organization.
	Rebind(ctx context.Context, s *Subscription, fromOrg string) error
	// Delete removes by (organization, id, account): a row of another account
	// is untouched. Returns whether a row was deleted.
	Delete(ctx context.Context, org, id, account string) (bool, error)
	// DeleteByAccount removes every subscription of an account (account
	// deleted: right to erasure). Its ledger rows go with them.
	DeleteByAccount(ctx context.Context, org, account string) (int64, error)
	// DeleteStale removes subscriptions that are inactive and whose last sign of
	// life (last_success_at, else created_at) is before inactiveBefore, and any
	// subscription whose last sign of life is before noSuccessBefore.
	DeleteStale(ctx context.Context, inactiveBefore, noSuccessBefore time.Time) (int64, error)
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
	// DedupeKey identifies the FACT being notified ("push:transactional:order-1-shipped"):
	// one claim per (subscription, DedupeKey). It is never shown to the browser.
	DedupeKey string
	At        time.Time
}

// CapScope is what a Cap counts over.
type CapScope string

const (
	// CapSubscription counts the claims of the entry's subscription.
	CapSubscription CapScope = "subscription"
	// CapAccount counts the DISTINCT dedupe keys of the entry's account across
	// all its devices, excluding the entry's own key (so the sibling devices
	// of one notice do not block each other).
	CapAccount CapScope = "account"
)

// Cap limits how many claims of the entry's Kind exist since Since.
type Cap struct {
	Scope    CapScope
	OrderRef string // narrows the count when non-empty
	Since    time.Time
	Max      int
}

// ClaimResult is the outcome of Ledger.Claim.
type ClaimResult int

const (
	ClaimOK ClaimResult = iota
	ClaimDuplicate
	ClaimCapped
)

// Ledger records deliveries. Claim must be ATOMIC: the duplicate check, the
// counting of every Cap and the insert happen as one step (a concurrent burst
// must not slip past a cap or a dedupe).
type Ledger interface {
	// Claim records e unless (subscription, DedupeKey) already exists
	// (ClaimDuplicate) or a cap is already reached (ClaimCapped).
	Claim(ctx context.Context, e LedgerEntry, caps []Cap) (ClaimResult, error)
	// Release forgets a claim (the send failed transiently, a retry must resend).
	Release(ctx context.Context, subscriptionID, dedupeKey string) error
}

// Sender is the transport. *push.Service satisfies it (SendDetailed).
type Sender interface {
	SendDetailed(ctx context.Context, sub *push.PushSubscription, p push.Payload) (push.Result, error)
}
