package emailstudio

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kuipid01/bizup/internal/modules/billing"
	"github.com/kuipid01/bizup/internal/platform/email"
)

// ─── fakes ───────────────────────────────────────────────────────────────────

type fakeDelivery struct {
	mu          sync.Mutex
	automation  *Automation
	template    *Template
	version     *TemplateVersion
	settings    *Settings
	order       *OrderEmailContext
	sends       []*Send
	byKey       map[string]*Send
	accepted    map[uuid.UUID]string
	failed      map[uuid.UUID]string
	business    string
	loadErr     error
	templateErr error
}

func newFakeDelivery() *fakeDelivery {
	blocks := DefaultBlocks("order_confirmation")
	raw, _ := MarshalBlocks(blocks)
	templateID := uuid.New()
	version := 1
	return &fakeDelivery{
		automation: &Automation{
			ID: uuid.New(), EventKey: "order_placed", Enabled: true,
			TemplateID: &templateID, Subject: "Order {{order.number}} confirmed",
		},
		template: &Template{
			ID: templateID, Name: "Order confirmation", EmailType: "order_confirmation",
			Status: "published", Blocks: raw, PublishedVersion: &version,
		},
		version: &TemplateVersion{
			ID: uuid.New(), TemplateID: templateID, Version: version, Blocks: raw,
		},
		settings: &Settings{PrimaryColor: "#0B7A3B", FromName: "Aisha's Atelier"},
		order: &OrderEmailContext{
			OrderID: uuid.New(), OrderNumber: "BU-1042", Currency: "NGN",
			Subtotal: 40000, DeliveryFee: 2000, Total: 42000,
			PaymentStatus: "paid", OrderStatus: "processing",
			CustomerFirst: "Chidinma", CustomerLast: "Okafor",
			CustomerEmail: "chidinma@example.com",
			Items:         []OrderItemEmail{{Name: "Silk Set", Quantity: 1, Total: 40000}},
		},
		byKey:    map[string]*Send{},
		accepted: map[uuid.UUID]string{},
		failed:   map[uuid.UUID]string{},
		business: "Aisha's Atelier",
	}
}

func (f *fakeDelivery) GetAutomation(context.Context, uuid.UUID, string) (*Automation, error) {
	return f.automation, nil
}

func (f *fakeDelivery) LoadOrderContext(context.Context, uuid.UUID, uuid.UUID) (*OrderEmailContext, error) {
	if f.loadErr != nil {
		return nil, f.loadErr
	}
	return f.order, nil
}

func (f *fakeDelivery) GetTemplate(context.Context, uuid.UUID, uuid.UUID) (*Template, error) {
	if f.templateErr != nil {
		return nil, f.templateErr
	}
	return f.template, nil
}

func (f *fakeDelivery) PublishedVersion(context.Context, uuid.UUID, int) (*TemplateVersion, error) {
	return f.version, nil
}

func (f *fakeDelivery) GetSettings(context.Context, uuid.UUID) (*Settings, error) {
	return f.settings, nil
}

func (f *fakeDelivery) CreateSendIfAbsent(_ context.Context, send *Send) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, exists := f.byKey[send.IdempotencyKey]; exists {
		return false, nil
	}
	if send.ID == uuid.Nil {
		send.ID = uuid.New()
	}
	stored := *send
	f.byKey[send.IdempotencyKey] = &stored
	f.sends = append(f.sends, &stored)
	return true, nil
}

func (f *fakeDelivery) MarkSendAccepted(_ context.Context, sendID uuid.UUID, messageID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.accepted[sendID] = messageID
	for _, send := range f.sends {
		if send.ID == sendID {
			send.Status = "accepted"
			send.ProviderMessageID = messageID
		}
	}
	return nil
}

func (f *fakeDelivery) MarkSendFailed(_ context.Context, sendID uuid.UUID, status, reason string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.failed[sendID] = reason
	for _, send := range f.sends {
		if send.ID == sendID {
			send.Status = status
			send.Error = reason
		}
	}
	return nil
}

func (f *fakeDelivery) GetSend(_ context.Context, _ uuid.UUID, sendID uuid.UUID) (*Send, error) {
	for _, send := range f.sends {
		if send.ID == sendID {
			copy := *send
			return &copy, nil
		}
	}
	return nil, errors.New("send not found")
}

