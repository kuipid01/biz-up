package conversations

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"github.com/kuipid01/bizup/internal/database/models"
	"github.com/kuipid01/bizup/internal/modules/customers"
	apperrors "github.com/kuipid01/bizup/internal/platform/errors"
)

const (
	defaultGrantTTL   = 24 * time.Hour
	defaultSessionTTL = 12 * time.Hour
	maxGrantTTL       = 7 * 24 * time.Hour
)

func hashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

func randomToken(bytes int) (string, error) {
	buffer := make([]byte, bytes)
	if _, err := rand.Read(buffer); err != nil {
		return "", fmt.Errorf("generate secure token: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(buffer), nil
}

func randomVerificationCode() (string, error) {
	buffer := make([]byte, 4)
	if _, err := rand.Read(buffer); err != nil {
		return "", fmt.Errorf("generate verification code: %w", err)
	}
	value := int(buffer[0])<<24 | int(buffer[1])<<16 | int(buffer[2])<<8 | int(buffer[3])
	if value < 0 {
		value = -value
	}
	return fmt.Sprintf("%06d", value%1000000), nil
}

func (s *Service) CreateAccessGrant(ctx context.Context, businessID, convID, userID uuid.UUID, dto CreateAccessGrantDTO) (*AccessGrantView, error) {
	conv, err := s.GetConversation(ctx, businessID, convID)
	if err != nil {
		return nil, err
	}
	if conv.Status == ConversationStatusClosed {
		return nil, apperrors.Invalid(fmt.Errorf("reopen the conversation before creating a link"))
	}

	ttl := defaultGrantTTL
	if dto.ExpiresInHours > 0 {
		ttl = time.Duration(dto.ExpiresInHours) * time.Hour
	}
	if ttl > maxGrantTTL {
		return nil, apperrors.Invalid(fmt.Errorf("links can stay active for at most 7 days"))
	}
	if ttl < 15*time.Minute {
		return nil, apperrors.Invalid(fmt.Errorf("links must stay active for at least 15 minutes"))
	}

	token, err := randomToken(32)
	if err != nil {
		return nil, err
	}
	grant := &ConversationAccessGrant{
		BusinessID: businessID, ConversationID: convID,
		TokenHash: hashToken(token), ExpiresAt: s.now().UTC().Add(ttl),
		AllowReplies:        dto.AllowReplies == nil || *dto.AllowReplies,
		AllowUploads:        dto.AllowUploads == nil || *dto.AllowUploads,
		RequireVerification: dto.RequireVerification,
		CreatedByUserID:     &userID,
	}
	verificationCode := ""
	if grant.RequireVerification {
		verificationCode, err = randomVerificationCode()
		if err != nil {
			return nil, err
		}
		grant.VerificationHash = hashToken(token + ":" + verificationCode)
	}
	if err := s.repo.CreateAccessGrant(ctx, grant); err != nil {
		return nil, err
	}

	link := s.chatURL(token)
	s.audit(ctx, businessID, convID, "merchant", userID.String(), "access_link.created", map[string]any{
		"grant_id": grant.ID.String(), "expires_at": grant.ExpiresAt,
	})
	s.hub.Publish(Event{Type: "conversation.updated", ConversationID: convID, Data: map[string]any{"access_links_changed": true}})
	return &AccessGrantView{
		ID: grant.ID, ConversationID: convID, URL: link, ExpiresAt: grant.ExpiresAt,
		AllowReplies: grant.AllowReplies, AllowUploads: grant.AllowUploads,
		RequireVerification: grant.RequireVerification, VerificationCode: verificationCode,
		CreatedAt: grant.CreatedAt,
	}, nil
}

func (s *Service) ListAccessGrants(ctx context.Context, businessID, convID uuid.UUID) ([]AccessGrantView, error) {
	if _, err := s.GetConversation(ctx, businessID, convID); err != nil {
		return nil, err
	}
	grants, err := s.repo.ListAccessGrants(ctx, businessID, convID)
	if err != nil {
		return nil, err
	}
	now := s.now().UTC()
	result := make([]AccessGrantView, 0, len(grants))
	for _, grant := range grants {
		result = append(result, AccessGrantView{
			ID: grant.ID, ConversationID: grant.ConversationID, ExpiresAt: grant.ExpiresAt,
			RevokedAt: grant.RevokedAt, AllowReplies: grant.AllowReplies,
			AllowUploads: grant.AllowUploads, RequireVerification: grant.RequireVerification,
			LastUsedAt: grant.LastUsedAt, CreatedAt: grant.CreatedAt,
			Revoked: grant.RevokedAt != nil || !grant.ExpiresAt.After(now),
		})
	}
	return result, nil
}

func (s *Service) RevokeAccessGrant(ctx context.Context, businessID, convID, grantID, userID uuid.UUID) error {
	if err := s.repo.RevokeAccessGrant(ctx, businessID, convID, grantID); err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return apperrors.NotFound(fmt.Errorf("active conversation link not found"))
		}
		return err
	}
	s.audit(ctx, businessID, convID, "merchant", userID.String(), "access_link.revoked", map[string]any{"grant_id": grantID.String()})
	s.hub.Publish(Event{Type: "access.revoked", ConversationID: convID, Data: map[string]any{"grant_id": grantID.String()}})
	return nil
}

