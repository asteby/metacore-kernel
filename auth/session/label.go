package session

import "strings"

// LabelFromUserAgent derives a short human label ("Chrome en Windows") for the
// device list from a User-Agent. It is cosmetic only: never used for security
// decisions. Unknown agents yield "".
func LabelFromUserAgent(ua string) string {
	l := strings.ToLower(ua)
	if l == "" {
		return ""
	}
	browser := ""
	for _, b := range []struct{ needle, name string }{
		{"edg/", "Edge"}, {"opr/", "Opera"}, {"firefox/", "Firefox"},
		{"chrome/", "Chrome"}, {"crios/", "Chrome"}, {"safari/", "Safari"},
	} {
		if strings.Contains(l, b.needle) {
			browser = b.name
			break
		}
	}
	osName := ""
	for _, o := range []struct{ needle, name string }{
		{"iphone", "iPhone"}, {"ipad", "iPad"}, {"android", "Android"},
		{"windows", "Windows"}, {"mac os x", "macOS"}, {"cros", "ChromeOS"}, {"linux", "Linux"},
	} {
		if strings.Contains(l, o.needle) {
			osName = o.name
			break
		}
	}
	switch {
	case browser != "" && osName != "":
		return browser + " / " + osName
	case browser != "":
		return browser
	default:
		return osName
	}
}
