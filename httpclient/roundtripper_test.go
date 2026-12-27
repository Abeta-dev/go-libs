// SPDX-License-Identifier: MIT

package httpclient_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/abeta-dev/go-libs/clock"
	"github.com/abeta-dev/go-libs/httpclient"
	"github.com/abeta-dev/go-libs/retry"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRoundTrip_DrainedBodyRewoundOnRetry(t *testing.T) {
	const expectedPayload = `{"action":"transfer","amount":1000}`
	var attemptCount int32
	var receivedBodies []string

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		currentAttempt := atomic.AddInt32(&attemptCount, 1)
		bodyBytes, err := io.ReadAll(r.Body)
		if err == nil {
			receivedBodies = append(receivedBodies, string(bodyBytes))
		}

		if currentAttempt == 1 {
			// First attempt fails with 500 to trigger retry
			w.WriteHeader(http.StatusInternalServerError)
			return
		}

		// Second attempt succeeds
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("success"))
	}))
	defer server.Close()

	rt := httpclient.NewRoundTripper(
		httpclient.WithRetry(retry.Config{
			Attempts:    2,
			Strategy:    retry.Constant,
			InitialWait: 5 * time.Millisecond,
		}),
		httpclient.WithIdempotentRetryOnly(false),
	)

	// Create request with body and explicitly ensure GetBody is nil (simulating streaming/non-rewindable body)
	req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, server.URL, io.NopCloser(strings.NewReader(expectedPayload)))
	require.NoError(t, err)
	req.GetBody = nil

	resp, err := rt.RoundTrip(req)
	require.NoError(t, err)
	defer resp.Body.Close()

	assert.Equal(t, http.StatusOK, resp.StatusCode)
	assert.Equal(t, int32(2), atomic.LoadInt32(&attemptCount))
	require.Len(t, receivedBodies, 2)
	assert.Equal(t, expectedPayload, receivedBodies[0], "attempt 1 must receive full body")
	assert.Equal(t, expectedPayload, receivedBodies[1], "attempt 2 must receive full rewound body")
}

type errorReader struct{}

func (errorReader) Read(p []byte) (n int, err error) {
	return 0, errors.New("read broken pipe")
}
func (errorReader) Close() error {
	return nil
}

func TestRoundTrip_BodyReadError(t *testing.T) {
	rt := httpclient.NewRoundTripper(
		httpclient.WithRetry(retry.Config{Attempts: 2}),
		httpclient.WithIdempotentRetryOnly(false),
	)
	req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, "http://localhost", errorReader{})
	require.NoError(t, err)
	req.GetBody = nil

	_, err = rt.RoundTrip(req)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "read broken pipe")
}

type readerFunc func([]byte) (int, error)

func (f readerFunc) Read(p []byte) (int, error) { return f(p) }

func TestRoundTrip_SkipsBodyBufferingWhenRetriesDisabled(t *testing.T) {
	var bodyReadInTransport bool

	rt := httpclient.NewRoundTripper(
		httpclient.WithTransport(capturingRoundTripper{fn: func(r *http.Request) (*http.Response, error) {
			assert.Nil(t, r.GetBody, "GetBody must remain nil when retries are disabled")
			data, err := io.ReadAll(r.Body)
			require.NoError(t, err)
			assert.Equal(t, "streamed", string(data))
			bodyReadInTransport = true
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader("ok"))}, nil
		}}),
	)

	var readerCalled bool
	rBody := io.NopCloser(readerFunc(func(p []byte) (int, error) {
		if !readerCalled {
			readerCalled = true
			copy(p, "streamed")
			return len("streamed"), io.EOF
		}
		return 0, io.EOF
	}))
	req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, "http://example.com/upload", rBody)
	require.NoError(t, err)
	req.GetBody = nil

	resp, err := rt.RoundTrip(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	assert.True(t, bodyReadInTransport)
}

