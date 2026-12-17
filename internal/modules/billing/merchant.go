package billing

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"github.com/kuipid01/bizup/internal/modules/wallets"
	"github.com/kuipid01/bizup/internal/platform/access"
	"github.com/kuipid01/bizup/internal/platform/cache"
	apperrors "github.com/kuipid01/bizup/internal/platform/errors"
)

type Overview struct {
	Currency            string                `json:"currency"`
	Subscription        *BusinessSubscription `json:"subscription,omitempty"`
	Plan                *SubscriptionPlan     `json:"plan,omitempty"`
	Wallet              *wallets.Wallet       `json:"wallet"`
	ReservedMinor       int64                 `json:"reserved_minor"`
	AvailableMinor      int64                 `json:"available_minor"`
	MonthUsageMinor     int64                 `json:"month_usage_minor"`
	MonthProviderMinor  int64                 `json:"month_provider_cost_minor"`
	MonthBizUpFeeMinor  int64                 `json:"month_bizup_fee_minor"`
	MonthServices       []ServiceSpend        `json:"month_services"`
	Credit              *CreditAccount        `json:"credit_account,omitempty"`
	LowBalance          bool                  `json:"low_balance"`
	UnpaidInvoicesMinor int64                 `json:"unpaid_invoices_minor"`
	RecentTransactions  []wallets.Transaction `json:"recent_transactions"`
}

type ServiceSpend struct {
	ServiceKey    string `json:"service_key"`
	ServiceName   string `json:"service_name"`
	Category      string `json:"category"`
	ChargeMinor   int64  `json:"charge_minor"`
	ProviderMinor int64  `json:"provider_cost_minor"`
	BizUpFeeMinor int64  `json:"bizup_fee_minor"`
}

func (s *Service) Overview(ctx context.Context, businessID uuid.UUID) (*Overview, error) {
	now := time.Now().UTC()
	monthStart := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
	nextMonth := monthStart.AddDate(0, 1, 0)
	wallet, _, err := s.repo.WalletView(ctx, businessID)
	if err != nil {
		return nil, err
	}
	totals, err := s.repo.SettlementUsageTotals(ctx, businessID, monthStart, nextMonth)
	if err != nil {
		return nil, err
	}
	services, _ := s.repo.ListServices(ctx)
	names := map[string]CatalogService{}
	for _, service := range services {
		names[service.ServiceKey] = service
	}
	monthServices := make([]ServiceSpend, 0)
	for key, charge := range totals {
		if !strings.HasPrefix(key, "charge:") {
			continue
		}
		serviceKey := strings.TrimPrefix(key, "charge:")
		entry := names[serviceKey]
		monthServices = append(monthServices, ServiceSpend{
			ServiceKey: serviceKey, ServiceName: entry.ServiceName, Category: entry.Category,
			ChargeMinor: charge, ProviderMinor: totals["provider:"+serviceKey], BizUpFeeMinor: totals["fee:"+serviceKey],
		})
	}
	sub, _ := s.repo.CurrentSubscription(ctx, businessID)
	credit, _ := s.repo.GetCreditAccount(ctx, businessID)
	recent, _, _ := s.walletRepo.ListTransactions(ctx, businessID, 8, 0, "", "")
	var unpaid int64
	_ = s.repo.DB().WithContext(ctx).Model(&Invoice{}).
		Where("business_id = ? AND status IN ?", businessID, []string{InvoiceIssued, InvoicePartiallyPaid, InvoiceOverdue}).
		Select("COALESCE(SUM(outstanding_amount_minor),0)").Scan(&unpaid).Error
	overview := &Overview{
		Currency: wallet.Currency, Subscription: sub, Wallet: wallet,
		ReservedMinor: wallet.ReservedMinor, AvailableMinor: wallet.BalanceMinor - wallet.ReservedMinor,
		MonthUsageMinor: totals["total_charge"], MonthProviderMinor: totals["total_provider"],
		MonthBizUpFeeMinor: totals["total_fee"], MonthServices: monthServices,
		Credit: credit, LowBalance: wallet.LowBalanceThresholdMinor > 0 && wallet.BalanceMinor < wallet.LowBalanceThresholdMinor,
		UnpaidInvoicesMinor: unpaid, RecentTransactions: recent,
	}
	if sub != nil {
		overview.Plan = sub.Plan
	}
	return overview, nil
}

