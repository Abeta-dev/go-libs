// SPDX-License-Identifier: MIT

package health

import (
	"runtime/metrics"
	"testing"
)

func TestSampleUint64_NonUint64ReturnsZero(t *testing.T) {
	t.Parallel()
	samples := [1]metrics.Sample{{Name: "/nonexistent/metric"}}
	metrics.Read(samples[:])
	if got := sampleUint64(samples[0]); got != 0 {
		t.Fatalf("expected 0 for KindBad metric sample, got %d", got)
	}
}
