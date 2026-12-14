// SPDX-License-Identifier: MIT

package fieldcrypto

import (
	"crypto/cipher"
	"errors"
	"strings"
	"testing"
)

type errReader struct{}

func (errReader) Read([]byte) (int, error) {
	return 0, errors.New("entropy failure")
}

func TestInternalErrorBranches(t *testing.T) {
	master := make([]byte, 32)
	for i := range master {
		master[i] = byte(i + 1)
	}

	t.Run("default_newAESGCM_invalid_length", func(t *testing.T) {
		if _, err := newAESGCM([]byte("short")); err == nil {
			t.Fatal("expected error from aes.NewCipher for short key")
		}
	})

	t.Run("hkdf_enc_error", func(t *testing.T) {
		orig := deriveSubkey
		defer func() { deriveSubkey = orig }()
		deriveSubkey = func([]byte, string) ([]byte, error) {
			return nil, errors.New("hkdf fail")
		}
		if _, err := NewKeyring(master); !errors.Is(err, ErrInvalidKey) {
			t.Fatalf("expected ErrInvalidKey, got %v", err)
		}
	})

	t.Run("hkdf_mac_error", func(t *testing.T) {
		orig := deriveSubkey
		defer func() { deriveSubkey = orig }()
		deriveSubkey = func(secret []byte, info string) ([]byte, error) {
			if strings.HasSuffix(info, ":mac") {
				return nil, errors.New("hkdf mac fail")
			}
			return orig(secret, info)
		}
		if _, err := NewKeyring(master); !errors.Is(err, ErrInvalidKey) {
			t.Fatalf("expected ErrInvalidKey, got %v", err)
		}
	})

	t.Run("enc_aead_error", func(t *testing.T) {
		orig := newAESGCM
		defer func() { newAESGCM = orig }()
		newAESGCM = func([]byte) (cipher.AEAD, error) {
			return nil, errors.New("gcm fail")
		}
		if _, err := NewKeyring(master); !errors.Is(err, ErrInvalidKey) {
			t.Fatalf("expected ErrInvalidKey, got %v", err)
		}
	})

	t.Run("legacy_aead_error", func(t *testing.T) {
		orig := newAESGCM
		defer func() { newAESGCM = orig }()
		calls := 0
		newAESGCM = func(key []byte) (cipher.AEAD, error) {
			calls++
			if calls == 2 {
				return nil, errors.New("legacy gcm fail")
			}
			return orig(key)
		}
		if _, err := NewKeyring(master, WithLegacyKey(master)); !errors.Is(err, ErrInvalidKey) {
			t.Fatalf("expected ErrInvalidKey, got %v", err)
		}
	})

	t.Run("rand_reader_error", func(t *testing.T) {
		orig := defaultRandReader
		defer func() { defaultRandReader = orig }()
		defaultRandReader = errReader{}
		kr, err := NewKeyring(master)
		if err != nil {
			t.Fatalf("NewKeyring: %v", err)
		}
		if _, err := kr.Encrypt("payload"); err == nil || !strings.Contains(err.Error(), "entropy failure") {
			t.Fatalf("expected entropy failure, got %v", err)
		}
	})
}
