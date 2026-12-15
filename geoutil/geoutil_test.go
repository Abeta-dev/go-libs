// SPDX-License-Identifier: MIT

package geoutil_test

import (
	"errors"
	"fmt"
	"math"
	"testing"

	"github.com/abeta-dev/go-libs/geoutil"
)

func TestPointValidate(t *testing.T) {
	t.Parallel()

	valid := []geoutil.Point{
		{Lat: 0, Lon: 0},
		{Lat: 90, Lon: 180},
		{Lat: -90, Lon: -180},
		{Lat: 37.7749, Lon: -122.4194},
	}
	for _, p := range valid {
		if err := p.Validate(); err != nil {
			t.Fatalf("Point(%+v).Validate() unexpected error: %v", p, err)
		}
	}

	invalid := []geoutil.Point{
		{Lat: math.NaN(), Lon: 0},
		{Lat: 0, Lon: math.NaN()},
		{Lat: math.Inf(1), Lon: 0},
		{Lat: 0, Lon: math.Inf(-1)},
		{Lat: 90.0001, Lon: 0},
		{Lat: -90.0001, Lon: 0},
		{Lat: 0, Lon: 180.0001},
		{Lat: 0, Lon: -180.0001},
	}
	for _, p := range invalid {
		err := p.Validate()
		if !errors.Is(err, geoutil.ErrInvalidCoordinate) {
			t.Fatalf("Point(%+v).Validate() err = %v, want ErrInvalidCoordinate", p, err)
		}
	}
}

func TestHaversineMeters(t *testing.T) {
	t.Parallel()

	zeroDist, err := geoutil.HaversineMeters(geoutil.Point{Lat: 12.9716, Lon: 77.5946}, geoutil.Point{Lat: 12.9716, Lon: 77.5946})
	if err != nil || zeroDist != 0 {
		t.Fatalf("HaversineMeters(same) = (%v, %v), want (0, nil)", zeroDist, err)
	}

	// Quarter meridian along equator: 90 degrees longitude -> pi/2 * R (~10,007,543.4 m).
	quarter, err := geoutil.HaversineMeters(geoutil.Point{Lat: 0, Lon: 0}, geoutil.Point{Lat: 0, Lon: 90})
	if err != nil {
		t.Fatalf("HaversineMeters(quarter) unexpected error: %v", err)
	}
	wantQuarter := (math.Pi / 2.0) * geoutil.EarthRadiusMeters
	if math.Abs(quarter-wantQuarter) > 1e-6 {
		t.Fatalf("HaversineMeters(quarter) = %v, want %v", quarter, wantQuarter)
	}

	// Antipodal points -> pi * R (~20,015,086.8 m).
	antipodal, err := geoutil.HaversineMeters(geoutil.Point{Lat: 0, Lon: 0}, geoutil.Point{Lat: 0, Lon: 180})
	if err != nil {
		t.Fatalf("HaversineMeters(antipodal) unexpected error: %v", err)
	}
	wantAntipodal := math.Pi * geoutil.EarthRadiusMeters
	if math.Abs(antipodal-wantAntipodal) > 1e-6 {
		t.Fatalf("HaversineMeters(antipodal) = %v, want %v", antipodal, wantAntipodal)
	}

	// Non-equatorial antipodal points -> pi * R with no NaN from float64 rounding.
	antipodalExact, err := geoutil.HaversineMeters(
		geoutil.Point{Lat: 45, Lon: 0},
		geoutil.Point{Lat: -45, Lon: 180},
	)
	if err != nil || math.IsNaN(antipodalExact) || math.Abs(antipodalExact-wantAntipodal) > 1e-6 {
		t.Fatalf("HaversineMeters(antipodal 45/-45) = (%v, %v), want %v", antipodalExact, err, wantAntipodal)
	}
	antipodalTilted, err := geoutil.HaversineMeters(
		geoutil.Point{Lat: 37.7749, Lon: -122.4194},
		geoutil.Point{Lat: -37.7749, Lon: 57.5806},
	)
	if err != nil || math.IsNaN(antipodalTilted) || math.Abs(antipodalTilted-wantAntipodal) > 1.0 {
		t.Fatalf("HaversineMeters(antipodal tilted) = (%v, %v), want ~%v", antipodalTilted, err, wantAntipodal)
	}

	// Identical spherical points with distinct coordinate encodings: poles & ±180° antimeridian.
	for _, pair := range [][2]geoutil.Point{
		{{Lat: 90, Lon: 0}, {Lat: 90, Lon: 180}},
		{{Lat: -90, Lon: -45}, {Lat: -90, Lon: 135}},
		{{Lat: 0, Lon: 180}, {Lat: 0, Lon: -180}},
		{{Lat: 25, Lon: -180}, {Lat: 25, Lon: 180}},
	} {
		d, err := geoutil.HaversineMeters(pair[0], pair[1])
		if err != nil || d != 0 {
			t.Fatalf("HaversineMeters(%+v, %+v) = (%v, %v), want (0, nil)", pair[0], pair[1], d, err)
		}
	}

	// London to Paris (~343.5 km).
	london := geoutil.Point{Lat: 51.5074, Lon: -0.1278}
	paris := geoutil.Point{Lat: 48.8566, Lon: 2.3522}
	lp, err := geoutil.HaversineMeters(london, paris)
	if err != nil {
		t.Fatalf("HaversineMeters(London, Paris) unexpected error: %v", err)
	}
	if math.Abs(lp-343556) > 500 {
		t.Fatalf("HaversineMeters(London, Paris) = %v, expected ~343556 m", lp)
	}

	if _, err := geoutil.HaversineMeters(geoutil.Point{Lat: 95, Lon: 0}, paris); !errors.Is(err, geoutil.ErrInvalidCoordinate) {
		t.Fatalf("HaversineMeters(invalid a) err = %v, want ErrInvalidCoordinate", err)
	}
	if _, err := geoutil.HaversineMeters(london, geoutil.Point{Lat: 0, Lon: 200}); !errors.Is(err, geoutil.ErrInvalidCoordinate) {
		t.Fatalf("HaversineMeters(invalid b) err = %v, want ErrInvalidCoordinate", err)
	}
}