func (f *fakeDelivery) BusinessName(context.Context, uuid.UUID) (string, error) {
	return f.business, nil
}

func (f *fakeDelivery) MerchantEmail(context.Context, uuid.UUID) (string, error) {
	return "owner@example.com", nil
}

func (f *fakeDelivery) sendCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.sends)
}

func (f *fakeDelivery) acceptedCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.accepted)
}

type fakeSender struct {
	mu      sync.Mutex
	sent    []email.Message
	message string
	err     error
	block   chan struct{}
	entered chan struct{}
}

func (f *fakeSender) SendWithID(ctx context.Context, message email.Message) (string, error) {
	f.mu.Lock()
	f.sent = append(f.sent, message)
	block := f.block
	entered := f.entered
	f.mu.Unlock()
	if entered != nil {
		select {
		case entered <- struct{}{}:
		default:
		}
	}
	if block != nil {
		<-block
	}
	if f.err != nil {
		return "", f.err
	}
	return f.message, nil
}

func (f *fakeSender) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.sent)
}

type fakeUsage struct {
	mu      sync.Mutex
	charges []string
}

func (f *fakeUsage) RecordUsage(context.Context, billing.UsageInput) (*billing.UsageEvent, error) {
	return &billing.UsageEvent{}, nil
}

func (f *fakeUsage) Quote(context.Context, billing.UsageInput) (*billing.Quote, error) {
	return &billing.Quote{}, nil
}

func (f *fakeUsage) RecordEmailDelivery(_ context.Context, _ uuid.UUID, _ string, messageID string, _ time.Time) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.charges = append(f.charges, messageID)
	return nil
}

func (f *fakeUsage) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.charges)
}

// ─── helpers ─────────────────────────────────────────────────────────────────

func testService(delivery DeliveryStore, sender Sender, usage UsageRecorder) *Service {
	service := NewService(nil, sender, usage, slog.New(slog.NewTextHandler(io.Discard, nil)), Config{
		Provider: "brevo", Live: true,
		DefaultFrom: "orders@biztika.app", DefaultFromName: "Biztika",
		StoreBaseURL: "https://app.biztika.app",
	})
	service.delivery = delivery
	return service
}

func orderPlacedPayload(order *OrderEmailContext) map[string]any {
	return map[string]any{"order": map[string]any{"id": order.OrderID.String()}}
}

// ─── tests ───────────────────────────────────────────────────────────────────

func TestDuplicateEventsSendOneEmailAndBillOnce(t *testing.T) {
	delivery := newFakeDelivery()
	sender := &fakeSender{message: "brevo-123"}
	usage := &fakeUsage{}
	service := testService(delivery, sender, usage)
	payload := orderPlacedPayload(delivery.order)
	businessID := uuid.New()

	service.processEvent(context.Background(), businessID, "order.created", payload)
	service.processEvent(context.Background(), businessID, "order.created", payload)

	if sender.count() != 1 {
		t.Fatalf("expected one provider call, got %d", sender.count())
	}
	if delivery.sendCount() != 1 {
		t.Fatalf("expected one send row, got %d", delivery.sendCount())
	}
	if usage.count() != 1 {
		t.Fatalf("expected one charge, got %d", usage.count())
	}
}

func TestDryRunRendersWithoutContactingProviderOrBilling(t *testing.T) {
	delivery := newFakeDelivery()
	sender := &fakeSender{message: "brevo-123"}
	usage := &fakeUsage{}
	service := testService(delivery, sender, usage)
	service.cfg.Live = false

	service.processEvent(context.Background(), uuid.New(), "order.created", orderPlacedPayload(delivery.order))

	if sender.count() != 0 {
		t.Fatalf("dry run must not call the provider, got %d calls", sender.count())
	}
	if usage.count() != 0 {
		t.Fatalf("dry run must not bill, got %d charges", usage.count())
	}
	if delivery.sendCount() != 1 {
		t.Fatalf("dry run should still record the render, got %d rows", delivery.sendCount())
	}
	if delivery.sends[0].Status != "dry_run" || !delivery.sends[0].DryRun {
		t.Fatalf("expected a dry_run row, got %q (dry_run=%v)", delivery.sends[0].Status, delivery.sends[0].DryRun)
	}
	if delivery.sends[0].HTML == "" {
		t.Fatalf("dry run should keep the rendered HTML for inspection")
	}
}

