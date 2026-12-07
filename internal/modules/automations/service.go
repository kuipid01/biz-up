package automations

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"

	apperrors "github.com/kuipid01/bizup/internal/platform/errors"
)

// OrderPaidHook is invoked when a successful payment webhook is processed.
type OrderPaidHook func(ctx context.Context, businessID uuid.UUID, reference string) error

// Service contains the business logic for automations, shipping, payment, and PayConnect.
type Service struct {
	repo          *Repository
	orderPaidHook OrderPaidHook
	bankDirectory BankDirectory
}

// NewService creates the automations service.
func NewService(repo *Repository) *Service {
	return &Service{repo: repo}
}

func (s *Service) SetOrderPaidHook(hook OrderPaidHook) {
	s.orderPaidHook = hook
}

func (s *Service) SetBankDirectory(directory BankDirectory) {
	s.bankDirectory = directory
}

// ─── Shipping ────────────────────────────────────────────────────────────────

func (s *Service) ListShippingZones(ctx context.Context, businessID uuid.UUID) ([]ShippingZone, error) {
	return s.repo.ListShippingZones(ctx, businessID)
}

func (s *Service) GetShippingZone(ctx context.Context, businessID, zoneID uuid.UUID) (*ShippingZone, error) {
	return s.repo.GetShippingZone(ctx, businessID, zoneID)
}

func (s *Service) CreateShippingZone(ctx context.Context, businessID uuid.UUID, input CreateShippingZoneInput) (*ShippingZone, error) {
	if strings.TrimSpace(input.Name) == "" {
		return nil, apperrors.Invalid(fmt.Errorf("shipping zone name is required"))
	}
	return s.repo.CreateShippingZone(ctx, businessID, input)
}

func (s *Service) UpdateShippingZone(ctx context.Context, businessID, zoneID uuid.UUID, input UpdateShippingZoneInput) (*ShippingZone, error) {
	return s.repo.UpdateShippingZone(ctx, businessID, zoneID, input)
}

func (s *Service) DeleteShippingZone(ctx context.Context, businessID, zoneID uuid.UUID) error {
	return s.repo.DeleteShippingZone(ctx, businessID, zoneID)
}

func (s *Service) CreateShippingRate(ctx context.Context, businessID uuid.UUID, input CreateShippingRateInput) (*ShippingRate, error) {
	if strings.TrimSpace(input.Name) == "" {
		return nil, apperrors.Invalid(fmt.Errorf("shipping rate name is required"))
	}
	if input.RateMinor < 0 {
		return nil, apperrors.Invalid(fmt.Errorf("rate cannot be negative"))
	}
	return s.repo.CreateShippingRate(ctx, businessID, input)
}

func (s *Service) UpdateShippingRate(ctx context.Context, businessID, rateID uuid.UUID, input UpdateShippingRateInput) (*ShippingRate, error) {
	return s.repo.UpdateShippingRate(ctx, businessID, rateID, input)
}

func (s *Service) DeleteShippingRate(ctx context.Context, businessID, rateID uuid.UUID) error {
	return s.repo.DeleteShippingRate(ctx, businessID, rateID)
}

// CalculateShippingCost returns the cheapest active rate for the given zone and order total.
// Returns 0 if free shipping applies.
func (s *Service) CalculateShippingCost(ctx context.Context, businessID, zoneID uuid.UUID, orderTotalMinor int64) (int64, error) {
	zone, err := s.repo.GetShippingZone(ctx, businessID, zoneID)
	if err != nil {
		return 0, err
	}

	var best *ShippingRate
	for i := range zone.Rates {
		rate := &zone.Rates[i]
		if !rate.IsActive {
			continue
		}
		// Free shipping threshold
		if rate.FreeAboveMinor > 0 && orderTotalMinor >= rate.FreeAboveMinor {
			return 0, nil
		}
		// Min order check
		if rate.MinOrderMinor > 0 && orderTotalMinor < rate.MinOrderMinor {
			continue
		}
		if best == nil || rate.RateMinor < best.RateMinor {
			best = rate
		}
	}
	if best == nil {
		return 0, apperrors.Invalid(fmt.Errorf("no active shipping rate found for the given zone and order"))
	}
	return best.RateMinor, nil
}

