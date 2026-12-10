package deliveryhub

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"math"
	"sort"
	"strings"
	"time"
)

const (
	// DefaultRoadFactor is used when a store has no road factor saved.
	DefaultRoadFactor = 1.3
	// DefaultQuoteTTL is how long a store-priced quote stays valid.
	DefaultQuoteTTL = 15 * time.Minute
)

// GetDeliveryQuote is the one deterministic pricing function. It runs the
// checks in a fixed order and stops at the first failure:
//
//	gate -> address -> minimum order -> distance -> method -> rules
//
// The same inputs always return the same fee. The quote is not saved here, so
// the function stays pure and easy to test.
func GetDeliveryQuote(store Store, destination Point, cart Cart, now time.Time) (Quote, *QuoteError) {
	currency := strings.ToUpper(strings.TrimSpace(cart.Currency))
	if currency == "" {
		currency = strings.ToUpper(strings.TrimSpace(store.Currency))
	}
	if currency == "" {
		currency = "NGN"
	}

	// 1. Gate: delivery must be on, and pickup-only stores never quote.
	if store.Mode == ModePickupOnly {
		return Quote{}, deliveryOff("pickup_only", "This store only offers pickup.")
	}
	if open, next := StoreOpen(store.Hours, now); !open {
		return Quote{}, &QuoteError{
			Code: CodeStoreClosed,
			MessageData: map[string]any{
				"next_open":       next.Format(time.RFC3339),
				"next_open_label": next.Format("Mon 15:04"),
			},
			Suggestions: []string{"pickup", "schedule"},
		}
	}
	if store.Status != StatusLive {
		status := string(store.Status)
		if status == "" {
			status = string(StatusNotSetUp)
		}
		return Quote{}, deliveryOff(status, "This store has not turned delivery on.")
	}

	// 2. The pin must be a real, usable location.
	if !ValidPoint(destination) {
		return Quote{}, &QuoteError{
			Code:        CodeInvalidAddress,
			MessageData: map[string]any{},
			Suggestions: []string{"pick_map"},
		}
	}

	// 3. Minimum order for delivery.
	if store.MinOrderMinor > 0 && cart.SubtotalMinor < store.MinOrderMinor {
		return Quote{}, &QuoteError{
			Code: CodeBelowMinimum,
			MessageData: map[string]any{
				"minimum_minor":  store.MinOrderMinor,
				"subtotal_minor": cart.SubtotalMinor,
				"gap_minor":      store.MinOrderMinor - cart.SubtotalMinor,
				"currency":       currency,
			},
			Suggestions: []string{"add_items", "pickup"},
		}
	}

	// 4. Distance, when the method needs the store pin. Flat pricing does not.
	needsOrigin := store.ActiveMethod != MethodFlat
	if needsOrigin && store.Origin == nil {
		return Quote{}, noStoreLocation()
	}
	factor := store.RoadFactor
	if factor <= 0 {
		factor = DefaultRoadFactor
	}
	distance := 0.0
	if store.Origin != nil {
		distance = RoadDistanceKM(*store.Origin, destination, factor)
	}
	nearMiss := false
	if store.MaxDistanceKM > 0 && distance > store.MaxDistanceKM {
		if distance > store.MaxDistanceKM+math.Max(store.NearMissKM, 0) {
			return Quote{}, outOfRange(store, distance, nearestZone(store.Zones, distance, destination))
		}
		nearMiss = true
	}

	// 5. Active method first, then the fallback once.
	method, methodErr := priceWithMethod(store, store.ActiveMethod, distance, destination, cart, currency)
	if methodErr != nil && store.FallbackMethod != "" && store.FallbackMethod != store.ActiveMethod {
		fallback, fallbackErr := priceWithMethod(store, store.FallbackMethod, distance, destination, cart, currency)
		if fallbackErr == nil {
			method = fallback
			methodErr = nil
		}
	}
	if methodErr != nil {
		return Quote{}, methodErr
	}

	// 6. Rules always run in this order: rounding, minimum fee, max fee, free
	// delivery. Each rule that changes the number is recorded.
	fee := method.fee
	applied := append([]string{}, method.applied...)
	if step := store.RoundToMinor; step > 0 {
		if rounded := RoundToNearest(fee, step); rounded != fee {
			fee = rounded
			applied = append(applied, "rounding")
		}
	}
	if method.minFee > 0 && fee < method.minFee {
		fee = method.minFee
		applied = append(applied, "minimum_fee")
	}
	if store.MaxFeeMinor > 0 && fee > store.MaxFeeMinor {
		fee = store.MaxFeeMinor
		applied = append(applied, "max_fee_cap")
	}
	if store.FreeOverMinor > 0 && cart.SubtotalMinor >= store.FreeOverMinor && fee > 0 {
		fee = 0
		applied = append(applied, "free_delivery")
	}
	if nearMiss {
		applied = append(applied, "near_miss")
	}

	quote := Quote{
		OK:               true,
		Method:           method.method,
		FeeMinor:         fee,
		Currency:         currency,
		DistanceKM:       roundTo(distance, 2),
		DistanceMethod:   "haversine",
		Zone:             method.zone,
		ETAMinutes:       method.etaMinutes,
		Breakdown:        method.breakdown,
		Applied:          applied,
		ProviderQuoteRef: method.providerQuoteRef,
		InputsHash:       QuoteInputsHash(store, destination, cart),
	}
	quote.ExpiresAt = now.Add(DefaultQuoteTTL).UTC()
	return quote, nil
}

