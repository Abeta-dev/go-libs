// SPDX-License-Identifier: MIT

package revocation_test

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/abeta-dev/go-libs/revocation"
)

type minimalBackend struct {
	mu      sync.Mutex
	revoked map[string]bool
	err     error
	calls   atomic.Int32
}

func (b *minimalBackend) IsRevoked(_ context.Context, kind revocation.Kind, key string) (bool, error) {
	b.calls.Add(1)
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.err != nil {
		return false, b.err
	}
	return b.revoked[string(kind)+":"+key], nil
}

func (b *minimalBackend) Revoke(_ context.Context, kind revocation.Kind, key string, _ time.Time) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.err != nil {
		return b.err
	}
	if b.revoked == nil {
		b.revoked = make(map[string]bool)
	}
	b.revoked[string(kind)+":"+key] = true
	return nil
}

type failingSubjectBackend struct {
	err error
}

func (f failingSubjectBackend) IsRevoked(context.Context, revocation.Kind, string) (bool, error) {
	return false, f.err
}
func (f failingSubjectBackend) Revoke(context.Context, revocation.Kind, string, time.Time) error {
	return f.err
}
func (f failingSubjectBackend) SubjectRevokedAt(context.Context, string) (time.Time, bool, error) {
	return time.Time{}, false, f.err
}
func (f failingSubjectBackend) RevokeSubjectAt(context.Context, string, time.Time, time.Time) error {
	return f.err
}

