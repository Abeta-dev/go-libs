// SPDX-License-Identifier: MIT

package piimask_test

import (
	"slices"
	"testing"
	"time"
)

// assertLinearTime fails when quadrupling the input size costs far more than
// four times as much, which is what a quadratic scan does (about 16x).
// It times the two sizes back to back several times and takes the median of
// the paired ratios rather than checking an absolute limit, so a loaded or
// -race machine slows both sizes alike and a burst of load from parallel tests
// that hits a few runs cannot fail it, while a real quadratic still does.
func assertLinearTime(t *testing.T, name string, build func(n int) func(), n int) {
	t.Helper()
	runSmall, runLarge := build(n), build(4*n)
	timed := func(run func()) time.Duration {
		start := time.Now()
		run()
		return max(time.Since(start), time.Microsecond) // never divide by a zero reading
	}
	ratios := make([]float64, 0, 11)
	var large time.Duration
	for range cap(ratios) {
		small := timed(runSmall)
		large = timed(runLarge)
		ratios = append(ratios, float64(large)/float64(small))
	}
	slices.Sort(ratios)
	ratio := ratios[len(ratios)/2]
	// Below a few milliseconds the ratio is mostly timer noise.
	if large > 5*time.Millisecond && ratio > 10 {
		t.Fatalf("%s: 4x input took %.1fx as long (median of %d paired runs), expected roughly linear growth", name, ratio, len(ratios))
	}
}
