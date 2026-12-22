// SPDX-License-Identifier: MIT

// Package admintoken provides a stateless HMAC-SHA256 bearer token codec for
// admin and impersonation sessions with key rotation, issuer/audience binding,
// and strict clock-skew enforcement, alongside environment-safe password hash
// decoding and constant-time credential verification helpers.
package admintoken

import (
	"bytes"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	// MinSecretLength is the minimum required HMAC-SHA256 signing key length in bytes (256 bits).
	MinSecretLength = 32
	// DefaultDomain is the default HMAC domain-separation tag bound into every signature.
	DefaultDomain = "admintoken.v1"
	// MaxTokenLength caps accepted bearer token inputs to defend against memory/CPU exhaustion.
	MaxTokenLength = 8192

	jtiEntropyBytes = 16
)

var (
	// ErrWeakSecret is returned when a primary or rotated signing secret is blank or shorter than MinSecretLength.
	ErrWeakSecret = errors.New("admintoken: secret must be at least 32 non-whitespace bytes")
	// ErrInvalidOption is returned when NewCodec receives an invalid configuration option.
	ErrInvalidOption = errors.New("admintoken: invalid codec option")
	// ErrCodecClosed is returned when Sign or Verify is called on a nil or closed Codec.
	ErrCodecClosed = errors.New("admintoken: codec is closed")
	// ErrInvalidClaims is returned when Sign receives incomplete or malformed Claims.
	ErrInvalidClaims = errors.New("admintoken: invalid token claims")
	// ErrInvalidToken is returned when a bearer token is malformed, oversized, or fails HMAC verification.
	ErrInvalidToken = errors.New("admintoken: invalid or tampered token")
	// ErrExpiredToken is returned when a verified token has passed its expiration timestamp.
	ErrExpiredToken = errors.New("admintoken: token expired")
	// ErrTokenNotYetValid is returned when a verified token's IssuedAt exceeds the allowed future clock skew.
	ErrTokenNotYetValid = errors.New("admintoken: token issued in the future")
	// ErrIssuerMismatch is returned when token Issuer does not match the codec's configured issuer.
	ErrIssuerMismatch = errors.New("admintoken: token issuer mismatch")
	// ErrAudienceMismatch is returned when token Audience does not match the codec's configured audience.
	ErrAudienceMismatch = errors.New("admintoken: token audience mismatch")
)

// Claims represents the authenticated identity and impersonation metadata carried
// inside a stateless HMAC-SHA256 bearer token.
type Claims struct {
	JTI       string
	Subject   string
	Email     string
	Roles     []string
	ActorID   string
	Mode      string
	Issuer    string
	Audience  string
	IssuedAt  time.Time
	ExpiresAt time.Time
}

type wireClaims struct {
	JTI      string   `json:"jti"`
	Subject  string   `json:"sub"`
	Email    string   `json:"email,omitempty"`
	Roles    []string `json:"roles,omitempty"`
	ActorID  string   `json:"act,omitempty"`
	Mode     string   `json:"mode,omitempty"`
	Issuer   string   `json:"iss,omitempty"`
	Audience string   `json:"aud,omitempty"`
	Iat      int64    `json:"iat"`
	Exp      int64    `json:"exp"`
}

type codecConfig struct {
	previousSecrets [][]byte
	nowFn           func() time.Time
	clockSkew       time.Duration
	issuer          string
	audience        string
	prefix          string
	domain          string
	defaultTTL      time.Duration
	defaultTTLSet   bool
	randReader      io.Reader
}

// Option configures a Codec created by NewCodec.
type Option func(*codecConfig)

// WithPreviousSecrets registers rotated signing secrets accepted during Verify
// (in addition to the primary secret) while Sign always uses the primary secret.
func WithPreviousSecrets(secrets ...[]byte) Option {
	return func(c *codecConfig) {
		c.previousSecrets = append(c.previousSecrets, secrets...)
	}
}

// WithClock overrides the wall clock used for token issuance and expiry checks.
func WithClock(now func() time.Time) Option {
	return func(c *codecConfig) {
		if now != nil {
			c.nowFn = now
		}
	}
}

// WithMaxClockSkew configures a non-negative clock skew allowance for exp and iat validation.
func WithMaxClockSkew(skew time.Duration) Option {
	return func(c *codecConfig) {
		c.clockSkew = skew
	}
}

// WithIssuer binds signed and verified tokens to a required issuer identifier.
func WithIssuer(issuer string) Option {
	return func(c *codecConfig) {
		c.issuer = issuer
	}
}

// WithAudience binds signed and verified tokens to a required audience identifier.
func WithAudience(audience string) Option {
	return func(c *codecConfig) {
		c.audience = audience
	}
}

