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
	"github.com/kuipid01/bizup/internal/platform/dbtx"
)

// ErrStaleTurnLease is returned when a worker tries to commit a turn result
// after another worker took over the conversation (fencing mismatch).
var ErrStaleTurnLease = errors.New("conversation turn lease is stale")

// ClaimedMessage is one inbound message included in a claimed turn.
type ClaimedMessage struct {
	ID                uuid.UUID
	Sequence          int64
	Text              string
	MediaType         string
	MediaURL          string
	ProviderMessageID string
	Metadata          map[string]any
	Attempts          int
}

// ClaimedTurn is a conversation claim: one worker owns the conversation and
// the exact FIFO message batch that belongs to this turn.
type ClaimedTurn struct {
	TurnID            uuid.UUID
	BusinessID        uuid.UUID
	ConversationID    uuid.UUID
	WorkerID          string
	FencingToken      int64
	Attempt           int
	FirstSequence     int64
	LastSequence      int64
	Messages          []ClaimedMessage
	PriorityTier      string
	PriorityWeight    int
	WorkClass         string
	EffectivePriority int64
}

// TurnReplySpec is one assistant message to persist with the turn commit.
type TurnReplySpec struct {
	ClientID    string
	Text        string
	MessageType string
	Metadata    map[string]any
	Outbound    bool
}

// TurnCommitResult reports IDs created by the atomic turn commit.
type TurnCommitResult struct {
	ReplyMessageID  uuid.UUID
	OutboundIDs     []uuid.UUID
	LastMessageText string
}

// TurnCompletion carries the result of one AI turn. When Reply is set, the
// assistant message, outbound row, turn completion, and inbound message status
// commit together in one transaction guarded by the fencing token.
type TurnCompletion struct {
	TurnID           uuid.UUID
	BusinessID       uuid.UUID
	ConversationID   uuid.UUID
	WorkerID         string
	FencingToken     int64
	LastSequence     int64
	ResponseText     string
	ResponseMetadata map[string]any
	CoalesceDelay    time.Duration
	Reply            *TurnReplySpec
	Cards            []TurnReplySpec
	Handover         bool
	HandoverReason   string
	Result           *TurnCommitResult
}

// TurnRetry schedules a conversation for another attempt after a retryable
// failure (rate limit, timeout, provider unavailable, crash recovery).
type TurnRetry struct {
	TurnID         uuid.UUID
	BusinessID     uuid.UUID
	ConversationID uuid.UUID
	WorkerID       string
	FencingToken   int64
	Error          string
	NextAttemptAt  time.Time
}

// ScheduleConversationTurn records that new pending work exists for a
// conversation and sets its coalescing window. Processing conversations and
// blocked conversations are not changed here.
func (r *Repository) ScheduleConversationTurn(ctx context.Context, businessID, conversationID uuid.UUID, delay time.Duration) error {
	if delay < 0 {
		delay = 0
	}
	now := time.Now().UTC()
	next := now.Add(delay)
	err := dbtx.DB(ctx, r.db).Exec(
		`UPDATE conversations
		    SET next_attempt_at = GREATEST(COALESCE(next_attempt_at, ?), ?),
		        updated_at = ?
		  WHERE id = ? AND business_id = ?
		    AND processing_state IN ('idle', 'retry_wait')`,
		now, next, now, conversationID, businessID,
	).Error
	if err != nil {
		return fmt.Errorf("schedule conversation turn: %w", err)
	}
	return nil
}

