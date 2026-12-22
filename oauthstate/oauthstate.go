// SPDX-License-Identifier: MIT

// Package oauthstate provides zero-dependency OAuth 2.0 / OIDC security
// primitives: CSPRNG CSRF state generation, RFC 7636 PKCE S256 verifier and
// challenge helpers, AES-256-GCM AAD-bound sealed tokens with TTL expiration,
// replay-proof single-use StateStore and SealedStore persistence, secret-safe
// provider error redaction, same-origin SPA callback redirect construction,
// and permanent-vs-transient OAuth error classification.
package oauthstate

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"
)

const (
	// KeySize is the required AES-256 sealing key length in bytes.
	KeySize = 32
	// PKCEMethodS256 is the RFC 7636 SHA-256 code challenge method.
	PKCEMethodS256 = "S256"
	// DefaultPKCEVerifierBytes is the default entropy size for PKCE verifiers (32 bytes -> 43 base64url chars).
	DefaultPKCEVerifierBytes = 32
	// DefaultStateBytes is the default entropy size for CSRF state tokens.
	DefaultStateBytes = 32
	// MinStateBytes is the minimum permitted CSRF state entropy size (128 bits).
	MinStateBytes = 16
	// MaxStateBytes is the maximum permitted CSRF state entropy size (512 bits).
	MaxStateBytes = 64
	// DefaultTTL is the default sealed token lifetime when WithTTL is not specified.
	DefaultTTL = 10 * time.Minute

	minPKCEVerifierLen = 43
	maxPKCEVerifierLen = 128
)

var (
	// ErrInvalidKey is returned when a sealing key is not exactly 32 bytes.
	ErrInvalidKey = errors.New("oauthstate: sealing key must be 32 bytes")
	// ErrInvalidToken is returned when a sealed token is malformed, tampered, or fails AAD verification.
	ErrInvalidToken = errors.New("oauthstate: invalid or tampered sealed token")
	// ErrExpiredToken is returned when a sealed token has passed its expiration timestamp.
	ErrExpiredToken = errors.New("oauthstate: sealed token expired")
	// ErrInvalidTTL is returned when a non-positive TTL is provided.
	ErrInvalidTTL = errors.New("oauthstate: ttl must be positive")
	// ErrInvalidStateSize is returned when a positive CSRF state byte size is outside [MinStateBytes, MaxStateBytes].
	ErrInvalidStateSize = errors.New("oauthstate: state entropy size must be between 16 and 64 bytes")
)

var (
	randReader   = rand.Reader
	aesNewCipher = aes.NewCipher
	cipherNewGCM = cipher.NewGCM
)

// PKCEPair holds an RFC 7636 S256 PKCE code_verifier and code_challenge pair.
type PKCEPair struct {
	Verifier  string
	Challenge string
	Method    string
}

// GeneratePKCE generates a fresh RFC 7636 S256 PKCE verifier and challenge pair using crypto/rand.
func GeneratePKCE() (PKCEPair, error) {
	return GeneratePKCEFromReader(randReader)
}

// GeneratePKCEFromReader generates an RFC 7636 S256 PKCE pair drawing entropy from r.
// If r is nil, crypto/rand.Reader is used.
func GeneratePKCEFromReader(r io.Reader) (PKCEPair, error) {
	if r == nil {
		r = randReader
	}
	var buf [DefaultPKCEVerifierBytes]byte
	defer clear(buf[:])
	if _, err := io.ReadFull(r, buf[:]); err != nil {
		return PKCEPair{}, fmt.Errorf("oauthstate: pkce entropy generation failed: %w", err)
	}
	verifier := base64.RawURLEncoding.EncodeToString(buf[:])
	return PKCEPair{
		Verifier:  verifier,
		Challenge: ComputePKCEChallenge(verifier),
		Method:    PKCEMethodS256,
	}, nil
}

