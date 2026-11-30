package session

import (
	"context"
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
	Remember       bool       `json:"remember"`
	CurrentHash    string     `gorm:"size:64;not null" json:"-"`
	PreviousHash   string     `gorm:"size:64" json:"-"`
	RotatedAt      *time.Time `json:"-"`
	Rotations      int        `json:"rotations"`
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
}

// Issued is the result of Issue / Rotate. Token is the NEW refresh token.
type Issued struct {
	Session Session
	Token   string
	// CookieTTL is the Max-Age for a remember-me cookie (the sliding window).
	CookieTTL time.Duration
}

// Service stores and rotates sessions.
type Service struct {
	db  *gorm.DB
	now func() time.Time
}

// New builds a Service over db. Call AutoMigrate once at boot.
func New(db *gorm.DB) *Service { return &Service{db: db, now: time.Now} }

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
	row := Session{
		ID: uuid.New(), UserID: in.UserID, OrganizationID: in.OrganizationID, Remember: in.Remember,
		CurrentHash: hashSecret(secret), UserAgent: clip(in.Meta.UserAgent, 300), IP: clip(in.Meta.IP, 64),
		Label: clip(in.Meta.Label, 120), CreatedAt: now, LastUsedAt: now,
		IdleExpiresAt: now.Add(sliding), AbsoluteAt: now.Add(abs),
	}
	if err := s.db.WithContext(ctx).Create(&row).Error; err != nil {
		return nil, err
	}
	if err := s.enforceDeviceLimit(ctx, in.UserID, row.ID, pol.MaxDevices); err != nil {
		return nil, err
	}
	return &Issued{Session: row, Token: formatToken(row.ID, secret), CookieTTL: sliding}, nil
}

// enforceDeviceLimit revokes the least recently used active sessions beyond max.
func (s *Service) enforceDeviceLimit(ctx context.Context, userID, keep uuid.UUID, max int) error {
	var rows []Session
	now := s.now()
	if err := s.db.WithContext(ctx).
		Where("user_id = ? AND revoked_at IS NULL AND idle_expires_at > ? AND absolute_at > ?", userID, now, now).
		Order("last_used_at DESC").Find(&rows).Error; err != nil {
		return err
	}
	for i, r := range rows {
		if i < max || r.ID == keep {
			continue
		}
		if err := s.revoke(ctx, r.ID, ReasonDeviceLimit); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) revoke(ctx context.Context, id uuid.UUID, reason string) error {
	return s.db.WithContext(ctx).Model(&Session{}).
		Where("id = ? AND revoked_at IS NULL", id).
		Updates(map[string]any{"revoked_at": s.now(), "revoked_reason": reason}).Error
}

// Rotate validates a refresh token and swaps it for a new one, sliding the
// idle expiry (never past the absolute cap). Replaying an already-rotated
// token outside the grace window revokes the session.
func (s *Service) Rotate(ctx context.Context, raw string, meta Meta, pol Policy) (*Issued, error) {
	id, secret, err := parseToken(raw)
	if err != nil {
		return nil, err
	}
	pol = pol.Normalize()
	var row Session
	if err := s.db.WithContext(ctx).First(&row, "id = ?", id).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrInvalid
		}
		return nil, err
	}
	if row.RevokedAt != nil {
		return nil, ErrRevoked
	}
	h := hashSecret(secret)
	now := s.now()
	switch {
	case subtle.ConstantTimeCompare([]byte(h), []byte(row.CurrentHash)) == 1:
	case row.PreviousHash != "" && subtle.ConstantTimeCompare([]byte(h), []byte(row.PreviousHash)) == 1:
		if row.RotatedAt != nil && now.Sub(*row.RotatedAt) <= pol.ReuseGrace {
			return nil, ErrConcurrent
		}
		if err := s.revoke(ctx, id, ReasonReuse); err != nil {
			return nil, err
		}
		return nil, ErrReused
	default:
		return nil, ErrInvalid
	}
	if !row.Active(now) {
		_ = s.revoke(ctx, id, ReasonExpired)
		return nil, ErrExpired
	}
	next, err := newSecret()
	if err != nil {
		return nil, err
	}
	sliding, _ := pol.window(row.Remember)
	idle := now.Add(sliding)
	if idle.After(row.AbsoluteAt) {
		idle = row.AbsoluteAt
	}
	// Compare-and-swap: only one of two concurrent rotations wins.
	res := s.db.WithContext(ctx).Model(&Session{}).
		Where("id = ? AND current_hash = ? AND revoked_at IS NULL", id, row.CurrentHash).
		Updates(map[string]any{
			"current_hash": hashSecret(next), "previous_hash": row.CurrentHash, "rotated_at": now,
			"rotations": row.Rotations + 1, "last_used_at": now, "idle_expires_at": idle,
			"user_agent": clip(firstNonEmpty(meta.UserAgent, row.UserAgent), 300),
			"ip":         clip(firstNonEmpty(meta.IP, row.IP), 64),
		})
	if res.Error != nil {
		return nil, res.Error
	}
	if res.RowsAffected == 0 {
		return nil, ErrConcurrent
	}
	row.CurrentHash, row.PreviousHash, row.RotatedAt = hashSecret(next), row.CurrentHash, &now
	row.Rotations++
	row.LastUsedAt, row.IdleExpiresAt = now, idle
	return &Issued{Session: row, Token: formatToken(id, next), CookieTTL: sliding}, nil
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
	id, _, err := parseToken(raw)
	if err != nil {
		return nil
	}
	return s.revoke(ctx, id, reason)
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

// Peek returns the session a raw refresh token points at WITHOUT verifying the
// secret. It exists so a host can load the owner's policy before Rotate; never
// treat its result as proof of identity.
func (s *Service) Peek(ctx context.Context, raw string) (*Session, error) {
	id, _, err := parseToken(raw)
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
	return &row, nil
}
