package conversations

import (
	"context"
	"fmt"
	"strings"

	"github.com/google/uuid"

	"github.com/kuipid01/bizup/internal/modules/conversations/assistant"
)

// NotifyProgressMedia posts one automatic message to the customer when the
// store adds a progress photo or video to their order. The media itself lives
// on the customer order page; the message carries only the signed order-page
// link, never the file. It is server-composed (no model call) and idempotent
// on the media id, so a retried post cannot message the customer twice. A
// conversation a merchant already holds is left alone, matching the delivery
// status updates.
func (s *Service) NotifyProgressMedia(
	ctx context.Context,
	businessID, orderID, mediaID uuid.UUID,
	kind, caption string,
) error {
	if s == nil || businessID == uuid.Nil || orderID == uuid.Nil || mediaID == uuid.Nil {
		return nil
	}
	finder, ok := s.repo.(interface {
		FindConversationByActiveOrder(ctx context.Context, businessID, orderID uuid.UUID) (*Conversation, error)
	})
	if !ok {
		return nil
	}
	conv, err := finder.FindConversationByActiveOrder(ctx, businessID, orderID)
	if err != nil || conv == nil {
		return err
	}
	if conv.Status != ConversationStatusAssistant {
		return nil
	}
	order, err := s.orderGateway.GetOrder(ctx, businessID, orderID)
	if err != nil || order == nil {
		return err
	}
	kindText := "a new photo"
	if strings.EqualFold(strings.TrimSpace(kind), "video") {
		kindText = "a new video"
	}
	text := fmt.Sprintf("Your store added %s to order %s.\n\nSee it, and your delivery progress, here:", kindText, strings.TrimSpace(order.OrderNumber))
	if caption := strings.TrimSpace(caption); caption != "" {
		text += "\n" + caption
	}
	if link := s.orderPageURL(businessID, orderID); link != "" {
		text += " " + link
	}
	_, err = s.AssistantStore().SendAssistantReply(ctx, assistant.ReplyRequest{
		BusinessID:     businessID,
		ConversationID: conv.ID,
		Text:           text,
		ClientID:       "order-progress:" + mediaID.String(),
	})
	return err
}
