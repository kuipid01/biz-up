package analytics

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/kuipid01/bizup/internal/database/models"
	"github.com/kuipid01/bizup/internal/platform/ai"
	apperrors "github.com/kuipid01/bizup/internal/platform/errors"
)

type groundedBusinessContext struct {
	BusinessName string              `json:"business_name"`
	BusinessType string              `json:"business_type"`
	Currency     string              `json:"currency"`
	Timezone     string              `json:"timezone"`
	PeriodFrom   string              `json:"period_from"`
	PeriodTo     string              `json:"period_to"`
	PreviousFrom string              `json:"previous_from,omitempty"`
	PreviousTo   string              `json:"previous_to,omitempty"`
	Overview     *OverviewResponse   `json:"overview"`
	Revenue      *RevenueResponse    `json:"revenue"`
	Orders       *OrdersResponse     `json:"orders"`
	TopProducts  []ProductPerformanceRow `json:"top_products"`
	WorstProducts []ProductPerformanceRow `json:"worst_products"`
	Customers    *CustomersResponse  `json:"customers"`
	Channels     *ChannelsResponse   `json:"channels"`
	Operations   *OperationsResponse `json:"operations"`
	Limitations  []string            `json:"known_data_limitations"`
}

func (s *Service) Analyze(ctx context.Context, businessID uuid.UUID, userID *uuid.UUID, question string, params QueryParams) (*AIAnalysisResult, error) {
	if err := s.requirePremiumAnalytics(ctx, businessID); err != nil {
		return nil, err
	}
	question = strings.TrimSpace(question)
	if question == "" {
		question = "Give me an executive briefing of how my business performed, what changed, and what I should focus on next."
	}
	if len([]rune(question)) > 1000 {
		return nil, apperrors.Invalid(fmt.Errorf("question must be 1000 characters or fewer"))
	}

	params.Compare = true
	profile, w, currency, _, _, err := s.resolveContext(ctx, businessID, params)
	if err != nil {
		return nil, err
	}

	overview, err := s.Overview(ctx, businessID, params)
	if err != nil {
		return nil, err
	}
	revenue, err := s.Revenue(ctx, businessID, params)
	if err != nil {
		return nil, err
	}
	ordersData, err := s.Orders(ctx, businessID, params)
	if err != nil {
		return nil, err
	}
	prodParams := params
	prodParams.Limit = 8
	productsData, err := s.Products(ctx, businessID, prodParams)
	if err != nil {
		return nil, err
	}
	custParams := params
	custParams.Limit = 10
	customersData, err := s.Customers(ctx, businessID, custParams)
	if err != nil {
		return nil, err
	}
	channelsData, err := s.Channels(ctx, businessID, params)
	if err != nil {
		return nil, err
	}
	opsData, err := s.Operations(ctx, businessID, params)
	if err != nil {
		return nil, err
	}

	// Strip heavy row arrays before sending context to the model.
	custCompact := *customersData
	custCompact.Customers = nil
	custCompact.AcquisitionSeries = nil
	revCompact := *revenue
	revCompact.TimeSeries = nil
	revCompact.PreviousSeries = nil
	ordCompact := *ordersData
	ordCompact.Heatmap = nil
	ordCompact.ByHour = nil
	ordCompact.TimeSeries = nil
	ovCompact := *overview
	ovCompact.Trend = nil
	chCompact := *channelsData
	chCompact.Trend = nil

	bundle := groundedBusinessContext{
		BusinessName:  profile.Name,
		BusinessType:  profile.BusinessType,
		Currency:      currency,
		Timezone:      w.Timezone,
		PeriodFrom:    overview.Meta.From,
		PeriodTo:      overview.Meta.To,
		PreviousFrom:  overview.Meta.PreviousFrom,
		PreviousTo:    overview.Meta.PreviousTo,
		Overview:      &ovCompact,
		Revenue:       &revCompact,
		Orders:        &ordCompact,
		TopProducts:   productsData.BestSelling,
		WorstProducts: productsData.WorstPerforming,
		Customers:     &custCompact,
		Channels:      &chCompact,
		Operations:    opsData,
		Limitations: []string{
			revenue.ProfitUnavailableNote,
			productsData.ViewsUnavailableNote,
			channelsData.AttributionNote,
		},
	}

	result := s.runAIAnalysis(ctx, businessID, question, bundle)

	if encoded, err := json.Marshal(result); err == nil {
		_ = s.repo.SaveAIQuery(ctx, &AIQuery{
			ID:           uuid.New(),
			BusinessID:   businessID,
			UserID:       userID,
			Question:     question,
			PeriodKey:    overview.Meta.From + ".." + overview.Meta.To,
			Currency:     currency,
			ResponseJSON: models.JSONB(encoded),
			Provider:     result.Provider,
			Model:        result.Model,
			CreatedAt:    s.now().UTC(),
		})
	}
	return result, nil
}

