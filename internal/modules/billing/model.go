package billing

import (
	"time"

	"github.com/google/uuid"

	"github.com/kuipid01/bizup/internal/database/models"
)

// Subscription statuses. A business may only have one live subscription.
const (
	SubscriptionTrialing  = "trialing"
	SubscriptionActive    = "active"
	SubscriptionPastDue   = "past_due"
	SubscriptionSuspended = "suspended"
	SubscriptionCancelled = "cancelled"
	SubscriptionExpired   = "expired"
)

// Usage statuses and settlement methods.
const (
	UsagePending  = "pending"
	UsageSettled  = "settled"
	UsageFailed   = "failed"
	UsageReversed = "reversed"

	SettlementWallet   = "wallet"
	SettlementPostpaid = "postpaid"
	SettlementNone     = "none"
)

const (
	ReservationReserved         = "reserved"
	ReservationPartiallySettled = "partially_settled"
	ReservationSettled          = "settled"
	ReservationReleased         = "released"
	ReservationExpired          = "expired"
)

const (
	InvoiceDraft         = "draft"
	InvoiceIssued        = "issued"
	InvoicePartiallyPaid = "partially_paid"
	InvoicePaid          = "paid"
	InvoiceOverdue       = "overdue"
	InvoiceVoid          = "void"
)

const (
	CreditPending   = "pending"
	CreditActive    = "active"
	CreditSuspended = "suspended"
	CreditRejected  = "rejected"
	CreditClosed    = "closed"
)

type SubscriptionPlan struct {
	ID              uuid.UUID         `gorm:"type:uuid;default:gen_random_uuid();primaryKey" json:"id"`
	Name            string            `gorm:"type:varchar(80);not null" json:"name"`
	Slug            string            `gorm:"type:varchar(80);not null;uniqueIndex" json:"slug"`
	Description     string            `gorm:"type:text;not null;default:''" json:"description"`
	PriceMinor      int64             `gorm:"not null;default:0" json:"price_minor"`
	Currency        string            `gorm:"type:varchar(3);not null;default:'NGN'" json:"currency"`
	BillingInterval string            `gorm:"type:varchar(16);not null;default:'month'" json:"billing_interval"`
	Active          bool              `gorm:"not null;default:true" json:"active"`
	CreatedAt       time.Time         `json:"created_at"`
	UpdatedAt       time.Time         `json:"updated_at"`
	Entitlements    []PlanEntitlement `gorm:"foreignKey:PlanID" json:"entitlements,omitempty"`
}

func (SubscriptionPlan) TableName() string { return "subscription_plans" }

type PlanEntitlement struct {
	ID               uuid.UUID    `gorm:"type:uuid;default:gen_random_uuid();primaryKey" json:"id"`
	PlanID           uuid.UUID    `gorm:"type:uuid;not null" json:"plan_id"`
	EntitlementKey   string       `gorm:"type:varchar(80);not null" json:"entitlement_key"`
	EntitlementValue models.JSONB `gorm:"type:jsonb;not null;default:'{}'" json:"entitlement_value"`
	CreatedAt        time.Time    `json:"created_at"`
	UpdatedAt        time.Time    `json:"updated_at"`
}

func (PlanEntitlement) TableName() string { return "plan_entitlements" }

type BusinessSubscription struct {
	ID                 uuid.UUID         `gorm:"type:uuid;default:gen_random_uuid();primaryKey" json:"id"`
	UserID             *uuid.UUID        `gorm:"type:uuid;index" json:"user_id,omitempty"`
	BusinessID         uuid.UUID         `gorm:"type:uuid;not null" json:"business_id"`
	PlanID             uuid.UUID         `gorm:"type:uuid;not null" json:"plan_id"`
	Status             string            `gorm:"type:varchar(20);not null;default:'active'" json:"status"`
	BillingInterval    string            `gorm:"type:varchar(16);not null;default:'month'" json:"billing_interval"`
	PriceMinor         int64             `gorm:"not null;default:0" json:"price_minor"`
	Currency           string            `gorm:"type:varchar(3);not null;default:'NGN'" json:"currency"`
	CountryCode        string            `gorm:"type:varchar(2);not null;default:''" json:"country_code"`
	BasePriceMinor     int64             `gorm:"not null;default:0" json:"base_price_minor"`
	CurrentPeriodStart time.Time         `json:"current_period_start"`
	CurrentPeriodEnd   time.Time         `json:"current_period_end"`
	NextBillingDate    *time.Time        `json:"next_billing_date,omitempty"`
	TrialEndsAt        *time.Time        `json:"trial_ends_at,omitempty"`
	CancelledAt        *time.Time        `json:"cancelled_at,omitempty"`
	CreatedAt          time.Time         `json:"created_at"`
	UpdatedAt          time.Time         `json:"updated_at"`
	Plan               *SubscriptionPlan `gorm:"foreignKey:PlanID" json:"plan,omitempty"`
}

