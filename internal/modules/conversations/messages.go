package conversations

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/kuipid01/bizup/internal/database/models"
	"github.com/kuipid01/bizup/internal/modules/integrations/whatsapp"
	apperrors "github.com/kuipid01/bizup/internal/platform/errors"
)

const maxMessageAttachments = 10

func (s *Service) SendMerchantReply(ctx context.Context, businessID, convID uuid.UUID, dto SendMessageDTO) (*ConversationMessage, error) {
	conv, err := s.GetConversation(ctx, businessID, convID)
	if err != nil {
		return nil, err
	}
	return s.createMessage(ctx, conv, SenderRoleYou, dto, "")
}

func (s *Service) createMessage(
	ctx context.Context,
	conv *Conversation,
	sender SenderRole,
	dto SendMessageDTO,
	senderID string,
) (*ConversationMessage, error) {
	clientID := strings.TrimSpace(dto.ClientID)
	if clientID != "" {
		existing, err := s.repo.FindMessageByClientID(ctx, conv.ID, clientID)
		if err != nil {
			return nil, err
		}
		if existing != nil {
			return existing, nil
		}
	}

	messageType, metadata, text, attachmentIDs, err := s.prepareMessage(ctx, conv, dto)
	if err != nil {
		return nil, err
	}
	rawMetadata, err := json.Marshal(metadata)
	if err != nil {
		return nil, apperrors.Invalid(fmt.Errorf("message metadata is invalid"))
	}

	msg := &ConversationMessage{
		ConversationID: conv.ID,
		BusinessID:     conv.BusinessID,
		SenderRole:     sender,
		SenderID:       senderID,
		Text:           text,
		MessageType:    messageType,
		Metadata:       models.JSONB(rawMetadata),
		ClientID:       clientID,
		Status:         "sent",
	}
	if len(attachmentIDs) > 0 {
		first, err := s.repo.GetAttachment(ctx, conv.ID, attachmentIDs[0])
		if err != nil || first == nil {
			return nil, apperrors.Invalid(fmt.Errorf("attachment not found"))
		}
		msg.MediaType = "image"
		msg.MediaURL = first.URL
	} else if mediaURL := strings.TrimSpace(dto.MediaURL); mediaURL != "" {
		msg.MediaType = "image"
		msg.MediaURL = mediaURL
	}

	if len(attachmentIDs) > 0 {
		err = s.repo.CreateMessageWithAttachments(ctx, msg, attachmentIDs)
	} else {
		err = s.repo.CreateMessage(ctx, msg)
	}
	if err != nil {
		return nil, fmt.Errorf("record conversation message: %w", err)
	}

	if sender == SenderRoleYou {
		s.dispatchWhatsApp(ctx, conv, msg)
	}

	if sender == SenderRoleCustomer {
		conv.Status = ConversationStatusNeedsHuman
		conv.UnreadCount++
	} else {
		conv.Status = ConversationStatusYou
		conv.MerchantLastReadAt = timePtr(s.now().UTC())
	}
	conv.LastMessageText = messageSummary(msg)
	conv.LastMessageAt = s.now().UTC()
	_ = s.repo.UpdateConversation(ctx, conv)
	if len(attachmentIDs) > 0 {
		msg.Attachments = s.attachmentsForMessage(ctx, conv.ID, msg.ID)
	}

	s.hub.Publish(Event{Type: "message.created", ConversationID: conv.ID, Data: map[string]any{"message_id": msg.ID.String()}})
	s.hub.Publish(Event{Type: "conversation.updated", ConversationID: conv.ID, Data: map[string]any{
		"last_message_text": msg.Text,
		"last_message_at":   conv.LastMessageAt,
		"unread_count":      conv.UnreadCount,
		"status":            conv.Status,
	}})
	return msg, nil
}

