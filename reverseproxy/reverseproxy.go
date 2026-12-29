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
	// ErrInvalidHeader is returned by New when StaticHeaders or DefaultHeaders
	// contains control characters (CR, LF, NUL), targets Host or a hop-by-hop
	// header, or specifies duplicate canonical keys.
	ErrInvalidHeader = errors.New("reverseproxy: invalid header configuration")

	errUpstream5xx = errors.New("reverseproxy: upstream 5xx response")
	// errUpstreamTimeout is the cancel cause when a route timeout fires; it wraps
	// context.DeadlineExceeded so handleExecError maps it to 504.
	errUpstreamTimeout = fmt.Errorf("reverseproxy: upstream timeout: %w", context.DeadlineExceeded)
)

// hopByHopHeaderSet are connection-scoped (RFC 9110 section 7.6.1) and never
// forwarded from the upstream response or allowed in StaticHeaders/DefaultHeaders.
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
	BaseURL        string
	Routes         []Route
	AllowedHeaders []string
	StaticHeaders  map[string]string
	// DefaultHeaders sets forwarded request headers only when the outbound request
	// does not already have any non-blank value for the canonical header key.
	// StaticHeaders always take precedence over DefaultHeaders and client headers.
	DefaultHeaders      map[string]string
	DefaultTimeout      time.Duration
	DefaultMaxBodyBytes int64
	BreakerMaxFailures  int
	BreakerResetTimeout time.Duration
	HTTPClient          *http.Client
	OnError             func(w http.ResponseWriter, status int, code, msg string)
	// OnErrorWithRequest is an optional request-aware error hook invoked instead
	// of OnError and the default JSON error writer when non-nil.
	OnErrorWithRequest func(w http.ResponseWriter, r *http.Request, status int, code, msg string)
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
	defaultHeaders map[string]string
	client         *http.Client
	onError        func(w http.ResponseWriter, r *http.Request, status int, code, msg string)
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
	staticHeaders, err := copyHeaders(cfg.StaticHeaders)
	if err != nil {
		return nil, err
	}
	defaultHeaders, err := copyHeaders(cfg.DefaultHeaders)
	if err != nil {
		return nil, err
	}

	client := cfg.HTTPClient
	if client == nil {
		client = &http.Client{}
	}

	return &Proxy{
		baseURL:        baseURL,
		routesByPath:   routesByPath,
		allowedHeaders: normalizeAllowedHeaders(cfg.AllowedHeaders),
		staticHeaders:  staticHeaders,
		defaultHeaders: defaultHeaders,
		client:         client,
		onError:        resolveErrorHandler(cfg.OnErrorWithRequest, cfg.OnError),
	}, nil
}

func resolveErrorHandler(
	withReq func(w http.ResponseWriter, r *http.Request, status int, code, msg string),
	legacy func(w http.ResponseWriter, status int, code, msg string),
) func(w http.ResponseWriter, r *http.Request, status int, code, msg string) {
	if withReq != nil {
		return withReq
	}
	if legacy != nil {
		return func(w http.ResponseWriter, _ *http.Request, status int, code, msg string) {
			legacy(w, status, code, msg)
		}
	}
	return defaultErrorHandler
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

func hasHeaderControl(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] == '\r' || s[i] == '\n' || s[i] == 0 {
			return true
		}
	}
	return false
}

func isForbiddenConfiguredHeader(canon string) bool {
	if canon == "Host" {
		return true
	}
	_, hop := hopByHopHeaderSet[canon]
	return hop
}

func copyHeaders(in map[string]string) (map[string]string, error) {
	if len(in) == 0 {
		return nil, nil
	}
	out := make(map[string]string, len(in))
	for k, v := range in {
		if hasHeaderControl(k) || hasHeaderControl(v) {
			return nil, fmt.Errorf("%w: control character in header", ErrInvalidHeader)
		}
		trimmed := strings.TrimSpace(k)
		if trimmed == "" {
			continue
		}
		canon := http.CanonicalHeaderKey(trimmed)
		if isForbiddenConfiguredHeader(canon) {
			return nil, fmt.Errorf("%w: forbidden header %q", ErrInvalidHeader, canon)
		}
		if _, exists := out[canon]; exists {
			return nil, fmt.Errorf("%w: duplicate canonical header %q", ErrInvalidHeader, canon)
		}
		out[canon] = v
	}
	if len(out) == 0 {
		return nil, nil
	}
	return out, nil
}

// ServeHTTP validates the request against the configured route allowlist,
// enforces body size limits, executes the upstream request behind the route's
// circuit breaker with strict header allowlisting, and streams the response.
func (p *Proxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	entry, ok := p.routesByPath[r.URL.Path]
	if !ok {
		p.onError(w, r, http.StatusNotFound, "ROUTE_NOT_FOUND", "route is not allowlisted")
		return
	}
	rt, ok := entry.methods[r.Method]
	if !ok {
		w.Header().Set("Allow", entry.allowHeader)
		p.onError(w, r, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "method not allowed for route")
		return
	}

	body, status, code, msg := readBoundedBody(r.Body, rt.maxBodyBytes)
	if status != 0 {
		p.onError(w, r, status, code, msg)
		return
	}

	targetURL := p.baseURL + r.URL.Path
	if r.URL.RawQuery != "" {
		targetURL += "?" + r.URL.RawQuery
	}

	// The breaker guards only the upstream round trip up to the response
	// headers. Copying the body happens after Execute returns, so a long-lived
	// response (an SSE stream in particular) never holds the half-open probe
	// slot and never blocks every other request to the route.
	var ex *upstreamExchange
	execErr := rt.breaker.Execute(r.Context(), func() error {
		var err error
		ex, err = p.roundTrip(r, rt, targetURL, body)
		if err != nil {
			return err
		}
		if ex.resp.StatusCode >= http.StatusInternalServerError {
			return errUpstream5xx
		}
		return nil
	})
	if ex != nil {
		defer ex.close()
		writeUpstreamResponse(w, ex.resp)
		return
	}
	p.handleExecError(w, r, execErr)
}

