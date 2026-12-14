package deliveries

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type Repository struct{ db *gorm.DB }

func NewRepository(db *gorm.DB) *Repository { return &Repository{db: db} }

type joinedDelivery struct {
	Delivery
	OrderNumber             string     `gorm:"column:order_number"`
	OrderTotal              int64      `gorm:"column:order_total"`
	Currency                string     `gorm:"column:currency"`
	CustomerName            string     `gorm:"column:customer_name"`
	CustomerPhone           string     `gorm:"column:customer_phone"`
	ConversationID          *uuid.UUID `gorm:"column:conversation_id"`
	RiderName               string     `gorm:"column:rider_name"`
	RiderPhone              string     `gorm:"column:rider_phone"`
	RiderPhotoURL           string     `gorm:"column:rider_photo_url"`
	RiderVehicleType        string     `gorm:"column:rider_vehicle_type"`
	RiderVehiclePlate       string     `gorm:"column:rider_vehicle_plate"`
	RiderVehicleDescription string     `gorm:"column:rider_vehicle_description"`
	CODAmountMinor          int64      `gorm:"column:cod_amount_minor"`
}

const deliverySelect = `order_deliveries.*, orders.order_number, orders.total AS order_total, orders.currency, orders.conversation_id,
COALESCE(NULLIF(trim(customers.first_name || ' ' || customers.last_name), ''), '') AS customer_name,
COALESCE(customers.phone, '') AS customer_phone, COALESCE(automation_riders.name, '') AS rider_name,
COALESCE(automation_riders.phone, '') AS rider_phone, COALESCE(automation_riders.photo_url, '') AS rider_photo_url,
COALESCE(automation_riders.vehicle_type, '') AS rider_vehicle_type, COALESCE(automation_riders.vehicle_plate, '') AS rider_vehicle_plate,
COALESCE(automation_riders.vehicle_description, '') AS rider_vehicle_description,
CASE WHEN orders.payment_method = 'cod' AND orders.payment_status = 'pending' THEN orders.total ELSE 0 END AS cod_amount_minor`
const deliveryJoins = `JOIN orders ON orders.id = order_deliveries.order_id
LEFT JOIN customers ON customers.id = orders.customer_id
LEFT JOIN automation_riders ON automation_riders.id = order_deliveries.rider_id`

func (r *Repository) List(ctx context.Context, businessID uuid.UUID, f ListFilter) (Page, error) {
	q := r.db.WithContext(ctx).Table("order_deliveries").Joins(deliveryJoins).Where("order_deliveries.business_id = ?", businessID)
	if f.Status != "" {
		statuses, exact := statusFilter(f.Status)
		if exact {
			q = q.Where("order_deliveries.status = ?", statuses[0])
		} else {
			q = q.Where("order_deliveries.status IN ?", statuses)
		}
	}
	if f.RiderID != uuid.Nil {
		q = q.Where("order_deliveries.rider_id = ?", f.RiderID)
	}
	if f.From != "" {
		q = q.Where("order_deliveries.created_at >= ?", f.From)
	}
	if f.To != "" {
		q = q.Where("order_deliveries.created_at < (?::date + interval '1 day')", f.To)
	}
	if s := strings.TrimSpace(f.Search); s != "" {
		like := "%" + s + "%"
		q = q.Where(`(orders.order_number ILIKE ? OR customers.first_name ILIKE ? OR customers.last_name ILIKE ? OR customers.phone ILIKE ? OR order_deliveries.recipient ILIKE ? OR automation_riders.name ILIKE ?)`, like, like, like, like, like, like)
	}
	var total int64
	if err := q.Count(&total).Error; err != nil {
		return Page{}, fmt.Errorf("count deliveries: %w", err)
	}
	limit := f.Limit
	if limit < 1 {
		limit = 25
	}
	if limit > 100 {
		limit = 100
	}
	offset := f.Offset
	if offset < 0 {
		offset = 0
	}
	var rows []joinedDelivery
	if err := q.Select(deliverySelect).Order("order_deliveries.created_at DESC").Limit(limit).Offset(offset).Scan(&rows).Error; err != nil {
		return Page{}, fmt.Errorf("list deliveries: %w", err)
	}
	items := make([]Delivery, len(rows))
	for i := range rows {
		items[i] = rows[i].Delivery
		attachView(&items[i], rows[i])
	}
	return Page{Items: items, Total: total, Limit: limit, Offset: offset}, nil
}