type UsageSummary struct {
	From          string           `json:"from"`
	To            string           `json:"to"`
	Currency      string           `json:"currency"`
	TotalCharge   int64            `json:"total_charge_minor"`
	TotalProvider int64            `json:"total_provider_cost_minor"`
	TotalFee      int64            `json:"total_bizup_fee_minor"`
	Services      []ServiceSpend   `json:"services"`
	Daily         []map[string]any `json:"daily"`
}

func (s *Service) Usage(ctx context.Context, businessID uuid.UUID, serviceKey, from, to, search string, limit, offset int) (*UsageSummary, []UsageEvent, int64, error) {
	now := time.Now().UTC()
	start, end, err := parseWindow(from, to, now)
	if err != nil {
		return nil, nil, 0, apperrors.Invalid(err)
	}
	totals, err := s.repo.SettlementUsageTotals(ctx, businessID, start, end)
	if err != nil {
		return nil, nil, 0, err
	}
	services, _ := s.repo.ListServices(ctx)
	names := map[string]CatalogService{}
	for _, service := range services {
		names[service.ServiceKey] = service
	}
	spend := make([]ServiceSpend, 0)
	for key, charge := range totals {
		if !strings.HasPrefix(key, "charge:") {
			continue
		}
		serviceKey := strings.TrimPrefix(key, "charge:")
		spend = append(spend, ServiceSpend{
			ServiceKey: serviceKey, ServiceName: names[serviceKey].ServiceName,
			Category: names[serviceKey].Category, ChargeMinor: charge,
			ProviderMinor: totals["provider:"+serviceKey], BizUpFeeMinor: totals["fee:"+serviceKey],
		})
	}
	daily, err := s.repo.DailyUsageTotals(ctx, businessID, start, end)
	if err != nil {
		return nil, nil, 0, err
	}
	rows, total, err := s.repo.ListUsage(ctx, businessID, serviceKey, start.Format(time.RFC3339), end.Format(time.RFC3339), search, limit, offset)
	if err != nil {
		return nil, nil, 0, err
	}
	wallet, _ := s.walletRepo.EnsureWallet(ctx, businessID, "")
	return &UsageSummary{
		From: start.Format(time.RFC3339), To: end.Format(time.RFC3339), Currency: wallet.Currency,
		TotalCharge: totals["total_charge"], TotalProvider: totals["total_provider"],
		TotalFee: totals["total_fee"], Services: spend, Daily: daily,
	}, rows, total, nil
}

func parseWindow(from, to string, now time.Time) (time.Time, time.Time, error) {
	start := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
	end := start.AddDate(0, 1, 0)
	if strings.TrimSpace(from) != "" {
		parsed, err := time.Parse(time.RFC3339, from)
		if err != nil {
			return start, end, fmt.Errorf("from must be an RFC3339 timestamp")
		}
		start = parsed.UTC()
	}
	if strings.TrimSpace(to) != "" {
		parsed, err := time.Parse(time.RFC3339, to)
		if err != nil {
			return start, end, fmt.Errorf("to must be an RFC3339 timestamp")
		}
		end = parsed.UTC()
	}
	if !end.After(start) {
		return start, end, fmt.Errorf("to must be after from")
	}
	return start, end, nil
}

func (s *Service) UsageDetail(ctx context.Context, businessID, id uuid.UUID) (*UsageEvent, error) {
	row, err := s.repo.UsageByID(ctx, businessID, id)
	if err == gorm.ErrRecordNotFound {
		return nil, apperrors.NotFound(fmt.Errorf("usage event not found"))
	}
	return row, err
}

func (s *Service) Plans(ctx context.Context) ([]SubscriptionPlan, error) {
	return s.repo.ListPlans(ctx, true)
}

func (s *Service) PlansForBusiness(ctx context.Context, businessID uuid.UUID) ([]LocalizedPlan, error) {
	plans, _, err := s.LocalizedPlansForBusiness(ctx, businessID)
	return plans, err
}

