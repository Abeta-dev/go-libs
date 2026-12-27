// SPDX-License-Identifier: MIT

package reverseproxy

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/abeta-dev/go-libs/circuitbreaker"
)

const (
	// DefaultTimeout is the fallback per-route upstream request timeout.
	DefaultTimeout = 30 * time.Second
	// DefaultMaxBodyBytes is the fallback per-route inbound request body limit (1 MiB).
	DefaultMaxBodyBytes int64 = 1 << 20
	// DefaultBreakerMaxFailures is the fallback consecutive failure threshold per route.
	DefaultBreakerMaxFailures = 5
	// DefaultBreakerResetTimeout is the fallback open-circuit reset interval per route.
	DefaultBreakerResetTimeout = 30 * time.Second
)

var (
	// ErrInvalidBaseURL is returned by New when Config.BaseURL is missing or not http/https.
	ErrInvalidBaseURL = errors.New("reverseproxy: invalid base URL")
	// ErrNoRoutes is returned by New when Config.Routes is empty.
	ErrNoRoutes = errors.New("reverseproxy: at least one route is required")
	// ErrInvalidRoute is returned by New when a route has an empty method or invalid path.
	ErrInvalidRoute = errors.New("reverseproxy: route requires non-empty method and leading-slash path")

	errUpstream5xx = errors.New("reverseproxy: upstream 5xx response")
	// errUpstreamTimeout is the cancel cause when a route timeout fires; it wraps
	// context.DeadlineExceeded so handleExecError maps it to 504.
	errUpstreamTimeout = fmt.Errorf("reverseproxy: upstream timeout: %w", context.DeadlineExceeded)
)

// hopByHopHeaderSet are connection-scoped (RFC 9110 section 7.6.1) and never forwarded
// from the upstream response. Content-Length is recomputed by net/http.
var hopByHopHeaderSet = map[string]struct{}{
	"Connection":          {},
	"Keep-Alive":          {},
	"Proxy-Authenticate":  {},
	"Proxy-Authorization": {},
	"Proxy-Connection":    {},
	"Te":                  {},
	"Trailer":             {},
	"Transfer-Encoding":   {},
	"Upgrade":             {},
	"Content-Length":      {},
}

// Route defines a single allowlisted (Method, Path) proxy target with optional
// per-route timeout and body-size bounds. Timeout bounds the whole exchange for
// ordinary responses; for text/event-stream responses it bounds only the wait for
// the response headers, so long-lived SSE streams are not cut off.
type Route struct {
	Method       string
	Path         string
	Timeout      time.Duration
	MaxBodyBytes int64
}

// Config configures a Proxy instance.
type Config struct {
	BaseURL             string
	Routes              []Route
	AllowedHeaders      []string
	StaticHeaders       map[string]string
	DefaultTimeout      time.Duration
	DefaultMaxBodyBytes int64
	BreakerMaxFailures  int
	BreakerResetTimeout time.Duration
	HTTPClient          *http.Client
	OnError             func(w http.ResponseWriter, status int, code, msg string)
}

type compiledRoute struct {
	timeout      time.Duration
	maxBodyBytes int64
	breaker      circuitbreaker.Breaker
}

type pathRoutes struct {
	methods     map[string]*compiledRoute
	allowHeader string
}

// Proxy is an allowlisted HTTP reverse proxy guarded by per-route circuit breakers,
// request body size limits, and explicit header allowlisting.
type Proxy struct {
	baseURL        string
	routesByPath   map[string]*pathRoutes
	allowedHeaders []string
	staticHeaders  map[string]string
	client         *http.Client
	onError        func(w http.ResponseWriter, status int, code, msg string)
}

// New validates cfg and constructs a Proxy ready to serve HTTP requests.
func New(cfg Config) (*Proxy, error) {
	baseURL, err := parseBaseURL(cfg.BaseURL)
	if err != nil {
		return nil, err
	}
	if len(cfg.Routes) == 0 {
		return nil, ErrNoRoutes
	}

	defTimeout := cfg.DefaultTimeout
	if defTimeout <= 0 {
		defTimeout = DefaultTimeout
	}
	defMaxBody := cfg.DefaultMaxBodyBytes
	if defMaxBody <= 0 {
		defMaxBody = DefaultMaxBodyBytes
	}
	maxFailures := cfg.BreakerMaxFailures
	if maxFailures <= 0 {
		maxFailures = DefaultBreakerMaxFailures
	}
	resetTimeout := cfg.BreakerResetTimeout
	if resetTimeout <= 0 {
		resetTimeout = DefaultBreakerResetTimeout
	}

	routesByPath, err := compileRoutes(cfg.Routes, defTimeout, defMaxBody, maxFailures, resetTimeout)
	if err != nil {
		return nil, err
	}

	client := cfg.HTTPClient
	if client == nil {
		client = &http.Client{}
	}
	onError := cfg.OnError
	if onError == nil {
		onError = defaultErrorHandler
	}

	return &Proxy{
		baseURL:        baseURL,
		routesByPath:   routesByPath,
		allowedHeaders: normalizeAllowedHeaders(cfg.AllowedHeaders),
		staticHeaders:  copyStaticHeaders(cfg.StaticHeaders),
		client:         client,
		onError:        onError,
	}, nil
}

