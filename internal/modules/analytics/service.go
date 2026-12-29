package analytics

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"github.com/kuipid01/bizup/internal/platform/access"
	"github.com/kuipid01/bizup/internal/platform/ai"
	"github.com/kuipid01/bizup/internal/platform/cache"
	"github.com/kuipid01/bizup/internal/platform/email"
	apperrors "github.com/kuipid01/bizup/internal/platform/errors"
	"github.com/kuipid01/bizup/internal/platform/media"
)

type EntitlementChecker interface {
	Entitlements(ctx context.Context, businessID uuid.UUID) (*access.BusinessEntitlements, error)
}

type AIUsageMeter interface {
	RecordAIUsage(ctx context.Context, businessID uuid.UUID, response ai.Response, occurredAt time.Time) error
}

type Service struct {
	repo          *Repository
	entitlements  EntitlementChecker
	aiProvider    ai.Provider
	aiMeter       AIUsageMeter
	cache         *cache.Client
	maxAIDatasets int
	mediaStore    media.Store
	mailer        *email.Mailer
	publicWebURL  string
	recapDir      string
	recapOrigin   string
	logger        *slog.Logger
	now           func() time.Time
	cancelMu      sync.Mutex
	cancelFuncs   map[uuid.UUID]context.CancelFunc
}

func NewService(repo *Repository, logger *slog.Logger) *Service {
	if logger == nil {
		logger = slog.Default()
	}
	return &Service{
		repo:          repo,
		aiProvider:    ai.Unavailable{},
		maxAIDatasets: defaultMaxDatasets,
		logger:        logger,
		now:           func() time.Time { return time.Now().UTC() },
		cancelFuncs:   make(map[uuid.UUID]context.CancelFunc),
	}
}

func (s *Service) SetEntitlements(checker EntitlementChecker) { s.entitlements = checker }
func (s *Service) SetAI(provider ai.Provider, meter AIUsageMeter) {
	if provider != nil {
		s.aiProvider = provider
	}
	s.aiMeter = meter
}
func (s *Service) SetCache(client *cache.Client)   { s.cache = client }
func (s *Service) SetMediaStore(store media.Store) { s.mediaStore = store }
func (s *Service) SetMailer(mailer *email.Mailer)  { s.mailer = mailer }
func (s *Service) SetPublicWebURL(url string) {
	s.publicWebURL = strings.TrimRight(strings.TrimSpace(url), "/")
}
func (s *Service) SetRecapStorage(dir, origin string) {
	s.recapDir = dir
	s.recapOrigin = strings.TrimRight(strings.TrimSpace(origin), "/")
}

func (s *Service) hasPremiumAnalytics(ctx context.Context, businessID uuid.UUID) (bool, error) {
	if s.entitlements == nil {
		return true, nil
	}
	ent, err := s.entitlements.Entitlements(ctx, businessID)
	if err != nil {
		return false, err
	}
	return ent.HasFeature("advanced_analytics"), nil
}

func (s *Service) requirePremiumAnalytics(ctx context.Context, businessID uuid.UUID) error {
	ok, err := s.hasPremiumAnalytics(ctx, businessID)
	if err != nil {
		return err
	}
	if !ok {
		return apperrors.WithCode(
			apperrors.Forbidden(fmt.Errorf("advanced_analytics entitlement is required")),
			"upgrade_required",
			"Upgrade to Growth or Business to unlock Advanced Analytics, AI Business Intelligence, and Monthly Business Recaps.",
		)
	}
	return nil
}

func (s *Service) resolveContext(ctx context.Context, businessID uuid.UUID, params QueryParams) (*BusinessProfile, PeriodWindow, string, []string, bool, error) {
	if businessID == uuid.Nil {
		return nil, PeriodWindow{}, "", nil, false, apperrors.Invalid(fmt.Errorf("business_id is required"))
	}
	profile, err := s.repo.GetBusinessProfile(ctx, businessID)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, PeriodWindow{}, "", nil, false, apperrors.NotFound(fmt.Errorf("business not found"))
		}
		return nil, PeriodWindow{}, "", nil, false, err
	}

	tzName, loc := ResolveTimezone(profile.Metadata, profile.Country)
	window, err := ResolvePeriodWindow(params.Range, params.From, params.To, params.Granularity, tzName, loc, s.now())
	if err != nil {
		return nil, PeriodWindow{}, "", nil, false, apperrors.Invalid(err)
	}

	currencies, err := s.repo.AvailableCurrencies(ctx, businessID, profile.Currency)
	if err != nil {
		return nil, PeriodWindow{}, "", nil, false, err
	}
	currency := strings.ToUpper(strings.TrimSpace(params.Currency))
	if currency == "" {
		currency = profile.Currency
	}
	if len(currency) != 3 {
		return nil, PeriodWindow{}, "", nil, false, apperrors.Invalid(fmt.Errorf("invalid currency code"))
	}

	premium, err := s.hasPremiumAnalytics(ctx, businessID)
	if err != nil {
		return nil, PeriodWindow{}, "", nil, false, err
	}
	return profile, window, currency, currencies, premium, nil
}

func (s *Service) buildMeta(ctx context.Context, businessID uuid.UUID, w PeriodWindow, currency string, currencies []string, premium, compare bool) PeriodMeta {
	freshAt := s.now().UTC()
	if snapAt, err := s.repo.LatestSnapshotAt(ctx, businessID, currency); err == nil && snapAt != nil {
		freshAt = snapAt.UTC()
	}
	meta := PeriodMeta{
		Range:               w.RangeKey,
		Granularity:         w.Granularity,
		Timezone:            w.Timezone,
		Currency:            currency,
		AvailableCurrencies: currencies,
		MixedCurrencies:     len(currencies) > 1,
		From:                w.LocalStart.Format("2006-01-02"),
		To:                  w.LocalEnd.AddDate(0, 0, -1).Format("2006-01-02"),
		Days:                w.Days,
		FreshnessAt:         freshAt.Format(time.RFC3339),
		PremiumEnabled:      premium,
	}
	if compare && premium {
		meta.PreviousFrom = w.PrevStartUTC.In(w.Location).Format("2006-01-02")
		meta.PreviousTo = w.PrevEndUTC.In(w.Location).AddDate(0, 0, -1).Format("2006-01-02")
	}
	return meta
}

