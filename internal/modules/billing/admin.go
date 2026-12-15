package billing

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"

	apperrors "github.com/kuipid01/bizup/internal/platform/errors"
)

type AdminOverview struct {
	Currency                 string           `json:"currency"`
	Month                    string           `json:"month"`
	SubscriptionRevenueMinor int64            `json:"subscription_revenue_minor"`
	UsageChargesMinor        int64            `json:"usage_charges_minor"`
	ProviderExpensesMinor    int64            `json:"provider_expenses_minor"`
	BiztikaUsageFeesMinor    int64            `json:"biztika_usage_fees_minor"`
	GrossContributionMinor   int64            `json:"gross_contribution_minor"`
	OutstandingPostpaidMinor int64            `json:"outstanding_postpaid_minor"`
	UnpaidInvoicesMinor      int64            `json:"unpaid_invoices_minor"`
	WalletLiabilitiesMinor   int64            `json:"wallet_liabilities_minor"`
	ActiveSubscriptions      int64            `json:"active_subscriptions"`
	Trend                    []map[string]any `json:"monthly_trend"`
}

func (s *Service) AdminOverview(ctx context.Context) (*AdminOverview, error) {
	now := time.Now().UTC()
	monthStart := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
	nextMonth := monthStart.AddDate(0, 1, 0)
	out := &AdminOverview{Currency: s.cfg.Currency, Month: monthStart.Format("2006-01")}
	if err := s.repo.DB().WithContext(ctx).Raw(`
		SELECT COALESCE(SUM(p.price_minor),0) AS subscription_revenue, COUNT(*) AS active_subscriptions
		FROM business_subscriptions s
		JOIN subscription_plans p ON p.id = s.plan_id
		WHERE s.status IN ('trialing','active','past_due')`).
		Row().Scan(&out.SubscriptionRevenueMinor, &out.ActiveSubscriptions); err != nil {
		return nil, fmt.Errorf("subscription revenue: %w", err)
	}
	type usageTotals struct {
		Charge   int64
		Provider int64
		Fee      int64
	}
	var totals usageTotals
	if err := s.repo.DB().WithContext(ctx).Model(&UsageEvent{}).
		Select("COALESCE(SUM(merchant_charge_minor),0) AS charge, COALESCE(SUM(provider_cost_ngn_minor),0) AS provider, COALESCE(SUM(bizup_fee_minor),0) AS fee").
		Where("status = ? AND occurred_at >= ? AND occurred_at < ?", UsageSettled, monthStart, nextMonth).
		Scan(&totals).Error; err != nil {
		return nil, err
	}
	out.UsageChargesMinor = totals.Charge
	out.ProviderExpensesMinor = totals.Provider
	out.BiztikaUsageFeesMinor = totals.Fee
	out.GrossContributionMinor = out.SubscriptionRevenueMinor + totals.Fee
	_ = s.repo.DB().WithContext(ctx).Model(&CreditAccount{}).
		Select("COALESCE(SUM(outstanding_minor),0)").Where("status IN ?", []string{CreditActive, CreditSuspended}).Scan(&out.OutstandingPostpaidMinor).Error
	_ = s.repo.DB().WithContext(ctx).Model(&Invoice{}).
		Select("COALESCE(SUM(outstanding_amount_minor),0)").Where("status IN ?", []string{InvoiceIssued, InvoicePartiallyPaid, InvoiceOverdue}).Scan(&out.UnpaidInvoicesMinor).Error
	_ = s.repo.DB().WithContext(ctx).Table("business_wallets").Select("COALESCE(SUM(balance_minor),0)").Scan(&out.WalletLiabilitiesMinor).Error

	type trendRow struct {
		Month       time.Time
		SubRevenue  int64
		UsageCharge int64
		Provider    int64
		Fee         int64
	}
	var trend []trendRow
	if err := s.repo.DB().WithContext(ctx).Raw(`
		WITH months AS (
		  SELECT generate_series(date_trunc('month', ?::timestamptz) - interval '5 months', date_trunc('month', ?::timestamptz), interval '1 month') AS month
		)
		SELECT m.month,
		       COALESCE((SELECT SUM(p.price_minor) FROM business_subscriptions s JOIN subscription_plans p ON p.id=s.plan_id
		                 WHERE s.status IN ('active','past_due') AND s.created_at < m.month + interval '1 month'),0) AS sub_revenue,
		       COALESCE((SELECT SUM(u.merchant_charge_minor) FROM usage_events u WHERE u.status='settled' AND u.occurred_at >= m.month AND u.occurred_at < m.month + interval '1 month'),0) AS usage_charge,
		       COALESCE((SELECT SUM(u.provider_cost_ngn_minor) FROM usage_events u WHERE u.status='settled' AND u.occurred_at >= m.month AND u.occurred_at < m.month + interval '1 month'),0) AS provider,
		       COALESCE((SELECT SUM(u.bizup_fee_minor) FROM usage_events u WHERE u.status='settled' AND u.occurred_at >= m.month AND u.occurred_at < m.month + interval '1 month'),0) AS fee
		FROM months m ORDER BY m.month`, now.Format(time.RFC3339), now.Format(time.RFC3339)).Scan(&trend).Error; err != nil {
		return nil, fmt.Errorf("monthly trend: %w", err)
	}
	for _, row := range trend {
		out.Trend = append(out.Trend, map[string]any{
			"month": row.Month.Format("2006-01"), "subscription_revenue_minor": row.SubRevenue,
			"usage_charges_minor": row.UsageCharge, "provider_expenses_minor": row.Provider,
			"bizup_fees_minor": row.Fee, "gross_contribution_minor": row.SubRevenue + row.Fee,
		})
	}
	return out, nil
}

