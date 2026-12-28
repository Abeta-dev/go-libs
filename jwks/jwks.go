// SPDX-License-Identifier: MIT

package jwks

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"math/big"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"
)

// DefaultMaxStaleAge is how long after its last successful fetch a cached key
// may still be served when refreshing the JWKS fails.
const DefaultMaxStaleAge = 24 * time.Hour

// MinRSAKeyBits is the smallest RSA modulus accepted from a JWKS.
const MinRSAKeyBits = 2048

// maxRSAKeyBits caps accepted RSA moduli to prevent CPU DoS during verification.
const maxRSAKeyBits = 16384

// ErrInsecureJWKSURL is returned for a JWKS URL that is not https (plain http is
// accepted only for loopback hosts, or anywhere with WithAllowInsecureHTTP).
var ErrInsecureJWKSURL = errors.New("jwks: JWKS URL must use https")

// Key represents a single cryptographic key entry in a JWKS document.
type Key struct {
	KID string `json:"kid"`
	KTY string `json:"kty"`
	Use string `json:"use,omitempty"`
	Alg string `json:"alg"`
	Crv string `json:"crv"`
	X   string `json:"x"`
	Y   string `json:"y"`
	N   string `json:"n,omitempty"`
	E   string `json:"e,omitempty"`
}

// Set represents a collection of JWKS keys.
type Set struct {
	Keys []Key `json:"keys"`
}

type cachedIssuerSet struct {
	keys      map[string]crypto.PublicKey
	soleKey   crypto.PublicKey
	lastFetch time.Time
}

// lookup must be called on a non-nil entry (every caller checks first).
func (s *cachedIssuerSet) lookup(kid string) (crypto.PublicKey, bool) {
	if key, ok := s.keys[kid]; ok {
		return key, true
	}
	if kid == "" && s.soleKey != nil {
		return s.soleKey, true
	}
	return nil, false
}

type inflightFetch struct {
	done chan struct{}
	err  error
}

// Resolver manages in-memory caching and retrieval of public keys from JWKS URLs,
// isolating keys by issuer URL and performing network refreshes outside the cache lock.
type Resolver struct {
	mu              sync.RWMutex
	cache           map[string]*cachedIssuerSet
	inflight        map[string]*inflightFetch
	cacheTTL        time.Duration
	refreshCooldown time.Duration
	maxStaleAge     time.Duration
	allowHTTP       bool
	httpClient      *http.Client
	defaultJWKSURL  string
}

// Option configures a Resolver.
type Option func(*Resolver)

// WithMaxStaleAge sets how long after the last successful fetch a cached key may
// still be served when a refresh fails (default DefaultMaxStaleAge). After that
// the refresh error is returned, so a key the issuer has rotated out (for
// example after a compromise) stops being trusted even if the JWKS endpoint
// stays unreachable. A non-positive d disables the stale fallback entirely.
func WithMaxStaleAge(d time.Duration) Option {
	return func(r *Resolver) { r.maxStaleAge = d }
}

// WithAllowInsecureHTTP accepts plain http:// JWKS URLs for non-loopback hosts.
// Keys fetched over plain HTTP can be swapped by anyone on the network path.
func WithAllowInsecureHTTP() Option {
	return func(r *Resolver) { r.allowHTTP = true }
}

// DefaultResolver is the package-level default JWKS resolver instance.
var DefaultResolver = NewResolver()

const (
	maxJWKSResponseBytes   = 1 << 20 // 1 MiB
	defaultRefreshCooldown = 30 * time.Second
)

var timeSince = time.Since

