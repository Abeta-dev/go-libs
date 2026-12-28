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
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/abeta-dev/go-libs/circuitbreaker"
	"github.com/abeta-dev/go-libs/retry"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"
)

// DefaultMaxRetryBodySize defines the maximum request body size (10MB) buffered into memory for retry rewind.
const (
	DefaultMaxRetryBodySize = 10 * 1024 * 1024 // 10MB
	defaultMaxRetryAfter    = 60 * time.Second
	maxRetryDrainBytes      = 64 << 10 // 64 KiB keep-alive drain cap before closing retryable response bodies
)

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

// onceCloser makes every Close of the caller's request body after the first a
// no-op, so the RoundTripper contract ("RoundTrip must always close the body,
// including on errors") can be met on every error path without closing twice.
type onceCloser struct {
	io.Reader
	closer io.Closer
	once   sync.Once
	err    error
}

func (c *onceCloser) Close() error {
	c.once.Do(func() { c.err = c.closer.Close() })
	return c.err
}

func (rt *resilientTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	workReq := *req
	var origBody *onceCloser
	if req.Body != nil && req.Body != http.NoBody {
		origBody = &onceCloser{Reader: req.Body, closer: req.Body}
		workReq.Body = origBody
	}

	resp, err := rt.roundTrip(&workReq)
	if err != nil && origBody != nil {
		_ = origBody.Close()
	}
	return resp, err
}

func (rt *resilientTransport) roundTrip(workReq *http.Request) (*http.Response, error) {
	// Layer 0 (Pre-flight): Batch Throttle Abort Guard
	// Abort immediately before spending rate limit tokens, buffering bodies, or dialing.
	if err := checkBatchThrottle(workReq.Context()); err != nil {
		return nil, err
	}

	// Layer 1 (Outermost): Rate Limiting
	// Drop excess requests immediately before buffering bodies or spending circuit breaker/retry budget.
	if err := rt.checkRateLimit(workReq); err != nil {
		return nil, err
	}

	if rt.canRetry(workReq) {
		if err := prepareRequestBody(workReq); err != nil {
			return nil, err
		}
	}

	ctx := workReq.Context()
	var totalCancel context.CancelFunc
	if rt.opts.totalTimeout > 0 {
		ctx, totalCancel = context.WithTimeout(ctx, rt.opts.totalTimeout)
	}

	//nolint:bodyclose // response body ownership transfers to caller (wrapped with totalCancel)
	resp, err := rt.dispatch(ctx, workReq)
	if err != nil {
		attachCancelToResponse(nil, totalCancel)
		return nil, err
	}
	attachCancelToResponse(resp, totalCancel)
	return resp, nil
}

func (rt *resilientTransport) canRetry(req *http.Request) bool {
	if rt.opts.retryCfg.Attempts <= 1 {
		return false
	}
	if rt.opts.idempotentRetryOnly && !isIdempotentRequest(req) {
		return false
	}
	return true
}

// isIdempotentRequest reports whether req may be replayed: an RFC 9110 idempotent
// method, or any request carrying an Idempotency-Key / X-Idempotency-Key header
// (the same rule net/http uses for its own transparent retries).
func isIdempotentRequest(req *http.Request) bool {
	if isIdempotentMethod(req.Method) {
		return true
	}
	return strings.TrimSpace(req.Header.Get("Idempotency-Key")) != "" ||
		strings.TrimSpace(req.Header.Get("X-Idempotency-Key")) != ""
}

func isIdempotentMethod(method string) bool {
	switch strings.ToUpper(strings.TrimSpace(method)) {
	case "", http.MethodGet, http.MethodHead, http.MethodOptions, http.MethodTrace, http.MethodPut, http.MethodDelete:
		return true
	default:
		return false
	}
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
	if err := checkBatchThrottle(ctx); err != nil {
		return nil, err
	}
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

func (rt *resilientTransport) effectiveAttempts(req *http.Request) int {
	attempts := rt.opts.retryCfg.Attempts
	if attempts <= 0 || (rt.opts.idempotentRetryOnly && !isIdempotentRequest(req)) {
		return 1
	}
	if req.Body != nil && req.Body != http.NoBody && req.GetBody == nil {
		return 1
	}
	return attempts
}

func (rt *resilientTransport) executeRetries(ctx context.Context, req *http.Request) (*http.Response, error) {
	attempts := rt.effectiveAttempts(req)

	var lastResp *http.Response
	var lastErr error

	for attempt := 0; attempt < attempts; attempt++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if err := checkBatchThrottle(ctx); err != nil {
			return nil, err
		}

		resp, retryable, duration, err := rt.performAttempt(ctx, req, attempt)
		willRetry := retryable && attempt < attempts-1 &&
			!BatchThrottleGuardFromContext(ctx).Tripped() &&
			(rt.opts.retryCfg.ShouldRetry == nil || rt.opts.retryCfg.ShouldRetry(err))

		if rt.opts.onAttempt != nil {
			rt.opts.onAttempt(AttemptInfo{
				Request:   req,
				Response:  resp,
				Err:       err,
				Attempt:   attempt + 1,
				Duration:  duration,
				WillRetry: willRetry,
			})
		}

		if !retryable {
			return resp, err
		}

		lastResp = resp
		lastErr = err

		if !willRetry {
			break
		}

		retryAfter := extractRetryAfter(lastResp)
		if lastResp != nil && lastResp.Body != nil {
			_, _ = io.CopyN(io.Discard, lastResp.Body, maxRetryDrainBytes)
			_ = lastResp.Body.Close()
			lastResp = nil
		}

		if waitErr := rt.backoffWait(ctx, attempt, retryAfter); waitErr != nil {
			return nil, waitErr
		}
	}

	if lastResp != nil {
		return lastResp, nil
	}
	return nil, lastErr
}