func TestBearingDegrees(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name    string
		a, b    geoutil.Point
		wantDeg float64
	}{
		{"identical", geoutil.Point{Lat: 10, Lon: 20}, geoutil.Point{Lat: 10, Lon: 20}, 0},
		{"north", geoutil.Point{Lat: 0, Lon: 0}, geoutil.Point{Lat: 10, Lon: 0}, 0},
		{"east", geoutil.Point{Lat: 0, Lon: 0}, geoutil.Point{Lat: 0, Lon: 10}, 90},
		{"south", geoutil.Point{Lat: 10, Lon: 0}, geoutil.Point{Lat: 0, Lon: 0}, 180},
		{"west", geoutil.Point{Lat: 0, Lon: 10}, geoutil.Point{Lat: 0, Lon: 0}, 270},
		{"same north pole", geoutil.Point{Lat: 90, Lon: 0}, geoutil.Point{Lat: 90, Lon: 90}, 0},
		{"same antimeridian", geoutil.Point{Lat: 0, Lon: 180}, geoutil.Point{Lat: 0, Lon: -180}, 0},
		{"from north pole", geoutil.Point{Lat: 90, Lon: 0}, geoutil.Point{Lat: 0, Lon: 90}, 180},
		{"to south pole", geoutil.Point{Lat: 10, Lon: 20}, geoutil.Point{Lat: -90, Lon: 100}, 180},
		{"from south pole", geoutil.Point{Lat: -90, Lon: 0}, geoutil.Point{Lat: 10, Lon: 45}, 0},
		{"to north pole", geoutil.Point{Lat: 89.999999, Lon: 0}, geoutil.Point{Lat: 90, Lon: -90}, 0},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := geoutil.BearingDegrees(tc.a, tc.b)
			if err != nil {
				t.Fatalf("BearingDegrees unexpected error: %v", err)
			}
			if got < 0 || got >= 360 {
				t.Fatalf("BearingDegrees = %v, outside [0, 360)", got)
			}
			if math.Abs(got-tc.wantDeg) > 1e-6 {
				t.Fatalf("BearingDegrees = %v, want %v", got, tc.wantDeg)
			}
		})
	}

	if _, err := geoutil.BearingDegrees(geoutil.Point{Lat: math.NaN(), Lon: 0}, geoutil.Point{}); !errors.Is(err, geoutil.ErrInvalidCoordinate) {
		t.Fatalf("BearingDegrees(invalid a) err = %v, want ErrInvalidCoordinate", err)
	}
	if _, err := geoutil.BearingDegrees(geoutil.Point{}, geoutil.Point{Lat: 0, Lon: -181}); !errors.Is(err, geoutil.ErrInvalidCoordinate) {
		t.Fatalf("BearingDegrees(invalid b) err = %v, want ErrInvalidCoordinate", err)
	}
}

