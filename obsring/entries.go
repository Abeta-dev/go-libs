// SPDX-License-Identifier: MIT

package obsring

import (
	"maps"
	"math"
	"strings"
	"time"
)

const (
	// DefaultLogCapacity is the default bounded capacity for Hub.Logs.
	DefaultLogCapacity = 256
	// DefaultSpanCapacity is the default bounded capacity for Hub.Spans.
	DefaultSpanCapacity = 256
)

// LogEntry represents one structured diagnostic log record buffered in a Ring.
type LogEntry struct {
	Timestamp time.Time         `json:"timestamp"`
	Level     string            `json:"level"`
	Message   string            `json:"message"`
	TraceID   string            `json:"trace_id,omitempty"`
	Attrs     map[string]string `json:"attrs,omitempty"`
}

// Clone returns a shallow copy of LogEntry with an independent defensive copy
// of Attrs so callers cannot mutate buffered ring contents.
func (e LogEntry) Clone() LogEntry {
	e.Attrs = maps.Clone(e.Attrs)
	return e
}

// SpanEntry represents one completed diagnostic trace span buffered in a Ring.
type SpanEntry struct {
	TraceID    string    `json:"trace_id"`
	SpanID     string    `json:"span_id"`
	Name       string    `json:"name"`
	Status     string    `json:"status"`
	DurationMs float64   `json:"duration_ms"`
	Timestamp  time.Time `json:"timestamp"`
}

// HubSnapshot aggregates a Recorder DiagnosticsSnapshot with defensively cloned
// recent log and span entries.
type HubSnapshot struct {
	Diagnostics DiagnosticsSnapshot `json:"diagnostics"`
	RecentLogs  []LogEntry          `json:"recent_logs"`
	RecentSpans []SpanEntry         `json:"recent_spans"`
}

type hubConfig struct {
	logCapacity  int
	spanCapacity int
	nowFn        func() time.Time
	recorderOpts []Option
}

// HubOption configures a Hub created by NewHub.
type HubOption func(*hubConfig)

// WithLogCapacity sets the bounded capacity of Hub.Logs.
// Non-positive values are ignored.
func WithLogCapacity(n int) HubOption {
	return func(c *hubConfig) {
		if n > 0 {
			c.logCapacity = n
		}
	}
}

// WithSpanCapacity sets the bounded capacity of Hub.Spans.
// Non-positive values are ignored.
func WithSpanCapacity(n int) HubOption {
	return func(c *hubConfig) {
		if n > 0 {
			c.spanCapacity = n
		}
	}
}

// WithRecorderOptions forwards Recorder configuration options to Hub.RED.
func WithRecorderOptions(opts ...Option) HubOption {
	return func(c *hubConfig) {
		c.recorderOpts = append(c.recorderOpts, opts...)
	}
}

// WithHubClock overrides the clock used by Hub for zero-timestamp LogEntry and
// SpanEntry records as well as Hub.RED (unless overridden via WithRecorderOptions).
// Nil functions are ignored.
func WithHubClock(fn func() time.Time) HubOption {
	return func(c *hubConfig) {
		if fn != nil {
			c.nowFn = fn
		}
	}
}

// Hub combines bounded Logs and Spans ring buffers with a RED Recorder into a
// single in-process diagnostics store with defensive map cloning on writes and reads.
type Hub struct {
	Logs  *Ring[LogEntry]
	Spans *Ring[SpanEntry]
	RED   *Recorder
	nowFn func() time.Time
}

