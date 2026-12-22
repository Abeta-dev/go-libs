// SPDX-License-Identifier: MIT

package sse_test

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	"github.com/abeta-dev/go-libs/sse"
)

func TestHub_SubscribePublishSilentAndQuotas(t *testing.T) {
	t.Parallel()

	hub := sse.NewHub(
		nil,
		sse.WithShardCount(0),
		sse.WithShardCount(8),
		sse.WithMaxPerKey(0),
		sse.WithMaxPerKey(3),
		sse.WithBufferSize(0),
		sse.WithBufferSize(2),
	)
	defer hub.CloseAll()

	// Unsubscribe nil and zero-value Subscription are safe no-ops
	hub.Unsubscribe(nil)
	hub.Unsubscribe(&sse.Subscription{})

	// Cross-hub Unsubscribe must not close a live subscription owned by another hub.
	otherHub := sse.NewHub(sse.WithShardCount(2))
	defer otherHub.CloseAll()
	foreignSub, err := otherHub.Subscribe("room-1")
	if err != nil {
		t.Fatalf("otherHub.Subscribe: %v", err)
	}

	sub1, err := hub.Subscribe("room-1", nil)
	if err != nil {
		t.Fatalf("Subscribe sub1: %v", err)
	}
	hub.Unsubscribe(foreignSub)
	if got := otherHub.Publish("room-1", sse.Event{Event: "alive", Data: "still-open"}); got != 1 {
		t.Fatalf("cross-hub Unsubscribe closed foreign subscription: delivered = %d, want 1", got)
	}
	otherHub.Unsubscribe(foreignSub)
	sub2, err := hub.Subscribe("room-1")
	if err != nil {
		t.Fatalf("Subscribe sub2: %v", err)
	}
	silentSub, err := hub.Subscribe("room-1", sse.WithSilent())
	if err != nil {
		t.Fatalf("Subscribe silentSub: %v", err)
	}

	if sub1.Silent() || !silentSub.Silent() {
		t.Fatalf("unexpected Silent flags: sub1=%v silentSub=%v", sub1.Silent(), silentSub.Silent())
	}
	if got := hub.ActiveCount("room-1"); got != 2 {
		t.Fatalf("ActiveCount = %d, want 2 (excluding silent)", got)
	}
	if got := hub.TotalStreams(); got != 3 {
		t.Fatalf("TotalStreams = %d, want 3", got)
	}

	// Fourth subscription exceeds WithMaxPerKey(3)
	if _, err := hub.Subscribe("room-1"); !errors.Is(err, sse.ErrTooManyStreams) {
		t.Fatalf("expected ErrTooManyStreams, got %v", err)
	}

	// Publish delivers to all 3 subscribers (including silent observer)
	delivered := hub.Publish("room-1", sse.Event{Event: "update", Data: "v1"})
	if delivered != 3 {
		t.Fatalf("Publish delivered = %d, want 3", delivered)
	}
	deliveredJSON, err := hub.PublishJSON("room-1", "delta", map[string]int{"seq": 2})
	if err != nil || deliveredJSON != 3 {
		t.Fatalf("PublishJSON = (%d, %v), want (3, nil)", deliveredJSON, err)
	}
	if _, err := hub.PublishJSON("room-1", "bad", make(chan int)); err == nil {
		t.Fatal("expected JSON marshal error")
	}

	// Buffer size is 2; third publish without draining drops cleanly without blocking
	if dropped := hub.Publish("room-1", sse.Event{Event: "overflow", Data: "v3"}); dropped != 0 {
		t.Fatalf("expected 0 delivered on full buffers, got %d", dropped)
	}

	ev := <-sub1.Events()
	if ev.Event != "update" || ev.Data != "v1" {
		t.Fatalf("unexpected first event: %+v", ev)
	}
	evSilent := <-silentSub.Events()
	if evSilent.Event != "update" || evSilent.Data != "v1" {
		t.Fatalf("silent subscriber did not receive frame: %+v", evSilent)
	}

	// Unsubscribe sub1 and verify idempotency and Done() closure
	hub.Unsubscribe(sub1)
	hub.Unsubscribe(sub1)
	<-sub1.Done()

	if got := hub.ActiveCount("room-1"); got != 1 {
		t.Fatalf("ActiveCount after unsubscribe = %d, want 1", got)
	}
	if got := hub.TotalStreams(); got != 2 {
		t.Fatalf("TotalStreams after unsubscribe = %d, want 2", got)
	}

	// Unsubscribe remaining subscribers frees the key map entry cleanly
	hub.Unsubscribe(sub2)
	hub.Unsubscribe(silentSub)
	if got := hub.TotalStreams(); got != 0 {
		t.Fatalf("TotalStreams after removing all = %d, want 0", got)
	}
}