func TestMemoryBackend_ValidationAndExpiry(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 17, 9, 0, 0, 0, time.UTC)
	mb := revocation.NewMemoryBackend(nil, revocation.WithMemoryClock(func() time.Time { return now }))

	ctx := context.Background()
	canceled, cancel := context.WithCancel(ctx)
	cancel()

	if _, err := mb.IsRevoked(canceled, revocation.KindToken, "j1"); !errors.Is(err, context.Canceled) {
		t.Fatalf("IsRevoked(canceled) = %v", err)
	}
	if err := mb.Revoke(canceled, revocation.KindToken, "j1", time.Time{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("Revoke(canceled) = %v", err)
	}
	if _, _, err := mb.SubjectRevokedAt(canceled, "u1"); !errors.Is(err, context.Canceled) {
		t.Fatalf("SubjectRevokedAt(canceled) = %v", err)
	}
	if err := mb.RevokeSubjectAt(canceled, "u1", time.Time{}, time.Time{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("RevokeSubjectAt(canceled) = %v", err)
	}

	if _, err := mb.IsRevoked(ctx, "bogus", "j1"); !errors.Is(err, revocation.ErrInvalidKind) {
		t.Fatalf("IsRevoked(bogus) = %v", err)
	}
	if err := mb.Revoke(ctx, "bogus", "j1", time.Time{}); !errors.Is(err, revocation.ErrInvalidKind) {
		t.Fatalf("Revoke(bogus) = %v", err)
	}
	if _, err := mb.IsRevoked(ctx, revocation.KindToken, "   "); !errors.Is(err, revocation.ErrEmptyKey) {
		t.Fatalf("IsRevoked(blank) = %v", err)
	}
	if err := mb.Revoke(ctx, revocation.KindToken, "  ", time.Time{}); !errors.Is(err, revocation.ErrEmptyKey) {
		t.Fatalf("Revoke(blank) = %v", err)
	}
	if _, _, err := mb.SubjectRevokedAt(ctx, " "); !errors.Is(err, revocation.ErrEmptyKey) {
		t.Fatalf("SubjectRevokedAt(blank) = %v", err)
	}
	if err := mb.RevokeSubjectAt(ctx, " ", time.Time{}, time.Time{}); !errors.Is(err, revocation.ErrEmptyKey) {
		t.Fatalf("RevokeSubjectAt(blank) = %v", err)
	}

	// Revoke with expiry and verify expiration cleanup.
	if err := mb.Revoke(ctx, revocation.KindToken, "j1", now.Add(time.Minute)); err != nil {
		t.Fatalf("Revoke: %v", err)
	}
	if rev, err := mb.IsRevoked(ctx, revocation.KindToken, "j1"); err != nil || !rev {
		t.Fatalf("IsRevoked(active) = (%v, %v)", rev, err)
	}
	now = now.Add(time.Minute)
	if rev, err := mb.IsRevoked(ctx, revocation.KindToken, "j1"); err != nil || rev {
		t.Fatalf("IsRevoked(expired) = (%v, %v)", rev, err)
	}

	// RevokeSubjectAt with zero revokedAt defaults to clock.
	if err := mb.RevokeSubjectAt(ctx, "u1", time.Time{}, now.Add(time.Hour)); err != nil {
		t.Fatalf("RevokeSubjectAt: %v", err)
	}
	at, rev, err := mb.SubjectRevokedAt(ctx, "u1")
	if err != nil || !rev || !at.Equal(now) {
		t.Fatalf("SubjectRevokedAt = (%v, %v, %v)", at, rev, err)
	}
}

func TestChecker_PositiveNegativeLRUAndSubjectTimestamps(t *testing.T) {
	t.Parallel()

	if _, err := revocation.NewChecker(nil); !errors.Is(err, revocation.ErrNilBackend) {
		t.Fatalf("NewChecker(nil) err = %v, want ErrNilBackend", err)
	}

	now := time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)
	clockFn := func() time.Time { return now }
	mb := revocation.NewMemoryBackend(revocation.WithMemoryClock(clockFn))

	chk, err := revocation.NewChecker(
		mb,
		nil,
		revocation.WithPositiveTTL(5*time.Minute),
		revocation.WithNegativeTTL(30*time.Second),
		revocation.WithMaxEntries(2),
		revocation.WithClock(clockFn),
	)
	if err != nil {
		t.Fatalf("NewChecker: %v", err)
	}

	ctx := context.Background()

	// Blank keys fail closed.
	if rev, err := chk.IsTokenRevoked(ctx, " "); !rev || !errors.Is(err, revocation.ErrEmptyKey) {
		t.Fatalf("IsTokenRevoked(blank) = (%v, %v)", rev, err)
	}
	if rev, err := chk.IsSubjectRevokedBefore(ctx, "", now); !rev || !errors.Is(err, revocation.ErrEmptyKey) {
		t.Fatalf("IsSubjectRevokedBefore(blank) = (%v, %v)", rev, err)
	}
	if err := chk.RevokeToken(ctx, "", time.Time{}); !errors.Is(err, revocation.ErrEmptyKey) {
		t.Fatalf("RevokeToken(blank) = %v", err)
	}
	if err := chk.RevokeSubject(ctx, "", time.Time{}); !errors.Is(err, revocation.ErrEmptyKey) {
		t.Fatalf("RevokeSubject(blank) = %v", err)
	}

	// Negative lookup cached, then immediately overwritten by RevokeToken.
	if rev, err := chk.IsTokenRevoked(ctx, "jti-1"); err != nil || rev {
		t.Fatalf("initial jti-1 = (%v, %v)", rev, err)
	}
	if err := chk.RevokeToken(ctx, "jti-1", now.Add(time.Minute)); err != nil {
		t.Fatalf("RevokeToken: %v", err)
	}
	if rev, err := chk.IsTokenRevoked(ctx, "jti-1"); err != nil || !rev {
		t.Fatalf("revoked jti-1 = (%v, %v)", rev, err)
	}

	// Subject revocation timestamp precision.
	if rev, err := chk.IsSubjectRevokedBefore(ctx, "usr-1", now.Add(-time.Minute)); err != nil || rev {
		t.Fatalf("initial usr-1 = (%v, %v)", rev, err)
	}
	if err := chk.RevokeSubject(ctx, "usr-1", now.Add(time.Hour)); err != nil {
		t.Fatalf("RevokeSubject: %v", err)
	}
	if rev, err := chk.IsSubjectRevokedBefore(ctx, "usr-1", now.Add(-time.Second)); err != nil || !rev {
		t.Fatalf("issued before revoke = (%v, %v), want true", rev, err)
	}
	if rev, err := chk.IsSubjectRevokedBefore(ctx, "usr-1", time.Time{}); err != nil || !rev {
		t.Fatalf("zero issuedAt = (%v, %v), want true (fail-closed)", rev, err)
	}
	if rev, err := chk.IsSubjectRevokedBefore(ctx, "usr-1", now.Add(time.Second)); err != nil || rev {
		t.Fatalf("issued after revoke = (%v, %v), want false", rev, err)
	}

	// Cache miss positive fetch for subject after Clear().
	chk.Clear()
	if chk.CacheLen() != 0 {
		t.Fatalf("CacheLen after Clear = %d", chk.CacheLen())
	}
	if rev, err := chk.IsSubjectRevokedBefore(ctx, "usr-1", now.Add(-time.Second)); err != nil || !rev {
		t.Fatalf("uncached subject revoke = (%v, %v)", rev, err)
	}
	// Cache miss positive fetch for token.
	if rev, err := chk.IsTokenRevoked(ctx, "jti-1"); err != nil || !rev {
		t.Fatalf("uncached token revoke = (%v, %v)", rev, err)
	}

	// LRU eviction when maxEntries=2.
	_, _ = chk.IsTokenRevoked(ctx, "jti-2")
	if chk.CacheLen() != 2 {
		t.Fatalf("CacheLen after LRU eviction = %d, want 2", chk.CacheLen())
	}

	// Cache expiration + explicit Invalidate.
	now = now.Add(2 * time.Minute)
	if rev, err := chk.IsTokenRevoked(ctx, "jti-2"); err != nil || rev {
		t.Fatalf("post-expiry jti-2 = (%v, %v)", rev, err)
	}
	chk.Invalidate(revocation.KindToken, "jti-2")

	// Revoke with already-past expiry or zero expiry.
	if err := chk.RevokeToken(ctx, "past", now.Add(-time.Second)); err != nil {
		t.Fatalf("RevokeToken(past): %v", err)
	}
	if err := chk.RevokeToken(ctx, "forever", time.Time{}); err != nil {
		t.Fatalf("RevokeToken(forever): %v", err)
	}
}

