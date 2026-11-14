// Package shortener generates short codes and validates user input.
package shortener

import (
	"crypto/rand"
	"errors"
	"math/big"
	"net"
	"net/url"
	"regexp"
	"strings"
)

const alphabet = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz"

// CodeLength 7 gives 62^7 ≈ 3.5e12 codes: at a million links the chance a random code is
// taken is ~3e-7, and the store retries on the rare collision anyway.
const CodeLength = 7

var (
	ErrBadURL      = errors.New("url must be an absolute http(s) URL")
	ErrBlockedHost = errors.New("that host can't be shortened")
	ErrBadAlias    = errors.New("alias must be 3-32 characters: letters, digits, - or _")
	ErrReserved    = errors.New("that alias is reserved")
)

var aliasRe = regexp.MustCompile(`^[A-Za-z0-9_-]{3,32}$`)

// paths the service itself uses; an alias with these names would shadow them
var reserved = map[string]bool{"api": true, "healthz": true, "assets": true, "dashboard": true, "login": true, "admin": true, "static": true}

// NewCode returns a cryptographically random base62 code, so codes can't be enumerated.
func NewCode() string {
	b := make([]byte, CodeLength)
	max := big.NewInt(int64(len(alphabet)))
	for i := range b {
		n, err := rand.Int(rand.Reader, max)
		if err != nil {
			panic(err) // crypto/rand failing means the OS is broken
		}
		b[i] = alphabet[n.Int64()]
	}
	return string(b)
}

func ValidateAlias(a string) error {
	if !aliasRe.MatchString(a) {
		return ErrBadAlias
	}
	if reserved[strings.ToLower(a)] {
		return ErrReserved
	}
	return nil
}

// ValidateURL accepts only absolute http(s) URLs and refuses our own host (redirect loops) and
// obvious internal targets, so the service can't be used to bounce people onto intranet addresses.
func ValidateURL(raw, ownHost string) (string, error) {
	raw = strings.TrimSpace(raw)
	if len(raw) > 2048 {
		return "", ErrBadURL
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return "", ErrBadURL
	}
	host := strings.ToLower(u.Hostname())
	if host == strings.ToLower(ownHost) || host == "localhost" || strings.HasSuffix(host, ".local") {
		return "", ErrBlockedHost
	}
	if ip := net.ParseIP(host); ip != nil && (ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsUnspecified()) {
		return "", ErrBlockedHost
	}
	return u.String(), nil
}