func TestHub_CloseKeyCloseAllAndRaceSafety(t *testing.T) {
	t.Parallel()

	hub := sse.NewHub(sse.WithShardCount(4), sse.WithBufferSize(8))

	sA, err := hub.Subscribe("key-a")
	if err != nil {
		t.Fatalf("Subscribe key-a: %v", err)
	}
	sB, err := hub.Subscribe("key-b")
	if err != nil {
		t.Fatalf("Subscribe key-b: %v", err)
	}

	hub.CloseKey("key-a")
	<-sA.Done()
	if _, ok := <-sA.Events(); ok {
		t.Fatal("expected closed Events channel after CloseKey")
	}
	if got := hub.TotalStreams(); got != 1 {
		t.Fatalf("TotalStreams after CloseKey = %d, want 1", got)
	}

	// Concurrent subscribe/publish/unsubscribe stress under -race
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			key := fmt.Sprintf("stream-%d", id%4)
			sub, subErr := hub.Subscribe(key)
			if subErr != nil {
				return
			}
			hub.Publish(key, sse.Event{Event: "tick", Data: "ok"})
			hub.ActiveCount(key)
			hub.TotalStreams()
			hub.Unsubscribe(sub)
		}(i)
	}
	wg.Wait()

	hub.CloseAll()
	<-sB.Done()
	if got := hub.Publish("key-b", sse.Event{Data: "after-close"}); got != 0 {
		t.Fatalf("Publish after CloseAll = %d, want 0", got)
	}
	if _, err := hub.Subscribe("key-b"); !errors.Is(err, sse.ErrHubClosed) {
		t.Fatalf("Subscribe after CloseAll = %v, want ErrHubClosed", err)
	}
}

func TestHub_EvictOldestMaxForKeySlowClosePublishAllAndMonotonicIDs(t *testing.T) {
	t.Parallel()

	// 1. WithEvictOldest + WithEvictEvent + WithClientID + WithMaxForKey + WithMonotonicEventIDs.
	var evicted []string
	var hub *sse.Hub
	hub = sse.NewHub(
		sse.WithShardCount(4),
		sse.WithMaxPerKey(2),
		sse.WithBufferSize(1),
		sse.WithEvictOldest(func(clientID string) {
			// Calling TotalStreams inside onEvict proves onEvict runs outside shard locks (no deadlock).
			_ = hub.TotalStreams()
			evicted = append(evicted, clientID)
		}),
		sse.WithEvictEvent(sse.Event{Event: "stream.replaced", Data: "evicted"}),
		sse.WithMonotonicEventIDs(),
	)
	defer hub.CloseAll()

	s1, err := hub.Subscribe("user-1", sse.WithClientID("c-1"))
	if err != nil || s1.ID() != "c-1" || s1.Key() != "user-1" {
		t.Fatalf("s1 subscribe failed: err=%v id=%q key=%q", err, s1.ID(), s1.Key())
	}
	s2, err := hub.Subscribe("user-1", sse.WithClientID("c-2"))
	if err != nil {
		t.Fatalf("s2 subscribe failed: %v", err)
	}

	// Subscribing s3 evicts oldest (c-1) and delivers evictEvent.
	s3, err := hub.Subscribe("user-1")
	if err != nil || s3.ID() == "" {
		t.Fatalf("s3 subscribe failed: err=%v", err)
	}
	<-s1.Done()
	evictMsg := <-s1.Events()
	if evictMsg.Event != "stream.replaced" || evictMsg.ID == "" || len(evicted) != 1 || evicted[0] != "c-1" {
		t.Fatalf("unexpected eviction: msg=%+v evicted=%v", evictMsg, evicted)
	}

	// Fill s2 buffer so WithEvictEvent hits full-buffer default branch cleanly, then evict with WithMaxForKey(1).
	hub.Publish("user-1", sse.Event{Event: "fill", Data: "1"})
	s4, err := hub.Subscribe("user-1", sse.WithMaxForKey(1), sse.WithClientID("c-4"))
	if err != nil {
		t.Fatalf("s4 WithMaxForKey(1) failed: %v", err)
	}
	<-s2.Done()
	<-s3.Done()
	if hub.ActiveCount("user-1") != 1 || len(evicted) != 3 {
		t.Fatalf("expected 1 active and 3 evicted, active=%d evicted=%v", hub.ActiveCount("user-1"), evicted)
	}

	// Monotonic event IDs on Publish & PublishAll (preserving explicit IDs).
	sOther, err := hub.Subscribe("user-2", sse.WithClientID("c-other"))
	if err != nil {
		t.Fatalf("sOther subscribe failed: %v", err)
	}
	if n := hub.PublishAll(sse.Event{Event: "broadcast", Data: "all"}); n != 2 {
		t.Fatalf("PublishAll delivered = %d, want 2", n)
	}
	ev4 := <-s4.Events()
	evOther := <-sOther.Events()
	if ev4.ID == "" || ev4.ID != evOther.ID {
		t.Fatalf("expected shared monotonic broadcast ID, got %q vs %q", ev4.ID, evOther.ID)
	}
	// Explicit ID preserved.
	hub.Publish("user-2", sse.Event{ID: "explicit-9", Event: "ping", Data: "ok"})
	if got := <-sOther.Events(); got.ID != "explicit-9" {
		t.Fatalf("expected explicit ID preserved, got %q", got.ID)
	}

	// 2. WithMaxForKey without WithEvictOldest returns ErrTooManyStreams.
	strictHub := sse.NewHub(sse.WithShardCount(2), sse.WithBufferSize(1))
	defer strictHub.CloseAll()
	if _, err := strictHub.Subscribe("k", sse.WithMaxForKey(1)); err != nil {
		t.Fatalf("strict first sub failed: %v", err)
	}
	if _, err := strictHub.Subscribe("k", sse.WithMaxForKey(1)); !errors.Is(err, sse.ErrTooManyStreams) {
		t.Fatalf("expected ErrTooManyStreams, got %v", err)
	}

	// 3. SlowConsumerClose evicts saturated subscriber cleanly on Publish and PublishAll (race-free).
	slowHub := sse.NewHub(
		sse.WithShardCount(2),
		sse.WithBufferSize(1),
		sse.WithSlowConsumerPolicy(sse.SlowConsumerClose),
	)
	slowSub, err := slowHub.Subscribe("room-1")
	if err != nil {
		t.Fatal(err)
	}
	fastSub, err := slowHub.Subscribe("room-1")
	if err != nil {
		t.Fatal(err)
	}
	// First publish fills both buffers (size 1); fastSub drains, slowSub does not.
	slowHub.Publish("room-1", sse.Event{Data: "m1"})
	<-fastSub.Events()
	// Second publish overflows slowSub -> slowSub closed & removed; fastSub receives m2.
	if n := slowHub.Publish("room-1", sse.Event{Data: "m2"}); n != 1 {
		t.Fatalf("expected 1 delivery on SlowConsumerClose, got %d", n)
	}
	<-slowSub.Done()
	<-fastSub.Events()
	if slowHub.TotalStreams() != 1 {
		t.Fatalf("expected 1 remaining stream, got %d", slowHub.TotalStreams())
	}

	// PublishAll also triggers SlowConsumerClose cleanly.
	slowAll, _ := slowHub.Subscribe("room-2")
	slowHub.PublishAll(sse.Event{Data: "a1"})
	<-fastSub.Events()
	slowHub.PublishAll(sse.Event{Data: "a2"})
	<-slowAll.Done()
	<-fastSub.Events()

	// PublishAll on closed hub returns 0.
	slowHub.CloseAll()
	if n := slowHub.PublishAll(sse.Event{Data: "closed"}); n != 0 {
		t.Fatalf("PublishAll on closed hub = %d, want 0", n)
	}
}

