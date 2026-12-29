package analytics

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"golang.org/x/sync/singleflight"

	"github.com/kuipid01/bizup/internal/platform/cache"
)

const (
	datasetCatalogueVersion = "1"
	defaultMaxDatasets      = 5
	hardMaxDatasets         = 10
	datasetTimeout          = 5 * time.Second
	maxDatasetBytes         = 16 * 1024
	maxInvestigationBytes   = 48 * 1024
)

var supportedDatasetPeriods = []string{
	"request_period", "today", "7d", "30d", "90d", "month", "last_month", "quarter", "year",
}

type datasetParameters struct {
	Period     string            `json:"period"`
	Comparison string            `json:"comparison"`
	Dimension  string            `json:"dimension,omitempty"`
	Filters    map[string]string `json:"filters,omitempty"`
	MaxResults int               `json:"max_results,omitempty"`
}

type datasetSelection struct {
	Key        string            `json:"key"`
	Reason     string            `json:"reason"`
	Parameters datasetParameters `json:"parameters"`
}

type datasetVisualData struct {
	XKey   string   `json:"x_key"`
	Series []string `json:"series"`
}

type datasetDefinition struct {
	Key                 string
	Domain              string
	Description         string
	Metrics             []string
	Dimensions          []string
	Filters             []string
	Periods             []string
	ComparisonSupported bool
	RequiredPermissions []string
	MaxRows             int
	CacheTTL            time.Duration
	MetricFormats       map[string]string
	VisualData          map[string]datasetVisualData
	Run                 func(*datasetRunner, datasetParameters) (any, error)
}

type datasetCatalogueEntry struct {
	Key                 string                       `json:"key"`
	Domain              string                       `json:"domain"`
	Description         string                       `json:"description"`
	Metrics             []string                     `json:"metrics"`
	Dimensions          []string                     `json:"dimensions"`
	SupportedFilters    []string                     `json:"supported_filters"`
	SupportedPeriods    []string                     `json:"supported_periods"`
	ComparisonSupported bool                         `json:"comparison_supported"`
	RequiredPermissions []string                     `json:"required_permissions"`
	MaxResultSize       int                          `json:"max_result_size"`
	MetricFormats       map[string]string            `json:"metric_formats"`
	CacheTTLSeconds     int                          `json:"cache_ttl_seconds"`
	VisualData          map[string]datasetVisualData `json:"visual_data"`
}

type datasetCacheEntry struct {
	Data json.RawMessage `json:"data"`
}

type datasetRunner struct {
	ctx           context.Context
	service       *Service
	businessID    uuid.UUID
	requestParams QueryParams
	memo          *singleflight.Group
}

