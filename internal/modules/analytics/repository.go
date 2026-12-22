package analytics

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/kuipid01/bizup/internal/database/models"
)

type Repository struct {
	db *gorm.DB
}

func NewRepository(db *gorm.DB) *Repository {
	return &Repository{db: db}
}

func (r *Repository) DB() *gorm.DB { return r.db }

type BusinessProfile struct {
	ID           uuid.UUID
	Name         string
	BusinessType string
	Country      string
	Currency     string
	Metadata     []byte
	LogoURL      string
	PrimaryColor string
	AccentColor  string
}

func (r *Repository) GetBusinessProfile(ctx context.Context, businessID uuid.UUID) (*BusinessProfile, error) {
	var row struct {
		ID           uuid.UUID
		Name         string
		BusinessType string
		Country      string
		Currency     string
		Metadata     []byte
	}
	err := r.db.WithContext(ctx).
		Table("businesses").
		Select("id, name, business_type, country, currency, metadata").
		Where("id = ? AND deleted_at IS NULL", businessID).
		Take(&row).Error
	if err != nil {
		return nil, err
	}
	profile := &BusinessProfile{
		ID:           row.ID,
		Name:         row.Name,
		BusinessType: row.BusinessType,
		Country:      row.Country,
		Currency:     strings.ToUpper(strings.TrimSpace(row.Currency)),
		Metadata:     row.Metadata,
		PrimaryColor: "#0B7A3B",
		AccentColor:  "#0B7A3B",
	}
	if profile.Currency == "" {
		profile.Currency = "NGN"
	}
	var emailSettings struct {
		LogoURL      string
		PrimaryColor string
		AccentColor  string
	}
	if err := r.db.WithContext(ctx).
		Table("business_email_settings").
		Select("logo_url, primary_color, accent_color").
		Where("business_id = ?", businessID).
		Take(&emailSettings).Error; err == nil {
		profile.LogoURL = emailSettings.LogoURL
		if strings.TrimSpace(emailSettings.PrimaryColor) != "" {
			profile.PrimaryColor = emailSettings.PrimaryColor
		}
		if strings.TrimSpace(emailSettings.AccentColor) != "" {
			profile.AccentColor = emailSettings.AccentColor
		}
	}
	return profile, nil
}

func (r *Repository) AvailableCurrencies(ctx context.Context, businessID uuid.UUID, defaultCurrency string) ([]string, error) {
	var currencies []string
	err := r.db.WithContext(ctx).
		Table("orders").
		Select("DISTINCT UPPER(currency)").
		Where("business_id = ? AND currency <> ''", businessID).
		Order("UPPER(currency) ASC").
		Pluck("UPPER(currency)", &currencies).Error
	if err != nil {
		return nil, fmt.Errorf("list order currencies: %w", err)
	}
	seen := map[string]bool{}
	out := make([]string, 0, len(currencies)+1)
	if defaultCurrency != "" {
		seen[defaultCurrency] = true
		out = append(out, defaultCurrency)
	}
	for _, c := range currencies {
		c = strings.ToUpper(strings.TrimSpace(c))
		if c != "" && !seen[c] {
			seen[c] = true
			out = append(out, c)
		}
	}
	return out, nil
}

type orderWindowTotals struct {
	TotalOrders        int64
	GrossOrderValue    int64
	PaidOrders         int64
	PaidRevenue        int64
	PendingOrders      int64
	OutstandingMinor   int64
	CancelledOrders    int64
	RefundedOrders     int64
	RefundedAmount     int64
	FulfilledOrders    int64
	CompletedOrders    int64
	DiscountMinor      int64
	DeliveryFeeMinor   int64
	TaxMinor           int64
	ItemsSold          int64
	PaidSuccessAttempt int64
	NonCancelledOrders int64
}

func (r *Repository) OrderWindowTotals(ctx context.Context, businessID uuid.UUID, currency string, startUTC, endUTC time.Time) (orderWindowTotals, error) {
	var out orderWindowTotals
	err := r.db.WithContext(ctx).Raw(`
		SELECT
			COUNT(*) FILTER (WHERE created_at >= ? AND created_at < ?) AS total_orders,
			COALESCE(SUM(total) FILTER (WHERE created_at >= ? AND created_at < ? AND order_status <> 'cancelled'), 0) AS gross_order_value,
			COUNT(*) FILTER (WHERE payment_status = 'paid' AND order_status <> 'cancelled' AND COALESCE(paid_at, created_at) >= ? AND COALESCE(paid_at, created_at) < ?) AS paid_orders,
			COALESCE(SUM(total) FILTER (WHERE payment_status = 'paid' AND order_status <> 'cancelled' AND COALESCE(paid_at, created_at) >= ? AND COALESCE(paid_at, created_at) < ?), 0) AS paid_revenue,
			COUNT(*) FILTER (WHERE created_at >= ? AND created_at < ? AND payment_status = 'pending' AND order_status <> 'cancelled') AS pending_orders,
			COALESCE(SUM(total) FILTER (WHERE created_at >= ? AND created_at < ? AND payment_status = 'pending' AND order_status <> 'cancelled'), 0) AS outstanding_minor,
			COUNT(*) FILTER (WHERE created_at >= ? AND created_at < ? AND order_status = 'cancelled') AS cancelled_orders,
			COUNT(*) FILTER (WHERE payment_status = 'refunded' AND COALESCE(refunded_at, updated_at) >= ? AND COALESCE(refunded_at, updated_at) < ?) AS refunded_orders,
			COALESCE(SUM(CASE WHEN refunded_amount_minor > 0 THEN refunded_amount_minor ELSE total END) FILTER (WHERE payment_status = 'refunded' AND COALESCE(refunded_at, updated_at) >= ? AND COALESCE(refunded_at, updated_at) < ?), 0) AS refunded_amount,
			COUNT(*) FILTER (WHERE created_at >= ? AND created_at < ? AND fulfillment_status = 'fulfilled') AS fulfilled_orders,
			COUNT(*) FILTER (WHERE created_at >= ? AND created_at < ? AND order_status = 'completed') AS completed_orders,
			COALESCE(SUM(discount) FILTER (WHERE created_at >= ? AND created_at < ? AND order_status <> 'cancelled'), 0) AS discount_minor,
			COALESCE(SUM(delivery_fee) FILTER (WHERE payment_status = 'paid' AND order_status <> 'cancelled' AND COALESCE(paid_at, created_at) >= ? AND COALESCE(paid_at, created_at) < ?), 0) AS delivery_fee_minor,
			COALESCE(SUM(tax) FILTER (WHERE payment_status = 'paid' AND order_status <> 'cancelled' AND COALESCE(paid_at, created_at) >= ? AND COALESCE(paid_at, created_at) < ?), 0) AS tax_minor,
			COUNT(*) FILTER (WHERE created_at >= ? AND created_at < ? AND order_status <> 'cancelled' AND payment_status IN ('paid', 'refunded')) AS paid_success_attempt,
			COUNT(*) FILTER (WHERE created_at >= ? AND created_at < ? AND order_status <> 'cancelled') AS non_cancelled_orders
		FROM orders
		WHERE business_id = ? AND UPPER(currency) = UPPER(?)
	`,
		startUTC, endUTC,
		startUTC, endUTC,
		startUTC, endUTC,
		startUTC, endUTC,
		startUTC, endUTC,
		startUTC, endUTC,
		startUTC, endUTC,
		startUTC, endUTC,
		startUTC, endUTC,
		startUTC, endUTC,
		startUTC, endUTC,
		startUTC, endUTC,
		startUTC, endUTC,
		startUTC, endUTC,
		startUTC, endUTC,
		startUTC, endUTC,
		businessID, currency,
	).Scan(&out).Error
	if err != nil {
		return out, fmt.Errorf("query order window totals: %w", err)
	}

	var itemsSold int64
	err = r.db.WithContext(ctx).Raw(`
		SELECT COALESCE(SUM(oi.quantity), 0)
		FROM order_items oi
		JOIN orders o ON o.id = oi.order_id
		WHERE o.business_id = ? AND UPPER(o.currency) = UPPER(?)
		  AND o.order_status <> 'cancelled'
		  AND o.created_at >= ? AND o.created_at < ?
	`, businessID, currency, startUTC, endUTC).Scan(&itemsSold).Error
	if err != nil {
		return out, fmt.Errorf("query items sold: %w", err)
	}
	out.ItemsSold = itemsSold
	return out, nil
}

