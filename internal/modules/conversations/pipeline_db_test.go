package conversations

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

func createPipelineBusiness(t *testing.T, db *gorm.DB) uuid.UUID {
	t.Helper()
	businessID := uuid.New()
	if err := db.Exec(`INSERT INTO businesses (id, name, business_type, country, currency, status)
		VALUES (?, 'Pipeline Test', 'retail', 'NG', 'NGN', 'active')`, businessID).Error; err != nil {
		t.Fatalf("create business: %v", err)
	}
	t.Cleanup(func() {
		db.Exec("DELETE FROM businesses WHERE id = ?", businessID)
	})
	return businessID
}

func createPipelineConversation(t *testing.T, db *gorm.DB, businessID uuid.UUID) uuid.UUID {
	t.Helper()
	convID := uuid.New()
	if err := db.Exec(`INSERT INTO conversations
		(id, business_id, channel, status, handover_reason, draft_order, last_message_text,
		 last_message_at, conversation_summary, unread_count, created_at, updated_at)
		VALUES (?, ?, 'whatsapp', 'assistant', '', '{}', '', NOW(), '{}', 0, NOW(), NOW())`,
		convID, businessID).Error; err != nil {
		t.Fatalf("create conversation: %v", err)
	}
	return convID
}

func insertPendingMessage(t *testing.T, db *gorm.DB, repo *Repository, businessID, convID uuid.UUID, text string) *ConversationMessage {
	t.Helper()
	msg := &ConversationMessage{
		ConversationID:    convID,
		BusinessID:        businessID,
		SenderRole:        SenderRoleCustomer,
		Text:              text,
		MessageType:       MessageTypeText,
		Metadata:          []byte(`{}`),
		ProviderMessageID: "wamid.pipeline." + uuid.NewString(),
		Status:            "delivered",
		ProcessingStatus:  "pending",
	}
	if err := repo.CreateMessage(context.Background(), msg); err != nil {
		t.Fatalf("create pending message: %v", err)
	}
	return msg
}

