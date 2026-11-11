package orders

import (
	"context"
	"testing"

	"github.com/google/uuid"
)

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

