package workflows

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
)

// Deps is the set of side-effecting capabilities the engine may use. Keeping
// them behind an interface makes the engine testable and lets test mode swap in
// a simulator that performs no external side effects.
type Deps interface {
	FindRider(ctx context.Context, businessID uuid.UUID, zone string) (*Rider, error)
	AssignDelivery(ctx context.Context, businessID, orderID, riderID uuid.UUID, feeMinor int64) (map[string]any, error)
	RequestQuote(ctx context.Context, businessID uuid.UUID, zone string, orderTotalMinor int64) ([]Quote, error)
	BookDelivery(ctx context.Context, businessID uuid.UUID, quoteID string) (map[string]any, error)
	Notify(ctx context.Context, businessID uuid.UUID, channel, recipient, message string, meta NotificationMeta) (string, error)
	UpdateOrderStatus(ctx context.Context, businessID uuid.UUID, orderID, status string) error
	AddCustomerTag(ctx context.Context, businessID uuid.UUID, customerID, tag string, remove bool) error
	ApplyDiscount(ctx context.Context, businessID uuid.UUID, orderID string, percent float64) error
	CallWebhook(ctx context.Context, businessID uuid.UUID, url string, payload map[string]any) error
}

// NotificationMeta carries the stable identity of a notification attempt.
// Retries reuse the same key so an already-delivered message is not resent.
type NotificationMeta struct {
	ExecutionID    uuid.UUID
	NodeID         string
	IdempotencyKey string
}

type Quote struct {
	ID               string `json:"id"`
	Provider         string `json:"provider"`
	Partner          string `json:"partner"`
	PriceMinor       int64  `json:"price_minor"`
	Currency         string `json:"currency"`
	ETA              string `json:"eta"`
	RequiresApproval bool   `json:"requires_approval"`
}

// NodeResult is the persisted outcome of one node.
type NodeResult struct {
	NodeID     string
	NodeType   string
	Status     NodeStatus
	Branch     string
	Input      map[string]any
	Output     map[string]any
	Error      string
	StartedAt  time.Time
	FinishedAt time.Time
}

// ExecutionError carries a machine-readable failure code.
type ExecutionError struct {
	Code    string
	Message string
}

func (e *ExecutionError) Error() string { return e.Message }

func nodeErr(code, format string, args ...any) error {
	return &ExecutionError{Code: code, Message: fmt.Sprintf(format, args...)}
}

// RunOptions lets a retry resume at the node that failed instead of starting
// over. Completed contains nodes that must not execute again.
type RunOptions struct {
	StartAt   string
	Completed map[string]bool
}

// RunGraph traverses the graph from its trigger nodes and executes every
// reachable node. It returns results in execution order and a terminal error
// when a node fails. The engine never uses visual position for ordering.
func RunGraph(ctx context.Context, graph Graph, execCtx map[string]any, deps Deps) ([]NodeResult, error) {
	return RunGraphFrom(ctx, graph, execCtx, deps, RunOptions{})
}

