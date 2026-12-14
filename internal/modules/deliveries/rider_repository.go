package deliveries

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	apperrors "github.com/kuipid01/bizup/internal/platform/errors"
)

func hashRiderToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

func newRiderToken() (string, error) {
	buffer := make([]byte, 32)
	if _, err := rand.Read(buffer); err != nil {
		return "", fmt.Errorf("generate rider token: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(buffer), nil
}

// RevokeRiderAccess revokes every outstanding link and session for a rider.
// Rotating a link therefore also signs out devices that used the old link.
func (r *Repository) RevokeRiderAccess(ctx context.Context, businessID, riderID uuid.UUID, now time.Time) error {
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Model(&RiderAccessGrant{}).
			Where("business_id=? AND rider_id=? AND revoked_at IS NULL", businessID, riderID).
			Update("revoked_at", now).Error; err != nil {
			return fmt.Errorf("revoke rider links: %w", err)
		}
		if err := tx.Model(&RiderSession{}).
			Where("business_id=? AND rider_id=? AND revoked_at IS NULL", businessID, riderID).
			Update("revoked_at", now).Error; err != nil {
			return fmt.Errorf("revoke rider sessions: %w", err)
		}
		return nil
	})
}

// riderRecord is one fully resolved rider row to insert.
type riderRecord struct {
	Name               string
	Phone              string
	Email              string
	PhotoURL           string
	VehicleType        string
	VehiclePlate       string
	VehicleDescription string
	ZoneIDs            []string
	Zones              []string
	FeeMinor           int64
	PayoutRule         string
	PayoutFlatMinor    int64
	PayoutPerKMMinor   int64
	Channel            string
	IsActive           bool
	IsAvailable        bool
}

// insertRider writes one rider and returns its id. JSON lists are cast in SQL,
// so the jsonb columns always receive valid JSON.
func (r *Repository) insertRider(ctx context.Context, businessID uuid.UUID, in riderRecord) (uuid.UUID, error) {
	zoneIDs, err := json.Marshal(in.ZoneIDs)
	if err != nil {
		return uuid.Nil, fmt.Errorf("encode rider zones: %w", err)
	}
	zoneNames, err := json.Marshal(in.Zones)
	if err != nil {
		return uuid.Nil, fmt.Errorf("encode rider zone names: %w", err)
	}
	if in.ZoneIDs == nil {
		zoneIDs = []byte("[]")
	}
	if in.Zones == nil {
		zoneNames = []byte("[]")
	}
	// The id is read as text because a driver string does not scan straight into
	// a uuid array.
	var rawID string
	err = r.db.WithContext(ctx).Raw(`INSERT INTO automation_riders
(business_id, name, phone, email, photo_url, vehicle_type, vehicle_plate, vehicle_description,
 zone_ids, zones, fee_minor, payout_rule, payout_flat_minor, payout_per_km_minor, channel, is_active, is_available)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?::jsonb, ?::jsonb, ?, ?, ?, ?, ?, ?, ?)
RETURNING id`,
		businessID, in.Name, in.Phone, in.Email, in.PhotoURL, in.VehicleType, in.VehiclePlate, in.VehicleDescription,
		string(zoneIDs), string(zoneNames), in.FeeMinor, in.PayoutRule, in.PayoutFlatMinor, in.PayoutPerKMMinor,
		in.Channel, in.IsActive, in.IsAvailable).Scan(&rawID).Error
	if err != nil {
		return uuid.Nil, fmt.Errorf("create rider: %w", err)
	}
	id, err := uuid.Parse(strings.TrimSpace(rawID))
	if err != nil {
		return uuid.Nil, fmt.Errorf("read new rider id: %w", err)
	}
	return id, nil
}

