// SPDX-License-Identifier: MIT

// Package budgetguard provides a zero-dependency, concurrency-safe UTC daily
// spend circuit breaker using exact int64 micro-units to avoid floating-point
// drift.
package budgetguard

import (
	"errors"
	"math"
	"sync"
	"time"
)

// MicrosPerUnit is the number of micro-units (1,000,000) in one whole currency unit (for example, 1.00 USD).
const MicrosPerUnit int64 = 1_000_000

// maxSafeMicrosFloat is the largest exact float64 value safely convertible to int64 without signed overflow.
const maxSafeMicrosFloat = float64(1<<63 - 1024)

const secondsPerDay int64 = 86400

var (
	// ErrBudgetExceeded is returned when a spend attempt exceeds the remaining UTC daily budget.
	ErrBudgetExceeded = errors.New("budgetguard: daily budget exceeded")

	// ErrInvalidAmount is returned when a spend amount is negative, NaN, infinite, or overflows int64 micro-units.
	ErrInvalidAmount = errors.New("budgetguard: invalid spend amount")
)

type config struct {
	nowFn func() time.Time
}

// Option configures a Guard created by New.
type Option func(*config)

// WithClock overrides the clock function used to compute UTC day boundaries.
// Nil functions are ignored.
func WithClock(now func() time.Time) Option {
	return func(c *config) {
		if now != nil {
			c.nowFn = now
		}
	}
}

// Snapshot captures an immutable point-in-time view of a Guard's UTC daily budget state.
type Snapshot struct {
	DayUTC          string
	SpentMicros     int64
	LimitMicros     int64
	RemainingMicros int64
	Exhausted       bool
}

// Guard is a concurrency-safe UTC daily spend circuit breaker denominated in
// exact int64 micro-units. A zero-value Guard enforces a 0-micros limit using
// time.Now in UTC.
type Guard struct {
	mu          sync.Mutex
	limitMicros int64
	spentMicros int64
	initialized bool
	dayKey      int64
	dayUTC      string
	nowFn       func() time.Time
}

// New constructs a Guard enforcing dailyLimitMicros per UTC calendar day.
// Negative limits are clamped to 0 (allowing only zero-cost operations).
func New(dailyLimitMicros int64, opts ...Option) *Guard {
	if dailyLimitMicros < 0 {
		dailyLimitMicros = 0
	}
	cfg := config{nowFn: time.Now}
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	return &Guard{
		limitMicros: dailyLimitMicros,
		nowFn:       cfg.nowFn,
	}
}

// USDToMicros converts a non-negative finite USD amount to rounded int64 microdollars.
// It rejects NaN, +/-Inf, negative values, and amounts overflowing int64 micro-units.
func USDToMicros(amountUSD float64) (int64, error) {
	if math.IsNaN(amountUSD) || math.IsInf(amountUSD, 0) || amountUSD < 0 {
		return 0, ErrInvalidAmount
	}
	scaled := math.Round(amountUSD * float64(MicrosPerUnit))
	if math.IsInf(scaled, 0) || scaled > maxSafeMicrosFloat {
		return 0, ErrInvalidAmount
	}
	return int64(scaled), nil
}

// Allow attempts to reserve costMicros from today's UTC budget and reports whether
// the spend was permitted. Negative amounts or nil guards return false.
func (g *Guard) Allow(costMicros int64) bool {
	_, err := g.TrySpend(costMicros)
	return err == nil
}

// TrySpend atomically checks and reserves costMicros from today's UTC budget,
// rolling over monotonically at UTC midnight. It returns the remaining budget in
// micro-units on both success and ErrBudgetExceeded.
func (g *Guard) TrySpend(costMicros int64) (remaining int64, err error) {
	if costMicros < 0 {
		return 0, ErrInvalidAmount
	}
	if g == nil {
		return 0, ErrBudgetExceeded
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	g.rolloverLocked()
	rem := g.limitMicros - g.spentMicros
	if costMicros > rem {
		return rem, ErrBudgetExceeded
	}
	g.spentMicros += costMicros
	return g.limitMicros - g.spentMicros, nil
}

// ReserveUSD converts amountUSD to microdollars via USDToMicros and reserves it
// atomically from today's UTC budget. Strictly positive sub-microdollar amounts
// that round to 0 are conservatively charged 1 micro-unit fail-closed so repeated
// tiny charges cannot bypass the daily limit.
func (g *Guard) ReserveUSD(amountUSD float64) error {
	micros, err := USDToMicros(amountUSD)
	if err != nil {
		return err
	}
	if amountUSD > 0 && micros == 0 {
		micros = 1
	}
	_, err = g.TrySpend(micros)
	return err
}

// Refund returns costMicros to today's UTC budget, clamped so spent never drops
// below zero. Non-positive amounts and nil guards are ignored.
func (g *Guard) Refund(costMicros int64) {
	if g == nil || costMicros <= 0 {
		return
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	g.rolloverLocked()
	if costMicros >= g.spentMicros {
		g.spentMicros = 0
		return
	}
	g.spentMicros -= costMicros
}

// Snapshot returns the current UTC day, spent amount, limit, remaining budget,
// and exhaustion flag after applying any pending UTC midnight rollover.
func (g *Guard) Snapshot() Snapshot {
	if g == nil {
		return Snapshot{
			DayUTC:    time.Now().UTC().Format(time.DateOnly),
			Exhausted: true,
		}
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	g.rolloverLocked()
	rem := g.limitMicros - g.spentMicros
	return Snapshot{
		DayUTC:          g.dayUTC,
		SpentMicros:     g.spentMicros,
		LimitMicros:     g.limitMicros,
		RemainingMicros: rem,
		Exhausted:       rem == 0,
	}
}

func (g *Guard) nowUTC() time.Time {
	if g.nowFn != nil {
		return g.nowFn().UTC()
	}
	return time.Now().UTC()
}

func (g *Guard) rolloverLocked() {
	now := g.nowUTC()
	day := utcEpochDay(now)
	if !g.initialized || day > g.dayKey {
		g.initialized = true
		g.dayKey = day
		g.dayUTC = now.Format(time.DateOnly)
		g.spentMicros = 0
	}
}

func utcEpochDay(t time.Time) int64 {
	sec := t.Unix()
	day := sec / secondsPerDay
	if sec < 0 && sec%secondsPerDay != 0 {
		day--
	}
	return day
}
