// SPDX-License-Identifier: MIT

package recovery_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"

	"github.com/abeta-dev/go-libs/recovery"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
	"go.opentelemetry.io/otel/trace/noop"
)

type mockSpan struct {
	noop.Span
	status codes.Code
	errors []error
	attrs  map[attribute.Key]attribute.Value
}

func (s *mockSpan) IsRecording() bool                   { return true }
func (s *mockSpan) SetStatus(c codes.Code, desc string) { s.status = c }
func (s *mockSpan) RecordError(err error, opts ...trace.EventOption) {
	s.errors = append(s.errors, err)
}
func (s *mockSpan) SetAttributes(kvs ...attribute.KeyValue) {
	if s.attrs == nil {
		s.attrs = make(map[attribute.Key]attribute.Value)
	}
	for _, kv := range kvs {
		s.attrs[kv.Key] = kv.Value
	}
}

func TestMiddleware(t *testing.T) {
	mw := recovery.Middleware()
	handler := mw(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		panic("test panic")
	}))

	req := httptest.NewRequest(http.MethodGet, "/test", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	assert.Equal(t, http.StatusInternalServerError, rec.Code)
	assert.Equal(t, "application/json; charset=utf-8", rec.Header().Get("Content-Type"))

	var body map[string]string
	err := json.Unmarshal(rec.Body.Bytes(), &body)
	require.NoError(t, err)
	assert.Equal(t, "Internal Server Error", body["error"])
	assert.NotEmpty(t, body["message"])
}

func TestWithLogger(t *testing.T) {
	logger := slog.New(slog.NewJSONHandler(os.Stderr, nil))
	mw := recovery.Middleware(recovery.WithLogger(logger))
	handler := mw(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		panic("test panic logger")
	}))

	req := httptest.NewRequest(http.MethodGet, "/test-logger", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	assert.Equal(t, http.StatusInternalServerError, rec.Code)
}

func TestMiddlewareSafe(t *testing.T) {
	mw := recovery.Middleware()
	called := false
	handler := mw(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called = true
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	}))

	req := httptest.NewRequest(http.MethodGet, "/safe", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	assert.True(t, called)
	assert.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, "ok", rec.Body.String())
}

func TestMiddleware_PanicErrorAndSpanRecording(t *testing.T) {
	span := &mockSpan{}
	mw := recovery.Middleware()
	handler := mw(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		panic(errors.New("fatal database crash"))
	}))

	req := httptest.NewRequest(http.MethodGet, "/crash", nil)
	req = req.WithContext(trace.ContextWithSpan(req.Context(), span))
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	assert.Equal(t, http.StatusInternalServerError, rec.Code)
	assert.Equal(t, codes.Error, span.status)
	assert.Len(t, span.errors, 1)
	assert.Equal(t, "fatal database crash", span.errors[0].Error())
	assert.Equal(t, "/crash", span.attrs["http.route"].AsString())
	assert.Equal(t, int64(http.StatusInternalServerError), span.attrs["http.status_code"].AsInt64())
}

func TestMiddleware_PanicUnmatchedRoute(t *testing.T) {
	span := &mockSpan{}
	mw := recovery.Middleware()
	handler := mw(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		panic("panic on empty path")
	}))

	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.URL.Path = ""
	req = req.WithContext(trace.ContextWithSpan(req.Context(), span))
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	assert.Equal(t, http.StatusInternalServerError, rec.Code)
	assert.Equal(t, codes.Error, span.status)
	assert.Equal(t, "unmatched", span.attrs["http.route"].AsString())
}

