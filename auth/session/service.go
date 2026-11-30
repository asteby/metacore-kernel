package session

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// Errors. All of them mean "no token": callers answer 401 and clear the cookie.
var (
	ErrInvalid    = errors.New("session: invalid refresh token")
	ErrExpired    = errors.New("session: expired")
	ErrRevoked    = errors.New("session: revoked")
	ErrReused     = errors.New("session: refresh token reuse detected, session revoked")
	ErrConcurrent = errors.New("session: refresh already in flight, retry")
	// ErrNoKey: the Service has no signing key (WithKey); rotation is refused.
	ErrNoKey = errors.New("session: no refresh signing key configured")
)

// Revocation reasons.
const (
	ReasonLogout      = "logout"
	ReasonUser        = "user"
	ReasonAll         = "logout_all"
	ReasonPassword    = "password_changed"
	ReasonReuse       = "reuse_detected"
	ReasonDeviceLimit = "device_limit"
	ReasonExpired     = "expired"
	ReasonAdmin       = "admin"
)

const tokenPrefix = "mrt_"

// Session is one signed-in device. Hashes never leave the package.
type Session struct {
	ID             uuid.UUID  `gorm:"type:uuid;primaryKey" json:"id"`
	UserID         uuid.UUID  `gorm:"type:uuid;not null;index:idx_mc_sessions_user" json:"user_id"`
	OrganizationID uuid.UUID  `gorm:"type:uuid" json:"organization_id"`
	Remember       bool       `gorm:"not null;default:false" json:"remember"`
	CurrentHash    string     `gorm:"size:64;not null" json:"-"`
	PreviousHash   string     `gorm:"size:64" json:"-"`
	// UsedHashes is the bounded history (last 32, comma separated) of secrets
	// already rotated away: replaying any of them outside the grace window
	// revokes the session, so an attacker cannot erase the trail by rotating twice.
	UsedHashes string `gorm:"type:text" json:"-"`
	RotatedAt      *time.Time `json:"-"`
	Rotations      int        `gorm:"not null;default:0" json:"rotations"`
	UserAgent      string     `gorm:"size:300" json:"user_agent"`
	IP             string     `gorm:"size:64" json:"ip"`
	Label          string     `gorm:"size:120" json:"label"`
	CreatedAt      time.Time  `json:"created_at"`
	LastUsedAt     time.Time  `json:"last_used_at"`
	IdleExpiresAt  time.Time  `json:"idle_expires_at"`
	AbsoluteAt     time.Time  `json:"absolute_expires_at"`
	RevokedAt      *time.Time `gorm:"index:idx_mc_sessions_revoked" json:"revoked_at,omitempty"`
	RevokedReason  string     `gorm:"size:40" json:"revoked_reason,omitempty"`
}

// TableName is the session table (additive; created by AutoMigrate).
func (Session) TableName() string { return "metacore_auth_sessions" }

// Active reports whether the session may still refresh at t.
func (s Session) Active(t time.Time) bool {
	return s.RevokedAt == nil && t.Before(s.IdleExpiresAt) && t.Before(s.AbsoluteAt)
}

// Meta describes the client for the device list.
type Meta struct {
	UserAgent string
	IP        string
	Label     string
}

// IssueInput starts a session after a successful credential check.
type IssueInput struct {
	UserID         uuid.UUID
	OrganizationID uuid.UUID
	Remember       bool
	Meta           Meta
	// NotAfter, when set, caps the session's absolute lifetime at an external
	// limit (e.g. the exp of the legacy JWT it was upgraded from). A NotAfter
	// already in the past is refused with ErrExpired.
	NotAfter time.Time
}

// Issued is the result of Issue / Rotate. Token is the NEW refresh token.
type Issued struct {
	Session Session
	Token   string
	// CookieTTL is the Max-Age of the refresh cookie: the sliding window of a
	// remembered session, and min(sliding window, 24 h) for a plain one (the
	// cookie outlives the browser, like the 24 h token it replaces; the server
	// side idle window still decides). Pass it to CookieConfig.Build.
	CookieTTL time.Duration
}

// Service stores and rotates sessions.
type Service struct {
	db  *gorm.DB
	now func() time.Time
	key []byte
}

// MinKeyLen is the minimum length of the refresh signing key.
const MinKeyLen = 32

// New builds a Service over db. Call AutoMigrate once at boot.
func New(db *gorm.DB) *Service { return &Service{db: db, now: time.Now} }