func TestChecker_FailClosedFailOpenMinimalBackendAndTokenNegativeBypass(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	boom := errors.New("redis unreachable")

	// Minimal 2-method backend (without SubjectRevocationStore).
	minB := &minimalBackend{}
	var observedErr atomic.Int32
	chk, err := revocation.NewChecker(
		minB,
		revocation.WithTokenNegativeTTL(0),
		revocation.WithPositiveTTL(0),
		revocation.WithOnBackendError(func(error) { observedErr.Add(1) }),
	)
	if err != nil {
		t.Fatalf("NewChecker: %v", err)
	}

	// WithTokenNegativeTTL(0) bypasses negative caching on JTI checks.
	_, _ = chk.IsTokenRevoked(ctx, "j1")
	_, _ = chk.IsTokenRevoked(ctx, "j1")
	if minB.calls.Load() != 2 {
		t.Fatalf("expected 2 uncached JTI backend calls, got %d", minB.calls.Load())
	}

	// Minimal backend subject checks (not revoked -> revoked).
	if rev, err := chk.IsSubjectRevokedBefore(ctx, "s1", time.Now()); err != nil || rev {
		t.Fatalf("minimal subject unrevoked = (%v, %v)", rev, err)
	}
	if err := chk.RevokeSubject(ctx, "s1", time.Time{}); err != nil {
		t.Fatalf("minimal RevokeSubject: %v", err)
	}
	chk.Clear()
	if rev, err := chk.IsSubjectRevokedBefore(ctx, "s1", time.Now()); err != nil || !rev {
		t.Fatalf("minimal subject revoked = (%v, %v)", rev, err)
	}

	// Backend errors fail closed by default.
	minB.mu.Lock()
	minB.err = boom
	minB.mu.Unlock()
	chk.Clear()

	if rev, err := chk.IsTokenRevoked(ctx, "j1"); !rev || !errors.Is(err, boom) {
		t.Fatalf("fail-closed token err = (%v, %v)", rev, err)
	}
	if rev, err := chk.IsSubjectRevokedBefore(ctx, "s1", time.Now()); !rev || !errors.Is(err, boom) {
		t.Fatalf("fail-closed subject err = (%v, %v)", rev, err)
	}
	if err := chk.RevokeToken(ctx, "j1", time.Time{}); !errors.Is(err, boom) {
		t.Fatalf("RevokeToken err = %v", err)
	}
	if err := chk.RevokeSubject(ctx, "s1", time.Time{}); !errors.Is(err, boom) {
		t.Fatalf("RevokeSubject err = %v", err)
	}
	if observedErr.Load() != 2 {
		t.Fatalf("observedErr = %d, want 2", observedErr.Load())
	}

	// SubjectRevocationStore error + WithFailOpen(true).
	subFailChk, _ := revocation.NewChecker(failingSubjectBackend{err: boom}, revocation.WithFailOpen(true))
	if rev, err := subFailChk.IsSubjectRevokedBefore(ctx, "s1", time.Now()); rev || err != nil {
		t.Fatalf("fail-open subject = (%v, %v), want (false, nil)", rev, err)
	}
	if err := subFailChk.RevokeSubject(ctx, "s1", time.Time{}); !errors.Is(err, boom) {
		t.Fatalf("failingSubjectBackend RevokeSubject err = %v", err)
	}
}

type raceBackend struct {
	mu      sync.Mutex
	revoked map[string]bool
	entered chan struct{}
	release chan struct{}
	blocked atomic.Bool
}

func (b *raceBackend) IsRevoked(_ context.Context, kind revocation.Kind, key string) (bool, error) {
	b.mu.Lock()
	val := b.revoked[string(kind)+":"+key]
	b.mu.Unlock()
	if !val && b.blocked.CompareAndSwap(false, true) {
		close(b.entered)
		<-b.release
	}
	return val, nil
}