// RunGraphFrom is RunGraph with resume support. When StartAt is set, traversal
// begins at that node and every node in Completed is treated as already visited.
func RunGraphFrom(ctx context.Context, graph Graph, execCtx map[string]any, deps Deps, opts RunOptions) ([]NodeResult, error) {
	graph.Normalize()
	businessID, _ := uuid.Parse(stringValue(execCtx["business_id"]))
	eventType := stringValue(execCtx["event_type"])

	adjacency := map[string][]GraphEdge{}
	for _, e := range graph.Edges {
		adjacency[e.Source] = append(adjacency[e.Source], e)
	}

	results := make([]NodeResult, 0)
	visited := map[string]bool{}
	for id, done := range opts.Completed {
		if done {
			visited[id] = true
		}
	}

	var queue []GraphNode
	if opts.StartAt != "" {
		node, ok := graph.Node(opts.StartAt)
		if !ok {
			return nil, nodeErr("RESUME_NODE_MISSING", "The failed node %q is no longer in this workflow version.", opts.StartAt)
		}
		if visited[node.ID] {
			return nil, nodeErr("RESUME_NODE_COMPLETED", "The failed node %q is already marked completed.", opts.StartAt)
		}
		queue = []GraphNode{node}
	} else {
		triggers := make([]GraphNode, 0)
		for _, n := range graph.Nodes {
			if spec, ok := SpecFor(n.Type); ok && spec.Category == "trigger" {
				// Test executions start from every trigger; live executions only
				// from triggers matching the business event.
				if eventType != "" && eventType != "test" && !triggerMatches(n.Type, eventType) {
					continue
				}
				triggers = append(triggers, n)
			}
		}
		if len(triggers) == 0 {
			// Test executions always start; live ones only on a matching trigger.
			if eventType != "" && eventType != "test" {
				return nil, nodeErr("NO_MATCHING_TRIGGER", "No trigger in this workflow matches event %q.", eventType)
			}
			return nil, nodeErr("MISSING_TRIGGER", "This workflow has no trigger.")
		}
		queue = append([]GraphNode{}, triggers...)
	}

	for len(queue) > 0 {
		select {
		case <-ctx.Done():
			return results, ctx.Err()
		default:
		}

		node := queue[0]
		queue = queue[1:]
		if visited[node.ID] {
			continue
		}
		visited[node.ID] = true

		started := time.Now().UTC()
		out, branch, err := executeNode(ctx, node, execCtx, deps, businessID)
		finished := time.Now().UTC()

		res := NodeResult{
			NodeID: node.ID, NodeType: node.Type,
			Input: nodeConfigMap(node), Output: out,
			Branch: branch, StartedAt: started, FinishedAt: finished,
		}
		if err != nil {
			res.Status = NodeFailed
			res.Error = err.Error()
			results = append(results, res)
			return results, err
		}
		res.Status = NodeCompleted
		results = append(results, res)

		for _, edge := range adjacency[node.ID] {
			if edge.SourceHandle != "" && branch != "" && edge.SourceHandle != branch {
				continue
			}
			if next, ok := graph.Node(edge.Target); ok && !visited[next.ID] {
				queue = append(queue, next)
			}
		}
	}
	return results, nil
}

// GraphHasTrigger reports whether any trigger in the graph listens for the
// event. Workflows that do not listen are skipped instead of creating a failed
// execution for every unrelated business event.
func GraphHasTrigger(g Graph, eventType string) bool {
	for _, n := range g.Nodes {
		if spec, ok := SpecFor(n.Type); ok && spec.Category == "trigger" && triggerMatches(n.Type, eventType) {
			return true
		}
	}
	return false
}

func triggerMatches(nodeType, eventType string) bool {
	want := strings.TrimPrefix(nodeType, "trigger_")
	got := strings.ReplaceAll(eventType, ".", "_")
	aliases := map[string]string{
		"order_placed":     "order_created",
		"order_paid":       "payment_successful",
		"order_cancelled":  "order_cancelled",
		"order_shipped":    "order_shipped",
		"order_delivered":  "order_delivered",
		"customer_created": "customer_created",
		"low_stock":        "inventory_low",
	}
	if aliases[want] == got {
		return true
	}
	// A paid event also satisfies payment.successful and vice versa.
	if got == "order_paid" && want == "order_paid" {
		return true
	}
	return want == got
}

