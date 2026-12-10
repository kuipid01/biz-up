package automations

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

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

// ─── Payment Settings and Bank Accounts ──────────────────────────────────────

func (r *Repository) GetPaymentSettings(ctx context.Context, businessID uuid.UUID) (*PaymentSettings, error) {
	var settings PaymentSettings
	err := r.db.WithContext(ctx).Where("business_id = ?", businessID).First(&settings).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("get payment settings: %w", err)
	}
	return &settings, nil
}

func (r *Repository) UpsertPaymentSettings(ctx context.Context, businessID uuid.UUID, input UpsertPaymentConfigInput) (*PaymentSettings, error) {
	methods, err := json.Marshal(input.EnabledMethods)
	if err != nil {
		return nil, fmt.Errorf("encode enabled payment methods: %w", err)
	}
	codRules, err := json.Marshal(input.CODRules)
	if err != nil {
		return nil, fmt.Errorf("encode COD rules: %w", err)
	}

	var settings PaymentSettings
	err = r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var createErr error
		settings, createErr = ensurePaymentSettings(tx, businessID)
		if createErr != nil {
			return createErr
		}
		if err := tx.Model(&settings).Updates(map[string]any{
			"enabled_methods": models.JSONB(methods),
			"cod_enabled":     input.CODEnabled,
			"cod_rules":       models.JSONB(codRules),
		}).Error; err != nil {
			return fmt.Errorf("update payment settings: %w", err)
		}
		settings.EnabledMethods = models.JSONB(methods)
		settings.CODEnabled = input.CODEnabled
		settings.CODRules = models.JSONB(codRules)
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("upsert payment settings: %w", err)
	}
	return &settings, nil
}

func ensurePaymentSettings(tx *gorm.DB, businessID uuid.UUID) (PaymentSettings, error) {
	settings := PaymentSettings{BusinessID: businessID}
	if err := tx.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "business_id"}},
		DoNothing: true,
	}).Create(&settings).Error; err != nil {
		return PaymentSettings{}, fmt.Errorf("create payment settings: %w", err)
	}
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("business_id = ?", businessID).First(&settings).Error; err != nil {
		return PaymentSettings{}, fmt.Errorf("lock payment settings: %w", err)
	}
	return settings, nil
}

func (r *Repository) ListBankAccounts(ctx context.Context, businessID uuid.UUID) ([]BankAccount, error) {
	var accounts []BankAccount
	if err := r.db.WithContext(ctx).
		Where("business_id = ?", businessID).
		Order("is_default DESC, created_at ASC").
		Find(&accounts).Error; err != nil {
		return nil, fmt.Errorf("list bank accounts: %w", err)
	}
	return accounts, nil
}

func (r *Repository) CreateBankAccount(ctx context.Context, businessID uuid.UUID, input CreateBankAccountInput) (*BankAccount, error) {
	account := BankAccount{
		BusinessID:    businessID,
		BankName:      strings.TrimSpace(input.BankName),
		BankCode:      strings.TrimSpace(input.BankCode),
		AccountNumber: strings.TrimSpace(input.AccountNumber),
		AccountName:   strings.TrimSpace(input.AccountName),
		IsDefault:     input.IsDefault,
	}
	if err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		settings, err := ensurePaymentSettings(tx, businessID)
		if err != nil {
			return err
		}
		var count int64
		if err := tx.Model(&BankAccount{}).Where("payment_settings_id = ?", settings.ID).Count(&count).Error; err != nil {
			return fmt.Errorf("count bank accounts: %w", err)
		}
		if count >= 3 {
			return apperrors.Invalid(fmt.Errorf("a business can save at most three bank accounts"))
		}
		account.PaymentSettingsID = settings.ID
		if count == 0 {
			account.IsDefault = true
		}
		if account.IsDefault {
			if err := tx.Model(&BankAccount{}).
				Where("payment_settings_id = ?", settings.ID).
				Update("is_default", false).Error; err != nil {
				return fmt.Errorf("clear default bank account: %w", err)
			}
		}
		return tx.Create(&account).Error
	}); err != nil {
		return nil, fmt.Errorf("create bank account: %w", err)
	}
	return &account, nil
}

