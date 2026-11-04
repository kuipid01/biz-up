package repository

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"github.com/kuipid01/bizup/internal/database/models"
	apperrors "github.com/kuipid01/bizup/internal/platform/errors"
)

type Repository struct {
	db *gorm.DB
}

func New(db *gorm.DB) *Repository {
	return &Repository{db: db}
}

func (repository *Repository) ActiveMembership(
	ctx context.Context,
	userID, businessID uuid.UUID,
) (bool, error) {
	var count int64
	err := repository.db.WithContext(ctx).
		Model(&models.BusinessMember{}).
		Joins("JOIN businesses ON businesses.id = business_members.business_id AND businesses.deleted_at IS NULL").
		Where(
			"business_members.user_id = ? AND business_members.business_id = ? "+
				"AND business_members.status = ? AND business_members.joined_at IS NOT NULL "+
				"AND businesses.status = ?",
			userID,
			businessID,
			models.MembershipStatusActive,
			models.BusinessStatusActive,
		).
		Count(&count).Error
	if err != nil {
		return false, fmt.Errorf("check business membership: %w", err)
	}
	return count != 0, nil
}

func (repository *Repository) ByIDForUser(
	ctx context.Context,
	userID, businessID uuid.UUID,
) (*models.Business, error) {
	var business models.Business
	err := repository.db.WithContext(ctx).
		Joins("JOIN business_members ON business_members.business_id = businesses.id").
		Where(
			"businesses.id = ? AND businesses.status = ? "+
				"AND business_members.user_id = ? AND business_members.status = ? "+
				"AND business_members.joined_at IS NOT NULL",
			businessID,
			models.BusinessStatusActive,
			userID,
			models.MembershipStatusActive,
		).
		First(&business).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, apperrors.NotFound(fmt.Errorf("business not found"))
		}
		return nil, fmt.Errorf("find business for member: %w", err)
	}
	return &business, nil
}

// CreateOwned persists a business, its default hard pricing limits, and the
// creator's active owner membership as one unit.
func (repository *Repository) CreateOwned(
	ctx context.Context,
	ownerID uuid.UUID,
	business *models.Business,
) error {
	return repository.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(business).Error; err != nil {
			return fmt.Errorf("create business: %w", err)
		}
		basePricingPolicy := models.BusinessPricingPolicy{
			BusinessID:         business.ID,
			Version:            1,
			Currency:           business.Currency,
			MinAmountMinor:     0,
			MaxAmountMinor:     int64(^uint64(0) >> 1),
			MaxDiscountBPS:     0,
			NegotiationEnabled: false,
			EffectiveFrom:      time.Now().UTC(),
		}
		if err := tx.Create(&basePricingPolicy).Error; err != nil {
			return fmt.Errorf("create default business pricing guardrails: %w", err)
		}
		now := time.Now()
		member := models.BusinessMember{
			UserID:     ownerID,
			BusinessID: business.ID,
			Role:       models.BusinessRoleOwner,
			Status:     models.MembershipStatusActive,
			JoinedAt:   &now,
		}
		if err := tx.Create(&member).Error; err != nil {
			return fmt.Errorf("create business owner membership: %w", err)
		}
		return nil
	})
}

func (repository *Repository) AddMember(
	ctx context.Context,
	member *models.BusinessMember,
) error {
	member.Role = models.BusinessRole(strings.ToLower(strings.TrimSpace(string(member.Role))))
	if err := repository.db.WithContext(ctx).Create(member).Error; err != nil {
		if errors.Is(err, gorm.ErrDuplicatedKey) {
			return apperrors.Conflict(fmt.Errorf("user is already a business member"))
		}
		return fmt.Errorf("add business member: %w", err)
	}
	return nil
}
