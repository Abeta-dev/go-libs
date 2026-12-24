// SPDX-License-Identifier: MIT

// Package ginmw provides HTTP middleware for JWT authentication and RBAC.
package ginmw

import (
	"bytes"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
)

// Claims represents the JWT payload for generic multi-tenant authorization.
type Claims struct {
	UserID   uuid.UUID      `json:"user_id"`
	TenantID uuid.UUID      `json:"tenant_id,omitzero"`
	Email    string         `json:"email,omitempty"`
	Roles    []string       `json:"roles,omitempty"`
	Custom   map[string]any `json:"custom,omitempty"`

	jwt.RegisteredClaims
}

// PrimaryRole returns the first role in Roles, or empty string.
// Use only during the migration window where single-role code paths exist.
func (c *Claims) PrimaryRole() string {
	if c == nil || len(c.Roles) == 0 {
		return ""
	}
	return c.Roles[0]
}

// HasRole returns true if any of the claim's roles matches the given role name.
func (c *Claims) HasRole(role string) bool {
	if c == nil {
		return false
	}
	for _, r := range c.Roles {
		if r == role {
			return true
		}
	}
	return false
}

// MinJWTSecretBytes is the minimum HS256 signing secret length accepted by
// SetJWTSecret, GenerateTokenWithSecret and WithJWTSecret (RFC 7518 §3.2
// requires a key at least as long as the 256-bit hash output).
const MinJWTSecretBytes = 32

const (
	// maxJWTTokenBytes caps bearer token size before Base64/JSON parsing to
	// prevent unauthenticated memory/CPU DoS via oversized headers or queries.
	maxJWTTokenBytes = 8192
	// maxJWTLeeway bounds clock-skew tolerance so misconfiguration cannot
	// effectively disable token expiration.
	maxJWTLeeway = time.Hour
)

var jwtSecret atomic.Pointer[[]byte]

var (
	errJWTSecretEmpty         = errors.New("jwt secret cannot be empty")
	errJWTSecretShort         = fmt.Errorf("jwt secret must be at least %d bytes", MinJWTSecretBytes)
	errJWTSecretZero          = errors.New("jwt secret cannot be all zero bytes")
	errJWTSecretUninitialized = errors.New("jwt secret is uninitialized")
	errJWTClaimsNil           = errors.New("jwt claims cannot be nil")
)

func isAllZeroBytes(b []byte) bool {
	var acc byte
	for _, v := range b {
		acc |= v
	}
	return acc == 0
}

func validateJWTSecret(secret []byte) error {
	if len(bytes.TrimSpace(secret)) == 0 {
		return errJWTSecretEmpty
	}
	if len(secret) < MinJWTSecretBytes {
		return errJWTSecretShort
	}
	if isAllZeroBytes(secret) {
		return errJWTSecretZero
	}
	return nil
}

func getJWTSecret() []byte {
	p := jwtSecret.Load()
	if p == nil {
		return nil
	}
	return *p
}

// SetJWTSecret configures the process-wide signing secret used by GenerateToken
// and by AuthMiddleware when no WithJWTSecret option is given. Must be called
// once at startup. Returns an error, and leaves the secret unset, if the
// provided secret is empty, all-zero, or shorter than MinJWTSecretBytes.
//
// Prefer WithJWTSecret and GenerateTokenWithSecret, which keep the secret in
// instance configuration instead of a package global.
func SetJWTSecret(secret string) error {
	b := []byte(secret)
	if err := validateJWTSecret(b); err != nil {
		jwtSecret.Store(nil)
		return err
	}
	jwtSecret.Store(&b)
	return nil
}

// GenerateToken mints a signed JWT valid for the specified duration (in minutes)
// using the secret configured with SetJWTSecret.
// Sets ExpiresAt and IssuedAt while preserving caller RegisteredClaims (Issuer, Subject, Audience, NotBefore, ID).
func GenerateToken(claims *Claims, timeInMins int64) (string, error) {
	secret := getJWTSecret()
	if len(secret) == 0 {
		return "", errJWTSecretUninitialized
	}
	return signToken(claims, timeInMins, secret)
}