func (r *Repository) OrderTimeSeries(ctx context.Context, businessID uuid.UUID, currency, tz, granularity string, startUTC, endUTC time.Time) ([]TimeSeriesPoint, error) {
	truncUnit := "day"
	switch granularity {
	case "week":
		truncUnit = "week"
	case "month":
		truncUnit = "month"
	case "quarter":
		truncUnit = "quarter"
	case "year":
		truncUnit = "year"
	}

	var rows []struct {
		Bucket             time.Time
		GrossOrderValue    int64
		PaidRevenue        int64
		RefundedAmount     int64
		Orders             int64
		PaidOrders         int64
		Conversations      int64
		ConversationOrders int64
		NewCustomers       int64
		ReturningCustomers int64
	}

	// Build a complete series of calendar buckets in the business timezone so
	// charts never have missing zero-value gaps.
	err := r.db.WithContext(ctx).Raw(`
		WITH bounds AS (
			SELECT
				date_trunc(?, (?::timestamptz AT TIME ZONE ?)) AS start_local,
				date_trunc(?, ((?::timestamptz - interval '1 microsecond') AT TIME ZONE ?)) AS end_local
		),
		buckets AS (
			SELECT generate_series(start_local, end_local, ('1 ' || ?)::interval) AS bucket_local
			FROM bounds
		),
		order_agg AS (
			SELECT
				date_trunc(?, created_at AT TIME ZONE ?) AS b,
				COUNT(*) AS orders,
				COALESCE(SUM(total) FILTER (WHERE order_status <> 'cancelled'), 0) AS gross_order_value,
				COUNT(*) FILTER (WHERE conversation_id IS NOT NULL AND order_status <> 'cancelled') AS conversation_orders
			FROM orders
			WHERE business_id = ? AND UPPER(currency) = UPPER(?)
			  AND created_at >= ? AND created_at < ?
			GROUP BY 1
		),
		paid_agg AS (
			SELECT
				date_trunc(?, COALESCE(paid_at, created_at) AT TIME ZONE ?) AS b,
				COUNT(*) AS paid_orders,
				COALESCE(SUM(total), 0) AS paid_revenue
			FROM orders
			WHERE business_id = ? AND UPPER(currency) = UPPER(?)
			  AND payment_status = 'paid' AND order_status <> 'cancelled'
			  AND COALESCE(paid_at, created_at) >= ? AND COALESCE(paid_at, created_at) < ?
			GROUP BY 1
		),
		refund_agg AS (
			SELECT
				date_trunc(?, COALESCE(refunded_at, updated_at) AT TIME ZONE ?) AS b,
				COALESCE(SUM(CASE WHEN refunded_amount_minor > 0 THEN refunded_amount_minor ELSE total END), 0) AS refunded_amount
			FROM orders
			WHERE business_id = ? AND UPPER(currency) = UPPER(?)
			  AND payment_status = 'refunded'
			  AND COALESCE(refunded_at, updated_at) >= ? AND COALESCE(refunded_at, updated_at) < ?
			GROUP BY 1
		),
		conv_agg AS (
			SELECT
				date_trunc(?, created_at AT TIME ZONE ?) AS b,
				COUNT(*) AS conversations
			FROM conversations
			WHERE business_id = ? AND created_at >= ? AND created_at < ?
			GROUP BY 1
		),
		customer_first AS (
			SELECT customer_id, MIN(created_at) AS first_at
			FROM orders
			WHERE business_id = ? AND UPPER(currency) = UPPER(?) AND order_status <> 'cancelled' AND customer_id IS NOT NULL
			GROUP BY customer_id
		),
		cust_agg AS (
			SELECT
				date_trunc(?, o.created_at AT TIME ZONE ?) AS b,
				COUNT(DISTINCT o.customer_id) FILTER (WHERE cf.first_at >= ? AND cf.first_at < ? AND date_trunc(?, cf.first_at AT TIME ZONE ?) = date_trunc(?, o.created_at AT TIME ZONE ?)) AS new_customers,
				COUNT(DISTINCT o.customer_id) FILTER (WHERE cf.first_at < date_trunc(?, o.created_at AT TIME ZONE ?) AT TIME ZONE ?) AS returning_customers
			FROM orders o
			JOIN customer_first cf ON cf.customer_id = o.customer_id
			WHERE o.business_id = ? AND UPPER(o.currency) = UPPER(?)
			  AND o.order_status <> 'cancelled' AND o.customer_id IS NOT NULL
			  AND o.created_at >= ? AND o.created_at < ?
			GROUP BY 1
		)
		SELECT
			buckets.bucket_local AS bucket,
			COALESCE(oa.gross_order_value, 0) AS gross_order_value,
			COALESCE(pa.paid_revenue, 0) AS paid_revenue,
			COALESCE(ra.refunded_amount, 0) AS refunded_amount,
			COALESCE(oa.orders, 0) AS orders,
			COALESCE(pa.paid_orders, 0) AS paid_orders,
			COALESCE(ca.conversations, 0) AS conversations,
			COALESCE(oa.conversation_orders, 0) AS conversation_orders,
			COALESCE(cua.new_customers, 0) AS new_customers,
			COALESCE(cua.returning_customers, 0) AS returning_customers
		FROM buckets
		LEFT JOIN order_agg oa ON oa.b = buckets.bucket_local
		LEFT JOIN paid_agg pa ON pa.b = buckets.bucket_local
		LEFT JOIN refund_agg ra ON ra.b = buckets.bucket_local
		LEFT JOIN conv_agg ca ON ca.b = buckets.bucket_local
		LEFT JOIN cust_agg cua ON cua.b = buckets.bucket_local
		ORDER BY buckets.bucket_local ASC
	`,
		truncUnit, startUTC, tz,
		truncUnit, endUTC, tz,
		truncUnit,
		truncUnit, tz, businessID, currency, startUTC, endUTC,
		truncUnit, tz, businessID, currency, startUTC, endUTC,
		truncUnit, tz, businessID, currency, startUTC, endUTC,
		truncUnit, tz, businessID, startUTC, endUTC,
		businessID, currency,
		truncUnit, tz, startUTC, endUTC, truncUnit, tz, truncUnit, tz,
		truncUnit, tz, tz,
		businessID, currency, startUTC, endUTC,
	).Scan(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("query order time series: %w", err)
	}

	out := make([]TimeSeriesPoint, 0, len(rows))
	for _, row := range rows {
		label := row.Bucket.Format("Jan 2")
		switch truncUnit {
		case "week":
			label = "Wk " + row.Bucket.Format("Jan 2")
		case "month":
			label = row.Bucket.Format("Jan 2006")
		case "quarter":
			q := (int(row.Bucket.Month())-1)/3 + 1
			label = fmt.Sprintf("Q%d %d", q, row.Bucket.Year())
		case "year":
			label = row.Bucket.Format("2006")
		}
		out = append(out, TimeSeriesPoint{
			Bucket:             row.Bucket.Format("2006-01-02"),
			Label:              label,
			GrossOrderValue:    row.GrossOrderValue,
			PaidRevenue:        row.PaidRevenue,
			RefundedAmount:     row.RefundedAmount,
			NetRevenue:         row.PaidRevenue - row.RefundedAmount,
			Orders:             row.Orders,
			PaidOrders:         row.PaidOrders,
			Conversations:      row.Conversations,
			ConversationOrders: row.ConversationOrders,
			NewCustomers:       row.NewCustomers,
			ReturningCustomers: row.ReturningCustomers,
		})
	}
	return out, nil
}

func (r *Repository) RevenueByPaymentMethod(ctx context.Context, businessID uuid.UUID, currency string, startUTC, endUTC time.Time) ([]BreakdownRow, error) {
	var rows []struct {
		Key         string
		AmountMinor int64
		Count       int64
	}
	err := r.db.WithContext(ctx).Raw(`
		SELECT
			COALESCE(NULLIF(LOWER(TRIM(payment_method)), ''), 'unspecified') AS key,
			COALESCE(SUM(total), 0) AS amount_minor,
			COUNT(*) AS count
		FROM orders
		WHERE business_id = ? AND UPPER(currency) = UPPER(?)
		  AND payment_status = 'paid' AND order_status <> 'cancelled'
		  AND COALESCE(paid_at, created_at) >= ? AND COALESCE(paid_at, created_at) < ?
		GROUP BY 1
		ORDER BY amount_minor DESC
	`, businessID, currency, startUTC, endUTC).Scan(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("revenue by payment method: %w", err)
	}
	return buildBreakdown(rows, paymentMethodLabel), nil
}

func (r *Repository) RevenueByChannel(ctx context.Context, businessID uuid.UUID, currency string, startUTC, endUTC time.Time) ([]BreakdownRow, error) {
	var rows []struct {
		Key         string
		AmountMinor int64
		Count       int64
	}
	err := r.db.WithContext(ctx).Raw(`
		SELECT
			COALESCE(NULLIF(LOWER(TRIM(source)), ''), 'manual') AS key,
			COALESCE(SUM(total), 0) AS amount_minor,
			COUNT(*) AS count
		FROM orders
		WHERE business_id = ? AND UPPER(currency) = UPPER(?)
		  AND payment_status = 'paid' AND order_status <> 'cancelled'
		  AND COALESCE(paid_at, created_at) >= ? AND COALESCE(paid_at, created_at) < ?
		GROUP BY 1
		ORDER BY amount_minor DESC
	`, businessID, currency, startUTC, endUTC).Scan(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("revenue by channel: %w", err)
	}
	return buildBreakdown(rows, sourceLabel), nil
}

func (r *Repository) OrdersBySource(ctx context.Context, businessID uuid.UUID, currency string, startUTC, endUTC time.Time) ([]BreakdownRow, error) {
	var rows []struct {
		Key         string
		AmountMinor int64
		Count       int64
	}
	err := r.db.WithContext(ctx).Raw(`
		SELECT
			COALESCE(NULLIF(LOWER(TRIM(source)), ''), 'manual') AS key,
			COALESCE(SUM(total) FILTER (WHERE order_status <> 'cancelled'), 0) AS amount_minor,
			COUNT(*) AS count
		FROM orders
		WHERE business_id = ? AND UPPER(currency) = UPPER(?)
		  AND created_at >= ? AND created_at < ?
		GROUP BY 1
		ORDER BY count DESC
	`, businessID, currency, startUTC, endUTC).Scan(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("orders by source: %w", err)
	}
	return buildBreakdownByCount(rows, sourceLabel), nil
}

