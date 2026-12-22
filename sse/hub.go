// SPDX-License-Identifier: MIT

package sse

import (
	"cmp"
	"encoding/json"
	"errors"
	"hash/maphash"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"unicode"
)

const (
	// DefaultHubShards is the default number of lock-striped shards in a Hub.
	DefaultHubShards = 32
	// DefaultHubBufferSize is the default per-subscription event channel buffer size.
	DefaultHubBufferSize = 64

	smallPublishKeyLimit = 8
)

var (
	// ErrTooManyStreams is returned by Hub.Subscribe when a key reaches its configured stream limit.
	ErrTooManyStreams = errors.New("sse: too many streams for key")
	// ErrHubClosed is returned by Hub.Subscribe after Hub.CloseAll has been called.
	ErrHubClosed = errors.New("sse: hub is closed")
)

// SlowConsumerPolicy controls how Hub handles a subscriber whose buffered event
// channel is full during Publish, PublishToKeys, or PublishAll.
type SlowConsumerPolicy int

const (
	// SlowConsumerDrop drops the event for the saturated subscriber without blocking (default).
	SlowConsumerDrop SlowConsumerPolicy = iota
	// SlowConsumerClose evicts and closes the saturated subscriber cleanly so
	// clients detect the disconnect and resynchronize.
	SlowConsumerClose
)