// ComputePKCEChallenge computes the RFC 7636 S256 base64url(SHA-256(verifier)) challenge.
func ComputePKCEChallenge(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

// VerifyPKCE validates that verifier conforms to RFC 7636 character and length rules
// and that its S256 digest matches challenge in constant time.
func VerifyPKCE(verifier, challenge string) bool {
	if !isValidPKCEVerifier(verifier) || challenge == "" {
		return false
	}
	expected := ComputePKCEChallenge(verifier)
	return subtle.ConstantTimeCompare([]byte(expected), []byte(challenge)) == 1
}

func isValidPKCEVerifier(v string) bool {
	if len(v) < minPKCEVerifierLen || len(v) > maxPKCEVerifierLen {
		return false
	}
	for i := 0; i < len(v); i++ {
		c := v[i]
		isAlpha := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
		isDigit := c >= '0' && c <= '9'
		isUnreserved := c == '-' || c == '.' || c == '_' || c == '~'
		if !isAlpha && !isDigit && !isUnreserved {
			return false
		}
	}
	return true
}

// GenerateState generates a URL-safe CSPRNG CSRF state token with numBytes of entropy.
// If numBytes <= 0, DefaultStateBytes (32) is used.
func GenerateState(numBytes int) (string, error) {
	return GenerateStateFromReader(randReader, numBytes)
}

// GenerateStateFromReader generates a URL-safe CSRF state token drawing numBytes from r.
// If numBytes <= 0, DefaultStateBytes (32) is used; otherwise numBytes must be in [MinStateBytes, MaxStateBytes].
func GenerateStateFromReader(r io.Reader, numBytes int) (string, error) {
	if r == nil {
		r = randReader
	}
	if numBytes <= 0 {
		numBytes = DefaultStateBytes
	} else if numBytes < MinStateBytes || numBytes > MaxStateBytes {
		return "", ErrInvalidStateSize
	}
	var buf [MaxStateBytes]byte
	raw := buf[:numBytes]
	defer clear(raw)
	if _, err := io.ReadFull(r, raw); err != nil {
		return "", fmt.Errorf("oauthstate: state entropy generation failed: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(raw), nil
}

// Option configures a Sealer created by NewSealer.
type Option func(*sealerConfig)

type sealerConfig struct {
	ttl        time.Duration
	nowFn      func() time.Time
	randReader io.Reader
	maxSkew    time.Duration
}

// WithTTL sets the default expiration TTL applied by Sealer.Seal.
func WithTTL(ttl time.Duration) Option {
	return func(c *sealerConfig) {
		c.ttl = ttl
	}
}

// WithNowFunc overrides the wall clock used for token issuance and expiration checks.
func WithNowFunc(fn func() time.Time) Option {
	return func(c *sealerConfig) {
		if fn != nil {
			c.nowFn = fn
		}
	}
}

// WithRandReader overrides the CSPRNG reader used for AES-GCM nonces.
func WithRandReader(r io.Reader) Option {
	return func(c *sealerConfig) {
		if r != nil {
			c.randReader = r
		}
	}
}

// WithMaxClockSkew sets the non-negative clock skew tolerance applied when
// verifying iat and exp timestamps during Sealer.Open.
func WithMaxClockSkew(skew time.Duration) Option {
	return func(c *sealerConfig) {
		if skew >= 0 {
			c.maxSkew = skew
		}
	}
}

type encodeEnvelope struct {
	Iat int64 `json:"iat"`
	Exp int64 `json:"exp"`
	Pl  any   `json:"pl"`
}

type decodeEnvelope struct {
	Iat int64           `json:"iat"`
	Exp int64           `json:"exp"`
	Pl  json.RawMessage `json:"pl"`
}

// Sealer encrypts and authenticates JSON payloads into URL-safe AES-256-GCM
// tokens bound to explicit Associated Authenticated Data (AAD) and TTL expiry.
type Sealer struct {
	aead       cipher.AEAD
	ttl        time.Duration
	nowFn      func() time.Time
	randReader io.Reader
	maxSkew    time.Duration
}

// NewSealer creates an AES-256-GCM Sealer from a 32-byte key.
func NewSealer(key []byte, opts ...Option) (*Sealer, error) {
	if len(key) != KeySize {
		return nil, ErrInvalidKey
	}
	cfg := sealerConfig{
		ttl:        DefaultTTL,
		nowFn:      time.Now,
		randReader: randReader,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	if cfg.ttl <= 0 {
		return nil, ErrInvalidTTL
	}

	keyCopy := make([]byte, KeySize)
	copy(keyCopy, key)
	defer clear(keyCopy)

	block, err := aesNewCipher(keyCopy)
	if err != nil {
		return nil, fmt.Errorf("oauthstate: aes cipher init failed: %w", err)
	}
	aead, err := cipherNewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("oauthstate: gcm init failed: %w", err)
	}
	return &Sealer{
		aead:       aead,
		ttl:        cfg.ttl,
		nowFn:      cfg.nowFn,
		randReader: cfg.randReader,
		maxSkew:    cfg.maxSkew,
	}, nil
}

// Seal encrypts payload with aad using the Sealer's configured default TTL.
func (s *Sealer) Seal(payload any, aad []byte) (string, error) {
	if s == nil {
		return "", ErrInvalidKey
	}
	return s.SealWithTTL(payload, aad, s.ttl)
}

// SealWithTTL encrypts payload with aad and an explicit expiration ttl.
func (s *Sealer) SealWithTTL(payload any, aad []byte, ttl time.Duration) (string, error) {
	if s == nil || s.aead == nil {
		return "", ErrInvalidKey
	}
	if ttl <= 0 {
		return "", ErrInvalidTTL
	}
	now := s.nowFn().UTC()
	iatMs := now.UnixMilli()
	expMs := now.Add(ttl).UnixMilli()
	if expMs <= iatMs {
		expMs = iatMs + 1
	}
	envBytes, err := json.Marshal(encodeEnvelope{
		Iat: iatMs,
		Exp: expMs,
		Pl:  payload,
	})
	if err != nil {
		return "", fmt.Errorf("oauthstate: marshal payload failed: %w", err)
	}
	defer clear(envBytes)

	nonceSize := s.aead.NonceSize()
	nonce := make([]byte, nonceSize, nonceSize+len(envBytes)+s.aead.Overhead())
	if _, err := io.ReadFull(s.randReader, nonce); err != nil {
		return "", fmt.Errorf("oauthstate: nonce generation failed: %w", err)
	}
	sealed := s.aead.Seal(nonce, nonce, envBytes, aad)
	return base64.RawURLEncoding.EncodeToString(sealed), nil
}

// Open authenticates, decrypts, and validates expiration of token under aad,
// unmarshaling the inner JSON payload into dst when dst is non-nil.
func (s *Sealer) Open(token string, aad []byte, dst any) error {
	if s == nil || s.aead == nil {
		return ErrInvalidKey
	}
	if token == "" || strings.ContainsAny(token, "\r\n") {
		return ErrInvalidToken
	}
	raw, err := base64.RawURLEncoding.Strict().DecodeString(token)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidToken, err)
	}
	nonceSize := s.aead.NonceSize()
	if len(raw) < nonceSize+s.aead.Overhead() {
		return ErrInvalidToken
	}
	plain, err := s.aead.Open(nil, raw[:nonceSize], raw[nonceSize:], aad)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidToken, err)
	}
	defer clear(plain)

	var env decodeEnvelope
	if err := json.Unmarshal(plain, &env); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidToken, err)
	}
	defer clear(env.Pl)
	if err := s.validateEnvelopeWindow(env.Iat, env.Exp); err != nil {
		return err
	}
	if dst != nil {
		if err := json.Unmarshal(env.Pl, dst); err != nil {
			return fmt.Errorf("oauthstate: unmarshal payload failed: %w", err)
		}
	}
	return nil
}