// subscriptionPrice resolves the plan price in the currency the business wallet
// actually settles in. Legacy wallets that still hold NGN keep the NGN plan
// price rather than being charged a converted amount.
func (s *Service) subscriptionPrice(ctx context.Context, businessID uuid.UUID, plan *SubscriptionPlan) (price int64, currency, country string, base int64, err error) {
	wallet, err := s.walletRepo.EnsureWallet(ctx, businessID, "")
	if err != nil {
		return 0, "", "", 0, err
	}
	localized, err := s.localizedPlanForBusiness(ctx, businessID, plan.ID)
	if err != nil {
		return 0, "", "", 0, err
	}
	price, currency, country, base = localized.PriceMinor, localized.Currency, localized.CountryCode, plan.PriceMinor
	if wallet.Currency != localized.Currency && wallet.Currency == s.cfg.Currency {
		// Legacy wallets that still settle in the platform currency keep the
		// base plan price rather than being charged a converted amount.
		price, currency = plan.PriceMinor, wallet.Currency
	}
	return price, currency, country, base, nil
}

func (s *Service) CurrentSubscription(ctx context.Context, businessID uuid.UUID) (*BusinessSubscription, error) {
	sub, err := s.repo.CurrentSubscription(ctx, businessID)
	if err == gorm.ErrRecordNotFound {
		return nil, nil
	}
	return sub, err
}

// Entitlements returns the subscription entitlements of one business. Results
// are cached under business:subscription:{businessId}; a live subscription is
// never cached past the end of its billing period, so an expired plan cannot
// be served from a stale cache entry.
func (s *Service) Entitlements(ctx context.Context, businessID uuid.UUID) (*access.BusinessEntitlements, error) {
	if businessID == uuid.Nil {
		return nil, apperrors.Invalid(fmt.Errorf("business id is required"))
	}
	load := func(ctx context.Context) (*access.BusinessEntitlements, bool, error) {
		sub, err := s.repo.CurrentSubscription(ctx, businessID)
		if err != nil {
			if err == gorm.ErrRecordNotFound {
				return entitlementSnapshot(businessID, nil, time.Now().UTC()), true, nil
			}
			return nil, false, err
		}
		return entitlementSnapshot(businessID, sub, time.Now().UTC()), true, nil
	}
	if s.cache == nil {
		entitlements, _, err := load(ctx)
		return entitlements, err
	}
	return cache.Load(ctx, s.cache, cache.SubscriptionKey(businessID), func(entitlements *access.BusinessEntitlements) time.Duration {
		return subscriptionCacheTTL(entitlements, time.Now().UTC())
	}, load)
}

func entitlementSnapshot(businessID uuid.UUID, sub *BusinessSubscription, now time.Time) *access.BusinessEntitlements {
	snapshot := &access.BusinessEntitlements{
		BusinessID: businessID,
		Limits:     map[string]int{},
		Features:   map[string]bool{},
	}
	if sub == nil {
		return snapshot
	}
	snapshot.Subscribed = subscriptionStillLive(sub, now)
	snapshot.Status = sub.Status
	snapshot.PlanID = sub.PlanID.String()
	periodEnd := sub.CurrentPeriodEnd
	snapshot.CurrentPeriodEnd = &periodEnd
	snapshot.TrialEndsAt = sub.TrialEndsAt
	snapshot.CancelledAt = sub.CancelledAt
	if sub.Plan != nil {
		snapshot.PlanName = sub.Plan.Name
		snapshot.PlanSlug = sub.Plan.Slug
		for _, entitlement := range sub.Plan.Entitlements {
			var value struct {
				Limit   int   `json:"limit"`
				Enabled *bool `json:"enabled"`
			}
			if json.Unmarshal(entitlement.EntitlementValue, &value) == nil {
				if value.Limit > 0 {
					snapshot.Limits[entitlement.EntitlementKey] = value.Limit
				}
				if value.Enabled != nil {
					snapshot.Features[entitlement.EntitlementKey] = *value.Enabled
				}
			}
		}
	}
	return snapshot
}

func subscriptionCacheTTL(entitlements *access.BusinessEntitlements, now time.Time) time.Duration {
	if entitlements == nil {
		return 0
	}
	if !entitlements.Subscribed {
		return cache.InactiveSubscriptionTTL
	}
	ttl := cache.SubscriptionTTL
	end := time.Time{}
	if entitlements.CurrentPeriodEnd != nil {
		end = *entitlements.CurrentPeriodEnd
	}
	if entitlements.Status == SubscriptionTrialing && entitlements.TrialEndsAt != nil &&
		(end.IsZero() || entitlements.TrialEndsAt.Before(end)) {
		end = *entitlements.TrialEndsAt
	}
	if !end.IsZero() {
		if remaining := end.Sub(now) - time.Second; remaining < ttl {
			ttl = remaining
		}
	}
	if ttl < time.Second {
		return 0
	}
	return ttl
}

