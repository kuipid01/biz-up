package analytics

import (
	"encoding/json"
	"time"

	"github.com/google/uuid"

	"github.com/kuipid01/bizup/internal/database/models"
)

// DailySnapshot stores idempotent, business-timezone-aligned daily aggregates
// per business and currency.
type DailySnapshot struct {
	ID                      uuid.UUID `gorm:"type:uuid;default:gen_random_uuid();primaryKey" json:"id"`
	BusinessID              uuid.UUID `gorm:"type:uuid;not null" json:"business_id"`
	MetricDate              time.Time `gorm:"type:date;not null" json:"metric_date"`
	Currency                string    `gorm:"type:varchar(3);not null" json:"currency"`
	Timezone                string    `gorm:"type:varchar(64);not null;default:'UTC'" json:"timezone"`
	OrdersCount             int       `gorm:"not null;default:0" json:"orders_count"`
	PaidOrdersCount         int       `gorm:"not null;default:0" json:"paid_orders_count"`
	PendingOrdersCount      int       `gorm:"not null;default:0" json:"pending_orders_count"`
	CancelledOrdersCount    int       `gorm:"not null;default:0" json:"cancelled_orders_count"`
	RefundedOrdersCount     int       `gorm:"not null;default:0" json:"refunded_orders_count"`
	FulfilledOrdersCount    int       `gorm:"not null;default:0" json:"fulfilled_orders_count"`
	CompletedOrdersCount    int       `gorm:"not null;default:0" json:"completed_orders_count"`
	GrossOrderValueMinor    int64     `gorm:"not null;default:0" json:"gross_order_value_minor"`
	PaidRevenueMinor        int64     `gorm:"not null;default:0" json:"paid_revenue_minor"`
	RefundedAmountMinor     int64     `gorm:"not null;default:0" json:"refunded_amount_minor"`
	DiscountMinor           int64     `gorm:"not null;default:0" json:"discount_minor"`
	DeliveryFeeMinor        int64     `gorm:"not null;default:0" json:"delivery_fee_minor"`
	TaxMinor                int64     `gorm:"not null;default:0" json:"tax_minor"`
	OutstandingMinor        int64     `gorm:"not null;default:0" json:"outstanding_minor"`
	ItemsSoldCount          int       `gorm:"not null;default:0" json:"items_sold_count"`
	NewCustomersCount       int       `gorm:"not null;default:0" json:"new_customers_count"`
	ReturningCustomersCount int       `gorm:"not null;default:0" json:"returning_customers_count"`
	ConversationsCount      int       `gorm:"not null;default:0" json:"conversations_count"`
	UnansweredConversations int       `gorm:"column:unanswered_conversations_count;not null;default:0" json:"unanswered_conversations_count"`
	ConversationOrdersCount int       `gorm:"not null;default:0" json:"conversation_orders_count"`
	DeliveriesCount         int       `gorm:"not null;default:0" json:"deliveries_count"`
	DeliveredCount          int       `gorm:"not null;default:0" json:"delivered_count"`
	FailedDeliveriesCount   int       `gorm:"not null;default:0" json:"failed_deliveries_count"`
	AvgFulfillmentSeconds   *int      `json:"avg_fulfillment_seconds,omitempty"`
	AvgFirstResponseSeconds *int      `json:"avg_first_response_seconds,omitempty"`
	ComputedAt              time.Time `gorm:"not null;default:now()" json:"computed_at"`
}

func (DailySnapshot) TableName() string { return "analytics_daily_snapshots" }

