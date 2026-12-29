// SPDX-License-Identifier: MIT

package fieldcrypto

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"io"
	"strings"
	"sync"
	"unicode"
)

const (
	// DefaultVersionPrefix is the default version marker prepended to ciphertexts.
	DefaultVersionPrefix = "v2:"
	// DefaultInfo is the default HKDF-SHA256 domain separation context string.
	DefaultInfo = "fieldcrypto"
	// MinKeyLength is the minimum accepted master key length in bytes (256 bits).
	MinKeyLength = 32

	derivedKeyLength = 32
)

var (
	// ErrInvalidKey is returned when a master key or legacy key fails length validation.
	ErrInvalidKey = errors.New("fieldcrypto: invalid key length")
	// ErrInvalidPrefix is returned when a version prefix is empty, contains whitespace/control characters, or lacks a non-base64 separator.
	ErrInvalidPrefix = errors.New("fieldcrypto: version prefix must be non-empty and contain a non-base64 separator")
	// ErrInvalidCiphertext is returned when a ciphertext is malformed or cannot be parsed.
	ErrInvalidCiphertext = errors.New("fieldcrypto: invalid ciphertext")
	// ErrDecryptionFailed is returned when authenticated decryption fails.
	ErrDecryptionFailed = errors.New("fieldcrypto: decryption failed")
	// ErrKeyringClosed is returned when an encryption or decryption operation is attempted after Close.
	ErrKeyringClosed = errors.New("fieldcrypto: keyring closed")
)

var (
	defaultRandReader = rand.Reader
	deriveSubkey      = func(secret []byte, info string) ([]byte, error) {
		return hkdf.Key(sha256.New, secret, nil, info, derivedKeyLength)
	}
	newAESGCM = func(key []byte) (cipher.AEAD, error) {
		block, err := aes.NewCipher(key)
		if err != nil {
			return nil, err
		}
		return cipher.NewGCM(block)
	}
)

type config struct {
	info                          string
	encInfo                       string
	macInfo                       string
	versionPrefix                 string
	encoding                      *base64.Encoding
	legacyKey                     []byte
	legacyKeySet                  bool
	macKey                        []byte
	macKeySet                     bool
	blindIndexDerivator           func(masterKey []byte) ([]byte, error)
	normalizer                    func(string) string
	emptyPassthrough              bool
	blindIndexEmptyPassthrough    bool
	blindIndexEmptyPassthroughSet bool
	randReader                    io.Reader
}

// Option configures a Keyring constructed by NewKeyring.
type Option func(*config)

// WithLegacyKey configures an optional raw AES key (16, 24, or 32 bytes) used
// as a transparent decryption fallback for unversioned ciphertexts that lack
// the current version prefix.
func WithLegacyKey(key []byte) Option {
	copied := append([]byte(nil), key...)
	return func(c *config) {
		clear(c.legacyKey)
		c.legacyKey = append([]byte(nil), copied...)
		c.legacyKeySet = true
	}
}

// WithInfo sets the HKDF-SHA256 domain separation context string.
// Encryption subkeys derive under "<info>:enc" (unless overridden via WithEncInfo)
// and blind-index MAC subkeys derive under "<info>:mac" (unless overridden via
// WithMACInfo, WithMACKey, or WithBlindIndexDerivator). Empty or whitespace-only
// values are ignored.
func WithInfo(info string) Option {
	return func(c *config) {
		if trimmed := strings.TrimSpace(info); trimmed != "" {
			c.info = trimmed
		}
	}
}

// WithEncInfo sets an explicit HKDF-SHA256 info label for deriving the AES-256-GCM
// encryption subkey, overriding the default "<info>:enc" label. Empty or
// whitespace-only values are ignored.
func WithEncInfo(info string) Option {
	return func(c *config) {
		if trimmed := strings.TrimSpace(info); trimmed != "" {
			c.encInfo = trimmed
		}
	}
}