type MerchantProfitability struct {
	BusinessID               uuid.UUID `json:"business_id"`
	BusinessName             string    `json:"business_name"`
	PlanName                 string    `json:"plan_name"`
	SubscriptionRevenueMinor int64     `json:"subscription_revenue_minor"`
	UsageChargesMinor        int64     `json:"usage_charges_minor"`
	ProviderCostsMinor       int64     `json:"provider_costs_minor"`
	BizUpFeesMinor           int64     `json:"bizup_fees_minor"`
	GrossContributionMinor   int64     `json:"gross_contribution_minor"`
	GrossMarginBPS           int       `json:"gross_margin_bps"`
	OutstandingMinor         int64     `json:"outstanding_postpaid_minor"`
}

func (s *Service) Profitability(ctx context.Context, from, to string, planID *uuid.UUID, serviceKey string) ([]MerchantProfitability, error) {
	start, end, err := parseWindow(from, to, time.Now().UTC())
	if err != nil {
		return nil, apperrors.Invalid(err)
	}
	query := `
		SELECT b.id AS business_id, b.name AS business_name,
		       COALESCE(p.name,'') AS plan_name,
		       COALESCE(p.price_minor,0) AS subscription_revenue_minor,
		       COALESCE(u.charge,0) AS usage_charges_minor,
		       COALESCE(u.provider,0) AS provider_costs_minor,
		       COALESCE(u.fee,0) AS bizup_fees_minor,
		       COALESCE(p.price_minor,0) + COALESCE(u.fee,0) AS gross_contribution_minor,
		       COALESCE(c.outstanding_minor,0) AS outstanding_minor
		FROM businesses b
		LEFT JOIN LATERAL (
		  SELECT sp.id, sp.name, sp.price_minor FROM business_subscriptions bs
		  JOIN subscription_plans sp ON sp.id = bs.plan_id
		  WHERE bs.business_id = b.id AND bs.status IN ('active','past_due','trialing')
		  ORDER BY bs.created_at DESC LIMIT 1
		) p ON TRUE
		LEFT JOIN LATERAL (
		  SELECT SUM(merchant_charge_minor) AS charge, SUM(provider_cost_ngn_minor) AS provider, SUM(bizup_fee_minor) AS fee
		  FROM usage_events WHERE business_id = b.id AND status='settled'
		    AND occurred_at >= ? AND occurred_at < ? AND (? = '' OR service_key = ?)
		) u ON TRUE
		LEFT JOIN credit_accounts c ON c.business_id = b.id
		WHERE (?::uuid IS NULL OR p.id = ?::uuid)
		ORDER BY gross_contribution_minor DESC, b.name ASC`
	var rows []MerchantProfitability
	planValue := interface{}(nil)
	if planID != nil {
		planValue = planID.String()
	}
	if err := s.repo.DB().WithContext(ctx).Raw(query, start, end, serviceKey, serviceKey, planValue, planValue).Scan(&rows).Error; err != nil {
		return nil, fmt.Errorf("merchant profitability: %w", err)
	}
	for i := range rows {
		grossRevenue := rows[i].SubscriptionRevenueMinor + rows[i].UsageChargesMinor
		if grossRevenue > 0 {
			rows[i].GrossMarginBPS = int(rows[i].GrossContributionMinor * 10000 / grossRevenue)
		}
	}
	return rows, nil
}

