package automations

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"

	apperrors "github.com/kuipid01/bizup/internal/platform/errors"
)

type payconnectEnvelope struct {
	Success bool            `json:"success"`
	Data    json.RawMessage `json:"data"`
	Error   struct {
		Message string `json:"message"`
	} `json:"error"`
}

type payconnectProviderPayload struct {
	Provider        string `json:"provider"`
	DefaultCurrency string `json:"default_currency"`
	Connected       bool   `json:"connected"`
	LiveConnected   bool   `json:"live_connected"`
	TestConnected   bool   `json:"test_connected"`
}

type payconnectAPIError struct {
	Status  int
	Message string
}

type payConnectVerifiedPayment struct {
	ID        json.RawMessage `json:"id"`
	Reference string          `json:"reference"`
	Status    string          `json:"status"`
	Amount    int64           `json:"amount"`
	Currency  string          `json:"currency"`
}

func (p *payConnectVerifiedPayment) verify(expectedReference, expectedCurrency string) error {
	status := strings.ToLower(strings.TrimSpace(p.Status))
	if status != "succeeded" && status != "success" && status != "paid" {
		return apperrors.Invalid(fmt.Errorf("PayConnect payment is not successful"))
	}
	if p.Amount <= 0 {
		return apperrors.Invalid(fmt.Errorf("PayConnect payment amount must be greater than zero"))
	}

	reference := strings.TrimSpace(p.Reference)
	if reference == "" {
		return apperrors.Invalid(fmt.Errorf("PayConnect payment reference is missing"))
	}
	if reference != strings.TrimSpace(expectedReference) {
		return apperrors.Invalid(fmt.Errorf("PayConnect payment reference mismatch"))
	}

	currency := strings.ToUpper(strings.TrimSpace(p.Currency))
	expectedCurrency = strings.ToUpper(strings.TrimSpace(expectedCurrency))
	if currency == "" || expectedCurrency == "" || currency != expectedCurrency {
		return apperrors.Invalid(fmt.Errorf("PayConnect payment currency mismatch"))
	}
	p.Currency = currency
	p.Reference = reference
	return nil
}

func (e *payconnectAPIError) Error() string {
	return fmt.Sprintf("payconnect: %s (HTTP %d)", e.Message, e.Status)
}

func payConnectRequest(ctx context.Context, baseURL, apiKey, method, path string, body, out any) error {
	return payConnectRequestWithIdempotency(ctx, baseURL, apiKey, method, path, body, out, "")
}

