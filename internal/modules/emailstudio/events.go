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
		EmailType: "payment_receipt", Available: false,
		Description:       "A notice when a payment attempt fails.",
		UnavailableReason: "Payment failure notices are not part of this release.",
	},
	{
		Key: "customer_created", Label: "Customer created", OutboxType: "customer.created",
		EmailType: "welcome", Available: false,
		Description:       "A welcome email when a customer is added.",
		UnavailableReason: "The backend does not publish a customer event yet.",
	},
	{
		Key: "low_stock", Label: "Low stock", OutboxType: "inventory.low",
		EmailType: "campaign", Available: false,
		Description:       "A stock warning for the merchant.",
		UnavailableReason: "The backend does not publish a stock event yet.",
	},
	{
		Key: "refund_processed", Label: "Refund processed", OutboxType: "order.refunded",
		EmailType: "payment_receipt", Available: false,
		Description:       "A confirmation when a refund is issued.",
		UnavailableReason: "Refunds have no event or flow yet.",
	},
	{
		Key: "cart_abandoned", Label: "Abandoned cart", OutboxType: "cart.abandoned",
		EmailType: "campaign", Available: false,
		Description:       "A reminder when a customer leaves without checking out.",
		UnavailableReason: "There is no cart in the data model yet.",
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
