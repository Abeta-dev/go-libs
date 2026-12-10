// SPDX-License-Identifier: MIT

package httpclient

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"math/rand"
	"net/http"
	"time"

	"github.com/abeta-dev/go-libs/circuitbreaker"
	"github.com/abeta-dev/go-libs/retry"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"
)

// DefaultMaxRetryBodySize defines the maximum request body size (10MB) buffered into memory for retry rewind.
const DefaultMaxRetryBodySize = 10 * 1024 * 1024 // 10MB

type multiReadCloser struct {
	io.Reader
	io.Closer
}

type cancelOnCloseReadCloser struct {
	io.ReadCloser
	cancel context.CancelFunc
}

func (c *cancelOnCloseReadCloser) Close() error {
	err := c.ReadCloser.Close()
	c.cancel()
	return err
}

func attachCancelToResponse(resp *http.Response, cancel context.CancelFunc) {
	if cancel == nil {
		return
	}
	if resp == nil || resp.Body == nil {
		cancel()
		return
	}
	resp.Body = &cancelOnCloseReadCloser{
		ReadCloser: resp.Body,
		cancel:     cancel,
	}
}

type resilientTransport struct {
	opts options
}

func (rt *resilientTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if err := prepareRequestBody(req); err != nil {
		return nil, err
	}

	// Layer 1 (Outermost): Rate Limiting
	// Drop excess requests immediately before spending circuit breaker or retry budget.
	if err := rt.checkRateLimit(req); err != nil {
		return nil, err
	}

	ctx := req.Context()
	var totalCancel context.CancelFunc
	if rt.opts.totalTimeout > 0 {
		ctx, totalCancel = context.WithTimeout(ctx, rt.opts.totalTimeout)
	}

	//nolint:bodyclose // response body ownership transfers to caller (wrapped with totalCancel)
	resp, err := rt.dispatch(ctx, req)
	if err != nil {
		attachCancelToResponse(nil, totalCancel)
		return nil, err
	}
	attachCancelToResponse(resp, totalCancel)
	return resp, nil
}

func (rt *resilientTransport) dispatch(ctx context.Context, req *http.Request) (*http.Response, error) {
	// Layer 2: Circuit Breaker
	// Fail fast immediately if downstream is known dead, avoiding unnecessary network attempts.
	if rt.opts.circuitBreaker != nil {
		return rt.roundTripCircuitBreaker(ctx, req)
	}
	return rt.executeRetries(ctx, req)
}

func prepareRequestBody(req *http.Request) error {
	if req.Body == nil || req.Body == http.NoBody || req.GetBody != nil {
		return nil
	}
	lr := io.LimitReader(req.Body, int64(DefaultMaxRetryBodySize)+1)
	bodyBytes, err := io.ReadAll(lr)
	if err != nil {
		return err
	}
	if len(bodyBytes) > DefaultMaxRetryBodySize {
		// Exceeds limit: do NOT buffer for replay into memory; restore original body stream
		// and execute as a single attempt without rewind.
		req.Body = &multiReadCloser{
			Reader: io.MultiReader(bytes.NewReader(bodyBytes), req.Body),
			Closer: req.Body,
		}
		return nil
	}
	_ = req.Body.Close()
	req.Body = io.NopCloser(bytes.NewReader(bodyBytes))
	req.GetBody = func() (io.ReadCloser, error) {
		return io.NopCloser(bytes.NewReader(bodyBytes)), nil
	}
	return nil
}

func (rt *resilientTransport) checkRateLimit(req *http.Request) error {
	if rt.opts.rateLimiterFunc != nil {
		if !rt.opts.rateLimiterFunc(req) {
			return ErrRateLimited
		}
	} else if rt.opts.rateLimiter != nil {
		key := req.URL.Host
		if rt.opts.rateLimiterKeyFunc != nil {
			key = rt.opts.rateLimiterKeyFunc(req)
		}
		if !rt.opts.rateLimiter.Allow(key) {
			return ErrRateLimited
		}
	}
	return nil
}

func (rt *resilientTransport) roundTripCircuitBreaker(ctx context.Context, req *http.Request) (*http.Response, error) {
	var resp *http.Response
	var execErr error
	cbErr := rt.opts.circuitBreaker.Execute(ctx, func() error {
		//nolint:bodyclose // response body is passed to caller for deferred closure
		resp, execErr = rt.executeRetries(ctx, req)
		if execErr != nil {
			return execErr
		}
		if resp != nil && resp.StatusCode >= 500 {
			return fmt.Errorf("httpclient: downstream returned HTTP %d", resp.StatusCode)
		}
		return nil
	})
	if cbErr != nil {
		if errors.Is(cbErr, circuitbreaker.ErrCircuitOpen) {
			return nil, cbErr
		}
		if resp != nil {
			return resp, nil
		}
		return nil, cbErr
	}
	return resp, nil
}

