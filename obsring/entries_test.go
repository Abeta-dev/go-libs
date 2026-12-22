// SPDX-License-Identifier: MIT

package obsring

import (
	"encoding/json"
	"math"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestHubRecordLogsSpansDefensiveCloningAndSnapshot(t *testing.T) {
	t.Parallel()

	fixed := time.Date(2026, time.December, 22, 13, 0, 0, 0, time.UTC)
	hub := NewHub(
		nil,
		WithLogCapacity(0),
		WithLogCapacity(3),
		WithSpanCapacity(-1),
		WithSpanCapacity(2),
		WithHubClock(nil),
		WithHubClock(func() time.Time { return fixed }),
		WithRecorderOptions(WithMaxRoutes(4), WithRouteWindowSize(16)),
	)

	// Mutating caller's Attrs map after RecordLog must not affect buffered entry.
	inputAttrs := map[string]string{"route": "/orders", "env": "prod"}
	hub.RecordLog(LogEntry{
		Level:   " warn ",
		Message: "slow query",
		TraceID: "trace-1",
		Attrs:   inputAttrs,
	})
	inputAttrs["route"] = "MUTATED"

	explicitTS := fixed.Add(-time.Minute)
	hub.RecordLog(LogEntry{
		Timestamp: explicitTS,
		Level:     "   ",
		Message:   "default level",
		TraceID:   "trace-2",
	})

	recentLogs := hub.RecentLogs(0)
	if len(recentLogs) != 2 {
		t.Fatalf("len(RecentLogs) = %d, want 2", len(recentLogs))
	}
	if recentLogs[0].Level != "INFO" || !recentLogs[0].Timestamp.Equal(explicitTS) {
		t.Fatalf("unexpected newest log: %+v", recentLogs[0])
	}
	if recentLogs[1].Level != "WARN" || !recentLogs[1].Timestamp.Equal(fixed) {
		t.Fatalf("unexpected older log: %+v", recentLogs[1])
	}
	if recentLogs[1].Attrs["route"] != "/orders" {
		t.Fatalf("Attrs mutated by caller after RecordLog: %v", recentLogs[1].Attrs)
	}

	// Mutating returned RecentLogs / SnapshotLogs Attrs must not affect ring contents.
	recentLogs[1].Attrs["route"] = "TAMPERED"
	snapLogs := hub.SnapshotLogs(0)
	if len(snapLogs) != 2 || snapLogs[0].Attrs["route"] != "/orders" {
		t.Fatalf("ring Attrs mutated through RecentLogs: %+v", snapLogs)
	}
	snapLogs[0].Attrs["env"] = "TAMPERED"
	if got := hub.RecentLogs(2)[1].Attrs["env"]; got != "prod" {
		t.Fatalf("ring Attrs mutated through SnapshotLogs: got %q, want prod", got)
	}

	// Spans: zero timestamp, explicit timestamp, negative duration clamped, capacity wrap.
	hub.RecordSpan(SpanEntry{TraceID: "t1", SpanID: "s1", Name: "db.query", Status: "OK", DurationMs: -5})
	hub.RecordSpan(SpanEntry{TraceID: "t2", SpanID: "s2", Name: "http.get", Status: "OK", DurationMs: 12.5, Timestamp: explicitTS})
	hub.RecordSpan(SpanEntry{TraceID: "t3", SpanID: "s3", Name: "rpc.call", Status: "ERROR", DurationMs: 42})

	if hub.Spans.Dropped() != 1 {
		t.Fatalf("Spans.Dropped() = %d, want 1", hub.Spans.Dropped())
	}
	recentSpans := hub.RecentSpans(0)
	if len(recentSpans) != 2 || recentSpans[0].SpanID != "s3" || recentSpans[1].SpanID != "s2" {
		t.Fatalf("unexpected RecentSpans: %+v", recentSpans)
	}
	chronoSpans := hub.SnapshotSpans(0)
	if len(chronoSpans) != 2 || chronoSpans[0].SpanID != "s2" || chronoSpans[1].SpanID != "s3" {
		t.Fatalf("unexpected SnapshotSpans: %+v", chronoSpans)
	}

	// Verify negative, NaN, and Inf duration clamping directly on a fresh hub.
	clampHub := NewHub(WithSpanCapacity(4))
	clampHub.RecordSpan(SpanEntry{SpanID: "neg", DurationMs: -3.5})
	clampHub.RecordSpan(SpanEntry{SpanID: "nan", DurationMs: math.NaN()})
	clampHub.RecordSpan(SpanEntry{SpanID: "inf", DurationMs: math.Inf(1)})
	for _, sp := range clampHub.RecentSpans(4) {
		if sp.DurationMs != 0 {
			t.Fatalf("non-finite/negative DurationMs for %s not clamped to 0: %v", sp.SpanID, sp.DurationMs)
		}
	}

	// Combined HubSnapshot + JSON serialization.
	hub.RED.RecordRequest("GET /orders", http.StatusOK, 10*time.Millisecond)
	hubSnap := hub.Snapshot(1, 1)
	if hubSnap.Diagnostics.TotalRequests != 1 || len(hubSnap.RecentLogs) != 1 || len(hubSnap.RecentSpans) != 1 {
		t.Fatalf("unexpected HubSnapshot: %+v", hubSnap)
	}
	raw, err := json.Marshal(hubSnap)
	if err != nil {
		t.Fatalf("json.Marshal(HubSnapshot) failed: %v", err)
	}
	var decoded HubSnapshot
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("json.Unmarshal(HubSnapshot) failed: %v", err)
	}
	if decoded.Diagnostics.TotalRequests != 1 || len(decoded.RecentSpans) != 1 {
		t.Fatalf("round-trip decoded HubSnapshot mismatch: %+v", decoded)
	}

	hub.Clear()
	afterClear := hub.Snapshot(10, 10)
	if afterClear.Diagnostics.TotalRequests != 0 || len(afterClear.RecentLogs) != 0 || len(afterClear.RecentSpans) != 0 {
		t.Fatalf("expected empty HubSnapshot after Clear, got %+v", afterClear)
	}
}

