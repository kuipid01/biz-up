package deliveries

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"gorm.io/gorm"

	apperrors "github.com/kuipid01/bizup/internal/platform/errors"
)

// RiderInput is the body for a new rider. The payout rule says what the store
// pays the rider; it never changes a customer price.
type RiderInput struct {
	Name               string   `json:"name"`
	Phone              string   `json:"phone"`
	Email              string   `json:"email"`
	PhotoURL           string   `json:"photo_url"`
	VehicleType        string   `json:"vehicle_type"`
	VehiclePlate       string   `json:"vehicle_plate"`
	VehicleDescription string   `json:"vehicle_description"`
	ZoneIDs            []string `json:"zone_ids"`
	Zones              []string `json:"zones"`
	FeeMinor           int64    `json:"fee_minor"`
	PayoutRule         string   `json:"payout_rule"`
	PayoutFlatMinor    int64    `json:"payout_flat_minor"`
	PayoutPerKMMinor   int64    `json:"payout_per_km_minor"`
	Channel            string   `json:"channel"`
	IsActive           *bool    `json:"is_active"`
	IsAvailable        *bool    `json:"is_available"`
}

// RiderUpdate is a partial rider change. A missing field keeps its value.
type RiderUpdate struct {
	Name               *string   `json:"name"`
	Phone              *string   `json:"phone"`
	Email              *string   `json:"email"`
	PhotoURL           *string   `json:"photo_url"`
	VehicleType        *string   `json:"vehicle_type"`
	VehiclePlate       *string   `json:"vehicle_plate"`
	VehicleDescription *string   `json:"vehicle_description"`
	ZoneIDs            *[]string `json:"zone_ids"`
	Zones              *[]string `json:"zones"`
	FeeMinor           *int64    `json:"fee_minor"`
	PayoutRule         *string   `json:"payout_rule"`
	PayoutFlatMinor    *int64    `json:"payout_flat_minor"`
	PayoutPerKMMinor   *int64    `json:"payout_per_km_minor"`
	Channel            *string   `json:"channel"`
	IsActive           *bool     `json:"is_active"`
	IsAvailable        *bool     `json:"is_available"`
}

// CreateRider adds a rider to this store. The rider is active and available by
// default, and must still tap the WhatsApp invite before a ping can reach them.
func (s *Service) CreateRider(ctx context.Context, businessID uuid.UUID, in RiderInput) (*RiderView, error) {
	name := strings.TrimSpace(in.Name)
	if name == "" {
		return nil, apperrors.Invalid(fmt.Errorf("rider name is required"))
	}
	phone := strings.TrimSpace(in.Phone)
	if phone == "" {
		return nil, apperrors.Invalid(fmt.Errorf("rider phone is required"))
	}
	payoutRule, payoutFlat, payoutPerKM, err := NormalizePayoutRule(in.PayoutRule, in.PayoutFlatMinor, in.PayoutPerKMMinor)
	if err != nil {
		return nil, apperrors.Invalid(err)
	}
	if in.FeeMinor < 0 {
		return nil, apperrors.Invalid(fmt.Errorf("rider delivery fee cannot be negative"))
	}
	channel := strings.ToLower(strings.TrimSpace(in.Channel))
	if channel == "" {
		channel = "whatsapp"
	}
	vehicle := strings.TrimSpace(in.VehicleType)
	if vehicle == "" {
		vehicle = "bike"
	}
	isActive, isAvailable := true, true
	if in.IsActive != nil {
		isActive = *in.IsActive
	}
	if in.IsAvailable != nil {
		isAvailable = *in.IsAvailable
	}

	id, err := s.repo.insertRider(ctx, businessID, riderRecord{
		Name: name, Phone: phone, Email: strings.TrimSpace(in.Email),
		PhotoURL: strings.TrimSpace(in.PhotoURL), VehicleType: vehicle,
		VehiclePlate:       strings.TrimSpace(in.VehiclePlate),
		VehicleDescription: strings.TrimSpace(in.VehicleDescription),
		ZoneIDs:            in.ZoneIDs, Zones: in.Zones, FeeMinor: in.FeeMinor,
		PayoutRule: payoutRule, PayoutFlatMinor: payoutFlat, PayoutPerKMMinor: payoutPerKM,
		Channel: channel, IsActive: isActive, IsAvailable: isAvailable,
	})
	if err != nil {
		return nil, err
	}
	return s.repo.riderViewByID(ctx, businessID, id)
}

// UpdateRider changes the fields that were sent. A rider stays in the same store
// and keeps their verification, invite history and delivery record.
func (s *Service) UpdateRider(ctx context.Context, businessID, riderID uuid.UUID, in RiderUpdate) (*RiderView, error) {
	if in.Name != nil && strings.TrimSpace(*in.Name) == "" {
		return nil, apperrors.Invalid(fmt.Errorf("rider name is required"))
	}
	if in.Phone != nil && strings.TrimSpace(*in.Phone) == "" {
		return nil, apperrors.Invalid(fmt.Errorf("rider phone is required"))
	}
	if in.FeeMinor != nil && *in.FeeMinor < 0 {
		return nil, apperrors.Invalid(fmt.Errorf("rider delivery fee cannot be negative"))
	}
	// The payout rule is normalized against the stored values, so changing only
	// the amount keeps a valid rule.
	if in.PayoutRule != nil || in.PayoutFlatMinor != nil || in.PayoutPerKMMinor != nil {
		current, err := s.repo.riderPayout(ctx, businessID, riderID)
		if err != nil {
			return nil, err
		}
		if current == nil {
			return nil, apperrors.NotFound(fmt.Errorf("rider not found"))
		}
		rule, flat, perKM := current.Rule, current.FlatMinor, current.PerKMMinor
		if in.PayoutRule != nil {
			rule = *in.PayoutRule
		}
		if in.PayoutFlatMinor != nil {
			flat = *in.PayoutFlatMinor
		}
		if in.PayoutPerKMMinor != nil {
			perKM = *in.PayoutPerKMMinor
		}
		normalized, nextFlat, nextPerKM, err := NormalizePayoutRule(rule, flat, perKM)
		if err != nil {
			return nil, apperrors.Invalid(err)
		}
		in.PayoutRule, in.PayoutFlatMinor, in.PayoutPerKMMinor = &normalized, &nextFlat, &nextPerKM
	}
	if err := s.repo.updateRiderFields(ctx, businessID, riderID, in); err != nil {
		return nil, err
	}
	return s.repo.riderViewByID(ctx, businessID, riderID)
}

// riderPayout is the stored payout rule without the rest of the rider record.
type riderPayout struct {
	Rule       string
	FlatMinor  int64
	PerKMMinor int64
}

// riderPayout reads the current payout rule of one rider.
func (r *Repository) riderPayout(ctx context.Context, businessID, riderID uuid.UUID) (*riderPayout, error) {
	var row riderPayout
	err := r.db.WithContext(ctx).Table("automation_riders").
		Select("payout_rule AS rule, payout_flat_minor AS flat_minor, payout_per_km_minor AS per_k_m_minor").
		Where("business_id=? AND id=? AND deleted_at IS NULL", businessID, riderID).
		Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("load rider payout: %w", err)
	}
	return &row, nil
}