func attachView(d *Delivery, row joinedDelivery) {
	d.OrderNumber, d.OrderTotal, d.Currency = row.OrderNumber, row.OrderTotal, row.Currency
	d.CustomerName, d.CustomerPhone, d.RiderName, d.RiderPhone = row.CustomerName, row.CustomerPhone, row.RiderName, row.RiderPhone
	d.ConversationID = row.ConversationID
	d.RiderPhotoURL, d.RiderVehicleType = row.RiderPhotoURL, row.RiderVehicleType
	d.RiderVehiclePlate, d.RiderVehicleDescription = row.RiderVehiclePlate, row.RiderVehicleDescription
	d.CODAmountMinor = row.CODAmountMinor
}

func (r *Repository) Get(ctx context.Context, businessID, deliveryID uuid.UUID) (*Delivery, error) {
	var row joinedDelivery
	err := r.db.WithContext(ctx).Table("order_deliveries").Joins(deliveryJoins).
		Select(deliverySelect).Where("order_deliveries.business_id = ? AND order_deliveries.id = ?", businessID, deliveryID).Scan(&row).Error
	if err != nil {
		return nil, fmt.Errorf("get delivery: %w", err)
	}
	if row.ID == uuid.Nil {
		return nil, gorm.ErrRecordNotFound
	}
	d := row.Delivery
	attachView(&d, row)
	if err := r.db.WithContext(ctx).Where("business_id = ? AND delivery_id = ?", businessID, deliveryID).Order("created_at ASC, id ASC").Find(&d.Events).Error; err != nil {
		return nil, fmt.Errorf("delivery history: %w", err)
	}
	return &d, nil
}

func (r *Repository) GetForOrder(ctx context.Context, businessID, orderID uuid.UUID) (*Delivery, error) {
	var row joinedDelivery
	err := r.db.WithContext(ctx).Table("order_deliveries").Joins(deliveryJoins).
		Select(deliverySelect).Where("order_deliveries.business_id = ? AND order_deliveries.order_id = ?", businessID, orderID).Scan(&row).Error
	if err != nil {
		return nil, fmt.Errorf("get order delivery: %w", err)
	}
	if row.ID == uuid.Nil {
		return nil, nil
	}
	d := row.Delivery
	attachView(&d, row)
	if err := r.db.WithContext(ctx).Where("business_id = ? AND delivery_id = ?", businessID, d.ID).Order("created_at ASC, id ASC").Find(&d.Events).Error; err != nil {
		return nil, fmt.Errorf("order delivery history: %w", err)
	}
	return &d, nil
}

func (r *Repository) UpdateFeeForOrder(ctx context.Context, businessID, orderID uuid.UUID, feeMinor int64) error {
	if feeMinor < 0 {
		return fmt.Errorf("delivery fee cannot be negative")
	}
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var d Delivery
		err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("business_id=? AND order_id=?", businessID, orderID).Take(&d).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		if d.Status == StatusDelivered || d.Status == StatusReturned || d.Status == StatusCancelled || d.FeeMinor == feeMinor {
			return nil
		}
		now := time.Now().UTC()
		if err := tx.Model(&Delivery{}).Where("id=?", d.ID).Updates(map[string]any{"fee_minor": feeMinor, "updated_at": now}).Error; err != nil {
			return err
		}
		return tx.Create(&DeliveryEvent{
			DeliveryID: d.ID, BusinessID: businessID, PreviousStatus: d.Status, NewStatus: d.Status,
			EventType: "fee", ActorType: "merchant", Note: fmt.Sprintf("Delivery fee updated to %d minor units.", feeMinor),
		}).Error
	})
}

