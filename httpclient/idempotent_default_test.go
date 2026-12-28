// SPDX-License-Identifier: MIT

package httpclient_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/abeta-dev/go-libs/circuitbreaker"
	"github.com/abeta-dev/go-libs/httpclient"
	"github.com/abeta-dev/go-libs/retry"
)

func failing503(attempts *atomic.Int32) httpclient.Option {
	return httpclient.WithTransport(capturingRoundTripper{fn: func(r *http.Request) (*http.Response, error) {
		attempts.Add(1)
		if r.Body != nil {
			_, _ = io.Copy(io.Discard, r.Body)
			_ = r.Body.Close()
		}
		return &http.Response{StatusCode: http.StatusServiceUnavailable, Body: io.NopCloser(strings.NewReader(""))}, nil
	}})
}

func TestRoundTrip_DefaultRetriesOnlyIdempotentRequests(t *testing.T) {
	t.Parallel()
	cfg := retry.Config{Attempts: 3, Strategy: retry.Constant, InitialWait: 0}

	cases := []struct {
		name      string
		method    string
		header    string
		headerVal string
		opts      []httpclient.Option
		want      int32
	}{
		{name: "post_default_single_attempt", method: http.MethodPost, want: 1},
		{name: "patch_default_single_attempt", method: http.MethodPatch, want: 1},
		{name: "get_default_retried", method: http.MethodGet, want: 3},
		{name: "post_with_blank_idempotency_key_single_attempt", method: http.MethodPost, header: "Idempotency-Key", headerVal: "   ", want: 1},
		{name: "post_with_idempotency_key_retried", method: http.MethodPost, header: "Idempotency-Key", headerVal: "key-1", want: 3},
		{name: "post_with_x_idempotency_key_retried", method: http.MethodPost, header: "X-Idempotency-Key", headerVal: "key-1", want: 3},
		{name: "post_opt_out_retried", method: http.MethodPost, opts: []httpclient.Option{httpclient.WithIdempotentRetryOnly(false)}, want: 3},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var attempts atomic.Int32
			opts := append([]httpclient.Option{httpclient.WithRetry(cfg), failing503(&attempts)}, tc.opts...)
			rt := httpclient.NewRoundTripper(opts...)

			req, err := http.NewRequestWithContext(context.Background(), tc.method, "http://example.com/x", strings.NewReader("payload"))
			if err != nil {
				t.Fatal(err)
			}
			if tc.header != "" {
				req.Header.Set(tc.header, tc.headerVal)
			}
			resp, err := rt.RoundTrip(req)
			if err != nil {
				t.Fatal(err)
			}
			_ = resp.Body.Close()
			if got := attempts.Load(); got != tc.want {
				t.Fatalf("attempts = %d, want %d", got, tc.want)
			}
		})
	}
}

type countingBody struct {
	io.Reader
	closes atomic.Int32
}

func (b *countingBody) Close() error {
	b.closes.Add(1)
	return nil
}

type denyAll struct{}

func (denyAll) Allow(string) bool { return false }

func TestRoundTrip_ClosesRequestBodyOnEveryErrorPath(t *testing.T) {
	t.Parallel()

	openCB := circuitbreaker.NewConsecutiveBreaker(1, time.Hour)
	_ = openCB.Execute(context.Background(), func() error { return errors.New("boom") })

	canceled, cancel := context.WithCancel(context.Background())
	cancel()

	tripped := httpclient.NewBatchThrottleGuard()
	tripped.Trip("test")

	transportErr := httpclient.WithTransport(capturingRoundTripper{fn: func(r *http.Request) (*http.Response, error) {
		_ = r.Body.Close()
		return nil, errors.New("dial failed")
	}})

	cases := []struct {
		name string
		ctx  context.Context
		opts []httpclient.Option
	}{
		{name: "batch_throttled", ctx: httpclient.WithBatchThrottleGuard(context.Background(), tripped)},
		{name: "rate_limited", ctx: context.Background(), opts: []httpclient.Option{httpclient.WithRateLimiter(denyAll{})}},
		{name: "circuit_open", ctx: context.Background(), opts: []httpclient.Option{httpclient.WithCircuitBreaker(openCB)}},
		{name: "context_canceled", ctx: canceled},
		{name: "transport_error_with_retries", ctx: context.Background(), opts: []httpclient.Option{
			transportErr, httpclient.WithRetry(retry.Config{Attempts: 2, Strategy: retry.Constant}), httpclient.WithIdempotentRetryOnly(false),
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			body := &countingBody{Reader: strings.NewReader("payload")}
			rt := httpclient.NewRoundTripper(append([]httpclient.Option{transportErr}, tc.opts...)...)
			req, err := http.NewRequestWithContext(tc.ctx, http.MethodPost, "http://example.com/x", body)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := rt.RoundTrip(req); err == nil {
				t.Fatal("expected error")
			}
			if got := body.closes.Load(); got != 1 {
				t.Fatalf("request body closed %d times, want exactly 1", got)
			}
		})
	}
}
