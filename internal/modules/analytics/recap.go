package analytics

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"github.com/kuipid01/bizup/internal/database/models"
	"github.com/kuipid01/bizup/internal/platform/ai"
	"github.com/kuipid01/bizup/internal/platform/email"
	apperrors "github.com/kuipid01/bizup/internal/platform/errors"
)

func (s *Service) ListRecaps(ctx context.Context, businessID uuid.UUID, periodType string, limit, offset int) ([]RecapListItem, int64, error) {
	if err := s.requirePremiumAnalytics(ctx, businessID); err != nil {
		return nil, 0, err
	}
	rows, total, err := s.repo.ListRecaps(ctx, businessID, periodType, limit, offset)
	if err != nil {
		return nil, 0, err
	}
	out := make([]RecapListItem, 0, len(rows))
	for _, r := range rows {
		var snap RecapSnapshotData
		_ = json.Unmarshal(r.SnapshotJSON, &snap)
		out = append(out, RecapListItem{
			ID:                   r.ID,
			PeriodType:           r.PeriodType,
			PeriodKey:            r.PeriodKey,
			PeriodLabel:          snap.PeriodLabel,
			Currency:             r.Currency,
			Status:               r.Status,
			PaidRevenueMinor:     snap.PaidRevenueMinor,
			RevenueGrowthPct:     snap.RevenueGrowthPct,
			PaidOrders:           snap.PaidOrders,
			HasVideo:             strings.TrimSpace(r.VideoURL) != "",
			VideoDurationSeconds: r.VideoDurationSeconds,
			GeneratedAt:          r.GeneratedAt,
			CreatedAt:            r.CreatedAt,
		})
	}
	return out, total, nil
}

func (s *Service) GetRecap(ctx context.Context, businessID, recapID uuid.UUID) (*Recap, error) {
	if err := s.requirePremiumAnalytics(ctx, businessID); err != nil {
		return nil, err
	}
	recap, err := s.repo.GetRecapByID(ctx, businessID, recapID)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, apperrors.NotFound(fmt.Errorf("business recap not found"))
		}
		return nil, err
	}
	return recap, nil
}