func TestPipelineClaimIsExclusivePerConversationAndFIFO(t *testing.T) {
	db := assistantTestDB(t)
	repo := NewRepository(db)
	ctx := context.Background()
	businessID := createPipelineBusiness(t, db)
	convA := createPipelineConversation(t, db, businessID)
	convB := createPipelineConversation(t, db, businessID)

	for _, text := range []string{"m1", "m2", "m3", "m4", "m5"} {
		insertPendingMessage(t, db, repo, businessID, convA, text)
	}
	insertPendingMessage(t, db, repo, businessID, convB, "b1")
	insertPendingMessage(t, db, repo, businessID, convB, "b2")
	// Make both conversations immediately eligible (coalesce window passed).
	if err := db.Exec(`UPDATE conversations SET next_attempt_at = NOW() - INTERVAL '1 second' WHERE business_id = ?`, businessID).Error; err != nil {
		t.Fatalf("open coalesce window: %v", err)
	}

	var wg sync.WaitGroup
	var mu sync.Mutex
	claims := make([]ClaimedTurn, 0, 4)
	for i := 0; i < 2; i++ {
		workerID := "worker-" + uuid.NewString()
		wg.Add(1)
		go func() {
			defer wg.Done()
			claimed, err := repo.ClaimConversationTurns(ctx, workerID, 1, time.Minute, 0, 20)
			if err != nil {
				t.Errorf("claim turns: %v", err)
				return
			}
			mu.Lock()
			claims = append(claims, claimed...)
			mu.Unlock()
		}()
	}
	wg.Wait()

	if len(claims) != 2 {
		t.Fatalf("expected two distinct conversation claims, got %d", len(claims))
	}
	seenConversations := map[uuid.UUID]ClaimedTurn{}
	for _, claim := range claims {
		if _, dup := seenConversations[claim.ConversationID]; dup {
			t.Fatalf("conversation %s was claimed twice concurrently", claim.ConversationID)
		}
		seenConversations[claim.ConversationID] = claim
	}
	claimA, ok := seenConversations[convA]
	if !ok {
		t.Fatalf("conversation A was not claimed")
	}
	if len(claimA.Messages) != 5 {
		t.Fatalf("expected 5 coalesced messages in turn A, got %d", len(claimA.Messages))
	}
	for i, msg := range claimA.Messages {
		if i > 0 && msg.Sequence <= claimA.Messages[i-1].Sequence {
			t.Fatalf("messages out of FIFO order: %d after %d", msg.Sequence, claimA.Messages[i-1].Sequence)
		}
	}
	claimB := seenConversations[convB]
	if len(claimB.Messages) != 2 {
		t.Fatalf("expected 2 messages in turn B, got %d", len(claimB.Messages))
	}

	// A message arriving during processing must not join the running turn.
	late := insertPendingMessage(t, db, repo, businessID, convA, "m6")
	claimedAgain, err := repo.ClaimConversationTurns(ctx, "worker-other", 1, time.Minute, 0, 20)
	if err != nil {
		t.Fatalf("claim while A processing: %v", err)
	}
	for _, claim := range claimedAgain {
		if claim.ConversationID == convA {
			t.Fatal("conversation A was claimed while still processing")
		}
	}

	// Complete turn A: late message stays pending for the next turn.
	if err := repo.CompleteTurn(ctx, TurnCompletion{
		TurnID:         claimA.TurnID,
		BusinessID:     businessID,
		ConversationID: convA,
		WorkerID:       claimA.WorkerID,
		FencingToken:   claimA.FencingToken,
		LastSequence:   claimA.LastSequence,
		ResponseText:   "done",
	}); err != nil {
		t.Fatalf("complete turn A: %v", err)
	}
	var lateStatus string
	if err := db.Table("conversation_messages").Select("processing_status").Where("id = ?", late.ID).Scan(&lateStatus).Error; err != nil {
		t.Fatalf("load late message: %v", err)
	}
	if lateStatus != "pending" {
		t.Fatalf("late message status = %q, want pending for the next turn", lateStatus)
	}

	nextClaims, err := repo.ClaimConversationTurns(ctx, "worker-next", 1, time.Minute, 0, 20)
	if err != nil {
		t.Fatalf("claim next turn: %v", err)
	}
	if len(nextClaims) != 1 || nextClaims[0].ConversationID != convA {
		t.Fatalf("expected next turn for conversation A, got %+v", nextClaims)
	}
	if len(nextClaims[0].Messages) != 1 || nextClaims[0].Messages[0].ID != late.ID {
		t.Fatalf("next turn must contain only the late message, got %d messages", len(nextClaims[0].Messages))
	}
	if nextClaims[0].FencingToken <= claimA.FencingToken {
		t.Fatalf("fencing token did not increase: %d <= %d", nextClaims[0].FencingToken, claimA.FencingToken)
	}

	// Lease expiry lets another worker reclaim conversation B; stale worker
	// commits are rejected by the fencing token.
	if err := db.Exec(`UPDATE conversations
		SET pipeline_lease_expires_at = NOW() - INTERVAL '1 second',
		    assistant_lock_expires_at = NOW() - INTERVAL '1 second'
		WHERE id = ?`, convB).Error; err != nil {
		t.Fatalf("expire lease: %v", err)
	}
	reclaimed, err := repo.ClaimConversationTurns(ctx, "worker-recovery", 1, time.Minute, 0, 20)
	if err != nil {
		t.Fatalf("reclaim expired conversation: %v", err)
	}
	var recovered *ClaimedTurn
	for i := range reclaimed {
		if reclaimed[i].ConversationID == convB {
			recovered = &reclaimed[i]
		}
	}
	if recovered == nil {
		t.Fatal("expired conversation lease was not recovered")
	}
	if recovered.FencingToken <= claimB.FencingToken {
		t.Fatalf("recovery did not bump fencing token: %d <= %d", recovered.FencingToken, claimB.FencingToken)
	}
	if err := repo.CompleteTurn(ctx, TurnCompletion{
		TurnID:         claimB.TurnID,
		BusinessID:     businessID,
		ConversationID: convB,
		WorkerID:       claimB.WorkerID,
		FencingToken:   claimB.FencingToken,
		LastSequence:   claimB.LastSequence,
	}); !errors.Is(err, ErrStaleTurnLease) {
		t.Fatalf("stale worker commit error = %v, want ErrStaleTurnLease", err)
	}
	if err := repo.CompleteTurn(ctx, TurnCompletion{
		TurnID:         recovered.TurnID,
		BusinessID:     businessID,
		ConversationID: convB,
		WorkerID:       recovered.WorkerID,
		FencingToken:   recovered.FencingToken,
		LastSequence:   recovered.LastSequence,
	}); err != nil {
		t.Fatalf("recovered worker commit: %v", err)
	}
}

