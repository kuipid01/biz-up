package analytics

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"
)

// RecomputeDailySnapshots incrementally recomputes daily snapshots for one
// business over the requested local calendar days [startLocal, endLocal) and
// is completely idempotent (safe to re-run for backfills and reconciliation).
func (s *Service) RecomputeDailySnapshots(ctx context.Context, businessID uuid.UUID, days int) (int, error) {
	if days <= 0 {
		days = 7
	}
	if days > 365 {
		days = 365
	}
	profile, err := s.repo.GetBusinessProfile(ctx, businessID)
	if err != nil {
		return 0, err
	}
	tzName, loc := ResolveTimezone(profile.Metadata, profile.Country)
	currencies, err := s.repo.AvailableCurrencies(ctx, businessID, profile.Currency)
	if err != nil {
		return 0, err
	}

	nowLocal := s.now().In(loc)
	todayStart := time.Date(nowLocal.Year(), nowLocal.Month(), nowLocal.Day(), 0, 0, 0, 0, loc)
	written := 0

	for _, currency := range currencies {
		for offset := days - 1; offset >= 0; offset-- {
			dayLocal := todayStart.AddDate(0, 0, -offset)
			nextDayLocal := dayLocal.AddDate(0, 0, 1)
			startUTC := dayLocal.UTC()
			endUTC := nextDayLocal.UTC()

			ordTotals, err := s.repo.OrderWindowTotals(ctx, businessID, currency, startUTC, endUTC)
			if err != nil {
				return written, err
			}
			custMetrics, err := s.repo.CustomerWindowMetrics(ctx, businessID, currency, startUTC, endUTC)
			if err != nil {
				return written, err
			}
			chanMetrics, _, err := s.repo.ChannelWindowMetrics(ctx, businessID, currency, startUTC, endUTC)
			if err != nil {
				return written, err
			}
			opsMetrics, _, err := s.repo.OperationsWindowMetrics(ctx, businessID, currency, startUTC, endUTC)
			if err != nil {
				return written, err
			}

			var avgFulfillSec *int
			if opsMetrics.AvgFulfillmentSec != nil {
				v := int(*opsMetrics.AvgFulfillmentSec)
				avgFulfillSec = &v
			}
			var avgRespSec *int
			if chanMetrics.AvgFirstResponseSec != nil {
				v := int(*chanMetrics.AvgFirstResponseSec)
				avgRespSec = &v
			}

			snap := &DailySnapshot{
				BusinessID:              businessID,
				MetricDate:              time.Date(dayLocal.Year(), dayLocal.Month(), dayLocal.Day(), 0, 0, 0, 0, time.UTC),
				Currency:                currency,
				Timezone:                tzName,
				OrdersCount:             int(ordTotals.TotalOrders),
				PaidOrdersCount:         int(ordTotals.PaidOrders),
				PendingOrdersCount:      int(ordTotals.PendingOrders),
				CancelledOrdersCount:    int(ordTotals.CancelledOrders),
				RefundedOrdersCount:     int(ordTotals.RefundedOrders),
				FulfilledOrdersCount:    int(ordTotals.FulfilledOrders),
				CompletedOrdersCount:    int(ordTotals.CompletedOrders),
				GrossOrderValueMinor:    ordTotals.GrossOrderValue,
				PaidRevenueMinor:        ordTotals.PaidRevenue,
				RefundedAmountMinor:     ordTotals.RefundedAmount,
				DiscountMinor:           ordTotals.DiscountMinor,
				DeliveryFeeMinor:        ordTotals.DeliveryFeeMinor,
				TaxMinor:                ordTotals.TaxMinor,
				OutstandingMinor:        ordTotals.OutstandingMinor,
				ItemsSoldCount:          int(ordTotals.ItemsSold),
				NewCustomersCount:       int(custMetrics.NewCustomers),
				ReturningCustomersCount: int(custMetrics.ReturningCustomers),
				ConversationsCount:      int(chanMetrics.TotalConversations),
				UnansweredConversations: int(chanMetrics.UnansweredConversations),
				ConversationOrdersCount: int(chanMetrics.LinkedOrdersCount),
				DeliveriesCount:         int(opsMetrics.DeliveredCount + opsMetrics.FailedDeliveries + opsMetrics.ReturnedDeliveries),
				DeliveredCount:          int(opsMetrics.DeliveredCount),
				FailedDeliveriesCount:   int(opsMetrics.FailedDeliveries),
				AvgFulfillmentSeconds:   avgFulfillSec,
				AvgFirstResponseSeconds: avgRespSec,
				ComputedAt:              s.now().UTC(),
			}
			if err := s.repo.UpsertDailySnapshot(ctx, snap); err != nil {
				return written, fmt.Errorf("upsert snapshot %s/%s: %w", currency, dayLocal.Format("2006-01-02"), err)
			}
			written++
		}
	}
	return written, nil
}

// StartWorker runs incremental snapshot refreshes every 30 minutes and checks
// for newly closed calendar months to generate Business Recaps automatically.
func (s *Service) StartWorker(ctx context.Context, interval time.Duration) {
	if interval <= 0 {
		interval = 30 * time.Minute
	}
	go func() {
		// Small startup delay so HTTP listeners bind immediately.
		select {
		case <-ctx.Done():
			return
		case <-time.After(15 * time.Second):
		}

		s.runMaintenancePass(ctx)

		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				s.runMaintenancePass(ctx)
			}
		}
	}()
}

func (s *Service) runMaintenancePass(ctx context.Context) {
	ids, err := s.repo.ActiveBusinessIDs(ctx, 200)
	if err != nil {
		s.log().Warn("analytics worker failed to list active businesses", "error", err)
		return
	}
	for _, id := range ids {
		if ctx.Err() != nil {
			return
		}
		if _, err := s.RecomputeDailySnapshots(ctx, id, 3); err != nil {
			s.log().Warn("analytics daily snapshot pass failed", "business_id", id, "error", err)
		}
		// Automatically generate the previous month's Business Recap for subscribed
		// businesses with advanced_analytics enabled.
		s.ensurePreviousMonthRecap(ctx, id)
	}
}

func (s *Service) ensurePreviousMonthRecap(ctx context.Context, businessID uuid.UUID) {
	if s.entitlements != nil {
		ent, err := s.entitlements.Entitlements(ctx, businessID)
		if err != nil || !ent.HasFeature("advanced_analytics") {
			return
		}
	}
	profile, err := s.repo.GetBusinessProfile(ctx, businessID)
	if err != nil {
		return
	}
	_, loc := ResolveTimezone(profile.Metadata, profile.Country)
	nowLocal := s.now().In(loc)
	prevMonth := time.Date(nowLocal.Year(), nowLocal.Month(), 1, 0, 0, 0, 0, loc).AddDate(0, -1, 0)
	periodKey := prevMonth.Format("2006-01")

	if existing, err := s.repo.GetRecap(ctx, businessID, "month", periodKey); err == nil && existing != nil && existing.Status == "ready" {
		return
	}
	if _, err := s.GenerateRecap(ctx, businessID, "month", periodKey, false); err != nil {
		s.log().Warn("scheduled monthly recap generation failed", "business_id", businessID, "period_key", periodKey, "error", err)
	}
}

func (s *Service) log() *slog.Logger {
	if s.logger != nil {
		return s.logger
	}
	return slog.Default()
}
