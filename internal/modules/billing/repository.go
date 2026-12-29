package billing

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/kuipid01/bizup/internal/database/models"
	"github.com/kuipid01/bizup/internal/modules/wallets"
	apperrors "github.com/kuipid01/bizup/internal/platform/errors"
)

type Repository struct {
	db *gorm.DB
}

func NewRepository(db *gorm.DB) *Repository { return &Repository{db: db} }

func (r *Repository) DB() *gorm.DB { return r.db }

func (r *Repository) BootstrapAdmins(ctx context.Context, emails []string) error {
	for _, email := range emails {
		email = strings.ToLower(strings.TrimSpace(email))
		if email == "" {
			continue
		}
		var user struct{ ID uuid.UUID }
		if err := r.db.WithContext(ctx).Table("users").Select("id").Where("LOWER(email) = ?", email).Scan(&user).Error; err != nil {
			return fmt.Errorf("find platform admin %s: %w", email, err)
		}
		if user.ID == uuid.Nil {
			continue
		}
		if err := r.db.WithContext(ctx).Clauses(clause.OnConflict{DoNothing: true}).
			Create(&PlatformAdmin{UserID: user.ID}).Error; err != nil {
			return fmt.Errorf("grant platform admin: %w", err)
		}
	}
	return nil
}

func (r *Repository) IsPlatformAdmin(ctx context.Context, userID uuid.UUID) (bool, error) {
	var count int64
	if err := r.db.WithContext(ctx).Model(&PlatformAdmin{}).Where("user_id = ?", userID).Count(&count).Error; err != nil {
		return false, fmt.Errorf("check platform admin: %w", err)
	}
	return count > 0, nil
}

func (r *Repository) ListPlans(ctx context.Context, onlyActive bool) ([]SubscriptionPlan, error) {
	query := r.db.WithContext(ctx).Preload("Entitlements").Order("price_minor ASC")
	if onlyActive {
		query = query.Where("active = ?", true)
	}
	var plans []SubscriptionPlan
	if err := query.Find(&plans).Error; err != nil {
		return nil, fmt.Errorf("list subscription plans: %w", err)
	}
	return plans, nil
}

func (r *Repository) PlanByID(ctx context.Context, id uuid.UUID) (*SubscriptionPlan, error) {
	var plan SubscriptionPlan
	if err := r.db.WithContext(ctx).Preload("Entitlements").Where("id = ?", id).First(&plan).Error; err != nil {
		return nil, err
	}
	return &plan, nil
}

func (r *Repository) OwnerUserID(ctx context.Context, businessID uuid.UUID) (uuid.UUID, error) {
	var member models.BusinessMember
	err := r.db.WithContext(ctx).
		Joins("JOIN businesses ON businesses.id = business_members.business_id AND businesses.deleted_at IS NULL").
		Where("business_members.business_id = ? AND business_members.role = ? AND business_members.status = ? AND business_members.joined_at IS NOT NULL",
			businessID, models.BusinessRoleOwner, models.MembershipStatusActive).
		Order("business_members.created_at ASC").
		First(&member).Error
	if err != nil {
		return uuid.Nil, err
	}
	return member.UserID, nil
}

// currentSubscriptionStatuses includes every stored state so the merchant
// subscription endpoint can show an expired or cancelled plan instead of
// pretending the business never subscribed.
var currentSubscriptionStatuses = []string{
	SubscriptionTrialing, SubscriptionActive, SubscriptionPastDue,
	SubscriptionSuspended, SubscriptionCancelled, SubscriptionExpired,
}

// CurrentSubscription reads the latest subscription of THIS business. It does
// not follow the owner's user ID: the owner's other businesses have their own
// subscriptions and must not decide this business's entitlements.
func (r *Repository) CurrentSubscription(ctx context.Context, businessID uuid.UUID) (*BusinessSubscription, error) {
	var sub BusinessSubscription
	err := r.db.WithContext(ctx).Preload("Plan.Entitlements").
		Where("business_id = ? AND status IN ?", businessID, currentSubscriptionStatuses).
		Order("created_at DESC").First(&sub).Error
	if err != nil {
		return nil, err
	}
	return &sub, nil
}

