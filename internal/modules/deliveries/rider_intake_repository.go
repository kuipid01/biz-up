package deliveries

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"
)

// riderIntakeRow is the small rider record the chat needs. It never carries
// credentials or the whole automation record.
type riderIntakeRow struct {
	ID          uuid.UUID  `gorm:"column:id"`
	Name        string     `gorm:"column:name"`
	Phone       string     `gorm:"column:phone"`
	IsActive    bool       `gorm:"column:is_active"`
	IsAvailable bool       `gorm:"column:is_available"`
	VerifiedAt  *time.Time `gorm:"column:verified_at"`
}

var nonDigits = regexp.MustCompile(`\D`)

// phoneKey keeps the last ten digits of a number so "+234 803 000 0003" and
// "0803 000 0003" match the same rider.
func phoneKey(phone string) string {
	digits := nonDigits.ReplaceAllString(phone, "")
	if len(digits) > 10 {
		return digits[len(digits)-10:]
	}
	return digits
}

// ridersByPhone returns the rider rows for one phone in one store.
func (r *Repository) ridersByPhone(ctx context.Context, businessID uuid.UUID, phone string) ([]riderIntakeRow, error) {
	key := phoneKey(phone)
	if key == "" {
		return nil, nil
	}
	var rows []riderIntakeRow
	err := r.db.WithContext(ctx).
		Table("automation_riders").
		Select("id, name, phone, is_active, is_available, verified_at").
		Where("business_id = ? AND deleted_at IS NULL AND right(regexp_replace(phone, '[^0-9]', '', 'g'), 10) = ?", businessID, key).
		Order("created_at ASC").
		Scan(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("load riders by phone: %w", err)
	}
	return rows, nil
}

// riderRow returns one rider for the store, or nil when it is missing.
func (r *Repository) riderRow(ctx context.Context, businessID, riderID uuid.UUID) (*riderIntakeRow, error) {
	var row riderIntakeRow
	err := r.db.WithContext(ctx).
		Table("automation_riders").
		Select("id, name, phone, is_active, is_available, verified_at").
		Where("business_id = ? AND id = ? AND deleted_at IS NULL", businessID, riderID).
		Take(&row).Error
	if err != nil {
		return nil, err
	}
	return &row, nil
}

// markRidersVerified records the opt-in for every rider row that uses this
// phone in the store. One tap is enough even when the person works for several
// stores, because every store sends its own invite.
func (r *Repository) markRidersVerified(ctx context.Context, businessID uuid.UUID, phone string, at time.Time) (int64, error) {
	key := phoneKey(phone)
	res := r.db.WithContext(ctx).
		Table("automation_riders").
		Where("business_id = ? AND deleted_at IS NULL AND verified_at IS NULL AND right(regexp_replace(phone, '[^0-9]', '', 'g'), 10) = ?", businessID, key).
		Updates(map[string]any{"verified_at": at, "updated_at": at})
	return res.RowsAffected, res.Error
}

// setRiderAvailabilityByPhone flips availability for the rider rows of one
// phone in one store.
func (r *Repository) setRiderAvailabilityByPhone(ctx context.Context, businessID uuid.UUID, phone string, available bool, at time.Time) (int64, error) {
	key := phoneKey(phone)
	res := r.db.WithContext(ctx).
		Table("automation_riders").
		Where("business_id = ? AND deleted_at IS NULL AND right(regexp_replace(phone, '[^0-9]', '', 'g'), 10) = ?", businessID, key).
		Updates(map[string]any{"is_available": available, "updated_at": at})
	return res.RowsAffected, res.Error
}

// markRiderVerifiedByID records a manual acceptance for one rider row. The
// store owner uses it when the rider agreed directly, so no WhatsApp tap is
// needed. It also marks the rider available, because accepting by hand means
// the rider is ready to take jobs now.
func (r *Repository) markRiderVerifiedByID(ctx context.Context, businessID, riderID uuid.UUID, at time.Time) (int64, error) {
	res := r.db.WithContext(ctx).
		Table("automation_riders").
		Where("business_id = ? AND id = ? AND deleted_at IS NULL AND verified_at IS NULL", businessID, riderID).
		Updates(map[string]any{"verified_at": at, "is_available": true, "updated_at": at})
	return res.RowsAffected, res.Error
}

// markVerificationSent records when the opt-in message was sent, so the store
// screen can show "Invite sent" instead of asking again.
func (r *Repository) markVerificationSent(ctx context.Context, businessID, riderID uuid.UUID, at time.Time) error {
	return r.db.WithContext(ctx).
		Table("automation_riders").
		Where("business_id = ? AND id = ?", businessID, riderID).
		Update("verification_sent_at", at).Error
}

// businessDisplayName is the name the rider sees in the invite.
func (r *Repository) businessDisplayName(ctx context.Context, businessID uuid.UUID) (string, error) {
	var name string
	err := r.db.WithContext(ctx).Table("businesses").Select("name").Where("id = ?", businessID).Scan(&name).Error
	return strings.TrimSpace(name), err
}
