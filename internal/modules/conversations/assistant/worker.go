package assistant

import (
	"context"
	"encoding/base64"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/kuipid01/bizup/internal/platform/ai"
	"github.com/kuipid01/bizup/internal/platform/observability"
)

const statusAssistant = "assistant"

// pipelineFailureReply is sent when the assistant cannot finish a turn. It is
// deliberately vague: the store must not invent what went wrong.
const pipelineFailureReply = "Sorry — I couldn't finish that just now. I'm connecting you with the store owner, who will follow up here shortly."

// processJob executes the full end-to-end AI reply pipeline for one inbound
// WhatsApp message:
//  1. Verify conversation exists and status == "assistant".
//  2. Verify idempotency (this provider_message_id has not been answered).
//  3. Load recent chat history and skip stale burst messages if superseded.
//  4. Scan the merchant's active store catalogue for matching products/variants.
//  5. Generate a grounded structured AI decision (reply, products, or handover).
//  6. Persist the message to the inbox, broadcast SSE, and dispatch on WhatsApp.
func (s *Sink) processJob(ctx context.Context, workerID int, job replyJob) {
	// A durable turn worker already holds the conversation lease; taking the
	// lock again would wait on itself.
	if !ConversationLockHeld(ctx) {
		if locker, ok := s.store.(interface {
			WithConversationLock(context.Context, uuid.UUID, uuid.UUID, func() error) error
		}); ok && job.conversationID != uuid.Nil {
			_ = locker.WithConversationLock(ctx, job.businessID, job.conversationID, func() error {
				s.processJobUnlocked(WithConversationLockHeld(ctx), workerID, job)
				return nil
			})
			return
		}
	}
	if !ConversationLockHeld(ctx) && job.conversationID != uuid.Nil {
		key := job.businessID.String() + ":" + job.conversationID.String()
		raw, _ := s.conversationLocks.LoadOrStore(key, &sync.Mutex{})
		lock := raw.(*sync.Mutex)
		lock.Lock()
		defer lock.Unlock()
	}
	s.processJobUnlocked(ctx, workerID, job)
}

var _ = ConversationLockHeld

