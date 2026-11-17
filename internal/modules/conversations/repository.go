package conversations

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"github.com/kuipid01/bizup/internal/database/models"
)

type Repository struct {
	db *gorm.DB
}

func NewRepository(db *gorm.DB) *Repository {
	return &Repository{db: db}
}

func (r *Repository) CreateConversation(ctx context.Context, conv *Conversation) error {
	if conv.ID == uuid.Nil {
		conv.ID = uuid.New()
	}
	if err := r.db.WithContext(ctx).Create(conv).Error; err != nil {
		return fmt.Errorf("create conversation: %w", err)
	}
	return nil
}

func (r *Repository) GetConversationByID(ctx context.Context, businessID, convID uuid.UUID) (*Conversation, error) {
	var conv Conversation
	err := r.db.WithContext(ctx).
		Preload("Customer").
		Preload("Messages", func(db *gorm.DB) *gorm.DB {
			return db.Order("created_at ASC")
		}).
		Preload("Messages.Attachments").
		Where("id = ? AND business_id = ?", convID, businessID).
		First(&conv).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, gorm.ErrRecordNotFound
		}
		return nil, fmt.Errorf("get conversation: %w", err)
	}
	return &conv, nil
}

func (r *Repository) FindOpenForCustomer(ctx context.Context, businessID, customerID uuid.UUID, channel string) (*Conversation, error) {
	var conv Conversation
	err := r.db.WithContext(ctx).
		Where("business_id = ? AND customer_id = ? AND channel = ? AND status != ?", businessID, customerID, channel, ConversationStatusClosed).
		Order("last_message_at DESC").
		First(&conv).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return nil, fmt.Errorf("find conversation: %w", err)
	}
	return &conv, nil
}

func (r *Repository) ListConversations(ctx context.Context, businessID uuid.UUID, filter ConversationFilter) ([]ConversationListItem, int64, ConversationCounts, error) {
	var items []ConversationListItem
	var total int64
	var counts ConversationCounts

	baseQuery := r.db.WithContext(ctx).Model(&Conversation{}).Where("business_id = ?", businessID)

	// Calculate counts by status
	_ = r.db.WithContext(ctx).Model(&Conversation{}).Where("business_id = ?", businessID).Count(&counts.All)
	_ = r.db.WithContext(ctx).Model(&Conversation{}).Where("business_id = ? AND status = ?", businessID, ConversationStatusNeedsHuman).Count(&counts.NeedsHuman)
	_ = r.db.WithContext(ctx).Model(&Conversation{}).Where("business_id = ? AND status = ?", businessID, ConversationStatusAssistant).Count(&counts.Assistant)
	_ = r.db.WithContext(ctx).Model(&Conversation{}).Where("business_id = ? AND status = ?", businessID, ConversationStatusYou).Count(&counts.You)

	query := baseQuery
	if filter.Status != "" && filter.Status != "all" {
		query = query.Where("status = ?", filter.Status)
	}

	search := strings.TrimSpace(filter.Search)
	if search != "" {
		searchPattern := "%" + search + "%"
		query = query.Where(
			"last_message_text ILIKE ? OR customer_id IN (SELECT id FROM customers WHERE first_name ILIKE ? OR last_name ILIKE ? OR phone ILIKE ?)",
			searchPattern, searchPattern, searchPattern, searchPattern,
		)
	}

	if err := query.Count(&total).Error; err != nil {
		return nil, 0, counts, fmt.Errorf("count conversations: %w", err)
	}

	limit := filter.Limit
	if limit <= 0 {
		limit = 20
	}
	if limit > 100 {
		limit = 100
	}

	var convs []Conversation
	err := query.Preload("Customer").
		Order("last_message_at DESC").
		Limit(limit).
		Offset(filter.Offset).
		Find(&convs).Error
	if err != nil {
		return nil, 0, counts, fmt.Errorf("list conversations: %w", err)
	}

	for _, c := range convs {
		items = append(items, ConversationListItem{
			ID:                  c.ID,
			BusinessID:          c.BusinessID,
			CustomerID:          c.CustomerID,
			Customer:            c.Customer,
			Channel:             c.Channel,
			ChannelConnectionID: c.ChannelConnectionID,
			Status:              c.Status,
			HandoverReason:      c.HandoverReason,
			LastMessageText:     c.LastMessageText,
			LastMessageAt:       c.LastMessageAt,
			UnreadCount:         c.UnreadCount,
			CustomerLastReadAt:  c.CustomerLastReadAt,
			MerchantLastReadAt:  c.MerchantLastReadAt,
			CreatedAt:           c.CreatedAt,
			UpdatedAt:           c.UpdatedAt,
		})
	}

	if len(items) > 0 {
		ids := make([]uuid.UUID, 0, len(items))
		for _, item := range items {
			ids = append(ids, item.ID)
		}
		online, err := r.onlineConversationIDs(ctx, ids)
		if err != nil {
			return nil, 0, counts, err
		}
		for index := range items {
			items[index].CustomerOnline = online[items[index].ID]
		}
	}

	return items, total, counts, nil
}