func executeNode(ctx context.Context, node GraphNode, execCtx map[string]any, deps Deps, businessID uuid.UUID) (map[string]any, string, error) {
	out := map[string]any{}
	switch {
	case strings.HasPrefix(node.Type, "trigger_"):
		out["event_type"] = execCtx["event_type"]
		out["accepted"] = true
		return out, "", nil

	case strings.HasPrefix(node.Type, "condition_"), node.Type == "flow_if_else", node.Type == "flow_branch":
		matched, detail := evaluateCondition(node, execCtx)
		out["matched"] = matched
		out["detail"] = detail
		execCtx["last_condition"] = matched
		if matched {
			return out, "yes", nil
		}
		return out, "no", nil

	case node.Type == "flow_wait":
		minutes := int(numberValue(node.Config["minutes"]))
		out["waited_minutes"] = minutes
		out["note"] = "Wait is recorded; scheduling is handled by the queue."
		return out, "", nil

	case node.Type == "delivery_find_rider":
		zone := orderField(execCtx, "zone")
		rider, err := deps.FindRider(ctx, businessID, zone)
		if err != nil {
			return out, "", &ExecutionError{Code: "NO_AVAILABLE_RIDER", Message: err.Error()}
		}
		execCtx["assigned_rider"] = rider.Name
		execCtx["assigned_rider_id"] = rider.ID.String()
		execCtx["assigned_rider_phone"] = rider.Phone
		out["rider_id"] = rider.ID.String()
		out["rider_name"] = rider.Name
		out["phone"] = rider.Phone
		out["fee_minor"] = rider.FeeMinor
		return out, "", nil

	case node.Type == "delivery_assign_rider":
		zone := orderField(execCtx, "zone")
		rider, err := deps.FindRider(ctx, businessID, zone)
		if err != nil {
			return out, "", &ExecutionError{Code: "NO_AVAILABLE_RIDER", Message: err.Error()}
		}
		orderID, err := uuid.Parse(orderField(execCtx, "id"))
		if err != nil {
			return out, "", &ExecutionError{Code: "ORDER_REQUIRED", Message: "Assigning a rider requires a saved order."}
		}
		assigned, err := deps.AssignDelivery(ctx, businessID, orderID, rider.ID, rider.FeeMinor)
		if err != nil {
			return out, "", &ExecutionError{Code: "DELIVERY_ASSIGN_FAILED", Message: err.Error()}
		}
		riderID := rider.ID.String()
		riderName := rider.Name
		riderPhone := rider.Phone
		feeMinor := rider.FeeMinor
		if value := stringValue(assigned["rider_id"]); value != "" {
			riderID = value
		}
		if value := stringValue(assigned["rider_name"]); value != "" {
			riderName = value
		}
		if value := stringValue(assigned["rider_phone"]); value != "" {
			riderPhone = value
		}
		if value, ok := assigned["fee_minor"].(int64); ok {
			feeMinor = value
		}
		execCtx["assigned_rider"] = riderName
		execCtx["assigned_rider_id"] = riderID
		execCtx["assigned_rider_phone"] = riderPhone
		execCtx["delivery_id"] = stringValue(assigned["delivery_id"])
		out["rider_id"] = riderID
		out["rider_name"] = riderName
		out["phone"] = riderPhone
		out["fee_minor"] = feeMinor
		out["delivery_id"] = stringValue(assigned["delivery_id"])
		out["delivery_status"] = stringValue(assigned["delivery_status"])
		return out, "", nil

	case node.Type == "delivery_request_quote":
		quotes, err := deps.RequestQuote(ctx, businessID, orderField(execCtx, "zone"), int64(numberValue(orderFieldValue(execCtx, "total_minor"))))
		if err != nil {
			return out, "", &ExecutionError{Code: "QUOTE_FAILED", Message: err.Error()}
		}
		execCtx["quotes"] = quotes
		out["quotes"] = quotes
		return out, "", nil

	case node.Type == "delivery_book":
		quoteID := stringValue(node.Config["quote_id"])
		if quoteID == "" {
			if quotes, ok := execCtx["quotes"].([]Quote); ok && len(quotes) > 0 {
				quoteID = quotes[0].ID
			}
		}
		booking, err := deps.BookDelivery(ctx, businessID, quoteID)
		if err != nil {
			return out, "", &ExecutionError{Code: "BOOKING_FAILED", Message: err.Error()}
		}
		execCtx["booking"] = booking
		return booking, "", nil

	case node.Type == "action_update_order":
		status := stringValue(node.Config["status"])
		if err := deps.UpdateOrderStatus(ctx, businessID, orderField(execCtx, "id"), status); err != nil {
			return out, "", &ExecutionError{Code: "ORDER_UPDATE_FAILED", Message: err.Error()}
		}
		out["order_status"] = status
		return out, "", nil

	case node.Type == "action_add_tag", node.Type == "action_remove_tag":
		tag := stringValue(node.Config["tag"])
		remove := node.Type == "action_remove_tag"
		if err := deps.AddCustomerTag(ctx, businessID, orderField(execCtx, "customer_id"), tag, remove); err != nil {
			return out, "", &ExecutionError{Code: "TAG_FAILED", Message: err.Error()}
		}
		out["tag"] = tag
		out["removed"] = remove
		return out, "", nil

	case node.Type == "action_apply_discount":
		percent := numberValue(node.Config["percent"])
		if err := deps.ApplyDiscount(ctx, businessID, orderField(execCtx, "id"), percent); err != nil {
			return out, "", &ExecutionError{Code: "DISCOUNT_FAILED", Message: err.Error()}
		}
		out["percent"] = percent
		return out, "", nil

	case node.Type == "action_webhook":
		url := stringValue(node.Config["url"])
		if err := deps.CallWebhook(ctx, businessID, url, execCtx); err != nil {
			return out, "", &ExecutionError{Code: "WEBHOOK_FAILED", Message: err.Error()}
		}
		out["url"] = url
		return out, "", nil

	case strings.HasPrefix(node.Type, "action_notify") || node.Type == "action_send_whatsapp" || node.Type == "action_send_email":
		channel := stringValue(node.Config["channel"])
		if channel == "" {
			if node.Type == "action_send_email" {
				channel = "email"
			} else {
				channel = "whatsapp"
			}
		}
		recipient := recipientFor(node, execCtx)
		if strings.TrimSpace(recipient) == "" {
			return out, "", &ExecutionError{Code: "NO_RECIPIENT", Message: fmt.Sprintf("%s has no recipient configured or available.", node.Label)}
		}
		message := renderTemplate(stringValue(node.Config["template"]), execCtx)
		if message == "" {
			message = defaultNotification(node.Type, execCtx)
		}
		meta := NotificationMeta{NodeID: node.ID}
		if executionID := ctxValue(execCtx, "execution_id"); executionID != "" {
			meta.ExecutionID, _ = uuid.Parse(executionID)
			meta.IdempotencyKey = "notify:" + executionID + ":" + node.ID
		}
		id, err := deps.Notify(ctx, businessID, channel, recipient, message, meta)
		if err != nil {
			return out, "", &ExecutionError{Code: "NOTIFICATION_FAILED", Message: err.Error()}
		}
		out["channel"] = channel
		out["recipient"] = recipient
		out["message"] = message
		out["provider_message_id"] = id
		out["delivery_status"] = "requested"
		return out, "", nil

	default:
		return out, "", &ExecutionError{Code: "UNSUPPORTED_NODE", Message: fmt.Sprintf("No handler for node type %q.", node.Type)}
	}
}