// GenerateTokenWithSecret is GenerateToken with an explicit signing secret
// instead of the process-wide one. secret must be at least MinJWTSecretBytes.
func GenerateTokenWithSecret(claims *Claims, timeInMins int64, secret []byte) (string, error) {
	if err := validateJWTSecret(secret); err != nil {
		return "", err
	}
	return signToken(claims, timeInMins, secret)
}

func signToken(claims *Claims, timeInMins int64, secret []byte) (string, error) {
	if claims == nil {
		return "", errJWTClaimsNil
	}
	now := time.Now()
	claims.ExpiresAt = jwt.NewNumericDate(now.Add(time.Duration(timeInMins) * time.Minute))
	claims.IssuedAt = jwt.NewNumericDate(now)

	token := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)
	return token.SignedString(secret)
}

type authOptions struct {
	allowQueryToken   bool
	hasInstanceSecret bool
	secret            []byte
	issuerSet         bool
	issuer            string
	audienceSet       bool
	audience          string
	leeway            time.Duration
}

// AuthOption configures AuthMiddleware behavior.
type AuthOption func(*authOptions)

// WithAllowQueryToken allows extracting tokens from the "token" query parameter.
// This should only be used for endpoints that cannot use the Authorization header (e.g. WebSockets).
func WithAllowQueryToken() AuthOption {
	return func(o *authOptions) {
		o.allowQueryToken = true
	}
}

// WithJWTSecret makes AuthMiddleware verify tokens with secret instead of the
// process-wide secret from SetJWTSecret. An empty, all-zero, or shorter than
// MinJWTSecretBytes secret fails closed so every request is rejected with 401
// without falling back to the global secret.
func WithJWTSecret(secret []byte) AuthOption {
	return func(o *authOptions) {
		o.hasInstanceSecret = true
		o.secret = append([]byte(nil), secret...)
	}
}

// WithJWTIssuer requires the token's "iss" claim to equal issuer.
// An empty or whitespace-only issuer fails closed on every request.
func WithJWTIssuer(issuer string) AuthOption {
	return func(o *authOptions) {
		o.issuerSet = true
		o.issuer = issuer
	}
}

// WithJWTAudience requires the token's "aud" claim to contain audience.
// An empty or whitespace-only audience fails closed on every request.
func WithJWTAudience(audience string) AuthOption {
	return func(o *authOptions) {
		o.audienceSet = true
		o.audience = audience
	}
}

// WithJWTLeeway allows d of clock skew when checking exp, nbf and iat.
// Negative values or values exceeding 1 hour fail closed on every request.
func WithJWTLeeway(d time.Duration) AuthOption {
	return func(o *authOptions) {
		o.leeway = d
	}
}

func isAuthConfigInvalid(cfg *authOptions) bool {
	if cfg.hasInstanceSecret && validateJWTSecret(cfg.secret) != nil {
		return true
	}
	if cfg.issuerSet && strings.TrimSpace(cfg.issuer) == "" {
		return true
	}
	if cfg.audienceSet && strings.TrimSpace(cfg.audience) == "" {
		return true
	}
	return cfg.leeway < 0 || cfg.leeway > maxJWTLeeway
}

func abortJSON(c *gin.Context, status int, body gin.H) {
	c.Header("X-Content-Type-Options", "nosniff")
	c.AbortWithStatusJSON(status, body)
}

