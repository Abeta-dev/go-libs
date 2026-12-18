// SPDX-License-Identifier: MIT

// Package batcher provides a zero-dependency, generic bounded asynchronous
// event batcher with size- and interval-triggered flushing, configurable
// overflow strategies (DropOldest, DropNewest, Block), panic-isolated flush
// execution, and graceful shutdown draining.
package batcher

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"
)

const (
	// DefaultFlushSize is the default batch size that triggers an immediate flush.
	DefaultFlushSize = 100
	// DefaultFlushInterval is the default maximum interval between periodic flushes.
	DefaultFlushInterval = time.Second
	// DefaultMaxBuffer is the default bounded ring-buffer capacity.
	DefaultMaxBuffer = 1000
	// DefaultFlushTimeout is the default timeout applied to background flush calls.
	DefaultFlushTimeout = 30 * time.Second
)

var (
	// ErrNilFlushFunc is returned by New when flush is nil.
	ErrNilFlushFunc = errors.New("batcher: flush function must not be nil")
	// ErrClosed is returned by Enqueue or Flush after Close has been initiated.
	ErrClosed = errors.New("batcher: batcher is closed")
	// ErrBufferFull is returned by Enqueue under DropNewest when the buffer is at capacity.
	ErrBufferFull = errors.New("batcher: buffer full")
)

// OverflowPolicy determines Enqueue behavior when the bounded buffer is full.
type OverflowPolicy int

const (
	// Block waits until buffer space frees up, the batcher closes, or ctx is canceled.
	Block OverflowPolicy = iota
	// DropNewest rejects the incoming item immediately with ErrBufferFull.
	DropNewest
	// DropOldest evicts the oldest buffered item in O(1) to enqueue the incoming item.
	DropOldest
)

// FlushFunc processes a slice of batched items.
type FlushFunc[T any] func(ctx context.Context, items []T) error

// Stats reports point-in-time counters and last-flush timestamp for a Batcher.
type Stats struct {
	Enqueued    uint64
	Flushed     uint64
	Dropped     uint64
	FlushErrors uint64
	LastFlush   time.Time
}

type tickerFactory func(time.Duration) (<-chan time.Time, func())

type config struct {
	flushSize      int
	flushInterval  time.Duration
	maxBuffer      int
	overflowPolicy OverflowPolicy
	flushTimeout   time.Duration
	onError        func(error)
	nowFn          func() time.Time
	tickerFn       tickerFactory
}

// Option configures a Batcher created by New.
type Option func(*config)

// WithFlushSize sets the number of buffered items that triggers a flush.
// Non-positive values are ignored.
func WithFlushSize(n int) Option {
	return func(c *config) {
		if n > 0 {
			c.flushSize = n
		}
	}
}

// WithFlushInterval sets the periodic flush interval. Non-positive values are ignored.
func WithFlushInterval(d time.Duration) Option {
	return func(c *config) {
		if d > 0 {
			c.flushInterval = d
		}
	}
}

// WithMaxBuffer sets the bounded ring-buffer capacity. Non-positive values are ignored.
// If smaller than flushSize, it is raised to flushSize.
func WithMaxBuffer(n int) Option {
	return func(c *config) {
		if n > 0 {
			c.maxBuffer = n
		}
	}
}

// WithOverflowPolicy sets how Enqueue behaves when the buffer reaches maxBuffer.
func WithOverflowPolicy(p OverflowPolicy) Option {
	return func(c *config) {
		if p == Block || p == DropNewest || p == DropOldest {
			c.overflowPolicy = p
		}
	}
}

// WithFlushTimeout sets the per-batch context timeout for background flushes.
// Non-positive values are ignored.
func WithFlushTimeout(d time.Duration) Option {
	return func(c *config) {
		if d > 0 {
			c.flushTimeout = d
		}
	}
}

// WithOnError registers an observer callback invoked when a flush returns an error or panics.
func WithOnError(fn func(error)) Option {
	return func(c *config) {
		c.onError = fn
	}
}

// WithClock overrides the clock used for Stats.LastFlush timestamps.
func WithClock(now func() time.Time) Option {
	return func(c *config) {
		if now != nil {
			c.nowFn = now
		}
	}
}

// WithTicker overrides periodic tick creation for deterministic testing.
func WithTicker(fn func(time.Duration) (<-chan time.Time, func())) Option {
	return func(c *config) {
		if fn != nil {
			c.tickerFn = fn
		}
	}
}

func defaultTicker(d time.Duration) (ch <-chan time.Time, stop func()) {
	t := time.NewTicker(d)
	return t.C, t.Stop
}

type flushRequest struct {
	ctx  context.Context
	done chan error
}

