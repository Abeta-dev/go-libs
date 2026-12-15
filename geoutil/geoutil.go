// SPDX-License-Identifier: MIT

// Package geoutil provides zero-dependency, domain-agnostic WGS84 spherical
// geometry, circular and polygonal geofencing, forward azimuth bearing, and
// travel ETA estimation helpers.
package geoutil

import (
	"errors"
	"fmt"
	"math"
)

// EarthRadiusMeters is the standard WGS84 mean spherical Earth radius in meters.
const EarthRadiusMeters = 6371000.0

const (
	degToRadFactor = math.Pi / 180.0
	radToDegFactor = 180.0 / math.Pi
	segmentEpsilon = 1e-12
)

var (
	// ErrInvalidCoordinate is returned when a geographic coordinate is NaN,
	// infinite, or outside valid WGS84 bounds (latitude [-90, 90], longitude [-180, 180]).
	ErrInvalidCoordinate = errors.New("geoutil: invalid coordinate")
	// ErrInvalidRadius is returned when a geofence radius is negative, NaN, or infinite.
	ErrInvalidRadius = errors.New("geoutil: invalid radius")
	// ErrInvalidPolygon is returned when a polygon has fewer than 3 vertices.
	ErrInvalidPolygon = errors.New("geoutil: polygon requires at least 3 vertices")
)

// Point represents a WGS84 geographic coordinate in decimal degrees.
type Point struct {
	Lat float64
	Lon float64
}

// Validate checks that p has finite latitude in [-90, 90] and longitude in [-180, 180].
func (p Point) Validate() error {
	if !isFinite(p.Lat) || !isFinite(p.Lon) {
		return fmt.Errorf("%w: non-finite coordinate (%v, %v)", ErrInvalidCoordinate, p.Lat, p.Lon)
	}
	if p.Lat < -90.0 || p.Lat > 90.0 {
		return fmt.Errorf("%w: latitude %v out of [-90, 90]", ErrInvalidCoordinate, p.Lat)
	}
	if p.Lon < -180.0 || p.Lon > 180.0 {
		return fmt.Errorf("%w: longitude %v out of [-180, 180]", ErrInvalidCoordinate, p.Lon)
	}
	return nil
}

// HaversineMeters returns the great-circle distance in meters between points a
// and b using the WGS84 mean spherical Earth radius. Both points are validated.
func HaversineMeters(a, b Point) (float64, error) {
	if err := a.Validate(); err != nil {
		return 0, err
	}
	if err := b.Validate(); err != nil {
		return 0, err
	}
	if sameSphericalPoint(a, b) {
		return 0, nil
	}

	lat1 := a.Lat * degToRadFactor
	lat2 := b.Lat * degToRadFactor
	dLat := (b.Lat - a.Lat) * degToRadFactor
	dLon := (b.Lon - a.Lon) * degToRadFactor

	sinDLat := math.Sin(dLat / 2.0)
	sinDLon := math.Sin(dLon / 2.0)

	h := sinDLat*sinDLat + math.Cos(lat1)*math.Cos(lat2)*sinDLon*sinDLon
	h = math.Max(0.0, math.Min(1.0, h))

	c := 2.0 * math.Atan2(math.Sqrt(h), math.Sqrt(1.0-h))
	return EarthRadiusMeters * c, nil
}

// BearingDegrees returns the initial forward azimuth in degrees normalized to
// [0, 360) from point a to point b. Returns 0 when a and b represent the same
// spherical point, 180 when departing the North Pole or heading to the South
// Pole, and 0 when departing the South Pole or heading to the North Pole.
func BearingDegrees(a, b Point) (float64, error) {
	if err := a.Validate(); err != nil {
		return 0, err
	}
	if err := b.Validate(); err != nil {
		return 0, err
	}
	if sameSphericalPoint(a, b) {
		return 0, nil
	}
	if a.Lat == 90.0 || b.Lat == -90.0 {
		return 180.0, nil
	}
	if a.Lat == -90.0 || b.Lat == 90.0 {
		return 0, nil
	}

	lat1 := a.Lat * degToRadFactor
	lat2 := b.Lat * degToRadFactor
	dLon := (b.Lon - a.Lon) * degToRadFactor

	y := math.Sin(dLon) * math.Cos(lat2)
	x := math.Cos(lat1)*math.Sin(lat2) - math.Sin(lat1)*math.Cos(lat2)*math.Cos(dLon)

	deg := math.Mod(math.Atan2(y, x)*radToDegFactor+360.0, 360.0)
	return deg, nil
}

// CircularGeofence defines a circular geographic boundary around Center with a
// non-negative RadiusMeters.
type CircularGeofence struct {
	ID           string
	Center       Point
	RadiusMeters float64
}