func TestHub_IsolatedSilentQuotaPool(t *testing.T) {
	t.Parallel()

	t.Run("hub level silent quota isolates eviction from normal subscribers", func(t *testing.T) {
		t.Parallel()

		var mu sync.Mutex
		var evicted []string
		hub := sse.NewHub(
			sse.WithShardCount(4),
			sse.WithMaxPerKey(2),
			sse.WithMaxSilentPerKey(0),
			sse.WithMaxSilentPerKey(-1),
			sse.WithMaxSilentPerKey(2),
			sse.WithBufferSize(4),
			sse.WithEvictOldest(func(clientID string) {
				mu.Lock()
				evicted = append(evicted, clientID)
				mu.Unlock()
			}),
			sse.WithEvictEvent(sse.Event{Event: "stream.replaced", Data: "evicted"}),
			sse.WithMonotonicEventIDs(),
			sse.WithEventIDPrefix("iso"),
		)
		defer hub.CloseAll()

		u1, err := hub.Subscribe("room-1", sse.WithClientID("u-1"), sse.WithSilentMaxForKey(0), sse.WithSilentMaxForKey(-2))
		if err != nil {
			t.Fatalf("u1 subscribe: %v", err)
		}
		u2, err := hub.Subscribe("room-1", sse.WithClientID("u-2"))
		if err != nil {
			t.Fatalf("u2 subscribe: %v", err)
		}
		s1, err := hub.Subscribe("room-1", sse.WithSilent(), sse.WithClientID("s-1"))
		if err != nil {
			t.Fatalf("s1 subscribe: %v", err)
		}
		s2, err := hub.Subscribe("room-1", sse.WithSilent(), sse.WithClientID("s-2"))
		if err != nil {
			t.Fatalf("s2 subscribe: %v", err)
		}

		if got := hub.ActiveCount("room-1"); got != 2 {
			t.Fatalf("ActiveCount = %d, want 2", got)
		}
		if got := hub.TotalStreams(); got != 4 {
			t.Fatalf("TotalStreams = %d, want 4", got)
		}

		// Silent burst evicts only oldest silent subscribers (s-1, s-2), never u-1 or u-2.
		s3, err := hub.Subscribe("room-1", sse.WithSilent(), sse.WithClientID("s-3"))
		if err != nil {
			t.Fatalf("s3 subscribe: %v", err)
		}
		<-s1.Done()
		evictMsg := <-s1.Events()
		if evictMsg.Event != "stream.replaced" || evictMsg.ID != "iso-1" {
			t.Fatalf("unexpected evict event for s1: %+v", evictMsg)
		}

		s4, err := hub.Subscribe("room-1", sse.WithSilent(), sse.WithClientID("s-4"))
		if err != nil {
			t.Fatalf("s4 subscribe: %v", err)
		}
		<-s2.Done()

		select {
		case <-u1.Done():
			t.Fatal("u1 must not be evicted by silent subscriber burst")
		case <-u2.Done():
			t.Fatal("u2 must not be evicted by silent subscriber burst")
		default:
		}

		// Normal burst evicts only oldest normal subscriber (u-1), never s-3 or s-4.
		u3, err := hub.Subscribe("room-1", sse.WithClientID("u-3"))
		if err != nil {
			t.Fatalf("u3 subscribe: %v", err)
		}
		<-u1.Done()
		select {
		case <-s3.Done():
			t.Fatal("s3 must not be evicted by normal subscriber burst")
		case <-s4.Done():
			t.Fatal("s4 must not be evicted by normal subscriber burst")
		default:
		}

		if got := hub.Publish("room-1", sse.Event{Event: "ping", Data: "alive"}); got != 4 {
			t.Fatalf("Publish delivered = %d, want 4 (u2, u3, s3, s4)", got)
		}
		<-u2.Events()
		<-u3.Events()
		<-s3.Events()
		<-s4.Events()

		// Shrinking silent pool via WithSilentMaxForKey(1) evicts multiple silent subs (s-3, s-4) only.
		s5, err := hub.Subscribe("room-1", sse.WithSilent(), sse.WithSilentMaxForKey(1), sse.WithClientID("s-5"))
		if err != nil {
			t.Fatalf("s5 subscribe: %v", err)
		}
		<-s3.Done()
		<-s4.Done()
		if got := hub.ActiveCount("room-1"); got != 2 {
			t.Fatalf("ActiveCount after silent shrink = %d, want 2", got)
		}

		// Shrinking normal pool via WithMaxForKey(1) evicts multiple normal subs (u-2, u-3) only.
		u4, err := hub.Subscribe("room-1", sse.WithMaxForKey(1), sse.WithClientID("u-4"))
		if err != nil {
			t.Fatalf("u4 subscribe: %v", err)
		}
		<-u2.Done()
		<-u3.Done()
		select {
		case <-s5.Done():
			t.Fatal("s5 must not be evicted by normal pool shrink")
		default:
		}

		if got := hub.Publish("room-1", sse.Event{Event: "check", Data: "ok"}); got != 2 {
			t.Fatalf("Publish after shrinks = %d, want 2 (u4, s5)", got)
		}
		<-u4.Events()
		<-s5.Events()

		// Explicit ordering: silent registered before normal must not be evicted by normal overflow.
		sf1, err := hub.Subscribe("room-silent-first", sse.WithSilent(), sse.WithClientID("sf-1"))
		if err != nil {
			t.Fatalf("sf1 subscribe: %v", err)
		}
		nf1, err := hub.Subscribe("room-silent-first", sse.WithClientID("nf-1"))
		if err != nil {
			t.Fatalf("nf1 subscribe: %v", err)
		}
		nf2, err := hub.Subscribe("room-silent-first", sse.WithClientID("nf-2"))
		if err != nil {
			t.Fatalf("nf2 subscribe: %v", err)
		}
		nf3, err := hub.Subscribe("room-silent-first", sse.WithClientID("nf-3"))
		if err != nil {
			t.Fatalf("nf3 subscribe: %v", err)
		}
		<-nf1.Done()
		select {
		case <-sf1.Done():
			t.Fatal("older silent subscriber sf1 was evicted by normal subscriber overflow")
		default:
		}
		if got := hub.Publish("room-silent-first", sse.Event{Data: "ok"}); got != 3 {
			t.Fatalf("room-silent-first delivered = %d, want 3 (sf1, nf2, nf3)", got)
		}
		<-sf1.Events()
		<-nf2.Events()
		<-nf3.Events()

		mu.Lock()
		gotEvicted := append([]string(nil), evicted...)
		mu.Unlock()
		wantEvicted := []string{"s-1", "s-2", "u-1", "s-3", "s-4", "u-2", "u-3", "nf-1"}
		if fmt.Sprint(gotEvicted) != fmt.Sprint(wantEvicted) {
			t.Fatalf("evicted = %v, want %v", gotEvicted, wantEvicted)
		}
	})

	t.Run("strict rejection without eviction enforces independent pools", func(t *testing.T) {
		t.Parallel()

		hub := sse.NewHub(sse.WithMaxPerKey(2), sse.WithMaxSilentPerKey(2))
		defer hub.CloseAll()

		if _, err := hub.Subscribe("k"); err != nil {
			t.Fatalf("normal 1: %v", err)
		}
		if _, err := hub.Subscribe("k"); err != nil {
			t.Fatalf("normal 2: %v", err)
		}
		if _, err := hub.Subscribe("k"); !errors.Is(err, sse.ErrTooManyStreams) {
			t.Fatalf("normal 3 err = %v, want ErrTooManyStreams", err)
		}

		// Silent pool still admits up to 2 even while normal pool is full.
		if _, err := hub.Subscribe("k", sse.WithSilent()); err != nil {
			t.Fatalf("silent 1: %v", err)
		}
		if _, err := hub.Subscribe("k", sse.WithSilent()); err != nil {
			t.Fatalf("silent 2: %v", err)
		}
		if _, err := hub.Subscribe("k", sse.WithSilent()); !errors.Is(err, sse.ErrTooManyStreams) {
			t.Fatalf("silent 3 err = %v, want ErrTooManyStreams", err)
		}
	})

	t.Run("per-subscribe WithSilentMaxForKey isolates without hub default", func(t *testing.T) {
		t.Parallel()

		hub := sse.NewHub(
			sse.WithMaxPerKey(2),
			sse.WithEvictOldest(nil),
		)
		defer hub.CloseAll()

		u1, err := hub.Subscribe("k", sse.WithClientID("u-1"))
		if err != nil {
			t.Fatalf("u1: %v", err)
		}
		u2, err := hub.Subscribe("k", sse.WithClientID("u-2"))
		if err != nil {
			t.Fatalf("u2: %v", err)
		}

		s1, err := hub.Subscribe("k", sse.WithSilent(), sse.WithSilentMaxForKey(2), sse.WithClientID("s-1"))
		if err != nil {
			t.Fatalf("s1: %v", err)
		}
		s2, err := hub.Subscribe("k", sse.WithSilent(), sse.WithSilentMaxForKey(2), sse.WithClientID("s-2"))
		if err != nil {
			t.Fatalf("s2: %v", err)
		}
		// Third silent sub evicts only s1.
		s3, err := hub.Subscribe("k", sse.WithSilent(), sse.WithSilentMaxForKey(2), sse.WithClientID("s-3"))
		if err != nil {
			t.Fatalf("s3: %v", err)
		}
		<-s1.Done()
		select {
		case <-u1.Done():
			t.Fatal("u1 must not be evicted by WithSilentMaxForKey")
		case <-u2.Done():
			t.Fatal("u2 must not be evicted by WithSilentMaxForKey")
		default:
		}

		// Third normal sub (without WithSilentMaxForKey) evicts only u1, preserving s2 and s3.
		u3, err := hub.Subscribe("k", sse.WithClientID("u-3"))
		if err != nil {
			t.Fatalf("u3: %v", err)
		}
		<-u1.Done()
		select {
		case <-s2.Done():
			t.Fatal("s2 must not be evicted by normal sub")
		case <-s3.Done():
			t.Fatal("s3 must not be evicted by normal sub")
		default:
		}
		if got := hub.Publish("k", sse.Event{Data: "ok"}); got != 4 {
			t.Fatalf("delivered = %d, want 4 (u2, u3, s2, s3)", got)
		}
		<-u2.Events()
		<-u3.Events()
		<-s2.Events()
		<-s3.Events()

		// Hub without WithMaxPerKey or WithEvictOldest enforces WithSilentMaxForKey strictly.
		unboundedHub := sse.NewHub()
		defer unboundedHub.CloseAll()
		if _, err := unboundedHub.Subscribe("k"); err != nil {
			t.Fatalf("unbounded normal: %v", err)
		}
		if _, err := unboundedHub.Subscribe("k", sse.WithSilent(), sse.WithSilentMaxForKey(1)); err != nil {
			t.Fatalf("unbounded silent 1: %v", err)
		}
		if _, err := unboundedHub.Subscribe("k", sse.WithSilent(), sse.WithSilentMaxForKey(1)); !errors.Is(err, sse.ErrTooManyStreams) {
			t.Fatalf("unbounded silent 2 err = %v, want ErrTooManyStreams", err)
		}
	})

	t.Run("mixed shared and isolated silent pools never cross-contaminate or bypass WithMaxPerKey", func(t *testing.T) {
		t.Parallel()

		// 1. Non-silent subscribe passing WithSilentMaxForKey must NOT ignore shared-pool silent subs.
		strictHub := sse.NewHub(sse.WithMaxPerKey(2))
		defer strictHub.CloseAll()

		sharedSilent, err := strictHub.Subscribe("k", sse.WithSilent(), sse.WithClientID("shared-silent"))
		if err != nil {
			t.Fatalf("sharedSilent: %v", err)
		}
		if _, err := strictHub.Subscribe("k", sse.WithClientID("normal-1")); err != nil {
			t.Fatalf("normal-1: %v", err)
		}
		if _, err := strictHub.Subscribe("k", sse.WithSilentMaxForKey(10), sse.WithClientID("normal-bypass")); !errors.Is(err, sse.ErrTooManyStreams) {
			t.Fatalf("normal subscribe with WithSilentMaxForKey err = %v, want ErrTooManyStreams", err)
		}

		// 2. Isolated silent subscribe must NOT count or evict shared-pool silent subs.
		isoSilent1, err := strictHub.Subscribe("k", sse.WithSilent(), sse.WithSilentMaxForKey(1), sse.WithClientID("iso-1"))
		if err != nil {
			t.Fatalf("isoSilent1 should succeed in isolated pool despite sharedSilent: %v", err)
		}
		if _, err := strictHub.Subscribe("k", sse.WithSilent(), sse.WithSilentMaxForKey(1), sse.WithClientID("iso-2")); !errors.Is(err, sse.ErrTooManyStreams) {
			t.Fatalf("isoSilent2 err = %v, want ErrTooManyStreams", err)
		}
		select {
		case <-sharedSilent.Done():
			t.Fatal("sharedSilent must remain alive")
		case <-isoSilent1.Done():
			t.Fatal("isoSilent1 must remain alive")
		default:
		}

		// 3. Under WithEvictOldest, isolated silent eviction must NOT evict shared-pool silent subs.
		evictHub := sse.NewHub(sse.WithMaxPerKey(2), sse.WithEvictOldest(nil))
		defer evictHub.CloseAll()

		evShared, err := evictHub.Subscribe("k", sse.WithSilent(), sse.WithClientID("ev-shared"))
		if err != nil {
			t.Fatalf("evShared: %v", err)
		}
		evIso1, err := evictHub.Subscribe("k", sse.WithSilent(), sse.WithSilentMaxForKey(1), sse.WithClientID("ev-iso-1"))
		if err != nil {
			t.Fatalf("evIso1: %v", err)
		}
		evIso2, err := evictHub.Subscribe("k", sse.WithSilent(), sse.WithSilentMaxForKey(1), sse.WithClientID("ev-iso-2"))
		if err != nil {
			t.Fatalf("evIso2: %v", err)
		}
		<-evIso1.Done()
		select {
		case <-evShared.Done():
			t.Fatal("evShared must not be evicted by isolated silent pool")
		case <-evIso2.Done():
			t.Fatal("evIso2 must remain alive")
		default:
		}
	})
}