// Recap stores an immutable monthly, quarterly, or annual Business Recap.
type Recap struct {
	ID                   uuid.UUID    `gorm:"type:uuid;default:gen_random_uuid();primaryKey" json:"id"`
	BusinessID           uuid.UUID    `gorm:"type:uuid;not null" json:"business_id"`
	PeriodType           string       `gorm:"type:varchar(16);not null" json:"period_type"`
	PeriodKey            string       `gorm:"type:varchar(16);not null" json:"period_key"`
	PeriodStart          time.Time    `gorm:"type:timestamptz;not null" json:"period_start"`
	PeriodEnd            time.Time    `gorm:"type:timestamptz;not null" json:"period_end"`
	Currency             string       `gorm:"type:varchar(3);not null" json:"currency"`
	Timezone             string       `gorm:"type:varchar(64);not null;default:'UTC'" json:"timezone"`
	Status               string       `gorm:"type:varchar(20);not null;default:'pending'" json:"status"`
	SnapshotJSON         models.JSONB `gorm:"type:jsonb;not null;default:'{}'" json:"snapshot"`
	NarrativeJSON        models.JSONB `gorm:"type:jsonb;not null;default:'{}'" json:"narrative"`
	StoryboardJSON       models.JSONB `gorm:"type:jsonb;not null;default:'[]'" json:"storyboard"`
	ScriptText           string       `gorm:"type:text;not null;default:''" json:"script_text"`
	AudioURL             string       `gorm:"type:text;not null;default:''" json:"audio_url,omitempty"`
	VideoURL             string       `gorm:"type:text;not null;default:''" json:"video_url,omitempty"`
	VideoDurationSeconds int          `gorm:"not null;default:0" json:"video_duration_seconds"`
	ShareTokenHash       string       `gorm:"type:char(64);not null;default:''" json:"-"`
	ShareExpiresAt       *time.Time   `gorm:"type:timestamptz" json:"share_expires_at,omitempty"`
	GeneratedAt          *time.Time   `gorm:"type:timestamptz" json:"generated_at,omitempty"`
	NotifiedAt           *time.Time   `gorm:"type:timestamptz" json:"notified_at,omitempty"`
	ErrorMessage         string       `gorm:"type:text;not null;default:''" json:"error_message,omitempty"`
	CreatedAt            time.Time    `gorm:"not null;default:now()" json:"created_at"`
	UpdatedAt            time.Time    `gorm:"not null;default:now()" json:"updated_at"`
}

func (Recap) TableName() string { return "analytics_recaps" }

// AIQuery logs one grounded AI BI analysis question and its structured answer.
type AIQuery struct {
	ID            uuid.UUID    `gorm:"type:uuid;default:gen_random_uuid();primaryKey" json:"id"`
	BusinessID    uuid.UUID    `gorm:"type:uuid;not null" json:"business_id"`
	UserID        *uuid.UUID   `gorm:"type:uuid" json:"user_id,omitempty"`
	RequestID     *uuid.UUID   `gorm:"type:uuid" json:"request_id,omitempty"`
	RequestHash   string       `gorm:"type:char(64);not null;default:''" json:"-"`
	Question      string       `gorm:"type:text;not null" json:"question"`
	PeriodKey     string       `gorm:"type:varchar(64);not null;default:''" json:"period_key"`
	Currency      string       `gorm:"type:varchar(3);not null;default:'NGN'" json:"currency"`
	ResponseJSON  models.JSONB `gorm:"type:jsonb;not null;default:'{}'" json:"response"`
	Provider      string       `gorm:"type:varchar(40);not null;default:''" json:"provider"`
	Model         string       `gorm:"type:varchar(120);not null;default:''" json:"model"`
	Status        string       `gorm:"type:varchar(16);not null;default:'completed'" json:"status"`
	ErrorMessage  string       `gorm:"type:text;not null;default:''" json:"error,omitempty"`
	EventSequence int64        `gorm:"not null;default:0" json:"-"`
	CreatedAt     time.Time    `gorm:"not null;default:now()" json:"created_at"`
	UpdatedAt     time.Time    `gorm:"not null;default:now()" json:"updated_at"`
}

func (AIQuery) TableName() string { return "analytics_ai_queries" }

type AIQueryEvent struct {
	QueryID   uuid.UUID    `gorm:"type:uuid;primaryKey" json:"query_id"`
	Sequence  int64        `gorm:"primaryKey" json:"sequence"`
	EventType string       `gorm:"type:varchar(40);not null" json:"event_type"`
	Payload   models.JSONB `gorm:"type:jsonb;not null;default:'{}'" json:"payload"`
	Completed bool         `gorm:"not null;default:false" json:"completed"`
	CreatedAt time.Time    `gorm:"not null;default:now()" json:"created_at"`
}

func (AIQueryEvent) TableName() string { return "analytics_ai_query_events" }

type AIAnalysisStreamEvent struct {
	RequestID string          `json:"request_id"`
	Sequence  int64           `json:"sequence"`
	EventType string          `json:"event_type"`
	Payload   json.RawMessage `json:"payload"`
	Completed bool            `json:"completed"`
}

// ── Shared Query & Meta Envelope ─────────────────────────────────────────────

