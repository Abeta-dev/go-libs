// SPDX-License-Identifier: MIT

package logger

import (
	"context"
	"log/slog"
	"regexp"
	"strings"
)

// DefaultMask is the default placeholder used to replace sensitive log values.
const DefaultMask = "[REDACTED]"

// RedactOption configures a RedactingHandler.
type RedactOption func(*redactOptions)

type redactOptions struct {
	keys      []string
	patterns  []*regexp.Regexp
	scrubbers []func(string) string
	mask      string
}

// WithRedactedKeys adds sensitive key names to mask (case-insensitive substring or exact match).
func WithRedactedKeys(keys ...string) RedactOption {
	return func(o *redactOptions) {
		for _, k := range keys {
			if strings.TrimSpace(k) != "" {
				o.keys = append(o.keys, strings.ToLower(strings.TrimSpace(k)))
			}
		}
	}
}

// WithRedactedPattern adds a regular expression hook that masks matching substrings in string values and messages.
func WithRedactedPattern(pattern *regexp.Regexp) RedactOption {
	return func(o *redactOptions) {
		if pattern != nil {
			o.patterns = append(o.patterns, pattern)
		}
	}
}

// WithValueScrubber adds a custom string scrubbing callback applied to log
// messages and string attribute values after regex pattern redaction.
// This allows plugging domain-agnostic scrubbers (such as piimask.ScrubOTPsAndSecrets)
// without coupling logger to external packages.
func WithValueScrubber(fn func(string) string) RedactOption {
	return func(o *redactOptions) {
		if fn != nil {
			o.scrubbers = append(o.scrubbers, fn)
		}
	}
}

// WithMask overrides the default mask string ("[REDACTED]").
func WithMask(mask string) RedactOption {
	return func(o *redactOptions) {
		if mask != "" {
			o.mask = mask
		}
	}
}

// DefaultRedactedKeys contains commonly recognized sensitive attribute keys.
var DefaultRedactedKeys = []string{
	"password",
	"passwd",
	"token",
	"authorization",
	"secret",
	"ssn",
	"card",
	"cvv",
	"api_key",
	"apikey",
	"private_key",
}

// RedactingHandler is an slog.Handler wrapper that masks sensitive keys,
// regex pattern matches, and custom value scrubbers.
type RedactingHandler struct {
	next      slog.Handler
	keys      []string
	patterns  []*regexp.Regexp
	scrubbers []func(string) string
	mask      string
}

// NewRedactingHandler creates a RedactingHandler wrapping next.
func NewRedactingHandler(next slog.Handler, opts ...RedactOption) *RedactingHandler {
	cfg := redactOptions{
		keys: append([]string{}, DefaultRedactedKeys...),
		mask: DefaultMask,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	return &RedactingHandler{
		next:      next,
		keys:      cfg.keys,
		patterns:  cfg.patterns,
		scrubbers: cfg.scrubbers,
		mask:      cfg.mask,
	}
}

// Enabled reports whether the handler handles records at the given level.
func (h *RedactingHandler) Enabled(ctx context.Context, level slog.Level) bool {
	return h.next.Enabled(ctx, level)
}

func (h *RedactingHandler) scrubString(s string) string {
	for _, re := range h.patterns {
		if re.MatchString(s) {
			s = re.ReplaceAllString(s, h.mask)
		}
	}
	for _, fn := range h.scrubbers {
		s = fn(s)
	}
	return s
}

// Handle processes the log record, masking any sensitive keys, regex patterns, and value scrubbers.
func (h *RedactingHandler) Handle(ctx context.Context, r slog.Record) error {
	msg := h.scrubString(r.Message)

	newRecord := slog.NewRecord(r.Time, r.Level, msg, r.PC)
	r.Attrs(func(a slog.Attr) bool {
		newRecord.AddAttrs(h.redactAttr(a))
		return true
	})
	return h.next.Handle(ctx, newRecord)
}

// WithAttrs returns a new RedactingHandler with the attributes redacted and attached.
func (h *RedactingHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	redacted := make([]slog.Attr, len(attrs))
	for i, a := range attrs {
		redacted[i] = h.redactAttr(a)
	}
	return &RedactingHandler{
		next:      h.next.WithAttrs(redacted),
		keys:      h.keys,
		patterns:  h.patterns,
		scrubbers: h.scrubbers,
		mask:      h.mask,
	}
}

// WithGroup returns a new RedactingHandler with the group attached.
func (h *RedactingHandler) WithGroup(name string) slog.Handler {
	return &RedactingHandler{
		next:      h.next.WithGroup(name),
		keys:      h.keys,
		patterns:  h.patterns,
		scrubbers: h.scrubbers,
		mask:      h.mask,
	}
}

func (h *RedactingHandler) isSensitiveKey(key string) bool {
	lowerKey := strings.ToLower(key)
	for _, k := range h.keys {
		if strings.Contains(lowerKey, k) {
			return true
		}
	}
	return false
}

func (h *RedactingHandler) redactAttr(a slog.Attr) slog.Attr {
	if a.Value.Kind() == slog.KindLogValuer {
		a.Value = a.Value.Resolve()
	}
	if a.Value.Kind() == slog.KindGroup {
		groupAttrs := a.Value.Group()
		redacted := make([]slog.Attr, len(groupAttrs))
		for i, child := range groupAttrs {
			redacted[i] = h.redactAttr(child)
		}
		return slog.Attr{
			Key:   a.Key,
			Value: slog.GroupValue(redacted...),
		}
	}

	// 1. Check if key matches sensitive key list
	if h.isSensitiveKey(a.Key) {
		return slog.String(a.Key, h.mask)
	}

	// 2. Check string value against patterns and custom scrubbers
	if a.Value.Kind() == slog.KindString && (len(h.patterns) > 0 || len(h.scrubbers) > 0) {
		return slog.String(a.Key, h.scrubString(a.Value.String()))
	}

	return a
}