func TestCircularGeofenceAndEvaluateCircular(t *testing.T) {
	t.Parallel()

	center := geoutil.Point{Lat: 37.7749, Lon: -122.4194}
	nearby := geoutil.Point{Lat: 37.7755, Lon: -122.4194} // ~66.7 m north
	far := geoutil.Point{Lat: 37.8044, Lon: -122.2712}    // ~13.4 km east

	fence := geoutil.CircularGeofence{
		ID:           "zone-a",
		Center:       center,
		RadiusMeters: 100,
	}

	inside, dist, err := fence.Contains(nearby)
	if err != nil || !inside || dist <= 0 || dist > 100 {
		t.Fatalf("Contains(nearby) = (%v, %v, %v), want (true, (0,100], nil)", inside, dist, err)
	}

	inside, dist, err = fence.Contains(far)
	if err != nil || inside || dist <= 100 {
		t.Fatalf("Contains(far) = (%v, %v, %v), want (false, >100, nil)", inside, dist, err)
	}

	// Zero radius accepts exact center point.
	zeroFence := geoutil.CircularGeofence{ID: "exact", Center: center, RadiusMeters: 0}
	inside, dist, err = zeroFence.Contains(center)
	if err != nil || !inside || dist != 0 {
		t.Fatalf("Contains(zero radius, center) = (%v, %v, %v), want (true, 0, nil)", inside, dist, err)
	}

	// Invalid radii and coordinates.
	for _, r := range []float64{-1, math.NaN(), math.Inf(1)} {
		bad := geoutil.CircularGeofence{ID: "bad", Center: center, RadiusMeters: r}
		if _, _, err := bad.Contains(center); !errors.Is(err, geoutil.ErrInvalidRadius) {
			t.Fatalf("Contains(radius=%v) err = %v, want ErrInvalidRadius", r, err)
		}
	}
	badCenter := geoutil.CircularGeofence{ID: "bad-center", Center: geoutil.Point{Lat: 91, Lon: 0}, RadiusMeters: 10}
	if _, _, err := badCenter.Contains(center); !errors.Is(err, geoutil.ErrInvalidCoordinate) {
		t.Fatalf("Contains(bad center) err = %v, want ErrInvalidCoordinate", err)
	}

	fences := []geoutil.CircularGeofence{
		fence,
		{ID: "zone-b", Center: far, RadiusMeters: 500},
	}
	matches, err := geoutil.EvaluateCircular(nearby, fences)
	if err != nil {
		t.Fatalf("EvaluateCircular unexpected error: %v", err)
	}
	if len(matches) != 2 || matches[0].ID != "zone-a" || !matches[0].Inside || matches[1].ID != "zone-b" || matches[1].Inside {
		t.Fatalf("EvaluateCircular unexpected matches: %+v", matches)
	}

	emptyMatches, err := geoutil.EvaluateCircular(nearby, nil)
	if err != nil || len(emptyMatches) != 0 {
		t.Fatalf("EvaluateCircular(nil) = (%+v, %v), want empty slice and nil err", emptyMatches, err)
	}

	if _, err := geoutil.EvaluateCircular(geoutil.Point{Lat: -91, Lon: 0}, fences); !errors.Is(err, geoutil.ErrInvalidCoordinate) {
		t.Fatalf("EvaluateCircular(invalid p) err = %v, want ErrInvalidCoordinate", err)
	}
	if _, err := geoutil.EvaluateCircular(nearby, []geoutil.CircularGeofence{{ID: "neg", Center: center, RadiusMeters: -5}}); !errors.Is(err, geoutil.ErrInvalidRadius) {
		t.Fatalf("EvaluateCircular(invalid fence) err = %v, want ErrInvalidRadius", err)
	}
}

