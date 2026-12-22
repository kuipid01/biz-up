package automations

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/google/uuid"

	"github.com/kuipid01/bizup/internal/database/models"
	apperrors "github.com/kuipid01/bizup/internal/platform/errors"
)

// OrderPaidHook is invoked when a successful payment webhook is processed.
type OrderPaidHook func(ctx context.Context, businessID uuid.UUID, reference string, amountMinor int64, currency string) error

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
	settings, err := s.repo.GetPaymentSettings(ctx, businessID)
	if err != nil {
		return nil, err
	}
	return s.paymentConfigResponse(ctx, businessID, settings)
}

func (s *Service) UpsertPaymentConfig(ctx context.Context, businessID uuid.UUID, input UpsertPaymentConfigInput) (*PaymentConfigResponse, error) {
	if input.EnabledMethods == nil {
		input.EnabledMethods = []string{}
	}
	if input.CODRules == nil {
		input.CODRules = map[string]any{}
	}
	settings, err := s.repo.UpsertPaymentSettings(ctx, businessID, input)
	if err != nil {
		return nil, err
	}
	if bank, ok := legacyBankAccount(input.BankDetails); ok {
		accounts, err := s.repo.ListBankAccounts(ctx, businessID)
		if err != nil {
			return nil, err
		}
		if len(accounts) > 0 {
			defaultAccount := accounts[0]
			for _, account := range accounts {
				if account.IsDefault {
					defaultAccount = account
					break
				}
			}
			_, err = s.UpdateBankAccount(ctx, businessID, defaultAccount.ID, UpdateBankAccountInput{
				BankName:      &bank.BankName,
				BankCode:      &bank.BankCode,
				AccountNumber: &bank.AccountNumber,
				AccountName:   &bank.AccountName,
			})
		} else {
			_, err = s.CreateBankAccount(ctx, businessID, bank)
		}
		if err != nil {
			return nil, err
		}
	}
	return s.paymentConfigResponse(ctx, businessID, settings)
}

func (s *Service) paymentConfigResponse(ctx context.Context, businessID uuid.UUID, settings *PaymentSettings) (*PaymentConfigResponse, error) {
	accounts, err := s.repo.ListBankAccounts(ctx, businessID)
	if err != nil {
		return nil, err
	}
	connection, err := s.repo.GetPayConnectConnection(ctx, businessID)
	if err != nil {
		return nil, err
	}
	paystack, err := s.repo.GetPaystackConnection(ctx, businessID)
	if err != nil {
		return nil, err
	}
	return toPaymentConfigResponse(businessID, settings, accounts, connection, paystack), nil
}

func (s *Service) ListBankAccounts(ctx context.Context, businessID uuid.UUID) ([]BankAccountResponse, error) {
	accounts, err := s.repo.ListBankAccounts(ctx, businessID)
	if err != nil {
		return nil, err
	}
	return bankAccountResponses(accounts), nil
}

func (s *Service) CreateBankAccount(ctx context.Context, businessID uuid.UUID, input CreateBankAccountInput) (*BankAccountResponse, error) {
	input.BankName = strings.TrimSpace(input.BankName)
	input.BankCode = strings.TrimSpace(input.BankCode)
	input.AccountNumber = strings.TrimSpace(input.AccountNumber)
	input.AccountName = strings.TrimSpace(input.AccountName)
	if err := validateBankAccount(input.BankName, input.BankCode, input.AccountNumber, input.AccountName); err != nil {
		return nil, err
	}
	account, err := s.repo.CreateBankAccount(ctx, businessID, input)
	if err != nil {
		return nil, err
	}
	response := toBankAccountResponse(*account)
	return &response, nil
}