func (s *Service) invalidateSubscription(ctx context.Context, businessIDs ...uuid.UUID) {
	if s.cache == nil {
		return
	}
	keys := make([]string, 0, len(businessIDs))
	for _, businessID := range businessIDs {
		if businessID != uuid.Nil {
			keys = append(keys, cache.SubscriptionKey(businessID))
		}
	}
	s.cache.Delete(ctx, keys...)
}

// WorkspaceAllowance reports the workspace capacity for creating another
// business. It reads the live subscriptions of the businesses the user already
// owns. A plan of one business never unlocks features of another business.
func (s *Service) WorkspaceAllowance(ctx context.Context, userID uuid.UUID) (limit int, planName string, subscribed bool, err error) {
	ids, err := s.repo.OwnedBusinessIDs(ctx, userID)
	if err != nil {
		return 0, "", false, err
	}
	for _, businessID := range ids {
		entitlements, err := s.Entitlements(ctx, businessID)
		if err != nil {
			return 0, "", false, err
		}
		if entitlements == nil || !entitlements.Subscribed {
			continue
		}
		subscribed = true
		workspaceLimit := entitlements.Limits["workspaces"]
		if workspaceLimit <= 0 {
			workspaceLimit = 1
		}
		if workspaceLimit > limit || planName == "" {
			limit = workspaceLimit
			planName = entitlements.PlanName
		}
	}
	if !subscribed {
		return 0, "", false, nil
	}
	return limit, planName, true, nil
}

// StaffAllowance returns the staff seat allowance of this business's own plan.
func (s *Service) StaffAllowance(ctx context.Context, businessID uuid.UUID) (limit int, planName string, subscribed bool, err error) {
	entitlements, err := s.Entitlements(ctx, businessID)
	if err != nil {
		return 0, "", false, err
	}
	if entitlements == nil || entitlements.PlanName == "" {
		return 0, "", false, nil
	}
	limit = entitlements.Limits["staff_seats"]
	if limit <= 0 {
		limit = 2
	}
	return limit, entitlements.PlanName, entitlements.Subscribed, nil
}

type ChangePlanInput struct {
	PlanID         uuid.UUID
	IdempotencyKey string
}

// StartTrial starts one three-day trial for this business. Each business has
// its own subscription and its own trial; the owner's other businesses do not
// share or consume it. Renewal charges are taken from the workspace wallet.
func (s *Service) StartTrial(ctx context.Context, actorID, businessID, planID uuid.UUID) (*BusinessSubscription, error) {
	plan, err := s.repo.PlanByID(ctx, planID)
	if err != nil {
		if err == gorm.ErrRecordNotFound {
			return nil, apperrors.NotFound(fmt.Errorf("subscription plan not found"))
		}
		return nil, err
	}
	if !plan.Active {
		return nil, apperrors.Conflict(fmt.Errorf("subscription plan is not available"))
	}
	ownerID, err := s.repo.OwnerUserID(ctx, businessID)
	if err != nil {
		return nil, err
	}
	var existing int64
	if err := s.repo.DB().WithContext(ctx).Model(&BusinessSubscription{}).
		Where("business_id = ?", businessID).Count(&existing).Error; err != nil {
		return nil, err
	}
	if existing > 0 {
		return nil, apperrors.Conflict(fmt.Errorf("this business has already used its subscription trial"))
	}
	price, currency, country, base, err := s.subscriptionPrice(ctx, businessID, plan)
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	trialEnd := now.Add(72 * time.Hour)
	sub := &BusinessSubscription{
		ID: uuid.New(), UserID: &ownerID, BusinessID: businessID, PlanID: plan.ID, Status: SubscriptionTrialing,
		BillingInterval: plan.BillingInterval, CurrentPeriodStart: now, CurrentPeriodEnd: trialEnd,
		NextBillingDate: &trialEnd, TrialEndsAt: &trialEnd,
		PriceMinor: price, Currency: currency, CountryCode: country, BasePriceMinor: base,
	}
	if err := s.repo.CreateSubscription(ctx, sub); err != nil {
		return nil, err
	}
	s.invalidateSubscription(ctx, businessID)
	created, err := s.repo.CurrentSubscription(ctx, businessID)
	if err != nil {
		return nil, err
	}
	_ = s.repo.CreateAuditLog(ctx, &AuditLog{
		ActorUserID: &actorID, BusinessID: &businessID, Action: "subscription.trial_start",
		EntityType: "business_subscription", EntityID: created.ID.String(),
		After: jsonb(map[string]any{"plan_id": plan.ID.String(), "trial_ends_at": trialEnd.Format(time.RFC3339)}),
	})
	return created, nil
}

