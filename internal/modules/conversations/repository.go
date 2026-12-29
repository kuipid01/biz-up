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
	"gorm.io/gorm/clause"

	"github.com/kuipid01/bizup/internal/database/models"
	"github.com/kuipid01/bizup/internal/modules/conversations/assistant"
	"github.com/kuipid01/bizup/internal/platform/dbtx"
)

type Repository struct {
	db *gorm.DB
}

func NewRepository(db *gorm.DB) *Repository {
	return &Repository{db: db}
}

// DB exposes the repository's database handle for explicit use-case-level
// transactions. It does not replace repository methods or leak transaction
// ownership into unrelated callers.
func (r *Repository) DB() *gorm.DB {
	return r.db
}

// BusinessOwnerEmail returns the business owner's account email. It is the
// receipt address when the chat customer has none of their own: the card provider
// requires an email on every payment.
func (r *Repository) BusinessOwnerEmail(ctx context.Context, businessID uuid.UUID) (string, error) {
	var email string
	err := r.db.WithContext(ctx).
		Table("business_members").
		Select("users.email").
		Joins("JOIN users ON users.id = business_members.user_id").
		Where("business_members.business_id = ?", businessID).
		Where("business_members.role = ?", models.BusinessRoleOwner).
		Where("business_members.status = ?", models.MembershipStatusActive).
		Where("users.deleted_at IS NULL").
		Order("business_members.created_at ASC").
		Limit(1).
		Pluck("users.email", &email).Error
	return strings.TrimSpace(email), err
}

func (r *Repository) CreateConversation(ctx context.Context, conv *Conversation) error {
	if conv.ID == uuid.Nil {
		conv.ID = uuid.New()
	}
	db := dbtx.DB(ctx, r.db)
	if err := db.Create(conv).Error; err != nil {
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
	db := dbtx.DB(ctx, r.db)
	err := db.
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
			DraftOrder:          c.DraftOrder,
			ActiveOrderID:       c.ActiveOrderID,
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

// UpdateConversationSummary runs fn under a row-level lock on the conversation
// (SELECT ... FOR UPDATE) so concurrent summary jobs cannot overwrite each
// other. fn returns the new summary and watermark; returning nil watermark
// skips the write.
func (r *Repository) UpdateConversationSummary(ctx context.Context, businessID, conversationID uuid.UUID, fn func(*Conversation) (assistant.ConversationSummary, *uuid.UUID, error)) error {
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var conv Conversation
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("id = ? AND business_id = ?", conversationID, businessID).
			First(&conv).Error; err != nil {
			return err
		}
		prevWatermark := conv.SummarizedUpToMessageID
		summary, watermark, err := fn(&conv)
		if err != nil {
			return err
		}
		if watermark == nil {
			// Not enough new messages; skip write.
			return nil
		}
		raw, err := json.Marshal(summary)
		if err != nil {
			return err
		}
		// Conditional update on the watermark guards against any stale writer
		// that did not observe the row lock (for example a fallback path).
		query := tx.Model(&Conversation{}).
			Where("id = ? AND business_id = ?", conversationID, businessID)
		if prevWatermark == nil {
			query = query.Where("summarized_up_to_message_id IS NULL")
		} else {
			query = query.Where("summarized_up_to_message_id = ?", *prevWatermark)
		}
		return query.Updates(map[string]any{
			"conversation_summary":         models.JSONB(raw),
			"summarized_up_to_message_id": watermark,
			"summarized_at":                time.Now().UTC(),
		}).Error
	})
}

// SaveConversationSummaryConditional writes a rolling summary only when the
// stored watermark still matches expectedWatermark. It returns false when
// another job advanced the watermark first.
func (r *Repository) SaveConversationSummaryConditional(ctx context.Context, businessID, conversationID uuid.UUID, summary assistant.ConversationSummary, watermark, expectedWatermark *uuid.UUID) (bool, error) {
	raw, err := json.Marshal(summary)
	if err != nil {
		return false, err
	}
	query := r.db.WithContext(ctx).Model(&Conversation{}).
		Where("id = ? AND business_id = ?", conversationID, businessID)
	if expectedWatermark == nil {
		query = query.Where("summarized_up_to_message_id IS NULL")
	} else {
		query = query.Where("summarized_up_to_message_id = ?", *expectedWatermark)
	}
	result := query.Updates(map[string]any{
		"conversation_summary":         models.JSONB(raw),
		"summarized_up_to_message_id": watermark,
		"summarized_at":                time.Now().UTC(),
	})
	if result.Error != nil {
		return false, result.Error
	}
	return result.RowsAffected > 0, nil
}

