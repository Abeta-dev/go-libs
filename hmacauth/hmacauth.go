// SPDX-License-Identifier: MIT

package hmacauth

import (
	"bytes"
	"container/list"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	// DefaultTimestampHeader is the default HTTP header carrying the request timestamp
	// (Unix seconds or RFC3339).
	DefaultTimestampHeader = "X-Timestamp"
	// DefaultNonceHeader is the default HTTP header carrying the per-request unique nonce.
	DefaultNonceHeader = "X-Nonce"
	// DefaultSignatureHeader is the default HTTP header carrying the lowercase hex HMAC-SHA256 digest.
	DefaultSignatureHeader = "X-Signature"
	// DefaultMaxClockSkew is the default maximum allowed clock skew between client and server.
	DefaultMaxClockSkew = 5 * time.Minute
	// DefaultMaxBodyBytes is the default request body buffering limit (1 MiB).
	DefaultMaxBodyBytes int64 = 1 << 20
	// DefaultNonceTTL is the default sliding-window retention duration for NonceStore.
	DefaultNonceTTL = 10 * time.Minute
	// DefaultNonceMaxEntries is the default bounded capacity for NonceStore.
	DefaultNonceMaxEntries = 10000
)

// ErrMissingSecret is returned by NewMiddleware when Config.Secret is empty or whitespace-only.
var ErrMissingSecret = errors.New("hmacauth: secret is required")

var tailscaleCGNATPrefix = netip.MustParsePrefix("100.64.0.0/10")

// SignRequest computes the lowercase hex HMAC-SHA256 signature over the canonical
// signing payload:
//
//	METHOD\nPATH\nTIMESTAMP\nNONCE\nSHA256_HEX(body)
func SignRequest(secret, method, path, timestamp, nonce string, body []byte) string {
	return hex.EncodeToString(signBytes(secret, method, path, timestamp, nonce, body))
}

func signBytes(secret, method, path, timestamp, nonce string, body []byte) []byte {
	bodySum := sha256.Sum256(body)
	canonical := strings.ToUpper(strings.TrimSpace(method)) + "\n" +
		path + "\n" +
		timestamp + "\n" +
		nonce + "\n" +
		hex.EncodeToString(bodySum[:])

	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(canonical))
	return mac.Sum(nil)
}

// VerifySignature checks providedHex against the canonical HMAC-SHA256 digest using
// constant-time hmac.Equal comparison. Empty secrets, empty signatures, and invalid
// hex strings return false.
func VerifySignature(secret, method, path, timestamp, nonce string, body []byte, providedHex string) bool {
	if secret == "" {
		return false
	}
	trimmed := strings.TrimSpace(providedHex)
	if trimmed == "" {
		return false
	}
	provided, err := hex.DecodeString(trimmed)
	if err != nil {
		return false
	}
	expected := signBytes(secret, method, path, timestamp, nonce, body)
	return hmac.Equal(expected, provided)
}

type nonceEntry struct {
	nonce     string
	expiresAt time.Time
}

// NonceStore is a thread-safe bounded sliding-window anti-replay store.
type NonceStore struct {
	mu         sync.Mutex
	ttl        time.Duration
	maxEntries int
	entries    map[string]*list.Element
	order      *list.List
}

// NewNonceStore constructs a NonceStore with sliding-window ttl and bounded maxEntries.
// Non-positive values fall back to DefaultNonceTTL and DefaultNonceMaxEntries.
func NewNonceStore(ttl time.Duration, maxEntries int) *NonceStore {
	if ttl <= 0 {
		ttl = DefaultNonceTTL
	}
	if maxEntries <= 0 {
		maxEntries = DefaultNonceMaxEntries
	}
	return &NonceStore{
		ttl:        ttl,
		maxEntries: maxEntries,
		entries:    make(map[string]*list.Element),
		order:      list.New(),
	}
}