// upstreamExchange is an upstream response whose headers have arrived and whose
// body is still to be copied, with the route-timeout timer and context that
// bound it.
type upstreamExchange struct {
	resp   *http.Response
	cancel context.CancelCauseFunc
	timer  *time.Timer
}

func (x *upstreamExchange) close() {
	x.timer.Stop()
	_ = x.resp.Body.Close()
	x.cancel(nil)
}

// CircuitStates returns a snapshot map keyed by "METHOD /path" to the current
// circuit breaker state string ("CLOSED", "OPEN", or "HALF_OPEN") for every
// configured allowlisted route. It returns nil when p is nil.
func (p *Proxy) CircuitStates() map[string]string {
	if p == nil {
		return nil
	}
	states := make(map[string]string)
	for path, entry := range p.routesByPath {
		for method, rt := range entry.methods {
			states[method+" "+path] = rt.breaker.State().String()
		}
	}
	return states
}

// RouteCircuitState returns the current circuit breaker state string ("CLOSED",
// "OPEN", or "HALF_OPEN") for a single configured (method, path) route without
// allocating. Lookup matches ServeHTTP verbatim (exact case-sensitive method
// and exact path, with no trimming or case folding) and returns ("", false)
// when p is nil or the route is not configured.
func (p *Proxy) RouteCircuitState(method, path string) (string, bool) {
	if p == nil {
		return "", false
	}
	entry, ok := p.routesByPath[path]
	if !ok {
		return "", false
	}
	rt, ok := entry.methods[method]
	if !ok || rt == nil || rt.breaker == nil {
		return "", false
	}
	return rt.breaker.State().String(), true
}

// roundTrip sends the upstream request and returns once the response headers
// have arrived. The route timeout covers the whole exchange: on success the
// caller owns the returned exchange and must close it after copying the body.
func (p *Proxy) roundTrip(
	r *http.Request,
	rt *compiledRoute,
	targetURL string,
	body []byte,
) (*upstreamExchange, error) {
	upCtx, cancel := context.WithCancelCause(r.Context())
	timer := time.AfterFunc(rt.timeout, func() { cancel(errUpstreamTimeout) })
	fail := func(err error) (*upstreamExchange, error) {
		timer.Stop()
		cancel(nil)
		return nil, err
	}

	upReq, err := http.NewRequestWithContext(upCtx, r.Method, targetURL, bytes.NewReader(body)) //nolint:gosec // G704: BaseURL and routes are operator-configured allowlists
	if err != nil {
		return fail(err)
	}
	p.applyHeaders(upReq.Header, r.Header)

	resp, err := p.client.Do(upReq) //nolint:gosec,bodyclose // G704: BaseURL and routes are operator-configured allowlists; body is closed by upstreamExchange.close
	if err != nil {
		if cause := context.Cause(upCtx); errors.Is(cause, errUpstreamTimeout) {
			return fail(cause)
		}
		return fail(err)
	}
	// A successful event stream may legitimately stay open far longer than the
	// route timeout: once its headers have arrived, only client disconnect ends
	// it. Stop the timer here, before the breaker records the outcome, so it
	// can't fire in between. An error status keeps the timer even with an
	// event-stream content type (EventSource only opens a stream on success), so
	// a failing upstream that stalls its error body can't pin the handler.
	if resp.StatusCode < http.StatusInternalServerError && isEventStream(resp.Header.Get("Content-Type")) {
		timer.Stop()
	}
	return &upstreamExchange{resp: resp, cancel: cancel, timer: timer}, nil
}

func hasHeaderValue(dst http.Header, canonicalKey string) bool {
	for _, val := range dst[canonicalKey] {
		if strings.TrimSpace(val) != "" {
			return true
		}
	}
	return false
}

func (p *Proxy) applyHeaders(dst, src http.Header) {
	for _, key := range p.allowedHeaders {
		for _, val := range src.Values(key) {
			dst.Add(key, val)
		}
	}
	for k, v := range p.defaultHeaders {
		if !hasHeaderValue(dst, k) {
			dst.Set(k, v)
		}
	}
	for k, v := range p.staticHeaders {
		dst.Set(k, v)
	}
}

// handleExecError maps a failure that produced no upstream response (an open
// circuit, a timeout before headers, or a transport error) to an error reply.
func (p *Proxy) handleExecError(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, circuitbreaker.ErrCircuitOpen) {
		p.onError(w, r, http.StatusServiceUnavailable, "CIRCUIT_OPEN", "upstream circuit breaker is open")
		return
	}
	if errors.Is(err, context.DeadlineExceeded) {
		p.onError(w, r, http.StatusGatewayTimeout, "UPSTREAM_TIMEOUT", "upstream request timed out")
		return
	}
	p.onError(w, r, http.StatusBadGateway, "UPSTREAM_ERROR", "upstream request failed")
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
		if _, drop := hopByHopHeaderSet[canon]; drop || canon == "Content-Length" {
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

func defaultErrorHandler(w http.ResponseWriter, _ *http.Request, status int, code, msg string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{
		"error": msg,
		"code":  code,
	})
}
