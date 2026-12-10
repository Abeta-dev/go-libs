// SPDX-License-Identifier: MIT

package reverseproxy_test

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/abeta-dev/go-libs/reverseproxy"
)

type failingBody struct{}

func (failingBody) Read([]byte) (int, error) { return 0, errors.New("body read error") }
func (failingBody) Close() error             { return nil }

type failingResponseWriter struct {
	header http.Header
	status int
}

func (f *failingResponseWriter) Header() http.Header {
	if f.header == nil {
		f.header = make(http.Header)
	}
	return f.header
}
func (f *failingResponseWriter) WriteHeader(code int) { f.status = code }
func (f *failingResponseWriter) Write([]byte) (int, error) {
	return 0, errors.New("client disconnected")
}
func (f *failingResponseWriter) Flush() {}

func TestNew_Validation(t *testing.T) {
	t.Parallel()

	for _, badURL := range []string{"", "   ", "ftp://upstream:8080", "http://", "://bad"} {
		if _, err := reverseproxy.New(reverseproxy.Config{
			BaseURL: badURL,
			Routes:  []reverseproxy.Route{{Method: http.MethodGet, Path: "/ok"}},
		}); !errors.Is(err, reverseproxy.ErrInvalidBaseURL) {
			t.Errorf("BaseURL %q: expected ErrInvalidBaseURL, got %v", badURL, err)
		}
	}

	if _, err := reverseproxy.New(reverseproxy.Config{BaseURL: "http://127.0.0.1:8080"}); !errors.Is(err, reverseproxy.ErrNoRoutes) {
		t.Fatalf("expected ErrNoRoutes, got %v", err)
	}

	for _, badRoute := range []reverseproxy.Route{
		{Method: "", Path: "/ok"},
		{Method: http.MethodGet, Path: ""},
		{Method: http.MethodGet, Path: "no-leading-slash"},
	} {
		if _, err := reverseproxy.New(reverseproxy.Config{
			BaseURL: "http://127.0.0.1:8080",
			Routes:  []reverseproxy.Route{badRoute},
		}); !errors.Is(err, reverseproxy.ErrInvalidRoute) {
			t.Errorf("Route %+v: expected ErrInvalidRoute, got %v", badRoute, err)
		}
	}
}

