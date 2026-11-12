package workflows

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
)

type fakeDeps struct {
	rider    *Rider
	notify   []string
	orderSet string
	quoteErr error
}

func (f *fakeDeps) FindRider(_ context.Context, _ uuid.UUID, _ string) (*Rider, error) {
	if f.rider == nil {
		return nil, errors.New("no rider")
	}
	return f.rider, nil
}

func (f *fakeDeps) RequestQuote(context.Context, uuid.UUID, string, int64) ([]Quote, error) {
	if f.quoteErr != nil {
		return nil, f.quoteErr
	}
	return []Quote{{ID: "q1", Partner: "Test Express", PriceMinor: 1000}}, nil
}

func (f *fakeDeps) BookDelivery(context.Context, uuid.UUID, string) (map[string]any, error) {
	return map[string]any{"status": "booked"}, nil
}

func (f *fakeDeps) Notify(_ context.Context, _ uuid.UUID, channel, recipient, _ string) (string, error) {
	f.notify = append(f.notify, channel+":"+recipient)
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

func TestSafeDepsHasNoSideEffects(t *testing.T) {
	deps := SafeDeps{}
	if _, err := deps.Notify(context.Background(), uuid.New(), "whatsapp", "+234", "hi"); err != nil {
		t.Fatalf("safe notify should succeed: %v", err)
	}
	if err := deps.CallWebhook(context.Background(), uuid.New(), "https://example.com", nil); err == nil {
		t.Fatal("safe webhook must be blocked")
	}
}