func TestPointInPolygon(t *testing.T) {
	t.Parallel()

	// Concave L-shaped polygon.
	lShape := []geoutil.Point{
		{Lat: 0, Lon: 0},
		{Lat: 0, Lon: 4},
		{Lat: 2, Lon: 4},
		{Lat: 2, Lon: 2},
		{Lat: 4, Lon: 2},
		{Lat: 4, Lon: 0},
	}

	cases := []struct {
		name string
		p    geoutil.Point
		want bool
	}{
		{"inside lower arm", geoutil.Point{Lat: 1, Lon: 3}, true},
		{"inside upper arm", geoutil.Point{Lat: 3, Lon: 1}, true},
		{"inside concave corner ray level", geoutil.Point{Lat: 2, Lon: 1}, true},
		{"outside concave cutout", geoutil.Point{Lat: 3, Lon: 3}, false},
		{"outside far", geoutil.Point{Lat: 5, Lon: 5}, false},
		{"on vertex", geoutil.Point{Lat: 2, Lon: 2}, true},
		{"on horizontal edge", geoutil.Point{Lat: 0, Lon: 2}, true},
		{"on vertical edge", geoutil.Point{Lat: 3, Lon: 0}, true},
		{"collinear outside edge", geoutil.Point{Lat: 0, Lon: 5}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := geoutil.PointInPolygon(tc.p, lShape)
			if err != nil {
				t.Fatalf("PointInPolygon unexpected error: %v", err)
			}
			if got != tc.want {
				t.Fatalf("PointInPolygon(%+v) = %v, want %v", tc.p, got, tc.want)
			}
		})
	}

	// Diagonal edge boundary check.
	triangle := []geoutil.Point{
		{Lat: 0, Lon: 0},
		{Lat: 0, Lon: 10},
		{Lat: 10, Lon: 10},
	}
	onDiag, err := geoutil.PointInPolygon(geoutil.Point{Lat: 5, Lon: 5}, triangle)
	if err != nil || !onDiag {
		t.Fatalf("PointInPolygon(diagonal edge) = (%v, %v), want (true, nil)", onDiag, err)
	}

	// Scale-invariant tiny polygon: point outside hypotenuse must NOT falsely match boundary.
	tinyTri := []geoutil.Point{
		{Lat: 0, Lon: 0},
		{Lat: 0, Lon: 1e-6},
		{Lat: 1e-6, Lon: 1e-6},
	}
	if inside, err := geoutil.PointInPolygon(geoutil.Point{Lat: 1e-6, Lon: 0}, tinyTri); err != nil || inside {
		t.Fatalf("PointInPolygon(outside tiny triangle) = (%v, %v), want (false, nil)", inside, err)
	}
	if inside, err := geoutil.PointInPolygon(geoutil.Point{Lat: 5e-7, Lon: 5e-7}, tinyTri); err != nil || !inside {
		t.Fatalf("PointInPolygon(on tiny triangle hypotenuse) = (%v, %v), want (true, nil)", inside, err)
	}

	// GeoJSON-style closed ring with repeated start/end vertex (zero-length segment).
	closedSquare := []geoutil.Point{
		{Lat: 0, Lon: 0},
		{Lat: 0, Lon: 2},
		{Lat: 2, Lon: 2},
		{Lat: 2, Lon: 0},
		{Lat: 0, Lon: 0},
	}
	if inside, err := geoutil.PointInPolygon(geoutil.Point{Lat: 1, Lon: 1}, closedSquare); err != nil || !inside {
		t.Fatalf("PointInPolygon(inside closed ring) = (%v, %v), want (true, nil)", inside, err)
	}
	if inside, err := geoutil.PointInPolygon(geoutil.Point{Lat: 0, Lon: 0}, closedSquare); err != nil || !inside {
		t.Fatalf("PointInPolygon(vertex on closed ring) = (%v, %v), want (true, nil)", inside, err)
	}
	if inside, err := geoutil.PointInPolygon(geoutil.Point{Lat: 3, Lon: 3}, closedSquare); err != nil || inside {
		t.Fatalf("PointInPolygon(outside closed ring) = (%v, %v), want (false, nil)", inside, err)
	}

	// Error cases.
	if _, err := geoutil.PointInPolygon(geoutil.Point{Lat: 95, Lon: 0}, triangle); !errors.Is(err, geoutil.ErrInvalidCoordinate) {
		t.Fatalf("PointInPolygon(invalid p) err = %v, want ErrInvalidCoordinate", err)
	}
	if _, err := geoutil.PointInPolygon(geoutil.Point{Lat: 1, Lon: 1}, triangle[:2]); !errors.Is(err, geoutil.ErrInvalidPolygon) {
		t.Fatalf("PointInPolygon(<3 vertices) err = %v, want ErrInvalidPolygon", err)
	}
	badPoly := []geoutil.Point{{Lat: 0, Lon: 0}, {Lat: 1, Lon: 1}, {Lat: 0, Lon: 200}}
	if _, err := geoutil.PointInPolygon(geoutil.Point{Lat: 0.5, Lon: 0.5}, badPoly); !errors.Is(err, geoutil.ErrInvalidCoordinate) {
		t.Fatalf("PointInPolygon(invalid vertex) err = %v, want ErrInvalidCoordinate", err)
	}
}