// AuthMiddleware validates the Bearer token and injects Claims into the gin context.
// Returns machine-readable error codes in the JSON body for deterministic client handling.
//
// Tokens must be HS256-signed and carry an "exp" claim; tokens without one or
// with a future "iat" beyond leeway are rejected. Use WithJWTIssuer and
// WithJWTAudience to also pin "iss" and "aud".
func AuthMiddleware(opts ...AuthOption) gin.HandlerFunc {
	var cfg authOptions
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	if isAuthConfigInvalid(&cfg) {
		return func(c *gin.Context) {
			abortJSON(c, http.StatusUnauthorized, gin.H{"error": "Authentication unavailable", "code": "UNAUTHORIZED"})
		}
	}

	parserOpts := []jwt.ParserOption{
		jwt.WithValidMethods([]string{"HS256"}),
		jwt.WithExpirationRequired(),
		jwt.WithIssuedAt(),
		jwt.WithStrictDecoding(),
		jwt.WithLeeway(cfg.leeway),
	}
	if cfg.issuerSet {
		parserOpts = append(parserOpts, jwt.WithIssuer(cfg.issuer))
	}
	if cfg.audienceSet {
		parserOpts = append(parserOpts, jwt.WithAudience(cfg.audience))
	}
	parser := jwt.NewParser(parserOpts...)

	return func(c *gin.Context) {
		secret := cfg.secret
		if !cfg.hasInstanceSecret {
			secret = getJWTSecret()
		}
		if len(secret) == 0 {
			abortJSON(c, http.StatusUnauthorized, gin.H{"error": "Authentication unavailable", "code": "UNAUTHORIZED"})
			return
		}

		tokenStr, state := extractToken(c, cfg.allowQueryToken)
		if state == tokenMissing {
			abortJSON(c, http.StatusUnauthorized, gin.H{"error": "Authorization required", "code": "UNAUTHORIZED"})
			return
		}
		if state == tokenMalformed || len(tokenStr) > maxJWTTokenBytes {
			abortJSON(c, http.StatusUnauthorized, gin.H{"error": "Invalid or expired token", "code": "TOKEN_EXPIRED"})
			return
		}

		claims := &Claims{}
		token, err := parser.ParseWithClaims(tokenStr, claims, func(_ *jwt.Token) (any, error) {
			return secret, nil
		})
		if err != nil || !token.Valid {
			abortJSON(c, http.StatusUnauthorized, gin.H{"error": "Invalid or expired token", "code": "TOKEN_EXPIRED"})
			return
		}

		c.Set("claims", claims)
		c.Next()
	}
}

// GetClaims extracts JWT claims from the gin context.
// Returns nil if the request is unauthenticated (AuthMiddleware not in chain or token absent).
func GetClaims(c *gin.Context) *Claims {
	v, exists := c.Get("claims")
	if !exists {
		return nil
	}
	claims, _ := v.(*Claims)
	return claims
}

type tokenResult int

const (
	tokenMissing tokenResult = iota
	tokenPresent
	tokenMalformed
)

// extractToken extracts the JWT token from the request.
// By default, only a single Authorization: Bearer <token> header is accepted.
// If allowQueryToken is true and no Bearer Authorization header is present,
// a single ?token= query parameter is accepted.
func extractToken(c *gin.Context, allowQueryToken bool) (string, tokenResult) {
	authHeaders := c.Request.Header.Values("Authorization")
	if len(authHeaders) > 1 {
		return "", tokenMalformed
	}
	if len(authHeaders) == 1 {
		scheme, rest, _ := strings.Cut(strings.TrimSpace(authHeaders[0]), " ")
		if strings.EqualFold(scheme, "bearer") {
			tok := strings.TrimSpace(rest)
			if tok == "" {
				return "", tokenMissing
			}
			if strings.ContainsAny(tok, " \t\r\n") {
				return "", tokenMalformed
			}
			return tok, tokenPresent
		}
	}
	if allowQueryToken && c.Request.URL != nil && c.Request.URL.RawQuery != "" {
		vals := c.Request.URL.Query()["token"]
		if len(vals) > 1 {
			return "", tokenMalformed
		}
		if len(vals) == 1 {
			if tok := strings.TrimSpace(vals[0]); tok != "" {
				return tok, tokenPresent
			}
		}
	}
	return "", tokenMissing
}
