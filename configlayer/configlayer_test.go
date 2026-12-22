// SPDX-License-Identifier: MIT

package configlayer_test

import (
	"math"
	"testing"

	"github.com/abeta-dev/go-libs/configlayer"
)

func ptr[T any](v T) *T { return &v }

func TestMergePolicyString(t *testing.T) {
	t.Parallel()

	cases := []struct {
		p    configlayer.MergePolicy
		want string
	}{
		{configlayer.PolicyLastWins, "last_wins"},
		{configlayer.PolicyMostRestrictiveMin, "most_restrictive_min"},
		{configlayer.PolicyMostRestrictiveMax, "most_restrictive_max"},
		{configlayer.PolicyMostRestrictiveAND, "most_restrictive_and"},
		{configlayer.PolicyMostRestrictiveOR, "most_restrictive_or"},
		{configlayer.PolicyPositiveCap, "positive_cap"},
		{configlayer.MergePolicy(99), "unknown"},
	}
	for _, tc := range cases {
		if got := tc.p.String(); got != tc.want {
			t.Errorf("MergePolicy(%d).String() = %q, want %q", tc.p, got, tc.want)
		}
	}
}

func TestResolveInt(t *testing.T) {
	t.Parallel()

	t.Run("default_and_nil_layers", func(t *testing.T) {
		res := configlayer.ResolveInt(
			configlayer.IntRule{Key: "max_retries", Default: 3, Min: 1, Max: 10, Policy: configlayer.PolicyLastWins},
			configlayer.Layer[int]{Name: "org", Value: nil},
			configlayer.Layer[int]{Name: "team", Value: nil},
		)
		if res.Value != 3 || res.WinningLayer != configlayer.DefaultLayerName || res.Clamped {
			t.Fatalf("unexpected default resolution: %+v", res)
		}
	})

	t.Run("last_wins_and_clamping", func(t *testing.T) {
		rule := configlayer.IntRule{Key: "rate_limit", Default: 100, Min: 10, Max: 500, Policy: configlayer.PolicyLastWins}

		res := configlayer.ResolveInt(rule,
			configlayer.Layer[int]{Name: "org", Value: ptr(200)},
			configlayer.Layer[int]{Name: "user", Value: ptr(900)},
		)
		if res.Value != 500 || res.WinningLayer != "user" || !res.Clamped {
			t.Fatalf("expected upper clamp to 500, got %+v", res)
		}

		resLow := configlayer.ResolveInt(rule,
			configlayer.Layer[int]{Name: "org", Value: ptr(2)},
		)
		if resLow.Value != 10 || resLow.WinningLayer != "org" || !resLow.Clamped {
			t.Fatalf("expected lower clamp to 10, got %+v", resLow)
		}
	})

	t.Run("most_restrictive_min_and_max", func(t *testing.T) {
		minRule := configlayer.IntRule{Key: "session_ttl", Default: 3600, Min: 60, Max: 86400, Policy: configlayer.PolicyMostRestrictiveMin}
		resMin := configlayer.ResolveInt(minRule,
			configlayer.Layer[int]{Name: "global", Value: ptr(7200)},
			configlayer.Layer[int]{Name: "org", Value: ptr(900)},
			configlayer.Layer[int]{Name: "user", Value: ptr(3600)},
		)
		if resMin.Value != 900 || resMin.WinningLayer != "org" || resMin.Clamped {
			t.Fatalf("expected org 900, got %+v", resMin)
		}

		maxRule := configlayer.IntRule{Key: "min_password_len", Default: 12, Min: 8, Max: 128, Policy: configlayer.PolicyMostRestrictiveMax}
		resMax := configlayer.ResolveInt(maxRule,
			configlayer.Layer[int]{Name: "global", Value: ptr(12)},
			configlayer.Layer[int]{Name: "org", Value: ptr(20)},
			configlayer.Layer[int]{Name: "user", Value: ptr(14)},
		)
		if resMax.Value != 20 || resMax.WinningLayer != "org" || resMax.Clamped {
			t.Fatalf("expected org 20, got %+v", resMax)
		}
	})

	t.Run("unbounded_and_lower_only_bounds", func(t *testing.T) {
		unbounded := configlayer.ResolveInt(
			configlayer.IntRule{Key: "offset", Default: 0, Policy: configlayer.PolicyLastWins},
			configlayer.Layer[int]{Name: "env", Value: ptr(-42)},
		)
		if unbounded.Value != -42 || unbounded.Clamped {
			t.Fatalf("expected unbounded -42, got %+v", unbounded)
		}

		lowerOnlyClamped := configlayer.ResolveInt(
			configlayer.IntRule{Key: "min_workers", Default: 1, Min: 4, Max: 0},
			configlayer.Layer[int]{Name: "env", Value: ptr(2)},
		)
		if lowerOnlyClamped.Value != 4 || !lowerOnlyClamped.Clamped {
			t.Fatalf("expected lower-only clamp to 4, got %+v", lowerOnlyClamped)
		}

		lowerOnlyOK := configlayer.ResolveInt(
			configlayer.IntRule{Key: "min_workers", Default: 1, Min: 4, Max: 0},
			configlayer.Layer[int]{Name: "env", Value: ptr(16)},
		)
		if lowerOnlyOK.Value != 16 || lowerOnlyOK.Clamped {
			t.Fatalf("expected lower-only 16 unclamped, got %+v", lowerOnlyOK)
		}
	})

	t.Run("positive_cap", func(t *testing.T) {
		rule := configlayer.IntRule{Key: "daily_limit", Default: 0, Policy: configlayer.PolicyPositiveCap}

		res := configlayer.ResolveInt(rule,
			configlayer.Layer[int]{Name: "global", Value: ptr(0)},
			configlayer.Layer[int]{Name: "org", Value: ptr(500)},
			configlayer.Layer[int]{Name: "team", Value: ptr(200)},
			configlayer.Layer[int]{Name: "user", Value: ptr(0)},
			configlayer.Layer[int]{Name: "override", Value: ptr(300)},
			configlayer.Layer[int]{Name: "tie", Value: ptr(200)},
		)
		if res.Value != 200 || res.WinningLayer != "team" || res.Clamped {
			t.Fatalf("expected team 200 unclamped, got %+v", res)
		}

		negClamped := configlayer.ResolveInt(
			configlayer.IntRule{Key: "daily_limit", Default: 0, Min: -50, Max: -10, Policy: configlayer.PolicyPositiveCap},
			configlayer.Layer[int]{Name: "org", Value: ptr(25)},
		)
		if negClamped.Value != 0 || negClamped.WinningLayer != "org" || !negClamped.Clamped {
			t.Fatalf("expected negative-bound PolicyPositiveCap clamped to 0, got %+v", negClamped)
		}
	})
}