func (s *Service) MerchantProfitability(ctx context.Context, businessID uuid.UUID, from, to string) (*MerchantProfitability, []ServiceSpend, error) {
	rows, err := s.Profitability(ctx, from, to, nil, "")
	if err != nil {
		return nil, nil, err
	}
	for _, row := range rows {
		if row.BusinessID == businessID {
			start, end, err := parseWindow(from, to, time.Now().UTC())
			if err != nil {
				return nil, nil, apperrors.Invalid(err)
			}
			totals, err := s.repo.UsageTotals(ctx, businessID, start, end)
			if err != nil {
				return nil, nil, err
			}
			services, _ := s.repo.ListServices(ctx)
			names := map[string]CatalogService{}
			for _, service := range services {
				names[service.ServiceKey] = service
			}
			var spend []ServiceSpend
			for key, charge := range totals {
				if strings.HasPrefix(key, "charge:") {
					serviceKey := strings.TrimPrefix(key, "charge:")
					spend = append(spend, ServiceSpend{ServiceKey: serviceKey, ServiceName: names[serviceKey].ServiceName,
						Category: names[serviceKey].Category, ChargeMinor: charge, ProviderMinor: totals["provider:"+serviceKey], BizUpFeeMinor: totals["fee:"+serviceKey]})
				}
			}
			copy := row
			return &copy, spend, nil
		}
	}
	return nil, nil, apperrors.NotFound(fmt.Errorf("merchant not found"))
}

func (s *Service) AdminPlans(ctx context.Context) ([]SubscriptionPlan, error) {
	return s.repo.ListPlans(ctx, false)
}

type PlanInput struct {
	Name            string         `json:"name"`
	Slug            string         `json:"slug"`
	Description     string         `json:"description"`
	PriceMinor      *int64         `json:"price_minor"`
	Currency        string         `json:"currency"`
	BillingInterval string         `json:"billing_interval"`
	Active          *bool          `json:"active"`
	Entitlements    map[string]any `json:"entitlements"`
}

func (s *Service) CreatePlan(ctx context.Context, actorID uuid.UUID, in PlanInput) (*SubscriptionPlan, error) {
	if err := validatePlan(&in); err != nil {
		return nil, apperrors.Invalid(err)
	}
	active := true
	if in.Active != nil {
		active = *in.Active
	}
	price := int64(0)
	if in.PriceMinor != nil {
		price = *in.PriceMinor
	}
	plan := &SubscriptionPlan{ID: uuid.New(), Name: strings.TrimSpace(in.Name), Slug: strings.ToLower(strings.TrimSpace(in.Slug)),
		Description: strings.TrimSpace(in.Description), PriceMinor: price, Currency: strings.ToUpper(in.Currency),
		BillingInterval: in.BillingInterval, Active: active}
	if plan.Currency == "" {
		plan.Currency = s.cfg.Currency
	}
	if plan.BillingInterval == "" {
		plan.BillingInterval = "month"
	}
	if err := s.repo.CreatePlan(ctx, plan); err != nil {
		return nil, err
	}
	if len(in.Entitlements) > 0 {
		if err := s.repo.UpsertEntitlements(ctx, plan.ID, in.Entitlements); err != nil {
			return nil, err
		}
	}
	_ = s.repo.CreateAuditLog(ctx, &AuditLog{ActorUserID: &actorID, Action: "pricing.plan.create", EntityType: "subscription_plan",
		EntityID: plan.ID.String(), After: jsonb(map[string]any{"name": plan.Name, "price_minor": plan.PriceMinor})})
	return s.repo.PlanByID(ctx, plan.ID)
}

