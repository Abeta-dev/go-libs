// SPDX-License-Identifier: MIT

package sse

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net/http"
	"time"
)

// ErrNilSource is returned by RelayStream when the source reader is nil.
var ErrNilSource = errors.New("sse: relay source reader is nil")

var keepaliveFrame = []byte(": keepalive\n\n")

type relayConfig struct {
	heartbeat time.Duration
}

// RelayOption configures RelayStream.
type RelayOption func(*relayConfig)

// WithRelayHeartbeat enables periodic ": keepalive\n\n" SSE comment frames
// whenever the upstream stream is idle for interval.
func WithRelayHeartbeat(interval time.Duration) RelayOption {
	return func(c *relayConfig) {
		if interval > 0 {
			c.heartbeat = interval
		}
	}
}

type relayLine struct {
	data []byte
	err  error
}

// RelayStream proxies an upstream Server-Sent Events byte stream from src to w.
// It sets canonical unbuffered SSE headers, flushes immediately after each line
// or event boundary, honors ctx cancellation, and optionally emits idle
// ": keepalive\n\n" comment frames via WithRelayHeartbeat.
func RelayStream(ctx context.Context, w http.ResponseWriter, src io.Reader, opts ...RelayOption) error {
	flusher, ok := resolveFlusher(w)
	if !ok {
		return ErrStreamingUnsupported
	}
	if src == nil {
		return ErrNilSource
	}
	if ctx == nil {
		ctx = context.Background()
	}

	var cfg relayConfig
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}

	h := w.Header()
	h.Set("Content-Type", ContentTypeEventStream)
	h.Set("Cache-Control", "no-cache, no-transform")
	h.Set("Connection", "keep-alive")
	h.Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	flusher.Flush()

	if err := ctx.Err(); err != nil {
		return err
	}

	lines := make(chan relayLine)
	done := make(chan struct{})
	defer close(done)

	go readRelayLines(bufio.NewReader(src), lines, done)
	return relayLoop(ctx, w, flusher, lines, cfg.heartbeat)
}

func relayLoop(
	ctx context.Context,
	w http.ResponseWriter,
	flusher http.Flusher,
	lines <-chan relayLine,
	heartbeat time.Duration,
) error {
	var (
		timer   *time.Timer
		timerCh <-chan time.Time
	)
	if heartbeat > 0 {
		timer = time.NewTimer(heartbeat)
		defer timer.Stop()
		timerCh = timer.C
	}

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-timerCh:
			if err := writeAndFlush(w, flusher, keepaliveFrame); err != nil {
				return err
			}
			timer.Reset(heartbeat)
		case res := <-lines:
			if len(res.data) > 0 {
				if err := writeAndFlush(w, flusher, res.data); err != nil {
					return err
				}
				if timer != nil {
					timer.Reset(heartbeat)
				}
			}
			if res.err != nil {
				if errors.Is(res.err, io.EOF) {
					return nil
				}
				return res.err
			}
		}
	}
}

func writeAndFlush(w http.ResponseWriter, flusher http.Flusher, data []byte) error {
	if _, err := w.Write(data); err != nil { //nolint:gosec // G705: transparent SSE relay forwarding upstream event-stream bytes
		return err
	}
	flusher.Flush()
	return nil
}

func readRelayLines(br *bufio.Reader, out chan<- relayLine, done <-chan struct{}) {
	for {
		line, err := br.ReadBytes('\n')
		select {
		case out <- relayLine{data: line, err: err}:
		case <-done:
			return
		}
		if err != nil {
			return
		}
	}
}
