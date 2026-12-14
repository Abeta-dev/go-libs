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