// CheckAndRemember prunes expired entries as of now, rejects empty or previously
// seen unexpired nonces (returning false), and remembers fresh nonces while
// bounding memory to maxEntries (evicting the oldest entries first).
func (s *NonceStore) CheckAndRemember(nonce string, now time.Time) bool {
	trimmed := strings.TrimSpace(nonce)
	if trimmed == "" {
		return false
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	for front := s.order.Front(); front != nil; {
		next := front.Next()
		entry := front.Value.(nonceEntry)
		if !now.Before(entry.expiresAt) {
			s.order.Remove(front)
			delete(s.entries, entry.nonce)
		} else {
			break
		}
		front = next
	}

	if _, exists := s.entries[trimmed]; exists {
		return false
	}

	for len(s.entries) >= s.maxEntries {
		oldest := s.order.Front()
		entry := oldest.Value.(nonceEntry)
		s.order.Remove(oldest)
		delete(s.entries, entry.nonce)
	}

	elem := s.order.PushBack(nonceEntry{
		nonce:     trimmed,
		expiresAt: now.Add(s.ttl),
	})
	s.entries[trimmed] = elem
	return true
}

// IsPrivateOrTailscaleIP reports whether ip belongs to loopback, RFC 1918 private,
// link-local, Tailscale CGNAT (100.64.0.0/10), or IPv6 ULA (fc00::/7) ranges.
// IPv4-mapped IPv6 addresses are unmapped prior to evaluation.
func IsPrivateOrTailscaleIP(ip netip.Addr) bool {
	if !ip.IsValid() {
		return false
	}
	ip = ip.Unmap()
	if ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() {
		return true
	}
	return tailscaleCGNATPrefix.Contains(ip)
}

// Config configures the HMAC authentication middleware.
type Config struct {
	// Secret is the shared HMAC-SHA256 signing key (required).
	Secret string
	// MaxClockSkew bounds the allowed delta between request timestamp and Now().
	// Defaults to DefaultMaxClockSkew (5 minutes).
	MaxClockSkew time.Duration
	// RequirePrivateNetwork rejects requests whose peer IP fails IsPrivateOrTailscaleIP.
	RequirePrivateNetwork bool
	// NonceStore tracks seen nonces to prevent replay attacks.
	// When nil, a default NonceStore with 2*MaxClockSkew TTL is created automatically.
	NonceStore *NonceStore
	// TimestampHeader overrides DefaultTimestampHeader ("X-Timestamp").
	TimestampHeader string
	// NonceHeader overrides DefaultNonceHeader ("X-Nonce").
	NonceHeader string
	// SignatureHeader overrides DefaultSignatureHeader ("X-Signature").
	SignatureHeader string
	// MaxBodyBytes caps request body buffering for signature verification.
	// Defaults to DefaultMaxBodyBytes (1 MiB).
	MaxBodyBytes int64
	// Now overrides time.Now for deterministic clock-skew and nonce-expiry testing.
	Now func() time.Time
}

// NewMiddleware constructs a standard net/http middleware that optionally enforces
// private/Tailscale peer IPs, validates timestamp clock skew, buffers and restores
// r.Body up to MaxBodyBytes, verifies the canonical HMAC-SHA256 signature against
// r.URL.Path, and enforces anti-replay via NonceStore.
func NewMiddleware(cfg Config) (func(http.Handler) http.Handler, error) {
	cfg, err := normalizeConfig(cfg)
	if err != nil {
		return nil, err
	}

	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if cfg.RequirePrivateNetwork && !isAllowedPeer(r.RemoteAddr) {
				writeJSONError(w, http.StatusForbidden, "FORBIDDEN_NETWORK", "peer address is not on a private or Tailscale network")
				return
			}

			tsRaw := strings.TrimSpace(r.Header.Get(cfg.TimestampHeader))
			nonce := strings.TrimSpace(r.Header.Get(cfg.NonceHeader))
			sig := strings.TrimSpace(r.Header.Get(cfg.SignatureHeader))
			if tsRaw == "" || nonce == "" || sig == "" {
				writeJSONError(w, http.StatusUnauthorized, "MISSING_AUTH_HEADERS", "missing required HMAC authentication headers")
				return
			}

			now := cfg.Now().UTC()
			if !withinClockSkew(tsRaw, now, cfg.MaxClockSkew) {
				writeJSONError(w, http.StatusUnauthorized, "TIMESTAMP_SKEW", "request timestamp is invalid or outside allowed clock skew")
				return
			}

			body, status, code, msg := bufferAndRestoreBody(r, cfg.MaxBodyBytes)
			if status != 0 {
				writeJSONError(w, status, code, msg)
				return
			}

			if !VerifySignature(cfg.Secret, r.Method, r.URL.Path, tsRaw, nonce, body, sig) {
				writeJSONError(w, http.StatusUnauthorized, "INVALID_SIGNATURE", "invalid HMAC request signature")
				return
			}

			if !cfg.NonceStore.CheckAndRemember(nonce, now) {
				writeJSONError(w, http.StatusUnauthorized, "NONCE_REPLAY", "replayed request nonce")
				return
			}

			next.ServeHTTP(w, r)
		})
	}, nil
}

