// SPDX-License-Identifier: MIT

package hmacauth

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net"
	"net/http"
	"net/netip"
	"net/url"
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
	// MaxNonceLength caps nonce byte length to prevent unbounded memory growth in NonceStore.
	MaxNonceLength = 256
)

// ErrMissingSecret is returned by NewMiddleware when Config.Secret is empty or whitespace-only.
var ErrMissingSecret = errors.New("hmacauth: secret is required")

// Errors returned by NonceStore.Check.
var (
	// ErrNonceReplay reports an empty or already-seen unexpired nonce.
	ErrNonceReplay = errors.New("hmacauth: replayed nonce")
	// ErrNonceStoreFull reports that the store holds maxEntries unexpired
	// nonces. The store refuses new nonces rather than evicting live ones,
	// which would re-open the replay window for the evicted nonces.
	ErrNonceStoreFull = errors.New("hmacauth: nonce store is full")
	// ErrInvalidNonce reports a nonce exceeding MaxNonceLength or containing
	// forbidden control characters (CR, LF, or NUL).
	ErrInvalidNonce = errors.New("hmacauth: invalid nonce")
)

// ReplayGuard records nonces and rejects replays. Implement it with a shared
// store (for example Redis SET NX with a TTL) when several instances verify
// the same clients; *NonceStore is the in-process implementation.
type ReplayGuard interface {
	// Check returns nil and remembers nonce if it is new, ErrNonceReplay if it
	// was seen within the window, or another error if it cannot be recorded.
	Check(nonce string, now time.Time) error
}

var (
	tailscaleCGNATPrefix = netip.MustParsePrefix("100.64.0.0/10")
	newlineByte          = []byte{'\n'}
)

type canonicalInput struct {
	method       string
	path         string
	rawQuery     string
	includeQuery bool
	timestamp    string
	nonce        string
	body         []byte
}

type errorResponse struct {
	Error string `json:"error"`
	Code  string `json:"code"`
}

type authHeaders struct {
	timestamp string
	nonce     string
	signature string
}

type authFailure struct {
	status int
	code   string
	msg    string
}

// SignRequest computes the lowercase hex HMAC-SHA256 signature over the
// path-only canonical signing payload:
//
//	METHOD\nPATH\nTIMESTAMP\nNONCE\nSHA256_HEX(body)
//
// It covers neither the host nor the query string. NewMiddleware rejects it
// unless Config.AllowLegacySignatures is set, and then only for requests
// without a query string. New clients should use SignHTTPRequest (or
// SignCanonicalRequest), which NewMiddleware accepts by default.
func SignRequest(secret, method, path, timestamp, nonce string, body []byte) string {
	sum := computeMAC(secret, canonicalInput{
		method:    method,
		path:      path,
		timestamp: timestamp,
		nonce:     nonce,
		body:      body,
	})
	return hex.EncodeToString(sum[:])
}

// SignRequestWithQuery computes the lowercase hex HMAC-SHA256 signature over
// the canonical signing payload that also covers the query string:
//
//	METHOD\nPATH\nCANONICAL_QUERY\nTIMESTAMP\nNONCE\nSHA256_HEX(body)
//
// PATH should be the URL-escaped request path (r.URL.EscapedPath()).
// CANONICAL_QUERY is rawQuery parsed and re-encoded with keys sorted (see
// CanonicalQuery), so parameter order does not matter while repeated-key value
// order and every parameter/value are preserved and signed.
//
// It does not cover the host, so NewMiddleware rejects it unless
// Config.AllowLegacySignatures is set. New clients should use SignHTTPRequest
// (or SignCanonicalRequest), which NewMiddleware accepts by default.
func SignRequestWithQuery(secret, method, path, rawQuery, timestamp, nonce string, body []byte) string {
	sum := computeMAC(secret, canonicalInput{
		method:       method,
		path:         path,
		rawQuery:     rawQuery,
		includeQuery: true,
		timestamp:    timestamp,
		nonce:        nonce,
		body:         body,
	})
	return hex.EncodeToString(sum[:])
}

// CanonicalQuery returns rawQuery with its parameters sorted by key and
// re-encoded. Unparseable queries are returned unchanged.
func CanonicalQuery(rawQuery string) string {
	if rawQuery == "" {
		return ""
	}
	v, err := url.ParseQuery(rawQuery)
	if err != nil {
		return rawQuery
	}
	return v.Encode()
}

