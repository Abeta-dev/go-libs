// SPDX-License-Identifier: MIT

package reverseproxy_test

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/abeta-dev/go-libs/reverseproxy"
)

func TestProxy_ForwardsResponseHeadersExceptHopByHop(t *testing.T) {
	t.Parallel()

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		h := w.Header()
		h.Add("Set-Cookie", "session=abc; HttpOnly")
		h.Add("Set-Cookie", "theme=dark")
		h.Set("Location", "/api/items/42")
		h.Set("Cache-Control", "private, max-age=60")
		h.Set("ETag", `"v1"`)
		h.Set("Connection", "X-Internal-Hop")
		h.Set("X-Internal-Hop", "secret")
		h.Set("Keep-Alive", "timeout=5")
		h.Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"id":42}`))
	}))
	t.Cleanup(upstream.Close)

	p, err := reverseproxy.New(reverseproxy.Config{
		BaseURL: upstream.URL,
		Routes:  []reverseproxy.Route{{Method: http.MethodPost, Path: "/api/items"}},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	rec := httptest.NewRecorder()
	p.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/items", strings.NewReader("{}")))

	if rec.Code != http.StatusCreated || rec.Body.String() != `{"id":42}` {
		t.Fatalf("unexpected response %d %q", rec.Code, rec.Body.String())
	}
	got := rec.Header()
	if cookies := got.Values("Set-Cookie"); len(cookies) != 2 {
		t.Errorf("expected both Set-Cookie headers, got %q", cookies)
	}
	for k, want := range map[string]string{
		"Location": "/api/items/42", "Cache-Control": "private, max-age=60", "Etag": `"v1"`, "Content-Type": "application/json",
	} {
		if got.Get(k) != want {
			t.Errorf("%s = %q, want %q", k, got.Get(k), want)
		}
	}
	for _, k := range []string{"Connection", "X-Internal-Hop", "Keep-Alive"} {
		if v := got.Get(k); v != "" {
			t.Errorf("hop-by-hop header %s leaked: %q", k, v)
		}
	}
}

func TestProxy_SSEOutlivesRouteTimeout(t *testing.T) {
	t.Parallel()

	const events = 6
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		flusher := w.(http.Flusher)
		flusher.Flush()
		for i := 0; i < events; i++ {
			select {
			case <-time.After(30 * time.Millisecond):
			case <-r.Context().Done():
				return
			}
			_, _ = w.Write([]byte("data: tick\n\n"))
			flusher.Flush()
		}
	}))
	t.Cleanup(upstream.Close)

	p, err := reverseproxy.New(reverseproxy.Config{
		BaseURL: upstream.URL,
		// 6 events x 30ms = 180ms, well past the 50ms route timeout.
		Routes: []reverseproxy.Route{{Method: http.MethodGet, Path: "/events", Timeout: 50 * time.Millisecond}},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	srv := httptest.NewServer(p)
	t.Cleanup(srv.Close)

	resp, err := http.Get(srv.URL + "/events") //nolint:noctx // test server
	if err != nil {
		t.Fatalf("GET: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(resp.Body)
	if n := strings.Count(string(body), "data: tick"); n != events {
		t.Fatalf("expected %d SSE events through the proxy, got %d (%q)", events, n, body)
	}
}

func TestProxy_RouteTimeoutStillAppliesBeforeHeaders(t *testing.T) {
	t.Parallel()

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-time.After(500 * time.Millisecond):
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
		case <-r.Context().Done():
		}
	}))
	t.Cleanup(upstream.Close)

	p, err := reverseproxy.New(reverseproxy.Config{
		BaseURL: upstream.URL,
		Routes:  []reverseproxy.Route{{Method: http.MethodGet, Path: "/events", Timeout: 30 * time.Millisecond}},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	rec := httptest.NewRecorder()
	p.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/events", nil))
	if rec.Code != http.StatusGatewayTimeout {
		t.Fatalf("expected 504 when headers never arrive, got %d", rec.Code)
	}
}

func TestProxy_LookalikeEventStreamMediaTypeStillEnforcesTimeout(t *testing.T) {
	t.Parallel()

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream-custom")
		w.WriteHeader(http.StatusOK)
		flusher := w.(http.Flusher)
		_, _ = w.Write([]byte("chunk1"))
		flusher.Flush()
		select {
		case <-time.After(300 * time.Millisecond):
			_, _ = w.Write([]byte("chunk2"))
		case <-r.Context().Done():
		}
	}))
	t.Cleanup(upstream.Close)

	p, err := reverseproxy.New(reverseproxy.Config{
		BaseURL: upstream.URL,
		Routes:  []reverseproxy.Route{{Method: http.MethodGet, Path: "/custom", Timeout: 40 * time.Millisecond}},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	rec := httptest.NewRecorder()
	p.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/custom", nil))
	if strings.Contains(rec.Body.String(), "chunk2") {
		t.Fatalf("expected lookalike media type to remain bounded by route timeout, got %q", rec.Body.String())
	}
	if rec.Header().Get("X-Accel-Buffering") != "" {
		t.Fatalf("lookalike media type must not get SSE headers, got %q", rec.Header().Get("X-Accel-Buffering"))
	}
}

// An SSE stream that happens to be the half-open probe must release the probe
// slot once its headers arrive; otherwise every other request to the route is
// rejected with CIRCUIT_OPEN for as long as the stream stays open.
func TestProxy_SSEHalfOpenProbeDoesNotBlockRoute(t *testing.T) {
	t.Parallel()

	sendNext := make(chan struct{})
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Query().Get("fail") == "1":
			w.WriteHeader(http.StatusInternalServerError)
		case r.URL.Query().Get("sse") == "1":
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			w.(http.Flusher).Flush()
			select {
			case <-sendNext:
				_, _ = w.Write([]byte("data: after\n\n"))
				w.(http.Flusher).Flush()
			case <-r.Context().Done():
				return
			}
			<-r.Context().Done()
		default:
			w.WriteHeader(http.StatusOK)
		}
	}))
	t.Cleanup(upstream.Close)

	p, err := reverseproxy.New(reverseproxy.Config{
		BaseURL:             upstream.URL,
		Routes:              []reverseproxy.Route{{Method: http.MethodGet, Path: "/e", Timeout: time.Second}},
		BreakerMaxFailures:  2,
		BreakerResetTimeout: 50 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	srv := httptest.NewServer(p)
	t.Cleanup(srv.Close)

	for i := 0; i < 2; i++ {
		resp, err := srv.Client().Get(srv.URL + "/e?fail=1") //nolint:noctx // test server
		if err != nil {
			t.Fatalf("GET fail: %v", err)
		}
		_ = resp.Body.Close()
	}
	if state, _ := p.RouteCircuitState(http.MethodGet, "/e"); state != "OPEN" {
		t.Fatalf("breaker state = %q, want OPEN", state)
	}
	time.Sleep(80 * time.Millisecond) // past the reset timeout: next request is the probe

	stream, err := srv.Client().Get(srv.URL + "/e?sse=1") //nolint:noctx // test server
	if err != nil {
		t.Fatalf("GET sse: %v", err)
	}
	defer func() { _ = stream.Body.Close() }()
	if stream.StatusCode != http.StatusOK {
		t.Fatalf("SSE probe status = %d, want 200", stream.StatusCode)
	}

	resp, err := srv.Client().Get(srv.URL + "/e") //nolint:noctx // test server
	if err != nil {
		t.Fatalf("GET while stream open: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("request while SSE probe stream is open got %d, want 200", resp.StatusCode)
	}
	if state, _ := p.RouteCircuitState(http.MethodGet, "/e"); state != "CLOSED" {
		t.Fatalf("breaker state after successful SSE probe = %q, want CLOSED", state)
	}

	// The stream is still live after the other request: an event sent now
	// arrives through the proxy.
	close(sendNext)
	got := make(chan string, 1)
	go func() {
		buf := make([]byte, 64)
		n, _ := stream.Body.Read(buf)
		got <- string(buf[:n])
	}()
	select {
	case line := <-got:
		if !strings.Contains(line, "data: after") {
			t.Fatalf("SSE event after concurrent request = %q, want %q", line, "data: after")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no SSE event arrived after the concurrent request; the stream was cut")
	}
}
