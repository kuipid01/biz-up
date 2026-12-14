package workflows

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/kuipid01/bizup/internal/database/models"
	"github.com/kuipid01/bizup/internal/modules/deliveries"
	apperrors "github.com/kuipid01/bizup/internal/platform/errors"
	"github.com/kuipid01/bizup/internal/platform/observability"
)

// ─── Riders ──────────────────────────────────────────────────────────────────

func (s *Service) ListRiders(ctx context.Context, businessID uuid.UUID, activeOnly bool) ([]Rider, error) {
	return s.repo.ListRiders(ctx, businessID, activeOnly)
}

func (s *Service) CreateRider(ctx context.Context, businessID uuid.UUID, in CreateRiderInput) (*Rider, error) {
	if strings.TrimSpace(in.Name) == "" {
		return nil, apperrors.Invalid(fmt.Errorf("rider name is required"))
	}
	if strings.TrimSpace(in.Phone) == "" {
		return nil, apperrors.Invalid(fmt.Errorf("rider phone is required"))
	}
	// The payout rule decides what the store pays the rider. It never changes a
	// customer price, so it is validated here and stored on the rider.
	payoutRule, payoutFlat, payoutPerKM, err := deliveries.NormalizePayoutRule(
		in.PayoutRule, in.PayoutFlatMinor, in.PayoutPerKMMinor)
	if err != nil {
		return nil, apperrors.Invalid(err)
	}
	rider := &Rider{
		BusinessID: businessID, Name: strings.TrimSpace(in.Name),
		Phone: strings.TrimSpace(in.Phone), Email: strings.TrimSpace(in.Email),
		PhotoURL:           strings.TrimSpace(in.PhotoURL),
		VehicleType:        defaultString(strings.TrimSpace(in.VehicleType), "bike"),
		VehiclePlate:       strings.TrimSpace(in.VehiclePlate),
		VehicleDescription: strings.TrimSpace(in.VehicleDescription),
		ZoneIDList:         in.ZoneIDs, ZoneNameList: in.Zones,
		FeeMinor: in.FeeMinor, Channel: defaultString(in.Channel, "whatsapp"),
		PayoutRule: payoutRule, PayoutFlatMinor: payoutFlat, PayoutPerKMMinor: payoutPerKM,
		IsActive: true, IsAvailable: true,
	}
	if in.IsActive != nil {
		rider.IsActive = *in.IsActive
	}
	if in.IsAvailable != nil {
		rider.IsAvailable = *in.IsAvailable
	}
	if err := s.repo.CreateRider(ctx, rider); err != nil {
		return nil, err
	}
	return rider, nil
}

func (s *Service) UpdateRider(ctx context.Context, businessID, riderID uuid.UUID, in UpdateRiderInput) (*Rider, error) {
	updates := map[string]any{}
	if in.Name != nil {
		updates["name"] = strings.TrimSpace(*in.Name)
	}
	if in.Phone != nil {
		updates["phone"] = strings.TrimSpace(*in.Phone)
	}
	if in.Email != nil {
		updates["email"] = strings.TrimSpace(*in.Email)
	}
	if in.PhotoURL != nil {
		updates["photo_url"] = strings.TrimSpace(*in.PhotoURL)
	}
	if in.VehicleType != nil {
		updates["vehicle_type"] = defaultString(strings.TrimSpace(*in.VehicleType), "bike")
	}
	if in.VehiclePlate != nil {
		updates["vehicle_plate"] = strings.TrimSpace(*in.VehiclePlate)
	}
	if in.VehicleDescription != nil {
		updates["vehicle_description"] = strings.TrimSpace(*in.VehicleDescription)
	}
	if in.ZoneIDs != nil {
		encoded, _ := jsonBytes(*in.ZoneIDs)
		updates["zone_ids"] = models.JSONB(encoded)
	}
	if in.Zones != nil {
		encoded, _ := jsonBytes(*in.Zones)
		updates["zones"] = models.JSONB(encoded)
	}
	if in.FeeMinor != nil {
		updates["fee_minor"] = *in.FeeMinor
	}
	if in.PayoutRule != nil || in.PayoutFlatMinor != nil || in.PayoutPerKMMinor != nil {
		current, err := s.repo.GetRider(ctx, businessID, riderID)
		if err != nil {
			return nil, err
		}
		rule, flat, perKM := current.PayoutRule, current.PayoutFlatMinor, current.PayoutPerKMMinor
		if in.PayoutRule != nil {
			rule = *in.PayoutRule
		}
		if in.PayoutFlatMinor != nil {
			flat = *in.PayoutFlatMinor
		}
		if in.PayoutPerKMMinor != nil {
			perKM = *in.PayoutPerKMMinor
		}
		normalized, nextFlat, nextPerKM, err := deliveries.NormalizePayoutRule(rule, flat, perKM)
		if err != nil {
			return nil, apperrors.Invalid(err)
		}
		updates["payout_rule"] = normalized
		updates["payout_flat_minor"] = nextFlat
		updates["payout_per_km_minor"] = nextPerKM
	}
	if in.Channel != nil {
		updates["channel"] = *in.Channel
	}
	if in.IsActive != nil {
		updates["is_active"] = *in.IsActive
	}
	if in.IsAvailable != nil {
		updates["is_available"] = *in.IsAvailable
	}
	if len(updates) == 0 {
		return s.repo.GetRider(ctx, businessID, riderID)
	}
	return s.repo.UpdateRider(ctx, businessID, riderID, updates)
}

