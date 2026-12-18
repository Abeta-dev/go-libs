// SPDX-License-Identifier: MIT

package fieldcrypto_test

import (
	"testing"

	"github.com/abeta-dev/go-libs/fieldcrypto"
)

func FuzzEncryptDecrypt(f *testing.F) {
	f.Add("", []byte(nil), "v2:not-base64")
	f.Add("hello world", []byte("table:users|id:1"), "")
	f.Add("utf8: 日本語 🔐", []byte("aad"), "v2:AAAA")
	f.Add("user@example.com", []byte{}, "unversioned-payload")

	master := make([]byte, 32)
	for i := range master {
		master[i] = byte(i + 1)
	}
	kr, err := fieldcrypto.NewKeyring(master)
	if err != nil {
		f.Fatalf("NewKeyring: %v", err)
	}

	f.Fuzz(func(t *testing.T, plaintext string, aad []byte, malformed string) {
		ct, err := kr.EncryptWithAAD(plaintext, aad)
		if err != nil {
			t.Fatalf("EncryptWithAAD failed: %v", err)
		}
		if !kr.IsEncrypted(ct) {
			t.Fatalf("IsEncrypted(%q) = false, want true", ct)
		}
		got, err := kr.DecryptWithAAD(ct, aad)
		if err != nil {
			t.Fatalf("DecryptWithAAD failed: %v", err)
		}
		if got != plaintext {
			t.Fatalf("DecryptWithAAD = %q, want %q", got, plaintext)
		}
		digest := kr.BlindIndex(plaintext)
		if len(digest) != 64 || !kr.VerifyBlindIndex(plaintext, digest) {
			t.Fatalf("BlindIndex/VerifyBlindIndex invariant failed for len=%d", len(digest))
		}
		// Malformed inputs must never panic.
		_ = kr.IsEncrypted(malformed)
		_, _ = kr.DecryptWithAAD(malformed, aad)
	})
}