func (r *Repository) Candidates(ctx context.Context, businessID uuid.UUID, limit, offset int) ([]Candidate, int64, error) {
	if limit < 1 {
		limit = 25
	}
	if limit > 100 {
		limit = 100
	}
	if offset < 0 {
		offset = 0
	}
	base := r.db.WithContext(ctx).Table("orders").Where("orders.business_id = ? AND orders.order_status NOT IN ('cancelled','completed') AND NOT EXISTS (SELECT 1 FROM order_deliveries d WHERE d.order_id = orders.id)", businessID)
	var total int64
	if err := base.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	type row struct {
		ID          uuid.UUID
		OrderNumber string
		Total       int64
		Currency    string
		CreatedAt   time.Time
		FirstName   string
		LastName    string
	}
	var rows []row
	err := base.Select("orders.id, orders.order_number, orders.total, orders.currency, orders.created_at, COALESCE(customers.first_name,'') first_name, COALESCE(customers.last_name,'') last_name").Joins("LEFT JOIN customers ON customers.id = orders.customer_id AND customers.business_id = orders.business_id").Order("orders.created_at DESC").Limit(limit).Offset(offset).Scan(&rows).Error
	if err != nil {
		return nil, 0, fmt.Errorf("list delivery candidates: %w", err)
	}
	out := make([]Candidate, 0, len(rows))
	for _, v := range rows {
		c := Candidate{OrderID: v.ID, OrderNumber: v.OrderNumber, CustomerName: strings.TrimSpace(v.FirstName + " " + v.LastName), Total: v.Total, Currency: v.Currency, CreatedAt: v.CreatedAt, Addresses: []CandidateAddress{}}
		var addresses []CandidateAddress
		if err := r.db.WithContext(ctx).Table("customer_addresses").Where("business_id = ? AND customer_id = (SELECT customer_id FROM orders WHERE id = ? AND business_id = ?)", businessID, v.ID, businessID).Order("is_default DESC, created_at DESC").Find(&addresses).Error; err != nil {
			return nil, 0, err
		}
		c.Addresses = addresses
		out = append(out, c)
	}
	return out, total, nil
}

// riderListRow is one rider record plus the number of jobs in progress.
type riderListRow struct {
	ID                 uuid.UUID  `json:"id"`
	Name               string     `json:"name"`
	Phone              string     `json:"phone"`
	Email              string     `json:"email"`
	PhotoURL           string     `json:"photo_url"`
	VehicleType        string     `json:"vehicle_type"`
	VehiclePlate       string     `json:"vehicle_plate"`
	VehicleDescription string     `json:"vehicle_description"`
	IsActive           bool       `json:"is_active"`
	IsAvailable        bool       `json:"is_available"`
	FeeMinor           int64      `json:"fee_minor"`
	VerifiedAt         *time.Time `json:"verified_at"`
	VerificationSentAt *time.Time `json:"verification_sent_at"`
	PayoutRule         string     `json:"payout_rule"`
	PayoutFlatMinor    int64      `json:"payout_flat_minor"`
	PayoutPerKMMinor   int64      `json:"payout_per_km_minor"`
	ZoneIDs            []string   `gorm:"serializer:json" json:"zone_ids"`
	Zones              []string   `gorm:"serializer:json" json:"zones"`
	ActiveDeliveries   int64      `json:"active_deliveries"`
	OwedMinor          int64      `json:"owed_minor"`
}

// riderViewSelect is the column list shared by the rider list and one rider, so
// both always report the same fields.
const riderViewSelect = `automation_riders.id, automation_riders.name, automation_riders.phone, automation_riders.email, automation_riders.photo_url, automation_riders.vehicle_type, automation_riders.vehicle_plate, automation_riders.vehicle_description, automation_riders.is_active, automation_riders.is_available, automation_riders.fee_minor, automation_riders.verified_at, automation_riders.verification_sent_at, automation_riders.payout_rule, automation_riders.payout_flat_minor, automation_riders.payout_per_km_minor, automation_riders.zone_ids, automation_riders.zones, COUNT(order_deliveries.id) FILTER (WHERE order_deliveries.status IN ('assigned','accepted','arrived','picked_up','in_transit')) AS active_deliveries, COALESCE(SUM(order_deliveries.rider_payout_minor) FILTER (WHERE order_deliveries.status = 'delivered'), 0) AS owed_minor`

// riderViewJoin loads the live delivery count for each rider.
const riderViewJoin = "LEFT JOIN order_deliveries ON order_deliveries.rider_id = automation_riders.id AND order_deliveries.business_id = automation_riders.business_id"

