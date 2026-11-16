package wallets

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha512"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// PaystackBaseURL is overridable for tests and local mocks.
var PaystackBaseURL = "https://api.paystack.co"

// Gateway is the payment provider contract. The wallet never trusts a client's
// word that a payment succeeded: funding settles only after Verify or a
// signature-checked webhook.
type Gateway interface {
	Configured() bool
	Initialize(ctx context.Context, req InitializeRequest) (*InitializeResult, error)
	Verify(ctx context.Context, reference string) (*Payment, error)
	VerifySignature(body []byte, signature string) bool
}

// ErrPaymentNotFound reports that the provider has no record of a reference,
// which means the intent can never be paid and may be closed immediately.
var ErrPaymentNotFound = errors.New("payment not found")

type InitializeRequest struct {
	Email       string
	AmountMinor int64
	Currency    string
	Reference   string
	CallbackURL string
	Metadata    map[string]any
}

type InitializeResult struct {
	AuthorizationURL string `json:"authorization_url"`
	AccessCode       string `json:"access_code"`
	Reference        string `json:"reference"`
}

type Payment struct {
	Status            string `json:"status"`
	Reference         string `json:"reference"`
	Amount            int64  `json:"amount"`
	Currency          string `json:"currency"`
	ID                int64  `json:"id"`
	Channel           string `json:"channel"`
	ProviderReference string `json:"-"`
}

type PaystackGateway struct {
	secret string
	base   string
	client *http.Client
}

func NewPaystackGateway(secret string) *PaystackGateway {
	return &PaystackGateway{
		secret: strings.TrimSpace(secret),
		base:   strings.TrimRight(PaystackBaseURL, "/"),
		client: &http.Client{Timeout: 20 * time.Second},
	}
}

func (g *PaystackGateway) Configured() bool { return g != nil && g.secret != "" }

type paystackEnvelope struct {
	Status  bool            `json:"status"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data"`
}

func (g *PaystackGateway) do(ctx context.Context, method, path string, body any, out any) error {
	if !g.Configured() {
		return fmt.Errorf("payments are not configured")
	}
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return fmt.Errorf("encode paystack request: %w", err)
		}
		reader = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, g.base+path, reader)
	if err != nil {
		return fmt.Errorf("build paystack request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+g.secret)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")

	resp, err := g.client.Do(req)
	if err != nil {
		return fmt.Errorf("paystack request failed: %w", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 256<<10))

	var envelope paystackEnvelope
	_ = json.Unmarshal(raw, &envelope)
	if resp.StatusCode == http.StatusUnauthorized {
		return fmt.Errorf("paystack rejected the secret key (HTTP 401)")
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 || !envelope.Status {
		message := strings.TrimSpace(envelope.Message)
		if message == "" {
			message = http.StatusText(resp.StatusCode)
		}
		// A reference Paystack has never seen can never be paid, so callers can
		// close the intent instead of retrying it forever.
		if resp.StatusCode == http.StatusNotFound || strings.Contains(strings.ToLower(message), "not found") {
			return fmt.Errorf("paystack: %s (HTTP %d): %w", message, resp.StatusCode, ErrPaymentNotFound)
		}
		return fmt.Errorf("paystack: %s (HTTP %d)", message, resp.StatusCode)
	}
	if out != nil {
		if err := json.Unmarshal(envelope.Data, out); err != nil {
			return fmt.Errorf("decode paystack response: %w", err)
		}
	}
	return nil
}

func (g *PaystackGateway) Initialize(ctx context.Context, req InitializeRequest) (*InitializeResult, error) {
	body := map[string]any{
		"email":     req.Email,
		"amount":    req.AmountMinor,
		"currency":  req.Currency,
		"reference": req.Reference,
	}
	if req.CallbackURL != "" {
		body["callback_url"] = req.CallbackURL
	}
	if len(req.Metadata) > 0 {
		body["metadata"] = req.Metadata
	}
	var out InitializeResult
	if err := g.do(ctx, http.MethodPost, "/transaction/initialize", body, &out); err != nil {
		return nil, err
	}
	if out.AuthorizationURL == "" {
		return nil, fmt.Errorf("paystack did not return an authorization URL")
	}
	return &out, nil
}

func (g *PaystackGateway) Verify(ctx context.Context, reference string) (*Payment, error) {
	var out Payment
	if err := g.do(ctx, http.MethodGet, "/transaction/verify/"+reference, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// VerifySignature checks Paystack's x-paystack-signature header (HMAC-SHA512
// of the raw request body using the secret key).
func (g *PaystackGateway) VerifySignature(body []byte, signature string) bool {
	if !g.Configured() || strings.TrimSpace(signature) == "" {
		return false
	}
	mac := hmac.New(sha512.New, []byte(g.secret))
	mac.Write(body)
	expected := hex.EncodeToString(mac.Sum(nil))
	return hmac.Equal([]byte(expected), []byte(strings.ToLower(strings.TrimSpace(signature))))
}