// ChangePlan charges the first period from the wallet before activating a new
// plan. A failed charge leaves the existing subscription untouched.
func (s *Service) ChangePlan(ctx context.Context, actorID, businessID uuid.UUID, in ChangePlanInput) (*BusinessSubscription, error) {
	plan, err := s.repo.PlanByID(ctx, in.PlanID)
	if err != nil {
		if err == gorm.ErrRecordNotFound {
			return nil, apperrors.NotFound(fmt.Errorf("subscription plan not found"))
		}
		return nil, err
	}
	if !plan.Active {
		return nil, apperrors.Conflict(fmt.Errorf("subscription plan is not available"))
	}
	ownerID, err := s.repo.OwnerUserID(ctx, businessID)
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	periodEnd := now.AddDate(0, 1, 0)
	if plan.BillingInterval == "year" {
		periodEnd = now.AddDate(1, 0, 0)
	}
	key := strings.TrimSpace(in.IdempotencyKey)
	if key == "" {
		key = uuid.NewString()
	}
	if len(key) > 100 {
		return nil, apperrors.Invalid(fmt.Errorf("idempotency_key is too long"))
	}
	price, currency, country, base, err := s.subscriptionPrice(ctx, businessID, plan)
	if err != nil {
		return nil, err
	}
	if price > 0 {
		_, _, _, err := s.walletRepo.Debit(ctx, businessID, price, "sub_"+businessID.String()+"_"+key, subscriptionChargeKind,
			fmt.Sprintf("%s plan — first %s", plan.Name, plan.BillingInterval), map[string]any{
				"plan_id": plan.ID.String(), "plan_slug": plan.Slug, "period_start": now.Format(time.RFC3339),
				"currency": currency, "base_price_minor": base,
			})
		if err != nil {
			if err == wallets.ErrInsufficientBalance {
				balance := int64(0)
				if wallet, walletErr := s.walletRepo.EnsureWallet(ctx, businessID, ""); walletErr == nil {
					balance = wallet.BalanceMinor - wallet.ReservedMinor
				}
				return nil, &InsufficientBalanceError{RequiredMinor: price, AvailableMinor: balance}
			}
			return nil, err
		}
	}
	sub := &BusinessSubscription{
		ID: uuid.New(), UserID: &ownerID, BusinessID: businessID, PlanID: plan.ID, Status: SubscriptionActive,
		BillingInterval: plan.BillingInterval, CurrentPeriodStart: now, CurrentPeriodEnd: periodEnd,
		NextBillingDate: &periodEnd, PriceMinor: price, Currency: currency, CountryCode: country, BasePriceMinor: base,
	}
	if err := s.repo.CreateSubscription(ctx, sub); err != nil {
		return nil, err
	}
	s.invalidateSubscription(ctx, businessID)
	created, err := s.repo.CurrentSubscription(ctx, businessID)
	if err != nil {
		return nil, err
	}
	_ = s.repo.CreateAuditLog(ctx, &AuditLog{
		ActorUserID: &actorID, BusinessID: &businessID, Action: "subscription.change_plan",
		EntityType: "business_subscription", EntityID: created.ID.String(),
		After: jsonb(map[string]any{"plan_id": plan.ID.String(), "price_minor": price, "currency": currency, "status": created.Status}),
	})
	return created, nil
}