func (s *Sink) processJobUnlocked(ctx context.Context, workerID int, job replyJob) {
	if job.orderID != uuid.Nil {
		s.processPaidOrder(ctx, workerID, job)
		return
	}

	started := time.Now()
	logFields := []any{
		"service", "assistant",
		"worker_id", fmt.Sprintf("assistant-%d", workerID),
		"business_id", job.businessID.String(),
		"conversation_id", job.conversationID.String(),
		"provider_message_id", job.providerMessageID,
	}
	if job.turnID != uuid.Nil {
		logFields = append(logFields, "turn_id", job.turnID.String())
	}
	log := observability.FromContext(ctx).With(logFields...)

	log.Info("AI assistant job started",
		"event", "assistant.job.started",
		"queue_wait_ms", time.Since(job.enqueuedAt).Milliseconds(),
		"sender", observability.MaskPhone(job.from),
	)

	runCtx, cancel := context.WithTimeout(ctx, s.cfg.RequestTimeout)
	defer cancel()

	// Step 1: Check live conversation status. Only "assistant" conversations
	// receive automated AI replies; "you", "needs_human", and "closed" stay silent.
	conv, err := s.store.GetConversation(runCtx, job.businessID, job.conversationID)
	if err != nil {
		log.Error("AI assistant failed to load conversation",
			"event", "assistant.conversation.load_failed",
			"error", observability.RedactText(err.Error()),
		)
		recordTurnOutcome(ctx, err)
		return
	}
	if conv == nil {
		log.Warn("AI assistant skipped: conversation not found",
			"event", "assistant.job.skipped",
			"reason", "conversation_not_found",
		)
		return
	}
	if !strings.EqualFold(strings.TrimSpace(conv.Status), statusAssistant) {
		log.Info("AI assistant skipped: conversation is not in assistant mode",
			"event", "assistant.job.skipped",
			"reason", "status_not_assistant",
			"conversation_status", conv.Status,
		)
		return
	}

	// Step 2: Deduplicate using deterministic client_id on conversation_messages
	// so event retries never produce duplicate WhatsApp replies.
	clientID := buildAssistantClientID(job)
	if strings.TrimSpace(job.clientIDOverride) != "" {
		clientID = strings.TrimSpace(job.clientIDOverride)
	}
	// Unsupported media is acknowledged and handed to a human rather than sent
	// to the model as empty or fabricated attachment content.
	switch strings.ToLower(strings.TrimSpace(job.mediaType)) {
	case "video", "document", "sticker":
		if s.mediaResolver != nil {
			if _, err := s.mediaResolver(runCtx, job.businessID, conv.ID, job.connectionID,
				job.providerMessageID, job.providerMediaID, job.mediaType, job.mediaURL, job.mimeType); err != nil {
				log.Error("AI assistant could not permanently store unsupported media",
					"event", "assistant.media.storage_failed",
					"error", observability.RedactText(err.Error()),
				)
			}
		}
		s.executeHandover(runCtx, log, conv, clientID, assistantDecision{
			ReplyText:      "Thanks for sharing that file. I can't review this type of attachment automatically yet, but I've received it and will connect you with someone who can help.",
			HandoverReason: "Received unsupported media attachment: " + strings.ToLower(strings.TrimSpace(job.mediaType)),
		}, started)
		return
	}

	var audio []ai.Audio
	var images []ai.Image
	if strings.EqualFold(strings.TrimSpace(job.mediaType), "image") && s.mediaResolver != nil {
		resolved, err := s.mediaResolver(runCtx, job.businessID, conv.ID, job.connectionID,
			job.providerMessageID, job.providerMediaID, job.mediaType, job.mediaURL, job.mimeType)
		if err == nil && resolved != nil && len(resolved.Data) > 0 {
			mime := strings.TrimSpace(resolved.MIME)
			if !strings.HasPrefix(strings.ToLower(mime), "image/") {
				mime = "image/jpeg"
			}
			images = append(images, ai.Image{MIME: mime, Data: base64.StdEncoding.EncodeToString(resolved.Data)})
		}
	}
	if strings.EqualFold(strings.TrimSpace(job.mediaType), "audio") && s.mediaResolver != nil {
		resolved, err := s.mediaResolver(runCtx, job.businessID, conv.ID, job.connectionID,
			job.providerMessageID, job.providerMediaID, job.mediaType, job.mediaURL, job.mimeType)
		if err != nil {
			log.Error("AI assistant could not resolve inbound audio",
				"event", "assistant.media.resolve_failed",
				"error", observability.RedactText(err.Error()),
			)
			s.executeHandover(runCtx, log, conv, clientID, assistantDecision{
				ReplyText:      "Thanks for the audio. I couldn't process it clearly just now, so I've connected you with someone from our team.",
				HandoverReason: "Audio media could not be processed: " + err.Error(),
			}, started)
			return
		}
		if resolved == nil || len(resolved.Data) == 0 {
			s.executeHandover(runCtx, log, conv, clientID, assistantDecision{
				ReplyText:      "Thanks for the audio. I couldn't process it clearly just now, so I've connected you with someone from our team.",
				HandoverReason: "Audio media download returned no content",
			}, started)
			return
		}
		mime := strings.TrimSpace(resolved.MIME)
		if !strings.HasPrefix(strings.ToLower(mime), "audio/") {
			mime = "audio/ogg"
		}
		audio = append(audio, ai.Audio{MIME: mime, Data: base64.StdEncoding.EncodeToString(resolved.Data)})
	}
	if clientID != "" {
		exists, err := s.store.HasMessageByClientID(runCtx, conv.ID, clientID)
		if err != nil {
			log.Error("AI assistant idempotency check failed",
				"event", "assistant.idempotency.failed",
				"error", observability.RedactText(err.Error()),
			)
			return
		}
		if exists {
			log.Info("AI assistant skipped: inbound message already answered",
				"event", "assistant.job.skipped",
				"reason", "already_answered",
				"client_id", clientID,
			)
			return
		}
	}

	// Step 3: Load recent turns for conversational memory and verify this
	// message hasn't already been superseded by a newer customer/agent turn.
	history, err := s.store.ListRecentMessages(runCtx, conv.ID, s.cfg.RecentMessageLimit)
	if err != nil {
		log.Error("AI assistant failed to load conversation history",
			"event", "assistant.history.load_failed",
			"error", observability.RedactText(err.Error()),
		)
		if recordTurnOutcome(ctx, err) {
			return
		}
		s.failSafe(runCtx, log, conv, clientID, started, "Assistant could not load the conversation history.")
		return
	}
	if superseded, reason := isSupersededByNewerTurn(history, job.providerMessageID); superseded {
		log.Info("AI assistant skipped: message superseded by newer turn",
			"event", "assistant.job.skipped",
			"reason", reason,
		)
		return
	}

	log.Info("AI assistant context ready",
		"event", "assistant.context.loaded",
		"history_count", len(history),
		"channel", conv.Channel,
	)

	// Step 4: Load the living cart, payment methods and linked order so the
	// model can add, reduce or swap items and start checkout across turns.
	orderCtx, err := s.store.LoadOrderContext(runCtx, job.businessID, conv.ID)
	if err != nil {
		log.Warn("AI assistant could not load the order context",
			"event", "assistant.order_context.failed",
			"error", observability.RedactText(err.Error()),
		)
	}
	if orderCtx == nil {
		orderCtx = &OrderContext{}
	}

	// A receipt after bank details were sent is verified by the merchant, not by
	// the model. Hand the conversation over instead of guessing payment status.
	if orderCtx.Draft.AwaitingReceipt && strings.TrimSpace(job.mediaType) != "" {
		s.executeHandover(runCtx, log, conv, clientID, assistantDecision{
			ReplyText:      paymentReceiptAcknowledgement(orderCtx.Draft),
			HandoverReason: paymentReceiptHandoverReason(orderCtx.Draft),
		}, started)
		return
	}

	// Step 5: Scan store profile & matching active products/variants.
	business, products, _, err := s.gatherStoreContext(runCtx, log, job.businessID, job.text, history)
	if err != nil {
		log.Error("AI assistant store scan failed",
			"event", "assistant.store.scan.failed",
			"error", observability.RedactText(err.Error()),
		)
		if recordTurnOutcome(ctx, err) {
			return
		}
		s.failSafe(runCtx, log, conv, clientID, started, "Assistant could not load the store catalogue.")
		return
	}

	// Step 6: Ask AI for a grounded decision (reply, products, cart edit, checkout
	// or handover). The model may search the live shop before it answers, so a
	// big catalogue or an odd word never becomes a guessed answer. Transient
	// provider errors are retried with backoff before any handover.
	decision, products, err := s.generateDecisionWithRetry(runCtx, log, business, conv, history, products, orderCtx, job.text, job.mediaType, audio, images)
	if err != nil {
		log.Error("AI assistant reply generation failed",
			"event", "assistant.ai.failed",
			"error", observability.RedactText(err.Error()),
			"duration_ms", time.Since(started).Milliseconds(),
		)
		// A durable turn returns the error so the scheduler can retry with
		// backoff instead of turning every provider error into a handover.
		if recordTurnOutcome(ctx, err) {
			return
		}
		s.failSafe(runCtx, log, conv, clientID, started, "Assistant could not generate a reply (model error or timeout).")
		return
	}
	if orderCtx.Draft.CODConfirmationPending &&
		(IsExplicitCODConfirmation(job.text) || IsExplicitCODDecline(job.text)) {
		decision.Action = "start_checkout"
		decision.Checkout = &checkoutIntent{Method: "cod"}
	}
	if decision.Action == "start_checkout" && decision.Checkout != nil &&
		decision.Checkout.Method == "bank_transfer" &&
		strings.TrimSpace(decision.Checkout.BankAccountID) == "" &&
		orderCtx.Payment.BankTransfer {
		for _, bank := range orderCtx.Payment.BankAccounts {
			if strings.Contains(strings.ToLower(job.text), strings.ToLower(bank.BankName)) ||
				strings.Contains(strings.ToLower(job.text), bank.AccountNumber) {
				decision.Checkout.BankAccountID = bank.ID
				break
			}
		}
	}

	// Some customers ask for an item change and payment in one message. Apply the
	// cart edit first so checkout always prices the latest cart.
	if decision.CartEdit != nil && decision.Action == "start_checkout" {
		if _, err := s.store.ApplyCart(runCtx, cartUpdateRequest(conv, decision.CartEdit)); err != nil {
			log.Error("AI assistant could not apply the cart edit before checkout",
				"event", "assistant.cart.update_failed",
				"error", observability.RedactText(err.Error()),
			)
			s.executeHandover(runCtx, log, conv, clientID, assistantDecision{
				ReplyText:      "I couldn't update your cart just now. Let me connect you with the store owner to sort it out.",
				HandoverReason: "Assistant could not apply a cart update before checkout.",
			}, started)
			return
		}
	}

	// Step 7: Persist to inbox, broadcast SSE, and dispatch outbound WhatsApp.
	switch decision.Action {
	case "handover_human":
		s.executeHandover(runCtx, log, conv, clientID, decision, started)
	case "update_cart":
		s.executeCartUpdate(runCtx, log, conv, clientID, decision, started)
	case "negotiate":
		s.executeNegotiation(runCtx, log, conv, clientID, decision, started)
	case recommendPaymentMethodsAction:
		currency := orderCtx.Draft.Currency
		if currency == "" && business != nil {
			currency = business.Currency
		}
		s.sendReply(runCtx, log, conv, clientID, PaymentMethodsText(orderCtx.Payment, currency), started)
	case "recommend_bank_accounts":
		s.sendReply(runCtx, log, conv, clientID, BankAccountsText(orderCtx.Payment), started)
	case trackOrderAction:
		s.sendReply(runCtx, log, conv, clientID, TrackOrderText(orderCtx), started)
	case "start_checkout":
		s.executeCheckout(runCtx, log, conv, clientID, decision, job.text, started)
	default:
		s.executeReply(runCtx, log, conv, clientID, decision, started)
	}
}

