// SPDX-License-Identifier: MIT

package otlp

import (
	"context"
	"encoding/base64"
	"errors"
	"log/slog"
	"math"
	"net/http"
	"net/http/httptest"
	"net/url"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type typedNilStringer struct{ val string }

func (s *typedNilStringer) String() string { return s.val }

type typedNilError struct{ msg string }

func (e *typedNilError) Error() string { return e.msg }

type panickingLogValuer struct{}

func (panickingLogValuer) LogValue() slog.Value { panic("log valuer boom") }

func TestLogExporterShutdownUnblocksStalledFlush(t *testing.T) {
	beforeG := runtime.NumGoroutine()
	entered := make(chan struct{})
	var enteredOnce sync.Once
	rt := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		enteredOnce.Do(func() { close(entered) })
		<-req.Context().Done()
		return nil, req.Context().Err()
	})
	exp, err := NewLogExporter(
		logEnv(nil),
		WithLogEndpoint("http://127.0.0.1:4318"),
		WithLogHTTPClient(&http.Client{Transport: rt}), // Timeout: 0 simulates unbounded client
		WithLogBatchSize(10),
		WithLogFlushInterval(30*time.Second),
		WithLogMaxRetries(0),
	)
	if err != nil {
		t.Fatalf("NewLogExporter: %v", err)
	}
	exp.Emit(LogRecord{Body: "stalled-flush"})

	flushErrCh := make(chan error, 1)
	go func() {
		flushErrCh <- exp.Flush(context.Background())
	}()
	<-entered

	shutCtx, cancel := context.WithTimeout(context.Background(), 40*time.Millisecond)
	defer cancel()
	start := time.Now()
	shutErr := exp.Shutdown(shutCtx)
	elapsed := time.Since(start)
	if !errors.Is(shutErr, context.DeadlineExceeded) {
		t.Fatalf("expected DeadlineExceeded from Shutdown, got %v", shutErr)
	}
	if elapsed > 2*time.Second {
		t.Fatalf("Shutdown hung for %v waiting on stalled Flush", elapsed)
	}
	select {
	case ferr := <-flushErrCh:
		if !errors.Is(ferr, context.Canceled) {
			t.Fatalf("expected stalled Flush to abort with context.Canceled, got %v", ferr)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("stalled Flush did not unblock after Shutdown timeout")
	}
	for range 40 {
		if runtime.NumGoroutine() <= beforeG+2 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("goroutine leak after stalled Flush + Shutdown: before=%d after=%d", beforeG, runtime.NumGoroutine())
}

func TestLogExporterShutdownPrioritizedOverBackgroundFlush(t *testing.T) {
	// 1. Direct coverage of prioritized shutdown select & stopOnClose drain yield.
	var calls atomic.Int32
	srv, _ := newLogCollector(t, func(w http.ResponseWriter, _ *http.Request) bool {
		calls.Add(1)
		w.WriteHeader(http.StatusOK)
		return true
	})
	exp, err := NewLogExporter(
		logEnv(nil),
		WithLogEndpoint(srv.URL),
		WithLogBatchSize(1),
		WithLogFlushInterval(30*time.Second),
	)
	if err != nil {
		t.Fatalf("NewLogExporter: %v", err)
	}
	if err := exp.Shutdown(context.Background()); err != nil {
		t.Fatalf("Shutdown: %v", err)
	}
	// Calling flushBackground and drain(..., stopOnClose=true) after closed must exit immediately.
	exp.flushBackground(5)
	if err := exp.drain(context.Background(), 5, true); err != nil {
		t.Fatalf("drain(stopOnClose=true) on closed exporter: %v", err)
	}

	// 2. Prioritized shutdown select when notifyCh is also ready before run() enters loop.
	e := &LogExporter{
		enabled:       true,
		flushInterval: time.Hour,
		tickerFn:      defaultLogTicker,
		notifyCh:      make(chan struct{}, 1),
		flushCh:       make(chan logFlushRequest),
		shutdownCh:    make(chan logFlushRequest, 1),
		doneCh:        make(chan struct{}),
	}
	e.notifyCh <- struct{}{}
	req := logFlushRequest{ctx: context.Background(), done: make(chan error, 1)}
	e.shutdownCh <- req
	go e.run()
	if err := <-req.done; err != nil {
		t.Fatalf("prioritized shutdown err: %v", err)
	}
	<-e.doneCh
}

func TestLogExporterRetryBackoffRetryAfterAndFailFast(t *testing.T) {
	// 1. 429 with Retry-After: 0, then 503, then 200 -> succeeds across retries.
	var attempts atomic.Int32
	srv, col := newLogCollector(t, func(w http.ResponseWriter, _ *http.Request) bool {
		n := attempts.Add(1)
		switch n {
		case 1:
			w.Header().Set("Retry-After", "0")
			w.WriteHeader(http.StatusTooManyRequests)
			return true
		case 2:
			w.WriteHeader(http.StatusServiceUnavailable)
			return true
		default:
			return false // delegate to normal collector 200 OK
		}
	})
	exp, err := NewLogExporter(
		logEnv(nil),
		WithLogEndpoint(srv.URL),
		WithLogBatchSize(10),
		WithLogFlushInterval(30*time.Second),
		WithLogMaxRetries(-1), // ignored
		WithLogMaxRetries(99), // clamped to maxLogRetriesCap
		WithLogMaxRetries(3),
	)
	if err != nil {
		t.Fatalf("NewLogExporter: %v", err)
	}
	exp.retryBaseDelay = time.Millisecond
	exp.retryMaxDelay = 5 * time.Millisecond
	exp.Emit(LogRecord{Body: "retry-success"})
	if err := exp.Flush(context.Background()); err != nil {
		t.Fatalf("expected retry success, got %v", err)
	}
	if attempts.Load() != 3 || col.totalRecords() != 1 {
		t.Fatalf("attempts=%d records=%d, want 3 and 1", attempts.Load(), col.totalRecords())
	}
	_ = exp.Shutdown(context.Background())

	// 2. Non-429 4xx (400, 401, 403, 413) fails fast on 1st attempt with zero retries.
	for _, code := range []int{http.StatusBadRequest, http.StatusUnauthorized, http.StatusForbidden, http.StatusRequestEntityTooLarge} {
		var count atomic.Int32
		srv4xx, _ := newLogCollector(t, func(w http.ResponseWriter, _ *http.Request) bool {
			count.Add(1)
			w.WriteHeader(code)
			return true
		})
		e4, err := NewLogExporter(
			logEnv(nil),
			WithLogEndpoint(srv4xx.URL),
			WithLogBatchSize(10),
			WithLogFlushInterval(30*time.Second),
			WithLogMaxRetries(3),
		)
		if err != nil {
			t.Fatalf("NewLogExporter %d: %v", code, err)
		}
		e4.Emit(LogRecord{Body: "fail-fast"})
		if err := e4.Flush(context.Background()); err == nil || !strings.Contains(err.Error(), strconv.Itoa(code)) {
			t.Fatalf("expected HTTP %d error, got %v", code, err)
		}
		if count.Load() != 1 {
			t.Fatalf("HTTP %d must fail fast with 1 attempt, got %d", code, count.Load())
		}
		_ = e4.Shutdown(context.Background())
	}

	// 3. Transient network error retries and succeeds on 2nd attempt.
	var netAttempts atomic.Int32
	expNet, err := NewLogExporter(
		logEnv(nil),
		WithLogEndpoint("http://127.0.0.1:4318"),
		WithLogHTTPClient(&http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
			if netAttempts.Add(1) == 1 {
				return nil, errors.New("temporary reset")
			}
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       http.NoBody,
				Header:     make(http.Header),
			}, nil
		})}),
		WithLogMaxRetries(2),
	)
	if err != nil {
		t.Fatalf("NewLogExporter net retry: %v", err)
	}
	expNet.retryBaseDelay = time.Millisecond
	expNet.retryMaxDelay = 2 * time.Millisecond
	expNet.Emit(LogRecord{Body: "net-retry"})
	if err := expNet.Flush(context.Background()); err != nil {
		t.Fatalf("expected transient net error to succeed on retry, got %v", err)
	}
	if netAttempts.Load() != 2 {
		t.Fatalf("expected 2 net attempts, got %d", netAttempts.Load())
	}
	_ = expNet.Shutdown(context.Background())

	// 4. Context canceled during retry backoff aborts immediately.
	srv503, _ := newLogCollector(t, func(w http.ResponseWriter, _ *http.Request) bool {
		w.Header().Set("Retry-After", "60")
		w.WriteHeader(http.StatusServiceUnavailable)
		return true
	})
	expCancel, err := NewLogExporter(
		logEnv(nil),
		WithLogEndpoint(srv503.URL),
		WithLogBatchSize(10),
		WithLogFlushInterval(30*time.Second),
		WithLogMaxRetries(3),
	)
	if err != nil {
		t.Fatalf("NewLogExporter cancel backoff: %v", err)
	}
	expCancel.Emit(LogRecord{Body: "cancel-sleep"})
	ctx, cancel := context.WithTimeout(context.Background(), 35*time.Millisecond)
	defer cancel()
	if err := expCancel.Flush(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected DeadlineExceeded during Retry-After wait, got %v", err)
	}
	_ = expCancel.Shutdown(context.Background())

	// 5. Direct unit tests for Retry-After parsing, cap, overflow, jitter, sleep, and postWithRetry ctx cancel.
	now := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
	if _, ok := parseLogRetryAfter("", now); ok {
		t.Fatal("empty Retry-After must return false")
	}
	if _, ok := parseLogRetryAfter("garbage", now); ok {
		t.Fatal("invalid Retry-After must return false")
	}
	if d, ok := parseLogRetryAfter("-5", now); !ok || d != 0 {
		t.Fatalf("negative Retry-After = (%v, %v), want (0, true)", d, ok)
	}
	if d, ok := parseLogRetryAfter("999999999999999", now); !ok || d <= 0 {
		t.Fatalf("overflow Retry-After = (%v, %v)", d, ok)
	}
	if d, ok := parseLogRetryAfter(now.Add(15*time.Second).Format(http.TimeFormat), now); !ok || d != 15*time.Second {
		t.Fatalf("future HTTP-date Retry-After = (%v, %v), want 15s", d, ok)
	}
	if d, ok := parseLogRetryAfter(now.Add(-15*time.Second).Format(http.TimeFormat), now); !ok || d != 0 {
		t.Fatalf("past HTTP-date Retry-After = (%v, %v), want 0", d, ok)
	}
	if got := safeShiftDuration(time.Hour, 30); got != time.Duration(math.MaxInt64) {
		t.Fatalf("overflow safeShiftDuration = %v, want MaxInt64", got)
	}
	if got := equalJitterDuration(1); got != 1 {
		t.Fatalf("equalJitterDuration(1) = %v, want 1", got)
	}
	for range 20 {
		got := equalJitterDuration(100 * time.Millisecond)
		if got < 50*time.Millisecond || got > 100*time.Millisecond {
			t.Fatalf("equalJitterDuration out of [50ms,100ms]: %v", got)
		}
	}
	if err := sleepWithContext(context.Background(), 0); err != nil {
		t.Fatalf("sleepWithContext(0): %v", err)
	}
	if err := sleepWithContext(context.Background(), time.Millisecond); err != nil {
		t.Fatalf("sleepWithContext(1ms): %v", err)
	}
	eCap := &LogExporter{
		maxRetryAfter:  5 * time.Second,
		retryBaseDelay: 50 * time.Millisecond,
		retryMaxDelay:  5 * time.Second,
		nowFn:          func() time.Time { return now },
		jitterFn:       equalJitterDuration,
	}
	if got := eCap.computeRetryWait(0, "9999"); got != 5*time.Second {
		t.Fatalf("Retry-After must cap at 5s, got %v", got)
	}
	canceledCtx, cancelFn := context.WithCancel(context.Background())
	cancelFn()
	if err := eCap.postWithRetry(canceledCtx, []byte("{}")); !errors.Is(err, context.Canceled) {
		t.Fatalf("postWithRetry on canceled ctx = %v, want context.Canceled", err)
	}
}

