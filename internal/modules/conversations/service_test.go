package conversations

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kuipid01/bizup/internal/database/models"
	"github.com/kuipid01/bizup/internal/modules/customers"
	"github.com/kuipid01/bizup/internal/modules/integrations/whatsapp"
)

type mockConversationRepo struct {
	conversations map[uuid.UUID]*Conversation
	messages      map[uuid.UUID][]*ConversationMessage
}

func newMockConversationRepo() *mockConversationRepo {
	return &mockConversationRepo{
		conversations: make(map[uuid.UUID]*Conversation),
		messages:      make(map[uuid.UUID][]*ConversationMessage),
	}
}

func (m *mockConversationRepo) CreateConversation(ctx context.Context, conv *Conversation) error {
	if conv.ID == uuid.Nil {
		conv.ID = uuid.New()
	}
	m.conversations[conv.ID] = conv
	return nil
}

func (m *mockConversationRepo) GetConversationByID(ctx context.Context, businessID, convID uuid.UUID) (*Conversation, error) {
	c, ok := m.conversations[convID]
	if !ok || c.BusinessID != businessID {
		return nil, nil
	}
	return c, nil
}

func (m *mockConversationRepo) FindOpenForCustomer(ctx context.Context, businessID, customerID uuid.UUID, channel string) (*Conversation, error) {
	for _, c := range m.conversations {
		if c.BusinessID == businessID && c.CustomerID != nil && *c.CustomerID == customerID && c.Channel == channel && c.Status != ConversationStatusClosed {
			return c, nil
		}
	}
	return nil, nil
}

func (m *mockConversationRepo) ListConversations(ctx context.Context, businessID uuid.UUID, filter ConversationFilter) ([]ConversationListItem, int64, ConversationCounts, error) {
	var items []ConversationListItem
	for _, c := range m.conversations {
		if c.BusinessID == businessID {
			items = append(items, ConversationListItem{
				ID:              c.ID,
				BusinessID:      c.BusinessID,
				CustomerID:      c.CustomerID,
				Customer:        c.Customer,
				Channel:         c.Channel,
				Status:          c.Status,
				LastMessageText: c.LastMessageText,
				UnreadCount:     c.UnreadCount,
			})
		}
	}
	return items, int64(len(items)), ConversationCounts{All: int64(len(items))}, nil
}

func (m *mockConversationRepo) UpdateConversation(ctx context.Context, conv *Conversation) error {
	m.conversations[conv.ID] = conv
	return nil
}

func (m *mockConversationRepo) CreateMessage(ctx context.Context, msg *ConversationMessage) error {
	if msg.ID == uuid.Nil {
		msg.ID = uuid.New()
	}
	m.messages[msg.ConversationID] = append(m.messages[msg.ConversationID], msg)
	return nil
}

func (m *mockConversationRepo) ListMessages(ctx context.Context, conversationID uuid.UUID, limit, offset int) ([]ConversationMessage, error) {
	var result []ConversationMessage
	for _, msg := range m.messages[conversationID] {
		result = append(result, *msg)
	}
	return result, nil
}

func (m *mockConversationRepo) MarkAsRead(ctx context.Context, businessID, convID uuid.UUID) error {
	if c, ok := m.conversations[convID]; ok && c.BusinessID == businessID {
		c.UnreadCount = 0
	}
	return nil
}

type mockCustomerFinder struct {
	customers map[string]*customers.Customer
}

func (f *mockCustomerFinder) FindOrCreateByPhone(ctx context.Context, businessID uuid.UUID, phone string) (*customers.Customer, error) {
	if c, ok := f.customers[phone]; ok {
		return c, nil
	}
	cust := &customers.Customer{
		ID:         uuid.New(),
		BusinessID: businessID,
		Phone:      &phone,
		FirstName:  "WhatsApp",
		LastName:   "Lead",
	}
	f.customers[phone] = cust
	return cust, nil
}

type mockWhatsAppSender struct {
	sent []whatsapp.SendMessageRequest
}

func (s *mockWhatsAppSender) SendMessage(ctx context.Context, req whatsapp.SendMessageRequest) (*models.ChannelMessageDelivery, error) {
	s.sent = append(s.sent, req)
	return &models.ChannelMessageDelivery{
		ID:                uuid.New(),
		ConnectionID:      req.ConnectionID,
		ProviderMessageID: "SM_OUTBOUND_123",
		Status:            models.ChannelMessageDeliveryStatusSent,
	}, nil
}

