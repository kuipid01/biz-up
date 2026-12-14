package deliveries

import (
	"strings"
	"time"

	"github.com/google/uuid"
)

const (
	StatusUnassigned = "unassigned"
	StatusAssigned   = "assigned"
	StatusAccepted   = "accepted"
	StatusArrived    = "arrived"
	StatusPickedUp   = "picked_up"
	StatusInTransit  = "in_transit"
	StatusDelivered  = "delivered"
	StatusFailed     = "failed"
	StatusReturned   = "returned"
	StatusCancelled  = "cancelled"
)

type Delivery struct {
	ID                 uuid.UUID  `gorm:"type:uuid;default:gen_random_uuid();primaryKey" json:"id"`
	BusinessID         uuid.UUID  `gorm:"type:uuid;not null;index" json:"business_id"`
	OrderID            uuid.UUID  `gorm:"type:uuid;not null;uniqueIndex" json:"order_id"`
	AddressID          uuid.UUID  `gorm:"-" json:"-"`
	RiderID            *uuid.UUID `gorm:"type:uuid;index" json:"rider_id,omitempty"`
	Status             string     `gorm:"type:varchar(24);not null;default:unassigned" json:"status"`
	Provider           string     `gorm:"type:varchar(40);not null;default:''" json:"provider,omitempty"`
	ProviderBookingRef string     `gorm:"type:varchar(160);not null;default:''" json:"provider_booking_ref,omitempty"`
	ProviderStatus     string     `gorm:"type:varchar(40);not null;default:''" json:"provider_status,omitempty"`
	Recipient          string     `gorm:"type:varchar(120);not null;default:''" json:"recipient"`
	Phone              string     `gorm:"type:varchar(50);not null;default:''" json:"phone"`
	AddressLine1       string     `gorm:"column:address_line_1;type:varchar(255);not null" json:"address_line_1"`
	AddressLine2       string     `gorm:"column:address_line_2;type:varchar(255);not null;default:''" json:"address_line_2"`
	City               string     `gorm:"type:varchar(100);not null;default:''" json:"city"`
	State              string     `gorm:"type:varchar(100);not null;default:''" json:"state"`
	Country            string     `gorm:"type:varchar(100);not null;default:''" json:"country"`
	PostalCode         string     `gorm:"type:varchar(32);not null;default:''" json:"postal_code"`
	FeeMinor           int64      `gorm:"not null;default:0" json:"fee_minor"`
	// DistanceKM is the quoted store-to-customer distance. It is copied from
	// the accepted Delivery Hub quote when the delivery is created after
	// payment, so the dashboard can show how far each delivery went.
	DistanceKM float64 `gorm:"column:distance_km;type:numeric(8,2);not null;default:0" json:"distance_km"`
	// RiderPayoutMinor is what the store owes the rider for this delivery. It is
	// computed when the rider is assigned, from the rider's rule and the quoted
	// distance, and stays fixed after that.
	RiderPayoutMinor int64 `gorm:"column:rider_payout_minor;not null;default:0" json:"rider_payout_minor"`
	// RiderPayoutRule names the rule that produced the amount, so the store can
	// explain the figure later.
	RiderPayoutRule string `gorm:"column:rider_payout_rule;type:varchar(16);not null;default:''" json:"rider_payout_rule"`
	// CashCollectedAt is set when the rider or the store confirms the cash for a
	// cash-on-delivery job. CashCollectedBy says who confirmed it.
	CashCollectedAt    *time.Time `gorm:"type:timestamptz" json:"cash_collected_at,omitempty"`
	CashCollectedMinor int64      `gorm:"not null;default:0" json:"cash_collected_minor"`
	CashCollectedBy    string     `gorm:"type:varchar(16);not null;default:''" json:"cash_collected_by"`
	// CODAmountMinor is the cash the rider must take from the customer. It is
	// zero for a paid order or an order that is not cash on delivery.
	CODAmountMinor    int64      `gorm:"-" json:"cod_amount_minor"`
	AssignedBy        *uuid.UUID `gorm:"type:uuid" json:"assigned_by,omitempty"`
	AssignedAt        *time.Time `gorm:"type:timestamptz" json:"assigned_at,omitempty"`
	AcceptedAt        *time.Time `gorm:"type:timestamptz" json:"accepted_at,omitempty"`
	ArrivedAt         *time.Time `gorm:"type:timestamptz" json:"arrived_at,omitempty"`
	PickedUpAt        *time.Time `gorm:"type:timestamptz" json:"picked_up_at,omitempty"`
	InTransitAt       *time.Time `gorm:"type:timestamptz" json:"in_transit_at,omitempty"`
	DeliveredAt       *time.Time `gorm:"type:timestamptz" json:"delivered_at,omitempty"`
	FailedAt          *time.Time `gorm:"type:timestamptz" json:"failed_at,omitempty"`
	ReturnedAt        *time.Time `gorm:"type:timestamptz" json:"returned_at,omitempty"`
	CancelledAt       *time.Time `gorm:"type:timestamptz" json:"cancelled_at,omitempty"`
	CurrentLatitude   *float64   `gorm:"type:double precision" json:"current_latitude,omitempty"`
	CurrentLongitude  *float64   `gorm:"type:double precision" json:"current_longitude,omitempty"`
	LocationAccuracyM *float64   `gorm:"type:double precision" json:"location_accuracy_m,omitempty"`
	LocationUpdatedAt *time.Time `gorm:"type:timestamptz" json:"location_updated_at,omitempty"`
	ETAMinutes        *int       `gorm:"type:integer" json:"eta_minutes,omitempty"`
	ETAUpdatedAt      *time.Time `gorm:"type:timestamptz" json:"eta_updated_at,omitempty"`
	PickupProofURL    string     `gorm:"type:text;not null;default:''" json:"pickup_proof_url"`
	PickupProofAt     *time.Time `gorm:"type:timestamptz" json:"pickup_proof_at,omitempty"`
	DeliveryProofURL  string     `gorm:"type:text;not null;default:''" json:"delivery_proof_url"`
	DeliveryProofAt   *time.Time `gorm:"type:timestamptz" json:"delivery_proof_at,omitempty"`
	IssueReason       string     `gorm:"type:varchar(80);not null;default:''" json:"issue_reason"`
	IssueNote         string     `gorm:"type:text;not null;default:''" json:"issue_note"`
	CreatedAt         time.Time  `gorm:"not null;default:now()" json:"created_at"`
	UpdatedAt         time.Time  `gorm:"not null;default:now()" json:"updated_at"`

	OrderNumber             string          `gorm:"-" json:"order_number"`
	OrderTotal              int64           `gorm:"-" json:"order_total"`
	Currency                string          `gorm:"-" json:"currency"`
	CustomerName            string          `gorm:"-" json:"customer_name"`
	CustomerPhone           string          `gorm:"-" json:"customer_phone"`
	ConversationID          *uuid.UUID      `gorm:"-" json:"conversation_id,omitempty"`
	RiderName               string          `gorm:"-" json:"rider_name"`
	RiderPhone              string          `gorm:"-" json:"rider_phone"`
	RiderPhotoURL           string          `gorm:"-" json:"rider_photo_url"`
	RiderVehicleType        string          `gorm:"-" json:"rider_vehicle_type"`
	RiderVehiclePlate       string          `gorm:"-" json:"rider_vehicle_plate"`
	RiderVehicleDescription string          `gorm:"-" json:"rider_vehicle_description"`
	Events                  []DeliveryEvent `gorm:"-" json:"events,omitempty"`
}