func (r *Repository) OrdersHeatmap(ctx context.Context, businessID uuid.UUID, currency, tz string, startUTC, endUTC time.Time) ([]HeatmapCell, []BreakdownRow, []BreakdownRow, error) {
	var cells []HeatmapCell
	err := r.db.WithContext(ctx).Raw(`
		SELECT
			EXTRACT(DOW FROM (created_at AT TIME ZONE ?))::int AS weekday,
			EXTRACT(HOUR FROM (created_at AT TIME ZONE ?))::int AS hour,
			COUNT(*) AS orders,
			COALESCE(SUM(total) FILTER (WHERE payment_status = 'paid' AND order_status <> 'cancelled'), 0) AS revenue
		FROM orders
		WHERE business_id = ? AND UPPER(currency) = UPPER(?)
		  AND order_status <> 'cancelled'
		  AND created_at >= ? AND created_at < ?
		GROUP BY 1, 2
		ORDER BY 1, 2
	`, tz, tz, businessID, currency, startUTC, endUTC).Scan(&cells).Error
	if err != nil {
		return nil, nil, nil, fmt.Errorf("orders heatmap: %w", err)
	}

	weekdayNames := []string{"Sunday", "Monday", "Tuesday", "Wednesday", "Thursday", "Friday", "Saturday"}
	weekdayCounts := make([]int64, 7)
	weekdayRev := make([]int64, 7)
	hourCounts := make([]int64, 24)
	hourRev := make([]int64, 24)
	var totalOrders int64
	for _, cell := range cells {
		if cell.Weekday >= 0 && cell.Weekday < 7 {
			weekdayCounts[cell.Weekday] += cell.Orders
			weekdayRev[cell.Weekday] += cell.Revenue
		}
		if cell.Hour >= 0 && cell.Hour < 24 {
			hourCounts[cell.Hour] += cell.Orders
			hourRev[cell.Hour] += cell.Revenue
		}
		totalOrders += cell.Orders
	}

	byWeekday := make([]BreakdownRow, 0, 7)
	for i := 0; i < 7; i++ {
		byWeekday = append(byWeekday, BreakdownRow{
			Key:         fmt.Sprintf("%d", i),
			Label:       weekdayNames[i],
			Count:       weekdayCounts[i],
			AmountMinor: weekdayRev[i],
			SharePct:    safePercent(weekdayCounts[i], totalOrders),
		})
	}
	byHour := make([]BreakdownRow, 0, 24)
	for h := 0; h < 24; h++ {
		byHour = append(byHour, BreakdownRow{
			Key:         fmt.Sprintf("%02d", h),
			Label:       fmt.Sprintf("%02d:00", h),
			Count:       hourCounts[h],
			AmountMinor: hourRev[h],
			SharePct:    safePercent(hourCounts[h], totalOrders),
		})
	}
	return cells, byWeekday, byHour, nil
}

// ── Product Intelligence Queries ─────────────────────────────────────────────

func (r *Repository) ProductPerformance(ctx context.Context, businessID uuid.UUID, currency string, startUTC, endUTC, prevStartUTC, prevEndUTC time.Time, sortCol string, limit, offset int) ([]ProductPerformanceRow, int64, int64, error) {
	if limit <= 0 || limit > 100 {
		limit = 20
	}
	if offset < 0 {
		offset = 0
	}

	orderBy := "revenue_minor DESC, units_sold DESC"
	switch sortCol {
	case "units":
		orderBy = "units_sold DESC, revenue_minor DESC"
	case "worst":
		orderBy = "revenue_minor ASC, units_sold ASC"
	case "refund_rate":
		orderBy = "refund_rate_percent DESC, paid_orders DESC"
	}

	type rawProduct struct {
		ProductID      *uuid.UUID
		ProductName    string
		CategoryName   string
		UnitsSold      int64
		PaidOrders     int64
		RevenueMinor   int64
		RefundedOrders int64
		PrevRevMinor   int64
		StockRemaining *int
	}

	var totalCount int64
	err := r.db.WithContext(ctx).Raw(`
		SELECT COUNT(*) FROM (
			SELECT COALESCE(oi.product_id::text, LOWER(TRIM(oi.product_name)))
			FROM order_items oi
			JOIN orders o ON o.id = oi.order_id
			WHERE o.business_id = ? AND UPPER(o.currency) = UPPER(?)
			  AND o.order_status <> 'cancelled'
			  AND o.created_at >= ? AND o.created_at < ?
			GROUP BY 1
		) sub
	`, businessID, currency, startUTC, endUTC).Scan(&totalCount).Error
	if err != nil {
		return nil, 0, 0, fmt.Errorf("count product performance: %w", err)
	}

	var totalProductRev int64
	err = r.db.WithContext(ctx).Raw(`
		SELECT COALESCE(SUM(oi.total), 0)
		FROM order_items oi
		JOIN orders o ON o.id = oi.order_id
		WHERE o.business_id = ? AND UPPER(o.currency) = UPPER(?)
		  AND o.payment_status = 'paid' AND o.order_status <> 'cancelled'
		  AND COALESCE(o.paid_at, o.created_at) >= ? AND COALESCE(o.paid_at, o.created_at) < ?
	`, businessID, currency, startUTC, endUTC).Scan(&totalProductRev).Error
	if err != nil {
		return nil, 0, 0, fmt.Errorf("total product revenue: %w", err)
	}

	var rows []rawProduct
	err = r.db.WithContext(ctx).Raw(fmt.Sprintf(`
		WITH current_items AS (
			SELECT
				oi.product_id,
				MAX(oi.product_name) AS product_name,
				COALESCE(SUM(oi.quantity) FILTER (WHERE o.payment_status = 'paid'), 0) AS units_sold,
				COUNT(DISTINCT o.id) FILTER (WHERE o.payment_status = 'paid') AS paid_orders,
				COALESCE(SUM(oi.total) FILTER (WHERE o.payment_status = 'paid'), 0) AS revenue_minor,
				COUNT(DISTINCT o.id) FILTER (WHERE o.payment_status = 'refunded') AS refunded_orders
			FROM order_items oi
			JOIN orders o ON o.id = oi.order_id
			WHERE o.business_id = ? AND UPPER(o.currency) = UPPER(?)
			  AND o.order_status <> 'cancelled'
			  AND o.created_at >= ? AND o.created_at < ?
			GROUP BY oi.product_id, CASE WHEN oi.product_id IS NULL THEN LOWER(TRIM(oi.product_name)) ELSE '' END
		),
		prev_items AS (
			SELECT
				oi.product_id,
				LOWER(TRIM(MAX(oi.product_name))) AS name_key,
				COALESCE(SUM(oi.total) FILTER (WHERE o.payment_status = 'paid'), 0) AS prev_rev_minor
			FROM order_items oi
			JOIN orders o ON o.id = oi.order_id
			WHERE o.business_id = ? AND UPPER(o.currency) = UPPER(?)
			  AND o.payment_status = 'paid' AND o.order_status <> 'cancelled'
			  AND COALESCE(o.paid_at, o.created_at) >= ? AND COALESCE(o.paid_at, o.created_at) < ?
			GROUP BY oi.product_id, CASE WHEN oi.product_id IS NULL THEN LOWER(TRIM(oi.product_name)) ELSE '' END
		),
		stock_agg AS (
			SELECT product_id, SUM(stock_quantity)::int AS stock_remaining
			FROM product_variants
			WHERE business_id = ? AND deleted_at IS NULL AND stock_quantity IS NOT NULL
			GROUP BY product_id
		)
		SELECT
			ci.product_id,
			COALESCE(p.title, ci.product_name) AS product_name,
			COALESCE(c.name, '') AS category_name,
			ci.units_sold,
			ci.paid_orders,
			ci.revenue_minor,
			ci.refunded_orders,
			COALESCE(pi.prev_rev_minor, 0) AS prev_rev_minor,
			sa.stock_remaining,
			CASE WHEN (ci.paid_orders + ci.refunded_orders) > 0
				THEN (ci.refunded_orders::float / (ci.paid_orders + ci.refunded_orders)::float) * 100.0
				ELSE 0 END AS refund_rate_percent
		FROM current_items ci
		LEFT JOIN products p ON p.id = ci.product_id AND p.deleted_at IS NULL
		LEFT JOIN categories c ON c.id = p.category_id
		LEFT JOIN stock_agg sa ON sa.product_id = ci.product_id
		LEFT JOIN prev_items pi ON (
			(ci.product_id IS NOT NULL AND pi.product_id = ci.product_id) OR
			(ci.product_id IS NULL AND pi.product_id IS NULL AND pi.name_key = LOWER(TRIM(ci.product_name)))
		)
		ORDER BY %s
		LIMIT ? OFFSET ?
	`, orderBy),
		businessID, currency, startUTC, endUTC,
		businessID, currency, prevStartUTC, prevEndUTC,
		businessID,
		limit, offset,
	).Scan(&rows).Error
	if err != nil {
		return nil, 0, 0, fmt.Errorf("query product performance: %w", err)
	}

	out := make([]ProductPerformanceRow, 0, len(rows))
	for _, row := range rows {
		var avgSell int64
		if row.UnitsSold > 0 {
			avgSell = row.RevenueMinor / row.UnitsSold
		}
		var growth *float64
		if row.PrevRevMinor > 0 {
			g := ((float64(row.RevenueMinor) - float64(row.PrevRevMinor)) / float64(row.PrevRevMinor)) * 100.0
			growth = &g
		}
		out = append(out, ProductPerformanceRow{
			ProductID:       row.ProductID,
			ProductName:     row.ProductName,
			CategoryName:    row.CategoryName,
			UnitsSold:       row.UnitsSold,
			PaidOrders:      row.PaidOrders,
			RevenueMinor:    row.RevenueMinor,
			AvgSellMinor:    avgSell,
			RefundedOrders:  row.RefundedOrders,
			RefundRatePct:   safePercent(row.RefundedOrders, row.PaidOrders+row.RefundedOrders),
			RevenueSharePct: safePercent(row.RevenueMinor, totalProductRev),
			StockRemaining:  row.StockRemaining,
			GrowthPct:       growth,
		})
	}
	return out, totalCount, totalProductRev, nil
}

