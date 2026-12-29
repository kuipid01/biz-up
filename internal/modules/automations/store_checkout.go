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
	"github.com/kuipid01/bizup/internal/platform/validator"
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
	settings, err := s.repo.GetPaymentSettings(ctx, businessID)
	if err != nil {
		return nil, err
	}
	options := &assistant.PaymentOptions{}
	if settings == nil {
		return options, nil
	}

	methods := paymentMethodsFromJSON(settings.EnabledMethods)
	accounts, err := s.repo.ListBankAccounts(ctx, businessID)
	if err != nil {
		return nil, err
	}
	for _, account := range accounts {
		bank := assistant.BankDetails{
			ID:            account.ID.String(),
			BankName:      account.BankName,
			BankCode:      account.BankCode,
			AccountNumber: account.AccountNumber,
			AccountName:   account.AccountName,
			IsDefault:     account.IsDefault,
		}
		if !bank.Complete() {
			continue
		}
		options.BankAccounts = append(options.BankAccounts, bank)
		if account.IsDefault {
			options.Bank = bank
		}
	}
	if methods["bank_transfer"] && len(options.BankAccounts) > 0 {
		options.BankTransfer = true
		if !options.Bank.Complete() {
			options.Bank = options.BankAccounts[0]
		}
	}
	connection, err := s.repo.GetPayConnectConnection(ctx, businessID)
	if err != nil {
		return nil, err
	}
	if connection != nil && connection.Connected &&
		strings.TrimSpace(connection.APIKey) != "" &&
		strings.TrimSpace(connection.BaseURL) != "" {
		options.Card = true
	}
	paystack, err := s.repo.GetPaystackConnection(ctx, businessID)
	if err != nil {
		return nil, err
	}
	if paystack != nil && paystack.Connected && strings.TrimSpace(paystack.SecretKey) != "" {
		options.Card = true
	}
	if settings.CODEnabled || methods["cod"] {
		options.COD = true
		options.CODPolicy, err = codPolicyFromJSON(settings.CODRules)
		if err != nil {
			return nil, err
		}
		zones, err := s.repo.ListShippingZones(ctx, businessID)
		if err != nil {
			return nil, err
		}
		zoneNames := make(map[string]string, len(zones))
		for _, zone := range zones {
			zoneNames[zone.ID.String()] = zone.Name
		}
		for _, zoneID := range options.CODPolicy.AllowedZoneIDs {
			if name := zoneNames[zoneID]; name != "" {
				options.CODPolicy.AllowedZones = append(options.CODPolicy.AllowedZones, name)
			}
		}
	}
	return options, nil
}

func (s *Service) ValidateCOD(ctx context.Context, businessID, customerID uuid.UUID, totalMinor int64, zoneID string) (*assistant.CODEligibility, error) {
	options, err := s.GetPaymentOptions(ctx, businessID)
	if err != nil {
		return nil, err
	}
	if !options.COD {
		return &assistant.CODEligibility{Reason: "Cash on delivery is not enabled for this store."}, nil
	}
	hasCancelled := false
	if options.CODPolicy.RestrictRepeatCancel && customerID != uuid.Nil {
		hasCancelled, err = s.repo.HasCancelledOrders(ctx, businessID, customerID)
		if err != nil {
			return nil, err
		}
	}
	if reason := codPolicyFailure(options.CODPolicy, totalMinor, zoneID, customerID, hasCancelled); reason != "" {
		return &assistant.CODEligibility{Reason: reason}, nil
	}
	return &assistant.CODEligibility{Allowed: true}, nil
}

func codPolicyFailure(policy assistant.CODPolicy, totalMinor int64, zoneID string, customerID uuid.UUID, hasCancelled bool) string {
	if policy.MaxAmountMinor > 0 && totalMinor > policy.MaxAmountMinor {
		return "This order is above the store's cash-on-delivery limit."
	}
	if policy.RequireDeposit {
		return "This store requires an upfront deposit for cash on delivery. The store owner needs to arrange it."
	}
	if len(policy.AllowedZoneIDs) > 0 {
		allowed := false
		for _, allowedID := range policy.AllowedZoneIDs {
			if allowedID == zoneID && zoneID != "" {
				allowed = true
				break
			}
		}
		if !allowed {
			return "Cash on delivery is not available in this delivery zone."
		}
	}
	if policy.RestrictRepeatCancel {
		if customerID == uuid.Nil {
			return "The store cannot verify cash-on-delivery eligibility for this customer."
		}
		if hasCancelled {
			return "Cash on delivery is unavailable because this customer has a previous cancelled order."
		}
	}
	return ""
}

func codPolicyFromJSON(raw models.JSONB) (assistant.CODPolicy, error) {
	var policy assistant.CODPolicy
	if len(raw) == 0 {
		return policy, nil
	}
	if err := json.Unmarshal(raw, &policy); err != nil {
		return assistant.CODPolicy{}, fmt.Errorf("decode cash-on-delivery rules: %w", err)
	}
	for _, zoneID := range policy.AllowedZoneIDs {
		if strings.TrimSpace(zoneID) == "" {
			return assistant.CODPolicy{}, fmt.Errorf("cash-on-delivery rules contain an empty delivery zone ID")
		}
	}
	return policy, nil
}

// CreateStorePaymentLink returns a hosted checkout link for one store order.
// Paystack is used when the store has connected it, because most Nigerian
// stores already run Paystack; PayConnect stays as the fallback. Neither key
// ever leaves the server.
func (s *Service) CreateStorePaymentLink(ctx context.Context, businessID uuid.UUID, req assistant.PaymentLinkRequest) (string, error) {
	// The card email gate lives at the gateway boundary, not only in one
	// caller, so no future checkout path can create a card payment without the
	// payer's own email.
	normalizedEmail, err := validator.NormalizeEmail(req.CustomerEmail)
	if err != nil {
		return "", apperrors.Invalid(fmt.Errorf("card checkout needs the customer's valid email address"))
	}
	req.CustomerEmail = normalizedEmail
	paystack, err := s.repo.GetPaystackConnection(ctx, businessID)
	if err != nil {
		return "", err
	}
	if paystack != nil && paystack.Connected && strings.TrimSpace(paystack.SecretKey) != "" {
		return s.createPaystackPaymentLink(ctx, businessID, req)
	}
	return s.createPayConnectPaymentLink(ctx, businessID, req)
}

// createPayConnectPaymentLink asks PayConnect for a hosted checkout link for
// one store order.
func (s *Service) createPayConnectPaymentLink(ctx context.Context, businessID uuid.UUID, req assistant.PaymentLinkRequest) (string, error) {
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
	quote := &assistant.DeliveryQuote{Required: true, ZoneName: zone.Name, ZoneID: zone.ID.String()}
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

func (s *Service) ResolveDeliveryZone(ctx context.Context, businessID uuid.UUID, country, state string) (*assistant.DeliveryZoneRef, error) {
	zones, err := s.repo.ListShippingZones(ctx, businessID)
	if err != nil {
		return nil, err
	}
	if len(zones) == 0 {
		return nil, nil
	}
	zone := selectShippingZone(zones, country, state)
	return &assistant.DeliveryZoneRef{ID: zone.ID.String(), Name: zone.Name}, nil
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
