package workflows

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
)

type fakeDeps struct {
	rider          *Rider
	notify         []string
	notifyFailures int
	orderSet       string
	quoteErr       error
	assignedOrder  uuid.UUID
	assignedRider  uuid.UUID
	assignCalls    int
}

func (f *fakeDeps) FindRider(_ context.Context, _ uuid.UUID, _ string) (*Rider, error) {
	if f.rider == nil {
		return nil, errors.New("no rider")
	}
	return f.rider, nil
}

func (f *fakeDeps) AssignDelivery(_ context.Context, _ uuid.UUID, orderID, riderID uuid.UUID, _ int64) (map[string]any, error) {
	f.assignedOrder = orderID
	f.assignedRider = riderID
	f.assignCalls++
	return map[string]any{"delivery_id": uuid.NewString(), "delivery_status": "assigned"}, nil
}

func (f *fakeDeps) RequestQuote(context.Context, uuid.UUID, string, int64) ([]Quote, error) {
	if f.quoteErr != nil {
		return nil, f.quoteErr
	}
	return []Quote{{ID: "q1", Partner: "Test Express", PriceMinor: 1000}}, nil
}

func (f *fakeDeps) BookDelivery(context.Context, uuid.UUID, string, string) (map[string]any, error) {
	return map[string]any{"status": "booked"}, nil
}

func (f *fakeDeps) Notify(_ context.Context, _ uuid.UUID, channel, recipient, _ string, _ NotificationMeta) (string, error) {
	f.notify = append(f.notify, channel+":"+recipient)
	if f.notifyFailures > 0 {
		f.notifyFailures--
		return "", errors.New("provider temporarily unavailable")
	}
	return "msg-1", nil
}

func (f *fakeDeps) UpdateOrderStatus(_ context.Context, _ uuid.UUID, _ string, status string) error {
	f.orderSet = status
	return nil
}

func (f *fakeDeps) AddCustomerTag(context.Context, uuid.UUID, string, string, bool) error {
	return nil
}

func (f *fakeDeps) ApplyDiscount(context.Context, uuid.UUID, string, float64) error {
	return nil
}

func (f *fakeDeps) CallWebhook(context.Context, uuid.UUID, string, map[string]any) error {
	return nil
}

func paidOrder() map[string]any {
	return map[string]any{
		"id":             "11111111-1111-1111-1111-111111111111",
		"order_number":   "ORD-1",
		"customer_id":    "22222222-2222-2222-2222-222222222222",
		"customer_name":  "Ada",
		"customer_phone": "+2348000000000",
		"total_minor":    5000000,
		"payment_status": "paid",
		"zone":           "Lekki",
		"merchant_phone": "+2348099999999",
	}
}

func execContext(payment string) map[string]any {
	order := paidOrder()
	order["payment_status"] = payment
	return map[string]any{
		"business_id": uuid.NewString(),
		"event_type":  "test",
		"order":       order,
	}
}

func TestRunGraphFollowsYesBranch(t *testing.T) {
	deps := &fakeDeps{rider: &Rider{ID: uuid.New(), Name: "Bola", Phone: "+2348111"}}
	results, err := RunGraph(context.Background(), graphFixture(), execContext("paid"), deps)
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	byID := map[string]NodeResult{}
	for _, r := range results {
		byID[r.NodeID] = r
	}
	if byID["c1"].Branch != "yes" {
		t.Fatalf("expected yes branch, got %q", byID["c1"].Branch)
	}
	if _, ok := byID["d1"]; !ok {
		t.Fatal("rider node should have run")
	}
	if deps.assignCalls != 1 {
		t.Fatalf("expected one persisted delivery assignment, got %d", deps.assignCalls)
	}
	if deps.assignedRider != deps.rider.ID {
		t.Fatalf("assigned rider = %s, want %s", deps.assignedRider, deps.rider.ID)
	}
	if deps.assignedOrder.String() != paidOrder()["id"].(string) {
		t.Fatalf("assigned order = %s, want %s", deps.assignedOrder, paidOrder()["id"])
	}
	if _, ok := byID["n1"]; !ok {
		t.Fatal("merchant notification should have run")
	}
	if _, ok := byID["n2"]; ok {
		t.Fatal("No branch should not run when payment is paid")
	}
	if len(deps.notify) != 1 {
		t.Fatalf("expected one notification, got %v", deps.notify)
	}
}

func TestRunGraphFollowsNoBranch(t *testing.T) {
	deps := &fakeDeps{}
	results, err := RunGraph(context.Background(), graphFixture(), execContext("pending"), deps)
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	byID := map[string]NodeResult{}
	for _, r := range results {
		byID[r.NodeID] = r
	}
	if byID["c1"].Branch != "no" {
		t.Fatalf("expected no branch, got %q", byID["c1"].Branch)
	}
	if _, ok := byID["n2"]; !ok {
		t.Fatal("customer notification should have run")
	}
	if _, ok := byID["d1"]; ok {
		t.Fatal("rider node should not run on the No branch")
	}
}