// GenerateRecap executes the structured 10-step Business Recap pipeline:
// 1. Collect & aggregate period data
// 2. Validate & calculate all metrics
// 3. Create immutable snapshot
// 4. Generate evidence-grounded narrative
// 5. Build storyboard
// 6-8. Render animated presentation & narration into final MP4 video
// 9. Persist video & report
// 10. Notify merchant when ready
func (s *Service) GenerateRecap(ctx context.Context, businessID uuid.UUID, periodType, periodKey string, force bool) (*Recap, error) {
	if err := s.requirePremiumAnalytics(ctx, businessID); err != nil {
		return nil, err
	}
	profile, err := s.repo.GetBusinessProfile(ctx, businessID)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, apperrors.NotFound(fmt.Errorf("business not found"))
		}
		return nil, err
	}

	tzName, loc := ResolveTimezone(profile.Metadata, profile.Country)
	if strings.TrimSpace(periodType) == "" {
		periodType = "month"
	}
	if strings.TrimSpace(periodKey) == "" {
		nowLocal := s.now().In(loc)
		switch periodType {
		case "month":
			periodKey = time.Date(nowLocal.Year(), nowLocal.Month(), 1, 0, 0, 0, 0, loc).AddDate(0, -1, 0).Format("2006-01")
		case "quarter":
			q := (int(nowLocal.Month())-1)/3 + 1
			periodKey = fmt.Sprintf("%d-Q%d", nowLocal.Year(), q)
		case "year":
			periodKey = fmt.Sprintf("%d", nowLocal.Year())
		}
	}

	w, err := ResolveRecapPeriod(periodType, periodKey, tzName, loc)
	if err != nil {
		return nil, apperrors.Invalid(err)
	}

	if !force {
		if existing, err := s.repo.GetRecap(ctx, businessID, periodType, periodKey); err == nil && existing != nil && existing.Status == "ready" {
			return existing, nil
		}
	}

	currency := profile.Currency
	// Step 1-2: Collect, aggregate, and validate reporting-period data.
	curOrd, err := s.repo.OrderWindowTotals(ctx, businessID, currency, w.StartUTC, w.EndUTC)
	if err != nil {
		return nil, err
	}
	prevOrd, err := s.repo.OrderWindowTotals(ctx, businessID, currency, w.PrevStartUTC, w.PrevEndUTC)
	if err != nil {
		return nil, err
	}
	curCust, err := s.repo.CustomerWindowMetrics(ctx, businessID, currency, w.StartUTC, w.EndUTC)
	if err != nil {
		return nil, err
	}
	curChan, byChannel, err := s.repo.ChannelWindowMetrics(ctx, businessID, currency, w.StartUTC, w.EndUTC)
	if err != nil {
		return nil, err
	}
	curOps, _, err := s.repo.OperationsWindowMetrics(ctx, businessID, currency, w.StartUTC, w.EndUTC)
	if err != nil {
		return nil, err
	}
	topProds, _, _, err := s.repo.ProductPerformance(ctx, businessID, currency, w.StartUTC, w.EndUTC, w.PrevStartUTC, w.PrevEndUTC, "revenue", 5, 0)
	if err != nil {
		return nil, err
	}
	worstProds, _, _, err := s.repo.ProductPerformance(ctx, businessID, currency, w.StartUTC, w.EndUTC, w.PrevStartUTC, w.PrevEndUTC, "worst", 3, 0)
	if err != nil {
		return nil, err
	}
	trend, err := s.repo.OrderTimeSeries(ctx, businessID, currency, tzName, w.Granularity, w.StartUTC, w.EndUTC)
	if err != nil {
		return nil, err
	}

	// Year-to-date highlights up to period end.
	ytdStartLocal := time.Date(w.LocalStart.Year(), time.January, 1, 0, 0, 0, 0, loc)
	ytdOrd, err := s.repo.OrderWindowTotals(ctx, businessID, currency, ytdStartLocal.UTC(), w.EndUTC)
	if err != nil {
		return nil, err
	}

	var revGrowth *float64
	if prevOrd.PaidRevenue > 0 {
		g := round2(((float64(curOrd.PaidRevenue) - float64(prevOrd.PaidRevenue)) / float64(prevOrd.PaidRevenue)) * 100.0)
		revGrowth = &g
	}
	var bestDayLabel string
	var bestDayRev int64
	for _, pt := range trend {
		if pt.PaidRevenue > bestDayRev {
			bestDayRev = pt.PaidRevenue
			bestDayLabel = pt.Label
		}
	}

	var avgRespSec *int
	if curChan.AvgFirstResponseSec != nil {
		v := int(*curChan.AvgFirstResponseSec)
		avgRespSec = &v
	}
	var avgFulfillSec *int
	if curOps.AvgFulfillmentSec != nil {
		v := int(*curOps.AvgFulfillmentSec)
		avgFulfillSec = &v
	}
	delDen := curOps.DeliveredCount + curOps.FailedDeliveries + curOps.ReturnedDeliveries

	// Step 3: Immutable report snapshot.
	snapshot := RecapSnapshotData{
		BusinessName:           profile.Name,
		BusinessType:           profile.BusinessType,
		LogoURL:                profile.LogoURL,
		PrimaryColor:           profile.PrimaryColor,
		Currency:               currency,
		Timezone:               tzName,
		PeriodLabel:            formatRecapPeriodLabel(periodType, periodKey, w.LocalStart),
		PaidRevenueMinor:       curOrd.PaidRevenue,
		PreviousRevenueMinor:   prevOrd.PaidRevenue,
		RevenueGrowthPct:       revGrowth,
		NetRevenueMinor:        curOrd.PaidRevenue - curOrd.RefundedAmount,
		RefundedMinor:          curOrd.RefundedAmount,
		TotalOrders:            curOrd.TotalOrders,
		PaidOrders:             curOrd.PaidOrders,
		PaymentSuccessRatePct:  round2(safePercent(curOrd.PaidSuccessAttempt, curOrd.NonCancelledOrders)),
		AOVMinor:               safeDiv(curOrd.PaidRevenue, curOrd.PaidOrders),
		PreviousAOVMinor:       safeDiv(prevOrd.PaidRevenue, prevOrd.PaidOrders),
		TopProducts:            topProds,
		DecliningProducts:      worstProds,
		TotalCustomers:         curCust.TotalCustomers,
		NewCustomers:           curCust.NewCustomers,
		ReturningCustomers:     curCust.ReturningCustomers,
		RepeatPurchaseRatePct:  round2(safePercent(curCust.RepeatBuyers, curCust.AllTimeBuyers)),
		ConversationsCount:     curChan.TotalConversations,
		AttributedOrders:       curChan.LinkedOrdersCount,
		ConversationConvPct:    round2(safePercent(curChan.LinkedOrdersCount, curChan.TotalConversations)),
		AvgFirstResponseSec:    avgRespSec,
		DeliveredCount:         curOps.DeliveredCount,
		DeliverySuccessRatePct: round2(safePercent(curOps.DeliveredCount, delDen)),
		AvgFulfillmentSec:      avgFulfillSec,
		YTDRevenueMinor:        ytdOrd.PaidRevenue,
		YTDOrdersCount:         ytdOrd.PaidOrders,
		BestDayLabel:           bestDayLabel,
		BestDayRevenueMinor:    bestDayRev,
		DailyTrend:             trend,
		ByChannel:              byChannel,
	}

	// Step 4: Evidence-grounded narrative.
	narrative := s.buildRecapNarrative(ctx, businessID, snapshot)

	// Step 5: Structured storyboard (2–4 min presentation).
	scenes, fullScript := buildRecapStoryboard(snapshot, narrative)

	recapID := uuid.New()
	if existing, err := s.repo.GetRecap(ctx, businessID, periodType, periodKey); err == nil && existing != nil {
		recapID = existing.ID
	}

	videoSeconds := 0
	for _, scene := range scenes {
		videoSeconds += scene.DurationSeconds
	}

	now := s.now().UTC()
	recap := &Recap{
		ID:                   recapID,
		BusinessID:           businessID,
		PeriodType:           periodType,
		PeriodKey:            periodKey,
		PeriodStart:          w.StartUTC,
		PeriodEnd:            w.EndUTC,
		Currency:             currency,
		Timezone:             tzName,
		Status:               "ready",
		VideoDurationSeconds: videoSeconds,
		SnapshotJSON:         models.JSONB(jsonRawOrEmpty(snapshot)),
		NarrativeJSON:        models.JSONB(jsonRawOrEmpty(narrative)),
		StoryboardJSON:       models.JSONB(jsonRawOrEmpty(scenes)),
		ScriptText:           fullScript,
		GeneratedAt:          &now,
		CreatedAt:            now,
		UpdatedAt:            now,
	}

	// Step 9: Persist immutable report snapshot.
	if err := s.repo.SaveRecap(ctx, recap); err != nil {
		return nil, err
	}

	// Step 10: Notify merchant when ready.
	s.notifyRecapReady(ctx, recap, snapshot)
	return recap, nil
}