func TestPipelineCoalescingWindowAndMaxBatch(t *testing.T) {
	db := assistantTestDB(t)
	repo := NewRepository(db)
	ctx := context.Background()
	businessID := createPipelineBusiness(t, db)
	convID := createPipelineConversation(t, db, businessID)

	insertPendingMessage(t, db, repo, businessID, convID, "first")
	if err := repo.ScheduleConversationTurn(ctx, businessID, convID, 2*time.Second); err != nil {
		t.Fatalf("schedule turn: %v", err)
	}
	claimed, err := repo.ClaimConversationTurns(ctx, "worker-1", 5, time.Minute, 0, 3)
	if err != nil {
		t.Fatalf("claim inside coalesce window: %v", err)
	}
	if len(claimed) != 0 {
		t.Fatalf("conversation claimed inside coalesce window: %+v", claimed)
	}

	// Max batch makes the conversation eligible without waiting longer.
	insertPendingMessage(t, db, repo, businessID, convID, "second")
	insertPendingMessage(t, db, repo, businessID, convID, "third")
	claimed, err = repo.ClaimConversationTurns(ctx, "worker-1", 5, time.Minute, 0, 3)
	if err != nil {
		t.Fatalf("claim at max batch: %v", err)
	}
	if len(claimed) != 1 {
		t.Fatalf("expected one claim at max batch, got %d", len(claimed))
	}
	if len(claimed[0].Messages) != 3 {
		t.Fatalf("expected 3 messages in turn, got %d", len(claimed[0].Messages))
	}
	if claimed[0].Messages[0].Text != "first" || claimed[0].Messages[2].Text != "third" {
		t.Fatalf("unexpected message order: %+v", claimed[0].Messages)
	}
}

