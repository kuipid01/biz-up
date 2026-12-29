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
	businessID    uuid.UUID
	orderID       uuid.UUID
	lines         []catalogueservice.StockLine
	restored      []catalogueservice.StockLine
	previous      []catalogueservice.StockLine
	next          []catalogueservice.StockLine
	replaceCalled bool
}

func (d *recordingStockDeductor) ValidateOrderStock(_ context.Context, _ uuid.UUID, _ []catalogueservice.StockLine) error {
	return nil
}

func (d *recordingStockDeductor) ValidateReplaceOrderStock(_ context.Context, _ uuid.UUID, _, _ []catalogueservice.StockLine) error {
	return nil
}

func (d *recordingStockDeductor) DeductForOrder(_ context.Context, businessID, orderID uuid.UUID, lines []catalogueservice.StockLine) error {
	d.businessID, d.orderID, d.lines = businessID, orderID, lines
	return nil
}

func (d *recordingStockDeductor) RestoreForOrder(_ context.Context, businessID, orderID uuid.UUID, lines []catalogueservice.StockLine, _ string) error {
	d.businessID, d.orderID, d.restored = businessID, orderID, lines
	return nil
}

func (d *recordingStockDeductor) ReplaceOrderStock(_ context.Context, businessID, orderID uuid.UUID, previous, next []catalogueservice.StockLine) error {
	d.businessID, d.orderID, d.previous, d.next = businessID, orderID, previous, next
	d.replaceCalled = true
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

func (s *recordingEventSink) EmitOrderEvent(_ context.Context, _ uuid.UUID, eventType string, _ map[string]any) error {
	s.events = append(s.events, eventType)
	return nil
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

func TestCancelledOrderRestoresStockOnce(t *testing.T) {
	deductor := &recordingStockDeductor{}
	svc := &Service{stock: deductor}
	businessID, orderID, variantID := uuid.New(), uuid.New(), uuid.New()
	order := &Order{
		ID: orderID, OrderStatus: OrderStatusCancelled, StockDeducted: true,
		Items: []OrderItem{{VariantID: &variantID, Quantity: 3}},
	}
	svc.emitStatusEvents(context.Background(), businessID, order)

	if len(deductor.restored) != 1 || deductor.restored[0].VariantID != variantID || deductor.restored[0].Quantity != 3 {
		t.Fatalf("restored stock lines = %+v", deductor.restored)
	}
	if order.StockDeducted {
		t.Fatal("cancelled order should clear the stock flag")
	}
	svc.emitStatusEvents(context.Background(), businessID, order)
	if len(deductor.restored) != 1 {
		t.Fatal("a second status update must not restore stock again")
	}
}

func TestRefundedOrderRestoresStock(t *testing.T) {
	deductor := &recordingStockDeductor{}
	svc := &Service{stock: deductor}
	businessID, orderID, variantID := uuid.New(), uuid.New(), uuid.New()
	svc.emitStatusEvents(context.Background(), businessID, &Order{
		ID: orderID, PaymentStatus: PaymentStatusRefunded, StockDeducted: true,
		Items: []OrderItem{{VariantID: &variantID, Quantity: 2}},
	})

	if len(deductor.restored) != 1 || deductor.restored[0].Quantity != 2 {
		t.Fatalf("refunded order restored stock lines = %+v", deductor.restored)
	}
}

func TestPendingOrderItemChangeReplacesStock(t *testing.T) {
	deductor := &recordingStockDeductor{}
	svc := &Service{stock: deductor}
	businessID, orderID, variantID := uuid.New(), uuid.New(), uuid.New()
	order := &Order{
		ID: orderID, StockDeducted: true,
		Items: []OrderItem{{VariantID: &variantID, Quantity: 4}},
	}
	previous := []OrderItem{{VariantID: &variantID, Quantity: 2}}
	svc.syncPendingOrderStock(context.Background(), businessID, order, previous)

	if !deductor.replaceCalled {
		t.Fatal("replace stock was not called")
	}
	if len(deductor.previous) != 1 || deductor.previous[0].Quantity != 2 {
		t.Fatalf("previous stock lines = %+v", deductor.previous)
	}
	if len(deductor.next) != 1 || deductor.next[0].Quantity != 4 {
		t.Fatalf("next stock lines = %+v", deductor.next)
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
