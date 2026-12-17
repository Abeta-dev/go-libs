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

func ExampleChecker() {
	backend := revocation.NewMemoryBackend()
	checker, _ := revocation.NewChecker(backend)
	_ = checker.RevokeToken(context.Background(), "jti_abc", time.Now().Add(time.Hour))
	revoked, _ := checker.IsTokenRevoked(context.Background(), "jti_abc")
	fmt.Println(revoked)
	// Output:
	// true
}