type QueryParams struct {
	Range          string
	From           string
	To             string
	Granularity    string
	Currency       string
	Compare        bool
	Limit          int
	Offset         int
	Sort           string
	Segment        string
	IncludePremium bool
}

type PeriodMeta struct {
	Range               string   `json:"range"`
	Granularity         string   `json:"granularity"`
	Timezone            string   `json:"timezone"`
	Currency            string   `json:"currency"`
	AvailableCurrencies []string `json:"available_currencies"`
	MixedCurrencies     bool     `json:"mixed_currencies"`
	From                string   `json:"from"`
	To                  string   `json:"to"`
	PreviousFrom        string   `json:"previous_from,omitempty"`
	PreviousTo          string   `json:"previous_to,omitempty"`
	Days                int      `json:"days"`
	FreshnessAt         string   `json:"freshness_at"`
	PremiumEnabled      bool     `json:"premium_enabled"`
}

type DeltaMetric struct {
	Current       int64    `json:"current"`
	Previous      *int64   `json:"previous,omitempty"`
	ChangePercent *float64 `json:"change_percent,omitempty"`
	Measurable    bool     `json:"measurable"`
	Unavailable   string   `json:"unavailable_reason,omitempty"`
}

type FloatDeltaMetric struct {
	Current       float64  `json:"current"`
	Previous      *float64 `json:"previous,omitempty"`
	ChangePercent *float64 `json:"change_percent,omitempty"`
	Measurable    bool     `json:"measurable"`
	Unavailable   string   `json:"unavailable_reason,omitempty"`
}

type TimeSeriesPoint struct {
	Bucket             string `json:"bucket"` // ISO date or bucket start
	Label              string `json:"label"`
	GrossOrderValue    int64  `json:"gross_order_value_minor"`
	PaidRevenue        int64  `json:"paid_revenue_minor"`
	RefundedAmount     int64  `json:"refunded_amount_minor"`
	NetRevenue         int64  `json:"net_revenue_minor"`
	Orders             int64  `json:"orders_count"`
	PaidOrders         int64  `json:"paid_orders_count"`
	Conversations      int64  `json:"conversations_count"`
	ConversationOrders int64  `json:"conversation_orders_count"`
	NewCustomers       int64  `json:"new_customers_count"`
	ReturningCustomers int64  `json:"returning_customers_count"`
}

// ── Section A: Business Overview ─────────────────────────────────────────────

type OverviewResponse struct {
	Meta                   PeriodMeta        `json:"meta"`
	PaidRevenue            DeltaMetric       `json:"paid_revenue"`
	NetRevenue             DeltaMetric       `json:"net_revenue"`
	PaidOrders             DeltaMetric       `json:"paid_orders"`
	AverageOrderValue      DeltaMetric       `json:"average_order_value"`
	TotalCustomers         DeltaMetric       `json:"total_customers"`
	NewCustomers           DeltaMetric       `json:"new_customers"`
	ReturningCustomers     DeltaMetric       `json:"returning_customers"`
	RefundedAmount         DeltaMetric       `json:"refunded_amount"`
	OutstandingPayments    DeltaMetric       `json:"outstanding_payments"`
	Conversations          DeltaMetric       `json:"conversations"`
	ConversationConversion FloatDeltaMetric  `json:"conversation_conversion"`
	PaymentSuccessRate     FloatDeltaMetric  `json:"payment_success_rate"`
	SummaryText            string            `json:"summary_text"`
	Trend                  []TimeSeriesPoint `json:"trend"`
}

// ── Section B: Revenue Intelligence ──────────────────────────────────────────

type BreakdownRow struct {
	Key         string  `json:"key"`
	Label       string  `json:"label"`
	AmountMinor int64   `json:"amount_minor"`
	Count       int64   `json:"count"`
	SharePct    float64 `json:"share_percent"`
}

