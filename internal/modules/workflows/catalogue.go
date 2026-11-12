package workflows

// NodeSpec describes a supported node type, its configuration contract and
// execution behaviour. The registry is the single source of truth for what the
// engine can run; the frontend catalogue endpoint is generated from it.
type NodeSpec struct {
	Type          string         `json:"type"`
	Label         string         `json:"label"`
	Category      string         `json:"category"`
	Description   string         `json:"description"`
	RequiredConfig []string      `json:"required_config,omitempty"`
	RequiresRider bool           `json:"requires_rider,omitempty"`
	RequiresProvider bool        `json:"requires_provider,omitempty"`
	RequiresChannel  string      `json:"requires_channel,omitempty"`
	Branches      []string       `json:"branches,omitempty"`
	Testable      bool           `json:"testable"`
	ConfigSchema  map[string]any `json:"config_schema,omitempty"`
}

var catalogue = []NodeSpec{
	{Type: "trigger_order_placed", Label: "Order placed", Category: "trigger", Description: "Runs when a customer places a new order.", Testable: true},
	{Type: "trigger_order_paid", Label: "Order paid", Category: "trigger", Description: "Runs when an order payment is confirmed.", Testable: true},
	{Type: "trigger_order_cancelled", Label: "Order cancelled", Category: "trigger", Description: "Runs when an order is cancelled.", Testable: true},
	{Type: "trigger_order_shipped", Label: "Order shipped", Category: "trigger", Description: "Runs when an order is marked shipped.", Testable: true},
	{Type: "trigger_order_delivered", Label: "Order delivered", Category: "trigger", Description: "Runs when an order is delivered.", Testable: true},
	{Type: "trigger_customer_created", Label: "Customer created", Category: "trigger", Description: "Runs when a new customer is added.", Testable: true},
	{Type: "trigger_low_stock", Label: "Low stock", Category: "trigger", Description: "Runs when inventory drops below a threshold.", Testable: true},

	{Type: "condition_payment_status", Label: "Payment status", Category: "condition", Description: "Branch on the order payment state.", RequiredConfig: []string{"field", "value"}, Branches: []string{"yes", "no"}, Testable: true},
	{Type: "condition_order_amount", Label: "Order amount", Category: "condition", Description: "Branch on the order total.", RequiredConfig: []string{"field", "operator", "value"}, Branches: []string{"yes", "no"}, Testable: true},
	{Type: "condition_delivery_zone", Label: "Delivery zone", Category: "condition", Description: "Branch on the customer's delivery zone.", RequiredConfig: []string{"field", "value"}, Branches: []string{"yes", "no"}, Testable: true},
	{Type: "condition_order_status", Label: "Order status", Category: "condition", Description: "Branch on the order status.", RequiredConfig: []string{"field", "value"}, Branches: []string{"yes", "no"}, Testable: true},
	{Type: "condition_customer_tag", Label: "Customer tag", Category: "condition", Description: "Branch on a customer tag.", RequiredConfig: []string{"field", "value"}, Branches: []string{"yes", "no"}, Testable: true},

	{Type: "action_notify_merchant", Label: "Notify merchant", Category: "action", Description: "Notify the business owner.", RequiresChannel: "whatsapp", Testable: true},
	{Type: "action_notify_customer", Label: "Notify customer", Category: "action", Description: "Notify the customer.", RequiresChannel: "whatsapp", Testable: true},
	{Type: "action_notify_rider", Label: "Notify rider", Category: "action", Description: "Notify the assigned rider.", RequiresChannel: "whatsapp", Testable: true},
	{Type: "action_notify_staff", Label: "Notify staff", Category: "action", Description: "Notify selected staff.", RequiredConfig: []string{"recipient"}, Testable: true},
	{Type: "action_send_whatsapp", Label: "Send WhatsApp", Category: "action", Description: "Send a WhatsApp message.", RequiredConfig: []string{"template"}, RequiresChannel: "whatsapp", Testable: true},
	{Type: "action_send_email", Label: "Send email", Category: "action", Description: "Send an email message.", RequiredConfig: []string{"template"}, RequiresChannel: "email", Testable: true},
	{Type: "action_update_order", Label: "Update order", Category: "action", Description: "Update the order status.", RequiredConfig: []string{"status"}, Testable: true},
	{Type: "action_add_tag", Label: "Add customer tag", Category: "action", Description: "Add a tag to the customer.", RequiredConfig: []string{"tag"}, Testable: true},
	{Type: "action_remove_tag", Label: "Remove customer tag", Category: "action", Description: "Remove a tag from the customer.", RequiredConfig: []string{"tag"}, Testable: true},
	{Type: "action_apply_discount", Label: "Apply discount", Category: "action", Description: "Apply a percentage discount.", RequiredConfig: []string{"percent"}, Testable: true},
	{Type: "action_webhook", Label: "Call webhook", Category: "integration", Description: "Call an external HTTPS endpoint.", RequiredConfig: []string{"url"}, Testable: true},

	{Type: "delivery_assign_rider", Label: "Assign rider", Category: "delivery", Description: "Assign an available business rider.", RequiresRider: true, Testable: true},
	{Type: "delivery_find_rider", Label: "Find rider", Category: "delivery", Description: "Find an available rider for the zone.", RequiresRider: true, Testable: true},
	{Type: "delivery_request_quote", Label: "Request delivery quote", Category: "delivery", Description: "Request quotes from connected providers.", RequiresProvider: true, Testable: true},
	{Type: "delivery_book", Label: "Book delivery", Category: "delivery", Description: "Book the selected delivery quote.", RequiresProvider: true, Testable: true},

	{Type: "flow_if_else", Label: "If / else", Category: "flow", Description: "Branch on the previous result.", Branches: []string{"yes", "no"}, Testable: true},
	{Type: "flow_wait", Label: "Wait", Category: "flow", Description: "Pause before the next step.", RequiredConfig: []string{"minutes"}, Testable: true},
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