func TestCustomerWithoutEmailRecordsFailureAndSendsNothing(t *testing.T) {
	delivery := newFakeDelivery()
	delivery.order.CustomerEmail = ""
	sender := &fakeSender{message: "brevo-123"}
	usage := &fakeUsage{}
	service := testService(delivery, sender, usage)

	service.processEvent(context.Background(), uuid.New(), "order.created", orderPlacedPayload(delivery.order))

	if sender.count() != 0 {
		t.Fatalf("expected no provider call, got %d", sender.count())
	}
	if usage.count() != 0 {
		t.Fatalf("expected no charge, got %d", usage.count())
	}
	if delivery.sendCount() != 1 {
		t.Fatalf("expected the failure to be recorded, got %d rows", delivery.sendCount())
	}
	if delivery.sends[0].Status != "failed" {
		t.Fatalf("expected a failed row, got %q", delivery.sends[0].Status)
	}
	if delivery.sends[0].Error == "" {
		t.Fatalf("expected a readable reason for the merchant")
	}
}

func TestBillingRequiresProviderMessageID(t *testing.T) {
	t.Run("no id means no charge", func(t *testing.T) {
		delivery := newFakeDelivery()
		sender := &fakeSender{message: ""}
		usage := &fakeUsage{}
		service := testService(delivery, sender, usage)

		service.processEvent(context.Background(), uuid.New(), "order.created", orderPlacedPayload(delivery.order))

		if usage.count() != 0 {
			t.Fatalf("an accepted message without an id must not be billed, got %d charges", usage.count())
		}
		if delivery.sends[0].Status != "accepted" {
			t.Fatalf("provider accepted the message, expected accepted status, got %q", delivery.sends[0].Status)
		}
	})

	t.Run("id means one charge with that id", func(t *testing.T) {
		delivery := newFakeDelivery()
		sender := &fakeSender{message: "brevo-abc"}
		usage := &fakeUsage{}
		service := testService(delivery, sender, usage)

		service.processEvent(context.Background(), uuid.New(), "order.created", orderPlacedPayload(delivery.order))

		if usage.count() != 1 {
			t.Fatalf("expected one charge, got %d", usage.count())
		}
		if usage.charges[0] != "brevo-abc" {
			t.Fatalf("expected the charge to key on the provider id, got %q", usage.charges[0])
		}
		if delivery.sends[0].ProviderMessageID != "brevo-abc" {
			t.Fatalf("expected the provider id to be stored on the send")
		}
	})
}

func TestProviderErrorRecordsFailureWithoutBilling(t *testing.T) {
	delivery := newFakeDelivery()
	sender := &fakeSender{err: errors.New("sender address rejected")}
	usage := &fakeUsage{}
	service := testService(delivery, sender, usage)

	service.processEvent(context.Background(), uuid.New(), "order.created", orderPlacedPayload(delivery.order))

	if usage.count() != 0 {
		t.Fatalf("a rejected send must not be billed, got %d charges", usage.count())
	}
	if delivery.sends[0].Status != "failed" {
		t.Fatalf("expected a failed row, got %q", delivery.sends[0].Status)
	}
	if delivery.sends[0].Error == "" {
		t.Fatalf("expected a friendly failure reason")
	}
}

func TestCustomerCreatedSendsWelcomeEmail(t *testing.T) {
	delivery := newFakeDelivery()
	blocks := DefaultBlocks("welcome")
	raw, _ := MarshalBlocks(blocks)
	delivery.template.EmailType = "welcome"
	delivery.template.Blocks = raw
	delivery.version.Blocks = raw
	sender := &fakeSender{message: "brevo-welcome"}
	service := testService(delivery, sender, &fakeUsage{})

	customerID := uuid.New()
	service.processEvent(context.Background(), uuid.New(), "customer.created", map[string]any{
		"customer": map[string]any{
			"id": customerID.String(), "first_name": "Ada",
			"last_name": "Okafor", "email": "ada@example.com",
		},
	})

	if sender.count() != 1 {
		t.Fatalf("expected one welcome email, got %d", sender.count())
	}
	if delivery.sendCount() != 1 || delivery.sends[0].Recipient != "ada@example.com" {
		t.Fatalf("expected a welcome send to ada@example.com, got %+v", delivery.sends)
	}
	if delivery.sends[0].Category != "marketing" {
		t.Fatalf("welcome email category = %q, want marketing", delivery.sends[0].Category)
	}
}