const (
	// aiMaxAttempts bounds retries of a failed model call per inbound turn.
	aiMaxAttempts = 3
	// aiRetryBackoff is multiplied by the attempt number between retries.
	aiRetryBackoff = 200 * time.Millisecond
)

// generateDecisionWithRetry retries transient model failures with a short
// backoff, so a single provider 429 or timeout does not hand the customer to a
// human. It stops as soon as the turn context is done. Only when every attempt
// fails does the caller fall back to the human handover.
func (s *Sink) generateDecisionWithRetry(
	ctx context.Context,
	log *slog.Logger,
	business *BusinessInfo,
	conv *ConversationInfo,
	history []ChatMessage,
	products []StoreProduct,
	orderCtx *OrderContext,
	latestText string,
	mediaType string,
	audio []ai.Audio,
	images []ai.Image,
) (assistantDecision, []StoreProduct, error) {
	var lastErr error
	for attempt := 1; attempt <= aiMaxAttempts; attempt++ {
		decision, updated, err := s.generateDecisionWithLookup(ctx, log, business, conv, history, products, orderCtx, latestText, mediaType, audio, images)
		if err == nil {
			return decision, updated, nil
		}
		lastErr = err
		if wait, limited := IsRateLimited(err); limited {
			log.Warn("AI assistant model call rate limited; scheduling retry later",
				"event", "assistant.ai.rate_limited",
				"retry_after_ms", wait.Milliseconds(),
			)
			break
		}
		if attempt == aiMaxAttempts || ctx.Err() != nil {
			break
		}
		wait := time.Duration(attempt) * aiRetryBackoff
		log.Warn("AI assistant model call failed; retrying",
			"event", "assistant.ai.retry",
			"attempt", attempt,
			"wait_ms", wait.Milliseconds(),
			"error", observability.RedactText(err.Error()),
		)
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return assistantDecision{}, products, lastErr
		case <-timer.C:
		}
	}
	return assistantDecision{}, products, lastErr
}