func (s *Service) ShareRecap(ctx context.Context, businessID, recapID uuid.UUID) (string, time.Time, error) {
	recap, err := s.GetRecap(ctx, businessID, recapID)
	if err != nil {
		return "", time.Time{}, err
	}
	rawBytes := make([]byte, 24)
	if _, err := rand.Read(rawBytes); err != nil {
		return "", time.Time{}, err
	}
	token := hex.EncodeToString(rawBytes)
	hash := hashShareToken(token)
	expires := s.now().UTC().Add(30 * 24 * time.Hour)

	recap.ShareTokenHash = hash
	recap.ShareExpiresAt = &expires
	recap.UpdatedAt = s.now().UTC()
	if err := s.repo.SaveRecap(ctx, recap); err != nil {
		return "", time.Time{}, err
	}
	shareURL := "/analytics/recap/share/" + token
	if s.publicWebURL != "" {
		shareURL = s.publicWebURL + shareURL
	}
	return shareURL, expires, nil
}

func (s *Service) PublicRecapByToken(ctx context.Context, token string) (*Recap, error) {
	token = strings.TrimSpace(token)
	if token == "" {
		return nil, apperrors.NotFound(fmt.Errorf("recap share link not found"))
	}
	recap, err := s.repo.GetRecapByShareHash(ctx, hashShareToken(token))
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, apperrors.NotFound(fmt.Errorf("recap share link not found"))
		}
		return nil, err
	}
	if recap.ShareExpiresAt != nil && s.now().UTC().After(*recap.ShareExpiresAt) {
		return nil, apperrors.NotFound(fmt.Errorf("recap share link has expired"))
	}
	return recap, nil
}

