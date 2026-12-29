package workflows

// ConfigField describes one editable setting for a node type. The builder
// renders its configuration panel from these fields, so the engine and the UI
// cannot drift apart.
type ConfigField struct {
	Key         string         `json:"key"`
	Label       string         `json:"label,omitempty"`
	Type        string         `json:"type"`
	Placeholder string         `json:"placeholder,omitempty"`
	Help        string         `json:"help,omitempty"`
	Required    bool           `json:"required,omitempty"`
	Default     any            `json:"default,omitempty"`
	Options     []ConfigOption `json:"options,omitempty"`
}

type ConfigOption struct {
	Value string `json:"value"`
	Label string `json:"label"`
}

// NodeSpec describes a supported node type, its configuration contract and
// execution behaviour. The registry is the single source of truth for what the
// engine can run; the frontend catalogue endpoint is generated from it.
type NodeSpec struct {
	Type             string        `json:"type"`
	Label            string        `json:"label"`
	Category         string        `json:"category"`
	Description      string        `json:"description"`
	RequiredConfig   []string      `json:"required_config,omitempty"`
	RequiresRider    bool          `json:"requires_rider,omitempty"`
	RequiresProvider bool          `json:"requires_provider,omitempty"`
	RequiresChannel  string        `json:"requires_channel,omitempty"`
	Branches         []string      `json:"branches,omitempty"`
	Testable         bool          `json:"testable"`
	ConfigSchema     []ConfigField `json:"config_schema,omitempty"`
	// RecommendedAfter lets the builder suggest sensible next steps without
	// keeping a second node list in the frontend.
	RecommendedAfter []string `json:"recommended_after,omitempty"`
}

const templateHelp = "Variables: {customer_name}, {order_number}, {order_total}, {zone}"

var channelOptions = []ConfigOption{
	{Value: "whatsapp", Label: "WhatsApp"},
	{Value: "email", Label: "Email"},
	{Value: "sms", Label: "SMS"},
	{Value: "inapp", Label: "In-app"},
}

var orderStatusOptions = []ConfigOption{
	{Value: "pending", Label: "Pending"},
	{Value: "paid", Label: "Paid"},
	{Value: "shipped", Label: "Shipped"},
	{Value: "delivered", Label: "Delivered"},
	{Value: "cancelled", Label: "Cancelled"},
}

