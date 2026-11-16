package wallets

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/kuipid01/bizup/internal/database/models"
)

type Repository struct {
	db *gorm.DB
}

func NewRepository(db *gorm.DB) *Repository { return &Repository{db: db} }

func (r *Repository) DB() *gorm.DB { return r.db }

func (r *Repository) DefaultCurrency() string { return "NGN" }

func (r *Repository) EnsureWallet(ctx context.Context, businessID uuid.UUID, currency string) (*Wallet, error) {
	if strings.TrimSpace(currency) == "" {
		currency = r.BusinessCurrency(ctx, businessID)
	}
	var wallet Wallet
	err := r.db.WithContext(ctx).
		Where("business_id = ?", businessID).
		FirstOrCreate(&wallet, Wallet{BusinessID: businessID, Currency: currency}).Error
	if err != nil {
		return nil, fmt.Errorf("load wallet: %w", err)
	}
	return &wallet, nil
}

func (r *Repository) ListTransactions(ctx context.Context, businessID uuid.UUID, limit, offset int, search, kind string) ([]Transaction, int64, error) {
	if limit <= 0 || limit > 100 {
		limit = 50
	}
	var total int64
	query := r.db.WithContext(ctx).Model(&Transaction{}).Where("business_id = ?", businessID)
	if term := strings.TrimSpace(search); term != "" {
		pattern := "%" + term + "%"
		query = query.Where("reference ILIKE ? OR description ILIKE ? OR kind ILIKE ?", pattern, pattern, pattern)
	}
	if value := strings.TrimSpace(kind); value != "" && value != "all" {
		query = query.Where("kind = ?", value)
	}
	if err := query.Count(&total).Error; err != nil {
		return nil, 0, fmt.Errorf("count wallet transactions: %w", err)
	}
	var rows []Transaction
	if err := query.Order("created_at DESC").Limit(limit).Offset(offset).Find(&rows).Error; err != nil {
		return nil, 0, fmt.Errorf("list wallet transactions: %w", err)
	}
	return rows, total, nil
}

func (r *Repository) TransactionStats(ctx context.Context, businessID uuid.UUID) (TransactionStats, error) {
	var stats TransactionStats
	err := r.db.WithContext(ctx).Model(&Transaction{}).
		Select(`COALESCE(SUM(CASE WHEN direction = 'credit' THEN amount_minor ELSE 0 END), 0) AS total_added_minor,
			COALESCE(SUM(CASE WHEN direction = 'debit' THEN amount_minor ELSE 0 END), 0) AS total_spent_minor,
			COALESCE(SUM(CASE WHEN kind = 'delivery_charge' THEN 1 ELSE 0 END), 0) AS delivery_count`).
		Where("business_id = ? AND status = 'completed'", businessID).
		Scan(&stats).Error
	if err != nil {
		return stats, fmt.Errorf("wallet transaction stats: %w", err)
	}
	return stats, nil
}

func (r *Repository) TransactionByReference(ctx context.Context, reference string) (*Transaction, error) {
	var row Transaction
	if err := r.db.WithContext(ctx).Where("reference = ?", reference).First(&row).Error; err != nil {
		return nil, fmt.Errorf("load wallet transaction: %w", err)
	}
	return &row, nil
}

