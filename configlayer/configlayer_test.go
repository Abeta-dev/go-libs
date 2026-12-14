// SPDX-License-Identifier: MIT

package configlayer_test

import (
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
