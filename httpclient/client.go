// SPDX-License-Identifier: MIT

package httpclient

import (
	"net"
	"net/http"
	"time"

	"github.com/abeta-dev/go-libs/clock"
	"github.com/abeta-dev/go-libs/metrics"
	"go.opentelemetry.io/otel/trace"
)

// DefaultTransport returns a freshly cloned *http.Transport derived from
// http.DefaultTransport with production-hardened dial, TLS handshake, response
// header, idle connection timeouts, and higher per-host connection pooling.
// Modifying the returned transport never mutates http.DefaultTransport.
func DefaultTransport() *http.Transport {
	var tr *http.Transport
	if dt, ok := http.DefaultTransport.(*http.Transport); ok {
		tr = dt.Clone()
	} else {
		tr = &http.Transport{
			Proxy: http.ProxyFromEnvironment,
		}
	}
	tr.DialContext = (&net.Dialer{
		Timeout:   5 * time.Second,
		KeepAlive: 30 * time.Second,
	}).DialContext
	tr.TLSHandshakeTimeout = 5 * time.Second
	tr.ResponseHeaderTimeout = 10 * time.Second
	tr.IdleConnTimeout = 90 * time.Second
	tr.ExpectContinueTimeout = 1 * time.Second
	tr.MaxIdleConns = 100
	tr.MaxIdleConnsPerHost = 20
	tr.ForceAttemptHTTP2 = true
	return tr
}

// New creates an *http.Client configured with the resilient RoundTripper middleware stack.
func New(opts ...Option) *http.Client {
	return &http.Client{
		Transport: NewRoundTripper(opts...),
	}
}

// NewInstrumented creates an *http.Client pre-configured with DefaultTransport,
// optional OpenTelemetry tracing (when tracer != nil), and an optional total
// request timeout (when totalTimeout > 0). Additional opts are applied last and
// may add retries, circuit breakers, rate limits, metrics, or override defaults.
func NewInstrumented(tracer trace.Tracer, totalTimeout time.Duration, opts ...Option) *http.Client {
	allOpts := make([]Option, 0, len(opts)+3)
	allOpts = append(allOpts, WithTransport(DefaultTransport()))
	if tracer != nil {
		allOpts = append(allOpts, WithTelemetry(tracer))
	}
	if totalTimeout > 0 {
		allOpts = append(allOpts, WithTotalTimeout(totalTimeout))
	}
	allOpts = append(allOpts, opts...)
	return New(allOpts...)
}

// NewRoundTripper creates an http.RoundTripper configured with the resilient middleware stack.
func NewRoundTripper(opts ...Option) http.RoundTripper {
	cfg := options{
		transport:           http.DefaultTransport,
		idempotentRetryOnly: true,
		metrics: Metrics{
			Requests: metrics.NoopCounter{},
			Failures: metrics.NoopCounter{},
			Duration: metrics.NoopHistogram{},
		},
	}
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	if cfg.clock == nil {
		cfg.clock = clock.NewReal()
	}
	if cfg.metrics.Requests == nil {
		cfg.metrics.Requests = metrics.NoopCounter{}
	}
	if cfg.metrics.Failures == nil {
		cfg.metrics.Failures = metrics.NoopCounter{}
	}
	if cfg.metrics.Duration == nil {
		cfg.metrics.Duration = metrics.NoopHistogram{}
	}
	if cfg.transport == nil {
		cfg.transport = http.DefaultTransport
	}
	return &resilientTransport{opts: cfg}
}
