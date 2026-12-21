// SPDX-License-Identifier: MIT

package ratelimit

import (
	"math"
	"testing"
	"time"

	"github.com/abeta-dev/go-libs/clock"
)

func TestDeterministic_TokenBucket_AllBranches(t *testing.T) {
	fc := clock.NewFake()
	tb := NewTokenBucket(5, time.Second, WithClock(fc))

	// 1. AllowN <= 0 returns true
	if !tb.AllowN("k1", 0) {
		t.Fatal("AllowN(0) must return true")
	}

	// 2. Consume all tokens
	if !tb.AllowN("k1", 5) {
		t.Fatal("expected 5 tokens allowed")
	}

	// 3. Excess request fails
	if tb.AllowN("k1", 1) {
		t.Fatal("expected request rejected when out of tokens")
	}

	// 4. Advance 1s -> refill 1 token (< capacity 5) -> triggers 'else' branch
	fc.Add(1 * time.Second)
	if !tb.AllowN("k1", 1) {
		t.Fatal("expected 1 token allowed after 1s")
	}

	// 5. Advance 10s -> refill 10 tokens (>= capacity 5) -> triggers 'if tokens >= capacity'
	fc.Add(10 * time.Second)
	if !tb.AllowN("k1", 1) {
		t.Fatal("expected token allowed after capping to capacity")
	}

	// 6. Remaining() with tokens + refill > capacity
	fc.Add(10 * time.Second)
	rem := tb.Remaining("k1")
	if rem != 5 {
		t.Fatalf("expected remaining capped at 5, got %d", rem)
	}

	// 7. Test maybeGC with both idle and non-idle buckets
	bOld := tb.getBucket("old-key")
	bOld.mu.Lock()
	bOld.last = fc.Now().Add(-10 * time.Hour)
	bOld.mu.Unlock()

	fc.Add(6 * time.Minute)
	// Refresh fresh-key so its last is current
	tb.Allow("fresh-key")

	tb.maybeGC()

	tb.mu.RLock()
	_, oldExists := tb.buckets["old-key"]
	_, freshExists := tb.buckets["fresh-key"]
	tb.mu.RUnlock()

	if oldExists {
		t.Fatal("expected old-key deleted by GC")
	}
	if !freshExists {
		t.Fatal("expected fresh-key retained by GC")
	}

	// 8. Deterministic double-checked locking in getBucket
	tb.preLockHook = func() {
		tb.mu.Lock()
		tb.buckets["det-double-check"] = &tbBucket{tokens: 5, last: fc.Now()}
		tb.mu.Unlock()
		tb.preLockHook = nil
	}
	bDet := tb.getBucket("det-double-check")
	if bDet == nil {
		t.Fatal("expected non-nil bucket from double-checked lock")
	}
}

