package orders

import "github.com/google/uuid"

type CreateOrderItemDTO struct {
	ProductID   *uuid.UUID `json:"product_id,omitempty"`
	VariantID   *uuid.UUID `json:"variant_id,omitempty"`
	ProductName string     `json:"product_name"`
	SKU         *string    `json:"sku,omitempty"`
	VariantName *string    `json:"variant_name,omitempty"`
	Quantity    int        `json:"quantity"`
	UnitPrice   int64      `json:"unit_price"`
}

type CreateOrderDTO struct {
	CustomerID     *uuid.UUID           `json:"customer_id,omitempty"`
	OrderNumber    string               `json:"order_number,omitempty"`
	Currency       string               `json:"currency,omitempty"`
	Discount       int64                `json:"discount,omitempty"`
	DeliveryFee    int64                `json:"delivery_fee,omitempty"`
	Tax            int64                `json:"tax,omitempty"`
	Source         string               `json:"source,omitempty"`
	PaymentMethod  string               `json:"payment_method,omitempty"`
	ConversationID *uuid.UUID           `json:"conversation_id,omitempty"`
	Items          []CreateOrderItemDTO `json:"items"`
}

type UpdateOrderDTO struct {
	CustomerID        *uuid.UUID         `json:"customer_id,omitempty"`
	OrderStatus       *OrderStatus       `json:"order_status,omitempty"`
	PaymentStatus     *PaymentStatus     `json:"payment_status,omitempty"`
	FulfillmentStatus *FulfillmentStatus `json:"fulfillment_status,omitempty"`
	DeliveryFee       *int64             `json:"delivery_fee,omitempty"`
	Discount          *int64             `json:"discount,omitempty"`
	Tax               *int64             `json:"tax,omitempty"`
}

type OrderListFilter struct {
	Limit         int
	Offset        int
	Search        string
	OrderStatus   string
	PaymentStatus string
	CustomerID    *uuid.UUID
}

type OrderListStats struct {
	Total          int64 `json:"total"`
	PendingPayment int64 `json:"pending_payment"`
	Paid           int64 `json:"paid"`
	TotalValue     int64 `json:"total_value"`
}