func (s *Service) UpdatePlan(ctx context.Context, actorID uuid.UUID, id uuid.UUID, in PlanInput) (*SubscriptionPlan, error) {
	updates := map[string]any{}
	if in.Name != "" {
		updates["name"] = strings.TrimSpace(in.Name)
	}
	if in.Description != "" {
		updates["description"] = strings.TrimSpace(in.Description)
	}
	if in.PriceMinor != nil {
		updates["price_minor"] = *in.PriceMinor
	}
	if in.Currency != "" {
		updates["currency"] = strings.ToUpper(in.Currency)
	}
	if in.BillingInterval != "" {
		if in.BillingInterval != "month" && in.BillingInterval != "year" {
			return nil, apperrors.Invalid(fmt.Errorf("billing_interval must be month or year"))
		}
		updates["billing_interval"] = in.BillingInterval
	}
	if in.Active != nil {
		updates["active"] = *in.Active
	}
	plan, err := s.repo.UpdatePlan(ctx, id, updates)
	if err != nil {
		return nil, err
	}
	if len(in.Entitlements) > 0 {
		if err := s.repo.UpsertEntitlements(ctx, id, in.Entitlements); err != nil {
			return nil, err
		}
		plan, _ = s.repo.PlanByID(ctx, id)
	}
	if ids, err := s.repo.BusinessIDsForPlan(ctx, id); err == nil {
		s.invalidateSubscription(ctx, ids...)
	}
	_ = s.repo.CreateAuditLog(ctx, &AuditLog{ActorUserID: &actorID, Action: "pricing.plan.update", EntityType: "subscription_plan",
		EntityID: id.String(), After: jsonb(updates)})
	return plan, nil
}

func validatePlan(in *PlanInput) error {
	if strings.TrimSpace(in.Name) == "" || strings.TrimSpace(in.Slug) == "" {
		return fmt.Errorf("name and slug are required")
	}
	if in.PriceMinor != nil && *in.PriceMinor < 0 {
		return fmt.Errorf("price cannot be negative")
	}
	if in.BillingInterval != "" && in.BillingInterval != "month" && in.BillingInterval != "year" {
		return fmt.Errorf("billing_interval must be month or year")
	}
	return nil
}

type PricingRuleInput struct {
	ServiceKey         string     `json:"service_key"`
	Provider           string     `json:"provider"`
	MarkupType         string     `json:"markup_type"`
	MarkupBPS          *int       `json:"markup_bps"`
	FixedFeeMinor      *int64     `json:"fixed_fee_minor"`
	MinimumChargeMinor *int64     `json:"minimum_charge_minor"`
	Currency           string     `json:"currency"`
	EffectiveFrom      *time.Time `json:"effective_from"`
	EffectiveUntil     *time.Time `json:"effective_until"`
	Active             *bool      `json:"active"`
}

func (s *Service) CreatePricingRule(ctx context.Context, actorID uuid.UUID, in PricingRuleInput) (*PricingRule, error) {
	row, err := buildPricingRule(in)
	if err != nil {
		return nil, apperrors.Invalid(err)
	}
	if _, err := s.repo.ServiceByKey(ctx, row.ServiceKey); err != nil {
		return nil, apperrors.Invalid(fmt.Errorf("unknown service_key"))
	}
	if err := s.repo.CreatePricingRule(ctx, row); err != nil {
		return nil, err
	}
	_ = s.repo.CreateAuditLog(ctx, &AuditLog{ActorUserID: &actorID, Action: "pricing.rule.create", EntityType: "pricing_rule",
		EntityID: row.ID.String(), After: jsonb(map[string]any{"service_key": row.ServiceKey, "markup_type": row.MarkupType, "markup_bps": row.MarkupBPS})})
	return row, nil
}

