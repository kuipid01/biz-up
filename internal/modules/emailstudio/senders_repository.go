package emailstudio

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

// ─── Sender addresses ────────────────────────────────────────────────────────

func (r *Repository) ListSenderAddresses(ctx context.Context, businessID uuid.UUID) ([]SenderAddress, error) {
	var rows []SenderAddress
	if err := r.db.WithContext(ctx).
		Where("business_id = ?", businessID).
		Order("created_at ASC").Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("list email senders: %w", err)
	}
	return rows, nil
}

func (r *Repository) GetSenderAddress(ctx context.Context, businessID, senderID uuid.UUID) (*SenderAddress, error) {
	var row SenderAddress
	err := r.db.WithContext(ctx).
		Where("business_id = ? AND id = ?", businessID, senderID).First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, apperrors.NotFound(fmt.Errorf("sending address not found"))
	}
	if err != nil {
		return nil, fmt.Errorf("get email sender: %w", err)
	}
	return &row, nil
}

// SenderAddressByEmail returns nil (no error) when nothing matches, because a
// free address is the normal case and callers use this as a pre-check.
func (r *Repository) SenderAddressByEmail(ctx context.Context, address string) (*SenderAddress, error) {
	var row SenderAddress
	err := r.db.WithContext(ctx).Where("LOWER(email) = ?", address).First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("check email sender: %w", err)
	}
	return &row, nil
}

func (r *Repository) CreateSenderAddress(ctx context.Context, row *SenderAddress) error {
	if err := r.db.WithContext(ctx).Create(row).Error; err != nil {
		return fmt.Errorf("create email sender: %w", err)
	}
	return nil
}

func (r *Repository) SaveSenderAddress(ctx context.Context, row *SenderAddress) error {
	row.UpdatedAt = time.Now().UTC()
	if err := r.db.WithContext(ctx).Save(row).Error; err != nil {
		return fmt.Errorf("save email sender: %w", err)
	}
	return nil
}

func (r *Repository) DeleteSenderAddress(ctx context.Context, businessID, senderID uuid.UUID) error {
	result := r.db.WithContext(ctx).
		Where("business_id = ? AND id = ?", businessID, senderID).
		Delete(&SenderAddress{})
	if result.Error != nil {
		return fmt.Errorf("delete email sender: %w", result.Error)
	}
	if result.RowsAffected == 0 {
		return apperrors.NotFound(fmt.Errorf("sending address not found"))
	}
	return nil
}

func (r *Repository) CountSenderAddresses(ctx context.Context, businessID uuid.UUID) (int64, error) {
	var count int64
	if err := r.db.WithContext(ctx).Model(&SenderAddress{}).
		Where("business_id = ?", businessID).Count(&count).Error; err != nil {
		return 0, fmt.Errorf("count email senders: %w", err)
	}
	return count, nil
}

// DefaultSenderAddress is the merchant's chosen sender. It only ever returns a
// verified address: a pending one would make the provider reject the send.
func (r *Repository) DefaultSenderAddress(ctx context.Context, businessID uuid.UUID) (*SenderAddress, error) {
	var row SenderAddress
	err := r.db.WithContext(ctx).
		Where("business_id = ? AND is_default = TRUE AND status = ?", businessID, "verified").
		First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("get default email sender: %w", err)
	}
	return &row, nil
}

// SetDefaultSenderAddress clears the current default and sets the new one in
// one transaction, so the partial unique index can never see two defaults. A
// nil id means "use the platform address".
func (r *Repository) SetDefaultSenderAddress(ctx context.Context, businessID uuid.UUID, senderID *uuid.UUID) error {
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Model(&SenderAddress{}).
			Where("business_id = ? AND is_default", businessID).
			Update("is_default", false).Error; err != nil {
			return err
		}
		if senderID == nil {
			return nil
		}
		return tx.Model(&SenderAddress{}).
			Where("business_id = ? AND id = ?", businessID, *senderID).
			Update("is_default", true).Error
	})
	if err != nil {
		return fmt.Errorf("set default email sender: %w", err)
	}
	return nil
}

// ─── Sender domains ──────────────────────────────────────────────────────────

func (r *Repository) ListSenderDomains(ctx context.Context, businessID uuid.UUID) ([]SenderDomain, error) {
	var rows []SenderDomain
	if err := r.db.WithContext(ctx).
		Where("business_id = ?", businessID).
		Order("created_at ASC").Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("list email domains: %w", err)
	}
	return rows, nil
}

func (r *Repository) GetSenderDomain(ctx context.Context, businessID uuid.UUID, domain string) (*SenderDomain, error) {
	var row SenderDomain
	err := r.db.WithContext(ctx).
		Where("business_id = ? AND LOWER(domain) = ?", businessID, domain).First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, apperrors.NotFound(fmt.Errorf("sending domain not found"))
	}
	if err != nil {
		return nil, fmt.Errorf("get email domain: %w", err)
	}
	return &row, nil
}