// CreatePendingFunding stores a funding intent. It does not change the balance.
func (r *Repository) CreatePendingFunding(ctx context.Context, businessID uuid.UUID, reference string, amountMinor int64, provider, description string) (*Transaction, error) {
	var result *Transaction
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		wallet, err := lockWallet(tx, businessID)
		if err != nil {
			return err
		}
		row := Transaction{
			WalletID: wallet.ID, BusinessID: businessID,
			Kind: KindFunding, Direction: DirectionCredit, Status: TransactionPending,
			AmountMinor: amountMinor, Reference: reference, Provider: provider,
			Description: description, Metadata: models.JSONB(`{}`),
		}
		if err := tx.Create(&row).Error; err != nil {
			return fmt.Errorf("create funding intent: %w", err)
		}
		result = &row
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

// StalePendingFunding lists funding intents created before the cutoff, oldest
// first. The janitor uses it to close intents nobody ever paid.
func (r *Repository) StalePendingFunding(ctx context.Context, before time.Time, limit int) ([]Transaction, error) {
	if limit <= 0 {
		limit = 50
	}
	var rows []Transaction
	err := r.db.WithContext(ctx).
		Where("kind = ? AND direction = ? AND status = ? AND created_at < ?", KindFunding, DirectionCredit, TransactionPending, before).
		Order("created_at ASC").
		Limit(limit).
		Find(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("list stale funding intents: %w", err)
	}
	return rows, nil
}

// ExpireFunding closes a pending funding intent. It is a no-op once the intent
// has settled, so a race with a real payment can never drop a credit.
func (r *Repository) ExpireFunding(ctx context.Context, id uuid.UUID) (bool, error) {
	result := r.db.WithContext(ctx).Model(&Transaction{}).
		Where("id = ? AND status = ?", id, TransactionPending).
		Update("status", TransactionExpired)
	if result.Error != nil {
		return false, fmt.Errorf("expire funding intent: %w", result.Error)
	}
	return result.RowsAffected > 0, nil
}

// SettleFunding credits the wallet exactly once for a funding reference.
func (r *Repository) SettleFunding(ctx context.Context, reference, providerReference string, paidMinor int64, currency string) (*Wallet, *Transaction, bool, error) {
	var wallet Wallet
	var row Transaction
	created := false
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("reference = ?", reference).First(&row).Error; err != nil {
			return fmt.Errorf("funding intent not found: %w", err)
		}
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("id = ?", row.WalletID).First(&wallet).Error; err != nil {
			return fmt.Errorf("wallet not found: %w", err)
		}
		if row.Status == TransactionCompleted {
			return nil
		}
		// An expired intent can still settle: money that actually reached the
		// provider must reach the wallet even if the janitor closed the intent first.
		if (row.Status != TransactionPending && row.Status != TransactionExpired) || row.Kind != KindFunding || row.Direction != DirectionCredit {
			return fmt.Errorf("transaction %s cannot be settled", reference)
		}
		if paidMinor > 0 && paidMinor != row.AmountMinor {
			return fmt.Errorf("paid amount %d does not match funding amount %d", paidMinor, row.AmountMinor)
		}
		if currency != "" && wallet.Currency != "" && currency != wallet.Currency {
			return fmt.Errorf("paid currency %s does not match wallet currency %s", currency, wallet.Currency)
		}
		now := time.Now().UTC()
		balance := wallet.BalanceMinor + row.AmountMinor
		if err := tx.Model(&wallet).Updates(map[string]any{
			"balance_minor": balance,
			"version":       gorm.Expr("version + 1"),
			"updated_at":    now,
		}).Error; err != nil {
			return fmt.Errorf("credit wallet: %w", err)
		}
		if err := tx.Model(&row).Updates(map[string]any{
			"status":              TransactionCompleted,
			"balance_after_minor": balance,
			"provider_reference":  providerReference,
			"completed_at":        now,
		}).Error; err != nil {
			return fmt.Errorf("settle funding transaction: %w", err)
		}
		wallet.BalanceMinor = balance
		row.Status = TransactionCompleted
		row.BalanceAfterMinor = &balance
		row.ProviderReference = providerReference
		row.CompletedAt = &now
		created = true
		return nil
	})
	if err != nil {
		return nil, nil, false, err
	}
	return &wallet, &row, created, nil
}