func TestPipelineOutboundFIFOAndLeaseRecovery(t *testing.T) {
	db := assistantTestDB(t)
	repo := NewRepository(db)
	ctx := context.Background()
	businessID := createPipelineBusiness(t, db)
	convID := createPipelineConversation(t, db, businessID)

	first := &OutboundMessage{
		BusinessID: businessID, ConversationID: convID,
		Content: "reply one", MessageType: "TEXT", Metadata: []byte(`{}`),
	}
	if err := repo.CreateOutboundMessage(ctx, first); err != nil {
		t.Fatalf("create first outbound: %v", err)
	}
	second := &OutboundMessage{
		BusinessID: businessID, ConversationID: convID,
		Content: "reply two", MessageType: "TEXT", Metadata: []byte(`{}`),
	}
	if err := repo.CreateOutboundMessage(ctx, second); err != nil {
		t.Fatalf("create second outbound: %v", err)
	}
	if first.ResponseSequence != 1 || second.ResponseSequence != 2 {
		t.Fatalf("response sequence = %d, %d; want 1, 2", first.ResponseSequence, second.ResponseSequence)
	}

	claimed, err := repo.ClaimOutboundMessages(ctx, "sender-1", 5, time.Minute)
	if err != nil {
		t.Fatalf("claim outbound: %v", err)
	}
	if len(claimed) != 1 || claimed[0].ID != first.ID {
		t.Fatalf("expected only the first outbound message, got %+v", claimed)
	}

	// Second message must not overtake the first while it is unresolved.
	claimed, err = repo.ClaimOutboundMessages(ctx, "sender-2", 5, time.Minute)
	if err != nil {
		t.Fatalf("claim second outbound: %v", err)
	}
	if len(claimed) != 0 {
		t.Fatalf("second outbound overtook the first: %+v", claimed)
	}

	// Expired send lease is reclaimable; the old owner can no longer complete.
	if err := db.Exec(`UPDATE outbound_messages SET lease_expires_at = NOW() - INTERVAL '1 second' WHERE id = ?`, first.ID).Error; err != nil {
		t.Fatalf("expire outbound lease: %v", err)
	}
	recovered, err := repo.ClaimOutboundMessages(ctx, "sender-recovery", 5, time.Minute)
	if err != nil {
		t.Fatalf("reclaim outbound: %v", err)
	}
	if len(recovered) != 1 || recovered[0].ID != first.ID {
		t.Fatalf("expired outbound lease was not recovered: %+v", recovered)
	}
	if err := repo.CompleteOutboundMessage(ctx, first.ID, "sender-1", "wamid.stale", "sent"); err == nil {
		t.Fatal("stale sender completed an outbound message")
	}
	if err := repo.CompleteOutboundMessage(ctx, first.ID, "sender-recovery", "wamid.one", "sent"); err != nil {
		t.Fatalf("complete recovered outbound: %v", err)
	}

	claimed, err = repo.ClaimOutboundMessages(ctx, "sender-1", 5, time.Minute)
	if err != nil {
		t.Fatalf("claim second after first complete: %v", err)
	}
	if len(claimed) != 1 || claimed[0].ID != second.ID {
		t.Fatalf("expected second outbound after first completed, got %+v", claimed)
	}

	// Retry keeps content and waits until next_attempt_at.
	future := time.Now().UTC().Add(time.Minute)
	if err := repo.RetryOutboundMessage(ctx, second.ID, "sender-1", "provider timeout", future); err != nil {
		t.Fatalf("retry outbound: %v", err)
	}
	claimed, err = repo.ClaimOutboundMessages(ctx, "sender-2", 5, time.Minute)
	if err != nil {
		t.Fatalf("claim while retry wait: %v", err)
	}
	if len(claimed) != 0 {
		t.Fatalf("retried outbound claimed before next_attempt_at: %+v", claimed)
	}
	if err := db.Exec(`UPDATE outbound_messages SET next_attempt_at = NOW() - INTERVAL '1 second' WHERE id = ?`, second.ID).Error; err != nil {
		t.Fatalf("open retry window: %v", err)
	}
	claimed, err = repo.ClaimOutboundMessages(ctx, "sender-2", 5, time.Minute)
	if err != nil || len(claimed) != 1 || claimed[0].ID != second.ID {
		t.Fatalf("retried outbound not claimable: %+v err=%v", claimed, err)
	}
	if claimed[0].Content != "reply two" {
		t.Fatalf("retry changed the generated content: %q", claimed[0].Content)
	}
	if err := repo.FailOutboundMessage(ctx, second.ID, "sender-2", "invalid recipient"); err != nil {
		t.Fatalf("fail outbound: %v", err)
	}
	var status string
	if err := db.Table("outbound_messages").Select("status").Where("id = ?", second.ID).Scan(&status).Error; err != nil {
		t.Fatalf("load outbound status: %v", err)
	}
	if status != "failed" {
		t.Fatalf("outbound status = %q, want failed", status)
	}
}