// riderViews maps rider rows to the view the screen reads. A rider without a
// photo is offline, because the customer confirms the rider by that photo.
func riderViews(rows []riderListRow) []RiderView {
	out := make([]RiderView, len(rows))
	for i, v := range rows {
		availability := "offline"
		if strings.TrimSpace(v.PhotoURL) != "" && v.IsActive && v.IsAvailable && v.ActiveDeliveries == 0 {
			availability = "available"
		}
		if strings.TrimSpace(v.PhotoURL) != "" && v.IsActive && v.ActiveDeliveries > 0 {
			availability = "delivering"
		}
		out[i] = RiderView{ID: v.ID, Name: v.Name, Phone: v.Phone, Email: v.Email, PhotoURL: v.PhotoURL, VehicleType: v.VehicleType, VehiclePlate: v.VehiclePlate, VehicleDescription: v.VehicleDescription, IsActive: v.IsActive, IsAvailable: v.IsAvailable, Availability: availability, FeeMinor: v.FeeMinor, VerifiedAt: v.VerifiedAt, VerificationSentAt: v.VerificationSentAt, PayoutRule: v.PayoutRule, PayoutFlatMinor: v.PayoutFlatMinor, PayoutPerKMMinor: v.PayoutPerKMMinor, ZoneIDs: v.ZoneIDs, Zones: v.Zones, ActiveDeliveries: v.ActiveDeliveries, OwedMinor: v.OwedMinor}
	}
	return out
}

func (r *Repository) Riders(ctx context.Context, businessID uuid.UUID) ([]RiderView, error) {
	var rows []riderListRow
	err := r.db.WithContext(ctx).Table("automation_riders").Select(riderViewSelect).Joins(riderViewJoin).Where("automation_riders.business_id = ? AND automation_riders.deleted_at IS NULL", businessID).Group("automation_riders.id").Order("automation_riders.created_at ASC").Scan(&rows).Error
	return riderViews(rows), err
}

type RiderView struct {
	ID                 uuid.UUID `json:"id"`
	Name               string    `json:"name"`
	Phone              string    `json:"phone"`
	Email              string    `json:"email"`
	PhotoURL           string    `json:"photo_url"`
	VehicleType        string    `json:"vehicle_type"`
	VehiclePlate       string    `json:"vehicle_plate"`
	VehicleDescription string    `json:"vehicle_description"`
	IsActive           bool      `json:"is_active"`
	IsAvailable        bool      `json:"is_available"`
	Availability       string    `json:"availability"`
	FeeMinor           int64     `json:"fee_minor"`
	// VerifiedAt is the opt-in tap. A rider without it is not eligible for jobs.
	VerifiedAt         *time.Time `json:"verified_at"`
	VerificationSentAt *time.Time `json:"verification_sent_at"`
	PayoutRule         string     `json:"payout_rule"`
	PayoutFlatMinor    int64      `json:"payout_flat_minor"`
	PayoutPerKMMinor   int64      `json:"payout_per_km_minor"`
	ZoneIDs            []string   `json:"zone_ids"`
	Zones              []string   `json:"zones"`
	ActiveDeliveries   int64      `json:"active_deliveries"`
	// OwedMinor is the payout of this rider's delivered jobs. The store has no
	// settlement record yet, so every delivered job is still owed.
	OwedMinor int64 `json:"owed_minor"`
}

func (r *Repository) Overview(ctx context.Context, businessID uuid.UUID, now time.Time) (Overview, error) {
	var o Overview
	startOfDay := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	err := r.db.WithContext(ctx).Raw(`SELECT
COUNT(*) FILTER (WHERE status IN ('assigned','accepted','arrived','picked_up','in_transit')),
COUNT(*) FILTER (WHERE status IN ('unassigned','assigned','accepted','arrived')),
COUNT(*) FILTER (WHERE status='delivered' AND delivered_at >= ?),
COUNT(*) FILTER (WHERE status IN ('failed','returned'))
FROM order_deliveries WHERE business_id = ?`, startOfDay, businessID).Row().Scan(&o.ActiveDeliveries, &o.AwaitingPickup, &o.DeliveredToday, &o.DeliveryIssues)
	if err != nil {
		return o, fmt.Errorf("delivery overview: %w", err)
	}
	err = r.db.WithContext(ctx).Raw(`SELECT
	COUNT(*) FILTER (WHERE r.is_active AND r.is_available AND NULLIF(trim(r.photo_url), '') IS NOT NULL AND NOT EXISTS (SELECT 1 FROM order_deliveries d WHERE d.rider_id=r.id AND d.business_id=r.business_id AND d.status IN ('assigned','accepted','arrived','picked_up','in_transit'))),
COUNT(*) FILTER (WHERE EXISTS (SELECT 1 FROM order_deliveries d WHERE d.rider_id=r.id AND d.business_id=r.business_id AND d.status IN ('assigned','accepted','arrived','picked_up','in_transit'))),
COUNT(*) FILTER (WHERE NOT r.is_active OR NOT r.is_available)
FROM automation_riders r WHERE r.business_id=? AND r.deleted_at IS NULL`, businessID).Row().Scan(&o.AvailableRiders, &o.DeliveringRiders, &o.OfflineRiders)
	if err != nil {
		return o, fmt.Errorf("rider overview: %w", err)
	}
	return o, nil
}