// NewHub creates a Hub initialized with bounded Logs, Spans, and RED components.
func NewHub(opts ...HubOption) *Hub {
	cfg := hubConfig{
		logCapacity:  DefaultLogCapacity,
		spanCapacity: DefaultSpanCapacity,
		nowFn:        defaultClock,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	recOpts := make([]Option, 0, len(cfg.recorderOpts)+1)
	recOpts = append(recOpts, WithClock(cfg.nowFn))
	recOpts = append(recOpts, cfg.recorderOpts...)
	return &Hub{
		Logs:  NewRing[LogEntry](cfg.logCapacity),
		Spans: NewRing[SpanEntry](cfg.spanCapacity),
		RED:   NewRecorder(recOpts...),
		nowFn: cfg.nowFn,
	}
}

// RecordLog stores a defensively cloned LogEntry into Hub.Logs.
// If entry.Timestamp is zero, it is populated with the hub clock in UTC.
// Blank levels default to "INFO".
func (h *Hub) RecordLog(entry LogEntry) {
	if h == nil || h.Logs == nil {
		return
	}
	cloned := entry.Clone()
	if cloned.Timestamp.IsZero() {
		cloned.Timestamp = h.now().UTC()
	}
	if level := strings.TrimSpace(cloned.Level); level == "" {
		cloned.Level = "INFO"
	} else {
		cloned.Level = strings.ToUpper(level)
	}
	h.Logs.Push(cloned)
}

// RecordSpan stores a SpanEntry into Hub.Spans.
// If entry.Timestamp is zero, it is populated with the hub clock in UTC.
// Negative, NaN, or infinite DurationMs values are clamped to 0.
func (h *Hub) RecordSpan(entry SpanEntry) {
	if h == nil || h.Spans == nil {
		return
	}
	if entry.Timestamp.IsZero() {
		entry.Timestamp = h.now().UTC()
	}
	if math.IsNaN(entry.DurationMs) || math.IsInf(entry.DurationMs, 0) || entry.DurationMs < 0 {
		entry.DurationMs = 0
	}
	h.Spans.Push(entry)
}

// RecentLogs returns up to limit most recent LogEntry items newest-first,
// defensively cloning every entry's Attrs map.
func (h *Hub) RecentLogs(limit int) []LogEntry {
	if h == nil || h.Logs == nil {
		return []LogEntry{}
	}
	return cloneLogEntries(h.Logs.Recent(limit))
}

// SnapshotLogs returns up to limit most recent LogEntry items in chronological
// (oldest-to-newest) order, defensively cloning every entry's Attrs map.
func (h *Hub) SnapshotLogs(limit int) []LogEntry {
	if h == nil || h.Logs == nil {
		return []LogEntry{}
	}
	return cloneLogEntries(h.Logs.Snapshot(limit))
}

// RecentSpans returns up to limit most recent SpanEntry items newest-first.
func (h *Hub) RecentSpans(limit int) []SpanEntry {
	if h == nil || h.Spans == nil {
		return []SpanEntry{}
	}
	return h.Spans.Recent(limit)
}

// SnapshotSpans returns up to limit most recent SpanEntry items in
// chronological (oldest-to-newest) order.
func (h *Hub) SnapshotSpans(limit int) []SpanEntry {
	if h == nil || h.Spans == nil {
		return []SpanEntry{}
	}
	return h.Spans.Snapshot(limit)
}

// Snapshot returns a HubSnapshot combining the current RED DiagnosticsSnapshot
// with up to logLimit recent logs and spanLimit recent spans (both newest-first).
func (h *Hub) Snapshot(logLimit, spanLimit int) HubSnapshot {
	if h == nil {
		return HubSnapshot{
			Diagnostics: (*Recorder)(nil).Snapshot(),
			RecentLogs:  []LogEntry{},
			RecentSpans: []SpanEntry{},
		}
	}
	return HubSnapshot{
		Diagnostics: h.RED.Snapshot(),
		RecentLogs:  h.RecentLogs(logLimit),
		RecentSpans: h.RecentSpans(spanLimit),
	}
}

// Clear empties Logs and Spans rings and resets RED counters.
func (h *Hub) Clear() {
	if h == nil {
		return
	}
	h.Logs.Clear()
	h.Spans.Clear()
	h.RED.Reset()
}

func (h *Hub) now() time.Time {
	if h.nowFn != nil {
		return h.nowFn()
	}
	return defaultClock()
}

func cloneLogEntries(entries []LogEntry) []LogEntry {
	for i := range entries {
		entries[i] = entries[i].Clone()
	}
	return entries
}