// ── Section A: Business Overview ─────────────────────────────────────────────

func (s *Service) Overview(ctx context.Context, businessID uuid.UUID, params QueryParams) (*OverviewResponse, error) {
	_, w, currency, currencies, premium, err := s.resolveContext(ctx, businessID, params)
	if err != nil {
		return nil, err
	}
	// Starter plan retains current-period basic overview without multi-month historical comparisons.
	compare := params.Compare && premium
	if !premium && w.Days > 31 {
		w, err = ResolvePeriodWindow("30d", "", "", "day", w.Timezone, w.Location, s.now())
		if err != nil {
			return nil, err
		}
	}

	curOrd, err := s.repo.OrderWindowTotals(ctx, businessID, currency, w.StartUTC, w.EndUTC)
	if err != nil {
		return nil, err
	}
	curCust, err := s.repo.CustomerWindowMetrics(ctx, businessID, currency, w.StartUTC, w.EndUTC)
	if err != nil {
		return nil, err
	}
	curChan, _, err := s.repo.ChannelWindowMetrics(ctx, businessID, currency, w.StartUTC, w.EndUTC)
	if err != nil {
		return nil, err
	}
	trend, err := s.repo.OrderTimeSeries(ctx, businessID, currency, w.Timezone, w.Granularity, w.StartUTC, w.EndUTC)
	if err != nil {
		return nil, err
	}

	curNet := curOrd.PaidRevenue - curOrd.RefundedAmount
	curAOV := safeDiv(curOrd.PaidRevenue, curOrd.PaidOrders)
	curPayRate := safePercent(curOrd.PaidSuccessAttempt, curOrd.NonCancelledOrders)
	curConvRate := safePercent(curChan.LinkedOrdersCount, curChan.TotalConversations)

	resp := &OverviewResponse{
		Meta:                   s.buildMeta(ctx, businessID, w, currency, currencies, premium, compare),
		PaidRevenue:            DeltaMetric{Current: curOrd.PaidRevenue, Measurable: true},
		NetRevenue:             DeltaMetric{Current: curNet, Measurable: true},
		PaidOrders:             DeltaMetric{Current: curOrd.PaidOrders, Measurable: true},
		AverageOrderValue:      DeltaMetric{Current: curAOV, Measurable: true},
		TotalCustomers:         DeltaMetric{Current: curCust.TotalCustomers, Measurable: true},
		NewCustomers:           DeltaMetric{Current: curCust.NewCustomers, Measurable: true},
		ReturningCustomers:     DeltaMetric{Current: curCust.ReturningCustomers, Measurable: true},
		RefundedAmount:         DeltaMetric{Current: curOrd.RefundedAmount, Measurable: true},
		OutstandingPayments:    DeltaMetric{Current: curOrd.OutstandingMinor, Measurable: true},
		Conversations:          DeltaMetric{Current: curChan.TotalConversations, Measurable: true},
		ConversationConversion: FloatDeltaMetric{Current: round2(curConvRate), Measurable: true},
		PaymentSuccessRate:     FloatDeltaMetric{Current: round2(curPayRate), Measurable: true},
		Trend:                  trend,
	}

	if compare {
		prevOrd, err := s.repo.OrderWindowTotals(ctx, businessID, currency, w.PrevStartUTC, w.PrevEndUTC)
		if err != nil {
			return nil, err
		}
		prevCust, err := s.repo.CustomerWindowMetrics(ctx, businessID, currency, w.PrevStartUTC, w.PrevEndUTC)
		if err != nil {
			return nil, err
		}
		prevChan, _, err := s.repo.ChannelWindowMetrics(ctx, businessID, currency, w.PrevStartUTC, w.PrevEndUTC)
		if err != nil {
			return nil, err
		}

		prevNet := prevOrd.PaidRevenue - prevOrd.RefundedAmount
		prevAOV := safeDiv(prevOrd.PaidRevenue, prevOrd.PaidOrders)
		prevPayRate := safePercent(prevOrd.PaidSuccessAttempt, prevOrd.NonCancelledOrders)
		prevConvRate := safePercent(prevChan.LinkedOrdersCount, prevChan.TotalConversations)

		resp.PaidRevenue = makeIntDelta(curOrd.PaidRevenue, prevOrd.PaidRevenue)
		resp.NetRevenue = makeIntDelta(curNet, prevNet)
		resp.PaidOrders = makeIntDelta(curOrd.PaidOrders, prevOrd.PaidOrders)
		resp.AverageOrderValue = makeIntDelta(curAOV, prevAOV)
		resp.TotalCustomers = makeIntDelta(curCust.TotalCustomers, prevCust.TotalCustomers)
		resp.NewCustomers = makeIntDelta(curCust.NewCustomers, prevCust.NewCustomers)
		resp.ReturningCustomers = makeIntDelta(curCust.ReturningCustomers, prevCust.ReturningCustomers)
		resp.RefundedAmount = makeIntDelta(curOrd.RefundedAmount, prevOrd.RefundedAmount)
		resp.OutstandingPayments = makeIntDelta(curOrd.OutstandingMinor, prevOrd.OutstandingMinor)
		resp.Conversations = makeIntDelta(curChan.TotalConversations, prevChan.TotalConversations)
		resp.ConversationConversion = makeFloatDelta(round2(curConvRate), round2(prevConvRate))
		resp.PaymentSuccessRate = makeFloatDelta(round2(curPayRate), round2(prevPayRate))
	}

	resp.SummaryText = buildOverviewSummary(resp, currency)
	return resp, nil
}

// ── Section B: Revenue Intelligence ──────────────────────────────────────────

