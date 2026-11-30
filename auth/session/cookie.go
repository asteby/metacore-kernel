package session

import (
	"net/http"
	"time"
)

// DefaultCookieName is the refresh cookie name.
const DefaultCookieName = "mc_rt"

// CookieConfig builds the refresh cookie. It lives on a narrow Path so it is
// only sent to the auth endpoints, never with ordinary API calls.
type CookieConfig struct {
	Name     string
	Path     string
	Domain   string
	SameSite http.SameSite
	// Secure must be true on HTTPS (see SecureFor).
	Secure bool
}

func (c CookieConfig) norm() CookieConfig {
	if c.Name == "" {
		c.Name = DefaultCookieName
	}
	if c.Path == "" {
		c.Path = "/api/auth"
	}
	if c.SameSite == 0 {
		c.SameSite = http.SameSiteStrictMode
	}
	return c
}

// Build returns the Set-Cookie for a refresh token. ttl (Issued.CookieTTL) is
// its Max-Age: the cookie is PERSISTENT so closing the browser or the installed
// app does not end the session (a plain session is capped at 24 h, like the
// token it replaces). ttl <= 0 builds a browser-session cookie. The server-side
// idle and absolute windows apply either way.
func (c CookieConfig) Build(token string, ttl time.Duration) *http.Cookie {
	c = c.norm()
	ck := &http.Cookie{
		Name: c.Name, Value: token, Path: c.Path, Domain: c.Domain,
		HttpOnly: true, Secure: c.Secure, SameSite: c.SameSite,
	}
	if ttl > 0 {
		ck.MaxAge = int(ttl / time.Second)
		ck.Expires = time.Now().Add(ttl)
	}
	return ck
}

// Clear returns a cookie that deletes the refresh cookie.
func (c CookieConfig) Clear() *http.Cookie {
	c = c.norm()
	return &http.Cookie{
		Name: c.Name, Value: "", Path: c.Path, Domain: c.Domain, MaxAge: -1,
		Expires: time.Unix(0, 0), HttpOnly: true, Secure: c.Secure, SameSite: c.SameSite,
	}
}

// SecureFor reports whether the cookie must be Secure for a request: TLS or a
// trusted proxy saying https. production forces true.
func SecureFor(tls bool, forwardedProto string, production bool) bool {
	return production || tls || forwardedProto == "https"
}
