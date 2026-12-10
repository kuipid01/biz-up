package automations

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestPaystackStoreInitializeSendsOrderReference(t *testing.T) {
	var gotAuth, gotEmail, gotReference string
	var gotAmount int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/transaction/initialize" || r.Method != http.MethodPost {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		}
		gotAuth = r.Header.Get("Authorization")
		var body struct {
			Email     string `json:"email"`
			Amount    int64  `json:"amount"`
			Reference string `json:"reference"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode request body: %v", err)
		}
		gotEmail, gotAmount, gotReference = body.Email, body.Amount, body.Reference
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":true,"message":"ok","data":{"authorization_url":"https://checkout.paystack.com/e2e","access_code":"ac","reference":"ORD-1"}}`))
	}))
	defer server.Close()

	previous := PaystackStoreBaseURL
	PaystackStoreBaseURL = server.URL
	defer func() { PaystackStoreBaseURL = previous }()

	result, err := newPaystackStoreClient("sk_test_abc123").initialize(context.Background(), map[string]any{
		"email":     "buyer@example.com",
		"amount":    int64(150000),
		"reference": "ORD-1",
	})
	if err != nil {
		t.Fatalf("initialize: %v", err)
	}
	if result.AuthorizationURL != "https://checkout.paystack.com/e2e" {
		t.Fatalf("unexpected checkout URL: %q", result.AuthorizationURL)
	}
	if gotAuth != "Bearer sk_test_abc123" {
		t.Fatalf("unexpected authorization header: %q", gotAuth)
	}
	if gotEmail != "buyer@example.com" || gotAmount != 150000 || gotReference != "ORD-1" {
		t.Fatalf("unexpected request: email=%q amount=%d reference=%q", gotEmail, gotAmount, gotReference)
	}
}

func TestPaystackWebhookSignature(t *testing.T) {
	secret := "sk_test_abc123"
	body := []byte(`{"event":"charge.success","data":{"reference":"ORD-1","status":"success"}}`)
	signature := paystackWebhookSignature(body, secret)

	if !paystackSignatureValid(body, signature, secret) {
		t.Fatal("expected a correctly signed body to pass")
	}
	if !paystackSignatureValid(body, strings.ToUpper(signature), secret) {
		t.Fatal("expected the signature comparison to ignore case")
	}
	if paystackSignatureValid(body, "deadbeef", secret) {
		t.Fatal("expected a wrong signature to fail")
	}
	if paystackSignatureValid(body, signature, "sk_test_other") {
		t.Fatal("expected another merchant's key to fail")
	}
	if paystackSignatureValid(body, "", secret) {
		t.Fatal("expected a missing signature to fail")
	}
}