func (BusinessSubscription) TableName() string { return "business_subscriptions" }

type InvoiceTotals struct {
	InvoicedMinor    int64 `json:"invoiced_minor"`
	OutstandingMinor int64 `json:"outstanding_minor"`
	PaidMinor        int64 `json:"paid_minor"`
}

const (
	CheckoutPending = "pending"
	CheckoutPaid    = "paid"
	CheckoutFailed  = "failed"
)

// SubscriptionCheckout records a provider-hosted payment for a plan. It is
// separate from wallet funding so a card payment can activate a subscription
// without crediting and then debiting the wallet.
type SubscriptionCheckout struct {
	ID               uuid.UUID         `gorm:"type:uuid;default:gen_random_uuid();primaryKey" json:"id"`
	BusinessID       uuid.UUID         `gorm:"type:uuid;not null" json:"business_id"`
	PlanID           uuid.UUID         `gorm:"type:uuid;not null" json:"plan_id"`
	Reference        string            `gorm:"type:varchar(100);not null;uniqueIndex" json:"reference"`
	Provider         string            `gorm:"type:varchar(20);not null" json:"provider"`
	AmountMinor      int64             `gorm:"not null" json:"amount_minor"`
	Currency         string            `gorm:"type:varchar(3);not null" json:"currency"`
	CountryCode      string            `gorm:"type:varchar(2);not null;default:''" json:"country_code"`
	BasePriceMinor   int64             `gorm:"not null;default:0" json:"base_price_minor"`
	Status           string            `gorm:"type:varchar(20);not null;default:'pending'" json:"status"`
	AuthorizationURL string            `gorm:"type:text;not null;default:''" json:"authorization_url"`
	SubscriptionID   *uuid.UUID        `gorm:"type:uuid" json:"subscription_id,omitempty"`
	PaidAt           *time.Time        `json:"paid_at,omitempty"`
	CreatedAt        time.Time         `json:"created_at"`
	UpdatedAt        time.Time         `json:"updated_at"`
	Plan             *SubscriptionPlan `gorm:"foreignKey:PlanID" json:"plan,omitempty"`
}

func (SubscriptionCheckout) TableName() string { return "subscription_checkouts" }

