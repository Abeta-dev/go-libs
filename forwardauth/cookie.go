// SPDX-License-Identifier: MIT

package forwardauth

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"
)

type wireSession struct {
	JTI     string `json:"jti"`
	Subject string `json:"sub"`
	Email   string `json:"email,omitempty"`
	Role    string `json:"role,omitempty"`
	Iat     int64  `json:"iat"`
	Exp     int64  `json:"exp"`
}

// Sign validates and signs s into an HMAC-SHA256 cookie value using the primary secret.
func (h *Handler) Sign(s Session) (string, error) {
	if h == nil {
		return "", ErrHandlerClosed
	}
	h.mu.RLock()
	defer h.mu.RUnlock()
	if h.closed || len(h.secrets) == 0 {
		return "", ErrHandlerClosed
	}
	val, _, err := h.signSessionLocked(s, h.nowFn().UTC())
	return val, err
}

// SetCookie signs s and writes the configured SSO session cookie onto w with
// Cache-Control: no-store, X-Content-Type-Options: nosniff, and all enforced CookieConfig attributes.
func (h *Handler) SetCookie(w http.ResponseWriter, s Session) error {
	if h == nil {
		return ErrHandlerClosed
	}
	if w == nil {
		return ErrNilResponseWriter
	}
	now := h.nowFn().UTC()
	if now.IsZero() || now.UnixMilli() <= 0 {
		return ErrInvalidSession
	}
	h.mu.RLock()
	if h.closed || len(h.secrets) == 0 {
		h.mu.RUnlock()
		return ErrHandlerClosed
	}
	value, exp, err := h.signSessionLocked(s, now)
	h.mu.RUnlock()
	if err != nil {
		return err
	}

	remaining := exp.Sub(now)
	if remaining <= 0 {
		return ErrInvalidSession
	}
	maxAge := clampMaxAgeSeconds(remaining)

	setAuthResponseSecurityHeaders(w)
	http.SetCookie(w, h.buildHTTPCookie(value, exp, maxAge))
	return nil
}

func clampMaxAgeSeconds(remaining time.Duration) int {
	secs := int64(remaining / time.Second)
	if secs < 1 {
		return 1
	}
	if secs > math.MaxInt32 {
		return math.MaxInt32
	}
	return int(secs)
}

// ClearCookie expires the configured SSO session cookie on w using the exact
// Name, Path, Domain, Secure, HttpOnly, and SameSite attributes so browsers
// reliably delete __Host- cookies, and sets Cache-Control: no-store and
// X-Content-Type-Options: nosniff.
func (h *Handler) ClearCookie(w http.ResponseWriter) {
	if h == nil || w == nil {
		return
	}
	setAuthResponseSecurityHeaders(w)
	http.SetCookie(w, h.buildHTTPCookie("", time.Unix(0, 0).UTC(), -1))
}

func (h *Handler) buildHTTPCookie(value string, exp time.Time, maxAge int) *http.Cookie {
	//nolint:gosec // G124: Secure, HttpOnly, and SameSite attributes are validated and enforced in resolveCookieConfig
	return &http.Cookie{
		Name:     h.cookie.Name,
		Value:    value,
		Path:     h.cookie.Path,
		Domain:   h.cookie.Domain,
		Expires:  exp,
		MaxAge:   maxAge,
		Secure:   h.cookie.Secure,
		HttpOnly: h.cookie.HttpOnly,
		SameSite: h.cookie.SameSite,
	}
}

// Verify authenticates a cookie value against the primary and rotated secrets,
// rejects CR/LF, control, BiDi, or invalid UTF-8 characters in claims, and validates iat/exp bounds.
func (h *Handler) Verify(cookieValue string) (Session, error) {
	if h == nil {
		return Session{}, ErrHandlerClosed
	}
	raw, err := h.authenticateCookieValue(cookieValue)
	if err != nil {
		return Session{}, err
	}
	defer clear(raw)

	var wire wireSession
	if err := json.Unmarshal(raw, &wire); err != nil {
		return Session{}, ErrInvalidCookie
	}
	return h.validateWireSession(wire)
}

