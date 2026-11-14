package shortener

import (
	"errors"
	"strings"
	"testing"
)

func TestNewCode(t *testing.T) {
	seen := map[string]bool{}
	for i := 0; i < 10000; i++ {
		c := NewCode()
		if len(c) != CodeLength || strings.Trim(c, alphabet) != "" {
			t.Fatalf("bad code %q", c)
		}
		if seen[c] {
			t.Fatalf("duplicate code %q in 10k draws", c)
		}
		seen[c] = true
	}
}

func TestValidateAlias(t *testing.T) {
	for _, ok := range []string{"spring-sale", "Q3_report", "abc"} {
		if err := ValidateAlias(ok); err != nil {
			t.Errorf("%q: %v", ok, err)
		}
	}
	for _, bad := range []string{"ab", "has space", "emoji😀", strings.Repeat("x", 33), "a/b"} {
		if !errors.Is(ValidateAlias(bad), ErrBadAlias) {
			t.Errorf("%q should be rejected", bad)
		}
	}
	if !errors.Is(ValidateAlias("API"), ErrReserved) {
		t.Error("reserved words are case-insensitive")
	}
}

func TestValidateURL(t *testing.T) {
	cases := map[string]error{
		"https://example.com/a?b=c":                     nil,
		"http://shop.example.in/sale":                   nil,
		"ftp://example.com":                             ErrBadURL,
		"javascript:alert(1)":                           ErrBadURL,
		"/relative/path":                                ErrBadURL,
		"https://sho.rt/abc":                            ErrBlockedHost, // our own domain: redirect loop
		"http://localhost:3000":                         ErrBlockedHost,
		"http://127.0.0.1/admin":                        ErrBlockedHost,
		"http://192.168.1.1":                            ErrBlockedHost,
		"http://[::1]/":                                 ErrBlockedHost,
		"https://" + strings.Repeat("a", 2050) + ".com": ErrBadURL,
	}
	for in, want := range cases {
		_, err := ValidateURL(in, "sho.rt")
		if !errors.Is(err, want) {
			t.Errorf("%q: got %v, want %v", in, err, want)
		}
	}
}
