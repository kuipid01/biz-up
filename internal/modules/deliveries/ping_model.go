package deliveries

import (
	"time"

	"github.com/google/uuid"
)

// Ping channels are the two ways a store can reach a rider.
const (
	PingChannelWhatsApp = "whatsapp"
	PingChannelCall     = "call"
)

// Ping reasons are the four messages a store can send.
const (
	PingReasonNewOrder    = "new_order"
	PingReasonPickup      = "pickup_reminder"
	PingReasonWhereAreYou = "where_are_you"
	PingReasonCustom      = "custom"
)

// Ping statuses follow the WhatsApp lifecycle. A call ping goes straight to
// sent or failed because there is no read receipt for a voice call.
const (
	PingStatusQueued    = "queued"
	PingStatusSent      = "sent"
	PingStatusDelivered = "delivered"
	PingStatusRead      = "read"
	PingStatusFailed    = "failed"
)

// Rider reply values that a ping can receive back.
const (
	PingReplyOnMyWay    = "on_my_way"
	PingReplyDelayed    = "delayed_10"
	PingReplyCannotMake = "cannot_make_it"
)

// pingCooldown is the quiet period after a ping before another one is allowed.
const pingCooldown = 2 * time.Minute

// pingUnreadFallback is how long an unread WhatsApp ping waits before the
// screen offers a call instead.
const pingUnreadFallback = 2 * time.Minute

// DeliveryPing is one message or call to a rider.
type DeliveryPing struct {
	ID                uuid.UUID  `gorm:"type:uuid;default:gen_random_uuid();primaryKey" json:"id"`
	BusinessID        uuid.UUID  `gorm:"type:uuid;not null;index" json:"business_id"`
	DeliveryID        uuid.UUID  `gorm:"type:uuid;not null;index" json:"delivery_id"`
	RiderID           *uuid.UUID `gorm:"type:uuid" json:"rider_id,omitempty"`
	Channel           string     `gorm:"type:varchar(12);not null" json:"channel"`
	Reason            string     `gorm:"type:varchar(24);not null" json:"reason"`
	Message           string     `gorm:"type:text;not null;default:''" json:"message"`
	Template          string     `gorm:"type:varchar(64);not null;default:''" json:"template"`
	Status            string     `gorm:"type:varchar(16);not null;default:queued" json:"status"`
	Provider          string     `gorm:"type:varchar(24);not null;default:''" json:"provider"`
	ProviderMessageID string     `gorm:"type:varchar(160);not null;default:''" json:"provider_message_id"`
	ProviderCallID    string     `gorm:"type:varchar(160);not null;default:''" json:"provider_call_id"`
	Error             string     `gorm:"type:text;not null;default:''" json:"error"`
	Reply             string     `gorm:"type:varchar(32);not null;default:''" json:"reply"`
	RepliedAt         *time.Time `gorm:"type:timestamptz" json:"replied_at,omitempty"`
	SentAt            *time.Time `gorm:"type:timestamptz" json:"sent_at,omitempty"`
	DeliveredAt       *time.Time `gorm:"type:timestamptz" json:"delivered_at,omitempty"`
	ReadAt            *time.Time `gorm:"type:timestamptz" json:"read_at,omitempty"`
	FailedAt          *time.Time `gorm:"type:timestamptz" json:"failed_at,omitempty"`
	IdempotencyKey    string     `gorm:"type:varchar(120);not null;default:''" json:"-"`
	CreatedBy         *uuid.UUID `gorm:"type:uuid" json:"created_by,omitempty"`
	CreatedAt         time.Time  `gorm:"not null;default:now()" json:"created_at"`
	UpdatedAt         time.Time  `gorm:"not null;default:now()" json:"updated_at"`
}

func (DeliveryPing) TableName() string { return "delivery_ping" }

// PingInput is the request body for a new ping.
type PingInput struct {
	Channel        string `json:"channel"`
	Reason         string `json:"reason"`
	Message        string `json:"message"`
	IdempotencyKey string `json:"idempotency_key"`
}

// PingView is what the order screen reads. It adds the two computed facts the
// screen needs: whether another ping is allowed now, and whether a call is the
// better next step.
type PingView struct {
	DeliveryPing
	RiderName string `json:"rider_name"`
	// CooldownSeconds is how long the store must wait before another ping.
	CooldownSeconds int `json:"cooldown_seconds"`
	// CanPing is true when a new ping is allowed right now.
	CanPing bool `json:"can_ping"`
	// SuggestCall is true when the last WhatsApp ping failed or stayed unread,
	// so the screen offers the phone fallback.
	SuggestCall bool `json:"suggest_call"`
}

// PingHistory is the full contact block for one delivery.
type PingHistory struct {
	Items           []PingView `json:"items"`
	CanPing         bool       `json:"can_ping"`
	CooldownSeconds int        `json:"cooldown_seconds"`
	SuggestCall     bool       `json:"suggest_call"`
	// CanContact is false when the delivery has no verified rider, or it is
	// already finished, so the screen hides the control.
	CanContact  bool   `json:"can_contact"`
	BlockReason string `json:"block_reason,omitempty"`
}