func (s *Sealer) validateEnvelopeWindow(iatMs, expMs int64) error {
	if iatMs <= 0 || expMs < iatMs {
		return ErrInvalidToken
	}
	nowMs := s.nowFn().UTC().UnixMilli()
	skewMs := s.maxSkew.Milliseconds()
	if nowMs > expMs && nowMs-skewMs > expMs {
		return ErrExpiredToken
	}
	if iatMs-skewMs > nowMs {
		return ErrInvalidToken
	}
	return nil
}

// ErrorClass classifies an OAuth token/authorization endpoint error for retry and
// credential-revocation handling.
type ErrorClass string

const (
	// ErrorClassPermanent indicates credentials or grants are revoked/invalid and must not be retried.
	ErrorClassPermanent ErrorClass = "permanent"
	// ErrorClassTransient indicates a temporary upstream failure or throttle that is safe to retry.
	ErrorClassTransient ErrorClass = "transient"
	// ErrorClassUnknown indicates the error cannot be conclusively classified.
	ErrorClassUnknown ErrorClass = "unknown"
)

var permanentOAuthCodes = map[string]struct{}{
	"invalid_grant":              {},
	"invalid_client":             {},
	"unauthorized_client":        {},
	"access_denied":              {},
	"unsupported_grant_type":     {},
	"unsupported_response_type":  {},
	"invalid_scope":              {},
	"invalid_request":            {},
	"consent_required":           {},
	"login_required":             {},
	"interaction_required":       {},
	"account_selection_required": {},
	"revoked":                    {},
	"token_revoked":              {},
}

var transientOAuthCodes = map[string]struct{}{
	"temporarily_unavailable": {},
	"server_error":            {},
	"slow_down":               {},
	"rate_limit_exceeded":     {},
}

// ClassifyOAuthError categorizes an OAuth 2.0 / OIDC HTTP status code and error
// string into ErrorClassPermanent, ErrorClassTransient, or ErrorClassUnknown.
func ClassifyOAuthError(statusCode int, oauthErrCode string) ErrorClass {
	code := strings.ToLower(strings.TrimSpace(oauthErrCode))
	if _, ok := permanentOAuthCodes[code]; ok {
		return ErrorClassPermanent
	}
	if _, ok := transientOAuthCodes[code]; ok {
		return ErrorClassTransient
	}
	switch {
	case statusCode == 429 || statusCode == 408 || (statusCode >= 500 && statusCode <= 599):
		return ErrorClassTransient
	case statusCode == 401 || statusCode == 403:
		return ErrorClassPermanent
	default:
		return ErrorClassUnknown
	}
}

// IsPermanentOAuthError reports whether the status code and OAuth error code
// represent a permanent revocation/configuration error that should stop retries
// and trigger re-authorization.
func IsPermanentOAuthError(statusCode int, oauthErrCode string) bool {
	return ClassifyOAuthError(statusCode, oauthErrCode) == ErrorClassPermanent
}