func hasCanonicalControl(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] == '\n' || s[i] == '\r' || s[i] == 0 {
			return true
		}
	}
	return false
}

func (in canonicalInput) hasInvalidFields() bool {
	if hasCanonicalControl(in.method) ||
		hasCanonicalControl(in.path) ||
		hasCanonicalControl(in.timestamp) ||
		hasCanonicalControl(in.nonce) {
		return true
	}
	return in.includeQuery && hasCanonicalControl(in.rawQuery)
}

func normalizedMethod(method string) string {
	trimmed := strings.TrimSpace(method)
	for i := 0; i < len(trimmed); i++ {
		c := trimmed[i]
		if (c >= 'a' && c <= 'z') || c >= 0x80 {
			return strings.ToUpper(trimmed)
		}
	}
	return trimmed
}

func computeMAC(secret string, in canonicalInput) [sha256.Size]byte {
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = io.WriteString(mac, normalizedMethod(in.method))
	_, _ = mac.Write(newlineByte)
	_, _ = io.WriteString(mac, in.path)
	_, _ = mac.Write(newlineByte)
	if in.includeQuery {
		_, _ = io.WriteString(mac, CanonicalQuery(in.rawQuery))
		_, _ = mac.Write(newlineByte)
	}
	_, _ = io.WriteString(mac, in.timestamp)
	_, _ = mac.Write(newlineByte)
	_, _ = io.WriteString(mac, in.nonce)
	_, _ = mac.Write(newlineByte)

	bodySum := sha256.Sum256(in.body)
	var bodyHex [sha256.Size * 2]byte
	hex.Encode(bodyHex[:], bodySum[:])
	_, _ = mac.Write(bodyHex[:])

	var out [sha256.Size]byte
	mac.Sum(out[:0])
	return out
}

// VerifySignature checks providedHex against the path-only canonical
// HMAC-SHA256 digest (see SignRequest) using constant-time hmac.Equal
// comparison. Empty secrets, fields containing CR/LF/NUL delimiters, empty
// signatures, and invalid hex strings return false.
func VerifySignature(secret, method, path, timestamp, nonce string, body []byte, providedHex string) bool {
	return verifyCanonical(secret, canonicalInput{
		method:    method,
		path:      path,
		timestamp: timestamp,
		nonce:     nonce,
		body:      body,
	}, providedHex)
}

// VerifySignatureWithQuery checks providedHex against the query-covering
// canonical digest (see SignRequestWithQuery) in constant time. Empty secrets,
// fields containing CR/LF/NUL delimiters, and malformed signatures return false.
func VerifySignatureWithQuery(secret, method, path, rawQuery, timestamp, nonce string, body []byte, providedHex string) bool {
	return verifyCanonical(secret, canonicalInput{
		method:       method,
		path:         path,
		rawQuery:     rawQuery,
		includeQuery: true,
		timestamp:    timestamp,
		nonce:        nonce,
		body:         body,
	}, providedHex)
}

func verifyCanonical(secret string, in canonicalInput, providedHex string) bool {
	if secret == "" || in.hasInvalidFields() {
		return false
	}
	provided, ok := decodeSignature(providedHex)
	if !ok {
		return false
	}
	expected := computeMAC(secret, in)
	return hmac.Equal(expected[:], provided[:])
}

type nonceEntry struct {
	nonce     string
	expiresAt time.Time
}

// NonceStore is a thread-safe bounded sliding-window anti-replay store.
// A zero-value NonceStore initializes lazily with DefaultNonceTTL and
// DefaultNonceMaxEntries.
type NonceStore struct {
	mu         sync.Mutex
	ttl        time.Duration
	maxEntries int
	entries    map[string]struct{}
	heap       []nonceEntry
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
		entries:    make(map[string]struct{}),
	}
}

// CheckAndRemember reports whether nonce was accepted: it returns true and
// remembers nonce when Check returns nil, and false for an empty, invalid,
// replayed, or unrecordable nonce.
func (s *NonceStore) CheckAndRemember(nonce string, now time.Time) bool {
	return s.Check(nonce, now) == nil
}

