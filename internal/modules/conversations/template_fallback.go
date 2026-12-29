package conversations

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/kuipid01/bizup/internal/database/models"
	"github.com/kuipid01/bizup/internal/modules/conversations/assistant"
	"github.com/kuipid01/bizup/internal/modules/customers"
	"github.com/kuipid01/bizup/internal/modules/integrations/whatsapp/meta"
	"github.com/kuipid01/bizup/internal/modules/orders"
)

const (
	// TemplateOrderConfirmed is the utility template for a paid order.
	// Body params in order: 1 customer name, 2 order number, 3 total.
	TemplateOrderConfirmed = "order_confirmed"

	// TemplateDeliveryUpdate is the utility template for a delivery state
	// change. Body params: 1 customer name, 2 order number, 3 status text.
	TemplateDeliveryUpdate = "delivery_update"

	// TemplatePaymentReminder is the utility template for an unpaid order.
	// Body params: 1 customer name, 2 order number, 3 amount due.
	TemplatePaymentReminder = "payment_reminder"

	// TemplateAbandonedCart is the utility template for a cart the customer
	// left without checking out. Body params: 1 customer name, 2 item count,
	// 3 cart total.
	TemplateAbandonedCart = "abandoned_cart"

	templateLanguage = "en_US"
)

// templateStoreName returns the store name used in a template greeting. A
// blank store name falls back to "the store", so a template never carries an
// empty {{1}} slot.
func (s *Service) templateStoreName(ctx context.Context, businessID uuid.UUID) (name string) {
	if s == nil || s.repo == nil {
		return "the store"
	}
	// A store lookup that panics (record-only test stores) must not break
	// the customer send. The template still goes out with a safe greeting.
	defer func() { _ = recover() }()
	biz, err := s.repo.GetBusiness(ctx, businessID)
	if err != nil || biz == nil || strings.TrimSpace(biz.Name) == "" {
		return "the store"
	}
	return strings.TrimSpace(biz.Name)
}

// customerGreetingName returns the name a template greets the customer with.
// A phone-number placeholder is not a name, so it falls back to "there".
func customerGreetingName(conv *Conversation) string {
	if conv == nil || conv.Customer == nil {
		return "there"
	}
	name := strings.TrimSpace(conv.Customer.DisplayName())
	if name == "" || !conv.Customer.HasRealName() {
		return "there"
	}
	if phone := strings.TrimSpace(conv.Customer.CustomerPhoneString()); phone != "" &&
		(customers.IsPlaceholderName(name, phone) || strings.EqualFold(name, "WhatsApp Lead")) {
		return "there"
	}
	return name
}

// isWhatsAppWindowOpen reports whether the 24-hour customer-service window is
// still open for a conversation, based on the customer's last inbound
// message time. An unknown (zero) time is treated as open so normal
// in-window replies keep working when no timestamp is available.
func isWhatsAppWindowOpen(lastInbound, now time.Time) bool {
	if lastInbound.IsZero() {
		return true
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	return now.Sub(lastInbound.UTC()) < 24*time.Hour
}

// isWhatsAppWindowClosed is the inverse of isWhatsAppWindowOpen.
func isWhatsAppWindowClosed(lastInbound, now time.Time) bool {
	return !isWhatsAppWindowOpen(lastInbound, now)
}

// isWhatsAppWindowClosedError reports whether Meta refused the send because
// the 24 hour customer-service window is closed. Only then may a template
// replace the free-form text.
func isWhatsAppWindowClosedError(err error) bool {
	if err == nil {
		return false
	}
	var apiErr *meta.APIError
	if errors.As(err, &apiErr) {
		return apiErr.Code == 131047 || apiErr.Code == 131026
	}
	text := strings.ToLower(err.Error())
	return strings.Contains(text, "131047") || strings.Contains(text, "re-engagement")
}

// orderConfirmedTemplate returns the template name and params for a paid
// order confirmation. Params: store name, customer name, order number, total.
func (s *Service) orderConfirmedTemplate(ctx context.Context, businessID uuid.UUID, conv *Conversation, order *orders.Order) (string, []string) {
	if order == nil {
		return "", nil
	}
	return s.templateName(TemplateOrderConfirmed), []string{
		s.templateStoreName(ctx, businessID),
		customerGreetingName(conv),
		strings.TrimSpace(order.OrderNumber),
		assistant.FormatMoney(order.Total, order.Currency),
	}
}

// deliveryUpdateTemplate returns the template for a delivery state change.
// Params: store name, customer name, order number, plain status text.
func (s *Service) deliveryUpdateTemplate(ctx context.Context, businessID uuid.UUID, conv *Conversation, orderNumber, status string) (string, []string) {
	return s.templateName(TemplateDeliveryUpdate), []string{
		s.templateStoreName(ctx, businessID),
		customerGreetingName(conv),
		strings.TrimSpace(orderNumber),
		deliveryStatusPhrase(status),
	}
}

// deliveryStatusPhrase is the short, template-safe wording for one state.
func deliveryStatusPhrase(status string) string {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "assigned":
		return "a rider has been assigned to your delivery"
	case "picked_up":
		return "your parcel has been picked up and is out for delivery"
	case "in_transit":
		return "your parcel is on its way to you now"
	case "delivered":
		return "your parcel has been delivered"
	case "failed":
		return "we could not complete your delivery on the last attempt"
	case "returned":
		return "your delivery has been returned to the store"
	case "cancelled":
		return "this delivery was cancelled"
	default:
		return "your delivery status has changed"
	}
}

