// SPDX-License-Identifier: MIT

package ratelimit

import (
	"container/list"
	"math"
	"sync"
	"time"

	"github.com/abeta-dev/go-libs/clock"
)

const defaultIdleTimeout = 5 * time.Minute

func defaultSlidingWindowIdleTimeout(window time.Duration) time.Duration {
	twoWindows := time.Duration(math.MaxInt64)
	if window <= time.Duration(math.MaxInt64)/2 {
		twoWindows = 2 * window
	}
	return max(defaultIdleTimeout, twoWindows)
}

// SlidingWindowLimiter implements the Sliding Window Counter algorithm (Cloudflare approximation).
// It weights the previous window's counter by the remaining fraction of the window,
// eliminating the boundary burst vulnerability of fixed windows while maintaining O(1) memory.
type SlidingWindowLimiter struct {
	mu          sync.RWMutex
	windows     map[string]*swEntry
	order       list.List
	limit       int
	window      time.Duration
	maxKeys     int
	lastGC      time.Time
	gcInterval  time.Duration
	idleTimeout time.Duration
	clock       clock.Clock
	preLockHook func()
}

type swEntry struct {
	mu              sync.Mutex
	key             string
	elem            *list.Element
	currWindowStart time.Time
	currCount       int
	prevCount       int
}