// ClaimConversationTurns atomically claims up to limit conversations that have
// pending inbound messages and are eligible to run a turn. A conversation is
// claimed by at most one worker: row locks with SKIP LOCKED and a short
// transaction guarantee it. Expired leases are reclaimable; the fencing token
// increments so the old owner can no longer commit.
func (r *Repository) ClaimConversationTurns(ctx context.Context, workerID string, limit int, lease, coalesceWindow time.Duration, maxBatch int) ([]ClaimedTurn, error) {
	if limit <= 0 {
		limit = 10
	}
	if maxBatch <= 0 {
		maxBatch = 20
	}
	if lease <= 0 {
		lease = 2 * time.Minute
	}
	if coalesceWindow < 0 {
		coalesceWindow = 0
	}
	now := time.Now().UTC()
	leaseUntil := now.Add(lease)
	claimed := make([]ClaimedTurn, 0, limit)

	err := dbtx.Transaction(ctx, r.db, func(txCtx context.Context) error {
		db := dbtx.DB(txCtx, r.db)
		var candidates []struct {
			ID                uuid.UUID
			BusinessID        uuid.UUID
			PriorityTier      string
			PriorityWeight    int
			EffectivePriority int64
		}
		if err := db.Raw(
			`SELECT c.id, c.business_id,
			       COALESCE(s.priority_tier, 'free') AS priority_tier,
			       COALESCE(s.priority_weight, 10) AS priority_weight,
			       COALESCE(s.priority_weight,10)
			         + LEAST(50, EXTRACT(EPOCH FROM (NOW()-COALESCE(c.next_attempt_at,c.created_at)))::bigint/60)
			         - LEAST(30, (SELECT COUNT(*) FROM conversations active
			                        WHERE active.business_id=c.business_id
			                          AND active.processing_state='processing')*5) AS effective_priority
			   FROM conversations c
			   LEFT JOIN LATERAL (
			       SELECT CASE
			                 WHEN p.slug='business' THEN 'pro'
			                 WHEN p.slug='growth' THEN 'business'
			                 ELSE 'free'
			              END AS priority_tier,
			              CASE
			                 WHEN p.slug='business' THEN 60
			                 WHEN p.slug='growth' THEN 30
			                 ELSE 10
			              END AS priority_weight
			     FROM business_subscriptions bs
			     JOIN subscription_plans p ON p.id=bs.plan_id
			    WHERE bs.business_id=c.business_id
			      AND bs.status IN ('trialing','active','past_due')
			    ORDER BY bs.created_at DESC LIMIT 1
			   ) s ON TRUE
			  WHERE c.status = 'assistant'
			    AND (c.assistant_lock_owner = '' OR c.assistant_lock_expires_at IS NULL OR c.assistant_lock_expires_at < ?)
			    AND (
			        (c.processing_state IN ('idle', 'retry_wait')
			         AND (c.next_attempt_at IS NULL OR c.next_attempt_at <= ?
			              OR (SELECT COUNT(*) FROM conversation_messages m
			                   WHERE m.conversation_id = c.id AND m.processing_status = 'pending') >= ?))
			        OR
			        (c.processing_state = 'processing'
			         AND (c.pipeline_lease_expires_at IS NULL OR c.pipeline_lease_expires_at < ?))
			    )
			    AND EXISTS (
			        SELECT 1 FROM conversation_messages m
			         WHERE m.conversation_id = c.id
			           AND m.processing_status IN ('pending','processing')
			    )
			  ORDER BY COALESCE(s.priority_weight,10)
			         + LEAST(50, EXTRACT(EPOCH FROM (NOW()-COALESCE(c.next_attempt_at,c.created_at)))::bigint/60)
			         - LEAST(30, (SELECT COUNT(*) FROM conversations active
			                        WHERE active.business_id=c.business_id
			                          AND active.processing_state='processing')*5) DESC,
			         COALESCE(c.next_attempt_at,c.created_at) ASC, c.id ASC
			  FOR UPDATE OF c SKIP LOCKED
			  LIMIT ?`,
			now, now, maxBatch, now, limit,
		).Scan(&candidates).Error; err != nil {
			return fmt.Errorf("select claimable conversations: %w", err)
		}

		for _, candidate := range candidates {
			if err := db.Exec(
				`UPDATE conversation_messages
				    SET processing_status='pending',
				        processing_error='',
				        updated_at=?
				  WHERE conversation_id=? AND processing_status='processing'
				    AND EXISTS (
				        SELECT 1 FROM conversations c
				         WHERE c.id=? AND c.processing_state='processing'
				           AND (c.pipeline_lease_expires_at IS NULL OR c.pipeline_lease_expires_at < ?)
				    )`,
				now, candidate.ID, candidate.ID, now,
			).Error; err != nil {
				return fmt.Errorf("release expired processing messages: %w", err)
			}
			var msgs []ConversationMessage
			if err := db.Clauses(clause.Locking{Strength: "UPDATE"}).
				Where("conversation_id = ? AND processing_status = 'pending'", candidate.ID).
				Order("sequence ASC, created_at ASC").
				Limit(maxBatch).
				Find(&msgs).Error; err != nil {
				return fmt.Errorf("load pending messages: %w", err)
			}
			if len(msgs) == 0 {
				continue
			}
			msgIDs := make([]uuid.UUID, 0, len(msgs))
			claimedMsgs := make([]ClaimedMessage, 0, len(msgs))
			firstSeq, lastSeq := msgs[0].Sequence, msgs[len(msgs)-1].Sequence
			for _, msg := range msgs {
				msgIDs = append(msgIDs, msg.ID)
				meta := map[string]any{}
				if len(msg.Metadata) > 0 {
					_ = json.Unmarshal(msg.Metadata, &meta)
				}
				claimedMsgs = append(claimedMsgs, ClaimedMessage{
					ID:                msg.ID,
					Sequence:          msg.Sequence,
					Text:              msg.Text,
					MediaType:         msg.MediaType,
					MediaURL:          msg.MediaURL,
					ProviderMessageID: msg.ProviderMessageID,
					Metadata:          meta,
					Attempts:          msg.ProcessingAttempts + 1,
				})
			}

			if err := db.Exec(
				`UPDATE conversation_messages
				    SET processing_status = 'processing',
				        processing_attempts = processing_attempts + 1,
				        processing_error = '',
				        updated_at = ?
				  WHERE conversation_id = ? AND id IN ?`,
				now, candidate.ID, msgIDs,
			).Error; err != nil {
				return fmt.Errorf("mark messages processing: %w", err)
			}

			var row struct {
				FencingToken int64
				AttemptCount int
			}
			if err := db.Raw(
				`UPDATE conversations
				    SET processing_state = 'processing',
				        pipeline_locked_by = ?,
				        pipeline_lease_expires_at = ?,
				        assistant_lock_owner = ?,
				        assistant_lock_expires_at = ?,
				        fencing_token = fencing_token + 1,
				        attempt_count = CASE WHEN processing_state = 'processing' THEN attempt_count + 1 ELSE 1 END,
				        updated_at = ?
				  WHERE id = ? AND business_id = ?
				    AND (assistant_lock_owner = '' OR assistant_lock_owner = ?
				         OR assistant_lock_expires_at IS NULL OR assistant_lock_expires_at < ?)
				  RETURNING fencing_token, attempt_count`,
				workerID, leaseUntil, workerID, leaseUntil, now, candidate.ID, candidate.BusinessID, workerID, now,
			).Scan(&row).Error; err != nil {
				return fmt.Errorf("claim conversation: %w", err)
			}

			rawIDs, _ := json.Marshal(msgIDs)
			turn := ConversationTurn{
				ID:                 uuid.New(),
				BusinessID:         candidate.BusinessID,
				ConversationID:     candidate.ID,
				Status:             "processing",
				FirstSequence:      firstSeq,
				LastSequence:       lastSeq,
				IncludedMessageIDs: models.JSONB(rawIDs),
				AIAttempts:         row.AttemptCount,
				WorkerID:           workerID,
				FencingToken:       row.FencingToken,
				PriorityTier:       candidate.PriorityTier,
				PriorityWeight:     candidate.PriorityWeight,
				WorkClass:          "interactive",
				EffectivePriority:  candidate.EffectivePriority,
				CreatedAt:          now,
				UpdatedAt:          now,
			}
			if err := db.Create(&turn).Error; err != nil {
				return fmt.Errorf("create conversation turn: %w", err)
			}

			claimed = append(claimed, ClaimedTurn{
				TurnID:            turn.ID,
				BusinessID:        candidate.BusinessID,
				ConversationID:    candidate.ID,
				WorkerID:          workerID,
				FencingToken:      row.FencingToken,
				Attempt:           row.AttemptCount,
				FirstSequence:     firstSeq,
				LastSequence:      lastSeq,
				Messages:          claimedMsgs,
				PriorityTier:      candidate.PriorityTier,
				PriorityWeight:    candidate.PriorityWeight,
				WorkClass:         "interactive",
				EffectivePriority: candidate.EffectivePriority,
			})
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return claimed, nil
}

// CompleteTurn persists the AI reply, outbound row, turn completion, and
// inbound message status in one short transaction. It first checks the fencing
// token, worker ownership, and shared conversation lock; a stale worker gets
// ErrStaleTurnLease and nothing is written. The external WhatsApp send happens
// later in the outbound pipeline, not here.
func (r *Repository) CompleteTurn(ctx context.Context, in TurnCompletion) error {
	if in.CoalesceDelay < 0 {
		in.CoalesceDelay = 0
	}
	now := time.Now().UTC()
	nextAt := now.Add(in.CoalesceDelay)
	responseText := in.ResponseText
	lastText := ""
	if in.Reply != nil {
		if text := strings.TrimSpace(in.Reply.Text); text != "" {
			responseText = text
		}
		lastText = replySummary(in.Reply)
	}
	meta := in.ResponseMetadata
	if meta == nil {
		meta = map[string]any{}
	}
	rawMeta, _ := json.Marshal(meta)

	return dbtx.Transaction(ctx, r.db, func(txCtx context.Context) error {
		db := dbtx.DB(txCtx, r.db)
		updates := map[string]any{
			"processing_state":          "idle",
			"pipeline_locked_by":        "",
			"pipeline_lease_expires_at": nil,
			"assistant_lock_owner":      "",
			"assistant_lock_expires_at": nil,
			"attempt_count":             0,
			"last_error":                "",
			"last_processed_sequence":   in.LastSequence,
			"next_attempt_at": gorm.Expr(
				`CASE WHEN EXISTS (
				    SELECT 1 FROM conversation_messages m
				     WHERE m.conversation_id = ? AND m.processing_status = 'pending'
				) THEN CAST(? AS TIMESTAMPTZ) ELSE NULL END`,
				in.ConversationID, nextAt,
			),
			"updated_at": now,
		}
		if in.Reply != nil {
			updates["last_message_text"] = lastText
			updates["last_message_at"] = now
		}
		if in.Handover {
			updates["status"] = ConversationStatusNeedsHuman
			updates["handover_reason"] = in.HandoverReason
		}
		result := db.Model(&Conversation{}).
			Where(`id = ? AND business_id = ? AND processing_state = 'processing'
			        AND fencing_token = ? AND pipeline_locked_by = ? AND assistant_lock_owner = ?`,
				in.ConversationID, in.BusinessID, in.FencingToken, in.WorkerID, in.WorkerID).
			Updates(updates)
		if result.Error != nil {
			return fmt.Errorf("complete conversation turn: %w", result.Error)
		}
		if result.RowsAffected == 0 {
			return ErrStaleTurnLease
		}
		if err := db.Exec(
			`UPDATE conversation_messages
			    SET processing_status = 'processed',
			        processed_at = ?,
			        processing_error = '',
			        updated_at = ?
			  WHERE conversation_id = ? AND processing_status = 'processing'
			    AND sequence <= ?`,
			now, now, in.ConversationID, in.LastSequence,
		).Error; err != nil {
			return fmt.Errorf("mark messages processed: %w", err)
		}
		turnResult := db.Model(&ConversationTurn{}).
			Where(`id = ? AND conversation_id = ? AND status = 'processing'
			        AND fencing_token = ? AND worker_id = ?`,
				in.TurnID, in.ConversationID, in.FencingToken, in.WorkerID).
			Updates(map[string]any{
				"status":            "completed",
				"response_text":     responseText,
				"response_metadata": models.JSONB(rawMeta),
				"error":             "",
				"completed_at":      now,
				"updated_at":        now,
			})
		if turnResult.Error != nil {
			return fmt.Errorf("complete turn row: %w", turnResult.Error)
		}
		if turnResult.RowsAffected == 0 {
			return ErrStaleTurnLease
		}
		if in.Reply == nil {
			return nil
		}

		specs := make([]TurnReplySpec, 0, 1+len(in.Cards))
		specs = append(specs, *in.Reply)
		specs = append(specs, in.Cards...)
		commitResult := TurnCommitResult{LastMessageText: lastText}
		turnID := in.TurnID
		for index, spec := range specs {
			msg, err := createPipelineReplyMessage(db, in.BusinessID, in.ConversationID, spec, now)
			if err != nil {
				return err
			}
			if index == 0 {
				commitResult.ReplyMessageID = msg.ID
			}
			if spec.Outbound {
				outbound := &OutboundMessage{
					BusinessID:            in.BusinessID,
					ConversationID:        in.ConversationID,
					TurnID:                &turnID,
					ConversationMessageID: &msg.ID,
					Content:               msg.Text,
					MessageType:           string(msg.MessageType),
					Metadata:              msg.Metadata,
					Status:                "pending",
					NextAttemptAt:         now,
					CreatedAt:             now,
					UpdatedAt:             now,
				}
				if err := createPipelineOutbound(db, outbound); err != nil {
					return err
				}
				commitResult.OutboundIDs = append(commitResult.OutboundIDs, outbound.ID)
			}
		}
		if in.Result != nil {
			*in.Result = commitResult
		}
		return nil
	})
}

func replySummary(spec *TurnReplySpec) string {
	if spec == nil {
		return ""
	}
	switch MessageType(strings.ToUpper(strings.TrimSpace(spec.MessageType))) {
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
		return spec.Text
	default:
		return strings.TrimSpace(spec.Text)
	}
}

func createPipelineReplyMessage(db *gorm.DB, businessID, conversationID uuid.UUID, spec TurnReplySpec, now time.Time) (*ConversationMessage, error) {
	msgType := MessageType(strings.ToUpper(strings.TrimSpace(spec.MessageType)))
	if msgType == "" {
		msgType = MessageTypeText
	}
	status := "sent"
	if spec.Outbound {
		status = "pending"
	}
	rawMeta := []byte(`{}`)
	if len(spec.Metadata) > 0 {
		if encoded, err := json.Marshal(spec.Metadata); err == nil {
			rawMeta = encoded
		}
	}
	msg := &ConversationMessage{
		ID:               uuid.New(),
		ConversationID:   conversationID,
		BusinessID:       businessID,
		SenderRole:       SenderRoleAssistant,
		SenderID:         "assistant",
		Text:             strings.TrimSpace(spec.Text),
		MessageType:      msgType,
		Metadata:         models.JSONB(rawMeta),
		ClientID:         strings.TrimSpace(spec.ClientID),
		Status:           status,
		ProcessingStatus: "processed",
		CreatedAt:        now,
		UpdatedAt:        now,
	}
	if err := db.Raw(
		`UPDATE conversations SET inbound_sequence = inbound_sequence + 1 WHERE id = ? RETURNING inbound_sequence`,
		conversationID,
	).Scan(&msg.Sequence).Error; err != nil {
		return nil, fmt.Errorf("assign reply message sequence: %w", err)
	}
	if err := db.Create(msg).Error; err != nil {
		return nil, fmt.Errorf("create assistant reply message: %w", err)
	}
	return msg, nil
}

func createPipelineOutbound(db *gorm.DB, msg *OutboundMessage) error {
	if msg.ID == uuid.Nil {
		msg.ID = uuid.New()
	}
	if msg.ResponseSequence == 0 {
		if err := db.Raw(
			`SELECT COALESCE(MAX(response_sequence), 0) + 1 FROM outbound_messages WHERE conversation_id = ?`,
			msg.ConversationID,
		).Scan(&msg.ResponseSequence).Error; err != nil {
			return fmt.Errorf("assign outbound response sequence: %w", err)
		}
	}
	if msg.Status == "" {
		msg.Status = "pending"
	}
	if msg.MessageType == "" {
		msg.MessageType = string(MessageTypeText)
	}
	if len(msg.Metadata) == 0 {
		msg.Metadata = models.JSONB(`{}`)
	}
	now := time.Now().UTC()
	if msg.CreatedAt.IsZero() {
		msg.CreatedAt = now
	}
	if msg.UpdatedAt.IsZero() {
		msg.UpdatedAt = now
	}
	if msg.NextAttemptAt.IsZero() {
		msg.NextAttemptAt = now
	}
	if err := db.Create(msg).Error; err != nil {
		return fmt.Errorf("create outbound message: %w", err)
	}
	return nil
}

// RetryTurn releases the conversation and schedules the same pending messages
// for a later attempt. The inbound messages stay durable and pending.
func (r *Repository) RetryTurn(ctx context.Context, in TurnRetry) error {
	now := time.Now().UTC()
	nextAt := in.NextAttemptAt
	if nextAt.IsZero() {
		nextAt = now
	}
	return dbtx.Transaction(ctx, r.db, func(txCtx context.Context) error {
		db := dbtx.DB(txCtx, r.db)
		result := db.Exec(
			`UPDATE conversations
			    SET processing_state = 'retry_wait',
			        pipeline_locked_by = '',
			        pipeline_lease_expires_at = NULL,
			        assistant_lock_owner = '',
			        assistant_lock_expires_at = NULL,
			        next_attempt_at = ?,
			        last_error = ?,
			        updated_at = ?
			  WHERE id = ? AND business_id = ?
			    AND fencing_token = ? AND pipeline_locked_by = ?
			    AND assistant_lock_owner = ? AND processing_state = 'processing'`,
			nextAt, in.Error, now,
			in.ConversationID, in.BusinessID, in.FencingToken, in.WorkerID, in.WorkerID,
		)
		if result.Error != nil {
			return fmt.Errorf("retry conversation turn: %w", result.Error)
		}
		if result.RowsAffected == 0 {
			return ErrStaleTurnLease
		}
		if err := db.Exec(
			`UPDATE conversation_messages
			    SET processing_status = 'pending',
			        processing_error = ?,
			        updated_at = ?
			  WHERE conversation_id = ? AND processing_status = 'processing'`,
			in.Error, now, in.ConversationID,
		).Error; err != nil {
			return fmt.Errorf("release messages for retry: %w", err)
		}
		if err := db.Model(&ConversationTurn{}).
			Where("id = ? AND status = 'processing'", in.TurnID).
			Updates(map[string]any{
				"status":     "retry_wait",
				"error":      in.Error,
				"updated_at": now,
			}).Error; err != nil {
			return fmt.Errorf("retry turn row: %w", err)
		}
		return nil
	})
}

// FailTurn marks the turn and its messages failed and blocks the conversation
// for manual intervention. The original inbound messages stay in the database.
func (r *Repository) FailTurn(ctx context.Context, in TurnRetry) error {
	now := time.Now().UTC()
	return dbtx.Transaction(ctx, r.db, func(txCtx context.Context) error {
		db := dbtx.DB(txCtx, r.db)
		result := db.Exec(
			`UPDATE conversations
			    SET processing_state = 'blocked',
			        pipeline_locked_by = '',
			        pipeline_lease_expires_at = NULL,
			        assistant_lock_owner = '',
			        assistant_lock_expires_at = NULL,
			        next_attempt_at = NULL,
			        last_error = ?,
			        updated_at = ?
			  WHERE id = ? AND business_id = ?
			    AND fencing_token = ? AND pipeline_locked_by = ?
			    AND assistant_lock_owner = ? AND processing_state = 'processing'`,
			in.Error, now,
			in.ConversationID, in.BusinessID, in.FencingToken, in.WorkerID, in.WorkerID,
		)
		if result.Error != nil {
			return fmt.Errorf("fail conversation turn: %w", result.Error)
		}
		if result.RowsAffected == 0 {
			return ErrStaleTurnLease
		}
		if err := db.Exec(
			`UPDATE conversation_messages
			    SET processing_status = 'failed',
			        processing_error = ?,
			        updated_at = ?
			  WHERE conversation_id = ? AND processing_status = 'processing'`,
			in.Error, now, in.ConversationID,
		).Error; err != nil {
			return fmt.Errorf("mark messages failed: %w", err)
		}
		if err := db.Model(&ConversationTurn{}).
			Where("id = ? AND status = 'processing'", in.TurnID).
			Updates(map[string]any{
				"status":       "failed",
				"error":        in.Error,
				"completed_at": now,
				"updated_at":   now,
			}).Error; err != nil {
			return fmt.Errorf("fail turn row: %w", err)
		}
		return nil
	})
}

// ValidateConversationLease verifies that this worker still owns the
// conversation lease with the expected fencing token.
func (r *Repository) ValidateConversationLease(ctx context.Context, businessID, conversationID uuid.UUID, owner string, fencingToken int64) error {
	var count int64
	if err := r.db.WithContext(ctx).Model(&Conversation{}).
		Where(`id = ? AND business_id = ? AND processing_state = 'processing'
		       AND pipeline_locked_by = ? AND fencing_token = ?
		       AND assistant_lock_owner = ?
		       AND (pipeline_lease_expires_at IS NULL OR pipeline_lease_expires_at > ?)`,
			conversationID, businessID, owner, fencingToken, owner, time.Now().UTC()).
		Count(&count).Error; err != nil {
		return fmt.Errorf("validate conversation lease: %w", err)
	}
	if count == 0 {
		return ErrStaleTurnLease
	}
	return nil
}

// RenewConversationLease extends ownership only when the current worker and
// fencing token still match. It is safe to call periodically during bounded
// provider execution.
func (r *Repository) RenewConversationLease(ctx context.Context, businessID, conversationID uuid.UUID, owner string, fencingToken int64, lease time.Duration) error {
	if lease <= 0 {
		lease = 2 * time.Minute
	}
	now := time.Now().UTC()
	result := r.db.WithContext(ctx).Exec(
		`UPDATE conversations
		    SET pipeline_lease_expires_at=?, assistant_lock_expires_at=?,
		        updated_at=?
		  WHERE id=? AND business_id=? AND processing_state='processing'
		    AND pipeline_locked_by=? AND assistant_lock_owner=? AND fencing_token=?`,
		now.Add(lease), now.Add(lease), now,
		conversationID, businessID, owner, owner, fencingToken,
	)
	if result.Error != nil {
		return fmt.Errorf("renew conversation lease: %w", result.Error)
	}
	if result.RowsAffected == 0 {
		return ErrStaleTurnLease
	}
	return nil
}

// CreateOutboundMessage persists one customer-facing response before any
// provider send. The caller owns the conversation lease (or is not in an
// assistant turn), so response_sequence stays in order per conversation.
func (r *Repository) CreateOutboundMessage(ctx context.Context, msg *OutboundMessage) error {
	db := dbtx.DB(ctx, r.db)
	if msg.ID == uuid.Nil {
		msg.ID = uuid.New()
	}
	now := time.Now().UTC()
	if msg.CreatedAt.IsZero() {
		msg.CreatedAt = now
	}
	if msg.UpdatedAt.IsZero() {
		msg.UpdatedAt = now
	}
	if msg.NextAttemptAt.IsZero() {
		msg.NextAttemptAt = now
	}
	if msg.Status == "" {
		msg.Status = "pending"
	}
	if msg.MessageType == "" {
		msg.MessageType = string(MessageTypeText)
	}
	if len(msg.Metadata) == 0 {
		msg.Metadata = models.JSONB(`{}`)
	}
	if msg.ResponseSequence == 0 {
		if err := db.Raw(
			`SELECT COALESCE(MAX(response_sequence), 0) + 1 FROM outbound_messages WHERE conversation_id = ?`,
			msg.ConversationID,
		).Scan(&msg.ResponseSequence).Error; err != nil {
			return fmt.Errorf("assign outbound response sequence: %w", err)
		}
	}
	if err := db.Create(msg).Error; err != nil {
		return fmt.Errorf("create outbound message: %w", err)
	}
	return nil
}

// ClaimOutboundMessages claims sendable outbound rows in FIFO order. A message
// is sendable only when no earlier unresolved message exists for the same
// conversation, so response 2 can never overtake response 1.
func (r *Repository) ClaimOutboundMessages(ctx context.Context, workerID string, limit int, lease time.Duration) ([]OutboundMessage, error) {
	if limit <= 0 {
		limit = 10
	}
	if lease <= 0 {
		lease = time.Minute
	}
	now := time.Now().UTC()
	leaseUntil := now.Add(lease)
	var rows []OutboundMessage
	err := r.db.WithContext(ctx).Raw(
		`WITH candidates AS (
		     SELECT o.id
		       FROM outbound_messages o
		      WHERE (
		          (o.status IN ('pending', 'retry_wait') AND o.next_attempt_at <= ?)
		          OR (o.status = 'sending' AND (o.lease_expires_at IS NULL OR o.lease_expires_at < ?))
		      )
		      AND NOT EXISTS (
		          SELECT 1 FROM outbound_messages p
		           WHERE p.conversation_id = o.conversation_id
		             AND p.status IN ('pending', 'sending', 'retry_wait')
		             AND (
		                 p.response_sequence < o.response_sequence
		                 OR (p.response_sequence = o.response_sequence AND p.created_at < o.created_at)
		             )
		      )
		      ORDER BY o.created_at ASC, o.response_sequence ASC
		      FOR UPDATE SKIP LOCKED
		      LIMIT ?
		 )
		 UPDATE outbound_messages o
		    SET status = 'sending',
		        locked_by = ?,
		        lease_expires_at = ?,
		        attempt_count = o.attempt_count + 1,
		        updated_at = ?
		   FROM candidates c
		  WHERE o.id = c.id
		 RETURNING o.*`,
		now, now, limit, workerID, leaseUntil, now,
	).Scan(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("claim outbound messages: %w", err)
	}
	return rows, nil
}

// CompleteOutboundMessage records provider acceptance and updates the inbox
// message row with the provider message id.
func (r *Repository) CompleteOutboundMessage(ctx context.Context, outboundID uuid.UUID, workerID, providerMessageID, status string) error {
	now := time.Now().UTC()
	if status == "" {
		status = "sent"
	}
	return dbtx.Transaction(ctx, r.db, func(txCtx context.Context) error {
		db := dbtx.DB(txCtx, r.db)
		var row OutboundMessage
		if err := db.Raw(
			`UPDATE outbound_messages
			    SET status = ?, provider_message_id = ?, sent_at = ?,
			        locked_by = '', lease_expires_at = NULL, last_error = '', updated_at = ?
			  WHERE id = ? AND locked_by = ? AND status = 'sending'
			  RETURNING id, conversation_message_id`,
			status, providerMessageID, now, now, outboundID, workerID,
		).Scan(&row).Error; err != nil {
			return fmt.Errorf("complete outbound message: %w", err)
		}
		if row.ID == uuid.Nil {
			return fmt.Errorf("outbound message %s is no longer owned by worker", outboundID)
		}
		if row.ConversationMessageID != nil {
			if err := db.Model(&ConversationMessage{}).
				Where("id = ?", *row.ConversationMessageID).
				Updates(map[string]any{
					"provider_message_id": providerMessageID,
					"status":              "sent",
					"updated_at":          now,
				}).Error; err != nil {
				return fmt.Errorf("update inbox message after outbound send: %w", err)
			}
		}
		return nil
	})
}

// RetryOutboundMessage keeps the generated content and schedules the next
// delivery attempt.
func (r *Repository) RetryOutboundMessage(ctx context.Context, outboundID uuid.UUID, workerID, errMsg string, nextAt time.Time) error {
	now := time.Now().UTC()
	if nextAt.IsZero() {
		nextAt = now
	}
	return dbtx.Transaction(ctx, r.db, func(txCtx context.Context) error {
		db := dbtx.DB(txCtx, r.db)
		var row OutboundMessage
		if err := db.Raw(
			`UPDATE outbound_messages
			    SET status = 'retry_wait', locked_by = '', lease_expires_at = NULL,
			        next_attempt_at = ?, last_error = ?, updated_at = ?
			  WHERE id = ? AND locked_by = ? AND status = 'sending'
			  RETURNING id, conversation_message_id`,
			nextAt, errMsg, now, outboundID, workerID,
		).Scan(&row).Error; err != nil {
			return fmt.Errorf("retry outbound message: %w", err)
		}
		if row.ID == uuid.Nil {
			return fmt.Errorf("outbound message %s is no longer owned by worker", outboundID)
		}
		if row.ConversationMessageID != nil {
			if err := db.Model(&ConversationMessage{}).
				Where("id = ?", *row.ConversationMessageID).
				Updates(map[string]any{"status": "pending", "updated_at": now}).Error; err != nil {
				return fmt.Errorf("mark inbox message pending: %w", err)
			}
		}
		return nil
	})
}

// FailOutboundMessage records a permanent delivery failure. The generated
// content stays available for inspection and replay.
func (r *Repository) FailOutboundMessage(ctx context.Context, outboundID uuid.UUID, workerID, errMsg string) error {
	now := time.Now().UTC()
	return dbtx.Transaction(ctx, r.db, func(txCtx context.Context) error {
		db := dbtx.DB(txCtx, r.db)
		var row OutboundMessage
		if err := db.Raw(
			`UPDATE outbound_messages
			    SET status = 'failed', locked_by = '', lease_expires_at = NULL,
			        last_error = ?, updated_at = ?
			  WHERE id = ? AND locked_by = ? AND status = 'sending'
			  RETURNING id, conversation_message_id`,
			errMsg, now, outboundID, workerID,
		).Scan(&row).Error; err != nil {
			return fmt.Errorf("fail outbound message: %w", err)
		}
		if row.ID == uuid.Nil {
			return fmt.Errorf("outbound message %s is no longer owned by worker", outboundID)
		}
		if row.ConversationMessageID != nil {
			if err := db.Model(&ConversationMessage{}).
				Where("id = ?", *row.ConversationMessageID).
				Updates(map[string]any{"status": "failed", "updated_at": now}).Error; err != nil {
				return fmt.Errorf("mark inbox message failed: %w", err)
			}
		}
		return nil
	})
}

// PipelineStats reports live queue sizes for observability endpoints.
type PipelineStats struct {
	IdleConversations       int64 `json:"idle_conversations"`
	ProcessingConversations int64 `json:"processing_conversations"`
	RetryWaitConversations  int64 `json:"retry_wait_conversations"`
	BlockedConversations    int64 `json:"blocked_conversations"`
	ExpiredLeases           int64 `json:"expired_conversation_leases"`
	PendingMessages         int64 `json:"pending_inbound_messages"`
	OldestPendingSeconds    int64 `json:"oldest_pending_message_age_seconds"`
	PendingOutbound         int64 `json:"pending_outbound_messages"`
	FailedOutbound          int64 `json:"failed_outbound_messages"`
	OldestOutboundSeconds   int64 `json:"oldest_pending_outbound_age_seconds"`
}

// PipelineStats reads one business's queue depths in a single round trip.
func (r *Repository) PipelineStats(ctx context.Context, businessID uuid.UUID) (PipelineStats, error) {
	var stats PipelineStats
	err := r.db.WithContext(ctx).Raw(
		`SELECT
		    (SELECT COUNT(*) FROM conversations WHERE business_id = ? AND processing_state = 'idle') AS idle_conversations,
		    (SELECT COUNT(*) FROM conversations WHERE business_id = ? AND processing_state = 'processing') AS processing_conversations,
		    (SELECT COUNT(*) FROM conversations WHERE business_id = ? AND processing_state = 'retry_wait') AS retry_wait_conversations,
		    (SELECT COUNT(*) FROM conversations WHERE business_id = ? AND processing_state = 'blocked') AS blocked_conversations,
		    (SELECT COUNT(*) FROM conversations WHERE business_id = ? AND processing_state = 'processing' AND pipeline_lease_expires_at IS NOT NULL AND pipeline_lease_expires_at < NOW()) AS expired_leases,
		    (SELECT COUNT(*) FROM conversation_messages WHERE business_id = ? AND processing_status = 'pending') AS pending_messages,
		    COALESCE((SELECT EXTRACT(EPOCH FROM (NOW() - MIN(created_at)))::bigint FROM conversation_messages WHERE business_id = ? AND processing_status = 'pending'), 0) AS oldest_pending_seconds,
		    (SELECT COUNT(*) FROM outbound_messages WHERE business_id = ? AND status IN ('pending', 'retry_wait')) AS pending_outbound,
		    (SELECT COUNT(*) FROM outbound_messages WHERE business_id = ? AND status = 'failed') AS failed_outbound,
		    COALESCE((SELECT EXTRACT(EPOCH FROM (NOW() - MIN(created_at)))::bigint FROM outbound_messages WHERE business_id = ? AND status IN ('pending', 'retry_wait', 'sending')), 0) AS oldest_outbound_seconds`,
		businessID, businessID, businessID, businessID, businessID, businessID, businessID, businessID, businessID, businessID,
	).Scan(&stats).Error
	if err != nil {
		return stats, fmt.Errorf("load conversation pipeline stats: %w", err)
	}
	return stats, nil
}

var _ = gorm.ErrRecordNotFound