func parseBaseURL(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") {
		return "", ErrInvalidBaseURL
	}
	return strings.TrimRight(trimmed, "/"), nil
}

func compileRoutes(
	routes []Route,
	defTimeout time.Duration,
	defMaxBody int64,
	maxFailures int,
	resetTimeout time.Duration,
) (map[string]*pathRoutes, error) {
	byPath := make(map[string]*pathRoutes, len(routes))
	for _, rt := range routes {
		method := strings.ToUpper(strings.TrimSpace(rt.Method))
		path := strings.TrimSpace(rt.Path)
		if method == "" || path == "" || !strings.HasPrefix(path, "/") {
			return nil, ErrInvalidRoute
		}

		timeout := rt.Timeout
		if timeout <= 0 {
			timeout = defTimeout
		}
		maxBody := rt.MaxBodyBytes
		if maxBody <= 0 {
			maxBody = defMaxBody
		}

		entry, ok := byPath[path]
		if !ok {
			entry = &pathRoutes{methods: make(map[string]*compiledRoute)}
			byPath[path] = entry
		}
		entry.methods[method] = &compiledRoute{
			timeout:      timeout,
			maxBodyBytes: maxBody,
			breaker:      circuitbreaker.NewConsecutiveBreaker(maxFailures, resetTimeout),
		}
	}

	for _, entry := range byPath {
		methods := make([]string, 0, len(entry.methods))
		for m := range entry.methods {
			methods = append(methods, m)
		}
		slices.Sort(methods)
		entry.allowHeader = strings.Join(methods, ", ")
	}
	return byPath, nil
}

func normalizeAllowedHeaders(headers []string) []string {
	seen := make(map[string]struct{}, len(headers))
	out := make([]string, 0, len(headers))
	for _, h := range headers {
		trimmed := strings.TrimSpace(h)
		if trimmed == "" {
			continue
		}
		canon := http.CanonicalHeaderKey(trimmed)
		if _, dup := seen[canon]; dup {
			continue
		}
		seen[canon] = struct{}{}
		out = append(out, canon)
	}
	return out
}

func copyStaticHeaders(in map[string]string) map[string]string {
	out := make(map[string]string, len(in))
	for k, v := range in {
		if trimmed := strings.TrimSpace(k); trimmed != "" {
			out[http.CanonicalHeaderKey(trimmed)] = v
		}
	}
	return out
}

// ServeHTTP validates the request against the configured route allowlist,
// enforces body size limits, executes the upstream request behind the route's
// circuit breaker with strict header allowlisting, and streams the response.
func (p *Proxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	entry, ok := p.routesByPath[r.URL.Path]
	if !ok {
		p.onError(w, http.StatusNotFound, "ROUTE_NOT_FOUND", "route is not allowlisted")
		return
	}
	rt, ok := entry.methods[r.Method]
	if !ok {
		w.Header().Set("Allow", entry.allowHeader)
		p.onError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "method not allowed for route")
		return
	}

	body, status, code, msg := readBoundedBody(r.Body, rt.maxBodyBytes)
	if status != 0 {
		p.onError(w, status, code, msg)
		return
	}

	targetURL := p.baseURL + r.URL.Path
	if r.URL.RawQuery != "" {
		targetURL += "?" + r.URL.RawQuery
	}

	execErr := rt.breaker.Execute(r.Context(), func() error {
		return p.forward(r, w, rt, targetURL, body)
	})
	p.handleExecError(w, execErr)
}

// CircuitStates returns a snapshot map keyed by "METHOD /path" to the current
// circuit breaker state string ("CLOSED", "OPEN", or "HALF_OPEN") for every
// configured allowlisted route.
func (p *Proxy) CircuitStates() map[string]string {
	states := make(map[string]string)
	for path, entry := range p.routesByPath {
		for method, rt := range entry.methods {
			states[method+" "+path] = rt.breaker.State().String()
		}
	}
	return states
}

