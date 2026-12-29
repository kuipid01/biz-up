package conversations

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"github.com/kuipid01/bizup/internal/database/models"
	"github.com/kuipid01/bizup/internal/modules/conversations/assistant"
	"github.com/kuipid01/bizup/internal/modules/customers"
	"github.com/kuipid01/bizup/internal/modules/integrations/whatsapp"
)

// AssistantStore exposes the subset of conversations + store data needed by the
// asynchronous AI assistant package, keeping GORM and WhatsApp dispatch inside
// the conversations module.
func (s *Service) AssistantStore() assistant.Store {
	return &assistantStoreAdapter{svc: s}
}

type assistantStoreAdapter struct {
	svc *Service
}

func (a *assistantStoreAdapter) WithConversationLock(ctx context.Context, businessID, conversationID uuid.UUID, fn func() error) error {
	locker, ok := a.svc.repo.(interface {
		WithConversationLock(context.Context, uuid.UUID, uuid.UUID, func() error) error
	})
	if !ok {
		return fn()
	}
	return locker.WithConversationLock(ctx, businessID, conversationID, fn)
}

func (a *assistantStoreAdapter) GetConversation(ctx context.Context, businessID, conversationID uuid.UUID) (*assistant.ConversationInfo, error) {
	conv, err := a.svc.repo.GetConversationByID(ctx, businessID, conversationID)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return nil, err
	}
	if conv == nil {
		return nil, nil
	}

	info := &assistant.ConversationInfo{
		ID:                  conv.ID,
		BusinessID:          conv.BusinessID,
		Channel:             conv.Channel,
		Status:              string(conv.Status),
		ChannelConnectionID: conv.ChannelConnectionID,
		LastMessageAt:       conv.LastMessageAt,
	}
	// Rolling summary (Layer 2) is loaded from the database. It is context,
	// never authoritative business state.
	_ = json.Unmarshal(conv.ConversationSummary, &info.Summary)
	if conv.Customer != nil {
		// Only a real person's name is shown to the model. A phone-as-name
		// placeholder (or the WhatsApp test placeholder) reads as "no name
		// known", so the assistant asks for the name once instead of
		// greeting the buyer by their number.
		if conv.Customer.HasRealName() && !customers.IsPlaceholderName(conv.Customer.DisplayName(), conv.Customer.CustomerPhoneString()) && !strings.EqualFold(conv.Customer.DisplayName(), "WhatsApp Lead") {
			info.CustomerName = conv.Customer.DisplayName()
			info.CustomerNameKnown = true
		}
		if conv.Customer.Phone != nil {
			info.CustomerPhone = strings.TrimSpace(*conv.Customer.Phone)
		}
	}
	return info, nil
}

func (a *assistantStoreAdapter) HasMessageByClientID(ctx context.Context, conversationID uuid.UUID, clientID string) (bool, error) {
	existing, err := a.svc.repo.FindMessageByClientID(ctx, conversationID, clientID)
	if err != nil {
		return false, err
	}
	return existing != nil, nil
}

func (a *assistantStoreAdapter) ListRecentMessages(ctx context.Context, conversationID uuid.UUID, limit int) ([]assistant.ChatMessage, error) {
	rows, err := a.svc.repo.ListMessagesBefore(ctx, conversationID, nil, limit)
	if err != nil {
		return nil, err
	}
	out := make([]assistant.ChatMessage, 0, len(rows))
	for _, row := range rows {
		out = append(out, assistant.ChatMessage{
			ID:                row.ID,
			SenderRole:        string(row.SenderRole),
			Text:              row.Text,
			MediaType:         row.MediaType,
			ProviderMessageID: row.ProviderMessageID,
			CreatedAt:         row.CreatedAt,
		})
	}
	return out, nil
}

func (a *assistantStoreAdapter) GetBusiness(ctx context.Context, businessID uuid.UUID) (*assistant.BusinessInfo, error) {
	biz, err := a.svc.repo.GetBusiness(ctx, businessID)
	if err != nil || biz == nil {
		return nil, err
	}
	methods, err := a.GetBusinessPaymentMethods(ctx, businessID)
	if err != nil {
		return nil, err
	}
	return &assistant.BusinessInfo{
		ID:             biz.ID,
		Name:           biz.Name,
		Description:    biz.Description,
		BusinessType:   biz.BusinessType,
		Country:        biz.Country,
		Currency:       biz.Currency,
		PaymentMethods: methods,
	}, nil
}