// WithPrefix sets an optional static wire prefix (for example "adm.") prepended
// to signed tokens and required during Verify.
func WithPrefix(prefix string) Option {
	return func(c *codecConfig) {
		c.prefix = prefix
	}
}

// WithDomain overrides the HMAC domain-separation tag (defaults to DefaultDomain).
func WithDomain(domain string) Option {
	return func(c *codecConfig) {
		c.domain = domain
	}
}

// WithDefaultTTL configures a fallback TTL applied by Sign when Claims.ExpiresAt is zero.
func WithDefaultTTL(ttl time.Duration) Option {
	return func(c *codecConfig) {
		c.defaultTTL = ttl
		c.defaultTTLSet = true
	}
}

// WithRandReader overrides the CSPRNG reader used when generating missing JTI values.
func WithRandReader(r io.Reader) Option {
	return func(c *codecConfig) {
		if r != nil {
			c.randReader = r
		}
	}
}

// Codec issues and verifies stateless HMAC-SHA256 bearer tokens with optional
// key rotation, issuer/audience checks, and safe zeroization via Close.
type Codec struct {
	mu         sync.RWMutex
	secrets    [][]byte // secrets[0] is primary; secrets[1:] are previous rotated keys
	closed     bool
	nowFn      func() time.Time
	clockSkew  time.Duration
	issuer     string
	audience   string
	prefix     string
	domain     string
	defaultTTL time.Duration
	randReader io.Reader
	marshalFn  func(any) ([]byte, error)
}