func TestDeterministic_SlidingWindow_AllBranches(t *testing.T) {
	fc := clock.NewFake()
	sw := NewSlidingWindow(5, 10*time.Second, WithClock(fc))

	// 1. AllowN <= 0 returns true
	if !sw.AllowN("k2", 0) {
		t.Fatal("AllowN(0) must return true")
	}

	// 2. Consume all limit
	if !sw.AllowN("k2", 5) {
		t.Fatal("expected 5 allowed")
	}

	// 3. Excess request fails
	if sw.AllowN("k2", 1) {
		t.Fatal("expected rejected when limit reached")
	}

	// 4. Same window advance (Equal currWindowStart)
	e := sw.getEntry("k2")
	e.advance(fc.Now(), 10*time.Second)

	// 5. Next window rollover: currentWindow.Equal(currWindowStart.Add(window))
	fc.Add(12 * time.Second)
	if !sw.Allow("k2") {
		t.Fatal("expected allowed in next window")
	}

	// 6. Multiple windows gap: currentWindow.After(currWindowStart.Add(window))
	fc.Add(35 * time.Second)
	if !sw.Allow("k2") {
		t.Fatal("expected allowed after multiple windows")
	}

	// 7. Remaining() in sliding window
	rem := sw.Remaining("k2")
	if rem < 0 || rem > 5 {
		t.Fatalf("invalid remaining: %d", rem)
	}

	// 8. Test maybeGC with both idle and non-idle entries
	eOld := sw.getEntry("old-sw")
	eOld.mu.Lock()
	eOld.currWindowStart = fc.Now().Add(-10 * time.Hour)
	eOld.mu.Unlock()

	fc.Add(6 * time.Minute)
	// Refresh fresh-sw so its window is current
	sw.Allow("fresh-sw")

	sw.maybeGC()

	sw.mu.RLock()
	_, oldExists := sw.windows["old-sw"]
	_, freshExists := sw.windows["fresh-sw"]
	sw.mu.RUnlock()

	if oldExists {
		t.Fatal("expected old-sw deleted by GC")
	}
	if !freshExists {
		t.Fatal("expected fresh-sw retained by GC")
	}

	// 9. Deterministic double-checked locking in getEntry
	sw.preLockHook = func() {
		sw.mu.Lock()
		sw.windows["det-sw-double-check"] = &swEntry{currWindowStart: fc.Now(), currCount: 0, prevCount: 0}
		sw.mu.Unlock()
		sw.preLockHook = nil
	}
	eDet := sw.getEntry("det-sw-double-check")
	if eDet == nil {
		t.Fatal("expected non-nil entry from double-checked lock")
	}

	// 10. Atomic AllowRemaining on SlidingWindowLimiter (current-window full vs prev-window decay)
	sw2 := NewSlidingWindow(2, 10*time.Second, WithClock(fc))
	fc.Set(time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC))
	ok1, rem1, retry1 := sw2.AllowRemaining("atomic")
	if !ok1 || rem1 != 1 || retry1 != 0 {
		t.Fatalf("1st AllowRemaining = (%v, %d, %v), want (true, 1, 0)", ok1, rem1, retry1)
	}
	ok2, rem2, retry2 := sw2.AllowRemaining("atomic")
	if !ok2 || rem2 != 0 || retry2 != 0 {
		t.Fatalf("2nd AllowRemaining = (%v, %d, %v), want (true, 0, 0)", ok2, rem2, retry2)
	}
	// Current window exhausted at +3s -> retryAfter = 7s
	fc.Add(3 * time.Second)
	ok3, rem3, retry3 := sw2.AllowRemaining("atomic")
	if ok3 || rem3 != 0 || retry3 != 7*time.Second {
		t.Fatalf("3rd AllowRemaining = (%v, %d, %v), want (false, 0, 7s)", ok3, rem3, retry3)
	}
	// Roll into next window (+7s => 10s mark): prevCount=2, currCount=0, elapsed=0 -> need 5s decay
	fc.Add(7 * time.Second)
	ok4, rem4, retry4 := sw2.AllowRemaining("atomic")
	if ok4 || rem4 != 0 || retry4 != 5*time.Second {
		t.Fatalf("4th AllowRemaining = (%v, %d, %v), want (false, 0, 5s)", ok4, rem4, retry4)
	}
	fc.Add(5 * time.Second)
	ok5, rem5, retry5 := sw2.AllowRemaining("atomic")
	if !ok5 || rem5 != 0 || retry5 != 0 {
		t.Fatalf("5th AllowRemaining = (%v, %d, %v), want (true, 0, 0)", ok5, rem5, retry5)
	}
}

func TestSlidingWindow_GC_SurvivesLongWindowMidWindow(t *testing.T) {
	fc := clock.NewFake()
	fc.Set(time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC))

	// 1-hour window with limit 3: default idleTimeout must be max(5m, 2*1h) = 2h.
	sw := NewSlidingWindow(3, time.Hour, WithClock(fc))
	if sw.idleTimeout != 2*time.Hour {
		t.Fatalf("idleTimeout = %v, want 2h", sw.idleTimeout)
	}
	for i := range 3 {
		if !sw.Allow("attacker") {
			t.Fatalf("initial req %d should be allowed", i+1)
		}
	}
	if sw.Allow("attacker") {
		t.Fatal("4th request must be denied")
	}

	// Advance 6 minutes (> 5m gcInterval): trigger maybeGC via a new key.
	// Active 1-hour window MUST NOT be wiped mid-window.
	fc.Add(6 * time.Minute)
	if !sw.Allow("other-key") {
		t.Fatal("other-key should be allowed")
	}
	if sw.Allow("attacker") {
		t.Fatal("GC bypass: attacker was allowed mid-window after 6m GC")
	}

	// Advance to +1h20m (next window, prevCount=3 carries 2/3 weight = 2.0 -> 2 more exceeds 3).
	fc.Add(74 * time.Minute)
	sw.Allow("other-key-2")
	if rem := sw.Remaining("attacker"); rem != 1 {
		t.Fatalf("expected Remaining=1 from preserved prevCount, got %d", rem)
	}
	if sw.AllowN("attacker", 2) {
		t.Fatal("GC bypass: prevCount evicted before 2*window elapsed")
	}

	// Advance past 2*window from currWindowStart: now safe to evict.
	fc.Add(2*time.Hour + time.Minute)
	sw.Allow("other-key-3")
	sw.mu.RLock()
	_, exists := sw.windows["attacker"]
	sw.mu.RUnlock()
	if exists {
		t.Fatal("expected attacker entry evicted once >= 2*window elapsed")
	}

	// Overflow-safe window clamping.
	swOverflow := NewSlidingWindow(1, time.Duration(math.MaxInt64), WithClock(fc))
	if swOverflow.idleTimeout != time.Duration(math.MaxInt64) {
		t.Fatalf("overflow idleTimeout = %v, want MaxInt64", swOverflow.idleTimeout)
	}
}

