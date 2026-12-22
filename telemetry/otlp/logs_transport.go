// SPDX-License-Identifier: MIT

package otlp

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"math/rand/v2"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

func buildLogHTTPClient(hs httpSettings) (client *http.Client, ownsClient bool) {
	if hs.httpClient != nil {
		return hs.httpClient, false
	}
	tr := &http.Transport{
		Proxy: http.ProxyFromEnvironment,
		DialContext: (&net.Dialer{
			Timeout:   30 * time.Second,
			KeepAlive: 30 * time.Second,
		}).DialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          100,
		MaxIdleConnsPerHost:   10,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
	}
	if hs.tlsConfig != nil {
		tr.TLSClientConfig = hs.tlsConfig.Clone()
	}
	return &http.Client{
		Timeout:       hs.timeout,
		Transport:     tr,
		CheckRedirect: disableLogRedirects,
	}, true
}

// disableLogRedirects refuses automatic HTTP redirects on exporter-owned clients so a
// 307/308 redirect can neither downgrade https:// to cleartext http:// nor replay custom
// auth headers to an unintended destination.
func disableLogRedirects(*http.Request, []*http.Request) error {
	return http.ErrUseLastResponse
}

func (e *LogExporter) sendBatch(ctx context.Context, batch []otlpLogRecord) error {
	payload := otlpExportLogsRequest{
		ResourceLogs: []otlpResourceLogs{{
			Resource: otlpResource{Attributes: e.resourceAttrs},
			ScopeLogs: []otlpScopeLogs{{
				Scope:      otlpScope{Name: logScopeName},
				LogRecords: batch,
			}},
		}},
	}
	raw, err := e.marshalFn(payload)
	if err != nil {
		return fmt.Errorf("otlp: marshal logs payload: %w", err)
	}
	if e.maxPayloadBytes > 0 && len(raw) > e.maxPayloadBytes {
		if len(batch) > 1 {
			mid := len(batch) / 2
			firstErr := e.sendBatch(ctx, batch[:mid])
			if ctx.Err() != nil {
				return errors.Join(firstErr, ctx.Err())
			}
			secondErr := e.sendBatch(ctx, batch[mid:])
			return errors.Join(firstErr, secondErr)
		}
		e.dropped.Add(1)
		return fmt.Errorf("otlp: log record payload (%d bytes) exceeds max payload limit (%d bytes)", len(raw), e.maxPayloadBytes)
	}
	body := raw
	if e.gzip {
		var buf bytes.Buffer
		if err := e.compressFn(&buf, raw); err != nil {
			return fmt.Errorf("otlp: compress logs payload: %w", err)
		}
		body = buf.Bytes()
	}
	return e.postWithRetry(ctx, body)
}

func (e *LogExporter) postWithRetry(ctx context.Context, body []byte) error {
	maxRetries := max(e.maxRetries, 0)
	for attempt := 0; ; attempt++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		retryable, retryAfter, err := e.doPostAttempt(ctx, body)
		if err == nil || !retryable || attempt >= maxRetries {
			return err
		}
		wait := e.computeRetryWait(attempt, retryAfter)
		if err := e.sleepFn(ctx, wait); err != nil {
			return err
		}
	}
}

func (e *LogExporter) doPostAttempt(ctx context.Context, body []byte) (retryable bool, retryAfter string, err error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, e.endpoint, bytes.NewReader(body))
	if err != nil {
		return false, "", fmt.Errorf("otlp: build logs request: %w", sanitizeHTTPError(err))
	}
	for k, v := range e.headers {
		if isReservedLogHeader(k) {
			continue
		}
		req.Header.Set(k, v)
	}
	req.Header.Set("Content-Type", "application/json")
	if e.gzip {
		req.Header.Set("Content-Encoding", "gzip")
	}
	resp, err := e.client.Do(req)
	if err != nil {
		cleanErr := sanitizeHTTPError(err)
		if ctx.Err() != nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return false, "", fmt.Errorf("otlp: post logs: %w", cleanErr)
		}
		return true, "", fmt.Errorf("otlp: post logs: %w", cleanErr)
	}
	defer func() {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxLogErrorBodyDrain))
		_ = resp.Body.Close()
	}()
	if resp.StatusCode >= http.StatusOK && resp.StatusCode < http.StatusMultipleChoices {
		return false, "", nil
	}
	isRetry := isRetryableLogStatus(resp.StatusCode)
	return isRetry, resp.Header.Get("Retry-After"), fmt.Errorf("otlp: logs endpoint returned HTTP %d", resp.StatusCode)
}

func isReservedLogHeader(canonicalKey string) bool {
	switch canonicalKey {
	case "Content-Type", "Content-Encoding", "Content-Length":
		return true
	default:
		return false
	}
}

func isRetryableLogStatus(status int) bool {
	return status == http.StatusTooManyRequests || (status >= http.StatusInternalServerError && status <= 599)
}

func (e *LogExporter) computeRetryWait(attempt int, retryAfterHeader string) time.Duration {
	maxRA := e.maxRetryAfter
	if ra, ok := parseLogRetryAfter(retryAfterHeader, e.nowFn()); ok {
		return min(ra, maxRA)
	}
	shift := min(attempt, 30)
	base := e.retryBaseDelay
	maxDelay := e.retryMaxDelay
	ceiling := min(safeShiftDuration(base, shift), maxDelay)
	return e.jitterFn(ceiling)
}

func safeShiftDuration(base time.Duration, shift int) time.Duration {
	mult := float64(uint64(1) << shift)
	prod := float64(base) * mult
	if prod >= float64(math.MaxInt64) {
		return time.Duration(math.MaxInt64)
	}
	return time.Duration(prod)
}

func equalJitterDuration(ceiling time.Duration) time.Duration {
	if ceiling <= 1 {
		return ceiling
	}
	half := ceiling / 2
	//nolint:gosec // G404: non-cryptographic jitter for network retry backoff
	return half + time.Duration(rand.Int64N(int64(ceiling-half)+1))
}

func parseLogRetryAfter(raw string, now time.Time) (time.Duration, bool) {
	v := strings.TrimSpace(raw)
	if v == "" {
		return 0, false
	}
	if secs, err := strconv.ParseInt(v, 10, 64); err == nil {
		if secs <= 0 {
			return 0, true
		}
		const maxSecs = int64(math.MaxInt64 / time.Second)
		if secs > maxSecs {
			secs = maxSecs
		}
		return time.Duration(secs) * time.Second, true
	}
	if ts, err := http.ParseTime(v); err == nil {
		delta := ts.Sub(now)
		if delta <= 0 {
			return 0, true
		}
		return delta, true
	}
	return 0, false
}

func sleepWithContext(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func sanitizeHTTPError(err error) error {
	var ue *url.Error
	if !errors.As(err, &ue) {
		return err
	}
	return &url.Error{
		Op:  ue.Op,
		URL: redactURLForError(ue.URL),
		Err: ue.Err,
	}
}

func redactURLForError(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return "<redacted-url>"
	}
	u.User = nil
	u.RawQuery = ""
	u.Fragment = ""
	return u.String()
}

func compressGzip(dst io.Writer, raw []byte) error {
	zw := gzip.NewWriter(dst)
	if _, err := zw.Write(raw); err != nil {
		_ = zw.Close()
		return err
	}
	return zw.Close()
}
