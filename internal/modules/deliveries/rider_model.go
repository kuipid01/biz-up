package deliveries

import (
	"time"

	"github.com/google/uuid"
)

// RiderAccessGrant is the merchant-issued magic link a rider exchanges for a
// short-lived HttpOnly session. Only the hash of the link is stored.
type RiderAccessGrant struct {
	ID              uuid.UUID  `gorm:"type:uuid;default:gen_random_uuid();primaryKey" json:"id"`
	BusinessID      uuid.UUID  `gorm:"type:uuid;not null;index" json:"business_id"`
	RiderID         uuid.UUID  `gorm:"type:uuid;not null;index" json:"rider_id"`
	TokenHash       string     `gorm:"type:char(64);not null;uniqueIndex" json:"-"`
	ExpiresAt       time.Time  `gorm:"type:timestamptz;not null" json:"expires_at"`
	RevokedAt       *time.Time `gorm:"type:timestamptz" json:"revoked_at,omitempty"`
	LastUsedAt      *time.Time `gorm:"type:timestamptz" json:"last_used_at,omitempty"`
	CreatedByUserID *uuid.UUID `gorm:"type:uuid" json:"created_by_user_id,omitempty"`
	CreatedAt       time.Time  `gorm:"not null;default:now()" json:"created_at"`
}

func (RiderAccessGrant) TableName() string { return "rider_access_grants" }

type RiderSession struct {
	ID            uuid.UUID  `gorm:"type:uuid;default:gen_random_uuid();primaryKey" json:"id"`
	AccessGrantID uuid.UUID  `gorm:"type:uuid;not null;index" json:"access_grant_id"`
	BusinessID    uuid.UUID  `gorm:"type:uuid;not null;index" json:"business_id"`
	RiderID       uuid.UUID  `gorm:"type:uuid;not null;index" json:"rider_id"`
	TokenHash     string     `gorm:"type:char(64);not null;uniqueIndex" json:"-"`
	ExpiresAt     time.Time  `gorm:"type:timestamptz;not null" json:"expires_at"`
	RevokedAt     *time.Time `gorm:"type:timestamptz" json:"revoked_at,omitempty"`
	LastSeenAt    time.Time  `gorm:"type:timestamptz;not null;default:now()" json:"last_seen_at"`
	CreatedAt     time.Time  `gorm:"not null;default:now()" json:"created_at"`
}

func (RiderSession) TableName() string { return "rider_sessions" }

type RiderAccessLink struct {
	Token     string    `json:"token"`
	Path      string    `json:"path"`
	ExpiresAt time.Time `json:"expires_at"`
}

type RiderProfile struct {
	ID                 uuid.UUID `json:"id"`
	Name               string    `json:"name"`
	Phone              string    `json:"phone"`
	Email              string    `json:"email"`
	PhotoURL           string    `json:"photo_url"`
	VehicleType        string    `json:"vehicle_type"`
	VehiclePlate       string    `json:"vehicle_plate"`
	VehicleDescription string    `json:"vehicle_description"`
}

type RiderBusiness struct {
	ID       uuid.UUID `json:"id"`
	Name     string    `json:"name"`
	Currency string    `json:"currency"`
	Country  string    `json:"country"`
}

type RiderApp struct {
	SessionExpiresAt time.Time     `json:"session_expires_at"`
	Rider            RiderProfile  `json:"rider"`
	Business         RiderBusiness `json:"business"`
	Deliveries       []Delivery    `json:"deliveries"`
}

type RiderTrackingInput struct {
	Latitude   *float64 `json:"latitude"`
	Longitude  *float64 `json:"longitude"`
	AccuracyM  *float64 `json:"accuracy_m"`
	ETAMinutes *int     `json:"eta_minutes"`
}

// RiderCanTransition limits the lifecycle actions a rider may perform. A rider
// cannot cancel a delivery; cancellation is a merchant/order decision.
func RiderCanTransition(from, to string) bool {
	if !validTransition(from, to) {
		return false
	}
	switch to {
	case StatusAccepted, StatusArrived, StatusPickedUp, StatusInTransit, StatusDelivered, StatusFailed, StatusReturned:
		return true
	default:
		return false
	}
}

func validateTracking(in RiderTrackingInput) error {
	if in.Latitude == nil && in.Longitude == nil && in.ETAMinutes == nil {
		return errTrackingEmpty
	}
	if (in.Latitude == nil) != (in.Longitude == nil) {
		return errTrackingCoordinates
	}
	if in.Latitude != nil {
		if *in.Latitude < -90 || *in.Latitude > 90 {
			return errTrackingCoordinates
		}
		if *in.Longitude < -180 || *in.Longitude > 180 {
			return errTrackingCoordinates
		}
	}
	if in.AccuracyM != nil && (*in.AccuracyM < 0 || *in.AccuracyM > 100000) {
		return errTrackingAccuracy
	}
	if in.ETAMinutes != nil && (*in.ETAMinutes < 1 || *in.ETAMinutes > 1440) {
		return errTrackingETA
	}
	return nil
}

func riderCanTrack(status string) bool {
	switch status {
	case StatusAssigned, StatusAccepted, StatusArrived, StatusPickedUp, StatusInTransit:
		return true
	default:
		return false
	}
}

func proofField(kind string) (column string, timestampColumn string, eventNote string, ok bool) {
	switch kind {
	case "pickup":
		return "pickup_proof_url", "pickup_proof_at", "Pickup proof uploaded.", true
	case "delivery":
		return "delivery_proof_url", "delivery_proof_at", "Delivery proof uploaded.", true
	default:
		return "", "", "", false
	}
}
