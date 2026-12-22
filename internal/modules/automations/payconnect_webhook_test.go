package automations

import "testing"

func TestPayConnectVerifiedPaymentRejectsInvalidSettlement(t *testing.T) {
	tests := []struct {
		name      string
		payment   payConnectVerifiedPayment
		reference string
		currency  string
	}{
		{"failed payment", payConnectVerifiedPayment{Reference: "ORD-1", Status: "failed", Amount: 100000, Currency: "NGN"}, "ORD-1", "NGN"},
		{"zero amount", payConnectVerifiedPayment{Reference: "ORD-1", Status: "succeeded", Amount: 0, Currency: "NGN"}, "ORD-1", "NGN"},
		{"wrong reference", payConnectVerifiedPayment{Reference: "ORD-2", Status: "succeeded", Amount: 100000, Currency: "NGN"}, "ORD-1", "NGN"},
		{"wrong currency", payConnectVerifiedPayment{Reference: "ORD-1", Status: "succeeded", Amount: 100000, Currency: "USD"}, "ORD-1", "NGN"},
		{"missing currency", payConnectVerifiedPayment{Reference: "ORD-1", Status: "succeeded", Amount: 100000}, "ORD-1", "NGN"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if err := tt.payment.verify(tt.reference, tt.currency); err == nil {
				t.Fatal("invalid PayConnect payment was accepted")
			}
		})
	}
}

func TestPayConnectVerifiedPaymentAcceptsCanonicalSuccess(t *testing.T) {
	payment := payConnectVerifiedPayment{
		Reference: "ORD-1",
		Status:    "succeeded",
		Amount:    100000,
		Currency:  "ngn",
	}
	if err := payment.verify("ORD-1", "NGN"); err != nil {
		t.Fatalf("valid PayConnect payment was rejected: %v", err)
	}
	if payment.Currency != "NGN" {
		t.Fatalf("normalized currency = %q, want NGN", payment.Currency)
	}
}
