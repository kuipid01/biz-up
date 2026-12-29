package conversations

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/kuipid01/bizup/internal/modules/conversations/assistant"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"github.com/kuipid01/bizup/internal/database/models"
	"github.com/kuipid01/bizup/internal/modules/customers"
	"github.com/kuipid01/bizup/internal/modules/deliveryhub"
	"github.com/kuipid01/bizup/internal/modules/integrations/whatsapp"
	"github.com/kuipid01/bizup/internal/platform/dbtx"
	apperrors "github.com/kuipid01/bizup/internal/platform/errors"
	"github.com/kuipid01/bizup/internal/platform/observability"
)

type ConversationRepository interface {
	CreateConversation(ctx context.Context, conv *Conversation) error
	GetConversationByID(ctx context.Context, businessID, convID uuid.UUID) (*Conversation, error)
	FindOpenForCustomer(ctx context.Context, businessID, customerID uuid.UUID, channel string) (*Conversation, error)
	ListConversations(ctx context.Context, businessID uuid.UUID, filter ConversationFilter) ([]ConversationListItem, int64, ConversationCounts, error)
	UpdateConversation(ctx context.Context, conv *Conversation) error
	DeleteConversation(ctx context.Context, businessID, convID uuid.UUID) ([]string, error)
	CreateMessage(ctx context.Context, msg *ConversationMessage) error
	UpdateMessage(ctx context.Context, msg *ConversationMessage) error

	CreateMessageWithAttachments(ctx context.Context, msg *ConversationMessage, attachmentIDs []uuid.UUID) error
	ListMessages(ctx context.Context, conversationID uuid.UUID, limit, offset int) ([]ConversationMessage, error)
	MarkAsRead(ctx context.Context, businessID, convID uuid.UUID) error
	FindMessageByClientID(ctx context.Context, conversationID uuid.UUID, clientID string) (*ConversationMessage, error)
	ListMessagesBefore(ctx context.Context, conversationID uuid.UUID, before *time.Time, limit int) ([]ConversationMessage, error)
	MarkCustomerRead(ctx context.Context, convID uuid.UUID) error
	CustomerUnreadCount(ctx context.Context, convID uuid.UUID) (int64, error)
	CustomerOnline(ctx context.Context, convID uuid.UUID) (bool, error)
	CreateAttachments(ctx context.Context, attachments []ConversationAttachment) error
	GetAttachment(ctx context.Context, conversationID, attachmentID uuid.UUID) (*ConversationAttachment, error)
	AttachToMessage(ctx context.Context, conversationID, messageID uuid.UUID, attachmentIDs []uuid.UUID) error
	CreateAccessGrant(ctx context.Context, grant *ConversationAccessGrant) error
	GetAccessGrantByHash(ctx context.Context, tokenHash string) (*ConversationAccessGrant, error)
	GetAccessGrant(ctx context.Context, businessID, conversationID, grantID uuid.UUID) (*ConversationAccessGrant, error)
	ListAccessGrants(ctx context.Context, businessID, conversationID uuid.UUID) ([]ConversationAccessGrant, error)
	RevokeAccessGrant(ctx context.Context, businessID, conversationID, grantID uuid.UUID) error
	CreateSession(ctx context.Context, session *ConversationSession) error
	GetSessionByHash(ctx context.Context, tokenHash string) (*ConversationSession, error)
	TouchSession(ctx context.Context, sessionID uuid.UUID) error
	RevokeSession(ctx context.Context, sessionID uuid.UUID) error
	TouchGrant(ctx context.Context, grantID uuid.UUID) error
	RecordAuditEvent(ctx context.Context, event *ConversationAuditEvent) error
	GetBusiness(ctx context.Context, businessID uuid.UUID) (*PublicBusiness, error)
	ListPublicProducts(ctx context.Context, businessID uuid.UUID, limit, offset int, search string) ([]PublicProduct, error)
	GetPublicProduct(ctx context.Context, businessID, productID uuid.UUID) (*PublicProduct, error)
	ProductCard(ctx context.Context, businessID, productID uuid.UUID) (map[string]any, error)
}