func TestPipelineManyConversationsClaimedConcurrently(t *testing.T) {
	db := assistantTestDB(t)
	repo := NewRepository(db)
	ctx := context.Background()
	businessID := createPipelineBusiness(t, db)
	const conversationCount = 30
	for i := 0; i < conversationCount; i++ {
		convID := createPipelineConversation(t, db, businessID)
		insertPendingMessage(t, db, repo, businessID, convID, "hello")
	}
	if err := db.Exec(`UPDATE conversations SET next_attempt_at = NOW() - INTERVAL '1 second' WHERE business_id = ?`, businessID).Error; err != nil {
		t.Fatalf("open coalesce window: %v", err)
	}

	var wg sync.WaitGroup
	var mu sync.Mutex
	seen := map[uuid.UUID]int{}
	for w := 0; w < 6; w++ {
		workerID := "worker-" + uuid.NewString()
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				claimed, err := repo.ClaimConversationTurns(ctx, workerID, 5, time.Minute, 0, 20)
				if err != nil {
					t.Errorf("claim turns: %v", err)
					return
				}
				if len(claimed) == 0 {
					return
				}
				mu.Lock()
				for _, claim := range claimed {
					seen[claim.ConversationID]++
				}
				mu.Unlock()
			}
		}()
	}
	wg.Wait()

	if len(seen) != conversationCount {
		t.Fatalf("claimed %d conversations, want %d", len(seen), conversationCount)
	}
	for convID, count := range seen {
		if count != 1 {
			t.Fatalf("conversation %s claimed %d times, want 1", convID, count)
		}
	}
}

