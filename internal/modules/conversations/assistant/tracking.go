package assistant

import (
	"fmt"
	"strings"
	"time"
)

// TrackOrderText composes the tracking reply on the server from the recorded
// delivery facts. The model only chooses this action; it never writes the
// facts, so a tracking answer cannot be invented. The rider's exact location
// is included only while the delivery is in progress, and the rider's phone
// only while the job is moving — after delivery both are withheld.
func TrackOrderText(orderCtx *OrderContext) string {
	if orderCtx == nil || orderCtx.ActiveOrder == nil {
		return "I don't have a placed order to track in this chat yet. If you have just paid, tell me and I'll check."
	}
	order := orderCtx.ActiveOrder
	d := orderCtx.Delivery
	// The customer asked about this order, so this reply carries the order
	// page link. Ordinary replies never do. It is appended at the end, after
	// every fact, so withholding it never changes the tracking wording.
	pageLine := ""
	if link := strings.TrimSpace(orderCtx.OrderPageURL); link != "" {
		pageLine = "\n\nSee your order, the store's progress photos and videos, and the live delivery stage here: " + link
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Order %s (payment %s, status %s).\n\n", order.OrderNumber, order.PaymentStatus, order.OrderStatus)

	if !d.Required && d.State == "" && d.Shipment == nil {
		b.WriteString("This order is for pickup, so there is no delivery to track.")
		b.WriteString(pageLine)
		return strings.TrimSpace(b.String())
	}

	state := strings.ToLower(strings.TrimSpace(d.State))
	if state == "" {
		b.WriteString("The delivery is not booked yet. We'll let you know as soon as it is.")
		b.WriteString(pageLine)
		return strings.TrimSpace(b.String())
	}

	moving := DeliveryLocationVisible(state)
	switch state {
	case "unassigned":
		b.WriteString("We have your order and are preparing it. A rider has not been assigned yet — we'll message you as soon as one is on the way.")
	case "assigned":
		b.WriteString("A rider has been assigned and is heading to the store to collect your parcel.")
		if d.AssignedAt != nil {
			fmt.Fprintf(&b, "\nAssigned at %s.", formatTrackingTime(*d.AssignedAt))
		}
	case "accepted":
		b.WriteString("Your rider has accepted the job and is on the way to the store.")
		if d.AcceptedAt != nil {
			fmt.Fprintf(&b, "\nAccepted at %s.", formatTrackingTime(*d.AcceptedAt))
		}
	case "arrived":
		b.WriteString("Your rider has arrived at the store and is picking up your parcel.")
	case "picked_up":
		b.WriteString("Your parcel has been picked up and is out for delivery.")
		if d.PickedUpAt != nil {
			fmt.Fprintf(&b, "\nPicked up at %s.", formatTrackingTime(*d.PickedUpAt))
		}
	case "in_transit":
		b.WriteString("Your parcel is on its way to you now.")
	case "delivered":
		b.WriteString("Your parcel has been delivered. Thank you!")
		if d.DeliveredAt != nil {
			fmt.Fprintf(&b, "\nDelivered at %s.", formatTrackingTime(*d.DeliveredAt))
		}
		if d.DeliveryProofRecorded {
			b.WriteString("\nThe rider recorded a delivery photo.")
		}
	case "failed":
		b.WriteString("We couldn't complete this delivery on the last attempt. The store will follow up with you shortly to rearrange it.")
	case "returned":
		b.WriteString("This delivery has been returned to the store. The store will follow up with you shortly.")
	case "cancelled":
		b.WriteString("This delivery was cancelled.")
	default:
		b.WriteString("Delivery status: " + d.State + ".")
	}

	if moving {
		if d.RiderAssigned || d.RiderName != "" {
			b.WriteString("\n\nRider: ")
			if d.RiderName != "" {
				b.WriteString(d.RiderName)
			} else {
				b.WriteString("assigned")
			}
			if d.RiderPhone != "" {
				b.WriteString(" — " + d.RiderPhone)
			}
			if d.RiderVehicleType != "" || d.RiderVehiclePlate != "" {
				vehicle := strings.TrimSpace(d.RiderVehicleType)
				if vehicle == "" {
					vehicle = "vehicle"
				}
				if d.RiderVehiclePlate != "" {
					vehicle += " - " + strings.TrimSpace(d.RiderVehiclePlate)
				}
				b.WriteString("\nLook for: " + vehicle + ".")
			}
		}
		if d.PickupProofRecorded {
			b.WriteString("\nThe rider sent a pickup photo of your parcel.")
		}
		if d.RiderLatitude != nil && d.RiderLongitude != nil {
			fmt.Fprintf(&b, "\nRider location: https://www.google.com/maps/search/?api=1&query=%.6f,%.6f", *d.RiderLatitude, *d.RiderLongitude)
			if d.RiderLocationUpdatedAt != nil {
				fmt.Fprintf(&b, " (updated %s)", formatTrackingTime(*d.RiderLocationUpdatedAt))
			}
		}
		if d.ETAMinutes != nil && *d.ETAMinutes > 0 {
			fmt.Fprintf(&b, "\nEstimated arrival: about %d minutes.", *d.ETAMinutes)
		}
	}

	if d.Shipment != nil {
		ship := d.Shipment
		b.WriteString("\n\nCarrier: ")
		if ship.Courier != "" {
			b.WriteString(ship.Courier)
		} else if ship.Provider != "" {
			b.WriteString(ship.Provider)
		}
		if ship.Status != "" {
			b.WriteString(" — " + ship.Status)
		}
		if ship.TrackingNumber != "" {
			b.WriteString("\nTracking number: " + ship.TrackingNumber)
		}
		if ship.TrackingURL != "" {
			b.WriteString("\nTrack here: " + ship.TrackingURL)
		}
	}

	b.WriteString(pageLine)
	return strings.TrimSpace(b.String())
}

// formatTrackingTime renders a recorded delivery moment for a customer. It
// stays in UTC RFC3339 so the value is unambiguous; the store's riders work
// in one timezone at a time and a wrong local guess is worse than none.
func formatTrackingTime(value time.Time) string {
	return value.UTC().Format("2006-01-02 15:04 UTC")
}