func (s *Service) ExchangeAccessToken(ctx context.Context, token, verificationCode string) (string, *ConversationSession, error) {
	token = strings.TrimSpace(token)
	if token == "" {
		return "", nil, apperrors.Unauthenticated(fmt.Errorf("conversation link is required"))
	}
	grant, err := s.repo.GetAccessGrantByHash(ctx, hashToken(token))
	if err != nil {
		return "", nil, err
	}
	if grant == nil || grant.RevokedAt != nil {
		return "", nil, apperrors.WithCode(apperrors.Unauthenticated(nil), "chat_link_invalid", "This conversation link is no longer valid. Ask the business for a new one.")
	}
	now := s.now().UTC()
	if !grant.ExpiresAt.After(now) {
		return "", nil, apperrors.WithCode(apperrors.Unauthenticated(nil), "chat_link_expired", "This conversation link has expired. Ask the business for a new one.")
	}
	if grant.RequireVerification {
		if subtle.ConstantTimeCompare([]byte(grant.VerificationHash), []byte(hashToken(token+":"+strings.TrimSpace(verificationCode)))) != 1 {
			return "", nil, apperrors.WithCode(apperrors.Unauthenticated(nil), "chat_verification_failed", "That verification code is incorrect.")
		}
	}
	conv, err := s.repo.GetConversationByID(ctx, grant.BusinessID, grant.ConversationID)
	if err != nil || conv.Status == ConversationStatusClosed {
		return "", nil, apperrors.WithCode(apperrors.Unauthenticated(nil), "chat_conversation_unavailable", "This conversation is no longer available.")
	}

	sessionToken, err := randomToken(32)
	if err != nil {
		return "", nil, err
	}
	expiresAt := now.Add(defaultSessionTTL)
	if grant.ExpiresAt.Before(expiresAt) {
		expiresAt = grant.ExpiresAt
	}
	session := &ConversationSession{
		AccessGrantID: grant.ID, BusinessID: grant.BusinessID, ConversationID: grant.ConversationID,
		TokenHash: hashToken(sessionToken), ExpiresAt: expiresAt, LastSeenAt: now,
	}
	if err := s.repo.CreateSession(ctx, session); err != nil {
		return "", nil, err
	}
	_ = s.repo.TouchGrant(ctx, grant.ID)
	s.audit(ctx, grant.BusinessID, grant.ConversationID, "customer", session.ID.String(), "session.exchanged", map[string]any{"grant_id": grant.ID.String()})
	s.hub.Publish(Event{Type: "customer.online", ConversationID: grant.ConversationID, Data: map[string]any{}})
	return sessionToken, session, nil
}

