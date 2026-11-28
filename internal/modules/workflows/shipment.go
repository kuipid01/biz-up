package workflows

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/kuipid01/bizup/internal/database/models"
	"github.com/kuipid01/bizup/internal/modules/workflows/deliverywebhook"
	apperrors "github.com/kuipid01/bizup/internal/platform/errors"
)

// Shipment is a booked parcel at a carrier. It exists so a booking survives the
// workflow execution that made it: the shipping page can list it and carrier
// status webhooks have a row to update.
type Shipment struct {
	ID                uuid.UUID    `gorm:"type:uuid;primaryKey" json:"id"`
	BusinessID        uuid.UUID    `gorm:"type:uuid" json:"business_id"`
	OrderID           *uuid.UUID   `gorm:"type:uuid" json:"order_id,omitempty"`
	ProviderSlug      string       `json:"provider_slug"`
	ProviderOrderID   string       `json:"provider_order_id"`
	Status            string       `json:"status"`
	Courier           string       `json:"courier"`
	TrackingNumber    string       `json:"tracking_number"`
	TrackingURL       string       `json:"tracking_url"`
	CostMinor         int64        `json:"cost_minor"`
	QuotedMinor       int64        `json:"quoted_minor"`
	WalletChargeMinor int64        `json:"wallet_charge_minor"`
	Currency          string       `json:"currency"`
	TrackingSnapshot  models.JSONB `json:"tracking_snapshot,omitempty"`
	BookedAt          *time.Time   `json:"booked_at,omitempty"`
	LastTrackedAt     *time.Time   `json:"last_tracked_at,omitempty"`
	CreatedAt         time.Time    `json:"created_at"`
	UpdatedAt         time.Time    `json:"updated_at"`
}

func (Shipment) TableName() string { return "shipments" }

// recordShipment stores the booking returned by a carrier. It runs after the
// charge so the row reflects what was actually paid; a duplicate provider order
// id (a retried workflow) is ignored rather than failing the execution.
func (d *DBDeps) recordShipment(ctx context.Context, businessID uuid.UUID, orderID string, quote quotePayload, booking map[string]any, walletCharge int64) error {
	providerOrderID := strings.TrimSpace(fmt.Sprint(booking["provider_order_id"]))
	if providerOrderID == "" || providerOrderID == "<nil>" {
		return fmt.Errorf("the carrier did not return a shipment id, so the booking cannot be tracked")
	}
	bookedAt := time.Now().UTC()
	shipment := &Shipment{
		BusinessID:        businessID,
		ProviderSlug:      quote.Provider,
		ProviderOrderID:   providerOrderID,
		Status:            deliverywebhook.CanonicalStatus(quote.Provider, shipmentText(booking["status"])),
		Courier:           shipmentText(booking["courier"]),
		TrackingNumber:    shipmentText(booking["tracking_number"]),
		TrackingURL:       shipmentText(booking["tracking_url"]),
		CostMinor:         shipmentInt64(booking["shipping_fee_minor"]),
		QuotedMinor:       quote.PriceMinor,
		WalletChargeMinor: walletCharge,
		Currency:          strings.ToUpper(shipmentText(booking["currency"])),
		BookedAt:          &bookedAt,
	}
	if shipment.Status == "" {
		shipment.Status = "pending"
	}
	if strings.TrimSpace(orderID) != "" {
		if parsed, err := uuid.Parse(strings.TrimSpace(orderID)); err == nil {
			shipment.OrderID = &parsed
		}
	}
	return d.db.WithContext(ctx).Clauses(clause.OnConflict{DoNothing: true}).Create(shipment).Error
}

// ─── Carrier webhooks ────────────────────────────────────────────────────────

var terminalAfricaWebhookEvents = []string{
	"shipment.created",
	"shipment.updated",
	"shipment.in-transit",
	"shipment.delivered",
	"shipment.returned",
	"shipment.cancelled",
}

// SetPublicBaseURL is the origin carriers can reach this server on. Webhook
// URLs are derived from it; without one, Terminal Africa cannot subscribe.
func (s *Service) SetPublicBaseURL(baseURL string) {
	s.publicBaseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
}

// DeliveryWebhookURL is the callback URL a carrier account must be pointed at.
func (s *Service) DeliveryWebhookURL(provider string) string {
	return s.publicBaseURL + "/api/v1/integrations/delivery/webhooks/" + strings.ToLower(strings.TrimSpace(provider))
}

// carrierWebhookURL is the callback to show a merchant, empty when this server
// has no public origin to receive it on.
func (s *Service) carrierWebhookURL(provider string) string {
	if s.publicBaseURL == "" {
		return ""
	}
	return s.DeliveryWebhookURL(provider)
}