// NewCodec constructs a stateless HMAC-SHA256 token Codec from secret (>= 32 bytes).
// All secrets are defensively copied; call Close when shutting down to zeroize key material.
func NewCodec(secret []byte, opts ...Option) (*Codec, error) {
	cfg := codecConfig{
		nowFn:      time.Now,
		domain:     DefaultDomain,
		randReader: rand.Reader,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	if err := validateCodecConfig(&cfg); err != nil {
		return nil, err
	}
	secrets, err := cloneSecrets(secret, cfg.previousSecrets)
	if err != nil {
		return nil, err
	}
	return &Codec{
		secrets:    secrets,
		nowFn:      cfg.nowFn,
		clockSkew:  cfg.clockSkew,
		issuer:     cfg.issuer,
		audience:   cfg.audience,
		prefix:     cfg.prefix,
		domain:     cfg.domain,
		defaultTTL: cfg.defaultTTL,
		randReader: cfg.randReader,
		marshalFn:  json.Marshal,
	}, nil
}

func validateCodecConfig(cfg *codecConfig) error {
	if cfg.clockSkew < 0 {
		return fmt.Errorf("%w: max clock skew must be non-negative", ErrInvalidOption)
	}
	if cfg.defaultTTLSet && cfg.defaultTTL <= 0 {
		return fmt.Errorf("%w: default TTL must be positive", ErrInvalidOption)
	}
	if hasControlChar(cfg.domain) || strings.TrimSpace(cfg.domain) == "" {
		return fmt.Errorf("%w: domain must be non-empty without control characters", ErrInvalidOption)
	}
	if hasControlChar(cfg.prefix) || hasControlChar(cfg.issuer) || hasControlChar(cfg.audience) {
		return fmt.Errorf("%w: prefix, issuer, and audience must not contain control characters", ErrInvalidOption)
	}
	cfg.domain = strings.TrimSpace(cfg.domain)
	cfg.issuer = strings.TrimSpace(cfg.issuer)
	cfg.audience = strings.TrimSpace(cfg.audience)
	return nil
}

func cloneSecrets(primary []byte, previous [][]byte) ([][]byte, error) {
	secrets := make([][]byte, 0, 1+len(previous))
	cp, err := cloneKey(primary)
	if err != nil {
		return nil, err
	}
	secrets = append(secrets, cp)
	for _, prev := range previous {
		prevCopy, prevErr := cloneKey(prev)
		if prevErr != nil {
			zeroizeKeys(secrets)
			return nil, prevErr
		}
		secrets = append(secrets, prevCopy)
	}
	return secrets, nil
}

func cloneKey(raw []byte) ([]byte, error) {
	if len(raw) < MinSecretLength || len(bytes.TrimSpace(raw)) == 0 {
		return nil, ErrWeakSecret
	}
	cp := make([]byte, len(raw))
	copy(cp, raw)
	return cp, nil
}

func zeroizeKeys(keys [][]byte) {
	for i := range keys {
		clear(keys[i])
		keys[i] = nil
	}
}

// HasPrefix reports whether token begins with the codec's configured wire prefix.
func (c *Codec) HasPrefix(token string) bool {
	if c == nil || token == "" {
		return false
	}
	return strings.HasPrefix(token, c.prefix)
}

// Close zeroizes all primary and rotated signing secrets and permanently closes the Codec.
// Close is idempotent and safe for concurrent use.
func (c *Codec) Close() {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.closed = true
	zeroizeKeys(c.secrets)
	c.secrets = nil
}

// Sign validates and encodes claims into a signed bearer token of the form
// "<prefix><base64url(JSON)>.<base64url(HMAC-SHA256)>" using the primary secret.
func (c *Codec) Sign(claims Claims) (string, error) {
	if c == nil {
		return "", ErrCodecClosed
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	if c.closed || len(c.secrets) == 0 {
		return "", ErrCodecClosed
	}

	wire, err := c.prepareWireClaims(claims)
	if err != nil {
		return "", err
	}
	raw, err := c.marshalFn(wire)
	if err != nil {
		return "", fmt.Errorf("admintoken: marshal claims failed: %w", err)
	}
	defer clear(raw)

	payloadB64 := base64.RawURLEncoding.EncodeToString(raw)
	sig := computeDomainMAC(c.secrets[0], c.domain, c.prefix, payloadB64)
	return c.prefix + payloadB64 + "." + base64.RawURLEncoding.EncodeToString(sig[:]), nil
}

func (c *Codec) prepareWireClaims(in Claims) (wireClaims, error) {
	if anyControlChar(in.Subject, in.Email, in.JTI, in.ActorID, in.Mode, in.Issuer, in.Audience) {
		return wireClaims{}, ErrInvalidClaims
	}
	sub := strings.TrimSpace(in.Subject)
	email := strings.TrimSpace(in.Email)
	jti := strings.TrimSpace(in.JTI)
	actorID := strings.TrimSpace(in.ActorID)
	mode := strings.TrimSpace(in.Mode)
	iss := strings.TrimSpace(in.Issuer)
	aud := strings.TrimSpace(in.Audience)

	if sub == "" {
		return wireClaims{}, ErrInvalidClaims
	}
	roles, err := sanitizeRoles(in.Roles)
	if err != nil {
		return wireClaims{}, err
	}
	if iss, err = resolveBoundClaim(c.issuer, iss, ErrIssuerMismatch); err != nil {
		return wireClaims{}, err
	}
	if aud, err = resolveBoundClaim(c.audience, aud, ErrAudienceMismatch); err != nil {
		return wireClaims{}, err
	}

	iatMs, expMs, err := c.resolveTimestamps(in.IssuedAt, in.ExpiresAt)
	if err != nil {
		return wireClaims{}, err
	}
	if jti == "" {
		jti, err = generateJTI(c.randReader)
		if err != nil {
			return wireClaims{}, err
		}
	}
	return wireClaims{
		JTI:      jti,
		Subject:  sub,
		Email:    email,
		Roles:    roles,
		ActorID:  actorID,
		Mode:     mode,
		Issuer:   iss,
		Audience: aud,
		Iat:      iatMs,
		Exp:      expMs,
	}, nil
}

func (c *Codec) resolveTimestamps(issuedAt, expiresAt time.Time) (iatMs, expMs int64, err error) {
	iat := issuedAt.UTC()
	if issuedAt.IsZero() {
		iat = c.nowFn().UTC()
	}
	var exp time.Time
	switch {
	case !expiresAt.IsZero():
		exp = expiresAt.UTC()
	case c.defaultTTL > 0:
		exp = iat.Add(c.defaultTTL)
	default:
		return 0, 0, ErrInvalidClaims
	}
	iatMs = iat.UnixMilli()
	expMs = exp.UnixMilli()
	if iatMs <= 0 || expMs <= iatMs {
		return 0, 0, ErrInvalidClaims
	}
	return iatMs, expMs, nil
}

// Verify authenticates token using constant-time HMAC-SHA256 verification across
// the primary and any previous secrets, validates structural claims, issuer/audience
// bindings, and enforces strict expiry and future-iat checks.
func (c *Codec) Verify(token string) (Claims, error) {
	if c == nil {
		return Claims{}, ErrCodecClosed
	}
	raw, err := c.verifyAndDecodePayload(token)
	if err != nil {
		return Claims{}, err
	}
	defer clear(raw)

	var wire wireClaims
	if err := json.Unmarshal(raw, &wire); err != nil {
		return Claims{}, fmt.Errorf("%w: %w", ErrInvalidToken, err)
	}
	return c.validateVerifiedClaims(wire)
}

func (c *Codec) verifyAndDecodePayload(token string) ([]byte, error) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if c.closed || len(c.secrets) == 0 {
		return nil, ErrCodecClosed
	}
	if token == "" || len(token) > MaxTokenLength || hasControlChar(token) || !strings.HasPrefix(token, c.prefix) {
		return nil, ErrInvalidToken
	}
	payloadB64, sigB64, ok := strings.Cut(token[len(c.prefix):], ".")
	if !ok || payloadB64 == "" || sigB64 == "" || strings.Contains(sigB64, ".") {
		return nil, ErrInvalidToken
	}
	if len(sigB64) != base64.RawURLEncoding.EncodedLen(sha256.Size) {
		return nil, ErrInvalidToken
	}
	providedMAC, err := base64.RawURLEncoding.Strict().DecodeString(sigB64)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidToken, err)
	}
	if !c.matchesAnySecretLocked(payloadB64, providedMAC) {
		return nil, ErrInvalidToken
	}
	raw, err := base64.RawURLEncoding.Strict().DecodeString(payloadB64)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidToken, err)
	}
	return raw, nil
}