func TestLogExporterRedirectDisabledQueryRedactionAndDefaultTransportSafety(t *testing.T) {
	// 1. Default exporter-owned client refuses 307 redirect (no downgrade / header replay).
	var redirected atomic.Bool
	targetSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		redirected.Store(true)
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(targetSrv.Close)

	redirSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, targetSrv.URL+"/steal", http.StatusTemporaryRedirect)
	}))
	t.Cleanup(redirSrv.Close)

	// Temporarily replace http.DefaultTransport with a non-*http.Transport RoundTripper to prove zero panic.
	origDT := http.DefaultTransport
	http.DefaultTransport = roundTripFunc(func(*http.Request) (*http.Response, error) {
		return nil, errors.New("should not be used")
	})
	t.Cleanup(func() { http.DefaultTransport = origDT })

	exp, err := NewLogExporter(
		logEnv(nil),
		WithLogEndpoint(redirSrv.URL),
		WithLogHeaders(map[string]string{
			"X-API-Key":        "secret-api-key",
			"Content-Encoding": "br",
			"Content-Type":     "text/plain",
			"Content-Length":   "99999",
		}),
		WithLogMaxRetries(0),
	)
	if err != nil {
		t.Fatalf("NewLogExporter with custom DefaultTransport: %v", err)
	}
	exp.Emit(LogRecord{Body: "no-redirect"})
	if err := exp.Flush(context.Background()); err == nil || !strings.Contains(err.Error(), "HTTP 307") {
		t.Fatalf("expected HTTP 307 fail-fast on redirect, got %v", err)
	}
	if redirected.Load() {
		t.Fatal("exporter must NOT follow HTTP redirects")
	}
	_ = exp.Shutdown(context.Background())

	// 2. Reserved headers (Content-Type, Content-Encoding, Content-Length) in WithLogHeaders cannot corrupt framing.
	srvOK, colOK := newLogCollector(t, nil)
	expHdr, err := NewLogExporter(
		logEnv(nil),
		WithLogEndpoint(srvOK.URL),
		WithLogHeaders(map[string]string{
			"X-Custom":         "kept",
			"Content-Encoding": "br",
			"Content-Type":     "text/plain",
			"Content-Length":   "99999",
		}),
	)
	if err != nil {
		t.Fatalf("NewLogExporter reserved hdrs: %v", err)
	}
	expHdr.Emit(LogRecord{Body: "reserved-headers-stripped"})
	if err := expHdr.Shutdown(context.Background()); err != nil {
		t.Fatalf("Shutdown reserved hdrs: %v", err)
	}
	batches := colOK.allBatches()
	if len(batches) != 1 || batches[0].headers.Get("Content-Encoding") != "" || batches[0].headers.Get("Content-Type") != "application/json" || batches[0].headers.Get("X-Custom") != "kept" {
		t.Fatalf("unexpected headers: %+v", batches)
	}

	// 3. *url.Error query string secrets are redacted in transport errors while preserving errors.Is.
	sentinel := errors.New("dial refused")
	expRed, err := NewLogExporter(
		logEnv(nil),
		WithLogEndpoint("http://127.0.0.1:4318/v1/logs?api_key=SUPER_SECRET_QUERY_TOKEN"),
		WithLogHTTPClient(&http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
			return nil, sentinel
		})}),
		WithLogMaxRetries(0),
	)
	if err != nil {
		t.Fatalf("NewLogExporter query redaction: %v", err)
	}
	expRed.Emit(LogRecord{Body: "secret-url-test"})
	ferr := expRed.Flush(context.Background())
	if !errors.Is(ferr, sentinel) {
		t.Fatalf("expected sentinel preserved via errors.Is, got %v", ferr)
	}
	if strings.Contains(ferr.Error(), "SUPER_SECRET_QUERY_TOKEN") {
		t.Fatalf("error leaked URL query secret: %q", ferr.Error())
	}
	_ = expRed.Shutdown(context.Background())

	// Direct coverage of sanitizeHTTPError & redactURLForError edge cases.
	if !errors.Is(sanitizeHTTPError(sentinel), sentinel) {
		t.Fatal("non-url.Error must pass through unchanged")
	}
	if got := redactURLForError("://bad-url"); got != "<redacted-url>" {
		t.Fatalf("redactURLForError invalid = %q, want <redacted-url>", got)
	}
	ue := sanitizeHTTPError(&url.Error{Op: "Post", URL: "https://u:pw@host/p?k=secret#frag", Err: sentinel})
	if strings.Contains(ue.Error(), "secret") || strings.Contains(ue.Error(), "pw") || strings.Contains(ue.Error(), "frag") {
		t.Fatalf("sanitizeHTTPError leaked sensitive URL component: %q", ue.Error())
	}
}