func TestHub_EventIDPrefixAndSanitization(t *testing.T) {
	t.Parallel()

	t.Run("restart-safe prefix formats monotonic IDs and strips CR LF NUL", func(t *testing.T) {
		t.Parallel()

		hub := sse.NewHub(
			sse.WithMonotonicEventIDs(),
			sse.WithEventIDPrefix("1734864000000"),
			sse.WithEventIDPrefix(" \r\n\t\x00 "), // ignored empty/control-only override
		)
		defer hub.CloseAll()

		sub, err := hub.Subscribe("room-1")
		if err != nil {
			t.Fatalf("Subscribe: %v", err)
		}

		hub.Publish("room-1", sse.Event{Event: "msg", Data: "first"})
		hub.PublishAll(sse.Event{Event: "msg", Data: "second"})
		hub.Publish("room-1", sse.Event{ID: "explicit-42", Event: "msg", Data: "custom"})

		ev1 := <-sub.Events()
		ev2 := <-sub.Events()
		ev3 := <-sub.Events()
		if ev1.ID != "1734864000000-1" {
			t.Fatalf("ev1.ID = %q, want 1734864000000-1", ev1.ID)
		}
		if ev2.ID != "1734864000000-2" {
			t.Fatalf("ev2.ID = %q, want 1734864000000-2", ev2.ID)
		}
		if ev3.ID != "explicit-42" {
			t.Fatalf("ev3.ID = %q, want explicit-42", ev3.ID)
		}

		injectedHub := sse.NewHub(
			sse.WithEventIDPrefix("  boot\r\nid: fake\n\r\x00\x1b\f\v\x7f\u0085\u2028\u2029  "),
			sse.WithMonotonicEventIDs(),
		)
		defer injectedHub.CloseAll()

		injSub, err := injectedHub.Subscribe("room-1")
		if err != nil {
			t.Fatalf("injectedHub.Subscribe: %v", err)
		}
		injectedHub.Publish("room-1", sse.Event{Data: "safe"})
		got := <-injSub.Events()
		if got.ID != "bootid: fake-1" {
			t.Fatalf("sanitized ID = %q, want %q", got.ID, "bootid: fake-1")
		}

		// Control-only prefix (leading control char) is stripped cleanly to empty and ignored.
		ctrlOnlyHub := sse.NewHub(
			sse.WithEventIDPrefix("\r\n\x00\x1b\u2028"),
			sse.WithMonotonicEventIDs(),
		)
		defer ctrlOnlyHub.CloseAll()
		ctrlSub, err := ctrlOnlyHub.Subscribe("room-1")
		if err != nil {
			t.Fatalf("ctrlOnlyHub.Subscribe: %v", err)
		}
		ctrlOnlyHub.Publish("room-1", sse.Event{Data: "plain-seq"})
		if got := <-ctrlSub.Events(); got.ID != "1" {
			t.Fatalf("control-only prefix ID = %q, want %q", got.ID, "1")
		}
	})

	t.Run("prefix without WithMonotonicEventIDs does not stamp IDs", func(t *testing.T) {
		t.Parallel()

		hub := sse.NewHub(sse.WithEventIDPrefix("boot-1"))
		defer hub.CloseAll()

		sub, err := hub.Subscribe("room-1")
		if err != nil {
			t.Fatalf("Subscribe: %v", err)
		}
		hub.Publish("room-1", sse.Event{Data: "plain"})
		if got := <-sub.Events(); got.ID != "" {
			t.Fatalf("got.ID = %q, want empty when WithMonotonicEventIDs is disabled", got.ID)
		}
	})
}

