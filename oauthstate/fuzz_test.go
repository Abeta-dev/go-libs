// SPDX-License-Identifier: MIT

package oauthstate_test

import (
	"net/url"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/abeta-dev/go-libs/oauthstate"
)

func FuzzSealerAndPKCE(f *testing.F) {
	f.Add("state-payload", []byte("tenant:1"), "invalid-token", "invalid_grant", 400)
	f.Add("", []byte(nil), "", "temporarily_unavailable", 503)
	f.Add("utf8: 日本語 🔐", []byte("aad"), "AAAA.BBBB", "access_denied", 401)

	fixedNow := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	key := make([]byte, oauthstate.KeySize)
	for i := range key {
		key[i] = byte(i + 1)
	}
	sealer, err := oauthstate.NewSealer(
		key,
		oauthstate.WithNowFunc(func() time.Time { return fixedNow }),
		oauthstate.WithTTL(5*time.Minute),
	)
	if err != nil {
		f.Fatalf("NewSealer: %v", err)
	}

	f.Fuzz(func(t *testing.T, payload string, aad []byte, malformed, errCode string, statusCode int) {
		if len(payload) > 4<<10 {
			payload = payload[:4<<10]
		}
		if len(aad) > 1<<10 {
			aad = aad[:1<<10]
		}
		tok, err := sealer.Seal(payload, aad)
		if err != nil {
			t.Fatalf("Seal failed: %v", err)
		}
		var out string
		if err := sealer.Open(tok, aad, &out); err != nil {
			t.Fatalf("Open round-trip failed: %v", err)
		}
		if utf8.ValidString(payload) && out != payload {
			t.Fatalf("Open payload = %q, want %q", out, payload)
		}
		// Malformed tokens, PKCE inputs, error classification, and hashing must never panic.
		_ = sealer.Open(malformed, aad, &out)
		_ = oauthstate.VerifyPKCE(malformed, oauthstate.ComputePKCEChallenge(malformed))
		_ = oauthstate.ClassifyOAuthError(statusCode, errCode)
		if len(oauthstate.HashState(malformed)) != 64 {
			t.Fatal("HashState did not produce 64-char hex digest")
		}
	})
}

func FuzzRedactAndCallbackRedirect(f *testing.F) {
	f.Add("https://app.example.com", "/oauth/callback", "client_secret=s1&code=c1 Authorization: Bearer tok1")
	f.Add("http://localhost:3000", "//evil.com", `{"access_token":"abc","refresh_token":"def"}`)
	f.Add("http://127.0.0.1:8080", "/%2e%2e/admin", "https://user:pass@idp.example.com/token?id_token=x")

	f.Fuzz(func(t *testing.T, origin, path, rawErr string) {
		if len(rawErr) > 4<<10 {
			rawErr = rawErr[:4<<10]
		}
		redacted := oauthstate.RedactError(rawErr)
		if again := oauthstate.RedactError(redacted); again != redacted {
			t.Fatalf("RedactError not idempotent on %q: %q != %q", rawErr, again, redacted)
		}

		redirect, err := oauthstate.BuildSafeCallbackRedirect(origin, path, url.Values{"k": {"v"}})
		if err != nil {
			return
		}
		if strings.ContainsAny(redirect, "\\\r\n\x00") {
			t.Fatalf("unsafe chars in accepted redirect %q", redirect)
		}
		parsed, parseErr := url.Parse(redirect)
		if parseErr != nil || parsed.User != nil {
			t.Fatalf("accepted redirect failed parse/userinfo check: %q (%v)", redirect, parseErr)
		}
		if parsed.Scheme != "https" && (parsed.Scheme != "http" || (parsed.Hostname() != "localhost" && parsed.Hostname() != "127.0.0.1")) {
			t.Fatalf("accepted redirect has disallowed scheme/host: %q", redirect)
		}
	})
}