// Check prunes expired entries as of now and remembers a fresh nonce. It
// returns ErrNonceReplay for an empty or previously seen unexpired nonce,
// ErrInvalidNonce for nonces exceeding MaxNonceLength or containing CR/LF/NUL,
// and ErrNonceStoreFull when maxEntries unexpired nonces are already held: live
// nonces are never evicted, because that would let them be replayed.
func (s *NonceStore) Check(nonce string, now time.Time) error {
	if s == nil {
		return ErrNonceStoreFull
	}
	trimmed := strings.TrimSpace(nonce)
	if trimmed == "" {
		return ErrNonceReplay
	}
	if len(trimmed) > MaxNonceLength || hasCanonicalControl(trimmed) {
		return ErrInvalidNonce
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if s.entries == nil {
		s.ttl = DefaultNonceTTL
		s.maxEntries = DefaultNonceMaxEntries
		s.entries = make(map[string]struct{})
	}

	for len(s.heap) > 0 && !now.Before(s.heap[0].expiresAt) {
		s.popMin()
	}

	if _, exists := s.entries[trimmed]; exists {
		return ErrNonceReplay
	}
	if len(s.entries) >= s.maxEntries {
		return ErrNonceStoreFull
	}

	s.push(nonceEntry{
		nonce:     trimmed,
		expiresAt: now.Add(s.ttl),
	})
	return nil
}

func (s *NonceStore) push(entry nonceEntry) {
	idx := len(s.heap)
	s.heap = append(s.heap, entry)
	s.entries[entry.nonce] = struct{}{}
	s.siftUp(idx)
}

func (s *NonceStore) popMin() {
	last := len(s.heap) - 1
	delete(s.entries, s.heap[0].nonce)
	if last == 0 {
		s.heap[0] = nonceEntry{}
		s.heap = s.heap[:0]
		return
	}
	moved := s.heap[last]
	s.heap[last] = nonceEntry{}
	s.heap = s.heap[:last]
	s.heap[0] = moved
	s.siftDown(0)
}

func (s *NonceStore) siftUp(i int) {
	for i > 0 {
		parent := (i - 1) / 2
		if !s.heap[i].expiresAt.Before(s.heap[parent].expiresAt) {
			break
		}
		s.heap[i], s.heap[parent] = s.heap[parent], s.heap[i]
		i = parent
	}
}

func (s *NonceStore) siftDown(i int) {
	n := len(s.heap)
	for {
		left := 2*i + 1
		if left >= n {
			break
		}
		smallest := left
		if right := left + 1; right < n && s.heap[right].expiresAt.Before(s.heap[left].expiresAt) {
			smallest = right
		}
		if !s.heap[smallest].expiresAt.Before(s.heap[i].expiresAt) {
			break
		}
		s.heap[i], s.heap[smallest] = s.heap[smallest], s.heap[i]
		i = smallest
	}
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
	// When nil (and ReplayGuard is nil), a default NonceStore with
	// 2*MaxClockSkew + 1s TTL (strictly covering both inclusive skew endpoints)
	// is created automatically.
	NonceStore *NonceStore
	// ReplayGuard, when set, is used instead of NonceStore. Use a shared
	// implementation when several instances verify the same clients, since an
	// in-process NonceStore only stops replays against the same process.
	ReplayGuard ReplayGuard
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
	// AllowLegacySignatures also accepts the older signatures that do not cover
	// the host: SignRequestWithQuery (path and query) and, for requests without
	// a query string, SignRequest (path only). By default only the
	// host-covering signature (SignHTTPRequest / SignCanonicalRequest) is
	// accepted, so a request signed for one service cannot be replayed against
	// another service that shares the secret. Set it only while clients
	// migrate to SignHTTPRequest. It has no effect when SignedHeaders is set.
	AllowLegacySignatures bool
	// RequireHostSignature is the default behaviour and is kept for
	// compatibility; when true it overrides AllowLegacySignatures.
	//
	// Deprecated: Since v0.26.0 (remove in >= v0.28.0). Use default Config (omit RequireHostSignature; set AllowLegacySignatures only to opt out) instead.
	RequireHostSignature bool
	// SignedHeaders lists request headers (for example "X-Tenant-ID" or
	// "Content-Type") whose values the signature must cover. Clients pass the
	// same list to SignHTTPRequest. A non-empty list always rejects the older
	// signature forms. Host and the timestamp, nonce and signature headers
	// cannot be listed (ErrInvalidSignedHeader).
	SignedHeaders []string
}

type middlewareConfig struct {
	Config
	signed preparedSignedHeaders
}

// NewMiddleware constructs a standard net/http middleware that optionally enforces
// private/Tailscale peer IPs, validates timestamp clock skew, buffers and restores
// r.Body up to MaxBodyBytes, verifies the canonical HMAC-SHA256 signature over
// r.URL.EscapedPath() and r.URL.RawQuery, and enforces anti-replay via
// ReplayGuard or NonceStore.
//
// Only the host-covering signature (SignHTTPRequest / SignCanonicalRequest over
// r.Host, the path, query, Config.SignedHeaders, timestamp, nonce and body) is
// accepted by default. With Config.AllowLegacySignatures (and no
// Config.SignedHeaders), the older query-covering signature
// (SignRequestWithQuery) is also accepted, and for requests without a query
// string (empty RawQuery and !ForceQuery) so is the path-only signature
// (SignRequest), so existing clients keep working while they migrate.
func NewMiddleware(cfg Config) (func(http.Handler) http.Handler, error) {
	compiled, err := normalizeConfig(cfg)
	if err != nil {
		return nil, err
	}

	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if fail := authenticateRequest(r, compiled); fail.status != 0 {
				writeJSONError(w, fail.status, fail.code, fail.msg)
				return
			}
			next.ServeHTTP(w, r)
		})
	}, nil
}