func TestRunGraphFailsWhenNoRider(t *testing.T) {
	deps := &fakeDeps{}
	results, err := RunGraph(context.Background(), graphFixture(), execContext("paid"), deps)
	if err == nil {
		t.Fatal("expected rider failure")
	}
	var execErr *ExecutionError
	if !errors.As(err, &execErr) || execErr.Code != "NO_AVAILABLE_RIDER" {
		t.Fatalf("expected NO_AVAILABLE_RIDER, got %v", err)
	}
	last := results[len(results)-1]
	if last.Status != NodeFailed || last.NodeID != "d1" {
		t.Fatalf("expected failed rider node, got %+v", last)
	}
}

func TestRunGraphRecordsDuration(t *testing.T) {
	deps := &fakeDeps{rider: &Rider{ID: uuid.New(), Name: "Bola"}}
	results, err := RunGraph(context.Background(), graphFixture(), execContext("paid"), deps)
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	for _, r := range results {
		if r.FinishedAt.Before(r.StartedAt) || r.FinishedAt.Sub(r.StartedAt) < 0 {
			t.Fatalf("bad timing on %s", r.NodeID)
		}
		if r.StartedAt.After(time.Now().Add(time.Second)) {
			t.Fatalf("start time in the future")
		}
	}
}

func TestRunGraphOrderAmountCondition(t *testing.T) {
	g := Graph{
		Nodes: []GraphNode{
			{ID: "t", Type: "trigger_order_placed", Category: "trigger"},
			{ID: "c", Type: "condition_order_amount", Category: "condition", Config: map[string]any{"field": "total_minor", "operator": "greater_than", "value": float64(40000)}},
			{ID: "yes", Type: "action_add_tag", Category: "action", Config: map[string]any{"tag": "vip"}},
			{ID: "no", Type: "action_notify_staff", Category: "action", Config: map[string]any{"recipient": "staff-1"}},
		},
		Edges: []GraphEdge{
			{ID: "1", Source: "t", Target: "c"},
			{ID: "2", Source: "c", Target: "yes", SourceHandle: "yes"},
			{ID: "3", Source: "c", Target: "no", SourceHandle: "no"},
		},
	}
	deps := &fakeDeps{}
	results, err := RunGraph(context.Background(), g, execContext("paid"), deps)
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	byID := map[string]NodeResult{}
	for _, r := range results {
		byID[r.NodeID] = r
	}
	if _, ok := byID["yes"]; !ok {
		t.Fatal("50,000 total should satisfy greater_than 40,000")
	}
}

func TestRunGraphFromResumesAtFailedNode(t *testing.T) {
	g := Graph{
		Nodes: []GraphNode{
			{ID: "t1", Type: "trigger_order_placed", Category: "trigger"},
			{ID: "n1", Type: "action_notify_merchant", Category: "action", Config: map[string]any{"recipient": "first"}},
			{ID: "n2", Type: "action_notify_customer", Category: "action", Config: map[string]any{"recipient": "second"}},
		},
		Edges: []GraphEdge{
			{ID: "e1", Source: "t1", Target: "n1"},
			{ID: "e2", Source: "n1", Target: "n2"},
		},
	}
	deps := &fakeDeps{notifyFailures: 1}
	ctx := execContext("paid")
	ctx["execution_id"] = uuid.NewString()

	first, err := RunGraph(context.Background(), g, ctx, deps)
	if err == nil {
		t.Fatal("expected first attempt to fail at n1")
	}
	if len(first) != 2 || first[0].NodeID != "t1" || first[1].NodeID != "n1" || first[1].Status != NodeFailed {
		t.Fatalf("unexpected first attempt results: %+v", first)
	}

	resumed, err := RunGraphFrom(context.Background(), g, ctx, deps, RunOptions{
		StartAt:   "n1",
		Completed: map[string]bool{"t1": true},
	})
	if err != nil {
		t.Fatalf("resume: %v", err)
	}
	byID := map[string]NodeResult{}
	for _, r := range resumed {
		byID[r.NodeID] = r
	}
	if _, reranTrigger := byID["t1"]; reranTrigger {
		t.Fatal("resume reran the completed trigger")
	}
	if byID["n1"].Status != NodeCompleted || byID["n2"].Status != NodeCompleted {
		t.Fatalf("resume should complete n1 and n2, got %+v", resumed)
	}
}

func TestSafeDepsHasNoSideEffects(t *testing.T) {
	deps := SafeDeps{}
	if _, err := deps.Notify(context.Background(), uuid.New(), "whatsapp", "+234", "hi", NotificationMeta{}); err != nil {
		t.Fatalf("safe notify should succeed: %v", err)
	}
	if err := deps.CallWebhook(context.Background(), uuid.New(), "https://example.com", nil); err == nil {
		t.Fatal("safe webhook must be blocked")
	}
}