type CustomerFinder interface {
	FindOrCreateByPhone(ctx context.Context, businessID uuid.UUID, phone string) (*customers.Customer, error)
	// SetCustomerName stores a collected real name on the customer record.
	// It is implemented by customers.Repository.
	SetCustomerName(ctx context.Context, businessID, customerID uuid.UUID, fullName string) error
	// SetCustomerEmail stores a collected email on the customer record.
	// It is implemented by customers.Repository.
	SetCustomerEmail(ctx context.Context, businessID, customerID uuid.UUID, email string) error
}

// CustomerAddressGateway is the customer-address surface used by conversational
// checkout. It is implemented by customers.Service.
type CustomerAddressGateway interface {
	ListAddresses(ctx context.Context, businessID, customerID uuid.UUID) ([]customers.CustomerAddress, error)
	CreateAddress(ctx context.Context, businessID, customerID uuid.UUID, dto customers.CreateAddressDTO) (*customers.CustomerAddress, error)
	TouchAddress(ctx context.Context, businessID, customerID, addressID uuid.UUID) error
	FindNearbyAddress(ctx context.Context, businessID, customerID uuid.UUID, lat, lng, withinMeters float64) (*customers.CustomerAddress, error)
	DeleteAddress(ctx context.Context, businessID, customerID, addressID uuid.UUID) error
}

// DeliveryHubQuoteGateway is the customer-facing side of the Delivery Hub
// engine. The public checkout uses it so a customer and a merchant always see
// the same price.
type DeliveryHubQuoteGateway interface {
	CheckoutQuote(ctx context.Context, businessID uuid.UUID, destination deliveryhub.Point, subtotalMinor int64) (*deliveryhub.CheckoutQuote, error)
	OfferCheckoutQuote(ctx context.Context, businessID uuid.UUID, destination deliveryhub.Point, subtotalMinor int64) (*deliveryhub.CheckoutQuote, error)
	Options(ctx context.Context, businessID uuid.UUID) (*deliveryhub.CheckoutOptions, error)
	AcceptCheckoutQuote(ctx context.Context, businessID, orderID uuid.UUID, addressID *uuid.UUID, destination deliveryhub.Point, subtotalMinor int64, quoteHash string) (*deliveryhub.QuoteRecord, error)
	SetOrderDeliveryState(ctx context.Context, businessID, orderID uuid.UUID, state string) error
	BookProviderOrder(ctx context.Context, businessID, orderID uuid.UUID) (string, error)
}

type WhatsAppMessageSender interface {
	SendMessage(ctx context.Context, req whatsapp.SendMessageRequest) (*models.ChannelMessageDelivery, error)
}

// EventSink writes a conversation lifecycle event to the shared outbox. The
// workflow service implements it, so abandoned-cart emails fire from the same
// place that sends the WhatsApp reminder.
type EventSink interface {
	EmitEvent(ctx context.Context, businessID uuid.UUID, eventType string, data map[string]any, dedupeKey string) error
}

type Service struct {
	repo              ConversationRepository
	eventSink         EventSink
	customerFinder    CustomerFinder
	whatsappSender    WhatsAppMessageSender
	orderGateway      OrderGateway
	paymentGateway    AssistantPaymentGateway
	deliveryGateway   DeliveryGateway
	pricing           PricingGateway
	customerAddresses CustomerAddressGateway
	deliveryHubQuote  DeliveryHubQuoteGateway
	now               func() time.Time
	hub               *Hub
	publicWebURL      string
	orderLinkSecret   string
	// Approved template names for the 24h-window fallback. Blank disables
	// the fallback for that message type.
	templateOrderConfirmed  string
	templateDeliveryUpdate  string
	templatePaymentReminder string
	templateAbandonedCart   string
	conversationSummarizer  ConversationSummarizer
	coalesceWindow          time.Duration
	summaryLocks            map[uuid.UUID]*sync.Mutex
	summaryLocksMu          sync.Mutex
}

