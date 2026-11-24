package workflows

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/kuipid01/bizup/internal/platform/observability"
)

// eventStatus is the terminal outcome of one outbox event. It maps to the
// existing database statuses (processed/pending) without adding new columns.
type eventStatus string

const (
	eventStatusProcessed        eventStatus = "processed"
	eventStatusProcessedFailure eventStatus = "processed_with_failures"
	eventStatusNoMatch          eventStatus = "processed_with_no_match"
	eventStatusDuplicate        eventStatus = "skipped_duplicate"
	eventStatusFailed           eventStatus = "failed"
)

// eventOutcome collects the counts for one event's terminal log line.
type eventOutcome struct {
	EventID           uuid.UUID
	EventType         string
	BusinessID        uuid.UUID
	WorkflowsFound    int
	WorkflowsMatched  int
	WorkflowsExecuted int
	Succeeded         int
	Failed            int
	Duplicates        int
	Duration          time.Duration
	Status            eventStatus
	Err               error
}

// batchSummary is the aggregate of one claimed batch. Workers write only their
// own result back through the results channel, so the counters are assembled
// after every worker finishes.
type batchSummary struct {
	Processed int
	Failed    int
	NoMatch   int
	Duplicate int
	Duration  time.Duration
}

// eventSource maps an event type to the module that produced it.
func eventSource(eventType string) string {
	switch {
	case strings.HasPrefix(eventType, "order."):
		return "orders"
	case strings.HasPrefix(eventType, "message."):
		return "whatsapp"
	case strings.HasPrefix(eventType, "customer."):
		return "customers"
	case strings.HasPrefix(eventType, "inventory."):
		return "inventory"
	case strings.HasPrefix(eventType, "payment."):
		return "payments"
	default:
		return "workflows"
	}
}

// executionSnapshot is a deliberately small view of the execution context:
// enough to understand a step, without dumping the whole order or customer
// record. Contact fields are masked by SanitizeMap.
func executionSnapshot(execCtx map[string]any) map[string]any {
	snapshot := map[string]any{}
	order, _ := execCtx["order"].(map[string]any)
	get := func(key string) any {
		if order != nil {
			if value, ok := order[key]; ok {
				return value
			}
		}
		return execCtx[key]
	}
	for _, key := range []string{
		"id", "order_number", "total_minor", "currency", "payment_status",
		"order_status", "fulfillment_status", "zone", "customer_id",
		"customer_phone", "customer_email", "assigned_rider",
		"assigned_rider_id", "assigned_rider_phone", "delivery_id",
	} {
		value := get(key)
		if value == nil || value == "" {
			continue
		}
		if strings.HasSuffix(key, "_minor") {
			if number, ok := value.(float64); ok {
				value = int64(number)
			}
		}
		snapshot[key] = value
	}
	if order != nil {
		snapshot["order_id"] = order["id"]
	}
	if message, ok := execCtx["message"].(map[string]any); ok {
		snapshot["message_from"] = message["from"]
		text, _ := message["text"].(string)
		if text != "" {
			policy := observability.CurrentPayloadPolicy()
			if policy.AllowsFullPayload() {
				snapshot["message_text"] = truncate(text, 240)
			} else {
				snapshot["message_length"] = len(text)
			}
		}
	}
	return observability.SanitizeMap(snapshot)
}

// templateReferences reports which template placeholders were resolved. Only
// placeholders present in the template are listed, so the log explains the
// exact transformation applied to the outgoing message.
func templateReferences(template string, execCtx map[string]any) map[string]string {
	if template == "" {
		return nil
	}
	available := map[string]string{
		"{customer_name}": orderField(execCtx, "customer_name"),
		"{order_number}":  orderField(execCtx, "order_number"),
		"{order_total}":   formatMinor(orderFieldValue(execCtx, "total_minor")),
		"{zone}":          orderField(execCtx, "zone"),
	}
	refs := map[string]string{}
	for placeholder, value := range available {
		if strings.Contains(template, placeholder) && value != "" {
			refs[placeholder] = value
		}
	}
	if len(refs) == 0 {
		return nil
	}
	return refs
}

func truncate(value string, max int) string {
	if len(value) <= max {
		return value
	}
	return value[:max] + "…"
}

// actionFailure describes a failed action for logs and retry decisions.
func actionFailure(err error) (code string, retryable bool) {
	code = "execution_error"
	var executionErr *ExecutionError
	if errors.As(err, &executionErr) && executionErr.Code != "" {
		code = executionErr.Code
	}
	switch code {
	case "NO_RECIPIENT", "UNSUPPORTED_NODE", "ORDER_REQUIRED",
		"NO_MATCHING_TRIGGER", "MISSING_TRIGGER", "RESUME_NODE_MISSING",
		"RESUME_NODE_COMPLETED", "NOT_CONFIGURED":
		return code, false
	default:
		return code, true
	}
}

// executionPlan lists the nodes in the graph without dumping configurations.
func executionPlan(graph Graph) []string {
	plan := make([]string, 0, len(graph.Nodes))
	for _, node := range graph.Nodes {
		plan = append(plan, fmt.Sprintf("%s:%s", node.ID, node.Type))
	}
	return plan
}

// workflowTriggerTypes lists the trigger node types for skip explanations.
func workflowTriggerTypes(graph Graph) []string {
	triggers := make([]string, 0, 2)
	for _, node := range graph.Nodes {
		if spec, ok := SpecFor(node.Type); ok && spec.Category == "trigger" {
			triggers = append(triggers, strings.TrimPrefix(node.Type, "trigger_"))
		}
	}
	return triggers
}

func eventIDString(event *Event) string {
	if event == nil || event.ID == uuid.Nil {
		return ""
	}
	return event.ID.String()
}