type RevenueResponse struct {
	Meta                  PeriodMeta        `json:"meta"`
	GrossOrderValue       DeltaMetric       `json:"gross_order_value"`
	PaidRevenue           DeltaMetric       `json:"paid_revenue"`
	Refunds               DeltaMetric       `json:"refunds"`
	Discounts             DeltaMetric       `json:"discounts"`
	DeliveryCharges       DeltaMetric       `json:"delivery_charges"`
	Taxes                 DeltaMetric       `json:"taxes"`
	NetRevenue            DeltaMetric       `json:"net_revenue"`
	NetRevenueFormula     string            `json:"net_revenue_formula"`
	OutstandingPayments   DeltaMetric       `json:"outstanding_payments"`
	AverageOrderValue     DeltaMetric       `json:"average_order_value"`
	ProfitAvailable       bool              `json:"profit_available"`
	ProfitUnavailableNote string            `json:"profit_unavailable_note"`
	Top3ConcentrationPct  float64           `json:"top3_concentration_percent"`
	ByPaymentMethod       []BreakdownRow    `json:"by_payment_method"`
	ByChannel             []BreakdownRow    `json:"by_channel"`
	TimeSeries            []TimeSeriesPoint `json:"time_series"`
	PreviousSeries        []TimeSeriesPoint `json:"previous_series,omitempty"`
}

// ── Section C: Orders & Sales Intelligence ───────────────────────────────────

type FunnelStep struct {
	Key     string  `json:"key"`
	Label   string  `json:"label"`
	Count   int64   `json:"count"`
	RatePct float64 `json:"rate_percent"`
}

type HeatmapCell struct {
	Weekday int   `json:"weekday"` // 0=Sun..6=Sat
	Hour    int   `json:"hour"`    // 0..23
	Orders  int64 `json:"orders"`
	Revenue int64 `json:"revenue_minor"`
}

type OrdersResponse struct {
	Meta                PeriodMeta        `json:"meta"`
	TotalOrders         DeltaMetric       `json:"total_orders"`
	PaidOrders          DeltaMetric       `json:"paid_orders"`
	PendingOrders       DeltaMetric       `json:"pending_orders"`
	CancelledOrders     DeltaMetric       `json:"cancelled_orders"`
	FulfilledOrders     DeltaMetric       `json:"fulfilled_orders"`
	CompletedOrders     DeltaMetric       `json:"completed_orders"`
	AverageOrderValue   DeltaMetric       `json:"average_order_value"`
	AvgItemsPerOrder    FloatDeltaMetric  `json:"average_items_per_order"`
	PaymentSuccessRate  FloatDeltaMetric  `json:"payment_success_rate"`
	CancellationRate    FloatDeltaMetric  `json:"cancellation_rate"`
	RefundRate          FloatDeltaMetric  `json:"refund_rate"`
	OrderCompletionRate FloatDeltaMetric  `json:"order_completion_rate"`
	BySource            []BreakdownRow    `json:"by_source"`
	ByHour              []BreakdownRow    `json:"by_hour"`
	ByWeekday           []BreakdownRow    `json:"by_weekday"`
	Heatmap             []HeatmapCell     `json:"heatmap"`
	Funnel              []FunnelStep      `json:"funnel"`
	TimeSeries          []TimeSeriesPoint `json:"time_series"`
}

// ── Section D: Product Intelligence ──────────────────────────────────────────

type ProductPerformanceRow struct {
	ProductID       *uuid.UUID `json:"product_id,omitempty"`
	ProductName     string     `json:"product_name"`
	CategoryName    string     `json:"category_name,omitempty"`
	UnitsSold       int64      `json:"units_sold"`
	PaidOrders      int64      `json:"paid_orders"`
	RevenueMinor    int64      `json:"revenue_minor"`
	AvgSellMinor    int64      `json:"avg_selling_price_minor"`
	RefundedOrders  int64      `json:"refunded_orders"`
	RefundRatePct   float64    `json:"refund_rate_percent"`
	RevenueSharePct float64    `json:"revenue_share_percent"`
	StockRemaining  *int       `json:"stock_remaining,omitempty"`
	GrowthPct       *float64   `json:"growth_percent,omitempty"`
}

type VariantPerformanceRow struct {
	ProductID    *uuid.UUID `json:"product_id,omitempty"`
	VariantID    *uuid.UUID `json:"variant_id,omitempty"`
	ProductName  string     `json:"product_name"`
	VariantName  string     `json:"variant_name"`
	SKU          string     `json:"sku"`
	UnitsSold    int64      `json:"units_sold"`
	RevenueMinor int64      `json:"revenue_minor"`
}

type ProductPairRow struct {
	ProductAID    uuid.UUID `json:"product_a_id"`
	ProductAName  string    `json:"product_a_name"`
	ProductBID    uuid.UUID `json:"product_b_id"`
	ProductBName  string    `json:"product_b_name"`
	CoOrders      int64     `json:"co_orders"`
	CombinedMinor int64     `json:"combined_revenue_minor"`
}

