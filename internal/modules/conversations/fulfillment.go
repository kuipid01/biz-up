package conversations

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"time"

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
	if err := s.orderGateway.SetDeliveryState(ctx, businessID, order.ID, "paid"); err != nil {
		slog.Default().Warn("could not mark order paid", "order_id", order.ID.String(), "error", err)
	}

	draft := decodeDraftOrder(conv.DraftOrder)
	if draft.FulfillmentMode != "pickup" && s.deliveryGateway != nil && draft.Delivery != nil && draft.Delivery.AddressID != uuid.Nil {
		dispatched := false
		var lastErr error
		for attempt := 0; attempt < 3 && !dispatched; attempt++ {
			if existing, _ := s.deliveryGateway.OrderDelivery(ctx, businessID, order.ID); existing != nil {
				dispatched = true
				break
			}
			// The distance is geometry, not money, so it is safe to recount
			// here and store it on the delivery for the dashboard.
			distanceKM := 0.0
			if live := s.checkoutQuote(ctx, businessID, draft); live != nil && live.OK {
				distanceKM = live.DistanceKM
			}
			_, createErr := s.deliveryGateway.Create(ctx, businessID, nil, deliveries.CreateDeliveryInput{
				OrderID:    order.ID,
				AddressID:  draft.Delivery.AddressID,
				FeeMinor:   order.DeliveryFee,
				DistanceKM: distanceKM,
				Note:       "Created automatically after verified payment.",
			})
			if createErr == nil || strings.Contains(strings.ToLower(createErr.Error()), "already has a delivery") {
				dispatched = true
				break
			}
			lastErr = createErr
			time.Sleep(time.Duration(150*(attempt+1)) * time.Millisecond)
		}
		state := "dispatching"
		if !dispatched {
			state = "dispatch_failed"
			slog.Default().Warn("could not create delivery after payment",
				"business_id", businessID.String(),
				"order_id", order.ID.String(),
				"error", lastErr,
			)
		} else if s.deliveryHubQuote != nil {
			if _, bookingErr := s.deliveryHubQuote.BookProviderOrder(ctx, businessID, order.ID); bookingErr != nil {
				state = "dispatch_failed"
				slog.Default().Warn("could not book the delivery company",
					"business_id", businessID.String(),
					"order_id", order.ID.String(),
					"error", bookingErr,
				)
			}
		}
		if err := s.orderGateway.SetDeliveryState(ctx, businessID, order.ID, state); err != nil {
			slog.Default().Warn("could not set delivery state", "order_id", order.ID.String(), "error", err)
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

	templateName, templateParams := s.orderConfirmedTemplate(ctx, businessID, conv, order)
	_, err = s.AssistantStore().SendAssistantReply(ctx, assistant.ReplyRequest{
		BusinessID:     businessID,
		ConversationID: conv.ID,
		Text:           text,
		ClientID:       "order-paid:" + order.ID.String(),
		TemplateName:   templateName,
		TemplateParams: templateParams,
	})
	return err
}

// ConfirmPaidOrder lets the payment webhook drive dispatch. It is idempotent:
// a repeated event finds the existing delivery and sends no second message.
func (s *Service) ConfirmPaidOrder(ctx context.Context, businessID, orderID uuid.UUID) error {
	return s.confirmPaidOrder(ctx, businessID, orderID)
}
