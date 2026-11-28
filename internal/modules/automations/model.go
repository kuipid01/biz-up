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

// ─── Payment Config ──────────────────────────────────────────────────────────

// PaymentConfig holds a business's chosen payment methods and PayConnect link.
type PaymentConfig struct {
	ID                  uuid.UUID    `gorm:"type:uuid;default:gen_random_uuid();primaryKey" json:"id"`
	BusinessID          uuid.UUID    `gorm:"type:uuid;not null;uniqueIndex"                 json:"business_id"`
	EnabledMethods      models.JSONB `gorm:"type:jsonb;default:'[]'"                        json:"enabled_methods"`
	BankDetails         models.JSONB `gorm:"type:jsonb;default:'{}'"                        json:"bank_details"`
	PayConnectAPIKey    string       `gorm:"type:text"                                      json:"-"`
	PayConnectKeyLast4  string       `gorm:"type:varchar(4)"                                json:"payconnect_key_last4,omitempty"`
	PayConnectBaseURL   string       `gorm:"type:varchar(255)"                              json:"payconnect_base_url,omitempty"`
	PayConnectConnected bool         `gorm:"not null;default:false"                         json:"payconnect_connected"`
	// PayConnectPreferredProvider is the processor Biztika asks PayConnect to route
	// through by default. It is written through to PayConnect's routing config.
	PayConnectPreferredProvider string       `gorm:"type:varchar(40);not null;default:''" json:"payconnect_preferred_provider,omitempty"`
	CODEnabled                  bool         `gorm:"not null;default:false"                         json:"cod_enabled"`
	CODRules                    models.JSONB `gorm:"type:jsonb;default:'{}'"                        json:"cod_rules"`
	CreatedAt                   time.Time    `gorm:"not null;default:now()"                         json:"created_at"`
	UpdatedAt                   time.Time    `gorm:"not null;default:now()"                         json:"updated_at"`
}

func (PaymentConfig) TableName() string { return "payment_configs" }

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
	ErrorMsg    string       `gorm:"type:text"                                      json:"error_message,omitempty"`
	CreatedAt   time.Time    `gorm:"not null;default:now()"                         json:"created_at"`
}

func (AutomationLog) TableName() string { return "automation_logs" }