func (a *assistantStoreAdapter) GetBusinessPaymentMethods(ctx context.Context, businessID uuid.UUID) ([]assistant.PaymentMethod, error) {
	if a.svc.paymentGateway == nil {
		return []assistant.PaymentMethod{}, nil
	}
	options, err := a.svc.paymentGateway.GetPaymentOptions(ctx, businessID)
	if err != nil {
		return nil, err
	}
	if options == nil {
		return []assistant.PaymentMethod{}, nil
	}
	out := make([]assistant.PaymentMethod, 0, len(options.AvailableMethods()))
	for _, method := range options.AvailableMethods() {
		out = append(out, assistant.PaymentMethod{
			ID:          method,
			Name:        assistant.MethodLabel(method),
			Description: assistant.PaymentMethodDescription(method, *options),
			Type:        method,
			Enabled:     true,
		})
	}
	return out, nil
}
func (a *assistantStoreAdapter) CountActiveProducts(ctx context.Context, businessID uuid.UUID) (int64, error) {
	if searcher, ok := a.svc.repo.(interface {
		CountActiveProducts(context.Context, uuid.UUID) (int64, error)
	}); ok {
		return searcher.CountActiveProducts(ctx, businessID)
	}
	return 0, nil
}

func (a *assistantStoreAdapter) SearchActiveProducts(ctx context.Context, businessID uuid.UUID, terms []string, limit int) ([]assistant.StoreProduct, error) {
	searcher, ok := a.svc.repo.(interface {
		SearchActiveProducts(context.Context, uuid.UUID, []string, int) ([]models.Product, map[uuid.UUID]string, error)
	})
	if !ok {
		return nil, nil
	}
	products, categories, err := searcher.SearchActiveProducts(ctx, businessID, terms, limit)
	if err != nil {
		return nil, err
	}
	out := make([]assistant.StoreProduct, 0, len(products))
	for _, product := range products {
		attrs := map[string]any{}
		_ = json.Unmarshal(product.Attributes, &attrs)

		variants := make([]assistant.StoreVariant, 0, len(product.Variants))
		for _, v := range product.Variants {
			if v.Status != models.ProductStatusActive {
				continue
			}
			opts := map[string]any{}
			_ = json.Unmarshal(v.Options, &opts)
			vAttrs := map[string]any{}
			_ = json.Unmarshal(v.Attributes, &vAttrs)
			variants = append(variants, assistant.StoreVariant{
				ID:         v.ID,
				SKU:        v.SKU,
				PriceMinor: v.NormalPriceMinor,
				Options:    opts,
				Attributes: vAttrs,
			})
		}

		out = append(out, assistant.StoreProduct{
			ID:          product.ID,
			Title:       product.Title,
			Description: product.Description,
			Category:    categories[product.CategoryID],
			Attributes:  attrs,
			URL:         a.svc.productURL(businessID, product.ID),
			Variants:    variants,
		})
	}
	return out, nil
}

func (a *assistantStoreAdapter) LoadOrderContext(ctx context.Context, businessID, conversationID uuid.UUID) (*assistant.OrderContext, error) {
	return a.svc.loadOrderContext(ctx, businessID, conversationID)
}

func (a *assistantStoreAdapter) ApplyCart(ctx context.Context, req assistant.CartUpdateRequest) (*assistant.OrderContext, error) {
	return a.svc.applyCart(ctx, req)
}

func (a *assistantStoreAdapter) NegotiatePrice(ctx context.Context, req assistant.NegotiateRequest) (*assistant.NegotiateResult, error) {
	return a.svc.negotiate(ctx, req)
}

func (a *assistantStoreAdapter) Checkout(ctx context.Context, req assistant.CheckoutRequest) (*assistant.CheckoutResult, error) {
	return a.svc.checkout(ctx, req)
}

