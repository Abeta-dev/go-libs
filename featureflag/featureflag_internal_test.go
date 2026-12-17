// SPDX-License-Identifier: MIT

package featureflag

import (
	"context"
	"testing"
	"time"
)

func TestNewMemoryStore_IgnoresInvalidRolloutPct(t *testing.T) {
	ms := NewMemoryStore(
		Flag{Key: "valid", Enabled: true, RolloutPct: 50},
		Flag{Key: "neg", Enabled: true, RolloutPct: -1},
		Flag{Key: "over", Enabled: true, RolloutPct: 101},
	)
	flags, err := ms.LoadFlags(context.Background())
	if err != nil {
		t.Fatalf("LoadFlags: %v", err)
	}
	if len(flags) != 1 || flags[0].Key != "valid" {
		t.Fatalf("expected only valid flag, got %+v", flags)
	}
}

func TestRegistry_OverridesCacheEvictionAndHardCap(t *testing.T) {
	origLimit := maxCachedOverrideTenants
	maxCachedOverrideTenants = 2
	t.Cleanup(func() { maxCachedOverrideTenants = origLimit })

	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	ms := NewMemoryStore(Flag{Key: "f1", Enabled: true, RolloutPct: 100})
	reg := NewRegistry(ms, WithTTL(10*time.Second), WithNow(func() time.Time { return now }))
	ctx := context.Background()

	// Fill cache to limit (2 tenants).
	if _, err := reg.Evaluate(ctx, "t1", "f1"); err != nil {
		t.Fatalf("eval t1: %v", err)
	}
	if _, err := reg.Evaluate(ctx, "t2", "f1"); err != nil {
		t.Fatalf("eval t2: %v", err)
	}
	// Third tenant while t1 & t2 still fresh triggers hard cap clear + insert t3.
	if _, err := reg.Evaluate(ctx, "t3", "f1"); err != nil {
		t.Fatalf("eval t3: %v", err)
	}
	reg.mu.RLock()
	gotAfterClear := len(reg.overrides)
	reg.mu.RUnlock()
	if gotAfterClear != 1 {
		t.Fatalf("expected 1 cached tenant after hard-cap clear, got %d", gotAfterClear)
	}

	// Add t4 at +5s, then advance to +11s so t3 is expired while t4 is still fresh.
	now = now.Add(5 * time.Second)
	if _, err := reg.Evaluate(ctx, "t4", "f1"); err != nil {
		t.Fatalf("eval t4: %v", err)
	}
	now = now.Add(6 * time.Second)
	if _, err := reg.Evaluate(ctx, "t5", "f1"); err != nil {
		t.Fatalf("eval t5: %v", err)
	}
	reg.mu.RLock()
	_, hasT3 := reg.overrides["t3"]
	_, hasT4 := reg.overrides["t4"]
	_, hasT5 := reg.overrides["t5"]
	reg.mu.RUnlock()
	if hasT3 || !hasT4 || !hasT5 {
		t.Fatalf("expected expired t3 evicted and t4/t5 retained, got t3=%t t4=%t t5=%t", hasT3, hasT4, hasT5)
	}
}
