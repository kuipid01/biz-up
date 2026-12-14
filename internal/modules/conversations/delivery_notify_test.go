package conversations

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

// notifyRepo captures the assistant message the notifier posts.
type notifyRepo struct {
	dispatchRepo
	sent []ConversationMessage
}

func (r *notifyRepo) CreateMessage(ctx context.Context, msg *ConversationMessage) error {
	r.sent = append(r.sent, *msg)
	return nil
}

// TestNotifyDeliveryStatusPostsCustomerMessage proves the automatic update:
// one server-written message with a deterministic client id, no model,
// and rider contact only while the job is moving.
func TestNotifyDeliveryStatusPostsCustomerMessage(t *testing.T) {
	bizID, convID, delID := uuid.New(), uuid.New(), uuid.New()
	repo := &notifyRepo{}
	repo.dispatchRepo.conv = &Conversation{
		ID: convID, BusinessID: bizID, Status: ConversationStatusAssistant,
		Channel: "whatsapp",
	}
	svc := &Service{repo: repo, now: time.Now, hub: NewHub()}

	err := svc.NotifyDeliveryStatus(context.Background(), bizID, convID, delID, "ORD-5", "picked_up", "Musa", "+2348000000000", "motorbike - ABC-123")
	if err != nil {
		t.Fatalf("notify: %v", err)
	}
	if len(repo.sent) != 1 {
		t.Fatalf("expected 1 automatic message, got %d", len(repo.sent))
	}
	msg := repo.sent[0]
	wantClient := "delivery-status:" + delID.String() + ":picked_up"
	if msg.ClientID != wantClient {
		t.Fatalf("client id = %q, want %q", msg.ClientID, wantClient)
	}
	for _, want := range []string{"ORD-5", "picked up", "Musa", "+2348000000000"} {
		if !strings.Contains(msg.Text, want) {
			t.Fatalf("message missing %q: %s", want, msg.Text)
		}
	}

	// After delivery the rider's phone must not be repeated.
	repo.sent = nil
	err = svc.NotifyDeliveryStatus(context.Background(), bizID, convID, delID, "ORD-5", "delivered", "Musa", "+2348000000000", "motorbike - ABC-123")
	if err != nil {
		t.Fatalf("notify delivered: %v", err)
	}
	if len(repo.sent) != 1 || strings.Contains(repo.sent[0].Text, "+2348000000000") || strings.Contains(repo.sent[0].Text, "Musa") {
		t.Fatalf("delivered message must hide rider contact, got: %#v", repo.sent)
	}
}

// TestNotifyDeliveryStatusSkipsMerchantConversation proves a merchant-held
// conversation gets no automatic assistant message.
func TestNotifyDeliveryStatusSkipsMerchantConversation(t *testing.T) {
	bizID, convID, delID := uuid.New(), uuid.New(), uuid.New()
	repo := &notifyRepo{}
	repo.dispatchRepo.conv = &Conversation{
		ID: convID, BusinessID: bizID, Status: ConversationStatusYou, Channel: "whatsapp",
	}
	svc := &Service{repo: repo, now: time.Now, hub: NewHub()}

	if err := svc.NotifyDeliveryStatus(context.Background(), bizID, convID, delID, "ORD-5", "assigned", "Musa", "+2348000000000", ""); err != nil {
		t.Fatalf("notify: %v", err)
	}
	if len(repo.sent) != 0 {
		t.Fatalf("merchant-held conversation must stay silent, got %d messages", len(repo.sent))
	}
}

// TestDeliveryStatusTextSilentStates checks states with no customer wording.
func TestDeliveryStatusTextSilentStates(t *testing.T) {
	for _, status := range []string{"accepted", "arrived", "unassigned", ""} {
		if text := deliveryStatusText("ORD-1", status, "Musa", "+123", "bike"); text != "" {
			t.Fatalf("status %q must be silent, got: %s", status, text)
		}
	}
}
