package automations

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"

	"github.com/google/uuid"

	"github.com/kuipid01/bizup/internal/database/models"
	"github.com/kuipid01/bizup/internal/modules/conversations/assistant"
	apperrors "github.com/kuipid01/bizup/internal/platform/errors"
)

// ConnectPaystack proves the merchant's secret key works, records the account
// currency and starts routing store checkout through Paystack. Linking a
// payment account moves money, so the caller must have a verified email.
func (s *Service) ConnectPaystack(ctx context.Context, userID, businessID uuid.UUID, input ConnectPaystackInput) (*PaymentConfigResponse, error) {
	if err := s.requireVerifiedUser(ctx, userID); err != nil {
		return nil, err
	}
	secret := strings.TrimSpace(input.SecretKey)
	if secret == "" {
		return nil, apperrors.Invalid(fmt.Errorf("paystack secret key is required"))
	}
	if !strings.HasPrefix(secret, "sk_") {
		return nil, apperrors.Invalid(fmt.Errorf("a Paystack secret key starts with sk_"))
	}

	balances, err := newPaystackStoreClient(secret).balances(ctx)
	if err != nil {
		var apiErr *paystackAPIError
		if errors.As(err, &apiErr) {
			return nil, apperrors.Invalid(fmt.Errorf("paystack: %s", apiErr.Message))
		}
		return nil, apperrors.Unavailable(fmt.Errorf("could not reach Paystack: %w", err))
	}

	last4 := ""
	if len(secret) >= 4 {
		last4 = secret[len(secret)-4:]
	}
	if _, err := s.repo.ConnectPaystack(ctx, businessID, secret, strings.TrimSpace(input.PublicKey), last4, paystackConnectionCurrency(balances)); err != nil {
		return nil, err
	}
	return s.GetPaymentConfig(ctx, businessID)
}

func (s *Service) DisconnectPaystack(ctx context.Context, businessID uuid.UUID) error {
	return s.repo.DisconnectPaystack(ctx, businessID)
}

func (s *Service) TestPaystackConnection(ctx context.Context, businessID uuid.UUID) error {
	secret, err := s.repo.GetPaystackSecretKey(ctx, businessID)
	if err != nil {
		return err
	}
	_, err = newPaystackStoreClient(secret).balances(ctx)
	return err
}

// paystackConnectionCurrency picks the currency the merchant's Paystack account
// settles in, so the dashboard can show it.
func paystackConnectionCurrency(balances []paystackBalance) string {
	for _, balance := range balances {
		if strings.EqualFold(strings.TrimSpace(balance.Currency), "NGN") {
			return "NGN"
		}
	}
	for _, balance := range balances {
		if currency := strings.ToUpper(strings.TrimSpace(balance.Currency)); currency != "" {
			return currency
		}
	}
	return ""
}

// createPaystackPaymentLink asks Paystack for a hosted checkout page for one
// store order. The order number is the reference, so the webhook can find the
// order again.
func (s *Service) createPaystackPaymentLink(ctx context.Context, businessID uuid.UUID, req assistant.PaymentLinkRequest) (string, error) {
	if req.AmountMinor <= 0 {
		return "", apperrors.Invalid(fmt.Errorf("payment link amount must be greater than zero"))
	}
	reference := strings.TrimSpace(req.Reference)
	if reference == "" {
		return "", apperrors.Invalid(fmt.Errorf("payment link reference is required"))
	}
	email := strings.TrimSpace(req.CustomerEmail)
	if email == "" {
		return "", apperrors.Invalid(fmt.Errorf("Paystack needs the customer's email address for the payment receipt"))
	}

	secret, err := s.repo.GetPaystackSecretKey(ctx, businessID)
	if err != nil {
		return "", apperrors.Unavailable(fmt.Errorf("connect Paystack to take card payments"))
	}

	metadata := map[string]any{
		"order_number": reference,
		"business_id":  businessID.String(),
		"provider":     "paystack",
	}
	for key, value := range map[string]string{
		"customer_name":  req.CustomerName,
		"customer_phone": req.CustomerPhone,
		"description":    req.Description,
	} {
		if trimmed := strings.TrimSpace(value); trimmed != "" {
			metadata[key] = trimmed
		}
	}

	body := map[string]any{
		"email":     email,
		"amount":    req.AmountMinor,
		"currency":  strings.ToUpper(strings.TrimSpace(req.Currency)),
		"reference": reference,
		"metadata":  metadata,
	}
	result, err := newPaystackStoreClient(secret).initialize(ctx, body)
	if err != nil {
		return "", apperrors.Unavailable(fmt.Errorf("create paystack payment: %w", err))
	}
	return result.AuthorizationURL, nil
}

// ProcessPaystackWebhook handles a charge event from a merchant's Paystack
// account. The event is trusted only after its HMAC-SHA512 signature matches
// that merchant's secret key, then the order is settled by reference.
func (s *Service) ProcessPaystackWebhook(ctx context.Context, businessID uuid.UUID, payload []byte, signature string) error {
	secret, err := s.repo.GetPaystackSecretKey(ctx, businessID)
	if err != nil {
		return apperrors.Forbidden(fmt.Errorf("Paystack is not connected for this store"))
	}
	if !paystackSignatureValid(payload, signature, secret) {
		return apperrors.Forbidden(fmt.Errorf("invalid Paystack webhook signature"))
	}

	var event struct {
		Event string `json:"event"`
		Data  struct {
			ID        int64  `json:"id"`
			Reference string `json:"reference"`
			Status    string `json:"status"`
			Amount    int64  `json:"amount"`
			Currency  string `json:"currency"`
		} `json:"data"`
	}
	if err := json.Unmarshal(payload, &event); err != nil {
		return apperrors.Invalid(fmt.Errorf("invalid paystack webhook payload"))
	}

	log := AutomationLog{
		BusinessID:  businessID,
		TriggerData: models.JSONB(payload),
		Status:      "success",
	}
	log.Result = models.JSONB(fmt.Sprintf(`{"event":%q,"reference":%q}`, event.Event, event.Data.Reference))
	if err := s.repo.CreateAutomationLog(ctx, log); err != nil {
		slog.Warn("could not log paystack webhook", "business_id", businessID.String(), "error", err)
	}

	reference := strings.TrimSpace(event.Data.Reference)
	if event.Event != "charge.success" || !strings.EqualFold(strings.TrimSpace(event.Data.Status), "success") || reference == "" {
		return nil
	}
	if event.Data.Amount <= 0 {
		return apperrors.Invalid(fmt.Errorf("Paystack payment amount must be greater than zero"))
	}
	if strings.TrimSpace(event.Data.Currency) == "" {
		return apperrors.Invalid(fmt.Errorf("Paystack payment currency is required"))
	}
	if s.orderPaidHook != nil {
		if err := s.orderPaidHook(ctx, businessID, reference, event.Data.Amount, event.Data.Currency); err != nil {
			_ = s.repo.CreateAutomationLog(ctx, AutomationLog{
				BusinessID:  businessID,
				TriggerData: models.JSONB(payload),
				Status:      "failed",
				ErrorMsg:    err.Error(),
			})
			return err
		}
	}
	return nil
}
