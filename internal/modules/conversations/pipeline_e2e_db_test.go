package conversations

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"github.com/kuipid01/bizup/internal/database/models"
	"github.com/kuipid01/bizup/internal/modules/conversations/assistant"
	"github.com/kuipid01/bizup/internal/modules/customers"
	"github.com/kuipid01/bizup/internal/modules/integrations/whatsapp"
	"github.com/kuipid01/bizup/internal/platform/ai"
)

type e2eProvider struct {
	mu    sync.Mutex
	calls int
}

func (p *e2eProvider) GenerateStructured(context.Context, ai.Request) (ai.Response, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.calls++
	return ai.Response{JSON: json.RawMessage(`{"action":"reply","reply_text":"Hello! How can I help you today?"}`), Provider: "fake"}, nil
}

func (p *e2eProvider) callCount() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.calls
}

type e2eSender struct {
	mu        sync.Mutex
	failFirst bool
	calls     int
	sent      []whatsapp.SendMessageRequest
}

func (s *e2eSender) SendMessage(_ context.Context, req whatsapp.SendMessageRequest) (*models.ChannelMessageDelivery, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls++
	if s.failFirst && s.calls == 1 {
		return nil, fmt.Errorf("whatsapp 500: provider temporarily unavailable")
	}
	s.sent = append(s.sent, req)
	return &models.ChannelMessageDelivery{
		ID:                uuid.New(),
		ConnectionID:      req.ConnectionID,
		ProviderMessageID: "wamid.e2e.ok",
		Status:            models.ChannelMessageDeliveryStatusSent,
	}, nil
}

func (s *e2eSender) snapshot() (int, int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.calls, len(s.sent)
}

func e2eLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

func setupE2EConversation(t *testing.T, db *gorm.DB) (uuid.UUID, *Service, *mockCustomerFinder, string) {
	t.Helper()
	businessID := createPipelineBusiness(t, db)
	phone := "+2348011223344"
	cust := customers.Customer{
		ID:         uuid.New(),
		BusinessID: businessID,
		FirstName:  "Ada",
		LastName:   "Obi",
		Phone:      &phone,
		Status:     "active",
	}
	if err := db.Create(&cust).Error; err != nil {
		t.Fatalf("create customer: %v", err)
	}
	finder := &mockCustomerFinder{customers: map[string]*customers.Customer{phone: &cust}}
	return businessID, nil, finder, phone
}

func startE2ESink(t *testing.T, svc *Service, provider ai.Provider) context.CancelFunc {
	t.Helper()
	sink := assistant.NewSink(svc.AssistantStore(), provider, nil, e2eLogger(), assistant.Config{
		Workers:               1,
		QueueDepth:            4,
		ConversationWorkers:   1,
		ClaimBatch:            2,
		PollInterval:          20 * time.Millisecond,
		TurnLease:             30 * time.Second,
		CoalesceWindow:        10 * time.Millisecond,
		MaxBatch:              20,
		MaxTurnAttempts:       3,
		OutboundWorkers:       1,
		OutboundLease:         30 * time.Second,
		OutboundMaxAttempts:   3,
		WhatsAppRatePerSecond: 0,
	})
	ctx, cancel := context.WithCancel(context.Background())
	sink.StartPipeline(ctx)
	t.Cleanup(cancel)
	return cancel
}

func waitFor(t *testing.T, timeout time.Duration, check func() bool, message string) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if check() {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatalf("timeout waiting for %s", message)
}