func TestLogExporterMaxPayloadBytesSplittingAndOversizedDrop(t *testing.T) {
	var maxSeenBytes atomic.Int64
	srv, col := newLogCollector(t, func(_ http.ResponseWriter, r *http.Request) bool {
		if r.ContentLength > maxSeenBytes.Load() {
			maxSeenBytes.Store(r.ContentLength)
		}
		return false
	})
	exp, err := NewLogExporter(
		logEnv(nil),
		WithLogEndpoint(srv.URL),
		WithLogBatchSize(10),
		WithLogFlushInterval(30*time.Second),
		WithLogMaxPayloadBytes(0),   // ignored
		WithLogMaxPayloadBytes(700), // forces batch split
	)
	if err != nil {
		t.Fatalf("NewLogExporter split: %v", err)
	}
	for range 6 {
		exp.Emit(LogRecord{Body: strings.Repeat("a", 120)})
	}
	if err := exp.Flush(context.Background()); err != nil {
		t.Fatalf("Flush split: %v", err)
	}
	if col.totalRecords() != 6 || len(col.allBatches()) < 2 {
		t.Fatalf("expected 6 records split across >=2 batches, got records=%d batches=%d", col.totalRecords(), len(col.allBatches()))
	}
	if maxSeenBytes.Load() > 700 {
		t.Fatalf("batch exceeded maxPayloadBytes=700: got %d", maxSeenBytes.Load())
	}

	// Single oversized record fails fast and increments Dropped() without calling collector.
	beforeBatches := len(col.allBatches())
	exp.Emit(LogRecord{Body: strings.Repeat("x", 900)})
	if err := exp.Flush(context.Background()); err == nil || !strings.Contains(err.Error(), "exceeds max payload limit") {
		t.Fatalf("expected oversized record error, got %v", err)
	}
	if exp.Dropped() != 1 || len(col.allBatches()) != beforeBatches {
		t.Fatalf("oversized record must increment Dropped()=1 without POST, dropped=%d batches=%d", exp.Dropped(), len(col.allBatches()))
	}

	// Context canceled after first half of a split batch aborts second half cleanly.
	ctx, cancel := context.WithCancel(context.Background())
	var splitCalls atomic.Int32
	expSplitCancel, err := NewLogExporter(
		logEnv(nil),
		WithLogEndpoint("http://127.0.0.1:4318"),
		WithLogHTTPClient(&http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
			splitCalls.Add(1)
			cancel()
			return &http.Response{StatusCode: http.StatusOK, Body: http.NoBody, Header: make(http.Header)}, nil
		})}),
		WithLogMaxPayloadBytes(700),
		WithLogMaxRetries(0),
	)
	if err != nil {
		t.Fatalf("NewLogExporter split cancel: %v", err)
	}
	expSplitCancel.Emit(LogRecord{Body: strings.Repeat("m", 150)})
	expSplitCancel.Emit(LogRecord{Body: strings.Repeat("n", 150)})
	if err := expSplitCancel.Flush(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled between split halves, got %v", err)
	}
	if splitCalls.Load() != 1 {
		t.Fatalf("expected only first split half to execute before cancel, got %d", splitCalls.Load())
	}
	_ = expSplitCancel.Shutdown(context.Background())
	_ = exp.Shutdown(context.Background())
}

