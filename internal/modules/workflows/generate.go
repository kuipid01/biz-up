package workflows

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"

	apperrors "github.com/kuipid01/bizup/internal/platform/errors"
)

// GenerateWorkflowInput is the prompt sent by the builder's AI studio.
type GenerateWorkflowInput struct {
	Prompt string `json:"prompt"`
}

// GenerateWorkflowResult is an unsaved, editable graph. The builder loads it
// onto the canvas and persists it only when the merchant saves.
type GenerateWorkflowResult struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Graph       Graph  `json:"graph"`
}

var promptAmountPattern = regexp.MustCompile(`([0-9][0-9,]*)`)

// GenerateWorkflow turns a natural-language request into a supported graph.
// It is intentionally deterministic: the same prompt always produces the same
// nodes, every node comes from the engine catalogue, and nothing is persisted.
func (s *Service) GenerateWorkflow(prompt string) (*GenerateWorkflowResult, error) {
	prompt = strings.TrimSpace(prompt)
	if prompt == "" {
		return nil, apperrors.Invalid(fmt.Errorf("prompt is required"))
	}

	graph := buildGeneratedGraph(prompt)
	return &GenerateWorkflowResult{
		Name:        generatedName(prompt),
		Description: fmt.Sprintf("Generated from: %q", truncatePrompt(prompt, 160)),
		Graph:       graph,
	}, nil
}

type generatedNode struct {
	Type   string
	Config map[string]any
}

func buildGeneratedGraph(prompt string) Graph {
	lower := strings.ToLower(prompt)

	triggerType := "trigger_order_placed"
	switch {
	case hasAny(lower, "unpaid", "not paid", "payment pending"):
		// Keep the placed trigger; the pending payment condition below decides
		// what to do when the order is still unpaid.
	case hasAny(lower, "payment confirmed", "payment is confirmed", "order paid", "paid", "receipt"):
		triggerType = "trigger_order_paid"
	case hasAny(lower, "shipped", "ship order", "dispatch order"):
		triggerType = "trigger_order_shipped"
	case hasAny(lower, "delivered", "delivery complete"):
		triggerType = "trigger_order_delivered"
	case hasAny(lower, "cancelled", "canceled"):
		triggerType = "trigger_order_cancelled"
	case hasAny(lower, "new customer", "customer created", "signs up", "signup"):
		triggerType = "trigger_customer_created"
	case hasAny(lower, "low stock", "inventory", "out of stock"):
		triggerType = "trigger_low_stock"
	case hasAny(lower, "abandoned cart", "cart abandoned", "left in cart"):
		triggerType = "trigger_cart_abandoned"
	case hasAny(lower, "payment failed", "payment declined", "declined payment"):
		triggerType = "trigger_payment_failed"
	}

	conditions := generatedConditions(lower, triggerType)
	actions := generatedActions(lower)
	if len(actions) == 0 {
		actions = []generatedNode{{Type: "action_notify_merchant"}}
	}

	graph := Graph{
		Nodes: []GraphNode{},
		Edges: []GraphEdge{},
	}
	nextID := 0
	addNode := func(nodeType string, config map[string]any, x, y float64) GraphNode {
		spec, ok := SpecFor(nodeType)
		if !ok {
			spec = NodeSpec{Type: nodeType, Label: nodeType, Category: categoryForType(nodeType)}
		}
		nextID++
		node := GraphNode{
			ID:          fmt.Sprintf("n-%d", nextID),
			Type:        nodeType,
			Category:    spec.Category,
			Label:       spec.Label,
			Description: spec.Description,
			Config:      config,
			Position:    &Position{X: x, Y: y},
		}
		graph.Nodes = append(graph.Nodes, node)
		return node
	}
	addEdge := func(source, target, handle, label string) {
		graph.Edges = append(graph.Edges, GraphEdge{
			ID:           fmt.Sprintf("e-%d", len(graph.Edges)+1),
			Source:       source,
			Target:       target,
			SourceHandle: handle,
			Label:        label,
		})
	}

	trigger := addNode(triggerType, map[string]any{}, 80, 160)
	x := 340.0

	// Build the condition chain first: each yes continues to the next
	// condition, and the final yes enters the action chain. Every no exits to a
	// merchant notification so both branches are explicit and the graph
	// validates.
	conditionNodes := make([]GraphNode, 0, len(conditions))
	previousSource := trigger.ID
	previousHandle := ""
	previousLabel := ""
	for _, condition := range conditions {
		node := addNode(condition.Type, condition.Config, x, 160)
		addEdge(previousSource, node.ID, previousHandle, previousLabel)
		conditionNodes = append(conditionNodes, node)
		previousSource = node.ID
		previousHandle = "yes"
		previousLabel = "Yes"
		x += 260
	}

	actionNodes := make([]GraphNode, 0, len(actions))
	for _, action := range actions {
		node := addNode(action.Type, action.Config, x, 120)
		addEdge(previousSource, node.ID, previousHandle, previousLabel)
		actionNodes = append(actionNodes, node)
		previousSource = node.ID
		previousHandle = ""
		previousLabel = ""
		x += 260
	}

	// A discount check is an optional step, not a reason to skip delivery and
	// email. Join its no branch back into the first non-discount action.
	discountJoin := len(conditionNodes) == 1 &&
		conditionNodes[0].Type == "condition_discount_present" &&
		len(actionNodes) > 1 && actionNodes[0].Type == "action_apply_discount"

	if len(conditionNodes) > 0 {
		if discountJoin {
			addEdge(conditionNodes[0].ID, actionNodes[1].ID, "no", "No")
		} else {
			fallback := addNode("action_notify_merchant", map[string]any{}, x, 300)
			for _, node := range conditionNodes {
				addEdge(node.ID, fallback.ID, "no", "No")
			}
		}
	}

	graph.Normalize()
	return graph
}