type ProductRecommendation struct {
	Kind        string     `json:"kind"` // restock | promote | investigate_refunds | bundle | catalog_diversity
	Title       string     `json:"title"`
	Evidence    string     `json:"evidence"`
	Action      string     `json:"action"`
	ProductID   *uuid.UUID `json:"product_id,omitempty"`
	ProductName string     `json:"product_name,omitempty"`
}

type ProductsResponse struct {
	Meta                     PeriodMeta              `json:"meta"`
	TotalUnitsSold           int64                   `json:"total_units_sold"`
	TotalProductRevenue      int64                   `json:"total_product_revenue_minor"`
	ActiveProductsCount      int64                   `json:"active_products_count"`
	Top3ConcentrationPct     float64                 `json:"top3_concentration_percent"`
	ViewsAvailable           bool                    `json:"views_available"`
	ViewsUnavailableNote     string                  `json:"views_unavailable_note"`
	BestSelling              []ProductPerformanceRow `json:"best_selling"`
	WorstPerforming          []ProductPerformanceRow `json:"worst_performing"`
	AllProducts              []ProductPerformanceRow `json:"products"`
	ProductsTotal            int64                   `json:"products_total"`
	Categories               []BreakdownRow          `json:"categories"`
	Variants                 []VariantPerformanceRow `json:"variants"`
	FrequentlyBoughtTogether []ProductPairRow        `json:"frequently_bought_together"`
	Recommendations          []ProductRecommendation `json:"recommendations"`
}

// ── Section E: Customer Intelligence ─────────────────────────────────────────

type CustomerSegmentSummary struct {
	Key          string  `json:"key"` // all | new | returning | repeat | high_value | dormant
	Label        string  `json:"label"`
	Description  string  `json:"description"`
	Count        int64   `json:"count"`
	SharePct     float64 `json:"share_percent"`
	RevenueMinor int64   `json:"revenue_minor"`
}

type CustomerRow struct {
	CustomerID         uuid.UUID  `json:"customer_id"`
	Name               string     `json:"name"`
	Phone              string     `json:"phone,omitempty"`
	Email              string     `json:"email,omitempty"`
	OrdersCount        int64      `json:"orders_count"`
	PaidOrdersCount    int64      `json:"paid_orders_count"`
	TotalSpentMinor    int64      `json:"total_spent_minor"`
	AvgOrderMinor      int64      `json:"avg_order_minor"`
	FirstOrderAt       *time.Time `json:"first_order_at,omitempty"`
	LastOrderAt        *time.Time `json:"last_order_at,omitempty"`
	DaysSinceLastOrder int        `json:"days_since_last_order"`
	Segment            string     `json:"segment"`
}

type CohortRow struct {
	CohortMonth string    `json:"cohort_month"` // YYYY-MM
	CohortSize  int64     `json:"cohort_size"`
	Retention   []float64 `json:"retention_percent"` // Month 0 (100%), Month +1, +2, +3, +4, +5
}

type CustomersResponse struct {
	Meta               PeriodMeta               `json:"meta"`
	TotalCustomers     DeltaMetric              `json:"total_customers"`
	OrderingCustomers  DeltaMetric              `json:"ordering_customers"`
	NewCustomers       DeltaMetric              `json:"new_customers"`
	ReturningCustomers DeltaMetric              `json:"returning_customers"`
	RepeatPurchaseRate FloatDeltaMetric         `json:"repeat_purchase_rate"`
	AvgCustomerSpend   DeltaMetric              `json:"average_customer_spend"`
	PurchaseFrequency  FloatDeltaMetric         `json:"purchase_frequency"`
	CustomerLTV        DeltaMetric              `json:"customer_ltv"`
	DormantCustomers   int64                    `json:"dormant_customers"`
	HighValueCustomers int64                    `json:"high_value_customers"`
	Segments           []CustomerSegmentSummary `json:"segments"`
	Customers          []CustomerRow            `json:"customers"`
	CustomersTotal     int64                    `json:"customers_total"`
	Cohorts            []CohortRow              `json:"cohorts"`
	CohortsAvailable   bool                     `json:"cohorts_available"`
	CohortsNote        string                   `json:"cohorts_note,omitempty"`
	AcquisitionSeries  []TimeSeriesPoint        `json:"acquisition_series"`
}

// ── Section F: Conversations & Channel Intelligence ──────────────────────────

