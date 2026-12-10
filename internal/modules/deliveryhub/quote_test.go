package deliveryhub

import (
	"math"
	"testing"
	"time"

	"github.com/google/uuid"
)

const (
	storeLat = 6.5244
	storeLng = 3.3792
)

func storeAtOrigin() Point {
	return Point{Lat: storeLat, Lng: storeLng}
}

// pointAt returns a point the given straight-line kilometres north of the
// store, so a test can target an exact distance.
func pointAt(km float64) Point {
	return Point{Lat: storeLat + km/KMperDegreeLatitude, Lng: storeLng}
}

func liveStore() Store {
	origin := storeAtOrigin()
	return Store{
		ID:            uuid.New(),
		Name:          "Test Store",
		Currency:      "NGN",
		Status:        StatusLive,
		Mode:          ModeDeliveryPickup,
		Origin:        &origin,
		RoadFactor:    1.3,
		MaxDistanceKM: 40,
		MaxFeeMinor:   400000,
		FreeOverMinor: 5000000,
		RoundToMinor:  5000,
		ActiveMethod:  MethodPerKM,
		PerKM: PerKMConfig{
			BaseFeeMinor:   80000,
			RatePerKMMinor: 15000,
			MinFeeMinor:    100000,
		},
	}
}

func fixedNow() time.Time {
	return time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC)
}

func quoteFee(t *testing.T, store Store, destination Point, subtotal int64) Quote {
	t.Helper()
	quote, failure := GetDeliveryQuote(store, destination, Cart{SubtotalMinor: subtotal, Currency: "NGN"}, fixedNow())
	if failure != nil {
		t.Fatalf("unexpected quote error: %s", failure.Code)
	}
	return quote
}

func wantCode(t *testing.T, failure *QuoteError, code ErrorCode) {
	t.Helper()
	if failure == nil {
		t.Fatalf("expected %s, got a quote", code)
	}
	if failure.Code != code {
		t.Fatalf("code = %s, want %s", failure.Code, code)
	}
}

func TestPerKMPriceTable(t *testing.T) {
	// The table from the brief. Base 800, rate 150/km, min 1,000, max 4,000,
	// round to 50, road factor 1.3.
	cases := []struct {
		straightKM  float64
		wantFee     int64
		wantApplied []string
	}{
		{1.0, 100000, []string{"rounding"}},
		{4.0, 160000, []string{"rounding"}},
		{12.0, 315000, []string{"rounding"}},
		{25.0, 400000, []string{"rounding", "max_fee_cap"}},
	}
	for _, test := range cases {
		quote := quoteFee(t, liveStore(), pointAt(test.straightKM), 1000000)
		if quote.FeeMinor != test.wantFee {
			t.Errorf("%.1f km: fee = %d, want %d", test.straightKM, quote.FeeMinor, test.wantFee)
		}
		if len(test.wantApplied) > 0 {
			for _, rule := range test.wantApplied {
				if !hasRule(quote.Applied, rule) {
					t.Errorf("%.1f km: applied = %v, want %s", test.straightKM, quote.Applied, rule)
				}
			}
		}
		if quote.Currency != "NGN" || !quote.OK {
			t.Errorf("%.1f km: unexpected quote %#v", test.straightKM, quote)
		}
	}
}

func TestFreeOverThreshold(t *testing.T) {
	quote := quoteFee(t, liveStore(), pointAt(6), 5500000)
	if quote.FeeMinor != 0 {
		t.Fatalf("fee = %d, want 0", quote.FeeMinor)
	}
	if !hasRule(quote.Applied, "free_delivery") {
		t.Fatalf("applied = %v, want free_delivery", quote.Applied)
	}
}

func TestFreeDeliveryNeverOverridesRange(t *testing.T) {
	store := liveStore()
	store.MaxDistanceKM = 12
	_, failure := GetDeliveryQuote(store, pointAt(25), Cart{SubtotalMinor: 5500000, Currency: "NGN"}, fixedNow())
	wantCode(t, failure, CodeOutOfRange)
	if failure.MessageData["max_km"] != float64(12) {
		t.Fatalf("max_km = %v, want 12", failure.MessageData["max_km"])
	}
}

