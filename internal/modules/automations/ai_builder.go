package automations

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
)

// AIGenerateRequest is the prompt input from the merchant.
type AIGenerateRequest struct {
	Prompt string `json:"prompt" validate:"required"`
}

// FlowStep is a visualized node in the Zapier-like workflow pipeline.
type FlowStep struct {
	StepNumber  int            `json:"step_number"`
	Type        string         `json:"type"` // "trigger" | "condition" | "action"
	Title       string         `json:"title"`
	Description string         `json:"description"`
	Icon        string         `json:"icon"` // "zap" | "filter" | "message" | "tag" | "bell" | "globe"
	Config      map[string]any `json:"config"`
}

// DeveloperSpec provides clean technical documentation for merchants to share with developers.
type DeveloperSpec struct {
	TriggerEvent     string         `json:"trigger_event"`
	WebhookURL       string         `json:"webhook_url"`
	PayloadSchema    map[string]any `json:"payload_schema"`
	CurlExample      string         `json:"curl_example"`
	ImplementationTip string        `json:"implementation_tip"`
}

// AIGenerateResponse contains the parsed rule, visual steps, and developer payload.
type AIGenerateResponse struct {
	Name            string                    `json:"name"`
	Description     string                    `json:"description"`
	Confidence      string                    `json:"confidence"` // "high" | "medium"
	Rule            CreateAutomationRuleInput `json:"rule"`
	FlowSteps       []FlowStep                `json:"flow_steps"`
	DeveloperSpec   DeveloperSpec             `json:"developer_spec"`
	Suggestions     []string                  `json:"suggestions"`
}

