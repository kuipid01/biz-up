package automations

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/kuipid01/bizup/internal/database/models"
	apperrors "github.com/kuipid01/bizup/internal/platform/errors"
)

// Repository handles all DB operations for the automations module.
type Repository struct {
	db *gorm.DB
}

// NewRepository creates a new automations repository.
func NewRepository(db *gorm.DB) *Repository {
	return &Repository{db: db}
}

// ─── Shipping Zones ──────────────────────────────────────────────────────────

func (r *Repository) ListShippingZones(ctx context.Context, businessID uuid.UUID) ([]ShippingZone, error) {
	var zones []ShippingZone
	if err := r.db.WithContext(ctx).
		Where("business_id = ?", businessID).
		Preload("Rates").
		Order("is_default DESC, created_at ASC").
		Find(&zones).Error; err != nil {
		return nil, fmt.Errorf("list shipping zones: %w", err)
	}
	return zones, nil
}

func (r *Repository) GetShippingZone(ctx context.Context, businessID, zoneID uuid.UUID) (*ShippingZone, error) {
	var zone ShippingZone
	err := r.db.WithContext(ctx).
		Where("id = ? AND business_id = ?", zoneID, businessID).
		Preload("Rates").
		First(&zone).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, apperrors.NotFound(fmt.Errorf("shipping zone not found"))
	}
	if err != nil {
		return nil, fmt.Errorf("get shipping zone: %w", err)
	}
	return &zone, nil
}

func (r *Repository) CreateShippingZone(ctx context.Context, businessID uuid.UUID, input CreateShippingZoneInput) (*ShippingZone, error) {
	countries, _ := json.Marshal(input.Countries)
	regions, _ := json.Marshal(input.Regions)

	zone := ShippingZone{
		BusinessID: businessID,
		Name:       input.Name,
		Countries:  models.JSONB(countries),
		Regions:    models.JSONB(regions),
		IsDefault:  input.IsDefault,
	}

	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if input.IsDefault {
			if err := tx.Model(&ShippingZone{}).
				Where("business_id = ?", businessID).
				Update("is_default", false).Error; err != nil {
				return fmt.Errorf("clear default zones: %w", err)
			}
		}
		return tx.Create(&zone).Error
	})
	if err != nil {
		return nil, fmt.Errorf("create shipping zone: %w", err)
	}
	return &zone, nil
}

func (r *Repository) UpdateShippingZone(ctx context.Context, businessID, zoneID uuid.UUID, input UpdateShippingZoneInput) (*ShippingZone, error) {
	zone, err := r.GetShippingZone(ctx, businessID, zoneID)
	if err != nil {
		return nil, err
	}

	err = r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		updates := map[string]any{}
		if input.Name != nil {
			updates["name"] = *input.Name
		}
		if input.Countries != nil {
			b, _ := json.Marshal(input.Countries)
			updates["countries"] = models.JSONB(b)
		}
		if input.Regions != nil {
			b, _ := json.Marshal(input.Regions)
			updates["regions"] = models.JSONB(b)
		}
		if input.IsDefault != nil {
			updates["is_default"] = *input.IsDefault
			if *input.IsDefault {
				tx.Model(&ShippingZone{}).
					Where("business_id = ? AND id != ?", businessID, zoneID).
					Update("is_default", false)
			}
		}
		return tx.Model(zone).Updates(updates).Error
	})
	if err != nil {
		return nil, fmt.Errorf("update shipping zone: %w", err)
	}
	return zone, nil
}

func (r *Repository) DeleteShippingZone(ctx context.Context, businessID, zoneID uuid.UUID) error {
	res := r.db.WithContext(ctx).
		Where("id = ? AND business_id = ?", zoneID, businessID).
		Delete(&ShippingZone{})
	if res.Error != nil {
		return fmt.Errorf("delete shipping zone: %w", res.Error)
	}
	if res.RowsAffected == 0 {
		return apperrors.NotFound(fmt.Errorf("shipping zone not found"))
	}
	return nil
}

// ─── Shipping Rates ──────────────────────────────────────────────────────────