func (s *Service) CancelSubscription(ctx context.Context, actorID, businessID uuid.UUID, reason string) (*BusinessSubscription, error) {
	sub, err := s.repo.CurrentSubscription(ctx, businessID)
	if err != nil {
		if err == gorm.ErrRecordNotFound {
			return nil, apperrors.NotFound(fmt.Errorf("no active subscription"))
		}
		return nil, err
	}
	now := time.Now().UTC()
	updated, err := s.repo.UpdateSubscription(ctx, sub.ID, map[string]any{
		"status": SubscriptionCancelled, "cancelled_at": now,
	})
	if err != nil {
		return nil, err
	}
	s.invalidateSubscription(ctx, businessID)
	_ = s.repo.CreateAuditLog(ctx, &AuditLog{
		ActorUserID: &actorID, BusinessID: &businessID, Action: "subscription.cancel",
		EntityType: "business_subscription", EntityID: sub.ID.String(), Before: jsonb(map[string]any{"status": sub.Status}),
		After: jsonb(map[string]any{"status": SubscriptionCancelled, "reason": reason}),
	})
	return updated, nil
}

// RunRenewalPass charges due subscriptions from the wallet. It is safe to run
// repeatedly: the wallet reference contains the period end, so a retried pass
// cannot charge the same month twice.
func (s *Service) RunRenewalPass(ctx context.Context, limit int) (charged, failed int) {
	if limit <= 0 {
		limit = 100
	}
	var subs []BusinessSubscription
	if err := s.repo.DB().WithContext(ctx).Preload("Plan").
		Where("status IN ? AND next_billing_date IS NOT NULL AND next_billing_date <= ?", []string{SubscriptionActive, SubscriptionPastDue, SubscriptionTrialing}, time.Now().UTC()).
		Limit(limit).Find(&subs).Error; err != nil {
		return 0, 0
	}
	for _, sub := range subs {
		if sub.Plan == nil {
			continue
		}
		periodStart := sub.CurrentPeriodEnd
		periodEnd := periodStart.AddDate(0, 1, 0)
		if sub.BillingInterval == "year" {
			periodEnd = periodStart.AddDate(1, 0, 0)
		}
		reference := fmt.Sprintf("subrenew_%s_%d", sub.ID.String(), periodStart.Unix())
		price := sub.PriceMinor
		if price == 0 {
			price = sub.Plan.PriceMinor
		}
		if price > 0 {
			if _, _, _, err := s.walletRepo.Debit(ctx, sub.BusinessID, price, reference, subscriptionChargeKind,
				fmt.Sprintf("%s plan renewal", sub.Plan.Name), map[string]any{"subscription_id": sub.ID.String(), "currency": sub.Currency}); err != nil {
				_, _ = s.repo.UpdateSubscription(ctx, sub.ID, map[string]any{"status": SubscriptionPastDue})
				s.invalidateSubscription(ctx, sub.BusinessID)
				failed++
				continue
			}
		}
		_, _ = s.repo.UpdateSubscription(ctx, sub.ID, map[string]any{
			"status": SubscriptionActive, "current_period_start": periodStart, "current_period_end": periodEnd,
			"next_billing_date": periodEnd,
		})
		s.invalidateSubscription(ctx, sub.BusinessID)
		charged++
	}
	return charged, failed
}

// ExpireSubscriptions marks ended active or trialing businesses as expired and
// clears their cached entitlements. Past-due rows stay past due so the owner
// can see the failed renewal and fix the wallet.
func (s *Service) ExpireSubscriptions(ctx context.Context, limit int) (int, error) {
	if limit <= 0 {
		limit = 200
	}
	now := time.Now().UTC()
	var subs []BusinessSubscription
	if err := s.repo.DB().WithContext(ctx).
		Where("status IN ? AND current_period_end <= ?", []string{SubscriptionTrialing, SubscriptionActive}, now).
		Limit(limit).Find(&subs).Error; err != nil {
		return 0, fmt.Errorf("list expired subscriptions: %w", err)
	}
	expired := 0
	for _, sub := range subs {
		if _, err := s.repo.UpdateSubscription(ctx, sub.ID, map[string]any{"status": SubscriptionExpired}); err != nil {
			continue
		}
		s.invalidateSubscription(ctx, sub.BusinessID)
		expired++
	}
	return expired, nil
}

func (s *Service) Wallet(ctx context.Context, businessID uuid.UUID) (*wallets.Wallet, []WalletReservation, error) {
	return s.repo.WalletView(ctx, businessID)
}

func (s *Service) WalletTransactions(ctx context.Context, businessID uuid.UUID, limit, offset int, search, kind string) ([]wallets.Transaction, int64, error) {
	return s.walletRepo.ListTransactions(ctx, businessID, limit, offset, search, kind)
}