func TestHubNilAndPartialStructSafety(t *testing.T) {
	t.Parallel()

	var nilHub *Hub
	nilHub.RecordLog(LogEntry{Message: "ignored"})
	nilHub.RecordSpan(SpanEntry{Name: "ignored"})
	nilHub.Clear()
	if len(nilHub.RecentLogs(5)) != 0 || len(nilHub.SnapshotLogs(5)) != 0 {
		t.Fatalf("nil hub returned logs")
	}
	if len(nilHub.RecentSpans(5)) != 0 || len(nilHub.SnapshotSpans(5)) != 0 {
		t.Fatalf("nil hub returned spans")
	}
	if snap := nilHub.Snapshot(5, 5); snap.Diagnostics.TotalRequests != 0 || len(snap.RecentLogs) != 0 || len(snap.RecentSpans) != 0 {
		t.Fatalf("unexpected nil hub snapshot: %+v", snap)
	}

	// Zero-value struct with nil subfields and nil clock.
	partial := &Hub{}
	partial.RecordLog(LogEntry{Message: "ignored"})
	partial.RecordSpan(SpanEntry{Name: "ignored"})
	if len(partial.RecentLogs(5)) != 0 || len(partial.SnapshotLogs(5)) != 0 {
		t.Fatalf("partial hub returned logs")
	}
	if len(partial.RecentSpans(5)) != 0 || len(partial.SnapshotSpans(5)) != 0 {
		t.Fatalf("partial hub returned spans")
	}
	partial.Clear()

	// Partial Hub with Logs & Spans initialized but nil nowFn falls back to defaultClock.
	custom := &Hub{
		Logs:  NewRing[LogEntry](2),
		Spans: NewRing[SpanEntry](2),
	}
	custom.RecordLog(LogEntry{Message: "fallback-clock"})
	custom.RecordSpan(SpanEntry{Name: "fallback-span"})
	if custom.RecentLogs(1)[0].Timestamp.IsZero() || custom.RecentSpans(1)[0].Timestamp.IsZero() {
		t.Fatalf("expected defaultClock timestamp fallback on partial Hub")
	}
}

