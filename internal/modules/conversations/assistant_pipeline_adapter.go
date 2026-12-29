package conversations

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/kuipid01/bizup/internal/modules/conversations/assistant"
)

// This file connects the assistant turn/outbound pipeline interfaces to the
// PostgreSQL repositories. The conversations module owns the database; the
// assistant package owns the worker loops and provider handling.

func mapPipelineErr(err error) error {
	if errors.Is(err, ErrStaleTurnLease) {
		return assistant.ErrStaleTurnLease
	}
	return err
}

func (a *assistantStoreAdapter) ClaimTurns(ctx context.Context, workerID string, limit int, lease, coalesce time.Duration, maxBatch int) ([]assistant.TurnTask, error) {
	repo, ok := a.svc.repo.(interface {
		ClaimConversationTurns(context.Context, string, int, time.Duration, time.Duration, int) ([]ClaimedTurn, error)
	})
	if !ok {
		return nil, nil
	}
	claimed, err := repo.ClaimConversationTurns(ctx, workerID, limit, lease, coalesce, maxBatch)
	if err != nil {
		return nil, err
	}
	tasks := make([]assistant.TurnTask, 0, len(claimed))
	for _, item := range claimed {
		messages := make([]assistant.TurnMessage, 0, len(item.Messages))
		for _, msg := range item.Messages {
			messages = append(messages, assistant.TurnMessage{
				ID:                msg.ID,
				Sequence:          msg.Sequence,
				Text:              msg.Text,
				MediaType:         msg.MediaType,
				MediaURL:          msg.MediaURL,
				ProviderMessageID: msg.ProviderMessageID,
			})
		}
		tasks = append(tasks, assistant.TurnTask{
			TurnID:         item.TurnID,
			BusinessID:     item.BusinessID,
			ConversationID: item.ConversationID,
			WorkerID:       item.WorkerID,
			FencingToken:   item.FencingToken,
			Attempt:        item.Attempt,
			FirstSequence:  item.FirstSequence,
			LastSequence:   item.LastSequence,
			Messages:       messages,
		})
	}
	return tasks, nil
}

func (a *assistantStoreAdapter) CompleteTurn(ctx context.Context, task assistant.TurnTask, result assistant.TurnResult) error {
	repo, ok := a.svc.repo.(interface {
		CompleteTurn(context.Context, TurnCompletion) error
	})
	if !ok {
		return nil
	}
	completion := TurnCompletion{
		TurnID:         task.TurnID,
		BusinessID:     task.BusinessID,
		ConversationID: task.ConversationID,
		WorkerID:       task.WorkerID,
		FencingToken:   task.FencingToken,
		LastSequence:   task.LastSequence,
		CoalesceDelay:  a.svc.conversationCoalesceDelay(),
		Handover:       result.Handover,
		HandoverReason: result.HandoverReason,
	}
	if result.Reply != nil {
		reply := turnReplySpec(*result.Reply)
		completion.Reply = &reply
		completion.ResponseText = result.Reply.Text
		completion.ResponseMetadata = result.Reply.Metadata
	}
	for _, card := range result.Cards {
		completion.Cards = append(completion.Cards, turnReplySpec(card))
	}
	var commitResult TurnCommitResult
	completion.Result = &commitResult
	if err := repo.CompleteTurn(ctx, completion); err != nil {
		return mapPipelineErr(err)
	}
	if result.Reply != nil && a.svc.hub != nil {
		payload := map[string]any{
			"last_message_text": commitResult.LastMessageText,
		}
		if result.Handover {
			payload["status"] = string(ConversationStatusNeedsHuman)
			payload["handover_reason"] = result.HandoverReason
		}
		a.svc.hub.Publish(Event{Type: "message.created", ConversationID: task.ConversationID, Data: map[string]any{"message_id": commitResult.ReplyMessageID.String()}})
		a.svc.hub.Publish(Event{Type: "conversation.updated", ConversationID: task.ConversationID, Data: payload})
	}
	return nil
}

func turnReplySpec(msg assistant.TurnReplyMessage) TurnReplySpec {
	return TurnReplySpec{
		ClientID:    msg.ClientID,
		Text:        msg.Text,
		MessageType: msg.MessageType,
		Metadata:    msg.Metadata,
		Outbound:    msg.Outbound,
	}
}