type ChannelComparisonRow struct {
	Channel               string  `json:"channel"`
	Conversations         int64   `json:"conversations"`
	Unanswered            int64   `json:"unanswered"`
	AttributedOrders      int64   `json:"attributed_orders"`
	AttributedPaidRevenue int64   `json:"attributed_paid_revenue_minor"`
	ConversionRatePct     float64 `json:"conversion_rate_percent"`
	AvgFirstResponseSec   *int    `json:"avg_first_response_seconds,omitempty"`
}

type ChannelsResponse struct {
	Meta                    PeriodMeta             `json:"meta"`
	ConversationsReceived   DeltaMetric            `json:"conversations_received"`
	UnansweredConversations DeltaMetric            `json:"unanswered_conversations"`
	NeedsHumanCount         int64                  `json:"needs_human_count"`
	AIClosedOrHandled       int64                  `json:"ai_handled_count"`
	HumanHandled            int64                  `json:"human_handled_count"`
	LinkedOrders            DeltaMetric            `json:"linked_orders"`
	AttributedPaidRevenue   DeltaMetric            `json:"attributed_paid_revenue"`
	ConversionRate          FloatDeltaMetric       `json:"conversion_rate"`
	AvgFirstResponseSec     FloatDeltaMetric       `json:"avg_first_response_seconds"`
	MedianFirstResponseSec  *int                   `json:"median_first_response_seconds,omitempty"`
	AttributionNote         string                 `json:"attribution_note"`
	ByChannel               []ChannelComparisonRow `json:"by_channel"`
	Trend                   []TimeSeriesPoint      `json:"trend"`
}

// ── Section G: Operations & Fulfillment ──────────────────────────────────────

type IssueBreakdown struct {
	Reason string `json:"reason"`
	Count  int64  `json:"count"`
}

type OperationsResponse struct {
	Meta                    PeriodMeta       `json:"meta"`
	AwaitingFulfillment     int64            `json:"awaiting_fulfillment"`
	FulfilledOrders         DeltaMetric      `json:"fulfilled_orders"`
	PendingDeliveries       int64            `json:"pending_deliveries"`
	DeliveredCount          DeltaMetric      `json:"delivered_count"`
	FailedDeliveries        DeltaMetric      `json:"failed_deliveries"`
	ReturnedDeliveries      int64            `json:"returned_deliveries"`
	DeliverySuccessRate     FloatDeltaMetric `json:"delivery_success_rate"`
	AvgFulfillmentSeconds   FloatDeltaMetric `json:"avg_fulfillment_seconds"`
	AvgAssignToPickupSec    *int             `json:"avg_assign_to_pickup_seconds,omitempty"`
	AvgPickupToDeliverSec   *int             `json:"avg_pickup_to_deliver_seconds,omitempty"`
	DelayedDeliveriesCount  int64            `json:"delayed_deliveries_count"`  // > 24h from creation without terminal delivery
	PaymentBottleneckOrders int64            `json:"payment_bottleneck_orders"` // pending payment > 24h, not cancelled
	PaymentBottleneckMinor  int64            `json:"payment_bottleneck_minor"`
	FailureReasons          []IssueBreakdown `json:"failure_reasons"`
	CarrierShipmentsTotal   int64            `json:"carrier_shipments_total"`
	CarrierDeliveredCount   int64            `json:"carrier_delivered_count"`
}

// ── Section H: AI Business Intelligence ──────────────────────────────────────

type AIInsightItem struct {
	Category    string   `json:"category"` // growth | risk | product | customer | operations
	Title       string   `json:"title"`
	Detail      string   `json:"detail"`
	Metric      string   `json:"metric,omitempty"`
	DatasetRefs []string `json:"dataset_refs,omitempty"`
}

type AIVisualSeries struct {
	Key   string `json:"key"`
	Label string `json:"label"`
}

type AIVisual struct {
	Kind       string           `json:"kind"`
	Title      string           `json:"title"`
	DatasetRef string           `json:"dataset_ref"`
	MetricKey  string           `json:"metric_key,omitempty"`
	DataKey    string           `json:"data_key,omitempty"`
	ChartType  string           `json:"chart_type,omitempty"`
	XKey       string           `json:"x_key,omitempty"`
	Series     []AIVisualSeries `json:"series,omitempty"`
	Columns    []string         `json:"columns,omitempty"`
	Format     string           `json:"format,omitempty"`
	Currency   string           `json:"currency,omitempty"`
}