func TestPipelineEndToEndInboundToOutbound(t *testing.T) {
	db := assistantTestDB(t)
	repo := NewRepository(db)
	businessID, _, finder, phone := setupE2EConversation(t, db)
	// Service reference needs businessID; helper returned nil service, build here.
	_ = businessID
	sender := &e2eSender{}
	svc := NewService(repo, finder, sender)
	svc.SetConversationCoalesceWindow(10 * time.Millisecond)
	conn := &models.ChannelConnection{BusinessID: businessID, ChannelType: models.ChannelTypeWhatsApp, Provider: "meta", PhoneNumber: phone, Status: models.ChannelConnectionStatusConnected}
	if err := db.Create(conn).Error; err != nil {
		t.Fatalf("create channel connection: %v", err)
	}
	inbound, err := svc.HandleInboundWhatsApp(context.Background(), businessID, &conn.ID, phone, "hello there", "", "", "wamid.e2e.in."+uuid.NewString())
	if err != nil {
		t.Fatalf("inbound: %v", err)
	}
	provider := &e2eProvider{}
	startE2ESink(t, svc, provider)

	waitFor(t, 6*time.Second, func() bool {
		var status string
		db.Table("outbound_messages").Select("status").Where("conversation_id = ?", inbound.ConversationID).Scan(&status)
		return status == "sent"
	}, "outbound message sent")

	if provider.callCount() != 1 {
		t.Fatalf("provider calls = %d, want 1", provider.callCount())
	}
	if calls, sent := sender.snapshot(); calls != 1 || sent != 1 {
		t.Fatalf("sender calls=%d sent=%d, want 1/1", calls, sent)
	}
	var msgStatus, convState, turnStatus, outboundContent string
	db.Table("conversation_messages").Select("processing_status").Where("id = ?", inbound.ID).Scan(&msgStatus)
	if msgStatus != "processed" {
		t.Fatalf("inbound message status = %q, want processed", msgStatus)
	}
	db.Table("conversations").Select("processing_state").Where("id = ?", inbound.ConversationID).Scan(&convState)
	if convState != "idle" {
		t.Fatalf("conversation state = %q, want idle", convState)
	}
	db.Table("conversation_turns").Select("status").Where("conversation_id = ?", inbound.ConversationID).Scan(&turnStatus)
	if turnStatus != "completed" {
		t.Fatalf("turn status = %q, want completed", turnStatus)
	}
	db.Table("outbound_messages").Select("content").Where("conversation_id = ?", inbound.ConversationID).Scan(&outboundContent)
	if outboundContent != "Hello! How can I help you today?" {
		t.Fatalf("outbound content = %q", outboundContent)
	}
}

func TestPipelineWhatsAppFailureKeepsReplyWithoutNewAICall(t *testing.T) {
	db := assistantTestDB(t)
	repo := NewRepository(db)
	businessID, _, finder, phone := setupE2EConversation(t, db)
	sender := &e2eSender{failFirst: true}
	svc := NewService(repo, finder, sender)
	svc.SetConversationCoalesceWindow(10 * time.Millisecond)
	conn := &models.ChannelConnection{BusinessID: businessID, ChannelType: models.ChannelTypeWhatsApp, Provider: "meta", PhoneNumber: phone, Status: models.ChannelConnectionStatusConnected}
	if err := db.Create(conn).Error; err != nil {
		t.Fatalf("create channel connection: %v", err)
	}
	inbound, err := svc.HandleInboundWhatsApp(context.Background(), businessID, &conn.ID, phone, "hi", "", "", "wamid.e2e.fail."+uuid.NewString())
	if err != nil {
		t.Fatalf("inbound: %v", err)
	}
	provider := &e2eProvider{}
	cancel := startE2ESink(t, svc, provider)

	waitFor(t, 6*time.Second, func() bool {
		var status string
		db.Table("outbound_messages").Select("status").Where("conversation_id = ?", inbound.ConversationID).Scan(&status)
		return status == "retry_wait"
	}, "outbound message scheduled for retry")

	if provider.callCount() != 1 {
		t.Fatalf("WhatsApp failure caused provider calls = %d, want 1", provider.callCount())
	}
	var content string
	var attempts int
	db.Table("outbound_messages").Select("content, attempt_count").Where("conversation_id = ?", inbound.ConversationID).Row().Scan(&content, &attempts)
	if content != "Hello! How can I help you today?" {
		t.Fatalf("generated content lost after send failure: %q", content)
	}
	if attempts != 1 {
		t.Fatalf("outbound attempts = %d, want 1", attempts)
	}
	// Give the retry worker no time to call the provider again; the AI turn is
	// already complete and the conversation is idle while delivery is pending.
	cancel()
	if provider.callCount() != 1 {
		t.Fatalf("provider was recalled during delivery retry: %d", provider.callCount())
	}
}