func TestPipelineCompleteTurnCommitsReplyOutboundAndStatusAtomically(t *testing.T) {
	db := assistantTestDB(t)
	repo := NewRepository(db)
	ctx := context.Background()
	businessID := createPipelineBusiness(t, db)
	convID := createPipelineConversation(t, db, businessID)
	inbound := insertPendingMessage(t, db, repo, businessID, convID, "hello")

	claimed, err := repo.ClaimConversationTurns(ctx, "worker-atomic", 1, time.Minute, 0, 20)
	if err != nil || len(claimed) != 1 {
		t.Fatalf("claim: %+v err=%v", claimed, err)
	}
	turn := claimed[0]
	var commitResult TurnCommitResult
	if err := repo.CompleteTurn(ctx, TurnCompletion{
		TurnID:         turn.TurnID,
		BusinessID:     businessID,
		ConversationID: convID,
		WorkerID:       turn.WorkerID,
		FencingToken:   turn.FencingToken,
		LastSequence:   turn.LastSequence,
		Reply: &TurnReplySpec{
			ClientID:    "assistant:turn:" + turn.TurnID.String(),
			Text:        "Atomic hello",
			MessageType: string(MessageTypeText),
			Metadata:    map[string]any{},
			Outbound:    true,
		},
		Result: &commitResult,
	}); err != nil {
		t.Fatalf("complete turn: %v", err)
	}
	if commitResult.ReplyMessageID == uuid.Nil || len(commitResult.OutboundIDs) != 1 {
		t.Fatalf("commit result = %+v, want reply and one outbound id", commitResult)
	}
	if commitResult.LastMessageText != "Atomic hello" {
		t.Fatalf("last message text = %q", commitResult.LastMessageText)
	}

	var inboundStatus, convState, lockOwner, lastText, turnStatus, turnText string
	var fencingToken int64
	if err := db.Table("conversation_messages").Select("processing_status").Where("id = ?", inbound.ID).Scan(&inboundStatus).Error; err != nil {
		t.Fatalf("load inbound status: %v", err)
	}
	if inboundStatus != "processed" {
		t.Fatalf("inbound status = %q, want processed", inboundStatus)
	}
	if err := db.Table("conversations").Select("processing_state, assistant_lock_owner, last_message_text, fencing_token").Where("id = ?", convID).Row().Scan(&convState, &lockOwner, &lastText, &fencingToken); err != nil {
		t.Fatalf("load conversation: %v", err)
	}
	if convState != "idle" || lockOwner != "" || lastText != "Atomic hello" {
		t.Fatalf("conversation state=%q lock=%q last=%q", convState, lockOwner, lastText)
	}
	if fencingToken != turn.FencingToken {
		t.Fatalf("fencing token changed on commit: %d -> %d", turn.FencingToken, fencingToken)
	}
	if err := db.Table("conversation_turns").Select("status, response_text").Where("id = ?", turn.TurnID).Row().Scan(&turnStatus, &turnText); err != nil {
		t.Fatalf("load turn: %v", err)
	}
	if turnStatus != "completed" || turnText != "Atomic hello" {
		t.Fatalf("turn status=%q text=%q", turnStatus, turnText)
	}

	var replyText, replyStatus, outboundStatus, outboundContent string
	var replySeq int64
	if err := db.Table("conversation_messages").Select("text, status, sequence").Where("id = ?", commitResult.ReplyMessageID).Row().Scan(&replyText, &replyStatus, &replySeq); err != nil {
		t.Fatalf("load reply message: %v", err)
	}
	if replyText != "Atomic hello" || replyStatus != "pending" || replySeq <= inbound.Sequence {
		t.Fatalf("reply text=%q status=%q seq=%d inbound=%d", replyText, replyStatus, replySeq, inbound.Sequence)
	}
	if err := db.Table("outbound_messages").Select("status, content").Where("id = ?", commitResult.OutboundIDs[0]).Row().Scan(&outboundStatus, &outboundContent); err != nil {
		t.Fatalf("load outbound: %v", err)
	}
	if outboundStatus != "pending" || outboundContent != "Atomic hello" {
		t.Fatalf("outbound status=%q content=%q", outboundStatus, outboundContent)
	}
	var outboundTurnID, outboundMessageID uuid.UUID
	if err := db.Table("outbound_messages").Select("turn_id, conversation_message_id").Where("id = ?", commitResult.OutboundIDs[0]).Row().Scan(&outboundTurnID, &outboundMessageID); err != nil {
		t.Fatalf("load outbound links: %v", err)
	}
	if outboundTurnID != turn.TurnID || outboundMessageID != commitResult.ReplyMessageID {
		t.Fatalf("outbound links turn=%s message=%s", outboundTurnID, outboundMessageID)
	}
}