func (r *Repository) ActiveProductsCount(ctx context.Context, businessID uuid.UUID) (int64, error) {
	var count int64
	err := r.db.WithContext(ctx).
		Table("products").
		Where("business_id = ? AND status = 'active' AND deleted_at IS NULL", businessID).
		Count(&count).Error
	return count, err
}

func (r *Repository) CategoryPerformance(ctx context.Context, businessID uuid.UUID, currency string, startUTC, endUTC time.Time) ([]BreakdownRow, error) {
	var rows []struct {
		Key         string
		AmountMinor int64
		Count       int64
	}
	err := r.db.WithContext(ctx).Raw(`
		SELECT
			COALESCE(c.name, 'Uncategorised') AS key,
			COALESCE(SUM(oi.total), 0) AS amount_minor,
			COALESCE(SUM(oi.quantity), 0) AS count
		FROM order_items oi
		JOIN orders o ON o.id = oi.order_id
		LEFT JOIN products p ON p.id = oi.product_id
		LEFT JOIN categories c ON c.id = p.category_id
		WHERE o.business_id = ? AND UPPER(o.currency) = UPPER(?)
		  AND o.payment_status = 'paid' AND o.order_status <> 'cancelled'
		  AND COALESCE(o.paid_at, o.created_at) >= ? AND COALESCE(o.paid_at, o.created_at) < ?
		GROUP BY 1
		ORDER BY amount_minor DESC
	`, businessID, currency, startUTC, endUTC).Scan(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("category performance: %w", err)
	}
	return buildBreakdown(rows, func(k string) string { return k }), nil
}

func (r *Repository) VariantPerformance(ctx context.Context, businessID uuid.UUID, currency string, startUTC, endUTC time.Time, limit int) ([]VariantPerformanceRow, error) {
	if limit <= 0 || limit > 50 {
		limit = 15
	}
	var rows []VariantPerformanceRow
	err := r.db.WithContext(ctx).Raw(`
		SELECT
			oi.product_id,
			oi.variant_id,
			COALESCE(MAX(p.title), MAX(oi.product_name)) AS product_name,
			COALESCE(MAX(oi.variant_name), 'Default') AS variant_name,
			COALESCE(MAX(oi.sku), '') AS sku,
			COALESCE(SUM(oi.quantity), 0) AS units_sold,
			COALESCE(SUM(oi.total), 0) AS revenue_minor
		FROM order_items oi
		JOIN orders o ON o.id = oi.order_id
		LEFT JOIN products p ON p.id = oi.product_id
		WHERE o.business_id = ? AND UPPER(o.currency) = UPPER(?)
		  AND o.payment_status = 'paid' AND o.order_status <> 'cancelled'
		  AND COALESCE(o.paid_at, o.created_at) >= ? AND COALESCE(o.paid_at, o.created_at) < ?
		GROUP BY oi.product_id, oi.variant_id, CASE WHEN oi.variant_id IS NULL THEN LOWER(TRIM(oi.product_name || ':' || COALESCE(oi.variant_name, ''))) ELSE '' END
		ORDER BY revenue_minor DESC, units_sold DESC
		LIMIT ?
	`, businessID, currency, startUTC, endUTC, limit).Scan(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("variant performance: %w", err)
	}
	return rows, nil
}

func (r *Repository) FrequentlyBoughtTogether(ctx context.Context, businessID uuid.UUID, currency string, startUTC, endUTC time.Time, limit int) ([]ProductPairRow, error) {
	if limit <= 0 || limit > 20 {
		limit = 8
	}
	var rows []ProductPairRow
	err := r.db.WithContext(ctx).Raw(`
		WITH distinct_order_products AS (
			SELECT DISTINCT oi.order_id, oi.product_id, COALESCE(p.title, oi.product_name) AS title, oi.total
			FROM order_items oi
			JOIN orders o ON o.id = oi.order_id
			LEFT JOIN products p ON p.id = oi.product_id
			WHERE o.business_id = ? AND UPPER(o.currency) = UPPER(?)
			  AND o.order_status <> 'cancelled' AND oi.product_id IS NOT NULL
			  AND o.created_at >= ? AND o.created_at < ?
		)
		SELECT
			a.product_id AS product_a_id,
			MAX(a.title) AS product_a_name,
			b.product_id AS product_b_id,
			MAX(b.title) AS product_b_name,
			COUNT(DISTINCT a.order_id) AS co_orders,
			COALESCE(SUM(a.total + b.total), 0) AS combined_revenue_minor
		FROM distinct_order_products a
		JOIN distinct_order_products b ON a.order_id = b.order_id AND a.product_id < b.product_id
		GROUP BY a.product_id, b.product_id
		HAVING COUNT(DISTINCT a.order_id) >= 2
		ORDER BY co_orders DESC, combined_revenue_minor DESC
		LIMIT ?
	`, businessID, currency, startUTC, endUTC, limit).Scan(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("frequently bought together: %w", err)
	}
	return rows, nil
}

// ── Customer Intelligence Queries ────────────────────────────────────────────

type customerWindowMetrics struct {
	TotalCustomers      int64
	OrderingCustomers   int64
	NewCustomers        int64
	ReturningCustomers  int64
	AllTimeBuyers       int64
	RepeatBuyers        int64
	TotalPaidSpend      int64
	TotalPaidOrderCount int64
	DormantCustomers    int64
	HighValueCustomers  int64
	AvgOrderSpend       int64
}

func (r *Repository) CustomerWindowMetrics(ctx context.Context, businessID uuid.UUID, currency string, startUTC, endUTC time.Time) (customerWindowMetrics, error) {
	var out customerWindowMetrics
	err := r.db.WithContext(ctx).Raw(`
		SELECT COUNT(*) FROM customers WHERE business_id = ? AND created_at < ?
	`, businessID, endUTC).Scan(&out.TotalCustomers).Error
	if err != nil {
		return out, fmt.Errorf("count customers: %w", err)
	}

	dormantCutoff := endUTC.AddDate(0, 0, -60)
	err = r.db.WithContext(ctx).Raw(`
		WITH customer_all_time AS (
			SELECT
				customer_id,
				MIN(created_at) AS first_order_at,
				MAX(created_at) AS last_order_at,
				COUNT(*) AS all_orders_count,
				COALESCE(SUM(total) FILTER (WHERE payment_status = 'paid'), 0) AS paid_spend,
				COUNT(*) FILTER (WHERE payment_status = 'paid') AS paid_orders_count
			FROM orders
			WHERE business_id = ? AND UPPER(currency) = UPPER(?)
			  AND order_status <> 'cancelled' AND customer_id IS NOT NULL
			  AND created_at < ?
			GROUP BY customer_id
		),
		period_orders AS (
			SELECT DISTINCT customer_id
			FROM orders
			WHERE business_id = ? AND UPPER(currency) = UPPER(?)
			  AND order_status <> 'cancelled' AND customer_id IS NOT NULL
			  AND created_at >= ? AND created_at < ?
		),
		avg_spend AS (
			SELECT COALESCE(AVG(paid_spend) FILTER (WHERE paid_orders_count > 0), 0) AS mean_spend
			FROM customer_all_time
		)
		SELECT
			COUNT(po.customer_id) AS ordering_customers,
			COUNT(po.customer_id) FILTER (WHERE ca.first_order_at >= ? AND ca.first_order_at < ?) AS new_customers,
			COUNT(po.customer_id) FILTER (WHERE ca.first_order_at < ?) AS returning_customers,
			COUNT(ca.customer_id) AS all_time_buyers,
			COUNT(ca.customer_id) FILTER (WHERE ca.all_orders_count >= 2) AS repeat_buyers,
			COALESCE(SUM(ca.paid_spend), 0) AS total_paid_spend,
			COALESCE(SUM(ca.paid_orders_count), 0) AS total_paid_order_count,
			COUNT(ca.customer_id) FILTER (WHERE ca.last_order_at < ?) AS dormant_customers,
			COUNT(ca.customer_id) FILTER (WHERE ca.paid_orders_count > 0 AND ca.paid_spend >= GREATEST(avg_spend.mean_spend * 2, 1) AND ca.paid_orders_count >= 2) AS high_value_customers
		FROM customer_all_time ca
		CROSS JOIN avg_spend
		LEFT JOIN period_orders po ON po.customer_id = ca.customer_id
	`,
		businessID, currency, endUTC,
		businessID, currency, startUTC, endUTC,
		startUTC, endUTC,
		startUTC,
		dormantCutoff,
	).Scan(&out).Error
	if err != nil {
		return out, fmt.Errorf("query customer metrics: %w", err)
	}
	return out, nil
}

