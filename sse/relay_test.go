// SPDX-License-Identifier: MIT

package sse_test

import (
	"context"
	"errors"
	"io"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/abeta-dev/go-libs/sse"
)

type errStreamReader struct {
	chunk string
	sent  bool
	err   error
}

func (r *errStreamReader) Read(p []byte) (int, error) {
	if !r.sent && r.chunk != "" {
		r.sent = true
		n := copy(p, r.chunk)
		return n, nil
	}
	return 0, r.err
}

type twoLineSyncReader struct {
	step       int
	secondSent chan struct{}
}

func (r *twoLineSyncReader) Read(p []byte) (int, error) {
	r.step++
	if r.step == 1 {
		return copy(p, "data: one\n"), nil
	}
	if r.step == 2 {
		close(r.secondSent)
		return copy(p, "data: two\n"), nil
	}
	return 0, io.EOF
}

func TestRelayStream_StreamsLinesAndIdleHeartbeat(t *testing.T) {
	pr, pw := io.Pipe()
	rec := newSyncRecorder()
	done := make(chan error, 1)

	go func() {
		done <- sse.RelayStream(
			context.Background(),
			rec,
			pr,
			nil,
			sse.WithRelayHeartbeat(15*time.Millisecond),
		)
	}()

	// Wait long enough for at least one idle keepalive comment before first chunk.
	time.Sleep(40 * time.Millisecond)

	if _, err := io.WriteString(pw, "event: token\ndata: hello\n\ndata: tail"); err != nil {
		t.Fatalf("pipe write failed: %v", err)
	}
	_ = pw.Close()

	if err := <-done; err != nil {
		t.Fatalf("RelayStream failed: %v", err)
	}

	if rec.Header().Get("Content-Type") != sse.ContentTypeEventStream {
		t.Fatalf("Content-Type = %q", rec.Header().Get("Content-Type"))
	}
	if rec.Header().Get("Cache-Control") != "no-cache, no-transform" {
		t.Fatalf("Cache-Control = %q", rec.Header().Get("Cache-Control"))
	}
	if rec.Header().Get("Connection") != "keep-alive" {
		t.Fatalf("Connection = %q", rec.Header().Get("Connection"))
	}
	if rec.Header().Get("X-Accel-Buffering") != "no" {
		t.Fatalf("X-Accel-Buffering = %q", rec.Header().Get("X-Accel-Buffering"))
	}

	body := rec.BodyString()
	for _, want := range []string{": keepalive\n\n", "event: token\ndata: hello\n\n", "data: tail"} {
		if !strings.Contains(body, want) {
			t.Fatalf("relay output missing %q\nfull body:\n%s", want, body)
		}
	}
}

func TestRelayStream_NilContextAndErrors(t *testing.T) {
	t.Run("unsupported_flusher", func(t *testing.T) {
		err := sse.RelayStream(context.Background(), &nonFlushingWriter{}, strings.NewReader("data: x\n\n"))
		if !errors.Is(err, sse.ErrStreamingUnsupported) {
			t.Fatalf("expected ErrStreamingUnsupported, got %v", err)
		}
	})

	t.Run("nil_source", func(t *testing.T) {
		rec := httptest.NewRecorder()
		err := sse.RelayStream(context.Background(), rec, nil)
		if !errors.Is(err, sse.ErrNilSource) {
			t.Fatalf("expected ErrNilSource, got %v", err)
		}
	})

	t.Run("nil_context_defaults_to_background", func(t *testing.T) {
		rec := httptest.NewRecorder()
		//nolint:staticcheck // intentionally testing nil context fallback
		err := sse.RelayStream(nil, rec, strings.NewReader("data: ok\n\n"))
		if err != nil {
			t.Fatalf("expected nil err, got %v", err)
		}
		if rec.Body.String() != "data: ok\n\n" {
			t.Fatalf("unexpected body: %q", rec.Body.String())
		}
	})

	t.Run("pre_canceled_context", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		rec := httptest.NewRecorder()
		err := sse.RelayStream(ctx, rec, strings.NewReader("data: x\n\n"))
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled, got %v", err)
		}
	})

	t.Run("context_canceled_while_idle", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		pr, pw := io.Pipe()
		defer func() { _ = pw.Close() }()

		rec := newSyncRecorder()
		done := make(chan error, 1)
		go func() {
			done <- sse.RelayStream(ctx, rec, pr)
		}()

		time.Sleep(10 * time.Millisecond)
		cancel()

		if err := <-done; !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled, got %v", err)
		}
		_ = pw.Close()
	})

	t.Run("source_read_error", func(t *testing.T) {
		wantErr := errors.New("upstream reset")
		rec := httptest.NewRecorder()
		err := sse.RelayStream(context.Background(), rec, &errStreamReader{
			chunk: "data: partial\n",
			err:   wantErr,
		})
		if !errors.Is(err, wantErr) {
			t.Fatalf("expected %v, got %v", wantErr, err)
		}
		if rec.Body.String() != "data: partial\n" {
			t.Fatalf("unexpected partial body: %q", rec.Body.String())
		}
	})

	t.Run("writer_error_on_data_and_reader_done_exit", func(t *testing.T) {
		fw := &failAfterNWriter{writesLeft: 0}
		src := &twoLineSyncReader{secondSent: make(chan struct{})}
		err := sse.RelayStream(context.Background(), fw, src)
		if err == nil {
			t.Fatal("expected write error")
		}
		<-src.secondSent
		// Give readRelayLines goroutine a moment to observe <-done and exit cleanly.
		time.Sleep(10 * time.Millisecond)
	})

	t.Run("writer_error_on_heartbeat", func(t *testing.T) {
		pr, pw := io.Pipe()
		defer func() { _ = pw.Close() }()
		fw := &failAfterNWriter{writesLeft: 0}
		err := sse.RelayStream(context.Background(), fw, pr, sse.WithRelayHeartbeat(5*time.Millisecond))
		if err == nil {
			t.Fatal("expected heartbeat write error")
		}
	})
}
