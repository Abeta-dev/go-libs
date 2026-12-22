// SPDX-License-Identifier: MIT

package otlp

import (
	"cmp"
	"encoding/base64"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"go.opentelemetry.io/otel/sdk/resource"
)

const (
	logScopeName            = "github.com/abeta-dev/go-libs/telemetry/otlp"
	defaultLogRedactedValue = "[REDACTED]"
	maxDepthPlaceholder     = "[MAX_DEPTH]"
	maxUnixNanoSec          = math.MaxUint64 / uint64(time.Second)
	maxUnixNanoRem          = math.MaxUint64 % uint64(time.Second)
	minOTLPSeverity         = 0
	maxOTLPSeverity         = 24
)

var (
	defaultRedactedSubstrings = []string{
		"password",
		"passwd",
		"secret",
		"token",
		"authorization",
		"api_key",
		"apikey",
		"api-key",
		"private_key",
		"private-key",
		"privatekey",
		"cookie",
		"credit_card",
		"credit-card",
		"creditcard",
		"card_number",
		"card-number",
		"cardnumber",
	}
	defaultRedactedSegments = []string{
		"ssn",
		"cvv",
		"cvc",
		"card",
	}
)

type logEncodePolicy struct {
	maxAttrs           int
	maxDepth           int
	maxArrayItems      int
	redactedSubstrings []string
	scrubbers          []func(string) string
}

func newLogEncodePolicy(maxAttrs, maxDepth int, extraKeys []string, scrubbers []func(string) string) logEncodePolicy {
	subs := make([]string, 0, len(defaultRedactedSubstrings)+len(extraKeys))
	subs = append(subs, defaultRedactedSubstrings...)
	subs = append(subs, extraKeys...)
	var scrubCopy []func(string) string
	if len(scrubbers) > 0 {
		scrubCopy = append([]func(string) string(nil), scrubbers...)
	}
	return logEncodePolicy{
		maxAttrs:           maxAttrs,
		maxDepth:           maxDepth,
		maxArrayItems:      defaultLogMaxArrayItems,
		redactedSubstrings: subs,
		scrubbers:          scrubCopy,
	}
}

func (p logEncodePolicy) effectiveMaxAttrs() int {
	if p.maxAttrs > 0 {
		return p.maxAttrs
	}
	return DefaultLogMaxAttributes
}

func (p logEncodePolicy) effectiveMaxDepth() int {
	if p.maxDepth > 0 {
		return p.maxDepth
	}
	return DefaultLogMaxAttributeDepth
}

func (p logEncodePolicy) effectiveMaxArrayItems() int {
	if p.maxArrayItems > 0 {
		return p.maxArrayItems
	}
	return defaultLogMaxArrayItems
}

func (p logEncodePolicy) isSensitiveKey(key string) bool {
	lower := strings.ToLower(key)
	subs := p.redactedSubstrings
	if len(subs) == 0 {
		subs = defaultRedactedSubstrings
	}
	for _, sub := range subs {
		if strings.Contains(lower, sub) {
			return true
		}
	}
	for _, seg := range strings.FieldsFunc(lower, isKeyDelimiter) {
		if slices.Contains(defaultRedactedSegments, seg) {
			return true
		}
	}
	return false
}

func isKeyDelimiter(r rune) bool {
	return r == '.' || r == '_' || r == '-' || r == '/' || r == ' '
}

func (p logEncodePolicy) scrubString(s string) string {
	for _, fn := range p.scrubbers {
		s = safeScrubString(fn, s)
	}
	return s
}

func safeScrubString(fn func(string) string, in string) (out string) {
	out = in
	defer func() {
		if recover() != nil {
			out = in
		}
	}()
	return fn(in)
}

type otlpExportLogsRequest struct {
	ResourceLogs []otlpResourceLogs `json:"resourceLogs"`
}

type otlpResourceLogs struct {
	Resource  otlpResource    `json:"resource"`
	ScopeLogs []otlpScopeLogs `json:"scopeLogs"`
}

type otlpResource struct {
	Attributes []otlpKeyValue `json:"attributes,omitempty"`
}

type otlpScopeLogs struct {
	Scope      otlpScope       `json:"scope"`
	LogRecords []otlpLogRecord `json:"logRecords"`
}

type otlpScope struct {
	Name string `json:"name"`
}

type otlpLogRecord struct {
	TimeUnixNano           string         `json:"timeUnixNano"`
	ObservedTimeUnixNano   string         `json:"observedTimeUnixNano"`
	SeverityNumber         int            `json:"severityNumber,omitempty"`
	SeverityText           string         `json:"severityText,omitempty"`
	Body                   *otlpAnyValue  `json:"body,omitempty"`
	Attributes             []otlpKeyValue `json:"attributes,omitempty"`
	DroppedAttributesCount uint32         `json:"droppedAttributesCount,omitempty"`
	TraceID                string         `json:"traceId,omitempty"`
	SpanID                 string         `json:"spanId,omitempty"`
}

