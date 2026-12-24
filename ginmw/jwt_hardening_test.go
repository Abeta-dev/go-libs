// SPDX-License-Identifier: MIT

package ginmw_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/abeta-dev/go-libs/ginmw"
	"github.com/gin-gonic/gin"
	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const testJWTSecret = "test-secret-at-least-32-bytes-long!!"

func authStatus(t *testing.T, token string, opts ...ginmw.AuthOption) int {
	t.Helper()
	r := gin.New()
	r.Use(ginmw.AuthMiddleware(opts...))
	r.GET("/test", func(c *gin.Context) { c.Status(http.StatusOK) })
	req := httptest.NewRequest(http.MethodGet, "/test", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w.Code
}

func signHS256(t *testing.T, claims *ginmw.Claims, secret string) string {
	t.Helper()
	s, err := jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString([]byte(secret))
	require.NoError(t, err)
	return s
}

// Regression for review finding 8: a token with no exp must not be accepted forever.
func TestAuthMiddleware_RejectsTokenWithoutExp(t *testing.T) {
	require.NoError(t, ginmw.SetJWTSecret(testJWTSecret))
	tok := signHS256(t, &ginmw.Claims{Email: "a@example.com"}, testJWTSecret)
	assert.Equal(t, http.StatusUnauthorized, authStatus(t, tok))
}

// Regression for review finding 8: iss and aud can be pinned.
func TestAuthMiddleware_IssuerAndAudience(t *testing.T) {
	require.NoError(t, ginmw.SetJWTSecret(testJWTSecret))
	good := &ginmw.Claims{RegisteredClaims: jwt.RegisteredClaims{
		Issuer: "auth.example", Audience: jwt.ClaimStrings{"api.example"},
	}}
	tok, err := ginmw.GenerateToken(good, 5)
	require.NoError(t, err)
	assert.Equal(t, http.StatusOK, authStatus(t, tok, ginmw.WithJWTIssuer("auth.example"), ginmw.WithJWTAudience("api.example")))
	assert.Equal(t, http.StatusUnauthorized, authStatus(t, tok, ginmw.WithJWTIssuer("evil.example")))
	assert.Equal(t, http.StatusUnauthorized, authStatus(t, tok, ginmw.WithJWTAudience("other.example")))
}

// Regression for review finding 8: short secrets are refused.
func TestSetJWTSecret_RejectsShortSecret(t *testing.T) {
	defer func() { _ = ginmw.SetJWTSecret(testJWTSecret) }()
	assert.Error(t, ginmw.SetJWTSecret("a"))
	_, err := ginmw.GenerateToken(&ginmw.Claims{}, 5)
	assert.Error(t, err, "a refused secret must leave the global unset")
	assert.Error(t, ginmw.SetJWTSecret("31-bytes-is-one-byte-too-short!"))
	assert.NoError(t, ginmw.SetJWTSecret("32-bytes-is-exactly-long-enough!"))
}

// Regression for review finding 8: the secret can live in instance config.
func TestAuthMiddleware_InstanceSecret(t *testing.T) {
	require.NoError(t, ginmw.SetJWTSecret(testJWTSecret))
	instance := []byte("instance-secret-that-is-32-bytes+")

	tok, err := ginmw.GenerateTokenWithSecret(&ginmw.Claims{Email: "a@example.com"}, 5, instance)
	require.NoError(t, err)
	assert.Equal(t, http.StatusOK, authStatus(t, tok, ginmw.WithJWTSecret(instance)))
	assert.Equal(t, http.StatusUnauthorized, authStatus(t, tok), "global secret must not verify an instance-signed token")

	globalTok, err := ginmw.GenerateToken(&ginmw.Claims{}, 5)
	require.NoError(t, err)
	assert.Equal(t, http.StatusUnauthorized, authStatus(t, globalTok, ginmw.WithJWTSecret(instance)))
	assert.Equal(t, http.StatusUnauthorized, authStatus(t, globalTok, ginmw.WithJWTSecret([]byte("short"))),
		"a short instance secret is treated as unset, not as a fallback to the global")

	_, err = ginmw.GenerateTokenWithSecret(&ginmw.Claims{}, 5, []byte("short"))
	assert.Error(t, err)
	_, err = ginmw.GenerateTokenWithSecret(&ginmw.Claims{}, 5, nil)
	assert.Error(t, err)
}

func TestAuthMiddleware_Leeway(t *testing.T) {
	require.NoError(t, ginmw.SetJWTSecret(testJWTSecret))
	claims := &ginmw.Claims{RegisteredClaims: jwt.RegisteredClaims{
		ExpiresAt: jwt.NewNumericDate(time.Now().Add(-10 * time.Second)),
	}}
	tok := signHS256(t, claims, testJWTSecret)
	assert.Equal(t, http.StatusUnauthorized, authStatus(t, tok))
	assert.Equal(t, http.StatusOK, authStatus(t, tok, ginmw.WithJWTLeeway(time.Minute)))
}

// A zero TenantID is omitted from the token payload (omitzero, not omitempty,
// which never omits a [16]byte UUID).
func TestClaims_ZeroTenantOmitted(t *testing.T) {
	b, err := json.Marshal(&ginmw.Claims{Email: "a@example.com"})
	require.NoError(t, err)
	assert.NotContains(t, string(b), "tenant_id")
}
