// SPDX-License-Identifier: MIT

package cache

import (
	"context"
	"sync/atomic"
	"testing"
	"time"
)

func TestSpawnSWRRefresh_SkipsDeletedOrReplacedEntry(t *testing.T) {
	t.Parallel()

	c := NewTypedCache[string](WithEvictionPolicy[string](EvictionSampledLRU))
	defer c.Close()

	c.Set("k", "v1", time.Minute)
	var called atomic.Bool
	// Passing a stale entry sequence simulates concurrent Delete/Set between Get and spawnSWRRefresh.
	c.spawnSWRRefresh(context.Background(), "k", 999999, time.Second, time.Minute, func(context.Context) (string, error) {
		called.Store(true)
		return "zombie", nil
	})
	c.Close()
	if called.Load() {
		t.Fatal("spawnSWRRefresh must not launch refresh for mismatched entry sequence")
	}
}