// SetEventSink enables conversation lifecycle events. Call it once at startup.
func (s *Service) SetEventSink(sink EventSink) {
	if s == nil {
		return
	}
	s.eventSink = sink
}

// SetWhatsAppTemplates sets the approved template names the 24h-window
// fallback sends. Call it once at startup from env config.
func (s *Service) SetWhatsAppTemplates(orderConfirmed, deliveryUpdate, paymentReminder, abandonedCart string) {
	if s == nil {
		return
	}
	s.templateOrderConfirmed = strings.TrimSpace(orderConfirmed)
	s.templateDeliveryUpdate = strings.TrimSpace(deliveryUpdate)
	s.templatePaymentReminder = strings.TrimSpace(paymentReminder)
	s.templateAbandonedCart = strings.TrimSpace(abandonedCart)
}

// WhatsAppWindowOpen reports whether the customer's 24-hour service window is
// still open for the given conversation.
func (s *Service) WhatsAppWindowOpen(conv *Conversation) bool {
	return s.IsWhatsAppWindowOpen(conv)
}

// IsWhatsAppWindowOpen reports whether the customer's 24-hour service window
// is still open for the given conversation.
func (s *Service) IsWhatsAppWindowOpen(conv *Conversation) bool {
	if conv == nil {
		return true
	}
	now := time.Now().UTC()
	if s != nil && s.now != nil {
		now = s.now().UTC()
	}
	return isWhatsAppWindowOpen(conv.LastMessageAt, now)
}

// ConversationSummarizer produces an updated rolling summary from the previous
// summary and newly added messages. It is optional; when nil, summarization
// is skipped.
type ConversationSummarizer interface {
	Summarize(ctx context.Context, previous assistant.ConversationSummary, newMessages []ConversationMessage) (assistant.ConversationSummary, error)
}

// SetConversationSummarizer wires the optional summarizer used by rolling
// memory updates.
func (s *Service) SetConversationSummarizer(summarizer ConversationSummarizer) {
	if s == nil {
		return
	}
	s.conversationSummarizer = summarizer
}

// SaveConversationSummary persists a rolling summary and its watermark.
func (s *Service) SaveConversationSummary(ctx context.Context, businessID, conversationID uuid.UUID, summary assistant.ConversationSummary, watermark *uuid.UUID) error {
	conv, err := s.repo.GetConversationByID(ctx, businessID, conversationID)
	if err != nil || conv == nil {
		return err
	}
	raw, err := json.Marshal(summary)
	if err != nil {
		return err
	}
	conv.ConversationSummary = models.JSONB(raw)
	conv.SummarizedUpToMessageID = watermark
	now := s.now().UTC()
	conv.SummarizedAt = &now
	return s.repo.UpdateConversation(ctx, conv)
}

// SummarizeConversation incrementally updates the rolling summary using the
// configured summarizer. It only summarizes when enough new messages have
// fallen outside the recent window. Failures preserve the previous summary.
const summaryMessageThreshold = 8

// pendingMessagesForSummary returns messages newer than the saved watermark.
// When the watermark exists, it asks the repository for messages after that
// watermark directly, so a watermark older than the recent-message window is
// still summarized instead of being lost.
func (s *Service) pendingMessagesForSummary(ctx context.Context, conv *Conversation) ([]ConversationMessage, error) {
	if conv == nil {
		return nil, nil
	}
	if conv.SummarizedUpToMessageID != nil {
		if lister, ok := s.repo.(interface {
			ListMessagesAfter(ctx context.Context, conversationID, afterMessageID uuid.UUID, limit int) ([]ConversationMessage, error)
		}); ok {
			msgs, err := lister.ListMessagesAfter(ctx, conv.ID, *conv.SummarizedUpToMessageID, 500)
			if err == nil {
				return msgs, nil
			}
		}
	}
	rows, err := s.repo.ListMessagesBefore(ctx, conv.ID, nil, 100)
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, nil
	}
	if conv.SummarizedUpToMessageID == nil {
		return rows, nil
	}
	for i, row := range rows {
		if row.ID == *conv.SummarizedUpToMessageID {
			return rows[i+1:], nil
		}
	}
	return rows, nil
}