func (s *Service) prepareMessage(ctx context.Context, conv *Conversation, dto SendMessageDTO) (MessageType, map[string]any, string, []uuid.UUID, error) {
	text := strings.TrimSpace(dto.Text)
	messageType := MessageType(strings.ToUpper(strings.TrimSpace(dto.MessageType)))
	if messageType == "" {
		if len(dto.AttachmentIDs) > 0 || strings.TrimSpace(dto.MediaURL) != "" {
			messageType = MessageTypeImage
		} else {
			messageType = MessageTypeText
		}
	}
	metadata := cloneMetadata(dto.Metadata)

	attachmentIDs, err := parseAttachmentIDs(dto.AttachmentIDs)
	if err != nil {
		return "", nil, "", nil, err
	}
	if len(attachmentIDs) > maxMessageAttachments {
		return "", nil, "", nil, apperrors.Invalid(fmt.Errorf("you can attach up to %d images at once", maxMessageAttachments))
	}

	switch messageType {
	case MessageTypeText:
		if text == "" {
			return "", nil, "", nil, apperrors.Invalid(fmt.Errorf("message text is required"))
		}
	case MessageTypeImage:
		if len(attachmentIDs) != 1 && strings.TrimSpace(dto.MediaURL) == "" {
			return "", nil, "", nil, apperrors.Invalid(fmt.Errorf("one image is required"))
		}
		if mediaURL := strings.TrimSpace(dto.MediaURL); mediaURL != "" && !safeURL(mediaURL) {
			return "", nil, "", nil, apperrors.Invalid(fmt.Errorf("the image URL is invalid"))
		}
		if text == "" {
			text = "Photo"
		}
	case MessageTypeImageGallery:
		images := stringSlice(metadata["images"])
		if len(attachmentIDs) < 2 && len(images) < 2 {
			return "", nil, "", nil, apperrors.Invalid(fmt.Errorf("a gallery needs at least two images"))
		}
		for _, image := range images {
			if !safeURL(image) {
				return "", nil, "", nil, apperrors.Invalid(fmt.Errorf("gallery contains an invalid image URL"))
			}
		}
		if text == "" {
			text = "Shared photos"
		}
	case MessageTypeProduct:
		productID, parseErr := uuid.Parse(firstNonEmpty(dto.ProductID, stringValue(metadata["product_id"])))
		if parseErr != nil {
			return "", nil, "", nil, apperrors.Invalid(fmt.Errorf("a valid product is required"))
		}
		card, cardErr := s.repo.ProductCard(ctx, conv.BusinessID, productID)
		if cardErr != nil {
			return "", nil, "", nil, cardErr
		}
		if card == nil {
			return "", nil, "", nil, apperrors.NotFound(fmt.Errorf("product not found"))
		}
		metadata = card
		metadata["url"] = s.productURL(conv.BusinessID, productID)
		if text == "" {
			text = "Shared a product"
		}
	case MessageTypeLink:
		target := firstNonEmpty(stringValue(metadata["url"]), dto.MediaURL)
		if !safeURL(target) {
			return "", nil, "", nil, apperrors.Invalid(fmt.Errorf("enter a valid http or https link"))
		}
		metadata["url"] = target
		if text == "" {
			text = "Shared a link"
		}
	case MessageTypeConversationLink:
		target := stringValue(metadata["url"])
		grantID, parseErr := uuid.Parse(stringValue(metadata["grant_id"]))
		if parseErr != nil || !safeURL(target) {
			return "", nil, "", nil, apperrors.Invalid(fmt.Errorf("a valid conversation link is required"))
		}
		grant, grantErr := s.repo.GetAccessGrant(ctx, conv.BusinessID, conv.ID, grantID)
		if grantErr != nil {
			return "", nil, "", nil, grantErr
		}
		if grant == nil || grant.RevokedAt != nil || !grant.ExpiresAt.After(s.now().UTC()) {
			return "", nil, "", nil, apperrors.Invalid(fmt.Errorf("that conversation link is no longer active"))
		}
		if s.publicWebURL != "" && !strings.HasPrefix(target, s.publicWebURL+"/chat/") {
			return "", nil, "", nil, apperrors.Invalid(fmt.Errorf("conversation link does not belong to this app"))
		}
		if text == "" {
			text = "Secure conversation link"
		}
	case MessageTypeSystem:
		return "", nil, "", nil, apperrors.Invalid(fmt.Errorf("system messages cannot be sent directly"))
	default:
		return "", nil, "", nil, apperrors.Invalid(fmt.Errorf("unsupported message type"))
	}

	return messageType, metadata, text, attachmentIDs, nil
}

func (s *Service) dispatchWhatsApp(ctx context.Context, conv *Conversation, msg *ConversationMessage) {
	if conv.Channel != "whatsapp" || s.whatsappSender == nil || conv.ChannelConnectionID == nil {
		return
	}
	recipient := ""
	if conv.Customer != nil && conv.Customer.Phone != nil {
		recipient = *conv.Customer.Phone
	}
	if recipient == "" {
		return
	}
	text := msg.Text
	if msg.MessageType == MessageTypeProduct || msg.MessageType == MessageTypeLink || msg.MessageType == MessageTypeConversationLink {
		var metadata map[string]any
		_ = json.Unmarshal(msg.Metadata, &metadata)
		if target := stringValue(metadata["url"]); target != "" {
			text = strings.TrimSpace(text + " " + target)
		}
	}
	delivery, err := s.whatsappSender.SendMessage(ctx, whatsapp.SendMessageRequest{
		ConnectionID: *conv.ChannelConnectionID,
		Recipient:    recipient,
		Text:         text,
		MediaURL:     msg.MediaURL,
	})
	if err == nil && delivery != nil {
		msg.ProviderMessageID = delivery.ProviderMessageID
		msg.Status = string(delivery.Status)
	}
}

func (s *Service) presentMessage(ctx context.Context, businessID uuid.UUID, msg *ConversationMessage) ConversationMessage {
	copy := *msg
	copy.MessageType = storedMessageType(copy.MessageType)
	if len(copy.Attachments) == 0 {
		copy.Attachments = s.attachmentsForMessage(ctx, msg.ConversationID, msg.ID)
	}
	if copy.MessageType == MessageTypeProduct {
		var metadata map[string]any
		_ = json.Unmarshal(copy.Metadata, &metadata)
		if productID, err := uuid.Parse(stringValue(metadata["product_id"])); err == nil {
			card, cardErr := s.repo.ProductCard(ctx, businessID, productID)
			if cardErr == nil {
				if card == nil {
					metadata["available"] = false
					card = metadata
				}
				if oldURL := stringValue(metadata["url"]); oldURL != "" {
					card["url"] = oldURL
				}
				raw, _ := json.Marshal(card)
				copy.Metadata = models.JSONB(raw)
			}
		}
	}
	return copy
}

