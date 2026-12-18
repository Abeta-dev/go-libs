// SPDX-License-Identifier: MIT

package cryptoutil

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"
)

// MinSigningSecretLength is the minimum required HMAC-SHA256 signing secret length in bytes (128 bits).
const MinSigningSecretLength = 16

var (
	// ErrEmptySigningSecret is returned when creating or using a SignedTokenCodec with an empty or blank secret.
	ErrEmptySigningSecret = errors.New("cryptoutil: signing secret must not be empty")
	// ErrWeakSigningSecret is returned when creating a SignedTokenCodec with a secret shorter than MinSigningSecretLength.
	ErrWeakSigningSecret = errors.New("cryptoutil: signing secret must be at least 16 bytes")
	// ErrSignedTokenCodecClosed is returned when Sign or Verify is called after Close.
	ErrSignedTokenCodecClosed = errors.New("cryptoutil: signed token codec closed")
	// ErrInvalidSignedToken is returned when a signed token is malformed or fails HMAC verification.
	ErrInvalidSignedToken = errors.New("cryptoutil: invalid or tampered signed token")
	// ErrExpiredSignedToken is returned when a signed token has expired.
	ErrExpiredSignedToken = errors.New("cryptoutil: signed token expired")
	// ErrInvalidTokenTTL is returned when Sign is called with a non-positive TTL.
	ErrInvalidTokenTTL = errors.New("cryptoutil: token ttl must be positive")
	// ErrInvalidTokenPrefix is returned when WithTokenPrefix contains ASCII control characters (including NUL, CR, or LF).
	ErrInvalidTokenPrefix = errors.New("cryptoutil: token prefix must not contain control characters")
)

// SignedTokenOption configures a SignedTokenCodec.
type SignedTokenOption func(*SignedTokenCodec)

// WithClock overrides the wall clock used by SignedTokenCodec for issuance and expiry verification.
func WithClock(now func() time.Time) SignedTokenOption {
	return func(c *SignedTokenCodec) {
		if now != nil {
			c.nowFn = now
		}
	}
}

// WithTokenPrefix prepends an authenticated static prefix (e.g. "sess_") to signed tokens.
func WithTokenPrefix(prefix string) SignedTokenOption {
	return func(c *SignedTokenCodec) {
		c.prefix = prefix
	}
}

// WithTokenClockSkew configures a non-negative clock skew allowance for exp and iat validation.
func WithTokenClockSkew(skew time.Duration) SignedTokenOption {
	return func(c *SignedTokenCodec) {
		if skew >= 0 {
			c.clockSkew = skew
		}
	}
}

type signedTokenEncodeEnvelope struct {
	Iat int64 `json:"iat"`
	Exp int64 `json:"exp"`
	Pl  any   `json:"pl"`
}

type signedTokenDecodeEnvelope struct {
	Iat int64           `json:"iat"`
	Exp int64           `json:"exp"`
	Pl  json.RawMessage `json:"pl"`
}

// SignedTokenCodec issues and verifies compact URL-safe HMAC-SHA256 signed JSON
// tokens of the form "<prefix><base64url(envelope)>.<base64url(hmac)>".
type SignedTokenCodec struct {
	mu        sync.RWMutex
	secret    []byte
	closed    bool
	prefix    string
	nowFn     func() time.Time
	clockSkew time.Duration
}

// NewSignedTokenCodec creates a SignedTokenCodec with a defensive copy of secret.
// Rejects empty/whitespace-only secrets, secrets shorter than MinSigningSecretLength,
// and prefixes containing ASCII control characters (including NUL, CR, or LF).
func NewSignedTokenCodec(secret []byte, opts ...SignedTokenOption) (*SignedTokenCodec, error) {
	if len(bytes.TrimSpace(secret)) == 0 {
		return nil, ErrEmptySigningSecret
	}
	if len(secret) < MinSigningSecretLength {
		return nil, ErrWeakSigningSecret
	}
	sec := make([]byte, len(secret))
	copy(sec, secret)
	codec := &SignedTokenCodec{
		secret: sec,
		nowFn:  time.Now,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(codec)
		}
	}
	if hasControlChar(codec.prefix) {
		clear(codec.secret)
		return nil, ErrInvalidTokenPrefix
	}
	return codec, nil
}

// Close zeroizes the in-memory signing secret and marks the codec closed so
// subsequent Sign and Verify calls fail closed. Close is idempotent and safe
// for concurrent use.
func (c *SignedTokenCodec) Close() {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.closed = true
	clear(c.secret)
	c.secret = nil
}