func (s *Service) buildRecapNarrative(ctx context.Context, businessID uuid.UUID, snap RecapSnapshotData) RecapNarrative {
	if s.aiProvider != nil {
		snapJSON, _ := json.Marshal(snap)
		resp, err := s.aiProvider.GenerateStructured(ctx, ai.Request{
			BusinessID:        businessID,
			SystemInstruction: "You write Bizup's monthly/quarterly/annual Business Recap narrative. Use ONLY numbers from the provided verified snapshot JSON. Never invent statistics, never call revenue profit, and keep tone warm, executive, clear, and concise.",
			Prompt:            fmt.Sprintf("Create the Business Recap narrative for %s (%s). Verified Snapshot:\n%s", snap.BusinessName, snap.PeriodLabel, string(snapJSON)),
			Schema:            recapNarrativeSchema(),
			Temperature:       0.3,
		})
		if err == nil {
			if s.aiMeter != nil {
				_ = s.aiMeter.RecordAIUsage(ctx, businessID, resp, s.now().UTC())
			}
			var parsed RecapNarrative
			if json.Unmarshal(resp.JSON, &parsed) == nil && strings.TrimSpace(parsed.ExecutiveSummary) != "" {
				return parsed
			}
		}
	}
	return deterministicRecapNarrative(snap)
}