// NewSlidingWindow creates a rate limiter using the Sliding Window Counter algorithm.
//   - limit: maximum number of requests allowed within any sliding window
//   - window: duration of the sliding window
//
// By default at most DefaultMaxKeys entries are kept in memory using LRU
// eviction; pass WithMaxKeys to override the cap.
func NewSlidingWindow(limit int, window time.Duration, opts ...Option) *SlidingWindowLimiter {
	if limit <= 0 {
		limit = 1
	}
	if window <= 0 {
		window = time.Minute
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

	return &SlidingWindowLimiter{
		windows:     make(map[string]*swEntry),
		limit:       limit,
		window:      window,
		maxKeys:     cfg.maxKeys,
		clock:       clk,
		lastGC:      clk.Now(),
		gcInterval:  defaultIdleTimeout,
		idleTimeout: defaultSlidingWindowIdleTimeout(window),
	}
}

func (l *SlidingWindowLimiter) initDefaults() {
	if l.windows == nil {
		l.windows = make(map[string]*swEntry)
	}
	if l.limit <= 0 {
		l.limit = 1
	}
	if l.window <= 0 {
		l.window = time.Minute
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
		l.idleTimeout = defaultSlidingWindowIdleTimeout(l.window)
	}
	if l.lastGC.IsZero() {
		l.lastGC = l.clock.Now()
	}
}

func (l *SlidingWindowLimiter) acquireEntry(key string) (*swEntry, clock.Clock, int, time.Duration) {
	if l.preLockHook != nil {
		l.preLockHook()
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	if l.windows == nil {
		l.initDefaults()
	}

	if e, ok := l.windows[key]; ok {
		if e.elem != nil && e.elem != l.order.Back() {
			l.order.MoveToBack(e.elem)
		}
		return e, l.clock, l.limit, l.window
	}

	l.maybeGC()

	if len(l.windows) >= l.maxKeys {
		l.evictOldest()
	}

	e := &swEntry{
		key:             key,
		currWindowStart: l.clock.Now().Truncate(l.window),
		currCount:       0,
		prevCount:       0,
	}
	e.elem = l.order.PushBack(e)
	l.windows[key] = e
	return e, l.clock, l.limit, l.window
}

func (l *SlidingWindowLimiter) getEntry(key string) *swEntry {
	e, _, _, _ := l.acquireEntry(key)
	return e
}

func (l *SlidingWindowLimiter) lookupEntry(key string) (*swEntry, clock.Clock, int, time.Duration) {
	l.mu.RLock()
	if l.windows != nil {
		e := l.windows[key]
		clk, lim, win := l.clock, l.limit, l.window
		l.mu.RUnlock()
		return e, clk, lim, win
	}
	l.mu.RUnlock()

	l.mu.Lock()
	l.initDefaults()
	e := l.windows[key]
	clk, lim, win := l.clock, l.limit, l.window
	l.mu.Unlock()
	return e, clk, lim, win
}

func (l *SlidingWindowLimiter) evictOldest() {
	if front := l.order.Front(); front != nil {
		l.order.Remove(front)
		old := front.Value.(*swEntry)
		old.elem = nil
		delete(l.windows, old.key)
	}
}

func (l *SlidingWindowLimiter) maybeGC() {
	now := l.clock.Now()
	if now.Sub(l.lastGC) < l.gcInterval {
		return
	}
	for k, e := range l.windows {
		e.mu.Lock()
		idle := now.Sub(e.currWindowStart) >= l.idleTimeout
		e.mu.Unlock()
		if idle {
			if e.elem != nil {
				l.order.Remove(e.elem)
				e.elem = nil
			}
			delete(l.windows, k)
		}
	}
	l.lastGC = now
}

func (e *swEntry) advance(now time.Time, window time.Duration) {
	currentWindow := now.Truncate(window)
	if currentWindow.Equal(e.currWindowStart) {
		return
	}
	if currentWindow.Equal(e.currWindowStart.Add(window)) {
		e.prevCount = e.currCount
		e.currCount = 0
		e.currWindowStart = currentWindow
	} else if currentWindow.After(e.currWindowStart.Add(window)) {
		e.prevCount = 0
		e.currCount = 0
		e.currWindowStart = currentWindow
	}
}

func (e *swEntry) estimatedCount(now time.Time, window time.Duration) float64 {
	e.advance(now, window)
	timeInCurrentWindow := max(0, min(window, now.Sub(e.currWindowStart)))
	prevWeight := float64(window-timeInCurrentWindow) / float64(window)
	return float64(e.prevCount)*prevWeight + float64(e.currCount)
}

func (e *swEntry) retryAfter(now time.Time, window time.Duration, limit, n int) time.Duration {
	remWindow := max(time.Nanosecond, min(window, e.currWindowStart.Add(window).Sub(now)))
	if e.prevCount > 0 && e.currCount+n <= limit {
		targetPrevWeight := float64(limit-n-e.currCount) / float64(e.prevCount)
		neededElapsed := time.Duration((1.0 - targetPrevWeight) * float64(window))
		return max(time.Nanosecond, neededElapsed-now.Sub(e.currWindowStart))
	}
	return remWindow
}

// Limit returns the configured maximum requests per sliding window.
func (l *SlidingWindowLimiter) Limit() int {
	l.mu.Lock()
	l.initDefaults()
	lim := l.limit
	l.mu.Unlock()
	return lim
}

// SetMaxKeys updates the bounded LRU key capacity of the limiter at runtime,
// immediately evicting the oldest entries if the current window count exceeds n.
// Non-positive values are ignored.
func (l *SlidingWindowLimiter) SetMaxKeys(n int) {
	if l == nil || n <= 0 {
		return
	}
	l.mu.Lock()
	l.maxKeys = n
	for len(l.windows) > l.maxKeys {
		l.evictOldest()
	}
	l.mu.Unlock()
}

// Allow reports whether 1 event may occur now.
func (l *SlidingWindowLimiter) Allow(key string) bool {
	return l.AllowN(key, 1)
}

// AllowN reports whether n events may occur now.
func (l *SlidingWindowLimiter) AllowN(key string, n int) bool {
	if n <= 0 {
		return true
	}
	allowed, _, _ := l.allowN(key, n)
	return allowed
}

// AllowRemaining atomically checks whether 1 event is permitted for key and
// returns the remaining request budget and retry-after duration when denied,
// eliminating TOCTOU races between Allow and Remaining.
func (l *SlidingWindowLimiter) AllowRemaining(key string) (allowed bool, remaining int, retryAfter time.Duration) {
	return l.allowN(key, 1)
}

func (l *SlidingWindowLimiter) allowN(key string, n int) (allowed bool, remaining int, retryAfter time.Duration) {
	e, clk, lim, win := l.acquireEntry(key)
	e.mu.Lock()
	defer e.mu.Unlock()

	now := clk.Now()
	est := e.estimatedCount(now, win)
	if int(est)+n > lim {
		return false, max(0, lim-int(est)), e.retryAfter(now, win, lim, n)
	}

	e.currCount += n
	rem := max(0, lim-int(est+float64(n)))
	return true, rem, 0
}

// Remaining returns the estimated number of requests remaining in the current
// sliding window without creating or evicting state for unknown keys.
func (l *SlidingWindowLimiter) Remaining(key string) int {
	e, clk, lim, win := l.lookupEntry(key)
	if e == nil {
		return lim
	}
	e.mu.Lock()
	defer e.mu.Unlock()

	est := e.estimatedCount(clk.Now(), win)
	return max(0, lim-int(est))
}

// Reset clears the rate limit state for the specified key.
func (l *SlidingWindowLimiter) Reset(key string) {
	l.mu.Lock()
	if e, ok := l.windows[key]; ok {
		if e.elem != nil {
			l.order.Remove(e.elem)
			e.elem = nil
		}
		delete(l.windows, key)
	}
	l.mu.Unlock()
}