var datasetRegistry = map[string]datasetDefinition{
	"revenue.summary": {
		Key: "revenue.summary", Domain: "revenue",
		Description: "Aggregated paid revenue, refunds, net revenue, order value, and outstanding payments for the selected period.",
		Metrics:     []string{"paid_revenue.current", "net_revenue.current", "gross_order_value.current", "refunds.current", "average_order_value.current", "outstanding_payments.current"},
		Dimensions:  []string{"currency"},
		Periods:     supportedDatasetPeriods, ComparisonSupported: true,
		RequiredPermissions: []string{"finance:read", "advanced_analytics"},
		MaxRows:             1, CacheTTL: 30 * time.Second,
		MetricFormats: map[string]string{
			"paid_revenue.current": "money_minor", "net_revenue.current": "money_minor",
			"gross_order_value.current": "money_minor", "refunds.current": "money_minor",
			"average_order_value.current": "money_minor", "outstanding_payments.current": "money_minor",
		},
		Run: func(r *datasetRunner, p datasetParameters) (any, error) {
			data, err := r.revenue(queryForDataset(r, p))
			if err != nil {
				return nil, err
			}
			return map[string]any{
				"meta": data.Meta, "paid_revenue": data.PaidRevenue, "net_revenue": data.NetRevenue,
				"gross_order_value": data.GrossOrderValue, "refunds": data.Refunds,
				"average_order_value": data.AverageOrderValue, "outstanding_payments": data.OutstandingPayments,
				"net_revenue_formula": data.NetRevenueFormula, "profit_available": data.ProfitAvailable,
				"profit_unavailable_note": data.ProfitUnavailableNote,
			}, nil
		},
	},
	"revenue.trends": {
		Key: "revenue.trends", Domain: "revenue",
		Description: "Daily or grouped revenue series, with previous-period values when comparison is selected.",
		Metrics:     []string{"paid_revenue_minor", "net_revenue_minor", "gross_order_value_minor", "refunded_amount_minor"},
		Dimensions:  []string{"date", "label"}, Periods: supportedDatasetPeriods, ComparisonSupported: true,
		RequiredPermissions: []string{"finance:read", "advanced_analytics"},
		MaxRows:             100, CacheTTL: 30 * time.Second,
		VisualData: map[string]datasetVisualData{
			"time_series":     {XKey: "label", Series: []string{"paid_revenue_minor", "net_revenue_minor", "gross_order_value_minor"}},
			"previous_series": {XKey: "label", Series: []string{"paid_revenue_minor", "net_revenue_minor"}},
		},
		Run: func(r *datasetRunner, p datasetParameters) (any, error) {
			data, err := r.revenue(queryForDataset(r, p))
			if err != nil {
				return nil, err
			}
			return map[string]any{"meta": data.Meta, "time_series": capRows(data.TimeSeries, p.MaxResults), "previous_series": capRows(data.PreviousSeries, p.MaxResults)}, nil
		},
	},
	"revenue.channels": {
		Key: "revenue.channels", Domain: "revenue",
		Description: "Revenue and order aggregates grouped by attributed sales channel.",
		Metrics:     []string{"amount_minor", "count", "share_percent"},
		Dimensions:  []string{"channel"}, Filters: []string{"channel"}, Periods: supportedDatasetPeriods, ComparisonSupported: true,
		RequiredPermissions: []string{"finance:read", "advanced_analytics"},
		MaxRows:             20, CacheTTL: 30 * time.Second,
		VisualData: map[string]datasetVisualData{"by_channel": {XKey: "label", Series: []string{"amount_minor", "count"}}},
		Run: func(r *datasetRunner, p datasetParameters) (any, error) {
			data, err := r.revenue(queryForDataset(r, p))
			if err != nil {
				return nil, err
			}
			rows := filterBreakdown(data.ByChannel, p.Filters["channel"])
			return map[string]any{"meta": data.Meta, "by_channel": capRows(rows, p.MaxResults)}, nil
		},
	},
	"orders.summary": {
		Key: "orders.summary", Domain: "orders",
		Description: "Aggregated order counts, payment success, cancellation, refund, and completion rates.",
		Metrics:     []string{"total_orders.current", "paid_orders.current", "pending_orders.current", "cancelled_orders.current", "fulfilled_orders.current", "completed_orders.current", "payment_success_rate.current", "cancellation_rate.current", "refund_rate.current", "order_completion_rate.current", "average_order_value.current"},
		Dimensions:  []string{"currency"}, Periods: supportedDatasetPeriods, ComparisonSupported: true,
		RequiredPermissions: []string{"finance:read", "advanced_analytics"},
		MaxRows:             1, CacheTTL: 30 * time.Second,
		MetricFormats: map[string]string{
			"total_orders.current": "count", "paid_orders.current": "count", "pending_orders.current": "count",
			"cancelled_orders.current": "count", "fulfilled_orders.current": "count", "completed_orders.current": "count",
			"payment_success_rate.current": "percent", "cancellation_rate.current": "percent", "refund_rate.current": "percent",
			"order_completion_rate.current": "percent", "average_order_value.current": "money_minor",
		},
		Run: func(r *datasetRunner, p datasetParameters) (any, error) {
			data, err := r.orders(queryForDataset(r, p))
			if err != nil {
				return nil, err
			}
			return map[string]any{
				"meta": data.Meta, "total_orders": data.TotalOrders, "paid_orders": data.PaidOrders,
				"pending_orders": data.PendingOrders, "cancelled_orders": data.CancelledOrders,
				"fulfilled_orders": data.FulfilledOrders, "completed_orders": data.CompletedOrders,
				"average_order_value": data.AverageOrderValue, "payment_success_rate": data.PaymentSuccessRate,
				"cancellation_rate": data.CancellationRate, "refund_rate": data.RefundRate,
				"order_completion_rate": data.OrderCompletionRate,
			}, nil
		},
	},
	"orders.trends": {
		Key: "orders.trends", Domain: "orders",
		Description: "Order volume and paid-order trend grouped by the requested reporting granularity.",
		Metrics:     []string{"orders_count", "paid_orders_count", "gross_order_value_minor", "paid_revenue_minor"},
		Dimensions:  []string{"date", "label"}, Periods: supportedDatasetPeriods, ComparisonSupported: true,
		RequiredPermissions: []string{"finance:read", "advanced_analytics"},
		MaxRows:             100, CacheTTL: 30 * time.Second,
		VisualData: map[string]datasetVisualData{
			"time_series": {XKey: "label", Series: []string{"orders_count", "paid_orders_count"}},
		},
		Run: func(r *datasetRunner, p datasetParameters) (any, error) {
			data, err := r.orders(queryForDataset(r, p))
			if err != nil {
				return nil, err
			}
			return map[string]any{"meta": data.Meta, "time_series": capRows(data.TimeSeries, p.MaxResults)}, nil
		},
	},
	"orders.status": {
		Key: "orders.status", Domain: "orders",
		Description: "Order funnel aggregates from placed through payment, fulfillment, and completion.",
		Metrics:     []string{"count", "rate_percent"},
		Dimensions:  []string{"status"}, Filters: []string{"status"}, Periods: supportedDatasetPeriods, ComparisonSupported: true,
		RequiredPermissions: []string{"finance:read", "advanced_analytics"},
		MaxRows:             10, CacheTTL: 30 * time.Second,
		VisualData: map[string]datasetVisualData{"funnel": {XKey: "label", Series: []string{"count", "rate_percent"}}},
		Run: func(r *datasetRunner, p datasetParameters) (any, error) {
			data, err := r.orders(queryForDataset(r, p))
			if err != nil {
				return nil, err
			}
			funnel := data.Funnel
			if filter := strings.TrimSpace(p.Filters["status"]); filter != "" {
				funnel = filterFunnel(funnel, filter)
			}
			return map[string]any{"meta": data.Meta, "funnel": capRows(funnel, p.MaxResults), "by_source": capRows(data.BySource, p.MaxResults)}, nil
		},
	},
	"products.performance": {
		Key: "products.performance", Domain: "products",
		Description: "Top and weakest product sales performance, category aggregates, and stock counts where available.",
		Metrics:     []string{"total_units_sold", "total_product_revenue_minor", "active_products_count", "top3_concentration_percent"},
		Dimensions:  []string{"product", "category"}, Filters: []string{"category"}, Periods: supportedDatasetPeriods, ComparisonSupported: true,
		RequiredPermissions: []string{"finance:read", "advanced_analytics"},
		MaxRows:             8, CacheTTL: 30 * time.Second,
		MetricFormats: map[string]string{
			"total_units_sold": "count", "total_product_revenue_minor": "money_minor",
			"active_products_count": "count", "top3_concentration_percent": "percent",
		},
		VisualData: map[string]datasetVisualData{
			"best_selling":     {XKey: "product_name", Series: []string{"revenue_minor", "units_sold"}},
			"worst_performing": {XKey: "product_name", Series: []string{"revenue_minor", "units_sold"}},
			"categories":       {XKey: "label", Series: []string{"amount_minor", "count"}},
		},
		Run: func(r *datasetRunner, p datasetParameters) (any, error) {
			q := queryForDataset(r, p)
			q.Limit = 8
			data, err := r.products(q)
			if err != nil {
				return nil, err
			}
			best, worst, categories := data.BestSelling, data.WorstPerforming, data.Categories
			if filter := strings.TrimSpace(p.Filters["category"]); filter != "" {
				best = filterProducts(best, filter)
				worst = filterProducts(worst, filter)
				categories = filterBreakdown(categories, filter)
			}
			result := map[string]any{
				"meta": data.Meta, "total_units_sold": data.TotalUnitsSold,
				"total_product_revenue_minor": data.TotalProductRevenue, "active_products_count": data.ActiveProductsCount,
				"top3_concentration_percent": data.Top3ConcentrationPct, "views_available": data.ViewsAvailable,
				"views_unavailable_note": data.ViewsUnavailableNote,
			}
			if p.Dimension == "category" {
				result["categories"] = capRows(categories, p.MaxResults)
			} else {
				result["best_selling"] = capRows(best, p.MaxResults)
				result["worst_performing"] = capRows(worst, p.MaxResults)
			}
			return result, nil
		},
	},
	"customers.growth": {
		Key: "customers.growth", Domain: "customers",
		Description: "Customer acquisition and ordering counts over the selected period, without customer-level records.",
		Metrics:     []string{"total_customers.current", "new_customers.current", "returning_customers.current"},
		Dimensions:  []string{"date", "label"}, Periods: supportedDatasetPeriods, ComparisonSupported: true,
		RequiredPermissions: []string{"finance:read", "advanced_analytics"},
		MaxRows:             100, CacheTTL: 30 * time.Second,
		MetricFormats: map[string]string{"total_customers.current": "count", "new_customers.current": "count", "returning_customers.current": "count"},
		VisualData:    map[string]datasetVisualData{"acquisition_series": {XKey: "label", Series: []string{"new_customers_count", "returning_customers_count"}}},
		Run: func(r *datasetRunner, p datasetParameters) (any, error) {
			data, err := r.customers(queryForDataset(r, p))
			if err != nil {
				return nil, err
			}
			return map[string]any{
				"meta": data.Meta, "total_customers": data.TotalCustomers, "new_customers": data.NewCustomers,
				"returning_customers": data.ReturningCustomers, "acquisition_series": capRows(data.AcquisitionSeries, p.MaxResults),
			}, nil
		},
	},
	"customers.retention": {
		Key: "customers.retention", Domain: "customers",
		Description: "Aggregated repeat-purchase, dormant and high-value counts, customer segments, and cohort retention.",
		Metrics:     []string{"repeat_purchase_rate.current", "dormant_customers", "high_value_customers", "average_customer_spend.current"},
		Dimensions:  []string{"segment", "cohort"}, Filters: []string{"segment"}, Periods: supportedDatasetPeriods, ComparisonSupported: true,
		RequiredPermissions: []string{"finance:read", "advanced_analytics"},
		MaxRows:             24, CacheTTL: 30 * time.Second,
		MetricFormats: map[string]string{
			"repeat_purchase_rate.current": "percent", "dormant_customers": "count",
			"high_value_customers": "count", "average_customer_spend.current": "money_minor",
		},
		VisualData: map[string]datasetVisualData{
			"segments": {XKey: "label", Series: []string{"count", "revenue_minor"}},
			"cohorts":  {XKey: "cohort_month", Series: []string{"cohort_size"}},
		},
		Run: func(r *datasetRunner, p datasetParameters) (any, error) {
			q := queryForDataset(r, p)
			q.Limit = 0
			data, err := r.customers(q)
			if err != nil {
				return nil, err
			}
			segments := data.Segments
			if filter := strings.TrimSpace(p.Filters["segment"]); filter != "" {
				segments = filterSegments(segments, filter)
			}
			result := map[string]any{
				"meta": data.Meta, "repeat_purchase_rate": data.RepeatPurchaseRate,
				"average_customer_spend": data.AvgCustomerSpend, "dormant_customers": data.DormantCustomers,
				"high_value_customers": data.HighValueCustomers,
			}
			if p.Dimension == "cohort" {
				result["cohorts"] = capRows(data.Cohorts, p.MaxResults)
				result["cohorts_available"] = data.CohortsAvailable
				result["cohorts_note"] = data.CohortsNote
			} else {
				result["segments"] = capRows(segments, p.MaxResults)
			}
			return result, nil
		},
	},
	"conversations.overview": {
		Key: "conversations.overview", Domain: "conversations",
		Description: "Aggregated conversation volume, response coverage, attributed orders, conversion, and revenue.",
		Metrics:     []string{"conversations_received.current", "unanswered_conversations.current", "linked_orders.current", "conversion_rate.current", "attributed_paid_revenue.current"},
		Dimensions:  []string{"currency"}, Periods: supportedDatasetPeriods, ComparisonSupported: true,
		RequiredPermissions: []string{"finance:read", "advanced_analytics"},
		MaxRows:             1, CacheTTL: 30 * time.Second,
		MetricFormats: map[string]string{
			"conversations_received.current": "count", "unanswered_conversations.current": "count",
			"linked_orders.current": "count", "conversion_rate.current": "percent",
			"attributed_paid_revenue.current": "money_minor",
		},
		Run: func(r *datasetRunner, p datasetParameters) (any, error) {
			data, err := r.channels(queryForDataset(r, p))
			if err != nil {
				return nil, err
			}
			return map[string]any{
				"meta": data.Meta, "conversations_received": data.ConversationsReceived,
				"unanswered_conversations": data.UnansweredConversations, "needs_human_count": data.NeedsHumanCount,
				"ai_handled_count": data.AIClosedOrHandled, "human_handled_count": data.HumanHandled,
				"linked_orders": data.LinkedOrders, "attributed_paid_revenue": data.AttributedPaidRevenue,
				"conversion_rate": data.ConversionRate, "attribution_note": data.AttributionNote,
			}, nil
		},
	},
	"conversations.channels": {
		Key: "conversations.channels", Domain: "conversations",
		Description: "Conversation volume, unanswered counts, attributed sales, and conversion by channel.",
		Metrics:     []string{"conversations", "unanswered", "attributed_orders", "attributed_paid_revenue_minor", "conversion_rate_percent"},
		Dimensions:  []string{"channel"}, Filters: []string{"channel"}, Periods: supportedDatasetPeriods, ComparisonSupported: true,
		RequiredPermissions: []string{"finance:read", "advanced_analytics"},
		MaxRows:             20, CacheTTL: 30 * time.Second,
		VisualData: map[string]datasetVisualData{"by_channel": {XKey: "channel", Series: []string{"conversations", "attributed_orders", "attributed_paid_revenue_minor"}}},
		Run: func(r *datasetRunner, p datasetParameters) (any, error) {
			data, err := r.channels(queryForDataset(r, p))
			if err != nil {
				return nil, err
			}
			rows := data.ByChannel
			if filter := strings.TrimSpace(p.Filters["channel"]); filter != "" {
				rows = filterChannels(rows, filter)
			}
			return map[string]any{"meta": data.Meta, "by_channel": capRows(rows, p.MaxResults), "attribution_note": data.AttributionNote}, nil
		},
	},
	"payments.performance": {
		Key: "payments.performance", Domain: "payments",
		Description: "Payment success rate, outstanding payments, and revenue/order breakdown by payment method.",
		Metrics:     []string{"payment_success_rate.current", "outstanding_payments.current"},
		Dimensions:  []string{"payment_method"}, Filters: []string{"payment_method"}, Periods: supportedDatasetPeriods, ComparisonSupported: true,
		RequiredPermissions: []string{"finance:read", "advanced_analytics"},
		MaxRows:             20, CacheTTL: 30 * time.Second,
		MetricFormats: map[string]string{"payment_success_rate.current": "percent", "outstanding_payments.current": "money_minor"},
		VisualData:    map[string]datasetVisualData{"by_payment_method": {XKey: "label", Series: []string{"amount_minor", "count"}}},
		Run: func(r *datasetRunner, p datasetParameters) (any, error) {
			q := queryForDataset(r, p)
			revenue, err := r.revenue(q)
			if err != nil {
				return nil, err
			}
			orders, err := r.orders(q)
			if err != nil {
				return nil, err
			}
			methods := filterBreakdown(revenue.ByPaymentMethod, p.Filters["payment_method"])
			return map[string]any{
				"meta": revenue.Meta, "payment_success_rate": orders.PaymentSuccessRate,
				"outstanding_payments": revenue.OutstandingPayments, "by_payment_method": capRows(methods, p.MaxResults),
			}, nil
		},
	},
	"fulfillment.performance": {
		Key: "fulfillment.performance", Domain: "fulfillment",
		Description: "Fulfillment and delivery counts, delivery success rate, delays, and aggregated failure reasons.",
		Metrics:     []string{"awaiting_fulfillment", "pending_deliveries", "delivered_count.current", "failed_deliveries.current", "delivery_success_rate.current", "delayed_deliveries_count"},
		Dimensions:  []string{"reason"}, Filters: []string{"reason"}, Periods: supportedDatasetPeriods, ComparisonSupported: true,
		RequiredPermissions: []string{"finance:read", "advanced_analytics"},
		MaxRows:             20, CacheTTL: 30 * time.Second,
		MetricFormats: map[string]string{
			"awaiting_fulfillment": "count", "pending_deliveries": "count", "delivered_count.current": "count",
			"failed_deliveries.current": "count", "delivery_success_rate.current": "percent", "delayed_deliveries_count": "count",
		},
		VisualData: map[string]datasetVisualData{"failure_reasons": {XKey: "reason", Series: []string{"count"}}},
		Run: func(r *datasetRunner, p datasetParameters) (any, error) {
			data, err := r.operations(queryForDataset(r, p))
			if err != nil {
				return nil, err
			}
			reasons := data.FailureReasons
			if filter := strings.TrimSpace(p.Filters["reason"]); filter != "" {
				reasons = filterIssues(reasons, filter)
			}
			return map[string]any{
				"meta": data.Meta, "awaiting_fulfillment": data.AwaitingFulfillment,
				"fulfilled_orders": data.FulfilledOrders, "pending_deliveries": data.PendingDeliveries,
				"delivered_count": data.DeliveredCount, "failed_deliveries": data.FailedDeliveries,
				"returned_deliveries": data.ReturnedDeliveries, "delivery_success_rate": data.DeliverySuccessRate,
				"delayed_deliveries_count": data.DelayedDeliveriesCount,
				"failure_reasons":          capRows(reasons, p.MaxResults),
			}, nil
		},
	},
}