func (r *Repository) CustomerSegmentsAndList(ctx context.Context, businessID uuid.UUID, currency, segment string, startUTC, endUTC time.Time, limit, offset int) ([]CustomerSegmentSummary, []CustomerRow, int64, error) {
	if limit <= 0 || limit > 100 {
		limit = 20
	}
	if offset < 0 {
		offset = 0
	}
	dormantCutoff := endUTC.AddDate(0, 0, -60)

	// Build segment counts first.
	var segCounts struct {
		AllCount       int64
		AllRev         int64
		NewCount       int64
		NewRev         int64
		ReturningCount int64
		ReturningRev   int64
		RepeatCount    int64
		RepeatRev      int64
		HighValueCount int64
		HighValueRev   int64
		DormantCount   int64
		DormantRev     int64
	}
	err := r.db.WithContext(ctx).Raw(`
		WITH stats AS (
			SELECT
				c.id AS customer_id,
				MIN(o.created_at) AS first_order_at,
				MAX(o.created_at) AS last_order_at,
				COUNT(o.id) FILTER (WHERE o.order_status <> 'cancelled') AS orders_count,
				COALESCE(SUM(o.total) FILTER (WHERE o.payment_status = 'paid' AND o.order_status <> 'cancelled'), 0) AS total_spent,
				COUNT(o.id) FILTER (WHERE o.payment_status = 'paid' AND o.order_status <> 'cancelled') AS paid_orders_count,
				BOOL_OR(o.created_at >= ? AND o.created_at < ? AND o.order_status <> 'cancelled') AS active_in_period
			FROM customers c
			LEFT JOIN orders o ON o.customer_id = c.id AND o.business_id = c.business_id AND UPPER(o.currency) = UPPER(?) AND o.created_at < ?
			WHERE c.business_id = ?
			GROUP BY c.id
		),
		avg_s AS (
			SELECT COALESCE(AVG(total_spent) FILTER (WHERE paid_orders_count > 0), 0) AS mean_spend FROM stats
		)
		SELECT
			COUNT(*) AS all_count,
			COALESCE(SUM(total_spent), 0) AS all_rev,
			COUNT(*) FILTER (WHERE active_in_period AND first_order_at >= ? AND first_order_at < ?) AS new_count,
			COALESCE(SUM(total_spent) FILTER (WHERE active_in_period AND first_order_at >= ? AND first_order_at < ?), 0) AS new_rev,
			COUNT(*) FILTER (WHERE active_in_period AND first_order_at < ?) AS returning_count,
			COALESCE(SUM(total_spent) FILTER (WHERE active_in_period AND first_order_at < ?), 0) AS returning_rev,
			COUNT(*) FILTER (WHERE orders_count >= 2) AS repeat_count,
			COALESCE(SUM(total_spent) FILTER (WHERE orders_count >= 2), 0) AS repeat_rev,
			COUNT(*) FILTER (WHERE paid_orders_count >= 2 AND total_spent >= GREATEST(avg_s.mean_spend * 2, 1)) AS high_value_count,
			COALESCE(SUM(total_spent) FILTER (WHERE paid_orders_count >= 2 AND total_spent >= GREATEST(avg_s.mean_spend * 2, 1)), 0) AS high_value_rev,
			COUNT(*) FILTER (WHERE orders_count >= 1 AND last_order_at < ?) AS dormant_count,
			COALESCE(SUM(total_spent) FILTER (WHERE orders_count >= 1 AND last_order_at < ?), 0) AS dormant_rev
		FROM stats CROSS JOIN avg_s
	`,
		startUTC, endUTC, currency, endUTC, businessID,
		startUTC, endUTC, startUTC, endUTC,
		startUTC, startUTC,
		dormantCutoff, dormantCutoff,
	).Scan(&segCounts).Error
	if err != nil {
		return nil, nil, 0, fmt.Errorf("customer segments: %w", err)
	}

	segments := []CustomerSegmentSummary{
		{Key: "all", Label: "All customers", Description: "Every customer profile in your workspace", Count: segCounts.AllCount, SharePct: 100, RevenueMinor: segCounts.AllRev},
		{Key: "new", Label: "New buyers", Description: "First order placed in this period", Count: segCounts.NewCount, SharePct: safePercent(segCounts.NewCount, segCounts.AllCount), RevenueMinor: segCounts.NewRev},
		{Key: "returning", Label: "Returning buyers", Description: "Ordered previously and bought again this period", Count: segCounts.ReturningCount, SharePct: safePercent(segCounts.ReturningCount, segCounts.AllCount), RevenueMinor: segCounts.ReturningRev},
		{Key: "repeat", Label: "Repeat customers", Description: "2 or more non-cancelled orders all-time", Count: segCounts.RepeatCount, SharePct: safePercent(segCounts.RepeatCount, segCounts.AllCount), RevenueMinor: segCounts.RepeatRev},
		{Key: "high_value", Label: "High-value VIPs", Description: "Repeat buyers at 2x+ average customer spend", Count: segCounts.HighValueCount, SharePct: safePercent(segCounts.HighValueCount, segCounts.AllCount), RevenueMinor: segCounts.HighValueRev},
		{Key: "dormant", Label: "Dormant (60d+)", Description: "Previous buyers with no order in the last 60 days", Count: segCounts.DormantCount, SharePct: safePercent(segCounts.DormantCount, segCounts.AllCount), RevenueMinor: segCounts.DormantRev},
	}

	whereSegment := "TRUE"
	switch strings.ToLower(strings.TrimSpace(segment)) {
	case "new":
		whereSegment = "active_in_period AND first_order_at >= @start_utc AND first_order_at < @end_utc"
	case "returning":
		whereSegment = "active_in_period AND first_order_at < @start_utc"
	case "repeat":
		whereSegment = "orders_count >= 2"
	case "high_value":
		whereSegment = "paid_orders_count >= 2 AND total_spent_minor >= GREATEST(mean_spend * 2, 1)"
	case "dormant":
		whereSegment = "orders_count >= 1 AND last_order_at < @dormant_cutoff"
	}

	params := map[string]any{
		"business_id":    businessID,
		"currency":       currency,
		"start_utc":      startUTC,
		"end_utc":        endUTC,
		"dormant_cutoff": dormantCutoff,
		"limit":          limit,
		"offset":         offset,
	}

	var listTotal int64
	err = r.db.WithContext(ctx).Raw(fmt.Sprintf(`
		WITH stats AS (
			SELECT
				c.id AS customer_id,
				TRIM(CONCAT(c.first_name, ' ', c.last_name)) AS name,
				COALESCE(c.phone, '') AS phone,
				COALESCE(c.email, '') AS email,
				MIN(o.created_at) AS first_order_at,
				MAX(o.created_at) AS last_order_at,
				COUNT(o.id) FILTER (WHERE o.order_status <> 'cancelled') AS orders_count,
				COUNT(o.id) FILTER (WHERE o.payment_status = 'paid' AND o.order_status <> 'cancelled') AS paid_orders_count,
				COALESCE(SUM(o.total) FILTER (WHERE o.payment_status = 'paid' AND o.order_status <> 'cancelled'), 0) AS total_spent_minor,
				BOOL_OR(o.created_at >= @start_utc AND o.created_at < @end_utc AND o.order_status <> 'cancelled') AS active_in_period
			FROM customers c
			LEFT JOIN orders o ON o.customer_id = c.id AND o.business_id = c.business_id AND UPPER(o.currency) = UPPER(@currency) AND o.created_at < @end_utc
			WHERE c.business_id = @business_id
			GROUP BY c.id, c.first_name, c.last_name, c.phone, c.email
		),
		avg_s AS (
			SELECT COALESCE(AVG(total_spent_minor) FILTER (WHERE paid_orders_count > 0), 0) AS mean_spend FROM stats
		)
		SELECT COUNT(*) FROM stats CROSS JOIN avg_s WHERE %s
	`, whereSegment), params).Scan(&listTotal).Error
	if err != nil {
		return nil, nil, 0, fmt.Errorf("count filtered customers: %w", err)
	}

	var rawCustomers []struct {
		CustomerID      uuid.UUID
		Name            string
		Phone           string
		Email           string
		OrdersCount     int64
		PaidOrdersCount int64
		TotalSpentMinor int64
		FirstOrderAt    *time.Time
		LastOrderAt     *time.Time
		IsHighValue     bool
	}
	err = r.db.WithContext(ctx).Raw(fmt.Sprintf(`
		WITH stats AS (
			SELECT
				c.id AS customer_id,
				TRIM(CONCAT(c.first_name, ' ', c.last_name)) AS name,
				COALESCE(c.phone, '') AS phone,
				COALESCE(c.email, '') AS email,
				MIN(o.created_at) AS first_order_at,
				MAX(o.created_at) AS last_order_at,
				COUNT(o.id) FILTER (WHERE o.order_status <> 'cancelled') AS orders_count,
				COUNT(o.id) FILTER (WHERE o.payment_status = 'paid' AND o.order_status <> 'cancelled') AS paid_orders_count,
				COALESCE(SUM(o.total) FILTER (WHERE o.payment_status = 'paid' AND o.order_status <> 'cancelled'), 0) AS total_spent_minor,
				BOOL_OR(o.created_at >= @start_utc AND o.created_at < @end_utc AND o.order_status <> 'cancelled') AS active_in_period
			FROM customers c
			LEFT JOIN orders o ON o.customer_id = c.id AND o.business_id = c.business_id AND UPPER(o.currency) = UPPER(@currency) AND o.created_at < @end_utc
			WHERE c.business_id = @business_id
			GROUP BY c.id, c.first_name, c.last_name, c.phone, c.email
		),
		avg_s AS (
			SELECT COALESCE(AVG(total_spent_minor) FILTER (WHERE paid_orders_count > 0), 0) AS mean_spend FROM stats
		)
		SELECT
			customer_id, name, phone, email, orders_count, paid_orders_count, total_spent_minor,
			first_order_at, last_order_at,
			(paid_orders_count >= 2 AND total_spent_minor >= GREATEST(mean_spend * 2, 1)) AS is_high_value
		FROM stats CROSS JOIN avg_s
		WHERE %s
		ORDER BY total_spent_minor DESC, orders_count DESC
		LIMIT @limit OFFSET @offset
	`, whereSegment), params).Scan(&rawCustomers).Error
	if err != nil {
		return nil, nil, 0, fmt.Errorf("list filtered customers: %w", err)
	}

	customersList := make([]CustomerRow, 0, len(rawCustomers))
	for _, c := range rawCustomers {
		var avgOrder int64
		if c.PaidOrdersCount > 0 {
			avgOrder = c.TotalSpentMinor / c.PaidOrdersCount
		}
		daysSince := 0
		if c.LastOrderAt != nil {
			daysSince = int(endUTC.Sub(*c.LastOrderAt).Hours() / 24)
			if daysSince < 0 {
				daysSince = 0
			}
		}
		segLabel := "Prospect"
		switch {
		case c.IsHighValue:
			segLabel = "High-value VIP"
		case c.OrdersCount >= 1 && c.LastOrderAt != nil && c.LastOrderAt.Before(dormantCutoff):
			segLabel = "Dormant"
		case c.OrdersCount >= 2:
			segLabel = "Repeat"
		case c.OrdersCount == 1:
			segLabel = "One-time"
		}
		name := strings.TrimSpace(c.Name)
		if name == "" {
			name = c.Phone
		}
		if name == "" {
			name = "Unnamed customer"
		}
		customersList = append(customersList, CustomerRow{
			CustomerID:         c.CustomerID,
			Name:               name,
			Phone:              c.Phone,
			Email:              c.Email,
			OrdersCount:        c.OrdersCount,
			PaidOrdersCount:    c.PaidOrdersCount,
			TotalSpentMinor:    c.TotalSpentMinor,
			AvgOrderMinor:      avgOrder,
			FirstOrderAt:       c.FirstOrderAt,
			LastOrderAt:        c.LastOrderAt,
			DaysSinceLastOrder: daysSince,
			Segment:            segLabel,
		})
	}
	return segments, customersList, listTotal, nil
}

