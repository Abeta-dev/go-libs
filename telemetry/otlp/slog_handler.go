// SPDX-License-Identifier: MIT

package otlp

import (
	"context"
	"log/slog"
	"time"

	"go.opentelemetry.io/otel/trace"
)

type scopedSlogAttr struct {
	prefix string
	attr   slog.Attr
}

// SlogHandler is a slog.Handler bridge that forwards structured slog records (including
// WithAttrs, WithGroup, and active OpenTelemetry TraceID/SpanID from ctx) to a LogExporter.
type SlogHandler struct {
	exp         *LogExporter
	minLevel    slog.Leveler
	groupPrefix string
	attrs       []scopedSlogAttr
}

var _ slog.Handler = (*SlogHandler)(nil)

// NewSlogHandler creates a slog.Handler backed by exp filtering at minLevel.
// A nil minLevel defaults to slog.LevelInfo. A nil or disabled exp produces a no-op handler.
func NewSlogHandler(exp *LogExporter, minLevel slog.Leveler) slog.Handler {
	if minLevel == nil {
		minLevel = slog.LevelInfo
	}
	return &SlogHandler{
		exp:      exp,
		minLevel: minLevel,
	}
}

// Enabled reports whether the handler handles records at the given level.
func (h *SlogHandler) Enabled(_ context.Context, level slog.Level) bool {
	if h == nil || !h.exp.Enabled() {
		return false
	}
	minLvl := slog.LevelInfo
	if h.minLevel != nil {
		minLvl = h.minLevel.Level()
	}
	return level >= minLvl
}

// Handle converts r into a LogRecord (extracting active W3C TraceID and SpanID from ctx)
// and enqueues it onto the underlying LogExporter without blocking.
func (h *SlogHandler) Handle(ctx context.Context, r slog.Record) error {
	if !h.Enabled(ctx, r.Level) {
		return nil
	}
	sevNum, sevText := slogLevelToOTLP(r.Level)
	rec := LogRecord{
		Timestamp:      r.Time,
		SeverityNumber: sevNum,
		SeverityText:   sevText,
		Body:           r.Message,
	}
	if ctx != nil {
		if sc := trace.SpanContextFromContext(ctx); sc.IsValid() {
			rec.TraceID = sc.TraceID().String()
			rec.SpanID = sc.SpanID().String()
		}
	}
	totalAttrs := len(h.attrs) + r.NumAttrs()
	if totalAttrs > 0 {
		maxDepth := h.exp.encodePolicy.effectiveMaxDepth()
		attrs := make(map[string]any, totalAttrs)
		for _, pre := range h.attrs {
			appendSlogAttr(attrs, pre.prefix, pre.attr, 0, maxDepth)
		}
		r.Attrs(func(a slog.Attr) bool {
			appendSlogAttr(attrs, h.groupPrefix, a, 0, maxDepth)
			return true
		})
		if len(attrs) > 0 {
			rec.Attributes = attrs
		}
	}
	h.exp.Emit(rec)
	return nil
}

// WithAttrs returns a new SlogHandler with attrs added under the current group prefix.
func (h *SlogHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	if h == nil || len(attrs) == 0 {
		return h
	}
	combined := make([]scopedSlogAttr, len(h.attrs), len(h.attrs)+len(attrs))
	copy(combined, h.attrs)
	for _, a := range attrs {
		combined = append(combined, scopedSlogAttr{prefix: h.groupPrefix, attr: a})
	}
	return &SlogHandler{
		exp:         h.exp,
		minLevel:    h.minLevel,
		groupPrefix: h.groupPrefix,
		attrs:       combined,
	}
}

// WithGroup returns a new SlogHandler that qualifies subsequent attributes with name.
func (h *SlogHandler) WithGroup(name string) slog.Handler {
	if h == nil || name == "" {
		return h
	}
	return &SlogHandler{
		exp:         h.exp,
		minLevel:    h.minLevel,
		groupPrefix: joinAttrKey(h.groupPrefix, name),
		attrs:       h.attrs,
	}
}

func slogLevelToOTLP(level slog.Level) (sevNum int, sevText string) {
	switch {
	case level < slog.LevelDebug:
		return 1, "TRACE"
	case level < slog.LevelInfo:
		return 5, "DEBUG"
	case level < slog.LevelWarn:
		return 9, "INFO"
	case level < slog.LevelError:
		return 13, "WARN"
	case level < slog.LevelError+4:
		return 17, "ERROR"
	default:
		return 21, "FATAL"
	}
}

func appendSlogAttr(dst map[string]any, prefix string, a slog.Attr, depth, maxDepth int) {
	a.Value = a.Value.Resolve()
	if a.Equal(slog.Attr{}) {
		return
	}
	if a.Value.Kind() == slog.KindGroup {
		if depth >= maxDepth {
			return
		}
		children := a.Value.Group()
		if len(children) == 0 {
			return
		}
		nextPrefix := joinAttrKey(prefix, a.Key)
		for _, child := range children {
			appendSlogAttr(dst, nextPrefix, child, depth+1, maxDepth)
		}
		return
	}
	if a.Key == "" {
		return
	}
	dst[joinAttrKey(prefix, a.Key)] = slogValueToAny(a.Value)
}

func joinAttrKey(prefix, key string) string {
	if prefix == "" {
		return key
	}
	if key == "" {
		return prefix
	}
	return prefix + "." + key
}

func slogValueToAny(v slog.Value) any {
	switch v.Kind() {
	case slog.KindBool:
		return v.Bool()
	case slog.KindInt64:
		return v.Int64()
	case slog.KindUint64:
		return v.Uint64()
	case slog.KindFloat64:
		return v.Float64()
	case slog.KindString:
		return v.String()
	case slog.KindDuration:
		return v.Duration().String()
	case slog.KindTime:
		return v.Time().UTC().Format(time.RFC3339Nano)
	default:
		return v.Any()
	}
}
