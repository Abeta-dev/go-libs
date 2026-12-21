// SPDX-License-Identifier: MIT

package jwks

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"
)

// Key represents a single cryptographic key entry in a JWKS document.
type Key struct {
	KID string `json:"kid"`
	KTY string `json:"kty"`
	Use string `json:"use,omitempty"`
	Alg string `json:"alg"`
	Crv string `json:"crv"`
	X   string `json:"x"`
	Y   string `json:"y"`
}

// Set represents a collection of JWKS keys.
type Set struct {
	Keys []Key `json:"keys"`
}

type cachedIssuerSet struct {
	keys      map[string]*ecdsa.PublicKey
	soleKey   *ecdsa.PublicKey
	lastFetch time.Time
}

func (s *cachedIssuerSet) lookup(kid string) (*ecdsa.PublicKey, bool) {
	if s == nil {
		return nil, false
	}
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
	httpClient      *http.Client
	defaultJWKSURL  string
}

// DefaultResolver is the package-level default JWKS resolver instance.
var DefaultResolver = NewResolver()

const (
	maxJWKSResponseBytes   = 1 << 20 // 1 MiB
	defaultRefreshCooldown = 30 * time.Second
)

var timeSince = time.Since

// NewResolver creates a new JWKS public key resolver with sensible defaults.
func NewResolver() *Resolver {
	return &Resolver{
		cache:           make(map[string]*cachedIssuerSet),
		inflight:        make(map[string]*inflightFetch),
		cacheTTL:        2 * time.Hour,
		refreshCooldown: defaultRefreshCooldown,
		httpClient: &http.Client{
			Timeout: 5 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
	}
}

// GetECPublicKey retrieves or caches the ECDSA P-256 public key for the specified
// key ID (kid) scoped to the resolved jwksURL.
func (r *Resolver) GetECPublicKey(kid, jwksURL string) (*ecdsa.PublicKey, error) {
	targetURL, err := r.resolveJWKSURL(jwksURL)
	if err != nil {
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
		if stale := r.lookupStale(targetURL, kid); stale != nil {
			return stale, nil // Fallback to stale cached key if network is temporarily unreachable
		}
		return nil, err
	}

	if found := r.lookupStale(targetURL, kid); found != nil {
		return found, nil
	}
	return nil, fmt.Errorf("public key with kid '%s' not found in JWKS", kid)
}

func (r *Resolver) lookupCached(targetURL, kid string) (key *ecdsa.PublicKey, hit, throttled bool) {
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

func (r *Resolver) lookupStale(targetURL, kid string) *ecdsa.PublicKey {
	r.mu.RLock()
	defer r.mu.RUnlock()
	key, _ := r.cache[targetURL].lookup(kid)
	return key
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

	keys := make(map[string]*ecdsa.PublicKey, len(set.Keys))
	var soleCandidate *ecdsa.PublicKey
	validECKeys := 0
	for _, k := range set.Keys {
		if k.KTY != "EC" || k.Crv != "P-256" {
			continue
		}
		if (k.Use != "" && k.Use != "sig") || (k.Alg != "" && k.Alg != "ES256") {
			continue
		}
		if pubKey := parseECP256Key(k); pubKey != nil {
			if k.KID != "" {
				keys[k.KID] = pubKey
			}
			soleCandidate = pubKey
			validECKeys++
		}
	}
	var soleKey *ecdsa.PublicKey
	if validECKeys == 1 {
		soleKey = soleCandidate
	}
	return &cachedIssuerSet{
		keys:      keys,
		soleKey:   soleKey,
		lastFetch: time.Now(),
	}, nil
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