func TestLogExporterRedactionBoundsAndPanicSafety(t *testing.T) {
	srv, col := newLogCollector(t, nil)
	exp, err := NewLogExporter(
		logEnv(nil),
		WithLogEndpoint(srv.URL),
		WithLogMaxAttributes(0),     // ignored
		WithLogMaxAttributes(25),    // cap attributes to test droppedAttributesCount
		WithLogMaxAttributeDepth(0), // ignored
		WithLogMaxAttributeDepth(3), // cap depth
		WithLogRedactedKeys("", "  ", "custom_email"),
		WithLogValueScrubber(nil),
		WithLogValueScrubber(func(s string) string {
			return strings.ReplaceAll(s, "OTP9999", "[OTP]")
		}),
		WithLogValueScrubber(func(string) string {
			panic("scrubber panic must recover")
		}),
	)
	if err != nil {
		t.Fatalf("NewLogExporter redaction: %v", err)
	}

	// Build cyclic map & cyclic slice to guarantee zero stack overflow.
	cyclicMap := map[string]any{"k": "v"}
	cyclicMap["self"] = cyclicMap
	cyclicSlice := make([]any, 1)
	cyclicSlice[0] = cyclicSlice

	bigArr := make([]int, defaultLogMaxArrayItems+10)
	for i := range bigArr {
		bigArr[i] = i
	}

	var nilStr *typedNilStringer
	var nilErr *typedNilError

	attrs := map[string]any{
		"a_password":       "hunter2",
		"b_authorization":  "Bearer eyJsecret",
		"c_access_token":   "tok_live_123",
		"d_client_secret":  "sec_123",
		"e_x-api-key":      "ak_123",
		"f_private_key":    "-----BEGIN KEY-----",
		"g_cookie":         "sid=abc",
		"h_user.ssn":       "123-45-6789",
		"i_payment.cvv":    "999",
		"j_credit_card":    "4111-1111",
		"k_payment.card":   "4111",
		"l_custom_email":   "user@example.com",
		"m_cardinality":    "keep-me",
		"n_discard":        "keep-me-too",
		"o_nested":         map[string]any{"password": "nested-secret", "safe": "code OTP9999"},
		"p_cyclic_map":     cyclicMap,
		"q_cyclic_slice":   cyclicSlice,
		"r_typed_nil_str":  nilStr,
		"s_typed_nil_err":  nilErr,
		"t_bytes":          []byte("raw-bytes"),
		"u_time":           time.Date(2026, 6, 15, 10, 0, 0, 0, time.UTC),
		"v_dur":            25 * time.Millisecond,
		"w_arr_i32":        []int32{1, 2},
		"x_arr_u":          []uint{3},
		"y_arr_u64":        []uint64{4},
		"z1_arr_f32":       []float32{1.5},
		"z2_big_arr":       bigArr,
		"z3_extra_dropped": "should-drop",
	}
	exp.Emit(LogRecord{
		Body:       "verify OTP9999 now",
		Attributes: attrs,
	})
	if err := exp.Shutdown(context.Background()); err != nil {
		t.Fatalf("Shutdown: %v", err)
	}

	recs := col.allBatches()[0].payload.ResourceLogs[0].ScopeLogs[0].LogRecords
	lr := recs[0]
	if lr.Body == nil || lr.Body.StringValue == nil || *lr.Body.StringValue != "verify [OTP] now" {
		t.Fatalf("body scrubber did not run cleanly: %+v", lr.Body)
	}
	if lr.DroppedAttributesCount != 3 {
		t.Fatalf("DroppedAttributesCount = %d, want 3 (28 - 25)", lr.DroppedAttributesCount)
	}
	for _, k := range []string{
		"a_password", "b_authorization", "c_access_token", "d_client_secret",
		"e_x-api-key", "f_private_key", "g_cookie", "h_user.ssn", "i_payment.cvv",
		"j_credit_card", "k_payment.card", "l_custom_email",
	} {
		v, ok := findOTLPAttr(lr.Attributes, k)
		if !ok || v.StringValue == nil || *v.StringValue != defaultLogRedactedValue {
			t.Fatalf("sensitive key %q must be redacted, got %+v", k, v)
		}
	}
	for _, k := range []string{"m_cardinality", "n_discard"} {
		v, ok := findOTLPAttr(lr.Attributes, k)
		if !ok || v.StringValue == nil || *v.StringValue == defaultLogRedactedValue {
			t.Fatalf("non-sensitive key %q must NOT be falsely redacted: %+v", k, v)
		}
	}
	if nested, ok := findOTLPAttr(lr.Attributes, "o_nested"); !ok || nested.KvlistValue == nil {
		t.Fatalf("expected nested kvlist: %+v", nested)
	} else {
		pw, _ := findOTLPAttr(nested.KvlistValue.Values, "password")
		safe, _ := findOTLPAttr(nested.KvlistValue.Values, "safe")
		if pw.StringValue == nil || *pw.StringValue != defaultLogRedactedValue {
			t.Fatalf("nested password must be redacted: %+v", pw)
		}
		if safe.StringValue == nil || *safe.StringValue != "code [OTP]" {
			t.Fatalf("nested safe value must be scrubbed: %+v", safe)
		}
	}
	if v, ok := findOTLPAttr(lr.Attributes, "r_typed_nil_str"); !ok || v.StringValue == nil || *v.StringValue != "<nil>" {
		t.Fatalf("typed-nil Stringer = %+v, want <nil>", v)
	}
	if v, ok := findOTLPAttr(lr.Attributes, "s_typed_nil_err"); !ok || v.StringValue == nil || *v.StringValue != "<nil>" {
		t.Fatalf("typed-nil error = %+v, want <nil>", v)
	}
	if v, ok := findOTLPAttr(lr.Attributes, "t_bytes"); !ok || v.BytesValue == nil || *v.BytesValue != base64.StdEncoding.EncodeToString([]byte("raw-bytes")) {
		t.Fatalf("bytes attribute must encode as base64 bytesValue: %+v", v)
	}

	// Verify array truncation and default zero-value logEncodePolicy fallbacks directly.
	var zeroPol logEncodePolicy
	if zeroPol.effectiveMaxAttrs() != DefaultLogMaxAttributes || zeroPol.effectiveMaxDepth() != DefaultLogMaxAttributeDepth || zeroPol.effectiveMaxArrayItems() != defaultLogMaxArrayItems {
		t.Fatal("zero logEncodePolicy defaults mismatch")
	}
	if !zeroPol.isSensitiveKey("password") {
		t.Fatal("zero logEncodePolicy must still redact default sensitive keys")
	}
	arrVal := toOTLPAnyValue(bigArr, zeroPol, 0)
	if arrVal.ArrayValue == nil || len(arrVal.ArrayValue.Values) != defaultLogMaxArrayItems {
		t.Fatalf("array length = %d, want capped at %d", len(arrVal.ArrayValue.Values), defaultLogMaxArrayItems)
	}
	// Verify []float32, []uint, []uint64, []int32 array conversions.
	for _, sample := range []any{[]int32{1}, []uint{2}, []uint64{3}, []float32{1.5}} {
		if av := toOTLPAnyValue(sample, zeroPol, 0); av.ArrayValue == nil || len(av.ArrayValue.Values) != 1 {
			t.Fatalf("expected 1-element ArrayValue for %T, got %+v", sample, av)
		}
	}
}