// WithKey sets the server key that derives the deterministic successor secret
// (HMAC-SHA256). It must be at least MinKeyLen bytes, secret and STABLE across
// restarts and replicas (hosts derive it from their JWT secret with a domain
// separator). Without it Rotate refuses (ErrNoKey).
//
// ROTATING THE KEY (or JWT_SECRET) DOES NOT END ANY SESSION: refresh tokens are
// validated against the hashes stored in the database, the key only derives the
// next secret. Only an in-flight retry at that exact moment falls back to a
// random secret. To end sessions use RevokeAllSessions (or the SQL in its doc).
func (s *Service) WithKey(key []byte) *Service {
	s.key = append([]byte(nil), key...)
	return s
}

// AutoMigrate creates the (additive) sessions table.
func (s *Service) AutoMigrate() error { return s.db.AutoMigrate(&Session{}) }

func newSecret() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

func hashSecret(secret string) string {
	h := sha256.Sum256([]byte(secret))
	return hex.EncodeToString(h[:])
}

func formatToken(id uuid.UUID, secret string) string {
	return tokenPrefix + hex.EncodeToString(id[:]) + "." + secret
}

func parseToken(raw string) (uuid.UUID, string, error) {
	raw = strings.TrimSpace(raw)
	if !strings.HasPrefix(raw, tokenPrefix) {
		return uuid.Nil, "", ErrInvalid
	}
	idHex, secret, ok := strings.Cut(raw[len(tokenPrefix):], ".")
	if !ok || len(idHex) != 32 || len(secret) < 40 || len(secret) > 64 {
		return uuid.Nil, "", ErrInvalid
	}
	b, err := hex.DecodeString(idHex)
	if err != nil {
		return uuid.Nil, "", ErrInvalid
	}
	id, err := uuid.FromBytes(b)
	if err != nil {
		return uuid.Nil, "", ErrInvalid
	}
	return id, secret, nil
}

func clip(s string, n int) string {
	if len(s) > n {
		return s[:n]
	}
	return s
}

func firstNonEmpty(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// Issue creates a session and its first refresh token.
func (s *Service) Issue(ctx context.Context, in IssueInput, pol Policy) (*Issued, error) {
	if in.UserID == uuid.Nil {
		return nil, ErrInvalid
	}
	pol = pol.Normalize()
	secret, err := newSecret()
	if err != nil {
		return nil, err
	}
	now := s.now()
	sliding, abs := pol.window(in.Remember)
	absAt := now.Add(abs)
	if !in.NotAfter.IsZero() {
		if !in.NotAfter.After(now) {
			return nil, ErrExpired
		}
		if in.NotAfter.Before(absAt) {
			absAt = in.NotAfter
		}
	}
	idleAt := now.Add(sliding)
	if idleAt.After(absAt) {
		idleAt = absAt
	}
	row := Session{
		ID: uuid.New(), UserID: in.UserID, OrganizationID: in.OrganizationID, Remember: in.Remember,
		CurrentHash: hashSecret(secret), UserAgent: clip(in.Meta.UserAgent, 300), IP: clip(in.Meta.IP, 64),
		Label: clip(in.Meta.Label, 120), CreatedAt: now, LastUsedAt: now,
		IdleExpiresAt: idleAt, AbsoluteAt: absAt,
	}
	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// Serialize concurrent sign-ins of one user so the device cap holds.
		if tx.Dialector.Name() == "postgres" {
			if err := tx.Exec("SELECT pg_advisory_xact_lock(hashtextextended(?, 0))", "mc_sessions:"+in.UserID.String()).Error; err != nil {
				return err
			}
		}
		if err := tx.Create(&row).Error; err != nil {
			return err
		}
		return s.enforceDeviceLimit(ctx, tx, in.UserID, row.ID, pol.MaxDevices)
	})
	if err != nil {
		return nil, err
	}
	return &Issued{Session: row, Token: formatToken(row.ID, secret), CookieTTL: cookieTTL(in.Remember, sliding)}, nil
}