func generatedConditions(lower, triggerType string) []generatedNode {
	conditions := make([]generatedNode, 0, 3)

	if wantsDiscountCheck(lower) {
		conditions = append(conditions, generatedNode{
			Type: "condition_discount_present",
			Config: map[string]any{
				"field":    "discount",
				"operator": "greater_than",
				"value":    float64(0),
			},
		})
	}

	if hasAny(lower, "above", "over", "more than", "greater than", "at least") {
		if amount, ok := promptAmount(lower); ok {
			operator := "greater_than"
			if strings.Contains(lower, "at least") || strings.Contains(lower, "greater than or equal") {
				operator = "greater_than_or_equal"
			}
			conditions = append(conditions, generatedNode{
				Type: "condition_order_amount",
				Config: map[string]any{
					"field":    "total_minor",
					"operator": operator,
					"value":    amount,
				},
			})
		}
	}

	if triggerType != "trigger_order_paid" {
		switch {
		case hasAny(lower, "unpaid", "not paid", "pending payment", "payment pending"):
			conditions = append(conditions, generatedNode{
				Type: "condition_payment_status",
				Config: map[string]any{
					"field":    "payment_status",
					"operator": "equals",
					"value":    "pending",
				},
			})
		case hasAny(lower, "payment status", "if paid", "when paid", "payment is confirmed"):
			conditions = append(conditions, generatedNode{
				Type: "condition_payment_status",
				Config: map[string]any{
					"field":    "payment_status",
					"operator": "equals",
					"value":    "paid",
				},
			})
		}
	}

	if hasAny(lower, "zone", "delivery area") {
		zone := "Lagos"
		if strings.Contains(lower, "lekki") {
			zone = "Lekki"
		}
		conditions = append(conditions, generatedNode{
			Type: "condition_delivery_zone",
			Config: map[string]any{
				"field":    "zone",
				"operator": "equals",
				"value":    zone,
			},
		})
	}

	return conditions
}

func generatedActions(lower string) []generatedNode {
	actions := make([]generatedNode, 0, 4)
	seen := map[string]bool{}
	add := func(node generatedNode) {
		if seen[node.Type] {
			return
		}
		seen[node.Type] = true
		actions = append(actions, node)
	}

	if hasAny(lower, "discount") {
		percent := 10.0
		if value, ok := promptNumber(lower); ok && value > 0 && value <= 100 {
			percent = value
		}
		add(generatedNode{Type: "action_apply_discount", Config: map[string]any{"percent": percent}})
	}
	if hasAny(lower, "rider", "dispatch", "assign a rider", "assign rider", "assign the rider") {
		add(generatedNode{Type: "delivery_assign_rider"})
	}
	if hasAny(lower, "book delivery", "book a courier", "courier", "book shipment") {
		add(generatedNode{Type: "delivery_book"})
	}
	if hasAny(lower, "tag") {
		tag := "VIP"
		if strings.Contains(lower, "vip") {
			tag = "VIP"
		}
		add(generatedNode{Type: "action_add_tag", Config: map[string]any{"tag": tag}})
	}
	if hasAny(lower, "email") {
		add(generatedNode{
			Type: "action_send_email",
			Config: map[string]any{
				"template": "Hello {customer_name}, an update on order {order_number}.",
				"channel":  "email",
			},
		})
	}
	if hasAny(lower, "whatsapp", "send a message", "message the customer") {
		add(generatedNode{
			Type: "action_send_whatsapp",
			Config: map[string]any{
				"template": "Hi {customer_name}, an update on order {order_number}.",
				"channel":  "whatsapp",
			},
		})
	}
	if hasAny(lower, "customer", "buyer") && !seen["action_send_whatsapp"] && !seen["action_send_email"] {
		add(generatedNode{Type: "action_notify_customer"})
	}
	if hasAny(lower, "notify me", "notify merchant", "alert me", "tell me", "owner", "notify the business") {
		add(generatedNode{Type: "action_notify_merchant"})
	}

	return actions
}

func wantsDiscountCheck(lower string) bool {
	return hasAny(lower,
		"if there is a discount",
		"if there's a discount",
		"if a discount",
		"if discount",
		"has a discount",
		"discount exists",
		"discount is present",
		"check for a discount",
		"check if there is a discount",
	)
}

func promptAmount(prompt string) (float64, bool) {
	value, ok := promptNumber(prompt)
	if !ok {
		return 0, false
	}
	return value, true
}

func promptNumber(prompt string) (float64, bool) {
	match := promptAmountPattern.FindStringSubmatch(prompt)
	if len(match) < 2 {
		return 0, false
	}
	value, err := strconv.ParseFloat(strings.ReplaceAll(match[1], ",", ""), 64)
	if err != nil {
		return 0, false
	}
	return value, true
}

func hasAny(text string, needles ...string) bool {
	for _, needle := range needles {
		if strings.Contains(text, needle) {
			return true
		}
	}
	return false
}

func generatedName(prompt string) string {
	trimmed := strings.TrimSpace(prompt)
	trimmed = strings.TrimSuffix(trimmed, ".")
	if trimmed == "" {
		return "Generated workflow"
	}
	words := strings.Fields(trimmed)
	if len(words) > 8 {
		words = words[:8]
	}
	name := strings.Join(words, " ")
	if len([]rune(name)) > 80 {
		name = string([]rune(name)[:80])
	}
	return name
}

func truncatePrompt(prompt string, limit int) string {
	if len([]rune(prompt)) <= limit {
		return prompt
	}
	return string([]rune(prompt)[:limit]) + "…"
}
