// SPDX-License-Identifier: MIT

package spacedrep_test

import (
	"errors"
	"fmt"
	"math"
	"testing"
	"time"

	"github.com/abeta-dev/go-libs/spacedrep"
)

func TestRatingValid(t *testing.T) {
	t.Parallel()

	for _, r := range []spacedrep.Rating{spacedrep.RatingAgain, spacedrep.RatingHard, spacedrep.RatingGood, spacedrep.RatingEasy} {
		if !r.Valid() {
			t.Fatalf("Rating(%d).Valid() = false, want true", r)
		}
	}
	for _, r := range []spacedrep.Rating{0, -1, 5, 99} {
		if r.Valid() {
			t.Fatalf("Rating(%d).Valid() = true, want false", r)
		}
	}
}

func TestDefaultConfig(t *testing.T) {
	t.Parallel()

	cfg := spacedrep.DefaultConfig()
	if cfg.RequestRetention != 0.90 || cfg.MaximumIntervalDays != 36500 {
		t.Fatalf("DefaultConfig() = %+v, want {0.90, 36500}", cfg)
	}
}

func TestRetrievability(t *testing.T) {
	t.Parallel()

	// Exact FSRS v4.5 identity: R(S, S) == 0.90.
	rAtS := spacedrep.Retrievability(10.0, 10.0)
	if math.Abs(rAtS-0.90) > 1e-12 {
		t.Fatalf("Retrievability(10, 10) = %.15f, want 0.90", rAtS)
	}

	// Zero or negative elapsed time yields 1.0.
	if got := spacedrep.Retrievability(0, 5.0); got != 1.0 {
		t.Fatalf("Retrievability(0, 5) = %v, want 1", got)
	}
	if got := spacedrep.Retrievability(-2, 5.0); got != 1.0 {
		t.Fatalf("Retrievability(-2, 5) = %v, want 1", got)
	}

	// Strictly decreasing over elapsed time.
	r1 := spacedrep.Retrievability(1.0, 10.0)
	r2 := spacedrep.Retrievability(30.0, 10.0)
	if !(r1 > rAtS && rAtS > r2 && r2 > 0) {
		t.Fatalf("expected 1 > r1(%v) > 0.9 > r2(%v) > 0", r1, r2)
	}

	// Invalid / non-finite / non-positive stability inputs yield 0.
	invalidPairs := [][2]float64{
		{1, 0},
		{1, -5},
		{1, math.NaN()},
		{1, math.Inf(1)},
		{math.NaN(), 5},
		{math.Inf(1), 5},
	}
	for _, pair := range invalidPairs {
		if got := spacedrep.Retrievability(pair[0], pair[1]); got != 0 {
			t.Fatalf("Retrievability(%v, %v) = %v, want 0", pair[0], pair[1], got)
		}
	}
}

func TestNext_InitialRatingsAndOrdering(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 15, 9, 0, 0, 0, time.UTC)
	cfg := spacedrep.DefaultConfig()
	blank := spacedrep.CardState{}

	again, err := spacedrep.Next(blank, spacedrep.RatingAgain, now, cfg)
	if err != nil {
		t.Fatalf("Next(Again) error: %v", err)
	}
	hard, err := spacedrep.Next(blank, spacedrep.RatingHard, now, cfg)
	if err != nil {
		t.Fatalf("Next(Hard) error: %v", err)
	}
	good, err := spacedrep.Next(blank, spacedrep.RatingGood, now, cfg)
	if err != nil {
		t.Fatalf("Next(Good) error: %v", err)
	}
	easy, err := spacedrep.Next(blank, spacedrep.RatingEasy, now, cfg)
	if err != nil {
		t.Fatalf("Next(Easy) error: %v", err)
	}

	if again.State != spacedrep.StateLearning || again.Lapses != 1 || again.Reps != 1 {
		t.Fatalf("unexpected Again initial state: %+v", again)
	}
	if hard.State != spacedrep.StateLearning || hard.Lapses != 0 || hard.Reps != 1 {
		t.Fatalf("unexpected Hard initial state: %+v", hard)
	}
	if good.State != spacedrep.StateReview || good.Lapses != 0 || good.Reps != 1 {
		t.Fatalf("unexpected Good initial state: %+v", good)
	}
	if easy.State != spacedrep.StateReview || easy.Lapses != 0 || easy.Reps != 1 {
		t.Fatalf("unexpected Easy initial state: %+v", easy)
	}

	// Stability strictly increases across Again < Hard < Good < Easy; difficulty strictly decreases.
	if !(again.Stability < hard.Stability && hard.Stability < good.Stability && good.Stability < easy.Stability) {
		t.Fatalf("stability not monotonic: again=%v hard=%v good=%v easy=%v", again.Stability, hard.Stability, good.Stability, easy.Stability)
	}
	if !(again.Difficulty > hard.Difficulty && hard.Difficulty > good.Difficulty && good.Difficulty > easy.Difficulty) {
		t.Fatalf("difficulty not monotonic: again=%v hard=%v good=%v easy=%v", again.Difficulty, hard.Difficulty, good.Difficulty, easy.Difficulty)
	}
	if !again.DueAt.Before(hard.DueAt) || !hard.DueAt.Before(good.DueAt) || !good.DueAt.Before(easy.DueAt) {
		t.Fatalf("due dates not monotonic: again=%v hard=%v good=%v easy=%v", again.DueAt, hard.DueAt, good.DueAt, easy.DueAt)
	}
}

