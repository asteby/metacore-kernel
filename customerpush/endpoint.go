package customerpush

import (
	"encoding/base64"
	"net"
	"net/url"
	"strings"

	"github.com/asteby/metacore-kernel/netguard"
)

// DefaultPushHosts are the push services browsers use: FCM (Chrome, Edge on
// Android, Opera, Samsung), Mozilla autopush (Firefox), Apple web push (Safari
// and iOS PWAs) and WNS (Edge on Windows).
var DefaultPushHosts = []string{
	"fcm.googleapis.com",
	"*.push.services.mozilla.com",
	"updates.push.services.mozilla.com",
	"*.push.apple.com",
	"*.notify.windows.com",
}

const maxEndpointLen = 2048

// ValidateEndpoint accepts only an https URL of a known push service: no
// credentials, no fragment, port 443 (or none), no IP literal, no internal
// name. hosts nil = DefaultPushHosts. It is the SSRF gate of Subscribe; the
// host must still send through a netguard client (DNS rebinding).
func ValidateEndpoint(raw string, hosts []string) error {
	if raw == "" || len(raw) > maxEndpointLen {
		return ErrInvalidEndpoint
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.User != nil || u.Fragment != "" || u.Opaque != "" {
		return ErrInvalidEndpoint
	}
	if p := u.Port(); p != "" && p != "443" {
		return ErrInvalidEndpoint
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	if host == "" || net.ParseIP(host) != nil || netguard.HasForbiddenSuffix(host) {
		return ErrInvalidEndpoint
	}
	if hosts == nil {
		hosts = DefaultPushHosts
	}
	if !netguard.HostAllowed(hosts, host) {
		return ErrInvalidEndpoint
	}
	if len(u.Path) < 2 { // a push endpoint always carries a token path
		return ErrInvalidEndpoint
	}
	return nil
}

// ValidateKeys checks the browser keys: p256dh is an uncompressed P-256 point
// (65 bytes, 0x04) and auth is 16 bytes, both base64url (padding tolerated).
func ValidateKeys(p256dh, auth string) error {
	k, err := decodeB64(p256dh)
	if err != nil || len(k) != 65 || k[0] != 0x04 {
		return ErrInvalidKeys
	}
	a, err := decodeB64(auth)
	if err != nil || len(a) != 16 {
		return ErrInvalidKeys
	}
	return nil
}

func decodeB64(s string) ([]byte, error) {
	return base64.RawURLEncoding.DecodeString(strings.TrimRight(s, "="))
}