func (s *Service) AIHistory(ctx context.Context, businessID uuid.UUID, limit int) ([]AIQuery, error) {
	if err := s.requirePremiumAnalytics(ctx, businessID); err != nil {
		return nil, err
	}
	return s.repo.ListAIQueries(ctx, businessID, limit)
}

func (s *Service) runAIAnalysis(ctx context.Context, businessID uuid.UUID, question string, bundle groundedBusinessContext) *AIAnalysisResult {
	bundleJSON, _ := json.Marshal(bundle)
	cited := map[string]any{
		"currency":                   bundle.Currency,
		"period":                     bundle.PeriodFrom + " to " + bundle.PeriodTo,
		"paid_revenue_minor":         bundle.Overview.PaidRevenue.Current,
		"net_revenue_minor":          bundle.Overview.NetRevenue.Current,
		"paid_orders":                bundle.Overview.PaidOrders.Current,
		"average_order_value_minor":  bundle.Overview.AverageOrderValue.Current,
		"new_customers":              bundle.Overview.NewCustomers.Current,
		"returning_customers":        bundle.Overview.ReturningCustomers.Current,
		"dormant_customers":          bundle.Customers.DormantCustomers,
		"conversations":              bundle.Overview.Conversations.Current,
		"conversation_conversion":    bundle.Overview.ConversationConversion.Current,
		"payment_success_rate":       bundle.Orders.PaymentSuccessRate.Current,
	}

	if s.aiProvider != nil {
		prompt := fmt.Sprintf(
			"Merchant Question:\n%s\n\nVerified Business Analytics Data (monetary values are integer minor units of %s):\n%s",
			question, bundle.Currency, string(bundleJSON),
		)
		resp, err := s.aiProvider.GenerateStructured(ctx, ai.Request{
			SystemInstruction: aiAnalystSystemPrompt,
			Prompt:            prompt,
			Schema:            aiAnalystSchema(),
			Temperature:       0.2,
		})
		if err == nil {
			if s.aiMeter != nil {
				_ = s.aiMeter.RecordAIUsage(ctx, businessID, resp, s.now().UTC())
			}
			var parsed AIAnalysisResult
			if json.Unmarshal(resp.JSON, &parsed) == nil && strings.TrimSpace(parsed.Summary) != "" {
				parsed.Grounded = true
				parsed.Provider = resp.Provider
				parsed.Model = resp.Model
				parsed.CitedMetrics = cited
				parsed.GeneratedAt = s.now().UTC().Format(time.RFC3339)
				if len(parsed.DataLimitations) == 0 {
					parsed.DataLimitations = bundle.Limitations
				}
				return &parsed
			}
		} else if err != ai.ErrNotConfigured {
			s.log().Warn("ai business analyst failed, using deterministic fallback", "business_id", businessID, "error", err)
		}
	}

	return deterministicAnalysis(question, bundle, cited, s.now().UTC())
}

