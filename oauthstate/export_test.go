// SPDX-License-Identifier: MIT

package oauthstate

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"io"
)

func SetRandReaderForTest(r io.Reader) {
	randReader = r
}

func ResetRandReaderForTest() {
	randReader = rand.Reader
}

func SetAESNewCipherForTest(fn func([]byte) (cipher.Block, error)) {
	aesNewCipher = fn
}

func ResetAESNewCipherForTest() {
	aesNewCipher = aes.NewCipher
}

func SetCipherNewGCMForTest(fn func(cipher.Block) (cipher.AEAD, error)) {
	cipherNewGCM = fn
}

func ResetCipherNewGCMForTest() {
	cipherNewGCM = cipher.NewGCM
}

func NewSealedStoreWithNilSealerForTest(store StateStore) *SealedStore {
	return &SealedStore{store: store}
}

func NormalizeOriginHostForTest(host string, bracketed bool) (string, bool) {
	return normalizeOriginHost(host, bracketed)
}

func IsValidPortForTest(port string) bool {
	return isValidPort(port)
}