func (b *raceBackend) Revoke(_ context.Context, kind revocation.Kind, key string, _ time.Time) error {
	b.mu.Lock()
	if b.revoked == nil {
		b.revoked = make(map[string]bool)
	}
	b.revoked[string(kind)+":"+key] = true
	b.mu.Unlock()
	return nil
}

func TestMemoryBackend_PruneMonotonicAndCheckerNegativeRace(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 17, 11, 0, 0, 0, time.UTC)
	mb := revocation.NewMemoryBackend(
		revocation.WithMemoryClock(func() time.Time { return now }),
		revocation.WithMemoryPruneThreshold(2),
		revocation.WithMemoryPruneThreshold(0),
	)
	ctx := context.Background()

	// Already-expired Revoke / RevokeSubjectAt do not retain entries.
	_ = mb.Revoke(ctx, revocation.KindToken, "already-exp", now.Add(-time.Second))
	_ = mb.RevokeSubjectAt(ctx, "already-exp-sub", now, now.Add(-time.Second))
	if mb.Len() != 0 {
		t.Fatalf("Len after already-expired writes = %d, want 0", mb.Len())
	}

	// Out-of-order RevokeSubjectAt never downgrades active revokedAt backwards.
	newer := now.Add(-time.Minute)
	older := now.Add(-5 * time.Minute)
	_ = mb.RevokeSubjectAt(ctx, "usr-mono", newer, now.Add(time.Hour))
	_ = mb.RevokeSubjectAt(ctx, "usr-mono", older, now.Add(time.Hour))
	gotAt, rev, err := mb.SubjectRevokedAt(ctx, "usr-mono")
	if err != nil || !rev || !gotAt.Equal(newer) {
		t.Fatalf("monotonic SubjectRevokedAt = (%v, %v, %v), want %v", gotAt, rev, err, newer)
	}

	// Opportunistic write pruning & explicit PruneExpired prevent unbounded memory growth.
	_ = mb.Revoke(ctx, revocation.KindToken, "t1", now.Add(time.Second))
	now = now.Add(2 * time.Second)
	// len(items) == 2 >= pruneThreshold(2) triggers opportunistic sweep of expired t1.
	_ = mb.Revoke(ctx, revocation.KindToken, "t2", now.Add(time.Second))
	if mb.Len() != 2 { // usr-mono + t2
		t.Fatalf("Len after opportunistic prune = %d, want 2", mb.Len())
	}
	now = now.Add(2 * time.Second)
	if pruned := mb.PruneExpired(); pruned != 1 {
		t.Fatalf("PruneExpired() = %d, want 1", pruned)
	}

	// Checker TOCTOU race: concurrent RevokeToken must NOT be overwritten by stale negative lookup.
	rb := &raceBackend{
		entered: make(chan struct{}),
		release: make(chan struct{}),
	}
	chk, err := revocation.NewChecker(rb, revocation.WithNegativeTTL(time.Minute), revocation.WithPositiveTTL(time.Minute))
	if err != nil {
		t.Fatalf("NewChecker: %v", err)
	}

	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = chk.IsTokenRevoked(ctx, "race-jti")
	}()
	<-rb.entered
	if err := chk.RevokeToken(ctx, "race-jti", time.Time{}); err != nil {
		t.Fatalf("RevokeToken: %v", err)
	}
	close(rb.release)
	<-done

	revoked, err := chk.IsTokenRevoked(ctx, "race-jti")
	if err != nil || !revoked {
		t.Fatalf("post-race IsTokenRevoked = (%v, %v), want (true, nil)", revoked, err)
	}
}

type controlledSubjectBackend struct {
	onSubjectAt func(ctx context.Context, subjectID string) (time.Time, bool, error)
	onIsRevoked func(ctx context.Context, kind revocation.Kind, key string) (bool, error)
}

func (b *controlledSubjectBackend) IsRevoked(ctx context.Context, kind revocation.Kind, key string) (bool, error) {
	if b.onIsRevoked != nil {
		return b.onIsRevoked(ctx, kind, key)
	}
	return false, nil
}

func (b *controlledSubjectBackend) Revoke(context.Context, revocation.Kind, string, time.Time) error {
	return nil
}

func (b *controlledSubjectBackend) SubjectRevokedAt(ctx context.Context, subjectID string) (time.Time, bool, error) {
	return b.onSubjectAt(ctx, subjectID)
}

func (b *controlledSubjectBackend) RevokeSubjectAt(context.Context, string, time.Time, time.Time) error {
	return nil
}