func (r *Repository) onlineConversationIDs(ctx context.Context, conversationIDs []uuid.UUID) (map[uuid.UUID]bool, error) {
	result := make(map[uuid.UUID]bool, len(conversationIDs))
	var rows []uuid.UUID
	err := r.db.WithContext(ctx).
		Model(&ConversationSession{}).
		Where("conversation_id IN ? AND revoked_at IS NULL AND expires_at > ? AND last_seen_at > ?",
			conversationIDs, time.Now().UTC(), time.Now().UTC().Add(-2*time.Minute)).
		Distinct("conversation_id").
		Pluck("conversation_id", &rows).Error
	if err != nil {
		return nil, fmt.Errorf("resolve customer presence: %w", err)
	}
	for _, id := range rows {
		result[id] = true
	}
	return result, nil
}

func (r *Repository) CustomerOnline(ctx context.Context, convID uuid.UUID) (bool, error) {
	online, err := r.onlineConversationIDs(ctx, []uuid.UUID{convID})
	if err != nil {
		return false, err
	}
	return online[convID], nil
}

func (r *Repository) UpdateConversation(ctx context.Context, conv *Conversation) error {
	if err := r.db.WithContext(ctx).Save(conv).Error; err != nil {
		return fmt.Errorf("update conversation: %w", err)
	}
	return nil
}

func (r *Repository) CreateMessage(ctx context.Context, msg *ConversationMessage) error {
	if msg.ID == uuid.Nil {
		msg.ID = uuid.New()
	}
	if err := r.db.WithContext(ctx).Create(msg).Error; err != nil {
		return fmt.Errorf("create conversation message: %w", err)
	}
	return nil
}

func (r *Repository) CreateMessageWithAttachments(ctx context.Context, msg *ConversationMessage, attachmentIDs []uuid.UUID) error {
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if msg.ID == uuid.Nil {
			msg.ID = uuid.New()
		}
		if err := tx.Create(msg).Error; err != nil {
			return fmt.Errorf("create conversation message: %w", err)
		}
		if len(attachmentIDs) == 0 {
			return nil
		}
		result := tx.Model(&ConversationAttachment{}).
			Where("id IN ? AND conversation_id = ? AND message_id IS NULL", attachmentIDs, msg.ConversationID).
			Update("message_id", msg.ID)
		if result.Error != nil {
			return fmt.Errorf("attach conversation media: %w", result.Error)
		}
		if result.RowsAffected != int64(len(attachmentIDs)) {
			return fmt.Errorf("one or more attachments are unavailable")
		}
		return nil
	})
}

func (r *Repository) FindMessageByClientID(ctx context.Context, conversationID uuid.UUID, clientID string) (*ConversationMessage, error) {
	if strings.TrimSpace(clientID) == "" {
		return nil, nil
	}
	var msg ConversationMessage
	err := r.db.WithContext(ctx).
		Preload("Attachments").
		Where("conversation_id = ? AND client_id = ?", conversationID, clientID).
		First(&msg).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("find message by client id: %w", err)
	}
	return &msg, nil
}

