// SPDX-License-Identifier: MIT

package ginmw

import (
	"math"
	"net/http"
	"testing"
	"time"
)

func TestMetricsTracker_QuantileInterpolationAndOverflow(t *testing.T) {
	t.Parallel()

	// 1. Two observations across distinct buckets: 2ms (<= 0.005) and 200ms (0.1 < x <= 0.25).
	tr := NewMetricsTracker(WithServiceName("checkout-api"))
	tr.RequestsTotal.Add(2)
	tr.RecordObservation(http.StatusOK, 2*time.Millisecond)
	tr.RecordObservation(http.StatusOK, 200*time.Millisecond)

	// p50 -> rank = 1.0 -> upper edge of [0, 0.005] = 0.005s (5ms).
	if got := tr.Quantile(0.50); math.Abs(got-0.005) > 1e-9 {
		t.Fatalf("Quantile(0.50) = %v, want 0.005", got)
	}
	// p75 -> rank = 1.5 -> midpoint of (0.1, 0.25] = 0.175s (175ms).
	if got := tr.Quantile(0.75); math.Abs(got-0.175) > 1e-9 {
		t.Fatalf("Quantile(0.75) = %v, want 0.175", got)
	}
	// q > 1 is clamped to 1.0 -> rank = 2.0 -> 0.25s.
	if got := tr.Quantile(1.5); math.Abs(got-0.25) > 1e-9 {
		t.Fatalf("Quantile(1.5) = %v, want 0.25", got)
	}

	// 2. Overflow (+Inf) observation beyond 10s returns highest finite bucket bound (10.0s).
	overflow := NewMetricsTracker()
	overflow.RequestsTotal.Add(1)
	overflow.RecordObservation(http.StatusGatewayTimeout, 15*time.Second)
	if got := overflow.Quantile(0.95); got != 10.0 {
		t.Fatalf("Quantile(0.95) for >10s overflow = %v, want 10.0", got)
	}
	snap := overflow.Snapshot()
	if snap.LatencyP95Ms != 10000.0 {
		t.Fatalf("Snapshot().LatencyP95Ms = %v, want 10000.0", snap.LatencyP95Ms)
	}
}