func (s *Service) Revenue(ctx context.Context, businessID uuid.UUID, params QueryParams) (*RevenueResponse, error) {
	if err := s.requirePremiumAnalytics(ctx, businessID); err != nil {
		return nil, err
	}
	_, w, currency, currencies, premium, err := s.resolveContext(ctx, businessID, params)
	if err != nil {
		return nil, err
	}

	curOrd, err := s.repo.OrderWindowTotals(ctx, businessID, currency, w.StartUTC, w.EndUTC)
	if err != nil {
		return nil, err
	}
	byMethod, err := s.repo.RevenueByPaymentMethod(ctx, businessID, currency, w.StartUTC, w.EndUTC)
	if err != nil {
		return nil, err
	}
	byChannel, err := s.repo.RevenueByChannel(ctx, businessID, currency, w.StartUTC, w.EndUTC)
	if err != nil {
		return nil, err
	}
	series, err := s.repo.OrderTimeSeries(ctx, businessID, currency, w.Timezone, w.Granularity, w.StartUTC, w.EndUTC)
	if err != nil {
		return nil, err
	}
	topProds, _, totalProdRev, err := s.repo.ProductPerformance(ctx, businessID, currency, w.StartUTC, w.EndUTC, w.PrevStartUTC, w.PrevEndUTC, "revenue", 3, 0)
	if err != nil {
		return nil, err
	}
	var top3Rev int64
	for _, p := range topProds {
		top3Rev += p.RevenueMinor
	}

	curNet := curOrd.PaidRevenue - curOrd.RefundedAmount
	curAOV := safeDiv(curOrd.PaidRevenue, curOrd.PaidOrders)

	resp := &RevenueResponse{
		Meta:                  s.buildMeta(ctx, businessID, w, currency, currencies, premium, params.Compare),
		GrossOrderValue:       DeltaMetric{Current: curOrd.GrossOrderValue, Measurable: true},
		PaidRevenue:           DeltaMetric{Current: curOrd.PaidRevenue, Measurable: true},
		Refunds:               DeltaMetric{Current: curOrd.RefundedAmount, Measurable: true},
		Discounts:             DeltaMetric{Current: curOrd.DiscountMinor, Measurable: true},
		DeliveryCharges:       DeltaMetric{Current: curOrd.DeliveryFeeMinor, Measurable: true},
		Taxes:                 DeltaMetric{Current: curOrd.TaxMinor, Measurable: true},
		NetRevenue:            DeltaMetric{Current: curNet, Measurable: true},
		NetRevenueFormula:     "Net Revenue = Paid Revenue - Refunded Amount (gross of COGS and expenses)",
		OutstandingPayments:   DeltaMetric{Current: curOrd.OutstandingMinor, Measurable: true},
		AverageOrderValue:     DeltaMetric{Current: curAOV, Measurable: true},
		ProfitAvailable:       false,
		ProfitUnavailableNote: "Profit and gross margin require per-product cost prices (COGS) and operating expense records, which are not yet stored in Bizup.",
		Top3ConcentrationPct:  round2(safePercent(top3Rev, totalProdRev)),
		ByPaymentMethod:       byMethod,
		ByChannel:             byChannel,
		TimeSeries:            series,
	}

	if params.Compare {
		prevOrd, err := s.repo.OrderWindowTotals(ctx, businessID, currency, w.PrevStartUTC, w.PrevEndUTC)
		if err != nil {
			return nil, err
		}
		prevSeries, err := s.repo.OrderTimeSeries(ctx, businessID, currency, w.Timezone, w.Granularity, w.PrevStartUTC, w.PrevEndUTC)
		if err != nil {
			return nil, err
		}
		prevNet := prevOrd.PaidRevenue - prevOrd.RefundedAmount
		prevAOV := safeDiv(prevOrd.PaidRevenue, prevOrd.PaidOrders)
		resp.GrossOrderValue = makeIntDelta(curOrd.GrossOrderValue, prevOrd.GrossOrderValue)
		resp.PaidRevenue = makeIntDelta(curOrd.PaidRevenue, prevOrd.PaidRevenue)
		resp.Refunds = makeIntDelta(curOrd.RefundedAmount, prevOrd.RefundedAmount)
		resp.Discounts = makeIntDelta(curOrd.DiscountMinor, prevOrd.DiscountMinor)
		resp.DeliveryCharges = makeIntDelta(curOrd.DeliveryFeeMinor, prevOrd.DeliveryFeeMinor)
		resp.Taxes = makeIntDelta(curOrd.TaxMinor, prevOrd.TaxMinor)
		resp.NetRevenue = makeIntDelta(curNet, prevNet)
		resp.OutstandingPayments = makeIntDelta(curOrd.OutstandingMinor, prevOrd.OutstandingMinor)
		resp.AverageOrderValue = makeIntDelta(curAOV, prevAOV)
		resp.PreviousSeries = prevSeries
	}
	return resp, nil
}

// ── Section C: Orders & Sales Intelligence ───────────────────────────────────

