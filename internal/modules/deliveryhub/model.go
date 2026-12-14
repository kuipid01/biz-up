// Package deliveryhub holds the store's delivery setup and the deterministic
// quote engine. Prices come from code only, never from a language model.
package deliveryhub

import (
	"time"

	"github.com/google/uuid"

	"github.com/kuipid01/bizup/internal/database/models"
)

type Status string

const (
	StatusNotSetUp Status = "not_set_up"
	StatusLive     Status = "live"
	StatusPaused   Status = "paused"
)

type Mode string

const (
	ModeDeliveryPickup Mode = "delivery_pickup"
	ModeDeliveryOnly   Mode = "delivery_only"
	ModePickupOnly     Mode = "pickup_only"
)

type Method string

const (
	MethodFlat     Method = "flat"
	MethodPerKM    Method = "per_km"
	MethodZones    Method = "zones"
	MethodProvider Method = "provider"
)

// Settings is the single delivery setup row for one store.
type Settings struct {
	ID             uuid.UUID `gorm:"type:uuid;default:gen_random_uuid();primaryKey" json:"id"`
	BusinessID     uuid.UUID `gorm:"type:uuid;not null;uniqueIndex"                 json:"business_id"`
	Status         Status    `gorm:"type:varchar(20);not null;default:not_set_up"    json:"status"`
	Mode           Mode      `gorm:"type:varchar(20);not null;default:delivery_pickup" json:"mode"`
	OriginLat      *float64  `gorm:"type:double precision"                          json:"origin_lat,omitempty"`
	OriginLng      *float64  `gorm:"type:double precision"                          json:"origin_lng,omitempty"`
	OriginAddress  string    `gorm:"type:varchar(255);not null;default:''"          json:"origin_address"`
	OriginPhone    string    `gorm:"type:varchar(50);not null;default:''"           json:"origin_phone"`
	ActiveMethod   Method    `gorm:"type:varchar(20);not null;default:per_km"       json:"active_method"`
	FallbackMethod Method    `gorm:"type:varchar(20);not null;default:''"           json:"fallback_method,omitempty"`
	RoadFactor     float64   `gorm:"type:numeric(6,3);not null;default:1.3"         json:"road_factor"`
	MaxDistanceKM  float64   `gorm:"type:numeric(8,2);not null;default:12"          json:"max_distance_km"`
	MaxFeeMinor    int64     `gorm:"not null;default:400000"                        json:"max_fee_minor"`
	FreeOverMinor  int64     `gorm:"not null;default:5000000"                       json:"free_over_minor"`
	MinOrderMinor  int64     `gorm:"not null;default:0"                             json:"min_order_minor"`
	RoundToMinor   int64     `gorm:"not null;default:5000"                          json:"round_to_minor"`
	NearMissKM     float64   `gorm:"type:numeric(6,2);not null;default:0"           json:"near_miss_km"`
	// AssignmentRule picks the rider for a new delivery: round robin, nearest,
	// or ask riders in order until one accepts.
	AssignmentRule string       `gorm:"type:varchar(16);not null;default:round_robin" json:"assignment_rule"`
	Hours          models.JSONB `gorm:"type:jsonb;not null;default:'{}'"               json:"hours"`
	CreatedAt      time.Time    `gorm:"not null;default:now()"                         json:"created_at"`
	UpdatedAt      time.Time    `gorm:"not null;default:now()"                         json:"updated_at"`
}

func (Settings) TableName() string { return "delivery_settings" }

// MethodConfig keeps each method's numbers, so switching methods back and forth
// does not reset the store's pricing.
type MethodConfig struct {
	BusinessID uuid.UUID    `gorm:"type:uuid;not null;primaryKey"        json:"business_id"`
	Method     Method       `gorm:"type:varchar(20);not null;primaryKey" json:"method"`
	Config     models.JSONB `gorm:"type:jsonb;not null;default:'{}'"     json:"config"`
	CreatedAt  time.Time    `gorm:"not null;default:now()"               json:"created_at"`
	UpdatedAt  time.Time    `gorm:"not null;default:now()"               json:"updated_at"`
}

func (MethodConfig) TableName() string { return "delivery_method_config" }