func TestEstimateETAMinutes(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name            string
		distanceMeters  float64
		speedKmh        float64
		defaultSpeedKmh float64
		want            float64
	}{
		{"normal speed", 15000, 30, 20, 30},
		{"fallback default speed on zero", 10000, 0, 40, 15},
		{"fallback default speed on negative", 10000, -5, 60, 10},
		{"fallback default speed on NaN", 10000, math.NaN(), 60, 10},
		{"fallback default speed on Inf", 10000, math.Inf(1), 60, 10},
		{"zero distance", 0, 30, 20, 0},
		{"negative distance", -100, 30, 20, 0},
		{"NaN distance", math.NaN(), 30, 20, 0},
		{"Inf distance", math.Inf(1), 30, 20, 0},
		{"both speeds zero", 10000, 0, 0, 0},
		{"both speeds invalid", 10000, -1, math.NaN(), 0},
		{"default speed Inf", 10000, 0, math.Inf(1), 0},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := geoutil.EstimateETAMinutes(tc.distanceMeters, tc.speedKmh, tc.defaultSpeedKmh)
			if math.Abs(got-tc.want) > 1e-9 {
				t.Fatalf("EstimateETAMinutes(%v, %v, %v) = %v, want %v",
					tc.distanceMeters, tc.speedKmh, tc.defaultSpeedKmh, got, tc.want)
			}
		})
	}
}

func ExampleHaversineMeters() {
	a := geoutil.Point{Lat: 0, Lon: 0}
	b := geoutil.Point{Lat: 0, Lon: 1}
	dist, _ := geoutil.HaversineMeters(a, b)
	eta := geoutil.EstimateETAMinutes(dist, 60, 40)
	fmt.Printf("%.0f m, %.1f min\n", math.Round(dist), eta)
	// Output:
	// 111195 m, 111.2 min
}