func (s *Service) Orders(ctx context.Context, businessID uuid.UUID, params QueryParams) (*OrdersResponse, error) {
	if err := s.requirePremiumAnalytics(ctx, businessID); err != nil {
		return nil, err
	}
	_, w, currency, currencies, premium, err := s.resolveContext(ctx, businessID, params)
	if err != nil {
		return nil, err
	}

	curOrd, err := s.repo.OrderWindowTotals(ctx, businessID, currency, w.StartUTC, w.EndUTC)
	if err != nil {
		return nil, err
	}
	bySource, err := s.repo.OrdersBySource(ctx, businessID, currency, w.StartUTC, w.EndUTC)
	if err != nil {
		return nil, err
	}
	heatmap, byWeekday, byHour, err := s.repo.OrdersHeatmap(ctx, businessID, currency, w.Timezone, w.StartUTC, w.EndUTC)
	if err != nil {
		return nil, err
	}
	series, err := s.repo.OrderTimeSeries(ctx, businessID, currency, w.Timezone, w.Granularity, w.StartUTC, w.EndUTC)
	if err != nil {
		return nil, err
	}

	curAOV := safeDiv(curOrd.PaidRevenue, curOrd.PaidOrders)
	curAvgItems := 0.0
	if curOrd.NonCancelledOrders > 0 {
		curAvgItems = round2(float64(curOrd.ItemsSold) / float64(curOrd.NonCancelledOrders))
	}
	curPayRate := round2(safePercent(curOrd.PaidSuccessAttempt, curOrd.NonCancelledOrders))
	curCancelRate := round2(safePercent(curOrd.CancelledOrders, curOrd.TotalOrders))
	curRefundRate := round2(safePercent(curOrd.RefundedOrders, curOrd.PaidSuccessAttempt))
	curCompleteRate := round2(safePercent(curOrd.CompletedOrders, curOrd.TotalOrders))

	funnel := []FunnelStep{
		{Key: "placed", Label: "Orders placed", Count: curOrd.TotalOrders, RatePct: 100},
		{Key: "non_cancelled", Label: "Not cancelled", Count: curOrd.NonCancelledOrders, RatePct: round2(safePercent(curOrd.NonCancelledOrders, curOrd.TotalOrders))},
		{Key: "paid", Label: "Payment confirmed", Count: curOrd.PaidOrders, RatePct: round2(safePercent(curOrd.PaidOrders, curOrd.TotalOrders))},
		{Key: "fulfilled", Label: "Fulfilled", Count: curOrd.FulfilledOrders, RatePct: round2(safePercent(curOrd.FulfilledOrders, curOrd.TotalOrders))},
		{Key: "completed", Label: "Completed", Count: curOrd.CompletedOrders, RatePct: round2(safePercent(curOrd.CompletedOrders, curOrd.TotalOrders))},
	}

	resp := &OrdersResponse{
		Meta:                s.buildMeta(ctx, businessID, w, currency, currencies, premium, params.Compare),
		TotalOrders:         DeltaMetric{Current: curOrd.TotalOrders, Measurable: true},
		PaidOrders:          DeltaMetric{Current: curOrd.PaidOrders, Measurable: true},
		PendingOrders:       DeltaMetric{Current: curOrd.PendingOrders, Measurable: true},
		CancelledOrders:     DeltaMetric{Current: curOrd.CancelledOrders, Measurable: true},
		FulfilledOrders:     DeltaMetric{Current: curOrd.FulfilledOrders, Measurable: true},
		CompletedOrders:     DeltaMetric{Current: curOrd.CompletedOrders, Measurable: true},
		AverageOrderValue:   DeltaMetric{Current: curAOV, Measurable: true},
		AvgItemsPerOrder:    FloatDeltaMetric{Current: curAvgItems, Measurable: true},
		PaymentSuccessRate:  FloatDeltaMetric{Current: curPayRate, Measurable: true},
		CancellationRate:    FloatDeltaMetric{Current: curCancelRate, Measurable: true},
		RefundRate:          FloatDeltaMetric{Current: curRefundRate, Measurable: true},
		OrderCompletionRate: FloatDeltaMetric{Current: curCompleteRate, Measurable: true},
		BySource:            bySource,
		ByHour:              byHour,
		ByWeekday:           byWeekday,
		Heatmap:             heatmap,
		Funnel:              funnel,
		TimeSeries:          series,
	}

	if params.Compare {
		prevOrd, err := s.repo.OrderWindowTotals(ctx, businessID, currency, w.PrevStartUTC, w.PrevEndUTC)
		if err != nil {
			return nil, err
		}
		prevAOV := safeDiv(prevOrd.PaidRevenue, prevOrd.PaidOrders)
		prevAvgItems := 0.0
		if prevOrd.NonCancelledOrders > 0 {
			prevAvgItems = round2(float64(prevOrd.ItemsSold) / float64(prevOrd.NonCancelledOrders))
		}
		resp.TotalOrders = makeIntDelta(curOrd.TotalOrders, prevOrd.TotalOrders)
		resp.PaidOrders = makeIntDelta(curOrd.PaidOrders, prevOrd.PaidOrders)
		resp.PendingOrders = makeIntDelta(curOrd.PendingOrders, prevOrd.PendingOrders)
		resp.CancelledOrders = makeIntDelta(curOrd.CancelledOrders, prevOrd.CancelledOrders)
		resp.FulfilledOrders = makeIntDelta(curOrd.FulfilledOrders, prevOrd.FulfilledOrders)
		resp.CompletedOrders = makeIntDelta(curOrd.CompletedOrders, prevOrd.CompletedOrders)
		resp.AverageOrderValue = makeIntDelta(curAOV, prevAOV)
		resp.AvgItemsPerOrder = makeFloatDelta(curAvgItems, prevAvgItems)
		resp.PaymentSuccessRate = makeFloatDelta(curPayRate, round2(safePercent(prevOrd.PaidSuccessAttempt, prevOrd.NonCancelledOrders)))
		resp.CancellationRate = makeFloatDelta(curCancelRate, round2(safePercent(prevOrd.CancelledOrders, prevOrd.TotalOrders)))
		resp.RefundRate = makeFloatDelta(curRefundRate, round2(safePercent(prevOrd.RefundedOrders, prevOrd.PaidSuccessAttempt)))
		resp.OrderCompletionRate = makeFloatDelta(curCompleteRate, round2(safePercent(prevOrd.CompletedOrders, prevOrd.TotalOrders)))
	}
	return resp, nil
}

// ── Section D: Product Intelligence ──────────────────────────────────────────

