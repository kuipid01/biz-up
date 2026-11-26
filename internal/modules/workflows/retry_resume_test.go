package workflows

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"testing"

	"github.com/google/uuid"

	"github.com/kuipid01/bizup/internal/database/models"
)

type failingNotifier struct {
	calls    int
	failOn   int
	messages []string
}

func (n *failingNotifier) Send(_ context.Context, _ uuid.UUID, channel, recipient, _ string) (string, error) {
	n.calls++
	if n.calls == n.failOn {
		return "", errors.New("provider temporarily unavailable")
	}
	id := fmt.Sprintf("msg-%d", n.calls)
	n.messages = append(n.messages, channel+":"+recipient+":"+id)
	return id, nil
}

func TestRetryResumesAtFailedNodeAndDoesNotResend(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()
	businessID := uuid.New()
	t.Cleanup(func() { cleanup(t, db, businessID) })

	notifier := &failingNotifier{failOn: 2}
	deps := NewDBDeps(db, notifier)
	svc := NewService(NewRepository(db), nil, deps, slog.Default())

	graph := Graph{
		Nodes: []GraphNode{
			{ID: "t1", Type: "trigger_order_paid", Category: "trigger", Label: "Order paid"},
			{ID: "n1", Type: "action_notify_merchant", Category: "action", Label: "Notify merchant",
				Config: map[string]any{"channel": "whatsapp", "recipient": "+2348000000001"}},
			{ID: "n2", Type: "action_notify_customer", Category: "action", Label: "Notify customer",
				Config: map[string]any{"channel": "whatsapp", "recipient": "+2348000000002"}},
		},
		Edges: []GraphEdge{
			{ID: "e1", Source: "t1", Target: "n1"},
			{ID: "e2", Source: "n1", Target: "n2"},
		},
	}
	workflow, err := svc.CreateWorkflow(ctx, businessID, nil, CreateWorkflowInput{
		Name: "Retry resumes", Graph: &graph,
	})
	if err != nil {
		t.Fatalf("create workflow: %v", err)
	}
	if _, res, err := svc.Publish(ctx, businessID, workflow.ID, nil); err != nil {
		t.Fatalf("publish workflow: %v", err)
	} else if !res.Valid {
		t.Fatalf("workflow should be valid: %+v", res.Errors)
	}

	order := paidOrder()
	order["id"] = uuid.NewString()
	execCtx, _ := json.Marshal(map[string]any{
		"business_id": businessID.String(), "event_type": "order.paid", "order": order,
	})
	execution := &Execution{
		BusinessID: businessID, WorkflowID: workflow.ID, WorkflowVersion: 1,
		TriggerType: "order.paid", Status: ExecutionQueued, Mode: "live",
		Context: models.JSONB(execCtx), CorrelationID: uuid.NewString(),
	}
	if created, err := svc.repo.CreateExecutionIfAbsent(ctx, execution); err != nil || !created {
		t.Fatalf("create execution: %v, created=%v", err, created)
	}
	// Drive the live execution directly: the shared dev database may have a
	// dispatcher polling the outbox, which would claim an emitted event first.
	svc.runExecution(ctx, execution, graph, deps, "live")
	if notifier.calls != 2 {
		t.Fatalf("first attempt made %d sends, want 2", notifier.calls)
	}

	list, _, err := svc.ListExecutions(ctx, businessID, workflow.ID, "", 10, 0)
	if err != nil || len(list) != 1 {
		t.Fatalf("list executions: %v, %d rows", err, len(list))
	}
	first, err := svc.GetExecution(ctx, businessID, list[0].ID)
	if err != nil {
		t.Fatalf("get execution: %v", err)
	}
	if first.Status != ExecutionFailed {
		t.Fatalf("first execution status = %s, want failed", first.Status)
	}
	firstRuns := map[string]NodeStatus{}
	for _, run := range first.NodeRuns {
		firstRuns[run.NodeID] = run.Status
	}
	if firstRuns["t1"] != NodeCompleted || firstRuns["n1"] != NodeCompleted || firstRuns["n2"] != NodeFailed {
		t.Fatalf("unexpected first node runs: %+v", firstRuns)
	}

	// Reusing the completed node's key must return the stored message id
	// without calling the provider again.
	messageID, err := deps.Notify(ctx, businessID, "whatsapp", "+2348000000001", "duplicate",
		NotificationMeta{
			ExecutionID:    first.ID,
			NodeID:         "n1",
			IdempotencyKey: "notify:" + first.ID.String() + ":n1",
		})
	if err != nil {
		t.Fatalf("repeat notification: %v", err)
	}
	if messageID != "msg-1" {
		t.Fatalf("repeat notification id = %q, want stored msg-1", messageID)
	}
	if notifier.calls != 2 {
		t.Fatalf("completed notification was resent: %d sends", notifier.calls)
	}

	retried, err := svc.Retry(ctx, businessID, first.ID)
	if err != nil {
		t.Fatalf("retry: %v", err)
	}
	if retried.Status != ExecutionCompleted || retried.Error != "" {
		t.Fatalf("retried execution = %s error %q", retried.Status, retried.Error)
	}
	if notifier.calls != 3 {
		t.Fatalf("retry made %d total sends, want 3", notifier.calls)
	}

	latestRuns := map[string]int{}
	for _, run := range retried.NodeRuns {
		latestRuns[run.NodeID]++
		if run.Status != NodeCompleted {
			t.Fatalf("node %s status = %s, want completed", run.NodeID, run.Status)
		}
	}
	if latestRuns["t1"] != 1 || latestRuns["n1"] != 1 || latestRuns["n2"] != 1 {
		t.Fatalf("retry did not keep one run per node: %+v", latestRuns)
	}

	var deliveries []NotificationDelivery
	if err := db.Where("execution_id = ?", first.ID).Order("node_id").Find(&deliveries).Error; err != nil {
		t.Fatalf("load deliveries: %v", err)
	}
	if len(deliveries) != 2 {
		t.Fatalf("got %d ledger rows, want 2: %+v", len(deliveries), deliveries)
	}
	for _, delivery := range deliveries {
		if delivery.Status != NotificationDeliverySent {
			t.Fatalf("delivery %s status = %s, want sent", delivery.NodeID, delivery.Status)
		}
		if delivery.ProviderMessageID == "" {
			t.Fatalf("delivery %s has no provider message id", delivery.NodeID)
		}
	}
}