// Contains reports whether p lies within or on the boundary of g, along with
// the spherical distance in meters from g.Center to p.
func (g CircularGeofence) Contains(p Point) (inside bool, distanceMeters float64, err error) {
	if !isFinite(g.RadiusMeters) || g.RadiusMeters < 0 {
		return false, 0, fmt.Errorf("%w: %v", ErrInvalidRadius, g.RadiusMeters)
	}
	dist, err := HaversineMeters(g.Center, p)
	if err != nil {
		return false, 0, err
	}
	return dist <= g.RadiusMeters, dist, nil
}

// GeofenceMatch records the containment result and distance for a single
// evaluated CircularGeofence.
type GeofenceMatch struct {
	ID             string
	Inside         bool
	DistanceMeters float64
}

// EvaluateCircular evaluates p against each circular geofence in fences in order,
// returning one GeofenceMatch per fence. Fails fast if p or any fence is invalid.
func EvaluateCircular(p Point, fences []CircularGeofence) ([]GeofenceMatch, error) {
	if err := p.Validate(); err != nil {
		return nil, err
	}
	matches := make([]GeofenceMatch, 0, len(fences))
	for _, fence := range fences {
		inside, dist, err := fence.Contains(p)
		if err != nil {
			return nil, err
		}
		matches = append(matches, GeofenceMatch{
			ID:             fence.ID,
			Inside:         inside,
			DistanceMeters: dist,
		})
	}
	return matches, nil
}

// PointInPolygon reports whether p lies inside or on the boundary of polygon
// using a vertex- and boundary-safe ray-casting algorithm. Requires at least 3
// valid vertices and a valid query point p.
func PointInPolygon(p Point, polygon []Point) (bool, error) {
	if err := p.Validate(); err != nil {
		return false, err
	}
	if len(polygon) < 3 {
		return false, fmt.Errorf("%w: got %d", ErrInvalidPolygon, len(polygon))
	}
	for _, v := range polygon {
		if err := v.Validate(); err != nil {
			return false, err
		}
	}

	inside := false
	j := len(polygon) - 1
	for i := range polygon {
		vi := polygon[i]
		vj := polygon[j]
		if pointOnSegment(p, vi, vj) {
			return true, nil
		}
		if (vi.Lat > p.Lat) != (vj.Lat > p.Lat) {
			intersectLon := vi.Lon + (p.Lat-vi.Lat)*(vj.Lon-vi.Lon)/(vj.Lat-vi.Lat)
			if p.Lon < intersectLon {
				inside = !inside
			}
		}
		j = i
	}
	return inside, nil
}

// EstimateETAMinutes estimates travel time in minutes for distanceMeters at
// speedKmh. Returns 0 when distanceMeters is non-positive or non-finite. If
// speedKmh is non-positive or non-finite, defaultSpeedKmh is used; if both
// speeds are non-positive or non-finite, returns 0.
func EstimateETAMinutes(distanceMeters, speedKmh, defaultSpeedKmh float64) float64 {
	if !isPositiveFinite(distanceMeters) {
		return 0
	}
	speed := speedKmh
	if !isPositiveFinite(speed) {
		speed = defaultSpeedKmh
	}
	if !isPositiveFinite(speed) {
		return 0
	}
	return (distanceMeters / 1000.0) / speed * 60.0
}

func sameSphericalPoint(a, b Point) bool {
	if a.Lat != b.Lat {
		return false
	}
	if a.Lon == b.Lon || math.Abs(a.Lat) == 90.0 {
		return true
	}
	return math.Abs(a.Lon) == 180.0 && math.Abs(b.Lon) == 180.0
}

func pointOnSegment(p, a, b Point) bool {
	dLat := b.Lat - a.Lat
	dLon := b.Lon - a.Lon
	segLen := math.Hypot(dLat, dLon)
	if segLen == 0 {
		return math.Hypot(p.Lat-a.Lat, p.Lon-a.Lon) <= segmentEpsilon
	}
	cross := (p.Lat-a.Lat)*dLon - (p.Lon-a.Lon)*dLat
	if math.Abs(cross) > segmentEpsilon*segLen {
		return false
	}
	minLat, maxLat := math.Min(a.Lat, b.Lat), math.Max(a.Lat, b.Lat)
	minLon, maxLon := math.Min(a.Lon, b.Lon), math.Max(a.Lon, b.Lon)
	return p.Lat >= minLat-segmentEpsilon && p.Lat <= maxLat+segmentEpsilon &&
		p.Lon >= minLon-segmentEpsilon && p.Lon <= maxLon+segmentEpsilon
}

func isFinite(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0)
}

func isPositiveFinite(v float64) bool {
	return isFinite(v) && v > 0
}