func TestMiddleware_WithPanicHookAndDisableDefaultLog(t *testing.T) {
	var logBuf bytes.Buffer
	customLog := slog.New(slog.NewJSONHandler(&logBuf, nil))

	var hookCalled bool
	var capturedPath string
	var capturedRecovered any
	var capturedStack []byte

	mw := recovery.Middleware(
		nil,
		recovery.WithLogger(customLog),
		recovery.WithDisableDefaultLog(),
		recovery.WithPanicHook(func(r *http.Request, recovered any, stack []byte) {
			hookCalled = true
			capturedPath = r.URL.Path
			capturedRecovered = recovered
			capturedStack = stack
		}),
	)

	handler := mw(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		panic("custom hook panic")
	}))

	req := httptest.NewRequest(http.MethodPost, "/hooked", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	assert.Equal(t, http.StatusInternalServerError, rec.Code)
	assert.True(t, hookCalled)
	assert.Equal(t, "/hooked", capturedPath)
	assert.Equal(t, "custom hook panic", capturedRecovered)
	assert.NotEmpty(t, capturedStack)
	assert.Empty(t, logBuf.String(), "default slog output must be suppressed when WithDisableDefaultLog is enabled")

	// A panicking panicHook must be isolated so the 500 JSON response is still written.
	mwBadHook := recovery.Middleware(
		recovery.WithDisableDefaultLog(),
		recovery.WithPanicHook(func(_ *http.Request, _ any, _ []byte) {
			panic("hook crashed")
		}),
	)
	recBadHook := httptest.NewRecorder()
	mwBadHook(http.HandlerFunc(func(_ http.ResponseWriter, _ *http.Request) {
		panic("handler panic")
	})).ServeHTTP(recBadHook, httptest.NewRequest(http.MethodGet, "/bad-hook", nil))
	assert.Equal(t, http.StatusInternalServerError, recBadHook.Code)
}