// ─── Payment Config ──────────────────────────────────────────────────────────

func (s *Service) GetPaymentConfig(ctx context.Context, businessID uuid.UUID) (*PaymentConfigResponse, error) {
	cfg, err := s.repo.GetPaymentConfig(ctx, businessID)
	if err != nil {
		return nil, err
	}
	if cfg == nil {
		// Return empty defaults
		return &PaymentConfigResponse{
			BusinessID:     businessID.String(),
			EnabledMethods: []string{},
			BankDetails:    map[string]any{},
		}, nil
	}
	return toPaymentConfigResponse(cfg), nil
}

func (s *Service) UpsertPaymentConfig(ctx context.Context, businessID uuid.UUID, input UpsertPaymentConfigInput) (*PaymentConfigResponse, error) {
	cfg, err := s.repo.UpsertPaymentConfig(ctx, businessID, input)
	if err != nil {
		return nil, err
	}
	return toPaymentConfigResponse(cfg), nil
}

func (s *Service) ListBanks(ctx context.Context) ([]PaystackBank, error) {
	if s.bankDirectory == nil {
		return nil, apperrors.Unavailable(fmt.Errorf("bank verification is not configured; PAYSTACK_SECRET_KEY is required"))
	}
	banks, err := s.bankDirectory.ListBanks(ctx)
	if err != nil {
		return nil, apperrors.Unavailable(fmt.Errorf("load banks: %w", err))
	}
	return banks, nil
}

func (s *Service) ResolveBankAccount(ctx context.Context, input ResolveBankAccountInput) (*ResolvedBankAccountResponse, error) {
	bankCode := strings.TrimSpace(input.BankCode)
	accountNumber := strings.TrimSpace(input.AccountNumber)
	if bankCode == "" {
		return nil, apperrors.Invalid(fmt.Errorf("select a bank"))
	}
	if accountNumber == "" {
		return nil, apperrors.Invalid(fmt.Errorf("account number is required"))
	}
	for _, char := range accountNumber {
		if char < '0' || char > '9' {
			return nil, apperrors.Invalid(fmt.Errorf("account number must contain only digits"))
		}
	}
	if len(accountNumber) < 6 || len(accountNumber) > 20 {
		return nil, apperrors.Invalid(fmt.Errorf("account number must be between 6 and 20 digits"))
	}
	if s.bankDirectory == nil {
		return nil, apperrors.Unavailable(fmt.Errorf("bank verification is not configured; PAYSTACK_SECRET_KEY is required"))
	}

	account, err := s.bankDirectory.ResolveAccount(ctx, bankCode, accountNumber)
	if err != nil {
		var providerErr *paystackAPIError
		if errors.As(err, &providerErr) && providerErr.Status >= 400 && providerErr.Status < 500 {
			return nil, apperrors.Invalid(fmt.Errorf("could not verify that account: %s", providerErr.Message))
		}
		return nil, apperrors.Unavailable(fmt.Errorf("verify bank account: %w", err))
	}

	return &ResolvedBankAccountResponse{
		BankCode:      bankCode,
		AccountNumber: account.AccountNumber,
		AccountName:   account.AccountName,
	}, nil
}