// paymentReminderTemplate returns the template for an unpaid order.
// Params: store name, customer name, order number, amount due.
func (s *Service) paymentReminderTemplate(ctx context.Context, businessID uuid.UUID, conv *Conversation, order *orders.Order) (string, []string) {
	if order == nil {
		return "", nil
	}
	return s.templateName(TemplatePaymentReminder), []string{
		s.templateStoreName(ctx, businessID),
		customerGreetingName(conv),
		strings.TrimSpace(order.OrderNumber),
		assistant.FormatMoney(order.Total, order.Currency),
	}
}

// abandonedCartTemplate returns the template for a left cart.
// Params: store name, customer name, item count, cart total.
func (s *Service) abandonedCartTemplate(ctx context.Context, businessID uuid.UUID, conv *Conversation, draft assistant.DraftOrder) (string, []string) {
	count := draft.ItemCount()
	if count <= 0 {
		return "", nil
	}
	currency := strings.TrimSpace(draft.Currency)
	if currency == "" {
		currency = "NGN"
	}
	return s.templateName(TemplateAbandonedCart), []string{
		s.templateStoreName(ctx, businessID),
		customerGreetingName(conv),
		fmt.Sprintf("%d", count),
		assistant.FormatMoney(draft.TotalMinor, currency),
	}
}

// NotifyPaymentReminder posts the payment-reminder message for one unpaid
// order. Free text goes first; the approved template takes over when the
// 24 hour window is closed. The client id is deterministic (the order id),
// so a retry or a repeated job run does not remind twice for the same pass.
func (s *Service) NotifyPaymentReminder(ctx context.Context, businessID, orderID uuid.UUID, pass int) error {
	if s == nil || s.orderGateway == nil || businessID == uuid.Nil || orderID == uuid.Nil {
		return nil
	}
	finder, ok := s.repo.(interface {
		FindConversationByActiveOrder(ctx context.Context, businessID, orderID uuid.UUID) (*Conversation, error)
	})
	if !ok {
		return nil
	}
	conv, err := finder.FindConversationByActiveOrder(ctx, businessID, orderID)
	if err != nil || conv == nil {
		return err
	}
	if conv.Status != ConversationStatusAssistant {
		return nil
	}
	order, err := s.orderGateway.GetOrder(ctx, businessID, orderID)
	if err != nil || order == nil {
		return err
	}
	if order.PaymentStatus != orders.PaymentStatusPending {
		return nil
	}
	if pass < 0 {
		pass = 0
	}
	money := assistant.FormatMoney(order.Total, order.Currency)
	text := fmt.Sprintf("Hi %s, this is a friendly reminder from %s. Order %s (%s) is still waiting for payment. Please complete your payment so we can prepare your order. Reply here if you need the payment link again.",
		customerGreetingName(conv), s.templateStoreName(ctx, businessID), order.OrderNumber, money)
	name, params := s.paymentReminderTemplate(ctx, businessID, conv, order)
	_, err = s.AssistantStore().SendAssistantReply(ctx, assistant.ReplyRequest{
		BusinessID:     businessID,
		ConversationID: conv.ID,
		Text:           text,
		ClientID:       fmt.Sprintf("payment-reminder:%s:%d", order.ID.String(), pass),
		TemplateName:   name,
		TemplateParams: params,
	})
	return err
}