// SummaryDue reports whether the conversation has at least the threshold number
// of new messages since its last summary. Callers use it to schedule a summary
// job only when work is actually due.
func (s *Service) SummaryDue(ctx context.Context, businessID, conversationID uuid.UUID) bool {
	if s == nil || s.conversationSummarizer == nil {
		return false
	}
	conv, err := s.repo.GetConversationByID(ctx, businessID, conversationID)
	if err != nil || conv == nil {
		return false
	}
	if counter, ok := s.repo.(interface {
		CountMessagesAfter(ctx context.Context, conversationID uuid.UUID, afterMessageID *uuid.UUID) (int64, error)
	}); ok {
		count, err := counter.CountMessagesAfter(ctx, conversationID, conv.SummarizedUpToMessageID)
		if err == nil {
			return count >= summaryMessageThreshold
		}
	}
	msgs, err := s.pendingMessagesForSummary(ctx, conv)
	if err != nil {
		return false
	}
	return len(msgs) >= summaryMessageThreshold
}

func (s *Service) SummarizeConversation(ctx context.Context, businessID, conversationID uuid.UUID) error {
	if s == nil || s.conversationSummarizer == nil {
		return nil
	}
	ctx = observability.WithCorrelation(ctx, observability.Correlation{BusinessID: businessID.String()})
	// Concurrency safety: serialize per conversation in-process.
	s.summaryLocksMu.Lock()
	mu, ok := s.summaryLocks[conversationID]
	if !ok {
		mu = &sync.Mutex{}
		s.summaryLocks[conversationID] = mu
	}
	s.summaryLocksMu.Unlock()
	mu.Lock()
	defer mu.Unlock()

	summarize := func(conv *Conversation) (assistant.ConversationSummary, *uuid.UUID, error) {
		newMsgs, err := s.pendingMessagesForSummary(ctx, conv)
		if err != nil {
			return assistant.ConversationSummary{}, nil, err
		}
		if len(newMsgs) < summaryMessageThreshold {
			return assistant.ConversationSummary{}, nil, nil
		}
		previous := assistant.ConversationSummary{}
		_ = json.Unmarshal(conv.ConversationSummary, &previous)
		updated, err := s.conversationSummarizer.Summarize(ctx, previous, newMsgs)
		if err != nil {
			return assistant.ConversationSummary{}, nil, err
		}
		watermark := newMsgs[len(newMsgs)-1].ID
		return updated, &watermark, nil
	}

	// Database-level lock path: hold a row lock across load+summarize+save.
	type summaryLocker interface {
		UpdateConversationSummary(ctx context.Context, businessID, conversationID uuid.UUID, fn func(*Conversation) (assistant.ConversationSummary, *uuid.UUID, error)) error
	}
	if locker, ok := s.repo.(summaryLocker); ok {
		return locker.UpdateConversationSummary(ctx, businessID, conversationID, summarize)
	}

	// Fallback path (no DB lock support).
	conv, err := s.repo.GetConversationByID(ctx, businessID, conversationID)
	if err != nil || conv == nil {
		return err
	}
	prevWatermark := conv.SummarizedUpToMessageID
	updated, watermark, err := summarize(conv)
	if err != nil || watermark == nil {
		return err
	}
	// Optimistic concurrency: only write if the watermark has not moved since
	// we loaded it, so a concurrent job cannot overwrite a newer summary.
	if saver, ok := s.repo.(interface {
		SaveConversationSummaryConditional(ctx context.Context, businessID, conversationID uuid.UUID, summary assistant.ConversationSummary, watermark, expectedWatermark *uuid.UUID) (bool, error)
	}); ok {
		_, err := saver.SaveConversationSummaryConditional(ctx, businessID, conversationID, updated, watermark, prevWatermark)
		return err
	}
	return s.SaveConversationSummary(ctx, businessID, conversationID, updated, watermark)
}