func buildPricingRule(in PricingRuleInput) (*PricingRule, error) {
	row := &PricingRule{ID: uuid.New(), ServiceKey: strings.TrimSpace(in.ServiceKey), Provider: strings.TrimSpace(in.Provider),
		MarkupType: in.MarkupType, Currency: strings.ToUpper(strings.TrimSpace(in.Currency)), Active: true, EffectiveFrom: time.Now().UTC()}
	if row.MarkupType == "" {
		row.MarkupType = "percentage"
	}
	switch row.MarkupType {
	case "percentage", "fixed", "hybrid", "pass_through":
	default:
		return nil, fmt.Errorf("markup_type must be percentage, fixed, hybrid or pass_through")
	}
	if in.MarkupBPS != nil {
		row.MarkupBPS = *in.MarkupBPS
	}
	if in.FixedFeeMinor != nil {
		row.FixedFeeMinor = *in.FixedFeeMinor
	}
	if in.MinimumChargeMinor != nil {
		row.MinimumChargeMinor = *in.MinimumChargeMinor
	}
	if in.EffectiveFrom != nil {
		row.EffectiveFrom = in.EffectiveFrom.UTC()
	}
	row.EffectiveUntil = in.EffectiveUntil
	if in.Active != nil {
		row.Active = *in.Active
	}
	if row.Currency == "" {
		row.Currency = "NGN"
	}
	if row.MarkupBPS < 0 || row.FixedFeeMinor < 0 || row.MinimumChargeMinor < 0 {
		return nil, fmt.Errorf("pricing values cannot be negative")
	}
	if row.EffectiveUntil != nil && !row.EffectiveUntil.After(row.EffectiveFrom) {
		return nil, fmt.Errorf("effective_until must be after effective_from")
	}
	return row, nil
}

func (s *Service) UpdatePricingRule(ctx context.Context, actorID, id uuid.UUID, in PricingRuleInput) (*PricingRule, error) {
	updates := map[string]any{}
	if in.Provider != "" {
		updates["provider"] = strings.TrimSpace(in.Provider)
	}
	if in.MarkupType != "" {
		if in.MarkupType != "percentage" && in.MarkupType != "fixed" && in.MarkupType != "hybrid" && in.MarkupType != "pass_through" {
			return nil, apperrors.Invalid(fmt.Errorf("invalid markup_type"))
		}
		updates["markup_type"] = in.MarkupType
	}
	if in.MarkupBPS != nil {
		updates["markup_bps"] = *in.MarkupBPS
	}
	if in.FixedFeeMinor != nil {
		updates["fixed_fee_minor"] = *in.FixedFeeMinor
	}
	if in.MinimumChargeMinor != nil {
		updates["minimum_charge_minor"] = *in.MinimumChargeMinor
	}
	if in.Currency != "" {
		updates["currency"] = strings.ToUpper(in.Currency)
	}
	if in.EffectiveFrom != nil {
		updates["effective_from"] = in.EffectiveFrom.UTC()
	}
	if in.EffectiveUntil != nil {
		updates["effective_until"] = in.EffectiveUntil.UTC()
	}
	if in.Active != nil {
		updates["active"] = *in.Active
	}
	if len(updates) == 0 {
		return nil, apperrors.Invalid(fmt.Errorf("at least one field is required"))
	}
	row, err := s.repo.UpdatePricingRule(ctx, id, updates)
	if err != nil {
		return nil, err
	}
	_ = s.repo.CreateAuditLog(ctx, &AuditLog{ActorUserID: &actorID, Action: "pricing.rule.update", EntityType: "pricing_rule", EntityID: id.String(), After: jsonb(updates)})
	return row, nil
}

type RateCardInput struct {
	Provider             string     `json:"provider"`
	ServiceKey           string     `json:"service_key"`
	ModelOrCategory      string     `json:"model_or_category"`
	CountryCode          string     `json:"country_code"`
	Unit                 string     `json:"unit"`
	Currency             string     `json:"currency"`
	InputRateNanos       *int64     `json:"input_rate_nanos"`
	CachedInputRateNanos *int64     `json:"cached_input_rate_nanos"`
	OutputRateNanos      *int64     `json:"output_rate_nanos"`
	UnitRateNanos        *int64     `json:"unit_rate_nanos"`
	EffectiveFrom        *time.Time `json:"effective_from"`
	EffectiveUntil       *time.Time `json:"effective_until"`
	SourceReference      string     `json:"source_reference"`
	Active               *bool      `json:"active"`
}