func datasetDefinitions() []datasetDefinition {
	keys := make([]string, 0, len(datasetRegistry))
	for key := range datasetRegistry {
		keys = append(keys, key)
	}
	sortStrings(keys)
	definitions := make([]datasetDefinition, 0, len(keys))
	for _, key := range keys {
		definitions = append(definitions, datasetRegistry[key])
	}
	return definitions
}

var catalogueCache sync.Map

func datasetCatalogueJSON(maxSelections int) ([]byte, error) {
	if cached, ok := catalogueCache.Load(maxSelections); ok {
		return append([]byte(nil), cached.([]byte)...), nil
	}
	entries := make([]datasetCatalogueEntry, 0, len(datasetRegistry))
	for _, definition := range datasetDefinitions() {
		entries = append(entries, datasetCatalogueEntry{
			Key: definition.Key, Domain: definition.Domain, Description: definition.Description,
			Metrics: definition.Metrics, Dimensions: definition.Dimensions,
			SupportedFilters: definition.Filters, SupportedPeriods: definition.Periods,
			ComparisonSupported: definition.ComparisonSupported,
			RequiredPermissions: definition.RequiredPermissions, MaxResultSize: definition.MaxRows,
			MetricFormats: definition.MetricFormats, CacheTTLSeconds: int(definition.CacheTTL.Seconds()),
			VisualData: definition.VisualData,
		})
	}
	encoded, err := json.Marshal(struct {
		Version       string                  `json:"version"`
		MaxSelections int                     `json:"max_selections"`
		Datasets      []datasetCatalogueEntry `json:"datasets"`
	}{Version: datasetCatalogueVersion, MaxSelections: maxSelections, Datasets: entries})
	if err != nil {
		return nil, err
	}
	actual, _ := catalogueCache.LoadOrStore(maxSelections, encoded)
	return append([]byte(nil), actual.([]byte)...), nil
}