// templateName returns the configured name for a template kind, or the
// built-in default when startup never set it (tests, local runs).
func (s *Service) templateName(kind string) string {
	if s == nil {
		return ""
	}
	switch kind {
	case TemplateOrderConfirmed:
		if s.templateOrderConfirmed != "" {
			return s.templateOrderConfirmed
		}
		return TemplateOrderConfirmed
	case TemplateDeliveryUpdate:
		if s.templateDeliveryUpdate != "" {
			return s.templateDeliveryUpdate
		}
		return TemplateDeliveryUpdate
	case TemplatePaymentReminder:
		if s.templatePaymentReminder != "" {
			return s.templatePaymentReminder
		}
		return TemplatePaymentReminder
	case TemplateAbandonedCart:
		if s.templateAbandonedCart != "" {
			return s.templateAbandonedCart
		}
		return TemplateAbandonedCart
	}
	return ""
}

func NewService(repo ConversationRepository, customerFinder CustomerFinder, whatsappSender WhatsAppMessageSender) *Service {
	return &Service{
		repo:           repo,
		customerFinder: customerFinder,
		whatsappSender: whatsappSender,
		now:            time.Now,
		hub:            NewHub(),
		summaryLocks:   make(map[uuid.UUID]*sync.Mutex),
	}
}

// SetPublicWebURL sets the customer-facing origin used in secure chat links.
// SetConversationCoalesceWindow sets how long a burst of inbound messages may
// accumulate before a turn starts.
func (s *Service) SetConversationCoalesceWindow(window time.Duration) {
	if window > 0 {
		s.coalesceWindow = window
	}
}

func (s *Service) conversationCoalesceDelay() time.Duration {
	if s.coalesceWindow > 0 {
		return s.coalesceWindow
	}
	return 1500 * time.Millisecond
}

func (s *Service) SetPublicWebURL(value string) {
	s.publicWebURL = strings.TrimRight(strings.TrimSpace(value), "/")
}

// OrderPageURLFor is exported for the orders module's progress posts: it
// mints the same signed customer order-page link the automatic messages use.
func (s *Service) OrderPageURLFor(businessID, orderID uuid.UUID) string {
	return s.orderPageURL(businessID, orderID)
}

// SetAssistantCheckout wires the order, payment and delivery gateways the AI
// assistant needs to turn a conversation cart into a priced, deliverable order.
// It may be called after NewService because the assistant resolves them lazily
// on each job.
func (s *Service) SetAssistantCheckout(orders OrderGateway, payments AssistantPaymentGateway, delivery DeliveryGateway) {
	s.orderGateway = orders
	s.paymentGateway = payments
	s.deliveryGateway = delivery
}

// SetCustomerAddresses gives checkout a way to reuse and store the customer's
// delivery addresses.
func (s *Service) SetCustomerAddresses(addresses CustomerAddressGateway) {
	s.customerAddresses = addresses
}

// SetDeliveryHubQuote makes the Delivery Hub engine the source of customer
// delivery prices.
func (s *Service) SetDeliveryHubQuote(gateway DeliveryHubQuoteGateway) {
	s.deliveryHubQuote = gateway
}

// SetPricing gives the assistant a policy-checked way to quote a line and make
// a time-boxed offer. Without it the assistant never discounts.
func (s *Service) SetPricing(pricing PricingGateway) {
	s.pricing = pricing
}

// SetEventHub replaces the in-process fan-out used for streamed chat updates.
func (s *Service) SetEventHub(hub *Hub) {
	if hub != nil {
		s.hub = hub
	}
}

// Subscribe observes persisted conversation changes. Missed in-process events
// are recovered by the clients' polling fallback.
func (s *Service) Subscribe(conversationID uuid.UUID) (<-chan Event, func()) {
	return s.hub.Subscribe(conversationID)
}

