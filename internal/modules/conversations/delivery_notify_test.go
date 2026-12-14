package conversations

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kuipid01/bizup/internal/database/models"
	"github.com/kuipid01/bizup/internal/modules/customers"
	"github.com/kuipid01/bizup/internal/modules/integrations/whatsapp"
)

// notifyRepo captures the assistant message the notifier posts.
type notifyRepo struct {
	dispatchRepo
	sent     []*ConversationMessage
	byClient map[string]*ConversationMessage
}

func (r *notifyRepo) CreateMessage(ctx context.Context, msg *ConversationMessage) error {
	if msg.ID == uuid.Nil {
		msg.ID = uuid.New()
	}
	r.sent = append(r.sent, msg)
	if r.byClient == nil {
		r.byClient = map[string]*ConversationMessage{}
	}
	if msg.ClientID != "" {
		r.byClient[msg.ClientID] = msg
	}
	return nil
}

func (r *notifyRepo) FindMessageByClientID(ctx context.Context, conversationID uuid.UUID, clientID string) (*ConversationMessage, error) {
	if msg, ok := r.byClient[clientID]; ok && msg.ConversationID == conversationID {
		return msg, nil
	}
	return nil, nil
}

func (r *notifyRepo) UpdateMessage(ctx context.Context, msg *ConversationMessage) error {
	for _, existing := range r.sent {
		if existing.ID == msg.ID {
			existing.Status = msg.Status
			existing.ProviderMessageID = msg.ProviderMessageID
			return nil
		}
	}
	return nil
}

// TestNotifyDeliveryStatusPostsCustomerMessage proves the automatic update:
// one server-written message with a deterministic client id, no model,
// and rider contact only while the job is moving.
func TestNotifyDeliveryStatusPostsCustomerMessage(t *testing.T) {
	bizID, convID, delID, orderID := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	repo := &notifyRepo{}
	repo.dispatchRepo.conv = &Conversation{
		ID: convID, BusinessID: bizID, Status: ConversationStatusAssistant,
		Channel: "web",
	}
	svc := &Service{repo: repo, now: time.Now, hub: NewHub(), orderLinkSecret: "test-secret-test-secret-test-secret"}

	err := svc.NotifyDeliveryStatus(context.Background(), bizID, convID, delID, orderID, "ORD-5", "picked_up", "Musa", "+2348000000000", "motorbike - ABC-123")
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
	for _, want := range []string{"ORD-5", "picked up", "Musa", "+2348000000000", "/order/v1."} {
		if !strings.Contains(msg.Text, want) {
			t.Fatalf("message missing %q: %s", want, msg.Text)
		}
	}

	// After delivery the rider's phone must not be repeated.
	repo.sent = nil
	repo.byClient = map[string]*ConversationMessage{}
	err = svc.NotifyDeliveryStatus(context.Background(), bizID, convID, delID, orderID, "ORD-5", "delivered", "Musa", "+2348000000000", "motorbike - ABC-123")
	if err != nil {
		t.Fatalf("notify delivered: %v", err)
	}
	if len(repo.sent) != 1 || strings.Contains(repo.sent[0].Text, "+2348000000000") || strings.Contains(repo.sent[0].Text, "Musa") {
		t.Fatalf("delivered message must hide rider contact, got: %#v", repo.sent)
	}
}