// CurrentSubscriptionsForBusinesses reads the independent subscriptions of the
// given businesses (used only for the workspace-count allowance of an owner).
func (r *Repository) CurrentSubscriptionsForBusinesses(ctx context.Context, businessIDs []uuid.UUID) ([]BusinessSubscription, error) {
	if len(businessIDs) == 0 {
		return nil, nil
	}
	var subs []BusinessSubscription
	err := r.db.WithContext(ctx).Preload("Plan.Entitlements").
		Where("business_id IN ? AND status IN ?", businessIDs, currentSubscriptionStatuses).
		Order("created_at DESC").Find(&subs).Error
	if err != nil {
		return nil, fmt.Errorf("load business subscriptions: %w", err)
	}
	return subs, nil
}

// OwnedBusinessIDs lists the active businesses where the user is an active
// owner. It is used to count workspace capacity, never to resolve one
// business's subscription for access to another business.
func (r *Repository) OwnedBusinessIDs(ctx context.Context, userID uuid.UUID) ([]uuid.UUID, error) {
	var ids []uuid.UUID
	err := r.db.WithContext(ctx).
		Table("business_members").
		Joins("JOIN businesses ON businesses.id = business_members.business_id AND businesses.deleted_at IS NULL").
		Where("business_members.user_id = ? AND business_members.role = ? AND business_members.status = ? AND business_members.joined_at IS NOT NULL AND businesses.status = ?",
			userID, models.BusinessRoleOwner, models.MembershipStatusActive, models.BusinessStatusActive).
		Pluck("business_members.business_id", &ids).Error
	if err != nil {
		return nil, fmt.Errorf("list owned businesses: %w", err)
	}
	return ids, nil
}

// BusinessIDsForPlan returns the businesses that currently hold a plan so a
// plan change can clear their cached entitlements.
func (r *Repository) BusinessIDsForPlan(ctx context.Context, planID uuid.UUID) ([]uuid.UUID, error) {
	var ids []uuid.UUID
	err := r.db.WithContext(ctx).
		Model(&BusinessSubscription{}).
		Where("plan_id = ? AND status IN ?", planID, []string{SubscriptionTrialing, SubscriptionActive, SubscriptionPastDue, SubscriptionSuspended, SubscriptionCancelled}).
		Distinct("business_id").Pluck("business_id", &ids).Error
	if err != nil {
		return nil, fmt.Errorf("list businesses for plan: %w", err)
	}
	return ids, nil
}

// closeLiveSubscriptionsTx closes the live subscription of one business only.
// A user who owns other businesses keeps their other subscriptions.
func closeLiveSubscriptionsTx(tx *gorm.DB, businessID uuid.UUID) error {
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("business_id = ? AND status IN ?", businessID, []string{SubscriptionTrialing, SubscriptionActive, SubscriptionPastDue, SubscriptionSuspended}).
		Model(&BusinessSubscription{}).
		Updates(map[string]any{"status": SubscriptionCancelled, "cancelled_at": time.Now().UTC()}).Error; err != nil {
		return fmt.Errorf("close previous subscription: %w", err)
	}
	return nil
}

func (r *Repository) CreateSubscription(ctx context.Context, sub *BusinessSubscription) error {
	if sub.BusinessID == uuid.Nil {
		return fmt.Errorf("subscription business is required")
	}
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := closeLiveSubscriptionsTx(tx, sub.BusinessID); err != nil {
			return err
		}
		if err := tx.Create(sub).Error; err != nil {
			return fmt.Errorf("create subscription: %w", err)
		}
		return nil
	})
}

func (r *Repository) CreateSubscriptionCheckout(ctx context.Context, checkout *SubscriptionCheckout) error {
	if err := r.db.WithContext(ctx).Create(checkout).Error; err != nil {
		return fmt.Errorf("create subscription checkout: %w", err)
	}
	return nil
}

