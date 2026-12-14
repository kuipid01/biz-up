package deliveries

import (
	"context"
	"log/slog"
	"strings"

	"github.com/google/uuid"
)

// CustomerNotifier posts a server-composed status message into the customer's
// WhatsApp conversation. It is wired by the server composition root; the
// deliveries module never talks to the model and never reaches into the
// conversations module directly. Implementations must stay idempotent.
type CustomerNotifier interface {
	NotifyDeliveryStatus(ctx context.Context, businessID, conversationID, deliveryID, orderID uuid.UUID, orderNumber, status, riderName, riderPhone, vehicle string) error
}

// customerNotifiableStatuses are the delivery states the customer hears about
// automatically. Accepted and arrived are part of the rider's trip to the
// store and stay silent, so the customer is not spammed step by step.
var customerNotifiableStatuses = map[string]bool{
	StatusAssigned:  true,
	StatusPickedUp:  true,
	StatusInTransit: true,
	StatusDelivered: true,
	StatusFailed:    true,
	StatusReturned:  true,
	StatusCancelled: true,
}

// CustomerNotifiable reports whether a status change should tell the customer.
func CustomerNotifiable(status string) bool {
	return customerNotifiableStatuses[strings.ToLower(strings.TrimSpace(status))]
}

// notifyCustomer reports one delivery status change to the customer, when a
// conversation is linked to the order and the notifier is wired. Failures are
// logged only: a broken customer message must never fail the delivery change
// itself, and the deterministic client id in the notifier makes retries safe.
func (s *Service) notifyCustomer(ctx context.Context, d *Delivery) {
	if s == nil || s.customerNotifier == nil || d == nil {
		return
	}
	status := strings.ToLower(strings.TrimSpace(d.Status))
	if !CustomerNotifiable(status) {
		return
	}
	if d.ConversationID == nil || *d.ConversationID == uuid.Nil {
		return
	}
	vehicle := strings.TrimSpace(d.RiderVehicleType)
	if vehicle == "" {
		vehicle = strings.TrimSpace(d.RiderVehiclePlate)
	} else if strings.TrimSpace(d.RiderVehiclePlate) != "" {
		vehicle += " - " + strings.TrimSpace(d.RiderVehiclePlate)
	}
	if err := s.customerNotifier.NotifyDeliveryStatus(
		ctx, d.BusinessID, *d.ConversationID, d.ID, d.OrderID, d.OrderNumber, status, d.RiderName, d.RiderPhone, vehicle,
	); err != nil {
		slog.Default().Warn("could not send the automatic delivery message",
			"delivery_id", d.ID.String(), "status", status, "error", err)
	}
}

// SetCustomerNotifier wires the automatic customer status messages. The server
// calls it once conversations exist.
func (s *Service) SetCustomerNotifier(notifier CustomerNotifier) { s.customerNotifier = notifier }
