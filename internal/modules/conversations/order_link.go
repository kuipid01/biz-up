package conversations

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/kuipid01/bizup/internal/modules/deliveries"
	"github.com/kuipid01/bizup/internal/modules/orders"
)

const (
	// orderLinkVersion is the signed token version, so a future token change
	// can reject old links instead of misreading them.
	orderLinkVersion = "v1"
	// orderLinkTTL keeps a sent order link useful for a typical delivery
	// window. Every status message and tracking reply mints a fresh one, so
	// the customer is never stuck with an expired link mid-delivery.
	orderLinkTTL = 30 * 24 * time.Hour
)

// SetOrderLinkSecret wires the secret that signs customer order-page links.
// The server passes its JWT secret; without it, order links are not minted.
func (s *Service) SetOrderLinkSecret(secret string) {
	s.orderLinkSecret = strings.TrimSpace(secret)
}

// orderPageURL mints the signed customer order-page link for one order. The
// link is sent only when the customer asks about the order and when the
// delivery status changes, never on ordinary replies.
func (s *Service) orderPageURL(businessID, orderID uuid.UUID) string {
	if s == nil || businessID == uuid.Nil || orderID == uuid.Nil || strings.TrimSpace(s.orderLinkSecret) == "" {
		return ""
	}
	expires := s.now().UTC().Add(orderLinkTTL).Unix()
	body := fmt.Sprintf("%s.%s.%s.%d", orderLinkVersion, businessID.String(), orderID.String(), expires)
	sig := hmac.New(sha256.New, []byte(s.orderLinkSecret))
	_, _ = sig.Write([]byte(body))
	token := body + "." + fmt.Sprintf("%x", sig.Sum(nil))
	path := "/order/" + token
	if strings.TrimSpace(s.publicWebURL) == "" {
		return path
	}
	return strings.TrimRight(s.publicWebURL, "/") + path
}

// parseOrderToken verifies a signed order token and returns the business and
// order it names. A tampered, expired or malformed token is refused.
func (s *Service) parseOrderToken(token string) (uuid.UUID, uuid.UUID, error) {
	if s == nil || strings.TrimSpace(s.orderLinkSecret) == "" {
		return uuid.Nil, uuid.Nil, fmt.Errorf("order links are not configured")
	}
	parts := strings.Split(strings.TrimSpace(token), ".")
	if len(parts) != 5 || parts[0] != orderLinkVersion {
		return uuid.Nil, uuid.Nil, fmt.Errorf("invalid order link")
	}
	expires, err := strconv.ParseInt(parts[3], 10, 64)
	if err != nil {
		return uuid.Nil, uuid.Nil, fmt.Errorf("invalid order link")
	}
	body := strings.Join(parts[:4], ".")
	sig := hmac.New(sha256.New, []byte(s.orderLinkSecret))
	_, _ = sig.Write([]byte(body))
	want := fmt.Sprintf("%x", sig.Sum(nil))
	if !hmac.Equal([]byte(want), []byte(parts[4])) {
		return uuid.Nil, uuid.Nil, fmt.Errorf("invalid order link")
	}
	if s.now().UTC().Unix() > expires {
		return uuid.Nil, uuid.Nil, fmt.Errorf("order link expired")
	}
	businessID, err := uuid.Parse(parts[1])
	if err != nil || businessID == uuid.Nil {
		return uuid.Nil, uuid.Nil, fmt.Errorf("invalid order link")
	}
	orderID, err := uuid.Parse(parts[2])
	if err != nil || orderID == uuid.Nil {
		return uuid.Nil, uuid.Nil, fmt.Errorf("invalid order link")
	}
	return businessID, orderID, nil
}

// PublicOrderView is the customer order page payload. It deliberately carries
// no customer identity beyond the city's general delivery hint, no internal
// IDs the customer cannot use, and no rider location once the delivery is
// done. The rider's exact location appears only while the parcel is in
// transit, and a rider home address is never stored or shown.
type PublicOrderView struct {
	BusinessName  string                      `json:"business_name"`
	OrderNumber   string                      `json:"order_number"`
	PaymentStatus string                      `json:"payment_status"`
	OrderStatus   string                      `json:"order_status"`
	Currency      string                      `json:"currency"`
	Subtotal      int64                       `json:"subtotal"`
	Discount      int64                       `json:"discount"`
	DeliveryFee   int64                       `json:"delivery_fee"`
	Tax           int64                       `json:"tax"`
	Total         int64                       `json:"total"`
	Items         []PublicOrderItem           `json:"items"`
	Delivery      *PublicOrderDelivery        `json:"delivery,omitempty"`
	Progress      []orders.OrderProgressMedia `json:"progress"`
	PlacedAt      time.Time                   `json:"placed_at"`
}

// PublicOrderItem is one line of the customer order page.
type PublicOrderItem struct {
	ProductName string `json:"product_name"`
	VariantName string `json:"variant_name,omitempty"`
	SKU         string `json:"sku,omitempty"`
	Quantity    int    `json:"quantity"`
	UnitPrice   int64  `json:"unit_price"`
	Total       int64  `json:"total"`
}