// DeleteOtherSenderDomainClaims drops provisional claims after the claim that
// owns the domain goes away, so no business keeps a claim on a provider domain
// that no longer exists.
func (r *Repository) DeleteOtherSenderDomainClaims(ctx context.Context, domain string, keepID uuid.UUID, at time.Time) error {
	if err := r.db.WithContext(ctx).Model(&SenderDomain{}).
		Where("LOWER(domain) = ? AND id <> ? AND deleted_at IS NULL", domain, keepID).
		Update("deleted_at", at).Error; err != nil {
		return fmt.Errorf("delete email domain claims: %w", err)
	}
	return nil
}

// SenderDomainsByDomain returns every live claim on a domain, across
// businesses. More than one business may hold a pending claim; at most one may
// hold the authenticated one.
func (r *Repository) SenderDomainsByDomain(ctx context.Context, domain string) ([]SenderDomain, error) {
	var rows []SenderDomain
	if err := r.db.WithContext(ctx).
		Where("LOWER(domain) = ?", domain).
		Order("created_at ASC").Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("list email domain claims: %w", err)
	}
	return rows, nil
}

// AuthenticatedSenderDomainOwner returns the single business that has proven
// control of the domain, or nil when nobody has yet.
func (r *Repository) AuthenticatedSenderDomainOwner(ctx context.Context, domain string) (*SenderDomain, error) {
	var row SenderDomain
	err := r.db.WithContext(ctx).
		Where("LOWER(domain) = ? AND status = ?", domain, "authenticated").First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("get authenticated email domain: %w", err)
	}
	return &row, nil
}

// AuthenticateSenderDomainClaim makes this claim the verified owner and drops
// the provisional claims other businesses made. Those were never verified, so
// nothing real is taken from them; their sender addresses keep working once
// the provider has confirmed those addresses.
func (r *Repository) AuthenticateSenderDomainClaim(ctx context.Context, claimID uuid.UUID, domain string, records models.JSONB, checkedAt time.Time) error {
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// Only provisional claims are dropped. An authenticated row is never
		// deleted here: if one exists the unique index rejects this update and
		// the caller is told another store already owns the domain.
		if err := tx.Model(&SenderDomain{}).
			Where("LOWER(domain) = ? AND id <> ? AND status <> ? AND deleted_at IS NULL", domain, claimID, "authenticated").
			Update("deleted_at", checkedAt).Error; err != nil {
			return err
		}
		return tx.Model(&SenderDomain{}).
			Where("id = ?", claimID).
			Updates(map[string]any{
				"status": "authenticated", "dns_records": records,
				"challenge_verified": true, "provider_authenticated": true,
				"last_checked_at": checkedAt, "updated_at": checkedAt,
			}).Error
	})
	if err != nil {
		// Two stores can verify at almost the same moment; the index picks one
		// winner and the loser is told plainly instead of getting a 500.
		if strings.Contains(err.Error(), "uq_email_sender_domains_authenticated") {
			return apperrors.Conflict(fmt.Errorf("%s has already been authenticated by another store", domain))
		}
		return fmt.Errorf("authenticate email domain claim: %w", err)
	}
	return nil
}

func (r *Repository) CreateSenderDomain(ctx context.Context, row *SenderDomain) error {
	if err := r.db.WithContext(ctx).Create(row).Error; err != nil {
		return fmt.Errorf("create email domain: %w", err)
	}
	return nil
}

func (r *Repository) SaveSenderDomain(ctx context.Context, row *SenderDomain) error {
	row.UpdatedAt = time.Now().UTC()
	if err := r.db.WithContext(ctx).Save(row).Error; err != nil {
		return fmt.Errorf("save email domain: %w", err)
	}
	return nil
}

func (r *Repository) DeleteSenderDomain(ctx context.Context, businessID uuid.UUID, domain string) error {
	result := r.db.WithContext(ctx).
		Where("business_id = ? AND LOWER(domain) = ?", businessID, domain).
		Delete(&SenderDomain{})
	if result.Error != nil {
		return fmt.Errorf("delete email domain: %w", result.Error)
	}
	if result.RowsAffected == 0 {
		return apperrors.NotFound(fmt.Errorf("sending domain not found"))
	}
	return nil
}

func (r *Repository) CountSenderDomains(ctx context.Context, businessID uuid.UUID) (int64, error) {
	var count int64
	if err := r.db.WithContext(ctx).Model(&SenderDomain{}).
		Where("business_id = ?", businessID).Count(&count).Error; err != nil {
		return 0, fmt.Errorf("count email domains: %w", err)
	}
	return count, nil
}

func (r *Repository) CountSendersOnDomain(ctx context.Context, businessID uuid.UUID, domain string) (int64, error) {
	var count int64
	if err := r.db.WithContext(ctx).Model(&SenderAddress{}).
		Where("business_id = ? AND domain = ?", businessID, domain).Count(&count).Error; err != nil {
		return 0, fmt.Errorf("count senders on domain: %w", err)
	}
	return count, nil
}