// TestNotifyDeliveryStatusRedeliveryAfterFailedSend proves the idempotency
// fix: the first attempt fails at the provider, a redelivery of the same
// status sends the same saved message on the next try, and a third call
// does not send it a second time.
func TestNotifyDeliveryStatusRedeliveryAfterFailedSend(t *testing.T) {
	bizID, convID, delID, orderID := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	connID := uuid.New()
	phone := "+2348011112222"
	repo := &notifyRepo{}
	repo.dispatchRepo.conv = &Conversation{
		ID: convID, BusinessID: bizID, Status: ConversationStatusAssistant,
		Channel: "whatsapp", ChannelConnectionID: &connID,
		Customer: &customers.Customer{ID: uuid.New(), BusinessID: bizID, Phone: &phone},
	}
	repo.byClient = map[string]*ConversationMessage{}
	sender := &flakySender{}
	svc := &Service{repo: repo, whatsappSender: sender, now: time.Now, hub: NewHub()}
	ctx := context.Background()
	args := func() (uuid.UUID, uuid.UUID, uuid.UUID, uuid.UUID, string, string, string, string, string) {
		return bizID, convID, delID, orderID, "ORD-9", "in_transit", "Musa", "+2348000000000", "motorbike - ABC-123"
	}
	b, c, d, oid, number, status, name, riderPhone, vehicle := args()

	// First attempt: provider fails. The caller gets the error and the saved
	// row is left failed, not claimed as sent.
	if err := svc.NotifyDeliveryStatus(ctx, b, c, d, oid, number, status, name, riderPhone, vehicle); err == nil {
		t.Fatal("first attempt must report the provider failure")
	}
	if len(repo.sent) != 1 || repo.sent[0].Status != "failed" {
		t.Fatalf("first attempt must leave one failed row, got %#v", repo.sent)
	}
	if len(sender.calls) != 1 {
		t.Fatalf("provider calls = %d, want 1", len(sender.calls))
	}

	// Redelivery: the same status is delivered again. It must send the
	// customer the message now, reusing the saved row and its text.
	if err := svc.NotifyDeliveryStatus(ctx, b, c, d, oid, number, status, name, riderPhone, vehicle); err != nil {
		t.Fatalf("redelivery must succeed: %v", err)
	}
	if len(sender.calls) != 2 {
		t.Fatalf("redelivery must call the provider again, calls = %d", len(sender.calls))
	}
	if len(repo.sent) != 1 {
		t.Fatalf("redelivery must reuse the saved row, got %d rows", len(repo.sent))
	}
	if repo.sent[0].Status == "failed" || repo.sent[0].ProviderMessageID == "" {
		t.Fatalf("redelivered row must carry the provider result: %#v", repo.sent[0])
	}

	// Third call: the customer already has it. No new send.
	if err := svc.NotifyDeliveryStatus(ctx, b, c, d, oid, number, status, name, riderPhone, vehicle); err != nil {
		t.Fatalf("third call: %v", err)
	}
	if len(sender.calls) != 2 {
		t.Fatalf("third call must not send again, calls = %d", len(sender.calls))
	}
}

// flakySender fails its first call and succeeds after that.
type flakySender struct {
	calls    []whatsapp.SendMessageRequest
	failures int
}

func (s *flakySender) SendMessage(ctx context.Context, req whatsapp.SendMessageRequest) (*models.ChannelMessageDelivery, error) {
	s.calls = append(s.calls, req)
	if s.failures < 1 {
		s.failures++
		return nil, errors.New("provider unavailable")
	}
	return &models.ChannelMessageDelivery{
		ID: uuid.New(), ConnectionID: req.ConnectionID,
		ProviderMessageID: "SM_RETRY_1", Status: models.ChannelMessageDeliveryStatusSent,
	}, nil
}

// TestNotifyDeliveryStatusSkipsMerchantConversation proves a merchant-held
// conversation gets no automatic assistant message.
func TestNotifyDeliveryStatusSkipsMerchantConversation(t *testing.T) {
	bizID, convID, delID, orderID := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	repo := &notifyRepo{}
	repo.dispatchRepo.conv = &Conversation{
		ID: convID, BusinessID: bizID, Status: ConversationStatusYou, Channel: "whatsapp",
	}
	svc := &Service{repo: repo, now: time.Now, hub: NewHub()}

	if err := svc.NotifyDeliveryStatus(context.Background(), bizID, convID, delID, orderID, "ORD-5", "assigned", "Musa", "+2348000000000", ""); err != nil {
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