func TestChecker_Round2PositiveGenCheckMonotonicRevokedAtAndPanicHook(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	clockFn := func() time.Time { return now }

	// 1. Concurrent Invalidate() during slow SubjectRevokedAt positive lookup must NOT cache stale result.
	invEntered := make(chan struct{})
	invRelease := make(chan struct{})
	var invLookupCount atomic.Int32
	invBackend := &controlledSubjectBackend{
		onSubjectAt: func(_ context.Context, _ string) (time.Time, bool, error) {
			if invLookupCount.Add(1) == 1 {
				close(invEntered)
				<-invRelease
				return now.Add(-time.Minute), true, nil
			}
			return time.Time{}, false, nil
		},
	}
	invChk, err := revocation.NewChecker(invBackend, revocation.WithClock(clockFn), revocation.WithPositiveTTL(5*time.Minute))
	if err != nil {
		t.Fatalf("NewChecker: %v", err)
	}
	slowDone := make(chan struct{})
	go func() {
		defer close(slowDone)
		_, _ = invChk.IsSubjectRevokedBefore(ctx, "usr-inv", now.Add(-2*time.Minute))
	}()
	<-invEntered
	invChk.Invalidate(revocation.KindSubject, "usr-inv")
	close(invRelease)
	<-slowDone

	if invChk.CacheLen() != 0 {
		t.Fatalf("stale positive lookup cached after Invalidate: CacheLen = %d, want 0", invChk.CacheLen())
	}
	if rev, err := invChk.IsSubjectRevokedBefore(ctx, "usr-inv", now.Add(-2*time.Minute)); err != nil || rev {
		t.Fatalf("post-invalidate lookup = (%v, %v), want (false, nil)", rev, err)
	}

	// 2. Out-of-order concurrent SubjectRevokedAt lookups at same gen must preserve newer revokedAt monotonically.
	olderT := now.Add(-5 * time.Minute)
	newerT := now.Add(-1 * time.Minute)
	betweenT := now.Add(-3 * time.Minute)
	monoEntered := make(chan struct{})
	monoRelease := make(chan struct{})
	var monoCall atomic.Int32
	monoBackend := &controlledSubjectBackend{
		onSubjectAt: func(_ context.Context, _ string) (time.Time, bool, error) {
			if monoCall.Add(1) == 1 {
				close(monoEntered)
				<-monoRelease
				return olderT, true, nil
			}
			return newerT, true, nil
		},
	}
	monoChk, err := revocation.NewChecker(monoBackend, revocation.WithClock(clockFn), revocation.WithPositiveTTL(5*time.Minute))
	if err != nil {
		t.Fatalf("NewChecker: %v", err)
	}
	olderDone := make(chan struct{})
	go func() {
		defer close(olderDone)
		_, _ = monoChk.IsSubjectRevokedBefore(ctx, "usr-mono", now.Add(-10*time.Minute))
	}()
	<-monoEntered
	// Fast lookup caches newerT first (same gen).
	if rev, err := monoChk.IsSubjectRevokedBefore(ctx, "usr-mono", betweenT); err != nil || !rev {
		t.Fatalf("newerT check = (%v, %v), want (true, nil)", rev, err)
	}
	// Release slow lookup returning olderT; it must NOT downgrade cached newerT!
	close(monoRelease)
	<-olderDone
	if rev, err := monoChk.IsSubjectRevokedBefore(ctx, "usr-mono", betweenT); err != nil || !rev {
		t.Fatalf("after out-of-order olderT lookup, token at betweenT = (%v, %v), want (true, nil)", rev, err)
	}

	// 3. Out-of-order stale negative lookup at same gen must NOT overwrite an unexpired positive decision.
	negEntered := make(chan struct{})
	negRelease := make(chan struct{})
	var negCall atomic.Int32
	negBackend := &controlledSubjectBackend{
		onIsRevoked: func(_ context.Context, _ revocation.Kind, _ string) (bool, error) {
			if negCall.Add(1) == 1 {
				close(negEntered)
				<-negRelease
				return false, nil
			}
			return true, nil
		},
	}
	negChk, err := revocation.NewChecker(negBackend, revocation.WithClock(clockFn), revocation.WithPositiveTTL(5*time.Minute), revocation.WithNegativeTTL(time.Minute))
	if err != nil {
		t.Fatalf("NewChecker: %v", err)
	}
	negDone := make(chan struct{})
	go func() {
		defer close(negDone)
		_, _ = negChk.IsTokenRevoked(ctx, "jti-mono")
	}()
	<-negEntered
	if rev, err := negChk.IsTokenRevoked(ctx, "jti-mono"); err != nil || !rev {
		t.Fatalf("fast positive check = (%v, %v), want (true, nil)", rev, err)
	}
	close(negRelease)
	<-negDone
	if rev, err := negChk.IsTokenRevoked(ctx, "jti-mono"); err != nil || !rev {
		t.Fatalf("stale negative overwrote positive decision: (%v, %v)", rev, err)
	}

	// 4. Panicking onBackendError observer must NOT crash caller and preserves fail-closed semantics.
	boom := errors.New("backend offline")
	panicChk, err := revocation.NewChecker(
		failingSubjectBackend{err: boom},
		revocation.WithOnBackendError(func(error) { panic("observer panic") }),
	)
	if err != nil {
		t.Fatalf("NewChecker: %v", err)
	}
	if rev, err := panicChk.IsTokenRevoked(ctx, "jti-boom"); !rev || !errors.Is(err, boom) {
		t.Fatalf("panic observer fail-closed = (%v, %v), want (true, boom)", rev, err)
	}
}

