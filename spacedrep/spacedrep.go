// SPDX-License-Identifier: MIT

// Package spacedrep implements the pure mathematical FSRS v4.5 spaced-repetition
// memory scheduling algorithm for deterministic recall interval computation.
package spacedrep

import (
	"errors"
	"math"
	"time"
)

const (
	// FSRS v4.5 power-law forgetting curve parameters:
	// R(t, S) = (1 + factor * t / S)^decay, satisfying R(S, S) = 0.90.
	fsrsDecay  = -0.5
	fsrsFactor = 19.0 / 81.0

	defaultRequestRetention    = 0.90
	defaultMaximumIntervalDays = 36500
	maxSafeIntervalDays        = int(math.MaxInt64 / int64(24*time.Hour))

	minDifficulty = 1.0
	maxDifficulty = 10.0
	minStability  = 0.1
	maxStability  = 365000.0

	againLearningStep = time.Minute
	hardLearningStep  = 5 * time.Minute
	relearningStep    = 10 * time.Minute
)

// defaultWeights holds the standard 17-parameter FSRS v4.5 weight vector (w[0]..w[16]).
var defaultWeights = [17]float64{
	0.4872, 1.4003, 3.7145, 13.8206, // w[0..3]: initial stability S0(G)
	5.1618, 1.2298, // w[4..5]: initial difficulty D0(G)
	0.8975, 0.0310, // w[6..7]: difficulty update & mean reversion
	1.6474, 0.1367, 1.0461, // w[8..10]: recall stability growth
	2.1072, 0.0793, 0.3246, 1.5870, // w[11..14]: lapse stability decay
	0.2272, 2.8755, // w[15..16]: hard penalty & easy bonus
}

// ErrInvalidRating is returned when a review rating is outside [RatingAgain, RatingEasy].
var ErrInvalidRating = errors.New("spacedrep: invalid rating")

// Rating represents the qualitative recall grade assigned during a review.
type Rating int

const (
	// RatingAgain indicates a complete recall lapse requiring immediate relearning.
	RatingAgain Rating = 1
	// RatingHard indicates a successful recall with high cognitive effort.
	RatingHard Rating = 2
	// RatingGood indicates a normal successful recall.
	RatingGood Rating = 3
	// RatingEasy indicates an effortless recall.
	RatingEasy Rating = 4
)

// Valid reports whether r is one of the four defined FSRS ratings (1..4).
func (r Rating) Valid() bool {
	return r >= RatingAgain && r <= RatingEasy
}

// State represents the lifecycle stage of a scheduled memory item.
type State string

const (
	// StateNew indicates an item that has never been reviewed.
	StateNew State = "new"
	// StateLearning indicates a newly introduced item in short-term acquisition.
	StateLearning State = "learning"
	// StateReview indicates a graduated item scheduled on day-level intervals.
	StateReview State = "review"
	// StateRelearning indicates a previously graduated item re-entered after a lapse.
	StateRelearning State = "relearning"
)

// CardState captures the complete deterministic FSRS v4.5 memory state of an item.
type CardState struct {
	Difficulty   float64
	Stability    float64
	Reps         int
	Lapses       int
	State        State
	LastReviewAt time.Time
	DueAt        time.Time
}

// Config configures target recall probability and upper interval bounds.
type Config struct {
	RequestRetention    float64
	MaximumIntervalDays int
}

// DefaultConfig returns the standard FSRS v4.5 configuration targeting 90%
// recall retention with a 36,500-day (100-year) maximum review interval.
func DefaultConfig() Config {
	return Config{
		RequestRetention:    defaultRequestRetention,
		MaximumIntervalDays: defaultMaximumIntervalDays,
	}
}

// Retrievability computes the FSRS v4.5 power-law recall probability
// R(t, S) = (1 + (19/81) * elapsedDays / stability)^(-0.5), clamped to [0, 1].
// Returns 0 for non-positive or non-finite stability (or non-finite elapsedDays),
// and 1 when elapsedDays <= 0 with positive finite stability.
func Retrievability(elapsedDays, stability float64) float64 {
	if !isFinite(elapsedDays) || !isFinite(stability) || stability <= 0 {
		return 0
	}
	if elapsedDays <= 0 {
		return 1
	}
	r := math.Pow(1.0+fsrsFactor*elapsedDays/stability, fsrsDecay)
	return math.Max(0.0, math.Min(1.0, r))
}

// Next advances card deterministically using FSRS v4.5 for the given rating at
// timestamp now and scheduling configuration cfg. Returns ErrInvalidRating when
// rating is not valid.
func Next(card CardState, rating Rating, now time.Time, cfg Config) (CardState, error) {
	if !rating.Valid() {
		return CardState{}, ErrInvalidRating
	}
	effCfg := normalizeConfig(cfg)

	if isNewCard(card) {
		return scheduleInitial(rating, now, effCfg), nil
	}
	return scheduleSubsequent(card, rating, now, effCfg), nil
}