func (s *Service) WalletTransactionStats(ctx context.Context, businessID uuid.UUID) (wallets.TransactionStats, error) {
	return s.walletRepo.TransactionStats(ctx, businessID)
}

func (s *Service) UpdateWalletSettings(ctx context.Context, businessID uuid.UUID, patch WalletSettingsPatch) (*wallets.Wallet, error) {
	updates := map[string]any{}
	if patch.LowBalanceThresholdMinor != nil {
		if *patch.LowBalanceThresholdMinor < 0 {
			return nil, apperrors.Invalid(fmt.Errorf("low balance threshold cannot be negative"))
		}
		updates["low_balance_threshold_minor"] = *patch.LowBalanceThresholdMinor
	}
	if patch.AutoTopUpEnabled != nil {
		updates["auto_top_up_enabled"] = *patch.AutoTopUpEnabled
	}
	if patch.AutoTopUpThresholdMinor != nil {
		if *patch.AutoTopUpThresholdMinor < 0 {
			return nil, apperrors.Invalid(fmt.Errorf("auto top-up threshold cannot be negative"))
		}
		updates["auto_top_up_threshold_minor"] = *patch.AutoTopUpThresholdMinor
	}
	if patch.AutoTopUpAmountMinor != nil {
		if *patch.AutoTopUpAmountMinor < 0 {
			return nil, apperrors.Invalid(fmt.Errorf("auto top-up amount cannot be negative"))
		}
		updates["auto_top_up_amount_minor"] = *patch.AutoTopUpAmountMinor
	}
	if patch.AutoTopUpMonthlyLimitMinor != nil {
		if *patch.AutoTopUpMonthlyLimitMinor < 0 {
			return nil, apperrors.Invalid(fmt.Errorf("auto top-up limit cannot be negative"))
		}
		updates["auto_top_up_monthly_limit_minor"] = *patch.AutoTopUpMonthlyLimitMinor
	}
	if len(updates) == 0 {
		return nil, apperrors.Invalid(fmt.Errorf("at least one wallet setting is required"))
	}
	return s.repo.UpdateWalletSettings(ctx, businessID, updates)
}

type WalletSettingsPatch struct {
	LowBalanceThresholdMinor   *int64 `json:"low_balance_threshold_minor"`
	AutoTopUpEnabled           *bool  `json:"auto_top_up_enabled"`
	AutoTopUpThresholdMinor    *int64 `json:"auto_top_up_threshold_minor"`
	AutoTopUpAmountMinor       *int64 `json:"auto_top_up_amount_minor"`
	AutoTopUpMonthlyLimitMinor *int64 `json:"auto_top_up_monthly_limit_minor"`
}

func (s *Service) Invoices(ctx context.Context, businessID uuid.UUID, limit, offset int, search string) ([]Invoice, int64, InvoiceTotals, error) {
	rows, total, err := s.repo.Invoices(ctx, businessID, limit, offset, search)
	if err != nil {
		return nil, 0, InvoiceTotals{}, err
	}
	totals, err := s.repo.InvoiceTotals(ctx, businessID)
	return rows, total, totals, err
}

func (s *Service) Invoice(ctx context.Context, businessID, id uuid.UUID) (*Invoice, error) {
	row, err := s.repo.InvoiceByID(ctx, businessID, id)
	if err == gorm.ErrRecordNotFound {
		return nil, apperrors.NotFound(fmt.Errorf("invoice not found"))
	}
	return row, err
}

func (s *Service) Postpaid(ctx context.Context, businessID uuid.UUID) (*CreditAccount, []CreditTransaction, error) {
	account, err := s.repo.GetCreditAccount(ctx, businessID)
	if err == gorm.ErrRecordNotFound {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	txns, _ := s.repo.CreditTransactions(ctx, businessID, 50)
	return account, txns, nil
}

func (s *Service) RequestPostpaid(ctx context.Context, actorID, businessID uuid.UUID) (*CreditAccount, error) {
	account, err := s.repo.UpsertCreditRequest(ctx, businessID)
	if err != nil {
		return nil, err
	}
	_ = s.repo.CreateAuditLog(ctx, &AuditLog{
		ActorUserID: &actorID, BusinessID: &businessID, Action: "postpaid.request",
		EntityType: "credit_account", EntityID: account.ID.String(), After: jsonb(map[string]any{"status": account.Status}),
	})
	return account, nil
}