func (r *Repository) UpdateBankAccount(ctx context.Context, businessID, accountID uuid.UUID, input UpdateBankAccountInput) (*BankAccount, error) {
	var account BankAccount
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("id = ? AND business_id = ?", accountID, businessID).First(&account).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return apperrors.NotFound(fmt.Errorf("bank account not found"))
			}
			return fmt.Errorf("get bank account: %w", err)
		}
		if _, err := ensurePaymentSettings(tx, businessID); err != nil {
			return err
		}
		updates := map[string]any{}
		if input.BankName != nil {
			updates["bank_name"] = strings.TrimSpace(*input.BankName)
		}
		if input.BankCode != nil {
			updates["bank_code"] = strings.TrimSpace(*input.BankCode)
		}
		if input.AccountNumber != nil {
			updates["account_number"] = strings.TrimSpace(*input.AccountNumber)
		}
		if input.AccountName != nil {
			updates["account_name"] = strings.TrimSpace(*input.AccountName)
		}
		if input.IsDefault != nil {
			updates["is_default"] = *input.IsDefault
			if *input.IsDefault {
				if err := tx.Model(&BankAccount{}).
					Where("payment_settings_id = ? AND id != ?", account.PaymentSettingsID, account.ID).
					Update("is_default", false).Error; err != nil {
					return fmt.Errorf("clear default bank account: %w", err)
				}
			}
		}
		if err := tx.Model(&account).Updates(updates).Error; err != nil {
			return fmt.Errorf("update bank account: %w", err)
		}
		return tx.First(&account, "id = ?", account.ID).Error
	})
	if err != nil {
		return nil, err
	}
	return &account, nil
}

func (r *Repository) DeleteBankAccount(ctx context.Context, businessID, accountID uuid.UUID) error {
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		settings, err := ensurePaymentSettings(tx, businessID)
		if err != nil {
			return err
		}
		var account BankAccount
		if err := tx.Where("id = ? AND business_id = ?", accountID, businessID).First(&account).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return apperrors.NotFound(fmt.Errorf("bank account not found"))
			}
			return fmt.Errorf("get bank account: %w", err)
		}
		if err := tx.Delete(&account).Error; err != nil {
			return fmt.Errorf("delete bank account: %w", err)
		}
		if account.IsDefault {
			var next BankAccount
			err := tx.Where("payment_settings_id = ?", settings.ID).
				Order("created_at ASC").First(&next).Error
			if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
				return fmt.Errorf("find replacement default bank account: %w", err)
			}
			if err == nil {
				if err := tx.Model(&next).Update("is_default", true).Error; err != nil {
					return fmt.Errorf("set replacement default bank account: %w", err)
				}
			}
		}
		return nil
	})
}

func (r *Repository) HasCancelledOrders(ctx context.Context, businessID, customerID uuid.UUID) (bool, error) {
	var count int64
	if err := r.db.WithContext(ctx).Table("orders").
		Where("business_id = ? AND customer_id = ? AND order_status = ?", businessID, customerID, "cancelled").
		Limit(1).Count(&count).Error; err != nil {
		return false, fmt.Errorf("check customer cancelled orders: %w", err)
	}
	return count > 0, nil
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

func (r *Repository) GetPayConnectConnection(ctx context.Context, businessID uuid.UUID) (*PayConnectConnection, error) {
	var connection PayConnectConnection
	err := r.db.WithContext(ctx).Where("business_id = ?", businessID).First(&connection).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("get PayConnect connection: %w", err)
	}
	return &connection, nil
}

func (r *Repository) ConnectPayConnect(ctx context.Context, businessID uuid.UUID, apiKey, baseURL, last4 string) (*PayConnectConnection, error) {
	connection := PayConnectConnection{BusinessID: businessID}
	if err := r.db.WithContext(ctx).
		Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "business_id"}},
			DoNothing: true,
		}).Create(&connection).Error; err != nil {
		return nil, fmt.Errorf("create PayConnect connection: %w", err)
	}
	updates := map[string]any{
		"api_key":            apiKey,
		"key_last4":          last4,
		"base_url":           baseURL,
		"connected":          true,
		"preferred_provider": "",
	}
	if err := r.db.WithContext(ctx).Model(&PayConnectConnection{}).
		Where("business_id = ?", businessID).Updates(updates).Error; err != nil {
		return nil, fmt.Errorf("connect PayConnect: %w", err)
	}
	if err := r.db.WithContext(ctx).Where("business_id = ?", businessID).First(&connection).Error; err != nil {
		return nil, fmt.Errorf("reload PayConnect connection: %w", err)
	}
	return &connection, nil
}