func TestChecker_SubjectAllowHonorsNegativeTTLAndZeroNegativeTTL(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	now := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	clockFn := func() time.Time { return now }

	// 1. Subject revoked at T=0, new token issued at T+10s, second revocation occurs in backend at T+35s.
	//    ALLOW decisions must honor negativeTTL (30s), NOT positiveTTL (5m)!
	mb := revocation.NewMemoryBackend(revocation.WithMemoryClock(clockFn))
	var lookups atomic.Int32
	wrapped := &controlledSubjectBackend{
		onSubjectAt: func(ctx context.Context, subjectID string) (time.Time, bool, error) {
			lookups.Add(1)
			return mb.SubjectRevokedAt(ctx, subjectID)
		},
	}

	if err := mb.RevokeSubjectAt(ctx, "usr-revoked", now, now.Add(time.Hour)); err != nil {
		t.Fatalf("RevokeSubjectAt #1: %v", err)
	}
	chk, err := revocation.NewChecker(
		wrapped,
		revocation.WithClock(clockFn),
		revocation.WithPositiveTTL(5*time.Minute),
		revocation.WithNegativeTTL(30*time.Second),
	)
	if err != nil {
		t.Fatalf("NewChecker: %v", err)
	}

	// Populate cache with revocation at T=0.
	if rev, err := chk.IsSubjectRevokedBefore(ctx, "usr-revoked", now.Add(-time.Second)); err != nil || !rev {
		t.Fatalf("old token check = (%v, %v), want (true, nil)", rev, err)
	}
	if lookups.Load() != 1 {
		t.Fatalf("lookups = %d, want 1", lookups.Load())
	}

	// Token issued at T+10s checked at T+15s (< 30s negativeTTL) is served ALLOW from cache.
	tok2IssuedAt := now.Add(10 * time.Second)
	now = now.Add(15 * time.Second)
	if rev, err := chk.IsSubjectRevokedBefore(ctx, "usr-revoked", tok2IssuedAt); err != nil || rev {
		t.Fatalf("tok2 within negativeTTL = (%v, %v), want (false, nil)", rev, err)
	}
	if lookups.Load() != 1 {
		t.Fatalf("expected cached ALLOW within negativeTTL, lookups = %d", lookups.Load())
	}

	// Remote node revokes usr-revoked again at T+25s (after tok2IssuedAt).
	now = now.Add(10 * time.Second) // T+25s
	if err := mb.RevokeSubjectAt(ctx, "usr-revoked", now, now.Add(time.Hour)); err != nil {
		t.Fatalf("RevokeSubjectAt #2: %v", err)
	}

	// At T+31s (> 30s negativeTTL, still << 5m positiveTTL):
	// - Old token (issued before T=0) STILL hits positive cache (monotonic true)!
	// - New token (tok2IssuedAt) MUST re-query subjectStore and observe the T+25s revocation!
	now = now.Add(6 * time.Second) // T+31s
	if rev, err := chk.IsSubjectRevokedBefore(ctx, "usr-revoked", tok2IssuedAt.Add(-time.Minute)); err != nil || !rev {
		t.Fatalf("old token monotonic positive cache = (%v, %v), want (true, nil)", rev, err)
	}
	if lookups.Load() != 1 {
		t.Fatalf("old token should stay cached for positiveTTL, lookups = %d", lookups.Load())
	}
	if rev, err := chk.IsSubjectRevokedBefore(ctx, "usr-revoked", tok2IssuedAt); err != nil || !rev {
		t.Fatalf("tok2 served stale ALLOW after negativeTTL! got (%v, %v)", rev, err)
	}
	if lookups.Load() != 2 {
		t.Fatalf("expected backend re-query after negativeTTL, lookups = %d", lookups.Load())
	}

	// 2. WithNegativeTTL(0) MUST NEVER serve cached ALLOW even immediately after caching a revocation.
	now = time.Date(2026, 12, 21, 11, 0, 0, 0, time.UTC)
	var zeroNegLookups atomic.Int32
	mbZero := revocation.NewMemoryBackend(revocation.WithMemoryClock(clockFn))
	_ = mbZero.RevokeSubjectAt(ctx, "usr-zero", now, now.Add(time.Hour))
	chkZero, err := revocation.NewChecker(
		&controlledSubjectBackend{
			onSubjectAt: func(ctx context.Context, subjectID string) (time.Time, bool, error) {
				zeroNegLookups.Add(1)
				return mbZero.SubjectRevokedAt(ctx, subjectID)
			},
		},
		revocation.WithClock(clockFn),
		revocation.WithPositiveTTL(5*time.Minute),
		revocation.WithNegativeTTL(0),
	)
	if err != nil {
		t.Fatalf("NewChecker(zeroNeg): %v", err)
	}
	// Populate positive cache.
	if rev, err := chkZero.IsSubjectRevokedBefore(ctx, "usr-zero", now.Add(-time.Second)); err != nil || !rev {
		t.Fatalf("zeroNeg positive = (%v, %v)", rev, err)
	}
	// Checking a newer token immediately MUST re-query subjectStore!
	newTok := now.Add(time.Second)
	if rev, err := chkZero.IsSubjectRevokedBefore(ctx, "usr-zero", newTok); err != nil || rev {
		t.Fatalf("zeroNeg fresh allow = (%v, %v)", rev, err)
	}
	if zeroNegLookups.Load() != 2 {
		t.Fatalf("WithNegativeTTL(0) must re-query backend for ALLOW, lookups = %d", zeroNegLookups.Load())
	}
	// Revoke again out-of-band; immediate next check MUST detect revocation with zero delay.
	_ = mbZero.RevokeSubjectAt(ctx, "usr-zero", newTok.Add(time.Second), now.Add(time.Hour))
	if rev, err := chkZero.IsSubjectRevokedBefore(ctx, "usr-zero", newTok); err != nil || !rev {
		t.Fatalf("WithNegativeTTL(0) missed immediate new revocation: (%v, %v)", rev, err)
	}
	if zeroNegLookups.Load() != 3 {
		t.Fatalf("expected 3rd backend query with NegativeTTL=0, got %d", zeroNegLookups.Load())
	}
}

