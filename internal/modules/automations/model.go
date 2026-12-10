package automations

import (
	"time"

	"github.com/google/uuid"

	"github.com/kuipid01/bizup/internal/database/models"
)

// ─── Shipping ───────────────────────────────────────────────────────────────

// ShippingZone represents a named delivery region (e.g. "Lagos", "South-West").
type ShippingZone struct {
	ID         uuid.UUID    `gorm:"type:uuid;default:gen_random_uuid();primaryKey" json:"id"`
	BusinessID uuid.UUID    `gorm:"type:uuid;not null;index"                       json:"business_id"`
	Name       string       `gorm:"type:varchar(120);not null"                     json:"name"`
	Countries  models.JSONB `gorm:"type:jsonb;default:'[]'"                        json:"countries"`
	Regions    models.JSONB `gorm:"type:jsonb;default:'[]'"                        json:"regions"`
	IsDefault  bool         `gorm:"not null;default:false"                         json:"is_default"`
	CreatedAt  time.Time    `gorm:"not null;default:now()"                         json:"created_at"`
	UpdatedAt  time.Time    `gorm:"not null;default:now()"                         json:"updated_at"`

	Rates []ShippingRate `gorm:"foreignKey:ZoneID" json:"rates,omitempty"`
}

func (ShippingZone) TableName() string { return "shipping_zones" }

// ShippingRate is a delivery price band inside a zone.
type ShippingRate struct {
	ID             uuid.UUID `gorm:"type:uuid;default:gen_random_uuid();primaryKey" json:"id"`
	ZoneID         uuid.UUID `gorm:"type:uuid;not null;index"                       json:"zone_id"`
	BusinessID     uuid.UUID `gorm:"type:uuid;not null;index"                       json:"business_id"`
	Name           string    `gorm:"type:varchar(120);not null"                     json:"name"`
	MinWeightGrams int64     `gorm:"not null;default:0"                             json:"min_weight_grams"`
	MaxWeightGrams int64     `gorm:"not null;default:0"                             json:"max_weight_grams"`
	MinOrderMinor  int64     `gorm:"not null;default:0"                             json:"min_order_minor"`
	FreeAboveMinor int64     `gorm:"not null;default:0"                             json:"free_above_minor"`
	RateMinor      int64     `gorm:"not null;default:0"                             json:"rate_minor"`
	IsActive       bool      `gorm:"not null;default:true"                          json:"is_active"`
	EstimatedDays  string    `gorm:"type:varchar(40)"                               json:"estimated_days"`
	CreatedAt      time.Time `gorm:"not null;default:now()"                         json:"created_at"`
	UpdatedAt      time.Time `gorm:"not null;default:now()"                         json:"updated_at"`
}

func (ShippingRate) TableName() string { return "shipping_rates" }

// ─── Payment Settings ────────────────────────────────────────────────────────

// PaymentSettings stores store-facing payment choices independently from
// payment-provider credentials.
type PaymentSettings struct {
	ID             uuid.UUID    `gorm:"type:uuid;default:gen_random_uuid();primaryKey" json:"id"`
	BusinessID     uuid.UUID    `gorm:"type:uuid;not null;uniqueIndex"                 json:"business_id"`
	EnabledMethods models.JSONB `gorm:"type:jsonb;not null;default:'[]'"               json:"enabled_methods"`
	CODEnabled     bool         `gorm:"not null;default:false"                         json:"cod_enabled"`
	CODRules       models.JSONB `gorm:"type:jsonb;not null;default:'{}'"               json:"cod_rules"`
	CreatedAt      time.Time    `gorm:"not null;default:now()"                        json:"created_at"`
	UpdatedAt      time.Time    `gorm:"not null;default:now()"                        json:"updated_at"`

	BankAccounts []BankAccount `gorm:"foreignKey:PaymentSettingsID" json:"bank_accounts,omitempty"`
}

func (PaymentSettings) TableName() string { return "payment_settings" }

// BankAccount is a transfer destination owned by one business's payment
// settings. The service enforces a maximum of three accounts per settings row.
type BankAccount struct {
	ID                uuid.UUID `gorm:"type:uuid;default:gen_random_uuid();primaryKey" json:"id"`
	PaymentSettingsID uuid.UUID `gorm:"type:uuid;not null;index"                       json:"payment_settings_id"`
	BusinessID        uuid.UUID `gorm:"type:uuid;not null;index"                       json:"business_id"`
	BankName          string    `gorm:"type:varchar(120);not null"                     json:"bank_name"`
	BankCode          string    `gorm:"type:varchar(40);not null;default:''"            json:"bank_code"`
	AccountNumber     string    `gorm:"type:varchar(20);not null"                      json:"account_number"`
	AccountName       string    `gorm:"type:varchar(180);not null"                     json:"account_name"`
	IsDefault         bool      `gorm:"not null;default:false"                         json:"is_default"`
	CreatedAt         time.Time `gorm:"not null;default:now()"                         json:"created_at"`
	UpdatedAt         time.Time `gorm:"not null;default:now()"                         json:"updated_at"`
}

func (BankAccount) TableName() string { return "bank_accounts" }