func (s *Service) Products(ctx context.Context, businessID uuid.UUID, params QueryParams) (*ProductsResponse, error) {
	if err := s.requirePremiumAnalytics(ctx, businessID); err != nil {
		return nil, err
	}
	_, w, currency, currencies, premium, err := s.resolveContext(ctx, businessID, params)
	if err != nil {
		return nil, err
	}

	best, _, totalProdRev, err := s.repo.ProductPerformance(ctx, businessID, currency, w.StartUTC, w.EndUTC, w.PrevStartUTC, w.PrevEndUTC, "revenue", 8, 0)
	if err != nil {
		return nil, err
	}
	worst, _, _, err := s.repo.ProductPerformance(ctx, businessID, currency, w.StartUTC, w.EndUTC, w.PrevStartUTC, w.PrevEndUTC, "worst", 5, 0)
	if err != nil {
		return nil, err
	}
	allProds, prodTotal, _, err := s.repo.ProductPerformance(ctx, businessID, currency, w.StartUTC, w.EndUTC, w.PrevStartUTC, w.PrevEndUTC, params.Sort, params.Limit, params.Offset)
	if err != nil {
		return nil, err
	}
	activeCount, err := s.repo.ActiveProductsCount(ctx, businessID)
	if err != nil {
		return nil, err
	}
	categories, err := s.repo.CategoryPerformance(ctx, businessID, currency, w.StartUTC, w.EndUTC)
	if err != nil {
		return nil, err
	}
	variants, err := s.repo.VariantPerformance(ctx, businessID, currency, w.StartUTC, w.EndUTC, 15)
	if err != nil {
		return nil, err
	}
	pairs, err := s.repo.FrequentlyBoughtTogether(ctx, businessID, currency, w.StartUTC, w.EndUTC, 8)
	if err != nil {
		return nil, err
	}

	var totalUnits int64
	var top3Rev int64
	for i, p := range best {
		if i < 3 {
			top3Rev += p.RevenueMinor
		}
	}
	for _, cat := range categories {
		totalUnits += cat.Count
	}
	top3Pct := round2(safePercent(top3Rev, totalProdRev))

	recs := buildProductRecommendations(best, pairs, top3Pct)

	return &ProductsResponse{
		Meta:                     s.buildMeta(ctx, businessID, w, currency, currencies, premium, params.Compare),
		TotalUnitsSold:           totalUnits,
		TotalProductRevenue:      totalProdRev,
		ActiveProductsCount:      activeCount,
		Top3ConcentrationPct:     top3Pct,
		ViewsAvailable:           false,
		ViewsUnavailableNote:     "Product view & add-to-cart funnel rates require storefront view telemetry, which is not yet instrumented.",
		BestSelling:              best,
		WorstPerforming:          worst,
		AllProducts:              allProds,
		ProductsTotal:            prodTotal,
		Categories:               categories,
		Variants:                 variants,
		FrequentlyBoughtTogether: pairs,
		Recommendations:          recs,
	}, nil
}

// ── Section E: Customer Intelligence ─────────────────────────────────────────

func (s *Service) Customers(ctx context.Context, businessID uuid.UUID, params QueryParams) (*CustomersResponse, error) {
	if err := s.requirePremiumAnalytics(ctx, businessID); err != nil {
		return nil, err
	}
	_, w, currency, currencies, premium, err := s.resolveContext(ctx, businessID, params)
	if err != nil {
		return nil, err
	}

	curCust, err := s.repo.CustomerWindowMetrics(ctx, businessID, currency, w.StartUTC, w.EndUTC)
	if err != nil {
		return nil, err
	}
	segments, list, total, err := s.repo.CustomerSegmentsAndList(ctx, businessID, currency, params.Segment, w.StartUTC, w.EndUTC, params.Limit, params.Offset)
	if err != nil {
		return nil, err
	}
	cohorts, err := s.repo.CustomerCohorts(ctx, businessID, currency, w.Timezone, w.EndUTC)
	if err != nil {
		return nil, err
	}
	series, err := s.repo.OrderTimeSeries(ctx, businessID, currency, w.Timezone, w.Granularity, w.StartUTC, w.EndUTC)
	if err != nil {
		return nil, err
	}

	repeatRate := round2(safePercent(curCust.RepeatBuyers, curCust.AllTimeBuyers))
	avgSpend := safeDiv(curCust.TotalPaidSpend, curCust.AllTimeBuyers)
	freq := 0.0
	if curCust.AllTimeBuyers > 0 {
		freq = round2(float64(curCust.TotalPaidOrderCount) / float64(curCust.AllTimeBuyers))
	}

	cohortsAvailable := len(cohorts) >= 2
	cohortsNote := ""
	if !cohortsAvailable {
		cohortsNote = "At least 2 monthly ordering cohorts are needed to display multi-month retention."
	}

	resp := &CustomersResponse{
		Meta:               s.buildMeta(ctx, businessID, w, currency, currencies, premium, params.Compare),
		TotalCustomers:     DeltaMetric{Current: curCust.TotalCustomers, Measurable: true},
		OrderingCustomers:  DeltaMetric{Current: curCust.OrderingCustomers, Measurable: true},
		NewCustomers:       DeltaMetric{Current: curCust.NewCustomers, Measurable: true},
		ReturningCustomers: DeltaMetric{Current: curCust.ReturningCustomers, Measurable: true},
		RepeatPurchaseRate: FloatDeltaMetric{Current: repeatRate, Measurable: true},
		AvgCustomerSpend:   DeltaMetric{Current: avgSpend, Measurable: true},
		PurchaseFrequency:  FloatDeltaMetric{Current: freq, Measurable: true},
		CustomerLTV:        DeltaMetric{Current: avgSpend, Measurable: true},
		DormantCustomers:   curCust.DormantCustomers,
		HighValueCustomers: curCust.HighValueCustomers,
		Segments:           segments,
		Customers:          list,
		CustomersTotal:     total,
		Cohorts:            cohorts,
		CohortsAvailable:   cohortsAvailable,
		CohortsNote:        cohortsNote,
		AcquisitionSeries:  series,
	}

	if params.Compare {
		prevCust, err := s.repo.CustomerWindowMetrics(ctx, businessID, currency, w.PrevStartUTC, w.PrevEndUTC)
		if err != nil {
			return nil, err
		}
		prevRepeat := round2(safePercent(prevCust.RepeatBuyers, prevCust.AllTimeBuyers))
		prevAvgSpend := safeDiv(prevCust.TotalPaidSpend, prevCust.AllTimeBuyers)
		prevFreq := 0.0
		if prevCust.AllTimeBuyers > 0 {
			prevFreq = round2(float64(prevCust.TotalPaidOrderCount) / float64(prevCust.AllTimeBuyers))
		}
		resp.TotalCustomers = makeIntDelta(curCust.TotalCustomers, prevCust.TotalCustomers)
		resp.OrderingCustomers = makeIntDelta(curCust.OrderingCustomers, prevCust.OrderingCustomers)
		resp.NewCustomers = makeIntDelta(curCust.NewCustomers, prevCust.NewCustomers)
		resp.ReturningCustomers = makeIntDelta(curCust.ReturningCustomers, prevCust.ReturningCustomers)
		resp.RepeatPurchaseRate = makeFloatDelta(repeatRate, prevRepeat)
		resp.AvgCustomerSpend = makeIntDelta(avgSpend, prevAvgSpend)
		resp.PurchaseFrequency = makeFloatDelta(freq, prevFreq)
		resp.CustomerLTV = makeIntDelta(avgSpend, prevAvgSpend)
	}

	return resp, nil
}