func TestNext_SubsequentTransitionsAndEdgeCases(t *testing.T) {
	t.Parallel()

	t0 := time.Date(2026, time.January, 1, 8, 0, 0, 0, time.UTC)
	cfg := spacedrep.DefaultConfig()

	// Invalid rating rejected.
	if _, err := spacedrep.Next(spacedrep.CardState{}, spacedrep.Rating(0), t0, cfg); !errors.Is(err, spacedrep.ErrInvalidRating) {
		t.Fatalf("Next(invalid) err = %v, want ErrInvalidRating", err)
	}

	// Learning card rated Again stays in StateLearning.
	learningCard, err := spacedrep.Next(spacedrep.CardState{}, spacedrep.RatingAgain, t0, cfg)
	if err != nil {
		t.Fatalf("initial Again failed: %v", err)
	}
	stillLearning, err := spacedrep.Next(learningCard, spacedrep.RatingAgain, t0.Add(2*time.Minute), cfg)
	if err != nil {
		t.Fatalf("subsequent learning Again failed: %v", err)
	}
	if stillLearning.State != spacedrep.StateLearning || stillLearning.Lapses != 2 || stillLearning.Reps != 2 {
		t.Fatalf("unexpected learning relapse state: %+v", stillLearning)
	}

	// Graduate to review, then test Hard, Good, Easy, and Lapse -> StateRelearning.
	reviewCard, err := spacedrep.Next(spacedrep.CardState{}, spacedrep.RatingGood, t0, cfg)
	if err != nil {
		t.Fatalf("initial Good failed: %v", err)
	}
	t1 := reviewCard.DueAt

	afterHard, err := spacedrep.Next(reviewCard, spacedrep.RatingHard, t1, cfg)
	if err != nil {
		t.Fatalf("review Hard failed: %v", err)
	}
	afterGood, err := spacedrep.Next(reviewCard, spacedrep.RatingGood, t1, cfg)
	if err != nil {
		t.Fatalf("review Good failed: %v", err)
	}
	afterEasy, err := spacedrep.Next(reviewCard, spacedrep.RatingEasy, t1, cfg)
	if err != nil {
		t.Fatalf("review Easy failed: %v", err)
	}
	if !(afterHard.Stability < afterGood.Stability && afterGood.Stability < afterEasy.Stability) {
		t.Fatalf("subsequent stability ordering violated: hard=%v good=%v easy=%v", afterHard.Stability, afterGood.Stability, afterEasy.Stability)
	}

	lapsed, err := spacedrep.Next(afterEasy, spacedrep.RatingAgain, afterEasy.DueAt, cfg)
	if err != nil {
		t.Fatalf("review Again failed: %v", err)
	}
	if lapsed.State != spacedrep.StateRelearning || lapsed.Lapses != 1 || lapsed.Stability >= afterEasy.Stability {
		t.Fatalf("unexpected lapsed state: %+v (prev stability=%v)", lapsed, afterEasy.Stability)
	}

	// Config normalization (zero/invalid RequestRetention and MaximumIntervalDays).
	clampedCfg := spacedrep.Config{RequestRetention: 0, MaximumIntervalDays: 0}
	normRes, err := spacedrep.Next(reviewCard, spacedrep.RatingGood, t1, clampedCfg)
	if err != nil {
		t.Fatalf("Next(zero cfg) failed: %v", err)
	}
	if !normRes.DueAt.Equal(afterGood.DueAt) {
		t.Fatalf("zero cfg did not normalize to DefaultConfig: got %v, want %v", normRes.DueAt, afterGood.DueAt)
	}

	// MaximumIntervalDays cap enforcement & NaN incoming difficulty clamping.
	cappedCard := spacedrep.CardState{
		Difficulty:   math.NaN(),
		Stability:    1000,
		Reps:         10,
		State:        spacedrep.StateReview,
		LastReviewAt: t0,
	}
	capped, err := spacedrep.Next(cappedCard, spacedrep.RatingEasy, t0.Add(30*24*time.Hour), spacedrep.Config{
		RequestRetention:    0.90,
		MaximumIntervalDays: 30,
	})
	if err != nil {
		t.Fatalf("Next(capped) failed: %v", err)
	}
	if capped.Difficulty < 1.0 || capped.Difficulty > 10.0 {
		t.Fatalf("Difficulty %v out of [1, 10]", capped.Difficulty)
	}
	wantDue := t0.Add(60 * 24 * time.Hour)
	if !capped.DueAt.Equal(wantDue) {
		t.Fatalf("DueAt = %v, want %v (capped at 30 days)", capped.DueAt, wantDue)
	}
}

func ExampleNext() {
	now := time.Date(2026, time.December, 15, 9, 0, 0, 0, time.UTC)
	card, _ := spacedrep.Next(spacedrep.CardState{}, spacedrep.RatingGood, now, spacedrep.DefaultConfig())
	days := int(card.DueAt.Sub(now).Hours() / 24)
	fmt.Printf("state=%s reps=%d interval_days=%d\n", card.State, card.Reps, days)
	// Output:
	// state=review reps=1 interval_days=4
}