func normalizeConfig(cfg Config) (Config, error) {
	if strings.TrimSpace(cfg.Secret) == "" {
		return cfg, ErrMissingSecret
	}
	if cfg.MaxClockSkew <= 0 {
		cfg.MaxClockSkew = DefaultMaxClockSkew
	}
	if strings.TrimSpace(cfg.TimestampHeader) == "" {
		cfg.TimestampHeader = DefaultTimestampHeader
	}
	if strings.TrimSpace(cfg.NonceHeader) == "" {
		cfg.NonceHeader = DefaultNonceHeader
	}
	if strings.TrimSpace(cfg.SignatureHeader) == "" {
		cfg.SignatureHeader = DefaultSignatureHeader
	}
	if cfg.MaxBodyBytes <= 0 {
		cfg.MaxBodyBytes = DefaultMaxBodyBytes
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.NonceStore == nil {
		cfg.NonceStore = NewNonceStore(cfg.MaxClockSkew*2, DefaultNonceMaxEntries)
	}
	return cfg, nil
}

func isAllowedPeer(remoteAddr string) bool {
	host := strings.TrimSpace(remoteAddr)
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	ip, err := netip.ParseAddr(host)
	return err == nil && IsPrivateOrTailscaleIP(ip)
}

func withinClockSkew(raw string, now time.Time, maxSkew time.Duration) bool {
	ts, ok := parseTimestamp(raw)
	if !ok {
		return false
	}
	delta := now.Sub(ts)
	if delta < 0 {
		delta = -delta
	}
	return delta <= maxSkew
}

func parseTimestamp(raw string) (time.Time, bool) {
	if sec, err := strconv.ParseInt(raw, 10, 64); err == nil {
		return time.Unix(sec, 0).UTC(), true
	}
	if t, err := time.Parse(time.RFC3339Nano, raw); err == nil {
		return t.UTC(), true
	}
	return time.Time{}, false
}

func bufferAndRestoreBody(r *http.Request, maxBytes int64) (body []byte, status int, code, msg string) {
	if r.Body == nil {
		return nil, 0, "", ""
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, maxBytes+1))
	_ = r.Body.Close()
	if err != nil {
		return nil, http.StatusBadRequest, "BODY_READ_ERROR", "failed to read request body"
	}
	if int64(len(body)) > maxBytes {
		return nil, http.StatusRequestEntityTooLarge, "BODY_TOO_LARGE", "request body exceeds maximum allowed size"
	}
	r.Body = io.NopCloser(bytes.NewReader(body))
	return body, 0, "", ""
}

func writeJSONError(w http.ResponseWriter, status int, code, msg string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{
		"error": msg,
		"code":  code,
	})
}