// payConnectRequestWithIdempotency is payConnectRequest plus an Idempotency-Key
// header, which PayConnect replays instead of charging twice when a retry has
// the same body.
func payConnectRequestWithIdempotency(ctx context.Context, baseURL, apiKey, method, path string, body, out any, idempotencyKey string) error {
	var payload io.Reader
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			return fmt.Errorf("encode payconnect request: %w", err)
		}
		payload = bytes.NewReader(encoded)
	}
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(baseURL, "/")+path, payload)
	if err != nil {
		return fmt.Errorf("build payconnect request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+apiKey)
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if key := strings.TrimSpace(idempotencyKey); key != "" {
		req.Header.Set("Idempotency-Key", key)
	}
	client := &http.Client{Timeout: 15 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("payconnect request failed: %w", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 512<<10))
	var envelope payconnectEnvelope
	_ = json.Unmarshal(raw, &envelope)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 || !envelope.Success {
		message := strings.TrimSpace(envelope.Error.Message)
		if message == "" {
			message = http.StatusText(resp.StatusCode)
		}
		return &payconnectAPIError{Status: resp.StatusCode, Message: message}
	}
	if out != nil {
		if err := json.Unmarshal(envelope.Data, out); err != nil {
			return fmt.Errorf("decode payconnect response: %w", err)
		}
	}
	return nil
}

func fetchPayConnectProviders(ctx context.Context, baseURL, apiKey string) ([]PayConnectProvider, error) {
	var rows []payconnectProviderPayload
	if err := payConnectRequest(ctx, baseURL, apiKey, http.MethodGet, "/providers", nil, &rows); err != nil {
		return nil, err
	}
	providers := make([]PayConnectProvider, 0, len(rows))
	for _, row := range rows {
		if strings.TrimSpace(row.Provider) == "" {
			continue
		}
		if !row.Connected && !row.LiveConnected && !row.TestConnected {
			continue
		}
		providers = append(providers, PayConnectProvider{
			Provider:        row.Provider,
			Name:            providerDisplayName(row.Provider),
			DefaultCurrency: row.DefaultCurrency,
			Connected:       row.Connected,
			LiveConnected:   row.LiveConnected,
			TestConnected:   row.TestConnected,
		})
	}
	return providers, nil
}

// payconnectAccountPayload is the verification state PayConnect reports for the
// merchant account behind an API key. Every field is optional so the check does
// not depend on one PayConnect API revision spelling.
type payconnectAccountPayload struct {
	Verified           *bool  `json:"verified"`
	AccountVerified    *bool  `json:"account_verified"`
	EmailVerified      *bool  `json:"email_verified"`
	VerificationStatus string `json:"verification_status"`
	KYCStatus          string `json:"kyc_status"`
	Status             string `json:"status"`
}

type payconnectVerification int

const (
	payconnectVerificationUnknown payconnectVerification = iota
	payconnectVerificationVerified
	payconnectVerificationUnverified
)

// verification collapses the flags and status strings PayConnect may send into
// one answer. An explicit negative wins so a stale "active" label cannot
// override a pending or rejected verification.
func (p payconnectAccountPayload) verification() payconnectVerification {
	state := payconnectVerificationUnknown
	for _, flag := range []*bool{p.Verified, p.AccountVerified, p.EmailVerified} {
		if flag == nil {
			continue
		}
		if *flag {
			if state == payconnectVerificationUnknown {
				state = payconnectVerificationVerified
			}
			continue
		}
		state = payconnectVerificationUnverified
	}
	for _, raw := range []string{p.VerificationStatus, p.KYCStatus, p.Status} {
		switch strings.ToLower(strings.TrimSpace(raw)) {
		case "", "unknown":
		case "verified", "approved", "active", "complete", "completed", "live":
			if state != payconnectVerificationUnverified {
				state = payconnectVerificationVerified
			}
		case "unverified", "not_verified", "pending", "in_review", "submitted", "incomplete",
			"rejected", "declined", "failed", "restricted", "suspended", "blocked", "inactive":
			state = payconnectVerificationUnverified
		}
	}
	return state
}

// verifyPayConnectAccount proves the key works and that PayConnect has verified
// the account behind it. An unverified merchant would only fail at checkout, so
// Biztika refuses to store the link instead of accepting it and charging later.
func verifyPayConnectAccount(ctx context.Context, baseURL, apiKey string) error {
	if _, err := fetchPayConnectProviders(ctx, baseURL, apiKey); err != nil {
		return payConnectKeyError(err)
	}

	var account payconnectAccountPayload
	if err := payConnectRequest(ctx, baseURL, apiKey, http.MethodGet, "/account", nil, &account); err != nil {
		var apiErr *payconnectAPIError
		if errors.As(err, &apiErr) && (apiErr.Status == http.StatusNotFound || apiErr.Status == http.StatusMethodNotAllowed) {
			return apperrors.Invalid(fmt.Errorf("PayConnect did not report an account status for this key, so Biztika cannot confirm the account is verified. Finish verification in PayConnect, then reconnect."))
		}
		return payConnectKeyError(err)
	}

	switch account.verification() {
	case payconnectVerificationVerified:
		return nil
	case payconnectVerificationUnverified:
		return apperrors.Invalid(fmt.Errorf("this PayConnect account is not verified yet, so it cannot be linked. Complete verification in PayConnect, then reconnect."))
	default:
		return apperrors.Invalid(fmt.Errorf("PayConnect could not confirm that this account is verified. Complete verification in PayConnect, then reconnect."))
	}
}

// payConnectKeyError turns PayConnect's own rejections into actionable messages
// and treats every other failure as an outage, never as a successful link.
func payConnectKeyError(err error) error {
	var apiErr *payconnectAPIError
	if errors.As(err, &apiErr) {
		switch apiErr.Status {
		case http.StatusUnauthorized:
			return apperrors.Invalid(fmt.Errorf("PayConnect rejected the API key. Copy a current key from PayConnect and try again."))
		case http.StatusForbidden, http.StatusPaymentRequired, http.StatusConflict, http.StatusUnprocessableEntity:
			return apperrors.Invalid(fmt.Errorf("this PayConnect account is not verified yet, so it cannot be linked. Complete verification in PayConnect, then reconnect."))
		}
	}
	return apperrors.Unavailable(fmt.Errorf("verify PayConnect account: %w", err))
}

func providerDisplayName(provider string) string {
	switch provider {
	case "paystack":
		return "Paystack"
	case "flutterwave":
		return "Flutterwave"
	case "monnify":
		return "Monnify"
	case "stripe":
		return "Stripe"
	case "paypal":
		return "PayPal"
	}
	provider = strings.TrimSpace(provider)
	if provider == "" {
		return ""
	}
	return strings.ToUpper(provider[:1]) + provider[1:]
}

// ListPayConnectProviders fetches the processors connected to the merchant's
// PayConnect account. The API key remains server-side.
func (s *Service) ListPayConnectProviders(ctx context.Context, businessID uuid.UUID) (*PayConnectProvidersResponse, error) {
	apiKey, baseURL, err := s.repo.GetPayConnectAPIKey(ctx, businessID)
	if err != nil {
		return nil, apperrors.Unavailable(fmt.Errorf("connect PayConnect to see your payment processors"))
	}
	providers, err := fetchPayConnectProviders(ctx, baseURL, apiKey)
	if err != nil {
		return nil, apperrors.Unavailable(fmt.Errorf("load PayConnect processors: %w", err))
	}
	connection, err := s.repo.GetPayConnectConnection(ctx, businessID)
	if err != nil {
		return nil, err
	}
	preferred := ""
	if connection != nil {
		preferred = connection.PreferredProvider
	}
	return &PayConnectProvidersResponse{
		Providers:         providers,
		PreferredProvider: preferred,
		HasLiveProvider:   hasLiveProvider(providers),
	}, nil
}

// SetPayConnectPreferredProvider validates the processor against the connected
// PayConnect account, writes it through to PayConnect's routing config, and
// stores it locally so Biztika can display and reuse it.
func (s *Service) SetPayConnectPreferredProvider(ctx context.Context, businessID uuid.UUID, provider string) (*PayConnectProvidersResponse, error) {
	provider = strings.ToLower(strings.TrimSpace(provider))
	if provider == "" {
		return nil, apperrors.Invalid(fmt.Errorf("select a payment processor"))
	}
	apiKey, baseURL, err := s.repo.GetPayConnectAPIKey(ctx, businessID)
	if err != nil {
		return nil, apperrors.Unavailable(fmt.Errorf("connect PayConnect to configure a payment processor"))
	}
	providers, err := fetchPayConnectProviders(ctx, baseURL, apiKey)
	if err != nil {
		return nil, apperrors.Unavailable(fmt.Errorf("load PayConnect processors: %w", err))
	}
	connected := false
	for _, candidate := range providers {
		if strings.EqualFold(candidate.Provider, provider) && candidate.LiveConnected {
			connected = true
			break
		}
	}
	if !connected {
		return nil, apperrors.Invalid(fmt.Errorf("%s has no live connection in your PayConnect account", provider))
	}
	if err := payConnectRequest(ctx, baseURL, apiKey, http.MethodPatch, "/routing/default",
		map[string]string{"default_provider": provider}, nil); err != nil {
		return nil, apperrors.Unavailable(fmt.Errorf("update PayConnect routing: %w", err))
	}
	if err := s.repo.SetPayConnectPreferredProvider(ctx, businessID, provider); err != nil {
		return nil, err
	}
	return &PayConnectProvidersResponse{
		Providers:         providers,
		PreferredProvider: provider,
		HasLiveProvider:   hasLiveProvider(providers),
	}, nil
}

func hasLiveProvider(providers []PayConnectProvider) bool {
	for _, provider := range providers {
		if provider.LiveConnected {
			return true
		}
	}
	return false
}