func (s *Service) SetAIAnalystMaxDatasets(limit int) error {
	if limit < 1 || limit > hardMaxDatasets {
		return fmt.Errorf("AI analyst dataset limit must be between 1 and %d", hardMaxDatasets)
	}
	s.maxAIDatasets = limit
	return nil
}

func (s *Service) maxDatasetLimit() int {
	if s.maxAIDatasets < 1 || s.maxAIDatasets > hardMaxDatasets {
		return defaultMaxDatasets
	}
	return s.maxAIDatasets
}

func (r *datasetRunner) revenue(params QueryParams) (*RevenueResponse, error) {
	return memoizedDatasetRead(r, "revenue", params, func() (*RevenueResponse, error) {
		return r.service.Revenue(r.ctx, r.businessID, params)
	})
}

func (r *datasetRunner) orders(params QueryParams) (*OrdersResponse, error) {
	return memoizedDatasetRead(r, "orders", params, func() (*OrdersResponse, error) {
		return r.service.Orders(r.ctx, r.businessID, params)
	})
}

func (r *datasetRunner) products(params QueryParams) (*ProductsResponse, error) {
	return memoizedDatasetRead(r, "products", params, func() (*ProductsResponse, error) {
		return r.service.Products(r.ctx, r.businessID, params)
	})
}