type pricedMethod struct {
	method           Method
	fee              int64
	minFee           int64
	breakdown        []Line
	zone             *ZoneRef
	etaMinutes       *int
	providerQuoteRef *string
	applied          []string
}

func priceWithMethod(store Store, method Method, distance float64, destination Point, cart Cart, currency string) (pricedMethod, *QuoteError) {
	switch method {
	case MethodFlat:
		return priceFlat(store.Flat, cart, currency), nil
	case MethodPerKM:
		return pricePerKM(store.PerKM, distance, currency), nil
	case MethodZones:
		return priceZones(store, distance, destination, currency)
	case MethodProvider:
		return pricedMethod{}, &QuoteError{
			Code:        CodeProviderFailed,
			MessageData: map[string]any{"reason": "provider_not_connected"},
			Suggestions: []string{"retry", "pickup"},
		}
	default:
		return pricedMethod{}, &QuoteError{
			Code:        CodeProviderFailed,
			MessageData: map[string]any{"reason": "unknown_method"},
			Suggestions: []string{"pickup"},
		}
	}
}

func priceFlat(cfg FlatConfig, cart Cart, currency string) pricedMethod {
	fee := cfg.FeeMinor
	applied := []string{}
	if cfg.FreeOverMinor > 0 && cart.SubtotalMinor >= cfg.FreeOverMinor && fee > 0 {
		fee = 0
		applied = append(applied, "method_free_over")
	}
	return pricedMethod{
		method: MethodFlat,
		fee:    fee,
		breakdown: []Line{{
			Label:       "Flat delivery fee",
			AmountMinor: fee,
		}},
		applied: applied,
	}
}

func pricePerKM(cfg PerKMConfig, distance float64, currency string) pricedMethod {
	ratePart := int64(math.Round(float64(cfg.RatePerKMMinor) * distance))
	fee := cfg.BaseFeeMinor + ratePart
	breakdown := []Line{}
	if cfg.BaseFeeMinor != 0 {
		breakdown = append(breakdown, Line{Label: "Base fee", AmountMinor: cfg.BaseFeeMinor})
	}
	label := FormatKM(distance) + " x " + FormatMoney(cfg.RatePerKMMinor, currency)
	breakdown = append(breakdown, Line{Label: label, AmountMinor: ratePart})
	return pricedMethod{
		method:    MethodPerKM,
		fee:       fee,
		minFee:    cfg.MinFeeMinor,
		breakdown: breakdown,
	}
}

// priceZones matches bands by distance and drawn areas by shape. When more
// than one zone contains the point, the lowest priority number wins.
func priceZones(store Store, distance float64, destination Point, currency string) (pricedMethod, *QuoteError) {
	zone, err := matchZone(store.Zones, distance, destination)
	if err != nil {
		return pricedMethod{}, err
	}
	return pricedMethod{
		method: MethodZones,
		fee:    zone.FeeMinor,
		zone:   &ZoneRef{ID: zone.ID.String(), Name: zone.Name},
		breakdown: []Line{{
			Label:       zone.Name,
			AmountMinor: zone.FeeMinor,
		}},
	}, nil
}

func matchBand(zones []Zone, distance float64) (*Zone, *QuoteError) {
	return matchZone(zones, distance, Point{})
}

func matchZone(zones []Zone, distance float64, destination Point) (*Zone, *QuoteError) {
	sorted := append([]Zone(nil), zones...)
	sort.SliceStable(sorted, func(i, j int) bool {
		if sorted[i].Priority != sorted[j].Priority {
			return sorted[i].Priority < sorted[j].Priority
		}
		fromI, fromJ := math.Inf(1), math.Inf(1)
		if sorted[i].FromKM != nil {
			fromI = *sorted[i].FromKM
		}
		if sorted[j].FromKM != nil {
			fromJ = *sorted[j].FromKM
		}
		return fromI < fromJ
	})

	var nearest *Zone
	nearestGap := math.Inf(1)
	for i := range sorted {
		zone := sorted[i]
		geo, _ := parseGeometry(zone.Geometry)
		if geo != nil {
			if destination.Lat != 0 || destination.Lng != 0 {
				if MatchesGeometry(geo, destination) {
					return &sorted[i], nil
				}
				if shapeGap := GeometryGapKM(geo, destination); shapeGap < nearestGap {
					nearestGap = shapeGap
					nearest = &sorted[i]
				}
				continue
			}
			continue
		}
		if zone.Kind != "" && zone.Kind != "band" {
			continue
		}
		if zone.FromKM == nil {
			continue
		}
		from := *zone.FromKM
		to := math.Inf(1)
		if zone.ToKM != nil && *zone.ToKM > 0 {
			to = *zone.ToKM
		}
		if distance >= from && distance < to {
			return &sorted[i], nil
		}
		gap := math.Inf(1)
		if distance < from {
			gap = from - distance
		} else if distance >= to {
			gap = distance - to
		}
		if gap < nearestGap {
			nearestGap = gap
			nearest = &sorted[i]
		}
	}

	data := map[string]any{"distance_km": roundTo(distance, 1)}
	if nearest != nil {
		data["nearest_zone"] = nearest.Name
		data["nearest_zone_gap_km"] = roundTo(nearestGap, 1)
	}
	return nil, &QuoteError{
		Code:        CodeOutOfRange,
		MessageData: data,
		Suggestions: []string{"change_address", "pickup"},
	}
}

