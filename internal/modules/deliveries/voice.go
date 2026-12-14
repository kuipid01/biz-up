package deliveries

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"
)

// ErrVoiceNotConfigured means the store has no automated calling provider. The
// screen then offers the normal phone link instead.
var ErrVoiceNotConfigured = errors.New("automated calls are not set up for this store")

// RiderCaller places an automated voice call to a rider. It is an interface so
// the provider can be swapped and tests stay offline.
type RiderCaller interface {
	// CallRider starts one call and returns the provider call id.
	CallRider(ctx context.Context, phone, code string) (string, error)
	// Available reports whether calling is wired and configured.
	Available() bool
}

// WalletCharger debits the store wallet for one automated call. The wallet is
// credited by the store owner, so a call never runs on a negative balance.
type WalletCharger interface {
	ChargeVoiceCall(ctx context.Context, businessID uuid.UUID, amountMinor int64, reference, description string) error
}

// digitsOnly keeps the numeric part of a phone number for the provider.
var digitsOnly = regexp.MustCompile(`\D`)

// TermiiCaller calls riders through Termii's voice channel.
//
// Termii's voice API only speaks a numeric code (4 to 8 digits), not free text.
// The ping therefore sends a short code the rider can read back, and the store
// still needs the phone link for a real conversation. The adapter is kept behind
// this interface so a provider with speech support can replace it later.
type TermiiCaller struct {
	apiKey  string
	baseURL string
	client  *http.Client
}

// NewTermiiCaller builds the adapter. An empty key leaves it disabled.
func NewTermiiCaller(apiKey, baseURL string) *TermiiCaller {
	if strings.TrimSpace(baseURL) == "" {
		baseURL = "https://api.ng.termii.com"
	}
	return &TermiiCaller{
		apiKey:  strings.TrimSpace(apiKey),
		baseURL: strings.TrimRight(baseURL, "/"),
		client:  &http.Client{Timeout: 20 * time.Second},
	}
}

// Available reports whether the Termii key is set.
func (c *TermiiCaller) Available() bool { return c != nil && c.apiKey != "" }

// CallRider places one voice call that speaks a numeric code.
func (c *TermiiCaller) CallRider(ctx context.Context, phone, code string) (string, error) {
	if !c.Available() {
		return "", ErrVoiceNotConfigured
	}
	number := digitsOnly.ReplaceAllString(phone, "")
	if number == "" {
		return "", fmt.Errorf("the rider has no phone number")
	}
	if len(code) < 4 || len(code) > 8 {
		return "", fmt.Errorf("termii voice calls need a code of 4 to 8 digits")
	}
	body, err := json.Marshal(map[string]any{
		"api_key":      c.apiKey,
		"phone_number": number,
		"code":         code,
	})
	if err != nil {
		return "", fmt.Errorf("encode termii request: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/api/sms/otp/call", bytes.NewReader(body))
	if err != nil {
		return "", fmt.Errorf("build termii request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.client.Do(req)
	if err != nil {
		return "", fmt.Errorf("termii call failed: %w", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("termii call rejected (%d): %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	var parsed struct {
		PinID    string `json:"pinId"`
		PinIDAlt string `json:"pin_id"`
		Message  string `json:"message"`
	}
	_ = json.Unmarshal(raw, &parsed)
	callID := parsed.PinID
	if callID == "" {
		callID = parsed.PinIDAlt
	}
	if callID == "" {
		callID = strings.TrimSpace(string(raw))[:min(len(strings.TrimSpace(string(raw))), 120)]
	}
	return callID, nil
}

// StubCaller answers calls without a provider. It is the default, so no call
// leaves the machine until a real key is set.
type StubCaller struct{}

// Available reports false, so the service explains how to enable calls.
func (StubCaller) Available() bool { return false }

// CallRider always reports that calling is not configured.
func (StubCaller) CallRider(context.Context, string, string) (string, error) {
	return "", ErrVoiceNotConfigured
}
