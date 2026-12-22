// SPDX-License-Identifier: MIT

package obsring_test

import (
	"fmt"
	"net/http"
	"time"

	"github.com/abeta-dev/go-libs/obsring"
)

func ExampleRing() {
	ring := obsring.NewRing[string](2)
	ring.Push("first")
	ring.Push("second")
	ring.Push("third")

	fmt.Println("chronological:", ring.Snapshot(0))
	fmt.Println("newest-first:", ring.Recent(0))
	fmt.Println("dropped:", ring.Dropped())
	// Output:
	// chronological: [second third]
	// newest-first: [third second]
	// dropped: 1
}

func ExampleRecorder() {
	rec := obsring.NewRecorder(
		obsring.WithMaxRoutes(16),
		obsring.WithRouteWindowSize(64),
	)
	rec.RecordRequest("GET /health", http.StatusOK, 4*time.Millisecond)
	rec.RecordRequest("GET /health", http.StatusOK, 8*time.Millisecond)
	rec.IncrementEvent("auth.login.ok")

	snap := rec.Snapshot()
	fmt.Printf("requests=%d route=%s p50=%.0fms events=%d\n",
		snap.TotalRequests,
		snap.Routes[0].Route,
		snap.Routes[0].P50Ms,
		snap.Events["auth.login.ok"],
	)
	// Output:
	// requests=2 route=GET /health p50=4ms events=1
}

func ExampleHub() {
	hub := obsring.NewHub(
		obsring.WithLogCapacity(16),
		obsring.WithSpanCapacity(16),
	)
	hub.RED.RecordRequest("POST /orders", http.StatusCreated, 15*time.Millisecond)
	hub.RecordLog(obsring.LogEntry{
		Level:   "info",
		Message: "order created",
		Attrs:   map[string]string{"route": "POST /orders"},
	})
	hub.RecordSpan(obsring.SpanEntry{
		TraceID:    "4bf92f3577b34da6a3ce929d0e0e4736",
		SpanID:     "00f067aa0ba902b7",
		Name:       "POST /orders",
		Status:     "OK",
		DurationMs: 15,
	})

	snap := hub.Snapshot(5, 5)
	fmt.Printf("requests=%d logs=%d spans=%d\n",
		snap.Diagnostics.TotalRequests,
		len(snap.RecentLogs),
		len(snap.RecentSpans),
	)
	// Output:
	// requests=1 logs=1 spans=1
}