func (s *Service) AuthenticateSession(ctx context.Context, rawToken string) (*ConversationSession, *ConversationAccessGrant, *Conversation, error) {
	if strings.TrimSpace(rawToken) == "" {
		return nil, nil, nil, apperrors.Unauthenticated(nil)
	}
	session, err := s.repo.GetSessionByHash(ctx, hashToken(strings.TrimSpace(rawToken)))
	if err != nil {
		return nil, nil, nil, err
	}
	now := s.now().UTC()
	if session == nil || session.RevokedAt != nil || !session.ExpiresAt.After(now) {
		return nil, nil, nil, apperrors.WithCode(apperrors.Unauthenticated(nil), "chat_session_expired", "Your chat session has ended. Open your secure link again.")
	}
	grant, err := s.repo.GetAccessGrant(ctx, session.BusinessID, session.ConversationID, session.AccessGrantID)
	if err != nil {
		return nil, nil, nil, err
	}
	if grant == nil || grant.RevokedAt != nil || !grant.ExpiresAt.After(now) {
		_ = s.repo.RevokeSession(ctx, session.ID)
		return nil, nil, nil, apperrors.WithCode(apperrors.Unauthenticated(nil), "chat_access_revoked", "Access to this conversation has ended. Ask the business for a new link.")
	}
	conv, err := s.repo.GetConversationByID(ctx, session.BusinessID, session.ConversationID)
	if err != nil || conv.Status == ConversationStatusClosed {
		return nil, nil, nil, apperrors.WithCode(apperrors.Unauthenticated(nil), "chat_conversation_unavailable", "This conversation is no longer available.")
	}
	_ = s.repo.TouchSession(ctx, session.ID)
	return session, grant, conv, nil
}

func (s *Service) PublicSession(ctx context.Context, session *ConversationSession, grant *ConversationAccessGrant, conv *Conversation, before *time.Time) (*PublicSessionResponse, error) {
	business, err := s.repo.GetBusiness(ctx, session.BusinessID)
	if err != nil || business == nil {
		return nil, apperrors.NotFound(fmt.Errorf("business not found"))
	}
	messages, err := s.repo.ListMessagesBefore(ctx, conv.ID, before, 50)
	if err != nil {
		return nil, err
	}
	unread, err := s.repo.CustomerUnreadCount(ctx, conv.ID)
	if err != nil {
		return nil, err
	}
	return &PublicSessionResponse{
		SessionID: session.ID, ExpiresAt: session.ExpiresAt, Business: *business,
		ConversationID: conv.ID, CustomerName: customerDisplayName(conv.Customer),
		AllowReplies: grant.AllowReplies, AllowUploads: grant.AllowUploads,
		Messages: s.publicMessages(ctx, conv.BusinessID, messages), UnreadCount: int(unread),
		CustomerLastReadAt: conv.CustomerLastReadAt, MerchantLastReadAt: conv.MerchantLastReadAt,
		HasMore: len(messages) == 50,
	}, nil
}

func (s *Service) PublicMessages(ctx context.Context, conv *Conversation, before *time.Time) (*PublicMessagesResponse, error) {
	messages, err := s.repo.ListMessagesBefore(ctx, conv.ID, before, 50)
	if err != nil {
		return nil, err
	}
	return &PublicMessagesResponse{Items: s.publicMessages(ctx, conv.BusinessID, messages), HasMore: len(messages) == 50}, nil
}

func (s *Service) SendCustomerMessage(ctx context.Context, session *ConversationSession, grant *ConversationAccessGrant, conv *Conversation, dto SendMessageDTO) (*ConversationMessage, error) {
	if !grant.AllowReplies {
		return nil, apperrors.WithCode(apperrors.Forbidden(fmt.Errorf("customer replies are disabled")), "chat_replies_disabled", "Replies are disabled for this conversation link.")
	}
	return s.createMessage(ctx, conv, SenderRoleCustomer, dto, session.ID.String())
}

func (s *Service) MarkCustomerRead(ctx context.Context, conv *Conversation) error {
	if err := s.repo.MarkCustomerRead(ctx, conv.ID); err != nil {
		return err
	}
	s.hub.Publish(Event{Type: "conversation.read", ConversationID: conv.ID, Data: map[string]any{"reader": "customer"}})
	return nil
}

func (s *Service) StageAttachment(
	ctx context.Context,
	conv *Conversation,
	role SenderRole,
	url, storageKey, mimeType string,
	fileSize int64,
) (*ConversationAttachment, error) {
	if strings.TrimSpace(url) == "" {
		return nil, apperrors.Invalid(fmt.Errorf("upload URL is required"))
	}
	attachment := ConversationAttachment{
		ConversationID: conv.ID, BusinessID: conv.BusinessID, URL: strings.TrimSpace(url),
		StorageKey: strings.TrimSpace(storageKey), MimeType: strings.TrimSpace(mimeType),
		FileSize: fileSize, UploadedByRole: role,
	}
	if err := s.repo.CreateAttachments(ctx, []ConversationAttachment{attachment}); err != nil {
		return nil, err
	}
	return &attachment, nil
}