type hubConfig struct {
	shards             int
	maxPerKey          int
	maxSilentPerKey    int
	bufferSize         int
	evictOldest        bool
	onEvict            func(clientID string)
	evictEvent         *Event
	slowConsumerPolicy SlowConsumerPolicy
	monotonicEventIDs  bool
	eventIDPrefix      string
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
// per key (including silent observers unless WithMaxSilentPerKey or
// WithSilentMaxForKey isolates silent subscriptions into their own pool).
// Non-positive values leave the limit unbounded.
func WithMaxPerKey(n int) HubOption {
	return func(c *hubConfig) {
		if n > 0 {
			c.maxPerKey = n
		}
	}
}

// WithMaxSilentPerKey sets the maximum number of concurrent silent
// subscriptions (created with WithSilent) permitted per key in an isolated
// quota pool. When configured (> 0), silent subscriptions are counted and
// evicted strictly within their own pool and never count against or evict
// non-silent subscriptions (and vice versa). Non-positive values are ignored,
// preserving the default shared per-key pool behavior.
func WithMaxSilentPerKey(n int) HubOption {
	return func(c *hubConfig) {
		if n > 0 {
			c.maxSilentPerKey = n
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

// WithEvictOldest switches per-key stream cap enforcement from rejecting new
// subscriptions with ErrTooManyStreams to cleanly evicting the oldest active
// subscription(s) for that key. If onEvict is non-nil, it is invoked outside
// internal shard locks with each evicted subscription's client ID.
func WithEvictOldest(onEvict func(clientID string)) HubOption {
	return func(c *hubConfig) {
		c.evictOldest = true
		c.onEvict = onEvict
	}
}

// WithEvictEvent configures a best-effort non-blocking Event (for example,
// Event{Event: "stream.replaced"}) enqueued to an evicted subscription right
// before its channels are closed under WithEvictOldest.
func WithEvictEvent(ev Event) HubOption {
	return func(c *hubConfig) {
		cp := ev
		c.evictEvent = &cp
	}
}

// WithSlowConsumerPolicy configures how Hub responds when a subscriber's channel
// buffer is full during Publish, PublishToKeys, or PublishAll (SlowConsumerDrop
// or SlowConsumerClose).
func WithSlowConsumerPolicy(policy SlowConsumerPolicy) HubOption {
	return func(c *hubConfig) {
		if policy == SlowConsumerDrop || policy == SlowConsumerClose {
			c.slowConsumerPolicy = policy
		}
	}
}

// WithMonotonicEventIDs enables lock-free atomic monotonic event ID assignment
// ("1", "2", ..., or "<prefix>-<seq>" when paired with WithEventIDPrefix) for
// published events whose Event.ID field is empty.
func WithMonotonicEventIDs() HubOption {
	return func(c *hubConfig) {
		c.monotonicEventIDs = true
	}
}

// WithEventIDPrefix configures a restart-safe prefix prepended to monotonic
// event IDs stamped under WithMonotonicEventIDs, formatting generated IDs as
// "<prefix>-<seq>" (for example "1734864000000-1"). Control characters
// (including CR, LF, NUL, DEL, and C1 controls), Unicode line/paragraph
// separators, and surrounding whitespace are stripped to prevent SSE frame
// injection; empty or whitespace-only values are ignored.
func WithEventIDPrefix(prefix string) HubOption {
	return func(c *hubConfig) {
		if cleaned := sanitizeEventIDPrefix(prefix); cleaned != "" {
			c.eventIDPrefix = cleaned
		}
	}
}

func sanitizeEventIDPrefix(prefix string) string {
	var b strings.Builder
	modified := false
	for i, r := range prefix {
		if unicode.IsControl(r) || r == '\u2028' || r == '\u2029' {
			if !modified {
				b.Grow(len(prefix))
				b.WriteString(prefix[:i])
				modified = true
			}
			continue
		}
		if modified {
			b.WriteRune(r)
		}
	}
	if !modified {
		return strings.TrimSpace(prefix)
	}
	return strings.TrimSpace(b.String())
}

type subConfig struct {
	silent          bool
	maxForKey       int
	silentMaxForKey int
	clientID        string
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

// WithMaxForKey overrides the per-key stream limit for this Subscribe call
// (taking precedence over Hub's WithMaxPerKey when n > 0).
func WithMaxForKey(n int) SubscribeOption {
	return func(c *subConfig) {
		if n > 0 {
			c.maxForKey = n
		}
	}
}

// WithSilentMaxForKey overrides the isolated per-key stream limit for silent
// subscriptions on this Subscribe call (taking precedence over Hub's
// WithMaxSilentPerKey when n > 0). When configured (> 0), silent subscriptions
// are counted and evicted strictly within their own per-key pool, isolated from
// non-silent subscriber quotas and eviction. Non-positive values are ignored.
func WithSilentMaxForKey(n int) SubscribeOption {
	return func(c *subConfig) {
		if n > 0 {
			c.silentMaxForKey = n
		}
	}
}

// WithClientID assigns an explicit client identifier to the Subscription (returned
// by Subscription.ID and passed to WithEvictOldest callbacks). When omitted, a
// unique monotonic ID ("sub-<seq>") is generated automatically.
func WithClientID(id string) SubscribeOption {
	return func(c *subConfig) {
		if trimmed := strings.TrimSpace(id); trimmed != "" {
			c.clientID = trimmed
		}
	}
}

// Subscription represents a single subscriber stream registered in a Hub.
type Subscription struct {
	id             string
	key            string
	seq            uint64
	events         chan Event
	done           chan struct{}
	silent         bool
	isolatedSilent bool
	closeOnce      sync.Once
}

// ID returns the subscription's client identifier.
func (s *Subscription) ID() string {
	return s.id
}

// Key returns the subscription key registered in the Hub.
func (s *Subscription) Key() string {
	return s.key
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
// per-key fan-out, deduplicated multi-key PublishToKeys, broadcast PublishAll,
// non-blocking or slow-consumer-evicting backpressure, oldest-stream eviction,
// monotonic restart-safe event IDs, silent observers, and bounded per-key
// normal and isolated silent stream quotas.
type Hub struct {
	seed               maphash.Seed
	shards             []hubShard
	maxPerKey          int
	maxSilentPerKey    int
	bufferSize         int
	evictOldest        bool
	onEvict            func(clientID string)
	evictEvent         *Event
	slowConsumerPolicy SlowConsumerPolicy
	monotonicEventIDs  bool
	eventIDPrefix      string
	closed             atomic.Bool
	subSeq             atomic.Uint64
	eventSeq           atomic.Uint64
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

	eventIDPrefix := ""
	if cfg.eventIDPrefix != "" {
		eventIDPrefix = cfg.eventIDPrefix + "-"
	}

	return &Hub{
		seed:               maphash.MakeSeed(),
		shards:             shards,
		maxPerKey:          cfg.maxPerKey,
		maxSilentPerKey:    cfg.maxSilentPerKey,
		bufferSize:         cfg.bufferSize,
		evictOldest:        cfg.evictOldest,
		onEvict:            cfg.onEvict,
		evictEvent:         cfg.evictEvent,
		slowConsumerPolicy: cfg.slowConsumerPolicy,
		monotonicEventIDs:  cfg.monotonicEventIDs,
		eventIDPrefix:      eventIDPrefix,
	}
}

func (h *Hub) shardFor(key string) *hubShard {
	// #nosec G115 -- len(h.shards) is always positive (at least 1).
	idx := maphash.String(h.seed, key) % uint64(len(h.shards))
	return &h.shards[idx]
}

// Subscribe registers a new subscriber for key and returns its Subscription.
// Returns ErrHubClosed after CloseAll, or ErrTooManyStreams if the effective
// per-key cap (WithMaxForKey/WithMaxPerKey, or WithSilentMaxForKey/WithMaxSilentPerKey
// for isolated silent pools) has been reached and WithEvictOldest is not enabled.
func (h *Hub) Subscribe(key string, opts ...SubscribeOption) (*Subscription, error) {
	var cfg subConfig
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}

	limit, isolatedSilent := h.resolveSubscribeQuota(cfg)

	shard := h.shardFor(key)
	shard.mu.Lock()
	if shard.closed {
		shard.mu.Unlock()
		return nil, ErrHubClosed
	}

	group := shard.subs[key]
	var evictedIDs []string
	if limit > 0 {
		match := quotaPoolMatcher(isolatedSilent)
		if poolCount := countMatchingSubs(group, match); poolCount >= limit {
			if !h.evictOldest {
				shard.mu.Unlock()
				return nil, ErrTooManyStreams
			}
			evictedIDs = h.evictOldestLocked(group, poolCount-limit+1, match)
		}
	}
	if group == nil {
		group = make(map[*Subscription]struct{})
		shard.subs[key] = group
	}

	seq := h.subSeq.Add(1)
	clientID := cfg.clientID
	if clientID == "" {
		clientID = "sub-" + strconv.FormatUint(seq, 10)
	}
	sub := &Subscription{
		id:             clientID,
		key:            key,
		seq:            seq,
		events:         make(chan Event, h.bufferSize),
		done:           make(chan struct{}),
		silent:         cfg.silent,
		isolatedSilent: isolatedSilent,
	}
	group[sub] = struct{}{}
	shard.mu.Unlock()

	if h.onEvict != nil {
		for _, id := range evictedIDs {
			h.onEvict(id)
		}
	}
	return sub, nil
}

func (h *Hub) resolveSubscribeQuota(cfg subConfig) (limit int, isolatedSilent bool) {
	if cfg.silent {
		silentLimit := h.maxSilentPerKey
		if cfg.silentMaxForKey > 0 {
			silentLimit = cfg.silentMaxForKey
		}
		if silentLimit > 0 {
			return silentLimit, true
		}
	}
	limit = h.maxPerKey
	if cfg.maxForKey > 0 {
		limit = cfg.maxForKey
	}
	return limit, false
}

func quotaPoolMatcher(isolatedSilent bool) func(*Subscription) bool {
	return func(s *Subscription) bool {
		return s.isolatedSilent == isolatedSilent
	}
}

func countMatchingSubs(group map[*Subscription]struct{}, match func(*Subscription) bool) int {
	count := 0
	for sub := range group {
		if match(sub) {
			count++
		}
	}
	return count
}

func (h *Hub) evictOldestLocked(group map[*Subscription]struct{}, count int, match func(*Subscription) bool) []string {
	victims := selectOldestSubs(group, count, match)
	evicted := make([]string, 0, len(victims))
	for _, oldest := range victims {
		delete(group, oldest)
		if h.evictEvent != nil {
			ev := h.stampEventID(*h.evictEvent)
			select {
			case oldest.events <- ev:
			default:
			}
		}
		oldest.close()
		evicted = append(evicted, oldest.id)
	}
	return evicted
}

func selectOldestSubs(group map[*Subscription]struct{}, count int, match func(*Subscription) bool) []*Subscription {
	if count == 1 {
		var oldest *Subscription
		for sub := range group {
			if !match(sub) {
				continue
			}
			if oldest == nil || sub.seq < oldest.seq {
				oldest = sub
			}
		}
		return []*Subscription{oldest}
	}
	ordered := make([]*Subscription, 0, len(group))
	for sub := range group {
		if !match(sub) {
			continue
		}
		ordered = append(ordered, sub)
	}
	slices.SortFunc(ordered, func(a, b *Subscription) int {
		return cmp.Compare(a.seq, b.seq)
	})
	return ordered[:min(count, len(ordered))]
}

func removeSubLocked(shard *hubShard, sub *Subscription) {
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
	removeSubLocked(shard, sub)
}

func (h *Hub) stampEventID(ev Event) Event {
	if h.monotonicEventIDs && ev.ID == "" {
		ev.ID = h.eventIDPrefix + strconv.FormatUint(h.eventSeq.Add(1), 10)
	}
	return ev
}

// Publish delivers ev to every active subscriber of key without blocking.
// Subscribers whose buffers are full are handled according to WithSlowConsumerPolicy
// (dropped by default, or evicted and closed under SlowConsumerClose).
// Returns the number of subscribers that received the event.
func (h *Hub) Publish(key string, ev Event) int {
	shard := h.shardFor(key)

	shard.mu.RLock()
	if shard.closed {
		shard.mu.RUnlock()
		return 0
	}
	ev = h.stampEventID(ev)
	delivered, slow := h.deliverGroupLocked(shard.subs[key], ev)
	shard.mu.RUnlock()

	if len(slow) > 0 {
		h.evictSlowSubscribers(shard, slow)
	}
	return delivered
}

// PublishToKeys delivers ev once per unique non-empty key in keys without
// blocking, skipping empty and duplicate entries so subscribers of repeated
// keys do not receive duplicate frames. When WithMonotonicEventIDs is enabled
// and ev.ID is empty, a single monotonic ID is stamped once for all target
// keys. Subscribers whose buffers are full are handled according to
// WithSlowConsumerPolicy. Returns the total number of deliveries.
func (h *Hub) PublishToKeys(keys []string, ev Event) int {
	if len(keys) == 0 || h.closed.Load() {
		return 0
	}
	if len(keys) == 1 {
		if keys[0] == "" {
			return 0
		}
		return h.Publish(keys[0], ev)
	}
	if len(keys) <= smallPublishKeyLimit {
		return h.publishToSmallKeys(keys, ev)
	}
	return h.publishToManyKeys(keys, ev)
}

func (h *Hub) publishToSmallKeys(keys []string, ev Event) int {
	var seen [smallPublishKeyLimit]string
	seenCount := 0
	stamped := false
	totalDelivered := 0
	for _, key := range keys {
		if key == "" || slices.Contains(seen[:seenCount], key) {
			continue
		}
		seen[seenCount] = key
		seenCount++
		if !stamped {
			ev = h.stampEventID(ev)
			stamped = true
		}
		totalDelivered += h.Publish(key, ev)
	}
	return totalDelivered
}

func (h *Hub) publishToManyKeys(keys []string, ev Event) int {
	var seen map[string]struct{}
	stamped := false
	totalDelivered := 0
	for _, key := range keys {
		if key == "" {
			continue
		}
		if seen == nil {
			seen = make(map[string]struct{}, len(keys))
		} else if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		if !stamped {
			ev = h.stampEventID(ev)
			stamped = true
		}
		totalDelivered += h.Publish(key, ev)
	}
	return totalDelivered
}

// PublishAll broadcasts ev to every active subscriber across all shards without
// blocking. When WithMonotonicEventIDs is enabled and ev.ID is empty, a single
// monotonic ID is stamped once for the broadcast. Returns total deliveries.
func (h *Hub) PublishAll(ev Event) int {
	if h.closed.Load() {
		return 0
	}
	ev = h.stampEventID(ev)
	totalDelivered := 0
	for i := range h.shards {
		shard := &h.shards[i]
		shard.mu.RLock()
		var slow []*Subscription
		for _, group := range shard.subs {
			n, groupSlow := h.deliverGroupLocked(group, ev)
			totalDelivered += n
			slow = append(slow, groupSlow...)
		}
		shard.mu.RUnlock()

		if len(slow) > 0 {
			h.evictSlowSubscribers(shard, slow)
		}
	}
	return totalDelivered
}

func (h *Hub) deliverGroupLocked(group map[*Subscription]struct{}, ev Event) (int, []*Subscription) {
	delivered := 0
	var slow []*Subscription
	for sub := range group {
		select {
		case sub.events <- ev:
			delivered++
		default:
			if h.slowConsumerPolicy == SlowConsumerClose {
				slow = append(slow, sub)
			}
		}
	}
	return delivered, slow
}

func (h *Hub) evictSlowSubscribers(shard *hubShard, slow []*Subscription) {
	shard.mu.Lock()
	defer shard.mu.Unlock()
	for _, sub := range slow {
		removeSubLocked(shard, sub)
	}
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
	h.closed.Store(true)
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