func (r *Repository) ListMessagesBefore(ctx context.Context, conversationID uuid.UUID, before *time.Time, limit int) ([]ConversationMessage, error) {
	if limit <= 0 || limit > 100 {
		limit = 50
	}
	query := r.db.WithContext(ctx).
		Preload("Attachments").
		Where("conversation_id = ?", conversationID)
	if before != nil {
		query = query.Where("created_at < ?", before.UTC())
	}
	var messages []ConversationMessage
	if err := query.Order("created_at DESC").Limit(limit + 1).Find(&messages).Error; err != nil {
		return nil, fmt.Errorf("list conversation messages: %w", err)
	}
	if len(messages) > limit {
		messages = messages[:limit]
	}
	for left, right := 0, len(messages)-1; left < right; left, right = left+1, right-1 {
		messages[left], messages[right] = messages[right], messages[left]
	}
	return messages, nil
}

func (r *Repository) ListMessages(ctx context.Context, conversationID uuid.UUID, limit, offset int) ([]ConversationMessage, error) {
	var messages []ConversationMessage
	if limit <= 0 {
		limit = 50
	}
	err := r.db.WithContext(ctx).
		Where("conversation_id = ?", conversationID).
		Order("created_at ASC").
		Limit(limit).
		Offset(offset).
		Find(&messages).Error
	return messages, err
}

func (r *Repository) MarkAsRead(ctx context.Context, businessID, convID uuid.UUID) error {
	return r.db.WithContext(ctx).
		Model(&Conversation{}).
		Where("id = ? AND business_id = ?", convID, businessID).
		Updates(map[string]any{"unread_count": 0, "merchant_last_read_at": time.Now().UTC()}).Error
}

func (r *Repository) MarkCustomerRead(ctx context.Context, convID uuid.UUID) error {
	return r.db.WithContext(ctx).
		Model(&Conversation{}).
		Where("id = ?", convID).
		Update("customer_last_read_at", time.Now().UTC()).Error
}

func (r *Repository) CustomerUnreadCount(ctx context.Context, convID uuid.UUID) (int64, error) {
	var conv Conversation
	if err := r.db.WithContext(ctx).Select("customer_last_read_at").First(&conv, "id = ?", convID).Error; err != nil {
		return 0, fmt.Errorf("load customer read state: %w", err)
	}
	query := r.db.WithContext(ctx).Model(&ConversationMessage{}).
		Where("conversation_id = ? AND sender_role NOT IN ?", convID, []SenderRole{SenderRoleCustomer, SenderRoleSystem})
	if conv.CustomerLastReadAt != nil {
		query = query.Where("created_at > ?", *conv.CustomerLastReadAt)
	}
	var count int64
	if err := query.Count(&count).Error; err != nil {
		return 0, fmt.Errorf("count customer unread messages: %w", err)
	}
	return count, nil
}

func (r *Repository) CreateAttachments(ctx context.Context, attachments []ConversationAttachment) error {
	if len(attachments) == 0 {
		return nil
	}
	if err := r.db.WithContext(ctx).Create(&attachments).Error; err != nil {
		return fmt.Errorf("create conversation attachments: %w", err)
	}
	return nil
}

func (r *Repository) GetAttachment(ctx context.Context, conversationID, attachmentID uuid.UUID) (*ConversationAttachment, error) {
	var attachment ConversationAttachment
	err := r.db.WithContext(ctx).
		Where("id = ? AND conversation_id = ?", attachmentID, conversationID).
		First(&attachment).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("get conversation attachment: %w", err)
	}
	return &attachment, nil
}

func (r *Repository) ListMessageAttachments(ctx context.Context, conversationID, messageID uuid.UUID) ([]ConversationAttachment, error) {
	var attachments []ConversationAttachment
	if err := r.db.WithContext(ctx).
		Where("conversation_id = ? AND message_id = ?", conversationID, messageID).
		Order("created_at ASC").
		Find(&attachments).Error; err != nil {
		return nil, fmt.Errorf("list message attachments: %w", err)
	}
	return attachments, nil
}

func (r *Repository) AttachToMessage(ctx context.Context, conversationID, messageID uuid.UUID, attachmentIDs []uuid.UUID) error {
	if len(attachmentIDs) == 0 {
		return nil
	}
	result := r.db.WithContext(ctx).
		Model(&ConversationAttachment{}).
		Where("id IN ? AND conversation_id = ? AND message_id IS NULL", attachmentIDs, conversationID).
		Update("message_id", messageID)
	if result.Error != nil {
		return fmt.Errorf("attach conversation media: %w", result.Error)
	}
	if result.RowsAffected != int64(len(attachmentIDs)) {
		return fmt.Errorf("one or more attachments are unavailable")
	}
	return nil
}