func (r *Repository) UpdateConversation(ctx context.Context, conv *Conversation) error {
	db := dbtx.DB(ctx, r.db)
	if err := db.Save(conv).Error; err != nil {
		return fmt.Errorf("update conversation: %w", err)
	}
	return nil
}

const (
	// conversationTurnLease is how long a turn holds the conversation before
	// another worker may take it over. Longer than the 45s AI turn timeout and
	// short enough that a crashed worker recovers quickly.
	conversationTurnLease = 2 * time.Minute
	// conversationTurnPoll is the wait between lease acquisition attempts.
	conversationTurnPoll = 25 * time.Millisecond
)

// WithConversationLock serializes one AI/human turn per conversation across
// API instances with a time-limited lease stored on the conversation row. The
// callback runs with no database transaction or connection held open, so a
// long AI call uses no pool connection and scaling workers does not exhaust
// the connection pool. A crashed worker's lease expires and another worker
// can take over. The lease is released on return when the owner still holds
// it, using a context that survives caller cancellation.
func (r *Repository) WithConversationLock(ctx context.Context, businessID, conversationID uuid.UUID, fn func() error) error {
	if conversationID == uuid.Nil {
		return fn()
	}
	owner := uuid.NewString()
	if err := r.acquireConversationLock(ctx, businessID, conversationID, owner); err != nil {
		return err
	}
	defer func() {
		releaseCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if err := r.releaseConversationLock(releaseCtx, businessID, conversationID, owner); err != nil {
			// The lease still expires on its own, so do not fail the turn.
			_ = err
		}
	}()
	return fn()
}