func authenticateRequest(r *http.Request, cfg middlewareConfig) authFailure {
	if r == nil || r.URL == nil {
		return authFailure{http.StatusBadRequest, "INVALID_REQUEST", "request and request URL are required"}
	}
	if cfg.RequirePrivateNetwork && !isAllowedPeer(r.RemoteAddr) {
		return authFailure{http.StatusForbidden, "FORBIDDEN_NETWORK", "peer address is not on a private or Tailscale network"}
	}

	hdrs, fail := extractAuthHeaders(r.Header, cfg.Config)
	if fail.status != 0 {
		return fail
	}

	if !withinClockSkew(hdrs.timestamp, cfg.Now().UTC(), cfg.MaxClockSkew) {
		return authFailure{http.StatusUnauthorized, "TIMESTAMP_SKEW", "request timestamp is invalid or outside allowed clock skew"}
	}

	body, fail := bufferAndRestoreBody(r, cfg.MaxBodyBytes)
	if fail.status != 0 {
		return fail
	}

	checkNow := cfg.Now().UTC()
	if !withinClockSkew(hdrs.timestamp, checkNow, cfg.MaxClockSkew) {
		return authFailure{http.StatusUnauthorized, "TIMESTAMP_SKEW", "request timestamp is invalid or outside allowed clock skew"}
	}

	if !verifyRequestSignature(cfg, r, hdrs, body) {
		return authFailure{http.StatusUnauthorized, "INVALID_SIGNATURE", "invalid HMAC request signature"}
	}

	return checkReplay(cfg.ReplayGuard, hdrs.nonce, checkNow)
}

func extractAuthHeaders(h http.Header, cfg Config) (authHeaders, authFailure) {
	tsRaw, okTS := singleHeader(h, cfg.TimestampHeader)
	nonce, okNonce := singleHeader(h, cfg.NonceHeader)
	sig, okSig := singleHeader(h, cfg.SignatureHeader)
	if !okTS || !okNonce || !okSig {
		return authHeaders{}, authFailure{http.StatusUnauthorized, "MISSING_AUTH_HEADERS", "missing required HMAC authentication headers"}
	}
	if len(nonce) > MaxNonceLength || hasCanonicalControl(nonce) {
		return authHeaders{}, authFailure{http.StatusUnauthorized, "INVALID_NONCE", "request nonce is invalid or exceeds maximum length"}
	}
	return authHeaders{timestamp: tsRaw, nonce: nonce, signature: sig}, authFailure{}
}

func singleHeader(h http.Header, name string) (string, bool) {
	vals := h.Values(name)
	if len(vals) != 1 {
		return "", false
	}
	v := strings.TrimSpace(vals[0])
	return v, v != ""
}