func evaluateCondition(node GraphNode, execCtx map[string]any) (bool, string) {
	field := stringValue(node.Config["field"])
	operator := stringValue(node.Config["operator"])
	value := node.Config["value"]
	if node.Type == "condition_payment_status" {
		field, operator = "payment_status", "equals"
		value = firstNonEmpty(value, "paid")
	}
	if node.Type == "condition_delivery_zone" {
		field, operator = "zone", "equals"
	}
	if node.Type == "condition_order_amount" {
		field = "total_minor"
	}
	if node.Type == "condition_order_status" {
		field, operator = "order_status", "equals"
	}
	if node.Type == "process" {
		field = "customer_tag"
	}

	if node.Type == "flow_if_else" || node.Type == "flow_branch" {
		last, _ := execCtx["last_condition"].(bool)
		return last, "previous condition result"
	}

	actual := orderFieldValue(execCtx, field)
	compareValue := value
	if field == "total_minor" {
		// Condition amounts are entered in major units; order totals are minor.
		compareValue = numberValue(value) * 100
	}
	if field == "customer_tag" || strings.HasPrefix(field, "customer_tag") {
		tags := orderTags(execCtx)
		want := strings.TrimSpace(stringValue(value))
		for _, t := range tags {
			if strings.EqualFold(t, want) {
				return true, fmt.Sprintf("tag %q present", want)
			}
		}
		return false, fmt.Sprintf("tag %q missing", want)
	}

	switch operator {
	case "greater_than", "gt":
		return numberValue(actual) > numberValue(compareValue), fmt.Sprintf("%v > %v", actual, compareValue)
	case "less_than", "lt":
		return numberValue(actual) < numberValue(compareValue), fmt.Sprintf("%v < %v", actual, compareValue)
	case "not_equals", "neq":
		return !strings.EqualFold(stringValue(actual), stringValue(value)), fmt.Sprintf("%v != %v", actual, value)
	case "contains":
		return strings.Contains(strings.ToLower(stringValue(actual)), strings.ToLower(stringValue(value))), "contains"
	case "is_empty":
		return strings.TrimSpace(stringValue(actual)) == "", "empty"
	case "is_not_empty":
		return strings.TrimSpace(stringValue(actual)) != "", "not empty"
	default:
		if field == "total_minor" {
			// Condition amounts are entered in major units (naira); order totals are minor.
			return numberValue(actual) >= numberValue(value)*100, fmt.Sprintf("total %v >= %v", numberValue(actual)/100, value)
		}
		return strings.EqualFold(stringValue(actual), stringValue(value)), fmt.Sprintf("%v == %v", actual, value)
	}
}

