// SPDX-License-Identifier: MIT

package ratelimit

import (
	"container/list"
	"math"
	"sync"
	"time"

	"github.com/abeta-dev/go-libs/clock"
)

func fullRefillDuration(capacity int, refillRate time.Duration) time.Duration {
	if int64(capacity) > math.MaxInt64/int64(refillRate) {
		return time.Duration(math.MaxInt64)
	}
	return time.Duration(capacity) * refillRate
}

func defaultTokenBucketIdleTimeout(capacity int, refillRate time.Duration) time.Duration {
	return max(defaultIdleTimeout, fullRefillDuration(capacity, refillRate))
}

// TokenBucketLimiter implements the Token Bucket algorithm.
// It permits bursts up to capacity and refills at a steady rate.
type TokenBucketLimiter struct {
	mu          sync.RWMutex
	buckets     map[string]*tbBucket
	order       list.List
	capacity    int
	refillRate  time.Duration
	maxKeys     int
	lastGC      time.Time
	gcInterval  time.Duration
	idleTimeout time.Duration
	clock       clock.Clock
	preLockHook func()
}

type tbBucket struct {
	mu     sync.Mutex
	key    string
	elem   *list.Element
	tokens int
	last   time.Time
}

// NewTokenBucket creates a rate limiter using the Token Bucket algorithm.
//   - capacity: the maximum burst size (max number of tokens in the bucket)
//   - refillRate: duration to add 1 token to the bucket (e.g. 100ms for 10 req/s)
//
// By default at most DefaultMaxKeys buckets are kept in memory using LRU
// eviction; pass WithMaxKeys to override the cap.
func NewTokenBucket(capacity int, refillRate time.Duration, opts ...Option) *TokenBucketLimiter {
	if capacity <= 0 {
		capacity = 1
	}
	if refillRate <= 0 {
		refillRate = time.Second
	}

	cfg := options{maxKeys: DefaultMaxKeys}
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}

	clk := cfg.clock
	if clk == nil {
		clk = clock.NewReal()
	}

	return &TokenBucketLimiter{
		buckets:     make(map[string]*tbBucket),
		capacity:    capacity,
		refillRate:  refillRate,
		maxKeys:     cfg.maxKeys,
		clock:       clk,
		lastGC:      clk.Now(),
		gcInterval:  defaultIdleTimeout,
		idleTimeout: defaultTokenBucketIdleTimeout(capacity, refillRate),
	}
}

func (l *TokenBucketLimiter) initDefaults() {
	if l.buckets == nil {
		l.buckets = make(map[string]*tbBucket)
	}
	if l.capacity <= 0 {
		l.capacity = 1
	}
	if l.refillRate <= 0 {
		l.refillRate = time.Second
	}
	if l.maxKeys <= 0 {
		l.maxKeys = DefaultMaxKeys
	}
	if l.clock == nil {
		l.clock = clock.NewReal()
	}
	if l.gcInterval <= 0 {
		l.gcInterval = defaultIdleTimeout
	}
	if l.idleTimeout <= 0 {
		l.idleTimeout = defaultTokenBucketIdleTimeout(l.capacity, l.refillRate)
	}
	if l.lastGC.IsZero() {
		l.lastGC = l.clock.Now()
	}
}