func TestCartAbandonedSendsCampaignEmail(t *testing.T) {
	delivery := newFakeDelivery()
	blocks := DefaultBlocks("campaign")
	raw, _ := MarshalBlocks(blocks)
	delivery.template.EmailType = "campaign"
	delivery.template.Blocks = raw
	delivery.version.Blocks = raw
	sender := &fakeSender{message: "brevo-cart"}
	service := testService(delivery, sender, &fakeUsage{})

	conversationID := uuid.New()
	service.processEvent(context.Background(), uuid.New(), "cart.abandoned", map[string]any{
		"conversation_id": conversationID.String(),
		"customer": map[string]any{
			"id": uuid.NewString(), "first_name": "Ada", "email": "ada@example.com",
		},
	})

	if sender.count() != 1 {
		t.Fatalf("expected one abandoned cart email, got %d", sender.count())
	}
	if delivery.sendCount() != 1 || delivery.sends[0].EntityID != conversationID.String() {
		t.Fatalf("expected one send keyed on the conversation, got %+v", delivery.sends)
	}
}

func TestAutomationTemplateTypeMustMatchEvent(t *testing.T) {
	delivery := newFakeDelivery()
	delivery.template.EmailType = "campaign"
	sender := &fakeSender{message: "brevo-123"}
	service := testService(delivery, sender, &fakeUsage{})

	service.processEvent(context.Background(), uuid.New(), "order.created", orderPlacedPayload(delivery.order))

	if sender.count() != 0 || delivery.sendCount() != 0 {
		t.Fatalf("a mismatched template type must not send")
	}
}

func TestLowStockSendsToTheMerchant(t *testing.T) {
	delivery := newFakeDelivery()
	blocks := DefaultBlocks("low_stock")
	raw, _ := MarshalBlocks(blocks)
	delivery.template.EmailType = "low_stock"
	delivery.template.Blocks = raw
	delivery.version.Blocks = raw
	delivery.automation.EventKey = "low_stock"
	sender := &fakeSender{message: "brevo-stock"}
	service := testService(delivery, sender, &fakeUsage{})

	variantID := uuid.New()
	service.processEvent(context.Background(), uuid.New(), "inventory.low", map[string]any{
		"entity_id": variantID.String() + ":order-1",
		"inventory": map[string]any{"stock_quantity": 1, "low_stock_threshold": 2},
	})

	if sender.count() != 1 {
		t.Fatalf("expected one low-stock email, got %d", sender.count())
	}
	if delivery.sendCount() != 1 || delivery.sends[0].Recipient != "owner@example.com" {
		t.Fatalf("expected a low-stock send to owner@example.com, got %+v", delivery.sends)
	}
	if delivery.sends[0].EntityID != variantID.String()+":order-1" {
		t.Fatalf("low-stock send entity id = %q", delivery.sends[0].EntityID)
	}
}

func TestDisabledAutomationIsIgnored(t *testing.T) {
	delivery := newFakeDelivery()
	delivery.automation.Enabled = false
	sender := &fakeSender{message: "brevo-123"}
	service := testService(delivery, sender, &fakeUsage{})

	service.processEvent(context.Background(), uuid.New(), "order.created", orderPlacedPayload(delivery.order))

	if sender.count() != 0 || delivery.sendCount() != 0 {
		t.Fatalf("a disabled automation must do nothing")
	}
}

func TestHandleEventDoesNotBlockOnASlowProvider(t *testing.T) {
	delivery := newFakeDelivery()
	sender := &fakeSender{
		message: "brevo-slow",
		block:   make(chan struct{}),
		entered: make(chan struct{}, 1),
	}
	service := testService(delivery, sender, &fakeUsage{})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	service.Start(ctx)

	done := make(chan struct{})
	go func() {
		service.HandleEvent(ctx, uuid.New(), "order.created", orderPlacedPayload(delivery.order))
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatalf("HandleEvent blocked the caller")
	}

	// Prove the send actually started and held the provider call open, then
	// release it and wait for completion.
	select {
	case <-sender.entered:
	case <-time.After(2 * time.Second):
		t.Fatalf("expected the worker to reach the provider")
	}
	close(sender.block)

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if delivery.sendCount() == 1 && delivery.acceptedCount() == 1 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("expected the queued email to finish")
}