func TestRevocation_NeverShortenOrDeleteActiveLongerRevocation(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	clockFn := func() time.Time { return now }

	mb := revocation.NewMemoryBackend(revocation.WithMemoryClock(clockFn))
	chk, err := revocation.NewChecker(
		mb,
		revocation.WithClock(clockFn),
		revocation.WithPositiveTTL(10*time.Minute),
		revocation.WithNegativeTTL(time.Minute),
	)
	if err != nil {
		t.Fatalf("NewChecker: %v", err)
	}

	// 1. Revoke token for 1 hour, then replay with an already-expired timestamp and a shorter 2-minute timestamp.
	if err := chk.RevokeToken(ctx, "jti-long", now.Add(time.Hour)); err != nil {
		t.Fatalf("RevokeToken(1h): %v", err)
	}
	if err := chk.RevokeToken(ctx, "jti-long", now.Add(-time.Second)); err != nil {
		t.Fatalf("RevokeToken(past): %v", err)
	}
	if err := chk.RevokeToken(ctx, "jti-long", now.Add(2*time.Minute)); err != nil {
		t.Fatalf("RevokeToken(2m): %v", err)
	}
	// Also extend to permanent (zero) and attempt shortening back to 5m.
	if err := chk.RevokeToken(ctx, "jti-perm", time.Time{}); err != nil {
		t.Fatalf("RevokeToken(perm): %v", err)
	}
	if err := chk.RevokeToken(ctx, "jti-perm", now.Add(5*time.Minute)); err != nil {
		t.Fatalf("RevokeToken(perm->5m): %v", err)
	}

	// Advance 8 minutes: both jti-long (1h backend, 10m cache) and jti-perm (permanent) must STILL be revoked!
	now = now.Add(8 * time.Minute)
	if rev, err := chk.IsTokenRevoked(ctx, "jti-long"); err != nil || !rev {
		t.Fatalf("jti-long shortened prematurely: (%v, %v)", rev, err)
	}
	if rev, err := mb.IsRevoked(ctx, revocation.KindToken, "jti-long"); err != nil || !rev {
		t.Fatalf("backend jti-long shortened prematurely: (%v, %v)", rev, err)
	}
	now = now.Add(2 * time.Hour)
	if rev, err := mb.IsRevoked(ctx, revocation.KindToken, "jti-perm"); err != nil || !rev {
		t.Fatalf("backend permanent revocation shortened: (%v, %v)", rev, err)
	}

	// 2. Subject revocation: extending expiry advances monotonically, while earlier/past expiries never shorten/delete.
	now = time.Date(2026, 12, 21, 15, 0, 0, 0, time.UTC)
	if err := mb.RevokeSubjectAt(ctx, "sub-long", now, now.Add(10*time.Minute)); err != nil {
		t.Fatalf("RevokeSubjectAt(10m): %v", err)
	}
	// Extend from 10m to 1h.
	if err := mb.RevokeSubjectAt(ctx, "sub-long", now.Add(time.Second), now.Add(time.Hour)); err != nil {
		t.Fatalf("RevokeSubjectAt(1h): %v", err)
	}
	// Attempt to delete via past expiry or shorten to 5m.
	if err := mb.RevokeSubjectAt(ctx, "sub-long", now, now.Add(-time.Minute)); err != nil {
		t.Fatalf("RevokeSubjectAt(past): %v", err)
	}
	if err := mb.RevokeSubjectAt(ctx, "sub-long", now, now.Add(5*time.Minute)); err != nil {
		t.Fatalf("RevokeSubjectAt(5m): %v", err)
	}
	now = now.Add(30 * time.Minute)
	if _, rev, err := mb.SubjectRevokedAt(ctx, "sub-long"); err != nil || !rev {
		t.Fatalf("sub-long shortened or deleted: (%v, %v)", rev, err)
	}
}