func (a *assistantStoreAdapter) RetryTurn(ctx context.Context, task assistant.TurnTask, errMsg string, nextAttemptAt time.Time) error {
	repo, ok := a.svc.repo.(interface {
		RetryTurn(context.Context, TurnRetry) error
	})
	if !ok {
		return nil
	}
	return mapPipelineErr(repo.RetryTurn(ctx, TurnRetry{
		TurnID:         task.TurnID,
		BusinessID:     task.BusinessID,
		ConversationID: task.ConversationID,
		WorkerID:       task.WorkerID,
		FencingToken:   task.FencingToken,
		Error:          errMsg,
		NextAttemptAt:  nextAttemptAt,
	}))
}

func (a *assistantStoreAdapter) FailTurn(ctx context.Context, task assistant.TurnTask, errMsg string) error {
	repo, ok := a.svc.repo.(interface {
		FailTurn(context.Context, TurnRetry) error
	})
	if !ok {
		return nil
	}
	return mapPipelineErr(repo.FailTurn(ctx, TurnRetry{
		TurnID:         task.TurnID,
		BusinessID:     task.BusinessID,
		ConversationID: task.ConversationID,
		WorkerID:       task.WorkerID,
		FencingToken:   task.FencingToken,
		Error:          errMsg,
	}))
}

func (a *assistantStoreAdapter) ValidateTurnLease(ctx context.Context, businessID, conversationID uuid.UUID, owner string, fencingToken int64) error {
	repo, ok := a.svc.repo.(interface {
		ValidateConversationLease(context.Context, uuid.UUID, uuid.UUID, string, int64) error
	})
	if !ok {
		return nil
	}
	return mapPipelineErr(repo.ValidateConversationLease(ctx, businessID, conversationID, owner, fencingToken))
}

func (a *assistantStoreAdapter) RenewTurnLease(ctx context.Context, businessID, conversationID uuid.UUID, owner string, fencingToken int64, lease time.Duration) error {
	repo, ok := a.svc.repo.(interface {
		RenewConversationLease(context.Context, uuid.UUID, uuid.UUID, string, int64, time.Duration) error
	})
	if !ok {
		return nil
	}
	return mapPipelineErr(repo.RenewConversationLease(ctx, businessID, conversationID, owner, fencingToken, lease))
}

func (a *assistantStoreAdapter) ClaimOutbound(ctx context.Context, workerID string, limit int, lease time.Duration) ([]assistant.OutboundTask, error) {
	repo, ok := a.svc.repo.(interface {
		ClaimOutboundMessages(context.Context, string, int, time.Duration) ([]OutboundMessage, error)
	})
	if !ok {
		return nil, nil
	}
	rows, err := repo.ClaimOutboundMessages(ctx, workerID, limit, lease)
	if err != nil {
		return nil, err
	}
	tasks := make([]assistant.OutboundTask, 0, len(rows))
	for _, row := range rows {
		meta := map[string]any{}
		if len(row.Metadata) > 0 {
			_ = json.Unmarshal(row.Metadata, &meta)
		}
		tasks = append(tasks, assistant.OutboundTask{
			ID:                    row.ID,
			BusinessID:            row.BusinessID,
			ConversationID:        row.ConversationID,
			TurnID:                row.TurnID,
			ConversationMessageID: row.ConversationMessageID,
			ResponseSequence:      row.ResponseSequence,
			Content:               row.Content,
			MessageType:           row.MessageType,
			Metadata:              meta,
			AttemptCount:          row.AttemptCount,
			CreatedAt:             row.CreatedAt,
		})
	}
	return tasks, nil
}

// SendOutbound performs the external WhatsApp send for one persisted response.
// It never invokes the AI provider.
func (a *assistantStoreAdapter) SendOutbound(ctx context.Context, task assistant.OutboundTask) (string, time.Duration, error) {
	conv, err := a.svc.repo.GetConversationByID(ctx, task.BusinessID, task.ConversationID)
	if err != nil {
		return "", 0, err
	}
	if conv == nil {
		return "", 0, &assistant.PermanentOutboundError{Err: fmt.Errorf("conversation not found")}
	}
	if conv.Channel != "whatsapp" || a.svc.whatsappSender == nil || conv.ChannelConnectionID == nil {
		// Nothing to send for non-WhatsApp or unconnected conversations.
		return "", 0, nil
	}
	content := task.Content
	if task.MessageType == string(MessageTypeProduct) || task.MessageType == string(MessageTypeLink) || task.MessageType == string(MessageTypeConversationLink) {
		if target, _ := task.Metadata["url"].(string); strings.TrimSpace(target) != "" {
			content = strings.TrimSpace(content + " " + target)
		}
	}
	msg := &ConversationMessage{
		ConversationID: conv.ID,
		BusinessID:     conv.BusinessID,
		Text:           content,
		MessageType:    MessageType(task.MessageType),
	}
	templateName, templateParams := templateFromMetadata(task.Metadata)
	if err := a.sendWhatsAppTextWithTemplate(ctx, conv, msg, content, templateName, templateParams); err != nil {
		if wait := assistant.RetryAfterFromError(err); wait > 0 {
			return "", wait, err
		}
		return "", 0, err
	}
	return msg.ProviderMessageID, 0, nil
}