func (r *datasetRunner) customers(params QueryParams) (*CustomersResponse, error) {
	return memoizedDatasetRead(r, "customers", params, func() (*CustomersResponse, error) {
		return r.service.Customers(r.ctx, r.businessID, params)
	})
}

func (r *datasetRunner) channels(params QueryParams) (*ChannelsResponse, error) {
	return memoizedDatasetRead(r, "channels", params, func() (*ChannelsResponse, error) {
		return r.service.Channels(r.ctx, r.businessID, params)
	})
}

func (r *datasetRunner) operations(params QueryParams) (*OperationsResponse, error) {
	return memoizedDatasetRead(r, "operations", params, func() (*OperationsResponse, error) {
		return r.service.Operations(r.ctx, r.businessID, params)
	})
}

func memoizedDatasetRead[T any](runner *datasetRunner, name string, params QueryParams, load func() (T, error)) (T, error) {
	var zero T
	encoded, err := json.Marshal(params)
	if err != nil {
		return zero, fmt.Errorf("encode analytics query parameters: %w", err)
	}
	sum := sha256.Sum256(encoded)
	value, err, _ := runner.memo.Do(name+":"+hex.EncodeToString(sum[:]), func() (any, error) {
		return load()
	})
	if err != nil {
		return zero, err
	}
	result, ok := value.(T)
	if !ok {
		return zero, fmt.Errorf("unexpected result type for analytics dataset %s", name)
	}
	return result, nil
}