// Zone is a priced delivery area. Bands use FromKM and ToKM; drawn zones use
// Geometry, which the zone editor validates before saving.
type Zone struct {
	ID         uuid.UUID    `gorm:"type:uuid;default:gen_random_uuid();primaryKey" json:"id"`
	BusinessID uuid.UUID    `gorm:"type:uuid;not null;index"                       json:"business_id"`
	Name       string       `gorm:"type:varchar(120);not null"                     json:"name"`
	Kind       string       `gorm:"type:varchar(20);not null;default:band"         json:"kind"`
	FromKM     *float64     `gorm:"type:numeric(8,2)"                              json:"from_km,omitempty"`
	ToKM       *float64     `gorm:"type:numeric(8,2)"                              json:"to_km,omitempty"`
	Geometry   models.JSONB `gorm:"type:jsonb;not null;default:'{}'"               json:"geometry"`
	FeeMinor   int64        `gorm:"not null;default:0"                             json:"fee_minor"`
	Priority   int          `gorm:"not null;default:100"                           json:"priority"`
	CreatedAt  time.Time    `gorm:"not null;default:now()"                         json:"created_at"`
	UpdatedAt  time.Time    `gorm:"not null;default:now()"                         json:"updated_at"`
}

func (Zone) TableName() string { return "delivery_zone" }

// ProviderLink is one connected delivery company. Credentials are encrypted
// before they are stored; they never reach the browser.
type ProviderLink struct {
	ID            uuid.UUID    `gorm:"type:uuid;default:gen_random_uuid();primaryKey" json:"id"`
	BusinessID    uuid.UUID    `gorm:"type:uuid;not null;index"                       json:"business_id"`
	Provider      string       `gorm:"type:varchar(40);not null"                      json:"provider"`
	Credentials   string       `gorm:"type:text;not null;default:''"                  json:"-"`
	Enabled       bool         `gorm:"not null;default:false"                         json:"enabled"`
	MarkupType    string       `gorm:"type:varchar(10);not null;default:none"          json:"markup_type"`
	MarkupValue   int64        `gorm:"not null;default:0"                             json:"markup_value"`
	Priority      int          `gorm:"not null;default:100"                           json:"priority"`
	RecentResults models.JSONB `gorm:"type:jsonb;not null;default:'[]'"        json:"-"`
	LastError     string       `gorm:"type:text;not null;default:''"            json:"last_error"`
	LastTestedAt  *time.Time   `gorm:"type:timestamptz"                         json:"last_tested_at,omitempty"`
	CreatedAt     time.Time    `gorm:"not null;default:now()"                         json:"created_at"`
	UpdatedAt     time.Time    `gorm:"not null;default:now()"                         json:"updated_at"`
}

func (ProviderLink) TableName() string { return "delivery_provider_link" }

// QuoteRecord is the stored form of a quote, kept so a disputed fee can be
// explained from the inputs that produced it.
type QuoteRecord struct {
	ID               uuid.UUID    `gorm:"type:uuid;default:gen_random_uuid();primaryKey" json:"id"`
	BusinessID       uuid.UUID    `gorm:"type:uuid;not null;index"                       json:"business_id"`
	OrderID          *uuid.UUID   `gorm:"type:uuid"                                      json:"order_id,omitempty"`
	AddressID        *uuid.UUID   `gorm:"type:uuid"                                      json:"address_id,omitempty"`
	Method           Method       `gorm:"type:varchar(20);not null"                      json:"method"`
	FeeMinor         int64        `gorm:"not null;default:0"                             json:"fee_minor"`
	Currency         string       `gorm:"type:varchar(3);not null;default:'NGN'"          json:"currency"`
	DistanceKM       float64      `gorm:"type:numeric(8,2);not null;default:0"            json:"distance_km"`
	ZoneID           *uuid.UUID   `gorm:"type:uuid"                                      json:"zone_id,omitempty"`
	Provider         string       `gorm:"type:varchar(40);not null;default:''"            json:"provider"`
	ContextKey       string       `gorm:"type:varchar(64);not null;default:''"            json:"context_key"`
	ProviderQuoteRef *string      `gorm:"type:varchar(120)"                              json:"provider_quote_ref,omitempty"`
	Status           string       `gorm:"type:varchar(20);not null;default:offered"        json:"status"`
	Breakdown        models.JSONB `gorm:"type:jsonb;not null;default:'[]'"                json:"breakdown"`
	Applied          models.JSONB `gorm:"type:jsonb;not null;default:'[]'"                json:"applied"`
	InputsHash       string       `gorm:"type:varchar(64);not null;default:''"            json:"inputs_hash"`
	ExpiresAt        time.Time    `gorm:"not null"                                        json:"expires_at"`
	CreatedAt        time.Time    `gorm:"not null;default:now()"                          json:"created_at"`
	UpdatedAt        time.Time    `gorm:"not null;default:now()"                          json:"updated_at"`
}

func (QuoteRecord) TableName() string { return "delivery_quote" }

// Point is a WGS84 coordinate.
type Point struct {
	Lat float64 `json:"lat"`
	Lng float64 `json:"lng"`
}

