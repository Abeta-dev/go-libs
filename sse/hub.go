// SPDX-License-Identifier: MIT

package sse

import (
	"encoding/json"
	"errors"
	"hash/maphash"
	"sync"
)

const (
	// DefaultHubShards is the default number of lock-striped shards in a Hub.
	DefaultHubShards = 32
	// DefaultHubBufferSize is the default per-subscription event channel buffer size.
	DefaultHubBufferSize = 64
)

var (
	// ErrTooManyStreams is returned by Hub.Subscribe when a key reaches its configured stream limit.
	ErrTooManyStreams = errors.New("sse: too many streams for key")
	// ErrHubClosed is returned by Hub.Subscribe after Hub.CloseAll has been called.
	ErrHubClosed = errors.New("sse: hub is closed")
)

type hubConfig struct {
	shards     int
	maxPerKey  int
	bufferSize int
}

// HubOption configures a Hub created by NewHub.
type HubOption func(*hubConfig)

// WithShardCount sets the number of lock-striped shards in the Hub.
// Non-positive values are ignored and DefaultHubShards (32) is used.
func WithShardCount(n int) HubOption {
	return func(c *hubConfig) {
		if n > 0 {
			c.shards = n
		}
	}
}

// WithMaxPerKey sets the maximum number of concurrent subscriptions permitted
// per key (including silent observers). Non-positive values leave the limit unbounded.
func WithMaxPerKey(n int) HubOption {
	return func(c *hubConfig) {
		if n > 0 {
			c.maxPerKey = n
		}
	}
}

// WithBufferSize sets the buffered event channel capacity for each Subscription.
// Non-positive values are ignored and DefaultHubBufferSize (64) is used.
func WithBufferSize(n int) HubOption {
	return func(c *hubConfig) {
		if n > 0 {
			c.bufferSize = n
		}
	}
}

type subConfig struct {
	silent bool
}

// SubscribeOption configures an individual Subscription registered via Hub.Subscribe.
type SubscribeOption func(*subConfig)

// WithSilent marks a subscription as a silent observer that receives published
// events normally while being excluded from ActiveCount presence queries.
func WithSilent() SubscribeOption {
	return func(c *subConfig) {
		c.silent = true
	}
}

// Subscription represents a single subscriber stream registered in a Hub.
type Subscription struct {
	key       string
	events    chan Event
	done      chan struct{}
	silent    bool
	closeOnce sync.Once
}

// Events returns the read-only channel delivering published Event frames.
// The channel is closed when the subscription is unsubscribed or closed by the Hub.
func (s *Subscription) Events() <-chan Event {
	return s.events
}

// Done returns a channel that is closed when the subscription terminates.
func (s *Subscription) Done() <-chan struct{} {
	return s.done
}

// Silent reports whether the subscription was created with WithSilent.
func (s *Subscription) Silent() bool {
	return s.silent
}

func (s *Subscription) close() {
	s.closeOnce.Do(func() {
		close(s.done)
		close(s.events)
	})
}

type hubShard struct {
	mu     sync.RWMutex
	closed bool
	subs   map[string]map[*Subscription]struct{}
}

// Hub is a thread-safe, lock-striped in-memory SSE pub/sub broker supporting
// per-key fan-out, non-blocking backpressure drops, silent observers, and
// bounded per-key stream quotas.
type Hub struct {
	seed       maphash.Seed
	shards     []hubShard
	maxPerKey  int
	bufferSize int
}

// NewHub creates a new sharded in-memory SSE Hub configured with opts.
func NewHub(opts ...HubOption) *Hub {
	cfg := hubConfig{
		shards:     DefaultHubShards,
		bufferSize: DefaultHubBufferSize,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}

	shards := make([]hubShard, cfg.shards)
	for i := range shards {
		shards[i].subs = make(map[string]map[*Subscription]struct{})
	}

	return &Hub{
		seed:       maphash.MakeSeed(),
		shards:     shards,
		maxPerKey:  cfg.maxPerKey,
		bufferSize: cfg.bufferSize,
	}
}