func (p *Proxy) forward(
	r *http.Request,
	w http.ResponseWriter,
	rt *compiledRoute,
	targetURL string,
	body []byte,
) error {
	upCtx, cancel := context.WithCancelCause(r.Context())
	defer cancel(nil)
	timer := time.AfterFunc(rt.timeout, func() { cancel(errUpstreamTimeout) })
	defer timer.Stop()

	upReq, err := http.NewRequestWithContext(upCtx, r.Method, targetURL, bytes.NewReader(body)) //nolint:gosec // G704: BaseURL and routes are operator-configured allowlists
	if err != nil {
		return err
	}
	p.applyHeaders(upReq.Header, r.Header)

	resp, err := p.client.Do(upReq) //nolint:gosec // G704: BaseURL and routes are operator-configured allowlists
	if err != nil {
		if cause := context.Cause(upCtx); errors.Is(cause, errUpstreamTimeout) {
			return cause
		}
		return err
	}
	defer func() { _ = resp.Body.Close() }()

	// An event stream may legitimately stay open far longer than the route timeout:
	// once its headers have arrived, only client disconnect ends it.
	if isEventStream(resp.Header.Get("Content-Type")) {
		timer.Stop()
	}
	writeUpstreamResponse(w, resp)
	if resp.StatusCode >= http.StatusInternalServerError {
		return errUpstream5xx
	}
	return nil
}

func (p *Proxy) applyHeaders(dst, src http.Header) {
	for _, key := range p.allowedHeaders {
		for _, val := range src.Values(key) {
			dst.Add(key, val)
		}
	}
	for k, v := range p.staticHeaders {
		dst.Set(k, v)
	}
}

func (p *Proxy) handleExecError(w http.ResponseWriter, err error) {
	if err == nil || errors.Is(err, errUpstream5xx) {
		return
	}
	if errors.Is(err, circuitbreaker.ErrCircuitOpen) {
		p.onError(w, http.StatusServiceUnavailable, "CIRCUIT_OPEN", "upstream circuit breaker is open")
		return
	}
	if errors.Is(err, context.DeadlineExceeded) {
		p.onError(w, http.StatusGatewayTimeout, "UPSTREAM_TIMEOUT", "upstream request timed out")
		return
	}
	p.onError(w, http.StatusBadGateway, "UPSTREAM_ERROR", "upstream request failed")
}

func readBoundedBody(body io.ReadCloser, maxBytes int64) (data []byte, status int, code, msg string) {
	if body == nil {
		return nil, 0, "", ""
	}
	data, err := io.ReadAll(io.LimitReader(body, maxBytes+1))
	_ = body.Close()
	if err != nil {
		return nil, http.StatusBadRequest, "BODY_READ_ERROR", "failed to read request body"
	}
	if int64(len(data)) > maxBytes {
		return nil, http.StatusRequestEntityTooLarge, "BODY_TOO_LARGE", "request body exceeds route limit"
	}
	return data, 0, "", ""
}

func isEventStream(contentType string) bool {
	mediaType, _, _ := strings.Cut(contentType, ";")
	return strings.EqualFold(strings.TrimSpace(mediaType), "text/event-stream")
}

// copyResponseHeaders forwards upstream response headers (Set-Cookie, Location,
// Cache-Control, ETag, ...) except hop-by-hop headers and any header named in the
// upstream Connection header.
func copyResponseHeaders(dst, src http.Header) {
	var connSkip map[string]struct{}
	for _, v := range src.Values("Connection") {
		for name := range strings.SplitSeq(v, ",") {
			if name = strings.TrimSpace(name); name != "" {
				if connSkip == nil {
					connSkip = make(map[string]struct{}, 4)
				}
				connSkip[http.CanonicalHeaderKey(name)] = struct{}{}
			}
		}
	}
	for k, vv := range src {
		canon := http.CanonicalHeaderKey(k)
		if _, drop := hopByHopHeaderSet[canon]; drop {
			continue
		}
		if _, drop := connSkip[canon]; drop {
			continue
		}
		for _, v := range vv {
			dst.Add(k, v)
		}
	}
}

func writeUpstreamResponse(w http.ResponseWriter, resp *http.Response) {
	copyResponseHeaders(w.Header(), resp.Header)
	if isEventStream(resp.Header.Get("Content-Type")) {
		w.Header().Set("Cache-Control", "no-cache, no-transform")
		w.Header().Set("X-Accel-Buffering", "no")
		w.WriteHeader(resp.StatusCode)
		streamWithFlush(w, resp.Body)
		return
	}
	w.WriteHeader(resp.StatusCode)
	_, _ = io.Copy(w, resp.Body)
}

func streamWithFlush(w http.ResponseWriter, src io.Reader) {
	rc := http.NewResponseController(w)
	_ = rc.Flush()
	buf := make([]byte, 4096)
	for {
		n, err := src.Read(buf)
		if n > 0 {
			if _, werr := w.Write(buf[:n]); werr != nil { //nolint:gosec // G705: transparent reverse proxy forwarding upstream SSE stream bytes
				return
			}
			_ = rc.Flush()
		}
		if err != nil {
			return
		}
	}
}

func defaultErrorHandler(w http.ResponseWriter, status int, code, msg string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{
		"error": msg,
		"code":  code,
	})
}