type otlpKeyValue struct {
	Key   string       `json:"key"`
	Value otlpAnyValue `json:"value"`
}

type otlpAnyValue struct {
	StringValue *string           `json:"stringValue,omitempty"`
	BoolValue   *bool             `json:"boolValue,omitempty"`
	IntValue    *string           `json:"intValue,omitempty"`
	DoubleValue *float64          `json:"doubleValue,omitempty"`
	BytesValue  *string           `json:"bytesValue,omitempty"`
	ArrayValue  *otlpArrayValue   `json:"arrayValue,omitempty"`
	KvlistValue *otlpKeyValueList `json:"kvlistValue,omitempty"`
}

type otlpArrayValue struct {
	Values []otlpAnyValue `json:"values"`
}

type otlpKeyValueList struct {
	Values []otlpKeyValue `json:"values"`
}

func resourceToOTLPAttributes(res *resource.Resource) []otlpKeyValue {
	pol := logEncodePolicy{
		maxAttrs:      DefaultLogMaxAttributes,
		maxDepth:      DefaultLogMaxAttributeDepth,
		maxArrayItems: defaultLogMaxArrayItems,
	}
	attrs := res.Attributes()
	out := make([]otlpKeyValue, 0, len(attrs))
	for _, kv := range attrs {
		out = append(out, otlpKeyValue{
			Key:   string(kv.Key),
			Value: toOTLPAnyValue(kv.Value.AsInterface(), pol, 0),
		})
	}
	slices.SortFunc(out, func(a, b otlpKeyValue) int {
		return cmp.Compare(a.Key, b.Key)
	})
	return out
}

func toOTLPLogRecord(rec LogRecord, now time.Time, pol logEncodePolicy) otlpLogRecord {
	ts := rec.Timestamp
	if ts.IsZero() {
		ts = now
	}
	body := pol.scrubString(rec.Body)
	attrs, dropped := mapToOTLPAttributes(rec.Attributes, pol, 0)
	return otlpLogRecord{
		TimeUnixNano:           formatUnixNano(ts),
		ObservedTimeUnixNano:   formatUnixNano(now),
		SeverityNumber:         clampSeverityNumber(rec.SeverityNumber),
		SeverityText:           rec.SeverityText,
		Body:                   &otlpAnyValue{StringValue: &body},
		Attributes:             attrs,
		DroppedAttributesCount: dropped,
		TraceID:                normalizeHexID(rec.TraceID, 32),
		SpanID:                 normalizeHexID(rec.SpanID, 16),
	}
}

func clampSeverityNumber(n int) int {
	if n < minOTLPSeverity || n > maxOTLPSeverity {
		return 0
	}
	return n
}

func normalizeHexID(raw string, wantLen int) string {
	if len(raw) != wantLen {
		return ""
	}
	var buf [32]byte
	allZero := true
	for i := range wantLen {
		b := raw[i]
		switch {
		case b >= '0' && b <= '9':
			buf[i] = b
			if b != '0' {
				allZero = false
			}
		case b >= 'a' && b <= 'f':
			buf[i] = b
			allZero = false
		case b >= 'A' && b <= 'F':
			buf[i] = b + ('a' - 'A')
			allZero = false
		default:
			return ""
		}
	}
	if allZero {
		return ""
	}
	return string(buf[:wantLen])
}

func formatUnixNano(ts time.Time) string {
	sec := ts.Unix()
	if sec < 0 {
		return "0"
	}
	uSec := uint64(sec)
	nsec := uint64(ts.Nanosecond()) //nolint:gosec // time.Time.Nanosecond() is strictly in [0, 999999999]
	if uSec > maxUnixNanoSec || (uSec == maxUnixNanoSec && nsec > maxUnixNanoRem) {
		return strconv.FormatUint(math.MaxUint64, 10)
	}
	return strconv.FormatUint(uSec*uint64(time.Second)+nsec, 10)
}