func TestResolveInt64(t *testing.T) {
	t.Parallel()

	t.Run("default_and_nil_layers", func(t *testing.T) {
		res := configlayer.ResolveInt64(
			configlayer.Int64Rule{Key: "max_payload_bytes", Default: 1 << 34, Min: 1024, Max: 1 << 40, Policy: configlayer.PolicyLastWins},
			configlayer.Layer[int64]{Name: "org", Value: nil},
			configlayer.Layer[int64]{Name: "team", Value: nil},
		)
		if res.Value != 1<<34 || res.WinningLayer != configlayer.DefaultLayerName || res.Clamped {
			t.Fatalf("unexpected default resolution: %+v", res)
		}
	})

	t.Run("last_wins_and_clamping_64bit", func(t *testing.T) {
		const (
			minBytes = int64(1 << 30)
			maxBytes = int64(1 << 40)
		)
		rule := configlayer.Int64Rule{
			Key:     "storage_quota_bytes",
			Default: int64(1 << 32),
			Min:     minBytes,
			Max:     maxBytes,
			Policy:  configlayer.PolicyLastWins,
		}

		resHigh := configlayer.ResolveInt64(rule,
			configlayer.Layer[int64]{Name: "org", Value: ptr(int64(1 << 35))},
			configlayer.Layer[int64]{Name: "user", Value: ptr(int64(1 << 45))},
		)
		if resHigh.Value != maxBytes || resHigh.WinningLayer != "user" || !resHigh.Clamped {
			t.Fatalf("expected upper clamp to %d, got %+v", maxBytes, resHigh)
		}

		resLow := configlayer.ResolveInt64(rule,
			configlayer.Layer[int64]{Name: "org", Value: ptr(int64(512))},
		)
		if resLow.Value != minBytes || resLow.WinningLayer != "org" || !resLow.Clamped {
			t.Fatalf("expected lower clamp to %d, got %+v", minBytes, resLow)
		}

		resUnbounded := configlayer.ResolveInt64(
			configlayer.Int64Rule{Key: "delta", Default: 0, Policy: configlayer.PolicyLastWins},
			configlayer.Layer[int64]{Name: "env", Value: ptr(int64(math.MinInt64))},
		)
		if resUnbounded.Value != math.MinInt64 || resUnbounded.WinningLayer != "env" || resUnbounded.Clamped {
			t.Fatalf("expected unbounded MinInt64, got %+v", resUnbounded)
		}

		lowerOnlyClamped := configlayer.ResolveInt64(
			configlayer.Int64Rule{Key: "min_budget", Default: 0, Min: 1000, Max: 0},
			configlayer.Layer[int64]{Name: "env", Value: ptr(int64(500))},
		)
		if lowerOnlyClamped.Value != 1000 || lowerOnlyClamped.WinningLayer != "env" || !lowerOnlyClamped.Clamped {
			t.Fatalf("expected lower-only clamp to 1000, got %+v", lowerOnlyClamped)
		}

		lowerOnlyOK := configlayer.ResolveInt64(
			configlayer.Int64Rule{Key: "min_budget", Default: 0, Min: 1000, Max: 0},
			configlayer.Layer[int64]{Name: "env", Value: ptr(int64(math.MaxInt64))},
		)
		if lowerOnlyOK.Value != math.MaxInt64 || lowerOnlyOK.WinningLayer != "env" || lowerOnlyOK.Clamped {
			t.Fatalf("expected lower-only MaxInt64 unclamped, got %+v", lowerOnlyOK)
		}
	})

	t.Run("most_restrictive_min_and_max", func(t *testing.T) {
		minRule := configlayer.Int64Rule{
			Key:     "retention_ms",
			Default: 86_400_000,
			Min:     60_000,
			Max:     31_536_000_000,
			Policy:  configlayer.PolicyMostRestrictiveMin,
		}
		resMin := configlayer.ResolveInt64(minRule,
			configlayer.Layer[int64]{Name: "global", Value: ptr(int64(7_200_000))},
			configlayer.Layer[int64]{Name: "org", Value: ptr(int64(900_000))},
			configlayer.Layer[int64]{Name: "team", Value: ptr(int64(900_000))},
			configlayer.Layer[int64]{Name: "user", Value: ptr(int64(3_600_000))},
		)
		if resMin.Value != 900_000 || resMin.WinningLayer != "org" || resMin.Clamped {
			t.Fatalf("expected org 900000 (tie preserves org), got %+v", resMin)
		}

		maxRule := configlayer.Int64Rule{
			Key:     "min_key_bits",
			Default: 2048,
			Min:     1024,
			Max:     16384,
			Policy:  configlayer.PolicyMostRestrictiveMax,
		}
		resMax := configlayer.ResolveInt64(maxRule,
			configlayer.Layer[int64]{Name: "global", Value: ptr(int64(2048))},
			configlayer.Layer[int64]{Name: "org", Value: ptr(int64(4096))},
			configlayer.Layer[int64]{Name: "team", Value: ptr(int64(4096))},
			configlayer.Layer[int64]{Name: "user", Value: ptr(int64(3072))},
		)
		if resMax.Value != 4096 || resMax.WinningLayer != "org" || resMax.Clamped {
			t.Fatalf("expected org 4096 (tie preserves org), got %+v", resMax)
		}
	})

	t.Run("positive_cap_monotonic_and_provenance", func(t *testing.T) {
		rule := configlayer.Int64Rule{
			Key:     "max_amount_minor",
			Default: 0,
			Policy:  configlayer.PolicyPositiveCap,
		}

		// 0 unlimited -> positive cap -> tighter cap -> attempted relaxation back to 0,
		// negative, looser positive cap, and equal tie preserving earlier provenance.
		res := configlayer.ResolveInt64(rule,
			configlayer.Layer[int64]{Name: "global", Value: ptr(int64(0))},
			configlayer.Layer[int64]{Name: "org", Value: ptr(int64(5_000_000_000))},
			configlayer.Layer[int64]{Name: "workspace", Value: ptr(int64(2_500_000_000))},
			configlayer.Layer[int64]{Name: "relax_zero", Value: ptr(int64(0))},
			configlayer.Layer[int64]{Name: "relax_neg", Value: ptr(int64(-100))},
			configlayer.Layer[int64]{Name: "relax_higher", Value: ptr(int64(9_000_000_000))},
			configlayer.Layer[int64]{Name: "tie_equal", Value: ptr(int64(2_500_000_000))},
			configlayer.Layer[int64]{Name: "nil_layer", Value: nil},
		)
		if res.Value != 2_500_000_000 || res.WinningLayer != "workspace" || res.Clamped {
			t.Fatalf("expected workspace 2500000000 unclamped, got %+v", res)
		}

		// All unlimited (0) preserves earliest layer provenance.
		allZero := configlayer.ResolveInt64(rule,
			configlayer.Layer[int64]{Name: "global", Value: ptr(int64(0))},
			configlayer.Layer[int64]{Name: "org", Value: ptr(int64(0))},
			configlayer.Layer[int64]{Name: "team", Value: ptr(int64(-50))},
		)
		if allZero.Value != 0 || allZero.WinningLayer != "global" || allZero.Clamped {
			t.Fatalf("expected global 0 unclamped, got %+v", allZero)
		}

		// Positive cap starting from earliest layer cannot be relaxed to 0.
		earlyCap := configlayer.ResolveInt64(rule,
			configlayer.Layer[int64]{Name: "global", Value: ptr(int64(math.MaxInt64))},
			configlayer.Layer[int64]{Name: "org", Value: ptr(int64(0))},
		)
		if earlyCap.Value != math.MaxInt64 || earlyCap.WinningLayer != "global" || earlyCap.Clamped {
			t.Fatalf("expected global MaxInt64 unclamped, got %+v", earlyCap)
		}

		// Invalid negative base layer is replaced cleanly when a positive cap appears.
		negThenPos := configlayer.ResolveInt64(rule,
			configlayer.Layer[int64]{Name: "global", Value: ptr(int64(-10))},
			configlayer.Layer[int64]{Name: "org", Value: ptr(int64(750))},
		)
		if negThenPos.Value != 750 || negThenPos.WinningLayer != "org" || negThenPos.Clamped {
			t.Fatalf("expected org 750 unclamped, got %+v", negThenPos)
		}
	})

	t.Run("positive_cap_clamping_and_negative_normalization", func(t *testing.T) {
		// Unbounded rule clamps negative-only resolved values to 0.
		negOnly := configlayer.ResolveInt64(
			configlayer.Int64Rule{Key: "cap", Default: 0, Policy: configlayer.PolicyPositiveCap},
			configlayer.Layer[int64]{Name: "org", Value: ptr(int64(-42))},
		)
		if negOnly.Value != 0 || negOnly.WinningLayer != "org" || !negOnly.Clamped {
			t.Fatalf("expected negative-only layer clamped to 0, got %+v", negOnly)
		}

		// Negative default with no non-nil layers clamps to 0.
		negDefault := configlayer.ResolveInt64(
			configlayer.Int64Rule{Key: "cap", Default: -7, Policy: configlayer.PolicyPositiveCap},
			configlayer.Layer[int64]{Name: "org", Value: nil},
		)
		if negDefault.Value != 0 || negDefault.WinningLayer != configlayer.DefaultLayerName || !negDefault.Clamped {
			t.Fatalf("expected negative default clamped to 0, got %+v", negDefault)
		}

		// Bounded [0, max] rule preserves Clamped=true when negative value is normalized.
		boundedNeg := configlayer.ResolveInt64(
			configlayer.Int64Rule{Key: "cap", Default: 0, Min: 0, Max: 10_000, Policy: configlayer.PolicyPositiveCap},
			configlayer.Layer[int64]{Name: "org", Value: ptr(int64(-5))},
		)
		if boundedNeg.Value != 0 || boundedNeg.WinningLayer != "org" || !boundedNeg.Clamped {
			t.Fatalf("expected bounded negative clamped to 0 with Clamped=true, got %+v", boundedNeg)
		}

		// Bounded [0, max] clamps positive caps above Max while leaving 0 unlimited unclamped.
		boundedRule := configlayer.Int64Rule{
			Key:     "cap",
			Default: 0,
			Min:     0,
			Max:     10_000,
			Policy:  configlayer.PolicyPositiveCap,
		}
		resOverMax := configlayer.ResolveInt64(boundedRule,
			configlayer.Layer[int64]{Name: "global", Value: ptr(int64(0))},
			configlayer.Layer[int64]{Name: "org", Value: ptr(int64(50_000))},
			configlayer.Layer[int64]{Name: "team", Value: ptr(int64(25_000))},
		)
		if resOverMax.Value != 10_000 || resOverMax.WinningLayer != "team" || !resOverMax.Clamped {
			t.Fatalf("expected team clamped to 10000, got %+v", resOverMax)
		}

		resBoundedZero := configlayer.ResolveInt64(boundedRule,
			configlayer.Layer[int64]{Name: "global", Value: ptr(int64(0))},
		)
		if resBoundedZero.Value != 0 || resBoundedZero.WinningLayer != "global" || resBoundedZero.Clamped {
			t.Fatalf("expected global 0 unclamped under [0, 10000], got %+v", resBoundedZero)
		}

		// Positive default with no non-nil layers preserves default provenance;
		// first non-nil layer initializes base state consistently with ResolveInt.
		posDef := configlayer.ResolveInt64(
			configlayer.Int64Rule{Key: "cap", Default: 500, Policy: configlayer.PolicyPositiveCap},
			configlayer.Layer[int64]{Name: "org", Value: nil},
		)
		if posDef.Value != 500 || posDef.WinningLayer != configlayer.DefaultLayerName || posDef.Clamped {
			t.Fatalf("expected default 500 unclamped, got %+v", posDef)
		}

		firstZero := configlayer.ResolveInt64(
			configlayer.Int64Rule{Key: "cap", Default: 500, Policy: configlayer.PolicyPositiveCap},
			configlayer.Layer[int64]{Name: "global", Value: ptr(int64(0))},
		)
		if firstZero.Value != 0 || firstZero.WinningLayer != "global" || firstZero.Clamped {
			t.Fatalf("expected global 0 unclamped, got %+v", firstZero)
		}

		// Negative base followed by zero preserves clamping signal and normalizes to 0.
		negThenZero := configlayer.ResolveInt64(
			configlayer.Int64Rule{Key: "cap", Default: 0, Policy: configlayer.PolicyPositiveCap},
			configlayer.Layer[int64]{Name: "org", Value: ptr(int64(-10))},
			configlayer.Layer[int64]{Name: "team", Value: ptr(int64(0))},
		)
		if negThenZero.Value != 0 || negThenZero.WinningLayer != "org" || !negThenZero.Clamped {
			t.Fatalf("expected org normalized to 0 with Clamped=true, got %+v", negThenZero)
		}

		// Hard [Min, Max] lower bound clamps positive caps below Min and unlimited 0 up to Min.
		minBoundRule := configlayer.Int64Rule{Key: "cap", Default: 0, Min: 100, Max: 1000, Policy: configlayer.PolicyPositiveCap}
		resBelowMin := configlayer.ResolveInt64(minBoundRule,
			configlayer.Layer[int64]{Name: "global", Value: ptr(int64(0))},
			configlayer.Layer[int64]{Name: "org", Value: ptr(int64(50))},
		)
		if resBelowMin.Value != 100 || resBelowMin.WinningLayer != "org" || !resBelowMin.Clamped {
			t.Fatalf("expected org clamped up to 100, got %+v", resBelowMin)
		}

		resZeroMinBound := configlayer.ResolveInt64(minBoundRule,
			configlayer.Layer[int64]{Name: "global", Value: ptr(int64(0))},
		)
		if resZeroMinBound.Value != 100 || resZeroMinBound.WinningLayer != "global" || !resZeroMinBound.Clamped {
			t.Fatalf("expected global 0 clamped up to Min=100, got %+v", resZeroMinBound)
		}

		// Negative [Min, Max] bounds must never force PolicyPositiveCap below 0.
		negBoundsPosLayer := configlayer.ResolveInt64(
			configlayer.Int64Rule{Key: "cap", Default: 0, Min: -100, Max: -10, Policy: configlayer.PolicyPositiveCap},
			configlayer.Layer[int64]{Name: "org", Value: ptr(int64(50))},
		)
		if negBoundsPosLayer.Value != 0 || negBoundsPosLayer.WinningLayer != "org" || !negBoundsPosLayer.Clamped {
			t.Fatalf("expected negative-bound PolicyPositiveCap clamped to 0, got %+v", negBoundsPosLayer)
		}

		negMinPosMax := configlayer.ResolveInt64(
			configlayer.Int64Rule{Key: "cap", Default: 0, Min: -100, Max: 10_000, Policy: configlayer.PolicyPositiveCap},
			configlayer.Layer[int64]{Name: "org", Value: ptr(int64(-5))},
		)
		if negMinPosMax.Value != 0 || negMinPosMax.WinningLayer != "org" || !negMinPosMax.Clamped {
			t.Fatalf("expected negative value under [-100, 10000] clamped to 0, got %+v", negMinPosMax)
		}

		// Extreme int64 boundaries under PolicyPositiveCap and full-range bounds.
		minIntOnly := configlayer.ResolveInt64(
			configlayer.Int64Rule{Key: "cap", Default: 0, Policy: configlayer.PolicyPositiveCap},
			configlayer.Layer[int64]{Name: "org", Value: ptr(int64(math.MinInt64))},
		)
		if minIntOnly.Value != 0 || minIntOnly.WinningLayer != "org" || !minIntOnly.Clamped {
			t.Fatalf("expected MinInt64 clamped to 0, got %+v", minIntOnly)
		}

		minToMaxToOne := configlayer.ResolveInt64(
			configlayer.Int64Rule{Key: "cap", Default: 0, Min: math.MinInt64, Max: math.MaxInt64, Policy: configlayer.PolicyPositiveCap},
			configlayer.Layer[int64]{Name: "global", Value: ptr(int64(math.MinInt64))},
			configlayer.Layer[int64]{Name: "org", Value: ptr(int64(math.MaxInt64))},
			configlayer.Layer[int64]{Name: "team", Value: ptr(int64(1))},
		)
		if minToMaxToOne.Value != 1 || minToMaxToOne.WinningLayer != "team" || minToMaxToOne.Clamped {
			t.Fatalf("expected team 1 unclamped across extreme int64 layers, got %+v", minToMaxToOne)
		}
	})
}