func (r *Repository) ReusableSubscriptionCheckout(ctx context.Context, businessID, planID uuid.UUID, after time.Time) (*SubscriptionCheckout, error) {
	var checkout SubscriptionCheckout
	err := r.db.WithContext(ctx).
		Where("business_id = ? AND plan_id = ? AND status = ? AND created_at >= ?", businessID, planID, CheckoutPending, after).
		Order("created_at DESC").First(&checkout).Error
	if err != nil {
		return nil, err
	}
	return &checkout, nil
}

func (r *Repository) SubscriptionCheckoutByReferenceOnly(ctx context.Context, reference string) (*SubscriptionCheckout, error) {
	var checkout SubscriptionCheckout
	if err := r.db.WithContext(ctx).Preload("Plan").
		Where("reference = ?", strings.TrimSpace(reference)).First(&checkout).Error; err != nil {
		return nil, err
	}
	return &checkout, nil
}

func (r *Repository) SubscriptionCheckoutByReference(ctx context.Context, businessID uuid.UUID, reference string) (*SubscriptionCheckout, error) {
	var checkout SubscriptionCheckout
	if err := r.db.WithContext(ctx).Preload("Plan").
		Where("business_id = ? AND reference = ?", businessID, strings.TrimSpace(reference)).
		First(&checkout).Error; err != nil {
		return nil, err
	}
	return &checkout, nil
}

// CompleteSubscriptionCheckout activates the subscription and marks the
// checkout paid in one transaction. Replaying a paid checkout returns the
// existing subscription instead of charging or creating another one.
func (r *Repository) CompleteSubscriptionCheckout(ctx context.Context, businessID uuid.UUID, reference string, sub *BusinessSubscription) (*BusinessSubscription, error) {
	var result *BusinessSubscription
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var checkout SubscriptionCheckout
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("business_id = ? AND reference = ?", businessID, reference).
			First(&checkout).Error; err != nil {
			return err
		}
		if checkout.Status == CheckoutPaid && checkout.SubscriptionID != nil {
			var existing BusinessSubscription
			if err := tx.Preload("Plan.Entitlements").Where("id = ?", *checkout.SubscriptionID).First(&existing).Error; err != nil {
				return err
			}
			result = &existing
			return nil
		}
		if checkout.Status != CheckoutPending {
			return apperrors.Conflict(fmt.Errorf("subscription checkout is %s", checkout.Status))
		}
		if sub.BusinessID == uuid.Nil {
			return fmt.Errorf("subscription business is required")
		}
		if err := closeLiveSubscriptionsTx(tx, sub.BusinessID); err != nil {
			return err
		}
		if err := tx.Create(sub).Error; err != nil {
			return fmt.Errorf("create subscription: %w", err)
		}
		now := time.Now().UTC()
		if err := tx.Model(&checkout).Updates(map[string]any{
			"status": CheckoutPaid, "subscription_id": sub.ID, "paid_at": now, "updated_at": now,
		}).Error; err != nil {
			return fmt.Errorf("mark subscription checkout paid: %w", err)
		}
		result = sub
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

func (r *Repository) UpdateSubscription(ctx context.Context, id uuid.UUID, updates map[string]any) (*BusinessSubscription, error) {
	if err := r.db.WithContext(ctx).Model(&BusinessSubscription{}).Where("id = ?", id).Updates(updates).Error; err != nil {
		return nil, fmt.Errorf("update subscription: %w", err)
	}
	var sub BusinessSubscription
	if err := r.db.WithContext(ctx).Preload("Plan.Entitlements").Where("id = ?", id).First(&sub).Error; err != nil {
		return nil, err
	}
	return &sub, nil
}

func (r *Repository) ListServices(ctx context.Context) ([]CatalogService, error) {
	var rows []CatalogService
	if err := r.db.WithContext(ctx).Order("category, service_name").Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("list services: %w", err)
	}
	return rows, nil
}

func (r *Repository) ServiceByKey(ctx context.Context, key string) (*CatalogService, error) {
	var row CatalogService
	if err := r.db.WithContext(ctx).Where("service_key = ?", key).First(&row).Error; err != nil {
		return nil, err
	}
	return &row, nil
}