// ── Section F: Conversations & Channel Intelligence ──────────────────────────

func (s *Service) Channels(ctx context.Context, businessID uuid.UUID, params QueryParams) (*ChannelsResponse, error) {
	if err := s.requirePremiumAnalytics(ctx, businessID); err != nil {
		return nil, err
	}
	_, w, currency, currencies, premium, err := s.resolveContext(ctx, businessID, params)
	if err != nil {
		return nil, err
	}

	curChan, byChannel, err := s.repo.ChannelWindowMetrics(ctx, businessID, currency, w.StartUTC, w.EndUTC)
	if err != nil {
		return nil, err
	}
	series, err := s.repo.OrderTimeSeries(ctx, businessID, currency, w.Timezone, w.Granularity, w.StartUTC, w.EndUTC)
	if err != nil {
		return nil, err
	}

	convRate := round2(safePercent(curChan.LinkedOrdersCount, curChan.TotalConversations))
	respSecMetric := FloatDeltaMetric{Measurable: false, Unavailable: "No customer message + reply pairs recorded in this period."}
	if curChan.AvgFirstResponseSec != nil {
		respSecMetric = FloatDeltaMetric{Current: round2(*curChan.AvgFirstResponseSec), Measurable: true}
	}

	resp := &ChannelsResponse{
		Meta:                    s.buildMeta(ctx, businessID, w, currency, currencies, premium, params.Compare),
		ConversationsReceived:   DeltaMetric{Current: curChan.TotalConversations, Measurable: true},
		UnansweredConversations: DeltaMetric{Current: curChan.UnansweredConversations, Measurable: true},
		NeedsHumanCount:         curChan.NeedsHumanCount,
		AIClosedOrHandled:       curChan.AIHandledCount,
		HumanHandled:            curChan.HumanHandledCount,
		LinkedOrders:            DeltaMetric{Current: curChan.LinkedOrdersCount, Measurable: true},
		AttributedPaidRevenue:   DeltaMetric{Current: curChan.AttributedPaidRevenue, Measurable: true},
		ConversionRate:          FloatDeltaMetric{Current: convRate, Measurable: true},
		AvgFirstResponseSec:     respSecMetric,
		MedianFirstResponseSec:  curChan.MedianFirstResponseSec,
		AttributionNote:         "Orders are attributed to conversations strictly via explicit foreign keys (orders.conversation_id or conversations.active_order_id), never by temporal proximity.",
		ByChannel:               byChannel,
		Trend:                   series,
	}

	if params.Compare {
		prevChan, _, err := s.repo.ChannelWindowMetrics(ctx, businessID, currency, w.PrevStartUTC, w.PrevEndUTC)
		if err != nil {
			return nil, err
		}
		resp.ConversationsReceived = makeIntDelta(curChan.TotalConversations, prevChan.TotalConversations)
		resp.UnansweredConversations = makeIntDelta(curChan.UnansweredConversations, prevChan.UnansweredConversations)
		resp.LinkedOrders = makeIntDelta(curChan.LinkedOrdersCount, prevChan.LinkedOrdersCount)
		resp.AttributedPaidRevenue = makeIntDelta(curChan.AttributedPaidRevenue, prevChan.AttributedPaidRevenue)
		resp.ConversionRate = makeFloatDelta(convRate, round2(safePercent(prevChan.LinkedOrdersCount, prevChan.TotalConversations)))
		if curChan.AvgFirstResponseSec != nil && prevChan.AvgFirstResponseSec != nil {
			resp.AvgFirstResponseSec = makeFloatDelta(round2(*curChan.AvgFirstResponseSec), round2(*prevChan.AvgFirstResponseSec))
		}
	}
	return resp, nil
}

// ── Section G: Operations & Fulfillment ──────────────────────────────────────