func TestMiddleware_ErrAbortHandler_HeaderWritten_And_ErrorWriter(t *testing.T) {
	t.Run("repanics_http_ErrAbortHandler_without_logging_or_writing", func(t *testing.T) {
		var logBuf bytes.Buffer
		customLog := slog.New(slog.NewJSONHandler(&logBuf, nil))
		hookCalled := false
		writerCalled := false

		mw := recovery.Middleware(
			recovery.WithLogger(customLog),
			recovery.WithPanicHook(func(_ *http.Request, _ any, _ []byte) { hookCalled = true }),
			recovery.WithErrorWriter(func(_ http.ResponseWriter, _ *http.Request, _ any) { writerCalled = true }),
		)

		rec := httptest.NewRecorder()
		defer func() {
			p := recover()
			assert.Equal(t, http.ErrAbortHandler, p)
			assert.False(t, hookCalled)
			assert.False(t, writerCalled)
			assert.Empty(t, logBuf.String())
			assert.Empty(t, rec.Body.String())
		}()

		mw(http.HandlerFunc(func(_ http.ResponseWriter, _ *http.Request) {
			panic(http.ErrAbortHandler)
		})).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/abort", nil))
	})

	t.Run("custom_error_writer_invoked_before_headers_written", func(t *testing.T) {
		mw := recovery.Middleware(
			recovery.WithDisableDefaultLog(),
			recovery.WithErrorWriter(nil),
			recovery.WithErrorWriter(func(w http.ResponseWriter, _ *http.Request, rec any) {
				w.Header().Set("Content-Type", "application/problem+json")
				w.WriteHeader(http.StatusInternalServerError)
				_, _ = w.Write([]byte("custom:" + rec.(string)))
			}),
		)

		rec := httptest.NewRecorder()
		mw(http.HandlerFunc(func(_ http.ResponseWriter, _ *http.Request) {
			panic("boom")
		})).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/custom", nil))

		assert.Equal(t, http.StatusInternalServerError, rec.Code)
		assert.Equal(t, "application/problem+json", rec.Header().Get("Content-Type"))
		assert.Equal(t, "custom:boom", rec.Body.String())
	})

	t.Run("skips_500_write_when_headers_already_written_and_preserves_unwrap_flush", func(t *testing.T) {
		writerCalled := false
		mw := recovery.Middleware(
			recovery.WithDisableDefaultLog(),
			recovery.WithErrorWriter(func(_ http.ResponseWriter, _ *http.Request, _ any) {
				writerCalled = true
			}),
		)

		rec := httptest.NewRecorder()
		mw(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			u, ok := w.(interface{ Unwrap() http.ResponseWriter })
			require.True(t, ok)
			assert.Equal(t, rec, u.Unwrap())
			w.WriteHeader(http.StatusOK)
			w.WriteHeader(http.StatusAccepted) // duplicate ignored
			_, _ = w.Write([]byte("stream-chunk"))
			rc := http.NewResponseController(w)
			require.NoError(t, rc.Flush())
			panic("mid-stream crash")
		})).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/stream", nil))

		assert.False(t, writerCalled, "must not write error envelope after headers committed")
		assert.Equal(t, http.StatusOK, rec.Code)
		assert.Equal(t, "stream-chunk", rec.Body.String())
	})

	t.Run("implicit_write_marks_header_written", func(t *testing.T) {
		mw := recovery.Middleware(recovery.WithDisableDefaultLog())
		rec := httptest.NewRecorder()
		mw(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte("partial"))
			panic("after-write")
		})).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/partial", nil))

		assert.Equal(t, http.StatusOK, rec.Code)
		assert.Equal(t, "partial", rec.Body.String())
	})

	t.Run("panicking_error_writer_is_contained_after_logging", func(t *testing.T) {
		var logBuf bytes.Buffer
		customLog := slog.New(slog.NewJSONHandler(&logBuf, nil))
		mw := recovery.Middleware(
			recovery.WithLogger(customLog),
			recovery.WithErrorWriter(func(_ http.ResponseWriter, _ *http.Request, _ any) {
				panic("error-writer-crashed")
			}),
		)

		rec := httptest.NewRecorder()
		assert.NotPanics(t, func() {
			mw(http.HandlerFunc(func(_ http.ResponseWriter, _ *http.Request) {
				panic("original-handler-panic")
			})).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/bad-writer", nil))
		})
		assert.Contains(t, logBuf.String(), "PANIC RECOVERED")
		assert.Contains(t, logBuf.String(), "original-handler-panic")
	})

	t.Run("interim_1xx_does_not_lock_headerWritten_while_101_does", func(t *testing.T) {
		mw := recovery.Middleware(recovery.WithDisableDefaultLog())

		// 1. 103 Early Hints followed by 201 Created forwards both status codes.
		spy := &multiCodeWriter{header: make(http.Header)}
		mw(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusEarlyHints)
			w.WriteHeader(http.StatusCreated)
		})).ServeHTTP(spy, httptest.NewRequest(http.MethodGet, "/hints-ok", nil))
		assert.Equal(t, []int{http.StatusEarlyHints, http.StatusCreated}, spy.codes)

		// 2. 103 Early Hints followed by panic still writes HTTP 500 error envelope.
		spyPanic := &multiCodeWriter{header: make(http.Header)}
		mw(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusEarlyHints)
			panic("after-early-hints")
		})).ServeHTTP(spyPanic, httptest.NewRequest(http.MethodGet, "/hints-panic", nil))
		assert.Equal(t, []int{http.StatusEarlyHints, http.StatusInternalServerError}, spyPanic.codes)

		// 3. 101 Switching Protocols IS terminal and prevents writing HTTP 500 after panic.
		spy101 := &multiCodeWriter{header: make(http.Header)}
		mw(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusSwitchingProtocols)
			panic("after-upgrade")
		})).ServeHTTP(spy101, httptest.NewRequest(http.MethodGet, "/upgrade-panic", nil))
		assert.Equal(t, []int{http.StatusSwitchingProtocols}, spy101.codes)
	})
}

type multiCodeWriter struct {
	header http.Header
	codes  []int
}

func (m *multiCodeWriter) Header() http.Header         { return m.header }
func (m *multiCodeWriter) WriteHeader(statusCode int)  { m.codes = append(m.codes, statusCode) }
func (m *multiCodeWriter) Write(b []byte) (int, error) { return len(b), nil }
