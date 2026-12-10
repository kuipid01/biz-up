package automations

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha512"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// PaystackStoreBaseURL is the Paystack API root used for merchant store
// checkout. PAYSTACK_BASE_URL overrides it so a local mock can stand in.
var PaystackStoreBaseURL = "https://api.paystack.co"

// paystackStoreClient calls Paystack with one merchant's secret key. Every
// store has its own account, so the key is passed per client and never shared.
type paystackStoreClient struct {
	secret string
	base   string
	client *http.Client
}

func newPaystackStoreClient(secret string) *paystackStoreClient {
	return &paystackStoreClient{
		secret: strings.TrimSpace(secret),
		base:   strings.TrimRight(PaystackStoreBaseURL, "/"),
		client: &http.Client{Timeout: 20 * time.Second},
	}
}

type paystackBalance struct {
	Currency string `json:"currency"`
	Balance  int64  `json:"balance"`
}

type paystackInitializeResult struct {
	AuthorizationURL string `json:"authorization_url"`
	AccessCode       string `json:"access_code"`
	Reference        string `json:"reference"`
}

func (c *paystackStoreClient) do(ctx context.Context, method, path string, body, out any) error {
	if c == nil || c.secret == "" {
		return fmt.Errorf("paystack is not configured")
	}
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return fmt.Errorf("encode paystack request: %w", err)
		}
		reader = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, reader)
	if err != nil {
		return fmt.Errorf("build paystack request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+c.secret)
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	resp, err := c.client.Do(req)
	if err != nil {
		return fmt.Errorf("paystack request failed: %w", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 512<<10))

	var envelope paystackEnvelope
	_ = json.Unmarshal(raw, &envelope)
	if resp.StatusCode == http.StatusUnauthorized {
		return &paystackAPIError{Status: resp.StatusCode, Message: "the secret key was rejected"}
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 || !envelope.Status {
		message := strings.TrimSpace(envelope.Message)
		if message == "" {
			message = http.StatusText(resp.StatusCode)
		}
		return &paystackAPIError{Status: resp.StatusCode, Message: message}
	}
	if out != nil {
		if err := json.Unmarshal(envelope.Data, out); err != nil {
			return fmt.Errorf("decode paystack response: %w", err)
		}
	}
	return nil
}

// balances proves the key works and reports the account currencies.
func (c *paystackStoreClient) balances(ctx context.Context) ([]paystackBalance, error) {
	var rows []paystackBalance
	if err := c.do(ctx, http.MethodGet, "/balance", nil, &rows); err != nil {
		return nil, err
	}
	return rows, nil
}

// initialize creates a hosted checkout page for one order. The order number is
// the reference, so the webhook and the verify call both find the same order.
func (c *paystackStoreClient) initialize(ctx context.Context, body map[string]any) (*paystackInitializeResult, error) {
	var out paystackInitializeResult
	if err := c.do(ctx, http.MethodPost, "/transaction/initialize", body, &out); err != nil {
		return nil, err
	}
	if strings.TrimSpace(out.AuthorizationURL) == "" {
		return nil, fmt.Errorf("paystack did not return an authorization URL")
	}
	return &out, nil
}

// paystackWebhookSignature is the HMAC-SHA512 Paystack sends in the
// x-paystack-signature header, keyed by the merchant's secret key.
func paystackWebhookSignature(body []byte, secret string) string {
	mac := hmac.New(sha512.New, []byte(secret))
	mac.Write(body)
	return hex.EncodeToString(mac.Sum(nil))
}

func paystackSignatureValid(body []byte, signature, secret string) bool {
	if strings.TrimSpace(secret) == "" || strings.TrimSpace(signature) == "" {
		return false
	}
	expected := paystackWebhookSignature(body, secret)
	return hmac.Equal([]byte(expected), []byte(strings.ToLower(strings.TrimSpace(signature))))
}