func (a *assistantStoreAdapter) CompleteOutbound(ctx context.Context, task assistant.OutboundTask, workerID, providerMessageID string) error {
	repo, ok := a.svc.repo.(interface {
		CompleteOutboundMessage(context.Context, uuid.UUID, string, string, string) error
	})
	if !ok {
		return nil
	}
	return repo.CompleteOutboundMessage(ctx, task.ID, workerID, providerMessageID, "sent")
}

func (a *assistantStoreAdapter) RetryOutbound(ctx context.Context, task assistant.OutboundTask, workerID, errMsg string, nextAttemptAt time.Time) error {
	repo, ok := a.svc.repo.(interface {
		RetryOutboundMessage(context.Context, uuid.UUID, string, string, time.Time) error
	})
	if !ok {
		return nil
	}
	return repo.RetryOutboundMessage(ctx, task.ID, workerID, errMsg, nextAttemptAt)
}

func (a *assistantStoreAdapter) FailOutbound(ctx context.Context, task assistant.OutboundTask, workerID, errMsg string) error {
	repo, ok := a.svc.repo.(interface {
		FailOutboundMessage(context.Context, uuid.UUID, string, string) error
	})
	if !ok {
		return nil
	}
	return repo.FailOutboundMessage(ctx, task.ID, workerID, errMsg)
}

// hasOutbox reports whether the persistent repository supports the durable
// outbound queue. In-memory test doubles keep the old synchronous send path.
func (a *assistantStoreAdapter) hasOutbox() bool {
	_, ok := a.svc.repo.(interface {
		CreateOutboundMessage(context.Context, *OutboundMessage) error
	})
	return ok
}

func (a *assistantStoreAdapter) createOutbound(ctx context.Context, conv *Conversation, msg *ConversationMessage, content string) error {
	outbox, ok := a.svc.repo.(interface {
		CreateOutboundMessage(context.Context, *OutboundMessage) error
	})
	if !ok {
		return fmt.Errorf("outbound queue is not available")
	}
	var turnID *uuid.UUID
	if lease := assistant.TurnLeaseFromContext(ctx); lease != nil && lease.TurnID != uuid.Nil {
		id := lease.TurnID
		turnID = &id
	}
	msgID := msg.ID
	metadata := msg.Metadata
	if len(metadata) == 0 {
		metadata = []byte(`{}`)
	}
	return outbox.CreateOutboundMessage(ctx, &OutboundMessage{
		BusinessID:            conv.BusinessID,
		ConversationID:        conv.ID,
		TurnID:                turnID,
		ConversationMessageID: &msgID,
		Content:               content,
		MessageType:           string(msg.MessageType),
		Metadata:              metadata,
	})
}

// validateTurnLease rejects writes from a worker whose conversation lease was
// taken over by another worker.
func (a *assistantStoreAdapter) validateTurnLease(ctx context.Context, conv *Conversation) error {
	lease := assistant.TurnLeaseFromContext(ctx)
	if lease == nil {
		return nil
	}
	repo, ok := a.svc.repo.(interface {
		ValidateConversationLease(context.Context, uuid.UUID, uuid.UUID, string, int64) error
	})
	if !ok {
		return nil
	}
	if err := repo.ValidateConversationLease(ctx, conv.BusinessID, conv.ID, lease.Owner, lease.FencingToken); err != nil {
		return mapPipelineErr(err)
	}
	return nil
}

func templateFromMetadata(metadata map[string]any) (string, []string) {
	if metadata == nil {
		return "", nil
	}
	name, _ := metadata["template_name"].(string)
	var params []string
	if raw, ok := metadata["template_params"].([]any); ok {
		for _, item := range raw {
			params = append(params, fmt.Sprint(item))
		}
	}
	return name, params
}
