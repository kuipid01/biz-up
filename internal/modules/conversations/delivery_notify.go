package conversations

import (
	"context"
	"fmt"
	"strings"

	"github.com/google/uuid"

	"github.com/kuipid01/bizup/internal/modules/conversations/assistant"
)

// NotifyDeliveryStatus posts one automatic, server-composed delivery update
// into the customer's conversation. It is called by the deliveries module
// after a status change and never calls the model. The client id is
// deterministic (delivery + status), so a retry or a repeated transition
// posts the message once. A conversation a merchant already holds is left
// alone, matching the paid-order confirmation.
//
// The signed order-page link is appended here, on the status-change message
// only. Ordinary replies and non-status messages never carry it.
func (s *Service) NotifyDeliveryStatus(
	ctx context.Context,
	businessID, conversationID, deliveryID, orderID uuid.UUID,
	orderNumber, status, riderName, riderPhone, vehicle string,
) error {
	if s == nil || conversationID == uuid.Nil || deliveryID == uuid.Nil {
		return nil
	}
	conv, err := s.repo.GetConversationByID(ctx, businessID, conversationID)
	if err != nil || conv == nil {
		return err
	}
	if conv.Status != ConversationStatusAssistant {
		return nil
	}
	text := deliveryStatusText(orderNumber, status, riderName, riderPhone, vehicle)
	if strings.TrimSpace(text) == "" {
		return nil
	}
	if link := s.orderPageURL(businessID, orderID); link != "" {
		text += "\n\nSee your order and the delivery progress here: " + link
	}
	templateName, templateParams := s.deliveryUpdateTemplate(ctx, businessID, conv, orderNumber, status)
	_, err = s.AssistantStore().SendAssistantReply(ctx, assistant.ReplyRequest{
		BusinessID:     businessID,
		ConversationID: conv.ID,
		Text:           text,
		ClientID:       fmt.Sprintf("delivery-status:%s:%s", deliveryID.String(), strings.ToLower(strings.TrimSpace(status))),
		TemplateName:   templateName,
		TemplateParams: templateParams,
	})
	return err
}

// deliveryStatusText renders the customer wording for one delivery state.
// Only the moving states carry rider contact; after delivery the rider's
// phone is never repeated.
func deliveryStatusText(orderNumber, status, riderName, riderPhone, vehicle string) string {
	status = strings.ToLower(strings.TrimSpace(status))
	head := "Order " + strings.TrimSpace(orderNumber) + " update:\n\n"
	riderLine := ""
	if name := strings.TrimSpace(riderName); name != "" {
		riderLine = "\nRider: " + name
		if phone := strings.TrimSpace(riderPhone); phone != "" {
			riderLine += " — " + phone
		}
		if vehicle := strings.TrimSpace(vehicle); vehicle != "" {
			riderLine += "\nLook for: " + vehicle + "."
		}
	}
	switch status {
	case "assigned":
		return head + "A rider has been assigned to your delivery." + riderLine + "\nWe'll message you when your parcel is on its way."
	case "picked_up":
		return head + "Your parcel has been picked up and is out for delivery." + riderLine
	case "in_transit":
		return head + "Your parcel is on its way to you now." + riderLine
	case "delivered":
		return head + "Your parcel has been delivered. Thank you for shopping with us!"
	case "failed":
		return head + "We couldn't complete your delivery on the last attempt. The store will follow up with you shortly to rearrange it."
	case "returned":
		return head + "Your delivery has been returned to the store. The store will follow up with you shortly."
	case "cancelled":
		return head + "This delivery was cancelled. The store will follow up with you shortly."
	}
	return ""
}
