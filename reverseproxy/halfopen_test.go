package reverseproxy_test

import (
	"bufio"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/abeta-dev/go-libs/reverseproxy"
)

const halfOpenReset = 50 * time.Millisecond

// slowReset outlasts a probe that runs into the route timeout, so the breaker
// still reads OPEN (not lazily HALF_OPEN again) right after the probe fails.
const slowReset = time.Second

// newHalfOpenProxy returns a proxy for GET /e with a two-failure breaker and a
// counter of error-hook calls, and a client for it.
func newHalfOpenProxy(t *testing.T, upstream http.Handler, timeout, reset time.Duration) (*reverseproxy.Proxy, *httptest.Server, *atomic.Int32) {
	t.Helper()
	up := httptest.NewServer(upstream)
	t.Cleanup(up.Close)
	var hookCalls atomic.Int32
	p, err := reverseproxy.New(reverseproxy.Config{
		BaseURL:             up.URL,
		Routes:              []reverseproxy.Route{{Method: http.MethodGet, Path: "/e", Timeout: timeout}},
		BreakerMaxFailures:  2,
		BreakerResetTimeout: reset,
		OnErrorWithRequest: func(w http.ResponseWriter, _ *http.Request, status int, code, _ string) {
			hookCalls.Add(1)
			w.WriteHeader(status)
			_, _ = w.Write([]byte(code))
		},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	srv := httptest.NewServer(p)
	t.Cleanup(srv.Close)
	return p, srv, &hookCalls
}

// openThenHalfOpen trips the breaker with two failing requests and waits past
// the reset timeout, so the next request to /e is the half-open probe.
func openThenHalfOpen(t *testing.T, p *reverseproxy.Proxy, srv *httptest.Server, reset time.Duration) {
	t.Helper()
	for i := 0; i < 2; i++ {
		resp, err := srv.Client().Get(srv.URL + "/e?fail=1")
		if err != nil {
			t.Fatalf("GET fail: %v", err)
		}
		_ = resp.Body.Close()
	}
	if state, _ := p.RouteCircuitState(http.MethodGet, "/e"); state != "OPEN" {
		t.Fatalf("breaker state = %q, want OPEN", state)
	}
	time.Sleep(reset + 30*time.Millisecond)
}

func failOn(r *http.Request, w http.ResponseWriter) bool {
	if r.URL.Query().Get("fail") == "1" {
		w.WriteHeader(http.StatusInternalServerError)
		return true
	}
	return false
}

func TestProxy_HalfOpen5xxEventStreamProbeReopensAndKeepsTimeout(t *testing.T) {
	t.Parallel()
	p, srv, hooks := newHalfOpenProxy(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if failOn(r, w) {
			return
		}
		// A failing upstream that claims to be an event stream, sends part of
		// its error body, then stalls.
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusBadGateway)
		_, _ = w.Write([]byte("data: upstream broken\n\n"))
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	}), 200*time.Millisecond, slowReset)
	openThenHalfOpen(t, p, srv, slowReset)
	hooksBefore := hooks.Load()

	start := time.Now()
	resp, err := srv.Client().Get(srv.URL + "/e")
	if err != nil {
		t.Fatalf("GET probe: %v", err)
	}
	body := readAll(t, resp)
	if resp.StatusCode != http.StatusBadGateway {
		t.Fatalf("probe status = %d, want 502 forwarded", resp.StatusCode)
	}
	if !strings.Contains(body, "upstream broken") {
		t.Fatalf("probe body = %q, want the upstream error body", body)
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("stalled 5xx event stream held the handler %v; the route timeout should end it", elapsed)
	}
	if hooks.Load() != hooksBefore {
		t.Fatal("a forwarded upstream 5xx must not call the error hook")
	}
	if state, _ := p.RouteCircuitState(http.MethodGet, "/e"); state != "OPEN" {
		t.Fatalf("breaker state after failed probe = %q, want OPEN", state)
	}
}