func (r *Repository) Create(ctx context.Context, d *Delivery, actor *uuid.UUID, note string) error {
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var order struct {
			ID          uuid.UUID
			BusinessID  uuid.UUID
			CustomerID  *uuid.UUID
			DeliveryFee int64
			OrderStatus string
		}
		if err := tx.Table("orders").Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND business_id = ?", d.OrderID, d.BusinessID).Take(&order).Error; err != nil {
			return err
		}
		if order.OrderStatus == "cancelled" || order.OrderStatus == "completed" {
			return errConflict
		}
		if order.CustomerID == nil {
			return errMissingAddress
		}
		var address CandidateAddress
		if err := tx.Table("customer_addresses").Select("id, recipient, COALESCE(phone,'') phone, address_line_1, COALESCE(address_line_2,'') address_line_2, city, state, country, COALESCE(postal_code,'') postal_code").Where("id = ? AND business_id = ? AND customer_id = ?", d.AddressID, d.BusinessID, *order.CustomerID).Take(&address).Error; err != nil {
			return err
		}
		d.Recipient, d.Phone, d.AddressLine1, d.AddressLine2, d.City, d.State, d.Country, d.PostalCode = address.Recipient, address.Phone, address.AddressLine1, address.AddressLine2, address.City, address.State, address.Country, address.PostalCode
		d.Status = StatusUnassigned
		if err := tx.Create(d).Error; err != nil {
			return err
		}
		event := DeliveryEvent{DeliveryID: d.ID, BusinessID: d.BusinessID, NewStatus: StatusUnassigned, EventType: "created", ActorType: "merchant", ActorID: actor, Note: note}
		return tx.Create(&event).Error
	})
}

var errConflict = errors.New("order cannot be delivered in its current state")
var errMissingAddress = errors.New("customer and delivery address are required")
var errDuplicateDelivery = errors.New("order already has a delivery")
var errRiderUnavailable = errors.New("rider is unavailable")
var errInvalidTransition = errors.New("invalid delivery status transition")
var errIssueReasonRequired = errors.New("a reason is required for failed or returned deliveries")
var errPickupProofRequired = errors.New("photograph the package before accepting or picking it up")
var errDeliveryProofRequired = errors.New("photograph the delivery before marking it delivered")
var errProofKind = errors.New("proof must be pickup or delivery")
var errProofInactive = errors.New("proof can only be added to an active delivery")
var errProofRequired = errors.New("a proof photo is required")
var errRiderPhotoRequired = errors.New("add a rider photo before assigning this rider")
var errRiderNotVerified = errors.New("this rider must accept the WhatsApp invite before taking jobs")
var errNoRiderAssigned = errors.New("assign a rider before recording cash")
var errNotYourDelivery = errors.New("this delivery is not assigned to you")
var errNotCashOnDelivery = errors.New("this order is not cash on delivery, so there is no cash to collect")
var errCashAlreadyRecorded = errors.New("cash is already recorded for this delivery")
var errCashAmountMismatch = errors.New("the cash amount must match the order total")
var errOrderAlreadyPaid = errors.New("this order is already paid")