type CatalogService struct {
	ID          uuid.UUID `gorm:"type:uuid;default:gen_random_uuid();primaryKey" json:"id"`
	ServiceKey  string    `gorm:"type:varchar(64);not null;uniqueIndex" json:"service_key"`
	ServiceName string    `gorm:"type:varchar(120);not null" json:"service_name"`
	Category    string    `gorm:"type:varchar(40);not null;default:'other'" json:"category"`
	BillingUnit string    `gorm:"type:varchar(32);not null;default:'unit'" json:"billing_unit"`
	Description string    `gorm:"type:text;not null;default:''" json:"description"`
	Active      bool      `gorm:"not null;default:true" json:"active"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

func (CatalogService) TableName() string { return "service_catalog" }

type FXRate struct {
	ID             uuid.UUID  `gorm:"type:uuid;default:gen_random_uuid();primaryKey" json:"id"`
	BaseCurrency   string     `gorm:"type:varchar(3);not null" json:"base_currency"`
	QuoteCurrency  string     `gorm:"type:varchar(3);not null;default:'NGN'" json:"quote_currency"`
	RateNanos      int64      `gorm:"not null" json:"rate_nanos"`
	EffectiveFrom  time.Time  `json:"effective_from"`
	EffectiveUntil *time.Time `json:"effective_until,omitempty"`
	Source         string     `gorm:"type:varchar(120);not null;default:''" json:"source"`
	CreatedAt      time.Time  `json:"created_at"`
}

func (FXRate) TableName() string { return "fx_rates" }

// CountryPricingProfile controls the local currency and GDP-based price
// adjustment used when plans are shown in a country.
type CountryPricingProfile struct {
	CountryCode     string    `gorm:"type:varchar(2);primaryKey" json:"country_code"`
	CountryName     string    `gorm:"type:varchar(80);not null" json:"country_name"`
	Currency        string    `gorm:"type:varchar(3);not null" json:"currency"`
	GDPPerCapitaUSD float64   `gorm:"type:numeric(12,2);not null;default:0" json:"gdp_per_capita_usd"`
	Active          bool      `gorm:"not null;default:true" json:"active"`
	CreatedAt       time.Time `json:"created_at"`
	UpdatedAt       time.Time `json:"updated_at"`
}

func (CountryPricingProfile) TableName() string { return "country_pricing_profiles" }

type ProviderRateCard struct {
	ID                   uuid.UUID  `gorm:"type:uuid;default:gen_random_uuid();primaryKey" json:"id"`
	Provider             string     `gorm:"type:varchar(64);not null" json:"provider"`
	ServiceKey           string     `gorm:"type:varchar(64);not null" json:"service_key"`
	ModelOrCategory      string     `gorm:"type:varchar(120);not null;default:''" json:"model_or_category"`
	CountryCode          string     `gorm:"type:varchar(2);not null;default:''" json:"country_code"`
	Unit                 string     `gorm:"type:varchar(32);not null;default:'unit'" json:"unit"`
	Currency             string     `gorm:"type:varchar(3);not null;default:'NGN'" json:"currency"`
	InputRateNanos       int64      `gorm:"not null;default:0" json:"input_rate_nanos"`
	CachedInputRateNanos int64      `gorm:"not null;default:0" json:"cached_input_rate_nanos"`
	OutputRateNanos      int64      `gorm:"not null;default:0" json:"output_rate_nanos"`
	UnitRateNanos        int64      `gorm:"not null;default:0" json:"unit_rate_nanos"`
	EffectiveFrom        time.Time  `json:"effective_from"`
	EffectiveUntil       *time.Time `json:"effective_until,omitempty"`
	SourceReference      string     `gorm:"type:varchar(200);not null;default:''" json:"source_reference"`
	Active               bool       `gorm:"not null;default:true" json:"active"`
	CreatedAt            time.Time  `json:"created_at"`
	UpdatedAt            time.Time  `json:"updated_at"`
}

func (ProviderRateCard) TableName() string { return "provider_rate_cards" }

type PricingRule struct {
	ID                 uuid.UUID  `gorm:"type:uuid;default:gen_random_uuid();primaryKey" json:"id"`
	ServiceKey         string     `gorm:"type:varchar(64);not null" json:"service_key"`
	Provider           string     `gorm:"type:varchar(64);not null;default:''" json:"provider"`
	MarkupType         string     `gorm:"type:varchar(16);not null;default:'percentage'" json:"markup_type"`
	MarkupBPS          int        `gorm:"not null;default:0" json:"markup_bps"`
	FixedFeeMinor      int64      `gorm:"not null;default:0" json:"fixed_fee_minor"`
	MinimumChargeMinor int64      `gorm:"not null;default:0" json:"minimum_charge_minor"`
	Currency           string     `gorm:"type:varchar(3);not null;default:'NGN'" json:"currency"`
	EffectiveFrom      time.Time  `json:"effective_from"`
	EffectiveUntil     *time.Time `json:"effective_until,omitempty"`
	Active             bool       `gorm:"not null;default:true" json:"active"`
	CreatedAt          time.Time  `json:"created_at"`
	UpdatedAt          time.Time  `json:"updated_at"`
}

func (PricingRule) TableName() string { return "pricing_rules" }

type CreditAccount struct {
	ID                   uuid.UUID  `gorm:"type:uuid;default:gen_random_uuid();primaryKey" json:"id"`
	BusinessID           uuid.UUID  `gorm:"type:uuid;not null;uniqueIndex" json:"business_id"`
	CreditLimitMinor     int64      `gorm:"not null;default:0" json:"credit_limit_minor"`
	OutstandingMinor     int64      `gorm:"not null;default:0" json:"outstanding_minor"`
	AvailableCreditMinor int64      `gorm:"not null;default:0" json:"available_credit_minor"`
	Status               string     `gorm:"type:varchar(20);not null;default:'pending'" json:"status"`
	BillingCycle         string     `gorm:"type:varchar(16);not null;default:'monthly'" json:"billing_cycle"`
	PaymentTermsDays     int        `gorm:"not null;default:14" json:"payment_terms_days"`
	ApprovedBy           *uuid.UUID `gorm:"type:uuid" json:"approved_by,omitempty"`
	ApprovedAt           *time.Time `json:"approved_at,omitempty"`
	SuspendedAt          *time.Time `json:"suspended_at,omitempty"`
	CreatedAt            time.Time  `json:"created_at"`
	UpdatedAt            time.Time  `json:"updated_at"`
}

func (CreditAccount) TableName() string { return "credit_accounts" }

type CreditTransaction struct {
	ID          uuid.UUID  `gorm:"type:uuid;default:gen_random_uuid();primaryKey" json:"id"`
	AccountID   uuid.UUID  `gorm:"type:uuid;not null" json:"account_id"`
	BusinessID  uuid.UUID  `gorm:"type:uuid;not null" json:"business_id"`
	Kind        string     `gorm:"type:varchar(24);not null" json:"kind"`
	AmountMinor int64      `gorm:"not null" json:"amount_minor"`
	Reference   string     `gorm:"type:varchar(160);not null;uniqueIndex" json:"reference"`
	Description string     `gorm:"type:text;not null;default:''" json:"description"`
	InvoiceID   *uuid.UUID `gorm:"type:uuid" json:"invoice_id,omitempty"`
	CreatedAt   time.Time  `json:"created_at"`
}

// WhatsAppBillingSetting controls whether Meta charges are merchant-direct or
// managed by Biztika for one connected phone number.
type WhatsAppBillingSetting struct {
	ID               uuid.UUID `gorm:"type:uuid;default:gen_random_uuid();primaryKey" json:"id"`
	BusinessID       uuid.UUID `gorm:"type:uuid;not null;index" json:"business_id"`
	ConnectionID     uuid.UUID `gorm:"type:uuid;not null;uniqueIndex" json:"connection_id"`
	BillingMode      string    `gorm:"type:varchar(24);not null;default:'merchant_direct'" json:"billing_mode"`
	ServiceAllowance int64     `gorm:"not null;default:1000" json:"service_allowance"`
	CountryCode      string    `gorm:"type:varchar(2);not null;default:'NG'" json:"country_code"`
	CreatedAt        time.Time `json:"created_at"`
	UpdatedAt        time.Time `json:"updated_at"`
}

func (WhatsAppBillingSetting) TableName() string { return "whatsapp_billing_settings" }

func (CreditTransaction) TableName() string { return "credit_transactions" }

type WalletReservation struct {
	ID                  uuid.UUID `gorm:"type:uuid;default:gen_random_uuid();primaryKey" json:"id"`
	BusinessID          uuid.UUID `gorm:"type:uuid;not null" json:"business_id"`
	UsageReference      string    `gorm:"type:varchar(160);not null" json:"usage_reference"`
	ReservedAmountMinor int64     `gorm:"not null" json:"reserved_amount_minor"`
	SettledAmountMinor  int64     `gorm:"not null;default:0" json:"settled_amount_minor"`
	ReleasedAmountMinor int64     `gorm:"not null;default:0" json:"released_amount_minor"`
	Status              string    `gorm:"type:varchar(24);not null;default:'reserved'" json:"status"`
	ExpiresAt           time.Time `json:"expires_at"`
	CreatedAt           time.Time `json:"created_at"`
	UpdatedAt           time.Time `json:"updated_at"`
}

func (WalletReservation) TableName() string { return "wallet_reservations" }

type UsageEvent struct {
	ID                          uuid.UUID    `gorm:"type:uuid;default:gen_random_uuid();primaryKey" json:"id"`
	BusinessID                  uuid.UUID    `gorm:"type:uuid;not null" json:"business_id"`
	ServiceKey                  string       `gorm:"type:varchar(64);not null" json:"service_key"`
	Provider                    string       `gorm:"type:varchar(64);not null;default:''" json:"provider"`
	ProviderReference           string       `gorm:"type:varchar(160);not null;default:''" json:"provider_reference"`
	Model                       string       `gorm:"type:varchar(120);not null;default:''" json:"model"`
	Quantity                    int64        `gorm:"not null;default:1" json:"quantity"`
	Unit                        string       `gorm:"type:varchar(32);not null;default:'unit'" json:"unit"`
	InputTokens                 int64        `gorm:"not null;default:0" json:"input_tokens"`
	OutputTokens                int64        `gorm:"not null;default:0" json:"output_tokens"`
	CachedTokens                int64        `gorm:"not null;default:0" json:"cached_tokens"`
	ProviderCostMinor           int64        `gorm:"not null;default:0" json:"provider_cost_minor"`
	ProviderCurrency            string       `gorm:"type:varchar(3);not null;default:'NGN'" json:"provider_currency"`
	FXRateNanos                 int64        `gorm:"not null;default:1000000000" json:"fx_rate_nanos"`
	ProviderCostNGNMinor        int64        `gorm:"not null;default:0" json:"provider_cost_ngn_minor"`
	BizUpFeeMinor               int64        `gorm:"column:bizup_fee_minor;not null;default:0" json:"bizup_fee_minor"`
	MerchantChargeMinor         int64        `gorm:"not null;default:0" json:"merchant_charge_minor"`
	SettlementCurrency          string       `gorm:"type:varchar(3);not null;default:'NGN'" json:"settlement_currency"`
	SettlementAmountMinor       int64        `gorm:"not null;default:0" json:"settlement_amount_minor"`
	SettlementProviderCostMinor int64        `gorm:"not null;default:0" json:"settlement_provider_cost_minor"`
	SettlementBizUpFeeMinor     int64        `gorm:"column:settlement_bizup_fee_minor;not null;default:0" json:"settlement_bizup_fee_minor"`
	SettlementFXRateNanos       int64        `gorm:"not null;default:1000000000" json:"settlement_fx_rate_nanos"`
	PricingRuleID               *uuid.UUID   `gorm:"type:uuid" json:"pricing_rule_id,omitempty"`
	RateCardID                  *uuid.UUID   `gorm:"type:uuid" json:"rate_card_id,omitempty"`
	PricingSnapshot             models.JSONB `gorm:"type:jsonb;not null;default:'{}'" json:"pricing_snapshot"`
	SettlementMethod            string       `gorm:"type:varchar(16);not null;default:'wallet'" json:"settlement_method"`
	Status                      string       `gorm:"type:varchar(20);not null;default:'pending'" json:"status"`
	IdempotencyKey              string       `gorm:"type:varchar(160);not null" json:"idempotency_key"`
	RelatedEntityType           string       `gorm:"type:varchar(48);not null;default:''" json:"related_entity_type"`
	RelatedEntityID             string       `gorm:"type:varchar(80);not null;default:''" json:"related_entity_id"`
	ErrorMessage                string       `gorm:"type:text;not null;default:''" json:"error_message,omitempty"`
	OccurredAt                  time.Time    `json:"occurred_at"`
	SettledAt                   *time.Time   `json:"settled_at,omitempty"`
	CreatedAt                   time.Time    `json:"created_at"`
}

func (UsageEvent) TableName() string { return "usage_events" }

type Invoice struct {
	ID                      uuid.UUID     `gorm:"type:uuid;default:gen_random_uuid();primaryKey" json:"id"`
	BusinessID              uuid.UUID     `gorm:"type:uuid;not null" json:"business_id"`
	InvoiceNumber           string        `gorm:"type:varchar(40);not null;uniqueIndex" json:"invoice_number"`
	Currency                string        `gorm:"type:varchar(3);not null;default:'NGN'" json:"currency"`
	SubscriptionAmountMinor int64         `gorm:"not null;default:0" json:"subscription_amount_minor"`
	UsageAmountMinor        int64         `gorm:"not null;default:0" json:"usage_amount_minor"`
	AdjustmentsMinor        int64         `gorm:"not null;default:0" json:"adjustments_minor"`
	TotalMinor              int64         `gorm:"not null;default:0" json:"total_minor"`
	PaidAmountMinor         int64         `gorm:"not null;default:0" json:"paid_amount_minor"`
	OutstandingAmountMinor  int64         `gorm:"not null;default:0" json:"outstanding_amount_minor"`
	Status                  string        `gorm:"type:varchar(20);not null;default:'draft'" json:"status"`
	PeriodStart             time.Time     `json:"period_start"`
	PeriodEnd               time.Time     `json:"period_end"`
	IssuedAt                *time.Time    `json:"issued_at,omitempty"`
	DueAt                   *time.Time    `json:"due_at,omitempty"`
	PaidAt                  *time.Time    `json:"paid_at,omitempty"`
	CreatedAt               time.Time     `json:"created_at"`
	UpdatedAt               time.Time     `json:"updated_at"`
	Items                   []InvoiceItem `gorm:"foreignKey:InvoiceID" json:"items,omitempty"`
}

func (Invoice) TableName() string { return "billing_invoices" }

type InvoiceItem struct {
	ID                    uuid.UUID    `gorm:"type:uuid;default:gen_random_uuid();primaryKey" json:"id"`
	InvoiceID             uuid.UUID    `gorm:"type:uuid;not null" json:"invoice_id"`
	ItemType              string       `gorm:"type:varchar(32);not null;default:'usage'" json:"item_type"`
	Description           string       `gorm:"type:text;not null" json:"description"`
	Quantity              int64        `gorm:"not null;default:1" json:"quantity"`
	UnitPriceMinor        int64        `gorm:"not null;default:0" json:"unit_price_minor"`
	TotalMinor            int64        `gorm:"not null;default:0" json:"total_minor"`
	ProviderCostMinor     int64        `gorm:"not null;default:0" json:"provider_cost_minor"`
	RelatedUsageEventID   *uuid.UUID   `gorm:"type:uuid" json:"related_usage_event_id,omitempty"`
	RelatedSubscriptionID *uuid.UUID   `gorm:"type:uuid" json:"related_subscription_id,omitempty"`
	Metadata              models.JSONB `gorm:"type:jsonb;not null;default:'{}'" json:"metadata"`
	CreatedAt             time.Time    `json:"created_at"`
}

func (InvoiceItem) TableName() string { return "invoice_items" }

type AuditLog struct {
	ID          uuid.UUID    `gorm:"type:uuid;default:gen_random_uuid();primaryKey" json:"id"`
	ActorUserID *uuid.UUID   `gorm:"type:uuid" json:"actor_user_id,omitempty"`
	BusinessID  *uuid.UUID   `gorm:"type:uuid" json:"business_id,omitempty"`
	Action      string       `gorm:"type:varchar(80);not null" json:"action"`
	EntityType  string       `gorm:"type:varchar(60);not null" json:"entity_type"`
	EntityID    string       `gorm:"type:varchar(80);not null;default:''" json:"entity_id"`
	Before      models.JSONB `gorm:"type:jsonb;not null;default:'{}'" json:"before"`
	After       models.JSONB `gorm:"type:jsonb;not null;default:'{}'" json:"after"`
	CreatedAt   time.Time    `json:"created_at"`
}

func (AuditLog) TableName() string { return "billing_audit_logs" }

type PlatformAdmin struct {
	UserID    uuid.UUID `gorm:"type:uuid;primaryKey" json:"user_id"`
	CreatedAt time.Time `json:"created_at"`
}

func (PlatformAdmin) TableName() string { return "platform_admins" }

// PricingSnapshot is the immutable explanation stored with each usage event.
type PricingSnapshot struct {
	ServiceKey           string `json:"service_key"`
	Provider             string `json:"provider"`
	RateCardID           string `json:"rate_card_id,omitempty"`
	PricingRuleID        string `json:"pricing_rule_id,omitempty"`
	MarkupType           string `json:"markup_type"`
	MarkupBPS            int    `json:"markup_bps"`
	FixedFeeMinor        int64  `json:"fixed_fee_minor"`
	MinimumChargeMinor   int64  `json:"minimum_charge_minor"`
	ProviderCurrency     string `json:"provider_currency"`
	FXRateNanos          int64  `json:"fx_rate_nanos"`
	InputRateNanos       int64  `json:"input_rate_nanos,omitempty"`
	CachedInputRateNanos int64  `json:"cached_input_rate_nanos,omitempty"`
	OutputRateNanos      int64  `json:"output_rate_nanos,omitempty"`
	UnitRateNanos        int64  `json:"unit_rate_nanos,omitempty"`
	ProviderCostMinor    int64  `json:"provider_cost_minor"`
	MerchantChargeMinor  int64  `json:"merchant_charge_minor"`
	Formula              string `json:"formula"`
}
