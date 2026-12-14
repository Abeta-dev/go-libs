// SPDX-License-Identifier: MIT

package cryptoutil

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"io"
)

func SetBcryptGenerateFromPassword(f func(password []byte, cost int) ([]byte, error)) {
	bcryptGenerateFromPassword = f
}

func ResetBcryptGenerateFromPassword() {
	bcryptGenerateFromPassword = bcryptGenerateFromPasswordDefault
}

var bcryptGenerateFromPasswordDefault = bcryptGenerateFromPassword

func SetRandReader(r io.Reader) {
	randReader = r
}

func ResetRandReader() {
	randReader = rand.Reader
}

func SetHKDFDeriveKey(f func(ikm, salt []byte, info string) ([]byte, error)) {
	hkdfDeriveKey = f
}

func ResetHKDFDeriveKey() {
	hkdfDeriveKey = func(ikm, salt []byte, info string) ([]byte, error) {
		return hkdf.Key(sha256.New, ikm, salt, info, AES256KeySize)
	}
}

func SetAESNewCipher(f func(key []byte) (cipher.Block, error)) {
	aesNewCipher = f
}

func ResetAESNewCipher() {
	aesNewCipher = aes.NewCipher
}

func SetCipherNewGCM(f func(cipher.Block) (cipher.AEAD, error)) {
	cipherNewGCM = f
}

func ResetCipherNewGCM() {
	cipherNewGCM = cipher.NewGCM
}

func NewKeyringMissingPrimaryForTest() *Keyring {
	return &Keyring{
		primaryKID: "missing",
		keys:       map[string][]byte{"k1": make([]byte, AES256KeySize)},
	}
}