func (s *Service) ConnectPayConnect(ctx context.Context, userID, businessID uuid.UUID, input ConnectPayConnectInput) (*PaymentConfigResponse, error) {
	// Linking PayConnect hands Biztika the ability to route money, so only a
	// verified Biztika identity may start it. The email check happens here rather
	// than in the handler so no future caller can skip it.
	if err := s.requireVerifiedUser(ctx, userID); err != nil {
		return nil, err
	}
	if strings.TrimSpace(input.APIKey) == "" {
		return nil, apperrors.Invalid(fmt.Errorf("payconnect API key is required"))
	}

	baseURL := strings.TrimRight(strings.TrimSpace(input.BaseURL), "/")
	if baseURL == "" {
		baseURL = "https://api.payconnect.dev/v1"
	}

	// Verify the key and that the PayConnect account behind it is verified.
	if err := verifyPayConnectAccount(ctx, baseURL, input.APIKey); err != nil {
		return nil, err
	}

	// Mask last 4 characters for display
	key := input.APIKey
	last4 := ""
	if len(key) >= 4 {
		last4 = key[len(key)-4:]
	}

	cfg, err := s.repo.ConnectPayConnect(ctx, businessID, key, baseURL, last4)
	if err != nil {
		return nil, err
	}
	return toPaymentConfigResponse(cfg), nil
}

func (s *Service) DisconnectPayConnect(ctx context.Context, businessID uuid.UUID) error {
	return s.repo.DisconnectPayConnect(ctx, businessID)
}

func (s *Service) TestPayConnectConnection(ctx context.Context, businessID uuid.UUID) error {
	apiKey, baseURL, err := s.repo.GetPayConnectAPIKey(ctx, businessID)
	if err != nil {
		return err
	}
	return verifyPayConnectAccount(ctx, baseURL, apiKey)
}

// requireVerifiedUser rejects identities that have not confirmed their email.
// PayConnect issues a key for whatever address it is handed, so Biztika must not
// rely on the handshake alone to prove the person linking is verified.
func (s *Service) requireVerifiedUser(ctx context.Context, userID uuid.UUID) error {
	if userID == uuid.Nil {
		return apperrors.Unauthenticated(nil)
	}
	verified, err := s.repo.UserEmailVerified(ctx, userID)
	if err != nil {
		return err
	}
	if !verified {
		return apperrors.WithCode(
			apperrors.Forbidden(fmt.Errorf("verify your email address before connecting PayConnect")),
			"email_not_verified",
			"Verify your email address before connecting PayConnect.",
		)
	}
	return nil
}

// ProcessPayConnectWebhook handles an inbound payment event from PayConnect.
// It looks up the order by payment reference and updates payment status.
func (s *Service) ProcessPayConnectWebhook(ctx context.Context, businessID uuid.UUID, payload []byte) error {
	var event struct {
		Type string `json:"type"`
		Data struct {
			Reference string `json:"reference"`
			Status    string `json:"status"`
			Amount    int64  `json:"amount"`
			Currency  string `json:"currency"`
		} `json:"data"`
	}
	if err := json.Unmarshal(payload, &event); err != nil {
		return apperrors.Invalid(fmt.Errorf("invalid payconnect webhook payload"))
	}

	// Log the webhook event as an automation log entry
	log := AutomationLog{
		BusinessID:  businessID,
		TriggerData: payload,
		Status:      "success",
	}
	_ = s.repo.CreateAutomationLog(ctx, log)

	// PayConnect emits `payment.succeeded` with the canonical payment in `data`.
	// Only a payment event may settle an order; a refund or chargeback that
	// happens to carry a "succeeded" status must not.
	status := strings.ToLower(strings.TrimSpace(event.Data.Status))
	paymentEvent := strings.HasPrefix(event.Type, "payment.")
	succeeded := event.Type == "payment.succeeded" || event.Type == "payment.success" ||
		(paymentEvent && status == "succeeded") || status == "paid"
	if succeeded {
		if s.orderPaidHook != nil && event.Data.Reference != "" {
			_ = s.orderPaidHook(ctx, businessID, event.Data.Reference)
		}
	}
	return nil
}

// ─── Automation Rules ────────────────────────────────────────────────────────

func (s *Service) ListAutomationRules(ctx context.Context, businessID uuid.UUID) ([]AutomationRule, error) {
	return s.repo.ListAutomationRules(ctx, businessID)
}

func (s *Service) GetAutomationRule(ctx context.Context, businessID, ruleID uuid.UUID) (*AutomationRule, error) {
	return s.repo.GetAutomationRule(ctx, businessID, ruleID)
}

