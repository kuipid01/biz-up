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

// WorkspaceMembership returns the business and this user's membership even when
// the membership is inactive. The service decides whether that is a 404 or a
// 403 so an invited/removed member gets a useful state.
func (repository *Repository) WorkspaceMembership(
	ctx context.Context,
	userID, businessID uuid.UUID,
) (*models.Business, *models.BusinessMember, error) {
	var business models.Business
	err := repository.db.WithContext(ctx).Where("id = ?", businessID).First(&business).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, fmt.Errorf("load workspace: %w", err)
	}
	var member models.BusinessMember
	err = repository.db.WithContext(ctx).
		Where("business_id = ? AND user_id = ?", businessID, userID).
		First(&member).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return &business, nil, nil
	}
	if err != nil {
		return nil, nil, fmt.Errorf("load membership: %w", err)
	}
	return &business, &member, nil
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

// MemberUserIDs lists every user with a membership row in the business so the
// service can clear cached memberships when the business is deleted.
func (repository *Repository) MemberUserIDs(
	ctx context.Context,
	businessID uuid.UUID,
) ([]uuid.UUID, error) {
	var ids []uuid.UUID
	err := repository.db.WithContext(ctx).
		Model(&models.BusinessMember{}).
		Where("business_id = ?", businessID).
		Pluck("user_id", &ids).Error
	if err != nil {
		return nil, fmt.Errorf("list business member users: %w", err)
	}
	return ids, nil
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