// enforceDeviceLimit revokes the least recently used active sessions beyond max.
func (s *Service) enforceDeviceLimit(ctx context.Context, db *gorm.DB, userID, keep uuid.UUID, max int) error {
	var rows []Session
	now := s.now()
	if err := db.WithContext(ctx).
		Where("user_id = ? AND revoked_at IS NULL AND idle_expires_at > ? AND absolute_at > ?", userID, now, now).
		Order("last_used_at DESC").Find(&rows).Error; err != nil {
		return err
	}
	// The session being issued always survives and takes one slot (its
	// last_used_at may predate rows committed while it waited for the lock);
	// the max-1 most recently used of the others keep the rest.
	kept := 1
	for _, r := range rows {
		if r.ID == keep {
			continue
		}
		if kept < max {
			kept++
			continue
		}
		if err := s.revokeWith(ctx, db, r.ID, ReasonDeviceLimit); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) revoke(ctx context.Context, id uuid.UUID, reason string) error {
	return s.revokeWith(ctx, s.db, id, reason)
}

func (s *Service) revokeWith(ctx context.Context, db *gorm.DB, id uuid.UUID, reason string) error {
	return db.WithContext(ctx).Model(&Session{}).
		Where("id = ? AND revoked_at IS NULL", id).
		Updates(map[string]any{"revoked_at": s.now(), "revoked_reason": reason}).Error
}

// maxUsedHashes bounds the per-session history of secrets that were already
// rotated away. A replay of ANY of them outside the grace window is theft.
const maxUsedHashes = 32

func histContains(hist, h string) bool {
	found := false
	for _, e := range strings.Split(hist, ",") {
		if e != "" && subtle.ConstantTimeCompare([]byte(e), []byte(h)) == 1 {
			found = true // no early exit: constant work per entry
		}
	}
	return found
}

func histAppend(hist, add string) string {
	parts := []string{}
	for _, e := range strings.Split(hist, ",") {
		if e != "" {
			parts = append(parts, e)
		}
	}
	parts = append(parts, add)
	if len(parts) > maxUsedHashes {
		parts = parts[len(parts)-maxUsedHashes:]
	}
	return strings.Join(parts, ",")
}

// successor is the DETERMINISTIC next secret of a presented secret:
// HMAC(key, label || id || presentedSecret). The same token always rotates to the
// same successor, so a retry (lost response, late timeout, two tabs without
// locks) converges every client on ONE valid secret instead of forking the chain.
//
// It is keyed on the RAW secret the client presented, not on its stored hash:
// the database holds hashes, so database + key alone can never compute the next
// secret of any session (that needs a live token).
func (s *Service) successor(id uuid.UUID, presentedSecret string) string {
	m := hmac.New(sha256.New, s.key)
	m.Write([]byte("metacore/session/succ/v2"))
	m.Write(id[:])
	m.Write([]byte(presentedSecret))
	return base64.RawURLEncoding.EncodeToString(m.Sum(nil))
}

// Rotate validates a refresh token and swaps it for its successor, sliding the
// idle expiry (never past the absolute cap).
//
//   - The current secret rotates to a deterministic successor (see successor).
//   - The immediately previous secret inside the grace window (ReuseGrace, from
//     the rotation) is a retry: it gets the SAME successor, nothing forks.
//   - Any already-used secret outside that window, or any older one at all, is a
//     replay of a stolen token: the session is revoked (ErrReused).
//
// The secret is always verified before any state answer (revoked, expired) so
// a guessed id learns nothing.
func (s *Service) Rotate(ctx context.Context, raw string, meta Meta, pol Policy) (*Issued, error) {
	if len(s.key) < MinKeyLen {
		return nil, ErrNoKey
	}
	id, secret, err := parseToken(raw)
	if err != nil {
		return nil, err
	}
	pol = pol.Normalize()
	h := hashSecret(secret)
	for attempt := 0; attempt < 3; attempt++ {
		var row Session
		if err := s.db.WithContext(ctx).First(&row, "id = ?", id).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil, ErrInvalid
			}
			return nil, err
		}
		isCurrent := subtle.ConstantTimeCompare([]byte(h), []byte(row.CurrentHash)) == 1
		isPrevious := row.PreviousHash != "" && subtle.ConstantTimeCompare([]byte(h), []byte(row.PreviousHash)) == 1
		isUsed := histContains(row.UsedHashes, h)
		if !isCurrent && !isPrevious && !isUsed {
			return nil, ErrInvalid
		}
		if row.RevokedAt != nil {
			return nil, ErrRevoked
		}
		now := s.now()
		inGrace := isPrevious && row.RotatedAt != nil && now.Sub(*row.RotatedAt) <= pol.ReuseGrace
		if !isCurrent && !inGrace {
			if err := s.revoke(ctx, id, ReasonReuse); err != nil {
				return nil, err
			}
			return nil, ErrReused
		}
		if !row.Active(now) {
			_ = s.revoke(ctx, id, ReasonExpired)
			return nil, ErrExpired
		}
		sliding, _ := pol.window(row.Remember)
		idle := now.Add(sliding)
		if idle.After(row.AbsoluteAt) {
			idle = row.AbsoluteAt
		}
		succ := s.successor(id, secret)
		succHash := hashSecret(succ)
		upd := map[string]any{
			"last_used_at": now, "idle_expires_at": idle,
			"user_agent": clip(firstNonEmpty(meta.UserAgent, row.UserAgent), 300),
			"ip":         clip(firstNonEmpty(meta.IP, row.IP), 64),
		}
		switch {
		case isCurrent:
			upd["current_hash"], upd["previous_hash"], upd["rotated_at"] = succHash, row.CurrentHash, now
			upd["rotations"], upd["used_hashes"] = row.Rotations+1, histAppend(row.UsedHashes, row.CurrentHash)
		case subtle.ConstantTimeCompare([]byte(succHash), []byte(row.CurrentHash)) == 1:
			// Idempotent retry: the successor IS the current secret; hand it back.
		default:
			// The signing key changed between the rotation and the retry: the
			// successor cannot be reproduced. Issue a random secret (previous and
			// the window stay) rather than strand the client.
			rnd, err := newSecret()
			if err != nil {
				return nil, err
			}
			succ, succHash = rnd, hashSecret(rnd)
			upd["current_hash"], upd["used_hashes"] = succHash, histAppend(row.UsedHashes, row.CurrentHash)
		}
		// Compare-and-swap on the hash we read: of two concurrent rotations
		// exactly one writes; the loser re-reads, finds its token is now the
		// previous one inside the grace window and gets the same successor.
		res := s.db.WithContext(ctx).Model(&Session{}).
			Where("id = ? AND current_hash = ? AND revoked_at IS NULL", id, row.CurrentHash).
			Updates(upd)
		if res.Error != nil {
			return nil, res.Error
		}
		if res.RowsAffected == 0 {
			continue
		}
		row.CurrentHash, row.LastUsedAt, row.IdleExpiresAt = succHash, now, idle
		if isCurrent {
			row.PreviousHash, row.RotatedAt, row.Rotations = h, &now, row.Rotations+1
		}
		return &Issued{Session: row, Token: formatToken(id, succ), CookieTTL: cookieTTL(row.Remember, sliding)}, nil
	}
	return nil, ErrConcurrent
}