func cartUpdateRequest(conv *ConversationInfo, edit *cartEdit) CartUpdateRequest {
	req := CartUpdateRequest{
		BusinessID:     conv.BusinessID,
		ConversationID: conv.ID,
		RemoveSKUs:     edit.RemoveSKUs,
		Clear:          edit.Clear,
	}
	if edit.SetItems != nil {
		items := make([]CartItemInput, 0, len(*edit.SetItems))
		for _, item := range *edit.SetItems {
			items = append(items, CartItemInput{SKU: item.SKU, Quantity: item.Quantity})
		}
		req.SetItems = &items
	}
	return req
}

func (s *Sink) executeCartUpdate(
	ctx context.Context,
	log *slog.Logger,
	conv *ConversationInfo,
	clientID string,
	decision assistantDecision,
	started time.Time,
) {
	if decision.CartEdit == nil {
		log.Warn("AI assistant chose update_cart without a cart edit",
			"event", "assistant.cart.empty_edit",
		)
		text := "Tell me what you'd like to add or change and I'll update your cart."
		if current, err := s.store.LoadOrderContext(ctx, conv.BusinessID, conv.ID); err == nil && current != nil {
			text = CartSummaryText(current.Draft, current.Draft.Currency)
		}
		s.sendReply(ctx, log, conv, clientID, text, started)
		return
	}

	updated, err := s.store.ApplyCart(ctx, cartUpdateRequest(conv, decision.CartEdit))
	if err != nil {
		log.Error("AI assistant cart update failed",
			"event", "assistant.cart.update_failed",
			"error", observability.RedactText(err.Error()),
		)
		s.executeHandover(ctx, log, conv, clientID, assistantDecision{
			ReplyText:      "I couldn't update your cart just now. Let me connect you with the store owner to sort it out.",
			HandoverReason: "Assistant could not apply the requested cart change.",
		}, started)
		return
	}

	currency := "NGN"
	text := "Your cart is empty right now. Tell me what you'd like to add and I'll set it up."
	if updated != nil {
		if updated.Draft.Currency != "" {
			currency = updated.Draft.Currency
		}
		text = CartSummaryText(updated.Draft, currency)
	}
	s.sendReply(ctx, log, conv, clientID, text, started)
}