func (r *Repository) CreateShippingRate(ctx context.Context, businessID uuid.UUID, input CreateShippingRateInput) (*ShippingRate, error) {
	// Verify zone belongs to business
	var zone ShippingZone
	if err := r.db.WithContext(ctx).
		Where("id = ? AND business_id = ?", input.ZoneID, businessID).
		First(&zone).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, apperrors.NotFound(fmt.Errorf("shipping zone not found"))
		}
		return nil, fmt.Errorf("verify zone ownership: %w", err)
	}

	rate := ShippingRate{
		ZoneID:         input.ZoneID,
		BusinessID:     businessID,
		Name:           input.Name,
		MinWeightGrams: input.MinWeightGrams,
		MaxWeightGrams: input.MaxWeightGrams,
		MinOrderMinor:  input.MinOrderMinor,
		FreeAboveMinor: input.FreeAboveMinor,
		RateMinor:      input.RateMinor,
		IsActive:       input.IsActive,
		EstimatedDays:  input.EstimatedDays,
	}
	if err := r.db.WithContext(ctx).Create(&rate).Error; err != nil {
		return nil, fmt.Errorf("create shipping rate: %w", err)
	}
	return &rate, nil
}

func (r *Repository) UpdateShippingRate(ctx context.Context, businessID, rateID uuid.UUID, input UpdateShippingRateInput) (*ShippingRate, error) {
	var rate ShippingRate
	if err := r.db.WithContext(ctx).
		Where("id = ? AND business_id = ?", rateID, businessID).
		First(&rate).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, apperrors.NotFound(fmt.Errorf("shipping rate not found"))
		}
		return nil, fmt.Errorf("get shipping rate: %w", err)
	}

	updates := map[string]any{}
	if input.Name != nil {
		updates["name"] = *input.Name
	}
	if input.MinWeightGrams != nil {
		updates["min_weight_grams"] = *input.MinWeightGrams
	}
	if input.MaxWeightGrams != nil {
		updates["max_weight_grams"] = *input.MaxWeightGrams
	}
	if input.MinOrderMinor != nil {
		updates["min_order_minor"] = *input.MinOrderMinor
	}
	if input.FreeAboveMinor != nil {
		updates["free_above_minor"] = *input.FreeAboveMinor
	}
	if input.RateMinor != nil {
		updates["rate_minor"] = *input.RateMinor
	}
	if input.IsActive != nil {
		updates["is_active"] = *input.IsActive
	}
	if input.EstimatedDays != nil {
		updates["estimated_days"] = *input.EstimatedDays
	}

	if err := r.db.WithContext(ctx).Model(&rate).Updates(updates).Error; err != nil {
		return nil, fmt.Errorf("update shipping rate: %w", err)
	}
	return &rate, nil
}

func (r *Repository) DeleteShippingRate(ctx context.Context, businessID, rateID uuid.UUID) error {
	res := r.db.WithContext(ctx).
		Where("id = ? AND business_id = ?", rateID, businessID).
		Delete(&ShippingRate{})
	if res.Error != nil {
		return fmt.Errorf("delete shipping rate: %w", res.Error)
	}
	if res.RowsAffected == 0 {
		return apperrors.NotFound(fmt.Errorf("shipping rate not found"))
	}
	return nil
}

// ─── Payment Config ──────────────────────────────────────────────────────────

func (r *Repository) GetPaymentConfig(ctx context.Context, businessID uuid.UUID) (*PaymentConfig, error) {
	var cfg PaymentConfig
	err := r.db.WithContext(ctx).
		Where("business_id = ?", businessID).
		First(&cfg).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil // Not an error — config may not exist yet
	}
	if err != nil {
		return nil, fmt.Errorf("get payment config: %w", err)
	}
	return &cfg, nil
}

func (r *Repository) UpsertPaymentConfig(ctx context.Context, businessID uuid.UUID, input UpsertPaymentConfigInput) (*PaymentConfig, error) {
	methods, _ := json.Marshal(input.EnabledMethods)
	bank, _ := json.Marshal(input.BankDetails)
	codRules, _ := json.Marshal(input.CODRules)

	cfg := PaymentConfig{
		BusinessID:     businessID,
		EnabledMethods: models.JSONB(methods),
		BankDetails:    models.JSONB(bank),
		CODEnabled:     input.CODEnabled,
		CODRules:       models.JSONB(codRules),
	}

	err := r.db.WithContext(ctx).
		Where(PaymentConfig{BusinessID: businessID}).
		Assign(cfg).
		FirstOrCreate(&cfg).Error
	if err != nil {
		return nil, fmt.Errorf("upsert payment config: %w", err)
	}

	// Apply partial updates on existing record
	r.db.WithContext(ctx).Model(&cfg).Updates(map[string]any{
		"enabled_methods": models.JSONB(methods),
		"bank_details":    models.JSONB(bank),
		"cod_enabled":     input.CODEnabled,
		"cod_rules":       models.JSONB(codRules),
	})

	return &cfg, nil
}