func (h *Handler) signSessionLocked(s Session, now time.Time) (string, time.Time, error) {
	if hasUnsafeString(s.Subject) || hasUnsafeString(s.Email) || hasUnsafeString(s.Role) || hasUnsafeString(s.JTI) {
		return "", time.Time{}, ErrInvalidSession
	}
	sub := strings.TrimSpace(s.Subject)
	if sub == "" {
		return "", time.Time{}, ErrInvalidSession
	}

	iat := s.IssuedAt.UTC()
	if s.IssuedAt.IsZero() {
		iat = now
	}
	exp := s.ExpiresAt.UTC()
	if s.ExpiresAt.IsZero() {
		exp = iat.Add(h.cookie.TTL)
	}
	iatMs := iat.UnixMilli()
	expMs := exp.UnixMilli()
	if iat.IsZero() || iatMs <= 0 || expMs <= iatMs {
		return "", time.Time{}, ErrInvalidSession
	}

	jti := strings.TrimSpace(s.JTI)
	if jti == "" {
		var err error
		jti, err = newSessionJTI(h.randReader)
		if err != nil {
			return "", time.Time{}, err
		}
	}

	raw, err := h.marshalFn(wireSession{
		JTI:     jti,
		Subject: sub,
		Email:   strings.TrimSpace(s.Email),
		Role:    strings.TrimSpace(s.Role),
		Iat:     iatMs,
		Exp:     expMs,
	})
	if err != nil {
		return "", time.Time{}, fmt.Errorf("forwardauth: marshal session failed: %w", err)
	}
	defer clear(raw)

	body := base64.RawURLEncoding.EncodeToString(raw)
	tag := computeCookieMAC(h.secrets[0], h.domain, h.cookie.Name, body)
	encoded := body + "." + base64.RawURLEncoding.EncodeToString(tag[:])
	if len(encoded) > MaxCookieLength {
		return "", time.Time{}, ErrInvalidSession
	}
	return encoded, time.UnixMilli(expMs).UTC(), nil
}

func (h *Handler) authenticateCookieValue(cookieValue string) ([]byte, error) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	if h.closed || len(h.secrets) == 0 {
		return nil, ErrHandlerClosed
	}
	if cookieValue == "" || len(cookieValue) > MaxCookieLength || hasControlChar(cookieValue) {
		return nil, ErrInvalidCookie
	}
	body, tagB64, ok := strings.Cut(cookieValue, ".")
	if !ok || body == "" || tagB64 == "" || strings.Contains(tagB64, ".") {
		return nil, ErrInvalidCookie
	}
	if len(tagB64) != base64.RawURLEncoding.EncodedLen(sha256.Size) {
		return nil, ErrInvalidCookie
	}
	providedTag, err := base64.RawURLEncoding.Strict().DecodeString(tagB64)
	if err != nil {
		return nil, ErrInvalidCookie
	}
	if !h.matchesAnyKeyLocked(body, providedTag) {
		return nil, ErrInvalidCookie
	}
	raw, err := base64.RawURLEncoding.Strict().DecodeString(body)
	if err != nil {
		return nil, ErrInvalidCookie
	}
	return raw, nil
}

func (h *Handler) matchesAnyKeyLocked(body string, providedTag []byte) bool {
	matched := 0
	for _, key := range h.secrets {
		expected := computeCookieMAC(key, h.domain, h.cookie.Name, body)
		if hmac.Equal(expected[:], providedTag) {
			matched = 1
		}
	}
	return matched == 1
}

func (h *Handler) validateWireSession(wire wireSession) (Session, error) {
	if wire.JTI == "" || strings.TrimSpace(wire.JTI) != wire.JTI ||
		wire.Subject == "" || strings.TrimSpace(wire.Subject) != wire.Subject ||
		wire.Iat <= 0 || wire.Exp <= wire.Iat {
		return Session{}, ErrInvalidCookie
	}
	if hasUnsafeString(wire.JTI) || hasUnsafeString(wire.Subject) || hasUnsafeString(wire.Email) || hasUnsafeString(wire.Role) {
		return Session{}, ErrInvalidCookie
	}
	now := h.nowFn().UTC()
	if now.IsZero() || now.UnixMilli() <= 0 {
		return Session{}, ErrInvalidCookie
	}
	iat := time.UnixMilli(wire.Iat).UTC()
	exp := time.UnixMilli(wire.Exp).UTC()
	if iat.After(now.Add(h.clockSkew)) {
		return Session{}, ErrInvalidCookie
	}
	if !exp.After(now.Add(-h.clockSkew)) {
		return Session{}, ErrExpiredCookie
	}
	return Session{
		JTI:       wire.JTI,
		Subject:   wire.Subject,
		Email:     wire.Email,
		Role:      wire.Role,
		IssuedAt:  iat,
		ExpiresAt: exp,
	}, nil
}

func resolveCookieConfig(cfg CookieConfig) (CookieConfig, error) {
	if cfg == (CookieConfig{}) {
		return DefaultCookieConfig(), nil
	}
	if cfg.Name == "" {
		cfg.Name = DefaultCookieName
	}
	if !isHTTPToken(cfg.Name) {
		return CookieConfig{}, fmt.Errorf("%w: invalid cookie name", ErrInvalidCookieConfig)
	}
	if cfg.TTL == 0 {
		cfg.TTL = DefaultCookieTTL
	}
	if cfg.TTL < 0 {
		return CookieConfig{}, fmt.Errorf("%w: TTL must be positive", ErrInvalidCookieConfig)
	}
	if !isValidCookiePathDomain(cfg.Path, cfg.Domain) {
		return CookieConfig{}, fmt.Errorf("%w: invalid path or domain", ErrInvalidCookieConfig)
	}
	if isHostPrefixCookie(cfg.Name) {
		return validateHostPrefixCookie(cfg)
	}
	return validateNonHostCookie(cfg)
}

