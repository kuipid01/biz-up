package deliveries

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// AssignForOrder is the idempotent bridge used by the delivery_assign_rider
// automation node. It creates the delivery from the order's default customer
// address when needed, then assigns the selected rider. A delivery that already
// has a rider is returned unchanged so retries cannot overwrite a merchant's
// assignment.
func (r *Repository) AssignForOrder(ctx context.Context, businessID, orderID, riderID uuid.UUID, feeMinor int64, actor *uuid.UUID, note string) (*Delivery, error) {
	actorType := "automation"
	if actor != nil {
		actorType = "merchant"
	}
	var deliveryID uuid.UUID
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var order struct {
			ID          uuid.UUID
			BusinessID  uuid.UUID
			CustomerID  *uuid.UUID
			DeliveryFee int64
			OrderStatus string
		}
		if err := tx.Table("orders").Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("id=? AND business_id=?", orderID, businessID).Take(&order).Error; err != nil {
			return err
		}
		if order.OrderStatus == "cancelled" || order.OrderStatus == "completed" {
			return errConflict
		}
		var rider struct {
			ID               uuid.UUID
			IsActive         bool
			IsAvailable      bool
			PhotoURL         string
			VerifiedAt       *time.Time
			PayoutRule       string `gorm:"column:payout_rule"`
			PayoutFlatMinor  int64  `gorm:"column:payout_flat_minor"`
			PayoutPerKMMinor int64  `gorm:"column:payout_per_km_minor"`
		}
		if err := tx.Table("automation_riders").Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("id=? AND business_id=? AND deleted_at IS NULL", riderID, businessID).Take(&rider).Error; err != nil {
			return err
		}
		if !rider.IsActive || !rider.IsAvailable {
			return errRiderUnavailable
		}
		if strings.TrimSpace(rider.PhotoURL) == "" {
			return errRiderPhotoRequired
		}
		if rider.VerifiedAt == nil {
			return errRiderNotVerified
		}

		var existing Delivery
		err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("business_id=? AND order_id=?", businessID, orderID).Take(&existing).Error
		switch {
		case err == nil:
			if existing.Status == StatusDelivered || existing.Status == StatusReturned || existing.Status == StatusCancelled {
				return errConflict
			}
			deliveryID = existing.ID
			if existing.RiderID != nil {
				return nil
			}
			if err := ensureRiderFree(tx, businessID, riderID, existing.ID); err != nil {
				return err
			}
			now := time.Now().UTC()
			assignedAt := existing.AssignedAt
			if assignedAt == nil {
				assignedAt = &now
			}
			payout := RiderPayout(rider.PayoutRule, rider.PayoutFlatMinor, rider.PayoutPerKMMinor, existing.DistanceKM)
			if err := tx.Model(&Delivery{}).Where("id=?", existing.ID).Updates(map[string]any{
				"rider_id": riderID, "status": StatusAssigned, "assigned_by": actor, "assigned_at": assignedAt,
				"issue_reason": "", "issue_note": "", "rider_payout_minor": payout, "rider_payout_rule": rider.PayoutRule,
				"updated_at": now,
			}).Error; err != nil {
				return err
			}
			return tx.Create(&DeliveryEvent{
				DeliveryID: existing.ID, BusinessID: businessID, PreviousStatus: existing.Status,
				NewStatus: StatusAssigned, EventType: "assignment", ActorType: actorType, ActorID: actor,
				RiderID: &riderID, Note: note,
			}).Error
		case errors.Is(err, gorm.ErrRecordNotFound):
			if order.CustomerID == nil {
				return errMissingAddress
			}
			var address CandidateAddress
			if err := tx.Table("customer_addresses").
				Select("id, recipient, COALESCE(phone,'') phone, address_line_1, COALESCE(address_line_2,'') address_line_2, city, state, country, COALESCE(postal_code,'') postal_code").
				Where("business_id=? AND customer_id=?", businessID, *order.CustomerID).
				Order("is_default DESC, created_at DESC").Take(&address).Error; err != nil {
				if errors.Is(err, gorm.ErrRecordNotFound) {
					return errMissingAddress
				}
				return err
			}
			if err := ensureRiderFree(tx, businessID, riderID, uuid.Nil); err != nil {
				return err
			}
			if feeMinor <= 0 {
				feeMinor = order.DeliveryFee
			}
			now := time.Now().UTC()
			d := Delivery{
				BusinessID: businessID, OrderID: orderID, AddressID: address.ID, RiderID: &riderID,
				Status: StatusAssigned, Recipient: address.Recipient, Phone: address.Phone,
				AddressLine1: address.AddressLine1, AddressLine2: address.AddressLine2,
				City: address.City, State: address.State, Country: address.Country,
				PostalCode: address.PostalCode, FeeMinor: feeMinor, AssignedBy: actor, AssignedAt: &now,
				// The new delivery has no quoted distance yet, so a per km rule
				// pays zero until a quote supplies one.
				RiderPayoutMinor: RiderPayout(rider.PayoutRule, rider.PayoutFlatMinor, rider.PayoutPerKMMinor, 0),
				RiderPayoutRule:  rider.PayoutRule,
			}
			if err := tx.Create(&d).Error; err != nil {
				if errors.Is(err, gorm.ErrDuplicatedKey) {
					return errDuplicateDelivery
				}
				return err
			}
			if err := tx.Create(&DeliveryEvent{
				DeliveryID: d.ID, BusinessID: businessID, NewStatus: StatusUnassigned,
				EventType: "created", ActorType: actorType, ActorID: actor, Note: note,
			}).Error; err != nil {
				return err
			}
			if err := tx.Create(&DeliveryEvent{
				DeliveryID: d.ID, BusinessID: businessID, PreviousStatus: StatusUnassigned,
				NewStatus: StatusAssigned, EventType: "assignment", ActorType: actorType, ActorID: actor,
				RiderID: &riderID, Note: note,
			}).Error; err != nil {
				return err
			}
			deliveryID = d.ID
			return nil
		default:
			return err
		}
	})
	if err != nil {
		return nil, err
	}
	return r.Get(ctx, businessID, deliveryID)
}