// UserEmailVerified reports whether the signed-in user has proven control of
// their email address. Payment linking is restricted to verified identities.
func (r *Repository) UserEmailVerified(ctx context.Context, userID uuid.UUID) (bool, error) {
	var user models.User
	if err := r.db.WithContext(ctx).
		Select("id, email_verified_at").
		Where("id = ?", userID).
		First(&user).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return false, apperrors.Unauthenticated(fmt.Errorf("user not found"))
		}
		return false, fmt.Errorf("load user verification: %w", err)
	}
	return user.EmailVerifiedAt != nil, nil
}

func (r *Repository) ConnectPayConnect(ctx context.Context, businessID uuid.UUID, apiKey, baseURL, last4 string) (*PaymentConfig, error) {
	cfg := PaymentConfig{BusinessID: businessID}
	err := r.db.WithContext(ctx).
		Where(PaymentConfig{BusinessID: businessID}).
		FirstOrCreate(&cfg).Error
	if err != nil {
		return nil, fmt.Errorf("get/create payment config for payconnect: %w", err)
	}

	updates := map[string]any{
		"pay_connect_api_key":   apiKey,
		"pay_connect_key_last4": last4,
		"pay_connect_base_url":  baseURL,
		"pay_connect_connected": true,
		// A new key may belong to a different PayConnect account, so a processor
		// chosen for the old account must not carry over.
		"pay_connect_preferred_provider": "",
	}
	if err := r.db.WithContext(ctx).Model(&cfg).Updates(updates).Error; err != nil {
		return nil, fmt.Errorf("connect payconnect: %w", err)
	}
	return &cfg, nil
}

func (r *Repository) DisconnectPayConnect(ctx context.Context, businessID uuid.UUID) error {
	updates := map[string]any{
		"pay_connect_api_key":            "",
		"pay_connect_key_last4":          "",
		"pay_connect_base_url":           "",
		"pay_connect_connected":          false,
		"pay_connect_preferred_provider": "",
	}
	return r.db.WithContext(ctx).
		Model(&PaymentConfig{}).
		Where("business_id = ?", businessID).
		Updates(updates).Error
}

func (r *Repository) SetPayConnectPreferredProvider(ctx context.Context, businessID uuid.UUID, provider string) error {
	res := r.db.WithContext(ctx).
		Model(&PaymentConfig{}).
		Where("business_id = ? AND pay_connect_connected = true", businessID).
		Update("pay_connect_preferred_provider", provider)
	if res.Error != nil {
		return fmt.Errorf("set payconnect preferred provider: %w", res.Error)
	}
	if res.RowsAffected == 0 {
		return apperrors.NotFound(fmt.Errorf("payconnect not connected"))
	}
	return nil
}

func (r *Repository) GetPayConnectAPIKey(ctx context.Context, businessID uuid.UUID) (string, string, error) {
	var cfg PaymentConfig
	if err := r.db.WithContext(ctx).
		Select("pay_connect_api_key, pay_connect_base_url").
		Where("business_id = ? AND pay_connect_connected = true", businessID).
		First(&cfg).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return "", "", apperrors.NotFound(fmt.Errorf("payconnect not connected"))
		}
		return "", "", fmt.Errorf("get payconnect credentials: %w", err)
	}
	return cfg.PayConnectAPIKey, cfg.PayConnectBaseURL, nil
}

// ─── Automation Rules ────────────────────────────────────────────────────────

func (r *Repository) ListAutomationRules(ctx context.Context, businessID uuid.UUID) ([]AutomationRule, error) {
	var rules []AutomationRule
	if err := r.db.WithContext(ctx).
		Where("business_id = ?", businessID).
		Order("created_at DESC").
		Find(&rules).Error; err != nil {
		return nil, fmt.Errorf("list automation rules: %w", err)
	}
	return rules, nil
}

func (r *Repository) GetAutomationRule(ctx context.Context, businessID, ruleID uuid.UUID) (*AutomationRule, error) {
	var rule AutomationRule
	err := r.db.WithContext(ctx).
		Where("id = ? AND business_id = ?", ruleID, businessID).
		First(&rule).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, apperrors.NotFound(fmt.Errorf("automation rule not found"))
	}
	if err != nil {
		return nil, fmt.Errorf("get automation rule: %w", err)
	}
	return &rule, nil
}