func (r *Repository) PricingRuleFor(ctx context.Context, serviceKey, provider string, at time.Time) (*PricingRule, error) {
	var row PricingRule
	query := r.db.WithContext(ctx).Where(
		"service_key = ? AND active = ? AND effective_from <= ? AND (effective_until IS NULL OR effective_until > ?)",
		serviceKey, true, at, at,
	)
	if provider != "" {
		query = query.Where("provider IN ?", []string{provider, ""})
	} else {
		query = query.Where("provider = ?", "")
	}
	err := query.Order("provider DESC, effective_from DESC").First(&row).Error
	if err != nil {
		return nil, err
	}
	return &row, nil
}

func (r *Repository) RateCardFor(ctx context.Context, serviceKey, provider, model, country string, at time.Time) (*ProviderRateCard, error) {
	var row ProviderRateCard
	query := r.db.WithContext(ctx).Where(
		"service_key = ? AND provider = ? AND active = ? AND effective_from <= ? AND (effective_until IS NULL OR effective_until > ?)",
		serviceKey, provider, true, at, at,
	)
	query = query.Where("model_or_category IN ?", []string{model, ""})
	query = query.Where("country_code IN ?", []string{country, ""})
	err := query.Order("country_code DESC, model_or_category DESC, effective_from DESC").First(&row).Error
	if err != nil {
		return nil, err
	}
	return &row, nil
}

func (r *Repository) FXRateFor(ctx context.Context, base string, at time.Time) (*FXRate, error) {
	base = strings.ToUpper(strings.TrimSpace(base))
	if base == "NGN" {
		return &FXRate{BaseCurrency: "NGN", QuoteCurrency: "NGN", RateNanos: 1_000_000_000}, nil
	}
	var row FXRate
	err := r.db.WithContext(ctx).Where(
		"base_currency = ? AND quote_currency = 'NGN' AND effective_from <= ? AND (effective_until IS NULL OR effective_until > ?)",
		base, at, at,
	).Order("effective_from DESC").First(&row).Error
	if err != nil {
		return nil, err
	}
	return &row, nil
}

func (r *Repository) ListPricingRules(ctx context.Context) ([]PricingRule, error) {
	var rows []PricingRule
	if err := r.db.WithContext(ctx).Order("service_key, effective_from DESC").Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("list pricing rules: %w", err)
	}
	return rows, nil
}

func (r *Repository) ListRateCards(ctx context.Context) ([]ProviderRateCard, error) {
	var rows []ProviderRateCard
	if err := r.db.WithContext(ctx).Order("service_key, provider, effective_from DESC").Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("list rate cards: %w", err)
	}
	return rows, nil
}

func (r *Repository) BusinessCurrency(ctx context.Context, businessID uuid.UUID) string {
	var row struct{ Currency string }
	_ = r.db.WithContext(ctx).Table("businesses").Select("currency").Where("id = ?", businessID).Scan(&row).Error
	currency := strings.ToUpper(strings.TrimSpace(row.Currency))
	if currency == "" {
		return "NGN"
	}
	return currency
}

func (r *Repository) BusinessCountry(ctx context.Context, businessID uuid.UUID) (string, error) {
	var row struct{ Country string }
	if err := r.db.WithContext(ctx).Table("businesses").Select("country").Where("id = ?", businessID).Scan(&row).Error; err != nil {
		return "", fmt.Errorf("load business country: %w", err)
	}
	return strings.ToUpper(strings.TrimSpace(row.Country)), nil
}

func (r *Repository) CountryPricingProfiles(ctx context.Context, onlyActive bool) ([]CountryPricingProfile, error) {
	query := r.db.WithContext(ctx).Order("country_name")
	if onlyActive {
		query = query.Where("active = ?", true)
	}
	var rows []CountryPricingProfile
	if err := query.Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("list country pricing profiles: %w", err)
	}
	return rows, nil
}

func (r *Repository) CountryPricingProfile(ctx context.Context, code string) (*CountryPricingProfile, error) {
	var row CountryPricingProfile
	if err := r.db.WithContext(ctx).Where("country_code = ? AND active = ?", code, true).First(&row).Error; err != nil {
		return nil, err
	}
	return &row, nil
}

func (r *Repository) ListFXRates(ctx context.Context) ([]FXRate, error) {
	var rows []FXRate
	if err := r.db.WithContext(ctx).Order("base_currency, effective_from DESC").Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("list FX rates: %w", err)
	}
	return rows, nil
}