// Batcher buffers items in a bounded ring buffer and flushes them in batches
// asynchronously by size, interval, explicit Flush, or graceful Close.
type Batcher[T any] struct {
	flush          FlushFunc[T]
	flushSize      int
	flushInterval  time.Duration
	maxBuffer      int
	overflowPolicy OverflowPolicy
	flushTimeout   time.Duration
	onError        func(error)
	nowFn          func() time.Time
	tickerFn       tickerFactory

	mu        sync.Mutex
	buf       []T
	head      int
	count     int
	closed    bool
	spaceCh   chan struct{}
	lastFlush time.Time
	closeErr  error

	closing       chan struct{}
	done          chan struct{}
	sizeSig       chan struct{}
	manualFlushCh chan flushRequest
	closeCh       chan flushRequest

	enqueued    atomic.Uint64
	flushed     atomic.Uint64
	dropped     atomic.Uint64
	flushErrors atomic.Uint64
}

// New constructs and starts a bounded async Batcher. Call Close to drain and
// stop the background worker goroutine.
func New[T any](flush FlushFunc[T], opts ...Option) (*Batcher[T], error) {
	if flush == nil {
		return nil, ErrNilFlushFunc
	}
	cfg := config{
		flushSize:      DefaultFlushSize,
		flushInterval:  DefaultFlushInterval,
		maxBuffer:      DefaultMaxBuffer,
		overflowPolicy: Block,
		flushTimeout:   DefaultFlushTimeout,
		nowFn:          time.Now,
		tickerFn:       defaultTicker,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	if cfg.maxBuffer < cfg.flushSize {
		cfg.maxBuffer = cfg.flushSize
	}

	b := &Batcher[T]{
		flush:          flush,
		flushSize:      cfg.flushSize,
		flushInterval:  cfg.flushInterval,
		maxBuffer:      cfg.maxBuffer,
		overflowPolicy: cfg.overflowPolicy,
		flushTimeout:   cfg.flushTimeout,
		onError:        cfg.onError,
		nowFn:          cfg.nowFn,
		tickerFn:       cfg.tickerFn,
		buf:            make([]T, cfg.maxBuffer),
		closing:        make(chan struct{}),
		done:           make(chan struct{}),
		sizeSig:        make(chan struct{}, 1),
		manualFlushCh:  make(chan flushRequest),
		closeCh:        make(chan flushRequest, 1),
	}
	go b.run()
	return b, nil
}

// Enqueue adds item to the batcher buffer according to the configured overflow policy.
func (b *Batcher[T]) Enqueue(ctx context.Context, item T) error {
	for {
		b.mu.Lock()
		if b.closed {
			b.mu.Unlock()
			return ErrClosed
		}
		if b.count < b.maxBuffer {
			b.pushLocked(item)
			b.enqueued.Add(1)
			shouldSignal := b.count >= b.flushSize
			b.mu.Unlock()
			if shouldSignal {
				b.signalSize()
			}
			return nil
		}

		switch b.overflowPolicy {
		case DropOldest:
			b.dropOldestAndPushLocked(item)
			b.dropped.Add(1)
			b.enqueued.Add(1)
			b.mu.Unlock()
			b.signalSize()
			return nil
		case DropNewest:
			b.dropped.Add(1)
			b.mu.Unlock()
			return ErrBufferFull
		default:
			if b.spaceCh == nil {
				b.spaceCh = make(chan struct{})
			}
			waitCh := b.spaceCh
			b.mu.Unlock()

			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-b.closing:
				return ErrClosed
			case <-waitCh:
			}
		}
	}
}

