package workflows

import (
	"context"
	"log/slog"
	"testing"

	"github.com/google/uuid"
)

func TestPaidOrderEventAliasesProduceOneExecution(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()
	businessID := uuid.New()
	t.Cleanup(func() { cleanup(t, db, businessID) })
	seedActiveBusiness(t, db, businessID)

	svc := NewService(NewRepository(db), nil, NewDBDeps(db, nil), slog.Default())
	graph := Graph{
		Nodes: []GraphNode{
			{ID: "t1", Type: "trigger_order_paid", Category: "trigger", Label: "Order paid"},
			{ID: "n1", Type: "action_notify_merchant", Category: "action", Label: "Notify merchant",
				Config: map[string]any{"channel": "whatsapp", "recipient": "+2348099999999"}},
		},
		Edges: []GraphEdge{{ID: "e1", Source: "t1", Target: "n1"}},
	}
	workflow, err := svc.CreateWorkflow(ctx, businessID, nil, CreateWorkflowInput{
		Name: "Paid once", Graph: &graph,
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
	svc.EmitOrderEvent(ctx, businessID, "payment.successful", map[string]any{"order": order})
	svc.EmitOrderEvent(ctx, businessID, "order.paid", map[string]any{"order": order})
	if _, err := svc.ProcessPendingEvents(ctx, 50); err != nil {
		t.Fatalf("process events: %v", err)
	}

	_, total, err := svc.ListExecutions(ctx, businessID, workflow.ID, "", 10, 0)
	if err != nil {
		t.Fatalf("list executions: %v", err)
	}
	if total != 1 {
		t.Fatalf("one payment produced %d executions, want 1", total)
	}

	var events int64
	if err := db.Table("automation_events").
		Where("business_id = ? AND event_type IN ?", businessID, []string{"payment.successful", "order.paid"}).
		Count(&events).Error; err != nil {
		t.Fatalf("count payment events: %v", err)
	}
	if events != 1 {
		t.Fatalf("one payment produced %d outbox events, want 1", events)
	}
}