// ─── Providers ───────────────────────────────────────────────────────────────

var providerNames = map[string]string{
	"shipbubble":      "Shipbubble",
	"gig":             "GIG Logistics",
	"kwik":            "Kwik",
	"bizup":           "Biztika Riders",
	"terminal_africa": "Terminal Africa",
}

func (s *Service) ListProviders(ctx context.Context, businessID uuid.UUID) ([]Provider, error) {
	// Surface the adapters this server can actually run, even before the
	// business connects one, so the UI never offers an unimplemented provider.
	for _, slug := range []string{ProviderShipbubble, ProviderBizUp, ProviderTerminalAfrica} {
		if _, err := s.repo.EnsureProvider(ctx, businessID, slug, providerNames[slug]); err != nil {
			return nil, err
		}
	}
	list, err := s.repo.ListProviders(ctx, businessID)
	if err != nil {
		return nil, err
	}
	available := make([]Provider, 0, len(list))
	for _, p := range list {
		if p.Slug == ProviderShipbubble || p.Slug == ProviderBizUp || p.Slug == ProviderTerminalAfrica {
			available = append(available, p)
		}
	}
	return available, nil
}

func (s *Service) ConnectProvider(ctx context.Context, businessID uuid.UUID, slug, name string, credentials map[string]any) (*Provider, error) {
	slug = strings.ToLower(strings.TrimSpace(slug))
	if slug == "" {
		return nil, apperrors.Invalid(fmt.Errorf("provider slug is required"))
	}
	if name == "" {
		name = providerNames[slug]
	}
	if name == "" {
		name = slug
	}
	if slug != ProviderShipbubble && slug != ProviderBizUp && slug != ProviderTerminalAfrica {
		return nil, apperrors.Invalid(fmt.Errorf("no adapter is available for provider %q; supported providers are %s, %s and %s", slug, ProviderShipbubble, ProviderBizUp, ProviderTerminalAfrica))
	}

	adapter, err := newDeliveryAdapter(slug, credentials, s.repo.DB())
	if err != nil {
		return nil, apperrors.Invalid(err)
	}
	if _, err := adapter.Test(ctx); err != nil {
		return nil, apperrors.Invalid(fmt.Errorf("provider connection could not be verified: %w", err))
	}
	// Terminal Africa subscriptions live on the account, so they are registered
	// when that account is connected.
	s.subscribeDeliveryWebhook(ctx, slug, credentials, credentials)
	return s.repo.SetProviderConnection(ctx, businessID, slug, name, true, credentials)
}

// TrackShipment refreshes the live carrier status for a booked shipment. The
// provider order id returned at booking is the shipment id used here.
func (s *Service) TrackShipment(ctx context.Context, businessID uuid.UUID, slug, shipmentID string) (map[string]any, error) {
	slug = strings.ToLower(strings.TrimSpace(slug))
	if slug == "" {
		return nil, apperrors.Invalid(fmt.Errorf("provider slug is required"))
	}
	p, err := s.repo.GetProvider(ctx, businessID, slug)
	if err != nil || p == nil {
		return nil, apperrors.Conflict(fmt.Errorf("provider is not connected"))
	}
	if !p.IsConnected {
		return nil, apperrors.Conflict(fmt.Errorf("provider is not connected"))
	}
	adapter, err := newDeliveryAdapter(slug, providerConfigMap(*p), s.repo.DB())
	if err != nil {
		return nil, apperrors.Invalid(err)
	}
	tracker, ok := adapter.(shipmentTracker)
	if !ok {
		return nil, apperrors.Invalid(fmt.Errorf("provider %q does not support live tracking", slug))
	}
	result, err := tracker.Track(ctx, shipmentID)
	if err != nil {
		return nil, apperrors.Unavailable(fmt.Errorf("could not fetch shipment tracking: %w", err))
	}
	return result, nil
}

