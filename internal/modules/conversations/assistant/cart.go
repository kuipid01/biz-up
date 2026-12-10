package assistant

import (
	"fmt"
	"strings"
)

// CartSummaryText renders the server-validated cart. The model never writes
// prices or totals itself; this text is appended after every cart edit.
func CartSummaryText(draft DraftOrder, currency string) string {
	if strings.TrimSpace(draft.Currency) != "" {
		currency = draft.Currency
	}
	if draft.IsEmpty() {
		return "Your cart is empty right now. Tell me what you'd like to add and I'll set it up."
	}

	var b strings.Builder
	b.WriteString("Here's your cart:\n")
	for i, item := range draft.Items {
		name := strings.TrimSpace(item.Title)
		if strings.TrimSpace(item.VariantName) != "" {
			name += " (" + item.VariantName + ")"
		}
		fmt.Fprintf(&b, "%d. %s x%d - %s\n", i+1, name, item.Quantity,
			formatMinorCurrency(int64(item.Quantity)*item.UnitPriceMinor, currency))
	}
	b.WriteString("\n")
	if draft.ShippingFeeMinor > 0 {
		fmt.Fprintf(&b, "Shipping: %s\n", formatMinorCurrency(draft.ShippingFeeMinor, currency))
	}
	if draft.DiscountMinor > 0 {
		fmt.Fprintf(&b, "Discount: -%s\n", formatMinorCurrency(draft.DiscountMinor, currency))
	}
	fmt.Fprintf(&b, "Total: %s\n", formatMinorCurrency(draft.TotalMinor, currency))
	b.WriteString("\nTell me when you're ready to pay and I'll set up checkout.")
	return b.String()
}

// CheckoutChoiceText asks the customer to pick one of the store's enabled
// payment methods. It is only used when more than one method is available.
func CheckoutChoiceText(draft DraftOrder, options PaymentOptions) string {
	currency := draft.Currency
	if currency == "" {
		currency = "NGN"
	}

	var b strings.Builder
	fmt.Fprintf(&b, "Your total is %s. How would you like to pay?\n\n", formatMinorCurrency(draft.TotalMinor, currency))
	for _, method := range options.AvailableMethods() {
		b.WriteString("- " + MethodLabel(method) + "\n")
	}
	b.WriteString("\nReply with your choice and I'll send the payment details.")
	return b.String()
}

// PaymentMethodsText renders the store's configured payment methods and terms.
func PaymentMethodsText(options PaymentOptions, currency string) string {
	if !options.HasAny() {
		return "This store has not configured any payment methods in this chat yet."
	}

	var b strings.Builder
	b.WriteString("Available payment methods:\n")
	if options.BankTransfer {
		b.WriteString("- Bank transfer\n")
		b.WriteString(BankAccountsText(options))
	}
	if options.Card {
		b.WriteString("- Automated checkout (secure payment link)\n")
	}
	if options.COD {
		b.WriteString("- Cash on delivery\n")
		if options.CODPolicy.MaxAmountMinor > 0 {
			fmt.Fprintf(&b, "  Maximum order value: %s\n", formatMinorCurrency(options.CODPolicy.MaxAmountMinor, currency))
		}
		if options.CODPolicy.RequireDeposit {
			if options.CODPolicy.DepositPercent > 0 {
				fmt.Fprintf(&b, "  An upfront deposit of %d%% is required before dispatch.\n", options.CODPolicy.DepositPercent)
			} else {
				b.WriteString("  An upfront deposit is required before dispatch.\n")
			}
		}
		if len(options.CODPolicy.AllowedZones) > 0 {
			b.WriteString("  Available only in: " + strings.Join(options.CODPolicy.AllowedZones, ", ") + "\n")
		}
		if options.CODPolicy.RestrictRepeatCancel {
			b.WriteString("  COD may be unavailable to customers with a previous cancelled order.\n")
		}
	}
	return strings.TrimSpace(b.String())
}

func IsExplicitCODConfirmation(text string) bool {
	cleaned := strings.ToLower(strings.TrimSpace(text))
	cleaned = strings.NewReplacer(".", "", ",", "", "!", "", "?", "", "'", "").Replace(cleaned)
	cleaned = strings.Join(strings.Fields(cleaned), " ")
	switch cleaned {
	case "yes", "yes please", "yes i agree", "i agree", "i accept", "i accept the terms",
		"i agree to the terms", "okay", "ok", "okay i agree", "sure", "proceed",
		"go ahead", "confirm", "confirm order", "place the order", "let's proceed", "lets proceed":
		return true
	default:
		return false
	}
}

func IsExplicitCODDecline(text string) bool {
	cleaned := strings.ToLower(strings.TrimSpace(text))
	cleaned = strings.NewReplacer(".", "", ",", "", "!", "", "?", "", "'", "").Replace(cleaned)
	cleaned = strings.Join(strings.Fields(cleaned), " ")
	switch cleaned {
	case "no", "no thanks", "no thank you", "i do not agree", "i dont agree",
		"i do not accept", "i dont accept", "cancel", "cancel it", "stop":
		return true
	default:
		return false
	}
}

func BankAccountsText(options PaymentOptions) string {
	if !options.BankTransfer || len(options.BankAccounts) == 0 {
		return "This store does not currently have bank transfer accounts available."
	}
	var b strings.Builder
	b.WriteString("Available bank transfer accounts:\n")
	for i, bank := range options.BankAccounts {
		fmt.Fprintf(&b, "%d. %s | Account name: %s | Account number: %s",
			i+1, bank.BankName, bank.AccountName, bank.AccountNumber)
		if bank.IsDefault {
			b.WriteString(" | Recommended")
		}
		b.WriteString("\n")
	}
	b.WriteString("\nTell me which account you would like to use.")
	return strings.TrimSpace(b.String())
}

// FormatMoney renders a minor-unit amount with the store currency so cart and
// checkout messages always use the same format.
func FormatMoney(minor int64, currency string) string {
	if strings.TrimSpace(currency) == "" {
		currency = "NGN"
	}
	return formatMinorCurrency(minor, currency)
}

// MethodLabel is the customer-facing name of a checkout method.
func MethodLabel(method string) string {
	switch method {
	case "bank_transfer":
		return "Bank transfer"
	case "card", "payconnect", "paystack":
		return "Automated checkout (secure payment link)"
	case "cod":
		return "Cash on delivery"
	}
	return "Payment"
}

func PaymentMethodDescription(method string, options PaymentOptions) string {
	switch method {
	case "bank_transfer":
		return fmt.Sprintf("Manual transfer to one of the store's %d saved bank accounts.", len(options.BankAccounts))
	case "card", "payconnect", "paystack":
		return "Secure checkout link from the store's connected payment account."
	case "cod":
		return "Cash on delivery, subject to the store's COD rules and eligibility checks."
	default:
		return ""
	}
}
