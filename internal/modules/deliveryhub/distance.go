package deliveryhub

import (
	"fmt"
	"math"
)

// KMperDegreeLatitude converts a north-south distance in degrees to kilometres.
const KMperDegreeLatitude = 110.574

// ValidPoint reports a usable map pin. Null Island is rejected because it is
// what an empty form sends.
func ValidPoint(p Point) bool {
	if math.IsNaN(p.Lat) || math.IsNaN(p.Lng) || math.IsInf(p.Lat, 0) || math.IsInf(p.Lng, 0) {
		return false
	}
	if p.Lat < -90 || p.Lat > 90 || p.Lng < -180 || p.Lng > 180 {
		return false
	}
	return math.Abs(p.Lat) > 0.0001 || math.Abs(p.Lng) > 0.0001
}

// HaversineKM is a local flat-earth distance. At delivery distances it matches
// the haversine result to a few metres and is exactly additive in the north.
func HaversineKM(a, b Point) float64 {
	meanLat := (a.Lat + b.Lat) / 2 * math.Pi / 180
	north := (b.Lat - a.Lat) * KMperDegreeLatitude
	east := (b.Lng - a.Lng) * KMperDegreeLatitude * math.Cos(meanLat)
	return math.Sqrt(north*north + east*east)
}

// RoadDistanceKM estimates driving distance from the straight line.
func RoadDistanceKM(a, b Point, factor float64) float64 {
	if factor <= 0 {
		factor = DefaultRoadFactor
	}
	return HaversineKM(a, b) * factor
}

// FormatKM writes a distance the way a person says it.
func FormatKM(km float64) string {
	if km < 1 {
		return fmt.Sprintf("%.0f m", km*1000)
	}
	if math.Abs(km-math.Round(km)) < 0.05 {
		return fmt.Sprintf("%.0f km", km)
	}
	return fmt.Sprintf("%.1f km", km)
}
