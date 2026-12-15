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

func TestCalendarDaysBetween(t *testing.T) {
	t.Parallel()

	// Nil location defaults to UTC.
	t1 := time.Date(2026, time.March, 10, 23, 59, 59, 0, time.UTC)
	t2 := time.Date(2026, time.March, 11, 0, 0, 1, 0, time.UTC)
	if got := timeutil.CalendarDaysBetween(t1, t2, nil); got != 1 {
		t.Fatalf("CalendarDaysBetween(UTC across midnight) = %d, want 1", got)
	}
	if got := timeutil.CalendarDaysBetween(t2, t1, nil); got != -1 {
		t.Fatalf("CalendarDaysBetween(reverse) = %d, want -1", got)
	}

	// Same calendar day in UTC, different time-of-day.
	same1 := time.Date(2026, time.March, 10, 0, 1, 0, 0, time.UTC)
	same2 := time.Date(2026, time.March, 10, 23, 59, 0, 0, time.UTC)
	if got := timeutil.CalendarDaysBetween(same1, same2, time.UTC); got != 0 {
		t.Fatalf("CalendarDaysBetween(same day) = %d, want 0", got)
	}

	// Non-UTC location shifts calendar boundary: 2026-03-10 20:00 UTC is 2026-03-11 01:30 +05:30.
	plus530 := time.FixedZone("UTC+05:30", 5*3600+30*60)
	utcEvening := time.Date(2026, time.March, 10, 20, 0, 0, 0, time.UTC)
	utcMorning := time.Date(2026, time.March, 11, 2, 0, 0, 0, time.UTC)
	if got := timeutil.CalendarDaysBetween(utcEvening, utcMorning, plus530); got != 0 {
		t.Fatalf("CalendarDaysBetween(+05:30 same local day) = %d, want 0", got)
	}

	// Leap year span: 2024-02-28 -> 2024-03-01 is 2 days; 2025-02-28 -> 2025-03-01 is 1 day.
	leapStart := time.Date(2024, time.February, 28, 12, 0, 0, 0, time.UTC)
	leapEnd := time.Date(2024, time.March, 1, 12, 0, 0, 0, time.UTC)
	if got := timeutil.CalendarDaysBetween(leapStart, leapEnd, time.UTC); got != 2 {
		t.Fatalf("CalendarDaysBetween(leap) = %d, want 2", got)
	}
	nonLeapStart := time.Date(2025, time.February, 28, 12, 0, 0, 0, time.UTC)
	nonLeapEnd := time.Date(2025, time.March, 1, 12, 0, 0, 0, time.UTC)
	if got := timeutil.CalendarDaysBetween(nonLeapStart, nonLeapEnd, time.UTC); got != 1 {
		t.Fatalf("CalendarDaysBetween(non-leap) = %d, want 1", got)
	}

	// DST spring-forward (23h day) & fall-back (25h day) in America/New_York.
	ny, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatalf("LoadLocation(America/New_York): %v", err)
	}
	springStart := time.Date(2026, time.March, 8, 0, 30, 0, 0, ny)
	springEnd := time.Date(2026, time.March, 9, 0, 30, 0, 0, ny) // only 23h elapsed
	if got := timeutil.CalendarDaysBetween(springStart, springEnd, ny); got != 1 {
		t.Fatalf("CalendarDaysBetween(DST spring-forward) = %d, want 1", got)
	}
	fallStart := time.Date(2026, time.November, 1, 0, 30, 0, 0, ny)
	fallEnd := time.Date(2026, time.November, 1, 23, 30, 0, 0, ny) // 24h elapsed, same calendar day
	if got := timeutil.CalendarDaysBetween(fallStart, fallEnd, ny); got != 0 {
		t.Fatalf("CalendarDaysBetween(DST fall-back same day) = %d, want 0", got)
	}
}

func TestFiscalYearRange(t *testing.T) {
	t.Parallel()

	// April-start fiscal year before April -> belongs to previous year's FY.
	beforeApr := time.Date(2026, time.March, 31, 23, 59, 59, 0, time.UTC)
	start, end := timeutil.FiscalYearRange(beforeApr, time.April, nil)
	wantStart := time.Date(2025, time.April, 1, 0, 0, 0, 0, time.UTC)
	wantEnd := time.Date(2026, time.March, 31, 23, 59, 59, 999999999, time.UTC)
	if !start.Equal(wantStart) || !end.Equal(wantEnd) || start.Location() != time.UTC || end.Location() != time.UTC {
		t.Fatalf("FiscalYearRange(before April) = (%v, %v), want (%v, %v)", start, end, wantStart, wantEnd)
	}

	// April-start fiscal year on April 1 -> belongs to current year's FY.
	onApr := time.Date(2026, time.April, 1, 0, 0, 0, 0, time.UTC)
	start, end = timeutil.FiscalYearRange(onApr, time.April, time.UTC)
	wantStart = time.Date(2026, time.April, 1, 0, 0, 0, 0, time.UTC)
	wantEnd = time.Date(2027, time.March, 31, 23, 59, 59, 999999999, time.UTC)
	if !start.Equal(wantStart) || !end.Equal(wantEnd) {
		t.Fatalf("FiscalYearRange(on April 1) = (%v, %v), want (%v, %v)", start, end, wantStart, wantEnd)
	}

	// March-start ending on leap day Feb 29.
	in2023 := time.Date(2023, time.June, 15, 10, 0, 0, 0, time.UTC)
	start, end = timeutil.FiscalYearRange(in2023, time.March, time.UTC)
	if start.Format(time.DateOnly) != "2023-03-01" || end.Format(time.DateOnly) != "2024-02-29" {
		t.Fatalf("FiscalYearRange(leap Feb 29) = (%s, %s), want (2023-03-01, 2024-02-29)",
			start.Format(time.DateOnly), end.Format(time.DateOnly))
	}

	// Invalid startMonth defaults to January; custom location preserved.
	loc := time.FixedZone("UTC-05:00", -5*3600)
	for _, invalidMonth := range []time.Month{0, time.Month(13), time.Month(-2)} {
		start, end = timeutil.FiscalYearRange(time.Date(2026, time.July, 4, 12, 0, 0, 0, loc), invalidMonth, loc)
		wantS := time.Date(2026, time.January, 1, 0, 0, 0, 0, loc)
		wantE := time.Date(2026, time.December, 31, 23, 59, 59, 999999999, loc)
		if !start.Equal(wantS) || !end.Equal(wantE) || start.Location() != loc || end.Location() != loc {
			t.Fatalf("FiscalYearRange(invalid month %d) = (%v, %v), want (%v, %v)", invalidMonth, start, end, wantS, wantE)
		}
	}

	// DST-observing zone (America/Havana, midnight DST transitions) preserves exact start/end dates.
	havana, err := time.LoadLocation("America/Havana")
	if err != nil {
		t.Fatalf("LoadLocation(America/Havana): %v", err)
	}
	start, end = timeutil.FiscalYearRange(time.Date(2026, time.June, 1, 12, 0, 0, 0, havana), time.April, havana)
	if start.Format(time.DateOnly) != "2026-04-01" || end.Format(time.DateOnly) != "2027-03-31" {
		t.Fatalf("FiscalYearRange(Havana) = (%s, %s), want (2026-04-01, 2027-03-31)",
			start.Format(time.DateOnly), end.Format(time.DateOnly))
	}
}