// Sign serializes payload with an expiration ttl and returns a compact signed token.
func (c *SignedTokenCodec) Sign(payload any, ttl time.Duration) (string, error) {
	if c == nil {
		return "", ErrEmptySigningSecret
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	if c.closed {
		return "", ErrSignedTokenCodecClosed
	}
	if len(c.secret) == 0 {
		return "", ErrEmptySigningSecret
	}
	if ttl <= 0 {
		return "", ErrInvalidTokenTTL
	}
	now := c.nowFn().UTC()
	iatMs := now.UnixMilli()
	expMs := now.Add(ttl).UnixMilli()
	if expMs <= iatMs {
		expMs = iatMs + 1
	}
	raw, err := json.Marshal(signedTokenEncodeEnvelope{
		Iat: iatMs,
		Exp: expMs,
		Pl:  payload,
	})
	if err != nil {
		return "", fmt.Errorf("cryptoutil: marshal signed token payload failed: %w", err)
	}
	defer clear(raw)
	body := base64.RawURLEncoding.EncodeToString(raw)
	sig := c.computeMACLocked(body)
	return c.prefix + body + "." + base64.RawURLEncoding.EncodeToString(sig[:]), nil
}

// Verify checks the token prefix, constant-time HMAC-SHA256 signature, and
// expiration window, then unmarshals the payload into dst when dst is non-nil.
func (c *SignedTokenCodec) Verify(token string, dst any) error {
	if c == nil {
		return ErrEmptySigningSecret
	}
	raw, err := c.verifyAndDecodeBody(token)
	if err != nil {
		return err
	}
	defer clear(raw)

	var env signedTokenDecodeEnvelope
	if err := json.Unmarshal(raw, &env); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidSignedToken, err)
	}
	defer clear(env.Pl)
	if env.Iat <= 0 || env.Exp < env.Iat {
		return ErrInvalidSignedToken
	}

	nowMs := c.nowFn().UTC().UnixMilli()
	skewMs := c.clockSkew.Milliseconds()
	if nowMs > env.Exp && nowMs-skewMs > env.Exp {
		return ErrExpiredSignedToken
	}
	if env.Iat-skewMs > nowMs {
		return ErrInvalidSignedToken
	}
	if dst != nil {
		if err := json.Unmarshal(env.Pl, dst); err != nil {
			return fmt.Errorf("cryptoutil: unmarshal signed token payload failed: %w", err)
		}
	}
	return nil
}

func (c *SignedTokenCodec) verifyAndDecodeBody(token string) ([]byte, error) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if c.closed {
		return nil, ErrSignedTokenCodecClosed
	}
	if len(c.secret) == 0 {
		return nil, ErrEmptySigningSecret
	}
	if token == "" || hasControlChar(token) || !strings.HasPrefix(token, c.prefix) {
		return nil, ErrInvalidSignedToken
	}
	rest := token[len(c.prefix):]
	body, macB64, ok := strings.Cut(rest, ".")
	if !ok || body == "" || macB64 == "" || strings.Contains(macB64, ".") {
		return nil, ErrInvalidSignedToken
	}
	if len(macB64) != base64.RawURLEncoding.EncodedLen(sha256.Size) {
		return nil, ErrInvalidSignedToken
	}
	providedMAC, err := base64.RawURLEncoding.Strict().DecodeString(macB64)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidSignedToken, err)
	}
	expectedMAC := c.computeMACLocked(body)
	if !hmac.Equal(expectedMAC[:], providedMAC) {
		return nil, ErrInvalidSignedToken
	}
	raw, err := base64.RawURLEncoding.Strict().DecodeString(body)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidSignedToken, err)
	}
	return raw, nil
}

func (c *SignedTokenCodec) computeMACLocked(body string) [sha256.Size]byte {
	mac := hmac.New(sha256.New, c.secret)
	var lenBuf [20]byte
	_, _ = mac.Write(strconv.AppendInt(lenBuf[:0], int64(len(c.prefix)), 10))
	_, _ = mac.Write([]byte{':'})
	_, _ = mac.Write([]byte(c.prefix))
	_, _ = mac.Write([]byte{'.'})
	_, _ = mac.Write([]byte(body))
	var sum [sha256.Size]byte
	mac.Sum(sum[:0])
	return sum
}

func hasControlChar(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] == 0x7f {
			return true
		}
	}
	return false
}
