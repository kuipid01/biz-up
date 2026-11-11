package conversations

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"gorm.io/gorm"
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
			CreatedAt:           c.CreatedAt,
			UpdatedAt:           c.UpdatedAt,
		})
	}

	return items, total, counts, nil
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
		Update("unread_count", 0).Error
}

