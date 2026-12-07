package workflows

import (
	"context"
	"testing"

	"github.com/google/uuid"
)

func TestAddAndSetEventObserver(t *testing.T) {
	svc := NewService(nil, nil, SafeDeps{}, nil)

	var calls []string
	svc.SetEventObserver(func(_ context.Context, _ uuid.UUID, eventType string, _ map[string]any) {
		calls = append(calls, "first:"+eventType)
	})
	svc.AddEventObserver(func(_ context.Context, _ uuid.UUID, eventType string, _ map[string]any) {
		calls = append(calls, "second:"+eventType)
	})

	if len(svc.eventObservers) != 2 {
		t.Fatalf("expected 2 observers, got %d", len(svc.eventObservers))
	}

	for _, fn := range svc.eventObservers {
		fn(context.Background(), uuid.New(), "message.received", map[string]any{"workflows_matched": 0})
	}
	if len(calls) != 2 || calls[0] != "first:message.received" || calls[1] != "second:message.received" {
		t.Fatalf("unexpected observer calls: %#v", calls)
	}

	svc.SetEventObserver(nil)
	if len(svc.eventObservers) != 0 {
		t.Fatalf("expected SetEventObserver(nil) to clear observers, got %d", len(svc.eventObservers))
	}
}
