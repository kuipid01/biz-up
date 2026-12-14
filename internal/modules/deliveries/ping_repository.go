package deliveries

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// createPing stores one ping. A repeated idempotency key is a duplicate, and the
// caller turns that into the original ping.
func (r *Repository) createPing(ctx context.Context, ping *DeliveryPing) error {
	if err := r.db.WithContext(ctx).Create(ping).Error; err != nil {
		return fmt.Errorf("create delivery ping: %w", err)
	}
	return nil
}

// pingByKey finds a ping by the store's idempotency key.
func (r *Repository) pingByKey(ctx context.Context, businessID uuid.UUID, key string) (*DeliveryPing, error) {
	var ping DeliveryPing
	err := r.db.WithContext(ctx).
		Where("business_id = ? AND idempotency_key = ?", businessID, key).
		First(&ping).Error
	if err == gorm.ErrRecordNotFound {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("load ping by key: %w", err)
	}
	return &ping, nil
}

// lastPing returns the newest ping for a delivery, or nil when there is none.
func (r *Repository) lastPing(ctx context.Context, businessID, deliveryID uuid.UUID) (*DeliveryPing, error) {
	var ping DeliveryPing
	err := r.db.WithContext(ctx).
		Where("business_id = ? AND delivery_id = ?", businessID, deliveryID).
		Order("created_at DESC").
		First(&ping).Error
	if err == gorm.ErrRecordNotFound {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("load last ping: %w", err)
	}
	return &ping, nil
}

// lastReachedPing returns the newest ping that actually reached the rider. A
// failed send never starts the cooldown, because the store must be able to call
// or retry at once.
func (r *Repository) lastReachedPing(ctx context.Context, businessID, deliveryID uuid.UUID) (*DeliveryPing, error) {
	var ping DeliveryPing
	err := r.db.WithContext(ctx).
		Where("business_id = ? AND delivery_id = ? AND status <> ?", businessID, deliveryID, PingStatusFailed).
		Order("created_at DESC").
		First(&ping).Error
	if err == gorm.ErrRecordNotFound {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("load last reached ping: %w", err)
	}
	return &ping, nil
}

// pings lists the contact history for one delivery, newest first.
func (r *Repository) pings(ctx context.Context, businessID, deliveryID uuid.UUID, limit int) ([]DeliveryPing, error) {
	if limit <= 0 || limit > 100 {
		limit = 20
	}
	var rows []DeliveryPing
	err := r.db.WithContext(ctx).
		Where("business_id = ? AND delivery_id = ?", businessID, deliveryID).
		Order("created_at DESC").
		Limit(limit).
		Find(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("list pings: %w", err)
	}
	return rows, nil
}

// updatePing writes a small set of columns. Only the named columns change, so a
// late status webhook never overwrites the reply a rider already sent.
func (r *Repository) updatePing(ctx context.Context, pingID uuid.UUID, fields map[string]any) error {
	if len(fields) == 0 {
		return nil
	}
	fields["updated_at"] = time.Now().UTC()
	err := r.db.WithContext(ctx).Model(&DeliveryPing{}).Where("id = ?", pingID).Updates(fields).Error
	if err != nil {
		return fmt.Errorf("update ping: %w", err)
	}
	return nil
}

// pingByProviderMessage finds the ping a WhatsApp status receipt belongs to.
func (r *Repository) pingByProviderMessage(ctx context.Context, providerMessageID string) (*DeliveryPing, error) {
	if providerMessageID == "" {
		return nil, nil
	}
	var ping DeliveryPing
	err := r.db.WithContext(ctx).
		Where("provider_message_id = ?", providerMessageID).
		First(&ping).Error
	if err == gorm.ErrRecordNotFound {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("load ping by provider message: %w", err)
	}
	return &ping, nil
}

// activeDeliveryForRider finds the one delivery a rider is working. A rider
// holds at most one active job, so a button tap needs no delivery id.
func (r *Repository) activeDeliveryForRider(ctx context.Context, businessID uuid.UUID, riderIDs []uuid.UUID) (*Delivery, error) {
	if len(riderIDs) == 0 {
		return nil, nil
	}
	var rows []Delivery
	err := r.db.WithContext(ctx).
		Where("business_id = ? AND rider_id IN ? AND status IN ?", businessID, riderIDs, []string{
			StatusAssigned, StatusAccepted, StatusArrived, StatusPickedUp, StatusInTransit,
		}).
		Order("COALESCE(assigned_at, created_at) DESC").
		Limit(1).
		Find(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("load active delivery for rider: %w", err)
	}
	if len(rows) == 0 {
		return nil, nil
	}
	return &rows[0], nil
}

// addDeliveryEvent writes one audit row without changing the delivery status.
func (r *Repository) addDeliveryEvent(ctx context.Context, businessID, deliveryID uuid.UUID, status, eventType, actorType string, actor *uuid.UUID, note, reason string, riderID *uuid.UUID) error {
	event := &DeliveryEvent{
		DeliveryID:     deliveryID,
		BusinessID:     businessID,
		PreviousStatus: status,
		NewStatus:      status,
		EventType:      eventType,
		ActorType:      actorType,
		ActorID:        actor,
		RiderID:        riderID,
		Note:           note,
		Reason:         reason,
	}
	if err := r.db.WithContext(ctx).Create(event).Error; err != nil {
		return fmt.Errorf("record delivery event: %w", err)
	}
	return nil
}