func (r *Repository) CreatePricingRule(ctx context.Context, row *PricingRule) error {
	return r.db.WithContext(ctx).Create(row).Error
}

func (r *Repository) UpdatePricingRule(ctx context.Context, id uuid.UUID, updates map[string]any) (*PricingRule, error) {
	if err := r.db.WithContext(ctx).Model(&PricingRule{}).Where("id = ?", id).Updates(updates).Error; err != nil {
		return nil, err
	}
	var row PricingRule
	if err := r.db.WithContext(ctx).Where("id = ?", id).First(&row).Error; err != nil {
		return nil, err
	}
	return &row, nil
}

func (r *Repository) CreateRateCard(ctx context.Context, row *ProviderRateCard) error {
	return r.db.WithContext(ctx).Create(row).Error
}

func (r *Repository) UpdateRateCard(ctx context.Context, id uuid.UUID, updates map[string]any) (*ProviderRateCard, error) {
	if err := r.db.WithContext(ctx).Model(&ProviderRateCard{}).Where("id = ?", id).Updates(updates).Error; err != nil {
		return nil, err
	}
	var row ProviderRateCard
	if err := r.db.WithContext(ctx).Where("id = ?", id).First(&row).Error; err != nil {
		return nil, err
	}
	return &row, nil
}

func (r *Repository) CreateFXRate(ctx context.Context, row *FXRate) error {
	return r.db.WithContext(ctx).Create(row).Error
}

func (r *Repository) UpdatePlan(ctx context.Context, id uuid.UUID, updates map[string]any) (*SubscriptionPlan, error) {
	if err := r.db.WithContext(ctx).Model(&SubscriptionPlan{}).Where("id = ?", id).Updates(updates).Error; err != nil {
		return nil, err
	}
	return r.PlanByID(ctx, id)
}

func (r *Repository) CreatePlan(ctx context.Context, plan *SubscriptionPlan) error {
	return r.db.WithContext(ctx).Create(plan).Error
}

func (r *Repository) UpsertEntitlements(ctx context.Context, planID uuid.UUID, values map[string]any) error {
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		for key, value := range values {
			encoded, _ := json.Marshal(value)
			row := PlanEntitlement{PlanID: planID, EntitlementKey: key, EntitlementValue: models.JSONB(encoded)}
			if err := tx.Clauses(clause.OnConflict{
				Columns:   []clause.Column{{Name: "plan_id"}, {Name: "entitlement_key"}},
				DoUpdates: clause.Assignments(map[string]any{"entitlement_value": models.JSONB(encoded), "updated_at": time.Now().UTC()}),
			}).Create(&row).Error; err != nil {
				return fmt.Errorf("save entitlement %s: %w", key, err)
			}
		}
		return nil
	})
}

func (r *Repository) ExistingUsage(ctx context.Context, businessID uuid.UUID, key string) (*UsageEvent, error) {
	var row UsageEvent
	err := r.db.WithContext(ctx).Where("business_id = ? AND idempotency_key = ?", businessID, key).First(&row).Error
	if err != nil {
		return nil, err
	}
	return &row, nil
}

func (r *Repository) UsageByID(ctx context.Context, businessID, id uuid.UUID) (*UsageEvent, error) {
	var row UsageEvent
	err := r.db.WithContext(ctx).Where("business_id = ? AND id = ?", businessID, id).First(&row).Error
	if err != nil {
		return nil, err
	}
	return &row, nil
}