// ZoneRef is the zone the quote was priced in. The name is a label for people.
type ZoneRef struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// Line is one row of the fee breakdown shown to the customer or merchant.
type Line struct {
	Label       string `json:"label"`
	AmountMinor int64  `json:"amount"`
}

// Quote is the single result shape every delivery method returns.
type Quote struct {
	OK               bool      `json:"ok"`
	Method           Method    `json:"method"`
	FeeMinor         int64     `json:"fee"`
	Currency         string    `json:"currency"`
	DistanceKM       float64   `json:"distance_km"`
	DistanceMethod   string    `json:"distance_method"`
	Zone             *ZoneRef  `json:"zone"`
	ETAMinutes       *int      `json:"eta_minutes"`
	ExpiresAt        time.Time `json:"expires_at"`
	Breakdown        []Line    `json:"breakdown"`
	Applied          []string  `json:"applied"`
	ProviderQuoteRef *string   `json:"provider_quote_ref"`
	Provider         string    `json:"provider,omitempty"`
	ProviderName     string    `json:"provider_name,omitempty"`
	InputsHash       string    `json:"inputs_hash"`
}

type ErrorCode string

const (
	CodeOutOfRange      ErrorCode = "OUT_OF_RANGE"
	CodeBelowMinimum    ErrorCode = "BELOW_MINIMUM"
	CodeStoreClosed     ErrorCode = "STORE_CLOSED"
	CodeNoStoreLocation ErrorCode = "NO_STORE_LOCATION"
	CodeDeliveryOff     ErrorCode = "DELIVERY_OFF"
	CodeProviderFailed  ErrorCode = "PROVIDER_FAILED"
	CodeInvalidAddress  ErrorCode = "INVALID_ADDRESS"
)

// QuoteError is the typed failure. MessageData carries the numbers a screen
// needs to explain the failure, and Suggestions name the next actions.
type QuoteError struct {
	OK          bool           `json:"ok"`
	Code        ErrorCode      `json:"code"`
	MessageData map[string]any `json:"message_data,omitempty"`
	Suggestions []string       `json:"suggestions,omitempty"`
}

func (e *QuoteError) Error() string { return string(e.Code) }

// Cart is the part of the basket the quote depends on.
type Cart struct {
	SubtotalMinor int64  `json:"subtotal_minor"`
	Currency      string `json:"currency"`
}

// FlatConfig prices every delivery at one fee.
type FlatConfig struct {
	FeeMinor      int64 `json:"fee_minor"`
	FreeOverMinor int64 `json:"free_over_minor"`
}

// PerKMConfig prices long trips higher. All money values are in the smallest
// currency unit (kobo for naira).
type PerKMConfig struct {
	BaseFeeMinor   int64 `json:"base_fee_minor"`
	RatePerKMMinor int64 `json:"rate_per_km_minor"`
	MinFeeMinor    int64 `json:"min_fee_minor"`
}

// Store is the loaded input for the quote engine. It is a plain value, so the
// engine stays pure and testable.
type Store struct {
	ID             uuid.UUID
	Name           string
	Currency       string
	Status         Status
	Mode           Mode
	Origin         *Point
	RoadFactor     float64
	MaxDistanceKM  float64
	MaxFeeMinor    int64
	FreeOverMinor  int64
	MinOrderMinor  int64
	RoundToMinor   int64
	NearMissKM     float64
	ActiveMethod   Method
	FallbackMethod Method
	Flat           FlatConfig
	PerKM          PerKMConfig
	Zones          []Zone
	// Hours is the store's weekly opening schedule. Empty means always open.
	Hours WeekHours
	// ConfigVersion changes whenever the store's delivery settings change, so
	// an old quote cannot be reused for new pricing.
	ConfigVersion string
}

// ProviderEventRecord is one raw webhook, kept for audit and idempotency.
type ProviderEventRecord struct {
	ID          uuid.UUID    `gorm:"type:uuid;default:gen_random_uuid();primaryKey" json:"id"`
	BusinessID  uuid.UUID    `gorm:"type:uuid;not null;index"                       json:"business_id"`
	LinkID      uuid.UUID    `gorm:"type:uuid;not null"                             json:"link_id"`
	Provider    string       `gorm:"type:varchar(40);not null"                      json:"provider"`
	EventType   string       `gorm:"type:varchar(40);not null"                      json:"event_type"`
	ProviderRef string       `gorm:"type:varchar(160);not null"                     json:"provider_ref"`
	Payload     models.JSONB `gorm:"type:jsonb;not null;default:'{}'"               json:"payload"`
	CreatedAt   time.Time    `gorm:"not null;default:now()"                         json:"created_at"`
}

func (ProviderEventRecord) TableName() string { return "delivery_provider_event" }
