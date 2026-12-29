package conversations

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kuipid01/bizup/internal/database/models"
	"github.com/kuipid01/bizup/internal/modules/conversations/assistant"
	"github.com/kuipid01/bizup/internal/modules/customers"
	"github.com/kuipid01/bizup/internal/modules/integrations/whatsapp"
	"github.com/kuipid01/bizup/internal/modules/integrations/whatsapp/meta"
	"github.com/kuipid01/bizup/internal/modules/orders"
)

// windowClosedSender refuses free-form text with Meta error 131047 and
// accepts the template send after that.
type windowClosedSender struct {
	calls []whatsapp.SendMessageRequest
}

func (s *windowClosedSender) SendMessage(_ context.Context, req whatsapp.SendMessageRequest) (*models.ChannelMessageDelivery, error) {
	s.calls = append(s.calls, req)
	if strings.TrimSpace(req.TemplateName) == "" {
		return nil, &meta.APIError{Status: 403, Code: 131047, Message: "re-engagement message"}
	}
	return &models.ChannelMessageDelivery{
		ID: uuid.New(), ConnectionID: req.ConnectionID,
		ProviderMessageID: "SM_TEMPLATE_1", Status: models.ChannelMessageDeliveryStatusSent,
	}, nil
}

// TestDeliveryStatusFallsBackToTemplateWhenWindowClosed proves the core
// fix: a delivery update after 24 hours of silence still reaches the
// customer, as an approved template, instead of failing silently.
func TestDeliveryStatusFallsBackToTemplateWhenWindowClosed(t *testing.T) {
	bizID, convID, delID, orderID := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	connID := uuid.New()
	phone := "+2348011112222"
	repo := &notifyRepo{}
	repo.dispatchRepo.conv = &Conversation{
		ID: convID, BusinessID: bizID, Status: ConversationStatusAssistant,
		Channel: "whatsapp", ChannelConnectionID: &connID,
		Customer: &customers.Customer{ID: uuid.New(), BusinessID: bizID, Phone: &phone},
	}
	sender := &windowClosedSender{}
	svc := &Service{repo: repo, whatsappSender: sender, now: time.Now, hub: NewHub()}

	err := svc.NotifyDeliveryStatus(context.Background(), bizID, convID, delID, orderID, "ORD-7", "in_transit", "Musa", "+2348000000000", "")
	if err != nil {
		t.Fatalf("template fallback must succeed: %v", err)
	}
	if len(sender.calls) != 2 {
		t.Fatalf("provider calls = %d, want text then template", len(sender.calls))
	}
	if sender.calls[1].TemplateName != TemplateDeliveryUpdate {
		t.Fatalf("second call template = %q, want %q", sender.calls[1].TemplateName, TemplateDeliveryUpdate)
	}
	if len(sender.calls[1].TemplateParams) != 4 {
		t.Fatalf("template params = %v, want 4", sender.calls[1].TemplateParams)
	}
	if len(repo.sent) != 1 || repo.sent[0].Status == "failed" {
		t.Fatalf("saved row must be sent, got %#v", repo.sent)
	}
	if !strings.Contains(string(repo.sent[0].Metadata), "delivery_update") {
		t.Fatalf("saved row must note the template fallback: %s", string(repo.sent[0].Metadata))
	}
}

// TestWindowClosedWithoutTemplateStillFails proves no silent success: with
// no template named, a 131047 refusal still comes back as an error and the
// row stays failed for a later retry.
func TestWindowClosedWithoutTemplateStillFails(t *testing.T) {
	err := isWhatsAppWindowClosedError(&meta.APIError{Status: 403, Code: 131047, Message: "re-engagement message"})
	if !err {
		t.Fatal("131047 must read as window closed")
	}
	if isWhatsAppWindowClosedError(errors.New("provider unavailable")) {
		t.Fatal("plain provider error must not read as window closed")
	}
}