var catalogue = []NodeSpec{
	{Type: "trigger_order_placed", Label: "Order placed", Category: "trigger", Description: "Runs when a customer places a new order.", Testable: true},
	{Type: "trigger_order_paid", Label: "Order paid", Category: "trigger", Description: "Runs when an order payment is confirmed.", Testable: true},
	{Type: "trigger_order_cancelled", Label: "Order cancelled", Category: "trigger", Description: "Runs when an order is cancelled.", Testable: true},
	{Type: "trigger_order_shipped", Label: "Order shipped", Category: "trigger", Description: "Runs when an order is marked shipped.", Testable: true},
	{Type: "trigger_order_delivered", Label: "Order delivered", Category: "trigger", Description: "Runs when an order is delivered.", Testable: true},
	{Type: "trigger_customer_created", Label: "Customer created", Category: "trigger", Description: "Runs when a new customer is added.", Testable: true},
	{Type: "trigger_low_stock", Label: "Low stock", Category: "trigger", Description: "Runs when inventory drops below a threshold.", Testable: true},
	{Type: "trigger_message_received", Label: "WhatsApp message received", Category: "trigger", Description: "Runs when a customer sends a WhatsApp message. Combine with a message condition to answer a specific reply.", Testable: true},
	{Type: "trigger_cart_abandoned", Label: "Cart abandoned", Category: "trigger", Description: "Runs after a cart remains inactive for the configured abandonment period.", Testable: true},
	{Type: "trigger_payment_failed", Label: "Payment failed", Category: "trigger", Description: "Runs when a payment provider reports a failed or declined payment.", Testable: true},

	{
		Type: "condition_payment_status", Label: "Payment status", Category: "condition",
		Description:    "Branch on the order payment state.",
		RequiredConfig: []string{"field", "value"}, Branches: []string{"yes", "no"}, Testable: true,
		ConfigSchema: []ConfigField{
			{Key: "field", Type: "hidden", Default: "payment_status"},
			{Key: "value", Label: "Expected status", Type: "select", Required: true, Default: "paid", Options: []ConfigOption{
				{Value: "paid", Label: "Paid"},
				{Value: "pending", Label: "Pending"},
				{Value: "failed", Label: "Failed"},
			}},
		},
	},
	{
		Type: "condition_order_amount", Label: "Order amount", Category: "condition",
		Description:    "Branch on the order total.",
		RequiredConfig: []string{"field", "operator", "value"}, Branches: []string{"yes", "no"}, Testable: true,
		RecommendedAfter: []string{"trigger_order_placed"},
		ConfigSchema: []ConfigField{
			{Key: "field", Type: "hidden", Default: "total_minor"},
			{Key: "operator", Label: "Comparison", Type: "select", Required: true, Default: "greater_than", Options: []ConfigOption{
				{Value: "greater_than", Label: "Greater than"},
				{Value: "greater_than_or_equal", Label: "At least"},
				{Value: "less_than", Label: "Less than"},
				{Value: "equals", Label: "Equals"},
			}},
			{Key: "value", Label: "Amount (₦)", Type: "number", Required: true, Placeholder: "50000"},
		},
	},
	{
		Type: "condition_discount_present", Label: "Discount present", Category: "condition",
		Description:    "Branch when the order has a discount.",
		RequiredConfig: []string{"field", "operator", "value"}, Branches: []string{"yes", "no"}, Testable: true,
		ConfigSchema: []ConfigField{
			{Key: "field", Type: "hidden", Default: "discount"},
			{Key: "operator", Type: "hidden", Default: "greater_than"},
			{Key: "value", Type: "hidden", Default: 0},
		},
	},
	{
		Type: "condition_delivery_zone", Label: "Delivery zone", Category: "condition",
		Description:    "Branch on the customer's delivery zone.",
		RequiredConfig: []string{"field", "value"}, Branches: []string{"yes", "no"}, Testable: true,
		ConfigSchema: []ConfigField{
			{Key: "field", Type: "hidden", Default: "zone"},
			{Key: "value", Label: "Zone name", Type: "text", Required: true, Placeholder: "Lekki"},
		},
	},
	{
		Type: "condition_order_status", Label: "Order status", Category: "condition",
		Description:    "Branch on the order status.",
		RequiredConfig: []string{"field", "value"}, Branches: []string{"yes", "no"}, Testable: true,
		ConfigSchema: []ConfigField{
			{Key: "field", Type: "hidden", Default: "order_status"},
			{Key: "value", Label: "Expected status", Type: "select", Required: true, Default: "paid", Options: orderStatusOptions},
		},
	},
	{
		Type: "condition_message_contains", Label: "Message contains", Category: "condition",
		Description:    "Branch when the customer's WhatsApp message includes a word or phrase.",
		RequiredConfig: []string{"value"}, Branches: []string{"yes", "no"}, Testable: true,
		RecommendedAfter: []string{"trigger_message_received"},
		ConfigSchema: []ConfigField{
			{Key: "field", Type: "hidden", Default: "message_text"},
			{Key: "operator", Type: "hidden", Default: "contains"},
			{Key: "value", Label: "Word or phrase", Type: "text", Required: true, Placeholder: "delivery", Help: "Case-insensitive. Use short replies such as 1 or 2 to branch on a menu choice."},
		},
	},
	{
		Type: "condition_customer_tag", Label: "Customer tag", Category: "condition",
		Description:    "Branch on a customer tag.",
		RequiredConfig: []string{"field", "value"}, Branches: []string{"yes", "no"}, Testable: true,
		ConfigSchema: []ConfigField{
			{Key: "field", Type: "hidden", Default: "customer_tag"},
			{Key: "value", Label: "Tag", Type: "text", Required: true, Placeholder: "VIP"},
		},
	},

	{
		Type: "action_notify_merchant", Label: "Notify merchant", Category: "action",
		Description: "Notify the business owner.", RequiresChannel: "whatsapp", Testable: true,
		RecommendedAfter: []string{"trigger_order_placed"},
		ConfigSchema: []ConfigField{
			{Key: "channel", Label: "Channel", Type: "select", Default: "whatsapp", Options: channelOptions},
			{Key: "template", Label: "Message", Type: "textarea", Default: "Order {order_number} needs your attention.", Help: templateHelp},
		},
	},
	{
		Type: "action_notify_customer", Label: "Notify customer", Category: "action",
		Description: "Notify the customer.", RequiresChannel: "whatsapp", Testable: true,
		RecommendedAfter: []string{"trigger_order_placed"},
		ConfigSchema: []ConfigField{
			{Key: "channel", Label: "Channel", Type: "select", Default: "whatsapp", Options: channelOptions},
			{Key: "template", Label: "Message", Type: "textarea", Default: "Hi {customer_name}, an update on order {order_number}.", Help: templateHelp},
		},
	},
	{
		Type: "action_notify_rider", Label: "Notify rider", Category: "action",
		Description: "Notify the assigned rider.", RequiresChannel: "whatsapp", Testable: true,
		RecommendedAfter: []string{"delivery_assign_rider"},
		ConfigSchema: []ConfigField{
			{Key: "channel", Label: "Channel", Type: "select", Default: "whatsapp", Options: channelOptions},
			{Key: "template", Label: "Message", Type: "textarea", Default: "You have been assigned order {order_number} in {zone}.", Help: templateHelp},
		},
	},
	{
		Type: "action_notify_staff", Label: "Notify staff", Category: "action",
		Description: "Notify selected staff.", RequiredConfig: []string{"recipient"}, Testable: true,
		ConfigSchema: []ConfigField{
			{Key: "recipient", Label: "Recipient", Type: "text", Required: true, Placeholder: "+234…"},
			{Key: "channel", Label: "Channel", Type: "select", Default: "whatsapp", Options: channelOptions},
			{Key: "template", Label: "Message", Type: "textarea", Help: templateHelp},
		},
	},
	{
		Type: "action_send_whatsapp", Label: "Send WhatsApp", Category: "action",
		Description: "Send a WhatsApp message.", RequiredConfig: []string{"template"}, RequiresChannel: "whatsapp", Testable: true,
		ConfigSchema: []ConfigField{
			{Key: "channel", Type: "hidden", Default: "whatsapp"},
			{Key: "template", Label: "Message template", Type: "textarea", Required: true, Default: "Hi {customer_name}, an update on order {order_number}.", Help: templateHelp},
		},
	},
	{
		Type: "action_send_email", Label: "Send email", Category: "action",
		Description: "Send an email message.", RequiredConfig: []string{"template"}, RequiresChannel: "email", Testable: true,
		ConfigSchema: []ConfigField{
			{Key: "channel", Type: "hidden", Default: "email"},
			{Key: "recipient", Label: "Recipient email", Type: "text", Placeholder: "Leave blank to use the customer's email"},
			{Key: "template", Label: "Message", Type: "textarea", Required: true, Default: "Hello {customer_name}, an update on order {order_number}.", Help: templateHelp},
		},
	},
	{
		Type: "action_update_order", Label: "Update order", Category: "action",
		Description: "Update the order status.", RequiredConfig: []string{"status"}, Testable: true,
		ConfigSchema: []ConfigField{
			{Key: "status", Label: "New status", Type: "select", Required: true, Default: "paid", Options: orderStatusOptions},
		},
	},
	{
		Type: "action_add_tag", Label: "Add customer tag", Category: "action",
		Description: "Add a tag to the customer.", RequiredConfig: []string{"tag"}, Testable: true,
		ConfigSchema: []ConfigField{
			{Key: "tag", Label: "Tag", Type: "text", Required: true, Placeholder: "VIP"},
		},
	},
	{
		Type: "action_remove_tag", Label: "Remove customer tag", Category: "action",
		Description: "Remove a tag from the customer.", RequiredConfig: []string{"tag"}, Testable: true,
		ConfigSchema: []ConfigField{
			{Key: "tag", Label: "Tag", Type: "text", Required: true, Placeholder: "VIP"},
		},
	},
	{
		Type: "action_apply_discount", Label: "Apply discount", Category: "action",
		Description: "Apply a percentage discount.", RequiredConfig: []string{"percent"}, Testable: true,
		ConfigSchema: []ConfigField{
			{Key: "percent", Label: "Discount (%)", Type: "number", Required: true, Placeholder: "10", Help: "Between 0 and 100."},
		},
	},
	{
		Type: "action_webhook", Label: "Call webhook", Category: "integration",
		Description: "Call an external HTTPS endpoint.", RequiredConfig: []string{"url"}, Testable: true,
		ConfigSchema: []ConfigField{
			{Key: "url", Label: "Webhook URL", Type: "text", Required: true, Placeholder: "https://example.com/hooks/orders"},
		},
	},

	{Type: "delivery_assign_rider", Label: "Assign rider", Category: "delivery", Description: "Assign an available business rider.", RequiresRider: true, Testable: true, RecommendedAfter: []string{"trigger_order_placed", "condition_delivery_zone"}},
	{Type: "delivery_find_rider", Label: "Find rider", Category: "delivery", Description: "Find an available rider for the zone.", RequiresRider: true, Testable: true},
	{Type: "delivery_request_quote", Label: "Request delivery quote", Category: "delivery", Description: "Request quotes from connected providers.", RequiresProvider: true, Testable: true},
	{
		Type: "delivery_book", Label: "Book delivery", Category: "delivery",
		Description: "Book the selected delivery quote.", RequiresProvider: true, Testable: true,
		ConfigSchema: []ConfigField{
			{Key: "quote_id", Label: "Quote ID", Type: "text", Placeholder: "Leave blank to use the latest quote", Help: "Optional when a quote step runs earlier in the workflow."},
		},
	},

	{Type: "flow_if_else", Label: "If / else", Category: "flow", Description: "Branch on the previous result.", Branches: []string{"yes", "no"}, Testable: true},
	{
		Type: "flow_wait", Label: "Wait", Category: "flow",
		Description: "Pause before the next step.", RequiredConfig: []string{"minutes"}, Testable: true,
		ConfigSchema: []ConfigField{
			{Key: "minutes", Label: "Wait (minutes)", Type: "number", Required: true, Default: 5, Placeholder: "5"},
			{Key: "hours", Label: "Wait (hours)", Type: "number", Default: 0, Placeholder: "0"},
			{Key: "days", Label: "Wait (days)", Type: "number", Default: 0, Placeholder: "0"},
		},
	},
	{Type: "flow_branch", Label: "Branch", Category: "flow", Description: "Split into named branches.", Branches: []string{"yes", "no"}, Testable: true},
}

var catalogueByType = func() map[string]NodeSpec {
	m := make(map[string]NodeSpec, len(catalogue))
	for _, spec := range catalogue {
		m[spec.Type] = spec
	}
	return m
}()

func SpecFor(nodeType string) (NodeSpec, bool) {
	spec, ok := catalogueByType[nodeType]
	return spec, ok
}

func Catalogue() []NodeSpec { return catalogue }