// updateRiderFields changes only the fields that were sent.
func (r *Repository) updateRiderFields(ctx context.Context, businessID, riderID uuid.UUID, in RiderUpdate) error {
	sets := []string{"updated_at = now()"}
	args := []any{}
	addText := func(column string, value *string) {
		if value != nil {
			sets = append(sets, column+" = ?")
			args = append(args, strings.TrimSpace(*value))
		}
	}
	addText("name", in.Name)
	addText("phone", in.Phone)
	addText("email", in.Email)
	addText("photo_url", in.PhotoURL)
	addText("vehicle_plate", in.VehiclePlate)
	addText("vehicle_description", in.VehicleDescription)
	addText("payout_rule", in.PayoutRule)
	addText("channel", in.Channel)
	if in.VehicleType != nil {
		vehicle := strings.TrimSpace(*in.VehicleType)
		if vehicle == "" {
			vehicle = "bike"
		}
		sets = append(sets, "vehicle_type = ?")
		args = append(args, vehicle)
	}
	addJSON := func(column string, value *[]string) error {
		if value == nil {
			return nil
		}
		encoded, err := json.Marshal(*value)
		if err != nil {
			return fmt.Errorf("encode %s: %w", column, err)
		}
		sets = append(sets, column+" = ?::jsonb")
		args = append(args, string(encoded))
		return nil
	}
	if err := addJSON("zone_ids", in.ZoneIDs); err != nil {
		return err
	}
	if err := addJSON("zones", in.Zones); err != nil {
		return err
	}
	if in.FeeMinor != nil {
		sets = append(sets, "fee_minor = ?")
		args = append(args, *in.FeeMinor)
	}
	if in.PayoutFlatMinor != nil {
		sets = append(sets, "payout_flat_minor = ?")
		args = append(args, *in.PayoutFlatMinor)
	}
	if in.PayoutPerKMMinor != nil {
		sets = append(sets, "payout_per_km_minor = ?")
		args = append(args, *in.PayoutPerKMMinor)
	}
	if in.IsActive != nil {
		sets = append(sets, "is_active = ?")
		args = append(args, *in.IsActive)
	}
	if in.IsAvailable != nil {
		sets = append(sets, "is_available = ?")
		args = append(args, *in.IsAvailable)
	}
	args = append(args, riderID, businessID)
	res := r.db.WithContext(ctx).Exec("UPDATE automation_riders SET "+strings.Join(sets, ", ")+
		" WHERE id = ? AND business_id = ? AND deleted_at IS NULL", args...)
	if res.Error != nil {
		return fmt.Errorf("update rider: %w", res.Error)
	}
	if res.RowsAffected == 0 {
		return apperrors.NotFound(fmt.Errorf("rider not found"))
	}
	return nil
}

// riderViewByID reads one rider in the same shape as the rider list.
func (r *Repository) riderViewByID(ctx context.Context, businessID, riderID uuid.UUID) (*RiderView, error) {
	var rows []riderListRow
	err := r.db.WithContext(ctx).Table("automation_riders").Select(riderViewSelect).Joins(riderViewJoin).
		Where("automation_riders.business_id = ? AND automation_riders.deleted_at IS NULL AND automation_riders.id = ?", businessID, riderID).
		Group("automation_riders.id").Scan(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("load rider: %w", err)
	}
	if len(rows) == 0 {
		return nil, apperrors.NotFound(fmt.Errorf("rider not found"))
	}
	views := riderViews(rows)
	return &views[0], nil
}

func (r *Repository) CreateRiderAccessGrant(ctx context.Context, grant *RiderAccessGrant) error {
	if err := r.db.WithContext(ctx).Create(grant).Error; err != nil {
		return fmt.Errorf("create rider access link: %w", err)
	}
	return nil
}

func (r *Repository) GetRiderAccessGrantByHash(ctx context.Context, hash string) (*RiderAccessGrant, error) {
	var grant RiderAccessGrant
	err := r.db.WithContext(ctx).Where("token_hash=?", hash).Take(&grant).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("look up rider access link: %w", err)
	}
	return &grant, nil
}