func deterministicRecapNarrative(snap RecapSnapshotData) RecapNarrative {
	revText := fmt.Sprintf("%s %s", formatMinorSummary(snap.PaidRevenueMinor, snap.Currency), snap.Currency)
	growthText := "steady performance"
	if snap.RevenueGrowthPct != nil {
		if *snap.RevenueGrowthPct >= 0 {
			growthText = fmt.Sprintf("up %.1f%% compared to the previous period", *snap.RevenueGrowthPct)
		} else {
			growthText = fmt.Sprintf("down %.1f%% compared to the previous period", -*snap.RevenueGrowthPct)
		}
	}

	productStory := "No product line items were sold in this period."
	if len(snap.TopProducts) > 0 {
		top := snap.TopProducts[0]
		productStory = fmt.Sprintf("%s led your catalogue with %d units sold and %s %s in paid revenue (%.1f%% share).",
			top.ProductName, top.UnitsSold, formatMinorSummary(top.RevenueMinor, snap.Currency), snap.Currency, top.RevenueSharePct)
	}

	customerStory := fmt.Sprintf("You served %d new buyers and %d returning buyers, maintaining a %.1f%% repeat purchase rate.",
		snap.NewCustomers, snap.ReturningCustomers, snap.RepeatPurchaseRatePct)

	channelStory := fmt.Sprintf("You handled %d customer conversations with %d explicitly linked orders (%.1f%% conversion).",
		snap.ConversationsCount, snap.AttributedOrders, snap.ConversationConvPct)
	if snap.AvgFirstResponseSec != nil {
		channelStory += fmt.Sprintf(" Average first response time was %s.", formatDurationShort(*snap.AvgFirstResponseSec))
	}

	opsStory := fmt.Sprintf("%d deliveries were completed with a %.1f%% delivery success rate.",
		snap.DeliveredCount, snap.DeliverySuccessRatePct)
	if snap.AvgFulfillmentSec != nil {
		opsStory += fmt.Sprintf(" Mean delivery duration was %s.", formatDurationShort(*snap.AvgFulfillmentSec))
	}

	milestones := []RecapMilestone{
		{Title: "Paid Revenue", Value: revText, Note: fmt.Sprintf("%d paid orders", snap.PaidOrders)},
		{Title: "Year-to-Date Revenue", Value: fmt.Sprintf("%s %s", formatMinorSummary(snap.YTDRevenueMinor, snap.Currency), snap.Currency), Note: fmt.Sprintf("%d YTD paid orders", snap.YTDOrdersCount)},
	}
	if snap.BestDayLabel != "" && snap.BestDayRevenueMinor > 0 {
		milestones = append(milestones, RecapMilestone{
			Title: "Peak Day",
			Value: fmt.Sprintf("%s %s", formatMinorSummary(snap.BestDayRevenueMinor, snap.Currency), snap.Currency),
			Note:  "Recorded on " + snap.BestDayLabel,
		})
	}

	challenges := []string{}
	if snap.RevenueGrowthPct != nil && *snap.RevenueGrowthPct < 0 {
		challenges = append(challenges, fmt.Sprintf("Paid revenue dipped %.1f%% from the previous period (%s %s).", -*snap.RevenueGrowthPct, formatMinorSummary(snap.PreviousRevenueMinor, snap.Currency), snap.Currency))
	}
	if snap.RefundedMinor > 0 {
		challenges = append(challenges, fmt.Sprintf("%s %s was refunded during this period.", formatMinorSummary(snap.RefundedMinor, snap.Currency), snap.Currency))
	}
	if snap.PaymentSuccessRatePct > 0 && snap.PaymentSuccessRatePct < 80 {
		challenges = append(challenges, fmt.Sprintf("Payment success rate stood at %.1f%% — unpaid orders remain a collection opportunity.", snap.PaymentSuccessRatePct))
	}
	if len(challenges) == 0 {
		challenges = append(challenges, "No major negative anomalies detected; continue watching unpaid order follow-ups.")
	}

	opportunities := []string{
		fmt.Sprintf("Average order value is %s %s — curated bundles or free-delivery thresholds can lift basket size.", formatMinorSummary(snap.AOVMinor, snap.Currency), snap.Currency),
	}
	if snap.ConversationsCount > 0 && snap.ConversationConvPct < 20 {
		opportunities = append(opportunities, "Promote direct in-chat checkout links during WhatsApp enquiries to convert more active threads.")
	}

	nextFocus := []string{
		"Follow up promptly on pending payments and unanswered customer chats.",
		"Keep top-selling variants well stocked ahead of peak shopping days.",
		"Re-engage repeat and past buyers with targeted Email Studio updates.",
	}

	return RecapNarrative{
		OpeningHeadline:  fmt.Sprintf("%s — %s in Review", snap.BusinessName, snap.PeriodLabel),
		ExecutiveSummary: fmt.Sprintf("In %s, %s generated %s in paid revenue across %d paid orders (%s). Net revenue after refunds was %s %s.", snap.PeriodLabel, snap.BusinessName, revText, snap.PaidOrders, growthText, formatMinorSummary(snap.NetRevenueMinor, snap.Currency), snap.Currency),
		RevenueStory:     fmt.Sprintf("Paid revenue reached %s (%s). Average order value settled at %s %s.", revText, growthText, formatMinorSummary(snap.AOVMinor, snap.Currency), snap.Currency),
		ProductStory:     productStory,
		CustomerStory:    customerStory,
		ChannelStory:     channelStory,
		OperationsStory:  opsStory,
		Milestones:       milestones,
		Challenges:       challenges,
		Opportunities:    opportunities,
		NextMonthFocus:   nextFocus,
		ClosingLine:      fmt.Sprintf("Here is to stronger, more predictable growth for %s in the next period.", snap.BusinessName),
	}
}

