package repository

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/kuipid01/bizup/internal/database/models"
	apperrors "github.com/kuipid01/bizup/internal/platform/errors"
)

type Repository struct {
	db *gorm.DB
}

func New(db *gorm.DB) *Repository {
	return &Repository{db: db}
}

func (repository *Repository) ByID(ctx context.Context, id uuid.UUID) (*models.User, error) {
	var user models.User
	if err := repository.db.WithContext(ctx).First(&user, "id = ?", id).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, apperrors.NotFound(fmt.Errorf("user not found"))
		}
		return nil, fmt.Errorf("find user by ID: %w", err)
	}
	return &user, nil
}

func (repository *Repository) ByEmail(ctx context.Context, email string) (*models.User, error) {
	var user models.User
	email = strings.ToLower(strings.TrimSpace(email))
	if err := repository.db.WithContext(ctx).First(&user, "email = ?", email).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, apperrors.NotFound(fmt.Errorf("user not found"))
		}
		return nil, fmt.Errorf("find user by email: %w", err)
	}
	return &user, nil
}

func (repository *Repository) EmailExists(ctx context.Context, email string) (bool, error) {
	var count int64
	err := repository.db.WithContext(ctx).
		Model(&models.User{}).
		Where("email = ?", strings.ToLower(strings.TrimSpace(email))).
		Count(&count).Error
	if err != nil {
		return false, fmt.Errorf("check user email: %w", err)
	}
	return count > 0, nil
}

func (repository *Repository) Create(ctx context.Context, user *models.User) error {
	user.Email = strings.ToLower(strings.TrimSpace(user.Email))
	if err := repository.db.WithContext(ctx).Create(user).Error; err != nil {
		if errors.Is(err, gorm.ErrDuplicatedKey) {
			return apperrors.Conflict(fmt.Errorf("email already registered"))
		}
		return fmt.Errorf("create user: %w", err)
	}
	return nil
}

// ClaimStub completes an invited placeholder account. The WHERE guard makes
// two people racing to claim the same address resolve to one winner.
func (repository *Repository) ClaimStub(
	ctx context.Context,
	id uuid.UUID,
	passwordHash, firstName, lastName string,
) (*models.User, error) {
	now := time.Now().UTC()
	result := repository.db.WithContext(ctx).Model(&models.User{}).
		Where("id = ? AND password_hash IS NULL AND google_subject IS NULL AND deleted_at IS NULL", id).
		Updates(map[string]any{
			"password_hash": passwordHash,
			"first_name":    strings.TrimSpace(firstName),
			"last_name":     strings.TrimSpace(lastName),
			"updated_at":    now,
		})
	if result.Error != nil {
		return nil, fmt.Errorf("claim invited account: %w", result.Error)
	}
	if result.RowsAffected == 0 {
		return nil, apperrors.Conflict(fmt.Errorf("email already registered"))
	}
	return repository.ByID(ctx, id)
}

func (repository *Repository) UpdateProfile(
	ctx context.Context,
	id uuid.UUID,
	firstName, lastName, phone string,
) (*models.User, error) {
	user, err := repository.ByID(ctx, id)
	if err != nil {
		return nil, err
	}
	user.FirstName = strings.TrimSpace(firstName)
	user.LastName = strings.TrimSpace(lastName)
	user.Phone = strings.TrimSpace(phone)
	if err := repository.db.WithContext(ctx).Save(user).Error; err != nil {
		return nil, fmt.Errorf("update user profile: %w", err)
	}
	return user, nil
}

func (repository *Repository) FindOrCreateGoogle(
	ctx context.Context,
	email, subject, firstName, lastName string,
) (*models.User, error) {
	email = strings.ToLower(strings.TrimSpace(email))
	subject = strings.TrimSpace(subject)
	var user models.User
	err := repository.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("google_subject = ?", subject).
			First(&user).Error; err == nil {
			return nil
		} else if !errors.Is(err, gorm.ErrRecordNotFound) {
			return fmt.Errorf("find Google account: %w", err)
		}

		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("email = ?", email).
			First(&user).Error; err == nil {
			if user.GoogleSubject != nil && *user.GoogleSubject != subject {
				return apperrors.Conflict(fmt.Errorf("email is linked to another Google account"))
			}
			now := time.Now()
			user.GoogleSubject = &subject
			if user.EmailVerifiedAt == nil {
				user.EmailVerifiedAt = &now
			}
			if user.FirstName == "" {
				user.FirstName = strings.TrimSpace(firstName)
			}
			if user.LastName == "" {
				user.LastName = strings.TrimSpace(lastName)
			}
			if err := tx.Save(&user).Error; err != nil {
				return fmt.Errorf("link Google account: %w", err)
			}
			return nil
		} else if !errors.Is(err, gorm.ErrRecordNotFound) {
			return fmt.Errorf("find user for Google account: %w", err)
		}

		var deleted models.User
		if err := tx.Unscoped().Where("email = ?", email).First(&deleted).Error; err == nil {
			return apperrors.Conflict(fmt.Errorf("email belongs to a deleted account"))
		} else if !errors.Is(err, gorm.ErrRecordNotFound) {
			return fmt.Errorf("check deleted Google account: %w", err)
		}

		now := time.Now()
		user = models.User{
			FirstName:       strings.TrimSpace(firstName),
			LastName:        strings.TrimSpace(lastName),
			Email:           email,
			GoogleSubject:   &subject,
			EmailVerifiedAt: &now,
		}
		if user.FirstName == "" {
			user.FirstName = email
		}
		if err := tx.Create(&user).Error; err != nil {
			if errors.Is(err, gorm.ErrDuplicatedKey) {
				return apperrors.Conflict(fmt.Errorf("Google account is already registered"))
			}
			return fmt.Errorf("create Google account: %w", err)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &user, nil
}

func (repository *Repository) GetUserFromBusinessId(
	ctx context.Context,
	businessID uuid.UUID,
) (*models.User, error) {
	var user models.User

	err := repository.db.WithContext(ctx).
		Model(&models.User{}).
		Joins(`
            JOIN business_members
                ON business_members.user_id = users.id
        `).
		Where(
			"business_members.business_id = ?",
			businessID,
		).
		Where(
			"business_members.role = ?",
			models.BusinessRoleOwner,
		).
		Where(
			"business_members.status = ?",
			models.MembershipStatusActive,
		).
		First(&user).Error

	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, apperrors.NotFound(
				fmt.Errorf("business owner not found"),
			)
		}

		return nil, fmt.Errorf(
			"find business owner by business ID: %w",
			err,
		)
	}

	return &user, nil
}
