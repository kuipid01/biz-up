package deliveries

import (
	"context"
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/google/uuid"

	apperrors "github.com/kuipid01/bizup/internal/platform/errors"
)

// Assignment rules decide which rider a new delivery goes to. The rule is saved
// per store and is applied only when someone asks the hub to pick a rider.
const (
	AssignmentRoundRobin = "round_robin"
	AssignmentNearest    = "nearest"
	AssignmentBroadcast  = "broadcast"
)

// ValidAssignmentRule accepts the three known rules.
func ValidAssignmentRule(rule string) bool {
	switch rule {
	case AssignmentRoundRobin, AssignmentNearest, AssignmentBroadcast:
		return true
	}
	return false
}

// assignmentCandidate is one rider that can take a job right now, with the last
// place they were seen so the nearest rule has something to compare.
type assignmentCandidate struct {
	ID             uuid.UUID  `gorm:"column:id"`
	LastAssignedAt *time.Time `gorm:"column:last_assigned_at"`
	CreatedAt      time.Time  `gorm:"column:created_at"`
	Lat            *float64   `gorm:"column:lat"`
	Lng            *float64   `gorm:"column:lng"`
}

// AssignmentRule returns the store's saved rule, with round robin as the safe
// default when the setting is missing.
func (r *Repository) AssignmentRule(ctx context.Context, businessID uuid.UUID) (string, error) {
	var rule string
	err := r.db.WithContext(ctx).
		Table("delivery_settings").
		Select("assignment_rule").
		Where("business_id = ?", businessID).
		Scan(&rule).Error
	if err != nil {
		return AssignmentRoundRobin, fmt.Errorf("load assignment rule: %w", err)
	}
	if !ValidAssignmentRule(rule) {
		return AssignmentRoundRobin, nil
	}
	return rule, nil
}

// eligibleRiders lists riders that are active, available, verified, have a
// photo, and hold no open job.
func (r *Repository) eligibleRiders(ctx context.Context, businessID uuid.UUID) ([]assignmentCandidate, error) {
	var rows []assignmentCandidate
	err := r.db.WithContext(ctx).Raw(`
		SELECT r.id, r.last_assigned_at, r.created_at, loc.lat, loc.lng
		FROM automation_riders r
		LEFT JOIN LATERAL (
			SELECT d.current_latitude AS lat, d.current_longitude AS lng
			FROM order_deliveries d
			WHERE d.rider_id = r.id AND d.current_latitude IS NOT NULL AND d.current_longitude IS NOT NULL
			ORDER BY d.location_updated_at DESC NULLS LAST
			LIMIT 1
		) loc ON TRUE
		WHERE r.business_id = ? AND r.deleted_at IS NULL
		  AND r.is_active AND r.is_available AND r.verified_at IS NOT NULL
		  AND btrim(r.photo_url) <> ''
		  AND NOT EXISTS (
			SELECT 1 FROM order_deliveries d2
			WHERE d2.rider_id = r.id AND d2.business_id = r.business_id
			  AND d2.status IN ('assigned','accepted','arrived','picked_up','in_transit','at_customer')
		  )
		ORDER BY r.last_assigned_at ASC NULLS FIRST, r.created_at ASC`,
		businessID,
	).Scan(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("load eligible riders: %w", err)
	}
	return rows, nil
}

// destinationPoint returns the saved address coordinates for a delivery, so the
// nearest rule has a target. A delivery without a pin cannot use the nearest
// rule and falls back to round robin.
func (r *Repository) destinationPoint(ctx context.Context, businessID, deliveryID uuid.UUID) *Point {
	var row struct {
		Lat *float64 `gorm:"column:latitude"`
		Lng *float64 `gorm:"column:longitude"`
	}
	err := r.db.WithContext(ctx).Raw(`
		SELECT a.latitude, a.longitude
		FROM order_deliveries d
		JOIN customer_addresses a ON a.id = d.address_id
		WHERE d.id = ? AND d.business_id = ?`, deliveryID, businessID).Scan(&row).Error
	if err != nil || row.Lat == nil || row.Lng == nil {
		return nil
	}
	return &Point{Lat: *row.Lat, Lng: *row.Lng}
}

// Point is a coordinate the assignment rules compare against.
type Point struct {
	Lat float64
	Lng float64
}

// chooseRider applies one rule to the candidates. It returns nil when no rider
// can take a job.
func chooseRider(rule string, candidates []assignmentCandidate, destination *Point) *uuid.UUID {
	if len(candidates) == 0 {
		return nil
	}
	// Round robin and broadcast both use the longest-idle rider first. Broadcast
	// adds the offer flow later; until then it must not leave a delivery stuck.
	if rule != AssignmentNearest || destination == nil {
		return &candidates[0].ID
	}
	best := -1
	bestKM := math.MaxFloat64
	for i, candidate := range candidates {
		if candidate.Lat == nil || candidate.Lng == nil {
			continue
		}
		km := straightKM(*destination, Point{Lat: *candidate.Lat, Lng: *candidate.Lng})
		if km < bestKM {
			bestKM = km
			best = i
		}
	}
	if best < 0 {
		return &candidates[0].ID
	}
	return &candidates[best].ID
}

// straightKM is the plain earth distance used only to rank riders. Money use
// always comes from the delivery hub quote engine.
func straightKM(from, to Point) float64 {
	const earthRadiusKM = 6371
	lat1 := from.Lat * math.Pi / 180
	lat2 := to.Lat * math.Pi / 180
	dLat := lat2 - lat1
	dLng := (to.Lng - from.Lng) * math.Pi / 180
	a := math.Sin(dLat/2)*math.Sin(dLat/2) + math.Cos(lat1)*math.Cos(lat2)*math.Sin(dLng/2)*math.Sin(dLng/2)
	return 2 * earthRadiusKM * math.Atan2(math.Sqrt(a), math.Sqrt(1-a))
}

// AssignBest picks the rider for a delivery using the store's rule and assigns
// the job. It returns a clear sentence when no rider is free.
func (s *Service) AssignBest(ctx context.Context, businessID, deliveryID uuid.UUID, actor *uuid.UUID) (*Delivery, error) {
	if actor == nil {
		return nil, apperrors.Invalid(fmt.Errorf("sign in again to assign a rider"))
	}
	delivery, err := s.repo.Get(ctx, businessID, deliveryID)
	if err != nil {
		return nil, err
	}
	if delivery.Status != StatusUnassigned && delivery.Status != StatusAssigned && delivery.Status != StatusFailed {
		return nil, apperrors.Conflict(fmt.Errorf("this delivery is already %s, so a rider cannot be picked", delivery.Status))
	}
	rule, err := s.repo.AssignmentRule(ctx, businessID)
	if err != nil {
		return nil, err
	}
	candidates, err := s.repo.eligibleRiders(ctx, businessID)
	if err != nil {
		return nil, err
	}
	riderID := chooseRider(rule, candidates, s.repo.destinationPoint(ctx, businessID, deliveryID))
	if riderID == nil {
		return nil, apperrors.Conflict(errors.New(
			"no rider is free right now. Send an invite to a rider, or assign one by hand."))
	}
	note := "Picked by round robin."
	if rule == AssignmentNearest && s.repo.destinationPoint(ctx, businessID, deliveryID) != nil {
		note = "Picked as the closest free rider."
	}
	assigned, err := s.repo.Assign(ctx, businessID, deliveryID, *riderID, *actor, note)
	if err == nil && assigned != nil {
		s.notifyCustomer(ctx, assigned)
	}
	return assigned, err
}