func (h *Hub) shardFor(key string) *hubShard {
	// #nosec G115 -- len(h.shards) is always positive (at least 1).
	idx := maphash.String(h.seed, key) % uint64(len(h.shards))
	return &h.shards[idx]
}

// Subscribe registers a new subscriber for key and returns its Subscription.
// Returns ErrHubClosed after CloseAll, or ErrTooManyStreams if the per-key cap
// configured by WithMaxPerKey has been reached.
func (h *Hub) Subscribe(key string, opts ...SubscribeOption) (*Subscription, error) {
	var cfg subConfig
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}

	shard := h.shardFor(key)
	shard.mu.Lock()
	defer shard.mu.Unlock()

	if shard.closed {
		return nil, ErrHubClosed
	}

	group := shard.subs[key]
	if h.maxPerKey > 0 && len(group) >= h.maxPerKey {
		return nil, ErrTooManyStreams
	}
	if group == nil {
		group = make(map[*Subscription]struct{})
		shard.subs[key] = group
	}

	sub := &Subscription{
		key:    key,
		events: make(chan Event, h.bufferSize),
		done:   make(chan struct{}),
		silent: cfg.silent,
	}
	group[sub] = struct{}{}
	return sub, nil
}

// Unsubscribe removes sub from the hub and closes its channels cleanly.
// Calling Unsubscribe multiple times, with a nil subscription, or with a
// subscription belonging to another hub is a safe no-op.
func (h *Hub) Unsubscribe(sub *Subscription) {
	if sub == nil {
		return
	}

	shard := h.shardFor(sub.key)
	shard.mu.Lock()
	defer shard.mu.Unlock()

	group, ok := shard.subs[sub.key]
	if !ok {
		return
	}
	if _, exists := group[sub]; !exists {
		return
	}
	delete(group, sub)
	if len(group) == 0 {
		delete(shard.subs, sub.key)
	}
	sub.close()
}

// Publish delivers ev to every active subscriber of key without blocking.
// Subscribers whose buffers are full have the frame dropped; returns the number
// of subscribers that received the event.
func (h *Hub) Publish(key string, ev Event) int {
	shard := h.shardFor(key)
	shard.mu.RLock()
	defer shard.mu.RUnlock()

	if shard.closed {
		return 0
	}

	delivered := 0
	for sub := range shard.subs[key] {
		select {
		case sub.events <- ev:
			delivered++
		default:
		}
	}
	return delivered
}

// PublishJSON marshals payload as compact JSON and publishes it under eventType
// to all subscribers of key, returning the delivered count or any marshal error.
func (h *Hub) PublishJSON(key, eventType string, payload any) (int, error) {
	raw, err := json.Marshal(payload)
	if err != nil {
		return 0, err
	}
	return h.Publish(key, Event{Event: eventType, Data: string(raw)}), nil
}

// ActiveCount returns the number of non-silent subscriptions currently active for key.
func (h *Hub) ActiveCount(key string) int {
	shard := h.shardFor(key)
	shard.mu.RLock()
	defer shard.mu.RUnlock()

	count := 0
	for sub := range shard.subs[key] {
		if !sub.silent {
			count++
		}
	}
	return count
}

// TotalStreams returns the total number of active subscriptions across all shards
// and keys (including silent observers).
func (h *Hub) TotalStreams() int {
	total := 0
	for i := range h.shards {
		shard := &h.shards[i]
		shard.mu.RLock()
		for _, group := range shard.subs {
			total += len(group)
		}
		shard.mu.RUnlock()
	}
	return total
}

// CloseKey closes and removes all subscriptions registered under key.
func (h *Hub) CloseKey(key string) {
	shard := h.shardFor(key)
	shard.mu.Lock()
	defer shard.mu.Unlock()

	for sub := range shard.subs[key] {
		sub.close()
	}
	delete(shard.subs, key)
}

// CloseAll marks the hub closed and closes every active subscription across all shards.
func (h *Hub) CloseAll() {
	for i := range h.shards {
		shard := &h.shards[i]
		shard.mu.Lock()
		shard.closed = true
		for key, group := range shard.subs {
			for sub := range group {
				sub.close()
			}
			delete(shard.subs, key)
		}
		shard.mu.Unlock()
	}
}