func (r *Repository) ListUsage(ctx context.Context, businessID uuid.UUID, serviceKey, from, to, search string, limit, offset int) ([]UsageEvent, int64, error) {
	query := r.db.WithContext(ctx).Model(&UsageEvent{}).Where("business_id = ?", businessID)
	if serviceKey != "" {
		query = query.Where("service_key = ?", serviceKey)
	}
	if term := strings.TrimSpace(search); term != "" {
		pattern := "%" + term + "%"
		query = query.Where("service_key ILIKE ? OR provider ILIKE ? OR model ILIKE ? OR status ILIKE ? OR provider_reference ILIKE ?", pattern, pattern, pattern, pattern, pattern)
	}
	if from != "" {
		query = query.Where("occurred_at >= ?", from)
	}
	if to != "" {
		query = query.Where("occurred_at < ?", to)
	}
	var total int64
	if err := query.Count(&total).Error; err != nil {
		return nil, 0, fmt.Errorf("count usage: %w", err)
	}
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	var rows []UsageEvent
	if err := query.Order("occurred_at DESC").Limit(limit).Offset(offset).Find(&rows).Error; err != nil {
		return nil, 0, fmt.Errorf("list usage: %w", err)
	}
	return rows, total, nil
}

func (r *Repository) UsageTotals(ctx context.Context, businessID uuid.UUID, from, to time.Time) (map[string]int64, error) {
	type row struct {
		ServiceKey           string
		ProviderCostNGNMinor int64
		BizUpFeeMinor        int64
		MerchantChargeMinor  int64
	}
	var rows []row
	if err := r.db.WithContext(ctx).Model(&UsageEvent{}).
		Select("service_key, COALESCE(SUM(provider_cost_ngn_minor),0) AS provider_cost_ngn_minor, COALESCE(SUM(bizup_fee_minor),0) AS bizup_fee_minor, COALESCE(SUM(merchant_charge_minor),0) AS merchant_charge_minor").
		Where("business_id = ? AND status = ? AND occurred_at >= ? AND occurred_at < ?", businessID, UsageSettled, from, to).
		Group("service_key").Scan(&rows).Error; err != nil {
		return nil, fmt.Errorf("summarize usage: %w", err)
	}
	result := map[string]int64{}
	for _, item := range rows {
		result["charge:"+item.ServiceKey] = item.MerchantChargeMinor
		result["provider:"+item.ServiceKey] = item.ProviderCostNGNMinor
		result["fee:"+item.ServiceKey] = item.BizUpFeeMinor
		result["total_charge"] += item.MerchantChargeMinor
		result["total_provider"] += item.ProviderCostNGNMinor
		result["total_fee"] += item.BizUpFeeMinor
	}
	return result, nil
}

func (r *Repository) SettlementUsageTotals(ctx context.Context, businessID uuid.UUID, from, to time.Time) (map[string]int64, error) {
	type row struct {
		ServiceKey          string
		ProviderCostMinor   int64
		MerchantChargeMinor int64
		BizUpFeeMinor       int64
	}
	var rows []row
	if err := r.db.WithContext(ctx).Model(&UsageEvent{}).
		Select("service_key, COALESCE(SUM(settlement_provider_cost_minor),0) AS provider_cost_minor, COALESCE(SUM(settlement_amount_minor),0) AS merchant_charge_minor, COALESCE(SUM(settlement_bizup_fee_minor),0) AS bizup_fee_minor").
		Where("business_id = ? AND status = ? AND occurred_at >= ? AND occurred_at < ?", businessID, UsageSettled, from, to).
		Group("service_key").Scan(&rows).Error; err != nil {
		return nil, fmt.Errorf("summarize settlement usage: %w", err)
	}
	result := map[string]int64{}
	for _, item := range rows {
		result["charge:"+item.ServiceKey] = item.MerchantChargeMinor
		result["provider:"+item.ServiceKey] = item.ProviderCostMinor
		result["fee:"+item.ServiceKey] = item.BizUpFeeMinor
		result["total_charge"] += item.MerchantChargeMinor
		result["total_provider"] += item.ProviderCostMinor
		result["total_fee"] += item.BizUpFeeMinor
	}
	return result, nil
}