func scheduleInitial(rating Rating, now time.Time, cfg Config) CardState {
	d := initDifficulty(rating)
	s := initStability(rating)
	next := CardState{
		Difficulty:   d,
		Stability:    s,
		Reps:         1,
		Lapses:       0,
		LastReviewAt: now,
	}

	switch rating {
	case RatingAgain:
		next.State = StateLearning
		next.Lapses++
		next.DueAt = now.Add(againLearningStep)
	case RatingHard:
		next.State = StateLearning
		next.DueAt = now.Add(hardLearningStep)
	default:
		next.State = StateReview
		next.DueAt = now.Add(time.Duration(nextIntervalDays(s, cfg)) * 24 * time.Hour)
	}
	return next
}

func scheduleSubsequent(card CardState, rating Rating, now time.Time, cfg Config) CardState {
	elapsedDays := 0.0
	if !card.LastReviewAt.IsZero() && now.After(card.LastReviewAt) {
		elapsedDays = now.Sub(card.LastReviewAt).Hours() / 24.0
	}

	prevDifficulty := clampDifficulty(card.Difficulty)
	prevStability := clampStability(card.Stability)
	r := Retrievability(elapsedDays, prevStability)
	d := nextDifficulty(prevDifficulty, rating)

	next := CardState{
		Difficulty:   d,
		Reps:         card.Reps + 1,
		Lapses:       max(0, card.Lapses),
		LastReviewAt: now,
	}

	if rating == RatingAgain {
		next.Stability = nextForgetStability(d, prevStability, r)
		next.Lapses++
		if card.State == StateLearning {
			next.State = StateLearning
			next.DueAt = now.Add(againLearningStep)
		} else {
			next.State = StateRelearning
			next.DueAt = now.Add(relearningStep)
		}
		return next
	}

	next.Stability = nextRecallStability(d, prevStability, r, rating)
	next.State = StateReview
	next.DueAt = now.Add(time.Duration(nextIntervalDays(next.Stability, cfg)) * 24 * time.Hour)
	return next
}

func normalizeConfig(cfg Config) Config {
	if !isFinite(cfg.RequestRetention) || cfg.RequestRetention <= 0 || cfg.RequestRetention >= 1 {
		cfg.RequestRetention = defaultRequestRetention
	}
	if cfg.MaximumIntervalDays <= 0 {
		cfg.MaximumIntervalDays = defaultMaximumIntervalDays
	} else if cfg.MaximumIntervalDays > maxSafeIntervalDays {
		cfg.MaximumIntervalDays = maxSafeIntervalDays
	}
	return cfg
}

func isNewCard(card CardState) bool {
	return card.State == "" ||
		card.State == StateNew ||
		card.Reps <= 0 ||
		!isFinite(card.Stability) ||
		card.Stability <= 0
}

func initStability(rating Rating) float64 {
	return clampStability(defaultWeights[int(rating)-1])
}

func initDifficulty(rating Rating) float64 {
	raw := defaultWeights[4] - float64(int(rating)-3)*defaultWeights[5]
	return clampDifficulty(raw)
}

func nextDifficulty(d float64, rating Rating) float64 {
	nextD := d - defaultWeights[6]*float64(int(rating)-3)
	reverted := defaultWeights[7]*defaultWeights[4] + (1.0-defaultWeights[7])*nextD
	return clampDifficulty(reverted)
}

func nextRecallStability(d, s, r float64, rating Rating) float64 {
	hardPenalty := 1.0
	if rating == RatingHard {
		hardPenalty = defaultWeights[15]
	}
	easyBonus := 1.0
	if rating == RatingEasy {
		easyBonus = defaultWeights[16]
	}

	growth := math.Exp(defaultWeights[8]) *
		(11.0 - d) *
		math.Pow(s, -defaultWeights[9]) *
		(math.Exp(defaultWeights[10]*(1.0-r)) - 1.0) *
		hardPenalty *
		easyBonus

	return clampStability(s * (growth + 1.0))
}

func nextForgetStability(d, s, r float64) float64 {
	sf := defaultWeights[11] *
		math.Pow(d, -defaultWeights[12]) *
		(math.Pow(s+1.0, defaultWeights[13]) - 1.0) *
		math.Exp(defaultWeights[14]*(1.0-r))
	return clampStability(math.Min(s, sf))
}

func nextIntervalDays(stability float64, cfg Config) int {
	raw := (stability / fsrsFactor) * (math.Pow(cfg.RequestRetention, 1.0/fsrsDecay) - 1.0)
	clamped := math.Max(1.0, math.Min(float64(cfg.MaximumIntervalDays), math.Round(raw)))
	return int(clamped)
}

func clampDifficulty(d float64) float64 {
	if !isFinite(d) {
		return defaultWeights[4]
	}
	return math.Max(minDifficulty, math.Min(maxDifficulty, d))
}

func clampStability(s float64) float64 {
	return math.Max(minStability, math.Min(maxStability, s))
}

func isFinite(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0)
}