func (r *Repository) TouchRiderAccessGrant(ctx context.Context, grantID uuid.UUID, now time.Time) error {
	return r.db.WithContext(ctx).Model(&RiderAccessGrant{}).Where("id=?", grantID).Update("last_used_at", now).Error
}

func (r *Repository) CreateRiderSession(ctx context.Context, session *RiderSession) error {
	if err := r.db.WithContext(ctx).Create(session).Error; err != nil {
		return fmt.Errorf("create rider session: %w", err)
	}
	return nil
}

func (r *Repository) GetRiderSessionByHash(ctx context.Context, hash string) (*RiderSession, error) {
	var session RiderSession
	err := r.db.WithContext(ctx).Where("token_hash=?", hash).Take(&session).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("look up rider session: %w", err)
	}
	return &session, nil
}

func (r *Repository) RevokeRiderSession(ctx context.Context, sessionID uuid.UUID, now time.Time) error {
	return r.db.WithContext(ctx).Model(&RiderSession{}).Where("id=?", sessionID).Update("revoked_at", now).Error
}

func (r *Repository) TouchRiderSession(ctx context.Context, sessionID uuid.UUID, now time.Time) error {
	return r.db.WithContext(ctx).Model(&RiderSession{}).Where("id=?", sessionID).Update("last_seen_at", now).Error
}

func (r *Repository) SetRiderPhoto(ctx context.Context, businessID, riderID uuid.UUID, photoURL string) error {
	res := r.db.WithContext(ctx).Table("automation_riders").
		Where("id=? AND business_id=? AND deleted_at IS NULL", riderID, businessID).
		Updates(map[string]any{"photo_url": strings.TrimSpace(photoURL), "updated_at": time.Now().UTC()})
	if res.Error != nil {
		return fmt.Errorf("save rider photo: %w", res.Error)
	}
	if res.RowsAffected == 0 {
		return gorm.ErrRecordNotFound
	}
	return nil
}

func (r *Repository) SetRiderProof(ctx context.Context, businessID, riderID, deliveryID uuid.UUID, kind, proofURL, note string) (*Delivery, error) {
	return r.setProof(ctx, businessID, deliveryID, riderID, nil, "rider", kind, proofURL, note)
}

func (r *Repository) SetMerchantProof(ctx context.Context, businessID, deliveryID, actor uuid.UUID, kind, proofURL, note string) (*Delivery, error) {
	return r.setProof(ctx, businessID, deliveryID, uuid.Nil, &actor, "merchant", kind, proofURL, note)
}

func (r *Repository) setProof(ctx context.Context, businessID, deliveryID, riderID uuid.UUID, actor *uuid.UUID, actorType, kind, proofURL, note string) (*Delivery, error) {
	column, timestampColumn, defaultNote, ok := proofField(kind)
	if !ok {
		return nil, errProofKind
	}
	if strings.TrimSpace(proofURL) == "" {
		return nil, errProofRequired
	}
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var d Delivery
		q := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("business_id=? AND id=?", businessID, deliveryID)
		if riderID != uuid.Nil {
			q = q.Where("rider_id=?", riderID)
		}
		if err := q.First(&d).Error; err != nil {
			return err
		}
		if riderID != uuid.Nil && !riderCanTrack(d.Status) {
			return errProofInactive
		}
		if d.Status == StatusCancelled || d.Status == StatusReturned {
			return errProofInactive
		}
		now := time.Now().UTC()
		eventNote := strings.TrimSpace(note)
		if eventNote != "" {
			eventNote = defaultNote + " " + eventNote
		} else {
			eventNote = defaultNote
		}
		if err := tx.Model(&Delivery{}).Where("id=?", d.ID).Updates(map[string]any{
			column: proofURL, timestampColumn: now, "updated_at": now,
		}).Error; err != nil {
			return err
		}
		return tx.Create(&DeliveryEvent{
			DeliveryID: d.ID, BusinessID: businessID, PreviousStatus: d.Status, NewStatus: d.Status,
			EventType: "proof", ActorType: actorType, ActorID: actor, RiderID: d.RiderID, Note: eventNote,
		}).Error
	})
	if err != nil {
		return nil, err
	}
	return r.Get(ctx, businessID, deliveryID)
}