func (r *Repository) DailyUsageTotals(ctx context.Context, businessID uuid.UUID, from, to time.Time) ([]map[string]any, error) {
	type row struct {
		Day           time.Time
		ChargeMinor   int64
		ProviderMinor int64
	}
	var rows []row
	if err := r.db.WithContext(ctx).Model(&UsageEvent{}).
		Select("DATE_TRUNC('day', occurred_at) AS day, COALESCE(SUM(settlement_amount_minor),0) AS charge_minor, COALESCE(SUM(settlement_provider_cost_minor),0) AS provider_minor").
		Where("business_id = ? AND status = ? AND occurred_at >= ? AND occurred_at < ?", businessID, UsageSettled, from, to).
		Group("day").Order("day ASC").Scan(&rows).Error; err != nil {
		return nil, fmt.Errorf("daily usage: %w", err)
	}
	out := make([]map[string]any, 0, len(rows))
	for _, item := range rows {
		out = append(out, map[string]any{"date": item.Day.Format("2006-01-02"), "charge_minor": item.ChargeMinor, "provider_cost_minor": item.ProviderMinor})
	}
	return out, nil
}

func (r *Repository) CreateReservation(ctx context.Context, reservation *WalletReservation) error {
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var wallet wallets.Wallet
		err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("business_id = ?", reservation.BusinessID).First(&wallet).Error
		if err == gorm.ErrRecordNotFound {
			currency := r.BusinessCurrency(ctx, reservation.BusinessID)
			wallet = wallets.Wallet{BusinessID: reservation.BusinessID, Currency: currency, Version: 1}
			if err := tx.Create(&wallet).Error; err != nil {
				return err
			}
		} else if err != nil {
			return fmt.Errorf("lock wallet: %w", err)
		}
		available := wallet.BalanceMinor - wallet.ReservedMinor
		if available < reservation.ReservedAmountMinor {
			return &InsufficientBalanceError{RequiredMinor: reservation.ReservedAmountMinor, AvailableMinor: available}
		}
		if err := tx.Create(reservation).Error; err != nil {
			return fmt.Errorf("create reservation: %w", err)
		}
		return tx.Model(&wallet).Updates(map[string]any{
			"reserved_minor": gorm.Expr("reserved_minor + ?", reservation.ReservedAmountMinor),
			"version":        gorm.Expr("version + 1"),
			"updated_at":     time.Now().UTC(),
		}).Error
	})
}

func (r *Repository) ReleaseReservation(ctx context.Context, businessID uuid.UUID, reference string) error {
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var reservation WalletReservation
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("business_id = ? AND usage_reference = ?", businessID, reference).First(&reservation).Error; err != nil {
			return err
		}
		if reservation.Status != ReservationReserved && reservation.Status != ReservationPartiallySettled {
			return nil
		}
		remaining := reservation.ReservedAmountMinor - reservation.SettledAmountMinor - reservation.ReleasedAmountMinor
		if remaining < 0 {
			remaining = 0
		}
		if err := tx.Model(&reservation).Updates(map[string]any{
			"status": ReservationReleased, "released_amount_minor": reservation.ReleasedAmountMinor + remaining, "updated_at": time.Now().UTC(),
		}).Error; err != nil {
			return err
		}
		return tx.Model(&wallets.Wallet{}).Where("business_id = ?", businessID).Update("reserved_minor", gorm.Expr("GREATEST(reserved_minor - ?, 0)", remaining)).Error
	})
}

func (r *Repository) GetCreditAccount(ctx context.Context, businessID uuid.UUID) (*CreditAccount, error) {
	var row CreditAccount
	err := r.db.WithContext(ctx).Where("business_id = ?", businessID).First(&row).Error
	if err != nil {
		return nil, err
	}
	return &row, nil
}

func (r *Repository) UpsertCreditRequest(ctx context.Context, businessID uuid.UUID) (*CreditAccount, error) {
	var row CreditAccount
	err := r.db.WithContext(ctx).Where("business_id = ?", businessID).First(&row).Error
	if err == nil {
		return &row, nil
	}
	if err != gorm.ErrRecordNotFound {
		return nil, err
	}
	row = CreditAccount{BusinessID: businessID, Status: CreditPending}
	if err := r.db.WithContext(ctx).Create(&row).Error; err != nil {
		return nil, err
	}
	return &row, nil
}

func (r *Repository) UpdateCreditAccount(ctx context.Context, businessID uuid.UUID, updates map[string]any) (*CreditAccount, error) {
	if err := r.db.WithContext(ctx).Model(&CreditAccount{}).Where("business_id = ?", businessID).Updates(updates).Error; err != nil {
		return nil, err
	}
	return r.GetCreditAccount(ctx, businessID)
}

