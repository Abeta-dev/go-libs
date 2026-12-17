// SPDX-License-Identifier: MIT

package cryptoutil

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

var (
	// ErrEmptySigningSecret is returned when creating or using a SignedTokenCodec with an empty secret.
	ErrEmptySigningSecret = errors.New("cryptoutil: signing secret must not be empty")
	// ErrInvalidSignedToken is returned when a signed token is malformed or fails HMAC verification.
	ErrInvalidSignedToken = errors.New("cryptoutil: invalid or tampered signed token")
	// ErrExpiredSignedToken is returned when a signed token has expired.
	ErrExpiredSignedToken = errors.New("cryptoutil: signed token expired")
	// ErrInvalidTokenTTL is returned when Sign is called with a non-positive TTL.
	ErrInvalidTokenTTL = errors.New("cryptoutil: token ttl must be positive")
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
	secret    []byte
	prefix    string
	nowFn     func() time.Time
	clockSkew time.Duration
}

// NewSignedTokenCodec creates a SignedTokenCodec with a defensive copy of secret.
func NewSignedTokenCodec(secret []byte, opts ...SignedTokenOption) (*SignedTokenCodec, error) {
	if len(secret) == 0 {
		return nil, ErrEmptySigningSecret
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
	return codec, nil
}

// Sign serializes payload with an expiration ttl and returns a compact signed token.
func (c *SignedTokenCodec) Sign(payload any, ttl time.Duration) (string, error) {
	if c == nil || len(c.secret) == 0 {
		return "", ErrEmptySigningSecret
	}
	if ttl <= 0 {
		return "", ErrInvalidTokenTTL
	}
	now := c.nowFn().UTC()
	raw, err := json.Marshal(signedTokenEncodeEnvelope{
		Iat: now.Unix(),
		Exp: now.Add(ttl).Unix(),
		Pl:  payload,
	})
	if err != nil {
		return "", fmt.Errorf("cryptoutil: marshal signed token payload failed: %w", err)
	}
	body := base64.RawURLEncoding.EncodeToString(raw)
	signingInput := c.prefix + body
	sig := c.computeMAC(signingInput)
	return signingInput + "." + base64.RawURLEncoding.EncodeToString(sig), nil
}

// Verify checks the token prefix, constant-time HMAC-SHA256 signature, and
// expiration window, then unmarshals the payload into dst when dst is non-nil.
func (c *SignedTokenCodec) Verify(token string, dst any) error {
	if c == nil || len(c.secret) == 0 {
		return ErrEmptySigningSecret
	}
	raw, err := c.verifyAndDecodeBody(token)
	if err != nil {
		return err
	}

	var env signedTokenDecodeEnvelope
	if err := json.Unmarshal(raw, &env); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidSignedToken, err)
	}

	nowUnix := c.nowFn().UTC().Unix()
	skewSec := int64(c.clockSkew / time.Second)
	if env.Exp <= 0 || nowUnix > env.Exp+skewSec {
		return ErrExpiredSignedToken
	}
	if env.Iat > nowUnix+skewSec {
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
	if token == "" || strings.ContainsAny(token, "\r\n") || !strings.HasPrefix(token, c.prefix) {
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
	if !hmac.Equal(c.computeMAC(c.prefix+body), providedMAC) {
		return nil, ErrInvalidSignedToken
	}
	raw, err := base64.RawURLEncoding.Strict().DecodeString(body)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidSignedToken, err)
	}
	return raw, nil
}

func (c *SignedTokenCodec) computeMAC(signingInput string) []byte {
	mac := hmac.New(sha256.New, c.secret)
	_, _ = mac.Write([]byte(signingInput))
	return mac.Sum(nil)
}