func isValidCookiePathDomain(path, domain string) bool {
	if hasControlChar(path) || strings.Contains(path, ";") {
		return false
	}
	if hasControlChar(domain) || strings.ContainsAny(domain, "; \t") {
		return false
	}
	return true
}

func validateHostPrefixCookie(cfg CookieConfig) (CookieConfig, error) {
	if !cfg.Secure || !cfg.HttpOnly || cfg.Path != "/" || cfg.Domain != "" {
		return CookieConfig{}, fmt.Errorf("%w: __Host- cookies require Secure=true, HttpOnly=true, Path=\"/\", and Domain=\"\"", ErrInvalidCookieConfig)
	}
	if cfg.SameSite != http.SameSiteLaxMode && cfg.SameSite != http.SameSiteStrictMode {
		return CookieConfig{}, fmt.Errorf("%w: __Host- cookies require SameSite Lax or Strict", ErrInvalidCookieConfig)
	}
	return cfg, nil
}

func validateNonHostCookie(cfg CookieConfig) (CookieConfig, error) {
	if cfg.Path == "" {
		cfg.Path = DefaultCookiePath
	}
	if !strings.HasPrefix(cfg.Path, "/") {
		return CookieConfig{}, fmt.Errorf("%w: cookie Path must start with /", ErrInvalidCookieConfig)
	}
	if cfg.SameSite == 0 || cfg.SameSite == http.SameSiteDefaultMode {
		cfg.SameSite = http.SameSiteLaxMode
	}
	if isSecurePrefixCookie(cfg.Name) && !cfg.Secure {
		return CookieConfig{}, fmt.Errorf("%w: __Secure- cookies require Secure=true", ErrInvalidCookieConfig)
	}
	if cfg.SameSite == http.SameSiteNoneMode && !cfg.Secure {
		return CookieConfig{}, fmt.Errorf("%w: SameSite=None requires Secure=true", ErrInvalidCookieConfig)
	}
	if cfg.SameSite != http.SameSiteLaxMode && cfg.SameSite != http.SameSiteStrictMode && cfg.SameSite != http.SameSiteNoneMode {
		return CookieConfig{}, fmt.Errorf("%w: unsupported SameSite mode", ErrInvalidCookieConfig)
	}
	return cfg, nil
}

func isHostPrefixCookie(name string) bool {
	return len(name) >= 7 && strings.EqualFold(name[:7], "__host-")
}

func isSecurePrefixCookie(name string) bool {
	return len(name) >= 9 && strings.EqualFold(name[:9], "__secure-")
}

func computeCookieMAC(secret []byte, domain, cookieName, body string) [sha256.Size]byte {
	mac := hmac.New(sha256.New, secret)
	var lenBuf [20]byte
	_, _ = mac.Write(strconv.AppendInt(lenBuf[:0], int64(len(domain)), 10))
	_, _ = mac.Write([]byte{'/'})
	_, _ = mac.Write([]byte(domain))
	_, _ = mac.Write([]byte{'/'})
	_, _ = mac.Write(strconv.AppendInt(lenBuf[:0], int64(len(cookieName)), 10))
	_, _ = mac.Write([]byte{'/'})
	_, _ = mac.Write([]byte(cookieName))
	_, _ = mac.Write([]byte{'.'})
	_, _ = mac.Write([]byte(body))
	var sum [sha256.Size]byte
	mac.Sum(sum[:0])
	return sum
}

func newSessionJTI(r io.Reader) (string, error) {
	var raw [sessionJTIBytes]byte
	if _, err := io.ReadFull(r, raw[:]); err != nil {
		return "", fmt.Errorf("forwardauth: session jti generation failed: %w", err)
	}
	return hex.EncodeToString(raw[:]), nil
}

func cloneSecretSet(primary []byte, previous [][]byte) ([][]byte, error) {
	if isWeakSecret(primary) {
		return nil, ErrWeakSecret
	}
	out := make([][]byte, 0, 1+len(previous))
	first := make([]byte, len(primary))
	copy(first, primary)
	out = append(out, first)
	for _, k := range previous {
		if isWeakSecret(k) {
			zeroizeSecretSet(out)
			return nil, ErrWeakSecret
		}
		dup := make([]byte, len(k))
		copy(dup, k)
		out = append(out, dup)
	}
	return out, nil
}

func isWeakSecret(b []byte) bool {
	if len(b) < MinSecretLength || len(bytes.TrimSpace(b)) == 0 {
		return true
	}
	var acc byte
	for _, v := range b {
		acc |= v
	}
	return acc == 0
}

func zeroizeSecretSet(keys [][]byte) {
	for i := range keys {
		clear(keys[i])
		keys[i] = nil
	}
}

func isHTTPToken(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if !isTokenByte(s[i]) {
			return false
		}
	}
	return true
}

func isTokenByte(c byte) bool {
	if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') {
		return true
	}
	switch c {
	case '!', '#', '$', '%', '&', '\'', '*', '+', '-', '.', '^', '_', '`', '|', '~':
		return true
	default:
		return false
	}
}

func hasControlChar(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] == 0x7f {
			return true
		}
	}
	return false
}