func (r *Repository) CreditTransactions(ctx context.Context, businessID uuid.UUID, limit int) ([]CreditTransaction, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	var rows []CreditTransaction
	if err := r.db.WithContext(ctx).Where("business_id = ?", businessID).Order("created_at DESC").Limit(limit).Find(&rows).Error; err != nil {
		return nil, err
	}
	return rows, nil
}

func (r *Repository) WalletView(ctx context.Context, businessID uuid.UUID) (*wallets.Wallet, []WalletReservation, error) {
	var wallet wallets.Wallet
	err := r.db.WithContext(ctx).Where("business_id = ?", businessID).First(&wallet).Error
	if err == gorm.ErrRecordNotFound {
		wallet = wallets.Wallet{BusinessID: businessID, Currency: r.BusinessCurrency(ctx, businessID), Version: 1}
		if err := r.db.WithContext(ctx).Create(&wallet).Error; err != nil {
			return nil, nil, err
		}
	} else if err != nil {
		return nil, nil, err
	}
	var reservations []WalletReservation
	if err := r.db.WithContext(ctx).Where("business_id = ? AND status IN ?", businessID, []string{ReservationReserved, ReservationPartiallySettled}).Order("created_at DESC").Find(&reservations).Error; err != nil {
		return nil, nil, err
	}
	return &wallet, reservations, nil
}

func (r *Repository) UpdateWalletSettings(ctx context.Context, businessID uuid.UUID, updates map[string]any) (*wallets.Wallet, error) {
	if _, _, err := r.WalletView(ctx, businessID); err != nil {
		return nil, err
	}
	if err := r.db.WithContext(ctx).Model(&wallets.Wallet{}).Where("business_id = ?", businessID).Updates(updates).Error; err != nil {
		return nil, err
	}
	var wallet wallets.Wallet
	if err := r.db.WithContext(ctx).Where("business_id = ?", businessID).First(&wallet).Error; err != nil {
		return nil, err
	}
	return &wallet, nil
}

func (r *Repository) Invoices(ctx context.Context, businessID uuid.UUID, limit, offset int, search string) ([]Invoice, int64, error) {
	if limit <= 0 || limit > 100 {
		limit = 50
	}
	query := r.db.WithContext(ctx).Model(&Invoice{}).Where("business_id = ?", businessID)
	if term := strings.TrimSpace(search); term != "" {
		pattern := "%" + term + "%"
		query = query.Where("invoice_number ILIKE ? OR status ILIKE ?", pattern, pattern)
	}
	var total int64
	if err := query.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	var rows []Invoice
	if err := query.Order("created_at DESC").Limit(limit).Offset(offset).Find(&rows).Error; err != nil {
		return nil, 0, err
	}
	return rows, total, nil
}

func (r *Repository) InvoiceTotals(ctx context.Context, businessID uuid.UUID) (InvoiceTotals, error) {
	var totals InvoiceTotals
	err := r.db.WithContext(ctx).Model(&Invoice{}).
		Select(`COALESCE(SUM(total_minor), 0) AS invoiced_minor,
			COALESCE(SUM(outstanding_amount_minor), 0) AS outstanding_minor,
			COALESCE(SUM(paid_amount_minor), 0) AS paid_minor`).
		Where("business_id = ? AND status <> ?", businessID, InvoiceVoid).
		Scan(&totals).Error
	if err != nil {
		return totals, fmt.Errorf("invoice totals: %w", err)
	}
	return totals, nil
}

func (r *Repository) InvoiceByID(ctx context.Context, businessID, id uuid.UUID) (*Invoice, error) {
	var row Invoice
	if err := r.db.WithContext(ctx).Preload("Items").Where("business_id = ? AND id = ?", businessID, id).First(&row).Error; err != nil {
		return nil, err
	}
	return &row, nil
}

func (r *Repository) CreateInvoice(ctx context.Context, invoice *Invoice) error {
	return r.db.WithContext(ctx).Create(invoice).Error
}

func (r *Repository) CreateAuditLog(ctx context.Context, log *AuditLog) error {
	return r.db.WithContext(ctx).Create(log).Error
}