func storedMessageType(value MessageType) MessageType {
	switch strings.ToUpper(strings.TrimSpace(string(value))) {
	case "IMAGE":
		return MessageTypeImage
	case "IMAGE_GALLERY":
		return MessageTypeImageGallery
	case "PRODUCT":
		return MessageTypeProduct
	case "LINK":
		return MessageTypeLink
	case "CONVERSATION_LINK":
		return MessageTypeConversationLink
	case "SYSTEM":
		return MessageTypeSystem
	default:
		return MessageTypeText
	}
}

func (s *Service) attachmentsForMessage(ctx context.Context, conversationID, messageID uuid.UUID) []ConversationAttachment {
	var attachments []ConversationAttachment
	_ = s.attachmentsQuery(ctx, conversationID, messageID, &attachments)
	if attachments == nil {
		attachments = []ConversationAttachment{}
	}
	return attachments
}

// attachmentsQuery is implemented by the repository through a small adapter
// below; keeping it separate makes message presentation testable.
func (s *Service) attachmentsQuery(ctx context.Context, conversationID, messageID uuid.UUID, out *[]ConversationAttachment) error {
	if repo, ok := s.repo.(interface {
		ListMessageAttachments(context.Context, uuid.UUID, uuid.UUID) ([]ConversationAttachment, error)
	}); ok {
		values, err := repo.ListMessageAttachments(ctx, conversationID, messageID)
		if err != nil {
			return err
		}
		*out = values
		return nil
	}
	return nil
}

func (s *Service) AddSystemMessage(ctx context.Context, businessID, convID uuid.UUID, event string, metadata map[string]any) (*ConversationMessage, error) {
	conv, err := s.GetConversation(ctx, businessID, convID)
	if err != nil {
		return nil, err
	}
	if metadata == nil {
		metadata = map[string]any{}
	}
	metadata["event"] = event
	raw, _ := json.Marshal(metadata)
	msg := &ConversationMessage{
		ConversationID: conv.ID, BusinessID: conv.BusinessID, SenderRole: SenderRoleSystem,
		MessageType: MessageTypeSystem, Text: event, Metadata: models.JSONB(raw), Status: "sent",
	}
	if err := s.repo.CreateMessage(ctx, msg); err != nil {
		return nil, err
	}
	conv.LastMessageText = messageSummary(msg)
	conv.LastMessageAt = s.now().UTC()
	_ = s.repo.UpdateConversation(ctx, conv)
	s.hub.Publish(Event{Type: "message.created", ConversationID: conv.ID, Data: map[string]any{"message_id": msg.ID.String()}})
	return msg, nil
}

func (s *Service) productURL(businessID, productID uuid.UUID) string {
	path := fmt.Sprintf("/store/%s/products/%s", businessID, productID)
	if s.publicWebURL == "" {
		return path
	}
	return s.publicWebURL + path
}

func messageSummary(msg *ConversationMessage) string {
	switch msg.MessageType {
	case MessageTypeImage:
		return "Photo"
	case MessageTypeImageGallery:
		return "Shared photos"
	case MessageTypeProduct:
		return "Shared a product"
	case MessageTypeLink:
		return "Shared a link"
	case MessageTypeConversationLink:
		return "Secure conversation link"
	case MessageTypeSystem:
		return msg.Text
	default:
		return msg.Text
	}
}

func parseAttachmentIDs(values []string) ([]uuid.UUID, error) {
	ids := make([]uuid.UUID, 0, len(values))
	seen := map[uuid.UUID]bool{}
	for _, value := range values {
		id, err := uuid.Parse(strings.TrimSpace(value))
		if err != nil {
			return nil, apperrors.Invalid(fmt.Errorf("invalid attachment id"))
		}
		if !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	return ids, nil
}

func cloneMetadata(input map[string]any) map[string]any {
	output := make(map[string]any, len(input)+2)
	for key, value := range input {
		output[key] = value
	}
	return output
}

func stringValue(value any) string {
	if value == nil {
		return ""
	}
	return strings.TrimSpace(fmt.Sprint(value))
}

func stringSlice(value any) []string {
	switch values := value.(type) {
	case []string:
		return values
	case []any:
		result := make([]string, 0, len(values))
		for _, item := range values {
			result = append(result, stringValue(item))
		}
		return result
	default:
		return nil
	}
}

func safeURL(value string) bool {
	parsed, err := url.Parse(strings.TrimSpace(value))
	return err == nil && (parsed.Scheme == "http" || parsed.Scheme == "https") && parsed.Host != ""
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	return ""
}

func timePtr(value time.Time) *time.Time { return &value }
