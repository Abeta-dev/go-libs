// SPDX-License-Identifier: MIT

// Package ginmw provides HTTP middleware for JWT authentication and RBAC.
package ginmw

import (
	"bytes"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
)

// Claims represents the JWT payload for generic multi-tenant authorization.
type Claims struct {
	UserID   uuid.UUID      `json:"user_id"`
	TenantID uuid.UUID      `json:"tenant_id,omitempty"`
	Email    string         `json:"email,omitempty"`
	Roles    []string       `json:"roles,omitempty"`
	Custom   map[string]any `json:"custom,omitempty"`

	jwt.RegisteredClaims
}

// PrimaryRole returns the first role in Roles, or empty string.
// Use only during the migration window where single-role code paths exist.
func (c *Claims) PrimaryRole() string {
	if len(c.Roles) == 0 {
		return ""
	}
	return c.Roles[0]
}

// HasRole returns true if any of the claim's roles matches the given role name.
func (c *Claims) HasRole(role string) bool {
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

var (
	jwtSecretMu sync.RWMutex
	jwtSecret   []byte
)

var (
	errJWTSecretEmpty         = errors.New("jwt secret cannot be empty")
	errJWTSecretShort         = fmt.Errorf("jwt secret must be at least %d bytes", MinJWTSecretBytes)
	errJWTSecretUninitialized = errors.New("jwt secret is uninitialized")
)

func validateJWTSecret(secret []byte) error {
	if len(bytes.TrimSpace(secret)) == 0 {
		return errJWTSecretEmpty
	}
	if len(secret) < MinJWTSecretBytes {
		return errJWTSecretShort
	}
	return nil
}

func getJWTSecret() []byte {
	jwtSecretMu.RLock()
	defer jwtSecretMu.RUnlock()
	if len(jwtSecret) == 0 {
		return nil
	}
	cp := make([]byte, len(jwtSecret))
	copy(cp, jwtSecret)
	return cp
}

// SetJWTSecret configures the process-wide signing secret used by GenerateToken
// and by AuthMiddleware when no WithJWTSecret option is given. Must be called
// once at startup. Returns an error, and leaves the secret unset, if the
// provided secret is empty or shorter than MinJWTSecretBytes.
//
// Prefer WithJWTSecret and GenerateTokenWithSecret, which keep the secret in
// instance configuration instead of a package global.
func SetJWTSecret(secret string) error {
	jwtSecretMu.Lock()
	defer jwtSecretMu.Unlock()
	if err := validateJWTSecret([]byte(secret)); err != nil {
		jwtSecret = nil
		return err
	}
	jwtSecret = []byte(secret)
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
	now := time.Now()
	claims.ExpiresAt = jwt.NewNumericDate(now.Add(time.Duration(timeInMins) * time.Minute))
	claims.IssuedAt = jwt.NewNumericDate(now)

	token := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)
	return token.SignedString(secret)
}

type authOptions struct {
	allowQueryToken bool
	secret          []byte
	issuer          string
	audience        string
	leeway          time.Duration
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
// process-wide secret from SetJWTSecret. A secret shorter than
// MinJWTSecretBytes is treated as unset, so every request is rejected with 401.
func WithJWTSecret(secret []byte) AuthOption {
	return func(o *authOptions) {
		o.secret = append([]byte(nil), secret...)
	}
}

// WithJWTIssuer requires the token's "iss" claim to equal issuer.
func WithJWTIssuer(issuer string) AuthOption {
	return func(o *authOptions) {
		o.issuer = issuer
	}
}

// WithJWTAudience requires the token's "aud" claim to contain audience.
func WithJWTAudience(audience string) AuthOption {
	return func(o *authOptions) {
		o.audience = audience
	}
}

// WithJWTLeeway allows d of clock skew when checking exp, nbf and iat.
func WithJWTLeeway(d time.Duration) AuthOption {
	return func(o *authOptions) {
		o.leeway = d
	}
}

// AuthMiddleware validates the Bearer token and injects Claims into the gin context.
// Returns machine-readable error codes in the JSON body for deterministic client handling.
//
// Tokens must be HS256-signed and carry an "exp" claim; tokens without one are
// rejected. Use WithJWTIssuer and WithJWTAudience to also pin "iss" and "aud".
func AuthMiddleware(opts ...AuthOption) gin.HandlerFunc {
	var cfg authOptions
	for _, opt := range opts {
		opt(&cfg)
	}
	parserOpts := []jwt.ParserOption{
		jwt.WithValidMethods([]string{"HS256"}),
		jwt.WithExpirationRequired(),
		jwt.WithLeeway(cfg.leeway),
	}
	if cfg.issuer != "" {
		parserOpts = append(parserOpts, jwt.WithIssuer(cfg.issuer))
	}
	if cfg.audience != "" {
		parserOpts = append(parserOpts, jwt.WithAudience(cfg.audience))
	}
	instanceSecretValid := cfg.secret != nil && validateJWTSecret(cfg.secret) == nil

	return func(c *gin.Context) {
		var secret []byte
		switch {
		case instanceSecretValid:
			secret = cfg.secret
		case cfg.secret == nil:
			secret = getJWTSecret()
		}
		if len(secret) == 0 {
			c.AbortWithStatusJSON(401, gin.H{"error": "JWT secret is uninitialized", "code": "UNAUTHORIZED"})
			return
		}

		tokenStr := extractToken(c, cfg.allowQueryToken)
		if tokenStr == "" {
			c.AbortWithStatusJSON(401, gin.H{"error": "Authorization required", "code": "UNAUTHORIZED"})
			return
		}

		claims := &Claims{}
		token, err := jwt.ParseWithClaims(tokenStr, claims, func(_ *jwt.Token) (interface{}, error) {
			return secret, nil
		}, parserOpts...)
		if err != nil || !token.Valid {
			c.AbortWithStatusJSON(401, gin.H{"error": "Invalid or expired token", "code": "TOKEN_EXPIRED"})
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

// extractToken extracts the JWT token from the request.
// By default, only Authorization: Bearer <token> is accepted.
// If allowQueryToken is true, it also checks the ?token= query parameter.
func extractToken(c *gin.Context, allowQueryToken bool) string {
	if h := c.GetHeader("Authorization"); h != "" {
		if parts := strings.SplitN(h, " ", 2); len(parts) == 2 && strings.EqualFold(parts[0], "bearer") {
			return parts[1]
		}
	}
	if allowQueryToken {
		return c.Query("token")
	}
	return ""
}