func extractRetryAfter(resp *http.Response) string {
	if resp == nil || (resp.StatusCode != http.StatusTooManyRequests && resp.StatusCode != http.StatusServiceUnavailable) {
		return ""
	}
	return resp.Header.Get("Retry-After")
}

func (rt *resilientTransport) performAttempt(ctx context.Context, req *http.Request, attempt int) (*http.Response, bool, time.Duration, error) {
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
		if err != nil {
			attachCancelToResponse(nil, cancel)
			return nil, false, 0, fmt.Errorf("httpclient: rewind request body: %w", err)
		}
		attemptReq.Body = body
	}

	if rt.opts.tracer != nil {
		propagation.TraceContext{}.Inject(attemptCtx, propagation.HeaderCarrier(attemptReq.Header))
	}

	startTime := rt.opts.clock.Now()
	rt.opts.metrics.Requests.Inc()

	resp, err := rt.opts.transport.RoundTrip(attemptReq)
	duration := rt.opts.clock.Since(startTime)
	rt.opts.metrics.Duration.Observe(duration.Seconds())

	if span != nil && err != nil {
		span.RecordError(err)
	}

	switch {
	case err != nil:
		attachCancelToResponse(nil, cancel)
		rt.opts.metrics.Failures.Inc()
		if attemptCtx.Err() != nil && ctx.Err() == nil {
			return nil, true, duration, ErrAttemptTimeout
		}
		return nil, true, duration, err
	case resp.StatusCode == http.StatusTooManyRequests:
		attachCancelToResponse(resp, cancel)
		rt.opts.metrics.Failures.Inc()
		if g := BatchThrottleGuardFromContext(ctx); g != nil {
			g.Trip("HTTP 429 Too Many Requests")
		}
		return resp, true, duration, fmt.Errorf("httpclient: rate limited HTTP %d", resp.StatusCode)
	case resp.StatusCode >= 500:
		attachCancelToResponse(resp, cancel)
		rt.opts.metrics.Failures.Inc()
		return resp, true, duration, fmt.Errorf("httpclient: server error HTTP %d", resp.StatusCode)
	default:
		attachCancelToResponse(resp, cancel)
		return resp, false, duration, nil
	}
}

func (rt *resilientTransport) backoffWait(ctx context.Context, attempt int, retryAfterHeader string) error {
	wait := computeRetryWait(rt.opts.retryCfg, attempt)
	if retryAfterHeader != "" {
		if ra, ok := parseRetryAfter(retryAfterHeader, rt.opts.clock.Now()); ok {
			wait = ra
			maxCap := rt.opts.retryCfg.MaxWait
			if maxCap <= 0 {
				maxCap = defaultMaxRetryAfter
			}
			if wait > maxCap {
				wait = maxCap
			}
		}
	}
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

func parseRetryAfter(raw string, now time.Time) (time.Duration, bool) {
	v := strings.TrimSpace(raw)
	if v == "" {
		return 0, false
	}
	if secs, err := strconv.ParseInt(v, 10, 64); err == nil {
		if secs <= 0 {
			return 0, true
		}
		const maxSecs = int64(math.MaxInt64 / time.Second)
		if secs > maxSecs {
			secs = maxSecs
		}
		return time.Duration(secs) * time.Second, true
	}
	if ts, err := http.ParseTime(v); err == nil {
		delta := ts.Sub(now)
		if delta <= 0 {
			return 0, true
		}
		return delta, true
	}
	return 0, false
}

func safeDurationMul(d time.Duration, factor float64) time.Duration {
	prod := float64(d) * factor
	if prod >= float64(math.MaxInt64) {
		return time.Duration(math.MaxInt64)
	}
	return time.Duration(prod)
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
		wait = safeDurationMul(cfg.InitialWait, float64(attempt+1))
	case retry.Exponential:
		wait = safeDurationMul(cfg.InitialWait, math.Pow(2, float64(expAttempt)))
	case retry.ExponentialJitter:
		maxWait := safeDurationMul(cfg.InitialWait, math.Pow(2, float64(expAttempt)))
		if cfg.MaxWait > 0 && maxWait > cfg.MaxWait {
			maxWait = cfg.MaxWait
		}
		//nolint:gosec // G404: pseudo-random jitter is appropriate for network retry backoff
		return time.Duration(rand.Float64() * float64(maxWait))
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
