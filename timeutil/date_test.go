// SPDX-License-Identifier: MIT

package timeutil_test

import (
	"errors"
	"testing"
	"time"

	"github.com/abeta-dev/go-libs/timeutil"
)

func TestDateOnly(t *testing.T) {
	t.Parallel()

	utcTime := time.Date(2026, time.March, 15, 14, 30, 45, 123, time.UTC)
	gotUTC := timeutil.DateOnly(utcTime)
	want := time.Date(2026, time.March, 15, 0, 0, 0, 0, time.UTC)
	if !gotUTC.Equal(want) || gotUTC.Location() != time.UTC {
		t.Fatalf("DateOnly(utc) = %v, want %v", gotUTC, want)
	}

	ist := time.FixedZone("IST", 5*3600+30*60)
	zoned := time.Date(2026, time.March, 15, 1, 15, 0, 0, ist)
	gotZoned := timeutil.DateOnly(zoned)
	if !gotZoned.Equal(want) || gotZoned.Location() != time.UTC {
		t.Fatalf("DateOnly(zoned) = %v, want %v", gotZoned, want)
	}

	if !timeutil.DateOnly(time.Time{}).IsZero() {
		t.Fatal("DateOnly(zero) should remain zero")
	}
}

func TestParseISODate(t *testing.T) {
	t.Parallel()

	valid := []struct {
		raw  string
		want time.Time
	}{
		{"2026-03-15", time.Date(2026, time.March, 15, 0, 0, 0, 0, time.UTC)},
		{"2024-02-29", time.Date(2024, time.February, 29, 0, 0, 0, 0, time.UTC)},
	}
	for _, tc := range valid {
		got, err := timeutil.ParseISODate(tc.raw)
		if err != nil {
			t.Fatalf("ParseISODate(%q) unexpected error: %v", tc.raw, err)
		}
		if !got.Equal(tc.want) || got.Location() != time.UTC {
			t.Fatalf("ParseISODate(%q) = %v, want %v", tc.raw, got, tc.want)
		}
	}

	invalid := []string{
		"",
		" 2026-03-15",
		"2026-03-15 ",
		"2026-3-15",
		"2026-03-15T00:00:00Z",
		"2025-02-29",
		"2026-13-01",
		"2026/03/15",
		"abcd-ef-gh",
	}
	for _, raw := range invalid {
		_, err := timeutil.ParseISODate(raw)
		if !errors.Is(err, timeutil.ErrInvalidTimeFormat) {
			t.Fatalf("ParseISODate(%q) err = %v, want ErrInvalidTimeFormat", raw, err)
		}
	}
}