var resolveInt64BenchSink configlayer.Resolution[int64]

func TestResolveInt64ZeroAllocs(t *testing.T) {
	rule := configlayer.Int64Rule{
		Key:     "max_budget_minor",
		Default: 0,
		Min:     0,
		Max:     1_000_000_000,
		Policy:  configlayer.PolicyPositiveCap,
	}
	vGlobal := int64(0)
	vOrg := int64(5_000_000)
	vTeam := int64(2_500_000)
	vUser := int64(0)
	layers := []configlayer.Layer[int64]{
		{Name: "global", Value: &vGlobal},
		{Name: "org", Value: &vOrg},
		{Name: "team", Value: &vTeam},
		{Name: "user", Value: &vUser},
	}

	if allocs := testing.AllocsPerRun(1000, func() {
		resolveInt64BenchSink = configlayer.ResolveInt64(rule, layers...)
	}); allocs != 0 {
		t.Fatalf("ResolveInt64 allocated %.2f allocs/op, want 0", allocs)
	}
}

func BenchmarkResolveInt64(b *testing.B) {
	rule := configlayer.Int64Rule{
		Key:     "max_budget_minor",
		Default: 0,
		Min:     0,
		Max:     1_000_000_000,
		Policy:  configlayer.PolicyPositiveCap,
	}
	vGlobal := int64(0)
	vOrg := int64(5_000_000)
	vTeam := int64(2_500_000)
	vUser := int64(0)
	layers := []configlayer.Layer[int64]{
		{Name: "global", Value: &vGlobal},
		{Name: "org", Value: &vOrg},
		{Name: "team", Value: &vTeam},
		{Name: "user", Value: &vUser},
	}

	b.ReportAllocs()
	for b.Loop() {
		resolveInt64BenchSink = configlayer.ResolveInt64(rule, layers...)
	}
}

