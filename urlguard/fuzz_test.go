// SPDX-License-Identifier: MIT

package urlguard_test

import (
	"net/netip"
	"strings"
	"testing"
	"unicode"

	"github.com/abeta-dev/go-libs/urlguard"
)

func FuzzValidate(f *testing.F) {
	seeds := []string{
		"",
		"https://api.example.com/v1/items?a=1",
		"http://example.com",
		"https://127.0.0.1/",
		"https://169.254.169.254/latest/meta-data/",
		"https://[::ffff:127.0.0.1]/",
		"https://[2606:4700:4700::1111]:443/ok",
		"https://0x7f000001/",
		"https://localhost/",
		"https://redis:6379/",
		"https://example.com:+443/",
		"https://example.com /path",
		"https://user:pass@example.com/",
		"https://example.com/\x00bad",
		"javascript:alert(1)",
	}
	for _, s := range seeds {
		f.Add(s)
	}

	f.Fuzz(func(t *testing.T, raw string) {
		u, err := urlguard.Validate(raw)
		if err != nil {
			return
		}
		if u == nil {
			t.Fatalf("Validate(%q) returned nil URL with nil error", raw)
		}
		if u.Scheme != "https" {
			t.Fatalf("Validate(%q) accepted non-https scheme %q", raw, u.Scheme)
		}
		if u.User != nil {
			t.Fatalf("Validate(%q) accepted userinfo", raw)
		}
		host := u.Hostname()
		if host == "" {
			t.Fatalf("Validate(%q) accepted empty host", raw)
		}
		for _, r := range host {
			if unicode.IsControl(r) || unicode.IsSpace(r) {
				t.Fatalf("Validate(%q) accepted control/space rune %U in host %q", raw, r, host)
			}
		}
		if ip, parseErr := netip.ParseAddr(host); parseErr == nil {
			if urlguard.IsBlockedIP(ip) {
				t.Fatalf("Validate(%q) accepted blocked IP %s", raw, ip)
			}
		} else if !strings.Contains(host, ".") {
			t.Fatalf("Validate(%q) accepted single-label host %q by default", raw, host)
		}
	})
}