func (s *Service) Operations(ctx context.Context, businessID uuid.UUID, params QueryParams) (*OperationsResponse, error) {
	if err := s.requirePremiumAnalytics(ctx, businessID); err != nil {
		return nil, err
	}
	_, w, currency, currencies, premium, err := s.resolveContext(ctx, businessID, params)
	if err != nil {
		return nil, err
	}

	curOps, reasons, err := s.repo.OperationsWindowMetrics(ctx, businessID, currency, w.StartUTC, w.EndUTC)
	if err != nil {
		return nil, err
	}

	delDen := curOps.DeliveredCount + curOps.FailedDeliveries + curOps.ReturnedDeliveries
	delRate := FloatDeltaMetric{Measurable: false, Unavailable: "No completed, failed, or returned deliveries in this period."}
	if delDen > 0 {
		delRate = FloatDeltaMetric{Current: round2(safePercent(curOps.DeliveredCount, delDen)), Measurable: true}
	}
	fulfillMetric := FloatDeltaMetric{Measurable: false, Unavailable: "No delivered jobs with timestamps in this period."}
	if curOps.AvgFulfillmentSec != nil {
		fulfillMetric = FloatDeltaMetric{Current: round2(*curOps.AvgFulfillmentSec), Measurable: true}
	}
	var assignToPickup, pickupToDeliver *int
	if curOps.AvgAssignToPickupSec != nil {
		v := int(*curOps.AvgAssignToPickupSec)
		assignToPickup = &v
	}
	if curOps.AvgPickupToDeliverSec != nil {
		v := int(*curOps.AvgPickupToDeliverSec)
		pickupToDeliver = &v
	}

	resp := &OperationsResponse{
		Meta:                    s.buildMeta(ctx, businessID, w, currency, currencies, premium, params.Compare),
		AwaitingFulfillment:     curOps.AwaitingFulfillment,
		FulfilledOrders:         DeltaMetric{Current: curOps.FulfilledOrders, Measurable: true},
		PendingDeliveries:       curOps.PendingDeliveries,
		DeliveredCount:          DeltaMetric{Current: curOps.DeliveredCount, Measurable: true},
		FailedDeliveries:        DeltaMetric{Current: curOps.FailedDeliveries, Measurable: true},
		ReturnedDeliveries:      curOps.ReturnedDeliveries,
		DeliverySuccessRate:     delRate,
		AvgFulfillmentSeconds:   fulfillMetric,
		AvgAssignToPickupSec:    assignToPickup,
		AvgPickupToDeliverSec:   pickupToDeliver,
		DelayedDeliveriesCount:  curOps.DelayedDeliveriesCount,
		PaymentBottleneckOrders: curOps.PaymentBottleneckOrders,
		PaymentBottleneckMinor:  curOps.PaymentBottleneckMinor,
		FailureReasons:          reasons,
		CarrierShipmentsTotal:   curOps.CarrierShipmentsTotal,
		CarrierDeliveredCount:   curOps.CarrierDeliveredCount,
	}

	if params.Compare {
		prevOps, _, err := s.repo.OperationsWindowMetrics(ctx, businessID, currency, w.PrevStartUTC, w.PrevEndUTC)
		if err != nil {
			return nil, err
		}
		resp.FulfilledOrders = makeIntDelta(curOps.FulfilledOrders, prevOps.FulfilledOrders)
		resp.DeliveredCount = makeIntDelta(curOps.DeliveredCount, prevOps.DeliveredCount)
		resp.FailedDeliveries = makeIntDelta(curOps.FailedDeliveries, prevOps.FailedDeliveries)
		prevDen := prevOps.DeliveredCount + prevOps.FailedDeliveries + prevOps.ReturnedDeliveries
		if delRate.Measurable && prevDen > 0 {
			resp.DeliverySuccessRate = makeFloatDelta(delRate.Current, round2(safePercent(prevOps.DeliveredCount, prevDen)))
		}
		if fulfillMetric.Measurable && prevOps.AvgFulfillmentSec != nil {
			resp.AvgFulfillmentSeconds = makeFloatDelta(fulfillMetric.Current, round2(*prevOps.AvgFulfillmentSec))
		}
	}
	return resp, nil
}

// ── Export CSV ───────────────────────────────────────────────────────────────

func (s *Service) ExportCSV(ctx context.Context, businessID uuid.UUID, section string, params QueryParams) ([]byte, string, error) {
	if err := s.requirePremiumAnalytics(ctx, businessID); err != nil {
		return nil, "", err
	}
	params.Compare = true
	var buf bytes.Buffer
	w := csv.NewWriter(&buf)

	switch strings.ToLower(strings.TrimSpace(section)) {
	case "products":
		params.Limit = 100
		data, err := s.Products(ctx, businessID, params)
		if err != nil {
			return nil, "", err
		}
		_ = w.Write([]string{"Product", "Category", "Units Sold", "Paid Orders", "Revenue (Minor)", "Avg Price (Minor)", "Refund Rate (%)", "Revenue Share (%)", "Stock Remaining"})
		for _, row := range data.AllProducts {
			stock := ""
			if row.StockRemaining != nil {
				stock = fmt.Sprintf("%d", *row.StockRemaining)
			}
			_ = w.Write([]string{
				row.ProductName, row.CategoryName,
				fmt.Sprintf("%d", row.UnitsSold), fmt.Sprintf("%d", row.PaidOrders),
				fmt.Sprintf("%d", row.RevenueMinor), fmt.Sprintf("%d", row.AvgSellMinor),
				fmt.Sprintf("%.2f", row.RefundRatePct), fmt.Sprintf("%.2f", row.RevenueSharePct),
				stock,
			})
		}
		w.Flush()
		return buf.Bytes(), fmt.Sprintf("bizup-products-%s.csv", data.Meta.From), nil

	case "customers":
		params.Limit = 100
		data, err := s.Customers(ctx, businessID, params)
		if err != nil {
			return nil, "", err
		}
		_ = w.Write([]string{"Customer", "Phone", "Email", "Segment", "Orders", "Paid Orders", "Total Spent (Minor)", "Avg Order (Minor)", "Days Since Last Order"})
		for _, row := range data.Customers {
			_ = w.Write([]string{
				row.Name, row.Phone, row.Email, row.Segment,
				fmt.Sprintf("%d", row.OrdersCount), fmt.Sprintf("%d", row.PaidOrdersCount),
				fmt.Sprintf("%d", row.TotalSpentMinor), fmt.Sprintf("%d", row.AvgOrderMinor),
				fmt.Sprintf("%d", row.DaysSinceLastOrder),
			})
		}
		w.Flush()
		return buf.Bytes(), fmt.Sprintf("bizup-customers-%s.csv", data.Meta.From), nil

	default: // revenue / overview timeseries
		data, err := s.Revenue(ctx, businessID, params)
		if err != nil {
			return nil, "", err
		}
		_ = w.Write([]string{"Date", "Currency", "Gross Order Value (Minor)", "Paid Revenue (Minor)", "Refunded (Minor)", "Net Revenue (Minor)", "Orders", "Paid Orders"})
		for _, pt := range data.TimeSeries {
			_ = w.Write([]string{
				pt.Bucket, data.Meta.Currency,
				fmt.Sprintf("%d", pt.GrossOrderValue), fmt.Sprintf("%d", pt.PaidRevenue),
				fmt.Sprintf("%d", pt.RefundedAmount), fmt.Sprintf("%d", pt.NetRevenue),
				fmt.Sprintf("%d", pt.Orders), fmt.Sprintf("%d", pt.PaidOrders),
			})
		}
		w.Flush()
		return buf.Bytes(), fmt.Sprintf("bizup-revenue-%s.csv", data.Meta.From), nil
	}
}