func (l *TokenBucketLimiter) acquireBucket(key string) (*tbBucket, clock.Clock, int, time.Duration) {
	if l.preLockHook != nil {
		l.preLockHook()
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	if l.buckets == nil {
		l.initDefaults()
	}

	if b, ok := l.buckets[key]; ok {
		if b.elem != nil && b.elem != l.order.Back() {
			l.order.MoveToBack(b.elem)
		}
		return b, l.clock, l.capacity, l.refillRate
	}

	l.maybeGC()

	if len(l.buckets) >= l.maxKeys {
		l.evictOldest()
	}

	b := &tbBucket{
		key:    key,
		tokens: l.capacity,
		last:   l.clock.Now(),
	}
	b.elem = l.order.PushBack(b)
	l.buckets[key] = b
	return b, l.clock, l.capacity, l.refillRate
}

func (l *TokenBucketLimiter) getBucket(key string) *tbBucket {
	b, _, _, _ := l.acquireBucket(key)
	return b
}

func (l *TokenBucketLimiter) lookupBucket(key string) (*tbBucket, clock.Clock, int, time.Duration) {
	l.mu.RLock()
	if l.buckets != nil {
		b := l.buckets[key]
		clk, capVal, rate := l.clock, l.capacity, l.refillRate
		l.mu.RUnlock()
		return b, clk, capVal, rate
	}
	l.mu.RUnlock()

	l.mu.Lock()
	l.initDefaults()
	b := l.buckets[key]
	clk, capVal, rate := l.clock, l.capacity, l.refillRate
	l.mu.Unlock()
	return b, clk, capVal, rate
}

func (l *TokenBucketLimiter) evictOldest() {
	if front := l.order.Front(); front != nil {
		l.order.Remove(front)
		old := front.Value.(*tbBucket)
		old.elem = nil
		delete(l.buckets, old.key)
	}
}

func (l *TokenBucketLimiter) maybeGC() {
	now := l.clock.Now()
	if now.Sub(l.lastGC) < l.gcInterval {
		return
	}
	fullRefill := fullRefillDuration(l.capacity, l.refillRate)
	cutoff := now.Add(-l.idleTimeout)
	for k, b := range l.buckets {
		b.mu.Lock()
		idle := now.Sub(b.last) >= fullRefill && b.last.Before(cutoff)
		b.mu.Unlock()
		if idle {
			if b.elem != nil {
				l.order.Remove(b.elem)
				b.elem = nil
			}
			delete(l.buckets, k)
		}
	}
	l.lastGC = now
}

// Limit returns the configured burst capacity of the token bucket.
func (l *TokenBucketLimiter) Limit() int {
	l.mu.Lock()
	l.initDefaults()
	capVal := l.capacity
	l.mu.Unlock()
	return capVal
}

// SetMaxKeys updates the bounded LRU key capacity of the limiter at runtime,
// immediately evicting the oldest entries if the current bucket count exceeds n.
// Non-positive values are ignored.
func (l *TokenBucketLimiter) SetMaxKeys(n int) {
	if l == nil || n <= 0 {
		return
	}
	l.mu.Lock()
	l.maxKeys = n
	for len(l.buckets) > l.maxKeys {
		l.evictOldest()
	}
	l.mu.Unlock()
}

// Allow reports whether 1 event may occur now.
func (l *TokenBucketLimiter) Allow(key string) bool {
	return l.AllowN(key, 1)
}

// AllowN reports whether n events may occur now.
func (l *TokenBucketLimiter) AllowN(key string, n int) bool {
	if n <= 0 {
		return true
	}
	allowed, _, _ := l.allowN(key, n)
	return allowed
}

// AllowRemaining atomically checks whether 1 event is permitted for key and
// returns the remaining token count and the duration until the next token refills
// when denied, eliminating TOCTOU races between Allow and Remaining.
func (l *TokenBucketLimiter) AllowRemaining(key string) (allowed bool, remaining int, retryAfter time.Duration) {
	return l.allowN(key, 1)
}

func calcRefill(tokens, capVal int, elapsed, rate time.Duration) (newTokens int, advanced time.Duration, capped bool) {
	if elapsed <= 0 {
		return tokens, 0, false
	}
	refill := elapsed / rate
	if refill <= 0 {
		return tokens, 0, false
	}
	if refill >= time.Duration(capVal-tokens) {
		return capVal, 0, true
	}
	return tokens + int(refill), refill * rate, false
}

func (l *TokenBucketLimiter) allowN(key string, n int) (allowed bool, remaining int, retryAfter time.Duration) {
	b, clk, capVal, rate := l.acquireBucket(key)
	b.mu.Lock()
	defer b.mu.Unlock()

	now := clk.Now()
	newTokens, advanced, capped := calcRefill(b.tokens, capVal, now.Sub(b.last), rate)
	b.tokens = newTokens
	if capped {
		b.last = now
	} else if advanced > 0 {
		b.last = b.last.Add(advanced)
	}

	if b.tokens < n {
		needed := n - b.tokens
		sinceLast := max(time.Duration(0), now.Sub(b.last))
		wait := max(time.Nanosecond, fullRefillDuration(needed, rate)-sinceLast)
		return false, b.tokens, wait
	}
	b.tokens -= n
	return true, b.tokens, 0
}

// Remaining returns the estimated number of permitted requests remaining without
// creating or evicting bucket state for unknown keys.
func (l *TokenBucketLimiter) Remaining(key string) int {
	b, clk, capVal, rate := l.lookupBucket(key)
	if b == nil {
		return capVal
	}
	b.mu.Lock()
	defer b.mu.Unlock()

	tokens, _, _ := calcRefill(b.tokens, capVal, clk.Now().Sub(b.last), rate)
	return tokens
}

// Reset clears the rate limit state for the specified key.
func (l *TokenBucketLimiter) Reset(key string) {
	l.mu.Lock()
	if b, ok := l.buckets[key]; ok {
		if b.elem != nil {
			l.order.Remove(b.elem)
			b.elem = nil
		}
		delete(l.buckets, key)
	}
	l.mu.Unlock()
}
