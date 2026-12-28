// SPDX-License-Identifier: MIT

package httpclient_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/abeta-dev/go-libs/circuitbreaker"
	"github.com/abeta-dev/go-libs/httpclient"
	"github.com/abeta-dev/go-libs/retry"
)

type throttleRoundTripFunc func(*http.Request) (*http.Response, error)

func (f throttleRoundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func TestBatchThrottleGuard_UnitAndNilSafety(t *testing.T) {
	t.Parallel()

	// Nil receiver and nil context safety.
	var nilGuard *httpclient.BatchThrottleGuard
	if nilGuard.Tripped() {
		t.Fatal("nil guard must not be tripped")
	}
	if nilGuard.Reason() != "" {
		t.Fatal("nil guard reason must be empty")
	}
	nilGuard.Trip("ignored")
	nilGuard.Reset()

	var nilCtx context.Context
	if got := httpclient.BatchThrottleGuardFromContext(nilCtx); got != nil {
		t.Fatalf("expected nil from nil context, got %v", got)
	}
	if got := httpclient.BatchThrottleGuardFromContext(context.Background()); got != nil {
		t.Fatalf("expected nil from plain context, got %v", got)
	}
	if ctx := httpclient.WithBatchThrottleGuard(nilCtx, nil); ctx == nil || httpclient.BatchThrottleGuardFromContext(ctx) != nil {
		t.Fatal("WithBatchThrottleGuard(nil, nil) must return non-nil context without guard")
	}

	g := httpclient.NewBatchThrottleGuard()
	ctx := httpclient.WithBatchThrottleGuard(nilCtx, g)
	if got := httpclient.BatchThrottleGuardFromContext(ctx); got != g {
		t.Fatalf("BatchThrottleGuardFromContext mismatch: got %p, want %p", got, g)
	}

	// Trip without reason, then with reason, then confirm first non-empty reason sticks until Reset.
	if g.Tripped() || g.Reason() != "" {
		t.Fatal("fresh guard must be untripped with empty reason")
	}
	g.Trip("")
	if !g.Tripped() || g.Reason() != "" {
		t.Fatalf("empty-reason trip got tripped=%v reason=%q", g.Tripped(), g.Reason())
	}
	g.Trip("HTTP 429 Too Many Requests")
	g.Trip("later reason")
	if !g.Tripped() || g.Reason() != "HTTP 429 Too Many Requests" {
		t.Fatalf("expected original non-empty reason, got tripped=%v reason=%q", g.Tripped(), g.Reason())
	}

	g.Reset()
	if g.Tripped() || g.Reason() != "" {
		t.Fatalf("post-reset guard must be clear, got tripped=%v reason=%q", g.Tripped(), g.Reason())
	}
}

func TestResilientTransport_BatchThrottleGuard_PreDialFailFast(t *testing.T) {
	t.Parallel()

	var dialCalls atomic.Int32
	var rlCalls atomic.Int32
	cb := circuitbreaker.NewConsecutiveBreaker(1, time.Minute)
	client := httpclient.New(
		httpclient.WithTransport(throttleRoundTripFunc(func(*http.Request) (*http.Response, error) {
			dialCalls.Add(1)
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader("ok"))}, nil
		})),
		httpclient.WithRateLimiterFunc(func(*http.Request) bool {
			rlCalls.Add(1)
			return true
		}),
		httpclient.WithCircuitBreaker(cb),
	)

	// 1. Pre-tripped with reason -> fails fast with wrapped ErrBatchThrottled before dialing/RL/CB.
	g := httpclient.NewBatchThrottleGuard()
	g.Trip("upstream quota exhausted")
	ctx := httpclient.WithBatchThrottleGuard(context.Background(), g)
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "https://api.example.com/items", nil)

	resp, err := client.Do(req)
	if resp != nil {
		_ = resp.Body.Close()
		t.Fatalf("expected nil response, got %v", resp)
	}
	if !errors.Is(err, httpclient.ErrBatchThrottled) || !strings.Contains(err.Error(), "upstream quota exhausted") {
		t.Fatalf("err = %v, want ErrBatchThrottled with reason", err)
	}
	if dialCalls.Load() != 0 || rlCalls.Load() != 0 {
		t.Fatalf("expected 0 dial & 0 RL calls, got dial=%d rl=%d", dialCalls.Load(), rlCalls.Load())
	}
	if cb.State() != circuitbreaker.StateClosed {
		t.Fatalf("pre-dial batch abort must not trip circuit breaker: state=%v", cb.State())
	}

	// 2. Pre-tripped without reason -> fails fast with bare ErrBatchThrottled.
	g.Reset()
	g.Trip("")
	req2, _ := http.NewRequestWithContext(ctx, http.MethodGet, "https://api.example.com/items", nil)
	_, err = client.Do(req2)
	if !errors.Is(err, httpclient.ErrBatchThrottled) {
		t.Fatalf("err = %v, want ErrBatchThrottled", err)
	}
	if dialCalls.Load() != 0 {
		t.Fatalf("expected 0 dial calls, got %d", dialCalls.Load())
	}
}