// WithMACInfo sets an explicit HKDF-SHA256 info label for deriving the blind-index
// HMAC-SHA256 subkey, overriding the default "<info>:mac" label. Empty or
// whitespace-only values are ignored.
func WithMACInfo(info string) Option {
	return func(c *config) {
		if trimmed := strings.TrimSpace(info); trimmed != "" {
			c.macInfo = trimmed
		}
	}
}

// WithMACKey configures an explicit blind-index HMAC-SHA256 key directly instead
// of deriving it from masterKey via HKDF-SHA256. key must be at least
// MinKeyLength (32) bytes and is defensively copied.
func WithMACKey(key []byte) Option {
	copied := append([]byte(nil), key...)
	return func(c *config) {
		clear(c.macKey)
		c.macKey = append([]byte(nil), copied...)
		c.macKeySet = true
		c.blindIndexDerivator = nil
	}
}

// WithBlindIndexDerivator sets a custom key-derivation strategy for computing
// the blind-index HMAC-SHA256 key from masterKey. The returned key must be at
// least MinKeyLength (32) bytes. Nil functions are ignored.
func WithBlindIndexDerivator(fn func(masterKey []byte) ([]byte, error)) Option {
	return func(c *config) {
		if fn != nil {
			clear(c.macKey)
			c.blindIndexDerivator = fn
			c.macKeySet = false
			c.macKey = nil
		}
	}
}

// WithBlindIndexNormalizer sets an optional canonicalization strategy applied to
// input values before computing or verifying blind-index digests (for example,
// trimming whitespace and lowercasing email addresses).
func WithBlindIndexNormalizer(fn func(string) string) Option {
	return func(c *config) {
		c.normalizer = fn
	}
}

// WithEncoding overrides the base64 encoding used for Encrypt, Decrypt, and
// IsEncrypted (defaults to base64.StdEncoding). Supports base64.RawStdEncoding,
// base64.RawURLEncoding, and custom encodings; strict decoding is always enforced.
// Nil values are ignored.
func WithEncoding(enc *base64.Encoding) Option {
	return func(c *config) {
		if enc != nil {
			c.encoding = enc
		}
	}
}

// WithEmptyPassthrough controls whether empty strings pass through Encrypt,
// Decrypt, and (unless overridden via WithBlindIndexEmptyPassthrough)
// BlindIndex unchanged instead of encrypting empty ciphertexts or returning
// ErrInvalidCiphertext. When blind-index empty passthrough is active,
// VerifyBlindIndex returns false for empty digests. Defaults to false.
func WithEmptyPassthrough(enabled bool) Option {
	return func(c *config) {
		c.emptyPassthrough = enabled
	}
}

// WithBlindIndexEmptyPassthrough independently controls whether an empty
// (post-normalized) input to BlindIndex returns "" instead of computing the
// deterministic HMAC-SHA256 digest of "". When unset, BlindIndex inherits the
// value configured via WithEmptyPassthrough (default false). Setting
// WithEmptyPassthrough(true) alongside WithBlindIndexEmptyPassthrough(false)
// preserves empty-string passthrough for Encrypt/Decrypt while still computing
// deterministic blind-index digests for empty values.
func WithBlindIndexEmptyPassthrough(enabled bool) Option {
	return func(c *config) {
		c.blindIndexEmptyPassthrough = enabled
		c.blindIndexEmptyPassthroughSet = true
	}
}

// WithVersionPrefix sets the version prefix prepended to encrypted values.
// Prefixes must be non-empty, free of whitespace or control characters, and
// contain at least one non-base64 separator character (e.g. ":") to prevent
// ambiguity with unversioned legacy ciphertexts. Defaults to DefaultVersionPrefix ("v2:").
func WithVersionPrefix(prefix string) Option {
	return func(c *config) {
		c.versionPrefix = prefix
	}
}

