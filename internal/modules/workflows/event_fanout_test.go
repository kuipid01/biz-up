package workflows

import (
	"context"
	"log/slog"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kuipid01/bizup/internal/platform/observability"
)

// One business event can match several workflows. Each match must get its own
// execution id, while every execution shares the event id and the originating
// trace persisted with the outbox row.
func TestOneEventCreatesDistinctExecutionPerWorkflow(t *testing.T) {
	db := testDB(t)
	ctx := observability.WithCorrelation(context.Background(), observability.Correlation{
		RequestID: "fanout-request",
		TraceID:   "fanout-trace",
	})
	businessID := uuid.New()
	t.Cleanup(func() { cleanup(t, db, businessID) })
	seedActiveBusiness(t, db, businessID)

	svc := NewService(NewRepository(db), nil, NewDBDeps(db, nil), slog.Default())

	for _, name := range []string{"Fan-out A", "Fan-out B"} {
		graph := Graph{
			Nodes: []GraphNode{
				{ID: "t1", Type: "trigger_order_placed", Category: "trigger", Label: "Order placed"},
				{ID: "n1", Type: "action_notify_merchant", Category: "action", Label: "Notify merchant",
					Config: map[string]any{"channel": "whatsapp", "recipient": "+2348011111111"}},
			},
			Edges: []GraphEdge{{ID: "e1", Source: "t1", Target: "n1"}},
		}
		workflow, err := svc.CreateWorkflow(ctx, businessID, nil, CreateWorkflowInput{Name: name, Graph: &graph})
		if err != nil {
			t.Fatalf("create %s: %v", name, err)
		}
		if _, _, err := svc.Publish(ctx, businessID, workflow.ID, nil); err != nil {
			t.Fatalf("publish %s: %v", name, err)
		}
	}

	order := paidOrder()
	if err := svc.EmitEvent(ctx, businessID, "order.created", map[string]any{"order": order}, "fanout-"+businessID.String()); err != nil {
		t.Fatalf("emit event: %v", err)
	}
	if _, err := svc.ProcessPendingEvents(ctx, 10); err != nil {
		t.Fatalf("process event: %v", err)
	}

	deadline := time.Now().Add(10 * time.Second)
	var executions []Execution
	for {
		list, _, err := svc.ListExecutions(ctx, businessID, uuid.Nil, "", 10, 0)
		if err != nil {
			t.Fatalf("list executions: %v", err)
		}
		executions = list
		if len(executions) == 2 || time.Now().After(deadline) {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if len(executions) != 2 {
		t.Fatalf("expected two executions, got %d", len(executions))
	}

	seen := map[uuid.UUID]bool{}
	var eventID uuid.UUID
	for _, exec := range executions {
		if seen[exec.ID] {
			t.Fatalf("execution id reused: %s", exec.ID)
		}
		seen[exec.ID] = true
		if exec.EventID == nil {
			t.Fatalf("execution %s is missing its event id", exec.ID)
		}
		if eventID == uuid.Nil {
			eventID = *exec.EventID
		} else if *exec.EventID != eventID {
			t.Fatalf("executions reference different events: %s vs %s", eventID, *exec.EventID)
		}
		if exec.CorrelationID != "fanout-trace" {
			t.Fatalf("execution %s correlation = %q, want fanout-trace", exec.ID, exec.CorrelationID)
		}
	}
}