func (s *Service) DisconnectProvider(ctx context.Context, businessID uuid.UUID, slug string) error {
	slug = strings.ToLower(strings.TrimSpace(slug))
	_, err := s.repo.SetProviderConnected(ctx, businessID, slug, providerNames[slug], false)
	return err
}

func (s *Service) TestProvider(ctx context.Context, businessID uuid.UUID, slug string) (*Provider, string, error) {
	slug = strings.ToLower(strings.TrimSpace(slug))
	if slug == "" {
		return nil, "", apperrors.Invalid(fmt.Errorf("provider slug is required"))
	}
	p, err := s.repo.GetProvider(ctx, businessID, slug)
	if err != nil || p == nil {
		return nil, "", apperrors.Conflict(fmt.Errorf("provider is not connected"))
	}
	if !p.IsConnected {
		return p, "", apperrors.Conflict(fmt.Errorf("provider is not connected"))
	}
	adapter, err := newDeliveryAdapter(slug, providerConfigMap(*p), s.repo.DB())
	if err != nil {
		return p, "", apperrors.Invalid(err)
	}
	message, testErr := adapter.Test(ctx)
	p, err = s.repo.MarkProviderTested(ctx, businessID, slug, p.Name)
	if err != nil {
		return nil, "", err
	}
	if testErr != nil {
		return p, "", apperrors.Unavailable(fmt.Errorf("provider test failed: %w", testErr))
	}
	return p, message, nil
}

// DiscoverProvider lists a provider account's saved addresses and package
// categories so the connect form can offer them instead of asking for codes.
func (s *Service) DiscoverProvider(ctx context.Context, businessID uuid.UUID, slug string, credentials map[string]any) (*ProviderSetup, error) {
	slug = strings.ToLower(strings.TrimSpace(slug))
	if slug == "" {
		return nil, apperrors.Invalid(fmt.Errorf("provider slug is required"))
	}
	discoverer, err := newProviderDiscoverer(slug, credentials)
	if err != nil {
		return nil, apperrors.Invalid(err)
	}
	setup, err := discoverer.Discover(ctx)
	if err != nil {
		return nil, apperrors.Unavailable(fmt.Errorf("could not fetch provider setup options: %w", err))
	}
	return &setup, nil
}

// ProviderConnectionStatus reports which providers the business has connected.
// It intentionally avoids returning stored credentials.
func (s *Service) ProviderConnectionStatus(ctx context.Context, businessID uuid.UUID) (map[string]bool, error) {
	list, err := s.repo.ListProviders(ctx, businessID)
	if err != nil {
		return nil, err
	}
	out := make(map[string]bool, len(list))
	for _, p := range list {
		out[p.Slug] = p.IsConnected
	}
	return out, nil
}

// ─── Event emission adapter for other modules ────────────────────────────────

// EmitOrderEvent is called by the orders service after a committed change.
// The dedupe key combines the order and event type so a retry cannot create a
// second execution for the same fact.
func (s *Service) EmitOrderEvent(ctx context.Context, businessID uuid.UUID, eventType string, data map[string]any) {
	key := ""
	if order, ok := data["order"].(map[string]any); ok {
		if id, ok := order["id"].(string); ok && id != "" {
			// payment.successful and order.paid describe the same business fact.
			// Sharing a dedupe key means an older emitter cannot double-run a
			// workflow that listens for either spelling.
			key = fmt.Sprintf("%s:%s:%s", businessID, id, canonicalOrderEventType(eventType))
		}
	}
	if key == "" {
		key = fmt.Sprintf("%s:%s:%d", businessID, eventType, time.Now().UnixNano())
	}
	log := observability.FromContext(ctx).With(
		"service", "workflows",
		slog.Group("trigger",
			"type", eventType,
			"source", eventSource(eventType),
			"dedupe_key", key,
			"business_id", businessID.String(),
		),
	)
	log.Info("Order event received by the workflow engine", "event", "event.emit.requested")
	if err := s.EmitEvent(ctx, businessID, eventType, data, key); err != nil {
		log.Error("Order event could not be emitted",
			"event", "event.emit.failed",
			errorGroup("emit_failed", err.Error(), false),
		)
	}
}

// canonicalOrderEventType collapses aliases for the same order fact so retries
// and older emitters do not create parallel executions.
func canonicalOrderEventType(eventType string) string {
	switch strings.ToLower(strings.ReplaceAll(strings.TrimSpace(eventType), ".", "_")) {
	case "payment_successful", "order_paid":
		return "order_paid"
	default:
		return eventType
	}
}
