// SPDX-License-Identifier: MIT

package reverseproxy_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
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

	badHeaderMaps := []struct {
		name string
		hdrs map[string]string
	}{
		{name: "cr_in_key", hdrs: map[string]string{"X-Test\r": "ok"}},
		{name: "lf_in_key", hdrs: map[string]string{"X-Test\n": "ok"}},
		{name: "nul_in_key", hdrs: map[string]string{"X-Test\x00": "ok"}},
		{name: "cr_in_val", hdrs: map[string]string{"X-Test": "ok\r"}},
		{name: "lf_in_val", hdrs: map[string]string{"X-Test": "ok\n"}},
		{name: "nul_in_val", hdrs: map[string]string{"X-Test": "ok\x00"}},
		{name: "host_header", hdrs: map[string]string{"host": "evil.example"}},
		{name: "connection_header", hdrs: map[string]string{"Connection": "close"}},
		{name: "keep_alive_header", hdrs: map[string]string{"keep-alive": "timeout=5"}},
		{name: "proxy_auth_header", hdrs: map[string]string{"Proxy-Authorization": "Basic x"}},
		{name: "proxy_authenticate", hdrs: map[string]string{"Proxy-Authenticate": "Basic"}},
		{name: "proxy_connection", hdrs: map[string]string{"Proxy-Connection": "keep-alive"}},
		{name: "te_header", hdrs: map[string]string{"TE": "trailers"}},
		{name: "trailer_header", hdrs: map[string]string{"Trailer": "Expires"}},
		{name: "transfer_encoding", hdrs: map[string]string{"Transfer-Encoding": "chunked"}},
		{name: "upgrade_header", hdrs: map[string]string{"Upgrade": "websocket"}},
		{name: "duplicate_canonical", hdrs: map[string]string{"accept": "a", "Accept": "b"}},
	}
	for _, tc := range badHeaderMaps {
		if _, err := reverseproxy.New(reverseproxy.Config{
			BaseURL:       "http://127.0.0.1:8080",
			Routes:        []reverseproxy.Route{{Method: http.MethodGet, Path: "/ok"}},
			StaticHeaders: tc.hdrs,
		}); !errors.Is(err, reverseproxy.ErrInvalidHeader) {
			t.Errorf("StaticHeaders %s: expected ErrInvalidHeader, got %v", tc.name, err)
		}
		if _, err := reverseproxy.New(reverseproxy.Config{
			BaseURL:        "http://127.0.0.1:8080",
			Routes:         []reverseproxy.Route{{Method: http.MethodGet, Path: "/ok"}},
			DefaultHeaders: tc.hdrs,
		}); !errors.Is(err, reverseproxy.ErrInvalidHeader) {
			t.Errorf("DefaultHeaders %s: expected ErrInvalidHeader, got %v", tc.name, err)
		}
	}

	// Blank-only header maps are ignored cleanly without error.
	if _, err := reverseproxy.New(reverseproxy.Config{
		BaseURL:        "http://127.0.0.1:8080",
		Routes:         []reverseproxy.Route{{Method: http.MethodGet, Path: "/ok"}},
		StaticHeaders:  map[string]string{"": "ignored", "   ": "ignored"},
		DefaultHeaders: map[string]string{"": "ignored"},
	}); err != nil {
		t.Fatalf("blank-only headers should succeed, got %v", err)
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

func TestProxy_DefaultHeaders(t *testing.T) {
	t.Parallel()

	var (
		mu          sync.Mutex
		lastHeaders http.Header
	)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		lastHeaders = r.Header.Clone()
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(upstream.Close)

	defaultHeaders := map[string]string{
		"":                   "ignored",
		"   ":                "ignored-ws",
		"x-request-id":       "default-req-id",
		"ACCEPT-LANGUAGE":    "en-US",
		"accept":             "application/json",
		"x-default-only":     "fallback-only",
		"x-override-default": "default-loses",
		"x-empty-static":     "default-loses-to-empty-static",
	}
	proxy, err := reverseproxy.New(reverseproxy.Config{
		BaseURL: upstream.URL,
		Routes:  []reverseproxy.Route{{Method: http.MethodGet, Path: "/api/items"}},
		AllowedHeaders: []string{
			"X-Request-ID",
			"Accept-Language",
			"Accept",
			"X-Override-Default",
		},
		DefaultHeaders: defaultHeaders,
		StaticHeaders: map[string]string{
			"X-Override-Default": "static-wins",
			"X-Empty-Static":     "",
		},
	})
	if err != nil {
		t.Fatalf("New failed: %v", err)
	}

	// Mutate caller's map after New to verify defensive cloning.
	defaultHeaders["x-request-id"] = "mutated-after-new"
	defaultHeaders["X-Injected-After-New"] = "should-not-appear"

	getLastHeaders := func() http.Header {
		mu.Lock()
		defer mu.Unlock()
		return lastHeaders
	}

	t.Run("absent_headers_receive_defaults_and_static_takes_precedence", func(t *testing.T) {
		rec := httptest.NewRecorder()
		proxy.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/items", nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d", rec.Code)
		}
		got := getLastHeaders()
		for k, want := range map[string]string{
			"X-Request-Id":         "default-req-id",
			"Accept-Language":      "en-US",
			"X-Default-Only":       "fallback-only",
			"X-Override-Default":   "static-wins",
			"X-Empty-Static":       "",
			"X-Injected-After-New": "",
		} {
			if got.Get(k) != want {
				t.Errorf("header %s = %q, want %q", k, got.Get(k), want)
			}
		}
	})

	t.Run("case_insensitive_client_header_prevents_default_override", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/items", nil)
		req.Header.Set("x-request-id", "client-req-99")
		req.Header.Set("accept-language", "fr-FR")
		rec := httptest.NewRecorder()
		proxy.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d", rec.Code)
		}
		got := getLastHeaders()
		if got.Get("X-Request-Id") != "client-req-99" {
			t.Errorf("X-Request-Id = %q, want client-req-99", got.Get("X-Request-Id"))
		}
		if got.Get("Accept-Language") != "fr-FR" {
			t.Errorf("Accept-Language = %q, want fr-FR", got.Get("Accept-Language"))
		}
		if got.Get("X-Default-Only") != "fallback-only" {
			t.Errorf("X-Default-Only = %q, want fallback-only", got.Get("X-Default-Only"))
		}
	})

	t.Run("empty_or_whitespace_allowlisted_client_header_receives_default", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/items", nil)
		req.Header.Set("X-Request-ID", "")
		req.Header.Set("Accept-Language", "   \t ")
		rec := httptest.NewRecorder()
		proxy.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d", rec.Code)
		}
		got := getLastHeaders()
		if got.Get("X-Request-Id") != "default-req-id" {
			t.Errorf("X-Request-Id = %q, want default-req-id", got.Get("X-Request-Id"))
		}
		if got.Get("Accept-Language") != "en-US" {
			t.Errorf("Accept-Language = %q, want en-US", got.Get("Accept-Language"))
		}
	})

	t.Run("multi_value_client_header_with_leading_empty_value_is_preserved", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/items", nil)
		req.Header["Accept"] = []string{"", "text/event-stream"}
		rec := httptest.NewRecorder()
		proxy.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d", rec.Code)
		}
		gotVals := getLastHeaders().Values("Accept")
		if len(gotVals) != 2 || gotVals[0] != "" || gotVals[1] != "text/event-stream" {
			t.Fatalf("Accept values = %q, want [\"\" \"text/event-stream\"] (must not be wiped by default)", gotVals)
		}
	})

	t.Run("non_allowlisted_client_header_cannot_bypass_default_and_static_overrides_client", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/items", nil)
		req.Header.Set("X-Default-Only", "spoofed-by-client")
		req.Header.Set("X-Override-Default", "client-attempt")
		rec := httptest.NewRecorder()
		proxy.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d", rec.Code)
		}
		got := getLastHeaders()
		if got.Get("X-Default-Only") != "fallback-only" {
			t.Errorf("X-Default-Only = %q, want fallback-only", got.Get("X-Default-Only"))
		}
		if got.Get("X-Override-Default") != "static-wins" {
			t.Errorf("X-Override-Default = %q, want static-wins", got.Get("X-Override-Default"))
		}
	})
}