func (r *Repository) Assign(ctx context.Context, businessID, deliveryID, riderID, actor uuid.UUID, note string) (*Delivery, error) {
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var d Delivery
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("business_id=? AND id=?", businessID, deliveryID).First(&d).Error; err != nil {
			return err
		}
		var rider struct {
			ID               uuid.UUID
			BusinessID       uuid.UUID
			IsActive         bool
			IsAvailable      bool
			PhotoURL         string
			VerifiedAt       *time.Time
			PayoutRule       string `gorm:"column:payout_rule"`
			PayoutFlatMinor  int64  `gorm:"column:payout_flat_minor"`
			PayoutPerKMMinor int64  `gorm:"column:payout_per_km_minor"`
		}
		if err := tx.Table("automation_riders").Clauses(clause.Locking{Strength: "UPDATE"}).Where("id=? AND business_id=? AND deleted_at IS NULL", riderID, businessID).Take(&rider).Error; err != nil {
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
		var active int64
		if err := tx.Model(&Delivery{}).Where("business_id=? AND rider_id=? AND status IN ? AND id<>?", businessID, riderID, []string{StatusAssigned, StatusAccepted, StatusArrived, StatusPickedUp, StatusInTransit}, deliveryID).Count(&active).Error; err != nil {
			return err
		}
		if active > 0 {
			return errRiderUnavailable
		}
		if d.RiderID != nil && *d.RiderID == riderID && d.Status == StatusAssigned {
			return errConflict
		}
		if d.Status != StatusUnassigned && d.Status != StatusAssigned && d.Status != StatusFailed {
			return errInvalidTransition
		}
		prev := d.Status
		now := time.Now().UTC()
		d.RiderID = &riderID
		d.Status = StatusAssigned
		d.AssignedBy = &actor
		if d.AssignedAt == nil {
			d.AssignedAt = &now
		}
		d.IssueReason = ""
		d.IssueNote = ""
		// Record what this job pays the rider, so the store can see what it owes.
		payout := RiderPayout(rider.PayoutRule, rider.PayoutFlatMinor, rider.PayoutPerKMMinor, d.DistanceKM)
		if err := tx.Model(&Delivery{}).Where("id=? AND business_id=?", d.ID, businessID).Updates(map[string]any{"rider_id": riderID, "status": d.Status, "assigned_by": actor, "assigned_at": d.AssignedAt, "issue_reason": "", "issue_note": "", "rider_payout_minor": payout, "rider_payout_rule": rider.PayoutRule, "updated_at": now}).Error; err != nil {
			return err
		}
		// Remember when this rider last took a job, so round robin stays fair.
		if err := tx.Table("automation_riders").Where("id=? AND business_id=?", riderID, businessID).Update("last_assigned_at", now).Error; err != nil {
			return err
		}
		return tx.Create(&DeliveryEvent{DeliveryID: d.ID, BusinessID: businessID, PreviousStatus: prev, NewStatus: StatusAssigned, EventType: "assignment", ActorType: "merchant", ActorID: &actor, RiderID: &riderID, Note: note}).Error
	})
	if err != nil {
		return nil, err
	}
	return r.Get(ctx, businessID, deliveryID)
}

func (r *Repository) Transition(ctx context.Context, businessID, deliveryID, actor uuid.UUID, in TransitionInput) (*Delivery, error) {
	return r.transition(ctx, businessID, deliveryID, in, &actor, "merchant", uuid.Nil)
}

// RiderTransition applies a lifecycle update only when the delivery is assigned
// to the authenticated rider. Rider actions are recorded distinctly from
// merchant actions so the timeline shows who changed the delivery.
func (r *Repository) RiderTransition(ctx context.Context, businessID, riderID, deliveryID uuid.UUID, in TransitionInput) (*Delivery, error) {
	return r.transition(ctx, businessID, deliveryID, in, nil, "rider", riderID)
}

