package deliveryhub

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
)

// ProviderQuote is a delivery company's price for one trip.
type ProviderQuote struct {
	Provider     string
	FeeMinor     int64
	Currency     string
	ETAMinutes   int
	QuoteRef     string
	DistanceKM   float64
	ProviderName string
}

// ProviderBooking is the delivery company's reference for a booked trip.
type ProviderBooking struct {
	Reference string
	Status    string
}

// ProviderEvent is a webhook after normalization.
type ProviderEvent struct {
	Type       string
	Reference  string
	Status     string
	RiderName  string
	RiderPhone string
	Raw        []byte
}

// ProviderAdapter talks to one delivery company. Every implementation must
// hold its own timeout; the caller never waits more than eight seconds.
type ProviderAdapter interface {
	Slug() string
	DisplayName() string
	Quote(ctx context.Context, credentials string, request ProviderQuoteRequest) (ProviderQuote, error)
	Book(ctx context.Context, credentials string, request ProviderBookingRequest) (ProviderBooking, error)
	ParseWebhook(payload []byte) (ProviderEvent, error)
}

type ProviderQuoteRequest struct {
	BusinessID    string
	Origin        Point
	Destination   Point
	DistanceKM    float64
	SubtotalMinor int64
	Currency      string
}

type ProviderBookingRequest struct {
	BusinessID  string
	OrderID     string
	Reference   string
	Origin      Point
	Destination Point
	Recipient   string
	Phone       string
}

// ProviderTimeout is the hard limit for one provider call.
const ProviderTimeout = 8 * time.Second

var registry = struct {
	sync.RWMutex
	adapters map[string]ProviderAdapter
}{adapters: map[string]ProviderAdapter{}}

// RegisterProvider adds an adapter. It is safe to call at init time.
func RegisterProvider(adapter ProviderAdapter) {
	registry.Lock()
	defer registry.Unlock()
	registry.adapters[strings.ToLower(adapter.Slug())] = adapter
}

// ProviderBySlug returns an adapter or nil.
func ProviderBySlug(slug string) ProviderAdapter {
	registry.RLock()
	defer registry.RUnlock()
	return registry.adapters[strings.ToLower(strings.TrimSpace(slug))]
}

// ProviderSlugs lists registered companies.
func ProviderSlugs() []string {
	registry.RLock()
	defer registry.RUnlock()
	out := make([]string, 0, len(registry.adapters))
	for slug := range registry.adapters {
		out = append(out, slug)
	}
	return out
}

func init() {
	RegisterProvider(&StubProvider{})
}

// StubProvider is the shipped test company. It never leaves the process and
// returns a deterministic price so the connection flow works without keys.
type StubProvider struct {
	booked sync.Map
}

func (*StubProvider) Slug() string        { return "stub" }
func (*StubProvider) DisplayName() string { return "Test delivery company" }

func (s *StubProvider) Quote(ctx context.Context, credentials string, request ProviderQuoteRequest) (ProviderQuote, error) {
	if err := wait(ctx); err != nil {
		return ProviderQuote{}, err
	}
	if strings.TrimSpace(credentials) == "" {
		return ProviderQuote{}, errors.New("connect the company first")
	}
	fee := int64(150000) + int64(math.Round(request.DistanceKM*22000))
	fee = int64(math.Round(float64(fee)/5000)) * 5000
	eta := 20 + int(request.DistanceKM*3)
	return ProviderQuote{
		Provider:     "stub",
		ProviderName: "Test delivery company",
		FeeMinor:     fee,
		Currency:     request.Currency,
		ETAMinutes:   eta,
		QuoteRef:     fmt.Sprintf("stub-%s-%.2f", request.BusinessID, request.DistanceKM),
		DistanceKM:   request.DistanceKM,
	}, nil
}

func (s *StubProvider) Book(ctx context.Context, credentials string, request ProviderBookingRequest) (ProviderBooking, error) {
	if err := wait(ctx); err != nil {
		return ProviderBooking{}, err
	}
	if strings.TrimSpace(credentials) == "" {
		return ProviderBooking{}, errors.New("connect the company first")
	}
	if existing, ok := s.booked.Load(request.Reference); ok {
		return ProviderBooking{Reference: existing.(string), Status: "booked"}, nil
	}
	reference := "stub-booking-" + request.Reference
	s.booked.Store(request.Reference, reference)
	return ProviderBooking{Reference: reference, Status: "booked"}, nil
}

func (*StubProvider) ParseWebhook(payload []byte) (ProviderEvent, error) {
	var body struct {
		Event      string `json:"event"`
		Reference  string `json:"reference"`
		Status     string `json:"status"`
		RiderName  string `json:"rider_name"`
		RiderPhone string `json:"rider_phone"`
	}
	if err := json.Unmarshal(payload, &body); err != nil {
		return ProviderEvent{}, fmt.Errorf("invalid provider webhook: %w", err)
	}
	event := mapProviderStatus(body.Event, body.Status)
	if event == "" {
		return ProviderEvent{}, fmt.Errorf("unknown provider event %q", body.Event)
	}
	return ProviderEvent{Type: event, Reference: body.Reference, Status: body.Status, RiderName: body.RiderName, RiderPhone: body.RiderPhone, Raw: payload}, nil
}

func mapProviderStatus(event, status string) string {
	switch strings.ToLower(strings.TrimSpace(event + " " + status)) {
	case "rider_assigned", "assigned", "rider assigned":
		return "rider_assigned"
	case "picked_up", "picked up", "collected":
		return "picked_up"
	case "in_transit", "in transit", "on_the_way":
		return "in_transit"
	case "delivered", "completed":
		return "delivered"
	case "failed", "delivery_failed":
		return "failed"
	case "cancelled", "canceled":
		return "cancelled"
	}
	return ""
}