// PublicOrderDelivery is the delivery half of the customer order page. The
// rider's exact location and phone exist only while the parcel is moving;
// after delivery they are empty, so the page cannot show them later.
type PublicOrderDelivery struct {
	Status           string     `json:"status"`
	RiderName        string     `json:"rider_name,omitempty"`
	RiderPhone       string     `json:"rider_phone,omitempty"`
	Vehicle          string     `json:"vehicle,omitempty"`
	Latitude         *float64   `json:"latitude,omitempty"`
	Longitude        *float64   `json:"longitude,omitempty"`
	LocationAt       *time.Time `json:"location_updated_at,omitempty"`
	DeliveryCity     string     `json:"delivery_city,omitempty"`
	AssignedAt       *time.Time `json:"assigned_at,omitempty"`
	PickedUpAt       *time.Time `json:"picked_up_at,omitempty"`
	InTransitAt      *time.Time `json:"in_transit_at,omitempty"`
	DeliveredAt      *time.Time `json:"delivered_at,omitempty"`
	PickupProofURL   string     `json:"pickup_proof_url,omitempty"`
	DeliveryProofURL string     `json:"delivery_proof_url,omitempty"`
}

// PublicOrder resolves one signed order token into the customer page view.
// It fails closed: an unknown business, a missing order gateway or a missing
// order reports an error instead of an empty page.
func (s *Service) PublicOrder(ctx context.Context, token string) (*PublicOrderView, error) {
	businessID, orderID, err := s.parseOrderToken(token)
	if err != nil {
		return nil, err
	}
	if s.orderGateway == nil {
		return nil, fmt.Errorf("order service is not configured")
	}
	order, err := s.orderGateway.GetOrder(ctx, businessID, orderID)
	if err != nil || order == nil {
		return nil, err
	}
	view := &PublicOrderView{
		OrderNumber:   order.OrderNumber,
		PaymentStatus: string(order.PaymentStatus),
		OrderStatus:   string(order.OrderStatus),
		Currency:      order.Currency,
		Subtotal:      order.Subtotal,
		Discount:      order.Discount,
		DeliveryFee:   order.DeliveryFee,
		Tax:           order.Tax,
		Total:         order.Total,
		PlacedAt:      order.CreatedAt,
	}
	for _, item := range order.Items {
		sku := ""
		if item.SKU != nil {
			sku = *item.SKU
		}
		variant := ""
		if item.VariantName != nil {
			variant = *item.VariantName
		}
		total := item.Total
		if total == 0 {
			total = item.UnitPrice * int64(item.Quantity)
		}
		view.Items = append(view.Items, PublicOrderItem{
			ProductName: item.ProductName, VariantName: variant, SKU: sku,
			Quantity: item.Quantity, UnitPrice: item.UnitPrice, Total: total,
		})
	}
	if business, err := s.repo.GetBusiness(ctx, businessID); err == nil && business != nil {
		view.BusinessName = business.Name
	}
	if lister, ok := s.orderGateway.(interface {
		ListProgressMedia(ctx context.Context, businessID, orderID uuid.UUID) ([]orders.OrderProgressMedia, error)
	}); ok {
		if rows, err := lister.ListProgressMedia(ctx, businessID, orderID); err == nil && rows != nil {
			view.Progress = rows
		}
	}
	if view.Progress == nil {
		view.Progress = []orders.OrderProgressMedia{}
	}
	if s.deliveryGateway != nil {
		if delivery, err := s.deliveryGateway.OrderDelivery(ctx, businessID, orderID); err == nil && delivery != nil {
			view.Delivery = publicOrderDelivery(delivery)
		}
	}
	return view, nil
}

// publicOrderDelivery narrows a delivery record to what the customer may see.
// The rider's exact location and phone exist only while the parcel is moving
// (in transit to the customer); no rider home address is ever included.
func publicOrderDelivery(d *deliveries.Delivery) *PublicOrderDelivery {
	if d == nil {
		return nil
	}
	out := &PublicOrderDelivery{
		Status:           d.Status,
		DeliveryCity:     strings.TrimSpace(d.City),
		AssignedAt:       d.AssignedAt,
		PickedUpAt:       d.PickedUpAt,
		InTransitAt:      d.InTransitAt,
		DeliveredAt:      d.DeliveredAt,
		PickupProofURL:   strings.TrimSpace(d.PickupProofURL),
		DeliveryProofURL: strings.TrimSpace(d.DeliveryProofURL),
	}
	status := strings.ToLower(strings.TrimSpace(d.Status))
	// Exact location only while the parcel is travelling to the customer.
	// Assigned or picked up is not enough: the rider is still at the store,
	// and after delivery the place must disappear entirely.
	if status == deliveries.StatusInTransit || status == deliveries.StatusPickedUp {
		if d.CurrentLatitude != nil && d.CurrentLongitude != nil {
			out.Latitude = d.CurrentLatitude
			out.Longitude = d.CurrentLongitude
			out.LocationAt = d.LocationUpdatedAt
		}
	}
	// Rider contact only while the job is moving; hidden after delivery.
	switch status {
	case deliveries.StatusAssigned, deliveries.StatusAccepted, deliveries.StatusArrived,
		deliveries.StatusPickedUp, deliveries.StatusInTransit:
		out.RiderName = strings.TrimSpace(d.RiderName)
		out.RiderPhone = strings.TrimSpace(d.RiderPhone)
		vehicle := strings.TrimSpace(d.RiderVehicleType)
		if vehicle == "" {
			vehicle = strings.TrimSpace(d.RiderVehiclePlate)
		} else if plate := strings.TrimSpace(d.RiderVehiclePlate); plate != "" {
			vehicle += " - " + plate
		}
		out.Vehicle = vehicle
	}
	return out
}

var errOrderNotFound = errors.New("order not found")