func TestProxy_OnErrorWithRequest(t *testing.T) {
	t.Parallel()

	type ctxKey struct{}
	type errCapture struct {
		method       string
		path         string
		traceID      string
		ctxVal       string
		status       int
		code         string
		msg          string
		allowHeader  string
		circuitState string
		circuitOK    bool
	}

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/items":
			w.WriteHeader(http.StatusOK)
		case "/api/flaky":
			w.WriteHeader(http.StatusInternalServerError)
		case "/api/slow":
			select {
			case <-time.After(150 * time.Millisecond):
				w.WriteHeader(http.StatusOK)
			case <-r.Context().Done():
			}
		}
	}))
	t.Cleanup(upstream.Close)

	var (
		proxy    *reverseproxy.Proxy
		err      error
		mu       sync.Mutex
		captured errCapture
	)
	proxy, err = reverseproxy.New(reverseproxy.Config{
		BaseURL: upstream.URL,
		Routes: []reverseproxy.Route{
			{Method: http.MethodPost, Path: "/api/items", MaxBodyBytes: 16},
			{Method: http.MethodGet, Path: "/api/flaky"},
			{Method: http.MethodGet, Path: "/api/slow", Timeout: 25 * time.Millisecond},
		},
		BreakerMaxFailures:  2,
		BreakerResetTimeout: 5 * time.Second,
		OnError: func(http.ResponseWriter, int, string, string) {
			t.Error("OnError must not be invoked when OnErrorWithRequest is configured")
		},
		OnErrorWithRequest: func(w http.ResponseWriter, r *http.Request, status int, code, msg string) {
			state, ok := proxy.RouteCircuitState(r.Method, r.URL.Path)
			ctxVal, _ := r.Context().Value(ctxKey{}).(string)
			mu.Lock()
			captured = errCapture{
				method:       r.Method,
				path:         r.URL.Path,
				traceID:      r.Header.Get("X-Trace-ID"),
				ctxVal:       ctxVal,
				status:       status,
				code:         code,
				msg:          msg,
				allowHeader:  w.Header().Get("Allow"),
				circuitState: state,
				circuitOK:    ok,
			}
			mu.Unlock()
			w.WriteHeader(status)
			_, _ = fmt.Fprintf(w, "%s:%s:%s", code, r.Method, r.URL.Path)
		},
	})
	if err != nil {
		t.Fatalf("New failed: %v", err)
	}

	newReq := func(method, target string, body io.Reader, traceID string) *http.Request {
		req := httptest.NewRequest(method, target, body)
		req.Header.Set("X-Trace-ID", traceID)
		return req.WithContext(context.WithValue(req.Context(), ctxKey{}, "ctx-"+traceID))
	}

	getCaptured := func() errCapture {
		mu.Lock()
		defer mu.Unlock()
		return captured
	}

	t.Run("404_route_not_found", func(t *testing.T) {
		rec := httptest.NewRecorder()
		proxy.ServeHTTP(rec, newReq(http.MethodGet, "/api/missing", nil, "t-404"))
		got := getCaptured()
		if rec.Code != http.StatusNotFound || got.code != "ROUTE_NOT_FOUND" || got.method != http.MethodGet || got.path != "/api/missing" || got.traceID != "t-404" || got.ctxVal != "ctx-t-404" || got.circuitOK {
			t.Fatalf("unexpected 404 capture: code=%d %+v", rec.Code, got)
		}
	})

	t.Run("405_method_not_allowed", func(t *testing.T) {
		rec := httptest.NewRecorder()
		proxy.ServeHTTP(rec, newReq(http.MethodDelete, "/api/items", nil, "t-405"))
		got := getCaptured()
		if rec.Code != http.StatusMethodNotAllowed || got.code != "METHOD_NOT_ALLOWED" || got.allowHeader != http.MethodPost || got.traceID != "t-405" || got.circuitOK {
			t.Fatalf("unexpected 405 capture: code=%d %+v", rec.Code, got)
		}

		// Lowercase method rejected by ServeHTTP must also report ("", false) in RouteCircuitState.
		recLower := httptest.NewRecorder()
		proxy.ServeHTTP(recLower, newReq("post", "/api/items", nil, "t-405-lower"))
		gotLower := getCaptured()
		if recLower.Code != http.StatusMethodNotAllowed || gotLower.code != "METHOD_NOT_ALLOWED" || gotLower.circuitOK || gotLower.circuitState != "" {
			t.Fatalf("unexpected lowercase 405 capture: code=%d %+v", recLower.Code, gotLower)
		}
	})

	t.Run("400_body_read_error_and_413_body_too_large", func(t *testing.T) {
		rec400 := httptest.NewRecorder()
		proxy.ServeHTTP(rec400, newReq(http.MethodPost, "/api/items", failingBody{}, "t-400"))
		got400 := getCaptured()
		if rec400.Code != http.StatusBadRequest || got400.code != "BODY_READ_ERROR" || got400.traceID != "t-400" {
			t.Fatalf("unexpected 400 capture: code=%d %+v", rec400.Code, got400)
		}

		rec413 := httptest.NewRecorder()
		proxy.ServeHTTP(rec413, newReq(http.MethodPost, "/api/items", bytes.NewReader(bytes.Repeat([]byte("x"), 32)), "t-413"))
		got413 := getCaptured()
		if rec413.Code != http.StatusRequestEntityTooLarge || got413.code != "BODY_TOO_LARGE" || got413.traceID != "t-413" || got413.path != "/api/items" {
			t.Fatalf("unexpected 413 capture: code=%d %+v", rec413.Code, got413)
		}
	})

	t.Run("503_circuit_open", func(t *testing.T) {
		for range 2 {
			rec := httptest.NewRecorder()
			proxy.ServeHTTP(rec, newReq(http.MethodGet, "/api/flaky", nil, "t-trip"))
			if rec.Code != http.StatusInternalServerError {
				t.Fatalf("expected 500 while tripping breaker, got %d", rec.Code)
			}
		}
		rec503 := httptest.NewRecorder()
		proxy.ServeHTTP(rec503, newReq(http.MethodGet, "/api/flaky", nil, "t-503"))
		got := getCaptured()
		if rec503.Code != http.StatusServiceUnavailable || got.code != "CIRCUIT_OPEN" || got.traceID != "t-503" || !got.circuitOK || got.circuitState != "OPEN" {
			t.Fatalf("unexpected 503 capture: code=%d %+v", rec503.Code, got)
		}
	})

	t.Run("504_upstream_timeout", func(t *testing.T) {
		rec504 := httptest.NewRecorder()
		proxy.ServeHTTP(rec504, newReq(http.MethodGet, "/api/slow", nil, "t-504"))
		got := getCaptured()
		if rec504.Code != http.StatusGatewayTimeout || got.code != "UPSTREAM_TIMEOUT" || got.traceID != "t-504" || got.path != "/api/slow" {
			t.Fatalf("unexpected 504 capture: code=%d %+v", rec504.Code, got)
		}
	})

	t.Run("502_upstream_error", func(t *testing.T) {
		var got502 errCapture
		badProxy, err := reverseproxy.New(reverseproxy.Config{
			BaseURL: "http://127.0.0.1:1",
			Routes:  []reverseproxy.Route{{Method: http.MethodGet, Path: "/fail"}},
			OnError: func(http.ResponseWriter, int, string, string) {
				t.Error("OnError must not be invoked when OnErrorWithRequest is configured")
			},
			OnErrorWithRequest: func(w http.ResponseWriter, r *http.Request, status int, code, msg string) {
				got502 = errCapture{
					method:  r.Method,
					path:    r.URL.Path,
					traceID: r.Header.Get("X-Trace-ID"),
					status:  status,
					code:    code,
					msg:     msg,
				}
				w.WriteHeader(status)
			},
		})
		if err != nil {
			t.Fatalf("New failed: %v", err)
		}
		rec502 := httptest.NewRecorder()
		badProxy.ServeHTTP(rec502, newReq(http.MethodGet, "/fail", nil, "t-502"))
		if rec502.Code != http.StatusBadGateway || got502.code != "UPSTREAM_ERROR" || got502.traceID != "t-502" || got502.path != "/fail" {
			t.Fatalf("unexpected 502 capture: code=%d %+v", rec502.Code, got502)
		}
	})
}