func orderField(execCtx map[string]any, key string) string {
	return stringValue(orderFieldValue(execCtx, key))
}

func orderFieldValue(execCtx map[string]any, key string) any {
	order, _ := execCtx["order"].(map[string]any)
	if order != nil {
		if v, ok := order[key]; ok {
			return v
		}
	}
	if v, ok := execCtx[key]; ok {
		return v
	}
	return ""
}

func orderTags(execCtx map[string]any) []string {
	if tags, ok := orderFieldValue(execCtx, "customer_tags").([]string); ok {
		return tags
	}
	if tags, ok := orderFieldValue(execCtx, "customer_tags").([]any); ok {
		out := make([]string, 0, len(tags))
		for _, t := range tags {
			out = append(out, stringValue(t))
		}
		return out
	}
	return nil
}

func ctxValue(execCtx map[string]any, key string) string {
	if v := stringValue(execCtx[key]); v != "" {
		return v
	}
	return stringValue(orderFieldValue(execCtx, key))
}

func recipientFor(node GraphNode, execCtx map[string]any) string {
	if r := stringValue(node.Config["recipient"]); r != "" {
		return r
	}
	switch node.Type {
	case "action_notify_rider":
		return ctxValue(execCtx, "assigned_rider_phone")
	case "action_notify_merchant", "action_notify_staff":
		return ctxValue(execCtx, "merchant_phone")
	case "action_send_email":
		return ctxValue(execCtx, "customer_email")
	default:
		return ctxValue(execCtx, "customer_phone")
	}
}

func renderTemplate(tpl string, execCtx map[string]any) string {
	if tpl == "" {
		return ""
	}
	replacer := strings.NewReplacer(
		"{customer_name}", orderField(execCtx, "customer_name"),
		"{order_number}", orderField(execCtx, "order_number"),
		"{order_total}", formatMinor(orderFieldValue(execCtx, "total_minor")),
		"{zone}", orderField(execCtx, "zone"),
	)
	return replacer.Replace(tpl)
}