func deliveryOff(status, message string) *QuoteError {
	return &QuoteError{
		Code: CodeDeliveryOff,
		MessageData: map[string]any{
			"status":  status,
			"message": message,
		},
		Suggestions: []string{"pickup", "message_store"},
	}
}

func noStoreLocation() *QuoteError {
	return &QuoteError{
		Code:        CodeNoStoreLocation,
		MessageData: map[string]any{},
		Suggestions: []string{"pickup", "message_store"},
	}
}

func outOfRange(store Store, distance float64, nearest *Zone) *QuoteError {
	data := map[string]any{
		"max_km":      roundTo(store.MaxDistanceKM+math.Max(store.NearMissKM, 0), 1),
		"distance_km": roundTo(distance, 1),
		"currency":    strings.ToUpper(store.Currency),
	}
	if nearest != nil {
		data["nearest_zone"] = nearest.Name
	}
	return &QuoteError{
		Code:        CodeOutOfRange,
		MessageData: data,
		Suggestions: []string{"change_address", "pickup"},
	}
}

// QuoteInputsHash covers the values that can change a fee. Two quotes with the
// same hash must have the same price.
func QuoteInputsHash(store Store, destination Point, cart Cart) string {
	payload := struct {
		StoreID       string  `json:"store_id"`
		ConfigVersion string  `json:"config_version"`
		Lat           float64 `json:"lat"`
		Lng           float64 `json:"lng"`
		SubtotalMinor int64   `json:"subtotal_minor"`
		Currency      string  `json:"currency"`
		Method        Method  `json:"method"`
		Fallback      Method  `json:"fallback"`
		RoadFactor    float64 `json:"road_factor"`
		MaxDistanceKM float64 `json:"max_distance_km"`
		MaxFeeMinor   int64   `json:"max_fee_minor"`
		FreeOverMinor int64   `json:"free_over_minor"`
		MinOrderMinor int64   `json:"min_order_minor"`
		RoundToMinor  int64   `json:"round_to_minor"`
		NearMissKM    float64 `json:"near_miss_km"`
		BaseFeeMinor  int64   `json:"base_fee_minor"`
		RatePerKM     int64   `json:"rate_per_km_minor"`
		MinFeeMinor   int64   `json:"min_fee_minor"`
		FlatFeeMinor  int64   `json:"flat_fee_minor"`
		FlatFreeOver  int64   `json:"flat_free_over_minor"`
	}{
		StoreID:       store.ID.String(),
		ConfigVersion: store.ConfigVersion,
		Lat:           roundTo(destination.Lat, 5),
		Lng:           roundTo(destination.Lng, 5),
		SubtotalMinor: cart.SubtotalMinor,
		Currency:      strings.ToUpper(strings.TrimSpace(cart.Currency)),
		Method:        store.ActiveMethod,
		Fallback:      store.FallbackMethod,
		RoadFactor:    store.RoadFactor,
		MaxDistanceKM: store.MaxDistanceKM,
		MaxFeeMinor:   store.MaxFeeMinor,
		FreeOverMinor: store.FreeOverMinor,
		MinOrderMinor: store.MinOrderMinor,
		RoundToMinor:  store.RoundToMinor,
		NearMissKM:    store.NearMissKM,
		BaseFeeMinor:  store.PerKM.BaseFeeMinor,
		RatePerKM:     store.PerKM.RatePerKMMinor,
		MinFeeMinor:   store.PerKM.MinFeeMinor,
		FlatFeeMinor:  store.Flat.FeeMinor,
		FlatFreeOver:  store.Flat.FreeOverMinor,
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func roundTo(value float64, places int) float64 {
	factor := math.Pow(10, float64(places))
	return math.Round(value*factor) / factor
}

// nearestZone finds the zone closest to an address that no zone contains.
func nearestZone(zones []Zone, distance float64, destination Point) *Zone {
	_, failure := matchZone(zones, distance, destination)
	if failure == nil || failure.MessageData == nil {
		return nil
	}
	name, _ := failure.MessageData["nearest_zone"].(string)
	if name == "" {
		return nil
	}
	for i := range zones {
		if zones[i].Name == name {
			return &zones[i]
		}
	}
	return nil
}
