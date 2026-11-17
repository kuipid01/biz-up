package repository

import (
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/kuipid01/bizup/internal/database/models"
)

var ErrInvalidSession = errors.New("invalid or expired session")
var ErrInvalidEmailChallenge = errors.New("invalid or expired email challenge")
var ErrChallengeRateLimited = errors.New("email challenge was recently sent")

const maxEmailChallengeAttempts = 5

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

func (repository *Repository) CreateEmailChallenge(
	ctx context.Context,
	challenge *models.AuthEmailChallenge,
) error {
	now := challenge.CreatedAt
	if now.IsZero() {
		now = time.Now()
	}
	challenge.CreatedAt = now
	challenge.UpdatedAt = now

	err := repository.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var existing models.AuthEmailChallenge
		err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("user_id = ? AND purpose = ?", challenge.UserID, challenge.Purpose).
			First(&existing).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			if err := tx.Create(challenge).Error; err != nil {
				return fmt.Errorf("create email challenge: %w", err)
			}
			return nil
		}
		if err != nil {
			return fmt.Errorf("find existing email challenge: %w", err)
		}
		if existing.ConsumedAt == nil && now.Sub(existing.CreatedAt) < time.Minute {
			return ErrChallengeRateLimited
		}

		existing.CodeHash = challenge.CodeHash
		existing.ExpiresAt = challenge.ExpiresAt
		existing.Attempts = 0
		existing.ConsumedAt = nil
		existing.CreatedAt = now
		existing.UpdatedAt = now
		if err := tx.Save(&existing).Error; err != nil {
			return fmt.Errorf("replace email challenge: %w", err)
		}
		return nil
	})
	if err != nil {
		return err
	}
	return nil
}

func (repository *Repository) VerifyEmail(
	ctx context.Context,
	userID uuid.UUID,
	codeHash string,
	now time.Time,
) error {
	return repository.completeEmailChallenge(ctx, userID, "verify_email", codeHash, now,
		func(tx *gorm.DB) error {
			result := tx.Model(&models.User{}).
				Where("id = ?", userID).
				Updates(map[string]any{
					"email_verified_at": now,
					"updated_at":        now,
				})
			if result.Error != nil {
				return fmt.Errorf("verify user email: %w", result.Error)
			}
			if result.RowsAffected != 1 {
				return gorm.ErrRecordNotFound
			}
			return nil
		},
	)
}

func (repository *Repository) ValidateEmailChallenge(
	ctx context.Context,
	userID uuid.UUID,
	purpose, codeHash string,
	now time.Time,
) error {
	var challengeErr error
	err := repository.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var challenge models.AuthEmailChallenge
		err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("user_id = ? AND purpose = ?", userID, purpose).
			First(&challenge).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			challengeErr = ErrInvalidEmailChallenge
			return nil
		}
		if err != nil {
			return fmt.Errorf("find email challenge: %w", err)
		}
		if challenge.ConsumedAt != nil || !challenge.ExpiresAt.After(now) ||
			challenge.Attempts >= maxEmailChallengeAttempts {
			challengeErr = ErrInvalidEmailChallenge
			return nil
		}
		if subtle.ConstantTimeCompare([]byte(challenge.CodeHash), []byte(codeHash)) != 1 {
			challenge.Attempts++
			if err := tx.Model(&challenge).Updates(map[string]any{
				"attempts":   challenge.Attempts,
				"updated_at": now,
			}).Error; err != nil {
				return fmt.Errorf("record email challenge attempt: %w", err)
			}
			challengeErr = ErrInvalidEmailChallenge
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("validate email challenge: %w", err)
	}
	return challengeErr
}

func (repository *Repository) ResetPassword(
	ctx context.Context,
	userID uuid.UUID,
	codeHash, passwordHash string,
	now time.Time,
) error {
	return repository.completeEmailChallenge(ctx, userID, "reset_password", codeHash, now,
		func(tx *gorm.DB) error {
			if err := updatePassword(tx, userID, passwordHash, now); err != nil {
				return err
			}
			// Proving control of the reset code also proves the email address,
			// which is how invited placeholder accounts finish setting up.
			if err := tx.Model(&models.User{}).Where("id = ? AND email_verified_at IS NULL", userID).
				Updates(map[string]any{"email_verified_at": now, "updated_at": now}).Error; err != nil {
				return fmt.Errorf("verify email after password reset: %w", err)
			}
			return revokeUserSessions(tx, userID, now)
		},
	)
}

func (repository *Repository) ChangePasswordAndRevokeSessions(
	ctx context.Context,
	userID uuid.UUID,
	passwordHash string,
	now time.Time,
) error {
	return repository.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := updatePassword(tx, userID, passwordHash, now); err != nil {
			return err
		}
		if err := revokeUserSessions(tx, userID, now); err != nil {
			return err
		}
		return nil
	})
}

func (repository *Repository) completeEmailChallenge(
	ctx context.Context,
	userID uuid.UUID,
	purpose, codeHash string,
	now time.Time,
	complete func(*gorm.DB) error,
) error {
	var challengeErr error
	err := repository.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var challenge models.AuthEmailChallenge
		err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("user_id = ? AND purpose = ?", userID, purpose).
			First(&challenge).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			challengeErr = ErrInvalidEmailChallenge
			return nil
		}
		if err != nil {
			return fmt.Errorf("find email challenge: %w", err)
		}
		if challenge.ConsumedAt != nil || !challenge.ExpiresAt.After(now) {
			challengeErr = ErrInvalidEmailChallenge
			return nil
		}
		if challenge.Attempts >= maxEmailChallengeAttempts {
			challengeErr = ErrInvalidEmailChallenge
			return nil
		}
		if subtle.ConstantTimeCompare([]byte(challenge.CodeHash), []byte(codeHash)) != 1 {
			challenge.Attempts++
			if err := tx.Model(&challenge).Updates(map[string]any{
				"attempts":   challenge.Attempts,
				"updated_at": now,
			}).Error; err != nil {
				return fmt.Errorf("record email challenge attempt: %w", err)
			}
			challengeErr = ErrInvalidEmailChallenge
			return nil
		}
		if err := complete(tx); err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				challengeErr = ErrInvalidEmailChallenge
				return nil
			}
			return err
		}
		result := tx.Model(&challenge).Updates(map[string]any{
			"consumed_at": now,
			"updated_at":  now,
		})
		if result.Error != nil {
			return fmt.Errorf("consume email challenge: %w", result.Error)
		}
		if result.RowsAffected != 1 {
			return ErrInvalidEmailChallenge
		}
		return nil
	})
	if err != nil {
		if errors.Is(err, ErrInvalidEmailChallenge) {
			return err
		}
		return fmt.Errorf("complete email challenge: %w", err)
	}
	return challengeErr
}

func updatePassword(tx *gorm.DB, userID uuid.UUID, passwordHash string, now time.Time) error {
	result := tx.Model(&models.User{}).
		Where("id = ?", userID).
		Updates(map[string]any{
			"password_hash": passwordHash,
			"updated_at":    now,
		})
	if result.Error != nil {
		return fmt.Errorf("update user password: %w", result.Error)
	}
	if result.RowsAffected != 1 {
		return gorm.ErrRecordNotFound
	}
	return nil
}

func revokeUserSessions(tx *gorm.DB, userID uuid.UUID, now time.Time) error {
	if err := tx.Model(&models.AuthSession{}).
		Where("user_id = ? AND revoked_at IS NULL", userID).
		Update("revoked_at", now).Error; err != nil {
		return fmt.Errorf("revoke user sessions: %w", err)
	}
	return nil
}
