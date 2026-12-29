package conversations

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kuipid01/bizup/internal/database/models"
	"github.com/kuipid01/bizup/internal/modules/conversations/assistant"
	"github.com/kuipid01/bizup/internal/modules/deliveries"
	"github.com/kuipid01/bizup/internal/modules/deliveryhub"
	"github.com/kuipid01/bizup/internal/modules/orders"
)

type dispatchRepo struct {
	ConversationRepository
	conv *Conversation
}

func (r *dispatchRepo) FindConversationByActiveOrder(context.Context, uuid.UUID, uuid.UUID) (*Conversation, error) {
	return r.conv, nil
}
func (r *dispatchRepo) GetConversationByID(context.Context, uuid.UUID, uuid.UUID) (*Conversation, error) {
	return r.conv, nil
}
func (r *dispatchRepo) FindMessageByClientID(context.Context, uuid.UUID, string) (*ConversationMessage, error) {
	return nil, nil
}
func (r *dispatchRepo) CreateMessage(context.Context, *ConversationMessage) error { return nil }
func (r *dispatchRepo) UpdateMessage(context.Context, *ConversationMessage) error { return nil }
func (r *dispatchRepo) UpdateConversation(context.Context, *Conversation) error   { return nil }
func (r *dispatchRepo) CreateMessageWithAttachments(context.Context, *ConversationMessage, []uuid.UUID) error {
	return nil
}

type dispatchOrders struct {
	state string
	order *orders.Order
}

func (o *dispatchOrders) CreateOrder(context.Context, uuid.UUID, orders.CreateOrderDTO) (*orders.Order, error) {
	return nil, nil
}
func (o *dispatchOrders) GetOrder(context.Context, uuid.UUID, uuid.UUID) (*orders.Order, error) {
	return o.order, nil
}
func (o *dispatchOrders) UpdatePendingOrderItems(context.Context, uuid.UUID, uuid.UUID, []orders.CreateOrderItemDTO, int64, int64, int64, string) (*orders.Order, error) {
	return nil, nil
}
func (o *dispatchOrders) SetDeliveryState(_ context.Context, _, _ uuid.UUID, state string) error {
	o.state = state
	return nil
}
func (o *dispatchOrders) SyncDeliveryFee(_ context.Context, _, _ uuid.UUID, fee int64) (*orders.Order, error) {
	if o.order != nil {
		o.order.DeliveryFee = fee
	}
	return o.order, nil
}

type dispatchDeliveries struct {
	existing *deliveries.Delivery
	created  int
}

func (d *dispatchDeliveries) OrderDelivery(context.Context, uuid.UUID, uuid.UUID) (*deliveries.Delivery, error) {
	return d.existing, nil
}
func (d *dispatchDeliveries) Create(context.Context, uuid.UUID, *uuid.UUID, deliveries.CreateDeliveryInput) (*deliveries.Delivery, error) {
	d.created++
	return &deliveries.Delivery{}, nil
}

type dispatchHub struct {
	bookingErr error
	bookings   int
}

func (h *dispatchHub) CheckoutQuote(context.Context, uuid.UUID, deliveryhub.Point, int64) (*deliveryhub.CheckoutQuote, error) {
	return nil, nil
}
func (h *dispatchHub) OfferCheckoutQuote(context.Context, uuid.UUID, deliveryhub.Point, int64) (*deliveryhub.CheckoutQuote, error) {
	return nil, nil
}
func (h *dispatchHub) Options(context.Context, uuid.UUID) (*deliveryhub.CheckoutOptions, error) {
	return nil, nil
}
func (h *dispatchHub) AcceptCheckoutQuote(context.Context, uuid.UUID, uuid.UUID, *uuid.UUID, deliveryhub.Point, int64, string) (*deliveryhub.QuoteRecord, error) {
	return nil, nil
}
func (h *dispatchHub) SetOrderDeliveryState(context.Context, uuid.UUID, uuid.UUID, string) error {
	return nil
}
func (h *dispatchHub) BookProviderOrder(context.Context, uuid.UUID, uuid.UUID) (string, error) {
	h.bookings++
	if h.bookingErr != nil {
		return "", h.bookingErr
	}
	return "booking-1", nil
}

func paidDispatchSetup(t *testing.T) (*Service, *dispatchOrders, *dispatchDeliveries, uuid.UUID) {
	t.Helper()
	businessID, orderID, addressID := uuid.New(), uuid.New(), uuid.New()
	draft := assistant.DraftOrder{
		Currency: "NGN",
		Delivery: &assistant.DeliveryAddress{AddressID: addressID, Line1: "1 Test Road", Latitude: 6.6, Longitude: 3.4},
	}
	conv := &Conversation{
		ID: uuid.New(), BusinessID: businessID, Status: ConversationStatusAssistant,
		DraftOrder: models.JSONB(encodeDraftOrder(draft)),
	}
	order := &orders.Order{
		ID: orderID, BusinessID: businessID, Currency: "NGN",
		PaymentStatus: orders.PaymentStatusPaid, OrderStatus: orders.OrderStatusProcessing,
		DeliveryFee: 150000, Total: 650000,
	}
	gateway := &dispatchOrders{order: order}
	delivery := &dispatchDeliveries{}
	svc := &Service{
		repo:            &dispatchRepo{conv: conv},
		orderGateway:    gateway,
		deliveryGateway: delivery,
		now:             time.Now,
		hub:             NewHub(),
	}
	svc.deliveryHubQuote = &dispatchHub{bookingErr: errors.New("provider refused")}
	return svc, gateway, delivery, orderID
}