func (a *assistantStoreAdapter) ConfirmPaidOrder(ctx context.Context, businessID, orderID uuid.UUID) error {
	return a.svc.confirmPaidOrder(ctx, businessID, orderID)
}

func (a *assistantStoreAdapter) SendAssistantReply(ctx context.Context, req assistant.ReplyRequest) (*assistant.ReplyResult, error) {
	if assistant.ConversationLockHeld(ctx) {
		return a.sendAssistantReplyLocked(ctx, req)
	}
	var result *assistant.ReplyResult
	err := a.WithConversationLock(ctx, req.BusinessID, req.ConversationID, func() error {
		var sendErr error
		result, sendErr = a.sendAssistantReplyLocked(ctx, req)
		return sendErr
	})
	return result, err
}

func (a *assistantStoreAdapter) sendAssistantReplyLocked(ctx context.Context, req assistant.ReplyRequest) (*assistant.ReplyResult, error) {
	conv, err := a.svc.repo.GetConversationByID(ctx, req.BusinessID, req.ConversationID)
	if err != nil {
		return nil, err
	}
	if conv == nil {
		return nil, fmt.Errorf("conversation not found")
	}
	// Human ownership is checked at the send boundary, not only when the job
	// begins. This prevents Gemini output generated before takeover from being
	// delivered after the merchant takes control.
	if conv.Status != ConversationStatusAssistant {
		return &assistant.ReplyResult{}, nil
	}
	// A durable turn worker must still own the conversation lease with the
	// expected fencing token before it may persist a reply.
	if err := a.validateTurnLease(ctx, conv); err != nil {
		return nil, err
	}
	turnMode := assistant.TurnLeaseFromContext(ctx) != nil

	// Idempotency guard: if this inbound message was already answered, return
	// the existing record instead of sending a duplicate WhatsApp reply.
	// A row left in the failed state means the provider call errored before
	// the customer saw anything, so a retry sends that same row again rather
	// than treating the first, failed attempt as done.
	if strings.TrimSpace(req.ClientID) != "" {
		if existing, err := a.svc.repo.FindMessageByClientID(ctx, conv.ID, req.ClientID); err == nil && existing != nil {
			if strings.EqualFold(strings.TrimSpace(existing.Status), "failed") && !turnMode {
				return a.resendAssistantReply(ctx, conv, existing)
			}
			return &assistant.ReplyResult{
				MessageID:         existing.ID,
				ProviderMessageID: existing.ProviderMessageID,
			}, nil
		}
	}

	replyText := strings.TrimSpace(req.Text)
	if replyText == "" {
		return nil, fmt.Errorf("assistant reply text is empty")
	}
	if turnMode {
		return a.stageAssistantReply(ctx, conv, req, replyText)
	}

	useOutbox := a.hasOutbox()
	initialStatus := "sent"
	if useOutbox {
		initialStatus = "pending"
	}
	msg := &ConversationMessage{
		ConversationID: conv.ID,
		BusinessID:     conv.BusinessID,
		SenderRole:     SenderRoleAssistant,
		SenderID:       "assistant",
		Text:           replyText,
		MessageType:    MessageTypeText,
		Metadata:       models.JSONB(`{}`),
		ClientID:       strings.TrimSpace(req.ClientID),
		Status:         initialStatus,
	}
	// Keep the template choice on the row. A retry after a provider failure
	// must fall back to the same approved template, not lose it.
	if strings.TrimSpace(req.TemplateName) != "" {
		appendTemplateParams(msg, req.TemplateName, req.TemplateParams)
	}
	if err := a.svc.repo.CreateMessage(ctx, msg); err != nil {
		return nil, fmt.Errorf("save assistant reply: %w", err)
	}

	if useOutbox {
		// Persist the reply for the outbound delivery pipeline. No WhatsApp
		// call happens here, so the generated text survives provider outages
		// and delivery retries never regenerate the AI response.
		if err := a.createOutbound(ctx, conv, msg, replyText); err != nil {
			return nil, fmt.Errorf("persist outbound reply: %w", err)
		}
	} else {
		// Dispatch the text reply over WhatsApp when the conversation is bound to a
		// connected WhatsApp channel and customer phone. A provider failure marks
		// the row failed (and returns the error) so the caller's retry re-sends
		// the same row instead of stopping at the idempotency guard.
		if err := a.sendWhatsAppTextWithTemplate(ctx, conv, msg, replyText, req.TemplateName, req.TemplateParams); err != nil {
			msg.Status = "failed"
			msg.Text = replyText
			_ = a.updateMessage(ctx, msg)
			return nil, fmt.Errorf("send whatsapp reply: %w", err)
		}
		if err := a.updateMessage(ctx, msg); err != nil {
			return nil, fmt.Errorf("record whatsapp reply result: %w", err)
		}
	}

	// Persist recommended product cards in the inbox and deliver their links on
	// WhatsApp. Using a deterministic client_id per card prevents duplicates.
	cardsSent := 0
	for index, productID := range req.ProductIDs {
		card, cardErr := a.svc.repo.ProductCard(ctx, conv.BusinessID, productID)
		if cardErr != nil || card == nil {
			continue
		}
		card["url"] = a.svc.productURL(conv.BusinessID, productID)
		rawMeta, _ := json.Marshal(card)
		title, _ := card["title"].(string)
		cardText := strings.TrimSpace(title)
		if cardText == "" {
			cardText = "Recommended product"
		}
		cardClientID := ""
		if strings.TrimSpace(req.ClientID) != "" {
			cardClientID = fmt.Sprintf("%s:card:%d", req.ClientID, index)
		}
		cardMsg := &ConversationMessage{
			ConversationID: conv.ID,
			BusinessID:     conv.BusinessID,
			SenderRole:     SenderRoleAssistant,
			SenderID:       "assistant",
			Text:           cardText,
			MessageType:    MessageTypeProduct,
			Metadata:       models.JSONB(rawMeta),
			ClientID:       cardClientID,
			Status:         "sent",
		}
		if err := a.svc.repo.CreateMessage(ctx, cardMsg); err != nil {
			continue
		}
		a.svc.dispatchWhatsApp(ctx, conv, cardMsg)
		a.svc.hub.Publish(Event{Type: "message.created", ConversationID: conv.ID, Data: map[string]any{"message_id": cardMsg.ID.String()}})
		cardsSent++
	}

	// AI replies preserve the existing ownership state. They must never reset
	// needs_human, you, or closed conversations back to assistant.
	conv.LastMessageText = messageSummary(msg)
	conv.LastMessageAt = a.svc.now().UTC()
	_ = a.svc.repo.UpdateConversation(ctx, conv)

	a.svc.hub.Publish(Event{Type: "message.created", ConversationID: conv.ID, Data: map[string]any{"message_id": msg.ID.String()}})
	a.svc.hub.Publish(Event{Type: "conversation.updated", ConversationID: conv.ID, Data: map[string]any{
		"last_message_text": msg.Text,
		"last_message_at":   conv.LastMessageAt,
		"unread_count":      conv.UnreadCount,
		"status":            conv.Status,
	}})

	return &assistant.ReplyResult{
		MessageID:         msg.ID,
		ProviderMessageID: msg.ProviderMessageID,
		ProductCardsSent:  cardsSent,
	}, nil
}

