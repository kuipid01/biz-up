package repository

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/kuipid01/bizup/internal/database/models"
)

var ErrInvalidSession = errors.New("invalid or expired session")

type Repository struct {
	db *gorm.DB
}

func New(db *gorm.DB) *Repository {
	return &Repository{db: db}
}

func (repository *Repository) Create(ctx context.Context, session *models.AuthSession) error {
	if err := repository.db.WithContext(ctx).Create(session).Error; err != nil {
		return fmt.Errorf("create auth session: %w", err)
	}
	return nil
}

func (repository *Repository) Rotate(
	ctx context.Context,
	oldHash, newHash string,
	expiresAt time.Time,
) (*models.AuthSession, error) {
	var session models.AuthSession
	err := repository.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("refresh_token_hash = ? AND revoked_at IS NULL AND expires_at > ?", oldHash, time.Now()).
			First(&session).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrInvalidSession
			}
			return fmt.Errorf("find refresh session: %w", err)
		}

		result := tx.Model(&models.AuthSession{}).
			Where("id = ? AND refresh_token_hash = ? AND revoked_at IS NULL", session.ID, oldHash).
			Updates(map[string]any{
				"refresh_token_hash": newHash,
				"expires_at":         expiresAt,
				"updated_at":         time.Now(),
			})
		if result.Error != nil {
			return fmt.Errorf("rotate refresh session: %w", result.Error)
		}
		if result.RowsAffected != 1 {
			return ErrInvalidSession
		}

		session.RefreshTokenHash = newHash
		session.ExpiresAt = expiresAt
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &session, nil
}

func (repository *Repository) Revoke(ctx context.Context, refreshHash string) error {
	now := time.Now()
	if err := repository.db.WithContext(ctx).Model(&models.AuthSession{}).
		Where("refresh_token_hash = ? AND revoked_at IS NULL", refreshHash).
		Update("revoked_at", now).Error; err != nil {
		return fmt.Errorf("revoke auth session: %w", err)
	}
	return nil
}

func (repository *Repository) Active(ctx context.Context, sessionID, userID uuid.UUID) (bool, error) {
	var count int64
	if err := repository.db.WithContext(ctx).Model(&models.AuthSession{}).
		Where("id = ? AND user_id = ? AND revoked_at IS NULL AND expires_at > ?",
			sessionID, userID, time.Now()).
		Count(&count).Error; err != nil {
		return false, fmt.Errorf("check active auth session: %w", err)
	}
	return count == 1, nil
}