func ensureRiderFree(tx *gorm.DB, businessID, riderID, exceptDeliveryID uuid.UUID) error {
	q := tx.Model(&Delivery{}).Where("business_id=? AND rider_id=? AND status IN ?", businessID, riderID, []string{StatusAssigned, StatusAccepted, StatusArrived, StatusPickedUp, StatusInTransit})
	if exceptDeliveryID != uuid.Nil {
		q = q.Where("id<>?", exceptDeliveryID)
	}
	var active int64
	if err := q.Count(&active).Error; err != nil {
		return err
	}
	if active > 0 {
		return errRiderUnavailable
	}
	return nil
}

// CancelForOrder is called when an order is cancelled. It leaves completed or
// already-cancelled deliveries alone and cancels every other delivery state.
func (r *Repository) CancelForOrder(ctx context.Context, businessID, orderID uuid.UUID) error {
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var d Delivery
		err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("business_id=? AND order_id=?", businessID, orderID).Take(&d).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		if d.Status == StatusDelivered || d.Status == StatusReturned || d.Status == StatusCancelled {
			return nil
		}
		now := time.Now().UTC()
		if err := tx.Model(&Delivery{}).Where("id=?", d.ID).Updates(map[string]any{
			"status": StatusCancelled, "cancelled_at": now, "updated_at": now,
		}).Error; err != nil {
			return err
		}
		return tx.Create(&DeliveryEvent{
			DeliveryID: d.ID, BusinessID: businessID, PreviousStatus: d.Status,
			NewStatus: StatusCancelled, EventType: "status", ActorType: "system",
			RiderID: d.RiderID, Note: "Order cancelled; delivery cancelled with it.", Reason: "order_cancelled",
		}).Error
	})
}