func (r *datasetRunner) baseParams() QueryParams {
	return r.requestParams
}

func validateDatasetSelection(selection []datasetSelection, max int) error {
	if len(selection) == 0 {
		return fmt.Errorf("at least one dataset must be selected")
	}
	if len(selection) > max {
		return fmt.Errorf("selection exceeds the maximum of %d datasets", max)
	}
	seen := make(map[string]struct{}, len(selection))
	for _, item := range selection {
		definition, ok := datasetRegistry[item.Key]
		if !ok {
			return fmt.Errorf("unknown dataset key %q", item.Key)
		}
		if _, ok := seen[item.Key]; ok {
			return fmt.Errorf("dataset %q was selected more than once", item.Key)
		}
		seen[item.Key] = struct{}{}
		parameters := item.Parameters
		if parameters.Period == "" {
			parameters.Period = "request_period"
		}
		if !containsString(definition.Periods, parameters.Period) {
			return fmt.Errorf("unsupported reporting period %q for %s", parameters.Period, item.Key)
		}
		if parameters.Comparison == "" {
			parameters.Comparison = "none"
		}
		if parameters.Comparison != "none" && parameters.Comparison != "previous_period" {
			return fmt.Errorf("unsupported comparison %q for %s", parameters.Comparison, item.Key)
		}
		if parameters.Comparison == "previous_period" && !definition.ComparisonSupported {
			return fmt.Errorf("comparison is not supported for %s", item.Key)
		}
		if parameters.Dimension != "" && !containsString(definition.Dimensions, parameters.Dimension) {
			return fmt.Errorf("unsupported dimension %q for %s", parameters.Dimension, item.Key)
		}
		for key, value := range parameters.Filters {
			if !containsString(definition.Filters, key) {
				return fmt.Errorf("unsupported filter %q for %s", key, item.Key)
			}
			if strings.TrimSpace(value) == "" || len(value) > 100 {
				return fmt.Errorf("invalid value for filter %q on %s", key, item.Key)
			}
		}
		if parameters.MaxResults < 0 || parameters.MaxResults > definition.MaxRows {
			return fmt.Errorf("max_results must be between 0 and %d for %s", definition.MaxRows, item.Key)
		}
	}
	return nil
}

func normalizeDatasetSelection(selection []datasetSelection, request QueryParams) {
	for i := range selection {
		if selection[i].Parameters.Period == "" {
			selection[i].Parameters.Period = "request_period"
		}
		if selection[i].Parameters.Comparison == "" {
			if request.Compare {
				selection[i].Parameters.Comparison = "previous_period"
			} else {
				selection[i].Parameters.Comparison = "none"
			}
		}
		if selection[i].Parameters.MaxResults == 0 {
			selection[i].Parameters.MaxResults = datasetRegistry[selection[i].Key].MaxRows
		}
		if selection[i].Parameters.Dimension == "" && len(datasetRegistry[selection[i].Key].Dimensions) > 0 {
			selection[i].Parameters.Dimension = datasetRegistry[selection[i].Key].Dimensions[0]
		}
	}
}

func deterministicDatasetSelection(question string, params QueryParams, max int) ([]datasetSelection, bool) {
	lower := strings.ToLower(question)
	if !isAnalyticsQuestion(lower) {
		return nil, false
	}

	keys := make([]string, 0, max)
	add := func(key string) {
		for _, existing := range keys {
			if existing == key {
				return
			}
		}
		if len(keys) < max {
			keys = append(keys, key)
		}
	}
	has := func(words ...string) bool {
		for _, word := range words {
			if strings.Contains(lower, word) {
				return true
			}
		}
		return false
	}
	if has("revenue", "sales", "income", "money", "profit", "refund") {
		add("revenue.summary")
		if has("trend", "change", "over time", "compare", "comparison", "growth") {
			add("revenue.trends")
		}
		if has("channel", "source", "where") {
			add("revenue.channels")
		}
	}
	if has("order", "orders", "checkout", "conversion", "cancel") {
		add("orders.summary")
		if has("trend", "change", "over time", "when", "busy", "compare") {
			add("orders.trends")
		}
		if has("status", "stuck", "funnel", "fulfill", "cancel") {
			add("orders.status")
		}
	}
	if has("product", "products", "sku", "best-selling", "best selling", "stock", "inventory") {
		add("products.performance")
	}
	if has("customer", "customers", "buyer", "buyers", "retention", "repeat", "dormant") {
		if has("retention", "repeat", "dormant", "stopped purchasing", "inactive") {
			add("customers.retention")
		} else {
			add("customers.growth")
		}
	}
	if has("conversation", "conversations", "chat", "inbox", "whatsapp") {
		add("conversations.overview")
		if has("channel", "channels") {
			add("conversations.channels")
		}
	}
	if has("channel", "channels") {
		add("revenue.channels")
		add("conversations.channels")
	}
	if has("payment", "payments", "unpaid", "outstanding", "refund") {
		add("payments.performance")
	}
	if has("delivery", "deliveries", "fulfillment", "fulfilment", "shipping", "dispatch") {
		add("fulfillment.performance")
	}
	if len(keys) == 0 {
		keys = append(keys, "revenue.summary", "orders.summary", "products.performance")
	}

	selection := make([]datasetSelection, 0, len(keys))
	comparison := "none"
	if params.Compare || has("change", "compare", "comparison", "trend", "growth", "increased", "decreased") {
		comparison = "previous_period"
	}
	for _, key := range keys {
		selection = append(selection, datasetSelection{
			Key: key, Reason: "Selected by deterministic analytics routing.",
			Parameters: datasetParameters{Period: "request_period", Comparison: comparison},
		})
	}
	return selection, true
}

