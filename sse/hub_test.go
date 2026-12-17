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
