package orders

import (
	"context"
	"testing"

	"github.com/google/uuid"

	catalogueservice "github.com/kuipid01/bizup/internal/modules/catalogue/service"
)

type recordingEventSink struct {
	events []string
}

type recordingStockDeductor struct {
	businessID uuid.UUID
	orderID    uuid.UUID
	lines      []catalogueservice.StockLine
}

func (d *recordingStockDeductor) DeductForOrder(_ context.Context, businessID, orderID uuid.UUID, lines []catalogueservice.StockLine) error {
	d.businessID, d.orderID, d.lines = businessID, orderID, lines
	return nil
}

type recordingDeliveryCanceller struct {
	businessID uuid.UUID
	orderID    uuid.UUID
}

func (c *recordingDeliveryCanceller) CancelForOrder(_ context.Context, businessID, orderID uuid.UUID) error {
	c.businessID, c.orderID = businessID, orderID
	return nil
}

func (s *recordingEventSink) EmitOrderEvent(_ context.Context, _ uuid.UUID, eventType string, _ map[string]any) {
	s.events = append(s.events, eventType)
}

func TestCancelDeliveryUsesTheDeliveriesHook(t *testing.T) {
	canceller := &recordingDeliveryCanceller{}
	svc := &Service{deliveryCanceller: canceller}
	businessID, orderID := uuid.New(), uuid.New()
	if err := svc.cancelDelivery(context.Background(), businessID, orderID); err != nil {
		t.Fatalf("cancel delivery: %v", err)
	}
	if canceller.businessID != businessID || canceller.orderID != orderID {
		t.Fatalf("canceller got business=%s order=%s", canceller.businessID, canceller.orderID)
	}
}

func TestPaidOrderEmitsOneAutomationEvent(t *testing.T) {
	sink := &recordingEventSink{}
	svc := &Service{sink: sink}
	svc.emitStatusEvents(context.Background(), uuid.New(), &Order{
		ID:            uuid.New(),
		PaymentStatus: PaymentStatusPaid,
		OrderStatus:   OrderStatusProcessing,
	})

	if len(sink.events) != 1 || sink.events[0] != "order.paid" {
		t.Fatalf("paid order emitted %v, want exactly [order.paid]", sink.events)
	}
}

func TestRefundedOrderEmitsRefundEvent(t *testing.T) {
	sink := &recordingEventSink{}
	svc := &Service{sink: sink}
	svc.emitStatusEvents(context.Background(), uuid.New(), &Order{
		ID:            uuid.New(),
		PaymentStatus: PaymentStatusRefunded,
		OrderStatus:   OrderStatusProcessing,
	})

	if len(sink.events) != 1 || sink.events[0] != "order.refunded" {
		t.Fatalf("refunded order emitted %v, want exactly [order.refunded]", sink.events)
	}
}

func TestDeductStockPassesVariantLines(t *testing.T) {
	deductor := &recordingStockDeductor{}
	svc := &Service{stock: deductor}
	businessID, orderID, variantID := uuid.New(), uuid.New(), uuid.New()
	otherVariant := uuid.New()
	svc.deductStock(context.Background(), businessID, &Order{
		ID: orderID,
		Items: []OrderItem{
			{VariantID: &variantID, Quantity: 2},
			{VariantID: &otherVariant, Quantity: 1},
			{VariantID: nil, Quantity: 5},
		},
	})

	if deductor.businessID != businessID || deductor.orderID != orderID {
		t.Fatalf("deductor got business=%s order=%s", deductor.businessID, deductor.orderID)
	}
	if len(deductor.lines) != 2 {
		t.Fatalf("deducted %d lines, want 2", len(deductor.lines))
	}
	if deductor.lines[0].VariantID != variantID || deductor.lines[0].Quantity != 2 {
		t.Fatalf("first stock line = %+v", deductor.lines[0])
	}
}

func TestCreateOrderValidation(t *testing.T) {
	svc := &Service{}
	ctx := context.Background()

	// Missing business ID
	_, err := svc.CreateOrder(ctx, uuid.Nil, CreateOrderDTO{
		Items: []CreateOrderItemDTO{{ProductName: "Test", Quantity: 1, UnitPrice: 1000}},
	})
	if err == nil {
		t.Fatal("expected error for nil businessID, got nil")
	}

	// Empty items
	_, err = svc.CreateOrder(ctx, uuid.New(), CreateOrderDTO{Items: nil})
	if err == nil {
		t.Fatal("expected error for empty items, got nil")
	}

	// Missing product name
	_, err = svc.CreateOrder(ctx, uuid.New(), CreateOrderDTO{
		Items: []CreateOrderItemDTO{{ProductName: "", Quantity: 1, UnitPrice: 1000}},
	})
	if err == nil {
		t.Fatal("expected error for empty product name, got nil")
	}
}