func (s *Service) CreateRateCard(ctx context.Context, actorID uuid.UUID, in RateCardInput) (*ProviderRateCard, error) {
	row := &ProviderRateCard{ID: uuid.New(), Provider: strings.TrimSpace(in.Provider), ServiceKey: strings.TrimSpace(in.ServiceKey),
		ModelOrCategory: strings.TrimSpace(in.ModelOrCategory), CountryCode: strings.ToUpper(strings.TrimSpace(in.CountryCode)),
		Unit: in.Unit, Currency: strings.ToUpper(strings.TrimSpace(in.Currency)), EffectiveFrom: time.Now().UTC(),
		SourceReference: strings.TrimSpace(in.SourceReference), Active: true}
	if row.Unit == "" {
		row.Unit = "unit"
	}
	if row.Currency == "" {
		row.Currency = s.cfg.Currency
	}
	if in.InputRateNanos != nil {
		row.InputRateNanos = *in.InputRateNanos
	}
	if in.CachedInputRateNanos != nil {
		row.CachedInputRateNanos = *in.CachedInputRateNanos
	}
	if in.OutputRateNanos != nil {
		row.OutputRateNanos = *in.OutputRateNanos
	}
	if in.UnitRateNanos != nil {
		row.UnitRateNanos = *in.UnitRateNanos
	}
	if in.EffectiveFrom != nil {
		row.EffectiveFrom = in.EffectiveFrom.UTC()
	}
	row.EffectiveUntil = in.EffectiveUntil
	if in.Active != nil {
		row.Active = *in.Active
	}
	if row.Provider == "" || row.ServiceKey == "" {
		return nil, apperrors.Invalid(fmt.Errorf("provider and service_key are required"))
	}
	if row.InputRateNanos < 0 || row.CachedInputRateNanos < 0 || row.OutputRateNanos < 0 || row.UnitRateNanos < 0 {
		return nil, apperrors.Invalid(fmt.Errorf("rates cannot be negative"))
	}
	if _, err := s.repo.ServiceByKey(ctx, row.ServiceKey); err != nil {
		return nil, apperrors.Invalid(fmt.Errorf("unknown service_key"))
	}
	if err := s.repo.CreateRateCard(ctx, row); err != nil {
		return nil, err
	}
	_ = s.repo.CreateAuditLog(ctx, &AuditLog{ActorUserID: &actorID, Action: "pricing.rate_card.create", EntityType: "provider_rate_card", EntityID: row.ID.String(),
		After: jsonb(map[string]any{"service_key": row.ServiceKey, "provider": row.Provider, "model": row.ModelOrCategory, "currency": row.Currency})})
	return row, nil
}

func (s *Service) UpdateRateCard(ctx context.Context, actorID, id uuid.UUID, in RateCardInput) (*ProviderRateCard, error) {
	updates := map[string]any{}
	if in.ModelOrCategory != "" {
		updates["model_or_category"] = strings.TrimSpace(in.ModelOrCategory)
	}
	if in.CountryCode != "" {
		updates["country_code"] = strings.ToUpper(strings.TrimSpace(in.CountryCode))
	}
	if in.Unit != "" {
		updates["unit"] = in.Unit
	}
	if in.Currency != "" {
		updates["currency"] = strings.ToUpper(in.Currency)
	}
	if in.InputRateNanos != nil {
		updates["input_rate_nanos"] = *in.InputRateNanos
	}
	if in.CachedInputRateNanos != nil {
		updates["cached_input_rate_nanos"] = *in.CachedInputRateNanos
	}
	if in.OutputRateNanos != nil {
		updates["output_rate_nanos"] = *in.OutputRateNanos
	}
	if in.UnitRateNanos != nil {
		updates["unit_rate_nanos"] = *in.UnitRateNanos
	}
	if in.EffectiveFrom != nil {
		updates["effective_from"] = in.EffectiveFrom.UTC()
	}
	if in.EffectiveUntil != nil {
		updates["effective_until"] = in.EffectiveUntil.UTC()
	}
	if in.SourceReference != "" {
		updates["source_reference"] = strings.TrimSpace(in.SourceReference)
	}
	if in.Active != nil {
		updates["active"] = *in.Active
	}
	if len(updates) == 0 {
		return nil, apperrors.Invalid(fmt.Errorf("at least one field is required"))
	}
	row, err := s.repo.UpdateRateCard(ctx, id, updates)
	if err != nil {
		return nil, err
	}
	_ = s.repo.CreateAuditLog(ctx, &AuditLog{ActorUserID: &actorID, Action: "pricing.rate_card.update", EntityType: "provider_rate_card", EntityID: id.String(), After: jsonb(updates)})
	return row, nil
}