func TestChecker_SlowBackendLookupDoesNotExtendNegativeTTL(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	now := time.Date(2026, 12, 21, 16, 0, 0, 0, time.UTC)
	clockFn := func() time.Time { return now }

	var calls atomic.Int32
	slowBackend := &controlledSubjectBackend{
		onIsRevoked: func(_ context.Context, _ revocation.Kind, _ string) (bool, error) {
			n := calls.Add(1)
			if n == 1 {
				// Simulate a 25s slow RPC when negativeTTL is 30s.
				now = now.Add(25 * time.Second)
				return false, nil
			}
			if n == 2 {
				// Simulate a 35s RPC exceeding negativeTTL (must NOT be cached).
				now = now.Add(35 * time.Second)
				return false, nil
			}
			return true, nil
		},
	}

	chk, err := revocation.NewChecker(
		slowBackend,
		revocation.WithClock(clockFn),
		revocation.WithNegativeTTL(30*time.Second),
	)
	if err != nil {
		t.Fatalf("NewChecker: %v", err)
	}

	// Call #1 starts at T=0, returns at T=25s -> cached until T=30s (NOT T=55s!).
	if rev, err := chk.IsTokenRevoked(ctx, "jti-slow"); err != nil || rev {
		t.Fatalf("call #1 = (%v, %v), want (false, nil)", rev, err)
	}
	// At T=29s, still within T0+30s -> cache hit.
	now = now.Add(4 * time.Second) // T=29s
	if rev, err := chk.IsTokenRevoked(ctx, "jti-slow"); err != nil || rev {
		t.Fatalf("T=29s hit = (%v, %v), want (false, nil)", rev, err)
	}
	if calls.Load() != 1 {
		t.Fatalf("expected cache hit at T=29s, backend calls = %d", calls.Load())
	}

	// At T=30s, T0+30s has elapsed -> must re-query backend (call #2 stalls 35s and must NOT cache).
	now = now.Add(time.Second) // T=30s
	if rev, err := chk.IsTokenRevoked(ctx, "jti-slow"); err != nil || rev {
		t.Fatalf("call #2 = (%v, %v), want (false, nil)", rev, err)
	}
	if chk.CacheLen() != 0 {
		t.Fatalf("stale result from RPC slower than negativeTTL must not be cached, CacheLen = %d", chk.CacheLen())
	}

	// Immediate next call hits backend (call #3 returns revoked=true).
	if rev, err := chk.IsTokenRevoked(ctx, "jti-slow"); err != nil || !rev {
		t.Fatalf("call #3 = (%v, %v), want (true, nil)", rev, err)
	}
}

func ExampleChecker() {
	backend := revocation.NewMemoryBackend()
	checker, _ := revocation.NewChecker(backend)
	_ = checker.RevokeToken(context.Background(), "jti_abc", time.Now().Add(time.Hour))
	revoked, _ := checker.IsTokenRevoked(context.Background(), "jti_abc")
	fmt.Println(revoked)
	// Output:
	// true
}