func deterministicAnalysis(question string, b groundedBusinessContext, cited map[string]any, now time.Time) *AIAnalysisResult {
	facts := make([]AIInsightItem, 0, 6)
	hyps := make([]AIInsightItem, 0, 3)
	recs := make([]AIInsightItem, 0, 4)
	priorities := make([]string, 0, 4)

	revStr := fmt.Sprintf("%s %s", formatMinorSummary(b.Overview.PaidRevenue.Current, b.Currency), b.Currency)
	revDeltaText := ""
	if b.Overview.PaidRevenue.ChangePercent != nil {
		revDeltaText = fmt.Sprintf(" (%+.1f%% vs previous period)", *b.Overview.PaidRevenue.ChangePercent)
	}
	facts = append(facts, AIInsightItem{
		Category: "growth",
		Title:    "Paid & Net Revenue",
		Detail:   fmt.Sprintf("Paid revenue was %s%s across %d paid orders (AOV %s %s). Net revenue after %s %s refunds was %s %s.", revStr, revDeltaText, b.Overview.PaidOrders.Current, formatMinorSummary(b.Overview.AverageOrderValue.Current, b.Currency), b.Currency, formatMinorSummary(b.Overview.RefundedAmount.Current, b.Currency), b.Currency, formatMinorSummary(b.Overview.NetRevenue.Current, b.Currency), b.Currency),
		Metric:   revStr,
	})

	if len(b.TopProducts) > 0 {
		top := b.TopProducts[0]
		facts = append(facts, AIInsightItem{
			Category: "product",
			Title:    "Top-performing product",
			Detail:   fmt.Sprintf("%s led product revenue with %s %s across %d units sold (%.1f%% of product revenue).", top.ProductName, formatMinorSummary(top.RevenueMinor, b.Currency), b.Currency, top.UnitsSold, top.RevenueSharePct),
			Metric:   fmt.Sprintf("%d units", top.UnitsSold),
		})
		if b.Revenue.Top3ConcentrationPct >= 60 {
			hyps = append(hyps, AIInsightItem{
				Category: "product",
				Title:    "High concentration in top 3 SKUs",
				Detail:   fmt.Sprintf("Your top 3 products account for %.1f%% of product revenue, meaning stockouts or demand dips on those items could swing overall revenue sharply.", b.Revenue.Top3ConcentrationPct),
			})
		}
	}

	facts = append(facts, AIInsightItem{
		Category: "customer",
		Title:    "Customer acquisition & retention",
		Detail:   fmt.Sprintf("%d new customers and %d returning customers ordered in this window. All-time repeat purchase rate is %.1f%%, with %d dormant buyers (60d+ inactive).", b.Overview.NewCustomers.Current, b.Overview.ReturningCustomers.Current, b.Customers.RepeatPurchaseRate.Current, b.Customers.DormantCustomers),
		Metric:   fmt.Sprintf("%.1f%% repeat", b.Customers.RepeatPurchaseRate.Current),
	})

	facts = append(facts, AIInsightItem{
		Category: "operations",
		Title:    "Channel attribution & payment conversion",
		Detail:   fmt.Sprintf("%d conversations generated %d explicitly linked orders (%.1f%% conversion). Payment success rate across non-cancelled orders is %.1f%%, with %s %s currently outstanding.", b.Overview.Conversations.Current, b.Channels.LinkedOrders.Current, b.Channels.ConversionRate.Current, b.Orders.PaymentSuccessRate.Current, formatMinorSummary(b.Overview.OutstandingPayments.Current, b.Currency), b.Currency),
	})

	if b.Overview.OutstandingPayments.Current > 0 || b.Operations.PaymentBottleneckOrders > 0 {
		hyps = append(hyps, AIInsightItem{
			Category: "risk",
			Title:    "Unpaid orders may be slowing cash collection",
			Detail:   fmt.Sprintf("%d non-cancelled orders have been awaiting payment for over 24 hours (%s %s total). Pending bank transfers or unconfirmed COD can explain a gap between gross order value and paid revenue.", b.Operations.PaymentBottleneckOrders, formatMinorSummary(b.Operations.PaymentBottleneckMinor, b.Currency), b.Currency),
		})
		recs = append(recs, AIInsightItem{
			Category: "operations",
			Title:    "Follow up on overdue unpaid orders",
			Detail:   fmt.Sprintf("Send automated payment reminders to the %d pending orders older than 24h to recover up to %s %s.", b.Operations.PaymentBottleneckOrders, formatMinorSummary(b.Operations.PaymentBottleneckMinor, b.Currency), b.Currency),
		})
		priorities = append(priorities, fmt.Sprintf("Recover %s %s in unpaid pending orders.", formatMinorSummary(b.Overview.OutstandingPayments.Current, b.Currency), b.Currency))
	}

	if b.Customers.DormantCustomers > 0 {
		recs = append(recs, AIInsightItem{
			Category: "customer",
			Title:    "Re-engage dormant buyers",
			Detail:   fmt.Sprintf("Target your %d dormant customers (60+ days since last order) with an Email Studio win-back campaign featuring your top-selling items.", b.Customers.DormantCustomers),
		})
		priorities = append(priorities, fmt.Sprintf("Run a win-back campaign for %d dormant customers.", b.Customers.DormantCustomers))
	}

	if b.Channels.UnansweredConversations.Current > 0 {
		recs = append(recs, AIInsightItem{
			Category: "operations",
			Title:    "Clear unanswered customer conversations",
			Detail:   fmt.Sprintf("%d conversations need attention or remain unread. Faster first replies protect chat-to-order conversion.", b.Channels.UnansweredConversations.Current),
		})
		priorities = append(priorities, fmt.Sprintf("Reply to %d unanswered customer chats in the Inbox.", b.Channels.UnansweredConversations.Current))
	}

	if len(priorities) == 0 {
		priorities = append(priorities, "Continue monitoring daily paid revenue, top product stock levels, and conversation conversion.")
	}

	headline := fmt.Sprintf("%s generated %s in paid revenue from %s to %s", b.BusinessName, revStr, b.PeriodFrom, b.PeriodTo)
	summary := fmt.Sprintf("Grounded response to %q: %s%s across %d paid orders. Net revenue was %s %s after %s %s in refunds.",
		question, revStr, revDeltaText, b.Overview.PaidOrders.Current,
		formatMinorSummary(b.Overview.NetRevenue.Current, b.Currency), b.Currency,
		formatMinorSummary(b.Overview.RefundedAmount.Current, b.Currency), b.Currency)

	return &AIAnalysisResult{
		Headline:        headline,
		Summary:         summary,
		ObservedFacts:   facts,
		Hypotheses:      hyps,
		Recommendations: recs,
		NextPriorities:  priorities,
		DataLimitations: b.Limitations,
		CitedMetrics:    cited,
		Grounded:        true,
		Provider:        "deterministic",
		Model:           "grounded-metrics-v1",
		GeneratedAt:     now.Format(time.RFC3339),
	}
}