func (r *Repository) DisconnectPayConnect(ctx context.Context, businessID uuid.UUID) error {
	updates := map[string]any{
		"api_key":            "",
		"key_last4":          "",
		"base_url":           "",
		"connected":          false,
		"preferred_provider": "",
	}
	return r.db.WithContext(ctx).
		Model(&PayConnectConnection{}).
		Where("business_id = ?", businessID).
		Updates(updates).Error
}

func (r *Repository) SetPayConnectPreferredProvider(ctx context.Context, businessID uuid.UUID, provider string) error {
	res := r.db.WithContext(ctx).
		Model(&PayConnectConnection{}).
		Where("business_id = ? AND connected = true", businessID).
		Update("preferred_provider", provider)
	if res.Error != nil {
		return fmt.Errorf("set payconnect preferred provider: %w", res.Error)
	}
	if res.RowsAffected == 0 {
		return apperrors.NotFound(fmt.Errorf("payconnect not connected"))
	}
	return nil
}

func (r *Repository) GetPayConnectAPIKey(ctx context.Context, businessID uuid.UUID) (string, string, error) {
	var connection PayConnectConnection
	if err := r.db.WithContext(ctx).
		Select("api_key, base_url").
		Where("business_id = ? AND connected = true", businessID).
		First(&connection).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return "", "", apperrors.NotFound(fmt.Errorf("payconnect not connected"))
		}
		return "", "", fmt.Errorf("get payconnect credentials: %w", err)
	}
	return connection.APIKey, connection.BaseURL, nil
}

func (r *Repository) GetPaystackConnection(ctx context.Context, businessID uuid.UUID) (*PaystackConnection, error) {
	var connection PaystackConnection
	err := r.db.WithContext(ctx).Where("business_id = ?", businessID).First(&connection).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("get Paystack connection: %w", err)
	}
	return &connection, nil
}

func (r *Repository) ConnectPaystack(ctx context.Context, businessID uuid.UUID, secretKey, publicKey, last4, currency string) (*PaystackConnection, error) {
	connection := PaystackConnection{BusinessID: businessID}
	if err := r.db.WithContext(ctx).
		Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "business_id"}},
			DoNothing: true,
		}).Create(&connection).Error; err != nil {
		return nil, fmt.Errorf("create Paystack connection: %w", err)
	}
	updates := map[string]any{
		"secret_key": secretKey,
		"public_key": publicKey,
		"key_last4":  last4,
		"currency":   currency,
		"connected":  true,
	}
	if err := r.db.WithContext(ctx).Model(&PaystackConnection{}).
		Where("business_id = ?", businessID).Updates(updates).Error; err != nil {
		return nil, fmt.Errorf("connect Paystack: %w", err)
	}
	if err := r.db.WithContext(ctx).Where("business_id = ?", businessID).First(&connection).Error; err != nil {
		return nil, fmt.Errorf("reload Paystack connection: %w", err)
	}
	return &connection, nil
}

func (r *Repository) DisconnectPaystack(ctx context.Context, businessID uuid.UUID) error {
	updates := map[string]any{
		"secret_key": "",
		"public_key": "",
		"key_last4":  "",
		"currency":   "",
		"connected":  false,
	}
	return r.db.WithContext(ctx).
		Model(&PaystackConnection{}).
		Where("business_id = ?", businessID).
		Updates(updates).Error
}

// GetPaystackSecretKey returns the connected secret key, or a not-found error
// when the store has not connected Paystack.
func (r *Repository) GetPaystackSecretKey(ctx context.Context, businessID uuid.UUID) (string, error) {
	var connection PaystackConnection
	if err := r.db.WithContext(ctx).
		Select("secret_key").
		Where("business_id = ? AND connected = true", businessID).
		First(&connection).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return "", apperrors.NotFound(fmt.Errorf("paystack not connected"))
		}
		return "", fmt.Errorf("get paystack credentials: %w", err)
	}
	if strings.TrimSpace(connection.SecretKey) == "" {
		return "", apperrors.NotFound(fmt.Errorf("paystack not connected"))
	}
	return connection.SecretKey, nil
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
	query := r.db.WithContext(ctx).Omit(clause.Associations)
	// A provider webhook has no rule behind it. Leaving the zero UUID in the
	// insert would fail the automation_rules foreign key and drop the log.
	if log.RuleID == uuid.Nil {
		query = query.Omit("RuleID")
	}
	return query.Create(&log).Error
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