func TestProxy_HalfOpenProbeTimeoutBeforeHeadersReturns504AndReopens(t *testing.T) {
	t.Parallel()
	p, srv, _ := newHalfOpenProxy(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if failOn(r, w) {
			return
		}
		<-r.Context().Done() // never sends headers
	}), 100*time.Millisecond, slowReset)
	openThenHalfOpen(t, p, srv, slowReset)

	resp, err := srv.Client().Get(srv.URL + "/e")
	if err != nil {
		t.Fatalf("GET probe: %v", err)
	}
	body := readAll(t, resp)
	if resp.StatusCode != http.StatusGatewayTimeout || body != "UPSTREAM_TIMEOUT" {
		t.Fatalf("probe = %d %q, want 504 UPSTREAM_TIMEOUT", resp.StatusCode, body)
	}
	if state, _ := p.RouteCircuitState(http.MethodGet, "/e"); state != "OPEN" {
		t.Fatalf("breaker state after timed-out probe = %q, want OPEN", state)
	}
}

func TestProxy_RequestDuringHalfOpenProbeBeforeHeadersGets503(t *testing.T) {
	t.Parallel()
	release := make(chan struct{})
	arrived := make(chan struct{}, 1)
	p, srv, _ := newHalfOpenProxy(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if failOn(r, w) {
			return
		}
		arrived <- struct{}{}
		select {
		case <-release:
		case <-r.Context().Done():
			return
		}
		w.WriteHeader(http.StatusOK)
	}), 5*time.Second, halfOpenReset)
	openThenHalfOpen(t, p, srv, halfOpenReset)

	probeDone := make(chan int, 1)
	go func() {
		resp, err := srv.Client().Get(srv.URL + "/e")
		if err != nil {
			probeDone <- -1
			return
		}
		_ = resp.Body.Close()
		probeDone <- resp.StatusCode
	}()
	<-arrived // the probe is in flight, waiting for headers

	resp, err := srv.Client().Get(srv.URL + "/e")
	if err != nil {
		t.Fatalf("GET during probe: %v", err)
	}
	body := readAll(t, resp)
	if resp.StatusCode != http.StatusServiceUnavailable || body != "CIRCUIT_OPEN" {
		t.Fatalf("request during probe = %d %q, want 503 CIRCUIT_OPEN", resp.StatusCode, body)
	}

	close(release)
	if code := <-probeDone; code != http.StatusOK {
		t.Fatalf("probe status = %d, want 200", code)
	}
	if state, _ := p.RouteCircuitState(http.MethodGet, "/e"); state != "CLOSED" {
		t.Fatalf("breaker state after successful probe = %q, want CLOSED", state)
	}
}

func TestProxy_HalfOpenProbeClientCancelReleasesSlot(t *testing.T) {
	t.Parallel()
	var block atomic.Bool
	block.Store(true)
	arrived := make(chan struct{}, 1)
	p, srv, _ := newHalfOpenProxy(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if failOn(r, w) {
			return
		}
		if block.Load() {
			arrived <- struct{}{}
			<-r.Context().Done()
			return
		}
		w.WriteHeader(http.StatusOK)
	}), 5*time.Second, halfOpenReset)
	openThenHalfOpen(t, p, srv, halfOpenReset)

	ctx, cancel := context.WithCancel(context.Background())
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+"/e", nil)
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	probeDone := make(chan struct{})
	go func() {
		defer close(probeDone)
		if resp, doErr := srv.Client().Do(req); doErr == nil {
			_ = resp.Body.Close()
		}
	}()
	<-arrived
	cancel()
	<-probeDone
	block.Store(false)

	// The canceled probe must not leave the half-open slot taken: a later
	// request must reach the upstream rather than get 503 forever.
	deadline := time.Now().Add(2 * time.Second)
	for {
		resp, err := srv.Client().Get(srv.URL + "/e")
		if err != nil {
			t.Fatalf("GET after cancel: %v", err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode == http.StatusOK {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("requests after a canceled probe still get %d; the probe slot was not released", resp.StatusCode)
		}
		time.Sleep(halfOpenReset)
	}
}

func readAll(t *testing.T, resp *http.Response) string {
	t.Helper()
	defer func() { _ = resp.Body.Close() }()
	var sb strings.Builder
	sc := bufio.NewScanner(resp.Body)
	for sc.Scan() {
		sb.WriteString(sc.Text())
		sb.WriteString("\n")
	}
	return strings.TrimSpace(sb.String())
}