func TestMinimumOrderReportsTheGap(t *testing.T) {
	store := liveStore()
	store.MinOrderMinor = 500000
	_, failure := GetDeliveryQuote(store, pointAt(4), Cart{SubtotalMinor: 350000, Currency: "NGN"}, fixedNow())
	wantCode(t, failure, CodeBelowMinimum)
	if failure.MessageData["gap_minor"] != int64(150000) {
		t.Fatalf("gap_minor = %v, want 150000", failure.MessageData["gap_minor"])
	}
	if len(failure.Suggestions) == 0 {
		t.Fatal("expected suggestions for a below-minimum order")
	}
}

func TestOutOfRangeAndNearMiss(t *testing.T) {
	store := liveStore()
	store.MaxDistanceKM = 12

	_, failure := GetDeliveryQuote(store, pointAt(13), Cart{SubtotalMinor: 1000000}, fixedNow())
	wantCode(t, failure, CodeOutOfRange)
	if failure.MessageData["distance_km"] != 16.9 {
		t.Fatalf("distance_km = %v, want 16.9", failure.MessageData["distance_km"])
	}

	store.NearMissKM = 6
	quote, failure := GetDeliveryQuote(store, pointAt(13), Cart{SubtotalMinor: 1000000}, fixedNow())
	if failure != nil {
		t.Fatalf("near miss should allow the quote: %s", failure.Code)
	}
	if quote.FeeMinor == 0 {
		t.Fatal("expected a priced quote inside the near-miss tolerance")
	}
}

func TestInvalidDestination(t *testing.T) {
	for _, point := range []Point{{Lat: 91, Lng: 3}, {Lat: 0, Lng: 0}, {Lat: 6, Lng: 181}} {
		_, failure := GetDeliveryQuote(liveStore(), point, Cart{SubtotalMinor: 1000000}, fixedNow())
		wantCode(t, failure, CodeInvalidAddress)
	}
}

func TestDeliveryOff(t *testing.T) {
	paused := liveStore()
	paused.Status = StatusPaused
	_, failure := GetDeliveryQuote(paused, pointAt(3), Cart{SubtotalMinor: 1000000}, fixedNow())
	wantCode(t, failure, CodeDeliveryOff)

	pickup := liveStore()
	pickup.Mode = ModePickupOnly
	_, failure = GetDeliveryQuote(pickup, pointAt(3), Cart{SubtotalMinor: 1000000}, fixedNow())
	wantCode(t, failure, CodeDeliveryOff)
}

func TestMissingStoreLocation(t *testing.T) {
	store := liveStore()
	store.Origin = nil
	_, failure := GetDeliveryQuote(store, pointAt(3), Cart{SubtotalMinor: 1000000}, fixedNow())
	wantCode(t, failure, CodeNoStoreLocation)
}

func TestFlatFeeAndMethodFreeOver(t *testing.T) {
	store := liveStore()
	store.Origin = nil
	store.ActiveMethod = MethodFlat
	store.Flat = FlatConfig{FeeMinor: 150000, FreeOverMinor: 250000}

	quote := quoteFee(t, store, pointAt(6), 100000)
	if quote.FeeMinor != 150000 {
		t.Fatalf("fee = %d, want 150000", quote.FeeMinor)
	}
	free := quoteFee(t, store, pointAt(6), 300000)
	if free.FeeMinor != 0 || !hasRule(free.Applied, "method_free_over") {
		t.Fatalf("expected free flat delivery, got %d %v", free.FeeMinor, free.Applied)
	}
}

func TestZoneBands(t *testing.T) {
	store := liveStore()
	store.ActiveMethod = MethodZones
	from0, to5 := 0.0, 5.0
	from5, to10 := 5.0, 10.0
	store.Zones = []Zone{
		{ID: uuid.New(), Name: "Near", Kind: "band", FromKM: &from0, ToKM: &to5, FeeMinor: 150000, Priority: 10},
		{ID: uuid.New(), Name: "Mid", Kind: "band", FromKM: &from5, ToKM: &to10, FeeMinor: 250000, Priority: 10},
	}

	// 6.2 straight-line km becomes 8.1 road km, inside the Mid band.
	quote := quoteFee(t, store, pointAt(6.2), 1000000)
	if quote.FeeMinor != 250000 {
		t.Fatalf("fee = %d, want 250000", quote.FeeMinor)
	}
	if quote.Zone == nil || quote.Zone.Name != "Mid" {
		t.Fatalf("zone = %#v, want Mid", quote.Zone)
	}

	_, failure := GetDeliveryQuote(store, pointAt(20), Cart{SubtotalMinor: 1000000}, fixedNow())
	wantCode(t, failure, CodeOutOfRange)
	if failure.MessageData["nearest_zone"] != "Mid" {
		t.Fatalf("nearest_zone = %v, want Mid", failure.MessageData["nearest_zone"])
	}
}