func (s *Service) CreateFXRate(ctx context.Context, actorID uuid.UUID, base, quote string, rateNanos int64, source string, effectiveFrom *time.Time) (*FXRate, error) {
	base = strings.ToUpper(strings.TrimSpace(base))
	quote = strings.ToUpper(strings.TrimSpace(quote))
	if quote == "" {
		quote = s.cfg.Currency
	}
	if base == "" || rateNanos <= 0 {
		return nil, apperrors.Invalid(fmt.Errorf("base currency and a positive rate are required"))
	}
	at := time.Now().UTC()
	if effectiveFrom != nil {
		at = effectiveFrom.UTC()
	}
	row := &FXRate{ID: uuid.New(), BaseCurrency: base, QuoteCurrency: quote, RateNanos: rateNanos, EffectiveFrom: at, Source: strings.TrimSpace(source)}
	if err := s.repo.CreateFXRate(ctx, row); err != nil {
		return nil, err
	}
	_ = s.repo.CreateAuditLog(ctx, &AuditLog{ActorUserID: &actorID, Action: "pricing.fx.create", EntityType: "fx_rate", EntityID: row.ID.String(),
		After: jsonb(map[string]any{"base": base, "quote": quote, "rate_nanos": rateNanos})})
	return row, nil
}

type PostpaidRequest struct {
	CreditAccount
	BusinessName string `json:"business_name"`
}

func (s *Service) PostpaidRequests(ctx context.Context, status string) ([]PostpaidRequest, error) {
	var rows []PostpaidRequest
	query := s.repo.DB().WithContext(ctx).Table("credit_accounts ca").
		Select("ca.*, b.name AS business_name").
		Joins("LEFT JOIN businesses b ON b.id = ca.business_id")
	if strings.TrimSpace(status) != "" {
		query = query.Where("ca.status = ?", strings.TrimSpace(status))
	}
	if err := query.Order("ca.created_at ASC").Scan(&rows).Error; err != nil {
		return nil, err
	}
	return rows, nil
}

func (s *Service) ApprovePostpaid(ctx context.Context, actorID, businessID uuid.UUID, creditLimitMinor int64, paymentTermsDays int) (*CreditAccount, error) {
	if creditLimitMinor <= 0 {
		return nil, apperrors.Invalid(fmt.Errorf("credit limit must be positive"))
	}
	if paymentTermsDays < 0 || paymentTermsDays > 365 {
		return nil, apperrors.Invalid(fmt.Errorf("payment terms must be between 0 and 365 days"))
	}
	account, err := s.repo.GetCreditAccount(ctx, businessID)
	if err == gorm.ErrRecordNotFound {
		return nil, apperrors.NotFound(fmt.Errorf("postpaid request not found"))
	}
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	updated, err := s.repo.UpdateCreditAccount(ctx, businessID, map[string]any{
		"status": CreditActive, "credit_limit_minor": creditLimitMinor,
		"available_credit_minor": creditLimitMinor - account.OutstandingMinor,
		"payment_terms_days":     paymentTermsDays, "approved_by": actorID, "approved_at": now,
	})
	if err != nil {
		return nil, err
	}
	_ = s.repo.CreateAuditLog(ctx, &AuditLog{ActorUserID: &actorID, BusinessID: &businessID, Action: "postpaid.approve",
		EntityType: "credit_account", EntityID: account.ID.String(),
		After: jsonb(map[string]any{"credit_limit_minor": creditLimitMinor, "payment_terms_days": paymentTermsDays})})
	return updated, nil
}

func (s *Service) SuspendPostpaid(ctx context.Context, actorID, businessID uuid.UUID, reason string) (*CreditAccount, error) {
	account, err := s.repo.GetCreditAccount(ctx, businessID)
	if err == gorm.ErrRecordNotFound {
		return nil, apperrors.NotFound(fmt.Errorf("credit account not found"))
	}
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	updated, err := s.repo.UpdateCreditAccount(ctx, businessID, map[string]any{"status": CreditSuspended, "suspended_at": now})
	if err != nil {
		return nil, err
	}
	_ = s.repo.CreateAuditLog(ctx, &AuditLog{ActorUserID: &actorID, BusinessID: &businessID, Action: "postpaid.suspend",
		EntityType: "credit_account", EntityID: account.ID.String(), After: jsonb(map[string]any{"reason": reason})})
	return updated, nil
}

func (s *Service) AdminMerchants(ctx context.Context, from, to string) ([]MerchantProfitability, error) {
	return s.Profitability(ctx, from, to, nil, "")
}