func TestLogExporterOTLPSpecValidation(t *testing.T) {
	// TraceID / SpanID normalization and rejection of invalid/all-zero values.
	if got := normalizeHexID("0102030405060708090A0B0C0D0E0F10", 32); got != "0102030405060708090a0b0c0d0e0f10" {
		t.Fatalf("uppercase traceId normalization failed: %q", got)
	}
	for _, bad := range []string{"", "short", "00000000000000000000000000000000", "zzzz030405060708090a0b0c0d0e0f10"} {
		if got := normalizeHexID(bad, 32); got != "" {
			t.Fatalf("invalid traceId %q must be rejected, got %q", bad, got)
		}
	}
	if got := normalizeHexID("0000000000000000", 16); got != "" {
		t.Fatalf("all-zero spanId must be rejected, got %q", got)
	}

	// Severity clamping to OTLP [0, 24].
	if clampSeverityNumber(-1) != 0 || clampSeverityNumber(25) != 0 || clampSeverityNumber(17) != 17 {
		t.Fatal("SeverityNumber clamping failed")
	}

	// Overflow-safe formatUnixNano (pre-epoch, post-2262 valid uint64, post-2554 uint64 clamp).
	if got := formatUnixNano(time.Unix(-5, 0)); got != "0" {
		t.Fatalf("pre-epoch = %q, want 0", got)
	}
	post2262 := time.Date(2400, 1, 1, 0, 0, 0, 123, time.UTC)
	wantPost2262 := strconv.FormatUint(uint64(post2262.Unix())*uint64(time.Second)+123, 10)
	if got := formatUnixNano(post2262); got != wantPost2262 {
		t.Fatalf("post-2262 formatUnixNano = %q, want %q", got, wantPost2262)
	}
	post2554 := time.Date(3000, 1, 1, 0, 0, 0, 0, time.UTC)
	if got := formatUnixNano(post2554); got != strconv.FormatUint(math.MaxUint64, 10) {
		t.Fatalf("post-2554 clamp = %q, want MaxUint64", got)
	}
}

