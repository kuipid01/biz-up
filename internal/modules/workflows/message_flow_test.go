package workflows

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

type recordedSend struct {
	businessID uuid.UUID
	channel    string
	recipient  string
	text       string
}

type recordingNotifier struct {
	sends []recordedSend
}

func (n *recordingNotifier) Send(_ context.Context, businessID uuid.UUID, channel, recipient, text string) (string, error) {
	n.sends = append(n.sends, recordedSend{businessID: businessID, channel: channel, recipient: recipient, text: text})
	return fmt.Sprintf("wa-test-%d", len(n.sends)), nil
}

// TestInboundMessageFlowBranchesOnReply covers the conversational delivery flow:
// a trigger_message_received start, a keyword condition for the first question,
// and a second keyword condition for the customer's menu choice.
func TestInboundMessageFlowBranchesOnReply(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()
	businessID := uuid.New()
	customerID := uuid.New()
	phone := "+2348012345678"
	t.Cleanup(func() {
		cleanup(t, db, businessID)
		db.Exec("DELETE FROM customers WHERE business_id = ?", businessID)
		db.Exec("DELETE FROM businesses WHERE id = ?", businessID)
	})

	if err := db.Exec(`
		INSERT INTO businesses (id, name, business_type, country, currency, status)
		VALUES (?, 'Message flow test', 'retail', 'NG', 'NGN', 'active')`, businessID).Error; err != nil {
		t.Fatalf("insert business: %v", err)
	}
	if err := db.Exec(`
		INSERT INTO customers (id, business_id, first_name, last_name, phone, status)
		VALUES (?, ?, 'Ada', 'Obi', ?, 'active')`,
		customerID, businessID, phone).Error; err != nil {
		t.Fatalf("insert customer: %v", err)
	}

	notifier := &recordingNotifier{}
	svc := NewService(NewRepository(db), nil, NewDBDeps(db, notifier), slog.Default())

	graph := Graph{
		Nodes: []GraphNode{
			{ID: "t1", Type: "trigger_message_received", Category: "trigger", Label: "WhatsApp message received"},
			{ID: "c1", Type: "condition_message_contains", Category: "condition", Label: "Message contains",
				Config: map[string]any{"value": "delivery"}},
			{ID: "n1", Type: "action_notify_customer", Category: "action", Label: "Send delivery options",
				Config: map[string]any{"channel": "whatsapp", "template": "Hi {customer_name}, delivery options: 1 Bike NGN 1,500 2 Pickup free."}},
			{ID: "c2", Type: "condition_message_contains", Category: "condition", Label: "Message contains",
				Config: map[string]any{"value": "1"}},
			{ID: "n2", Type: "action_notify_customer", Category: "action", Label: "Confirm bike",
				Config: map[string]any{"channel": "whatsapp", "template": "Bike delivery selected, {customer_name}. A rider will call you."}},
			{ID: "n3", Type: "action_notify_customer", Category: "action", Label: "Ask again",
				Config: map[string]any{"channel": "whatsapp", "template": "Reply 1 for bike delivery or 2 for pickup."}},
		},
		Edges: []GraphEdge{
			{ID: "e1", Source: "t1", Target: "c1"},
			{ID: "e2", Source: "c1", Target: "n1", SourceHandle: "yes"},
			{ID: "e3", Source: "c1", Target: "c2", SourceHandle: "no"},
			{ID: "e4", Source: "c2", Target: "n2", SourceHandle: "yes"},
			{ID: "e5", Source: "c2", Target: "n3", SourceHandle: "no"},
		},
	}
	workflow, err := svc.CreateWorkflow(ctx, businessID, nil, CreateWorkflowInput{
		Name: "WhatsApp order intake", Graph: &graph,
	})
	if err != nil {
		t.Fatalf("create workflow: %v", err)
	}
	if _, res, err := svc.Publish(ctx, businessID, workflow.ID, nil); err != nil {
		t.Fatalf("publish workflow: %v", err)
	} else if !res.Valid {
		t.Fatalf("workflow should be valid: %+v", res.Errors)
	}

	executions := func() []Execution {
		list, total, err := svc.ListExecutions(ctx, businessID, workflow.ID, "", 20, 0)
		if err != nil {
			t.Fatalf("list executions: %v", err)
		}
		if int(total) != len(list) {
			t.Fatalf("execution total %d does not match %d rows", total, len(list))
		}
		return list
	}

	// The outbox is shared with a running API dispatcher and any leftover test
	// events, so drain it until this business has the expected runs.
	waitForExecutions := func(want int) []Execution {
		deadline := time.Now().Add(10 * time.Second)
		for {
			if _, err := svc.ProcessPendingEvents(ctx, 500); err != nil {
				t.Fatalf("process events: %v", err)
			}
			list := executions()
			if len(list) >= want {
				finished := true
				for i := range list {
					exec, err := svc.GetExecution(ctx, businessID, list[i].ID)
					if err != nil || (exec.Status != ExecutionCompleted && exec.Status != ExecutionFailed) {
						finished = false
						break
					}
				}
				if finished {
					return list
				}
			}
			if time.Now().After(deadline) {
				return list
			}
			time.Sleep(100 * time.Millisecond)
		}
	}

	// Turn 1: the customer asks for delivery, so the options are sent.
	svc.EmitMessageReceived(ctx, businessID, map[string]any{
		"text": "Do you offer delivery to Lekki?", "from": phone, "provider_message_id": "msg-1",
	})
	list := waitForExecutions(1)
	if len(list) != 1 {
		var ev struct {
			Status    string
			Attempts  int
			LastError string
		}
		db.Raw("SELECT status, attempts, COALESCE(last_error, '') AS last_error FROM automation_events WHERE business_id = ? AND event_type = 'message.received'", businessID).Scan(&ev)
		var execs int64
		db.Table("automation_executions").Where("business_id = ?", businessID).Count(&execs)
		t.Fatalf("expected one execution, got %d (event=%+v executions=%d)", len(list), ev, execs)
	}
	exec, err := svc.GetExecution(ctx, businessID, list[0].ID)
	if err != nil {
		t.Fatalf("get execution: %v", err)
	}
	if exec.Status != ExecutionCompleted {
		t.Fatalf("execution = %s: %s", exec.Status, exec.Error)
	}
	if len(notifier.sends) != 1 {
		t.Fatalf("expected one reply, got %d", len(notifier.sends))
	}
	first := notifier.sends[0]
	if first.recipient != phone {
		t.Errorf("reply recipient = %q, want the sender %q", first.recipient, phone)
	}
	if !strings.Contains(first.text, "Ada") || !strings.Contains(first.text, "options") {
		t.Errorf("reply = %q, want the enriched delivery options", first.text)
	}
	if !hasNodeRun(exec, "n1") || hasNodeRun(exec, "n2") || hasNodeRun(exec, "n3") {
		t.Errorf("only the options branch should run: %+v", exec.NodeRuns)
	}
	if text := nodeOutput(exec, "t1")["message_text"]; text != "Do you offer delivery to Lekki?" {
		t.Errorf("trigger message_text = %v", text)
	}

	// Turn 2: the customer picks option 1, so a different branch answers.
	svc.EmitMessageReceived(ctx, businessID, map[string]any{
		"text": "1", "from": phone, "provider_message_id": "msg-2",
	})
	if list := waitForExecutions(2); len(list) != 2 {
		t.Fatalf("expected two executions, got %d", len(list))
	}
	if len(notifier.sends) != 2 {
		t.Fatalf("expected two replies, got %d", len(notifier.sends))
	}
	if got := notifier.sends[1].text; !strings.Contains(got, "Bike delivery selected") {
		t.Errorf("second reply = %q, want the selection confirmation", got)
	}

	// A provider retry of the same message must not send the reply twice.
	svc.EmitMessageReceived(ctx, businessID, map[string]any{
		"text": "1", "from": phone, "provider_message_id": "msg-2",
	})
	if _, err := svc.ProcessPendingEvents(ctx, 500); err != nil {
		t.Fatalf("process retried event: %v", err)
	}
	if list := executions(); len(list) != 2 {
		t.Fatalf("duplicate message created another execution: %d", len(list))
	}
	if len(notifier.sends) != 2 {
		t.Fatalf("duplicate message sent another reply: %d", len(notifier.sends))
	}
}

func hasNodeRun(exec *Execution, nodeID string) bool {
	for _, run := range exec.NodeRuns {
		if run.NodeID == nodeID {
			return true
		}
	}
	return false
}

func nodeOutput(exec *Execution, nodeID string) map[string]any {
	for _, run := range exec.NodeRuns {
		if run.NodeID != nodeID {
			continue
		}
		out := map[string]any{}
		if len(run.Output) > 0 {
			if err := json.Unmarshal(run.Output, &out); err != nil {
				return map[string]any{}
			}
		}
		return out
	}
	return map[string]any{}
}
