package twilio

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha1"
	"encoding/base64"
	"io"
	"net/http"
	"sort"
	"strings"
	"testing"
)

type roundTripperFunc func(*http.Request) (*http.Response, error)

func (fn roundTripperFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return fn(req)
}

func TestNormalizeWhatsAppNumber(t *testing.T) {
	tests := []struct {
		input    string
		expected string
	}{
		{"+14155238886", "whatsapp:+14155238886"},
		{"whatsapp:+14155238886", "whatsapp:+14155238886"},
		{" 2348012345678 ", "whatsapp:+2348012345678"},
		{"+234-801-234-5678", "whatsapp:+2348012345678"},
	}

	for _, tt := range tests {
		got := NormalizeWhatsAppNumber(tt.input)
		if got != tt.expected {
			t.Errorf("NormalizeWhatsAppNumber(%q) = %q; want %q", tt.input, got, tt.expected)
		}
	}
}

func TestValidateSignature(t *testing.T) {
	fullURL := "https://api.biztika.app/api/v1/integrations/whatsapp/webhook"
	authToken := "test_secret_auth_token_123"
	params := map[string]string{
		"Body":    "Hello World",
		"From":    "whatsapp:+2348012345678",
		"To":      "whatsapp:+14155238886",
		"Message": "SM123456789",
	}

	keys := make([]string, 0, len(params))
	for k := range params {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	var sb strings.Builder
	sb.WriteString(fullURL)
	for _, k := range keys {
		sb.WriteString(k)
		sb.WriteString(params[k])
	}
	mac := hmac.New(sha1.New, []byte(authToken))
	mac.Write([]byte(sb.String()))
	validSig := base64.StdEncoding.EncodeToString(mac.Sum(nil))

	if !ValidateSignature(fullURL, params, validSig, authToken) {
		t.Errorf("expected valid signature to be accepted")
	}

	if ValidateSignature(fullURL, params, "invalid_signature", authToken) {
		t.Errorf("expected invalid signature to be rejected")
	}

	if ValidateSignature(fullURL, params, validSig, "wrong_token") {
		t.Errorf("expected wrong token to be rejected")
	}
}

func TestSendWhatsAppMessage(t *testing.T) {
	mockTransport := roundTripperFunc(func(r *http.Request) (*http.Response, error) {
		if r.Method != http.MethodPost {
			t.Errorf("expected POST method, got %s", r.Method)
		}
		user, pass, ok := r.BasicAuth()
		if !ok || user != "AC123" || pass != "secret_token" {
			t.Errorf("expected basic auth AC123:secret_token, got %s:%s", user, pass)
		}

		bodyBytes, _ := io.ReadAll(r.Body)
		bodyStr := string(bodyBytes)
		if !strings.Contains(bodyStr, "From=whatsapp%3A%2B14155238886") {
			t.Errorf("expected From parameter, got %s", bodyStr)
		}
		if !strings.Contains(bodyStr, "To=whatsapp%3A%2B2348012345678") {
			t.Errorf("expected To parameter, got %s", bodyStr)
		}
		if !strings.Contains(bodyStr, "Body=Hello+from+Biztika") {
			t.Errorf("expected Body parameter, got %s", bodyStr)
		}

		respBody := `{
			"sid": "SM999888777",
			"status": "queued",
			"to": "whatsapp:+2348012345678",
			"from": "whatsapp:+14155238886",
			"body": "Hello from Biztika"
		}`

		return &http.Response{
			StatusCode: http.StatusCreated,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(bytes.NewBufferString(respBody)),
		}, nil
	})

	httpClient := &http.Client{Transport: mockTransport}
	client := NewClientWithBaseURL("https://api.twilio.com", httpClient)

	res, err := client.SendWhatsAppMessage(context.Background(), SendMessageInput{
		AccountSID: "AC123",
		AuthToken:  "secret_token",
		From:       "+14155238886",
		To:         "+2348012345678",
		Body:       "Hello from Biztika",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if res.SID != "SM999888777" || res.Status != "queued" {
		t.Errorf("unexpected response: %+v", res)
	}
}

func TestVerifyCredentials(t *testing.T) {
	mockTransport := roundTripperFunc(func(r *http.Request) (*http.Response, error) {
		if r.Method != http.MethodGet {
			t.Errorf("expected GET method, got %s", r.Method)
		}
		user, pass, ok := r.BasicAuth()
		if !ok || user != "AC12345678901234567890123456789012" || pass != "secret_token" {
			return &http.Response{
				StatusCode: http.StatusUnauthorized,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(bytes.NewBufferString(`{"code":20003,"message":"Authenticate"}`)),
			}, nil
		}

		respBody := `{
			"sid": "AC12345678901234567890123456789012",
			"friendly_name": "Test Account",
			"status": "active",
			"type": "Full"
		}`
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(bytes.NewBufferString(respBody)),
		}, nil
	})

	httpClient := &http.Client{Transport: mockTransport}
	client := NewClientWithBaseURL("https://api.twilio.com", httpClient)

	// Valid credentials
	details, err := client.VerifyCredentials(context.Background(), "AC12345678901234567890123456789012", "secret_token")
	if err != nil {
		t.Fatalf("expected valid verification, got error: %v", err)
	}
	if details.FriendlyName != "Test Account" || details.Status != "active" {
		t.Errorf("unexpected account details: %+v", details)
	}

	// Invalid credentials
	_, err = client.VerifyCredentials(context.Background(), "AC12345678901234567890123456789012", "wrong_token")
	if err == nil {
		t.Fatal("expected error for wrong credentials, got nil")
	}

	// Missing prefix
	_, err = client.VerifyCredentials(context.Background(), "INVALID_SID", "token")
	if err == nil {
		t.Fatal("expected error for non-AC prefix, got nil")
	}
}