func defaultNotification(nodeType string, execCtx map[string]any) string {
	order := orderField(execCtx, "order_number")
	switch nodeType {
	case "action_notify_merchant", "action_notify_staff":
		return fmt.Sprintf("Order %s needs your attention.", order)
	case "action_notify_rider":
		return fmt.Sprintf("You have been assigned delivery for order %s in %s.", order, orderField(execCtx, "zone"))
	default:
		return fmt.Sprintf("Update on your order %s.", order)
	}
}

// SafeDeps performs no external side effects. Used by test mode and by the
// engine when a provider is not configured.
type SafeDeps struct {
	FindRiderFn func(ctx context.Context, businessID uuid.UUID, zone string) (*Rider, error)
	Now         func() time.Time
}

func (d SafeDeps) FindRider(ctx context.Context, businessID uuid.UUID, zone string) (*Rider, error) {
	if d.FindRiderFn != nil {
		return d.FindRiderFn(ctx, businessID, zone)
	}
	return nil, fmt.Errorf("no rider available")
}

func (SafeDeps) AssignDelivery(_ context.Context, _ uuid.UUID, _ uuid.UUID, _ uuid.UUID, _ int64) (map[string]any, error) {
	return map[string]any{"simulated": true, "delivery_id": "simulated-delivery", "delivery_status": "assigned"}, nil
}

func (SafeDeps) RequestQuote(_ context.Context, _ uuid.UUID, zone string, total int64) ([]Quote, error) {
	return []Quote{
		{ID: "sim-quote-1", Provider: "simulated", Partner: "Simulated Express", PriceMinor: 280000, Currency: "NGN", ETA: "2-3 hours", RequiresApproval: true},
		{ID: "sim-quote-2", Provider: "simulated", Partner: "Simulated Partner", PriceMinor: 320000, Currency: "NGN", ETA: "1-2 hours", RequiresApproval: false},
	}, nil
}

func (SafeDeps) BookDelivery(_ context.Context, _ uuid.UUID, quoteID string) (map[string]any, error) {
	return map[string]any{"simulated": true, "quote_id": quoteID, "status": "booked"}, nil
}

func (SafeDeps) Notify(_ context.Context, _ uuid.UUID, channel, recipient, message string, _ NotificationMeta) (string, error) {
	return fmt.Sprintf("simulated-%s", channel), nil
}

func (SafeDeps) UpdateOrderStatus(_ context.Context, _ uuid.UUID, orderID, status string) error {
	if orderID == "" {
		return fmt.Errorf("order id is required")
	}
	return nil
}

func (SafeDeps) AddCustomerTag(_ context.Context, _ uuid.UUID, customerID, tag string, remove bool) error {
	if customerID == "" {
		return fmt.Errorf("customer id is required")
	}
	return nil
}

func (SafeDeps) ApplyDiscount(_ context.Context, _ uuid.UUID, orderID string, percent float64) error {
	if orderID == "" {
		return fmt.Errorf("order id is required")
	}
	return nil
}

func (SafeDeps) CallWebhook(_ context.Context, _ uuid.UUID, url string, _ map[string]any) error {
	if strings.TrimSpace(url) == "" {
		return fmt.Errorf("webhook url is required")
	}
	return fmt.Errorf("webhooks cannot be called in test mode")
}

func nodeConfigMap(node GraphNode) map[string]any {
	if node.Config == nil {
		return map[string]any{}
	}
	return node.Config
}

func formatMinor(v any) string {
	n := numberValue(v)
	return fmt.Sprintf("%.2f", n/100)
}

func firstNonEmpty(v any, fallback string) any {
	if strings.TrimSpace(stringValue(v)) == "" {
		return fallback
	}
	return v
}

func stringValue(v any) string {
	switch t := v.(type) {
	case string:
		return t
	case fmt.Stringer:
		return t.String()
	case nil:
		return ""
	default:
		return fmt.Sprintf("%v", v)
	}
}

func numberValue(v any) float64 {
	f, _ := toFloat(v)
	return f
}