func (r *Repository) CustomerCohorts(ctx context.Context, businessID uuid.UUID, currency, tz string, endUTC time.Time) ([]CohortRow, error) {
	var rows []struct {
		CohortMonth string
		MonthOffset int
		Users       int64
	}
	err := r.db.WithContext(ctx).Raw(`
		WITH customer_orders AS (
			SELECT
				customer_id,
				date_trunc('month', MIN(created_at) OVER (PARTITION BY customer_id) AT TIME ZONE ?) AS cohort_month,
				date_trunc('month', created_at AT TIME ZONE ?) AS order_month
			FROM orders
			WHERE business_id = ? AND UPPER(currency) = UPPER(?)
			  AND order_status <> 'cancelled' AND customer_id IS NOT NULL
			  AND created_at < ?
		),
		cohort_activity AS (
			SELECT
				to_char(cohort_month, 'YYYY-MM') AS cohort_month,
				((EXTRACT(YEAR FROM order_month) - EXTRACT(YEAR FROM cohort_month)) * 12 +
				 (EXTRACT(MONTH FROM order_month) - EXTRACT(MONTH FROM cohort_month)))::int AS month_offset,
				COUNT(DISTINCT customer_id) AS users
			FROM customer_orders
			WHERE cohort_month >= date_trunc('month', (?::timestamptz AT TIME ZONE ?) - interval '5 months')
			GROUP BY 1, 2
			HAVING ((EXTRACT(YEAR FROM order_month) - EXTRACT(YEAR FROM cohort_month)) * 12 +
				    (EXTRACT(MONTH FROM order_month) - EXTRACT(MONTH FROM cohort_month)))::int BETWEEN 0 AND 5
		)
		SELECT cohort_month, month_offset, users
		FROM cohort_activity
		ORDER BY cohort_month ASC, month_offset ASC
	`, tz, tz, businessID, currency, endUTC, endUTC, tz).Scan(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("customer cohorts: %w", err)
	}

	byMonth := map[string]*CohortRow{}
	order := make([]string, 0)
	for _, row := range rows {
		entry, ok := byMonth[row.CohortMonth]
		if !ok {
			entry = &CohortRow{
				CohortMonth: row.CohortMonth,
				Retention:   make([]float64, 6),
			}
			byMonth[row.CohortMonth] = entry
			order = append(order, row.CohortMonth)
		}
		if row.MonthOffset == 0 {
			entry.CohortSize = row.Users
			entry.Retention[0] = 100
		} else if row.MonthOffset >= 1 && row.MonthOffset <= 5 && entry.CohortSize > 0 {
			entry.Retention[row.MonthOffset] = safePercent(row.Users, entry.CohortSize)
		}
	}
	out := make([]CohortRow, 0, len(order))
	for _, m := range order {
		out = append(out, *byMonth[m])
	}
	return out, nil
}

// ── Conversations & Channel Intelligence Queries ───────────────────────────────

type channelWindowMetrics struct {
	TotalConversations      int64
	UnansweredConversations int64
	NeedsHumanCount         int64
	AIHandledCount          int64
	HumanHandledCount       int64
	LinkedOrdersCount       int64
	AttributedPaidRevenue   int64
	AvgFirstResponseSec     *float64
	MedianFirstResponseSec  *int
}

func (r *Repository) ChannelWindowMetrics(ctx context.Context, businessID uuid.UUID, currency string, startUTC, endUTC time.Time) (channelWindowMetrics, []ChannelComparisonRow, error) {
	var totals channelWindowMetrics

	// Strict FK attribution: orders.conversation_id = c.id OR c.active_order_id = o.id.
	err := r.db.WithContext(ctx).Raw(`
		WITH convs AS (
			SELECT id, channel, status, active_order_id, unread_count
			FROM conversations
			WHERE business_id = ? AND created_at >= ? AND created_at < ?
		),
		linked AS (
			SELECT DISTINCT
				c.id AS conv_id,
				o.id AS order_id,
				o.payment_status,
				o.order_status,
				o.total
			FROM convs c
			JOIN orders o ON o.business_id = ? AND UPPER(o.currency) = UPPER(?)
			  AND o.order_status <> 'cancelled'
			  AND (o.conversation_id = c.id OR c.active_order_id = o.id)
		)
		SELECT
			(SELECT COUNT(*) FROM convs) AS total_conversations,
			(SELECT COUNT(*) FROM convs WHERE status <> 'closed' AND (status = 'needs_human' OR unread_count > 0)) AS unanswered_conversations,
			(SELECT COUNT(*) FROM convs WHERE status = 'needs_human') AS needs_human_count,
			(SELECT COUNT(*) FROM convs WHERE status IN ('assistant', 'closed')) AS ai_handled_count,
			(SELECT COUNT(*) FROM convs WHERE status = 'you') AS human_handled_count,
			(SELECT COUNT(DISTINCT order_id) FROM linked) AS linked_orders_count,
			(SELECT COALESCE(SUM(total), 0) FROM linked WHERE payment_status = 'paid') AS attributed_paid_revenue
	`, businessID, startUTC, endUTC, businessID, currency).Scan(&totals).Error
	if err != nil {
		return totals, nil, fmt.Errorf("channel window metrics: %w", err)
	}

	// Response times from conversation_messages.
	var respStats struct {
		AvgSec    *float64
		MedianSec *float64
	}
	err = r.db.WithContext(ctx).Raw(`
		WITH first_cust AS (
			SELECT conversation_id, MIN(created_at) AS cust_at
			FROM conversation_messages
			WHERE business_id = ? AND sender_role = 'customer'
			  AND created_at >= ? AND created_at < ?
			GROUP BY conversation_id
		),
		first_reply AS (
			SELECT fc.conversation_id,
				EXTRACT(EPOCH FROM (MIN(m.created_at) - fc.cust_at)) AS diff_sec
			FROM first_cust fc
			JOIN conversation_messages m
			  ON m.conversation_id = fc.conversation_id
			 AND m.sender_role IN ('assistant', 'you')
			 AND m.created_at > fc.cust_at
			GROUP BY fc.conversation_id, fc.cust_at
		)
		SELECT
			AVG(diff_sec) AS avg_sec,
			PERCENTILE_CONT(0.5) WITHIN GROUP (ORDER BY diff_sec) AS median_sec
		FROM first_reply
		WHERE diff_sec >= 0 AND diff_sec < 604800
	`, businessID, startUTC, endUTC).Scan(&respStats).Error
	if err != nil {
		return totals, nil, fmt.Errorf("response time stats: %w", err)
	}
	totals.AvgFirstResponseSec = respStats.AvgSec
	if respStats.MedianSec != nil {
		v := int(*respStats.MedianSec)
		totals.MedianFirstResponseSec = &v
	}

	var byChannel []struct {
		Channel               string
		Conversations         int64
		Unanswered            int64
		AttributedOrders      int64
		AttributedPaidRevenue int64
		AvgFirstResponseSec   *float64
	}
	err = r.db.WithContext(ctx).Raw(`
		WITH convs AS (
			SELECT id, COALESCE(NULLIF(LOWER(TRIM(channel)), ''), 'whatsapp') AS channel, status, active_order_id, unread_count
			FROM conversations
			WHERE business_id = ? AND created_at >= ? AND created_at < ?
		),
		conv_resp AS (
			SELECT
				c.id AS conv_id,
				EXTRACT(EPOCH FROM (MIN(r.created_at) - MIN(m.created_at))) AS diff_sec
			FROM convs c
			JOIN conversation_messages m ON m.conversation_id = c.id AND m.sender_role = 'customer'
			JOIN conversation_messages r ON r.conversation_id = c.id AND r.sender_role IN ('assistant', 'you') AND r.created_at > m.created_at
			GROUP BY c.id
		),
		linked AS (
			SELECT DISTINCT c.id AS conv_id, o.id AS order_id, o.payment_status, o.total
			FROM convs c
			JOIN orders o ON o.business_id = ? AND UPPER(o.currency) = UPPER(?)
			  AND o.order_status <> 'cancelled'
			  AND (o.conversation_id = c.id OR c.active_order_id = o.id)
		)
		SELECT
			c.channel,
			COUNT(DISTINCT c.id) AS conversations,
			COUNT(DISTINCT c.id) FILTER (WHERE c.status <> 'closed' AND (c.status = 'needs_human' OR c.unread_count > 0)) AS unanswered,
			COUNT(DISTINCT l.order_id) AS attributed_orders,
			COALESCE(SUM(DISTINCT CASE WHEN l.payment_status = 'paid' THEN l.total ELSE 0 END), 0) AS attributed_paid_revenue,
			AVG(cr.diff_sec) FILTER (WHERE cr.diff_sec >= 0 AND cr.diff_sec < 604800) AS avg_first_response_sec
		FROM convs c
		LEFT JOIN linked l ON l.conv_id = c.id
		LEFT JOIN conv_resp cr ON cr.conv_id = c.id
		GROUP BY c.channel
		ORDER BY conversations DESC
	`, businessID, startUTC, endUTC, businessID, currency).Scan(&byChannel).Error
	if err != nil {
		return totals, nil, fmt.Errorf("channel comparison: %w", err)
	}

	out := make([]ChannelComparisonRow, 0, len(byChannel))
	for _, row := range byChannel {
		var avgResp *int
		if row.AvgFirstResponseSec != nil {
			v := int(*row.AvgFirstResponseSec)
			avgResp = &v
		}
		out = append(out, ChannelComparisonRow{
			Channel:               sourceLabel(row.Channel),
			Conversations:         row.Conversations,
			Unanswered:            row.Unanswered,
			AttributedOrders:      row.AttributedOrders,
			AttributedPaidRevenue: row.AttributedPaidRevenue,
			ConversionRatePct:     safePercent(row.AttributedOrders, row.Conversations),
			AvgFirstResponseSec:   avgResp,
		})
	}
	return totals, out, nil
}