// ApplyDeliveryWebhook authenticates and applies a carrier status callback.
// Unknown shipment ids are accepted and ignored: a carrier must not retry a
// delivery that predates the shipment record, and another account's shipment
// must not leak whether it exists.
func (s *Service) ApplyDeliveryWebhook(ctx context.Context, provider string, raw []byte, signature string) error {
	provider = strings.ToLower(strings.TrimSpace(provider))
	if !deliverywebhook.Supported(provider) {
		return apperrors.NotFound(fmt.Errorf("no delivery webhook is supported for provider %q", provider))
	}
	event, err := deliverywebhook.Parse(provider, raw)
	if err != nil {
		return apperrors.Invalid(err)
	}

	var shipment Shipment
	err = s.repo.DB().WithContext(ctx).
		Where("provider_slug = ? AND provider_order_id = ?", provider, event.ProviderOrderID).
		First(&shipment).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		s.logger.Info("Ignoring delivery webhook for an unknown shipment",
			"event", "delivery.webhook.unknown_shipment",
			"provider", provider,
			"provider_order_id", event.ProviderOrderID,
		)
		return nil
	}
	if err != nil {
		return err
	}

	secret, err := s.providerWebhookSecret(ctx, shipment.BusinessID, provider)
	if err != nil {
		return err
	}
	if err := deliverywebhook.Verify(provider, raw, signature, secret); err != nil {
		return apperrors.Unauthenticated(err)
	}

	now := time.Now().UTC()
	updates := map[string]any{
		"updated_at":        now,
		"last_tracked_at":   now,
		"tracking_snapshot": models.JSONB(raw),
	}
	if status := deliverywebhook.CanonicalStatus(provider, event.Status); status != "" {
		updates["status"] = status
	}
	if event.TrackingNumber != "" {
		updates["tracking_number"] = event.TrackingNumber
	}
	if event.TrackingURL != "" {
		updates["tracking_url"] = event.TrackingURL
	}
	if err := s.repo.DB().WithContext(ctx).Model(&Shipment{}).Where("id = ?", shipment.ID).Updates(updates).Error; err != nil {
		return fmt.Errorf("store carrier status update: %w", err)
	}
	s.logger.Info("Applied delivery webhook",
		"event", "delivery.webhook.applied",
		"provider", provider,
		"shipment_id", shipment.ID,
		"status", updates["status"],
	)
	return nil
}

// providerWebhookSecret returns the key the carrier signs callbacks with. A
// merchant-supplied webhook_secret wins; otherwise the account API token is the
// signing key for both carriers, including platform-managed accounts whose
// token never reaches the database.
func (s *Service) providerWebhookSecret(ctx context.Context, businessID uuid.UUID, slug string) (string, error) {
	provider, err := s.repo.GetProvider(ctx, businessID, slug)
	if err != nil {
		return "", err
	}
	if provider == nil {
		return "", apperrors.Conflict(fmt.Errorf("%s is not connected, so its webhook cannot be verified", slug))
	}
	config := providerConfigMap(*provider)
	for _, key := range []string{"webhook_secret", "api_token"} {
		if value, ok := config[key].(string); ok && strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value), nil
		}
	}
	return "", apperrors.Unavailable(fmt.Errorf("no webhook signing key is configured for %s", slug))
}

// subscribeDeliveryWebhook stores the callback URL every carrier account has to
// be pointed at, and registers the subscription where the carrier allows it.
// Registration is best effort: a carrier outage must not block activation.
func (s *Service) subscribeDeliveryWebhook(ctx context.Context, slug string, config, stored map[string]any) {
	if s.publicBaseURL == "" {
		return
	}
	stored["webhook_url"] = s.DeliveryWebhookURL(slug)
	if slug != ProviderTerminalAfrica {
		return
	}
	webhookID, err := s.subscribeTerminalAfricaWebhook(ctx, config)
	if err != nil {
		s.logger.Warn("Could not register the Terminal Africa delivery webhook",
			"event", "delivery.webhook.subscribe_failed", "error", err)
		return
	}
	if webhookID != "" {
		stored["webhook_id"] = webhookID
	}
}

// subscribeTerminalAfricaWebhook registers Biztika's callback on the Terminal
// Africa account. Terminal Africa has a subscription API, so activation can
// finish the wiring; Shipbubble only exposes the URL in its dashboard.
func (s *Service) subscribeTerminalAfricaWebhook(ctx context.Context, config map[string]any) (string, error) {
	if s.publicBaseURL == "" {
		return "", fmt.Errorf("PUBLIC_API_BASE_URL is not set, so Terminal Africa cannot be given a webhook URL")
	}
	adapter, err := newDeliveryAdapter(ProviderTerminalAfrica, config, s.repo.DB())
	if err != nil {
		return "", err
	}
	africa, ok := adapter.(*terminalAfricaAdapter)
	if !ok {
		return "", fmt.Errorf("no Terminal Africa adapter is available")
	}
	live := !strings.Contains(strings.ToLower(africa.cfg.baseURL()), "sandbox")
	return africa.CreateWebhook(ctx, s.DeliveryWebhookURL(ProviderTerminalAfrica), live, terminalAfricaWebhookEvents)
}

func shipmentText(value any) string {
	switch typed := value.(type) {
	case string:
		return strings.TrimSpace(typed)
	case nil:
		return ""
	default:
		return strings.TrimSpace(fmt.Sprint(typed))
	}
}

func shipmentInt64(value any) int64 {
	switch typed := value.(type) {
	case int64:
		return typed
	case int:
		return int64(typed)
	case float64:
		return int64(typed)
	default:
		return 0
	}
}