func TestResolveBool(t *testing.T) {
	t.Parallel()

	t.Run("default_and_last_wins", func(t *testing.T) {
		def := configlayer.ResolveBool(
			configlayer.BoolRule{Key: "feature_x", Default: true, Policy: configlayer.PolicyLastWins},
			configlayer.Layer[bool]{Name: "org", Value: nil},
		)
		if !def.Value || def.WinningLayer != configlayer.DefaultLayerName {
			t.Fatalf("unexpected default: %+v", def)
		}

		last := configlayer.ResolveBool(
			configlayer.BoolRule{Key: "feature_x", Default: false, Policy: configlayer.PolicyLastWins},
			configlayer.Layer[bool]{Name: "org", Value: ptr(true)},
			configlayer.Layer[bool]{Name: "user", Value: ptr(false)},
		)
		if last.Value || last.WinningLayer != "user" {
			t.Fatalf("unexpected last_wins: %+v", last)
		}
	})

	t.Run("most_restrictive_and", func(t *testing.T) {
		rule := configlayer.BoolRule{Key: "allow_export", Default: true, Policy: configlayer.PolicyMostRestrictiveAND}
		res := configlayer.ResolveBool(rule,
			configlayer.Layer[bool]{Name: "global", Value: ptr(true)},
			configlayer.Layer[bool]{Name: "org", Value: ptr(false)},
			configlayer.Layer[bool]{Name: "user", Value: ptr(true)},
		)
		if res.Value || res.WinningLayer != "org" {
			t.Fatalf("expected AND false from org, got %+v", res)
		}
	})

	t.Run("most_restrictive_or", func(t *testing.T) {
		rule := configlayer.BoolRule{Key: "require_mfa", Default: false, Policy: configlayer.PolicyMostRestrictiveOR}
		res := configlayer.ResolveBool(rule,
			configlayer.Layer[bool]{Name: "global", Value: ptr(false)},
			configlayer.Layer[bool]{Name: "org", Value: ptr(true)},
			configlayer.Layer[bool]{Name: "user", Value: ptr(false)},
		)
		if !res.Value || res.WinningLayer != "org" {
			t.Fatalf("expected OR true from org, got %+v", res)
		}
	})
}

