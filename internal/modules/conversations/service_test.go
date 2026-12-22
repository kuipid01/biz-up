package conversations

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"github.com/kuipid01/bizup/internal/database/models"
	"github.com/kuipid01/bizup/internal/modules/customers"
	"github.com/kuipid01/bizup/internal/modules/integrations/whatsapp"
)

type mockConversationRepo struct {
	conversations map[uuid.UUID]*Conversation
	messages      map[uuid.UUID][]*ConversationMessage
	grants        map[string]*ConversationAccessGrant
	sessions      map[string]*ConversationSession
}

func newMockConversationRepo() *mockConversationRepo {
	return &mockConversationRepo{
		conversations: make(map[uuid.UUID]*Conversation),
		messages:      make(map[uuid.UUID][]*ConversationMessage),
		grants:        make(map[string]*ConversationAccessGrant),
		sessions:      make(map[string]*ConversationSession),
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

func (m *mockConversationRepo) DeleteConversation(ctx context.Context, businessID, convID uuid.UUID) ([]string, error) {
	conv, ok := m.conversations[convID]
	if !ok || conv.BusinessID != businessID {
		return nil, gorm.ErrRecordNotFound
	}
	delete(m.conversations, convID)
	delete(m.messages, convID)
	for hash, grant := range m.grants {
		if grant.ConversationID == convID {
			delete(m.grants, hash)
		}
	}
	for hash, session := range m.sessions {
		if session.ConversationID == convID {
			delete(m.sessions, hash)
		}
	}
	return nil, nil
}

func (m *mockConversationRepo) CreateMessage(ctx context.Context, msg *ConversationMessage) error {
	if msg.ID == uuid.Nil {
		msg.ID = uuid.New()
	}
	m.messages[msg.ConversationID] = append(m.messages[msg.ConversationID], msg)
	return nil
}

func (m *mockConversationRepo) UpdateMessage(ctx context.Context, msg *ConversationMessage) error {
	for _, existing := range m.messages[msg.ConversationID] {
		if existing.ID == msg.ID {
			existing.Status = msg.Status
			existing.ProviderMessageID = msg.ProviderMessageID
			return nil
		}
	}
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

func (m *mockConversationRepo) CreateMessageWithAttachments(ctx context.Context, msg *ConversationMessage, attachmentIDs []uuid.UUID) error {
	return m.CreateMessage(ctx, msg)
}

func (m *mockConversationRepo) FindMessageByClientID(ctx context.Context, conversationID uuid.UUID, clientID string) (*ConversationMessage, error) {
	for _, msg := range m.messages[conversationID] {
		if clientID != "" && msg.ClientID == clientID {
			return msg, nil
		}
	}
	return nil, nil
}

func (m *mockConversationRepo) ListMessagesBefore(ctx context.Context, conversationID uuid.UUID, before *time.Time, limit int) ([]ConversationMessage, error) {
	return m.ListMessages(ctx, conversationID, limit, 0)
}

func (m *mockConversationRepo) MarkCustomerRead(ctx context.Context, convID uuid.UUID) error {
	return nil
}

func (m *mockConversationRepo) CustomerUnreadCount(ctx context.Context, convID uuid.UUID) (int64, error) {
	return 0, nil
}

func (m *mockConversationRepo) CustomerOnline(ctx context.Context, convID uuid.UUID) (bool, error) {
	return len(m.sessions) > 0, nil
}

func (m *mockConversationRepo) CreateAttachments(ctx context.Context, attachments []ConversationAttachment) error {
	return nil
}

func (m *mockConversationRepo) GetAttachment(ctx context.Context, conversationID, attachmentID uuid.UUID) (*ConversationAttachment, error) {
	return &ConversationAttachment{ID: attachmentID, ConversationID: conversationID, URL: "https://example.com/image.jpg"}, nil
}

func (m *mockConversationRepo) AttachToMessage(ctx context.Context, conversationID, messageID uuid.UUID, attachmentIDs []uuid.UUID) error {
	return nil
}

func (m *mockConversationRepo) CreateAccessGrant(ctx context.Context, grant *ConversationAccessGrant) error {
	if grant.ID == uuid.Nil {
		grant.ID = uuid.New()
	}
	m.grants[grant.TokenHash] = grant
	return nil
}

func (m *mockConversationRepo) GetAccessGrantByHash(ctx context.Context, tokenHash string) (*ConversationAccessGrant, error) {
	return m.grants[tokenHash], nil
}

func (m *mockConversationRepo) GetAccessGrant(ctx context.Context, businessID, conversationID, grantID uuid.UUID) (*ConversationAccessGrant, error) {
	for _, grant := range m.grants {
		if grant.ID == grantID && grant.BusinessID == businessID && grant.ConversationID == conversationID {
			return grant, nil
		}
	}
	return nil, nil
}

func (m *mockConversationRepo) ListAccessGrants(ctx context.Context, businessID, conversationID uuid.UUID) ([]ConversationAccessGrant, error) {
	return nil, nil
}

func (m *mockConversationRepo) RevokeAccessGrant(ctx context.Context, businessID, conversationID, grantID uuid.UUID) error {
	now := time.Now().UTC()
	for _, grant := range m.grants {
		if grant.ID == grantID {
			grant.RevokedAt = &now
		}
	}
	for _, session := range m.sessions {
		if session.AccessGrantID == grantID {
			session.RevokedAt = &now
		}
	}
	return nil
}

func (m *mockConversationRepo) CreateSession(ctx context.Context, session *ConversationSession) error {
	if session.ID == uuid.Nil {
		session.ID = uuid.New()
	}
	m.sessions[session.TokenHash] = session
	return nil
}

func (m *mockConversationRepo) GetSessionByHash(ctx context.Context, tokenHash string) (*ConversationSession, error) {
	return m.sessions[tokenHash], nil
}

func (m *mockConversationRepo) TouchSession(ctx context.Context, sessionID uuid.UUID) error {
	return nil
}

func (m *mockConversationRepo) RevokeSession(ctx context.Context, sessionID uuid.UUID) error {
	return nil
}

func (m *mockConversationRepo) TouchGrant(ctx context.Context, grantID uuid.UUID) error { return nil }

func (m *mockConversationRepo) RecordAuditEvent(ctx context.Context, event *ConversationAuditEvent) error {
	return nil
}

func (m *mockConversationRepo) GetBusiness(ctx context.Context, businessID uuid.UUID) (*PublicBusiness, error) {
	return &PublicBusiness{ID: businessID, Name: "Test store", Currency: "NGN"}, nil
}

func (m *mockConversationRepo) ListPublicProducts(ctx context.Context, businessID uuid.UUID, limit, offset int, search string) ([]PublicProduct, error) {
	return nil, nil
}

func (m *mockConversationRepo) GetPublicProduct(ctx context.Context, businessID, productID uuid.UUID) (*PublicProduct, error) {
	return nil, nil
}

func (m *mockConversationRepo) ProductCard(ctx context.Context, businessID, productID uuid.UUID) (map[string]any, error) {
	return nil, nil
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

// SetCustomerName stores the collected name on the mock customer so tests can
// assert the AI saved a real name exactly once.
func (f *mockCustomerFinder) SetCustomerName(ctx context.Context, businessID, customerID uuid.UUID, fullName string) error {
	first, last := customers.SplitName(fullName)
	for _, cust := range f.customers {
		if cust.ID == customerID {
			cust.FirstName = first
			cust.LastName = last
			return nil
		}
	}
	return fmt.Errorf("customer not found")
}

// SetCustomerEmail stores the collected email on the mock customer so tests
// can assert the AI saved a valid address exactly once.
func (f *mockCustomerFinder) SetCustomerEmail(ctx context.Context, businessID, customerID uuid.UUID, email string) error {
	for _, cust := range f.customers {
		if cust.ID == customerID {
			value := email
			cust.Email = &value
			return nil
		}
	}
	return fmt.Errorf("customer not found")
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

func TestDeleteConversation(t *testing.T) {
	repo := newMockConversationRepo()
	svc := NewService(repo, nil, nil)

	businessID := uuid.New()
	conv := &Conversation{ID: uuid.New(), BusinessID: businessID, Status: ConversationStatusAssistant}
	_ = repo.CreateConversation(context.Background(), conv)
	_ = repo.CreateMessage(context.Background(), &ConversationMessage{
		ConversationID: conv.ID, BusinessID: businessID, Text: "hello",
	})

	if _, err := svc.DeleteConversation(context.Background(), businessID, conv.ID); err != nil {
		t.Fatalf("delete conversation error: %v", err)
	}
	if _, ok := repo.conversations[conv.ID]; ok {
		t.Error("expected conversation to be deleted")
	}
	if len(repo.messages[conv.ID]) != 0 {
		t.Error("expected conversation messages to be deleted")
	}
	if _, err := svc.DeleteConversation(context.Background(), businessID, conv.ID); err == nil {
		t.Error("expected deleting a missing conversation to fail")
	}
}

func TestAccessTokenExchangeVerificationAndRevocation(t *testing.T) {
	repo := newMockConversationRepo()
	svc := NewService(repo, nil, nil)
	svc.SetPublicWebURL("https://shop.example")
	now := time.Date(2026, 11, 17, 12, 0, 0, 0, time.UTC)
	svc.now = func() time.Time { return now }

	businessID := uuid.New()
	conv := &Conversation{ID: uuid.New(), BusinessID: businessID, Status: ConversationStatusYou}
	_ = repo.CreateConversation(context.Background(), conv)
	grant := &ConversationAccessGrant{
		ID: uuid.New(), BusinessID: businessID, ConversationID: conv.ID,
		TokenHash: hashToken("link-token"), ExpiresAt: now.Add(time.Hour),
		AllowReplies: true, AllowUploads: true,
	}
	_ = repo.CreateAccessGrant(context.Background(), grant)
	if grant.TokenHash == "link-token" || len(grant.TokenHash) != 64 {
		t.Fatal("access token must only be stored as a hash")
	}

	rawSession, session, err := svc.ExchangeAccessToken(context.Background(), "link-token", "")
	if err != nil {
		t.Fatalf("exchange token: %v", err)
	}
	if rawSession == "" || session.TokenHash == rawSession {
		t.Fatal("browser session token must be random and stored hashed")
	}
	if _, _, _, err := svc.AuthenticateSession(context.Background(), rawSession); err != nil {
		t.Fatalf("authenticate session: %v", err)
	}
	if err := svc.RevokeAccessGrant(context.Background(), businessID, conv.ID, grant.ID, uuid.Nil); err != nil {
		t.Fatalf("revoke grant: %v", err)
	}
	if _, _, _, err := svc.AuthenticateSession(context.Background(), rawSession); err == nil {
		t.Fatal("existing session still works after its access grant was revoked")
	}

	verificationGrant := &ConversationAccessGrant{
		ID: uuid.New(), BusinessID: businessID, ConversationID: conv.ID,
		TokenHash: hashToken("verify-token"), ExpiresAt: now.Add(time.Hour),
		RequireVerification: true, VerificationHash: hashToken("verify-token:123456"),
		AllowReplies: true,
	}
	_ = repo.CreateAccessGrant(context.Background(), verificationGrant)
	if _, _, err := svc.ExchangeAccessToken(context.Background(), "verify-token", "000000"); err == nil {
		t.Fatal("verification link opened with the wrong code")
	}
	if _, _, err := svc.ExchangeAccessToken(context.Background(), "verify-token", "123456"); err != nil {
		t.Fatalf("verification link rejected the correct code: %v", err)
	}

	expiredGrant := &ConversationAccessGrant{
		ID: uuid.New(), BusinessID: businessID, ConversationID: conv.ID,
		TokenHash: hashToken("expired-token"), ExpiresAt: now.Add(-time.Minute),
	}
	_ = repo.CreateAccessGrant(context.Background(), expiredGrant)
	if _, _, err := svc.ExchangeAccessToken(context.Background(), "expired-token", ""); err == nil {
		t.Fatal("expired access link was accepted")
	}
}

func TestHashTokenAndVerificationCode(t *testing.T) {
	if hashToken("same") != hashToken("same") || hashToken("same") == hashToken("different") {
		t.Fatal("token hashing is not deterministic")
	}
	first, err := randomToken(32)
	if err != nil {
		t.Fatal(err)
	}
	second, _ := randomToken(32)
	if first == second || len(first) < 40 {
		t.Fatal("random tokens are not sufficiently unique")
	}
	code, err := randomVerificationCode()
	if err != nil || len(code) != 6 {
		t.Fatalf("verification code = %q, err = %v", code, err)
	}
}