func TestResilientTransport_BatchThrottleGuard_TripsOn429AndStopsRetries(t *testing.T) {
	t.Parallel()

	var dialCalls atomic.Int32
	var observedAttempts atomic.Int32
	var sawWillRetry atomic.Bool

	client := httpclient.New(
		httpclient.WithTransport(throttleRoundTripFunc(func(*http.Request) (*http.Response, error) {
			dialCalls.Add(1)
			return &http.Response{
				StatusCode: http.StatusTooManyRequests,
				Header:     http.Header{"Retry-After": []string{"30"}},
				Body:       io.NopCloser(strings.NewReader("rate limited")),
			}, nil
		})),
		httpclient.WithRetry(retry.Config{
			Attempts:    4,
			InitialWait: time.Millisecond,
			Strategy:    retry.Constant,
		}),
		httpclient.WithOnAttempt(func(info httpclient.AttemptInfo) {
			observedAttempts.Add(1)
			if info.WillRetry {
				sawWillRetry.Store(true)
			}
		}),
	)

	g := httpclient.NewBatchThrottleGuard()
	ctx := httpclient.WithBatchThrottleGuard(context.Background(), g)

	// Request 1 hits 429 -> trips guard, does NOT retry 3 more times, returns the 429 response.
	req1, _ := http.NewRequestWithContext(ctx, http.MethodGet, "https://api.example.com/a", nil)
	resp, err := client.Do(req1)
	if err != nil {
		t.Fatalf("first 429 returned unexpected error: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("status = %d, want 429", resp.StatusCode)
	}
	if !g.Tripped() || g.Reason() != "HTTP 429 Too Many Requests" {
		t.Fatalf("guard not tripped cleanly: tripped=%v reason=%q", g.Tripped(), g.Reason())
	}
	if dialCalls.Load() != 1 || observedAttempts.Load() != 1 || sawWillRetry.Load() {
		t.Fatalf("expected single attempt without retry: dials=%d attempts=%d willRetry=%v", dialCalls.Load(), observedAttempts.Load(), sawWillRetry.Load())
	}

	// Sibling request 2 carrying the same context immediately fails fast with ErrBatchThrottled.
	req2, _ := http.NewRequestWithContext(ctx, http.MethodGet, "https://api.example.com/b", nil)
	_, err = client.Do(req2)
	if !errors.Is(err, httpclient.ErrBatchThrottled) {
		t.Fatalf("sibling err = %v, want ErrBatchThrottled", err)
	}
	if dialCalls.Load() != 1 {
		t.Fatalf("sibling must not dial: dials=%d", dialCalls.Load())
	}
}

func TestResilientTransport_BatchThrottleGuard_AbortsMidRetryAndConcurrentBatch(t *testing.T) {
	t.Parallel()

	// 1. Mid-retry abort: attempt 1 returns 503, sibling trips guard during backoff -> attempt 2 aborts before dialing.
	g2 := httpclient.NewBatchThrottleGuard()
	var dials2 atomic.Int32
	client2 := httpclient.New(
		httpclient.WithTransport(throttleRoundTripFunc(func(*http.Request) (*http.Response, error) {
			dials2.Add(1)
			return &http.Response{
				StatusCode: http.StatusServiceUnavailable,
				Body:       io.NopCloser(strings.NewReader("busy")),
			}, nil
		})),
		httpclient.WithRetry(retry.Config{
			Attempts:    3,
			InitialWait: time.Millisecond,
			Strategy:    retry.Constant,
		}),
		httpclient.WithOnAttempt(func(httpclient.AttemptInfo) {
			// Simulate sibling tripping the guard right before attempt 2 starts.
			g2.Trip("tripped during backoff")
		}),
	)
	req, _ := http.NewRequestWithContext(
		httpclient.WithBatchThrottleGuard(context.Background(), g2),
		http.MethodGet,
		"https://api.example.com/retry",
		nil,
	)
	_, err := client2.Do(req)
	if !errors.Is(err, httpclient.ErrBatchThrottled) {
		t.Fatalf("mid-retry err = %v, want ErrBatchThrottled", err)
	}
	if dials2.Load() != 1 {
		t.Fatalf("expected 1 dial before mid-retry abort, got %d", dials2.Load())
	}

	// 2. Concurrent batch under -race: 1st 429 trips guard and aborts remaining goroutines.
	batchGuard := httpclient.NewBatchThrottleGuard()
	batchCtx := httpclient.WithBatchThrottleGuard(context.Background(), batchGuard)
	var batchDials atomic.Int32
	batchClient := httpclient.New(
		httpclient.WithTransport(throttleRoundTripFunc(func(*http.Request) (*http.Response, error) {
			n := batchDials.Add(1)
			if n == 1 {
				return &http.Response{
					StatusCode: http.StatusTooManyRequests,
					Body:       io.NopCloser(strings.NewReader("429")),
				}, nil
			}
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader("ok")),
			}, nil
		})),
	)

	// Trigger first request synchronously to trip the guard, then fan out 32 concurrent siblings.
	firstReq, _ := http.NewRequestWithContext(batchCtx, http.MethodGet, "https://api.example.com/0", nil)
	firstResp, err := batchClient.Do(firstReq)
	if err != nil {
		t.Fatalf("first request err: %v", err)
	}
	_ = firstResp.Body.Close()

	var throttled atomic.Int32
	var wg sync.WaitGroup
	for range 32 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r, _ := http.NewRequestWithContext(batchCtx, http.MethodGet, "https://api.example.com/item", nil)
			if _, e := batchClient.Do(r); errors.Is(e, httpclient.ErrBatchThrottled) {
				throttled.Add(1)
			}
		}()
	}
	wg.Wait()
	if throttled.Load() != 32 || batchDials.Load() != 1 {
		t.Fatalf("expected 32 aborted siblings & 1 dial, got throttled=%d dials=%d", throttled.Load(), batchDials.Load())
	}

	// 3. Trip during request body buffering before circuit breaker must abort cleanly without tripping CB.
	gBuf := httpclient.NewBatchThrottleGuard()
	cbBuf := circuitbreaker.NewConsecutiveBreaker(1, time.Minute)
	var bufDials atomic.Int32
	clientBuf := httpclient.New(
		httpclient.WithTransport(throttleRoundTripFunc(func(*http.Request) (*http.Response, error) {
			bufDials.Add(1)
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader("ok"))}, nil
		})),
		httpclient.WithRetry(retry.Config{Attempts: 2, InitialWait: time.Millisecond, Strategy: retry.Constant}),
		httpclient.WithCircuitBreaker(cbBuf),
		httpclient.WithIdempotentRetryOnly(false),
	)
	trippingBody := io.NopCloser(tripOnRead{guard: gBuf, data: strings.NewReader("payload")})
	reqBuf, _ := http.NewRequestWithContext(httpclient.WithBatchThrottleGuard(context.Background(), gBuf), http.MethodPost, "https://api.example.com/buf", trippingBody)
	reqBuf.GetBody = nil
	if _, err := clientBuf.Do(reqBuf); !errors.Is(err, httpclient.ErrBatchThrottled) {
		t.Fatalf("post-buffer throttle err = %v, want ErrBatchThrottled", err)
	}
	if bufDials.Load() != 0 || cbBuf.State() != circuitbreaker.StateClosed {
		t.Fatalf("post-buffer throttle must not dial or trip CB: dials=%d cb=%v", bufDials.Load(), cbBuf.State())
	}

	// 4. Concurrent Trip / Reason / Tripped / Reset stress under -race.
	stressGuard := httpclient.NewBatchThrottleGuard()
	var stressWG sync.WaitGroup
	for i := range 16 {
		stressWG.Add(1)
		go func(id int) {
			defer stressWG.Done()
			for range 100 {
				switch id % 4 {
				case 0:
					stressGuard.Reset()
				case 1:
					stressGuard.Trip("")
				default:
					stressGuard.Trip("rate limited")
				}
				_ = stressGuard.Tripped()
				_ = stressGuard.Reason()
			}
		}(i)
	}
	stressWG.Wait()
}

type tripOnRead struct {
	guard *httpclient.BatchThrottleGuard
	data  io.Reader
}

func (t tripOnRead) Read(p []byte) (int, error) {
	t.guard.Trip("tripped during body read")
	return t.data.Read(p)
}
