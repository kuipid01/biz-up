package deliveryhub

import (
	"encoding/json"
	"math"
	"testing"

	"github.com/google/uuid"
)

func circleZone(name string, lat, lng, radiusKM float64, fee int64, priority int) Zone {
	geo, _ := json.Marshal(Geometry{Type: "circle", Center: &[2]float64{lng, lat}, RadiusKM: radiusKM})
	return Zone{ID: uuid.New(), Name: name, Kind: "circle", Geometry: geo, FeeMinor: fee, Priority: priority}
}

func polygonZone(name string, ring [][2]float64, fee int64, priority int) Zone {
	geo, _ := json.Marshal(Geometry{Type: "polygon", Coordinates: ring})
	return Zone{ID: uuid.New(), Name: name, Kind: "polygon", Geometry: geo, FeeMinor: fee, Priority: priority}
}

func TestPointInPolygon(t *testing.T) {
	ring := [][2]float64{
		{3.30, 6.45}, {3.50, 6.45}, {3.50, 6.60}, {3.30, 6.60}, {3.30, 6.45},
	}
	if !pointInPolygon(storeAtOrigin(), ring) {
		t.Fatal("store point should be inside the square")
	}
	if pointInPolygon(Point{Lat: 6.70, Lng: 3.38}, ring) {
		t.Fatal("north point should be outside the square")
	}
}

func TestDrawnZonePriorityWins(t *testing.T) {
	store := liveStore()
	store.ActiveMethod = MethodZones
	store.Zones = []Zone{
		circleZone("Outer", storeLat, storeLng, 10, 90000, 20),
		circleZone("Inner", storeLat, storeLng, 2, 50000, 10),
	}
	quote := quoteFee(t, store, pointAt(1), 200000)
	if quote.FeeMinor != 50000 {
		t.Fatalf("fee = %d, want the lower priority number's 50000", quote.FeeMinor)
	}
	if quote.Zone == nil || quote.Zone.Name != "Inner" {
		t.Fatalf("zone = %+v, want Inner", quote.Zone)
	}

	outer := quoteFee(t, store, pointAt(5), 200000)
	if outer.FeeMinor != 90000 || outer.Zone == nil || outer.Zone.Name != "Outer" {
		t.Fatalf("outer quote = %+v, want Outer at 90000", outer)
	}
}

func TestOutOfRangeNamesNearestZone(t *testing.T) {
	store := liveStore()
	store.ActiveMethod = MethodZones
	store.MaxDistanceKM = 0
	store.Zones = []Zone{circleZone("Island", storeLat, storeLng, 1, 50000, 10)}

	_, failure := GetDeliveryQuote(store, pointAt(6), Cart{SubtotalMinor: 200000, Currency: "NGN"}, fixedNow())
	wantCode(t, failure, CodeOutOfRange)
	if failure.MessageData["nearest_zone"] != "Island" {
		t.Fatalf("nearest_zone = %v, want Island", failure.MessageData["nearest_zone"])
	}
	if gap, _ := failure.MessageData["nearest_zone_gap_km"].(float64); gap <= 0 {
		t.Fatalf("nearest_zone_gap_km = %v, want a positive gap", failure.MessageData["nearest_zone_gap_km"])
	}
}

func TestPolygonZoneMatches(t *testing.T) {
	store := liveStore()
	store.ActiveMethod = MethodZones
	store.Zones = []Zone{polygonZone("Mainland", [][2]float64{
		{3.30, 6.45}, {3.50, 6.45}, {3.50, 6.60}, {3.30, 6.60}, {3.30, 6.45},
	}, 70000, 100)}

	quote := quoteFee(t, store, storeAtOrigin(), 200000)
	if quote.FeeMinor != 70000 || quote.Zone == nil || quote.Zone.Name != "Mainland" {
		t.Fatalf("quote = %+v, want Mainland at 70000", quote)
	}
}

func TestNearMissWithinTolerance(t *testing.T) {
	store := liveStore()
	store.MaxDistanceKM = 5
	store.NearMissKM = 2
	quote := quoteFee(t, store, pointAt(5), 200000)
	if !contains(quote.Applied, "near_miss") {
		t.Fatalf("applied = %v, want near_miss", quote.Applied)
	}

	_, failure := GetDeliveryQuote(store, pointAt(9), Cart{SubtotalMinor: 200000, Currency: "NGN"}, fixedNow())
	wantCode(t, failure, CodeOutOfRange)
}

func TestValidateGeometry(t *testing.T) {
	if err := ValidateGeometry(Geometry{Type: "circle", Center: &[2]float64{3.3, 6.5}, RadiusKM: 4}); err != nil {
		t.Fatalf("valid circle rejected: %v", err)
	}
	if err := ValidateGeometry(Geometry{Type: "circle", Center: &[2]float64{3.3, 6.5}}); err == nil {
		t.Fatal("zero radius accepted")
	}
	if err := ValidateGeometry(Geometry{Type: "polygon", Coordinates: [][2]float64{{3.3, 6.5}, {3.4, 6.5}, {3.3, 6.5}}}); err == nil {
		t.Fatal("zero-size polygon accepted")
	}
}

func TestDrawnZoneValidationSkipsBands(t *testing.T) {
	geo, _ := json.Marshal(Geometry{Type: "circle", Center: &[2]float64{3.3792, 6.5244}, RadiusKM: 4})
	if err := ValidateZoneViews([]ZoneView{{Name: "Island", FeeMinor: 50000, Kind: "circle", Geometry: geo}}); err != nil {
		t.Fatalf("drawn-only zones rejected: %v", err)
	}
}

func contains(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}

var _ = math.Abs