func wait(ctx context.Context) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(10 * time.Millisecond):
		return nil
	}
}

// ApplyMarkup adds the store's markup to a provider fee.
func ApplyMarkup(feeMinor int64, markupType string, markupValue int64) int64 {
	switch markupType {
	case "flat":
		return feeMinor + markupValue
	case "percent":
		if markupValue <= 0 {
			return feeMinor
		}
		return feeMinor + int64(math.Round(float64(feeMinor)*float64(markupValue)/100))
	}
	return feeMinor
}

// ProviderHealth reads the last three results.
func ProviderHealth(results []string) string {
	if len(results) == 0 {
		return "unknown"
	}
	start := 0
	if len(results) > 3 {
		start = len(results) - 3
	}
	recent := results[start:]
	ok := 0
	for _, result := range recent {
		if result == "ok" {
			ok++
		}
	}
	switch {
	case ok == len(recent) && len(recent) >= 3:
		return "healthy"
	case ok == 0:
		return "down"
	default:
		return "degraded"
	}
}

// providerCheckoutQuote asks connected companies in priority order. The bool
// says the provider method handled the quote, so the caller must not fall back
// to the local engine.
func (s *Service) providerCheckoutQuote(ctx context.Context, businessID uuid.UUID, hub *HubView, destination Point, subtotalMinor int64) (Quote, *QuoteError, bool) {
	if hub.ActiveMethod != MethodProvider {
		return Quote{}, nil, false
	}
	links, err := s.repo.ListProviderLinks(ctx, businessID)
	if err != nil {
		return Quote{}, providerFailure("provider_lookup_failed"), true
	}
	origin := Point{}
	if hub.Origin != nil {
		origin = Point{Lat: hub.Origin.Lat, Lng: hub.Origin.Lng}
	}
	distance := 0.0
	if hub.Origin != nil && ValidPoint(destination) {
		distance = RoadDistanceKM(origin, destination, hub.RoadFactor)
	}
	for _, link := range links {
		if !link.Enabled {
			continue
		}
		credentials, decryptErr := s.decryptProviderCredentials(&link)
		if decryptErr != nil {
			continue
		}
		adapter := ProviderBySlug(link.Provider)
		if adapter == nil {
			continue
		}
		callCtx, cancel := context.WithTimeout(ctx, ProviderTimeout)
		providerQuote, quoteErr := adapter.Quote(callCtx, credentials, ProviderQuoteRequest{
			BusinessID:    businessID.String(),
			Origin:        origin,
			Destination:   destination,
			DistanceKM:    distance,
			SubtotalMinor: subtotalMinor,
			Currency:      hub.Currency,
		})
		cancel()
		s.recordProviderResult(ctx, businessID, &link, quoteErr)
		if quoteErr != nil {
			continue
		}
		fee := ApplyMarkup(providerQuote.FeeMinor, link.MarkupType, link.MarkupValue)
		if hub.Limits.MaxFeeMinor > 0 && fee > hub.Limits.MaxFeeMinor {
			fee = hub.Limits.MaxFeeMinor
		}
		if step := hub.Limits.RoundToMinor; step > 0 {
			fee = RoundToNearest(fee, step)
		}
		if hub.Limits.FreeOverMinor > 0 && subtotalMinor >= hub.Limits.FreeOverMinor {
			fee = 0
		}
		eta := providerQuote.ETAMinutes
		ref := providerQuote.QuoteRef
		inputsHash := QuoteInputsHash(storeFromHub(hub, false), destination, Cart{
			SubtotalMinor: subtotalMinor,
			Currency:      hub.Currency,
		})
		return Quote{
			OK:               true,
			Method:           MethodProvider,
			FeeMinor:         fee,
			Currency:         hub.Currency,
			DistanceKM:       roundTo(distance, 2),
			DistanceMethod:   "haversine",
			ETAMinutes:       &eta,
			ExpiresAt:        time.Now().Add(DefaultQuoteTTL).UTC(),
			Breakdown:        []Line{{Label: providerQuote.ProviderName, AmountMinor: fee}},
			Applied:          []string{"provider"},
			ProviderQuoteRef: &ref,
			Provider:         providerQuote.Provider,
			ProviderName:     providerQuote.ProviderName,
			InputsHash:       inputsHash,
		}, nil, true
	}
	return Quote{}, providerFailure("provider_unavailable"), true
}

func providerFailure(reason string) *QuoteError {
	return &QuoteError{
		Code:        CodeProviderFailed,
		MessageData: map[string]any{"reason": reason},
		Suggestions: []string{"retry", "pickup"},
	}
}

// VerifyProviderSignature checks the raw body against the link's webhook
// secret. An empty secret is refused rather than accepted.
func VerifyProviderSignature(payload []byte, signature, secret string) bool {
	signature = strings.TrimSpace(strings.TrimPrefix(strings.ToLower(signature), "sha256="))
	secret = strings.TrimSpace(secret)
	if signature == "" || secret == "" {
		return false
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(payload)
	expected := hex.EncodeToString(mac.Sum(nil))
	return hmac.Equal([]byte(expected), []byte(signature))
}

func providerWebhookSecret(credentials string) string {
	var saved struct {
		WebhookSecret string `json:"webhook_secret"`
	}
	_ = json.Unmarshal([]byte(credentials), &saved)
	return strings.TrimSpace(saved.WebhookSecret)
}