func (s *Service) ListConversations(ctx context.Context, businessID uuid.UUID, filter ConversationFilter) (*ConversationListResponse, error) {
	if businessID == uuid.Nil {
		return nil, apperrors.Invalid(fmt.Errorf("business_id is required"))
	}

	items, total, counts, err := s.repo.ListConversations(ctx, businessID, filter)
	if err != nil {
		return nil, err
	}

	limit := filter.Limit
	if limit <= 0 {
		limit = 20
	}

	return &ConversationListResponse{
		Items:  items,
		Total:  total,
		Counts: counts,
		Limit:  limit,
		Offset: filter.Offset,
	}, nil
}

// CreateConversation starts a browser conversation for an existing customer or
// an anonymous web visitor. It never creates a duplicate customer record.
func (s *Service) CreateConversation(ctx context.Context, businessID uuid.UUID, customerID *uuid.UUID) (*Conversation, error) {
	if businessID == uuid.Nil {
		return nil, apperrors.Invalid(fmt.Errorf("business_id is required"))
	}
	now := s.now().UTC()
	conv := &Conversation{
		BusinessID:      businessID,
		CustomerID:      customerID,
		Channel:         "web",
		Status:          ConversationStatusYou,
		LastMessageAt:   now,
		LastMessageText: "",
	}
	if err := s.repo.CreateConversation(ctx, conv); err != nil {
		return nil, err
	}
	return s.repo.GetConversationByID(ctx, businessID, conv.ID)
}

func (s *Service) GetConversation(ctx context.Context, businessID, convID uuid.UUID) (*Conversation, error) {
	if businessID == uuid.Nil || convID == uuid.Nil {
		return nil, apperrors.Invalid(fmt.Errorf("business_id and conversation_id are required"))
	}

	conv, err := s.repo.GetConversationByID(ctx, businessID, convID)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, apperrors.NotFound(fmt.Errorf("conversation not found"))
		}
		return nil, err
	}
	for index := range conv.Messages {
		conv.Messages[index] = s.presentMessage(ctx, businessID, &conv.Messages[index])
	}
	if online, err := s.repo.CustomerOnline(ctx, conv.ID); err == nil {
		conv.CustomerOnline = online
	}
	return conv, nil
}

// DeleteConversation permanently removes one conversation from a business and
// returns its attachment URLs so the caller can clean up stored media.
func (s *Service) DeleteConversation(ctx context.Context, businessID, convID uuid.UUID) ([]string, error) {
	if businessID == uuid.Nil || convID == uuid.Nil {
		return nil, apperrors.Invalid(fmt.Errorf("business_id and conversation_id are required"))
	}
	attachmentURLs, err := s.repo.DeleteConversation(ctx, businessID, convID)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, apperrors.NotFound(fmt.Errorf("conversation not found"))
		}
		return nil, err
	}
	s.hub.Publish(Event{
		Type:           "conversation.deleted",
		ConversationID: convID,
		Data:           map[string]any{"business_id": businessID.String()},
	})
	return attachmentURLs, nil
}

func (s *Service) UpdateStatus(ctx context.Context, businessID, convID uuid.UUID, dto UpdateConversationStatusDTO) (*Conversation, error) {
	conv, err := s.GetConversation(ctx, businessID, convID)
	if err != nil {
		return nil, err
	}

	switch dto.Status {
	case ConversationStatusNeedsHuman, ConversationStatusAssistant, ConversationStatusYou, ConversationStatusClosed:
		conv.Status = dto.Status
	default:
		return nil, apperrors.Invalid(fmt.Errorf("invalid conversation status: %s", dto.Status))
	}

	if dto.HandoverReason != "" {
		conv.HandoverReason = strings.TrimSpace(dto.HandoverReason)
	}

	update := func() error { return s.repo.UpdateConversation(ctx, conv) }
	if locker, ok := s.repo.(interface {
		WithConversationLock(context.Context, uuid.UUID, uuid.UUID, func() error) error
	}); ok {
		if err := locker.WithConversationLock(ctx, businessID, convID, update); err != nil {
			return nil, err
		}
	} else if err := update(); err != nil {
		return nil, err
	}
	return conv, nil
}

