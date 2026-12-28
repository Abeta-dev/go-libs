// SPDX-License-Identifier: MIT

package piimask_test

import (
	"testing"
	"time"
)

// assertLinearTime fails when quadrupling the input size costs far more than
// four times as much, which is what a quadratic scan does (about 16x). It
// compares the fastest of several runs at each size instead of checking an
// absolute wall-clock limit, so a loaded or -race CI machine slows both sizes
// alike and the check stays stable.
func assertLinearTime(t *testing.T, name string, build func(n int) func(), n int) {
	t.Helper()
	fastest := func(run func()) time.Duration {
		best := time.Duration(1<<63 - 1)
		for range 5 {
			start := time.Now()
			run()
			if d := time.Since(start); d < best {
				best = d
			}
		}
		return best
	}
	small := fastest(build(n))
	large := fastest(build(4 * n))
	// Below a few milliseconds the ratio is mostly timer noise.
	if large > 5*time.Millisecond && large > 10*small {
		t.Fatalf("%s: 4x input took %v vs %v (%.1fx), expected roughly linear growth", name, large, small, float64(large)/float64(small))
	}
}
