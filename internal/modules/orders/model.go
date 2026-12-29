package orders

import (
	"time"

	"github.com/google/uuid"

	"github.com/kuipid01/bizup/internal/modules/customers"
)

type OrderStatus string

const (
	OrderStatusPending    OrderStatus = "pending"
	OrderStatusProcessing OrderStatus = "processing"
	OrderStatusCompleted  OrderStatus = "completed"
	OrderStatusCancelled  OrderStatus = "cancelled"
)

type PaymentStatus string

const (
	PaymentStatusPending  PaymentStatus = "pending"
	PaymentStatusPaid     PaymentStatus = "paid"
	PaymentStatusFailed   PaymentStatus = "failed"
	PaymentStatusRefunded PaymentStatus = "refunded"
)

// Payment method constants. A cash-on-delivery order stays unpaid until the
// rider or the store records the cash.
const (
	PaymentMethodCOD          = "cod"
	PaymentMethodBankTransfer = "bank_transfer"
	PaymentMethodCard         = "card"
)

type FulfillmentStatus string

const (
	FulfillmentStatusUnfulfilled FulfillmentStatus = "unfulfilled"
	FulfillmentStatusPartial     FulfillmentStatus = "partial"
	FulfillmentStatusFulfilled   FulfillmentStatus = "fulfilled"
)

type Order struct {
	ID         uuid.UUID  `gorm:"type:uuid;default:gen_random_uuid();primaryKey" json:"id"`
	BusinessID uuid.UUID  `gorm:"type:uuid;not null;index" json:"business_id"`
	CustomerID *uuid.UUID `gorm:"type:uuid;index" json:"customer_id,omitempty"`

	OrderNumber string `gorm:"type:varchar(64);not null;index" json:"order_number"`
	Currency    string `gorm:"type:varchar(3);not null;default:'NGN'" json:"currency"`

	Subtotal    int64 `gorm:"not null;default:0" json:"subtotal"`
	Discount    int64 `gorm:"not null;default:0" json:"discount"`
	DeliveryFee int64 `gorm:"not null;default:0" json:"delivery_fee"`
	Tax         int64 `gorm:"not null;default:0" json:"tax"`
	Total       int64 `gorm:"not null;default:0" json:"total"`

	PaymentStatus     PaymentStatus     `gorm:"type:varchar(32);not null;default:'pending'" json:"payment_status"`
	PaymentMethod     string            `gorm:"type:varchar(32);not null;default:''" json:"payment_method"`
	FulfillmentStatus FulfillmentStatus `gorm:"type:varchar(32);not null;default:'unfulfilled'" json:"fulfillment_status"`
	OrderStatus       OrderStatus       `gorm:"type:varchar(32);not null;default:'pending'" json:"order_status"`
	DeliveryState     string            `gorm:"type:varchar(32);not null;default:''" json:"delivery_state"`
	DeliveryQuoteID   *uuid.UUID        `gorm:"type:uuid" json:"delivery_quote_id,omitempty"`

	Source string `gorm:"type:varchar(64);not null;default:'manual'" json:"source"`

	// StockDeducted records whether this order's tracked variant stock was
	// removed. Restoring on cancel or refund clears it so stock returns once.
	StockDeducted bool `gorm:"column:stock_deducted;not null;default:false" json:"-"`

	ConversationID *uuid.UUID `gorm:"type:uuid" json:"conversation_id,omitempty"`

	PaidAt              *time.Time `gorm:"type:timestamptz" json:"paid_at,omitempty"`
	CancelledAt         *time.Time `gorm:"type:timestamptz" json:"cancelled_at,omitempty"`
	RefundedAt          *time.Time `gorm:"type:timestamptz" json:"refunded_at,omitempty"`
	FulfilledAt         *time.Time `gorm:"type:timestamptz" json:"fulfilled_at,omitempty"`
	CompletedAt         *time.Time `gorm:"type:timestamptz" json:"completed_at,omitempty"`
	RefundedAmountMinor int64      `gorm:"column:refunded_amount_minor;not null;default:0" json:"refunded_amount_minor"`

	Items []OrderItem `gorm:"foreignKey:OrderID;constraint:OnUpdate:CASCADE,OnDelete:CASCADE;" json:"items,omitempty"`

	// Customer is the linked buyer record. It is loaded by repository read
	// paths so the order payloads carry the real name and phone, not only the
	// customer_id.
	Customer *customers.Customer `gorm:"foreignKey:CustomerID" json:"customer,omitempty"`

	CreatedAt time.Time `gorm:"not null;default:now()" json:"created_at"`
	UpdatedAt time.Time `gorm:"not null;default:now()" json:"updated_at"`
}

type OrderItem struct {
	ID        uuid.UUID  `gorm:"type:uuid;default:gen_random_uuid();primaryKey" json:"id"`
	OrderID   uuid.UUID  `gorm:"type:uuid;not null;index" json:"order_id"`
	ProductID *uuid.UUID `gorm:"type:uuid" json:"product_id,omitempty"`
	VariantID *uuid.UUID `gorm:"type:uuid" json:"variant_id,omitempty"`

	ProductName string  `gorm:"type:varchar(255);not null" json:"product_name"`
	SKU         *string `gorm:"type:varchar(100)" json:"sku,omitempty"`
	VariantName *string `gorm:"type:varchar(100)" json:"variant_name,omitempty"`

	Quantity  int   `gorm:"not null;default:1" json:"quantity"`
	UnitPrice int64 `gorm:"not null;default:0" json:"unit_price"`
	Total     int64 `gorm:"not null;default:0" json:"total"`

	CreatedAt time.Time `gorm:"not null;default:now()" json:"created_at"`
	UpdatedAt time.Time `gorm:"not null;default:now()" json:"updated_at"`
}