func TestHandleInboundWhatsApp(t *testing.T) {
	repo := newMockConversationRepo()
	finder := &mockCustomerFinder{customers: make(map[string]*customers.Customer)}
	sender := &mockWhatsAppSender{}
	svc := NewService(repo, finder, sender)
	svc.now = func() time.Time { return time.Date(2026, 11, 9, 12, 0, 0, 0, time.UTC) }

	businessID := uuid.New()
	connID := uuid.New()

	// 1. First inbound message
	msg1, err := svc.HandleInboundWhatsApp(
		context.Background(),
		businessID,
		&connID,
		"+2348011223344",
		"Hello! How much is the blue gown?",
		"",
		"",
		"SM_INBOUND_001",
	)
	if err != nil {
		t.Fatalf("first inbound error: %v", err)
	}

	if msg1.Text != "Hello! How much is the blue gown?" {
		t.Errorf("unexpected text: %s", msg1.Text)
	}
	if msg1.SenderRole != SenderRoleCustomer {
		t.Errorf("expected sender role customer, got %s", msg1.SenderRole)
	}

	// Verify conversation created
	conv := repo.conversations[msg1.ConversationID]
	if conv == nil {
		t.Fatalf("conversation not created in repo")
	}
	if conv.Status != ConversationStatusAssistant {
		t.Errorf("expected initial status assistant, got %s", conv.Status)
	}
	if conv.UnreadCount != 1 {
		t.Errorf("expected unread count 1, got %d", conv.UnreadCount)
	}

	// 2. Second inbound message from same sender should append to same conversation
	msg2, err := svc.HandleInboundWhatsApp(
		context.Background(),
		businessID,
		&connID,
		"+2348011223344",
		"Also do you deliver to Ikeja?",
		"",
		"",
		"SM_INBOUND_002",
	)
	if err != nil {
		t.Fatalf("second inbound error: %v", err)
	}

	if msg2.ConversationID != msg1.ConversationID {
		t.Errorf("expected same conversation ID %s, got %s", msg1.ConversationID, msg2.ConversationID)
	}
	if conv.UnreadCount != 2 {
		t.Errorf("expected unread count 2, got %d", conv.UnreadCount)
	}
	if conv.LastMessageText != "Also do you deliver to Ikeja?" {
		t.Errorf("expected last message text updated, got %s", conv.LastMessageText)
	}
}

func TestSendMerchantReply(t *testing.T) {
	repo := newMockConversationRepo()
	custPhone := "+2348011223344"
	finder := &mockCustomerFinder{customers: map[string]*customers.Customer{
		custPhone: {ID: uuid.New(), Phone: &custPhone},
	}}
	sender := &mockWhatsAppSender{}
	svc := NewService(repo, finder, sender)

	businessID := uuid.New()
	connID := uuid.New()
	cust, _ := finder.FindOrCreateByPhone(context.Background(), businessID, custPhone)

	conv := &Conversation{
		ID:                  uuid.New(),
		BusinessID:          businessID,
		CustomerID:          &cust.ID,
		Customer:            cust,
		Channel:             "whatsapp",
		ChannelConnectionID: &connID,
		Status:              ConversationStatusAssistant,
	}
	_ = repo.CreateConversation(context.Background(), conv)

	reply, err := svc.SendMerchantReply(context.Background(), businessID, conv.ID, SendMessageDTO{
		Text: "Yes, delivery to Ikeja is 2,500 NGN!",
	})
	if err != nil {
		t.Fatalf("send merchant reply error: %v", err)
	}

	if reply.Text != "Yes, delivery to Ikeja is 2,500 NGN!" {
		t.Errorf("unexpected reply text: %s", reply.Text)
	}
	if reply.SenderRole != SenderRoleYou {
		t.Errorf("expected sender role you, got %s", reply.SenderRole)
	}

	// Verify conversation switched to human merchant takeover (Status = "you")
	if conv.Status != ConversationStatusYou {
		t.Errorf("expected status 'you' after merchant reply, got %s", conv.Status)
	}

	// Verify outbound WhatsApp message dispatched
	if len(sender.sent) != 1 {
		t.Fatalf("expected 1 sent message via WhatsApp sender, got %d", len(sender.sent))
	}
	if sender.sent[0].Recipient != custPhone {
		t.Errorf("expected recipient %s, got %s", custPhone, sender.sent[0].Recipient)
	}
}

func TestUpdateStatusAndMarkAsRead(t *testing.T) {
	repo := newMockConversationRepo()
	svc := NewService(repo, nil, nil)

	businessID := uuid.New()
	conv := &Conversation{
		ID:          uuid.New(),
		BusinessID:  businessID,
		Status:      ConversationStatusAssistant,
		UnreadCount: 5,
	}
	_ = repo.CreateConversation(context.Background(), conv)

	// Update status
	updated, err := svc.UpdateStatus(context.Background(), businessID, conv.ID, UpdateConversationStatusDTO{
		Status:         ConversationStatusNeedsHuman,
		HandoverReason: "customer asked for custom size",
	})
	if err != nil {
		t.Fatalf("update status error: %v", err)
	}
	if updated.Status != ConversationStatusNeedsHuman {
		t.Errorf("expected status needs_human, got %s", updated.Status)
	}

	// Mark as read
	if err := svc.MarkAsRead(context.Background(), businessID, conv.ID); err != nil {
		t.Fatalf("mark as read error: %v", err)
	}
	if conv.UnreadCount != 0 {
		t.Errorf("expected unread count 0, got %d", conv.UnreadCount)
	}
}