func isAnalyticsQuestion(question string) bool {
	for _, word := range []string{
		"revenue", "sales", "income", "money", "profit", "order", "product", "sku", "stock", "inventory",
		"customer", "buyer", "retention", "repeat", "dormant", "conversation", "chat", "inbox", "whatsapp",
		"payment", "refund", "delivery", "fulfillment", "fulfilment", "shipping", "channel", "campaign",
		"analytics", "performance", "growth", "trend", "metrics", "focus", "briefing",
	} {
		if strings.Contains(question, word) {
			return true
		}
	}
	for _, phrase := range []string{
		"how is my business", "how is the business", "how is my store", "how is the store",
		"how is my shop", "how did my business", "how did the business", "how did my store",
		"my business doing", "the business doing", "my store doing",
		"executive summary", "executive briefing", "what should i prioritize",
		"what should i focus", "what should we focus", "what changed in my business",
		"how has my business", "how are my sales",
	} {
		if strings.Contains(question, phrase) {
			return true
		}
	}
	return false
}

func (s *Service) retrieveDatasets(ctx context.Context, businessID uuid.UUID, request QueryParams, timezone string, selection []datasetSelection) ([]AIDataset, []string) {
	normalizeDatasetSelection(selection, request)
	memo := &singleflight.Group{}
	type outcome struct {
		dataset AIDataset
		err     error
	}
	outcomes := make([]outcome, len(selection))
	var wait sync.WaitGroup
	semaphore := make(chan struct{}, min(len(selection), s.maxDatasetLimit()))
	for index, selected := range selection {
		index, selected := index, selected
		wait.Add(1)
		go func() {
			defer wait.Done()
			select {
			case semaphore <- struct{}{}:
			case <-ctx.Done():
				outcomes[index].err = ctx.Err()
				return
			}
			defer func() { <-semaphore }()
			execCtx, cancel := context.WithTimeout(ctx, datasetTimeout)
			defer cancel()
			outcomes[index].dataset, outcomes[index].err = s.retrieveDataset(
				execCtx, businessID, request, timezone, selected, memo,
			)
		}()
	}
	wait.Wait()

	datasets := make([]AIDataset, 0, len(selection))
	limitations := make([]string, 0)
	totalBytes := 0
	for index, outcome := range outcomes {
		selected := selection[index]
		if outcome.err != nil {
			limitations = append(limitations, fmt.Sprintf("Dataset %s could not be retrieved: %s", selected.Key, outcome.err.Error()))
			continue
		}
		size := len(outcome.dataset.Data)
		if totalBytes+size > maxInvestigationBytes {
			limitations = append(limitations, fmt.Sprintf("Dataset %s was omitted because the investigation data budget was reached.", selected.Key))
			continue
		}
		totalBytes += size
		datasets = append(datasets, outcome.dataset)
		if !datasetHasNonzeroMeasurement(outcome.dataset.Data) {
			limitations = append(limitations, fmt.Sprintf("Dataset %s contains no non-zero measurements for the selected reporting period.", selected.Key))
		}
	}
	return datasets, limitations
}