func (r *Repository) GetRiderAccessGrant(ctx context.Context, businessID, riderID, grantID uuid.UUID) (*RiderAccessGrant, error) {
	var grant RiderAccessGrant
	err := r.db.WithContext(ctx).Where("id=? AND business_id=? AND rider_id=?", grantID, businessID, riderID).Take(&grant).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("look up rider access grant: %w", err)
	}
	return &grant, nil
}

func (r *Repository) RiderContext(ctx context.Context, businessID, riderID uuid.UUID) (*RiderProfile, *RiderBusiness, error) {
	var rider RiderProfile
	if err := r.db.WithContext(ctx).Table("automation_riders").
		Select("id, name, phone, email, photo_url, vehicle_type, vehicle_plate, vehicle_description").
		Where("id=? AND business_id=? AND deleted_at IS NULL AND is_active=true", riderID, businessID).
		Take(&rider).Error; err != nil {
		return nil, nil, err
	}
	var business RiderBusiness
	if err := r.db.WithContext(ctx).Table("businesses").
		Select("id, name, currency, country").
		Where("id=? AND status=?", businessID, "active").
		Take(&business).Error; err != nil {
		return nil, nil, err
	}
	return &rider, &business, nil
}

func (r *Repository) RiderDeliveries(ctx context.Context, businessID, riderID uuid.UUID) ([]Delivery, error) {
	var rows []joinedDelivery
	err := r.db.WithContext(ctx).Table("order_deliveries").Joins(deliveryJoins).
		Select(deliverySelect).
		Where("order_deliveries.business_id=? AND order_deliveries.rider_id=?", businessID, riderID).
		Order("CASE WHEN order_deliveries.status IN ('assigned','accepted','arrived','picked_up','in_transit') THEN 0 ELSE 1 END, order_deliveries.updated_at DESC").
		Limit(50).Scan(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("list rider deliveries: %w", err)
	}
	items := make([]Delivery, len(rows))
	for i := range rows {
		items[i] = rows[i].Delivery
		attachView(&items[i], rows[i])
	}
	return items, nil
}

func (r *Repository) UpdateRiderTracking(ctx context.Context, businessID, riderID, deliveryID uuid.UUID, in RiderTrackingInput) (*Delivery, error) {
	if err := validateTracking(in); err != nil {
		return nil, err
	}
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var d Delivery
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("business_id=? AND id=? AND rider_id=?", businessID, deliveryID, riderID).
			First(&d).Error; err != nil {
			return err
		}
		if !riderCanTrack(d.Status) {
			return errTrackingInactive
		}
		now := time.Now().UTC()
		changes := map[string]any{"updated_at": now}
		if in.Latitude != nil && in.Longitude != nil {
			changes["current_latitude"] = *in.Latitude
			changes["current_longitude"] = *in.Longitude
			changes["location_accuracy_m"] = in.AccuracyM
			changes["location_updated_at"] = now
		}
		if in.ETAMinutes != nil {
			changes["eta_minutes"] = *in.ETAMinutes
			changes["eta_updated_at"] = now
		}
		return tx.Model(&Delivery{}).Where("id=?", d.ID).Updates(changes).Error
	})
	if err != nil {
		return nil, err
	}
	return r.Get(ctx, businessID, deliveryID)
}

var (
	errTrackingEmpty       = errors.New("provide a location or an ETA")
	errTrackingCoordinates = errors.New("latitude must be between -90 and 90 and longitude between -180 and 180")
	errTrackingAccuracy    = errors.New("location accuracy is out of range")
	errTrackingETA         = errors.New("ETA must be between 1 and 1440 minutes")
	errTrackingInactive    = errors.New("tracking is only available for active deliveries")
)