// executeNegotiation asks the server to validate a proposed discount. The
// price message is composed there, never by the model.
func (s *Sink) executeNegotiation(
	ctx context.Context,
	log *slog.Logger,
	conv *ConversationInfo,
	clientID string,
	decision assistantDecision,
	started time.Time,
) {
	if decision.Negotiate == nil {
		log.Warn("AI assistant chose negotiate without a line",
			"event", "assistant.negotiate.empty",
		)
		s.sendReply(ctx, log, conv, clientID, "Which item would you like a better price on?", started)
		return
	}

	result, err := s.store.NegotiatePrice(ctx, NegotiateRequest{
		BusinessID:     conv.BusinessID,
		ConversationID: conv.ID,
		SKU:            decision.Negotiate.SKU,
		AmountMinor:    decision.Negotiate.AmountMinor,
	})
	if err != nil {
		log.Error("AI assistant negotiation failed",
			"event", "assistant.negotiate.failed",
			"error", observability.RedactText(err.Error()),
		)
		s.executeHandover(ctx, log, conv, clientID, assistantDecision{
			ReplyText:      "I couldn't check that price just now. Let me connect you with the store owner.",
			HandoverReason: "Assistant could not validate a negotiated price.",
		}, started)
		return
	}
	if result == nil {
		return
	}
	if result.Handover {
		s.executeHandover(ctx, log, conv, clientID, assistantDecision{
			ReplyText:      result.Message,
			HandoverReason: result.HandoverReason,
		}, started)
		return
	}

	text := strings.TrimSpace(result.Message)
	if text == "" {
		text = "I couldn't change that price. Would you like it at the listed price?"
	}
	s.sendReply(ctx, log, conv, clientID, text, started)
}

// executeCheckout runs the server checkout for a start_checkout decision.
// Only customers with a real name can buy: when no name is known and the
// customer's latest message gives none, the assistant asks for the name once
// and does not call checkout at all. When the message does give a name, it is
// passed through so the server saves it to the customer record once and then
// continues checkout.
func (s *Sink) executeCheckout(
	ctx context.Context,
	log *slog.Logger,
	conv *ConversationInfo,
	clientID string,
	decision assistantDecision,
	latestText string,
	started time.Time,
) {
	customerName := strings.TrimSpace(conv.CustomerName)
	if !conv.CustomerNameKnown {
		customerName = strings.TrimSpace(decision.CustomerName)
	}
	if !conv.CustomerNameKnown && customerName == "" {
		s.sendReply(ctx, log, conv, clientID,
			"Before I place your order, may I have your name? I need it once so I can set up your order and delivery.",
			started)
		return
	}
	method := ""
	if decision.Checkout != nil {
		method = decision.Checkout.Method
	}

	result, err := s.store.Checkout(ctx, CheckoutRequest{
		BusinessID:       conv.BusinessID,
		ConversationID:   conv.ID,
		Method:           method,
		BankAccountID:    checkoutBankAccountID(decision.Checkout),
		CustomerName:     customerName,
		CustomerPhone:    conv.CustomerPhone,
		ConfirmationText: latestText,
	})
	if err != nil {
		log.Error("AI assistant checkout failed",
			"event", "assistant.checkout.failed",
			"error", observability.RedactText(err.Error()),
		)
		s.executeHandover(ctx, log, conv, clientID, assistantDecision{
			ReplyText:      "I couldn't set up payment just now. Let me connect you with the store owner to finish your order.",
			HandoverReason: "Assistant could not complete checkout.",
		}, started)
		return
	}
	if result == nil {
		return
	}
	if result.Handover {
		s.executeHandover(ctx, log, conv, clientID, assistantDecision{
			ReplyText:      result.Message,
			HandoverReason: result.HandoverReason,
		}, started)
		return
	}

	text := strings.TrimSpace(result.Message)
	if text == "" {
		text = "I'm ready to take your order. What would you like to do?"
	}
	s.sendReply(ctx, log, conv, clientID, text, started)
}