func TestProviderFallsBackToPerKM(t *testing.T) {
	store := liveStore()
	store.ActiveMethod = MethodProvider
	store.FallbackMethod = MethodPerKM

	quote := quoteFee(t, store, pointAt(4), 1000000)
	if quote.Method != MethodPerKM {
		t.Fatalf("method = %s, want per_km after fallback", quote.Method)
	}
	if quote.FeeMinor != 160000 {
		t.Fatalf("fee = %d, want 160000", quote.FeeMinor)
	}
}

func TestProviderFailureWithoutFallback(t *testing.T) {
	store := liveStore()
	store.ActiveMethod = MethodProvider
	_, failure := GetDeliveryQuote(store, pointAt(4), Cart{SubtotalMinor: 1000000}, fixedNow())
	wantCode(t, failure, CodeProviderFailed)
}

func TestQuoteIsDeterministic(t *testing.T) {
	store := liveStore()
	destination := pointAt(6.2)
	cart := Cart{SubtotalMinor: 1500000, Currency: "NGN"}

	first := quoteFee(t, store, destination, cart.SubtotalMinor)
	second := quoteFee(t, store, destination, cart.SubtotalMinor)
	if first.FeeMinor != second.FeeMinor || first.InputsHash != second.InputsHash {
		t.Fatalf("quotes differ: %#v vs %#v", first, second)
	}
	if !first.ExpiresAt.Equal(fixedNow().Add(DefaultQuoteTTL)) {
		t.Fatalf("expires_at = %s, want %s", first.ExpiresAt, fixedNow().Add(DefaultQuoteTTL))
	}

	changed := cart
	changed.SubtotalMinor += 100
	if QuoteInputsHash(store, destination, cart) == QuoteInputsHash(store, destination, changed) {
		t.Fatal("input hash must change when the subtotal changes")
	}
}

func TestFartherTravelNeverCostsLess(t *testing.T) {
	store := liveStore()
	store.MaxFeeMinor = 0 // remove the cap so the raw curve is visible
	store.FreeOverMinor = 0
	store.RoundToMinor = 1

	previous := int64(-1)
	for km := 0.5; km <= 10; km += 0.1 {
		quote := quoteFee(t, store, pointAt(km), 1000000)
		if quote.FeeMinor < previous {
			t.Fatalf("fee fell from %d to %d at %.1f km", previous, quote.FeeMinor, km)
		}
		previous = quote.FeeMinor
	}
}

func TestHaversineAndFormatting(t *testing.T) {
	if got := HaversineKM(storeAtOrigin(), pointAt(10)); math.Abs(got-10) > 0.001 {
		t.Fatalf("haversine(10 km) = %f", got)
	}
	if got := RoadDistanceKM(storeAtOrigin(), pointAt(10), 1.3); math.Abs(got-13) > 0.002 {
		t.Fatalf("road distance = %f", got)
	}
	if got := FormatMoney(250000, "NGN"); got != "₦2,500" {
		t.Fatalf("FormatMoney = %q", got)
	}
	if got := FormatMoney(250050, "NGN"); got != "₦2,500.50" {
		t.Fatalf("FormatMoney with kobo = %q", got)
	}
	if got := FormatMoney(310000, "USD"); got != "USD 3,100" {
		t.Fatalf("FormatMoney USD = %q", got)
	}
	if got := RoundToNearest(158000, 5000); got != 160000 {
		t.Fatalf("RoundToNearest = %d, want 160000", got)
	}
	if got := FormatKM(6.24); got != "6.2 km" {
		t.Fatalf("FormatKM = %q", got)
	}
}

func hasRule(applied []string, rule string) bool {
	for _, value := range applied {
		if value == rule {
			return true
		}
	}
	return false
}