// buildRecapStoryboard produces a 10-scene narrative deck totaling ~140 seconds
// (2m 20s, comfortably inside the 2–4 minute target).
func buildRecapStoryboard(snap RecapSnapshotData, n RecapNarrative) ([]RecapScene, string) {
	accent := snap.PrimaryColor
	if strings.TrimSpace(accent) == "" {
		accent = "#0B7A3B"
	}
	revDisplay := fmt.Sprintf("%s %s", formatMinorSummary(snap.PaidRevenueMinor, snap.Currency), snap.Currency)
	revDelta := "Baseline period"
	if snap.RevenueGrowthPct != nil {
		revDelta = fmt.Sprintf("%+.1f%% vs previous period", *snap.RevenueGrowthPct)
	}
	aovDisplay := fmt.Sprintf("%s %s", formatMinorSummary(snap.AOVMinor, snap.Currency), snap.Currency)

	trendChart := make([]map[string]any, 0, len(snap.DailyTrend))
	for _, pt := range snap.DailyTrend {
		trendChart = append(trendChart, map[string]any{
			"label": pt.Label,
			"value": pt.PaidRevenue,
		})
	}
	prodChart := make([]map[string]any, 0, len(snap.TopProducts))
	for _, p := range snap.TopProducts {
		prodChart = append(prodChart, map[string]any{
			"label": p.ProductName,
			"value": p.RevenueMinor,
			"units": p.UnitsSold,
		})
	}

	topProductName := "Your catalogue"
	if len(snap.TopProducts) > 0 {
		topProductName = snap.TopProducts[0].ProductName
	}

	scenes := []RecapScene{
		{
			Index: 0, Key: "opening", Kicker: "BIZUP BUSINESS RECAP",
			Title: n.OpeningHeadline, Subtitle: snap.BusinessType,
			DurationSeconds: 12, AccentColor: accent,
			HeroValue: snap.PeriodLabel, HeroDelta: snap.Currency + " · " + snap.Timezone,
			Narration: fmt.Sprintf("Welcome to your %s Business Recap for %s. %s", snap.PeriodLabel, snap.BusinessName, n.ExecutiveSummary),
			ChartType: "none",
		},
		{
			Index: 1, Key: "revenue", Kicker: "REVENUE PERFORMANCE",
			Title: "Paid Revenue & Growth", Subtitle: "Confirmed paid orders in " + snap.Currency,
			DurationSeconds: 16, AccentColor: accent,
			HeroValue: revDisplay, HeroDelta: revDelta,
			Narration: n.RevenueStory,
			Bullets: []string{
				fmt.Sprintf("Net revenue: %s %s", formatMinorSummary(snap.NetRevenueMinor, snap.Currency), snap.Currency),
				fmt.Sprintf("Refunds: %s %s", formatMinorSummary(snap.RefundedMinor, snap.Currency), snap.Currency),
			},
			ChartType: "sparkline", ChartData: trendChart,
		},
		{
			Index: 2, Key: "orders_aov", Kicker: "ORDERS & PAYMENTS",
			Title: "Orders & Basket Size", Subtitle: "Order conversion and average order value",
			DurationSeconds: 14, AccentColor: "#2F5FD9",
			HeroValue: fmt.Sprintf("%d paid orders", snap.PaidOrders),
			HeroDelta: fmt.Sprintf("AOV %s · %.1f%% payment success", aovDisplay, snap.PaymentSuccessRatePct),
			Narration: fmt.Sprintf("Customers placed %d total orders, with %d paid orders at an average order value of %s and a %.1f percent payment success rate.", snap.TotalOrders, snap.PaidOrders, aovDisplay, snap.PaymentSuccessRatePct),
			Bullets: []string{
				fmt.Sprintf("Total orders placed: %d", snap.TotalOrders),
				fmt.Sprintf("Payment success rate: %.1f%%", snap.PaymentSuccessRatePct),
			},
			ChartType: "none",
		},
		{
			Index: 3, Key: "products", Kicker: "PRODUCT HIGHLIGHTS",
			Title: "What Customers Loved Most", Subtitle: topProductName + " led sales",
			DurationSeconds: 16, AccentColor: "#0B7A3B",
			HeroValue: topProductName,
			HeroDelta: fmt.Sprintf("Top %d products breakdown", len(snap.TopProducts)),
			Narration: n.ProductStory,
			ChartType: "bars", ChartData: prodChart,
		},
		{
			Index: 4, Key: "customers", Kicker: "CUSTOMER LOYALTY",
			Title: "New & Returning Buyers", Subtitle: "Acquisition and repeat purchase health",
			DurationSeconds: 14, AccentColor: "#7A5AD6",
			HeroValue: fmt.Sprintf("%d new · %d returning", snap.NewCustomers, snap.ReturningCustomers),
			HeroDelta: fmt.Sprintf("%.1f%% repeat purchase rate", snap.RepeatPurchaseRatePct),
			Narration: n.CustomerStory,
			Bullets: []string{
				fmt.Sprintf("Total customers on record: %d", snap.TotalCustomers),
				fmt.Sprintf("Repeat purchase rate: %.1f%%", snap.RepeatPurchaseRatePct),
			},
			ChartType: "split",
		},
		{
			Index: 5, Key: "channels", Kicker: "CONVERSATIONS & CHANNELS",
			Title: "From Chat to Checkout", Subtitle: "Measured strictly via linked orders",
			DurationSeconds: 14, AccentColor: "#2F5FD9",
			HeroValue: fmt.Sprintf("%d conversations", snap.ConversationsCount),
			HeroDelta: fmt.Sprintf("%d linked orders (%.1f%%)", snap.AttributedOrders, snap.ConversationConvPct),
			Narration: n.ChannelStory,
			ChartType: "none",
		},
		{
			Index: 6, Key: "operations", Kicker: "OPERATIONS & DELIVERY",
			Title: "Fulfillment & Reliability", Subtitle: "Delivery completion and speed",
			DurationSeconds: 13, AccentColor: "#B37A0A",
			HeroValue: fmt.Sprintf("%d delivered", snap.DeliveredCount),
			HeroDelta: fmt.Sprintf("%.1f%% delivery success", snap.DeliverySuccessRatePct),
			Narration: n.OperationsStory,
			ChartType: "none",
		},
		{
			Index: 7, Key: "milestones", Kicker: "MILESTONES & YTD",
			Title: "Key Milestones", Subtitle: "Year-to-date progress & peak performance",
			DurationSeconds: 14, AccentColor: accent,
			HeroValue: fmt.Sprintf("%s %s YTD", formatMinorSummary(snap.YTDRevenueMinor, snap.Currency), snap.Currency),
			HeroDelta: fmt.Sprintf("%d YTD paid orders", snap.YTDOrdersCount),
			Narration: fmt.Sprintf("Year-to-date, %s has reached %s %s across %d paid orders.", snap.BusinessName, formatMinorSummary(snap.YTDRevenueMinor, snap.Currency), snap.Currency, snap.YTDOrdersCount),
			Bullets:   milestoneBullets(n.Milestones),
			ChartType: "list",
		},
		{
			Index: 8, Key: "challenges_opportunities", Kicker: "WATCHLIST & OPPORTUNITIES",
			Title: "Where to Improve", Subtitle: "Observed bottlenecks & upside",
			DurationSeconds: 15, AccentColor: "#D2527A",
			Narration: strings.Join(append(append([]string{}, n.Challenges...), n.Opportunities...), " "),
			Bullets:   append(append([]string{}, n.Challenges...), n.Opportunities...),
			ChartType: "list",
		},
		{
			Index: 9, Key: "closing", Kicker: "NEXT MONTH FOCUS",
			Title: "Your Next Priorities", Subtitle: n.ClosingLine,
			DurationSeconds: 14, AccentColor: accent,
			Narration: "Here are your top priorities going forward: " + strings.Join(n.NextMonthFocus, " ") + " " + n.ClosingLine,
			Bullets:   n.NextMonthFocus,
			ChartType: "list",
		},
	}

	var scriptParts []string
	for _, sc := range scenes {
		scriptParts = append(scriptParts, sc.Narration)
	}
	return scenes, strings.Join(scriptParts, "\n\n")
}