// ── Operations & Fulfillment Queries ─────────────────────────────────────────

type operationsMetrics struct {
	AwaitingFulfillment     int64
	FulfilledOrders         int64
	PendingDeliveries       int64
	DeliveredCount          int64
	FailedDeliveries        int64
	ReturnedDeliveries      int64
	AvgFulfillmentSec       *float64
	AvgAssignToPickupSec    *float64
	AvgPickupToDeliverSec   *float64
	DelayedDeliveriesCount  int64
	PaymentBottleneckOrders int64
	PaymentBottleneckMinor  int64
	CarrierShipmentsTotal   int64
	CarrierDeliveredCount   int64
}

func (r *Repository) OperationsWindowMetrics(ctx context.Context, businessID uuid.UUID, currency string, startUTC, endUTC time.Time) (operationsMetrics, []IssueBreakdown, error) {
	var out operationsMetrics
	err := r.db.WithContext(ctx).Raw(`
		SELECT
			COUNT(*) FILTER (WHERE order_status NOT IN ('cancelled', 'completed') AND fulfillment_status <> 'fulfilled') AS awaiting_fulfillment,
			COUNT(*) FILTER (WHERE created_at >= ? AND created_at < ? AND fulfillment_status = 'fulfilled') AS fulfilled_orders,
			COUNT(*) FILTER (WHERE payment_status = 'pending' AND order_status <> 'cancelled' AND created_at < NOW() - interval '24 hours') AS payment_bottleneck_orders,
			COALESCE(SUM(total) FILTER (WHERE payment_status = 'pending' AND order_status <> 'cancelled' AND created_at < NOW() - interval '24 hours'), 0) AS payment_bottleneck_minor
		FROM orders
		WHERE business_id = ? AND UPPER(currency) = UPPER(?)
	`, startUTC, endUTC, businessID, currency).Scan(&out).Error
	if err != nil {
		return out, nil, fmt.Errorf("operations order metrics: %w", err)
	}

	err = r.db.WithContext(ctx).Raw(`
		SELECT
			COUNT(*) FILTER (WHERE status IN ('unassigned', 'assigned', 'accepted', 'arrived', 'picked_up', 'in_transit')) AS pending_deliveries,
			COUNT(*) FILTER (WHERE created_at >= ? AND created_at < ? AND status = 'delivered') AS delivered_count,
			COUNT(*) FILTER (WHERE created_at >= ? AND created_at < ? AND status = 'failed') AS failed_deliveries,
			COUNT(*) FILTER (WHERE created_at >= ? AND created_at < ? AND status = 'returned') AS returned_deliveries,
			AVG(EXTRACT(EPOCH FROM (delivered_at - created_at))) FILTER (WHERE created_at >= ? AND created_at < ? AND status = 'delivered' AND delivered_at IS NOT NULL AND delivered_at >= created_at) AS avg_fulfillment_sec,
			AVG(EXTRACT(EPOCH FROM (picked_up_at - assigned_at))) FILTER (WHERE created_at >= ? AND created_at < ? AND picked_up_at IS NOT NULL AND assigned_at IS NOT NULL AND picked_up_at >= assigned_at) AS avg_assign_to_pickup_sec,
			AVG(EXTRACT(EPOCH FROM (delivered_at - picked_up_at))) FILTER (WHERE created_at >= ? AND created_at < ? AND delivered_at IS NOT NULL AND picked_up_at IS NOT NULL AND delivered_at >= picked_up_at) AS avg_pickup_to_deliver_sec,
			COUNT(*) FILTER (WHERE status IN ('unassigned', 'assigned', 'accepted', 'arrived', 'picked_up', 'in_transit') AND created_at < NOW() - interval '24 hours') AS delayed_deliveries_count
		FROM order_deliveries
		WHERE business_id = ?
	`, startUTC, endUTC, startUTC, endUTC, startUTC, endUTC, startUTC, endUTC, startUTC, endUTC, startUTC, endUTC, businessID).Scan(&out).Error
	if err != nil {
		return out, nil, fmt.Errorf("operations delivery metrics: %w", err)
	}

	err = r.db.WithContext(ctx).Raw(`
		SELECT
			COUNT(*) AS carrier_shipments_total,
			COUNT(*) FILTER (WHERE LOWER(status) = 'delivered') AS carrier_delivered_count
		FROM shipments
		WHERE business_id = ? AND created_at >= ? AND created_at < ?
	`, businessID, startUTC, endUTC).Scan(&out).Error
	if err != nil {
		return out, nil, fmt.Errorf("operations shipment metrics: %w", err)
	}

	var reasons []IssueBreakdown
	err = r.db.WithContext(ctx).Raw(`
		SELECT
			COALESCE(NULLIF(TRIM(issue_reason), ''), 'Unspecified reason') AS reason,
			COUNT(*) AS count
		FROM order_deliveries
		WHERE business_id = ? AND status IN ('failed', 'returned')
		  AND created_at >= ? AND created_at < ?
		GROUP BY 1
		ORDER BY count DESC
		LIMIT 10
	`, businessID, startUTC, endUTC).Scan(&reasons).Error
	if err != nil {
		return out, nil, fmt.Errorf("delivery failure reasons: %w", err)
	}
	if reasons == nil {
		reasons = []IssueBreakdown{}
	}

	return out, reasons, nil
}

// ── Daily Snapshot Persistence & Recaps ──────────────────────────────────────

func (r *Repository) UpsertDailySnapshot(ctx context.Context, snap *DailySnapshot) error {
	return r.db.WithContext(ctx).Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "business_id"}, {Name: "metric_date"}, {Name: "currency"}},
		DoUpdates: clause.AssignmentColumns([]string{
			"timezone", "orders_count", "paid_orders_count", "pending_orders_count",
			"cancelled_orders_count", "refunded_orders_count", "fulfilled_orders_count",
			"completed_orders_count", "gross_order_value_minor", "paid_revenue_minor",
			"refunded_amount_minor", "discount_minor", "delivery_fee_minor", "tax_minor",
			"outstanding_minor", "items_sold_count", "new_customers_count",
			"returning_customers_count", "conversations_count",
			"unanswered_conversations_count", "conversation_orders_count",
			"deliveries_count", "delivered_count", "failed_deliveries_count",
			"avg_fulfillment_seconds", "avg_first_response_seconds", "computed_at",
		}),
	}).Create(snap).Error
}

func (r *Repository) LatestSnapshotAt(ctx context.Context, businessID uuid.UUID, currency string) (*time.Time, error) {
	var computedAt sql.NullTime
	err := r.db.WithContext(ctx).
		Table("analytics_daily_snapshots").
		Select("MAX(computed_at)").
		Where("business_id = ? AND UPPER(currency) = UPPER(?)", businessID, currency).
		Scan(&computedAt).Error
	if err != nil {
		return nil, err
	}
	if !computedAt.Valid {
		return nil, nil
	}
	return &computedAt.Time, nil
}

func (r *Repository) ActiveBusinessIDs(ctx context.Context, limit int) ([]uuid.UUID, error) {
	if limit <= 0 {
		limit = 200
	}
	var ids []uuid.UUID
	err := r.db.WithContext(ctx).
		Table("businesses").
		Where("status = 'active' AND deleted_at IS NULL").
		Limit(limit).
		Pluck("id", &ids).Error
	return ids, err
}

func (r *Repository) SaveRecap(ctx context.Context, recap *Recap) error {
	return r.db.WithContext(ctx).Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "business_id"}, {Name: "period_type"}, {Name: "period_key"}},
		DoUpdates: clause.AssignmentColumns([]string{
			"period_start", "period_end", "currency", "timezone", "status",
			"snapshot_json", "narrative_json", "storyboard_json", "script_text",
			"audio_url", "video_url", "video_duration_seconds",
			"share_token_hash", "share_expires_at", "generated_at", "notified_at",
			"error_message", "updated_at",
		}),
	}).Create(recap).Error
}

