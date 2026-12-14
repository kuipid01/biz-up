package deliveries

import (
	"context"
	"strings"

	"github.com/google/uuid"
)

// AssignForOrder returns a small projection the workflow engine can put in its
// node output. The persisted delivery remains the source of truth.
func (s *Service) AssignForOrder(ctx context.Context, businessID, orderID, riderID uuid.UUID, feeMinor int64, note string) (map[string]any, error) {
	d, err := s.repo.AssignForOrder(ctx, businessID, orderID, riderID, feeMinor, nil, strings.TrimSpace(note))
	if err != nil {
		return nil, err
	}
	s.notifyCustomer(ctx, d)
	riderIDValue := ""
	if d.RiderID != nil {
		riderIDValue = d.RiderID.String()
	}
	return map[string]any{
		"delivery_id":     d.ID.String(),
		"delivery_status": d.Status,
		"rider_id":        riderIDValue,
		"rider_name":      d.RiderName,
		"rider_phone":     d.RiderPhone,
		"fee_minor":       d.FeeMinor,
	}, nil
}

func (s *Service) CancelForOrder(ctx context.Context, businessID, orderID uuid.UUID) error {
	return s.repo.CancelForOrder(ctx, businessID, orderID)
}