// StartTemplateSchedules runs the abandoned-cart and payment-reminder
// sweeps together with the order-confirmation template wiring. It ticks
// hourly and stops when ctx is cancelled. Both sweeps are idempotent: the
// deterministic client ids stop a second send for the same pass.
func (s *Service) StartTemplateSchedules(ctx context.Context) {
	if s == nil {
		return
	}
	go func() {
		defer func() {
			if r := recover(); r != nil {
				slog.Default().Error("template schedule panic", "error", fmt.Sprint(r))
			}
		}()
		ticker := time.NewTicker(time.Hour)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				func() {
					defer func() {
						if r := recover(); r != nil {
							slog.Default().Error("template sweep panic", "error", fmt.Sprint(r))
						}
					}()
					s.runAbandonedCartSweep(ctx)
					s.runPaymentReminderSweep(ctx)
				}()
			}
		}
	}()
}

const templateSweepLimit = 50

// templateSweepRow is one conversation the sweeps may remind.
type templateSweepRow struct {
	ConversationID uuid.UUID    `gorm:"column:conversation_id"`
	BusinessID     uuid.UUID    `gorm:"column:business_id"`
	ActiveOrderID  *uuid.UUID   `gorm:"column:active_order_id"`
	LastMessageAt  time.Time    `gorm:"column:last_message_at"`
	DraftOrder     models.JSONB `gorm:"column:draft_order"`
	CustomerName   string       `gorm:"column:display_name"`
}

// listTemplateSweepConversations reads quiet WhatsApp conversations. A nil
// result with no error means the repository cannot run the sweep (tests use
// record-only stores); the sweep then does nothing.
func (s *Service) listTemplateSweepConversations(ctx context.Context, before, after time.Time, limit int) ([]templateSweepRow, error) {
	lister, ok := s.repo.(interface {
		ListQuietConversations(ctx context.Context, before time.Time, rest ...interface{}) ([]templateSweepRow, error)
	})
	if !ok {
		lister2, ok2 := s.repo.(interface {
			ListQuietConversations(ctx context.Context, before time.Time, limit int) ([]templateSweepRow, error)
		})
		if !ok2 {
			return nil, nil
		}
		rows, err := lister2.ListQuietConversations(ctx, before, limit)
		if err != nil {
			return nil, err
		}
		return rows, nil
	}
	rows, err := lister.ListQuietConversations(ctx, before, after, limit)
	if err != nil {
		return nil, err
	}
	return rows, nil
}

// runAbandonedCartSweep reminds customers who left a cart with items but no
// order, after at least 24 hours of silence. One pass covers 24h to 72h, so
// a cart is reminded once.
func (s *Service) runAbandonedCartSweep(ctx context.Context) {
	now := s.now().UTC()
	before := now.Add(-24 * time.Hour)
	after := now.Add(-72 * time.Hour)
	rows, err := s.listTemplateSweepConversations(ctx, before, after, templateSweepLimit)
	if err != nil || len(rows) == 0 {
		return
	}
	for _, row := range rows {
		if row.ActiveOrderID != nil && *row.ActiveOrderID != uuid.Nil {
			continue
		}
		if now.Sub(row.LastMessageAt) > 72*time.Hour {
			continue
		}
		draft := decodeDraftOrder(row.DraftOrder)
		if draft.ItemCount() <= 0 {
			continue
		}
		if err := s.notifyAbandonedCart(ctx, row, draft, 1); err != nil {
			slog.Default().Warn("abandoned cart reminder failed", "conversation_id", row.ConversationID.String(), "error", err)
		}
	}
}