func checkoutBankAccountID(intent *checkoutIntent) string {
	if intent == nil {
		return ""
	}
	return strings.TrimSpace(intent.BankAccountID)
}

// failSafe hands the conversation to a human after a pipeline failure instead
// of leaving the customer on read. The job timeout is usually the failure, so
// the handover runs on a fresh context; otherwise it would be cancelled too.
func (s *Sink) failSafe(
	ctx context.Context,
	log *slog.Logger,
	conv *ConversationInfo,
	clientID string,
	started time.Time,
	reason string,
) {
	fallbackCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
	defer cancel()
	s.executeHandover(fallbackCtx, log, conv, clientID, assistantDecision{
		ReplyText:      pipelineFailureReply,
		HandoverReason: reason,
	}, started)
}

func (s *Sink) executeHandover(
	ctx context.Context,
	log *slog.Logger,
	conv *ConversationInfo,
	clientID string,
	decision assistantDecision,
	started time.Time,
) {
	reason := decision.HandoverReason
	if reason == "" {
		reason = "Customer request requires human assistance."
	}
	res, err := s.store.HandoverToHuman(ctx, HandoverRequest{
		BusinessID:     conv.BusinessID,
		ConversationID: conv.ID,
		ClientID:       clientID,
		Reason:         reason,
		ReplyText:      decision.ReplyText,
	})
	if err != nil {
		log.Error("AI assistant handover failed",
			"event", "assistant.handover.failed",
			"error", observability.RedactText(err.Error()),
			"duration_ms", time.Since(started).Milliseconds(),
		)
		recordTurnOutcome(ctx, err)
		return
	}
	log.Info("AI assistant handed conversation over to human",
		"event", "assistant.handover.completed",
		"handover_reason", reason,
		"reply_message_id", res.MessageID.String(),
		"outbound_provider_id", res.ProviderMessageID,
		"duration_ms", time.Since(started).Milliseconds(),
	)
}

func (s *Sink) executeReply(
	ctx context.Context,
	log *slog.Logger,
	conv *ConversationInfo,
	clientID string,
	decision assistantDecision,
	started time.Time,
) {
	if strings.TrimSpace(decision.ReplyText) == "" {
		log.Warn("AI assistant produced an empty reply; skipping send",
			"event", "assistant.reply.empty",
			"duration_ms", time.Since(started).Milliseconds(),
		)
		return
	}

	productUUIDs := make([]uuid.UUID, 0, len(decision.ProductIDs))
	for _, rawID := range decision.ProductIDs {
		if id, err := uuid.Parse(rawID); err == nil && id != uuid.Nil {
			productUUIDs = append(productUUIDs, id)
		}
	}

	res, err := s.store.SendAssistantReply(ctx, ReplyRequest{
		BusinessID:     conv.BusinessID,
		ConversationID: conv.ID,
		ClientID:       clientID,
		Text:           decision.ReplyText,
		ProductIDs:     productUUIDs,
	})
	if err != nil {
		log.Error("AI assistant reply dispatch failed",
			"event", "assistant.reply.failed",
			"error", observability.RedactText(err.Error()),
			"duration_ms", time.Since(started).Milliseconds(),
		)
		recordTurnOutcome(ctx, err)
		return
	}

	log.Info("AI assistant reply sent",
		"event", "assistant.reply.completed",
		"reply_message_id", res.MessageID.String(),
		"outbound_provider_id", res.ProviderMessageID,
		"product_cards_sent", res.ProductCardsSent,
		"duration_ms", time.Since(started).Milliseconds(),
	)
}

