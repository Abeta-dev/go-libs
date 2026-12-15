# `geoutil` Package

The `geoutil` package provides zero-dependency, domain-agnostic WGS84 spherical geometry, circular and polygonal geofencing, forward azimuth bearing, and travel ETA estimation helpers.

## Features

- **WGS84 Coordinate Validation (`Point`, `Point.Validate`)**: Rejects `NaN`, `±Inf`, latitudes outside `[-90, 90]`, and longitudes outside `[-180, 180]` with `ErrInvalidCoordinate`.
- **Great-Circle Distance & Bearing (`HaversineMeters`, `BearingDegrees`, `EarthRadiusMeters`)**: Exact spherical Haversine distance in meters (`EarthRadiusMeters = 6371000.0`) and initial forward azimuth normalized to `[0, 360)`.
- **Circular Geofencing (`CircularGeofence`, `GeofenceMatch`, `EvaluateCircular`)**: Single-fence containment (`Contains`) and batch evaluation (`EvaluateCircular`) returning containment state and spherical distance for each fence.
- **Polygonal Geofencing (`PointInPolygon`)**: Boundary- and vertex-safe ray-casting containment over polygons with at least 3 valid vertices.
- **Travel ETA Estimation (`EstimateETAMinutes`)**: Computes travel time in minutes with fallback default speed and non-finite/non-positive input guards.

## Usage

```go
package main

import (
	"fmt"

	"github.com/abeta-dev/go-libs/geoutil"
)

func main() {
	origin := geoutil.Point{Lat: 37.7749, Lon: -122.4194}
	target := geoutil.Point{Lat: 37.7790, Lon: -122.4194}

	dist, _ := geoutil.HaversineMeters(origin, target)
	bearing, _ := geoutil.BearingDegrees(origin, target)
	eta := geoutil.EstimateETAMinutes(dist, 30, 20)

	matches, _ := geoutil.EvaluateCircular(target, []geoutil.CircularGeofence{
		{ID: "depot-1", Center: origin, RadiusMeters: 500},
	})

	fmt.Printf("dist=%.1fm bearing=%.1f° eta=%.1fmin inside=%v\n", dist, bearing, eta, matches[0].Inside)
}
```
