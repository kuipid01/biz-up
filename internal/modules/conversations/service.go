package conversations

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"github.com/kuipid01/bizup/internal/database/models"
	"github.com/kuipid01/bizup/internal/modules/customers"
	"github.com/kuipid01/bizup/internal/modules/deliveryhub"
	"github.com/kuipid01/bizup/internal/modules/integrations/whatsapp"
	apperrors "github.com/kuipid01/bizup/internal/platform/errors"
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
	}
}

// SetPublicWebURL sets the customer-facing origin used in secure chat links.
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

	if err := s.repo.UpdateConversation(ctx, conv); err != nil {
		return nil, err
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
	msg := &ConversationMessage{
		ConversationID:    conv.ID,
		BusinessID:        businessID,
		SenderRole:        SenderRoleCustomer,
		SenderID:          cleanPhone,
		Text:              strings.TrimSpace(text),
		MessageType:       MessageTypeText,
		MediaType:         strings.TrimSpace(mediaType),
		MediaURL:          strings.TrimSpace(mediaURL),
		ProviderMessageID: strings.TrimSpace(providerMessageID),
		Status:            "delivered",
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
