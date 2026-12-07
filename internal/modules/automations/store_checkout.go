package automations

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/google/uuid"

	"github.com/kuipid01/bizup/internal/database/models"
	"github.com/kuipid01/bizup/internal/modules/conversations/assistant"
	apperrors "github.com/kuipid01/bizup/internal/platform/errors"
)

// payConnectPaymentsPath creates one payment and returns the provider's hosted
// checkout URL for it. The request carries the order number as `reference`,
// which PayConnect echoes on its payment.succeeded webhook so
// ProcessPayConnectWebhook can reconcile the order through
// MarkPaidByReference.
const payConnectPaymentsPath = "/payments"

// payconnectPaymentLinkPayload accepts the field names PayConnect revisions use
// for the hosted checkout URL so a rename does not break store checkout.
type payconnectPaymentLinkPayload struct {
	URL              string `json:"url"`
	CheckoutURL      string `json:"checkout_url"`
	AuthorizationURL string `json:"authorization_url"`
	PaymentLink      string `json:"payment_link"`
	Link             string `json:"link"`
	Reference        string `json:"reference"`
	ID               string `json:"id"`
}

func (p payconnectPaymentLinkPayload) hostedURL() string {
	for _, candidate := range []string{p.CheckoutURL, p.AuthorizationURL, p.PaymentLink, p.URL, p.Link} {
		if trimmed := strings.TrimSpace(candidate); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

// GetPaymentOptions reports only the methods a store can actually accept right
// now: bank transfer needs complete account details, PayConnect needs a
// connected account, and COD follows the store's own toggle.
func (s *Service) GetPaymentOptions(ctx context.Context, businessID uuid.UUID) (*assistant.PaymentOptions, error) {
	cfg, err := s.repo.GetPaymentConfig(ctx, businessID)
	if err != nil {
		return nil, err
	}
	options := &assistant.PaymentOptions{}
	if cfg == nil {
		return options, nil
	}

	methods := paymentMethodsFromJSON(cfg.EnabledMethods)
	bank := bankDetailsFromJSON(cfg.BankDetails)
	if methods["bank_transfer"] && bank.Complete() {
		options.BankTransfer = true
		options.Bank = bank
	}
	if cfg.PayConnectConnected &&
		strings.TrimSpace(cfg.PayConnectAPIKey) != "" &&
		strings.TrimSpace(cfg.PayConnectBaseURL) != "" {
		options.PayConnect = true
	}
	if cfg.CODEnabled || methods["cod"] {
		options.COD = true
	}
	return options, nil
}

// CreateStorePaymentLink asks PayConnect for a hosted checkout link for one
// store order. The API key never leaves the server.
func (s *Service) CreateStorePaymentLink(ctx context.Context, businessID uuid.UUID, req assistant.PaymentLinkRequest) (string, error) {
	if req.AmountMinor <= 0 {
		return "", apperrors.Invalid(fmt.Errorf("payment link amount must be greater than zero"))
	}
	reference := strings.TrimSpace(req.Reference)
	if reference == "" {
		return "", apperrors.Invalid(fmt.Errorf("payment link reference is required"))
	}

	// PayConnect requires the payer's email on every payment; without one the
	// request is rejected before it reaches the provider.
	email := strings.TrimSpace(req.CustomerEmail)
	if email == "" {
		return "", apperrors.Invalid(fmt.Errorf("PayConnect needs the customer's email address for the payment receipt"))
	}

	apiKey, baseURL, err := s.repo.GetPayConnectAPIKey(ctx, businessID)
	if err != nil {
		return "", apperrors.Unavailable(fmt.Errorf("connect PayConnect to take card payments"))
	}

	body := map[string]any{
		"amount":      req.AmountMinor,
		"currency":    strings.ToUpper(strings.TrimSpace(req.Currency)),
		"reference":   reference,
		"description": strings.TrimSpace(req.Description),
		"customer": map[string]any{
			"email": email,
		},
		"metadata": map[string]any{
			"order_number": reference,
			"business_id":  businessID.String(),
		},
	}
	customer := body["customer"].(map[string]any)
	if name := strings.TrimSpace(req.CustomerName); name != "" {
		customer["name"] = name
	}
	if phone := strings.TrimSpace(req.CustomerPhone); phone != "" {
		customer["phone"] = phone
	}

	// The order number is the idempotency key: a retried checkout returns the
	// same payment (and link) instead of creating a second charge.
	var payload payconnectPaymentLinkPayload
	if err := payConnectRequestWithIdempotency(ctx, baseURL, apiKey, http.MethodPost, payConnectPaymentsPath, body, &payload, "bizup-order-"+reference); err != nil {
		return "", apperrors.Unavailable(fmt.Errorf("create payconnect payment: %w", err))
	}
	link := payload.hostedURL()
	if link == "" {
		return "", apperrors.Unavailable(fmt.Errorf("PayConnect did not return a checkout link"))
	}
	return link, nil
}

// ResolveDeliveryQuote reports whether the store delivers at all and, when the
// cart and destination are known, the cheapest active rate for the matching
// shipping zone. Zones are matched on country or region, then the default zone
// is used.
func (s *Service) ResolveDeliveryQuote(ctx context.Context, businessID uuid.UUID, country, state string, subtotalMinor int64) (*assistant.DeliveryQuote, error) {
	zones, err := s.repo.ListShippingZones(ctx, businessID)
	if err != nil {
		return nil, err
	}
	if len(zones) == 0 {
		return &assistant.DeliveryQuote{Required: false}, nil
	}
	zone := selectShippingZone(zones, country, state)
	quote := &assistant.DeliveryQuote{Required: true, ZoneName: zone.Name}
	if subtotalMinor <= 0 {
		// The cart is still being built; the fee is quoted once it has items.
		return quote, nil
	}
	fee, err := s.CalculateShippingCost(ctx, businessID, zone.ID, subtotalMinor)
	if err != nil {
		// A deliverable destination with no matching rate keeps the fee at zero
		// rather than inventing a price; the merchant sees the delivery request.
		return quote, nil
	}
	quote.FeeMinor = fee
	return quote, nil
}

func selectShippingZone(zones []ShippingZone, country, state string) ShippingZone {
	country = strings.TrimSpace(country)
	state = strings.TrimSpace(state)
	if country != "" || state != "" {
		for i := range zones {
			if zoneMatches(zones[i], country, state) {
				return zones[i]
			}
		}
	}
	for i := range zones {
		if zones[i].IsDefault {
			return zones[i]
		}
	}
	return zones[0]
}

func zoneMatches(zone ShippingZone, country, state string) bool {
	if country != "" {
		for _, value := range jsonStringList(zone.Countries) {
			if strings.EqualFold(value, country) {
				return true
			}
		}
	}
	if state != "" {
		for _, value := range jsonStringList(zone.Regions) {
			if strings.EqualFold(value, state) {
				return true
			}
		}
	}
	return false
}

func jsonStringList(raw models.JSONB) []string {
	if len(raw) == 0 {
		return nil
	}
	var values []string
	if err := json.Unmarshal(raw, &values); err != nil {
		return nil
	}
	return values
}

func paymentMethodsFromJSON(raw models.JSONB) map[string]bool {
	methods := make(map[string]bool)
	if len(raw) == 0 {
		return methods
	}
	var values []string
	if err := json.Unmarshal(raw, &values); err != nil {
		return methods
	}
	for _, value := range values {
		cleaned := strings.ToLower(strings.TrimSpace(value))
		if cleaned != "" {
			methods[cleaned] = true
		}
	}
	return methods
}

func bankDetailsFromJSON(raw models.JSONB) assistant.BankDetails {
	if len(raw) == 0 {
		return assistant.BankDetails{}
	}
	var values map[string]any
	if err := json.Unmarshal(raw, &values); err != nil {
		return assistant.BankDetails{}
	}
	pick := func(keys ...string) string {
		for _, key := range keys {
			if value, ok := values[key]; ok {
				if text := strings.TrimSpace(fmt.Sprint(value)); text != "" {
					return text
				}
			}
		}
		return ""
	}
	return assistant.BankDetails{
		BankName:      pick("bank_name", "bankName", "bank"),
		AccountNumber: pick("account_number", "accountNumber"),
		AccountName:   pick("account_name", "accountName"),
	}
}
