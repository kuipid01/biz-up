package emailstudio

// EventDefinition is one email trigger the merchant can configure. Available
// is honest: an event with no publisher in the backend is listed as
// unavailable with the reason, never as a toggle that silently does nothing.
type EventDefinition struct {
	Key               string
	Label             string
	Description       string
	OutboxType        string
	EmailType         string
	Available         bool
	UnavailableReason string
}

var EventCatalog = []EventDefinition{
	{
		Key: "order_placed", Label: "Order placed", OutboxType: "order.created",
		EmailType: "order_confirmation", Available: true,
		Description: "Sent when a customer places an order.",
	},
	{
		Key: "payment_confirmed", Label: "Payment confirmed", OutboxType: "order.paid",
		EmailType: "payment_receipt", Available: true,
		Description: "Sent when an order is paid, as a receipt.",
	},
	{
		Key: "order_shipped", Label: "Order shipped", OutboxType: "order.shipped",
		EmailType: "order_shipped", Available: true,
		Description: "Sent when an order is marked as shipped.",
	},
	{
		Key: "order_delivered", Label: "Order delivered", OutboxType: "order.delivered",
		EmailType: "order_delivered", Available: true,
		Description: "Sent when an order is marked delivered.",
	},
	{
		Key: "order_cancelled", Label: "Order cancelled", OutboxType: "order.cancelled",
		EmailType: "order_cancelled", Available: true,
		Description: "Sent when an order is cancelled.",
	},
	{
		Key: "payment_failed", Label: "Payment failed", OutboxType: "payment.failed",
		EmailType: "payment_receipt", Available: true,
		Description: "Sent when a payment attempt for an order fails.",
	},
	{
		Key: "customer_created", Label: "Customer created", OutboxType: "customer.created",
		EmailType: "welcome", Available: true,
		Description: "A welcome email when a customer with an email address is added.",
	},
	{
		Key: "low_stock", Label: "Low stock", OutboxType: "inventory.low",
		EmailType: "campaign", Available: false,
		Description:       "A stock warning for the merchant.",
		UnavailableReason: "The catalogue does not track stock levels yet, so this email has no trigger.",
	},
	{
		Key: "refund_processed", Label: "Refund processed", OutboxType: "order.refunded",
		EmailType: "payment_receipt", Available: true,
		Description: "A confirmation when an order payment is marked as refunded.",
	},
	{
		Key: "cart_abandoned", Label: "Abandoned cart", OutboxType: "cart.abandoned",
		EmailType: "campaign", Available: true,
		Description: "A reminder when a customer leaves items in a chat cart without checking out.",
	},
}

func EventDefinitionByKey(key string) (EventDefinition, bool) {
	for _, definition := range EventCatalog {
		if definition.Key == key {
			return definition, true
		}
	}
	return EventDefinition{}, false
}

func EventDefinitionForOutbox(outboxType string) (EventDefinition, bool) {
	for _, definition := range EventCatalog {
		if definition.OutboxType == outboxType {
			return definition, true
		}
	}
	return EventDefinition{}, false
}
