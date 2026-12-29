package deliveries

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/kuipid01/bizup/internal/modules/orders"
	apperrors "github.com/kuipid01/bizup/internal/platform/errors"
)

// cashOnDeliveryMethod is the order payment method that pays the rider in cash.
const cashOnDeliveryMethod = "cod"

// CashCollectedRider and CashCollectedMerchant name who confirmed the cash. They
// are saved on the delivery so the store can trace a disputed payment.
const (
	CashCollectedRider    = "rider"
	CashCollectedMerchant = "merchant"
)

// orderSettler marks an order paid. The orders service implements it, so the
// order's paid event and status rules stay in one place.
type orderSettler interface {
	VerifyOrderPayment(ctx context.Context, businessID, orderID uuid.UUID, reference string) (*orders.Order, error)
}

// SetOrderSettler wires the orders service. Without it, collecting cash fails
// instead of leaving an order stuck at pending payment.
func (s *Service) SetOrderSettler(settler orderSettler) { s.orderSettler = settler }

// CollectCash records the cash taken for a cash-on-delivery job, then marks the
// order paid. The actor type says whether the rider or the store confirmed it.
func (s *Service) CollectCash(ctx context.Context, businessID, deliveryID uuid.UUID, actorType string, actorID uuid.UUID, amountMinor int64) (*Delivery, error) {
	if actorType != CashCollectedRider && actorType != CashCollectedMerchant {
		return nil, apperrors.Invalid(fmt.Errorf("cash must be recorded by the rider or the store"))
	}
	if actorID == uuid.Nil {
		return nil, apperrors.Invalid(fmt.Errorf("a signed-in actor is required"))
	}
	if s.orderSettler == nil {
		return nil, fmt.Errorf("order service is not configured")
	}
	d, err := s.repo.CollectCash(ctx, businessID, deliveryID, actorType, actorID, amountMinor)
	if err != nil {
		return nil, err
	}
	// The delivery row is the record of the cash. Marking the order paid runs
	// after it, so a failed order update can be repeated from the order page
	// without losing the cash record.
	if _, err := s.orderSettler.VerifyOrderPayment(ctx, businessID, d.OrderID, d.OrderNumber); err != nil {
		return nil, fmt.Errorf("mark order paid: %w", err)
	}
	return s.repo.Get(ctx, businessID, deliveryID)
}

// CollectRiderCash lets a rider confirm the cash for their own delivery.
func (s *Service) CollectRiderCash(ctx context.Context, identity *RiderIdentity, deliveryID uuid.UUID, amountMinor int64) (*Delivery, error) {
	if identity == nil || identity.Session == nil {
		return nil, apperrors.Unauthenticated(nil)
	}
	return s.CollectCash(ctx, identity.Session.BusinessID, deliveryID, CashCollectedRider, identity.Session.RiderID, amountMinor)
}

// CollectCash saves who took the cash and how much, and adds a timeline event.
// Only a cash-on-delivery order that is still unpaid can use it.
func (r *Repository) CollectCash(ctx context.Context, businessID, deliveryID uuid.UUID, actorType string, actorID uuid.UUID, amountMinor int64) (*Delivery, error) {
	if amountMinor < 0 {
		return nil, apperrors.Invalid(fmt.Errorf("cash amount cannot be negative"))
	}
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var d Delivery
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("business_id=? AND id=?", businessID, deliveryID).First(&d).Error; err != nil {
			return err
		}
		if d.RiderID == nil {
			return errNoRiderAssigned
		}
		if actorType == CashCollectedRider && *d.RiderID != actorID {
			return errNotYourDelivery
		}
		if d.Status == StatusCancelled || d.Status == StatusReturned {
			return errInvalidTransition
		}
		var order struct {
			ID            uuid.UUID
			Total         int64
			PaymentMethod string `gorm:"column:payment_method"`
			PaymentStatus string `gorm:"column:payment_status"`
		}
		if err := tx.Table("orders").Clauses(clause.Locking{Strength: "UPDATE"}).
			Select("id, total, payment_method, payment_status").
			Where("id=? AND business_id=?", d.OrderID, businessID).Take(&order).Error; err != nil {
			return err
		}
		if order.PaymentMethod != cashOnDeliveryMethod {
			return errNotCashOnDelivery
		}
		collect := amountMinor
		if collect == 0 {
			collect = order.Total
		}
		if collect != order.Total {
			return errCashAmountMismatch
		}
		// A previous attempt may have recorded cash before the order settlement
		// failed. Return the existing record so the service retries settlement
		// instead of making the collection irrecoverable.
		if d.CashCollectedAt != nil {
			if d.CashCollectedMinor != collect {
				return errCashAmountMismatch
			}
			return nil
		}
		if order.PaymentStatus == "paid" {
			return errOrderAlreadyPaid
		}
		now := time.Now().UTC()
		if err := tx.Model(&Delivery{}).Where("id=?", d.ID).Updates(map[string]any{
			"cash_collected_at": now, "cash_collected_minor": collect, "cash_collected_by": actorType,
			"updated_at": now,
		}).Error; err != nil {
			return err
		}
		// delivery_events.actor_id references users, so only the store (a
		// signed-in user) is saved there. A rider is already on rider_id.
		var actor *uuid.UUID
		note := fmt.Sprintf("Cash of %d received by the %s.", collect, actorType)
		if actorType == CashCollectedMerchant {
			merchant := actorID
			actor = &merchant
			note = fmt.Sprintf("Cash of %d received; marked by the store.", collect)
		}
		return tx.Create(&DeliveryEvent{
			DeliveryID: d.ID, BusinessID: businessID, PreviousStatus: d.Status, NewStatus: d.Status,
			EventType: "cash_collected", ActorType: actorType, ActorID: actor, RiderID: d.RiderID, Note: note,
		}).Error
	})
	if err != nil {
		return nil, err
	}
	return r.Get(ctx, businessID, deliveryID)
}
