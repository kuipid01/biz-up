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

type ConnectPayConnectInput struct {
	APIKey  string `json:"api_key"  validate:"required"`
	BaseURL string `json:"base_url"`
}

type PaymentConfigResponse struct {
	ID                  string         `json:"id"`
	BusinessID          string         `json:"business_id"`
	EnabledMethods      []string       `json:"enabled_methods"`
	BankDetails         map[string]any `json:"bank_details"`
	CODEnabled          bool           `json:"cod_enabled"`
	CODRules            map[string]any `json:"cod_rules"`
	PayConnectConnected bool           `json:"payconnect_connected"`
	PayConnectKeyLast4  string         `json:"payconnect_key_last4,omitempty"`
	PayConnectBaseURL   string         `json:"payconnect_base_url,omitempty"`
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