func TestProxy_AllowlistHeadersBodyLimitCircuitBreakerAndSSE(t *testing.T) {
	t.Parallel()

	var upstreamHits atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamHits.Add(1)
		switch r.URL.Path {
		case "/api/items":
			if r.Header.Get("Cookie") != "" {
				http.Error(w, "cookie leaked", http.StatusBadRequest)
				return
			}
			if r.Header.Get("X-Proxy-Auth") != "internal-token" {
				http.Error(w, "missing static header", http.StatusUnauthorized)
				return
			}
			body, _ := io.ReadAll(r.Body)
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusCreated)
			_, _ = fmt.Fprintf(w, `{"req_id":%q,"query":%q,"body":%q}`, r.Header.Get("X-Request-Id"), r.URL.RawQuery, string(body))
		case "/api/flaky":
			w.Header().Set("Content-Type", "text/plain")
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte("upstream down"))
		case "/api/slow":
			select {
			case <-time.After(150 * time.Millisecond):
				w.WriteHeader(http.StatusOK)
			case <-r.Context().Done():
			}
		case "/api/stream":
			w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
			w.WriteHeader(http.StatusOK)
			flusher := w.(http.Flusher)
			_, _ = w.Write([]byte("data: chunk1\n\n"))
			flusher.Flush()
			_, _ = w.Write([]byte("data: chunk2\n\n"))
			flusher.Flush()
		}
	}))
	defer upstream.Close()

	proxy, err := reverseproxy.New(reverseproxy.Config{
		BaseURL: upstream.URL + "/",
		Routes: []reverseproxy.Route{
			{Method: http.MethodPost, Path: "/api/items", MaxBodyBytes: 32},
			{Method: http.MethodGet, Path: "/api/items"},
			{Method: http.MethodGet, Path: "/api/flaky"},
			{Method: http.MethodGet, Path: "/api/slow", Timeout: 25 * time.Millisecond},
			{Method: http.MethodGet, Path: "/api/stream"},
		},
		AllowedHeaders:      []string{" ", "X-Request-ID", "x-request-id", "Content-Type"},
		StaticHeaders:       map[string]string{"": "ignored", "X-Proxy-Auth": "internal-token"},
		BreakerMaxFailures:  2,
		BreakerResetTimeout: 5 * time.Second,
	})
	if err != nil {
		t.Fatalf("New failed: %v", err)
	}

	t.Run("404_unknown_path_and_405_wrong_method_with_allow_header", func(t *testing.T) {
		rec404 := httptest.NewRecorder()
		proxy.ServeHTTP(rec404, httptest.NewRequest(http.MethodGet, "/api/unknown", nil))
		if rec404.Code != http.StatusNotFound || !strings.Contains(rec404.Body.String(), "ROUTE_NOT_FOUND") {
			t.Fatalf("expected 404 ROUTE_NOT_FOUND, got %d %s", rec404.Code, rec404.Body.String())
		}

		rec405 := httptest.NewRecorder()
		proxy.ServeHTTP(rec405, httptest.NewRequest(http.MethodDelete, "/api/items", nil))
		if rec405.Code != http.StatusMethodNotAllowed || rec405.Header().Get("Allow") != "GET, POST" {
			t.Fatalf("expected 405 with Allow: GET, POST, got %d Allow=%q", rec405.Code, rec405.Header().Get("Allow"))
		}
	})

	t.Run("forwards_allowlisted_and_static_headers_and_strips_cookies", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/api/items?limit=10", strings.NewReader(`{"name":"a"}`))
		req.Header.Set("X-Request-ID", "req-42")
		req.Header.Set("Cookie", "session=secret-cookie")
		req.Header.Set("X-Proxy-Auth", "spoofed")
		rec := httptest.NewRecorder()

		proxy.ServeHTTP(rec, req)
		if rec.Code != http.StatusCreated {
			t.Fatalf("expected 201, got %d %s", rec.Code, rec.Body.String())
		}
		if rec.Header().Get("Content-Type") != "application/json" {
			t.Fatalf("unexpected Content-Type: %q", rec.Header().Get("Content-Type"))
		}
		if !strings.Contains(rec.Body.String(), `"req_id":"req-42"`) || !strings.Contains(rec.Body.String(), `"query":"limit=10"`) {
			t.Fatalf("unexpected proxied body: %s", rec.Body.String())
		}
	})

	t.Run("nil_body_read_error_and_413_body_limit", func(t *testing.T) {
		reqNil := httptest.NewRequest(http.MethodGet, "/api/items", nil)
		reqNil.Body = nil
		recNil := httptest.NewRecorder()
		proxy.ServeHTTP(recNil, reqNil)
		if recNil.Code != http.StatusCreated {
			t.Fatalf("expected 201 for nil body GET, got %d", recNil.Code)
		}

		reqReadErr := httptest.NewRequest(http.MethodPost, "/api/items", failingBody{})
		recReadErr := httptest.NewRecorder()
		proxy.ServeHTTP(recReadErr, reqReadErr)
		if recReadErr.Code != http.StatusBadRequest || !strings.Contains(recReadErr.Body.String(), "BODY_READ_ERROR") {
			t.Fatalf("expected 400 BODY_READ_ERROR, got %d %s", recReadErr.Code, recReadErr.Body.String())
		}

		reqBig := httptest.NewRequest(http.MethodPost, "/api/items", bytes.NewReader(bytes.Repeat([]byte("a"), 64)))
		recBig := httptest.NewRecorder()
		proxy.ServeHTTP(recBig, reqBig)
		if recBig.Code != http.StatusRequestEntityTooLarge || !strings.Contains(recBig.Body.String(), "BODY_TOO_LARGE") {
			t.Fatalf("expected 413 BODY_TOO_LARGE, got %d %s", recBig.Code, recBig.Body.String())
		}
	})

	t.Run("per_route_circuit_breaker_trips_on_5xx_and_returns_503", func(t *testing.T) {
		initialStates := proxy.CircuitStates()
		if initialStates["GET /api/flaky"] != "CLOSED" || initialStates["POST /api/items"] != "CLOSED" {
			t.Fatalf("expected CLOSED initial circuit states, got %+v", initialStates)
		}

		for i := 0; i < 2; i++ {
			rec := httptest.NewRecorder()
			proxy.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/flaky", nil))
			if rec.Code != http.StatusInternalServerError || rec.Body.String() != "upstream down" {
				t.Fatalf("attempt %d: expected preserved 500 body, got %d %q", i, rec.Code, rec.Body.String())
			}
		}

		openStates := proxy.CircuitStates()
		if openStates["GET /api/flaky"] != "OPEN" || openStates["POST /api/items"] != "CLOSED" {
			t.Fatalf("expected GET /api/flaky OPEN and POST /api/items CLOSED, got %+v", openStates)
		}

		hitsBefore := upstreamHits.Load()
		recOpen := httptest.NewRecorder()
		proxy.ServeHTTP(recOpen, httptest.NewRequest(http.MethodGet, "/api/flaky", nil))
		if recOpen.Code != http.StatusServiceUnavailable || !strings.Contains(recOpen.Body.String(), "CIRCUIT_OPEN") {
			t.Fatalf("expected 503 CIRCUIT_OPEN, got %d %s", recOpen.Code, recOpen.Body.String())
		}
		if upstreamHits.Load() != hitsBefore {
			t.Fatal("open circuit breaker must not call upstream")
		}
	})

	t.Run("per_route_timeout_returns_504", func(t *testing.T) {
		rec := httptest.NewRecorder()
		proxy.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/slow", nil))
		if rec.Code != http.StatusGatewayTimeout || !strings.Contains(rec.Body.String(), "UPSTREAM_TIMEOUT") {
			t.Fatalf("expected 504 UPSTREAM_TIMEOUT, got %d %s", rec.Code, rec.Body.String())
		}
	})

	t.Run("sse_streaming_and_client_write_failure", func(t *testing.T) {
		rec := httptest.NewRecorder()
		proxy.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/stream", nil))
		if rec.Code != http.StatusOK || !strings.HasPrefix(rec.Header().Get("Content-Type"), "text/event-stream") {
			t.Fatalf("expected SSE 200, got %d ct=%q", rec.Code, rec.Header().Get("Content-Type"))
		}
		if rec.Header().Get("X-Accel-Buffering") != "no" {
			t.Fatalf("expected X-Accel-Buffering: no, got %q", rec.Header().Get("X-Accel-Buffering"))
		}
		if rec.Body.String() != "data: chunk1\n\ndata: chunk2\n\n" {
			t.Fatalf("unexpected SSE body: %q", rec.Body.String())
		}

		// Writer failure during SSE streaming exits cleanly without panic
		fw := &failingResponseWriter{}
		proxy.ServeHTTP(fw, httptest.NewRequest(http.MethodGet, "/api/stream", nil))
		if fw.status != http.StatusOK {
			t.Fatalf("expected initial 200 header on failing writer, got %d", fw.status)
		}
	})

	t.Run("invalid_upstream_url_and_transport_error_return_502_with_custom_on_error", func(t *testing.T) {
		var gotCode string
		customProxy, err := reverseproxy.New(reverseproxy.Config{
			BaseURL:             "http://127.0.0.1:1",
			Routes:              []reverseproxy.Route{{Method: http.MethodGet, Path: "/fail"}},
			DefaultTimeout:      time.Second,
			DefaultMaxBodyBytes: 1024,
			HTTPClient:          &http.Client{},
			OnError: func(w http.ResponseWriter, status int, code, msg string) {
				gotCode = code
				w.WriteHeader(status)
				_, _ = w.Write([]byte(msg))
			},
		})
		if err != nil {
			t.Fatalf("New failed: %v", err)
		}

		// Control character in RawQuery triggers http.NewRequestWithContext error -> 502
		reqBadQuery := httptest.NewRequest(http.MethodGet, "/fail", nil)
		reqBadQuery.URL.RawQuery = "\x7f"
		recBadQuery := httptest.NewRecorder()
		customProxy.ServeHTTP(recBadQuery, reqBadQuery)
		if recBadQuery.Code != http.StatusBadGateway || gotCode != "UPSTREAM_ERROR" {
			t.Fatalf("expected 502 UPSTREAM_ERROR for invalid URL, got %d %q", recBadQuery.Code, gotCode)
		}

		// Unreachable port triggers transport error -> 502
		recConn := httptest.NewRecorder()
		customProxy.ServeHTTP(recConn, httptest.NewRequest(http.MethodGet, "/fail", nil))
		if recConn.Code != http.StatusBadGateway || gotCode != "UPSTREAM_ERROR" {
			t.Fatalf("expected 502 UPSTREAM_ERROR for refused connection, got %d %q", recConn.Code, gotCode)
		}
	})
}