func (c *Codec) matchesAnySecretLocked(payloadB64 string, providedMAC []byte) bool {
	matched := 0
	for _, secret := range c.secrets {
		expected := computeDomainMAC(secret, c.domain, c.prefix, payloadB64)
		if hmac.Equal(expected[:], providedMAC) {
			matched = 1
		}
	}
	return matched == 1
}

func (c *Codec) validateVerifiedClaims(wire wireClaims) (Claims, error) {
	if strings.TrimSpace(wire.JTI) == "" || strings.TrimSpace(wire.Subject) == "" || wire.Iat <= 0 || wire.Exp <= wire.Iat {
		return Claims{}, ErrInvalidToken
	}
	if anyControlChar(wire.JTI, wire.Subject, wire.Email, wire.ActorID, wire.Mode, wire.Issuer, wire.Audience) {
		return Claims{}, ErrInvalidToken
	}
	roles, err := sanitizeRoles(wire.Roles)
	if err != nil {
		return Claims{}, ErrInvalidToken
	}
	if c.issuer != "" && subtle.ConstantTimeCompare([]byte(c.issuer), []byte(wire.Issuer)) != 1 {
		return Claims{}, ErrIssuerMismatch
	}
	if c.audience != "" && subtle.ConstantTimeCompare([]byte(c.audience), []byte(wire.Audience)) != 1 {
		return Claims{}, ErrAudienceMismatch
	}

	now := c.nowFn().UTC()
	iat := time.UnixMilli(wire.Iat).UTC()
	exp := time.UnixMilli(wire.Exp).UTC()
	if iat.After(now.Add(c.clockSkew)) {
		return Claims{}, ErrTokenNotYetValid
	}
	if !exp.After(now.Add(-c.clockSkew)) {
		return Claims{}, ErrExpiredToken
	}

	return Claims{
		JTI:       wire.JTI,
		Subject:   wire.Subject,
		Email:     wire.Email,
		Roles:     roles,
		ActorID:   wire.ActorID,
		Mode:      wire.Mode,
		Issuer:    wire.Issuer,
		Audience:  wire.Audience,
		IssuedAt:  iat,
		ExpiresAt: exp,
	}, nil
}

func computeDomainMAC(secret []byte, domain, prefix, payloadB64 string) [sha256.Size]byte {
	mac := hmac.New(sha256.New, secret)
	var numBuf [20]byte
	_, _ = mac.Write(strconv.AppendInt(numBuf[:0], int64(len(domain)), 10))
	_, _ = mac.Write([]byte{':'})
	_, _ = mac.Write([]byte(domain))
	_, _ = mac.Write([]byte{'|'})
	_, _ = mac.Write(strconv.AppendInt(numBuf[:0], int64(len(prefix)), 10))
	_, _ = mac.Write([]byte{':'})
	_, _ = mac.Write([]byte(prefix))
	_, _ = mac.Write([]byte{'.'})
	_, _ = mac.Write([]byte(payloadB64))
	var sum [sha256.Size]byte
	mac.Sum(sum[:0])
	return sum
}

func generateJTI(r io.Reader) (string, error) {
	var buf [jtiEntropyBytes]byte
	if _, err := io.ReadFull(r, buf[:]); err != nil {
		return "", fmt.Errorf("admintoken: jti generation failed: %w", err)
	}
	return hex.EncodeToString(buf[:]), nil
}

func sanitizeRoles(in []string) ([]string, error) {
	if len(in) == 0 {
		return nil, nil
	}
	out := make([]string, 0, len(in))
	for _, r := range in {
		if hasControlChar(r) {
			return nil, ErrInvalidClaims
		}
		trimmed := strings.TrimSpace(r)
		if trimmed == "" {
			return nil, ErrInvalidClaims
		}
		out = append(out, trimmed)
	}
	return out, nil
}

func resolveBoundClaim(required, provided string, mismatchErr error) (string, error) {
	if required == "" {
		return provided, nil
	}
	if provided == "" {
		return required, nil
	}
	if provided != required {
		return "", mismatchErr
	}
	return provided, nil
}

func anyControlChar(values ...string) bool {
	for _, v := range values {
		if hasControlChar(v) {
			return true
		}
	}
	return false
}

func hasControlChar(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] == 0x7f {
			return true
		}
	}
	return false
}