// NewResolver creates a new JWKS public key resolver with sensible defaults:
// 2h cache TTL, 30s refresh cooldown for unknown kids, stale keys served for at
// most DefaultMaxStaleAge when refreshes fail, and https-only JWKS URLs (plain
// http only for loopback hosts).
func NewResolver(opts ...Option) *Resolver {
	r := &Resolver{
		cache:           make(map[string]*cachedIssuerSet),
		inflight:        make(map[string]*inflightFetch),
		cacheTTL:        2 * time.Hour,
		refreshCooldown: defaultRefreshCooldown,
		maxStaleAge:     DefaultMaxStaleAge,
		httpClient: &http.Client{
			Timeout: 5 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
	}
	for _, opt := range opts {
		if opt != nil {
			opt(r)
		}
	}
	return r
}

// GetECPublicKey retrieves or caches the ECDSA P-256 (ES256) public key for the
// specified key ID (kid) scoped to the resolved jwksURL.
func (r *Resolver) GetECPublicKey(kid, jwksURL string) (*ecdsa.PublicKey, error) {
	key, err := r.GetPublicKey(kid, jwksURL)
	if err != nil {
		return nil, err
	}
	ec, ok := key.(*ecdsa.PublicKey)
	if !ok {
		return nil, fmt.Errorf("public key with kid '%s' is not an EC key", kid)
	}
	return ec, nil
}

// GetRSAPublicKey retrieves or caches the RSA (RS256, >= MinRSAKeyBits) public
// key for the specified key ID (kid) scoped to the resolved jwksURL.
func (r *Resolver) GetRSAPublicKey(kid, jwksURL string) (*rsa.PublicKey, error) {
	key, err := r.GetPublicKey(kid, jwksURL)
	if err != nil {
		return nil, err
	}
	rk, ok := key.(*rsa.PublicKey)
	if !ok {
		return nil, fmt.Errorf("public key with kid '%s' is not an RSA key", kid)
	}
	return rk, nil
}

// GetPublicKey retrieves or caches the ES256 (*ecdsa.PublicKey) or RS256
// (*rsa.PublicKey) signing key for kid scoped to the resolved jwksURL. Callers
// must still check that the token's alg header matches the returned key type.
func (r *Resolver) GetPublicKey(kid, jwksURL string) (crypto.PublicKey, error) {
	targetURL, err := r.resolveJWKSURL(jwksURL)
	if err != nil {
		return nil, err
	}
	if err := r.checkURL(targetURL); err != nil {
		return nil, err
	}

	key, hit, throttled := r.lookupCached(targetURL, kid)
	if hit {
		return key, nil
	}
	if throttled {
		return nil, fmt.Errorf("public key with kid '%s' not found in JWKS", kid)
	}

	if err := r.refreshURL(targetURL, kid); err != nil {
		// Fall back to a cached key while the endpoint is briefly unreachable,
		// but never past maxStaleAge.
		staleAge := r.maxStaleAge
		if staleAge <= 0 {
			staleAge = -1 // disabled
		}
		if stale := r.lookupStale(targetURL, kid, staleAge); stale != nil {
			return stale, nil
		}
		return nil, err
	}

	if found := r.lookupStale(targetURL, kid, 0); found != nil {
		return found, nil
	}
	return nil, fmt.Errorf("public key with kid '%s' not found in JWKS", kid)
}

func (r *Resolver) lookupCached(targetURL, kid string) (key crypto.PublicKey, hit, throttled bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	entry := r.cache[targetURL]
	if entry == nil {
		return nil, false, false
	}
	age := timeSince(entry.lastFetch)
	if age >= r.cacheTTL {
		return nil, false, false
	}
	if found, ok := entry.lookup(kid); ok {
		return found, true, false
	}
	if r.refreshCooldown > 0 && age < r.refreshCooldown {
		return nil, false, true
	}
	return nil, false, false
}

// lookupStale returns the cached key for kid. A positive maxAge limits it to
// entries fetched within maxAge; a negative maxAge returns nothing (stale
// fallback disabled); zero means any age (used right after a successful fetch).
func (r *Resolver) lookupStale(targetURL, kid string, maxAge time.Duration) crypto.PublicKey {
	r.mu.RLock()
	defer r.mu.RUnlock()
	entry := r.cache[targetURL]
	if entry == nil || maxAge < 0 || (maxAge > 0 && timeSince(entry.lastFetch) >= maxAge) {
		return nil
	}
	key, _ := entry.lookup(kid)
	return key
}

// checkURL enforces https for JWKS URLs, allowing plain http only for loopback
// hosts unless WithAllowInsecureHTTP was set.
func (r *Resolver) checkURL(targetURL string) error {
	u, err := url.Parse(targetURL)
	if err != nil {
		return fmt.Errorf("failed to create JWKS request: %w", err)
	}
	host := u.Hostname()
	if host == "" {
		return fmt.Errorf("%w: %q", ErrInsecureJWKSURL, targetURL)
	}
	switch {
	case strings.EqualFold(u.Scheme, "https"):
		return nil
	case strings.EqualFold(u.Scheme, "http") && (r.allowHTTP || isLoopbackHost(host)):
		return nil
	default:
		return fmt.Errorf("%w: %q", ErrInsecureJWKSURL, targetURL)
	}
}

func isLoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	addr, err := netip.ParseAddr(host)
	return err == nil && addr.Zone() == "" && addr.Unmap().IsLoopback()
}

func (r *Resolver) refreshURL(targetURL, kid string) error {
	r.mu.Lock()
	if entry := r.cache[targetURL]; entry != nil {
		age := timeSince(entry.lastFetch)
		if age < r.cacheTTL {
			if _, ok := entry.lookup(kid); ok {
				r.mu.Unlock()
				return nil
			}
			if r.refreshCooldown > 0 && age < r.refreshCooldown {
				r.mu.Unlock()
				return nil
			}
		}
	}
	if existing, ok := r.inflight[targetURL]; ok {
		r.mu.Unlock()
		<-existing.done
		return existing.err
	}
	flight := &inflightFetch{done: make(chan struct{})}
	r.inflight[targetURL] = flight
	r.mu.Unlock()

	var newEntry *cachedIssuerSet
	var err error
	completed := false
	defer func() {
		r.mu.Lock()
		if completed && err == nil {
			r.cache[targetURL] = newEntry
		}
		if completed {
			flight.err = err
		} else {
			flight.err = fmt.Errorf("jwks: fetch panicked for %s", targetURL)
		}
		delete(r.inflight, targetURL)
		close(flight.done)
		r.mu.Unlock()
	}()

	newEntry, err = r.fetchKeys(targetURL)
	completed = true
	return err
}

