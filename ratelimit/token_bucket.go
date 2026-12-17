// SPDX-License-Identifier: MIT

package ratelimit

import (
	"container/list"
	"sync"
	"time"

	"github.com/abeta-dev/go-libs/clock"
)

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
// - capacity: the maximum burst size (max number of tokens in the bucket)
// - refillRate: duration to add 1 token to the bucket (e.g. 100ms for 10 req/s)
func NewTokenBucket(capacity int, refillRate time.Duration, opts ...Option) *TokenBucketLimiter {
	if capacity <= 0 {
		capacity = 1
	}
	if refillRate <= 0 {
		refillRate = time.Second
	}

	var cfg options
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
		gcInterval:  5 * time.Minute,
		idleTimeout: 5 * time.Minute,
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
	if l.clock == nil {
		l.clock = clock.NewReal()
	}
	if l.gcInterval <= 0 {
		l.gcInterval = 5 * time.Minute
	}
	if l.idleTimeout <= 0 {
		l.idleTimeout = 5 * time.Minute
	}
	if l.lastGC.IsZero() {
		l.lastGC = l.clock.Now()
	}
}

func (l *TokenBucketLimiter) acquireBucket(key string) (*tbBucket, clock.Clock, int, time.Duration) {
	l.mu.RLock()
	if l.buckets != nil && l.maxKeys <= 0 {
		if b, ok := l.buckets[key]; ok {
			clk, capVal, rate := l.clock, l.capacity, l.refillRate
			l.mu.RUnlock()
			return b, clk, capVal, rate
		}
	}
	l.mu.RUnlock()

	if l.preLockHook != nil {
		l.preLockHook()
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	l.initDefaults()
	l.maybeGC()

	if b, ok := l.buckets[key]; ok {
		if b.elem != nil {
			l.order.MoveToBack(b.elem)
		}
		return b, l.clock, l.capacity, l.refillRate
	}

	if l.maxKeys > 0 && len(l.buckets) >= l.maxKeys {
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
	if l.clock.Since(l.lastGC) < l.gcInterval {
		return
	}
	cutoff := l.clock.Now().Add(-l.idleTimeout)
	for k, b := range l.buckets {
		b.mu.Lock()
		idle := b.last.Before(cutoff)
		b.mu.Unlock()
		if idle {
			if b.elem != nil {
				l.order.Remove(b.elem)
				b.elem = nil
			}
			delete(l.buckets, k)
		}
	}
	l.lastGC = l.clock.Now()
}

// Limit returns the configured burst capacity of the token bucket.
func (l *TokenBucketLimiter) Limit() int {
	l.mu.Lock()
	l.initDefaults()
	capVal := l.capacity
	l.mu.Unlock()
	return capVal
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

func (l *TokenBucketLimiter) allowN(key string, n int) (allowed bool, remaining int, retryAfter time.Duration) {
	b, clk, capVal, rate := l.acquireBucket(key)
	b.mu.Lock()
	defer b.mu.Unlock()

	now := clk.Now()
	elapsed := now.Sub(b.last)
	refill := int(elapsed / rate)
	if refill > 0 {
		b.tokens += refill
		if b.tokens >= capVal {
			b.tokens = capVal
			b.last = now
		} else {
			b.last = b.last.Add(time.Duration(refill) * rate)
		}
	}

	if b.tokens < n {
		needed := n - b.tokens
		sinceLast := max(time.Duration(0), now.Sub(b.last))
		wait := max(time.Nanosecond, time.Duration(needed)*rate-sinceLast)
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

	now := clk.Now()
	elapsed := now.Sub(b.last)
	refill := int(elapsed / rate)
	tokens := b.tokens + refill
	if tokens > capVal {
		tokens = capVal
	}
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