// withConversationTurn runs fn while holding the per-conversation lock shared
// with the AI assistant turn, so web checkout and address saves cannot race an
// assistant reply or a second web request for the same conversation. The
// callback context is marked as lock-held so nested assistant sends reuse the
// lock instead of taking it twice (which would self-deadlock).
func (s *Service) withConversationTurn(ctx context.Context, businessID, conversationID uuid.UUID, fn func(context.Context) error) error {
	lockedCtx := assistant.WithConversationLockHeld(ctx)
	if locker, ok := s.repo.(interface {
		WithConversationLock(context.Context, uuid.UUID, uuid.UUID, func() error) error
	}); ok {
		return locker.WithConversationLock(ctx, businessID, conversationID, func() error {
			return fn(lockedCtx)
		})
	}
	return fn(lockedCtx)
}

// freshConversation reloads one conversation so work done under the lock sees
// the latest draft and active order, never a stale copy loaded before the lock.
func (s *Service) freshConversation(ctx context.Context, businessID, conversationID uuid.UUID) (*Conversation, error) {
	conv, err := s.repo.GetConversationByID(ctx, businessID, conversationID)
	if err != nil {
		return nil, err
	}
	if conv == nil {
		return nil, apperrors.NotFound(fmt.Errorf("conversation not found"))
	}
	return conv, nil
}

func (s *Service) MarkAsRead(ctx context.Context, businessID, convID uuid.UUID) error {
	if businessID == uuid.Nil || convID == uuid.Nil {
		return apperrors.Invalid(fmt.Errorf("business_id and conversation_id are required"))
	}
	return s.repo.MarkAsRead(ctx, businessID, convID)
}

func (s *Service) HandleInboundWhatsApp(
	ctx context.Context,
	businessID uuid.UUID,
	connectionID *uuid.UUID,
	fromPhone string,
	text string,
	mediaURL string,
	mediaType string,
	providerMessageID string,
) (*ConversationMessage, error) {
	var db *gorm.DB
	if repository, ok := s.repo.(interface{ DB() *gorm.DB }); ok {
		db = repository.DB()
	}
	var message *ConversationMessage
	err := dbtx.Transaction(ctx, db, func(txCtx context.Context) error {
		var err error
		message, err = s.handleInboundWhatsApp(txCtx, businessID, connectionID, fromPhone, text, mediaURL, mediaType, providerMessageID)
		return err
	})
	if err != nil {
		return nil, err
	}
	return message, nil
}