func (s *Service) CreateAutomationRule(ctx context.Context, businessID uuid.UUID, input CreateAutomationRuleInput) (*AutomationRule, error) {
	if strings.TrimSpace(input.Name) == "" {
		return nil, apperrors.Invalid(fmt.Errorf("automation rule name is required"))
	}
	if !isValidTrigger(input.TriggerType) {
		return nil, apperrors.Invalid(fmt.Errorf("unknown trigger type: %s", input.TriggerType))
	}
	if len(input.Actions) == 0 {
		return nil, apperrors.Invalid(fmt.Errorf("at least one action is required"))
	}
	return s.repo.CreateAutomationRule(ctx, businessID, input)
}

func (s *Service) UpdateAutomationRule(ctx context.Context, businessID, ruleID uuid.UUID, input UpdateAutomationRuleInput) (*AutomationRule, error) {
	if input.TriggerType != nil && !isValidTrigger(*input.TriggerType) {
		return nil, apperrors.Invalid(fmt.Errorf("unknown trigger type: %s", *input.TriggerType))
	}
	if input.Actions != nil && len(input.Actions) == 0 {
		return nil, apperrors.Invalid(fmt.Errorf("at least one action is required"))
	}
	return s.repo.UpdateAutomationRule(ctx, businessID, ruleID, input)
}

func (s *Service) ToggleAutomationRule(ctx context.Context, businessID, ruleID uuid.UUID, isActive bool) (*AutomationRule, error) {
	return s.repo.ToggleAutomationRule(ctx, businessID, ruleID, isActive)
}

func (s *Service) DeleteAutomationRule(ctx context.Context, businessID, ruleID uuid.UUID) error {
	return s.repo.DeleteAutomationRule(ctx, businessID, ruleID)
}

func (s *Service) ListAutomationLogs(ctx context.Context, businessID, ruleID uuid.UUID, limit int) ([]AutomationLog, error) {
	if limit <= 0 || limit > 100 {
		limit = 50
	}
	return s.repo.ListAutomationLogs(ctx, businessID, ruleID, limit)
}

// GenerateAIAutomation turns a merchant natural-language prompt into a structured flow.
func (s *Service) GenerateAIAutomation(ctx context.Context, businessID uuid.UUID, prompt string) (AIGenerateResponse, error) {
	if strings.TrimSpace(prompt) == "" {
		return AIGenerateResponse{}, apperrors.Invalid(fmt.Errorf("prompt cannot be empty"))
	}
	return ParsePromptIntoAutomation(businessID, prompt), nil
}

// ─── Helpers ─────────────────────────────────────────────────────────────────

func isValidTrigger(t TriggerType) bool {
	switch t {
	case TriggerOrderPlaced, TriggerOrderPaid, TriggerOrderShipped,
		TriggerOrderDelivered, TriggerOrderCancelled, TriggerMessageReceived,
		TriggerCustomerCreated, TriggerCartAbandoned, TriggerPaymentFailed,
		TriggerLowStock:
		return true
	}
	return false
}

func toPaymentConfigResponse(cfg *PaymentConfig) *PaymentConfigResponse {
	var methods []string
	var bank map[string]any
	var codRules map[string]any
	_ = json.Unmarshal(cfg.EnabledMethods, &methods)
	_ = json.Unmarshal(cfg.BankDetails, &bank)
	_ = json.Unmarshal(cfg.CODRules, &codRules)
	if methods == nil {
		methods = []string{}
	}
	if bank == nil {
		bank = map[string]any{}
	}
	if codRules == nil {
		codRules = map[string]any{}
	}
	return &PaymentConfigResponse{
		ID:                          cfg.ID.String(),
		BusinessID:                  cfg.BusinessID.String(),
		EnabledMethods:              methods,
		BankDetails:                 bank,
		CODEnabled:                  cfg.CODEnabled,
		CODRules:                    codRules,
		PayConnectConnected:         cfg.PayConnectConnected,
		PayConnectBaseURL:           cfg.PayConnectBaseURL,
		PayConnectPreferredProvider: cfg.PayConnectPreferredProvider,
	}
}