func (r *Repository) CreateAccessGrant(ctx context.Context, grant *ConversationAccessGrant) error {
	if grant.ID == uuid.Nil {
		grant.ID = uuid.New()
	}
	if err := r.db.WithContext(ctx).Create(grant).Error; err != nil {
		return fmt.Errorf("create conversation access grant: %w", err)
	}
	return nil
}

func (r *Repository) GetAccessGrantByHash(ctx context.Context, tokenHash string) (*ConversationAccessGrant, error) {
	var grant ConversationAccessGrant
	err := r.db.WithContext(ctx).Where("token_hash = ?", tokenHash).First(&grant).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("get conversation access grant: %w", err)
	}
	return &grant, nil
}

func (r *Repository) GetAccessGrant(ctx context.Context, businessID, conversationID, grantID uuid.UUID) (*ConversationAccessGrant, error) {
	var grant ConversationAccessGrant
	err := r.db.WithContext(ctx).
		Where("id = ? AND conversation_id = ? AND business_id = ?", grantID, conversationID, businessID).
		First(&grant).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("get conversation access grant: %w", err)
	}
	return &grant, nil
}

func (r *Repository) ListAccessGrants(ctx context.Context, businessID, conversationID uuid.UUID) ([]ConversationAccessGrant, error) {
	var grants []ConversationAccessGrant
	if err := r.db.WithContext(ctx).
		Where("business_id = ? AND conversation_id = ?", businessID, conversationID).
		Order("created_at DESC").
		Find(&grants).Error; err != nil {
		return nil, fmt.Errorf("list conversation access grants: %w", err)
	}
	return grants, nil
}

func (r *Repository) RevokeAccessGrant(ctx context.Context, businessID, conversationID, grantID uuid.UUID) error {
	now := time.Now().UTC()
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		result := tx.Model(&ConversationAccessGrant{}).
			Where("id = ? AND conversation_id = ? AND business_id = ? AND revoked_at IS NULL", grantID, conversationID, businessID).
			Update("revoked_at", now)
		if result.Error != nil {
			return fmt.Errorf("revoke access grant: %w", result.Error)
		}
		if result.RowsAffected == 0 {
			return gorm.ErrRecordNotFound
		}
		if err := tx.Model(&ConversationSession{}).
			Where("access_grant_id = ? AND revoked_at IS NULL", grantID).
			Update("revoked_at", now).Error; err != nil {
			return fmt.Errorf("revoke access sessions: %w", err)
		}
		return nil
	})
}

func (r *Repository) CreateSession(ctx context.Context, session *ConversationSession) error {
	if session.ID == uuid.Nil {
		session.ID = uuid.New()
	}
	if err := r.db.WithContext(ctx).Create(session).Error; err != nil {
		return fmt.Errorf("create conversation session: %w", err)
	}
	return nil
}

func (r *Repository) GetSessionByHash(ctx context.Context, tokenHash string) (*ConversationSession, error) {
	var session ConversationSession
	err := r.db.WithContext(ctx).Where("token_hash = ?", tokenHash).First(&session).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("get conversation session: %w", err)
	}
	return &session, nil
}

func (r *Repository) TouchSession(ctx context.Context, sessionID uuid.UUID) error {
	return r.db.WithContext(ctx).Model(&ConversationSession{}).
		Where("id = ?", sessionID).Update("last_seen_at", time.Now().UTC()).Error
}

func (r *Repository) RevokeSession(ctx context.Context, sessionID uuid.UUID) error {
	return r.db.WithContext(ctx).Model(&ConversationSession{}).
		Where("id = ? AND revoked_at IS NULL", sessionID).Update("revoked_at", time.Now().UTC()).Error
}

func (r *Repository) TouchGrant(ctx context.Context, grantID uuid.UUID) error {
	return r.db.WithContext(ctx).Model(&ConversationAccessGrant{}).
		Where("id = ?", grantID).Update("last_used_at", time.Now().UTC()).Error
}