func (Delivery) TableName() string { return "order_deliveries" }

type DeliveryEvent struct {
	ID             uuid.UUID  `gorm:"type:uuid;default:gen_random_uuid();primaryKey" json:"id"`
	DeliveryID     uuid.UUID  `gorm:"type:uuid;not null;index" json:"delivery_id"`
	BusinessID     uuid.UUID  `gorm:"type:uuid;not null;index" json:"business_id"`
	PreviousStatus string     `gorm:"type:varchar(24);not null;default:''" json:"previous_status"`
	NewStatus      string     `gorm:"type:varchar(24);not null" json:"new_status"`
	EventType      string     `gorm:"type:varchar(24);not null;default:status" json:"event_type"`
	ActorType      string     `gorm:"type:varchar(24);not null;default:merchant" json:"actor_type"`
	ActorID        *uuid.UUID `gorm:"type:uuid" json:"actor_id,omitempty"`
	RiderID        *uuid.UUID `gorm:"type:uuid" json:"rider_id,omitempty"`
	Note           string     `gorm:"type:text;not null;default:''" json:"note"`
	Reason         string     `gorm:"type:varchar(80);not null;default:''" json:"reason"`
	CreatedAt      time.Time  `gorm:"not null;default:now()" json:"created_at"`
}

func (DeliveryEvent) TableName() string { return "delivery_events" }