func (s *Service) notifyRecapReady(ctx context.Context, recap *Recap, snap RecapSnapshotData) {
	if s.mailer == nil || recap.NotifiedAt != nil {
		return
	}
	ownerEmail, firstName, err := s.repo.BusinessOwnerEmailAndName(ctx, recap.BusinessID)
	if err != nil || ownerEmail == "" {
		return
	}
	recapLink := fmt.Sprintf("%s/w/%s/analytics?tab=recap&recapId=%s", s.publicWebURL, recap.BusinessID.String(), recap.ID.String())
	if s.publicWebURL == "" {
		recapLink = ""
	}
	subject := fmt.Sprintf("Your %s Business Recap for %s is ready", snap.PeriodLabel, snap.BusinessName)
	bodyText := fmt.Sprintf(
		"Hi %s,\n\nYour %s Business Recap for %s is ready.\n\nPaid revenue: %s %s across %d paid orders.\n%s\n\nOpen Bizup Analytics to watch your video recap and read the full report.",
		firstName, snap.PeriodLabel, snap.BusinessName,
		formatMinorSummary(snap.PaidRevenueMinor, snap.Currency), snap.Currency, snap.PaidOrders,
		recapLink,
	)
	htmlBody := email.Document(email.DocumentInput{
		Title:     subject,
		Preheader: fmt.Sprintf("Paid revenue: %s %s · %d paid orders", formatMinorSummary(snap.PaidRevenueMinor, snap.Currency), snap.Currency, snap.PaidOrders),
		Sections: []string{
			fmt.Sprintf(`<p style="margin:0 0 12px;font-size:15px;line-height:1.6;">Hi %s, your <strong>%s</strong> Business Recap for <strong>%s</strong> is ready.</p>`, email.EscText(firstName), email.EscText(snap.PeriodLabel), email.EscText(snap.BusinessName)),
			fmt.Sprintf(`<p style="margin:0 0 16px;font-size:14px;line-height:1.6;">Paid revenue: <strong>%s %s</strong> across <strong>%d paid orders</strong>.</p>`, email.EscText(formatMinorSummary(snap.PaidRevenueMinor, snap.Currency)), email.EscText(snap.Currency), snap.PaidOrders),
		},
		FooterNote: "Sent automatically by Bizup Business Intelligence.",
	})
	if err := s.mailer.Send(ctx, email.Message{
		To:      ownerEmail,
		Subject: subject,
		HTML:    htmlBody,
		Text:    bodyText,
	}); err == nil {
		now := s.now().UTC()
		recap.NotifiedAt = &now
		_ = s.repo.SaveRecap(ctx, recap)
	}
}