func mapToOTLPAttributes(attrs map[string]any, pol logEncodePolicy, depth int) (kvs []otlpKeyValue, dropped uint32) {
	if len(attrs) == 0 {
		return nil, 0
	}
	keys := make([]string, 0, len(attrs))
	for k := range attrs {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	maxAttrs := pol.effectiveMaxAttrs()
	out := make([]otlpKeyValue, 0, min(len(keys), maxAttrs))
	for i, k := range keys {
		if i >= maxAttrs {
			dropped++
			continue
		}
		if pol.isSensitiveKey(k) {
			redacted := defaultLogRedactedValue
			out = append(out, otlpKeyValue{Key: k, Value: otlpAnyValue{StringValue: &redacted}})
			continue
		}
		out = append(out, otlpKeyValue{Key: k, Value: toOTLPAnyValue(attrs[k], pol, depth)})
	}
	return out, dropped
}

func toOTLPAnyValue(v any, pol logEncodePolicy, depth int) otlpAnyValue {
	if v == nil {
		return otlpAnyValue{}
	}
	if num, ok := toOTLPNumber(v); ok {
		return num
	}
	if arr, ok := toOTLPArray(v, pol, depth); ok {
		return arr
	}
	switch x := v.(type) {
	case string:
		s := pol.scrubString(x)
		return otlpAnyValue{StringValue: &s}
	case bool:
		return otlpAnyValue{BoolValue: &x}
	case []byte:
		encoded := base64.StdEncoding.EncodeToString(x)
		return otlpAnyValue{BytesValue: &encoded}
	case time.Time:
		s := x.UTC().Format(time.RFC3339Nano)
		return otlpAnyValue{StringValue: &s}
	case time.Duration:
		s := x.String()
		return otlpAnyValue{StringValue: &s}
	case map[string]any:
		if depth >= pol.effectiveMaxDepth() {
			s := maxDepthPlaceholder
			return otlpAnyValue{StringValue: &s}
		}
		vals, _ := mapToOTLPAttributes(x, pol, depth+1)
		return otlpAnyValue{KvlistValue: &otlpKeyValueList{Values: vals}}
	case fmt.Stringer:
		s := pol.scrubString(safeFormatStringer(x))
		return otlpAnyValue{StringValue: &s}
	case error:
		s := pol.scrubString(safeFormatError(x))
		return otlpAnyValue{StringValue: &s}
	default:
		s := pol.scrubString(fmt.Sprint(x))
		return otlpAnyValue{StringValue: &s}
	}
}

func safeFormatStringer(s fmt.Stringer) (out string) {
	defer func() {
		if recover() != nil {
			out = "<nil>"
		}
	}()
	return s.String()
}

func safeFormatError(e error) (out string) {
	defer func() {
		if recover() != nil {
			out = "<nil>"
		}
	}()
	return e.Error()
}

func toOTLPNumber(v any) (otlpAnyValue, bool) {
	switch x := v.(type) {
	case int:
		return otlpIntValue(int64(x)), true
	case int8:
		return otlpIntValue(int64(x)), true
	case int16:
		return otlpIntValue(int64(x)), true
	case int32:
		return otlpIntValue(int64(x)), true
	case int64:
		return otlpIntValue(x), true
	case uint:
		return otlpUintValue(uint64(x)), true
	case uint8:
		return otlpUintValue(uint64(x)), true
	case uint16:
		return otlpUintValue(uint64(x)), true
	case uint32:
		return otlpUintValue(uint64(x)), true
	case uint64:
		return otlpUintValue(x), true
	case float32:
		return otlpFloatValue(float64(x)), true
	case float64:
		return otlpFloatValue(x), true
	default:
		return otlpAnyValue{}, false
	}
}

func otlpIntValue(v int64) otlpAnyValue {
	s := strconv.FormatInt(v, 10)
	return otlpAnyValue{IntValue: &s}
}

func otlpUintValue(v uint64) otlpAnyValue {
	if v <= math.MaxInt64 {
		s := strconv.FormatUint(v, 10)
		return otlpAnyValue{IntValue: &s}
	}
	s := strconv.FormatUint(v, 10)
	return otlpAnyValue{StringValue: &s}
}

func otlpFloatValue(v float64) otlpAnyValue {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		s := strconv.FormatFloat(v, 'g', -1, 64)
		return otlpAnyValue{StringValue: &s}
	}
	return otlpAnyValue{DoubleValue: &v}
}

func toOTLPArray(v any, pol logEncodePolicy, depth int) (otlpAnyValue, bool) {
	switch x := v.(type) {
	case []string:
		return sliceToOTLPArray(x, pol, depth), true
	case []bool:
		return sliceToOTLPArray(x, pol, depth), true
	case []int:
		return sliceToOTLPArray(x, pol, depth), true
	case []int32:
		return sliceToOTLPArray(x, pol, depth), true
	case []int64:
		return sliceToOTLPArray(x, pol, depth), true
	case []uint:
		return sliceToOTLPArray(x, pol, depth), true
	case []uint64:
		return sliceToOTLPArray(x, pol, depth), true
	case []float32:
		return sliceToOTLPArray(x, pol, depth), true
	case []float64:
		return sliceToOTLPArray(x, pol, depth), true
	case []any:
		return sliceToOTLPArray(x, pol, depth), true
	default:
		return otlpAnyValue{}, false
	}
}

func sliceToOTLPArray[T any](items []T, pol logEncodePolicy, depth int) otlpAnyValue {
	if depth >= pol.effectiveMaxDepth() {
		s := maxDepthPlaceholder
		return otlpAnyValue{StringValue: &s}
	}
	limit := min(len(items), pol.effectiveMaxArrayItems())
	vals := make([]otlpAnyValue, limit)
	for i := range limit {
		vals[i] = toOTLPAnyValue(items[i], pol, depth+1)
	}
	return otlpAnyValue{ArrayValue: &otlpArrayValue{Values: vals}}
}
