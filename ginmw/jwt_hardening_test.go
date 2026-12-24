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

func TestAuthMiddleware_HardeningEdgeCases(t *testing.T) {
	require.NoError(t, ginmw.SetJWTSecret(testJWTSecret))
	validTok, err := ginmw.GenerateToken(&ginmw.Claims{Email: "a@example.com"}, 5)
	require.NoError(t, err)

	// 1. WithJWTSecret(nil), empty []byte{}, and all-zero 32-byte slice must fail
	//    closed (401) and NEVER fall back to the global secret.
	for _, badSecret := range [][]byte{nil, {}, make([]byte, ginmw.MinJWTSecretBytes)} {
		r := gin.New()
		r.Use(ginmw.AuthMiddleware(nil, ginmw.WithJWTSecret(badSecret)))
		r.GET("/test", func(c *gin.Context) { c.Status(http.StatusOK) })
		req := httptest.NewRequest(http.MethodGet, "/test", nil)
		req.Header.Set("Authorization", "Bearer "+validTok)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		assert.Equal(t, http.StatusUnauthorized, w.Code)
		assert.Equal(t, "nosniff", w.Header().Get("X-Content-Type-Options"))
		assert.NotContains(t, w.Body.String(), "uninitialized")
	}

	// All-zero 32-byte secret is rejected by SetJWTSecret and GenerateTokenWithSecret too.
	assert.Error(t, ginmw.SetJWTSecret(string(make([]byte, ginmw.MinJWTSecretBytes))))
	require.NoError(t, ginmw.SetJWTSecret(testJWTSecret))
	_, err = ginmw.GenerateTokenWithSecret(&ginmw.Claims{}, 5, make([]byte, ginmw.MinJWTSecretBytes))
	assert.Error(t, err)

	// Non-canonical base64url trailing bits are rejected via jwt.WithStrictDecoding().
	// HS256 signatures are 32 bytes (43 raw base64url chars; last char has 2 low padding bits).
	// Flipping bit 0 of the 43rd char alters only the unused padding bits.
	lastIdx := len(validTok) - 1
	const b64Alphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_"
	pos := 0
	for i := range len(b64Alphabet) {
		if b64Alphabet[i] == validTok[lastIdx] {
			pos = i
			break
		}
	}
	nonCanonical := validTok[:lastIdx] + string(b64Alphabet[pos^1])
	assert.Equal(t, http.StatusUnauthorized, authStatus(t, nonCanonical))

	// Nil claims must return an error instead of panicking.
	_, err = ginmw.GenerateToken(nil, 5)
	assert.Error(t, err)
	_, err = ginmw.GenerateTokenWithSecret(nil, 5, []byte(testJWTSecret))
	assert.Error(t, err)

	// Nil *Claims receiver safety.
	var nilClaims *ginmw.Claims
	assert.Equal(t, "", nilClaims.PrimaryRole())
	assert.False(t, nilClaims.HasRole("admin"))

	// 2. Empty/whitespace issuer or audience, and negative/unbounded leeway fail closed.
	for _, opt := range []ginmw.AuthOption{
		ginmw.WithJWTIssuer(""),
		ginmw.WithJWTIssuer("   "),
		ginmw.WithJWTAudience(""),
		ginmw.WithJWTAudience("   "),
		ginmw.WithJWTLeeway(-time.Second),
		ginmw.WithJWTLeeway(2 * time.Hour),
	} {
		assert.Equal(t, http.StatusUnauthorized, authStatus(t, validTok, opt))
	}

	// 3. Future iat beyond leeway is rejected; within leeway is accepted.
	futureIat := signHS256(t, &ginmw.Claims{RegisteredClaims: jwt.RegisteredClaims{
		ExpiresAt: jwt.NewNumericDate(time.Now().Add(10 * time.Minute)),
		IssuedAt:  jwt.NewNumericDate(time.Now().Add(30 * time.Second)),
	}}, testJWTSecret)
	assert.Equal(t, http.StatusUnauthorized, authStatus(t, futureIat))
	assert.Equal(t, http.StatusOK, authStatus(t, futureIat, ginmw.WithJWTLeeway(time.Minute)))

	// 4. Oversized token (> 8 KiB) rejected immediately with 401 + nosniff.
	oversized := "eyJhbGciOiJIUzI1NiJ9." + string(make([]byte, 9000)) + ".sig"
	rBig := gin.New()
	rBig.Use(ginmw.AuthMiddleware())
	rBig.GET("/test", func(c *gin.Context) { c.Status(http.StatusOK) })
	reqBig := httptest.NewRequest(http.MethodGet, "/test", nil)
	reqBig.Header.Set("Authorization", "Bearer "+oversized)
	wBig := httptest.NewRecorder()
	rBig.ServeHTTP(wBig, reqBig)
	assert.Equal(t, http.StatusUnauthorized, wBig.Code)
	assert.Equal(t, "nosniff", wBig.Header().Get("X-Content-Type-Options"))
	assert.Contains(t, wBig.Body.String(), "TOKEN_EXPIRED")

	// 5. Duplicate Authorization headers, whitespace-only Bearer, multi-token Bearer,
	//    and duplicate ?token= query params fail closed.
	rQ := gin.New()
	rQ.Use(ginmw.AuthMiddleware(ginmw.WithAllowQueryToken()))
	rQ.GET("/test", func(c *gin.Context) { c.Status(http.StatusOK) })

	// Duplicate Authorization headers (even with valid ?token=) -> 401
	reqDupAuth := httptest.NewRequest(http.MethodGet, "/test?token="+validTok, nil)
	reqDupAuth.Header.Add("Authorization", "Bearer "+validTok)
	reqDupAuth.Header.Add("Authorization", "Bearer "+validTok)
	wDupAuth := httptest.NewRecorder()
	rQ.ServeHTTP(wDupAuth, reqDupAuth)
	assert.Equal(t, http.StatusUnauthorized, wDupAuth.Code)

	// Explicit empty Bearer header must not fall through to ?token=
	for _, hdr := range []string{"Bearer", "Bearer   "} {
		reqEmpty := httptest.NewRequest(http.MethodGet, "/test?token="+validTok, nil)
		reqEmpty.Header.Set("Authorization", hdr)
		wEmpty := httptest.NewRecorder()
		rQ.ServeHTTP(wEmpty, reqEmpty)
		assert.Equal(t, http.StatusUnauthorized, wEmpty.Code, hdr)
		assert.Contains(t, wEmpty.Body.String(), "UNAUTHORIZED")
	}

	// Multi-token Bearer header -> 401 TOKEN_EXPIRED
	reqMultiTok := httptest.NewRequest(http.MethodGet, "/test", nil)
	reqMultiTok.Header.Set("Authorization", "Bearer "+validTok+" extra")
	wMultiTok := httptest.NewRecorder()
	rQ.ServeHTTP(wMultiTok, reqMultiTok)
	assert.Equal(t, http.StatusUnauthorized, wMultiTok.Code)
	assert.Contains(t, wMultiTok.Body.String(), "TOKEN_EXPIRED")

	// Duplicate ?token= query params -> 401 TOKEN_EXPIRED
	reqDupQ := httptest.NewRequest(http.MethodGet, "/test?token="+validTok+"&token=other", nil)
	wDupQ := httptest.NewRecorder()
	rQ.ServeHTTP(wDupQ, reqDupQ)
	assert.Equal(t, http.StatusUnauthorized, wDupQ.Code)
	assert.Contains(t, wDupQ.Body.String(), "TOKEN_EXPIRED")

	// Empty ?token= query param -> 401 UNAUTHORIZED
	reqEmptyQ := httptest.NewRequest(http.MethodGet, "/test?token=+", nil)
	wEmptyQ := httptest.NewRecorder()
	rQ.ServeHTTP(wEmptyQ, reqEmptyQ)
	assert.Equal(t, http.StatusUnauthorized, wEmptyQ.Code)
	assert.Contains(t, wEmptyQ.Body.String(), "UNAUTHORIZED")

	// Extra surrounding spaces in valid Bearer header still work
	reqSpaced := httptest.NewRequest(http.MethodGet, "/test", nil)
	reqSpaced.Header.Set("Authorization", "  Bearer   "+validTok+"  ")
	wSpaced := httptest.NewRecorder()
	rQ.ServeHTTP(wSpaced, reqSpaced)
	assert.Equal(t, http.StatusOK, wSpaced.Code)
}