func (rt *resilientTransport) executeRetries(ctx context.Context, req *http.Request) (*http.Response, error) {
	attempts := rt.opts.retryCfg.Attempts
	if attempts <= 0 {
		attempts = 1
	}
	if req.Body != nil && req.Body != http.NoBody && req.GetBody == nil {
		attempts = 1
	}

	var lastResp *http.Response
	var lastErr error

	for attempt := 0; attempt < attempts; attempt++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}

		resp, retryable, err := rt.performAttempt(ctx, req, attempt)
		if !retryable {
			return resp, nil
		}

		lastResp = resp
		lastErr = err

		if rt.opts.retryCfg.ShouldRetry != nil && !rt.opts.retryCfg.ShouldRetry(lastErr) {
			break
		}

		if attempt == attempts-1 {
			break
		}

		if lastResp != nil && lastResp.Body != nil {
			_ = lastResp.Body.Close()
			lastResp = nil
		}

		if err := rt.backoffWait(ctx, attempt); err != nil {
			return nil, err
		}
	}

	if lastResp != nil {
		return lastResp, nil
	}
	return nil, lastErr
}

func (rt *resilientTransport) performAttempt(ctx context.Context, req *http.Request, attempt int) (*http.Response, bool, error) {
	attemptCtx := ctx
	var cancel context.CancelFunc
	if rt.opts.perAttemptTimeout > 0 {
		attemptCtx, cancel = context.WithTimeout(ctx, rt.opts.perAttemptTimeout)
	}

	var span trace.Span
	if rt.opts.tracer != nil {
		var spanCtx context.Context
		spanCtx, span = rt.opts.tracer.Start(attemptCtx, "HTTP "+req.Method)
		attemptCtx = spanCtx
		defer span.End()
	}

	attemptReq := req.Clone(attemptCtx)
	if attempt > 0 && req.GetBody != nil {
		body, err := req.GetBody()
		if err == nil {
			attemptReq.Body = body
		}
	}

	if rt.opts.tracer != nil {
		propagation.TraceContext{}.Inject(attemptCtx, propagation.HeaderCarrier(attemptReq.Header))
	}

	startTime := rt.opts.clock.Now()
	rt.opts.metrics.Requests.Inc()

	resp, err := rt.opts.transport.RoundTrip(attemptReq)
	rt.opts.metrics.Duration.Observe(rt.opts.clock.Since(startTime).Seconds())

	if span != nil && err != nil {
		span.RecordError(err)
	}

	switch {
	case err != nil:
		attachCancelToResponse(nil, cancel)
		rt.opts.metrics.Failures.Inc()
		if attemptCtx.Err() != nil && ctx.Err() == nil {
			return nil, true, ErrAttemptTimeout
		}
		return nil, true, err
	case resp.StatusCode >= 500:
		attachCancelToResponse(resp, cancel)
		rt.opts.metrics.Failures.Inc()
		return resp, true, fmt.Errorf("httpclient: server error HTTP %d", resp.StatusCode)
	default:
		attachCancelToResponse(resp, cancel)
		return resp, false, nil
	}
}

func (rt *resilientTransport) backoffWait(ctx context.Context, attempt int) error {
	wait := computeRetryWait(rt.opts.retryCfg, attempt)
	if wait <= 0 {
		return nil
	}
	timer := rt.opts.clock.NewTimer(wait)
	select {
	case <-ctx.Done():
		timer.Stop()
		return ctx.Err()
	case <-timer.C():
		return nil
	}
}

func computeRetryWait(cfg retry.Config, attempt int) time.Duration {
	if cfg.InitialWait <= 0 {
		return 0
	}
	expAttempt := attempt
	if expAttempt > 30 {
		expAttempt = 30
	}

	var wait time.Duration
	switch cfg.Strategy {
	case retry.Linear:
		wait = cfg.InitialWait * time.Duration(attempt+1)
	case retry.Exponential:
		mult := math.Pow(2, float64(expAttempt))
		wait = time.Duration(float64(cfg.InitialWait) * mult)
	case retry.ExponentialJitter:
		mult := math.Pow(2, float64(expAttempt))
		maxWait := float64(cfg.InitialWait) * mult
		//nolint:gosec // G404: pseudo-random jitter is appropriate for network retry backoff
		wait = time.Duration(rand.Float64() * maxWait)
	case retry.Constant:
		wait = cfg.InitialWait
	default:
		wait = cfg.InitialWait
	}

	if cfg.MaxWait > 0 && wait > cfg.MaxWait {
		wait = cfg.MaxWait
	}
	return wait
}