// Flush synchronously flushes all currently buffered items, honoring ctx.
func (b *Batcher[T]) Flush(ctx context.Context) error {
	if b.isClosing() {
		return ErrClosed
	}
	req := flushRequest{ctx: ctx, done: make(chan error, 1)}
	select {
	case <-b.closing:
		return ErrClosed
	case <-ctx.Done():
		return ctx.Err()
	case b.manualFlushCh <- req:
	}
	select {
	case err := <-req.done:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Close stops accepting new items, drains all buffered items using ctx, and
// waits for the background worker to exit. Close is idempotent.
func (b *Batcher[T]) Close(ctx context.Context) error {
	b.mu.Lock()
	alreadyClosed := b.closed
	if !alreadyClosed {
		b.closed = true
		close(b.closing)
		b.notifySpaceLocked()
	}
	b.mu.Unlock()

	if !alreadyClosed {
		b.closeCh <- flushRequest{ctx: ctx}
	}

	select {
	case <-b.done:
		b.mu.Lock()
		err := b.closeErr
		b.mu.Unlock()
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Len returns the number of items currently waiting in the buffer.
func (b *Batcher[T]) Len() int {
	b.mu.Lock()
	n := b.count
	b.mu.Unlock()
	return n
}

// Stats returns a point-in-time snapshot of batcher metrics.
func (b *Batcher[T]) Stats() Stats {
	b.mu.Lock()
	lf := b.lastFlush
	b.mu.Unlock()
	return Stats{
		Enqueued:    b.enqueued.Load(),
		Flushed:     b.flushed.Load(),
		Dropped:     b.dropped.Load(),
		FlushErrors: b.flushErrors.Load(),
		LastFlush:   lf,
	}
}

func (b *Batcher[T]) run() {
	tickCh, stopTicker := b.tickerFn(b.flushInterval)
	defer stopTicker()
	defer close(b.done)

	for {
		select {
		case req := <-b.closeCh:
			b.finishClose(req.ctx)
			return
		default:
		}
		select {
		case req := <-b.manualFlushCh:
			req.done <- b.drainSnapshot(req.ctx)
			continue
		default:
		}

		select {
		case <-b.sizeSig:
			_ = b.drainOneReadyBatch()
		case <-tickCh:
			_ = b.drainBackgroundSnapshot()
		case req := <-b.manualFlushCh:
			req.done <- b.drainSnapshot(req.ctx)
		case req := <-b.closeCh:
			b.finishClose(req.ctx)
			return
		}
	}
}

func (b *Batcher[T]) finishClose(ctx context.Context) {
	err := b.drainSnapshot(ctx)
	b.mu.Lock()
	b.closeErr = err
	b.mu.Unlock()
}

func (b *Batcher[T]) drainOneReadyBatch() error {
	batch, moreReady := b.popBatch(b.flushSize, true)
	if len(batch) == 0 {
		return nil
	}
	err := b.flushBackground(batch)
	if moreReady && !b.isClosing() {
		b.signalSize()
	}
	return err
}

func (b *Batcher[T]) drainBackgroundSnapshot() error {
	remaining := b.Len()
	var firstErr error
	for remaining > 0 && !b.isClosing() {
		select {
		case req := <-b.manualFlushCh:
			req.done <- b.drainSnapshot(req.ctx)
			return firstErr
		default:
		}
		batch, _ := b.popBatch(min(b.flushSize, remaining), false)
		remaining -= len(batch)
		if err := b.flushBackground(batch); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

func (b *Batcher[T]) drainSnapshot(ctx context.Context) error {
	remaining := b.Len()
	var firstErr error
	for remaining > 0 {
		if err := ctx.Err(); err != nil {
			if firstErr == nil {
				firstErr = err
			}
			return firstErr
		}
		batch, _ := b.popBatch(min(b.flushSize, remaining), false)
		remaining -= len(batch)
		if err := b.invokeFlush(ctx, batch); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

func (b *Batcher[T]) flushBackground(batch []T) error {
	ctx, cancel := context.WithTimeout(context.Background(), b.flushTimeout)
	defer cancel()
	return b.invokeFlush(ctx, batch)
}

func (b *Batcher[T]) invokeFlush(ctx context.Context, batch []T) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("batcher: flush panic: %v", r)
		}
		if err != nil {
			b.flushErrors.Add(1)
			b.notifyError(err)
			return
		}
		b.flushed.Add(uint64(len(batch)))
		b.mu.Lock()
		b.lastFlush = b.nowFn().UTC()
		b.mu.Unlock()
	}()
	return b.flush(ctx, batch)
}

func (b *Batcher[T]) notifyError(err error) {
	if b.onError == nil {
		return
	}
	defer func() {
		_ = recover()
	}()
	b.onError(err)
}

func (b *Batcher[T]) isClosing() bool {
	select {
	case <-b.closing:
		return true
	default:
		return false
	}
}

func (b *Batcher[T]) pushLocked(item T) {
	idx := (b.head + b.count) % b.maxBuffer
	b.buf[idx] = item
	b.count++
}

func (b *Batcher[T]) dropOldestAndPushLocked(item T) {
	b.buf[b.head] = item
	b.head = (b.head + 1) % b.maxBuffer
}

func (b *Batcher[T]) popBatch(limit int, onlyIfFull bool) ([]T, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()

	if b.count == 0 || (onlyIfFull && b.count < limit) {
		return nil, false
	}
	n := min(b.count, limit)
	out := make([]T, n)
	var zero T
	for i := range n {
		out[i] = b.buf[b.head]
		b.buf[b.head] = zero
		b.head = (b.head + 1) % b.maxBuffer
	}
	b.count -= n
	b.notifySpaceLocked()
	return out, b.count >= b.flushSize
}

func (b *Batcher[T]) notifySpaceLocked() {
	if b.spaceCh != nil {
		close(b.spaceCh)
		b.spaceCh = nil
	}
}

func (b *Batcher[T]) signalSize() {
	select {
	case b.sizeSig <- struct{}{}:
	default:
	}
}
