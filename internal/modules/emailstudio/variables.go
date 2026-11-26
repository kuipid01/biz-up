package emailstudio

import (
	"strings"
)

// Variable is one value a merchant may place in an email. The registry is the
// single source of truth: the editor renders its picker from it, the compiler
// accepts only these paths, and preview data is generated from the same list.
type Variable struct {
	Path       string   `json:"path"`
	Label      string   `json:"label"`
	Group      string   `json:"group"`
	Sample     string   `json:"sample"`
	EmailTypes []string `json:"email_types,omitempty"`
}

var storeVariables = []Variable{
	{Path: "store.name", Label: "Store name", Group: "Store", Sample: "Aisha's Atelier"},
	{Path: "store.logo_url", Label: "Store logo", Group: "Store", Sample: "https://example.com/logo.png"},
	{Path: "store.website", Label: "Store website", Group: "Store", Sample: "https://aishasatelier.com"},
	{Path: "store.support_email", Label: "Support email", Group: "Store", Sample: "hello@aishasatelier.com"},
	{Path: "store.address", Label: "Business address", Group: "Store", Sample: "22 Adeola Odeku Street, Victoria Island, Lagos"},
}

var customerVariables = []Variable{
	{Path: "customer.first_name", Label: "First name", Group: "Customer", Sample: "Chidinma"},
	{Path: "customer.last_name", Label: "Last name", Group: "Customer", Sample: "Okafor"},
	{Path: "customer.email", Label: "Email address", Group: "Customer", Sample: "chidinma@example.com"},
	{Path: "customer.phone", Label: "Phone number", Group: "Customer", Sample: "+234 801 234 5678"},
}

var orderVariables = []Variable{
	{Path: "order.number", Label: "Order number", Group: "Order", Sample: "BU-1042"},
	{Path: "order.total", Label: "Order total", Group: "Order", Sample: "₦48,500.00"},
	{Path: "order.currency", Label: "Currency", Group: "Order", Sample: "NGN"},
	{Path: "order.payment_status", Label: "Payment status", Group: "Order", Sample: "paid"},
	{Path: "order.status", Label: "Order status", Group: "Order", Sample: "processing"},
	{Path: "order.created_at", Label: "Order date", Group: "Order", Sample: "26 November 2026"},
	{Path: "order.discount_total", Label: "Discount", Group: "Order", Sample: "₦2,000.00"},
}

var shippingVariables = []Variable{
	{Path: "shipping.carrier", Label: "Carrier", Group: "Shipping", Sample: "GIG Logistics"},
	{Path: "shipping.tracking_number", Label: "Tracking number", Group: "Shipping", Sample: "GIG-889120"},
	{Path: "shipping.tracking_url", Label: "Tracking link", Group: "Shipping", Sample: "https://track.example.com/GIG-889120"},
}

var linkVariables = []Variable{
	{Path: "links.store_url", Label: "Store link", Group: "Links", Sample: "https://aishasatelier.com"},
	{Path: "links.order_url", Label: "Order link", Group: "Links", Sample: "https://aishasatelier.com/orders/BU-1042"},
	{Path: "links.unsubscribe_url", Label: "Unsubscribe link", Group: "Links", Sample: "https://aishasatelier.com/unsubscribe"},
}

var EmailTypes = []string{
	"order_confirmation", "payment_receipt", "order_shipped",
	"order_delivered", "order_cancelled", "welcome", "campaign",
}

// VariablesFor returns the variables valid for an email type. Order and
// shipping values are not offered on a welcome email because there is no order
// in that context; offering them would produce emails with empty placeholders.
func VariablesFor(emailType string) []Variable {
	out := make([]Variable, 0, len(storeVariables)+len(customerVariables)+len(linkVariables))
	out = append(out, storeVariables...)
	out = append(out, customerVariables...)
	if isOrderType(emailType) {
		out = append(out, orderVariables...)
		if emailType == "order_shipped" || emailType == "order_delivered" {
			out = append(out, shippingVariables...)
		}
	}
	out = append(out, linkVariables...)
	return out
}

var allVariablePaths = func() map[string]bool {
	paths := map[string]bool{}
	for _, group := range [][]Variable{storeVariables, customerVariables, orderVariables, shippingVariables, linkVariables} {
		for _, variable := range group {
			paths[variable.Path] = true
		}
	}
	return paths
}()

func VariablePathExists(path string) bool { return allVariablePaths[path] }

// EmptyData returns every registered path with an empty value, so a template
// referencing an optional variable can never render "<no value>".
func EmptyData() map[string]any {
	data := map[string]any{}
	for path := range allVariablePaths {
		setPath(data, path, "")
	}
	return data
}

// SampleData is the deterministic fixture used by previews and the editor.
func SampleData(emailType string) map[string]any {
	data := EmptyData()
	now := "26 November 2026"
	values := map[string]string{
		"store.name": "Aisha's Atelier", "store.logo_url": "",
		"store.website":       "https://aishasatelier.com",
		"store.support_email": "hello@aishasatelier.com",
		"store.address":       "22 Adeola Odeku Street, Victoria Island, Lagos",
		"customer.first_name": "Chidinma", "customer.last_name": "Okafor",
		"customer.email": "chidinma@example.com", "customer.phone": "+234 801 234 5678",
		"order.number": "BU-1042", "order.total": "₦48,500.00", "order.currency": "NGN",
		"order.payment_status": "paid", "order.status": "processing",
		"order.created_at": now, "order.discount_total": "₦2,000.00",
		"shipping.carrier": "GIG Logistics", "shipping.tracking_number": "GIG-889120",
		"shipping.tracking_url": "https://track.example.com/GIG-889120",
		"links.store_url":       "https://aishasatelier.com",
		"links.order_url":       "https://aishasatelier.com/orders/BU-1042",
		"links.unsubscribe_url": "https://aishasatelier.com/unsubscribe",
	}
	for path, value := range values {
		setPath(data, path, value)
	}
	if isOrderType(emailType) {
		data["order"].(map[string]any)["items"] = []map[string]any{
			{"name": "Silk Aso-Oke Set", "variant": "Indigo / Medium", "quantity": 1, "image_url": "", "line_total": "₦38,500.00"},
			{"name": "Beaded Clutch", "variant": "Gold", "quantity": 2, "image_url": "", "line_total": "₦10,000.00"},
		}
	}
	return data
}

func setPath(data map[string]any, path string, value any) {
	parts := strings.Split(path, ".")
	current := data
	for index, part := range parts {
		if index == len(parts)-1 {
			current[part] = value
			return
		}
		next, ok := current[part].(map[string]any)
		if !ok {
			next = map[string]any{}
			current[part] = next
		}
		current = next
	}
}
