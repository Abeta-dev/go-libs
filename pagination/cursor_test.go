// SPDX-License-Identifier: MIT

package pagination_test

import (
	"encoding/base64"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/abeta-dev/go-libs/pagination"
)

func TestTimeIDCursor_RoundTripAndValidation(t *testing.T) {
	t.Parallel()

	ist := time.FixedZone("IST", 5*3600+30*60)
	ts := time.Date(2026, 12, 22, 18, 30, 45, 123456789, ist)

	t.Run("roundtrip_normalizes_utc_and_preserves_nanos", func(t *testing.T) {
		t.Parallel()
		encoded := pagination.EncodeTimeIDCursor(ts, "6767a1b2c3d4e5f60708090a")
		if strings.Contains(encoded, "=") {
			t.Fatalf("expected unpadded base64url cursor, got %q", encoded)
		}
		got, err := pagination.DecodeTimeIDCursor(encoded)
		if err != nil {
			t.Fatalf("DecodeTimeIDCursor unexpected error: %v", err)
		}
		if !got.Time.Equal(ts.UTC()) || got.Time.Location() != time.UTC {
			t.Fatalf("time = %v (%v), want %v (UTC)", got.Time, got.Time.Location(), ts.UTC())
		}
		if got.ID != "6767a1b2c3d4e5f60708090a" {
			t.Fatalf("ID = %q, want 6767a1b2c3d4e5f60708090a", got.ID)
		}
	})

	t.Run("id_containing_delimiter_roundtrips", func(t *testing.T) {
		t.Parallel()
		encoded := pagination.EncodeTimeIDCursor(ts.UTC(), "tenant|item|42")
		got, err := pagination.DecodeTimeIDCursor(encoded)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got.ID != "tenant|item|42" {
			t.Fatalf("ID = %q, want tenant|item|42", got.ID)
		}
	})

	invalidCases := []struct {
		name string
		raw  string
	}{
		{"empty", ""},
		{"oversized", strings.Repeat("A", 4097)},
		{"malformed_base64", "!!!not-base64!!!"},
		{"embedded_crlf", pagination.EncodeCursor("2026-12-22T10:00:00Z|abc") + "\r\n"},
		{"padded_base64", base64.URLEncoding.EncodeToString([]byte("2026-12-22T10:00:00Z|id"))},
		{"non_canonical_pad_bits", "AB"},
		{"missing_delimiter", pagination.EncodeCursor("2026-12-22T10:00:00Z")},
		{"empty_id", pagination.EncodeTimeIDCursor(ts, "")},
		{"blank_id", pagination.EncodeTimeIDCursor(ts, "   \t\n  ")},
		{"nul_id", pagination.EncodeTimeIDCursor(ts, "id\x00evil")},
		{"bidi_override_id", pagination.EncodeTimeIDCursor(ts, "id\u202eevil")},
		{"bidi_mark_id", pagination.EncodeTimeIDCursor(ts, "id\u200fevil")},
		{"invalid_utf8_id", pagination.EncodeCursor("2026-12-22T10:00:00Z|bad\xffid")},
		{"invalid_timestamp", pagination.EncodeCursor("not-a-timestamp|abc")},
		{"empty_timestamp", pagination.EncodeCursor("|abc")},
	}

	for _, tc := range invalidCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if _, err := pagination.DecodeTimeIDCursor(tc.raw); !errors.Is(err, pagination.ErrInvalidCursor) {
				t.Fatalf("DecodeTimeIDCursor(%q) err = %v, want ErrInvalidCursor", tc.name, err)
			}
		})
	}

	// Nil request safety on Parse and ParseCursor.
	if p := pagination.Parse(nil); p.Page != pagination.DefaultPage || p.Limit != pagination.DefaultLimit {
		t.Fatalf("Parse(nil) = %+v", p)
	}
	if cp := pagination.ParseCursor(nil); cp.Cursor != "" || cp.Limit != pagination.DefaultLimit {
		t.Fatalf("ParseCursor(nil) = %+v", cp)
	}
}