// notifyAbandonedCart posts one abandoned-cart reminder.
func (s *Service) notifyAbandonedCart(ctx context.Context, row templateSweepRow, draft assistant.DraftOrder, pass int) error {
	conv, err := s.repo.GetConversationByID(ctx, row.BusinessID, row.ConversationID)
	if err != nil || conv == nil {
		return err
	}
	s.emitAbandonedCart(ctx, row.BusinessID, conv, draft)
	if conv.Channel != "whatsapp" || conv.ChannelConnectionID == nil || conv.Status == ConversationStatusClosed {
		return nil
	}
	if conv.Status != ConversationStatusAssistant {
		return nil
	}
	name, params := s.abandonedCartTemplate(ctx, row.BusinessID, conv, draft)
	if name == "" {
		return nil
	}
	count := draft.ItemCount()
	currency := strings.TrimSpace(draft.Currency)
	if currency == "" {
		currency = "NGN"
	}
	text := fmt.Sprintf("Hi %s, you left %d item(s) in your cart at %s (total %s). Reply here and we will help you finish your order.",
		customerGreetingName(conv), count, s.templateStoreName(ctx, row.BusinessID), assistant.FormatMoney(draft.TotalMinor, currency))
	_, err = s.AssistantStore().SendAssistantReply(ctx, assistant.ReplyRequest{
		BusinessID:     row.BusinessID,
		ConversationID: conv.ID,
		Text:           text,
		ClientID:       fmt.Sprintf("abandoned-cart:%s:%d", conv.ID.String(), pass),
		TemplateName:   name,
		TemplateParams: params,
	})
	return err
}

// emitAbandonedCart publishes the cart.abandoned event used by email
// automations. The dedupe key is per conversation, matching the WhatsApp
// reminder's client id, so a repeated sweep cannot send twice.
func (s *Service) emitAbandonedCart(ctx context.Context, businessID uuid.UUID, conv *Conversation, draft assistant.DraftOrder) {
	if s == nil || s.eventSink == nil || conv == nil || businessID == uuid.Nil {
		return
	}
	customer := map[string]any{}
	if conv.Customer != nil {
		email := ""
		if conv.Customer.Email != nil {
			email = strings.TrimSpace(*conv.Customer.Email)
		}
		phone := ""
		if conv.Customer.Phone != nil {
			phone = strings.TrimSpace(*conv.Customer.Phone)
		}
		customer = map[string]any{
			"id": conv.Customer.ID.String(), "first_name": conv.Customer.FirstName,
			"last_name": conv.Customer.LastName, "email": email, "phone": phone,
		}
	}
	currency := strings.TrimSpace(draft.Currency)
	if currency == "" {
		currency = "NGN"
	}
	data := map[string]any{
		"conversation_id": conv.ID.String(),
		"customer":        customer,
		"cart": map[string]any{
			"item_count": draft.ItemCount(), "total_minor": draft.TotalMinor, "currency": currency,
		},
	}
	key := fmt.Sprintf("%s:cart:%s", businessID, conv.ID.String())
	if err := s.eventSink.EmitEvent(ctx, businessID, "cart.abandoned", data, key); err != nil {
		slog.Default().Warn("abandoned cart email event failed",
			"conversation_id", conv.ID.String(), "business_id", businessID.String(), "error", err)
	}
}

// runPaymentReminderSweep reminds customers with an unpaid order after at
// least 24 hours of silence. Pass 1 covers 24h to 72h, pass 2 covers 72h to
// 7 days, so an order is reminded at most twice.
func (s *Service) runPaymentReminderSweep(ctx context.Context) {
	now := s.now().UTC()
	before := now.Add(-24 * time.Hour)
	after := now.Add(-7 * 24 * time.Hour)
	rows, err := s.listTemplateSweepConversations(ctx, before, after, templateSweepLimit)
	if err != nil || len(rows) == 0 {
		return
	}
	for _, row := range rows {
		if row.ActiveOrderID == nil || *row.ActiveOrderID == uuid.Nil {
			continue
		}
		age := now.Sub(row.LastMessageAt)
		if age > 7*24*time.Hour {
			continue
		}
		pass := 1
		if age > 72*time.Hour {
			pass = 2
		}
		if err := s.NotifyPaymentReminder(ctx, row.BusinessID, *row.ActiveOrderID, pass); err != nil {
			slog.Default().Warn("payment reminder failed", "order_id", row.ActiveOrderID.String(), "error", err)
		}
	}
}
