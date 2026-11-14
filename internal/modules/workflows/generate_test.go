package workflows

import (
	"strings"
	"testing"
)

func generatedDeps() DependencyContext {
	return DependencyContext{
		HasActiveRider:       true,
		ConnectedProvider:    true,
		ConnectedChannels:    map[string]bool{"whatsapp": true, "email": true},
		HasMerchantRecipient: true,
	}
}

func TestGenerateWorkflowBuildsPaymentGraph(t *testing.T) {
	service := &Service{}
	result, err := service.GenerateWorkflow("When payment is confirmed, send a WhatsApp receipt and notify me.")
	if err != nil {
		t.Fatalf("GenerateWorkflow returned error: %v", err)
	}
	if result.Name == "" || result.Description == "" {
		t.Fatal("expected a name and description")
	}

	types := map[string]bool{}
	for _, node := range result.Graph.Nodes {
		types[node.Type] = true
		if _, ok := SpecFor(node.Type); !ok {
			t.Errorf("generated unsupported node type %q", node.Type)
		}
	}
	if !types["trigger_order_paid"] {
		t.Errorf("expected the payment trigger, got %v", types)
	}
	if !types["action_send_whatsapp"] {
		t.Errorf("expected a WhatsApp action, got %v", types)
	}
	if !types["action_notify_merchant"] {
		t.Errorf("expected a merchant notification, got %v", types)
	}

	result.Graph.Normalize()
	res := ValidateGraph(result.Graph, generatedDeps())
	if !res.Valid {
		t.Fatalf("generated graph should validate, errors: %+v", res.Errors)
	}
}

func TestGenerateWorkflowAddsAmountConditionAndRider(t *testing.T) {
	service := &Service{}
	result, err := service.GenerateWorkflow("When an order above 50,000 is placed, assign a rider.")
	if err != nil {
		t.Fatalf("GenerateWorkflow returned error: %v", err)
	}

	var condition *GraphNode
	var rider bool
	for i := range result.Graph.Nodes {
		node := &result.Graph.Nodes[i]
		switch node.Type {
		case "condition_order_amount":
			condition = node
		case "delivery_assign_rider":
			rider = true
		}
	}
	if condition == nil {
		t.Fatal("expected an order amount condition")
	}
	if value, ok := condition.Config["value"].(float64); !ok || value != 50000 {
		t.Fatalf("expected the amount 50000, got %v", condition.Config["value"])
	}
	if condition.Config["operator"] != "greater_than" {
		t.Errorf("expected greater_than, got %v", condition.Config["operator"])
	}
	if !rider {
		t.Error("expected a rider assignment action")
	}

	// Both condition branches must be wired.
	var yes, no bool
	for _, edge := range result.Graph.Edges {
		if edge.Source != condition.ID {
			continue
		}
		if edge.SourceHandle == "yes" {
			yes = true
		}
		if edge.SourceHandle == "no" {
			no = true
		}
	}
	if !yes || !no {
		t.Errorf("expected yes and no branches, got yes=%v no=%v", yes, no)
	}

	result.Graph.Normalize()
	if res := ValidateGraph(result.Graph, generatedDeps()); !res.Valid {
		t.Fatalf("generated graph should validate, errors: %+v", res.Errors)
	}
}

func TestGenerateWorkflowBranchesOnDiscountPresence(t *testing.T) {
	service := &Service{}
	result, err := service.GenerateWorkflow("When an order is placed, check for a discount and apply 10%, assign a rider, email me, and notify me.")
	if err != nil {
		t.Fatalf("GenerateWorkflow returned error: %v", err)
	}

	var condition *GraphNode
	var discountID, discountTemplate string
	merchantNotifications := 0
	for i := range result.Graph.Nodes {
		node := &result.Graph.Nodes[i]
		switch node.Type {
		case "condition_discount_present":
			condition = node
		case "action_apply_discount":
			discountID = node.ID
		case "action_send_email":
			discountTemplate, _ = node.Config["template"].(string)
		case "action_notify_merchant":
			merchantNotifications++
		}
	}
	if condition == nil {
		t.Fatal("expected a discount presence condition")
	}
	if condition.Config["field"] != "discount" || condition.Config["operator"] != "greater_than" {
		t.Errorf("unexpected discount condition config: %+v", condition.Config)
	}
	if strings.Contains(discountTemplate, "{{") {
		t.Errorf("email template should use engine placeholders, got %q", discountTemplate)
	}

	var yes, no bool
	for _, edge := range result.Graph.Edges {
		if edge.Source != condition.ID {
			continue
		}
		if edge.SourceHandle == "yes" {
			yes = true
		}
		if edge.SourceHandle == "no" {
			no = true
		}
	}
	if !yes || !no {
		t.Errorf("expected both discount branches, got yes=%v no=%v", yes, no)
	}

	// The no-discount branch must rejoin the delivery/email path, not stop at a
	// second merchant notification.
	joinTarget := ""
	for _, edge := range result.Graph.Edges {
		if edge.Source == discountID {
			joinTarget = edge.Target
		}
	}
	noTarget := ""
	for _, edge := range result.Graph.Edges {
		if edge.Source == condition.ID && edge.SourceHandle == "no" {
			noTarget = edge.Target
		}
	}
	if joinTarget == "" || noTarget != joinTarget {
		t.Errorf("discount no branch should rejoin the common path: join=%q no=%q", joinTarget, noTarget)
	}
	if merchantNotifications != 1 {
		t.Errorf("expected one merchant notification, got %d", merchantNotifications)
	}

	result.Graph.Normalize()
	if res := ValidateGraph(result.Graph, generatedDeps()); !res.Valid {
		t.Fatalf("generated graph should validate, errors: %+v", res.Errors)
	}
}

func TestGenerateWorkflowDefaultsToMerchantNotification(t *testing.T) {
	service := &Service{}
	result, err := service.GenerateWorkflow("Do something sensible when an order is placed.")
	if err != nil {
		t.Fatalf("GenerateWorkflow returned error: %v", err)
	}
	if len(result.Graph.Nodes) < 2 {
		t.Fatalf("expected trigger and action, got %d nodes", len(result.Graph.Nodes))
	}
	if result.Graph.Nodes[0].Type != "trigger_order_placed" {
		t.Errorf("unexpected trigger %q", result.Graph.Nodes[0].Type)
	}
	last := result.Graph.Nodes[len(result.Graph.Nodes)-1]
	if last.Type != "action_notify_merchant" {
		t.Errorf("expected the merchant notification fallback, got %q", last.Type)
	}
}

func TestGenerateWorkflowRejectsEmptyPrompt(t *testing.T) {
	service := &Service{}
	if _, err := service.GenerateWorkflow("   "); err == nil {
		t.Fatal("expected an error for an empty prompt")
	}
}

func TestGeneratedGraphsAreReachableAndAcyclic(t *testing.T) {
	prompts := []string{
		"When a customer places an order, notify me.",
		"When payment is confirmed, send a WhatsApp message and tag the customer VIP.",
		"When an order is shipped, send the customer an email and assign a rider.",
		"When a new customer is created, notify me.",
	}
	service := &Service{}
	for _, prompt := range prompts {
		t.Run(prompt, func(t *testing.T) {
			result, err := service.GenerateWorkflow(prompt)
			if err != nil {
				t.Fatalf("GenerateWorkflow: %v", err)
			}
			result.Graph.Normalize()
			res := ValidateGraph(result.Graph, generatedDeps())
			if !res.Valid {
				t.Fatalf("generated graph should validate: %+v", res.Errors)
			}
		})
	}
}
