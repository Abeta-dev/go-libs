// SPDX-License-Identifier: MIT

package logger

import (
	"context"
	"log/slog"
)

type traceContextHandler struct {
	next    slog.Handler
	extract func(context.Context) (string, string)
}

// NewTraceContextHandler wraps next so every log record automatically includes
// non-empty "trace_id" and "span_id" attributes extracted from ctx via extract.
//
// Passing a callback such as telemetry.TraceAndSpanID keeps logger decoupled
// from OpenTelemetry dependencies. If next is nil, Default().Handler() is used.
func NewTraceContextHandler(next slog.Handler, extract func(context.Context) (string, string)) slog.Handler {
	if next == nil {
		next = Default().Handler()
	}
	return &traceContextHandler{
		next:    next,
		extract: extract,
	}
}

func (h *traceContextHandler) Enabled(ctx context.Context, level slog.Level) bool {
	return h.next.Enabled(ctx, level)
}

func (h *traceContextHandler) Handle(ctx context.Context, r slog.Record) error {
	if h.extract != nil && ctx != nil {
		traceID, spanID := h.extract(ctx)
		if traceID != "" || spanID != "" {
			cloned := r.Clone()
			if traceID != "" {
				cloned.AddAttrs(slog.String("trace_id", traceID))
			}
			if spanID != "" {
				cloned.AddAttrs(slog.String("span_id", spanID))
			}
			return h.next.Handle(ctx, cloned)
		}
	}
	return h.next.Handle(ctx, r)
}

func (h *traceContextHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	return &traceContextHandler{
		next:    h.next.WithAttrs(attrs),
		extract: h.extract,
	}
}

func (h *traceContextHandler) WithGroup(name string) slog.Handler {
	return &traceContextHandler{
		next:    h.next.WithGroup(name),
		extract: h.extract,
	}
}