func TestHub_PublishToKeysAndRaceSafety(t *testing.T) {
	t.Parallel()

	hub := sse.NewHub(
		sse.WithShardCount(4),
		sse.WithBufferSize(4),
		sse.WithMonotonicEventIDs(),
		sse.WithEventIDPrefix("mk"),
	)
	defer hub.CloseAll()

	subA1, err := hub.Subscribe("key-a")
	if err != nil {
		t.Fatalf("subA1: %v", err)
	}
	subA2, err := hub.Subscribe("key-a", sse.WithSilent())
	if err != nil {
		t.Fatalf("subA2: %v", err)
	}
	subB, err := hub.Subscribe("key-b")
	if err != nil {
		t.Fatalf("subB: %v", err)
	}

	// Empty / blank key lists deliver nothing and do not advance monotonic sequence.
	if n := hub.PublishToKeys(nil, sse.Event{Data: "none"}); n != 0 {
		t.Fatalf("PublishToKeys(nil) = %d, want 0", n)
	}
	if n := hub.PublishToKeys([]string{}, sse.Event{Data: "none"}); n != 0 {
		t.Fatalf("PublishToKeys(empty) = %d, want 0", n)
	}
	if n := hub.PublishToKeys([]string{""}, sse.Event{Data: "none"}); n != 0 {
		t.Fatalf("PublishToKeys([\"\"]) = %d, want 0", n)
	}
	if n := hub.PublishToKeys([]string{"", ""}, sse.Event{Data: "none"}); n != 0 {
		t.Fatalf("PublishToKeys([\"\", \"\"]) = %d, want 0", n)
	}

	// Single-key fast path stamps sequence 1 (proving blank publishes did not burn IDs).
	if n := hub.PublishToKeys([]string{"key-b"}, sse.Event{Event: "single", Data: "one"}); n != 1 {
		t.Fatalf("PublishToKeys single = %d, want 1", n)
	}
	if ev := <-subB.Events(); ev.ID != "mk-1" || ev.Data != "one" {
		t.Fatalf("single-key event = %+v, want ID=mk-1 Data=one", ev)
	}

	// Deduplicated multi-key publish delivers once per unique non-empty key with a shared ID.
	delivered := hub.PublishToKeys(
		[]string{"key-a", "", "key-b", "key-a", "key-b", "key-missing"},
		sse.Event{Event: "fanout", Data: "payload"},
	)
	if delivered != 3 {
		t.Fatalf("PublishToKeys delivered = %d, want 3", delivered)
	}

	evA1 := <-subA1.Events()
	evA2 := <-subA2.Events()
	evB := <-subB.Events()
	if evA1.ID != "mk-2" || evA2.ID != "mk-2" || evB.ID != "mk-2" {
		t.Fatalf("shared monotonic IDs mismatch: a1=%q a2=%q b=%q", evA1.ID, evA2.ID, evB.ID)
	}
	// Confirm no duplicate frames were delivered.
	select {
	case dup := <-subA1.Events():
		t.Fatalf("unexpected duplicate frame on subA1: %+v", dup)
	case dup := <-subB.Events():
		t.Fatalf("unexpected duplicate frame on subB: %+v", dup)
	default:
	}

	// Explicit ID is preserved across all target keys.
	if n := hub.PublishToKeys([]string{"key-a", "key-b"}, sse.Event{ID: "explicit-99", Data: "fixed"}); n != 3 {
		t.Fatalf("PublishToKeys explicit ID delivered = %d, want 3", n)
	}
	if ev := <-subA1.Events(); ev.ID != "explicit-99" {
		t.Fatalf("subA1 explicit ID = %q, want explicit-99", ev.ID)
	}
	if ev := <-subA2.Events(); ev.ID != "explicit-99" {
		t.Fatalf("subA2 explicit ID = %q, want explicit-99", ev.ID)
	}
	if ev := <-subB.Events(); ev.ID != "explicit-99" {
		t.Fatalf("subB explicit ID = %q, want explicit-99", ev.ID)
	}

	// Large key slice (> 8 keys) exercises lazy map deduplication and all-blank no-op without burning IDs.
	if n := hub.PublishToKeys([]string{"", "", "", "", "", "", "", "", ""}, sse.Event{Data: "blank-many"}); n != 0 {
		t.Fatalf("PublishToKeys(9 blanks) = %d, want 0", n)
	}
	manyKeys := []string{"", "key-a", "k3", "k4", "k5", "k6", "k7", "key-b", "key-a", "k8", "key-b"}
	if n := hub.PublishToKeys(manyKeys, sse.Event{Event: "many", Data: "batch"}); n != 3 {
		t.Fatalf("PublishToKeys(many) delivered = %d, want 3", n)
	}
	evManyA1 := <-subA1.Events()
	evManyA2 := <-subA2.Events()
	evManyB := <-subB.Events()
	if evManyA1.ID != "mk-3" || evManyA2.ID != "mk-3" || evManyB.ID != "mk-3" {
		t.Fatalf("many-key shared monotonic IDs = (%q, %q, %q), want mk-3", evManyA1.ID, evManyA2.ID, evManyB.ID)
	}

	// SlowConsumerClose works cleanly under PublishToKeys.
	slowHub := sse.NewHub(
		sse.WithShardCount(2),
		sse.WithBufferSize(1),
		sse.WithSlowConsumerPolicy(sse.SlowConsumerClose),
	)
	slowSub, err := slowHub.Subscribe("s-a")
	if err != nil {
		t.Fatalf("slowSub: %v", err)
	}
	fastSub, err := slowHub.Subscribe("s-b")
	if err != nil {
		t.Fatalf("fastSub: %v", err)
	}
	slowHub.PublishToKeys([]string{"s-a", "s-b"}, sse.Event{Data: "m1"})
	<-fastSub.Events()
	if n := slowHub.PublishToKeys([]string{"s-a", "s-b", "s-a"}, sse.Event{Data: "m2"}); n != 1 {
		t.Fatalf("SlowConsumerClose PublishToKeys = %d, want 1", n)
	}
	<-slowSub.Done()
	<-fastSub.Events()

	slowHub.CloseAll()
	if n := slowHub.PublishToKeys([]string{"s-a", "s-b"}, sse.Event{Data: "after-close"}); n != 0 {
		t.Fatalf("PublishToKeys on closed hub = %d, want 0", n)
	}

	// Concurrent stress across isolated silent/normal eviction and PublishToKeys under -race.
	raceHub := sse.NewHub(
		sse.WithShardCount(4),
		sse.WithMaxPerKey(2),
		sse.WithMaxSilentPerKey(2),
		sse.WithBufferSize(4),
		sse.WithEvictOldest(nil),
		sse.WithMonotonicEventIDs(),
		sse.WithEventIDPrefix("race"),
	)
	defer raceHub.CloseAll()

	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			key := fmt.Sprintf("k-%d", id%4)
			var sub *sse.Subscription
			var subErr error
			if id%2 == 0 {
				sub, subErr = raceHub.Subscribe(key)
			} else {
				sub, subErr = raceHub.Subscribe(key, sse.WithSilent(), sse.WithSilentMaxForKey(2))
			}
			if subErr != nil {
				return
			}
			raceHub.PublishToKeys([]string{key, "", fmt.Sprintf("k-%d", (id+1)%4), key}, sse.Event{
				Event: "tick",
				Data:  "ok",
			})
			raceHub.ActiveCount(key)
			raceHub.TotalStreams()
			raceHub.Unsubscribe(sub)
		}(i)
	}
	wg.Wait()
}