func TestPipelineStaleTurnCommitWritesNothing(t *testing.T) {
	db := assistantTestDB(t)
	repo := NewRepository(db)
	ctx := context.Background()
	businessID := createPipelineBusiness(t, db)
	convID := createPipelineConversation(t, db, businessID)
	inbound := insertPendingMessage(t, db, repo, businessID, convID, "hello")

	claimed, err := repo.ClaimConversationTurns(ctx, "worker-old", 1, time.Minute, 0, 20)
	if err != nil || len(claimed) != 1 {
		t.Fatalf("claim old: %+v err=%v", claimed, err)
	}
	oldTurn := claimed[0]
	if err := db.Exec(`UPDATE conversations
		SET pipeline_lease_expires_at = NOW() - INTERVAL '1 second',
		    assistant_lock_expires_at = NOW() - INTERVAL '1 second'
		WHERE id = ?`, convID).Error; err != nil {
		t.Fatalf("expire lease: %v", err)
	}
	reclaimed, err := repo.ClaimConversationTurns(ctx, "worker-new", 1, time.Minute, 0, 20)
	if err != nil || len(reclaimed) != 1 {
		t.Fatalf("claim new: %+v err=%v", reclaimed, err)
	}
	newTurn := reclaimed[0]
	if err := repo.CompleteTurn(ctx, TurnCompletion{
		TurnID:         oldTurn.TurnID,
		BusinessID:     businessID,
		ConversationID: convID,
		WorkerID:       oldTurn.WorkerID,
		FencingToken:   oldTurn.FencingToken,
		LastSequence:   oldTurn.LastSequence,
		Reply: &TurnReplySpec{
			ClientID:    "assistant:turn:" + oldTurn.TurnID.String(),
			Text:        "stale reply",
			MessageType: string(MessageTypeText),
			Outbound:    true,
		},
	}); !errors.Is(err, ErrStaleTurnLease) {
		t.Fatalf("stale complete error = %v, want ErrStaleTurnLease", err)
	}
	var assistantCount, outboundCount int64
	db.Table("conversation_messages").Where("conversation_id = ? AND sender_role = 'assistant'", convID).Count(&assistantCount)
	db.Table("outbound_messages").Where("conversation_id = ?", convID).Count(&outboundCount)
	if assistantCount != 0 || outboundCount != 0 {
		t.Fatalf("stale commit wrote assistant=%d outbound=%d", assistantCount, outboundCount)
	}
	var inboundStatus string
	db.Table("conversation_messages").Select("processing_status").Where("id = ?", inbound.ID).Scan(&inboundStatus)
	if inboundStatus != "processing" {
		t.Fatalf("stale commit changed inbound status to %q", inboundStatus)
	}

	if err := repo.CompleteTurn(ctx, TurnCompletion{
		TurnID:         newTurn.TurnID,
		BusinessID:     businessID,
		ConversationID: convID,
		WorkerID:       newTurn.WorkerID,
		FencingToken:   newTurn.FencingToken,
		LastSequence:   newTurn.LastSequence,
		Reply: &TurnReplySpec{
			ClientID:    "assistant:turn:" + newTurn.TurnID.String(),
			Text:        "new reply",
			MessageType: string(MessageTypeText),
			Outbound:    true,
		},
	}); err != nil {
		t.Fatalf("new worker complete: %v", err)
	}
	db.Table("conversation_messages").Where("conversation_id = ? AND sender_role = 'assistant'", convID).Count(&assistantCount)
	db.Table("outbound_messages").Where("conversation_id = ?", convID).Count(&outboundCount)
	if assistantCount != 1 || outboundCount != 1 {
		t.Fatalf("new commit wrote assistant=%d outbound=%d, want 1/1", assistantCount, outboundCount)
	}
}