func TestProxy_RouteCircuitState(t *testing.T) {
	t.Parallel()

	var nilProxy *reverseproxy.Proxy
	if states := nilProxy.CircuitStates(); states != nil {
		t.Fatalf("nil receiver CircuitStates: got %v, want nil", states)
	}
	if state, ok := nilProxy.RouteCircuitState(http.MethodGet, "/api/flaky"); ok || state != "" {
		t.Fatalf("nil receiver: got (%q, %v), want (\"\", false)", state, ok)
	}
	if state, ok := (&reverseproxy.Proxy{}).RouteCircuitState(http.MethodGet, "/api/flaky"); ok || state != "" {
		t.Fatalf("zero receiver: got (%q, %v), want (\"\", false)", state, ok)
	}

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/flaky" {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(upstream.Close)

	proxy, err := reverseproxy.New(reverseproxy.Config{
		BaseURL: upstream.URL,
		Routes: []reverseproxy.Route{
			{Method: http.MethodGet, Path: "/api/flaky"},
			{Method: http.MethodPost, Path: "/api/ok"},
		},
		BreakerMaxFailures:  2,
		BreakerResetTimeout: 5 * time.Second,
	})
	if err != nil {
		t.Fatalf("New failed: %v", err)
	}

	if state, ok := proxy.RouteCircuitState(http.MethodGet, "/api/flaky"); !ok || state != "CLOSED" {
		t.Fatalf("expected (CLOSED, true), got (%q, %v)", state, ok)
	}
	// Dispatch parity with ServeHTTP: lowercase methods and untrimmed paths do not match.
	if state, ok := proxy.RouteCircuitState("get", "/api/flaky"); ok || state != "" {
		t.Fatalf("lowercase method must match ServeHTTP verbatim and return (\"\", false), got (%q, %v)", state, ok)
	}
	if state, ok := proxy.RouteCircuitState(http.MethodGet, "/api/flaky "); ok || state != "" {
		t.Fatalf("trailing-space path must match ServeHTTP verbatim and return (\"\", false), got (%q, %v)", state, ok)
	}
	if state, ok := proxy.RouteCircuitState(http.MethodGet, " /api/flaky"); ok || state != "" {
		t.Fatalf("leading-space path must match ServeHTTP verbatim and return (\"\", false), got (%q, %v)", state, ok)
	}
	if state, ok := proxy.RouteCircuitState(http.MethodGet, "/api/unknown"); ok || state != "" {
		t.Fatalf("unknown path: got (%q, %v), want (\"\", false)", state, ok)
	}
	if state, ok := proxy.RouteCircuitState(http.MethodDelete, "/api/flaky"); ok || state != "" {
		t.Fatalf("unknown method: got (%q, %v), want (\"\", false)", state, ok)
	}

	// Concurrently read RouteCircuitState while tripping the breaker under -race.
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			for range 50 {
				state, ok := proxy.RouteCircuitState(http.MethodGet, "/api/flaky")
				if !ok || (state != "CLOSED" && state != "OPEN") {
					t.Errorf("unexpected concurrent state: (%q, %v)", state, ok)
					return
				}
			}
		})
	}
	for range 4 {
		wg.Go(func() {
			rec := httptest.NewRecorder()
			proxy.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/flaky", nil))
		})
	}
	wg.Wait()

	if state, ok := proxy.RouteCircuitState(http.MethodGet, "/api/flaky"); !ok || state != "OPEN" {
		t.Fatalf("expected tripped breaker (OPEN, true), got (%q, %v)", state, ok)
	}
	if state, ok := proxy.RouteCircuitState(http.MethodPost, "/api/ok"); !ok || state != "CLOSED" {
		t.Fatalf("expected unaffected sibling route (CLOSED, true), got (%q, %v)", state, ok)
	}
}

