// SPDX-License-Identifier: MIT

package pagination

import (
	"encoding/base64"
	"errors"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"
)

// ErrInvalidCursor is returned when an encoded composite cursor is empty,
// oversized, malformed base64url, missing its delimiter, has a blank or unsafe
// ID, or contains an unparseable timestamp.
var ErrInvalidCursor = errors.New("pagination: invalid cursor")

const maxTimeIDCursorLen = 4096

// TimeIDCursor represents a composite (timestamp, ID) keyset pagination cursor.
type TimeIDCursor struct {
	Time time.Time
	ID   string
}

// CursorParams holds parsed cursor-based pagination parameters.
type CursorParams struct {
	Cursor string
	Limit  int
}

// ParseCursor extracts cursor and limit query parameters from an HTTP request.
// If r or r.URL is nil, or the limit is missing/invalid, it defaults to DefaultLimit,
// clamped between 1 and MaxLimit.
func ParseCursor(r *http.Request) CursorParams {
	if r == nil || r.URL == nil {
		return CursorParams{Limit: DefaultLimit}
	}
	q := r.URL.Query()
	return CursorParams{
		Cursor: q.Get("cursor"),
		Limit:  parseIntClamp(q.Get("limit"), DefaultLimit, 1, MaxLimit),
	}
}

// CursorResponse wraps items with standard cursor-based pagination metadata.
type CursorResponse struct {
	Items      any    `json:"items"`
	NextCursor string `json:"next_cursor,omitempty"`
	HasMore    bool   `json:"has_more"`
	Limit      int    `json:"limit"`
}

// NewCursorResponse constructs a cursor-paginated response.
func NewCursorResponse(items any, nextCursor string, hasMore bool, limit int) CursorResponse {
	return CursorResponse{
		Items:      items,
		NextCursor: nextCursor,
		HasMore:    hasMore,
		Limit:      limit,
	}
}

// TypedCursorResponse wraps a type-safe slice with cursor-based pagination metadata.
type TypedCursorResponse[T any] struct {
	Items      []T    `json:"items"`
	NextCursor string `json:"next_cursor,omitempty"`
	HasMore    bool   `json:"has_more"`
	Limit      int    `json:"limit"`
}

// NewTypedCursorResponse constructs a type-safe cursor paginated response.
func NewTypedCursorResponse[T any](items []T, nextCursor string, hasMore bool, limit int) TypedCursorResponse[T] {
	return TypedCursorResponse[T]{
		Items:      items,
		NextCursor: nextCursor,
		HasMore:    hasMore,
		Limit:      limit,
	}
}

// EncodeCursor encodes a raw string identifier into an opaque, URL-safe base64 cursor token.
func EncodeCursor(val string) string {
	return base64.RawURLEncoding.EncodeToString([]byte(val))
}

// DecodeCursor decodes an opaque URL-safe base64 cursor token back to its raw string identifier.
func DecodeCursor(cursor string) (string, error) {
	b, err := base64.RawURLEncoding.DecodeString(cursor)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// EncodeTimeIDCursor encodes a composite (timestamp, id) keyset cursor using
// unpadded URL-safe Base64 over the canonical RFC3339Nano UTC timestamp + "|" + id.
func EncodeTimeIDCursor(t time.Time, id string) string {
	return EncodeCursor(t.UTC().Format(time.RFC3339Nano) + "|" + id)
}

// DecodeTimeIDCursor strictly decodes a cursor produced by EncodeTimeIDCursor.
// It returns ErrInvalidCursor if raw is empty, oversized, contains embedded
// whitespace/control bytes, is invalid unpadded base64url, is missing the "|"
// delimiter, has a blank/unsafe/non-UTF-8 ID, or has an unparseable RFC3339Nano
// timestamp. The returned Time is normalized to UTC.
func DecodeTimeIDCursor(raw string) (TimeIDCursor, error) {
	if raw == "" || len(raw) > maxTimeIDCursorLen || !isStrictBase64URL(raw) {
		return TimeIDCursor{}, ErrInvalidCursor
	}
	b, err := base64.RawURLEncoding.Strict().DecodeString(raw)
	if err != nil {
		return TimeIDCursor{}, ErrInvalidCursor
	}
	tsStr, id, ok := strings.Cut(string(b), "|")
	if !ok || strings.TrimSpace(id) == "" || hasUnsafeCursorID(id) {
		return TimeIDCursor{}, ErrInvalidCursor
	}
	parsed, err := time.Parse(time.RFC3339Nano, tsStr)
	if err != nil {
		return TimeIDCursor{}, ErrInvalidCursor
	}
	return TimeIDCursor{
		Time: parsed.UTC(),
		ID:   id,
	}, nil
}

func isStrictBase64URL(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		isAlphaNum := (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9')
		if !isAlphaNum && c != '-' && c != '_' {
			return false
		}
	}
	return true
}

func hasUnsafeCursorID(id string) bool {
	if !utf8.ValidString(id) {
		return true
	}
	for _, r := range id {
		if r < 0x20 || (r >= 0x7f && r <= 0x9f) {
			return true
		}
		if (r >= 0x202a && r <= 0x202e) || (r >= 0x2066 && r <= 0x2069) {
			return true
		}
		if r == 0x061c || r == 0x200e || r == 0x200f || r == 0x2028 || r == 0x2029 {
			return true
		}
	}
	return false
}