func (s *Service) UpdateBankAccount(ctx context.Context, businessID, accountID uuid.UUID, input UpdateBankAccountInput) (*BankAccountResponse, error) {
	if input.BankName != nil {
		value := strings.TrimSpace(*input.BankName)
		input.BankName = &value
	}
	if input.BankCode != nil {
		value := strings.TrimSpace(*input.BankCode)
		input.BankCode = &value
	}
	if input.AccountNumber != nil {
		value := strings.TrimSpace(*input.AccountNumber)
		input.AccountNumber = &value
	}
	if input.AccountName != nil {
		value := strings.TrimSpace(*input.AccountName)
		input.AccountName = &value
	}
	if input.BankName != nil && (*input.BankName == "" || len(*input.BankName) > 120) {
		return nil, apperrors.Invalid(fmt.Errorf("bank name must be between 1 and 120 characters"))
	}
	if input.BankCode != nil && len(*input.BankCode) > 40 {
		return nil, apperrors.Invalid(fmt.Errorf("bank code must be at most 40 characters"))
	}
	if input.AccountName != nil && (*input.AccountName == "" || len(*input.AccountName) > 180) {
		return nil, apperrors.Invalid(fmt.Errorf("account name must be between 1 and 180 characters"))
	}
	if input.AccountNumber != nil {
		if err := validateAccountNumber(*input.AccountNumber); err != nil {
			return nil, err
		}
	}
	account, err := s.repo.UpdateBankAccount(ctx, businessID, accountID, input)
	if err != nil {
		return nil, err
	}
	response := toBankAccountResponse(*account)
	return &response, nil
}

func (s *Service) DeleteBankAccount(ctx context.Context, businessID, accountID uuid.UUID) error {
	return s.repo.DeleteBankAccount(ctx, businessID, accountID)
}

func validateBankAccount(bankName, bankCode, accountNumber, accountName string) error {
	if bankName == "" || len(bankName) > 120 {
		return apperrors.Invalid(fmt.Errorf("bank name must be between 1 and 120 characters"))
	}
	if len(bankCode) > 40 {
		return apperrors.Invalid(fmt.Errorf("bank code must be at most 40 characters"))
	}
	if accountName == "" || len(accountName) > 180 {
		return apperrors.Invalid(fmt.Errorf("account name must be between 1 and 180 characters"))
	}
	return validateAccountNumber(accountNumber)
}

func validateAccountNumber(accountNumber string) error {
	if len(accountNumber) < 6 || len(accountNumber) > 20 {
		return apperrors.Invalid(fmt.Errorf("account number must be between 6 and 20 digits"))
	}
	for _, char := range accountNumber {
		if char < '0' || char > '9' {
			return apperrors.Invalid(fmt.Errorf("account number must contain only digits"))
		}
	}
	return nil
}

