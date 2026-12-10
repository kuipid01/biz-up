package assistant

import (
	"strings"
	"testing"
)

func TestPaymentMethodRecommendationsIncludeAccountsAndCODTerms(t *testing.T) {
	options := PaymentOptions{
		BankTransfer: true,
		BankAccounts: []BankDetails{{
			ID: "bank-1", BankName: "Example Bank", AccountName: "Shop Ltd",
			AccountNumber: "1234567890", IsDefault: true,
		}},
		PayConnect: true,
		COD:        true,
		CODPolicy: CODPolicy{
			MaxAmountMinor:       500000,
			RequireDeposit:       true,
			DepositPercent:       20,
			AllowedZones:         []string{"Lagos"},
			RestrictRepeatCancel: true,
		},
	}

	methodsText := PaymentMethodsText(options, "NGN")
	for _, expected := range []string{
		"Bank transfer", "Example Bank", "1234567890", "Recommended",
		"Automated checkout", "Cash on delivery", "NGN 5000.00", "20%",
		"Lagos", "previous cancelled order",
	} {
		if !strings.Contains(methodsText, expected) {
			t.Errorf("payment methods response missing %q: %s", expected, methodsText)
		}
	}
	if text := BankAccountsText(options); !strings.Contains(text, "Example Bank") {
		t.Errorf("bank accounts response missing account details: %s", text)
	}
}

func TestExplicitCODConfirmationAndDecline(t *testing.T) {
	for _, text := range []string{"YES", "Yes, I agree.", "I accept the terms", "go ahead"} {
		if !IsExplicitCODConfirmation(text) {
			t.Errorf("expected %q to confirm COD", text)
		}
	}
	for _, text := range []string{"No", "No thanks.", "I don't agree", "cancel"} {
		if !IsExplicitCODDecline(text) {
			t.Errorf("expected %q to decline COD", text)
		}
	}
	for _, text := range []string{"maybe", "yes, but change the address", "I want details"} {
		if IsExplicitCODConfirmation(text) || IsExplicitCODDecline(text) {
			t.Errorf("expected %q to require a clarifying response", text)
		}
	}
}
