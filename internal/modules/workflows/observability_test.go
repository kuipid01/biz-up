package workflows

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/kuipid01/bizup/internal/platform/observability"
)

func testLogger(t *testing.T, buffer *bytes.Buffer) *slog.Logger {
	t.Helper()
	logger, err := observability.New(observability.Options{
		Environment: "development",
		Level:       "debug",
		Writer:      buffer,
		Payloads:    observability.PayloadFull,
	})
	if err != nil {
		t.Fatalf("new logger: %v", err)
	}
	return logger
}

func TestRunGraphLogsCorrelatedStepsAndMasksContacts(t *testing.T) {
	var buffer bytes.Buffer
	logger := testLogger(t, &buffer)

	traceID := uuid.NewString()
	executionID := uuid.NewString()
	ctx := observability.WithLogger(context.Background(), logger)
	ctx = observability.WithCorrelation(ctx, observability.Correlation{
		TraceID:     traceID,
		ExecutionID: executionID,
		BusinessID:  uuid.NewString(),
	})

	graph := Graph{
		Nodes: []GraphNode{
			{ID: "t1", Type: "trigger_order_placed", Category: "trigger", Label: "Order placed"},
			{ID: "n1", Type: "action_send_whatsapp", Category: "action", Label: "Notify customer",
				Config: map[string]any{
					"template":  "Hi {customer_name}, order {order_number} is confirmed.",
					"recipient": "+2348012345678",
				}},
		},
		Edges: []GraphEdge{{ID: "e1", Source: "t1", Target: "n1"}},
	}
	deps := &fakeDeps{}
	execCtx := map[string]any{
		"business_id":  uuid.NewString(),
		"event_type":   "order.created",
		"execution_id": executionID,
		"order":        paidOrder(),
	}

	if _, err := RunGraphFrom(ctx, graph, execCtx, deps, RunOptions{Logger: observability.FromContext(ctx)}); err != nil {
		t.Fatalf("run graph: %v", err)
	}

	output := buffer.String()
	for _, want := range []string{
		`"event": "workflow.node.started"`,
		`"event": "workflow.node.completed"`,
		`"index": 1`,
		`"index": 2`,
		`"id": "n1"`,
		`"type": "action_send_whatsapp"`,
		`"execution_id": "` + executionID + `"`,
		`"trace_id": "` + traceID + `"`,
		`"event": "action.completed"`,
		`"provider_message_id": "msg-1"`,
		`"references"`,
		"\n  \"node\": {",
	} {
		if !strings.Contains(output, want) {
			t.Fatalf("log missing %q:\n%s", want, output)
		}
	}
	if strings.Contains(output, "+2348012345678") {
		t.Fatalf("raw recipient phone leaked into logs:\n%s", output)
	}
	if strings.Contains(output, "+2348000000000") {
		t.Fatalf("raw customer phone leaked into step input:\n%s", output)
	}
}

func TestRunBatchKeepsConcurrentEventCorrelation(t *testing.T) {
	var buffer bytes.Buffer
	logger := testLogger(t, &buffer)
	service := &Service{logger: logger, metrics: NewMetrics()}

	events := make([]Event, 8)
	for i := range events {
		events[i] = Event{ID: uuid.New(), BusinessID: uuid.New(), EventType: "order.created"}
	}
	process := func(ctx context.Context, event *Event, batchID string, worker int) (eventStatus, error) {
		observability.FromContext(ctx).Info("worker event processed", "worker_index", worker)
		return eventStatusProcessed, nil
	}

	summary := service.runBatch(context.Background(), events, "batch-test", 4, process)
	if summary.Processed != len(events) || summary.Failed != 0 {
		t.Fatalf("summary = %+v", summary)
	}
	for _, event := range events {
		if !strings.Contains(buffer.String(), `"event_id": "`+event.ID.String()+`"`) {
			t.Fatalf("event %s missing its correlation in logs:\n%s", event.ID, buffer.String())
		}
	}
	if !strings.Contains(buffer.String(), `"batch_id": "batch-test"`) {
		t.Fatalf("batch id missing from worker logs:\n%s", buffer.String())
	}
}

func TestRunBatchCountsOutcomes(t *testing.T) {
	var buffer bytes.Buffer
	logger := testLogger(t, &buffer)
	service := &Service{logger: logger, metrics: NewMetrics()}

	events := []Event{
		{ID: uuid.New(), BusinessID: uuid.New(), EventType: "order.created"},
		{ID: uuid.New(), BusinessID: uuid.New(), EventType: "order.created"},
		{ID: uuid.New(), BusinessID: uuid.New(), EventType: "order.created"},
		{ID: uuid.New(), BusinessID: uuid.New(), EventType: "order.created"},
	}
	type result struct {
		status eventStatus
		err    error
	}
	results := map[uuid.UUID]result{
		events[0].ID: {status: eventStatusProcessed},
		events[1].ID: {status: eventStatusNoMatch},
		events[2].ID: {status: eventStatusDuplicate},
		events[3].ID: {status: eventStatusFailed, err: errors.New("simulated database failure")},
	}
	process := func(_ context.Context, event *Event, _ string, _ int) (eventStatus, error) {
		result := results[event.ID]
		return result.status, result.err
	}

	summary := service.runBatch(context.Background(), events, "batch-counts", 2, process)
	if summary.Processed != 3 || summary.NoMatch != 1 || summary.Duplicate != 1 || summary.Failed != 1 {
		t.Fatalf("summary = %+v", summary)
	}
}