func (r *Repository) transition(ctx context.Context, businessID, deliveryID uuid.UUID, in TransitionInput, actor *uuid.UUID, actorType string, riderScope uuid.UUID) (*Delivery, error) {
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var d Delivery
		q := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("business_id=? AND id=?", businessID, deliveryID)
		if riderScope != uuid.Nil {
			q = q.Where("rider_id=?", riderScope)
		}
		if err := q.First(&d).Error; err != nil {
			return err
		}
		if actorType == "rider" {
			if !RiderCanTransition(d.Status, in.Status) {
				return errInvalidTransition
			}
			if (in.Status == StatusFailed || in.Status == StatusReturned) && strings.TrimSpace(in.Reason) == "" {
				return errIssueReasonRequired
			}
			if (in.Status == StatusAccepted || in.Status == StatusPickedUp) && strings.TrimSpace(d.PickupProofURL) == "" {
				return errPickupProofRequired
			}
			if in.Status == StatusDelivered && strings.TrimSpace(d.DeliveryProofURL) == "" {
				return errDeliveryProofRequired
			}
		} else if err := validateTransition(d.Status, in); err != nil {
			return err
		}
		prev := d.Status
		now := time.Now().UTC()
		changes := map[string]any{"status": in.Status, "updated_at": now, "issue_reason": "", "issue_note": ""}
		switch in.Status {
		case StatusAccepted:
			if d.AcceptedAt == nil {
				changes["accepted_at"] = now
			}
		case StatusArrived:
			if d.ArrivedAt == nil {
				changes["arrived_at"] = now
			}
		case StatusPickedUp:
			if d.PickedUpAt == nil {
				changes["picked_up_at"] = now
			}
		case StatusInTransit:
			if d.InTransitAt == nil {
				changes["in_transit_at"] = now
			}
		case StatusDelivered:
			if d.DeliveredAt == nil {
				changes["delivered_at"] = now
			}
		case StatusFailed:
			if d.FailedAt == nil {
				changes["failed_at"] = now
			}
			changes["issue_reason"] = strings.TrimSpace(in.Reason)
			changes["issue_note"] = strings.TrimSpace(in.Note)
		case StatusReturned:
			if d.ReturnedAt == nil {
				changes["returned_at"] = now
			}
			changes["issue_reason"] = strings.TrimSpace(in.Reason)
			changes["issue_note"] = strings.TrimSpace(in.Note)
		case StatusCancelled:
			if d.CancelledAt == nil {
				changes["cancelled_at"] = now
			}
		}
		if err := tx.Model(&Delivery{}).Where("id=? AND business_id=?", d.ID, businessID).Updates(changes).Error; err != nil {
			return err
		}
		if in.Status == StatusDelivered {
			if err := tx.Table("orders").Where("id=? AND business_id=?", d.OrderID, businessID).Updates(map[string]any{"fulfillment_status": "fulfilled", "order_status": "completed", "updated_at": now}).Error; err != nil {
				return err
			}
		}
		return tx.Create(&DeliveryEvent{DeliveryID: d.ID, BusinessID: businessID, PreviousStatus: prev, NewStatus: in.Status, EventType: "status", ActorType: actorType, ActorID: actor, RiderID: d.RiderID, Note: strings.TrimSpace(in.Note), Reason: strings.TrimSpace(in.Reason)}).Error
	})
	if err != nil {
		return nil, err
	}
	return r.Get(ctx, businessID, deliveryID)
}

func (r *Repository) DeleteRider(ctx context.Context, businessID, riderID, actor uuid.UUID) error {
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var rider struct{ ID uuid.UUID }
		if err := tx.Table("automation_riders").Clauses(clause.Locking{Strength: "UPDATE"}).Where("id=? AND business_id=? AND deleted_at IS NULL", riderID, businessID).Take(&rider).Error; err != nil {
			return err
		}
		var active []Delivery
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("business_id=? AND rider_id=? AND status IN ?", businessID, riderID, []string{StatusAssigned, StatusAccepted, StatusArrived, StatusPickedUp, StatusInTransit}).Find(&active).Error; err != nil {
			return err
		}
		for _, d := range active {
			prev := d.Status
			if err := tx.Model(&Delivery{}).Where("id=?", d.ID).Updates(map[string]any{"status": StatusUnassigned, "rider_id": nil, "assigned_by": nil, "assigned_at": nil, "updated_at": time.Now().UTC()}).Error; err != nil {
				return err
			}
			if err := tx.Create(&DeliveryEvent{DeliveryID: d.ID, BusinessID: businessID, PreviousStatus: prev, NewStatus: StatusUnassigned, EventType: "rider_removed", ActorType: "merchant", ActorID: &actor, RiderID: &riderID, Note: "Rider removed; delivery returned to the unassigned queue."}).Error; err != nil {
				return err
			}
		}
		now := time.Now().UTC()
		if err := tx.Model(&RiderAccessGrant{}).Where("business_id=? AND rider_id=? AND revoked_at IS NULL", businessID, riderID).Update("revoked_at", now).Error; err != nil {
			return err
		}
		if err := tx.Model(&RiderSession{}).Where("business_id=? AND rider_id=? AND revoked_at IS NULL", businessID, riderID).Update("revoked_at", now).Error; err != nil {
			return err
		}
		return tx.Table("automation_riders").Where("id=? AND business_id=? AND deleted_at IS NULL", riderID, businessID).Updates(map[string]any{"deleted_at": now, "is_active": false, "is_available": false, "updated_at": now}).Error
	})
}
