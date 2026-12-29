package automations

import (
	"context"
	"testing"

	"github.com/google/uuid"

	"github.com/kuipid01/bizup/internal/modules/conversations/assistant"
)

func TestCreateStorePaymentLinkRequiresCustomerEmail(t *testing.T) {
	svc := NewService(nil)
	cases := []string{"", "   ", "not-an-email"}
	for _, email := range cases {
		_, err := svc.CreateStorePaymentLink(context.Background(), uuid.New(), assistant.PaymentLinkRequest{
			Reference:     "ORD-1",
			CustomerEmail: email,
			AmountMinor:   1000,
			Currency:      "NGN",
			Description:   "Order ORD-1",
		})
		if err == nil {
			t.Fatalf("expected checkout with email %q to be blocked", email)
		}
	}
}
