package automations

import "github.com/google/uuid"

// ─── Shipping DTOs ───────────────────────────────────────────────────────────

type CreateShippingZoneInput struct {
	Name      string   `json:"name"      validate:"required,max=120"`
	Countries []string `json:"countries"`
	Regions   []string `json:"regions"`
	IsDefault bool     `json:"is_default"`
}

type UpdateShippingZoneInput struct {
	Name      *string  `json:"name"`
	Countries []string `json:"countries"`
	Regions   []string `json:"regions"`
	IsDefault *bool    `json:"is_default"`
}

type CreateShippingRateInput struct {
	ZoneID         uuid.UUID `json:"zone_id"         validate:"required"`
	Name           string    `json:"name"            validate:"required,max=120"`
	MinWeightGrams int64     `json:"min_weight_grams"`
	MaxWeightGrams int64     `json:"max_weight_grams"`
	MinOrderMinor  int64     `json:"min_order_minor"`
	FreeAboveMinor int64     `json:"free_above_minor"`
	RateMinor      int64     `json:"rate_minor"      validate:"min=0"`
	IsActive       bool      `json:"is_active"`
	EstimatedDays  string    `json:"estimated_days"`
}

type UpdateShippingRateInput struct {
	Name           *string `json:"name"`
	MinWeightGrams *int64  `json:"min_weight_grams"`
	MaxWeightGrams *int64  `json:"max_weight_grams"`
	MinOrderMinor  *int64  `json:"min_order_minor"`
	FreeAboveMinor *int64  `json:"free_above_minor"`
	RateMinor      *int64  `json:"rate_minor"`
	IsActive       *bool   `json:"is_active"`
	EstimatedDays  *string `json:"estimated_days"`
}

// ─── Payment Config DTOs ─────────────────────────────────────────────────────

type UpsertPaymentConfigInput struct {
	EnabledMethods []string       `json:"enabled_methods"`
	BankDetails    map[string]any `json:"bank_details"`
	CODEnabled     bool           `json:"cod_enabled"`
	CODRules       map[string]any `json:"cod_rules"`
}

type CreateBankAccountInput struct {
	BankName      string `json:"bank_name"      validate:"required,max=120"`
	BankCode      string `json:"bank_code"      validate:"max=40"`
	AccountNumber string `json:"account_number" validate:"required"`
	AccountName   string `json:"account_name"   validate:"required,max=180"`
	IsDefault     bool   `json:"is_default"`
}

type UpdateBankAccountInput struct {
	BankName      *string `json:"bank_name"`
	BankCode      *string `json:"bank_code"`
	AccountNumber *string `json:"account_number"`
	AccountName   *string `json:"account_name"`
	IsDefault     *bool   `json:"is_default"`
}

type ConnectPayConnectInput struct {
	APIKey  string `json:"api_key"  validate:"required"`
	BaseURL string `json:"base_url"`
}

type ConnectPaystackInput struct {
	SecretKey string `json:"secret_key" validate:"required"`
	PublicKey string `json:"public_key"`
}

type BankAccountResponse struct {
	ID            string `json:"id"`
	BusinessID    string `json:"business_id"`
	BankName      string `json:"bank_name"`
	BankCode      string `json:"bank_code"`
	AccountNumber string `json:"account_number"`
	AccountName   string `json:"account_name"`
	IsDefault     bool   `json:"is_default"`
}

type PaymentConfigResponse struct {
	ID                          string                `json:"id"`
	BusinessID                  string                `json:"business_id"`
	EnabledMethods              []string              `json:"enabled_methods"`
	BankDetails                 map[string]any        `json:"bank_details"`
	BankAccounts                []BankAccountResponse `json:"bank_accounts"`
	CODEnabled                  bool                  `json:"cod_enabled"`
	CODRules                    map[string]any        `json:"cod_rules"`
	PayConnectConnected         bool                  `json:"payconnect_connected"`
	PayConnectBaseURL           string                `json:"payconnect_base_url,omitempty"`
	PayConnectPreferredProvider string                `json:"payconnect_preferred_provider,omitempty"`
	PaystackConnected           bool                  `json:"paystack_connected"`
	PaystackKeyLast4            string                `json:"paystack_key_last4,omitempty"`
	PaystackCurrency            string                `json:"paystack_currency,omitempty"`
}

// PayConnectProvider is one payment processor attached to the merchant's
// PayConnect account.
type PayConnectProvider struct {
	Provider        string `json:"provider"`
	Name            string `json:"name"`
	DefaultCurrency string `json:"default_currency,omitempty"`
	Connected       bool   `json:"connected"`
	LiveConnected   bool   `json:"live_connected"`
	TestConnected   bool   `json:"test_connected"`
}

type PayConnectProvidersResponse struct {
	Providers         []PayConnectProvider `json:"providers"`
	PreferredProvider string               `json:"preferred_provider,omitempty"`
	HasLiveProvider   bool                 `json:"has_live_provider"`
}

type ResolveBankAccountInput struct {
	BankCode      string `json:"bank_code"`
	AccountNumber string `json:"account_number"`
}

type ResolvedBankAccountResponse struct {
	BankCode      string `json:"bank_code"`
	AccountNumber string `json:"account_number"`
	AccountName   string `json:"account_name"`
}

// ─── Automation Rule DTOs ────────────────────────────────────────────────────

type CreateAutomationRuleInput struct {
	Name            string           `json:"name"             validate:"required,max=180"`
	Description     string           `json:"description"`
	TriggerType     TriggerType      `json:"trigger_type"     validate:"required"`
	TriggerConfig   map[string]any   `json:"trigger_config"`
	ConditionConfig map[string]any   `json:"condition_config"`
	Actions         []map[string]any `json:"actions"        validate:"required"`
	IsActive        bool             `json:"is_active"`
}

type UpdateAutomationRuleInput struct {
	Name            *string          `json:"name"`
	Description     *string          `json:"description"`
	TriggerType     *TriggerType     `json:"trigger_type"`
	TriggerConfig   map[string]any   `json:"trigger_config"`
	ConditionConfig map[string]any   `json:"condition_config"`
	Actions         []map[string]any `json:"actions"`
	IsActive        *bool            `json:"is_active"`
}

type ToggleAutomationRuleInput struct {
	IsActive bool `json:"is_active"`
}