func (r *Repository) GetRecap(ctx context.Context, businessID uuid.UUID, periodType, periodKey string) (*Recap, error) {
	var recap Recap
	err := r.db.WithContext(ctx).
		Where("business_id = ? AND period_type = ? AND period_key = ?", businessID, periodType, periodKey).
		First(&recap).Error
	if err != nil {
		return nil, err
	}
	return &recap, nil
}

func (r *Repository) GetRecapByID(ctx context.Context, businessID, recapID uuid.UUID) (*Recap, error) {
	var recap Recap
	err := r.db.WithContext(ctx).
		Where("id = ? AND business_id = ?", recapID, businessID).
		First(&recap).Error
	if err != nil {
		return nil, err
	}
	return &recap, nil
}

func (r *Repository) GetRecapByShareHash(ctx context.Context, tokenHash string) (*Recap, error) {
	var recap Recap
	err := r.db.WithContext(ctx).
		Where("share_token_hash = ?", tokenHash).
		First(&recap).Error
	if err != nil {
		return nil, err
	}
	return &recap, nil
}

func (r *Repository) ListRecaps(ctx context.Context, businessID uuid.UUID, periodType string, limit, offset int) ([]Recap, int64, error) {
	if limit <= 0 || limit > 50 {
		limit = 24
	}
	if offset < 0 {
		offset = 0
	}
	q := r.db.WithContext(ctx).Model(&Recap{}).Where("business_id = ?", businessID)
	if periodType != "" {
		q = q.Where("period_type = ?", periodType)
	}
	var total int64
	if err := q.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	var rows []Recap
	err := q.Order("period_start DESC").Limit(limit).Offset(offset).Find(&rows).Error
	return rows, total, err
}

func (r *Repository) SaveAIQuery(ctx context.Context, row *AIQuery) error {
	return r.db.WithContext(ctx).Create(row).Error
}

func (r *Repository) BeginAIQuery(ctx context.Context, row *AIQuery) (*AIQuery, bool, error) {
	result := r.db.WithContext(ctx).Clauses(clause.OnConflict{
		Columns: []clause.Column{
			{Name: "business_id"}, {Name: "user_id"}, {Name: "request_id"},
		},
		DoNothing: true,
	}).Create(row)
	if result.Error != nil {
		return nil, false, result.Error
	}
	if result.RowsAffected > 0 {
		return row, true, nil
	}
	var existing AIQuery
	err := r.db.WithContext(ctx).
		Where("business_id = ? AND user_id = ? AND request_id = ?", row.BusinessID, row.UserID, row.RequestID).
		Take(&existing).Error
	return &existing, false, err
}

func (r *Repository) AIQueryByRequest(ctx context.Context, businessID, userID, requestID uuid.UUID) (*AIQuery, error) {
	var row AIQuery
	err := r.db.WithContext(ctx).
		Where("business_id = ? AND user_id = ? AND request_id = ?", businessID, userID, requestID).
		Take(&row).Error
	if err != nil {
		return nil, err
	}
	return &row, nil
}

func (r *Repository) AppendAIQueryEvent(
	ctx context.Context,
	queryID uuid.UUID,
	eventType string,
	payload models.JSONB,
	completed bool,
) (*AIQueryEvent, error) {
	var event AIQueryEvent
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var sequence int64
		if err := tx.Raw(`
			UPDATE analytics_ai_queries
			SET event_sequence = event_sequence + 1, updated_at = now(),
				status = CASE
					WHEN ? = false THEN status
					WHEN ? = 'analysis.error' THEN 'failed'
					WHEN ? = 'analysis.cancelled' THEN 'cancelled'
					ELSE 'completed'
				END
			WHERE id = ? AND status = 'pending'
			RETURNING event_sequence
		`, completed, eventType, eventType, queryID).Scan(&sequence).Error; err != nil {
			return err
		}
		if sequence < 1 {
			return fmt.Errorf("analytics AI query %s no longer exists", queryID)
		}
		event = AIQueryEvent{
			QueryID: queryID, Sequence: sequence, EventType: eventType,
			Payload: payload, Completed: completed,
		}
		return tx.Create(&event).Error
	})
	if err != nil {
		return nil, err
	}
	return &event, nil
}

func (r *Repository) ListAIQueryEvents(ctx context.Context, queryID uuid.UUID, after int64, limit int) ([]AIQueryEvent, error) {
	if limit < 1 || limit > 100 {
		limit = 50
	}
	var events []AIQueryEvent
	err := r.db.WithContext(ctx).
		Where("query_id = ? AND sequence > ?", queryID, after).
		Order("sequence ASC").
		Limit(limit).
		Find(&events).Error
	return events, err
}

func (r *Repository) SaveAIQueryResult(
	ctx context.Context,
	businessID, userID, requestID uuid.UUID,
	periodKey, currency string,
	result *AIAnalysisResult,
) error {
	encoded, err := json.Marshal(result)
	if err != nil {
		return fmt.Errorf("encode analytics AI query result: %w", err)
	}
	update := r.db.WithContext(ctx).Model(&AIQuery{}).
		Where("business_id = ? AND user_id = ? AND request_id = ? AND status = 'pending'", businessID, userID, requestID).
		Updates(map[string]any{
			"response_json": models.JSONB(encoded),
			"provider":      result.Provider,
			"model":         result.Model,
			"period_key":    periodKey,
			"currency":      currency,
		})
	if update.Error != nil {
		return update.Error
	}
	if update.RowsAffected != 1 {
		return fmt.Errorf("analytics AI query %s was not found", requestID)
	}
	return nil
}

func (r *Repository) CompleteAIQuery(ctx context.Context, businessID, userID, requestID uuid.UUID) error {
	return r.db.WithContext(ctx).Model(&AIQuery{}).
		Where("business_id = ? AND user_id = ? AND request_id = ? AND status = 'pending'", businessID, userID, requestID).
		Update("status", "completed").Error
}

func (r *Repository) FailAIQuery(ctx context.Context, businessID, userID, requestID uuid.UUID, message string) error {
	return r.db.WithContext(ctx).Model(&AIQuery{}).
		Where("business_id = ? AND user_id = ? AND request_id = ? AND status = 'pending'", businessID, userID, requestID).
		Updates(map[string]any{"status": "failed", "error_message": message}).Error
}

func (r *Repository) ListAIQueries(ctx context.Context, businessID uuid.UUID, limit int) ([]AIQuery, error) {
	if limit <= 0 || limit > 30 {
		limit = 10
	}
	var rows []AIQuery
	err := r.db.WithContext(ctx).
		Where("business_id = ? AND status = 'completed'", businessID).
		Order("created_at DESC").
		Limit(limit).
		Find(&rows).Error
	return rows, err
}

func (r *Repository) BusinessOwnerEmailAndName(ctx context.Context, businessID uuid.UUID) (email, ownerName string, err error) {
	var row struct {
		Email     string
		FirstName string
	}
	err = r.db.WithContext(ctx).
		Table("business_members").
		Select("users.email, users.first_name").
		Joins("JOIN users ON users.id = business_members.user_id").
		Where("business_members.business_id = ? AND business_members.role = 'owner' AND business_members.status = 'active' AND users.deleted_at IS NULL", businessID).
		Order("business_members.created_at ASC").
		Limit(1).
		Take(&row).Error
	return strings.TrimSpace(row.Email), strings.TrimSpace(row.FirstName), err
}

// ── Shared Formatting & Percentage Helpers ───────────────────────────────────

func safePercent(num, den int64) float64 {
	if den <= 0 || num <= 0 {
		return 0
	}
	return float64(num) * 100.0 / float64(den)
}

func buildBreakdown(rows []struct {
	Key         string
	AmountMinor int64
	Count       int64
}, labelFn func(string) string) []BreakdownRow {
	var total int64
	for _, r := range rows {
		total += r.AmountMinor
	}
	out := make([]BreakdownRow, 0, len(rows))
	for _, r := range rows {
		out = append(out, BreakdownRow{
			Key:         r.Key,
			Label:       labelFn(r.Key),
			AmountMinor: r.AmountMinor,
			Count:       r.Count,
			SharePct:    safePercent(r.AmountMinor, total),
		})
	}
	return out
}

func buildBreakdownByCount(rows []struct {
	Key         string
	AmountMinor int64
	Count       int64
}, labelFn func(string) string) []BreakdownRow {
	var total int64
	for _, r := range rows {
		total += r.Count
	}
	out := make([]BreakdownRow, 0, len(rows))
	for _, r := range rows {
		out = append(out, BreakdownRow{
			Key:         r.Key,
			Label:       labelFn(r.Key),
			AmountMinor: r.AmountMinor,
			Count:       r.Count,
			SharePct:    safePercent(r.Count, total),
		})
	}
	return out
}

func paymentMethodLabel(key string) string {
	switch strings.ToLower(key) {
	case "card":
		return "Card / Online checkout"
	case "bank_transfer":
		return "Bank transfer"
	case "cod":
		return "Cash on delivery"
	default:
		return "Unspecified"
	}
}

func sourceLabel(key string) string {
	switch strings.ToLower(key) {
	case "whatsapp":
		return "WhatsApp"
	case "manual":
		return "Manual / Direct"
	case "storefront", "web", "store":
		return "Web Storefront"
	case "telegram":
		return "Telegram"
	default:
		if key == "" {
			return "Manual / Direct"
		}
		return strings.ToUpper(key[:1]) + key[1:]
	}
}