func (r *Repository) CreateAutomationRule(ctx context.Context, businessID uuid.UUID, input CreateAutomationRuleInput) (*AutomationRule, error) {
	triggerCfg, _ := json.Marshal(input.TriggerConfig)
	condCfg, _ := json.Marshal(input.ConditionConfig)
	actions, _ := json.Marshal(input.Actions)

	rule := AutomationRule{
		BusinessID:      businessID,
		Name:            input.Name,
		Description:     input.Description,
		TriggerType:     input.TriggerType,
		TriggerConfig:   models.JSONB(triggerCfg),
		ConditionConfig: models.JSONB(condCfg),
		Actions:         models.JSONB(actions),
		IsActive:        input.IsActive,
	}
	if err := r.db.WithContext(ctx).Create(&rule).Error; err != nil {
		return nil, fmt.Errorf("create automation rule: %w", err)
	}
	return &rule, nil
}

func (r *Repository) UpdateAutomationRule(ctx context.Context, businessID, ruleID uuid.UUID, input UpdateAutomationRuleInput) (*AutomationRule, error) {
	rule, err := r.GetAutomationRule(ctx, businessID, ruleID)
	if err != nil {
		return nil, err
	}

	updates := map[string]any{}
	if input.Name != nil {
		updates["name"] = *input.Name
	}
	if input.Description != nil {
		updates["description"] = *input.Description
	}
	if input.TriggerType != nil {
		updates["trigger_type"] = *input.TriggerType
	}
	if input.TriggerConfig != nil {
		b, _ := json.Marshal(input.TriggerConfig)
		updates["trigger_config"] = models.JSONB(b)
	}
	if input.ConditionConfig != nil {
		b, _ := json.Marshal(input.ConditionConfig)
		updates["condition_config"] = models.JSONB(b)
	}
	if input.Actions != nil {
		b, _ := json.Marshal(input.Actions)
		updates["actions"] = models.JSONB(b)
	}
	if input.IsActive != nil {
		updates["is_active"] = *input.IsActive
	}

	if err := r.db.WithContext(ctx).Model(rule).Updates(updates).Error; err != nil {
		return nil, fmt.Errorf("update automation rule: %w", err)
	}
	return rule, nil
}

func (r *Repository) ToggleAutomationRule(ctx context.Context, businessID, ruleID uuid.UUID, isActive bool) (*AutomationRule, error) {
	rule, err := r.GetAutomationRule(ctx, businessID, ruleID)
	if err != nil {
		return nil, err
	}
	if err := r.db.WithContext(ctx).Model(rule).Update("is_active", isActive).Error; err != nil {
		return nil, fmt.Errorf("toggle automation rule: %w", err)
	}
	return rule, nil
}

func (r *Repository) DeleteAutomationRule(ctx context.Context, businessID, ruleID uuid.UUID) error {
	res := r.db.WithContext(ctx).
		Where("id = ? AND business_id = ?", ruleID, businessID).
		Delete(&AutomationRule{})
	if res.Error != nil {
		return fmt.Errorf("delete automation rule: %w", res.Error)
	}
	if res.RowsAffected == 0 {
		return apperrors.NotFound(fmt.Errorf("automation rule not found"))
	}
	return nil
}

func (r *Repository) IncrementRuleRunCount(ctx context.Context, ruleID uuid.UUID) error {
	return r.db.WithContext(ctx).
		Model(&AutomationRule{}).
		Where("id = ?", ruleID).
		UpdateColumn("run_count", gorm.Expr("run_count + 1")).Error
}

func (r *Repository) CreateAutomationLog(ctx context.Context, log AutomationLog) error {
	return r.db.WithContext(ctx).
		Omit(clause.Associations).
		Create(&log).Error
}

func (r *Repository) ListAutomationLogs(ctx context.Context, businessID, ruleID uuid.UUID, limit int) ([]AutomationLog, error) {
	var logs []AutomationLog
	q := r.db.WithContext(ctx).
		Where("business_id = ?", businessID).
		Order("created_at DESC").
		Limit(limit)
	if ruleID != uuid.Nil {
		q = q.Where("rule_id = ?", ruleID)
	}
	if err := q.Find(&logs).Error; err != nil {
		return nil, fmt.Errorf("list automation logs: %w", err)
	}
	return logs, nil
}