// handleInboundWhatsApp performs customer, conversation, message and outbox
// writes under the caller-owned transaction established by HandleInboundWhatsApp.
func (s *Service) handleInboundWhatsApp(
	ctx context.Context,
	businessID uuid.UUID,
	connectionID *uuid.UUID,
	fromPhone string,
	text string,
	mediaURL string,
	mediaType string,
	providerMessageID string,
) (*ConversationMessage, error) {
	if businessID == uuid.Nil {
		return nil, apperrors.Invalid(fmt.Errorf("business_id is required"))
	}

	cleanPhone := strings.TrimSpace(fromPhone)
	if cleanPhone == "" {
		return nil, apperrors.Invalid(fmt.Errorf("sender phone is required"))
	}

	// 1. Find or create Customer profile
	var customerID *uuid.UUID
	if s.customerFinder != nil {
		cust, err := s.customerFinder.FindOrCreateByPhone(ctx, businessID, cleanPhone)
		if err == nil && cust != nil {
			customerID = &cust.ID
		}
	}

	// 2. Find open conversation or create new one
	var conv *Conversation
	if customerID != nil {
		conv, _ = s.repo.FindOpenForCustomer(ctx, businessID, *customerID, "whatsapp")
	}

	now := s.now().UTC()
	if conv == nil {
		conv = &Conversation{
			BusinessID:          businessID,
			CustomerID:          customerID,
			Channel:             "whatsapp",
			ChannelConnectionID: connectionID,
			Status:              ConversationStatusAssistant,
			LastMessageText:     strings.TrimSpace(text),
			LastMessageAt:       now,
			UnreadCount:         1,
		}
		if err := s.repo.CreateConversation(ctx, conv); err != nil {
			return nil, fmt.Errorf("create conversation for inbound message: %w", err)
		}
	} else {
		conv.LastMessageText = strings.TrimSpace(text)
		conv.LastMessageAt = now
		conv.UnreadCount++
		if connectionID != nil {
			conv.ChannelConnectionID = connectionID
		}
		_ = s.repo.UpdateConversation(ctx, conv)
	}

	// 3. Save message
	messageType := MessageTypeText
	switch strings.ToLower(strings.TrimSpace(mediaType)) {
	case "image":
		messageType = MessageTypeImage
	case "audio":
		messageType = MessageTypeAudio
	case "video":
		messageType = MessageTypeVideo
	case "document":
		messageType = MessageTypeDocument
	case "sticker":
		messageType = MessageTypeSticker
	}
	if strings.TrimSpace(mediaURL) != "" || strings.TrimSpace(mediaType) != "" {
		if messageType == MessageTypeText {
			messageType = MessageTypeDocument
		}
	}
	if strings.TrimSpace(text) == "" {
		switch messageType {
		case MessageTypeAudio:
			text = "[audio]"
		case MessageTypeVideo:
			text = "[video]"
		case MessageTypeDocument:
			text = "[document]"
		case MessageTypeSticker:
			text = "[sticker]"
		case MessageTypeImage:
			text = "[image]"
		}
	}
	msg := &ConversationMessage{
		ConversationID:    conv.ID,
		BusinessID:        businessID,
		SenderRole:        SenderRoleCustomer,
		SenderID:          cleanPhone,
		Text:              strings.TrimSpace(text),
		MessageType:       messageType,
		MediaType:         strings.TrimSpace(mediaType),
		MediaURL:          strings.TrimSpace(mediaURL),
		ProviderMessageID: strings.TrimSpace(providerMessageID),
		Status:            "delivered",
		ProcessingStatus:  "pending",
	}
	if strings.TrimSpace(mediaURL) != "" {
		msg.MessageType = MessageTypeImage
		if msg.Text == "" {
			msg.Text = "Photo"
		}
	}

	if err := s.repo.CreateMessage(ctx, msg); err != nil {
		return nil, fmt.Errorf("save inbound message: %w", err)
	}
	if scheduler, ok := s.repo.(interface {
		ScheduleConversationTurn(context.Context, uuid.UUID, uuid.UUID, time.Duration) error
	}); ok {
		if err := scheduler.ScheduleConversationTurn(ctx, businessID, conv.ID, s.conversationCoalesceDelay()); err != nil {
			return nil, fmt.Errorf("schedule inbound message turn: %w", err)
		}
	}
	if s.eventSink != nil {
		messageData := map[string]any{
			"business_id": businessID.String(),
			"message": map[string]any{
				"conversation_id":     conv.ID.String(),
				"provider_message_id": providerMessageID,
				"text":                msg.Text,
				"from":                cleanPhone,
				"media_type":          msg.MediaType,
				"media_url":           msg.MediaURL,
				"received_at":         now,
			},
		}
		dedupeKey := fmt.Sprintf("%s:message:%s", businessID, providerMessageID)
		if strings.TrimSpace(providerMessageID) == "" {
			dedupeKey = fmt.Sprintf("%s:message:%s", businessID, msg.ID)
		}
		if err := s.eventSink.EmitEvent(ctx, businessID, "message.received", messageData, dedupeKey); err != nil {
			return nil, fmt.Errorf("create inbound message event: %w", err)
		}
	}

	// Notify live dashboard SSE listeners immediately when an inbound WhatsApp
	// message lands in the inbox.
	s.hub.Publish(Event{Type: "message.created", ConversationID: conv.ID, Data: map[string]any{"message_id": msg.ID.String()}})
	s.hub.Publish(Event{Type: "conversation.updated", ConversationID: conv.ID, Data: map[string]any{
		"last_message_text": msg.Text,
		"last_message_at":   conv.LastMessageAt,
		"unread_count":      conv.UnreadCount,
		"status":            conv.Status,
	}})

	return msg, nil
}