// stageAssistantReply records the reply in the turn collector without touching
// the database. CompleteTurn persists the message and its outbound row in one
// transaction with the turn completion and inbound status update.
func (a *assistantStoreAdapter) stageAssistantReply(ctx context.Context, conv *Conversation, req assistant.ReplyRequest, replyText string) (*assistant.ReplyResult, error) {
	outbound := a.hasOutbox()
	meta := map[string]any{}
	if name := strings.TrimSpace(req.TemplateName); name != "" {
		meta["template_name"] = name
		if len(req.TemplateParams) > 0 {
			meta["template_params"] = req.TemplateParams
		}
	}
	reply := assistant.TurnReplyMessage{
		ClientID:    strings.TrimSpace(req.ClientID),
		Text:        replyText,
		MessageType: string(MessageTypeText),
		Metadata:    meta,
		Outbound:    outbound,
	}
	cards, err := a.stageProductCards(ctx, conv, req.ProductIDs, strings.TrimSpace(req.ClientID), outbound)
	if err != nil {
		return nil, err
	}
	if !assistant.StageTurnResult(ctx, assistant.TurnResult{Reply: &reply, Cards: cards}) {
		return nil, fmt.Errorf("turn reply collector is not available")
	}
	return &assistant.ReplyResult{ProductCardsSent: len(cards)}, nil
}