func (r *Repository) acquireConversationLock(ctx context.Context, businessID, conversationID uuid.UUID, owner string) error {
	for {
		now := time.Now().UTC()
		expires := now.Add(conversationTurnLease)
		result := r.db.WithContext(ctx).Exec(
			`UPDATE conversations
			    SET assistant_lock_owner = ?, assistant_lock_expires_at = ?,
			        fencing_token = fencing_token + 1
			  WHERE id = ? AND business_id = ?
			    AND (assistant_lock_owner = '' OR assistant_lock_owner = ?
			         OR assistant_lock_expires_at IS NULL OR assistant_lock_expires_at < ?)
			    AND (processing_state <> 'processing'
			         OR (pipeline_lease_expires_at IS NOT NULL AND pipeline_lease_expires_at < ?))`,
			owner, expires, conversationID, businessID, owner, now, now,
		)
		if result.Error != nil {
			return fmt.Errorf("lock conversation: %w", result.Error)
		}
		if result.RowsAffected > 0 {
			return nil
		}
		// If the row does not exist there is nothing to serialize; callers that
		// need the conversation will report not found themselves.
		var count int64
		if err := r.db.WithContext(ctx).Model(&Conversation{}).
			Where("id = ? AND business_id = ?", conversationID, businessID).
			Count(&count).Error; err != nil {
			return fmt.Errorf("lock conversation: %w", err)
		}
		if count == 0 {
			return nil
		}
		timer := time.NewTimer(conversationTurnPoll)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
}

func (r *Repository) releaseConversationLock(ctx context.Context, businessID, conversationID uuid.UUID, owner string) error {
	return r.db.WithContext(ctx).Exec(
		`UPDATE conversations
		    SET assistant_lock_owner = '', assistant_lock_expires_at = NULL
		  WHERE id = ? AND business_id = ? AND assistant_lock_owner = ?`,
		conversationID, businessID, owner,
	).Error
}

// DeleteConversation permanently removes one conversation owned by the
// business and returns its attachment URLs for media cleanup. Messages,
// attachments, access grants, sessions and audit events cascade with it;
// linked orders stay and lose only their conversation reference.
func (r *Repository) DeleteConversation(ctx context.Context, businessID, convID uuid.UUID) ([]string, error) {
	var urls []string
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Model(&ConversationAttachment{}).
			Where("conversation_id = ? AND business_id = ?", convID, businessID).
			Pluck("url", &urls).Error; err != nil {
			return fmt.Errorf("load conversation attachments: %w", err)
		}
		if err := tx.Table("orders").
			Where("business_id = ? AND conversation_id = ?", businessID, convID).
			Update("conversation_id", nil).Error; err != nil {
			return fmt.Errorf("detach conversation orders: %w", err)
		}
		result := tx.Where("id = ? AND business_id = ?", convID, businessID).Delete(&Conversation{})
		if result.Error != nil {
			return fmt.Errorf("delete conversation: %w", result.Error)
		}
		if result.RowsAffected == 0 {
			return gorm.ErrRecordNotFound
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return urls, nil
}

// UpdateMessage saves provider result fields (or a failed marker) on one
// already-saved message row. It updates only those columns, so the text and
// client id stay untouched.
func (r *Repository) UpdateMessage(ctx context.Context, msg *ConversationMessage) error {
	if err := r.db.WithContext(ctx).Model(&ConversationMessage{}).
		Where("id = ?", msg.ID).
		Updates(map[string]any{
			"provider_message_id": msg.ProviderMessageID,
			"status":              msg.Status,
			"updated_at":          time.Now().UTC(),
		}).Error; err != nil {
		return fmt.Errorf("update conversation message: %w", err)
	}
	return nil
}

func (r *Repository) CreateMessage(ctx context.Context, msg *ConversationMessage) error {
	if msg.ID == uuid.Nil {
		msg.ID = uuid.New()
	}
	db := dbtx.DB(ctx, r.db)
	if msg.Sequence == 0 {
		if err := db.Raw(`UPDATE conversations SET inbound_sequence = inbound_sequence + 1 WHERE id = ? RETURNING inbound_sequence`, msg.ConversationID).Scan(&msg.Sequence).Error; err != nil {
			return fmt.Errorf("assign conversation message sequence: %w", err)
		}
	}
	if msg.ProcessingStatus == "" {
		msg.ProcessingStatus = "processed"
	}
	if err := db.Create(msg).Error; err != nil {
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

// ListMessagesAfter returns messages newer than the given watermark message,
// oldest first, without relying on the recent-message window. This keeps a
// summary watermark usable even when it is older than the last 100 messages.
func (r *Repository) ListMessagesAfter(ctx context.Context, conversationID, afterMessageID uuid.UUID, limit int) ([]ConversationMessage, error) {
	if limit <= 0 || limit > 1000 {
		limit = 500
	}
	var watermark ConversationMessage
	if err := r.db.WithContext(ctx).
		Select("id, created_at").
		Where("id = ? AND conversation_id = ?", afterMessageID, conversationID).
		First(&watermark).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return nil, fmt.Errorf("load summary watermark message: %w", err)
	}
	var messages []ConversationMessage
	if err := r.db.WithContext(ctx).
		Preload("Attachments").
		Where("conversation_id = ? AND created_at > ?", conversationID, watermark.CreatedAt).
		Order("created_at ASC").
		Limit(limit).
		Find(&messages).Error; err != nil {
		return nil, fmt.Errorf("list messages after watermark: %w", err)
	}
	return messages, nil
}

// CountMessagesAfter counts messages newer than the optional watermark. When
// the watermark is nil or cannot be found, all conversation messages count.
func (r *Repository) CountMessagesAfter(ctx context.Context, conversationID uuid.UUID, afterMessageID *uuid.UUID) (int64, error) {
	query := r.db.WithContext(ctx).Model(&ConversationMessage{}).
		Where("conversation_id = ?", conversationID)
	if afterMessageID != nil {
		var watermark ConversationMessage
		err := r.db.WithContext(ctx).
			Select("id, created_at").
			Where("id = ? AND conversation_id = ?", *afterMessageID, conversationID).
			First(&watermark).Error
		if err == nil {
			query = query.Where("created_at > ?", watermark.CreatedAt)
		} else if !errors.Is(err, gorm.ErrRecordNotFound) {
			return 0, fmt.Errorf("load summary watermark message: %w", err)
		}
	}
	var count int64
	if err := query.Count(&count).Error; err != nil {
		return 0, fmt.Errorf("count messages after watermark: %w", err)
	}
	return count, nil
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
	sellableVariants := 0
	for _, variant := range product.Variants {
		if variant.Status != models.ProductStatusActive {
			continue
		}
		activeVariants++
		inStock := variant.StockQuantity == nil || *variant.StockQuantity > 0
		if inStock {
			sellableVariants++
		}
		if !inStock {
			continue
		}
		if price == 0 || variant.NormalPriceMinor < price {
			price = variant.NormalPriceMinor
		}
	}
	if len(product.Variants) > 0 && activeVariants == 0 {
		available = false
	}
	if activeVariants > 0 && sellableVariants == 0 {
		available = false
		for _, variant := range product.Variants {
			if variant.Status == models.ProductStatusActive && (price == 0 || variant.NormalPriceMinor < price) {
				price = variant.NormalPriceMinor
			}
		}
	}
	return PublicProduct{
		ID: product.ID, Title: product.Title, Description: product.Description,
		Images: images, Status: string(product.Status), PriceMinor: price,
		Currency: currency, Available: available, CreatedAt: product.CreatedAt,
	}
}

// CountActiveProducts returns how many active products belong to the business.
// The assistant uses this to decide whether to scan the whole catalogue or run
// targeted keyword search first.
func (r *Repository) CountActiveProducts(ctx context.Context, businessID uuid.UUID) (int64, error) {
	var total int64
	if err := r.db.WithContext(ctx).
		Model(&models.Product{}).
		Where("business_id = ? AND status = ?", businessID, models.ProductStatusActive).
		Count(&total).Error; err != nil {
		return 0, fmt.Errorf("count active products: %w", err)
	}
	return total, nil
}

// SearchActiveProducts finds active products (with active variants and category
// names) matching the given search terms across title, description, attributes,
// category name, and variant options/SKU.
func (r *Repository) SearchActiveProducts(ctx context.Context, businessID uuid.UUID, terms []string, limit int) ([]models.Product, map[uuid.UUID]string, error) {
	if limit <= 0 || limit > 60 {
		limit = 15
	}

	cleaned := make([]string, 0, len(terms))
	seen := make(map[string]bool, len(terms))
	for _, raw := range terms {
		term := strings.TrimSpace(raw)
		if term == "" || seen[strings.ToLower(term)] {
			continue
		}
		seen[strings.ToLower(term)] = true
		cleaned = append(cleaned, term)
	}

	var products []models.Product
	var err error
	if len(cleaned) == 0 {
		products, err = r.queryActiveProducts(ctx, businessID, nil, false, limit)
	} else {
		// Require all terms first (e.g. "black" AND "shirt"), then widen to any
		// term if strict matching finds nothing.
		products, err = r.queryActiveProducts(ctx, businessID, cleaned, true, limit)
		if err == nil && len(products) == 0 && len(cleaned) > 1 {
			products, err = r.queryActiveProducts(ctx, businessID, cleaned, false, limit)
		}
	}
	if err != nil {
		return nil, nil, err
	}

	categoryNames, err := r.categoryNamesForProducts(ctx, products)
	if err != nil {
		return nil, nil, err
	}
	return products, categoryNames, nil
}

func (r *Repository) queryActiveProducts(ctx context.Context, businessID uuid.UUID, terms []string, requireAll bool, limit int) ([]models.Product, error) {
	query := r.db.WithContext(ctx).Model(&models.Product{}).
		Preload("Variants", "status = ?", models.ProductStatusActive).
		Joins("LEFT JOIN categories ON categories.id = products.category_id AND categories.deleted_at IS NULL").
		Where("products.business_id = ? AND products.status = ?", businessID, models.ProductStatusActive)

	if len(terms) > 0 {
		const termSQL = `(
			products.title ILIKE ? OR
			products.description ILIKE ? OR
			products.attributes::text ILIKE ? OR
			COALESCE(categories.name, '') ILIKE ? OR
			EXISTS (
				SELECT 1 FROM product_variants pv
				WHERE pv.product_id = products.id
				  AND pv.deleted_at IS NULL
				  AND pv.status = ?
				  AND (pv.sku ILIKE ? OR pv.options::text ILIKE ? OR pv.attributes::text ILIKE ?)
			)
		)`
		if requireAll {
			for _, term := range terms {
				like := "%" + term + "%"
				query = query.Where(termSQL, like, like, like, like, models.ProductStatusActive, like, like, like)
			}
		} else {
			clauses := make([]string, 0, len(terms))
			args := make([]any, 0, len(terms)*8)
			for _, term := range terms {
				like := "%" + term + "%"
				clauses = append(clauses, termSQL)
				args = append(args, like, like, like, like, models.ProductStatusActive, like, like, like)
			}
			query = query.Where("("+strings.Join(clauses, " OR ")+")", args...)
		}
	}

	var products []models.Product
	if err := query.Order("products.updated_at DESC").Limit(limit).Find(&products).Error; err != nil {
		return nil, fmt.Errorf("search active products: %w", err)
	}
	return products, nil
}

func (r *Repository) categoryNamesForProducts(ctx context.Context, products []models.Product) (map[uuid.UUID]string, error) {
	names := make(map[uuid.UUID]string)
	if len(products) == 0 {
		return names, nil
	}
	catIDs := make([]uuid.UUID, 0, len(products))
	seen := make(map[uuid.UUID]bool, len(products))
	for _, p := range products {
		if p.CategoryID != uuid.Nil && !seen[p.CategoryID] {
			seen[p.CategoryID] = true
			catIDs = append(catIDs, p.CategoryID)
		}
	}
	if len(catIDs) == 0 {
		return names, nil
	}
	var categories []models.Category
	if err := r.db.WithContext(ctx).Where("id IN ?", catIDs).Find(&categories).Error; err != nil {
		return nil, fmt.Errorf("load product categories: %w", err)
	}
	for _, c := range categories {
		names[c.ID] = c.Name
	}
	return names, nil
}

// SaveDraftOrder updates the persisted conversational cart JSON and optional
// linked active order ID without overwriting unrelated conversation columns.
func (r *Repository) SaveDraftOrder(ctx context.Context, businessID, conversationID uuid.UUID, draftOrder models.JSONB, activeOrderID *uuid.UUID) error {
	if len(draftOrder) == 0 {
		draftOrder = models.JSONB(`{}`)
	}
	updates := map[string]any{
		"draft_order":     draftOrder,
		"active_order_id": activeOrderID,
		"updated_at":      time.Now().UTC(),
	}
	if err := r.db.WithContext(ctx).
		Model(&Conversation{}).
		Where("id = ? AND business_id = ?", conversationID, businessID).
		Updates(updates).Error; err != nil {
		return fmt.Errorf("save conversation draft order: %w", err)
	}
	return nil
}

// ListQuietConversations returns WhatsApp conversations that have been
// quiet since before the cutoff, oldest first. The template sweeps use it
// to find abandoned carts and unpaid orders. Only WhatsApp rows with a
// connected channel are returned, because only they can receive a template.
// ListQuietConversations returns WhatsApp conversations that have been quiet
// since before the cutoff, oldest first. The optional `after` bound (passed
// as the second variadic argument) excludes conversations older than the
// reminder's eligibility window, so expired rows cannot occupy the batch
// limit and starve newer eligible conversations.
func (r *Repository) ListQuietConversations(ctx context.Context, before time.Time, rest ...interface{}) ([]templateSweepRow, error) {
	after := time.Time{}
	limit := 50
	for _, arg := range rest {
		switch v := arg.(type) {
		case time.Time:
			after = v
		case int:
			if v > 0 {
				limit = v
			}
		}
	}
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	var rows []templateSweepRow
	query := r.db.WithContext(ctx).
		Table("conversations AS c").
		Select("c.id AS conversation_id, c.business_id AS business_id, c.active_order_id AS active_order_id, c.last_message_at AS last_message_at, c.draft_order AS draft_order").
		Where("c.channel = ? AND c.channel_connection_id IS NOT NULL", "whatsapp").
		Where("c.status != ?", ConversationStatusClosed).
		Where("c.last_message_at < ?", before)
	if !after.IsZero() {
		query = query.Where("c.last_message_at >= ?", after)
	}
	err := query.
		Order("c.last_message_at ASC").
		Limit(limit).
		Scan(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("list quiet conversations: %w", err)
	}
	return rows, nil
}

// ListQuietConversationsBetween is an explicit alias for callers that prefer
// named bounds.
func (r *Repository) ListQuietConversationsBetween(ctx context.Context, before, after time.Time, limit int) ([]templateSweepRow, error) {
	return r.ListQuietConversations(ctx, before, after, limit)
}

// FindConversationByActiveOrder locates the conversation whose checkout created
// an order, so payment confirmations can be posted back into the chat.
func (r *Repository) FindConversationByActiveOrder(ctx context.Context, businessID, orderID uuid.UUID) (*Conversation, error) {
	var conv Conversation
	err := r.db.WithContext(ctx).
		Preload("Customer").
		Where("business_id = ? AND active_order_id = ?", businessID, orderID).
		Order("updated_at DESC").
		First(&conv).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("find conversation by active order: %w", err)
	}
	return &conv, nil
}

// ShipmentForOrder returns the latest carrier booking linked to an order, if any.
func (r *Repository) ShipmentForOrder(ctx context.Context, businessID, orderID uuid.UUID) (*ShipmentSummary, error) {
	var row struct {
		ProviderSlug   string
		Courier        string
		TrackingNumber string
		TrackingURL    string
		Status         string
	}
	err := r.db.WithContext(ctx).
		Table("shipments").
		Select("provider_slug, courier, tracking_number, tracking_url, status").
		Where("business_id = ? AND order_id = ?", businessID, orderID).
		Order("created_at DESC").
		Limit(1).
		Scan(&row).Error
	if err != nil {
		return nil, fmt.Errorf("load shipment for conversation: %w", err)
	}
	if row.ProviderSlug == "" && row.TrackingNumber == "" && row.Status == "" {
		return nil, nil
	}
	return &ShipmentSummary{
		Provider: row.ProviderSlug, Courier: row.Courier,
		TrackingNumber: row.TrackingNumber, TrackingURL: row.TrackingURL, Status: row.Status,
	}, nil
}

// ActiveVariantRow is a lightweight projection of an active product + variant
// fetched by exact SKU for authoritative cart pricing.
type ActiveVariantRow struct {
	ProductID        uuid.UUID
	VariantID        uuid.UUID
	ProductTitle     string
	SKU              string
	NormalPriceMinor int64
	Options          models.JSONB
}

// FindActiveVariantsBySKUs resolves live DB prices and IDs for the given SKUs.
func (r *Repository) FindActiveVariantsBySKUs(ctx context.Context, businessID uuid.UUID, skus []string) ([]ActiveVariantRow, error) {
	cleaned := make([]string, 0, len(skus))
	seen := make(map[string]bool, len(skus))
	for _, raw := range skus {
		trimmed := strings.ToLower(strings.TrimSpace(raw))
		if trimmed == "" || seen[trimmed] {
			continue
		}
		seen[trimmed] = true
		cleaned = append(cleaned, trimmed)
	}
	if len(cleaned) == 0 {
		return nil, nil
	}

	var rows []ActiveVariantRow
	err := r.db.WithContext(ctx).
		Table("product_variants pv").
		Select("p.id AS product_id, pv.id AS variant_id, p.title AS product_title, pv.sku AS sku, pv.normal_price_minor, pv.options").
		Joins("JOIN products p ON p.id = pv.product_id AND p.deleted_at IS NULL").
		Where("pv.business_id = ? AND pv.deleted_at IS NULL AND pv.status = ? AND p.status = ? AND lower(pv.sku) IN ?",
			businessID, models.ProductStatusActive, models.ProductStatusActive, cleaned).
		Scan(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("resolve active variants by SKU: %w", err)
	}
	return rows, nil
}
