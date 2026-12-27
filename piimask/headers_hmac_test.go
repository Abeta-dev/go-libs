// SPDX-License-Identifier: MIT

package piimask_test

import (
	"encoding/base64"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/abeta-dev/go-libs/piimask"
)

func TestScrubMap_HTTPHeaderAndURLValues(t *testing.T) {
	t.Parallel()

	h := http.Header{}
	h.Set("Authorization", "Bearer abcdefghijklmnopqrstuvwxyz")
	h.Set("Cookie", "session=abc123")
	h.Set("Set-Cookie", "sid=xyz; HttpOnly")
	h.Set("X-Api-Key", "live_key_value")
	h.Set("X-Request-Id", "req-1")
	h.Set("X-Note", "your otp is 482913")

	out := piimask.ScrubMap(map[string]any{
		"headers": h,
		"query":   url.Values{"session_id": {"s-1"}, "page": {"2"}},
		"nil":     http.Header(nil),
	})

	got, ok := out["headers"].(map[string][]string)
	if !ok {
		t.Fatalf("headers not scrubbed into a map: %T", out["headers"])
	}
	for _, k := range []string{"Authorization", "Cookie", "Set-Cookie", "X-Api-Key"} {
		if v := got[k]; len(v) != 1 || v[0] != "[REDACTED]" {
			t.Fatalf("%s = %v, want [REDACTED]", k, v)
		}
	}
	if got["X-Request-Id"][0] != "req-1" {
		t.Fatalf("non-sensitive header changed: %v", got["X-Request-Id"])
	}
	if strings.Contains(got["X-Note"][0], "482913") {
		t.Fatalf("OTP in header value not scrubbed: %v", got["X-Note"])
	}
	if h.Get("Authorization") == "[REDACTED]" {
		t.Fatal("input header must not be mutated")
	}

	q := out["query"].(map[string][]string)
	if q["session_id"][0] != "[REDACTED]" || q["page"][0] != "2" {
		t.Fatalf("url.Values scrub = %v", q)
	}
	if out["nil"] != nil {
		t.Fatalf("nil header = %#v, want nil", out["nil"])
	}

	// Other map types pass through untouched.
	other := map[string]int{"a": 1}
	if res := piimask.ScrubMap(map[string]any{"m": other})["m"].(map[string]int); res["a"] != 1 {
		t.Fatal("unrelated map changed")
	}
}

func TestScrubOTPsAndSecrets_BasicAuth(t *testing.T) {
	t.Parallel()

	for _, credPair := range []string{"alice:s3cret!", "a:123", ":api_secret"} {
		cred := base64.StdEncoding.EncodeToString([]byte(credPair))
		in := "Authorization: Basic " + cred + " sent"
		out, n := piimask.ScrubOTPsAndSecrets(in)
		if n != 1 || strings.Contains(out, cred) || !strings.Contains(out, "Basic [REDACTED_TOKEN]") {
			t.Fatalf("Basic credential %q not redacted: %q (n=%d)", credPair, out, n)
		}
	}

	ctrlCred := base64.StdEncoding.EncodeToString([]byte("user:\x00pass"))
	for _, keep := range []string{
		"Basic membership plan",
		"Basic Optional settings",
		"Basic plan: Rs. 199",
		"Basic !!notbase64!!",
		"Basic " + ctrlCred,
	} {
		if got, n := piimask.ScrubOTPsAndSecrets(keep); got != keep || n != 0 {
			t.Fatalf("ordinary text changed: %q -> %q", keep, got)
		}
	}

	cred := base64.StdEncoding.EncodeToString([]byte("alice:s3cret!"))
	custom, _ := piimask.ScrubTextWithOptions("Basic "+cred, piimask.WithCategoryPlaceholder(piimask.CategoryOTPOrSecret, "<secret>"))
	if custom != "<secret>" {
		t.Fatalf("custom placeholder = %q", custom)
	}
}

func TestHMACClientIP(t *testing.T) {
	t.Parallel()

	key := []byte("0123456789abcdef0123456789abcdef")
	a := piimask.HMACClientIP(" 192.0.2.10 ", key)
	if len(a) != 64 || a != piimask.HMACClientIP("192.0.2.10", key) {
		t.Fatalf("digest not stable/trimmed: %q", a)
	}
	if a == piimask.HMACClientIP("192.0.2.10", []byte("another-key-another-key-another!")) {
		t.Fatal("different keys must give different digests")
	}
	if a == piimask.HashClientIP("192.0.2.10", string(key)) {
		t.Fatal("HMAC must differ from the salted hash")
	}
	if piimask.HMACClientIP("", key) != "" || piimask.HMACClientIP("192.0.2.10", nil) != "" {
		t.Fatal("blank ip or empty key must return empty string")
	}
}
