// SPDX-License-Identifier: MIT

package httpclient

import (
	"context"
	"errors"
	"math"
	"net/http"
	"testing"
	"time"

	"github.com/abeta-dev/go-libs/circuitbreaker"
	"github.com/abeta-dev/go-libs/retry"
	"go.opentelemetry.io/otel/trace/noop"
)

type errRoundTripper struct {
	err error
}

func (e errRoundTripper) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, e.err
}

func TestHTTPClient_InternalBranches(t *testing.T) {
	// 1. NewRoundTripper nil metrics & nil transport fallback
	rt := NewRoundTripper(
		WithMetrics(Metrics{}),
		func(o *options) { o.transport = nil },
	)
	if rt == nil {
		t.Fatal("expected non-nil RoundTripper")
	}

	// 2. CircuitBreaker transport error (resp == nil, execErr != nil) + Telemetry error recording + ShouldRetry false
	netErr := errors.New("network unreachable")
	cb := circuitbreaker.NewConsecutiveBreaker(5, time.Minute)
	tracer := noop.NewTracerProvider().Tracer("test")

	rtErr := NewRoundTripper(
		WithTransport(errRoundTripper{err: netErr}),
		WithCircuitBreaker(cb),
		WithTelemetry(tracer),
		WithRetry(retry.Config{
			Attempts:    3,
			ShouldRetry: func(err error) bool { return false },
		}),
	)

	req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, "http://example.com", nil)
	resp, err := rtErr.RoundTrip(req)
	if resp != nil {
		_ = resp.Body.Close()
	}
	if !errors.Is(err, netErr) {
		t.Fatalf("expected netErr, got %v", err)
	}

	// 3. Pre-cancelled context entering executeRetries
	ctxCancel, cancel := context.WithCancel(context.Background())
	cancel()
	reqCancel, _ := http.NewRequestWithContext(ctxCancel, http.MethodGet, "http://example.com", nil)
	rtPlain := NewRoundTripper(WithTransport(errRoundTripper{err: netErr}))
	respCancel, err := rtPlain.RoundTrip(reqCancel)
	if respCancel != nil {
		_ = respCancel.Body.Close()
	}
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}

	// 4. computeRetryWait branches: >30 attempts, MaxWait cap, unknown strategy, and negative maxWait on ExponentialJitter
	w1 := computeRetryWait(retry.Config{
		InitialWait: 10 * time.Millisecond,
		MaxWait:     15 * time.Millisecond,
		Strategy:    retry.Exponential,
	}, 35)
	if w1 != 15*time.Millisecond {
		t.Fatalf("expected MaxWait cap 15ms, got %v", w1)
	}

	w2 := computeRetryWait(retry.Config{
		InitialWait: 10 * time.Millisecond,
		Strategy:    retry.Strategy(999),
	}, 1)
	if w2 != 10*time.Millisecond {
		t.Fatalf("expected default strategy wait 10ms, got %v", w2)
	}

	// ExponentialJitter where float64(InitialWait)*mult overflows to +Inf -> <=0 check or NaN
	w3 := computeRetryWait(retry.Config{
		InitialWait: time.Duration(math.MaxInt64),
		Strategy:    retry.ExponentialJitter,
	}, 2000)
	_ = w3

	// 5. ExponentialJitter clamps maxWait to MaxWait BEFORE multiplying by rand.Float64()
	//    so high attempts spread across [0, MaxWait] instead of thundering-herd clamping at MaxWait.
	const samples = 200
	belowHalf := 0
	for range samples {
		w := computeRetryWait(retry.Config{
			InitialWait: time.Second,
			MaxWait:     5 * time.Second,
			Strategy:    retry.ExponentialJitter,
		}, 10)
		if w < 0 || w > 5*time.Second {
			t.Fatalf("jitter out of [0, 5s]: %v", w)
		}
		if w < 2500*time.Millisecond {
			belowHalf++
		}
	}
	if belowHalf < 40 {
		t.Fatalf("ExponentialJitter collapsed near MaxWait (only %d/%d samples < 2.5s)", belowHalf, samples)
	}
}

func TestDefaultTransportAndNewInstrumented(t *testing.T) {
	// 1. DefaultTransport clones http.DefaultTransport without mutating global state
	tr := DefaultTransport()
	if tr == http.DefaultTransport {
		t.Fatal("DefaultTransport must return a fresh clone, not http.DefaultTransport")
	}
	if tr.MaxIdleConnsPerHost != 20 || tr.TLSHandshakeTimeout != 5*time.Second || tr.ResponseHeaderTimeout != 10*time.Second {
		t.Fatalf("unexpected DefaultTransport tuning: %+v", tr)
	}

	// 2. Fallback when http.DefaultTransport is not *http.Transport
	orig := http.DefaultTransport
	http.DefaultTransport = errRoundTripper{err: errors.New("custom")}
	trFallback := DefaultTransport()
	http.DefaultTransport = orig
	if trFallback == nil || trFallback.MaxIdleConnsPerHost != 20 {
		t.Fatalf("expected tuned fallback transport, got %+v", trFallback)
	}

	// 3. NewInstrumented wires tracer, totalTimeout, and extra options
	tracer := noop.NewTracerProvider().Tracer("svc")
	var called bool
	client := NewInstrumented(tracer, 2*time.Second, WithTransport(roundTripperFunc(func(req *http.Request) (*http.Response, error) {
		called = true
		if _, hasDeadline := req.Context().Deadline(); !hasDeadline {
			t.Error("expected deadline from totalTimeout")
		}
		return &http.Response{StatusCode: http.StatusOK, Body: http.NoBody}, nil
	})))

	req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, "https://example.com", nil)
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	_ = resp.Body.Close()
	if !called {
		t.Fatal("expected custom transport to be called")
	}

	// 4. NewInstrumented with nil tracer and zero timeout still succeeds
	clientPlain := NewInstrumented(nil, 0)
	if clientPlain == nil || clientPlain.Transport == nil {
		t.Fatal("expected non-nil instrumented client")
	}
}

type roundTripperFunc func(*http.Request) (*http.Response, error)

func (f roundTripperFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}