type UIPresentation struct {
	Version string    `json:"version"`
	Blocks  []UIBlock `json:"blocks"`
}

type UIBlockMetric struct {
	Label      string `json:"label"`
	DatasetRef string `json:"dataset_ref"`
	MetricKey  string `json:"metric_key"`
	Format     string `json:"format,omitempty"`
}

type UIBlock struct {
	ID          string           `json:"id"`
	Type        string           `json:"type"`
	Title       string           `json:"title,omitempty"`
	Content     string           `json:"content,omitempty"`
	DatasetRef  string           `json:"dataset_ref,omitempty"`
	DatasetRefs []string         `json:"dataset_refs,omitempty"`
	MetricKey   string           `json:"metric_key,omitempty"`
	DataKey     string           `json:"data_key,omitempty"`
	Format      string           `json:"format,omitempty"`
	ChartType   string           `json:"chart_type,omitempty"`
	XKey        string           `json:"x_key,omitempty"`
	Series      []AIVisualSeries `json:"series,omitempty"`
	Columns     []string         `json:"columns,omitempty"`
	Metrics     []UIBlockMetric  `json:"metrics,omitempty"`
	Category    string           `json:"category,omitempty"`
	Tone        string           `json:"tone,omitempty"`
	Destination string           `json:"destination,omitempty"`
	Label       string           `json:"label,omitempty"`
	Question    string           `json:"question,omitempty"`
	MaxItems    int              `json:"max_items,omitempty"`
}

type AIAnalysisTokenUsage struct {
	SelectionInputTokens     int64 `json:"selection_input_tokens"`
	SelectionOutputTokens    int64 `json:"selection_output_tokens"`
	PresentationInputTokens  int64 `json:"presentation_input_tokens"`
	PresentationOutputTokens int64 `json:"presentation_output_tokens"`
	CachedInputTokens        int64 `json:"cached_input_tokens"`
	SelectionPromptBytes     int   `json:"selection_prompt_bytes"`
	PresentationPromptBytes  int   `json:"presentation_prompt_bytes"`
	PresentationSummaryBytes int   `json:"presentation_summary_bytes"`
	EstimatedCatalogueTokens int   `json:"estimated_catalogue_tokens"`
	EstimatedSummaryTokens   int   `json:"estimated_summary_tokens"`
}

type AIDataset struct {
	Ref         string          `json:"ref"`
	Key         string          `json:"key"`
	Domain      string          `json:"domain"`
	Description string          `json:"description"`
	Reason      string          `json:"reason"`
	Currency    string          `json:"currency"`
	Metrics     []string        `json:"metrics"`
	Data        json.RawMessage `json:"data"`
}

type AIAnalysisResult struct {
	Headline           string               `json:"headline"`
	Summary            string               `json:"summary"`
	ObservedFacts      []AIInsightItem      `json:"observed_facts"`
	Hypotheses         []AIInsightItem      `json:"hypotheses"`
	Recommendations    []AIInsightItem      `json:"recommendations"`
	NextPriorities     []string             `json:"next_priorities"`
	DataLimitations    []string             `json:"data_limitations"`
	CitedMetrics       map[string]any       `json:"cited_metrics"`
	Grounded           bool                 `json:"grounded"`
	Provider           string               `json:"provider"`
	Model              string               `json:"model"`
	GeneratedAt        string               `json:"generated_at"`
	Datasets           []AIDataset          `json:"datasets"`
	Visuals            []AIVisual           `json:"visuals"`
	SuggestedQuestions []string             `json:"suggested_questions"`
	Scope              string               `json:"scope"`
	Presentation       UIPresentation       `json:"presentation"`
	TokenUsage         AIAnalysisTokenUsage `json:"token_usage,omitempty"`
}

// ── Business Recap (Monthly / Quarterly / Annual) ────────────────────────────

type RecapMilestone struct {
	Title string `json:"title"`
	Value string `json:"value"`
	Note  string `json:"note"`
}

type RecapNarrative struct {
	OpeningHeadline  string           `json:"opening_headline"`
	ExecutiveSummary string           `json:"executive_summary"`
	RevenueStory     string           `json:"revenue_story"`
	ProductStory     string           `json:"product_story"`
	CustomerStory    string           `json:"customer_story"`
	ChannelStory     string           `json:"channel_story"`
	OperationsStory  string           `json:"operations_story"`
	Milestones       []RecapMilestone `json:"milestones"`
	Challenges       []string         `json:"challenges"`
	Opportunities    []string         `json:"opportunities"`
	NextMonthFocus   []string         `json:"next_month_focus"`
	ClosingLine      string           `json:"closing_line"`
}

