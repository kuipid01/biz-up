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
	"github.com/kuipid01/bizup/internal/modules/integrations/whatsapp"
	apperrors "github.com/kuipid01/bizup/internal/platform/errors"
)

type ConversationRepository interface {
	CreateConversation(ctx context.Context, conv *Conversation) error
	GetConversationByID(ctx context.Context, businessID, convID uuid.UUID) (*Conversation, error)
	FindOpenForCustomer(ctx context.Context, businessID, customerID uuid.UUID, channel string) (*Conversation, error)
	ListConversations(ctx context.Context, businessID uuid.UUID, filter ConversationFilter) ([]ConversationListItem, int64, ConversationCounts, error)
	UpdateConversation(ctx context.Context, conv *Conversation) error
	CreateMessage(ctx context.Context, msg *ConversationMessage) error
	ListMessages(ctx context.Context, conversationID uuid.UUID, limit, offset int) ([]ConversationMessage, error)
	MarkAsRead(ctx context.Context, businessID, convID uuid.UUID) error
}

type CustomerFinder interface {
	FindOrCreateByPhone(ctx context.Context, businessID uuid.UUID, phone string) (*customers.Customer, error)
}

type WhatsAppMessageSender interface {
	SendMessage(ctx context.Context, req whatsapp.SendMessageRequest) (*models.ChannelMessageDelivery, error)
}

type Service struct {
	repo           ConversationRepository
	customerFinder CustomerFinder
	whatsappSender WhatsAppMessageSender
	now            func() time.Time
}

func NewService(repo ConversationRepository, customerFinder CustomerFinder, whatsappSender WhatsAppMessageSender) *Service {
	return &Service{
		repo:           repo,
		customerFinder: customerFinder,
		whatsappSender: whatsappSender,
		now:            time.Now,
	}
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
	return conv, nil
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

func (s *Service) SendMerchantReply(ctx context.Context, businessID, convID uuid.UUID, dto SendMessageDTO) (*ConversationMessage, error) {
	conv, err := s.GetConversation(ctx, businessID, convID)
	if err != nil {
		return nil, err
	}

	text := strings.TrimSpace(dto.Text)
	if text == "" && strings.TrimSpace(dto.MediaURL) == "" {
		return nil, apperrors.Invalid(fmt.Errorf("message text or media_url is required"))
	}

	msg := &ConversationMessage{
		ConversationID: conv.ID,
		BusinessID:     businessID,
		SenderRole:     SenderRoleYou,
		Text:           text,
		MediaType:      strings.TrimSpace(dto.MediaType),
		MediaURL:       strings.TrimSpace(dto.MediaURL),
		Status:         "sent",
	}

	// 1. Dispatch outbound message to customer WhatsApp if configured
	if conv.Channel == "whatsapp" && s.whatsappSender != nil && conv.ChannelConnectionID != nil {
		recipient := ""
		if conv.Customer != nil && conv.Customer.Phone != nil {
			recipient = *conv.Customer.Phone
		}
		if recipient != "" {
			delivery, sendErr := s.whatsappSender.SendMessage(ctx, whatsapp.SendMessageRequest{
				ConnectionID: *conv.ChannelConnectionID,
				Recipient:    recipient,
				Text:         text,
				MediaURL:     dto.MediaURL,
			})
			if sendErr == nil && delivery != nil {
				msg.ProviderMessageID = delivery.ProviderMessageID
				msg.Status = string(delivery.Status)
			}
		}
	}

	// 2. Save conversation message
	if err := s.repo.CreateMessage(ctx, msg); err != nil {
		return nil, fmt.Errorf("record conversation message: %w", err)
	}

	// 3. Update conversation state (takeover by human merchant)
	conv.Status = ConversationStatusYou
	conv.LastMessageText = text
	conv.LastMessageAt = s.now().UTC()
	_ = s.repo.UpdateConversation(ctx, conv)

	return msg, nil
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
		MediaType:         strings.TrimSpace(mediaType),
		MediaURL:          strings.TrimSpace(mediaURL),
		ProviderMessageID: strings.TrimSpace(providerMessageID),
		Status:            "delivered",
	}

	if err := s.repo.CreateMessage(ctx, msg); err != nil {
		return nil, fmt.Errorf("save inbound message: %w", err)
	}

	return msg, nil
}

