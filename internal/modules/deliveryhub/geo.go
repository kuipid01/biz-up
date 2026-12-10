package deliveryhub

import (
	"encoding/json"
	"fmt"
	"math"
)

// Geometry is the drawn shape of a zone. A polygon ring is a list of
// [lng, lat] pairs; a circle has a centre and a radius in kilometres.
type Geometry struct {
	Type        string       `json:"type"`
	Coordinates [][2]float64 `json:"coordinates,omitempty"`
	Center      *[2]float64  `json:"center,omitempty"`
	RadiusKM    float64      `json:"radius_km,omitempty"`
}

func parseGeometry(raw []byte) (*Geometry, error) {
	if len(raw) == 0 || string(raw) == "{}" || string(raw) == "null" {
		return nil, nil
	}
	var geo Geometry
	if err := json.Unmarshal(raw, &geo); err != nil {
		return nil, err
	}
	if geo.Type == "" {
		return nil, nil
	}
	return &geo, nil
}

// ValidateGeometry rejects a shape a match could not use.
func ValidateGeometry(geo Geometry) error {
	switch geo.Type {
	case "polygon":
		if len(geo.Coordinates) < 3 {
			return fmt.Errorf("a drawn area needs at least 3 points")
		}
		for _, point := range geo.Coordinates {
			if !ValidPoint(Point{Lat: point[1], Lng: point[0]}) {
				return fmt.Errorf("a drawn area has a point outside the map")
			}
		}
		if math.Abs(PolygonAreaKM2(geo.Coordinates)) < 0.000001 {
			return fmt.Errorf("a drawn area cannot have zero size")
		}
	case "circle":
		if geo.Center == nil || !ValidPoint(Point{Lat: geo.Center[1], Lng: geo.Center[0]}) {
			return fmt.Errorf("a circle needs a centre on the map")
		}
		if geo.RadiusKM <= 0 || geo.RadiusKM > 200 {
			return fmt.Errorf("a circle radius must be between 0 and 200 km")
		}
	default:
		return fmt.Errorf("unknown area shape %q", geo.Type)
	}
	return nil
}

// MatchesGeometry reports whether the point is inside the drawn shape.
func MatchesGeometry(geo *Geometry, point Point) bool {
	if geo == nil {
		return false
	}
	switch geo.Type {
	case "polygon":
		return pointInPolygon(point, geo.Coordinates)
	case "circle":
		if geo.Center == nil {
			return false
		}
		centre := Point{Lat: geo.Center[1], Lng: geo.Center[0]}
		return HaversineKM(centre, point) <= geo.RadiusKM
	}
	return false
}

// GeometryGapKM is how far the point is outside the shape. It is zero inside.
func GeometryGapKM(geo *Geometry, point Point) float64 {
	if geo == nil {
		return math.Inf(1)
	}
	switch geo.Type {
	case "circle":
		if geo.Center == nil {
			return math.Inf(1)
		}
		centre := Point{Lat: geo.Center[1], Lng: geo.Center[0]}
		if gap := HaversineKM(centre, point) - geo.RadiusKM; gap > 0 {
			return gap
		}
		return 0
	case "polygon":
		if pointInPolygon(point, geo.Coordinates) {
			return 0
		}
		gap := math.Inf(1)
		for i := 0; i < len(geo.Coordinates); i++ {
			a := geo.Coordinates[i]
			b := geo.Coordinates[(i+1)%len(geo.Coordinates)]
			if d := pointToSegmentKM(point, a, b); d < gap {
				gap = d
			}
		}
		return gap
	}
	return math.Inf(1)
}

func pointInPolygon(point Point, ring [][2]float64) bool {
	inside := false
	j := len(ring) - 1
	for i := 0; i < len(ring); i++ {
		xi, yi := ring[i][0], ring[i][1]
		xj, yj := ring[j][0], ring[j][1]
		if (yi > point.Lat) != (yj > point.Lat) &&
			point.Lng < (xj-xi)*(point.Lat-yi)/(yj-yi)+xi {
			inside = !inside
		}
		j = i
	}
	return inside
}

// pointToSegmentKM treats a short segment as flat, which is accurate enough at
// delivery distances.
func pointToSegmentKM(point Point, a, b [2]float64) float64 {
	plat, plng := point.Lat, point.Lng
	alat, alng := a[1], a[0]
	blat, blng := b[1], b[0]
	// Local equirectangular projection around the point.
	x := (blng - alng) * math.Cos(plat*math.Pi/180)
	y := blat - alat
	px := (plng - alng) * math.Cos(plat*math.Pi/180)
	py := plat - alat
	lengthSq := x*x + y*y
	t := 0.0
	if lengthSq > 0 {
		t = (px*x + py*y) / lengthSq
		t = math.Max(0, math.Min(1, t))
	}
	dx := px - t*x
	dy := py - t*y
	return math.Sqrt(dx*dx+dy*dy) * 111.32
}

// PolygonAreaKM2 is used only to reject a zero-size drawing.
func PolygonAreaKM2(ring [][2]float64) float64 {
	if len(ring) < 3 {
		return 0
	}
	meanLat := 0.0
	for _, p := range ring {
		meanLat += p[1]
	}
	meanLat /= float64(len(ring))
	area := 0.0
	j := len(ring) - 1
	for i := 0; i < len(ring); i++ {
		xi := ring[i][0] * 111.32 * math.Cos(meanLat*math.Pi/180)
		yi := ring[i][1] * 110.57
		xj := ring[j][0] * 111.32 * math.Cos(meanLat*math.Pi/180)
		yj := ring[j][1] * 110.57
		area += xi*yj - xj*yi
		j = i
	}
	return math.Abs(area) / 2
}