func TestProxy_RouteCircuitState_ZeroAllocs(t *testing.T) {
	proxy, err := reverseproxy.New(reverseproxy.Config{
		BaseURL: "http://127.0.0.1:8080",
		Routes:  []reverseproxy.Route{{Method: http.MethodGet, Path: "/api/items"}},
	})
	if err != nil {
		t.Fatalf("New failed: %v", err)
	}

	if allocs := testing.AllocsPerRun(100, func() {
		state, ok := proxy.RouteCircuitState(http.MethodGet, "/api/items")
		if !ok || state != "CLOSED" {
			t.Fatalf("unexpected state: (%q, %v)", state, ok)
		}
	}); allocs != 0 {
		t.Fatalf("RouteCircuitState hit allocated %.1f times, want 0", allocs)
	}

	if allocs := testing.AllocsPerRun(100, func() {
		if _, ok := proxy.RouteCircuitState(http.MethodDelete, "/api/items"); ok {
			t.Fatal("expected method miss")
		}
		if _, ok := proxy.RouteCircuitState("get", "/api/items"); ok {
			t.Fatal("expected lowercase method miss")
		}
		if _, ok := proxy.RouteCircuitState(http.MethodGet, "/api/items "); ok {
			t.Fatal("expected trailing-space path miss")
		}
		if _, ok := proxy.RouteCircuitState(http.MethodGet, "/api/missing"); ok {
			t.Fatal("expected path miss")
		}
	}); allocs != 0 {
		t.Fatalf("RouteCircuitState miss allocated %.1f times, want 0", allocs)
	}
}