func (a *assistantStoreAdapter) stageProductCards(ctx context.Context, conv *Conversation, productIDs []uuid.UUID, clientID string, outbound bool) ([]assistant.TurnReplyMessage, error) {
	cards := make([]assistant.TurnReplyMessage, 0, len(productIDs))
	for index, productID := range productIDs {
		card, err := a.svc.repo.ProductCard(ctx, conv.BusinessID, productID)
		if err != nil || card == nil {
			continue
		}
		card["url"] = a.svc.productURL(conv.BusinessID, productID)
		title, _ := card["title"].(string)
		cardText := strings.TrimSpace(title)
		if cardText == "" {
			cardText = "Recommended product"
		}
		cardClientID := ""
		if clientID != "" {
			cardClientID = fmt.Sprintf("%s:card:%d", clientID, index)
		}
		cards = append(cards, assistant.TurnReplyMessage{
			ClientID:    cardClientID,
			Text:        cardText,
			MessageType: string(MessageTypeProduct),
			Metadata:    card,
			Outbound:    outbound,
		})
	}
	return cards, nil
}

// resendAssistantReply re-sends one already-saved assistant message whose
// first provider attempt failed. The text is taken from the saved row, so
// the retry can never change the words. On success the row keeps its id
// and client id and gains the provider result; on failure it stays failed
// for the next retry.
func (a *assistantStoreAdapter) resendAssistantReply(ctx context.Context, conv *Conversation, msg *ConversationMessage) (*assistant.ReplyResult, error) {
	templateName, templateParams := storedTemplate(msg)
	if err := a.sendWhatsAppTextWithTemplate(ctx, conv, msg, strings.TrimSpace(msg.Text), templateName, templateParams); err != nil {
		msg.Status = "failed"
		_ = a.updateMessage(ctx, msg)
		return nil, fmt.Errorf("resend whatsapp reply: %w", err)
	}
	if err := a.updateMessage(ctx, msg); err != nil {
		return nil, fmt.Errorf("record whatsapp reply result: %w", err)
	}
	conv.LastMessageText = messageSummary(msg)
	conv.LastMessageAt = a.svc.now().UTC()
	_ = a.svc.repo.UpdateConversation(ctx, conv)
	a.svc.hub.Publish(Event{Type: "message.created", ConversationID: conv.ID, Data: map[string]any{"message_id": msg.ID.String()}})
	return &assistant.ReplyResult{MessageID: msg.ID, ProviderMessageID: msg.ProviderMessageID}, nil
}

// updateMessage persists the provider result of one assistant message.
func (a *assistantStoreAdapter) updateMessage(ctx context.Context, msg *ConversationMessage) error {
	if updater, ok := a.svc.repo.(interface {
		UpdateMessage(context.Context, *ConversationMessage) error
	}); ok {
		return updater.UpdateMessage(ctx, msg)
	}
	return nil
}

func (a *assistantStoreAdapter) HandoverToHuman(ctx context.Context, req assistant.HandoverRequest) (*assistant.ReplyResult, error) {
	if assistant.ConversationLockHeld(ctx) {
		return a.handoverToHumanLocked(ctx, req)
	}
	var result *assistant.ReplyResult
	err := a.WithConversationLock(ctx, req.BusinessID, req.ConversationID, func() error {
		var handoverErr error
		result, handoverErr = a.handoverToHumanLocked(ctx, req)
		return handoverErr
	})
	return result, err
}