func TestSlogHandlerHardeningAndSpecCompliance(t *testing.T) {
	srv, col := newLogCollector(t, nil)
	exp, err := NewLogExporter(
		logEnv(nil),
		WithLogEndpoint(srv.URL),
		WithLogMaxAttributeDepth(2),
		WithLogBatchSize(100),
		WithLogFlushInterval(30*time.Second),
	)
	if err != nil {
		t.Fatalf("NewLogExporter: %v", err)
	}

	// 1. Struct-literal SlogHandler with nil minLevel must not panic and must default to LevelInfo.
	zeroLvlH := &SlogHandler{exp: exp}
	if zeroLvlH.Enabled(context.Background(), slog.LevelDebug) || !zeroLvlH.Enabled(context.Background(), slog.LevelInfo) {
		t.Fatal("SlogHandler with nil minLevel must default to LevelInfo")
	}

	// 2. Empty-key non-group attr inside WithGroup must be ignored (must NOT clobber group name).
	//    Deeply nested groups beyond maxDepth must stop safely.
	//    Panicking LogValuer must recover cleanly.
	//    Sensitive keys logged through slog must be automatically redacted.
	logger := slog.New(NewSlogHandler(exp, slog.LevelInfo)).WithGroup("http")
	logger.Info("request",
		slog.String("", "must-be-ignored"),
		slog.String("method", "GET"),
		slog.String("authorization", "Bearer secret-slog-tok"),
		slog.Any("panic_val", panickingLogValuer{}),
		slog.Group("lvl1",
			slog.Group("lvl2",
				slog.Group("lvl3_too_deep", slog.String("leaf", "dropped")),
				slog.String("kept", "yes"),
			),
		),
	)

	if err := exp.Shutdown(context.Background()); err != nil {
		t.Fatalf("Shutdown: %v", err)
	}
	recs := col.allBatches()[0].payload.ResourceLogs[0].ScopeLogs[0].LogRecords
	if len(recs) != 1 {
		t.Fatalf("expected 1 slog record, got %d", len(recs))
	}
	attrs := recs[0].Attributes
	if _, clobbered := findOTLPAttr(attrs, "http"); clobbered {
		t.Fatal("empty-key non-group attr inside WithGroup clobbered group key 'http'")
	}
	if v, ok := findOTLPAttr(attrs, "http.authorization"); !ok || v.StringValue == nil || *v.StringValue != defaultLogRedactedValue {
		t.Fatalf("slog authorization attr must be redacted, got %+v", v)
	}
	if v, ok := findOTLPAttr(attrs, "http.panic_val"); !ok || v.StringValue == nil || !strings.Contains(strings.ToLower(*v.StringValue), "panic") {
		t.Fatalf("panicking LogValuer = %q, want panic placeholder", func() string {
			if v.StringValue != nil {
				return *v.StringValue
			}
			return "<nil>"
		}())
	}
	if _, deep := findOTLPAttr(attrs, "http.lvl1.lvl2.lvl3_too_deep.leaf"); deep {
		t.Fatal("group nested past maxDepth must not be emitted")
	}
	if v, ok := findOTLPAttr(attrs, "http.lvl1.lvl2.kept"); !ok || v.StringValue == nil || *v.StringValue != "yes" {
		t.Fatalf("group within maxDepth must be preserved, got %+v", v)
	}
}