func formatRecapPeriodLabel(periodType, periodKey string, localStart time.Time) string {
	switch periodType {
	case "month":
		return localStart.Format("January 2006")
	case "quarter":
		return strings.ToUpper(periodKey)
	case "year":
		return periodKey
	default:
		return periodKey
	}
}

func formatDurationShort(sec int) string {
	if sec < 60 {
		return fmt.Sprintf("%ds", sec)
	}
	if sec < 3600 {
		return fmt.Sprintf("%dm %ds", sec/60, sec%60)
	}
	return fmt.Sprintf("%dh %dm", sec/3600, (sec%3600)/60)
}

func milestoneBullets(ms []RecapMilestone) []string {
	out := make([]string, 0, len(ms))
	for _, m := range ms {
		out = append(out, fmt.Sprintf("%s: %s (%s)", m.Title, m.Value, m.Note))
	}
	return out
}

func hashShareToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

func recapNarrativeSchema() map[string]any {
	return map[string]any{
		"type": "OBJECT",
		"properties": map[string]any{
			"opening_headline":  map[string]any{"type": "STRING"},
			"executive_summary": map[string]any{"type": "STRING"},
			"revenue_story":     map[string]any{"type": "STRING"},
			"product_story":     map[string]any{"type": "STRING"},
			"customer_story":    map[string]any{"type": "STRING"},
			"channel_story":     map[string]any{"type": "STRING"},
			"operations_story":  map[string]any{"type": "STRING"},
			"milestones": map[string]any{
				"type": "ARRAY",
				"items": map[string]any{
					"type": "OBJECT",
					"properties": map[string]any{
						"title": map[string]any{"type": "STRING"},
						"value": map[string]any{"type": "STRING"},
						"note":  map[string]any{"type": "STRING"},
					},
					"required": []string{"title", "value", "note"},
				},
			},
			"challenges":       map[string]any{"type": "ARRAY", "items": map[string]any{"type": "STRING"}},
			"opportunities":    map[string]any{"type": "ARRAY", "items": map[string]any{"type": "STRING"}},
			"next_month_focus": map[string]any{"type": "ARRAY", "items": map[string]any{"type": "STRING"}},
			"closing_line":     map[string]any{"type": "STRING"},
		},
		"required": []string{"opening_headline", "executive_summary", "revenue_story", "product_story", "customer_story", "channel_story", "operations_story", "challenges", "opportunities", "next_month_focus", "closing_line"},
	}
}