func TestRoundTrip_BodyExceedingMaxRetrySizeNotRewound(t *testing.T) {
	// Generate payload exceeding DefaultMaxRetryBodySize (10MB + 1024 bytes)
	largePayloadSize := httpclient.DefaultMaxRetryBodySize + 1024
	largePayload := make([]byte, largePayloadSize)
	for i := range largePayload {
		largePayload[i] = 'A'
	}

	var attemptCount int32
	var receivedBytes int64

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&attemptCount, 1)
		n, err := io.Copy(io.Discard, r.Body)
		if err == nil {
			atomic.StoreInt64(&receivedBytes, n)
		}
		// Server returns 500
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer server.Close()

	rt := httpclient.NewRoundTripper(
		httpclient.WithRetry(retry.Config{
			Attempts:    3,
			Strategy:    retry.Constant,
			InitialWait: 5 * time.Millisecond,
		}),
	)

	// PUT is idempotent, so only the body size (not the method) limits the attempts here.
	req, err := http.NewRequestWithContext(context.Background(), http.MethodPut, server.URL, io.NopCloser(bytes.NewReader(largePayload)))
	require.NoError(t, err)
	req.GetBody = nil

	resp, err := rt.RoundTrip(req)
	require.NoError(t, err)
	require.NotNil(t, resp)
	defer resp.Body.Close()
	assert.Equal(t, http.StatusInternalServerError, resp.StatusCode)

	// Because body exceeded DefaultMaxRetryBodySize, only 1 attempt should have been made
	assert.Equal(t, int32(1), atomic.LoadInt32(&attemptCount))
	assert.Equal(t, int64(largePayloadSize), atomic.LoadInt64(&receivedBytes))
}

type capturingRoundTripper struct {
	fn func(*http.Request) (*http.Response, error)
}

func (c capturingRoundTripper) RoundTrip(r *http.Request) (*http.Response, error) {
	return c.fn(r)
}

func TestRoundTrip_TimeoutContextLivesUntilBodyClose(t *testing.T) {
	// Stream multi-chunk response with deliberate inter-chunk delays so reading
	// resp.Body happens strictly AFTER RoundTrip returns headers.
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		flusher := w.(http.Flusher)
		for _, chunk := range []string{"data: one\n\n", "data: two\n\n", "data: three\n\n"} {
			_, _ = w.Write([]byte(chunk))
			flusher.Flush()
			time.Sleep(15 * time.Millisecond)
		}
	}))
	defer server.Close()

	var capturedCtx context.Context
	rt := httpclient.NewRoundTripper(
		httpclient.WithTransport(capturingRoundTripper{fn: func(r *http.Request) (*http.Response, error) {
			capturedCtx = r.Context()
			return http.DefaultTransport.RoundTrip(r)
		}}),
		httpclient.WithTotalTimeout(2*time.Second),
		httpclient.WithPerAttemptTimeout(1*time.Second),
	)

	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, server.URL, nil)
	require.NoError(t, err)

	resp, err := rt.RoundTrip(req)
	require.NoError(t, err)
	require.NotNil(t, resp)

	// Context MUST still be alive after RoundTrip returns so streaming/chunked body reads succeed.
	assert.NoError(t, capturedCtx.Err(), "request context must not be canceled before resp.Body.Close()")

	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	assert.Equal(t, "data: one\n\ndata: two\n\ndata: three\n\n", string(body))

	require.NoError(t, resp.Body.Close())
	// Closing resp.Body MUST release the timeout context cleanly.
	assert.ErrorIs(t, capturedCtx.Err(), context.Canceled, "closing resp.Body must cancel timeout context")
}

func TestRoundTrip_TimeoutCancelWithNilResponseBody(t *testing.T) {
	var capturedCtx context.Context
	rt := httpclient.NewRoundTripper(
		httpclient.WithTransport(capturingRoundTripper{fn: func(r *http.Request) (*http.Response, error) {
			capturedCtx = r.Context()
			return &http.Response{StatusCode: http.StatusNoContent, Body: nil}, nil
		}}),
		httpclient.WithTotalTimeout(2*time.Second),
		httpclient.WithPerAttemptTimeout(1*time.Second),
	)

	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, "http://example.com/empty", nil)
	require.NoError(t, err)

	resp, err := rt.RoundTrip(req)
	require.NoError(t, err)
	require.NotNil(t, resp)
	assert.Nil(t, resp.Body)
	assert.ErrorIs(t, capturedCtx.Err(), context.Canceled, "nil resp.Body must cancel timeout contexts immediately")
}