func legacyBankAccount(details map[string]any) (CreateBankAccountInput, bool) {
	pick := func(keys ...string) string {
		for _, key := range keys {
			if value, ok := details[key].(string); ok && strings.TrimSpace(value) != "" {
				return strings.TrimSpace(value)
			}
		}
		return ""
	}
	input := CreateBankAccountInput{
		BankName:      pick("bank_name", "bankName", "bank"),
		BankCode:      pick("bank_code", "bankCode"),
		AccountNumber: pick("account_number", "accountNumber"),
		AccountName:   pick("account_name", "accountName"),
	}
	if input.BankName == "" || input.AccountNumber == "" || input.AccountName == "" {
		return CreateBankAccountInput{}, false
	}
	return input, true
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

	_, err := s.repo.ConnectPayConnect(ctx, businessID, key, baseURL, last4)
	if err != nil {
		return nil, err
	}
	return s.GetPaymentConfig(ctx, businessID)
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

	status := strings.ToLower(strings.TrimSpace(event.Data.Status))
	paymentEvent := strings.HasPrefix(event.Type, "payment.")
	succeeded := event.Type == "payment.succeeded" || event.Type == "payment.success" ||
		(paymentEvent && status == "succeeded") || status == "paid"
	if !succeeded {
		return nil
	}

	reference := strings.TrimSpace(event.Data.Reference)
	if reference == "" {
		return apperrors.Invalid(fmt.Errorf("payconnect payment reference is required"))
	}

	apiKey, baseURL, err := s.repo.GetPayConnectAPIKey(ctx, businessID)
	if err != nil {
		return apperrors.Forbidden(fmt.Errorf("PayConnect is not connected for this store"))
	}

	var payment payConnectVerifiedPayment
	if err := payConnectRequest(ctx, baseURL, apiKey, http.MethodGet, "/payments/"+url.PathEscape(reference), nil, &payment); err != nil {
		var apiErr *payconnectAPIError
		if errors.As(err, &apiErr) {
			if apiErr.Status == http.StatusUnauthorized || apiErr.Status == http.StatusForbidden {
				return apperrors.Forbidden(fmt.Errorf("PayConnect rejected the verification request"))
			}
			if apiErr.Status == http.StatusNotFound {
				return apperrors.Invalid(fmt.Errorf("PayConnect payment was not found"))
			}
			return apperrors.Unavailable(fmt.Errorf("verify PayConnect payment: %w", err))
		}
		return apperrors.Unavailable(fmt.Errorf("verify PayConnect payment: %w", err))
	}

	if err := payment.verify(reference, event.Data.Currency); err != nil {
		return err
	}
	if s.orderPaidHook != nil {
		if err := s.orderPaidHook(ctx, businessID, payment.Reference, payment.Amount, payment.Currency); err != nil {
			_ = s.repo.CreateAutomationLog(ctx, AutomationLog{
				BusinessID:  businessID,
				TriggerData: models.JSONB(payload),
				Status:      "failed",
				ErrorMsg:    err.Error(),
			})
			return err
		}
	}

	log := AutomationLog{
		BusinessID:  businessID,
		TriggerData: models.JSONB(payload),
		Status:      "success",
	}
	_ = s.repo.CreateAutomationLog(ctx, log)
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

func toPaymentConfigResponse(businessID uuid.UUID, settings *PaymentSettings, accounts []BankAccount, connection *PayConnectConnection, paystack *PaystackConnection) *PaymentConfigResponse {
	methods := []string{}
	codRules := map[string]any{}
	responseID := ""
	codEnabled := false
	if settings != nil {
		responseID = settings.ID.String()
		if len(settings.EnabledMethods) > 0 {
			_ = json.Unmarshal(settings.EnabledMethods, &methods)
		}
		if len(settings.CODRules) > 0 {
			_ = json.Unmarshal(settings.CODRules, &codRules)
		}
		codEnabled = settings.CODEnabled
	}
	if methods == nil {
		methods = []string{}
	}
	codEnabled = codEnabled || containsString(methods, "cod")
	if codRules == nil {
		codRules = map[string]any{}
	}

	bankDetails := map[string]any{"accounts": bankAccountResponses(accounts)}
	for _, account := range accounts {
		if account.IsDefault {
			bankDetails["bank_name"] = account.BankName
			bankDetails["bank_code"] = account.BankCode
			bankDetails["account_number"] = account.AccountNumber
			bankDetails["account_name"] = account.AccountName
			break
		}
	}
	if _, ok := bankDetails["account_number"]; !ok && len(accounts) > 0 {
		account := accounts[0]
		bankDetails["bank_name"] = account.BankName
		bankDetails["bank_code"] = account.BankCode
		bankDetails["account_number"] = account.AccountNumber
		bankDetails["account_name"] = account.AccountName
	}

	response := &PaymentConfigResponse{
		ID:             responseID,
		BusinessID:     businessID.String(),
		EnabledMethods: methods,
		BankDetails:    bankDetails,
		BankAccounts:   bankAccountResponses(accounts),
		CODEnabled:     codEnabled,
		CODRules:       codRules,
	}
	if connection != nil {
		response.PayConnectConnected = connection.Connected
		response.PayConnectBaseURL = connection.BaseURL
		response.PayConnectPreferredProvider = connection.PreferredProvider
	}
	if paystack != nil && paystack.Connected && strings.TrimSpace(paystack.SecretKey) != "" {
		response.PaystackConnected = true
		response.PaystackKeyLast4 = paystack.KeyLast4
		response.PaystackCurrency = paystack.Currency
	}
	return response
}

func containsString(values []string, target string) bool {
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}

func bankAccountResponses(accounts []BankAccount) []BankAccountResponse {
	responses := make([]BankAccountResponse, 0, len(accounts))
	for _, account := range accounts {
		responses = append(responses, toBankAccountResponse(account))
	}
	return responses
}

func toBankAccountResponse(account BankAccount) BankAccountResponse {
	return BankAccountResponse{
		ID:            account.ID.String(),
		BusinessID:    account.BusinessID.String(),
		BankName:      account.BankName,
		BankCode:      account.BankCode,
		AccountNumber: account.AccountNumber,
		AccountName:   account.AccountName,
		IsDefault:     account.IsDefault,
	}
}