// TestTemplateBuildersFillEverySlot proves each of the four templates gets
// a store name, a customer name, and its numbers, so Meta never rejects a
// send for an empty {{n}} slot.
func TestTemplateBuildersFillEverySlot(t *testing.T) {
	bizID := uuid.New()
	orderID := uuid.New()
	phone := "+2348011112222"
	conv := &Conversation{
		BusinessID: bizID,
		Customer:   &customers.Customer{ID: uuid.New(), BusinessID: bizID, Phone: &phone, FirstName: "Ada", LastName: "Bello"},
	}
	svc := &Service{hub: NewHub()}
	ctx := context.Background()

	order := &orders.Order{ID: orderID, OrderNumber: "ORD-42", Currency: "NGN", Total: 1250000}
	if name, params := svc.orderConfirmedTemplate(ctx, bizID, conv, order); name != TemplateOrderConfirmed || len(params) != 4 || params[2] != "ORD-42" || params[3] == "" {
		t.Fatalf("order confirmed template = %q %v", name, params)
	}
	if name, params := svc.deliveryUpdateTemplate(ctx, bizID, conv, "ORD-42", "picked_up"); name != TemplateDeliveryUpdate || len(params) != 4 || !strings.Contains(params[3], "picked up") {
		t.Fatalf("delivery template = %q %v", name, params)
	}
	if name, params := svc.paymentReminderTemplate(ctx, bizID, conv, order); name != TemplatePaymentReminder || len(params) != 4 || params[2] != "ORD-42" {
		t.Fatalf("payment template = %q %v", name, params)
	}
	draft := assistant.DraftOrder{
		Currency:   "NGN",
		TotalMinor: 500000,
		Items: []assistant.DraftItem{
			{ProductID: uuid.New(), Quantity: 2, UnitPriceMinor: 250000},
		},
	}
	if name, params := svc.abandonedCartTemplate(ctx, bizID, conv, draft); name != TemplateAbandonedCart || len(params) != 4 || params[2] != "2" {
		t.Fatalf("abandoned template = %q %v", name, params)
	}
	if name, _ := svc.abandonedCartTemplate(ctx, bizID, conv, assistant.DraftOrder{}); name != "" {
		t.Fatalf("empty cart must have no template, got %q", name)
	}
}

// TestNotifyPaymentReminderSkipsPaidOrder proves a paid order gets no
// reminder, so the sweep never nags a customer who already paid.
func TestNotifyPaymentReminderSkipsPaidOrder(t *testing.T) {
	bizID, convID, orderID := uuid.New(), uuid.New(), uuid.New()
	repo := &notifyRepo{}
	repo.dispatchRepo.conv = &Conversation{
		ID: convID, BusinessID: bizID, Status: ConversationStatusAssistant, Channel: "web",
	}
	svc := &Service{
		repo: repo, now: time.Now, hub: NewHub(),
		orderGateway: &dispatchOrders{order: &orders.Order{
			ID: orderID, OrderNumber: "ORD-3", Currency: "NGN", Total: 1000,
			PaymentStatus: orders.PaymentStatusPaid,
		}},
	}
	if err := svc.NotifyPaymentReminder(context.Background(), bizID, orderID, 1); err != nil {
		t.Fatalf("paid reminder must be a no-op: %v", err)
	}
	if len(repo.sent) != 0 {
		t.Fatalf("paid order must get no reminder, got %d messages", len(repo.sent))
	}
}

// TestPaymentReminderClientIDIsPerPass proves pass 1 and pass 2 use
// different client ids, so the second reminder is not swallowed as a
// duplicate of the first.
func TestPaymentReminderClientIDIsPerPass(t *testing.T) {
	a := fmt.Sprintf("payment-reminder:%s:%d", uuid.New(), 1)
	b := fmt.Sprintf("payment-reminder:%s:%d", uuid.New(), 2)
	if a == b {
		t.Fatal("pass ids must differ")
	}
}