// PayConnectConnection stores provider credentials separately from the
// business's manual payment methods and COD policy.
type PayConnectConnection struct {
	ID                uuid.UUID `gorm:"type:uuid;default:gen_random_uuid();primaryKey" json:"id"`
	BusinessID        uuid.UUID `gorm:"type:uuid;not null;uniqueIndex"                 json:"business_id"`
	APIKey            string    `gorm:"type:text;not null;default:''"                  json:"-"`
	KeyLast4          string    `gorm:"type:varchar(4);not null;default:''"            json:"payconnect_key_last4,omitempty"`
	BaseURL           string    `gorm:"type:varchar(255);not null;default:''"          json:"payconnect_base_url,omitempty"`
	Connected         bool      `gorm:"not null;default:false"                         json:"payconnect_connected"`
	PreferredProvider string    `gorm:"type:varchar(40);not null;default:''"           json:"payconnect_preferred_provider,omitempty"`
	CreatedAt         time.Time `gorm:"not null;default:now()"                         json:"created_at"`
	UpdatedAt         time.Time `gorm:"not null;default:now()"                         json:"updated_at"`
}

func (PayConnectConnection) TableName() string { return "payconnect_connections" }

// PaystackConnection is one merchant's own Paystack account. Store payments
// settle there, so the secret key never belongs to the platform.
type PaystackConnection struct {
	ID         uuid.UUID `gorm:"type:uuid;default:gen_random_uuid();primaryKey" json:"id"`
	BusinessID uuid.UUID `gorm:"type:uuid;not null;uniqueIndex"                 json:"business_id"`
	SecretKey  string    `gorm:"type:text;not null;default:''"                  json:"-"`
	PublicKey  string    `gorm:"type:varchar(255);not null;default:''"          json:"paystack_public_key,omitempty"`
	KeyLast4   string    `gorm:"type:varchar(4);not null;default:''"            json:"paystack_key_last4,omitempty"`
	Currency   string    `gorm:"type:varchar(3);not null;default:''"            json:"paystack_currency,omitempty"`
	Connected  bool      `gorm:"not null;default:false"                         json:"paystack_connected"`
	CreatedAt  time.Time `gorm:"not null;default:now()"                         json:"created_at"`
	UpdatedAt  time.Time `gorm:"not null;default:now()"                         json:"updated_at"`
}

func (PaystackConnection) TableName() string { return "paystack_connections" }

// ─── Automation Rules ────────────────────────────────────────────────────────

// TriggerType is the event that starts an automation.
type TriggerType string

const (
	TriggerOrderPlaced     TriggerType = "order_placed"
	TriggerOrderPaid       TriggerType = "order_paid"
	TriggerOrderShipped    TriggerType = "order_shipped"
	TriggerOrderDelivered  TriggerType = "order_delivered"
	TriggerOrderCancelled  TriggerType = "order_cancelled"
	TriggerMessageReceived TriggerType = "message_received"
	TriggerCustomerCreated TriggerType = "customer_created"
	TriggerCartAbandoned   TriggerType = "cart_abandoned"
	TriggerPaymentFailed   TriggerType = "payment_failed"
	TriggerLowStock        TriggerType = "low_stock"
)

// ActionType is what the automation does when triggered.
type ActionType string

const (
	ActionSendWhatsApp   ActionType = "send_whatsapp"
	ActionUpdateOrder    ActionType = "update_order"
	ActionApplyDiscount  ActionType = "apply_discount"
	ActionNotifyMerchant ActionType = "notify_merchant"
	ActionWebhook        ActionType = "webhook"
	ActionAddTag         ActionType = "add_tag"
)

// AutomationRule is a trigger → condition → action pipeline.
type AutomationRule struct {
	ID              uuid.UUID    `gorm:"type:uuid;default:gen_random_uuid();primaryKey" json:"id"`
	BusinessID      uuid.UUID    `gorm:"type:uuid;not null;index"                       json:"business_id"`
	Name            string       `gorm:"type:varchar(180);not null"                     json:"name"`
	Description     string       `gorm:"type:text"                                      json:"description"`
	TriggerType     TriggerType  `gorm:"type:varchar(60);not null"                      json:"trigger_type"`
	TriggerConfig   models.JSONB `gorm:"type:jsonb;default:'{}'"                        json:"trigger_config"`
	ConditionConfig models.JSONB `gorm:"type:jsonb;default:'{}'"                        json:"condition_config"`
	Actions         models.JSONB `gorm:"type:jsonb;default:'[]'"                        json:"actions"`
	IsActive        bool         `gorm:"not null;default:true"                          json:"is_active"`
	RunCount        int64        `gorm:"not null;default:0"                             json:"run_count"`
	CreatedAt       time.Time    `gorm:"not null;default:now()"                         json:"created_at"`
	UpdatedAt       time.Time    `gorm:"not null;default:now()"                         json:"updated_at"`

	Logs []AutomationLog `gorm:"foreignKey:RuleID" json:"logs,omitempty"`
}

func (AutomationRule) TableName() string { return "automation_rules" }

// AutomationLog records each execution of a rule.
type AutomationLog struct {
	ID          uuid.UUID    `gorm:"type:uuid;default:gen_random_uuid();primaryKey" json:"id"`
	RuleID      uuid.UUID    `gorm:"type:uuid;index"                                json:"rule_id"`
	BusinessID  uuid.UUID    `gorm:"type:uuid;not null;index"                       json:"business_id"`
	TriggerData models.JSONB `gorm:"type:jsonb;default:'{}'"                        json:"trigger_data"`
	Result      models.JSONB `gorm:"type:jsonb;default:'{}'"                        json:"result"`
	Status      string       `gorm:"type:varchar(20);not null;default:'success'"    json:"status"`
	ErrorMsg    string       `gorm:"column:error_message;type:text;not null;default:''" json:"error_message,omitempty"`
	CreatedAt   time.Time    `gorm:"not null;default:now()"                         json:"created_at"`
}

func (AutomationLog) TableName() string { return "automation_logs" }
