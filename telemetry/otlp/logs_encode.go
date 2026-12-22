// SPDX-License-Identifier: MIT

package otlp

import (
	"cmp"
	"fmt"
	"math"
	"slices"
	"strconv"
	"time"

	"go.opentelemetry.io/otel/sdk/resource"
)

const logScopeName = "github.com/abeta-dev/go-libs/telemetry/otlp"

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
	TimeUnixNano         string         `json:"timeUnixNano"`
	ObservedTimeUnixNano string         `json:"observedTimeUnixNano"`
	SeverityNumber       int            `json:"severityNumber,omitempty"`
	SeverityText         string         `json:"severityText,omitempty"`
	Body                 *otlpAnyValue  `json:"body,omitempty"`
	Attributes           []otlpKeyValue `json:"attributes,omitempty"`
	TraceID              string         `json:"traceId,omitempty"`
	SpanID               string         `json:"spanId,omitempty"`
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
	attrs := res.Attributes()
	out := make([]otlpKeyValue, 0, len(attrs))
	for _, kv := range attrs {
		out = append(out, otlpKeyValue{
			Key:   string(kv.Key),
			Value: toOTLPAnyValue(kv.Value.AsInterface()),
		})
	}
	slices.SortFunc(out, func(a, b otlpKeyValue) int {
		return cmp.Compare(a.Key, b.Key)
	})
	return out
}

func toOTLPLogRecord(rec LogRecord, now time.Time) otlpLogRecord {
	ts := rec.Timestamp
	if ts.IsZero() {
		ts = now
	}
	body := rec.Body
	return otlpLogRecord{
		TimeUnixNano:         formatUnixNano(ts),
		ObservedTimeUnixNano: formatUnixNano(now),
		SeverityNumber:       rec.SeverityNumber,
		SeverityText:         rec.SeverityText,
		Body:                 &otlpAnyValue{StringValue: &body},
		Attributes:           mapToOTLPAttributes(rec.Attributes),
		TraceID:              rec.TraceID,
		SpanID:               rec.SpanID,
	}
}

func formatUnixNano(ts time.Time) string {
	ns := ts.UnixNano()
	if ns <= 0 {
		return "0"
	}
	return strconv.FormatInt(ns, 10)
}

func mapToOTLPAttributes(attrs map[string]any) []otlpKeyValue {
	if len(attrs) == 0 {
		return nil
	}
	out := make([]otlpKeyValue, 0, len(attrs))
	for k, v := range attrs {
		out = append(out, otlpKeyValue{Key: k, Value: toOTLPAnyValue(v)})
	}
	slices.SortFunc(out, func(a, b otlpKeyValue) int {
		return cmp.Compare(a.Key, b.Key)
	})
	return out
}

func toOTLPAnyValue(v any) otlpAnyValue {
	if v == nil {
		return otlpAnyValue{}
	}
	if num, ok := toOTLPNumber(v); ok {
		return num
	}
	if arr, ok := toOTLPArray(v); ok {
		return arr
	}
	switch x := v.(type) {
	case string:
		return otlpAnyValue{StringValue: &x}
	case bool:
		return otlpAnyValue{BoolValue: &x}
	case map[string]any:
		return otlpAnyValue{KvlistValue: &otlpKeyValueList{Values: mapToOTLPAttributes(x)}}
	case fmt.Stringer:
		s := x.String()
		return otlpAnyValue{StringValue: &s}
	case error:
		s := x.Error()
		return otlpAnyValue{StringValue: &s}
	default:
		s := fmt.Sprint(x)
		return otlpAnyValue{StringValue: &s}
	}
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

func toOTLPArray(v any) (otlpAnyValue, bool) {
	switch x := v.(type) {
	case []string:
		return sliceToOTLPArray(x), true
	case []bool:
		return sliceToOTLPArray(x), true
	case []int:
		return sliceToOTLPArray(x), true
	case []int64:
		return sliceToOTLPArray(x), true
	case []float64:
		return sliceToOTLPArray(x), true
	case []any:
		return sliceToOTLPArray(x), true
	default:
		return otlpAnyValue{}, false
	}
}

func sliceToOTLPArray[T any](items []T) otlpAnyValue {
	vals := make([]otlpAnyValue, len(items))
	for i, item := range items {
		vals[i] = toOTLPAnyValue(item)
	}
	return otlpAnyValue{ArrayValue: &otlpArrayValue{Values: vals}}
}