// CreateDeliveryInput is the minimum a caller must supply. DistanceKM is
// optional and only set when a quoted distance is known.
type CreateDeliveryInput struct {
	OrderID    uuid.UUID `json:"order_id"`
	AddressID  uuid.UUID `json:"address_id"`
	FeeMinor   int64     `json:"fee_minor"`
	DistanceKM float64   `json:"distance_km,omitempty"`
	Note       string    `json:"note"`
}

type AssignInput struct {
	RiderID uuid.UUID `json:"rider_id"`
	Note    string    `json:"note"`
}

// CashInput is the body for recording cash. A zero amount means the full order
// total, which is the normal case.
type CashInput struct {
	AmountMinor int64 `json:"amount_minor"`
}

type TransitionInput struct {
	Status string `json:"status"`
	Note   string `json:"note"`
	Reason string `json:"reason"`
}

type ListFilter struct {
	Status  string
	Search  string
	RiderID uuid.UUID
	From    string
	To      string
	Limit   int
	Offset  int
}

type Page struct {
	Items  []Delivery `json:"items"`
	Total  int64      `json:"total"`
	Limit  int        `json:"limit"`
	Offset int        `json:"offset"`
}

type Overview struct {
	ActiveDeliveries int64 `json:"active_deliveries"`
	AwaitingPickup   int64 `json:"awaiting_pickup"`
	DeliveredToday   int64 `json:"delivered_today"`
	DeliveryIssues   int64 `json:"delivery_issues"`
	AvailableRiders  int64 `json:"available_riders"`
	DeliveringRiders int64 `json:"delivering_riders"`
	OfflineRiders    int64 `json:"offline_riders"`
}

type CandidateAddress struct {
	ID           uuid.UUID `json:"id"`
	Recipient    string    `json:"recipient"`
	Phone        string    `json:"phone"`
	AddressLine1 string    `gorm:"column:address_line_1" json:"address_line_1"`
	AddressLine2 string    `gorm:"column:address_line_2" json:"address_line_2"`
	City         string    `json:"city"`
	State        string    `json:"state"`
	Country      string    `json:"country"`
	PostalCode   string    `json:"postal_code"`
}

type Candidate struct {
	OrderID      uuid.UUID          `json:"order_id"`
	OrderNumber  string             `json:"order_number"`
	CustomerName string             `json:"customer_name"`
	Total        int64              `json:"total"`
	Currency     string             `json:"currency"`
	CreatedAt    time.Time          `json:"created_at"`
	Addresses    []CandidateAddress `json:"addresses"`
}

// statusFilter maps the page's tabs to the statuses they include. The bool
// reports an exact status rather than a group.
func statusFilter(status string) ([]string, bool) {
	switch status {
	case "awaiting_pickup":
		return []string{StatusUnassigned, StatusAssigned, StatusAccepted, StatusArrived}, false
	case "in_progress":
		return []string{StatusPickedUp, StatusInTransit}, false
	case "active":
		return []string{StatusAssigned, StatusAccepted, StatusArrived, StatusPickedUp, StatusInTransit}, false
	case "issues":
		return []string{StatusFailed, StatusReturned}, false
	default:
		return []string{status}, true
	}
}

// riderAvailability never infers "online" from a record existing: a rider is
// only available when the merchant left them active and available, and has no
// delivery on the road.
func riderAvailability(isActive, isAvailable bool, activeDeliveries int64) string {
	switch {
	case !isActive || !isAvailable:
		return "offline"
	case activeDeliveries > 0:
		return "delivering"
	default:
		return "available"
	}
}

func validateTransition(from string, in TransitionInput) error {
	if !validTransition(from, in.Status) {
		return errInvalidTransition
	}
	if (in.Status == StatusFailed || in.Status == StatusReturned) && strings.TrimSpace(in.Reason) == "" {
		return errIssueReasonRequired
	}
	return nil
}

func validTransition(from, to string) bool {
	allowed := map[string]map[string]bool{
		StatusAssigned:  {StatusAccepted: true, StatusArrived: true, StatusPickedUp: true, StatusFailed: true, StatusCancelled: true},
		StatusAccepted:  {StatusArrived: true, StatusPickedUp: true, StatusFailed: true, StatusCancelled: true},
		StatusArrived:   {StatusPickedUp: true, StatusFailed: true, StatusCancelled: true},
		StatusPickedUp:  {StatusInTransit: true, StatusDelivered: true, StatusFailed: true, StatusReturned: true},
		StatusInTransit: {StatusDelivered: true, StatusFailed: true, StatusReturned: true},
		StatusFailed:    {StatusAssigned: true, StatusReturned: true, StatusCancelled: true},
	}
	return allowed[from][to]
}