func (s *Service) retrieveDataset(
	ctx context.Context,
	businessID uuid.UUID,
	request QueryParams,
	timezone string,
	selected datasetSelection,
	memo *singleflight.Group,
) (AIDataset, error) {
	definition, ok := datasetRegistry[selected.Key]
	if !ok {
		return AIDataset{}, fmt.Errorf("unknown dataset key %q", selected.Key)
	}
	query := queryForDataset(&datasetRunner{requestParams: request}, selected.Parameters)
	cacheKeyPayload, err := json.Marshal(struct {
		Version    string
		BusinessID uuid.UUID
		Key        string
		Query      QueryParams
		Timezone   string
		Parameters datasetParameters
	}{datasetCatalogueVersion, businessID, selected.Key, query, timezone, selected.Parameters})
	if err != nil {
		return AIDataset{}, fmt.Errorf("encode dataset cache key: %w", err)
	}
	cacheHash := sha256.Sum256(cacheKeyPayload)
	cacheKey := "analytics:ai-dataset:" + hex.EncodeToString(cacheHash[:])
	load := func(loadCtx context.Context) (datasetCacheEntry, bool, error) {
		runner := &datasetRunner{ctx: loadCtx, service: s, businessID: businessID, requestParams: request, memo: memo}
		data, err := definition.Run(runner, selected.Parameters)
		if err != nil {
			return datasetCacheEntry{}, false, err
		}
		encoded, err := json.Marshal(data)
		if err != nil {
			return datasetCacheEntry{}, false, fmt.Errorf("encode dataset %s: %w", selected.Key, err)
		}
		if len(encoded) > maxDatasetBytes {
			return datasetCacheEntry{}, false, fmt.Errorf("dataset %s exceeded its %d-byte result limit", selected.Key, maxDatasetBytes)
		}
		return datasetCacheEntry{Data: encoded}, true, nil
	}
	var entry datasetCacheEntry
	if s.cache != nil {
		entry, err = cache.Load(ctx, s.cache, cacheKey, func(datasetCacheEntry) time.Duration {
			return definition.CacheTTL
		}, load)
	} else {
		entry, _, err = load(ctx)
	}
	if err != nil {
		return AIDataset{}, err
	}
	currency := strings.ToUpper(strings.TrimSpace(request.Currency))
	if currency == "" {
		currency = dataCurrency(entry.Data)
	}
	return AIDataset{
		Ref: "dataset_" + strings.ReplaceAll(selected.Key, ".", "_"), Key: selected.Key,
		Domain: definition.Domain, Description: definition.Description, Reason: selected.Reason, Currency: currency,
		Metrics: append([]string(nil), definition.Metrics...), Data: entry.Data,
	}, nil
}

func dataCurrency(data json.RawMessage) string {
	var decoded struct {
		Meta PeriodMeta `json:"meta"`
	}
	if err := json.Unmarshal(data, &decoded); err != nil {
		return ""
	}
	return decoded.Meta.Currency
}

func datasetHasNonzeroMeasurement(data json.RawMessage) bool {
	var decoded map[string]any
	if err := json.Unmarshal(data, &decoded); err != nil {
		return true
	}
	var visit func(any) bool
	visit = func(value any) bool {
		switch typed := value.(type) {
		case map[string]any:
			for key, child := range typed {
				if key != "meta" && visit(child) {
					return true
				}
			}
		case []any:
			for _, child := range typed {
				if visit(child) {
					return true
				}
			}
		case float64:
			return typed != 0
		}
		return false
	}
	return visit(decoded)
}

func queryForDataset(runner *datasetRunner, parameters datasetParameters) QueryParams {
	query := runner.baseParams()
	if parameters.Period != "" && parameters.Period != "request_period" {
		query.Range, query.From, query.To = parameters.Period, "", ""
	}
	query.Compare = parameters.Comparison == "previous_period"
	return query
}

func filterBreakdown(rows []BreakdownRow, value string) []BreakdownRow {
	if strings.TrimSpace(value) == "" {
		return rows
	}
	filtered := make([]BreakdownRow, 0)
	for _, row := range rows {
		if strings.EqualFold(row.Key, value) || strings.EqualFold(row.Label, value) {
			filtered = append(filtered, row)
		}
	}
	return filtered
}

func filterFunnel(rows []FunnelStep, value string) []FunnelStep {
	filtered := make([]FunnelStep, 0)
	for _, row := range rows {
		if strings.EqualFold(row.Key, value) || strings.EqualFold(row.Label, value) {
			filtered = append(filtered, row)
		}
	}
	return filtered
}

func filterProducts(rows []ProductPerformanceRow, value string) []ProductPerformanceRow {
	filtered := make([]ProductPerformanceRow, 0)
	for _, row := range rows {
		if strings.EqualFold(row.CategoryName, value) {
			filtered = append(filtered, row)
		}
	}
	return filtered
}

func filterSegments(rows []CustomerSegmentSummary, value string) []CustomerSegmentSummary {
	filtered := make([]CustomerSegmentSummary, 0)
	for _, row := range rows {
		if strings.EqualFold(row.Key, value) || strings.EqualFold(row.Label, value) {
			filtered = append(filtered, row)
		}
	}
	return filtered
}

func filterChannels(rows []ChannelComparisonRow, value string) []ChannelComparisonRow {
	filtered := make([]ChannelComparisonRow, 0)
	for _, row := range rows {
		if strings.EqualFold(row.Channel, value) {
			filtered = append(filtered, row)
		}
	}
	return filtered
}

func filterIssues(rows []IssueBreakdown, value string) []IssueBreakdown {
	filtered := make([]IssueBreakdown, 0)
	for _, row := range rows {
		if strings.EqualFold(row.Reason, value) {
			filtered = append(filtered, row)
		}
	}
	return filtered
}

func capRows[T any](rows []T, limit int) []T {
	if limit > 0 && len(rows) > limit {
		return rows[:limit]
	}
	return rows
}

func containsString(values []string, target string) bool {
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}

func sortStrings(values []string) {
	for i := 1; i < len(values); i++ {
		for j := i; j > 0 && values[j] < values[j-1]; j-- {
			values[j], values[j-1] = values[j-1], values[j]
		}
	}
}

func sortedKeys[T any](values map[string]T) []string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sortStrings(keys)
	return keys
}
