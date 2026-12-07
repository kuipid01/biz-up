package conversations

import (
	"context"
	"fmt"
	"log/slog"
	"strings"

	"github.com/google/uuid"

	"github.com/kuipid01/bizup/internal/modules/conversations/assistant"
	"github.com/kuipid01/bizup/internal/modules/deliveries"
	"github.com/kuipid01/bizup/internal/modules/orders"
)

// confirmPaidOrder runs after a verified payment event. It creates the delivery
// from the address captured before payment and posts one confirmation into the
// conversation (and therefore WhatsApp). It never calls the model.
func (s *Service) confirmPaidOrder(ctx context.Context, businessID, orderID uuid.UUID) error {
	if s.orderGateway == nil {
		return fmt.Errorf("order service is not configured")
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
	// A merchant who took over stays in control; do not flip the conversation
	// back to the assistant just because payment landed.
	if conv.Status != ConversationStatusAssistant {
		return nil
	}

	order, err := s.orderGateway.GetOrder(ctx, businessID, orderID)
	if err != nil || order == nil {
		return err
	}
	if order.PaymentStatus != orders.PaymentStatusPaid {
		return nil
	}

	draft := decodeDraftOrder(conv.DraftOrder)
	if s.deliveryGateway != nil && draft.Delivery != nil && draft.Delivery.AddressID != uuid.Nil {
		_, createErr := s.deliveryGateway.Create(ctx, businessID, nil, deliveries.CreateDeliveryInput{
			OrderID:   order.ID,
			AddressID: draft.Delivery.AddressID,
			FeeMinor:  order.DeliveryFee,
			Note:      "Created automatically after verified payment.",
		})
		if createErr != nil && !strings.Contains(strings.ToLower(createErr.Error()), "already has a delivery") {
			slog.Default().Warn("could not create delivery after payment",
				"business_id", businessID.String(),
				"order_id", order.ID.String(),
				"error", createErr,
			)
		}
	}

	quote := s.deliveryQuote(ctx, businessID, draft)
	money := assistant.FormatMoney(order.Total, order.Currency)

	var text string
	switch {
	case draft.Delivery != nil:
		text = fmt.Sprintf("Payment confirmed for %s (%s).\n\nWe're preparing your order for delivery to %s.",
			order.OrderNumber, money, draft.Delivery.OneLine())
	case quote.Required:
		text = fmt.Sprintf("Payment confirmed for %s (%s).\n\nWe still need your delivery address before dispatch. The delivery fee is quoted separately once we have it, so it is not part of this payment.",
			order.OrderNumber, money)
		if link, linkErr := s.assistantCheckoutLink(ctx, conv); linkErr == nil {
			text += "\nChoose it here: " + link
		}
	default:
		text = fmt.Sprintf("Payment confirmed for %s (%s).\n\nWe're preparing your order now.",
			order.OrderNumber, money)
	}

	_, err = s.AssistantStore().SendAssistantReply(ctx, assistant.ReplyRequest{
		BusinessID:     businessID,
		ConversationID: conv.ID,
		Text:           text,
		ClientID:       "order-paid:" + order.ID.String(),
	})
	return err
}