func (s *Service) PublicStore(ctx context.Context, businessID uuid.UUID, limit, offset int, search string) (*PublicStoreResponse, error) {
	business, err := s.repo.GetBusiness(ctx, businessID)
	if err != nil || business == nil {
		return nil, apperrors.NotFound(fmt.Errorf("store not found"))
	}
	products, err := s.repo.ListPublicProducts(ctx, businessID, limit, offset, search)
	if err != nil {
		return nil, err
	}
	return &PublicStoreResponse{Business: *business, Products: products}, nil
}

func (s *Service) PublicProduct(ctx context.Context, businessID, productID uuid.UUID) (*PublicProductResponse, error) {
	business, err := s.repo.GetBusiness(ctx, businessID)
	if err != nil || business == nil {
		return nil, apperrors.NotFound(fmt.Errorf("store not found"))
	}
	product, err := s.repo.GetPublicProduct(ctx, businessID, productID)
	if err != nil {
		return nil, err
	}
	if product == nil || !product.Available {
		return nil, apperrors.NotFound(fmt.Errorf("product is no longer available"))
	}
	return &PublicProductResponse{Business: *business, Product: *product}, nil
}

func (s *Service) PublishTyping(conversationID uuid.UUID, role string) {
	s.hub.Publish(Event{Type: "typing", ConversationID: conversationID, Data: map[string]any{"role": role}})
}

func (s *Service) publicMessages(ctx context.Context, businessID uuid.UUID, messages []ConversationMessage) []PublicMessage {
	result := make([]PublicMessage, 0, len(messages))
	for index := range messages {
		message := s.presentMessage(ctx, businessID, &messages[index])
		metadata := map[string]any{}
		_ = json.Unmarshal(message.Metadata, &metadata)
		attachments := make([]ConversationAttachment, 0, len(message.Attachments))
		for _, attachment := range message.Attachments {
			copy := attachment
			copy.URL = "/public/chat/attachments/" + attachment.ID.String() + "/content"
			attachments = append(attachments, copy)
		}
		result = append(result, PublicMessage{
			ID: message.ID, SenderRole: message.SenderRole, MessageType: message.MessageType,
			Text: message.Text, Metadata: metadata, Attachments: attachments,
			Status: message.Status, ClientID: message.ClientID, CreatedAt: message.CreatedAt,
		})
	}
	return result
}

func (s *Service) chatURL(token string) string {
	path := "/chat/" + token
	if s.publicWebURL == "" {
		return path
	}
	return s.publicWebURL + path
}

func (s *Service) audit(ctx context.Context, businessID, conversationID uuid.UUID, actorType, actorID, action string, metadata map[string]any) {
	raw, _ := json.Marshal(metadata)
	_ = s.repo.RecordAuditEvent(ctx, &ConversationAuditEvent{
		BusinessID: businessID, ConversationID: conversationID, ActorType: actorType,
		ActorID: actorID, Action: action, Metadata: models.JSONB(raw),
	})
}

func customerDisplayName(customer *customers.Customer) string {
	if customer == nil {
		return "Web visitor"
	}
	// A placeholder phone-as-name is not a name to show anywhere (checkout
	// page, access links); show the phone itself instead.
	if !customer.HasRealName() {
		if customer.Phone != nil && strings.TrimSpace(*customer.Phone) != "" {
			return strings.TrimSpace(*customer.Phone)
		}
		return "Customer"
	}
	name := strings.TrimSpace(customer.FirstName + " " + customer.LastName)
	if name != "" {
		return name
	}
	if customer.Phone != nil && strings.TrimSpace(*customer.Phone) != "" {
		return *customer.Phone
	}
	return "Customer"
}

func parseBefore(value string) *time.Time {
	if strings.TrimSpace(value) == "" {
		return nil
	}
	parsed, err := time.Parse(time.RFC3339Nano, value)
	if err != nil {
		return nil
	}
	return &parsed
}

func parseLimit(value string) int {
	limit, err := strconv.Atoi(value)
	if err != nil || limit <= 0 || limit > 100 {
		return 50
	}
	return limit
}