func TestResolveString(t *testing.T) {
	t.Parallel()

	t.Run("default_nil_and_last_wins", func(t *testing.T) {
		rule := configlayer.StringRule{
			Key:     "log_level",
			Default: "info",
			Policy:  configlayer.PolicyLastWins,
		}
		def := configlayer.ResolveString(rule, configlayer.Layer[string]{Name: "org", Value: nil})
		if def.Value != "info" || def.WinningLayer != configlayer.DefaultLayerName || def.Clamped {
			t.Fatalf("unexpected default: %+v", def)
		}

		res := configlayer.ResolveString(rule,
			configlayer.Layer[string]{Name: "org", Value: ptr("warn")},
			configlayer.Layer[string]{Name: "user", Value: ptr("debug")},
		)
		if res.Value != "debug" || res.WinningLayer != "user" || res.Clamped {
			t.Fatalf("unexpected last_wins: %+v", res)
		}
	})

	t.Run("allowed_list_and_ordered_policies", func(t *testing.T) {
		minRule := configlayer.StringRule{
			Key:     "tls_profile",
			Default: "standard",
			Allowed: []string{"strict", "standard", "relaxed"},
			Policy:  configlayer.PolicyMostRestrictiveMin,
		}
		resMin := configlayer.ResolveString(minRule,
			configlayer.Layer[string]{Name: "global", Value: ptr("relaxed")},
			configlayer.Layer[string]{Name: "org", Value: ptr("strict")},
			configlayer.Layer[string]{Name: "user", Value: ptr("invalid")},
		)
		if resMin.Value != "strict" || resMin.WinningLayer != "org" || !resMin.Clamped {
			t.Fatalf("expected strict from org with Clamped=true, got %+v", resMin)
		}

		maxRule := configlayer.StringRule{
			Key:     "audit_level",
			Default: "basic",
			Allowed: []string{"basic", "detailed", "full"},
			Policy:  configlayer.PolicyMostRestrictiveMax,
		}
		resMax := configlayer.ResolveString(maxRule,
			configlayer.Layer[string]{Name: "global", Value: ptr("basic")},
			configlayer.Layer[string]{Name: "org", Value: ptr("full")},
			configlayer.Layer[string]{Name: "user", Value: ptr("detailed")},
		)
		if resMax.Value != "full" || resMax.WinningLayer != "org" || resMax.Clamped {
			t.Fatalf("expected full from org, got %+v", resMax)
		}

		// Invalid default gets clamped to Allowed[0]
		badDefault := configlayer.ResolveString(configlayer.StringRule{
			Key:     "mode",
			Default: "invalid",
			Allowed: []string{"safe", "fast"},
		})
		if badDefault.Value != "safe" || !badDefault.Clamped {
			t.Fatalf("expected clamped default 'safe', got %+v", badDefault)
		}
	})

	t.Run("lexicographical_min_max_without_allowed", func(t *testing.T) {
		resMin := configlayer.ResolveString(
			configlayer.StringRule{Key: "tier", Default: "c", Policy: configlayer.PolicyMostRestrictiveMin},
			configlayer.Layer[string]{Name: "l1", Value: ptr("b")},
			configlayer.Layer[string]{Name: "l2", Value: ptr("a")},
		)
		if resMin.Value != "a" || resMin.WinningLayer != "l2" {
			t.Fatalf("expected lexicographical min 'a', got %+v", resMin)
		}

		resMax := configlayer.ResolveString(
			configlayer.StringRule{Key: "tier", Default: "a", Policy: configlayer.PolicyMostRestrictiveMax},
			configlayer.Layer[string]{Name: "l1", Value: ptr("b")},
			configlayer.Layer[string]{Name: "l2", Value: ptr("z")},
		)
		if resMax.Value != "z" || resMax.WinningLayer != "l2" {
			t.Fatalf("expected lexicographical max 'z', got %+v", resMax)
		}
	})
}