func (r *Repository) RecordAuditEvent(ctx context.Context, event *ConversationAuditEvent) error {
	if event.ID == uuid.Nil {
		event.ID = uuid.New()
	}
	if len(event.Metadata) == 0 {
		event.Metadata = models.JSONB(`{}`)
	}
	if err := r.db.WithContext(ctx).Create(event).Error; err != nil {
		return fmt.Errorf("record conversation audit event: %w", err)
	}
	return nil
}

func (r *Repository) GetBusiness(ctx context.Context, businessID uuid.UUID) (*PublicBusiness, error) {
	var business models.Business
	err := r.db.WithContext(ctx).
		Where("id = ? AND status = ?", businessID, models.BusinessStatusActive).
		First(&business).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("get public business: %w", err)
	}
	return &PublicBusiness{
		ID: business.ID, Name: business.Name, Description: business.Description,
		BusinessType: business.BusinessType, Country: business.Country, Currency: business.Currency,
	}, nil
}

func (r *Repository) ListPublicProducts(ctx context.Context, businessID uuid.UUID, limit, offset int, search string) ([]PublicProduct, error) {
	if limit <= 0 || limit > 60 {
		limit = 24
	}
	business, err := r.GetBusiness(ctx, businessID)
	if err != nil || business == nil {
		return nil, err
	}
	query := r.db.WithContext(ctx).Model(&models.Product{}).
		Preload("Variants").
		Where("business_id = ? AND status = ?", businessID, models.ProductStatusActive)
	if term := strings.TrimSpace(search); term != "" {
		query = query.Where("title ILIKE ?", "%"+term+"%")
	}
	var products []models.Product
	if err := query.Order("created_at DESC").Limit(limit).Offset(offset).Find(&products).Error; err != nil {
		return nil, fmt.Errorf("list public products: %w", err)
	}
	result := make([]PublicProduct, 0, len(products))
	for _, product := range products {
		result = append(result, publicProductFromModel(product, business.Currency))
	}
	return result, nil
}

func (r *Repository) GetPublicProduct(ctx context.Context, businessID, productID uuid.UUID) (*PublicProduct, error) {
	business, err := r.GetBusiness(ctx, businessID)
	if err != nil || business == nil {
		return nil, err
	}
	var product models.Product
	err = r.db.WithContext(ctx).
		Preload("Variants").
		Where("business_id = ? AND id = ?", businessID, productID).
		First(&product).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("get public product: %w", err)
	}
	value := publicProductFromModel(product, business.Currency)
	return &value, nil
}

func (r *Repository) ProductCard(ctx context.Context, businessID, productID uuid.UUID) (map[string]any, error) {
	business, err := r.GetBusiness(ctx, businessID)
	if err != nil || business == nil {
		return nil, err
	}
	var product models.Product
	err = r.db.WithContext(ctx).
		Preload("Variants").
		Where("business_id = ? AND id = ?", businessID, productID).
		First(&product).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("build product card: %w", err)
	}
	public := publicProductFromModel(product, business.Currency)
	image := ""
	if len(public.Images) > 0 {
		image = public.Images[0]
	}
	return map[string]any{
		"product_id":  public.ID.String(),
		"title":       public.Title,
		"description": public.Description,
		"image":       image,
		"images":      public.Images,
		"price_minor": public.PriceMinor,
		"currency":    public.Currency,
		"available":   public.Available,
	}, nil
}

func publicProductFromModel(product models.Product, currency string) PublicProduct {
	images := []string{}
	_ = json.Unmarshal(product.Images, &images)
	if images == nil {
		images = []string{}
	}
	available := product.Status == models.ProductStatusActive
	price := int64(0)
	activeVariants := 0
	for _, variant := range product.Variants {
		if variant.Status != models.ProductStatusActive {
			continue
		}
		activeVariants++
		if price == 0 || variant.NormalPriceMinor < price {
			price = variant.NormalPriceMinor
		}
	}
	if len(product.Variants) > 0 && activeVariants == 0 {
		available = false
	}
	return PublicProduct{
		ID: product.ID, Title: product.Title, Description: product.Description,
		Images: images, Status: string(product.Status), PriceMinor: price,
		Currency: currency, Available: available, CreatedAt: product.CreatedAt,
	}
}