// ParsePromptIntoAutomation translates natural language merchant prompts into structured automation workflows.
func ParsePromptIntoAutomation(businessID uuid.UUID, prompt string) AIGenerateResponse {
	clean := strings.ToLower(strings.TrimSpace(prompt))

	// 1. Determine Trigger
	trigger := TriggerOrderPlaced
	triggerTitle := "When a new order is placed"
	triggerDesc := "Fires instantly when a customer submits an order via WhatsApp or checkout"

	if strings.Contains(clean, "paid") || strings.Contains(clean, "payment") || strings.Contains(clean, "payconnect") {
		trigger = TriggerOrderPaid
		triggerTitle = "When payment is confirmed"
		triggerDesc = "Fires as soon as PayConnect or bank payment is verified"
	} else if strings.Contains(clean, "ship") || strings.Contains(clean, "dispatch") {
		trigger = TriggerOrderShipped
		triggerTitle = "When order is shipped"
		triggerDesc = "Fires when delivery partner or rider is assigned"
	} else if strings.Contains(clean, "deliver") {
		trigger = TriggerOrderDelivered
		triggerTitle = "When order is delivered"
		triggerDesc = "Fires when the customer receives their package"
	} else if strings.Contains(clean, "cancel") {
		trigger = TriggerOrderCancelled
		triggerTitle = "When order is cancelled"
		triggerDesc = "Fires if an order is cancelled by merchant or customer"
	} else if strings.Contains(clean, "message") || strings.Contains(clean, "chat") || strings.Contains(clean, "inbox") {
		trigger = TriggerMessageReceived
		triggerTitle = "When a WhatsApp message is received"
		triggerDesc = "Fires when an inbound customer message arrives"
	} else if strings.Contains(clean, "abandon") || strings.Contains(clean, "cart") {
		trigger = TriggerCartAbandoned
		triggerTitle = "When cart is abandoned"
		triggerDesc = "Fires if a customer stops responding during checkout"
	} else if strings.Contains(clean, "stock") || strings.Contains(clean, "inventory") {
		trigger = TriggerLowStock
		triggerTitle = "When item stock runs low"
		triggerDesc = "Fires when variant inventory drops under threshold"
	}

	// 2. Parse Conditions (e.g. order amount > 50000, VIP)
	conditionConfig := map[string]any{}
	var conditionStep *FlowStep

	reAmount := regexp.MustCompile(`(\d+[\d,]*)\s*(naira|ngn|kobo|k)`)
	match := reAmount.FindStringSubmatch(clean)
	var thresholdMinor int64 = 0
	if len(match) > 1 {
		rawNum := strings.ReplaceAll(match[1], ",", "")
		if val, err := strconv.ParseInt(rawNum, 10, 64); err == nil {
			unit := match[2]
			if unit == "k" {
				val *= 1000
			}
			thresholdMinor = val * 100 // convert naira to kobo
			conditionConfig["min_order_total_minor"] = thresholdMinor
			conditionStep = &FlowStep{
				Type:        "condition",
				Title:       fmt.Sprintf("Only if order total is above ₦%s", formatNumber(val)),
				Description: "Filter orders so this rule only runs for qualifying transactions",
				Icon:        "filter",
				Config:      conditionConfig,
			}
		}
	}

	// 3. Parse Actions
	actions := make([]map[string]any, 0)
	flowSteps := make([]FlowStep, 0)

	// Step 1: Trigger step
	stepCounter := 1
	flowSteps = append(flowSteps, FlowStep{
		StepNumber:  stepCounter,
		Type:        "trigger",
		Title:       triggerTitle,
		Description: triggerDesc,
		Icon:        "zap",
		Config:      map[string]any{"trigger_type": trigger},
	})
	stepCounter++

	// Step 2: Optional Condition step
	if conditionStep != nil {
		conditionStep.StepNumber = stepCounter
		flowSteps = append(flowSteps, *conditionStep)
		stepCounter++
	}

	// Step 3+: Determine Action steps
	// WhatsApp message action
	hasMessage := strings.Contains(clean, "whatsapp") || strings.Contains(clean, "message") || strings.Contains(clean, "thank") || strings.Contains(clean, "reply") || strings.Contains(clean, "receipt") || strings.Contains(clean, "confirm")
	if hasMessage || len(actions) == 0 {
		template := "Hello {customer_name}! Thank you for your order {order_number}. We are processing it right away."
		if trigger == TriggerOrderPaid {
			template = "Hi {customer_name}, we've received your payment for order {order_number}! We will notify you once your package is on its way."
		} else if trigger == TriggerOrderShipped {
			template = "Good news {customer_name}! Your order {order_number} has been dispatched and is on its way to you."
		} else if trigger == TriggerCartAbandoned {
			template = "Hi {customer_name}, we noticed you left some items in your cart. Can we help you complete your order?"
		}

		actions = append(actions, map[string]any{
			"type":     ActionSendWhatsApp,
			"template": template,
		})
		flowSteps = append(flowSteps, FlowStep{
			StepNumber:  stepCounter,
			Type:        "action",
			Title:       "Send WhatsApp message to customer",
			Description: fmt.Sprintf("Template: \"%s\"", truncate(template, 60)),
			Icon:        "message",
			Config:      map[string]any{"template": template},
		})
		stepCounter++
	}

	// Tag customer action
	if strings.Contains(clean, "tag") || strings.Contains(clean, "vip") || thresholdMinor > 0 {
		tag := "vip"
		if strings.Contains(clean, "repeat") {
			tag = "repeat_buyer"
		}
		actions = append(actions, map[string]any{
			"type": ActionAddTag,
			"tag":  tag,
		})
		flowSteps = append(flowSteps, FlowStep{
			StepNumber:  stepCounter,
			Type:        "action",
			Title:       fmt.Sprintf("Add '%s' tag to customer profile", tag),
			Description: "Segments this customer for targeted offers and reporting",
			Icon:        "tag",
			Config:      map[string]any{"tag": tag},
		})
		stepCounter++
	}

	// Notify merchant action
	if strings.Contains(clean, "notify") || strings.Contains(clean, "alert") || strings.Contains(clean, "tell me") {
		actions = append(actions, map[string]any{
			"type":    ActionNotifyMerchant,
			"channel": "whatsapp",
		})
		flowSteps = append(flowSteps, FlowStep{
			StepNumber:  stepCounter,
			Type:        "action",
			Title:       "Notify business owner",
			Description: "Sends an immediate alert to your WhatsApp so you can take quick action",
			Icon:        "bell",
			Config:      map[string]any{"channel": "whatsapp"},
		})
		stepCounter++
	}

	// Discount action
	if strings.Contains(clean, "discount") || strings.Contains(clean, "coupon") {
		actions = append(actions, map[string]any{
			"type":             ActionApplyDiscount,
			"discount_percent": 10,
		})
		flowSteps = append(flowSteps, FlowStep{
			StepNumber:  stepCounter,
			Type:        "action",
			Title:       "Generate 10% discount code",
			Description: "Attaches a limited-time coupon to encourage repeat purchases",
			Icon:        "gift",
			Config:      map[string]any{"discount_percent": 10},
		})
		stepCounter++
	}

	// Friendly rule name
	ruleName := generateRuleName(trigger, actions)

	// Developer Spec
	devSpec := DeveloperSpec{
		TriggerEvent: string(trigger),
		WebhookURL:   fmt.Sprintf("https://api.biztika.app/api/v1/businesses/%s/automations/webhooks/trigger", businessID),
		PayloadSchema: map[string]any{
			"event":       string(trigger),
			"business_id": businessID.String(),
			"timestamp":   time.Now().UTC().Format(time.RFC3339),
			"data": map[string]any{
				"order_id":      "ord_example_123",
				"customer_id":   "cust_example_456",
				"total_minor":   5000000,
				"currency":      "NGN",
				"phone_number":  "+2348123456789",
			},
		},
		CurlExample: fmt.Sprintf(
			"curl -X POST https://api.biztika.app/api/v1/businesses/%s/automations/webhooks/trigger \\\n  -H 'Content-Type: application/json' \\\n  -H 'Authorization: Bearer YOUR_API_KEY' \\\n  -d '{\"event\":\"%s\",\"data\":{\"order_id\":\"ord_123\"}}'",
			businessID, trigger,
		),
		ImplementationTip: "You can connect this event directly to Zapier, Make, n8n, or your custom ERP webhook listener.",
	}

	suggestions := []string{
		"You can customize variables like {customer_name} or {order_number} in the message template.",
		"Toggle this rule anytime without needing to change your store setup.",
	}
	if thresholdMinor > 0 {
		suggestions = append(suggestions, fmt.Sprintf("Rule will only execute when order total exceeds ₦%s.", formatNumber(thresholdMinor/100)))
	}

	return AIGenerateResponse{
		Name:        ruleName,
		Description: fmt.Sprintf("AI configured flow from: \"%s\"", truncate(prompt, 80)),
		Confidence:  "high",
		Rule: CreateAutomationRuleInput{
			Name:            ruleName,
			Description:     prompt,
			TriggerType:     trigger,
			TriggerConfig:   map[string]any{},
			ConditionConfig: conditionConfig,
			Actions:         actions,
			IsActive:        true,
		},
		FlowSteps:     flowSteps,
		DeveloperSpec: devSpec,
		Suggestions:   suggestions,
	}
}

func generateRuleName(trigger TriggerType, actions []map[string]any) string {
	switch trigger {
	case TriggerOrderPaid:
		return "Payment Confirmation & Receipt Flow"
	case TriggerOrderPlaced:
		return "New Order Notification & Customer Welcome"
	case TriggerOrderShipped:
		return "Order Dispatch & WhatsApp Tracking"
	case TriggerOrderDelivered:
		return "Delivery Follow-up & Review Request"
	case TriggerCartAbandoned:
		return "Abandoned Cart WhatsApp Recovery"
	case TriggerMessageReceived:
		return "Instant WhatsApp Customer Reply"
	case TriggerLowStock:
		return "Low Inventory Merchant Alert"
	default:
		return "Smart Store Automation Flow"
	}
}

func truncate(s string, max int) string {
	if len(s) <= max {
		return s
	}
	return s[:max] + "…"
}

func formatNumber(n int64) string {
	s := strconv.FormatInt(n, 10)
	nLen := len(s)
	if nLen <= 3 {
		return s
	}
	var res []string
	rem := nLen % 3
	if rem > 0 {
		res = append(res, s[:rem])
	}
	for i := rem; i < nLen; i += 3 {
		res = append(res, s[i:i+3])
	}
	return strings.Join(res, ",")
}