// Debit charges the wallet once per reference and refuses to go negative.
func (r *Repository) Debit(ctx context.Context, businessID uuid.UUID, amountMinor int64, reference, kind, description string, metadata map[string]any) (*Wallet, *Transaction, bool, error) {
	if amountMinor <= 0 {
		return nil, nil, false, fmt.Errorf("debit amount must be positive")
	}
	var wallet Wallet
	var row Transaction
	created := false
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		w, err := lockWallet(tx, businessID)
		if err != nil {
			return err
		}
		wallet = *w
		var existing Transaction
		if err := tx.Where("reference = ?", reference).First(&existing).Error; err == nil {
			if existing.Status == TransactionCompleted && existing.Direction == DirectionDebit {
				row = existing
				return nil
			}
			return fmt.Errorf("transaction reference %s is already in use", reference)
		} else if err != gorm.ErrRecordNotFound {
			return fmt.Errorf("check transaction reference: %w", err)
		}
		if wallet.BalanceMinor-wallet.ReservedMinor < amountMinor {
			return ErrInsufficientBalance
		}
		balance := wallet.BalanceMinor - amountMinor
		now := time.Now().UTC()
		entry := Transaction{
			WalletID: wallet.ID, BusinessID: businessID,
			Kind: kind, Direction: DirectionDebit, Status: TransactionCompleted,
			AmountMinor: amountMinor, BalanceAfterMinor: &balance, Reference: reference,
			Description: description, Metadata: jsonBytes(metadata), CompletedAt: &now,
		}
		if err := tx.Create(&entry).Error; err != nil {
			return fmt.Errorf("create debit transaction: %w", err)
		}
		if err := tx.Model(&wallet).Updates(map[string]any{
			"balance_minor": balance,
			"version":       gorm.Expr("version + 1"),
			"updated_at":    now,
		}).Error; err != nil {
			return fmt.Errorf("debit wallet: %w", err)
		}
		wallet.BalanceMinor = balance
		row = entry
		created = true
		return nil
	})
	if err != nil {
		return nil, nil, false, err
	}
	return &wallet, &row, created, nil
}

// ErrInsufficientBalance is returned when a debit would make the wallet negative.
var ErrInsufficientBalance = fmt.Errorf("insufficient wallet balance")

func (r *Repository) BusinessName(ctx context.Context, businessID uuid.UUID) string {
	var row struct {
		Name string
	}
	_ = r.db.WithContext(ctx).Table("businesses").Select("name").Where("id = ?", businessID).Scan(&row).Error
	return row.Name
}

func (r *Repository) OwnerEmail(ctx context.Context, businessID uuid.UUID) string {
	var row struct {
		Email string
	}
	_ = r.db.WithContext(ctx).Raw(`
		SELECT COALESCE(u.email, '') AS email FROM business_members m
		JOIN users u ON u.id = m.user_id
		WHERE m.business_id = ? AND m.role IN ('owner','admin') AND m.status = 'active'
		ORDER BY CASE m.role WHEN 'owner' THEN 0 ELSE 1 END
		LIMIT 1`, businessID).Scan(&row).Error
	return row.Email
}

func (r *Repository) FundingBusinessID(ctx context.Context, reference string) (uuid.UUID, error) {
	var row struct {
		BusinessID uuid.UUID
	}
	if err := r.db.WithContext(ctx).Model(&Transaction{}).
		Select("business_id").Where("reference = ?", reference).Scan(&row).Error; err != nil {
		return uuid.Nil, fmt.Errorf("load funding intent: %w", err)
	}
	if row.BusinessID == uuid.Nil {
		return uuid.Nil, fmt.Errorf("funding intent not found")
	}
	return row.BusinessID, nil
}

func jsonBytes(value map[string]any) models.JSONB {
	if value == nil {
		return models.JSONB(`{}`)
	}
	encoded, err := json.Marshal(value)
	if err != nil {
		return models.JSONB(`{}`)
	}
	return models.JSONB(encoded)
}

func lockWallet(tx *gorm.DB, businessID uuid.UUID) (*Wallet, error) {
	var wallet Wallet
	err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("business_id = ?", businessID).First(&wallet).Error
	if err == gorm.ErrRecordNotFound {
		var business struct{ Currency string }
		_ = tx.Table("businesses").Select("currency").Where("id = ?", businessID).Scan(&business).Error
		currency := strings.ToUpper(strings.TrimSpace(business.Currency))
		if currency == "" {
			currency = "NGN"
		}
		wallet = Wallet{BusinessID: businessID, Currency: currency, BalanceMinor: 0, Version: 1}
		if err := tx.Create(&wallet).Error; err != nil {
			return nil, fmt.Errorf("create wallet: %w", err)
		}
		return &wallet, nil
	}
	if err != nil {
		return nil, fmt.Errorf("lock wallet: %w", err)
	}
	return &wallet, nil
}