func (a *assistantStoreAdapter) handoverToHumanLocked(ctx context.Context, req assistant.HandoverRequest) (*assistant.ReplyResult, error) {
	conv, err := a.svc.repo.GetConversationByID(ctx, req.BusinessID, req.ConversationID)
	if err != nil {
		return nil, err
	}
	if conv == nil {
		return nil, fmt.Errorf("conversation not found")
	}
	if err := a.validateTurnLease(ctx, conv); err != nil {
		return nil, err
	}

	replyText := strings.TrimSpace(req.ReplyText)
	if replyText == "" {
		replyText = "Let me connect you with someone from our team. A human agent will reply shortly."
	}
	if assistant.TurnLeaseFromContext(ctx) != nil {
		return a.stageHandover(ctx, req, replyText)
	}

	useOutbox := a.hasOutbox()
	initialStatus := "sent"
	if useOutbox {
		initialStatus = "pending"
	}
	msg := &ConversationMessage{
		ConversationID: conv.ID,
		BusinessID:     conv.BusinessID,
		SenderRole:     SenderRoleAssistant,
		SenderID:       "assistant",
		Text:           replyText,
		MessageType:    MessageTypeText,
		Metadata:       models.JSONB(`{}`),
		ClientID:       strings.TrimSpace(req.ClientID),
		Status:         initialStatus,
	}
	if err := a.svc.repo.CreateMessage(ctx, msg); err != nil {
		return nil, fmt.Errorf("save handover message: %w", err)
	}
	if useOutbox {
		if err := a.createOutbound(ctx, conv, msg, replyText); err != nil {
			return nil, fmt.Errorf("persist outbound handover message: %w", err)
		}
	} else {
		a.sendWhatsAppText(ctx, conv, msg, replyText)
	}

	conv.Status = ConversationStatusNeedsHuman
	conv.HandoverReason = strings.TrimSpace(req.Reason)
	conv.LastMessageText = messageSummary(msg)
	conv.LastMessageAt = a.svc.now().UTC()
	_ = a.svc.repo.UpdateConversation(ctx, conv)

	a.svc.hub.Publish(Event{Type: "message.created", ConversationID: conv.ID, Data: map[string]any{"message_id": msg.ID.String()}})
	a.svc.hub.Publish(Event{Type: "conversation.updated", ConversationID: conv.ID, Data: map[string]any{
		"last_message_text": msg.Text,
		"last_message_at":   conv.LastMessageAt,
		"unread_count":      conv.UnreadCount,
		"status":            conv.Status,
		"handover_reason":   conv.HandoverReason,
	}})

	return &assistant.ReplyResult{
		MessageID:         msg.ID,
		ProviderMessageID: msg.ProviderMessageID,
	}, nil
}

// stageHandover records the handover reply and status change for the atomic
// turn commit instead of writing them separately.
func (a *assistantStoreAdapter) stageHandover(ctx context.Context, req assistant.HandoverRequest, replyText string) (*assistant.ReplyResult, error) {
	reply := assistant.TurnReplyMessage{
		ClientID:    strings.TrimSpace(req.ClientID),
		Text:        replyText,
		MessageType: string(MessageTypeText),
		Metadata:    map[string]any{},
		Outbound:    a.hasOutbox(),
	}
	result := assistant.TurnResult{
		Reply:          &reply,
		Handover:       true,
		HandoverReason: strings.TrimSpace(req.Reason),
	}
	if !assistant.StageTurnResult(ctx, result) {
		return nil, fmt.Errorf("turn result collector is not available")
	}
	return &assistant.ReplyResult{}, nil
}

func (a *assistantStoreAdapter) sendWhatsAppText(ctx context.Context, conv *Conversation, msg *ConversationMessage, text string) error {
	return a.sendWhatsAppTextWithTemplate(ctx, conv, msg, text, "", nil)
}

