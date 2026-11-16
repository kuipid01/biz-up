package repository

import (
	"context"
	"encoding/json"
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

// MemberAccess returns the active member's role and explicit permissions so
// route middleware can enforce the access configured for that person.
func (repository *Repository) MemberAccess(
	ctx context.Context,
	userID, businessID uuid.UUID,
) (models.BusinessRole, []string, error) {
	var member models.BusinessMember
	err := repository.db.WithContext(ctx).
		Joins("JOIN businesses ON businesses.id = business_members.business_id AND businesses.deleted_at IS NULL").
		Where(
			"business_members.user_id = ? AND business_members.business_id = ? "+
				"AND business_members.status = ? AND business_members.joined_at IS NOT NULL "+
				"AND businesses.status = ?",
			userID, businessID, models.MembershipStatusActive, models.BusinessStatusActive,
		).
		First(&member).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return "", nil, apperrors.NotFound(fmt.Errorf("business not found"))
		}
		return "", nil, fmt.Errorf("load business member access: %w", err)
	}
	var permissions []string
	if len(member.Permissions) > 0 {
		_ = json.Unmarshal(member.Permissions, &permissions)
	}
	return member.Role, permissions, nil
}

func (repository *Repository) CanManage(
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
				"AND business_members.role IN ? AND businesses.status = ?",
			userID,
			businessID,
			models.MembershipStatusActive,
			[]models.BusinessRole{models.BusinessRoleOwner, models.BusinessRoleAdmin},
			models.BusinessStatusActive,
		).
		Count(&count).Error
	if err != nil {
		return false, fmt.Errorf("check business admin membership: %w", err)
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

func (repository *Repository) ListForUser(
	ctx context.Context,
	userID uuid.UUID,
) ([]models.Business, error) {
	var businesses []models.Business
	err := repository.db.WithContext(ctx).
		Model(&models.Business{}).
		Joins("JOIN business_members ON business_members.business_id = businesses.id").
		Where(
			"businesses.status = ? AND business_members.user_id = ? "+
				"AND business_members.status = ? AND business_members.joined_at IS NOT NULL",
			models.BusinessStatusActive,
			userID,
			models.MembershipStatusActive,
		).
		Order("businesses.created_at ASC, businesses.id ASC").
		Find(&businesses).Error
	if err != nil {
		return nil, fmt.Errorf("find businesses for member: %w", err)
	}
	return businesses, nil
}

func (repository *Repository) UpdateBusiness(
	ctx context.Context,
	businessID uuid.UUID,
	updates map[string]any,
) (*models.Business, error) {
	result := repository.db.WithContext(ctx).
		Model(&models.Business{}).
		Where("id = ?", businessID).
		Updates(updates)
	if result.Error != nil {
		return nil, fmt.Errorf("update business fields: %w", result.Error)
	}
	if result.RowsAffected == 0 {
		return nil, apperrors.NotFound(fmt.Errorf("business not found"))
	}
	var business models.Business
	if err := repository.db.WithContext(ctx).First(&business, "id = ?", businessID).Error; err != nil {
		return nil, fmt.Errorf("reload updated business: %w", err)
	}
	return &business, nil
}

func (repository *Repository) DeleteBusiness(ctx context.Context, businessID uuid.UUID) error {
	result := repository.db.WithContext(ctx).Delete(&models.Business{}, "id = ?", businessID)
	if result.Error != nil {
		return fmt.Errorf("soft-delete business: %w", result.Error)
	}
	if result.RowsAffected == 0 {
		return apperrors.NotFound(fmt.Errorf("business not found"))
	}
	return nil
}

func (repository *Repository) CountOwned(ctx context.Context, userID uuid.UUID) (int64, error) {
	var count int64
	err := repository.db.WithContext(ctx).
		Model(&models.BusinessMember{}).
		Joins("JOIN businesses ON businesses.id = business_members.business_id AND businesses.deleted_at IS NULL").
		Where(
			"business_members.user_id = ? AND business_members.role = ? "+
				"AND business_members.status = ? AND business_members.joined_at IS NOT NULL "+
				"AND businesses.status = ?",
			userID,
			models.BusinessRoleOwner,
			models.MembershipStatusActive,
			models.BusinessStatusActive,
		).
		Count(&count).Error
	if err != nil {
		return 0, fmt.Errorf("count owned workspaces: %w", err)
	}
	return count, nil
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