// IsActive reports whether a session id (the `sid` claim) is still valid.
// Unknown ids are NOT active (fail-closed).
func (s *Service) IsActive(ctx context.Context, id uuid.UUID) (bool, error) {
	var row Session
	if err := s.db.WithContext(ctx).Select("id", "revoked_at", "idle_expires_at", "absolute_at").
		First(&row, "id = ?", id).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return false, nil
		}
		return false, err
	}
	return row.Active(s.now()), nil
}

// Get returns a session owned by userID.
func (s *Service) Get(ctx context.Context, userID, id uuid.UUID) (*Session, error) {
	var row Session
	if err := s.db.WithContext(ctx).First(&row, "id = ? AND user_id = ?", id, userID).Error; err != nil {
		return nil, ErrInvalid
	}
	return &row, nil
}

// List returns the user's active sessions, most recently used first.
func (s *Service) List(ctx context.Context, userID uuid.UUID) ([]Session, error) {
	now := s.now()
	var rows []Session
	err := s.db.WithContext(ctx).
		Where("user_id = ? AND revoked_at IS NULL AND idle_expires_at > ? AND absolute_at > ?", userID, now, now).
		Order("last_used_at DESC").Find(&rows).Error
	return rows, err
}

// Revoke ends one session of userID (ownership is checked).
func (s *Service) Revoke(ctx context.Context, userID, id uuid.UUID, reason string) error {
	if _, err := s.Get(ctx, userID, id); err != nil {
		return err
	}
	return s.revoke(ctx, id, reason)
}