func TestHubConcurrentStress(t *testing.T) {
	t.Parallel()

	hub := NewHub(
		WithLogCapacity(32),
		WithSpanCapacity(32),
		WithRecorderOptions(WithMaxRoutes(8), WithRouteWindowSize(32)),
	)

	var wg sync.WaitGroup
	for g := range 6 {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := range 200 {
				hub.RecordLog(LogEntry{
					Level:   "info",
					Message: "tick",
					Attrs:   map[string]string{"worker": string(rune('0' + id))},
				})
				hub.RecordSpan(SpanEntry{
					TraceID:    "t",
					SpanID:     "s",
					Name:       "op",
					Status:     "OK",
					DurationMs: float64(i % 10),
				})
				hub.RED.RecordRequest("/api/work", http.StatusOK, time.Millisecond)
			}
		}(g)
	}
	for range 3 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 150 {
				snap := hub.Snapshot(10, 10)
				for _, entry := range snap.RecentLogs {
					if entry.Attrs != nil {
						entry.Attrs["mutated"] = "yes"
					}
				}
			}
		}()
	}
	wg.Wait()

	snap := hub.Snapshot(50, 50)
	if snap.Diagnostics.TotalRequests != 1200 {
		t.Fatalf("TotalRequests = %d, want 1200", snap.Diagnostics.TotalRequests)
	}
	if len(snap.RecentLogs) != 32 || len(snap.RecentSpans) != 32 {
		t.Fatalf("unexpected ring lengths: logs=%d spans=%d", len(snap.RecentLogs), len(snap.RecentSpans))
	}
	for _, entry := range snap.RecentLogs {
		if _, leaked := entry.Attrs["mutated"]; leaked {
			t.Fatalf("defensive Attrs clone failed under concurrency")
		}
	}
}

func TestHubCredentialRedactionAndCustomValueRedactor(t *testing.T) {
	t.Parallel()

	hub := NewHub(
		WithValueRedactor(nil),
		WithValueRedactor(func(s string) string {
			return strings.ReplaceAll(s, "alice@example.com", "[EMAIL]")
		}),
	)

	hub.RecordLog(LogEntry{
		Level:   "ERROR",
		Message: "upstream https://svc:top_secret@api.example.com/v1?api_key=ak_live_99 failed Authorization: Bearer jwt_secret_1 for alice@example.com",
		Attrs: map[string]string{
			"Authorization": "Bearer hdr_secret_2",
			"x-api-key":     "ak_hdr_3",
			"user_otp":      "482910",
			"password":      "hunter2",
			"route":         "POST /login",
			"detail":        "DPoP dpop_proof_4 contact alice@example.com",
			"empty":         "",
		},
	})
	hub.RecordSpan(SpanEntry{
		TraceID:    "t1",
		SpanID:     "s1",
		Name:       "GET https://u:pw_span@idp.example.com/tok?token=span_tok_5 alice@example.com",
		Status:     "ERROR",
		DurationMs: 12,
	})

	logs := hub.RecentLogs(1)
	if len(logs) != 1 {
		t.Fatalf("len(RecentLogs) = %d, want 1", len(logs))
	}
	gotLog := logs[0]
	for _, secret := range []string{"top_secret", "ak_live_99", "jwt_secret_1", "hdr_secret_2", "ak_hdr_3", "482910", "hunter2", "dpop_proof_4", "alice@example.com"} {
		if strings.Contains(gotLog.Message, secret) {
			t.Fatalf("LogEntry.Message leaked %q: %q", secret, gotLog.Message)
		}
		for k, v := range gotLog.Attrs {
			if strings.Contains(v, secret) {
				t.Fatalf("LogEntry.Attrs[%q] leaked %q: %q", k, secret, v)
			}
		}
	}
	if gotLog.Attrs["Authorization"] != redactedPlaceholder ||
		gotLog.Attrs["x-api-key"] != redactedPlaceholder ||
		gotLog.Attrs["user_otp"] != redactedPlaceholder ||
		gotLog.Attrs["password"] != redactedPlaceholder {
		t.Fatalf("sensitive attr keys not redacted: %+v", gotLog.Attrs)
	}
	if gotLog.Attrs["route"] != "POST /login" || gotLog.Attrs["empty"] != "" {
		t.Fatalf("non-sensitive attrs modified unexpectedly: %+v", gotLog.Attrs)
	}
	if !strings.Contains(gotLog.Message, "[EMAIL]") || !strings.Contains(gotLog.Attrs["detail"], "[EMAIL]") {
		t.Fatalf("custom value redactor did not run: msg=%q detail=%q", gotLog.Message, gotLog.Attrs["detail"])
	}

	spans := hub.RecentSpans(1)
	if len(spans) != 1 {
		t.Fatalf("len(RecentSpans) = %d, want 1", len(spans))
	}
	for _, secret := range []string{"pw_span", "span_tok_5", "alice@example.com"} {
		if strings.Contains(spans[0].Name, secret) {
			t.Fatalf("SpanEntry.Name leaked %q: %q", secret, spans[0].Name)
		}
	}
}