func verifyRequestSignature(cfg middlewareConfig, r *http.Request, hdrs authHeaders, body []byte) bool {
	secret := cfg.Secret
	path := r.URL.EscapedPath()
	if verifyCanonicalRequestPrepared(secret, CanonicalRequest{
		Method:    r.Method,
		Host:      r.Host,
		Path:      path,
		RawQuery:  r.URL.RawQuery,
		Headers:   r.Header,
		Timestamp: hdrs.timestamp,
		Nonce:     hdrs.nonce,
		Body:      body,
	}, cfg.signed, hdrs.signature) {
		return true
	}
	if !cfg.AllowLegacySignatures {
		return false
	}
	if VerifySignatureWithQuery(secret, r.Method, path, r.URL.RawQuery, hdrs.timestamp, hdrs.nonce, body, hdrs.signature) {
		return true
	}
	if r.URL.RawQuery == "" && !r.URL.ForceQuery {
		return VerifySignature(secret, r.Method, path, hdrs.timestamp, hdrs.nonce, body, hdrs.signature)
	}
	return false
}

func checkReplay(guard ReplayGuard, nonce string, now time.Time) authFailure {
	if err := guard.Check(nonce, now); err != nil {
		if errors.Is(err, ErrNonceReplay) {
			return authFailure{http.StatusUnauthorized, "NONCE_REPLAY", "replayed request nonce"}
		}
		return authFailure{http.StatusServiceUnavailable, "NONCE_STORE_UNAVAILABLE", "request nonce could not be recorded"}
	}
	return authFailure{}
}

func normalizeConfig(cfg Config) (middlewareConfig, error) {
	if strings.TrimSpace(cfg.Secret) == "" {
		return middlewareConfig{}, ErrMissingSecret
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
	var signed preparedSignedHeaders
	if len(cfg.SignedHeaders) > 0 {
		prepared, ok := prepareSignedHeaders(cfg.SignedHeaders)
		if !ok || containsReservedHeader(prepared.headers, cfg) {
			return middlewareConfig{}, ErrInvalidSignedHeader
		}
		signed = prepared
		cfg.AllowLegacySignatures = false
	}
	if cfg.RequireHostSignature {
		cfg.AllowLegacySignatures = false
	}
	if cfg.MaxBodyBytes <= 0 {
		cfg.MaxBodyBytes = DefaultMaxBodyBytes
	}
	cfg.MaxBodyBytes = min(cfg.MaxBodyBytes, math.MaxInt64-1)
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.ReplayGuard == nil {
		if cfg.NonceStore == nil {
			cfg.NonceStore = NewNonceStore(defaultNonceTTL(cfg.MaxClockSkew), DefaultNonceMaxEntries)
		}
		cfg.ReplayGuard = cfg.NonceStore
	}
	return middlewareConfig{Config: cfg, signed: signed}, nil
}

func containsReservedHeader(headers []signedHeaderSpec, cfg Config) bool {
	reserved := [4]string{"host", cfg.TimestampHeader, cfg.NonceHeader, cfg.SignatureHeader}
	for _, h := range headers {
		for _, r := range reserved {
			if strings.EqualFold(h.lower, strings.TrimSpace(r)) {
				return true
			}
		}
	}
	return false
}

func defaultNonceTTL(maxSkew time.Duration) time.Duration {
	const maxDuration = time.Duration(math.MaxInt64)
	if maxSkew > (maxDuration-time.Second)/2 {
		return maxDuration
	}
	return maxSkew*2 + time.Second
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
	if now.After(ts) {
		return now.Sub(ts) <= maxSkew
	}
	return ts.Sub(now) <= maxSkew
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

func bufferAndRestoreBody(r *http.Request, maxBytes int64) ([]byte, authFailure) {
	if r.Body == nil {
		return nil, authFailure{}
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, maxBytes+1))
	_ = r.Body.Close()
	if err != nil {
		return nil, authFailure{http.StatusBadRequest, "BODY_READ_ERROR", "failed to read request body"}
	}
	if int64(len(body)) > maxBytes {
		return nil, authFailure{http.StatusRequestEntityTooLarge, "BODY_TOO_LARGE", "request body exceeds maximum allowed size"}
	}
	r.Body = io.NopCloser(bytes.NewReader(body))
	return body, authFailure{}
}

func writeJSONError(w http.ResponseWriter, status int, code, msg string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(errorResponse{
		Error: msg,
		Code:  code,
	})
}
