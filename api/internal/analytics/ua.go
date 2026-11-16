// Package analytics turns raw request metadata into privacy-friendly click records.
package analytics

import (
	"crypto/sha256"
	"encoding/hex"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

type Click struct {
	LinkID    int64
	ClickedAt time.Time
	Visitor   string
	Referrer  string
	Device    string
	Browser   string
	Country   string
}

var botMarkers = []string{"bot", "crawler", "spider", "slurp", "facebookexternalhit", "whatsapp", "telegrambot",
	"preview", "curl/", "wget/", "python-requests", "go-http-client", "headless"}

// IsBot catches crawlers and link-preview fetchers (Slack, WhatsApp...). Counting those as
// clicks inflates every link that's shared in a chat.
func IsBot(ua string) bool {
	l := strings.ToLower(ua)
	if l == "" {
		return true
	}
	for _, m := range botMarkers {
		if strings.Contains(l, m) {
			return true
		}
	}
	return false
}

func Device(ua string) string {
	l := strings.ToLower(ua)
	switch {
	case strings.Contains(l, "ipad") || strings.Contains(l, "tablet") || (strings.Contains(l, "android") && !strings.Contains(l, "mobile")):
		return "tablet"
	case strings.Contains(l, "mobi") || strings.Contains(l, "iphone") || strings.Contains(l, "android"):
		return "mobile"
	default:
		return "desktop"
	}
}

func Browser(ua string) string {
	l := strings.ToLower(ua)
	// order matters: Edge and Opera also say "chrome", Chrome also says "safari"
	switch {
	case strings.Contains(l, "edg/"):
		return "edge"
	case strings.Contains(l, "opr/") || strings.Contains(l, "opera"):
		return "opera"
	case strings.Contains(l, "samsungbrowser"):
		return "samsung"
	case strings.Contains(l, "firefox") || strings.Contains(l, "fxios"):
		return "firefox"
	case strings.Contains(l, "chrome") || strings.Contains(l, "crios"):
		return "chrome"
	case strings.Contains(l, "safari"):
		return "safari"
	default:
		return "other"
	}
}

// ReferrerHost keeps only the host: full referrer URLs can carry tokens and personal data.
func ReferrerHost(ref string) string {
	if ref == "" {
		return ""
	}
	u, err := url.Parse(ref)
	if err != nil {
		return ""
	}
	return strings.TrimPrefix(strings.ToLower(u.Hostname()), "www.")
}

// VisitorHash identifies a unique visitor for a single day without storing their IP: the salt
// is secret and the day is part of the input, so hashes can't be linked across days.
func VisitorHash(salt, ip, ua string, t time.Time) string {
	h := sha256.Sum256([]byte(salt + "|" + t.UTC().Format("2006-01-02") + "|" + ip + "|" + ua))
	return hex.EncodeToString(h[:12])
}

// ClientIP trusts X-Forwarded-For only when the service sits behind a proxy we control.
func ClientIP(r *http.Request, trustProxy bool) string {
	if trustProxy {
		if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
			return strings.TrimSpace(strings.Split(xff, ",")[0])
		}
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

// Country comes from the CDN / load balancer (e.g. CF-IPCountry) - no GeoIP database bundled.
func Country(r *http.Request) string {
	for _, h := range []string{"CF-IPCountry", "X-Country-Code"} {
		if v := strings.ToUpper(strings.TrimSpace(r.Header.Get(h))); len(v) == 2 && v != "XX" {
			return v
		}
	}
	return ""
}