type RecapScene struct {
	Index           int              `json:"index"`
	Key             string           `json:"key"`
	Title           string           `json:"title"`
	Subtitle        string           `json:"subtitle"`
	Kicker          string           `json:"kicker"`
	DurationSeconds int              `json:"duration_seconds"`
	AccentColor     string           `json:"accent_color"`
	HeroValue       string           `json:"hero_value,omitempty"`
	HeroDelta       string           `json:"hero_delta,omitempty"`
	Narration       string           `json:"narration"`
	Bullets         []string         `json:"bullets,omitempty"`
	ChartType       string           `json:"chart_type,omitempty"` // sparkline | bars | split | list | none
	ChartData       []map[string]any `json:"chart_data,omitempty"`
}

type RecapSnapshotData struct {
	BusinessName           string                  `json:"business_name"`
	BusinessType           string                  `json:"business_type"`
	LogoURL                string                  `json:"logo_url,omitempty"`
	PrimaryColor           string                  `json:"primary_color,omitempty"`
	Currency               string                  `json:"currency"`
	Timezone               string                  `json:"timezone"`
	PeriodLabel            string                  `json:"period_label"`
	PaidRevenueMinor       int64                   `json:"paid_revenue_minor"`
	PreviousRevenueMinor   int64                   `json:"previous_revenue_minor"`
	RevenueGrowthPct       *float64                `json:"revenue_growth_percent,omitempty"`
	NetRevenueMinor        int64                   `json:"net_revenue_minor"`
	RefundedMinor          int64                   `json:"refunded_minor"`
	TotalOrders            int64                   `json:"total_orders"`
	PaidOrders             int64                   `json:"paid_orders"`
	PaymentSuccessRatePct  float64                 `json:"payment_success_rate_percent"`
	AOVMinor               int64                   `json:"aov_minor"`
	PreviousAOVMinor       int64                   `json:"previous_aov_minor"`
	TopProducts            []ProductPerformanceRow `json:"top_products"`
	DecliningProducts      []ProductPerformanceRow `json:"declining_products"`
	TotalCustomers         int64                   `json:"total_customers"`
	NewCustomers           int64                   `json:"new_customers"`
	ReturningCustomers     int64                   `json:"returning_customers"`
	RepeatPurchaseRatePct  float64                 `json:"repeat_purchase_rate_percent"`
	ConversationsCount     int64                   `json:"conversations_count"`
	AttributedOrders       int64                   `json:"attributed_orders"`
	ConversationConvPct    float64                 `json:"conversation_conversion_percent"`
	AvgFirstResponseSec    *int                    `json:"avg_first_response_seconds,omitempty"`
	DeliveredCount         int64                   `json:"delivered_count"`
	DeliverySuccessRatePct float64                 `json:"delivery_success_rate_percent"`
	AvgFulfillmentSec      *int                    `json:"avg_fulfillment_seconds,omitempty"`
	YTDRevenueMinor        int64                   `json:"ytd_revenue_minor"`
	YTDOrdersCount         int64                   `json:"ytd_orders_count"`
	BestDayLabel           string                  `json:"best_day_label,omitempty"`
	BestDayRevenueMinor    int64                   `json:"best_day_revenue_minor"`
	DailyTrend             []TimeSeriesPoint       `json:"daily_trend"`
	ByChannel              []ChannelComparisonRow  `json:"by_channel"`
}

type RecapListItem struct {
	ID                   uuid.UUID  `json:"id"`
	PeriodType           string     `json:"period_type"`
	PeriodKey            string     `json:"period_key"`
	PeriodLabel          string     `json:"period_label"`
	Currency             string     `json:"currency"`
	Status               string     `json:"status"`
	PaidRevenueMinor     int64      `json:"paid_revenue_minor"`
	RevenueGrowthPct     *float64   `json:"revenue_growth_percent,omitempty"`
	PaidOrders           int64      `json:"paid_orders"`
	HasVideo             bool       `json:"has_video"`
	VideoDurationSeconds int        `json:"video_duration_seconds"`
	GeneratedAt          *time.Time `json:"generated_at,omitempty"`
	CreatedAt            time.Time  `json:"created_at"`
}