// sendReply persists and dispatches a server-composed message. Cart and
// checkout replies never pass through the model's wording because only the
// server may state prices, totals, bank details or payment links.
func (s *Sink) sendReply(
	ctx context.Context,
	log *slog.Logger,
	conv *ConversationInfo,
	clientID string,
	text string,
	started time.Time,
) {
	if strings.TrimSpace(text) == "" {
		log.Warn("AI assistant produced an empty reply; skipping send",
			"event", "assistant.reply.empty",
			"duration_ms", time.Since(started).Milliseconds(),
		)
		return
	}
	res, err := s.store.SendAssistantReply(ctx, ReplyRequest{
		BusinessID:     conv.BusinessID,
		ConversationID: conv.ID,
		ClientID:       clientID,
		Text:           text,
	})
	if err != nil {
		log.Error("AI assistant reply dispatch failed",
			"event", "assistant.reply.failed",
			"error", observability.RedactText(err.Error()),
			"duration_ms", time.Since(started).Milliseconds(),
		)
		recordTurnOutcome(ctx, err)
		return
	}
	log.Info("AI assistant reply sent",
		"event", "assistant.reply.completed",
		"reply_message_id", res.MessageID.String(),
		"outbound_provider_id", res.ProviderMessageID,
		"duration_ms", time.Since(started).Milliseconds(),
	)
}

func paymentReceiptAcknowledgement(draft DraftOrder) string {
	if draft.OrderNumber != "" {
		return "Thanks - I've received your payment receipt for order " + draft.OrderNumber +
			". Our team will confirm it and update your order shortly."
	}
	return "Thanks - I've received your payment receipt. Our team will confirm it and update your order shortly."
}

func paymentReceiptHandoverReason(draft DraftOrder) string {
	if draft.OrderNumber != "" {
		return "Customer sent bank transfer payment receipt for order " + draft.OrderNumber
	}
	return "Customer sent bank transfer payment receipt"
}

// processPaidOrder posts the server-composed payment confirmation (and creates
// the delivery when an address was captured) without calling the model.
func (s *Sink) processPaidOrder(ctx context.Context, workerID int, job replyJob) {
	started := time.Now()
	log := observability.FromContext(ctx).With(
		"service", "assistant",
		"worker_id", fmt.Sprintf("assistant-%d", workerID),
		"business_id", job.businessID.String(),
		"order_id", job.orderID.String(),
	)

	runCtx, cancel := context.WithTimeout(ctx, s.cfg.RequestTimeout)
	defer cancel()

	if err := s.store.ConfirmPaidOrder(runCtx, job.businessID, job.orderID); err != nil {
		log.Error("AI assistant could not confirm a paid order",
			"event", "assistant.order_paid.failed",
			"error", observability.RedactText(err.Error()),
			"duration_ms", time.Since(started).Milliseconds(),
		)
		return
	}
	log.Info("AI assistant confirmed a paid order",
		"event", "assistant.order_paid.completed",
		"duration_ms", time.Since(started).Milliseconds(),
	)
}

func buildAssistantClientID(job replyJob) string {
	if job.providerMessageID != "" {
		return "assistant:" + job.providerMessageID
	}
	if job.eventID != "" {
		return "assistant:event:" + job.eventID
	}
	return ""
}

// isSupersededByNewerTurn checks if a merchant/assistant already replied after
// this inbound message, or if the customer sent a newer message right after it
// (so the worker handles the latest burst turn with full context instead of
// replying twice).
func isSupersededByNewerTurn(history []ChatMessage, providerMessageID string) (bool, string) {
	if providerMessageID == "" || len(history) == 0 {
		return false, ""
	}
	targetIdx := -1
	for i, msg := range history {
		if msg.ProviderMessageID == providerMessageID {
			targetIdx = i
			break
		}
	}
	if targetIdx == -1 {
		return false, ""
	}
	for _, later := range history[targetIdx+1:] {
		if later.SenderRole == "you" || later.SenderRole == "assistant" {
			return true, "already_replied_after_message"
		}
		if later.SenderRole == "customer" && later.ProviderMessageID != "" && later.ProviderMessageID != providerMessageID {
			return true, "newer_customer_message_present"
		}
	}
	return false, ""
}