// Keyring performs thread-safe versioned AES-256-GCM field encryption,
// authenticated decryption with optional legacy fallback, and cryptographically
// domain-separated HMAC-SHA256 blind indexing.
type Keyring struct {
	mu                         sync.RWMutex
	closed                     bool
	encAEAD                    cipher.AEAD
	macKey                     []byte
	legacyAEAD                 cipher.AEAD
	prefix                     string
	encoding                   *base64.Encoding
	normalizer                 func(string) string
	emptyPassthrough           bool
	blindIndexEmptyPassthrough bool
	randReader                 io.Reader
}

// NewKeyring derives isolated AES-256-GCM encryption and HMAC-SHA256 blind-index
// subkeys from masterKey using HKDF-SHA256 (or configured options). masterKey must
// be at least MinKeyLength (32) bytes. Error messages never include raw key material.
func NewKeyring(masterKey []byte, opts ...Option) (*Keyring, error) {
	if len(masterKey) < MinKeyLength {
		return nil, ErrInvalidKey
	}

	cfg := config{
		info:          DefaultInfo,
		versionPrefix: DefaultVersionPrefix,
		encoding:      base64.StdEncoding,
		randReader:    defaultRandReader,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	defer func() {
		clear(cfg.legacyKey)
		clear(cfg.macKey)
	}()

	if !isValidVersionPrefix(cfg.versionPrefix) {
		return nil, ErrInvalidPrefix
	}

	encAEAD, err := resolveEncAEAD(masterKey, &cfg)
	if err != nil {
		return nil, err
	}

	macKey, err := resolveMACKey(masterKey, &cfg)
	if err != nil {
		return nil, err
	}

	legacyAEAD, err := resolveLegacyAEAD(&cfg)
	if err != nil {
		clear(macKey)
		return nil, err
	}

	blindIndexEmptyPassthrough := cfg.emptyPassthrough
	if cfg.blindIndexEmptyPassthroughSet {
		blindIndexEmptyPassthrough = cfg.blindIndexEmptyPassthrough
	}

	return &Keyring{
		encAEAD:                    encAEAD,
		macKey:                     macKey,
		legacyAEAD:                 legacyAEAD,
		prefix:                     cfg.versionPrefix,
		encoding:                   cfg.encoding,
		normalizer:                 cfg.normalizer,
		emptyPassthrough:           cfg.emptyPassthrough,
		blindIndexEmptyPassthrough: blindIndexEmptyPassthrough,
		randReader:                 cfg.randReader,
	}, nil
}

func resolveEncAEAD(masterKey []byte, cfg *config) (cipher.AEAD, error) {
	encInfo := cfg.encInfo
	if encInfo == "" {
		encInfo = cfg.info + ":enc"
	}
	encKey, err := deriveSubkey(masterKey, encInfo)
	if err != nil {
		return nil, ErrInvalidKey
	}
	defer clear(encKey)

	encAEAD, err := newAESGCM(encKey)
	if err != nil {
		return nil, ErrInvalidKey
	}
	return encAEAD, nil
}

func resolveMACKey(masterKey []byte, cfg *config) ([]byte, error) {
	switch {
	case cfg.macKeySet:
		defer clear(cfg.macKey)
		if len(cfg.macKey) < MinKeyLength {
			return nil, ErrInvalidKey
		}
		return append([]byte(nil), cfg.macKey...), nil
	case cfg.blindIndexDerivator != nil:
		masterCopy := append([]byte(nil), masterKey...)
		derived, err := cfg.blindIndexDerivator(masterCopy)
		clear(masterCopy)
		if err != nil || len(derived) < MinKeyLength {
			clear(derived)
			return nil, ErrInvalidKey
		}
		out := append([]byte(nil), derived...)
		clear(derived)
		return out, nil
	default:
		macInfo := cfg.macInfo
		if macInfo == "" {
			macInfo = cfg.info + ":mac"
		}
		macKey, err := deriveSubkey(masterKey, macInfo)
		if err != nil {
			return nil, ErrInvalidKey
		}
		return macKey, nil
	}
}

func resolveLegacyAEAD(cfg *config) (cipher.AEAD, error) {
	defer clear(cfg.legacyKey)
	if !cfg.legacyKeySet {
		return nil, nil
	}
	if !isValidAESKeySize(len(cfg.legacyKey)) {
		return nil, ErrInvalidKey
	}
	keyCopy := append([]byte(nil), cfg.legacyKey...)
	defer clear(keyCopy)
	legacyAEAD, err := newAESGCM(keyCopy)
	if err != nil {
		return nil, ErrInvalidKey
	}
	return legacyAEAD, nil
}

func isValidAESKeySize(n int) bool {
	return n == 16 || n == 24 || n == 32
}

func isValidVersionPrefix(prefix string) bool {
	if strings.TrimSpace(prefix) == "" {
		return false
	}
	hasSeparator := false
	for _, r := range prefix {
		if unicode.IsControl(r) || unicode.IsSpace(r) {
			return false
		}
		if !isBase64Rune(r) {
			hasSeparator = true
		}
	}
	return hasSeparator
}

func isBase64Rune(r rune) bool {
	return (r >= 'A' && r <= 'Z') ||
		(r >= 'a' && r <= 'z') ||
		(r >= '0' && r <= '9') ||
		r == '+' || r == '/' || r == '=' || r == '-' || r == '_'
}

// Close zeroizes retained in-memory MAC key material and marks the keyring
// closed so subsequent operations fail closed. Close is idempotent and safe
// for concurrent use.
func (k *Keyring) Close() {
	if k == nil {
		return
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	k.closed = true
	clear(k.macKey)
	k.macKey = nil
	k.encAEAD = nil
	k.legacyAEAD = nil
}

// Encrypt encrypts plaintext using AES-256-GCM with a freshly generated CSPRNG
// nonce and returns a version-prefixed base64 ciphertext.
//
// Encrypt binds no context, so a ciphertext copied from one row or column into
// another still decrypts. Prefer EncryptWithAAD with a stable row identifier
// (for example "users:42:phone"). For more than one previous key, use
// cryptoutil.FieldCipher, which tags each ciphertext with a key ID.
func (k *Keyring) Encrypt(plaintext string) (string, error) {
	return k.EncryptWithAAD(plaintext, nil)
}

// EncryptWithAAD encrypts plaintext using AES-256-GCM bound to optional
// additional authenticated data (AAD) and returns a version-prefixed base64
// ciphertext. Returns ErrKeyringClosed when k is nil or closed.
func (k *Keyring) EncryptWithAAD(plaintext string, aad []byte) (string, error) {
	if k == nil {
		return "", ErrKeyringClosed
	}
	k.mu.RLock()
	encAEAD := k.encAEAD
	closed := k.closed
	k.mu.RUnlock()
	if closed || encAEAD == nil {
		return "", ErrKeyringClosed
	}
	if k.emptyPassthrough && plaintext == "" {
		return "", nil
	}
	nonceSize := encAEAD.NonceSize()
	nonce := make([]byte, nonceSize, nonceSize+len(plaintext)+encAEAD.Overhead())
	if _, err := io.ReadFull(k.randReader, nonce); err != nil {
		return "", err
	}
	sealed := encAEAD.Seal(nonce, nonce, []byte(plaintext), aad)
	return k.prefix + k.encoding.EncodeToString(sealed), nil
}

// Decrypt decrypts a versioned ciphertext (or an unversioned legacy ciphertext
// when WithLegacyKey is configured). It accepts only ciphertexts made without
// AAD; see Encrypt.
func (k *Keyring) Decrypt(ciphertext string) (string, error) {
	return k.DecryptWithAAD(ciphertext, nil)
}

// DecryptWithAAD decrypts a versioned ciphertext (or an unversioned legacy
// ciphertext when WithLegacyKey is configured) verifying the provided AAD.
// Returns ErrKeyringClosed when k is nil or closed.
func (k *Keyring) DecryptWithAAD(ciphertext string, aad []byte) (string, error) {
	if k == nil {
		return "", ErrKeyringClosed
	}
	k.mu.RLock()
	encAEAD := k.encAEAD
	legacyAEAD := k.legacyAEAD
	closed := k.closed
	k.mu.RUnlock()
	if closed || encAEAD == nil {
		return "", ErrKeyringClosed
	}
	if k.emptyPassthrough && ciphertext == "" {
		return "", nil
	}
	if encoded, hasPrefix := strings.CutPrefix(ciphertext, k.prefix); hasPrefix {
		return openBase64GCM(encAEAD, k.encoding, encoded, aad)
	}
	if legacyAEAD == nil {
		return "", ErrInvalidCiphertext
	}
	return openBase64GCM(legacyAEAD, k.encoding, ciphertext, aad)
}

// BlindIndex returns a deterministic lowercase hex-encoded HMAC-SHA256 digest
// of value (canonicalized via WithBlindIndexNormalizer if configured) computed
// with the keyring's MAC subkey. When blind-index empty passthrough is active
// (via WithBlindIndexEmptyPassthrough(true), or inherited from
// WithEmptyPassthrough(true) when WithBlindIndexEmptyPassthrough is unset), an
// empty post-normalized value returns "". Returns "" when k is nil or closed
// (without invoking any configured normalizer).
func (k *Keyring) BlindIndex(value string) string {
	if k == nil {
		return ""
	}
	k.mu.RLock()
	defer k.mu.RUnlock()
	if k.closed || len(k.macKey) == 0 {
		return ""
	}
	if k.normalizer != nil {
		value = k.normalizer(value)
	}
	if k.blindIndexEmptyPassthrough && value == "" {
		return ""
	}
	mac := hmac.New(sha256.New, k.macKey)
	mac.Write([]byte(value))
	return hex.EncodeToString(mac.Sum(nil))
}

// VerifyBlindIndex reports in constant time whether expected matches the
// keyring's lowercase hex-encoded BlindIndex digest for value. Returns false
// when k is nil, after Close(), or when the computed digest is empty (such as
// when blind-index empty passthrough is active).
func (k *Keyring) VerifyBlindIndex(value, expected string) bool {
	if k == nil {
		return false
	}
	digest := k.BlindIndex(value)
	if digest == "" {
		return false
	}
	return hmac.Equal([]byte(digest), []byte(expected))
}

// IsEncrypted reports whether value carries the keyring's current version
// prefix followed by a structurally valid strict base64-encoded AES-GCM payload.
// Returns false when k is nil or closed.
func (k *Keyring) IsEncrypted(value string) bool {
	if k == nil {
		return false
	}
	k.mu.RLock()
	encAEAD := k.encAEAD
	closed := k.closed
	k.mu.RUnlock()
	if closed || encAEAD == nil {
		return false
	}
	encoded, hasPrefix := strings.CutPrefix(value, k.prefix)
	if !hasPrefix || encoded == "" {
		return false
	}
	raw, err := decodeStrictBase64(k.encoding, encoded)
	if err != nil {
		return false
	}
	return len(raw) >= encAEAD.NonceSize()+encAEAD.Overhead()
}

func decodeStrictBase64(enc *base64.Encoding, encoded string) ([]byte, error) {
	if strings.ContainsAny(encoded, "\r\n") {
		return nil, ErrInvalidCiphertext
	}
	return enc.Strict().DecodeString(encoded)
}

func openBase64GCM(aead cipher.AEAD, enc *base64.Encoding, encoded string, aad []byte) (string, error) {
	raw, err := decodeStrictBase64(enc, encoded)
	if err != nil {
		return "", ErrInvalidCiphertext
	}
	nonceSize := aead.NonceSize()
	if len(raw) < nonceSize+aead.Overhead() {
		return "", ErrInvalidCiphertext
	}
	plaintext, err := aead.Open(nil, raw[:nonceSize], raw[nonceSize:], aad)
	if err != nil {
		return "", ErrDecryptionFailed
	}
	return string(plaintext), nil
}