func TestBookingFailureSetsDispatchFailed(t *testing.T) {
	svc, gateway, delivery, orderID := paidDispatchSetup(t)
	if err := svc.ConfirmPaidOrder(context.Background(), svc.repo.(*dispatchRepo).conv.BusinessID, orderID); err != nil {
		t.Fatalf("confirm paid: %v", err)
	}
	if delivery.created != 1 {
		t.Fatalf("delivery jobs created = %d, want 1", delivery.created)
	}
	if gateway.state != "dispatch_failed" {
		t.Fatalf("order state = %q, want dispatch_failed", gateway.state)
	}
}

func TestBookingSuccessSetsDispatching(t *testing.T) {
	svc, gateway, _, orderID := paidDispatchSetup(t)
	svc.deliveryHubQuote.(*dispatchHub).bookingErr = nil
	if err := svc.ConfirmPaidOrder(context.Background(), svc.repo.(*dispatchRepo).conv.BusinessID, orderID); err != nil {
		t.Fatalf("confirm paid: %v", err)
	}
	if gateway.state != "dispatching" {
		t.Fatalf("order state = %q, want dispatching", gateway.state)
	}
}

func TestCODConfirmationCreatesDeliveryWhileUnpaid(t *testing.T) {
	businessID, orderID, addressID := uuid.New(), uuid.New(), uuid.New()
	draft := assistant.DraftOrder{
		Currency:        "NGN",
		FulfillmentMode: "delivery",
		Delivery:        &assistant.DeliveryAddress{AddressID: addressID, Line1: "1 Test Road"},
	}
	conv := &Conversation{
		ID: uuid.New(), BusinessID: businessID, Status: ConversationStatusAssistant,
		DraftOrder: models.JSONB(encodeDraftOrder(draft)),
	}
	order := &orders.Order{
		ID: orderID, BusinessID: businessID, Currency: "NGN",
		PaymentMethod: orders.PaymentMethodCOD,
		PaymentStatus: orders.PaymentStatusPending,
		OrderStatus:   orders.OrderStatusPending,
		DeliveryFee:   150000, Total: 650000,
	}
	gateway := &dispatchOrders{order: order}
	delivery := &dispatchDeliveries{}
	svc := &Service{
		repo:            &dispatchRepo{conv: conv},
		orderGateway:    gateway,
		deliveryGateway: delivery,
		now:             time.Now,
		hub:             NewHub(),
	}

	if err := svc.confirmCODFulfillmentAfterCheckout(context.Background(), conv, draft, order); err != nil {
		t.Fatalf("confirm COD fulfillment: %v", err)
	}
	if delivery.created != 1 {
		t.Fatalf("COD delivery jobs created = %d, want 1", delivery.created)
	}
	if order.PaymentStatus != orders.PaymentStatusPending {
		t.Fatalf("COD order payment status = %q, want pending", order.PaymentStatus)
	}
	if gateway.state != "dispatching" {
		t.Fatalf("COD order state = %q, want dispatching", gateway.state)
	}
}

func TestCODConfirmationDoesNotCreateDuplicateDelivery(t *testing.T) {
	businessID, orderID, addressID := uuid.New(), uuid.New(), uuid.New()
	draft := assistant.DraftOrder{
		Currency:        "NGN",
		FulfillmentMode: "delivery",
		Delivery:        &assistant.DeliveryAddress{AddressID: addressID, Line1: "1 Test Road"},
	}
	order := &orders.Order{
		ID: orderID, BusinessID: businessID, Currency: "NGN",
		PaymentMethod: orders.PaymentMethodCOD,
		PaymentStatus: orders.PaymentStatusPending,
		DeliveryFee:   150000, Total: 650000,
	}
	gateway := &dispatchOrders{order: order}
	delivery := &dispatchDeliveries{existing: &deliveries.Delivery{ID: uuid.New(), OrderID: orderID}}
	svc := &Service{
		orderGateway:    gateway,
		deliveryGateway: delivery,
		now:             time.Now,
		hub:             NewHub(),
	}
	conv := &Conversation{ID: uuid.New(), BusinessID: businessID}

	if err := svc.confirmCODFulfillmentAfterCheckout(context.Background(), conv, draft, order); err != nil {
		t.Fatalf("confirm duplicate COD fulfillment: %v", err)
	}
	if delivery.created != 0 {
		t.Fatalf("duplicate COD delivery jobs created = %d, want 0", delivery.created)
	}
}