func TestTokenBucket_GC_SurvivesLongRefillWindow(t *testing.T) {
	fc := clock.NewFake()
	fc.Set(time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC))

	// 5 tokens, 12m/token -> fullRefill = 60m, idleTimeout = 60m.
	tb := NewTokenBucket(5, 12*time.Minute, WithClock(fc))
	if tb.idleTimeout != time.Hour {
		t.Fatalf("idleTimeout = %v, want 1h", tb.idleTimeout)
	}
	if !tb.AllowN("attacker", 5) {
		t.Fatal("expected initial 5 tokens allowed")
	}
	if tb.Allow("attacker") {
		t.Fatal("6th request must be denied")
	}

	// Advance 6 minutes (> 5m gcInterval): trigger maybeGC via a new key.
	// Exhausted bucket MUST NOT be wiped before full refill.
	fc.Add(6 * time.Minute)
	if !tb.Allow("other-key") {
		t.Fatal("other-key should be allowed")
	}
	if tb.Allow("attacker") {
		t.Fatal("GC bypass: exhausted token bucket was reset after 6m GC")
	}

	// Even if idleTimeout were artificially shortened, maybeGC must not evict
	// a bucket whose elapsed time < fullRefill.
	tb.mu.Lock()
	tb.idleTimeout = time.Minute
	tb.mu.Unlock()
	fc.Add(5 * time.Minute) // total 11m < 60m fullRefill
	tb.Allow("other-key-2")
	if tb.Allow("attacker") {
		t.Fatal("GC bypass: bucket evicted before fullRefill elapsed")
	}

	// Restore idleTimeout and advance past fullRefill (60m): GC now evicts cleanly.
	tb.mu.Lock()
	tb.idleTimeout = time.Hour
	tb.mu.Unlock()
	fc.Add(61 * time.Minute)
	tb.Allow("other-key-3")
	tb.mu.RLock()
	_, exists := tb.buckets["attacker"]
	tb.mu.RUnlock()
	if exists {
		t.Fatal("expected fully refilled idle bucket to be evicted by GC")
	}

	// Overflow-safe fullRefill clamping.
	tbOverflow := NewTokenBucket(1000, time.Duration(math.MaxInt64/10), WithClock(fc))
	if tbOverflow.idleTimeout != time.Duration(math.MaxInt64) {
		t.Fatalf("overflow idleTimeout = %v, want MaxInt64", tbOverflow.idleTimeout)
	}
}

func TestTokenBucket_BackwardClockSkewAndHugeElapsedOverflow(t *testing.T) {
	fc := clock.NewFake()
	t0 := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	fc.Set(t0)

	tb := NewTokenBucket(5, time.Second, WithClock(fc))
	if !tb.AllowN("skew", 3) {
		t.Fatal("expected 3 tokens allowed")
	}

	// Simulate backward wall-clock jump: Remaining must NEVER go negative.
	fc.Set(t0.Add(-10 * time.Second))
	if rem := tb.Remaining("skew"); rem != 2 {
		t.Fatalf("Remaining after backward clock jump = %d, want 2", rem)
	}
	if !tb.Allow("skew") {
		t.Fatal("expected 1 token allowed during backward clock skew")
	}

	// Huge elapsed duration with 1ns refill rate must saturate cleanly at capacity without int overflow.
	tbFast := NewTokenBucket(5, time.Nanosecond, WithClock(fc))
	if !tbFast.AllowN("huge", 5) {
		t.Fatal("expected initial 5 tokens allowed")
	}
	fc.Set(t0.Add(200 * 365 * 24 * time.Hour))
	if rem := tbFast.Remaining("huge"); rem != 5 {
		t.Fatalf("Remaining after huge elapsed = %d, want 5", rem)
	}
	if !tbFast.Allow("huge") {
		t.Fatal("Allow after huge elapsed should succeed without signed overflow")
	}
	if rem := tbFast.Remaining("huge"); rem != 4 {
		t.Fatalf("Remaining after post-huge Allow = %d, want 4", rem)
	}
}
