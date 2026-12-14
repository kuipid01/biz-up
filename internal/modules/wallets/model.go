package wallets

import (
	"time"

	"github.com/google/uuid"

	"github.com/kuipid01/bizup/internal/database/models"
)

const (
	TransactionPending   = "pending"
	TransactionCompleted = "completed"
	TransactionFailed    = "failed"
	// TransactionExpired is a funding intent that was never paid and has been
	// closed by the janitor. A late verified payment can still settle it.
	TransactionExpired = "expired"

	KindFunding        = "funding"
	KindDeliveryCharge = "delivery_charge"
	// KindVoiceCall is one automated rider call, charged before the call starts.
	KindVoiceCall = "voice_call"
	KindRefund         = "refund"
	KindAdjustment     = "adjustment"

	DirectionCredit = "credit"
	DirectionDebit  = "debit"
)

// Wallet is a prepaid business balance in minor units.
type Wallet struct {
	ID                         uuid.UUID `gorm:"type:uuid;default:gen_random_uuid();primaryKey" json:"id"`
	BusinessID                 uuid.UUID `gorm:"type:uuid;not null;uniqueIndex" json:"business_id"`
	Currency                   string    `gorm:"type:varchar(3);not null;default:'NGN'" json:"currency"`
	BalanceMinor               int64     `gorm:"not null;default:0" json:"balance_minor"`
	ReservedMinor              int64     `gorm:"not null;default:0" json:"reserved_minor"`
	LowBalanceThresholdMinor   int64     `gorm:"not null;default:0" json:"low_balance_threshold_minor"`
	AutoTopUpEnabled           bool      `gorm:"not null;default:false" json:"auto_top_up_enabled"`
	AutoTopUpThresholdMinor    int64     `gorm:"not null;default:0" json:"auto_top_up_threshold_minor"`
	AutoTopUpAmountMinor       int64     `gorm:"not null;default:0" json:"auto_top_up_amount_minor"`
	AutoTopUpMonthlyLimitMinor int64     `gorm:"not null;default:0" json:"auto_top_up_monthly_limit_minor"`
	AutoTopUpMonthSpentMinor   int64     `gorm:"not null;default:0" json:"auto_top_up_month_spent_minor"`
	Version                    int       `gorm:"not null;default:1" json:"-"`
	CreatedAt                  time.Time `gorm:"not null;default:now()" json:"created_at"`
	UpdatedAt                  time.Time `gorm:"not null;default:now()" json:"updated_at"`
}

func (Wallet) TableName() string { return "business_wallets" }

// Transaction is one ledger row. Pending rows are funding intents; they only
// affect the balance once a verified Paystack payment settles them.
type TransactionStats struct {
	TotalAddedMinor int64 `json:"total_added_minor"`
	TotalSpentMinor int64 `json:"total_spent_minor"`
	DeliveryCount   int64 `json:"delivery_count"`
}

type Transaction struct {
	ID                uuid.UUID    `gorm:"type:uuid;default:gen_random_uuid();primaryKey" json:"id"`
	WalletID          uuid.UUID    `gorm:"type:uuid;not null;index" json:"wallet_id"`
	BusinessID        uuid.UUID    `gorm:"type:uuid;not null;index" json:"business_id"`
	Kind              string       `gorm:"type:varchar(32);not null" json:"kind"`
	Direction         string       `gorm:"type:varchar(8);not null" json:"direction"`
	Status            string       `gorm:"type:varchar(20);not null;default:'pending'" json:"status"`
	AmountMinor       int64        `gorm:"not null" json:"amount_minor"`
	BalanceAfterMinor *int64       `gorm:"column:balance_after_minor" json:"balance_after_minor,omitempty"`
	Reference         string       `gorm:"type:varchar(160);not null;uniqueIndex" json:"reference"`
	Provider          string       `gorm:"type:varchar(32);not null;default:''" json:"provider"`
	ProviderReference string       `gorm:"type:varchar(160);not null;default:''" json:"provider_reference,omitempty"`
	Description       string       `gorm:"type:text;not null;default:''" json:"description"`
	Metadata          models.JSONB `gorm:"type:jsonb;not null;default:'{}'" json:"metadata,omitempty"`
	CreatedAt         time.Time    `gorm:"not null;default:now()" json:"created_at"`
	CompletedAt       *time.Time   `gorm:"type:timestamptz" json:"completed_at,omitempty"`
}

func (Transaction) TableName() string { return "wallet_transactions" }