func TestConversationLockUnifiesWebAndAITurns(t *testing.T) {
	db := assistantTestDB(t)
	repo := NewRepository(db)
	ctx := context.Background()
	businessID := createPipelineBusiness(t, db)
	convID := createPipelineConversation(t, db, businessID)
	insertPendingMessage(t, db, repo, businessID, convID, "hello")

	// A web checkout lock prevents an AI turn from being claimed.
	var claimedWhileWeb int
	if err := repo.WithConversationLock(ctx, businessID, convID, func() error {
		claimed, err := repo.ClaimConversationTurns(ctx, "worker-during-web", 5, time.Minute, 0, 20)
		if err != nil {
			return err
		}
		claimedWhileWeb = len(claimed)
		return nil
	}); err != nil {
		t.Fatalf("web lock: %v", err)
	}
	if claimedWhileWeb != 0 {
		t.Fatalf("AI turn was claimed during web lock: %d", claimedWhileWeb)
	}

	// An AI turn lock blocks web checkout until the turn releases it.
	claimed, err := repo.ClaimConversationTurns(ctx, "worker-ai", 1, time.Minute, 0, 20)
	if err != nil || len(claimed) != 1 {
		t.Fatalf("claim ai: %+v err=%v", claimed, err)
	}
	turn := claimed[0]
	webRan := false
	webCtx, cancel := context.WithTimeout(ctx, 150*time.Millisecond)
	defer cancel()
	err = repo.WithConversationLock(webCtx, businessID, convID, func() error {
		webRan = true
		return nil
	})
	if err == nil {
		t.Fatal("web lock acquired while AI turn held the conversation")
	}
	if webRan {
		t.Fatal("web callback ran while AI turn held the conversation")
	}

	if err := repo.RetryTurn(ctx, TurnRetry{
		TurnID:         turn.TurnID,
		BusinessID:     businessID,
		ConversationID: convID,
		WorkerID:       turn.WorkerID,
		FencingToken:   turn.FencingToken,
		Error:          "test release",
		NextAttemptAt:  time.Now().UTC().Add(time.Hour),
	}); err != nil {
		t.Fatalf("retry turn release lock: %v", err)
	}
	webCtx2, cancel2 := context.WithTimeout(ctx, time.Second)
	defer cancel2()
	if err := repo.WithConversationLock(webCtx2, businessID, convID, func() error {
		webRan = true
		return nil
	}); err != nil {
		t.Fatalf("web lock after turn release: %v", err)
	}
	if !webRan {
		t.Fatal("web callback did not run after AI turn released the lock")
	}

	// If a web checkout takes over an expired AI lease, the old AI worker can
	// no longer commit: the lock acquisition bumps the fencing token.
	convB := createPipelineConversation(t, db, businessID)
	insertPendingMessage(t, db, repo, businessID, convB, "hello b")
	reclaimed, err := repo.ClaimConversationTurns(ctx, "worker-ai-b", 1, time.Minute, 0, 20)
	if err != nil || len(reclaimed) != 1 {
		t.Fatalf("claim ai b: %+v err=%v", reclaimed, err)
	}
	turnB := reclaimed[0]
	if err := db.Exec(`UPDATE conversations
		SET pipeline_lease_expires_at = NOW() - INTERVAL '1 second',
		    assistant_lock_expires_at = NOW() - INTERVAL '1 second'
		WHERE id = ?`, convB).Error; err != nil {
		t.Fatalf("expire b lease: %v", err)
	}
	var staleErr error
	if err := repo.WithConversationLock(ctx, businessID, convB, func() error {
		staleErr = repo.CompleteTurn(ctx, TurnCompletion{
			TurnID:         turnB.TurnID,
			BusinessID:     businessID,
			ConversationID: convB,
			WorkerID:       turnB.WorkerID,
			FencingToken:   turnB.FencingToken,
			LastSequence:   turnB.LastSequence,
			Reply: &TurnReplySpec{
				ClientID:    "assistant:turn:" + turnB.TurnID.String(),
				Text:        "stale during web",
				MessageType: string(MessageTypeText),
				Outbound:    true,
			},
		})
		return nil
	}); err != nil {
		t.Fatalf("web takeover lock: %v", err)
	}
	if !errors.Is(staleErr, ErrStaleTurnLease) {
		t.Fatalf("stale AI commit during web lock = %v, want ErrStaleTurnLease", staleErr)
	}
	if err := repo.CompleteTurn(ctx, TurnCompletion{
		TurnID:         turnB.TurnID,
		BusinessID:     businessID,
		ConversationID: convB,
		WorkerID:       turnB.WorkerID,
		FencingToken:   turnB.FencingToken,
		LastSequence:   turnB.LastSequence,
		Reply: &TurnReplySpec{
			ClientID:    "assistant:turn:" + turnB.TurnID.String(),
			Text:        "stale after web",
			MessageType: string(MessageTypeText),
			Outbound:    true,
		},
	}); !errors.Is(err, ErrStaleTurnLease) {
		t.Fatalf("stale AI commit after web release = %v, want ErrStaleTurnLease", err)
	}
	var assistantCount int64
	db.Table("conversation_messages").Where("conversation_id = ? AND sender_role = 'assistant'", convB).Count(&assistantCount)
	if assistantCount != 0 {
		t.Fatalf("expired AI worker wrote %d assistant messages after web takeover", assistantCount)
	}
}
