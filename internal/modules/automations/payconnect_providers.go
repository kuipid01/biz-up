package automations

import (
	"bytes"
	"context"
	"encoding/json"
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

func (e *payconnectAPIError) Error() string {
	return fmt.Sprintf("payconnect: %s (HTTP %d)", e.Message, e.Status)
}

func payConnectRequest(ctx context.Context, baseURL, apiKey, method, path string, body, out any) error {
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
	preferred := ""
	if cfg, cfgErr := s.repo.GetPaymentConfig(ctx, businessID); cfgErr == nil && cfg != nil {
		preferred = cfg.PayConnectPreferredProvider
	}
	return &PayConnectProvidersResponse{
		Providers:         providers,
		PreferredProvider: preferred,
		HasLiveProvider:   hasLiveProvider(providers),
	}, nil
}

// SetPayConnectPreferredProvider validates the processor against the connected
// PayConnect account, writes it through to PayConnect's routing config, and
// stores it locally so BizUp can display and reuse it.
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
