package deliveryhub

import (
	"encoding/json"
	"time"

	"github.com/kuipid01/bizup/internal/database/models"
)

// UpdateSettingsInput is a partial update. Only the fields present are saved,
// so each wizard step can autosave without touching the others.
type UpdateSettingsInput struct {
	Mode           *Mode    `json:"mode"`
	OriginLat      *float64 `json:"origin_lat"`
	OriginLng      *float64 `json:"origin_lng"`
	OriginAddress  *string  `json:"origin_address"`
	OriginPhone    *string  `json:"origin_phone"`
	ActiveMethod   *Method  `json:"active_method"`
	FallbackMethod *Method  `json:"fallback_method"`
	RoadFactor     *float64 `json:"road_factor"`
	MaxDistanceKM  *float64 `json:"max_distance_km"`
	MaxFeeMinor    *int64   `json:"max_fee_minor"`
	FreeOverMinor  *int64   `json:"free_over_minor"`
	MinOrderMinor  *int64   `json:"min_order_minor"`
	RoundToMinor   *int64   `json:"round_to_minor"`
	NearMissKM     *float64 `json:"near_miss_km"`
	AssignmentRule *string  `json:"assignment_rule"`
}

type OriginView struct {
	Lat     float64 `json:"lat"`
	Lng     float64 `json:"lng"`
	Address string  `json:"address"`
	Phone   string  `json:"phone"`
}

type LimitsView struct {
	MaxDistanceKM  float64 `json:"max_distance_km"`
	MaxFeeMinor    int64   `json:"max_fee_minor"`
	FreeOverMinor  int64   `json:"free_over_minor"`
	MinOrderMinor  int64   `json:"min_order_minor"`
	RoundToMinor   int64   `json:"round_to_minor"`
	NearMissKM     float64 `json:"near_miss_km"`
	AssignmentRule string  `json:"assignment_rule"`
}

// ChecklistItem tells the merchant what still blocks Go live. Step is the
// wizard step that fixes it.
type ChecklistItem struct {
	Key   string `json:"key"`
	Label string `json:"label"`
	Done  bool   `json:"done"`
	Step  int    `json:"step"`
}

// HubView is the one payload the merchant page needs: setup, state, summary,
// checklist and warnings.
type HubView struct {
	Status         Status          `json:"status"`
	State          string          `json:"state"`
	Reason         string          `json:"reason,omitempty"`
	Mode           Mode            `json:"mode"`
	Origin         *OriginView     `json:"origin"`
	ActiveMethod   Method          `json:"active_method"`
	FallbackMethod Method          `json:"fallback_method"`
	RoadFactor     float64         `json:"road_factor"`
	Limits         LimitsView      `json:"limits"`
	Flat           FlatConfig      `json:"flat"`
	PerKM          PerKMConfig     `json:"per_km"`
	Zones          []ZoneView      `json:"zones"`
	Currency       string          `json:"currency"`
	BusinessName   string          `json:"business_name"`
	Summary        string          `json:"summary"`
	Checklist      []ChecklistItem `json:"checklist"`
	Warnings       []string        `json:"warnings"`
	Providers      []ProviderView  `json:"providers"`
	Hours          models.JSONB    `json:"hours"`
	UpdatedAt      time.Time       `json:"updated_at"`
}

// ProviderView is one delivery company link. Credentials never appear here.
type ProviderView struct {
	Provider     string     `json:"provider"`
	DisplayName  string     `json:"display_name"`
	Enabled      bool       `json:"enabled"`
	MarkupType   string     `json:"markup_type"`
	MarkupValue  int64      `json:"markup_value"`
	Priority     int        `json:"priority"`
	Health       string     `json:"health"`
	LastError    string     `json:"last_error,omitempty"`
	LastTestedAt *time.Time `json:"last_tested_at,omitempty"`
	Connected    bool       `json:"connected"`
}

// ProviderInput connects or changes one delivery company. A blank API key
// keeps the saved credential.
type ProviderInput struct {
	Provider      string `json:"provider"`
	APIKey        string `json:"api_key"`
	WebhookSecret string `json:"webhook_secret"`
	MarkupType    string `json:"markup_type"`
	MarkupValue   int64  `json:"markup_value"`
	Priority      int    `json:"priority"`
	Enabled       *bool  `json:"enabled"`
}

// ZoneView is one distance band: from 0 km up to ToKM, priced FeeMinor.
type ZoneView struct {
	Name     string          `json:"name"`
	FromKM   float64         `json:"from_km"`
	ToKM     float64         `json:"to_km"`
	FeeMinor int64           `json:"fee_minor"`
	Kind     string          `json:"kind,omitempty"`
	Priority int             `json:"priority,omitempty"`
	Geometry json.RawMessage `json:"geometry,omitempty"`
}

type ZonesInput struct {
	Zones []ZoneView `json:"zones"`
}

type PreviewRequest struct {
	SubtotalMinor int64 `json:"subtotal_minor"`
}

type PreviewExample struct {
	Label       string         `json:"label"`
	DistanceKM  float64        `json:"distance_km"`
	OK          bool           `json:"ok"`
	FeeMinor    int64          `json:"fee_minor,omitempty"`
	Currency    string         `json:"currency,omitempty"`
	Code        ErrorCode      `json:"code,omitempty"`
	MessageData map[string]any `json:"message_data,omitempty"`
}

type PreviewView struct {
	SubtotalMinor int64            `json:"subtotal_minor"`
	Currency      string           `json:"currency"`
	Examples      []PreviewExample `json:"examples"`
}

type TestQuoteInput struct {
	Lat           float64 `json:"lat"`
	Lng           float64 `json:"lng"`
	SubtotalMinor int64   `json:"subtotal_minor"`
}

type TestQuoteView struct {
	OK    bool        `json:"ok"`
	Quote *Quote      `json:"quote,omitempty"`
	Error *QuoteError `json:"error,omitempty"`
}

// SetupIncompleteError carries the checklist back to the page when Go live is
// blocked, so every item can link to the step that fixes it.
type SetupIncompleteError struct {
	Checklist []ChecklistItem
}

func (e *SetupIncompleteError) Error() string { return "delivery setup is incomplete" }

// AnalyticsView is the delivery numbers a store can act on.
type AnalyticsView struct {
	Days             int    `json:"days"`
	QuoteCount       int64  `json:"quote_count"`
	AcceptedCount    int64  `json:"accepted_count"`
	AverageFeeMinor  int64  `json:"average_fee_minor"`
	DispatchFailures int64  `json:"dispatch_failures"`
	Currency         string `json:"currency"`
}