const aiAnalystSystemPrompt = `You are Bizup's Senior Business Intelligence Analyst.
You MUST ONLY use the verified aggregated metrics JSON provided in the prompt.
Strict integrity rules:
1. NEVER invent numbers, percentages, product names, or causal claims not supported by the provided JSON.
2. Convert minor units accurately when speaking in currency (divide by 100 for 2-decimal currencies like NGN/GHS/KES/ZAR/USD; 0 decimals for UGX/RWF/XOF). Always show the currency code.
3. Explicitly separate:
   - observed_facts: direct measurements from the JSON
   - hypotheses: plausible reasons why a change occurred, phrased carefully ("may be", "suggests")
   - recommendations: concrete, actionable next steps inside Bizup (Inbox, Orders, Products, Email Studio, Delivery Hub)
4. NEVER refer to revenue as profit. If asked about profit or product views, cite known_data_limitations honestly.
5. Answer the merchant's specific question directly in headline and summary.`

func aiAnalystSchema() map[string]any {
	insightItem := map[string]any{
		"type": "OBJECT",
		"properties": map[string]any{
			"category": map[string]any{"type": "STRING"},
			"title":    map[string]any{"type": "STRING"},
			"detail":   map[string]any{"type": "STRING"},
			"metric":   map[string]any{"type": "STRING"},
		},
		"required": []string{"category", "title", "detail"},
	}
	return map[string]any{
		"type": "OBJECT",
		"properties": map[string]any{
			"headline":        map[string]any{"type": "STRING"},
			"summary":         map[string]any{"type": "STRING"},
			"observed_facts":  map[string]any{"type": "ARRAY", "items": insightItem},
			"hypotheses":      map[string]any{"type": "ARRAY", "items": insightItem},
			"recommendations": map[string]any{"type": "ARRAY", "items": insightItem},
			"next_priorities": map[string]any{"type": "ARRAY", "items": map[string]any{"type": "STRING"}},
			"data_limitations": map[string]any{"type": "ARRAY", "items": map[string]any{"type": "STRING"}},
		},
		"required": []string{"headline", "summary", "observed_facts", "hypotheses", "recommendations", "next_priorities"},
	}
}