func TestRoundTrip_IdempotentRetryOnly429RetryAfterAndOnAttempt(t *testing.T) {
	t.Run("idempotent_retry_only_skips_post_and_retries_get", func(t *testing.T) {
		var postAttempts atomic.Int32
		var getAttempts atomic.Int32

		rt := httpclient.NewRoundTripper(
			httpclient.WithRetry(retry.Config{Attempts: 3, Strategy: retry.Constant, InitialWait: 0}),
			httpclient.WithIdempotentRetryOnly(true),
			httpclient.WithTransport(capturingRoundTripper{fn: func(r *http.Request) (*http.Response, error) {
				if r.Method == http.MethodPost {
					postAttempts.Add(1)
					assert.Nil(t, r.GetBody, "non-idempotent POST body must not be buffered")
					return &http.Response{StatusCode: http.StatusServiceUnavailable, Body: io.NopCloser(strings.NewReader(""))}, nil
				}
				if getAttempts.Add(1) < 2 {
					return &http.Response{StatusCode: http.StatusServiceUnavailable, Body: io.NopCloser(strings.NewReader(""))}, nil
				}
				return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader("ok"))}, nil
			}}),
		)

		reqPost, err := http.NewRequestWithContext(context.Background(), http.MethodPost, "http://example.com/pay", io.NopCloser(strings.NewReader("body")))
		require.NoError(t, err)
		reqPost.GetBody = nil
		respPost, err := rt.RoundTrip(reqPost)
		require.NoError(t, err)
		_ = respPost.Body.Close()
		assert.Equal(t, http.StatusServiceUnavailable, respPost.StatusCode)
		assert.Equal(t, int32(1), postAttempts.Load())

		reqGet, err := http.NewRequestWithContext(context.Background(), http.MethodGet, "http://example.com/items", nil)
		require.NoError(t, err)
		respGet, err := rt.RoundTrip(reqGet)
		require.NoError(t, err)
		_ = respGet.Body.Close()
		assert.Equal(t, http.StatusOK, respGet.StatusCode)
		assert.Equal(t, int32(2), getAttempts.Load())
	})

	t.Run("429_retry_after_variants_and_on_attempt_observer", func(t *testing.T) {
		fc := clock.NewFake()
		now := fc.Now().UTC()
		futureHTTPDate := now.Add(2 * time.Second).Format(http.TimeFormat)
		pastHTTPDate := now.Add(-5 * time.Second).Format(http.TimeFormat)

		retryAfterHeaders := []string{
			"2",                   // delta-seconds
			"0",                   // zero seconds -> immediate retry
			"999999999999999999",  // huge seconds -> clamped by MaxWait
			"__FUTURE_DATE__",     // future HTTP-date computed dynamically relative to fc.Now()
			pastHTTPDate,          // past HTTP-date -> immediate retry
			"   ",                 // whitespace-only -> fallback to InitialWait
			"invalid-retry-after", // invalid -> fallback to InitialWait
			"",                    // missing -> fallback to InitialWait
		}
		_ = futureHTTPDate

		var idx atomic.Int32
		var observed []httpclient.AttemptInfo
		rt := httpclient.NewRoundTripper(
			httpclient.WithClock(fc),
			httpclient.WithRetry(retry.Config{
				Attempts:    len(retryAfterHeaders) + 1,
				Strategy:    retry.Constant,
				InitialWait: 10 * time.Millisecond,
				MaxWait:     5 * time.Second,
			}),
			httpclient.WithOnAttempt(func(info httpclient.AttemptInfo) {
				observed = append(observed, info)
			}),
			httpclient.WithTransport(capturingRoundTripper{fn: func(r *http.Request) (*http.Response, error) {
				i := int(idx.Add(1)) - 1
				if i < len(retryAfterHeaders) {
					hdr := make(http.Header)
					val := retryAfterHeaders[i]
					if val == "__FUTURE_DATE__" {
						val = fc.Now().UTC().Add(3 * time.Second).Format(http.TimeFormat)
					}
					if val != "" {
						hdr.Set("Retry-After", val)
					}
					return &http.Response{
						StatusCode: http.StatusTooManyRequests,
						Header:     hdr,
						Body:       io.NopCloser(strings.NewReader("throttled")),
					}, nil
				}
				return &http.Response{
					StatusCode: http.StatusOK,
					Body:       io.NopCloser(strings.NewReader("done")),
				}, nil
			}}),
		)

		done := make(chan struct{})
		go func() {
			for {
				select {
				case <-done:
					return
				default:
					fc.Add(5 * time.Second)
					time.Sleep(1 * time.Millisecond)
				}
			}
		}()

		req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, "http://example.com/rate", nil)
		require.NoError(t, err)
		resp, err := rt.RoundTrip(req)
		close(done)
		require.NoError(t, err)
		defer resp.Body.Close()

		assert.Equal(t, http.StatusOK, resp.StatusCode)
		require.Len(t, observed, len(retryAfterHeaders)+1)
		assert.Equal(t, 1, observed[0].Attempt)
		assert.True(t, observed[0].WillRetry)
		assert.Equal(t, http.StatusTooManyRequests, observed[0].Response.StatusCode)
		last := observed[len(observed)-1]
		assert.Equal(t, len(retryAfterHeaders)+1, last.Attempt)
		assert.False(t, last.WillRetry)
		assert.NoError(t, last.Err)
	})

	t.Run("rate_limit_rejects_before_buffering_and_never_mutates_caller_request", func(t *testing.T) {
		var bodyRead bool
		rt := httpclient.NewRoundTripper(
			httpclient.WithRetry(retry.Config{Attempts: 3}),
			httpclient.WithRateLimiterFunc(func(_ *http.Request) bool { return false }),
		)
		req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, "http://example.com/rl", io.NopCloser(readerFunc(func(_ []byte) (int, error) {
			bodyRead = true
			return 0, io.EOF
		})))
		require.NoError(t, err)
		req.GetBody = nil

		_, err = rt.RoundTrip(req)
		assert.ErrorIs(t, err, httpclient.ErrRateLimited)
		assert.False(t, bodyRead, "rate-limited request must not read or buffer req.Body")
		assert.Nil(t, req.GetBody, "RoundTrip must not mutate caller req.GetBody")
	})

	t.Run("getbody_error_on_retry_fails_instead_of_sending_drained_body", func(t *testing.T) {
		var attempts atomic.Int32
		rt := httpclient.NewRoundTripper(
			httpclient.WithRetry(retry.Config{Attempts: 3, Strategy: retry.Constant, InitialWait: 0}),
			httpclient.WithIdempotentRetryOnly(false),
			httpclient.WithTransport(capturingRoundTripper{fn: func(_ *http.Request) (*http.Response, error) {
				attempts.Add(1)
				return &http.Response{StatusCode: http.StatusInternalServerError, Body: io.NopCloser(strings.NewReader(""))}, nil
			}}),
		)

		req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, "http://example.com/rewind-err", io.NopCloser(strings.NewReader("payload")))
		require.NoError(t, err)
		req.GetBody = func() (io.ReadCloser, error) {
			return nil, errors.New("rewind source closed")
		}

		_, err = rt.RoundTrip(req)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "rewind request body")
		assert.Equal(t, int32(1), attempts.Load(), "must abort before sending drained body on attempt 2")
	})

	t.Run("503_retry_after_and_default_cap_when_maxwait_zero", func(t *testing.T) {
		fc := clock.NewFake()
		var attempts atomic.Int32
		rt := httpclient.NewRoundTripper(
			httpclient.WithClock(fc),
			httpclient.WithRetry(retry.Config{
				Attempts:    2,
				Strategy:    retry.Exponential,
				InitialWait: 10 * time.Millisecond,
				MaxWait:     0, // exercises defaultMaxRetryAfter cap
			}),
			httpclient.WithTransport(capturingRoundTripper{fn: func(_ *http.Request) (*http.Response, error) {
				if attempts.Add(1) == 1 {
					hdr := make(http.Header)
					hdr.Set("Retry-After", "999999999")
					return &http.Response{
						StatusCode: http.StatusServiceUnavailable,
						Header:     hdr,
						Body:       io.NopCloser(strings.NewReader("busy")),
					}, nil
				}
				return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader("ok"))}, nil
			}}),
		)

		done := make(chan struct{})
		go func() {
			for {
				select {
				case <-done:
					return
				default:
					fc.Add(60 * time.Second)
					time.Sleep(1 * time.Millisecond)
				}
			}
		}()

		req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, "http://example.com/503", nil)
		require.NoError(t, err)
		resp, err := rt.RoundTrip(req)
		close(done)
		require.NoError(t, err)
		_ = resp.Body.Close()
		assert.Equal(t, http.StatusOK, resp.StatusCode)
		assert.Equal(t, int32(2), attempts.Load())
	})

	t.Run("backoff_overflow_clamps_instead_of_negative_duration", func(t *testing.T) {
		fc := clock.NewFake()
		var attempts atomic.Int32
		rt := httpclient.NewRoundTripper(
			httpclient.WithClock(fc),
			httpclient.WithRetry(retry.Config{
				Attempts:    2,
				Strategy:    retry.Exponential,
				InitialWait: time.Duration(1 << 62), // saturates safeDurationMul
				MaxWait:     5 * time.Millisecond,
			}),
			httpclient.WithTransport(capturingRoundTripper{fn: func(_ *http.Request) (*http.Response, error) {
				if attempts.Add(1) == 1 {
					return &http.Response{StatusCode: http.StatusInternalServerError, Body: io.NopCloser(strings.NewReader(""))}, nil
				}
				return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader("ok"))}, nil
			}}),
		)

		done := make(chan struct{})
		go func() {
			for {
				select {
				case <-done:
					return
				default:
					fc.Add(10 * time.Millisecond)
					time.Sleep(1 * time.Millisecond)
				}
			}
		}()

		req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, "http://example.com/overflow", nil)
		require.NoError(t, err)
		resp, err := rt.RoundTrip(req)
		close(done)
		require.NoError(t, err)
		_ = resp.Body.Close()
		assert.Equal(t, http.StatusOK, resp.StatusCode)
	})

	t.Run("retry_bounded_drains_response_body_before_close_for_keepalive", func(t *testing.T) {
		for _, tc := range []struct {
			name     string
			bodyLen  int
			wantRead int64
		}{
			{"small_body_drained_to_eof", 4096, 4096},
			{"oversized_body_capped_at_64KiB", 128 << 10, 64 << 10},
		} {
			t.Run(tc.name, func(t *testing.T) {
				var bytesRead atomic.Int64
				var closed atomic.Bool
				var attempts atomic.Int32

				rt := httpclient.NewRoundTripper(
					httpclient.WithRetry(retry.Config{Attempts: 2, Strategy: retry.Constant, InitialWait: 0}),
					httpclient.WithTransport(capturingRoundTripper{fn: func(_ *http.Request) (*http.Response, error) {
						if attempts.Add(1) == 1 {
							src := strings.NewReader(strings.Repeat("x", tc.bodyLen))
							return &http.Response{
								StatusCode: http.StatusServiceUnavailable,
								Body: &trackingReadCloser{
									r: src,
									onRead: func(n int) {
										bytesRead.Add(int64(n))
									},
									onClose: func() {
										closed.Store(true)
									},
								},
							}, nil
						}
						return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader("ok"))}, nil
					}}),
				)

				req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, "http://example.com/drain", nil)
				require.NoError(t, err)
				resp, err := rt.RoundTrip(req)
				require.NoError(t, err)
				_ = resp.Body.Close()

				assert.Equal(t, http.StatusOK, resp.StatusCode)
				assert.True(t, closed.Load(), "retryable response body must be closed")
				assert.Equal(t, tc.wantRead, bytesRead.Load(), "retryable response body drain mismatch")
			})
		}
	})
}

type trackingReadCloser struct {
	r       io.Reader
	onRead  func(int)
	onClose func()
}

func (t *trackingReadCloser) Read(p []byte) (int, error) {
	n, err := t.r.Read(p)
	if n > 0 && t.onRead != nil {
		t.onRead(n)
	}
	return n, err
}

func (t *trackingReadCloser) Close() error {
	if t.onClose != nil {
		t.onClose()
	}
	return nil
}
