// SPDX-License-Identifier: MIT

package logger_test

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"strings"
	"testing"

	"github.com/abeta-dev/go-libs/logger"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type lazySecretValuer string

func (v lazySecretValuer) LogValue() slog.Value {
	return slog.StringValue(string(v))
}

func TestRedactingHandler_WithValueScrubber(t *testing.T) {
	var buf bytes.Buffer
	base := slog.NewJSONHandler(&buf, nil)
	scrubber := func(s string) string {
		return strings.ReplaceAll(s, "OTP=123456", "OTP=[SCRUBBED]")
	}

	h := logger.NewRedactingHandler(
		base,
		logger.WithValueScrubber(nil),
		logger.WithValueScrubber(scrubber),
	)
	l := slog.New(h).With(slog.String("ctx_note", "OTP=123456")).WithGroup("meta")
	l.Info("sent OTP=123456",
		slog.String("body", "code OTP=123456"),
		slog.Any("lazy", lazySecretValuer("lazy OTP=123456")),
	)

	var entry map[string]any
	require.NoError(t, json.Unmarshal(buf.Bytes(), &entry))
	assert.Equal(t, "sent OTP=[SCRUBBED]", entry["msg"])
	assert.Equal(t, "OTP=[SCRUBBED]", entry["ctx_note"])
	meta := entry["meta"].(map[string]any)
	assert.Equal(t, "code OTP=[SCRUBBED]", meta["body"])
	assert.Equal(t, "lazy OTP=[SCRUBBED]", meta["lazy"])
}

func TestNewTraceContextHandler(t *testing.T) {
	var buf bytes.Buffer
	base := slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug})

	type traceKey struct{}
	extract := func(ctx context.Context) (string, string) {
		vals, _ := ctx.Value(traceKey{}).([2]string)
		return vals[0], vals[1]
	}

	h := logger.NewTraceContextHandler(base, extract)
	assert.True(t, h.Enabled(context.Background(), slog.LevelDebug))

	// 1. Both trace_id and span_id present (plus WithAttrs & WithGroup)
	l := slog.New(h.WithAttrs([]slog.Attr{slog.String("env", "test")}).WithGroup("req"))
	ctx := context.WithValue(context.Background(), traceKey{}, [2]string{"trace-abc", "span-xyz"})
	l.InfoContext(ctx, "handled", slog.String("path", "/v1/orders"))

	var entry map[string]any
	require.NoError(t, json.Unmarshal(buf.Bytes(), &entry))
	assert.Equal(t, "test", entry["env"])
	reqGroup := entry["req"].(map[string]any)
	assert.Equal(t, "trace-abc", reqGroup["trace_id"])
	assert.Equal(t, "span-xyz", reqGroup["span_id"])
	assert.Equal(t, "/v1/orders", reqGroup["path"])

	// 2. Empty extraction omits trace_id and span_id
	buf.Reset()
	slog.New(h).InfoContext(context.Background(), "plain")
	var plain map[string]any
	require.NoError(t, json.Unmarshal(buf.Bytes(), &plain))
	assert.NotContains(t, plain, "trace_id")
	assert.NotContains(t, plain, "span_id")

	// 3. Nil next falls back to Default().Handler() and nil extract is safe
	nilHandler := logger.NewTraceContextHandler(nil, nil)
	assert.NotNil(t, nilHandler)
	assert.True(t, nilHandler.Enabled(context.Background(), slog.LevelError))
	var nilCtx context.Context
	assert.NoError(t, nilHandler.Handle(nilCtx, slog.NewRecord(slog.NewRecord(
		slog.Record{}.Time, slog.LevelInfo, "noop", 0,
	).Time, slog.LevelInfo, "noop", 0)))
}
