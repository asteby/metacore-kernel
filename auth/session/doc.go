// Package session is the kernel primitive for persistent, revocable sign-in
// sessions: a short-lived access JWT paired with a rotating, opaque refresh
// token that lives in an HttpOnly cookie.
//
// Model. One row per session (device). The refresh token is "mrt_<id>.<secret>";
// only the SHA-256 of the secret is stored. Every refresh rotates the secret
// and slides the idle expiry, never past the absolute cap. Presenting a token
// that was already rotated (outside a short grace window that absorbs
// multi-tab and retry races) is treated as theft: the whole session is revoked.
//
// Remember-me. A session is either "remember" (long sliding window, absolute
// cap) or not (short idle window). The lifetimes come from a Policy that the
// host loads per organization; Policy.Normalize clamps every value so a bad
// setting can never create an unbounded session.
//
// The package is opt-in: a host that never constructs a Service keeps the
// stateless 24h JWT behaviour unchanged. Fail-closed: every error path
// returns an error and never a token.
package session
