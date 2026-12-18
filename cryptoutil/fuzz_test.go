// SPDX-License-Identifier: MIT

package cryptoutil_test

import (
	"testing"
	"time"
	"unicode/utf8"

	"github.com/abeta-dev/go-libs/cryptoutil"
)

func FuzzSignedToken(f *testing.F) {
	f.Add("usr_123", "tok_invalid.token", "whsec-key")
	f.Add("", "", "")
	f.Add("utf8: 日本語 🔐", "tok_a\x00b.c", "secret-key")
	f.Add("admin|tenant:42", "tok_aaaa.bbbb", "another-secret")

	fixedNow := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	codec, err := cryptoutil.NewSignedTokenCodec(
		[]byte("fuzz-signing-secret-32-bytes-key"),
		cryptoutil.WithClock(func() time.Time { return fixedNow }),
		cryptoutil.WithTokenPrefix("tok_"),
	)
	if err != nil {
		f.Fatalf("NewSignedTokenCodec: %v", err)
	}

	f.Fuzz(func(t *testing.T, subject, malformed, hmacSecret string) {
		if len(subject) > 4<<10 {
			subject = subject[:4<<10]
		}
		tok, err := codec.Sign(subject, time.Minute)
		if err != nil {
			t.Fatalf("Sign failed: %v", err)
		}
		var out string
		if err := codec.Verify(tok, &out); err != nil {
			t.Fatalf("Verify round-trip failed: %v", err)
		}
		if utf8.ValidString(subject) && out != subject {
			t.Fatalf("Verify payload = %q, want %q", out, subject)
		}
		// Malformed tokens and HMAC verifiers must never panic.
		_ = codec.Verify(malformed, &out)
		if hmacSecret != "" {
			sigB64 := cryptoutil.SignHMACSHA256Base64(hmacSecret, []byte(subject))
			if !cryptoutil.VerifyHMACSHA256Base64(hmacSecret, []byte(subject), sigB64) {
				t.Fatal("VerifyHMACSHA256Base64 round-trip failed")
			}
			_ = cryptoutil.VerifyHMACSHA256Base64(hmacSecret, []byte(subject), malformed)
			_ = cryptoutil.VerifyHMACSHA256Hex(hmacSecret, []byte(subject), malformed)
		}
	})
}