// sendWhatsAppTextWithTemplate sends free-form text. When Meta refuses it
// because the 24 hour customer-service window is closed (error 131047) and
// the caller named an approved template, it retries once with that template
// so no customer message fails silently. Any other error keeps the old
// behaviour: the row is marked failed and the caller can retry.
func (a *assistantStoreAdapter) sendWhatsAppTextWithTemplate(ctx context.Context, conv *Conversation, msg *ConversationMessage, text, templateName string, templateParams []string) error {
	if conv.Channel != "whatsapp" || a.svc.whatsappSender == nil || conv.ChannelConnectionID == nil {
		return nil
	}
	recipient := ""
	if conv.Customer != nil && conv.Customer.Phone != nil {
		recipient = strings.TrimSpace(*conv.Customer.Phone)
	}
	if recipient == "" {
		return nil
	}

	// Determine whether the 24-hour customer-service window is still open.
	// When it is closed, Meta rejects free-form text, so prefer an approved
	// template up front instead of failing first and retrying.
	windowOpen := isWhatsAppWindowOpen(conv.LastMessageAt, a.svc.now().UTC())
	trimmedTemplate := strings.TrimSpace(templateName)

	// Window closed and an approved template is available: send the template
	// directly. Free text would only be rejected by Meta.
	if !windowOpen && trimmedTemplate != "" {
		delivery, err := a.svc.whatsappSender.SendMessage(ctx, whatsapp.SendMessageRequest{
			ConnectionID:    *conv.ChannelConnectionID,
			Recipient:       recipient,
			TemplateName:    trimmedTemplate,
			TemplateParams:  templateParams,
			MessageCategory: "utility",
		})
		if err != nil {
			return err
		}
		if delivery != nil {
			msg.ProviderMessageID = delivery.ProviderMessageID
			msg.Status = string(delivery.Status)
			appendTemplateNote(msg, trimmedTemplate)
		}
		return nil
	}

	// Window closed and no approved template: do not send ordinary free text.
	// Record a clear failure so the caller can surface it and leave the
	// conversation available for human intervention.
	if !windowOpen && trimmedTemplate == "" {
		return fmt.Errorf("whatsapp 24-hour window closed and no approved template configured")
	}

	// Window open (or unknown): send free-form text. If Meta still rejects
	// it because the window is closed (131047) and a template was named,
	// retry once with that template.
	delivery, err := a.svc.whatsappSender.SendMessage(ctx, whatsapp.SendMessageRequest{
		ConnectionID: *conv.ChannelConnectionID,
		Recipient:    recipient,
		Text:         text,
	})
	if err != nil && trimmedTemplate != "" && isWhatsAppWindowClosedError(err) {
		delivery, err = a.svc.whatsappSender.SendMessage(ctx, whatsapp.SendMessageRequest{
			ConnectionID:    *conv.ChannelConnectionID,
			Recipient:       recipient,
			TemplateName:    trimmedTemplate,
			TemplateParams:  templateParams,
			MessageCategory: "utility",
		})
		if err == nil && delivery != nil {
			msg.ProviderMessageID = delivery.ProviderMessageID
			msg.Status = string(delivery.Status)
			appendTemplateNote(msg, trimmedTemplate)
			return nil
		}
	}
	if err != nil {
		return err
	}
	if delivery != nil {
		msg.ProviderMessageID = delivery.ProviderMessageID
		msg.Status = string(delivery.Status)
	}
	return nil
}

// appendTemplateNote records, inside the saved message metadata, that Meta
// delivered this text as an approved template. The merchant inbox shows the
// full saved text; WhatsApp shows the template wording.
// appendTemplateParams stores the template name and params on the row.
func appendTemplateParams(msg *ConversationMessage, templateName string, params []string) {
	if msg == nil {
		return
	}
	meta := map[string]any{}
	_ = json.Unmarshal(msg.Metadata, &meta)
	meta["template_name"] = strings.TrimSpace(templateName)
	if len(params) > 0 {
		meta["template_params"] = params
	}
	if raw, err := json.Marshal(meta); err == nil {
		msg.Metadata = models.JSONB(raw)
	}
}

// storedTemplate reads the template choice saved on a failed row.
func storedTemplate(msg *ConversationMessage) (string, []string) {
	if msg == nil {
		return "", nil
	}
	var meta struct {
		TemplateName   string   `json:"template_name"`
		TemplateParams []string `json:"template_params"`
	}
	_ = json.Unmarshal(msg.Metadata, &meta)
	return strings.TrimSpace(meta.TemplateName), meta.TemplateParams
}

func appendTemplateNote(msg *ConversationMessage, templateName string) {
	if msg == nil {
		return
	}
	meta := map[string]any{}
	_ = json.Unmarshal(msg.Metadata, &meta)
	meta["template_name"] = strings.TrimSpace(templateName)
	meta["template_fallback"] = true
	if raw, err := json.Marshal(meta); err == nil {
		msg.Metadata = models.JSONB(raw)
	}
}