// ── Helpers ──────────────────────────────────────────────────────────────────

func makeIntDelta(cur, prev int64) DeltaMetric {
	var pct *float64
	if prev > 0 {
		v := round2(((float64(cur) - float64(prev)) / float64(prev)) * 100.0)
		pct = &v
	} else if cur > 0 && prev == 0 {
		v := 100.0
		pct = &v
	}
	return DeltaMetric{Current: cur, Previous: &prev, ChangePercent: pct, Measurable: true}
}

func makeFloatDelta(cur, prev float64) FloatDeltaMetric {
	var pct *float64
	if prev > 0 {
		v := round2(((cur - prev) / prev) * 100.0)
		pct = &v
	}
	return FloatDeltaMetric{Current: cur, Previous: &prev, ChangePercent: pct, Measurable: true}
}

func safeDiv(num, den int64) int64 {
	if den <= 0 {
		return 0
	}
	return num / den
}

func round2(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0
	}
	return math.Round(v*100) / 100
}

func buildOverviewSummary(resp *OverviewResponse, currency string) string {
	if resp.PaidOrders.Current == 0 && resp.Conversations.Current == 0 {
		return "No orders or conversations were recorded in this period yet."
	}
	parts := []string{
		fmt.Sprintf("%d paid orders (%s %s)", resp.PaidOrders.Current, formatMinorSummary(resp.PaidRevenue.Current, currency), currency),
	}
	if resp.PaidRevenue.ChangePercent != nil {
		dir := "up"
		val := *resp.PaidRevenue.ChangePercent
		if val < 0 {
			dir = "down"
			val = -val
		}
		parts = append(parts, fmt.Sprintf("paid revenue %s %.1f%% vs previous period", dir, val))
	}
	if resp.Conversations.Current > 0 {
		parts = append(parts, fmt.Sprintf("%d customer conversations (%.1f%% linked-order conversion)", resp.Conversations.Current, resp.ConversationConversion.Current))
	}
	if resp.OutstandingPayments.Current > 0 {
		parts = append(parts, fmt.Sprintf("%s %s awaiting payment", formatMinorSummary(resp.OutstandingPayments.Current, currency), currency))
	}
	return strings.Join(parts, " · ") + "."
}

func formatMinorSummary(minor int64, currency string) string {
	exp := 2
	switch strings.ToUpper(currency) {
	case "JPY", "KRW", "UGX", "RWF", "XOF", "XAF":
		exp = 0
	case "KWD", "BHD", "OMR", "JOD", "TND":
		exp = 3
	}
	if exp == 0 {
		return fmt.Sprintf("%d", minor)
	}
	div := math.Pow10(exp)
	return fmt.Sprintf("%.2f", float64(minor)/div)
}

func buildProductRecommendations(best []ProductPerformanceRow, pairs []ProductPairRow, top3Pct float64) []ProductRecommendation {
	recs := make([]ProductRecommendation, 0, 5)
	for _, p := range best {
		if p.StockRemaining != nil && *p.StockRemaining <= 5 && p.PaidOrders >= 2 {
			recs = append(recs, ProductRecommendation{
				Kind:        "restock",
				Title:       fmt.Sprintf("Restock %s soon", p.ProductName),
				Evidence:    fmt.Sprintf("Sold %d units across %d paid orders in this period with only %d unit(s) remaining in stock.", p.UnitsSold, p.PaidOrders, *p.StockRemaining),
				Action:      "Replenish variant inventory to avoid missed sales.",
				ProductID:   p.ProductID,
				ProductName: p.ProductName,
			})
		}
		if p.RefundRatePct >= 15 && (p.PaidOrders+p.RefundedOrders) >= 3 {
			recs = append(recs, ProductRecommendation{
				Kind:        "investigate_refunds",
				Title:       fmt.Sprintf("Review refunds on %s", p.ProductName),
				Evidence:    fmt.Sprintf("%.1f%% refund rate (%d refunded out of %d paid/refunded orders).", p.RefundRatePct, p.RefundedOrders, p.PaidOrders+p.RefundedOrders),
				Action:      "Verify product description accuracy, sizing/attribute specs, and packaging quality.",
				ProductID:   p.ProductID,
				ProductName: p.ProductName,
			})
		}
		if len(recs) >= 4 {
			break
		}
	}
	if len(pairs) > 0 {
		top := pairs[0]
		recs = append(recs, ProductRecommendation{
			Kind:        "bundle",
			Title:       fmt.Sprintf("Bundle %s + %s", top.ProductAName, top.ProductBName),
			Evidence:    fmt.Sprintf("Purchased together in %d orders during this period.", top.CoOrders),
			Action:      "Feature as a WhatsApp AI cross-sell recommendation or bundled offer.",
			ProductID:   &top.ProductAID,
			ProductName: top.ProductAName,
		})
	}
	if top3Pct >= 65 && len(best) >= 3 {
		recs = append(recs, ProductRecommendation{
			Kind:     "catalog_diversity",
			Title:    "High revenue concentration in top 3 products",
			Evidence: fmt.Sprintf("Your top 3 products generated %.1f%% of paid product revenue.", top3Pct),
			Action:   "Promote mid-tier items in email campaigns and AI product suggestions to reduce single-SKU risk.",
		})
	}
	return recs
}

func jsonRawOrEmpty(v any) []byte {
	b, err := json.Marshal(v)
	if err != nil {
		return []byte("{}")
	}
	return b
}