// RevokeAll ends every active session of userID except `except` (uuid.Nil =
// none excepted). Used for "sign out everywhere" and password changes.
func (s *Service) RevokeAll(ctx context.Context, userID, except uuid.UUID, reason string) (int64, error) {
	q := s.db.WithContext(ctx).Model(&Session{}).Where("user_id = ? AND revoked_at IS NULL", userID)
	if except != uuid.Nil {
		q = q.Where("id <> ?", except)
	}
	res := q.Updates(map[string]any{"revoked_at": s.now(), "revoked_reason": reason})
	return res.RowsAffected, res.Error
}

// RevokeByToken ends the session of a raw refresh token (logout). Unknown or
// malformed tokens are a no-op.
func (s *Service) RevokeByToken(ctx context.Context, raw, reason string) error {
	id, secret, err := parseToken(raw)
	if err != nil {
		return nil
	}
	// Knowing a session id is not enough: the secret (current or previous)
	// must match, in constant time, or an attacker could log users out by id.
	var row Session
	if err := s.db.WithContext(ctx).First(&row, "id = ?", id).Error; err != nil {
		return nil
	}
	h := hashSecret(secret)
	okCur := subtle.ConstantTimeCompare([]byte(h), []byte(row.CurrentHash)) == 1
	okPrev := (row.PreviousHash != "" && subtle.ConstantTimeCompare([]byte(h), []byte(row.PreviousHash)) == 1) || histContains(row.UsedHashes, h)
	if !okCur && !okPrev {
		return nil
	}
	return s.revoke(ctx, id, reason)
}

// RevokeAllSessions ends EVERY active session of every user (incident response,
// rollback). The SQL equivalent, runnable without the application:
//
//	UPDATE metacore_auth_sessions SET revoked_at = now(), revoked_reason = 'admin' WHERE revoked_at IS NULL;
//
// Access tokens already issued stop working within the host's verdict cache TTL.
func (s *Service) RevokeAllSessions(ctx context.Context, reason string) (int64, error) {
	if reason == "" {
		reason = ReasonAdmin
	}
	res := s.db.WithContext(ctx).Model(&Session{}).Where("revoked_at IS NULL").
		Updates(map[string]any{"revoked_at": s.now(), "revoked_reason": reason})
	return res.RowsAffected, res.Error
}

// cookieTTL is the refresh cookie Max-Age: the sliding window for a remembered
// session, capped at 24 h for a plain one.
func cookieTTL(remember bool, sliding time.Duration) time.Duration {
	if remember {
		return sliding
	}
	return minDur(sliding, 24*time.Hour)
}

// Purge deletes sessions that ended before `before`. Returns the row count.
func (s *Service) Purge(ctx context.Context, before time.Time) (int64, error) {
	res := s.db.WithContext(ctx).
		Where("(revoked_at IS NOT NULL AND revoked_at < ?) OR absolute_at < ? OR idle_expires_at < ?", before, before, before).
		Delete(&Session{})
	return res.RowsAffected, res.Error
}

// SetOrganization records the organization a session currently acts in (the
// multi-branch / org switch keeps the SAME session; only the access token's
// org changes). Ownership is checked.
func (s *Service) SetOrganization(ctx context.Context, userID, id, orgID uuid.UUID) error {
	if _, err := s.Get(ctx, userID, id); err != nil {
		return err
	}
	return s.db.WithContext(ctx).Model(&Session{}).Where("id = ? AND revoked_at IS NULL", id).
		Update("organization_id", orgID).Error
}

// Peek returns the session a raw refresh token points at, after verifying the
// token's secret (current, previous or already-used) in constant time. It does
// NOT judge state (revoked, expired, reused): that is Rotate's job. It exists so
// a host can load the owner's policy before Rotate; a wrong secret is ErrInvalid.
func (s *Service) Peek(ctx context.Context, raw string) (*Session, error) {
	id, secret, err := parseToken(raw)
	if err != nil {
		return nil, err
	}
	var row Session
	if err := s.db.WithContext(ctx).First(&row, "id = ?", id).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrInvalid
		}
		return nil, err
	}
	h := hashSecret(secret)
	ok := subtle.ConstantTimeCompare([]byte(h), []byte(row.CurrentHash)) == 1 ||
		(row.PreviousHash != "" && subtle.ConstantTimeCompare([]byte(h), []byte(row.PreviousHash)) == 1) ||
		histContains(row.UsedHashes, h)
	if !ok {
		return nil, ErrInvalid
	}
	return &row, nil
}