func (r *Resolver) resolveJWKSURL(jwksURL string) (string, error) {
	if jwksURL != "" {
		return jwksURL, nil
	}
	if r.defaultJWKSURL != "" {
		return r.defaultJWKSURL, nil
	}
	if envURL := os.Getenv("AUTH_JWKS_URL"); envURL != "" {
		return strings.TrimSpace(envURL), nil
	}
	if envBase := os.Getenv("AUTH_ISSUER_URL"); envBase != "" {
		return fmt.Sprintf("%s/.well-known/jwks.json", strings.TrimSuffix(strings.TrimSpace(envBase), "/")), nil
	}
	return "", fmt.Errorf("failed to fetch JWKS: no jwksURL provided and AUTH_JWKS_URL/AUTH_ISSUER_URL not set")
}

func (r *Resolver) fetchKeys(targetURL string) (*cachedIssuerSet, error) {
	//nolint:gosec // G704: targetURL is an operator-configured endpoint for JWKS public keys
	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, targetURL, http.NoBody)
	if err != nil {
		return nil, fmt.Errorf("failed to create JWKS request: %w", err)
	}
	resp, err := r.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("failed to fetch JWKS from %s: %w", targetURL, err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("failed to fetch JWKS: received HTTP %d from %s", resp.StatusCode, targetURL)
	}

	var set Set
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxJWKSResponseBytes)).Decode(&set); err != nil {
		return nil, fmt.Errorf("failed to decode JWKS payload: %w", err)
	}

	keys := make(map[string]crypto.PublicKey, len(set.Keys))
	var soleCandidate crypto.PublicKey
	validKeys := 0
	for i := range set.Keys {
		k := &set.Keys[i]
		if k.Use != "" && k.Use != "sig" {
			continue
		}
		pubKey := parseSigningKey(k)
		if pubKey == nil {
			continue
		}
		if k.KID != "" {
			keys[k.KID] = pubKey
		}
		soleCandidate = pubKey
		validKeys++
	}
	var soleKey crypto.PublicKey
	if validKeys == 1 {
		soleKey = soleCandidate
	}
	return &cachedIssuerSet{
		keys:      keys,
		soleKey:   soleKey,
		lastFetch: time.Now(),
	}, nil
}

// parseSigningKey returns the ES256 or RS256 public key described by k, or nil
// for any other or malformed key.
func parseSigningKey(k *Key) crypto.PublicKey {
	switch {
	case k.KTY == "EC" && k.Crv == "P-256" && (k.Alg == "" || k.Alg == "ES256"):
		if pub := parseECP256Key(*k); pub != nil {
			return pub
		}
	case k.KTY == "RSA" && (k.Alg == "" || k.Alg == "RS256"):
		if pub := parseRSAKey(k); pub != nil {
			return pub
		}
	}
	return nil
}

func parseRSAKey(k *Key) *rsa.PublicKey {
	nBytes, errN := base64.RawURLEncoding.DecodeString(k.N)
	eBytes, errE := base64.RawURLEncoding.DecodeString(k.E)
	if errN != nil || errE != nil || len(eBytes) == 0 || len(eBytes) > 4 {
		return nil
	}
	n := new(big.Int).SetBytes(nBytes)
	if n.BitLen() < MinRSAKeyBits || n.BitLen() > maxRSAKeyBits || n.Bit(0) == 0 {
		return nil
	}
	var e uint64
	for _, b := range eBytes {
		e = e<<8 | uint64(b)
	}
	if e < 3 || e > math.MaxInt32 || e%2 == 0 {
		return nil
	}
	return &rsa.PublicKey{N: n, E: int(e)}
}

func parseECP256Key(k Key) *ecdsa.PublicKey {
	xBytes, errX := base64.RawURLEncoding.DecodeString(k.X)
	yBytes, errY := base64.RawURLEncoding.DecodeString(k.Y)
	if errX != nil || errY != nil || len(xBytes) != 32 || len(yBytes) != 32 {
		return nil
	}
	//nolint:staticcheck // SA1019: JWKS standard defines EC public keys via raw big-endian coordinates
	pubKey := &ecdsa.PublicKey{
		Curve: elliptic.P256(),
		X:     new(big.Int).SetBytes(xBytes),
		Y:     new(big.Int).SetBytes(yBytes),
	}
	if _, err := pubKey.ECDH(); err != nil {
		return nil
	}
	return pubKey
}

// GetECPublicKey fetches from the DefaultResolver.
func GetECPublicKey(kid, jwksURL string) (*ecdsa.PublicKey, error) {
	return DefaultResolver.GetECPublicKey(kid, jwksURL)
}

// GetRSAPublicKey fetches from the DefaultResolver.
func GetRSAPublicKey(kid, jwksURL string) (*rsa.PublicKey, error) {
	return DefaultResolver.GetRSAPublicKey(kid, jwksURL)
}
