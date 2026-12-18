// SPDX-License-Identifier: MIT

package oauthstate_test

import (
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
		// Malformed tokens, PKCE inputs, and error classification must never panic.
		_ = sealer.Open(malformed, aad, &out)
		_ = oauthstate.VerifyPKCE(malformed, oauthstate.ComputePKCEChallenge(malformed))
		_ = oauthstate.ClassifyOAuthError(statusCode, errCode)
	})
}
