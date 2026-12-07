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
	case "payconnect":
		return "Secure payment link (card or transfer)"
	case "cod":
		return "Cash on delivery"
	}
	return "Payment"
}
