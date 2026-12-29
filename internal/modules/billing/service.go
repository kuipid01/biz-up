package billing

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
	"github.com/kuipid01/bizup/internal/modules/wallets"
	"github.com/kuipid01/bizup/internal/platform/cache"
	apperrors "github.com/kuipid01/bizup/internal/platform/errors"
)

const (
	DefaultServiceAI       = "ai_text"
	DefaultServiceAIImage  = "ai_image"
	DefaultServiceEmail    = "email_delivery"
	DefaultServiceWorkflow = "workflow_execution"
	DefaultServiceShipping = "shipping_booking"
	walletChargeKind       = "usage_charge"
	subscriptionChargeKind = "subscription_charge"
)

// Config controls the ledger currency and reservation lifetime.
type Config struct {
	Currency       string
	ReservationTTL time.Duration
}

type Service struct {
	repo                 *Repository
	walletRepo           *wallets.Repository
	cfg                  Config
	checkoutRouter       *wallets.GatewayRouter
	subscriptionCallback string
	cache                *cache.Client
}

func New(repo *Repository, walletRepo *wallets.Repository, cfg Config) *Service {
	if cfg.Currency == "" {
		cfg.Currency = "NGN"
	}
	if cfg.ReservationTTL <= 0 {
		cfg.ReservationTTL = 30 * time.Minute
	}
	return &Service{repo: repo, walletRepo: walletRepo, cfg: cfg}
}

func (s *Service) Repository() *Repository { return s.repo }

// SetCache wires the shared cache for business subscription entitlements. A
// nil client keeps the direct database path used by unit tests.
func (s *Service) SetCache(client *cache.Client) {
	s.cache = client
}

// ConfigureSubscriptionCheckout wires the country-aware payment router used by
// direct plan purchases. Wallet funding and subscription checkout share the
// same provider selection so money always uses the market's processor.
func (s *Service) ConfigureSubscriptionCheckout(router *wallets.GatewayRouter, callbackURL string) {
	s.checkoutRouter = router
	s.subscriptionCallback = strings.TrimSpace(callbackURL)
}

func (s *Service) IsPlatformAdmin(ctx context.Context, userID uuid.UUID) (bool, error) {
	return s.repo.IsPlatformAdmin(ctx, userID)
}

func (s *Service) BootstrapAdmins(ctx context.Context, emails []string) error {
	return s.repo.BootstrapAdmins(ctx, emails)
}

// StartMaintenance releases abandoned reservations and runs subscription
// renewals. Both operations are idempotent and safe to repeat.
func (s *Service) StartMaintenance(ctx context.Context, interval time.Duration) {
	if interval <= 0 {
		interval = time.Minute
	}
	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		lastRenewal := time.Now().UTC()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if _, err := s.ReleaseExpiredReservations(ctx, 200); err != nil {
					continue
				}
				if time.Since(lastRenewal) >= time.Hour {
					s.RunRenewalPass(ctx, 100)
					_, _ = s.ExpireSubscriptions(ctx, 200)
					lastRenewal = time.Now().UTC()
				}
			}
		}
	}()
}

// InsufficientBalanceError is returned before a billable operation is allowed
// to run. The handler maps it to a 409 with the exact shortfall.
type InsufficientBalanceError struct {
	RequiredMinor  int64
	AvailableMinor int64
}

func (e *InsufficientBalanceError) Error() string {
	return fmt.Sprintf("insufficient wallet balance: %d minor units required, %d available; fund the wallet to continue", e.RequiredMinor, e.AvailableMinor)
}

type UsageInput struct {
	BusinessID        uuid.UUID
	ServiceKey        string
	Provider          string
	ProviderReference string
	Model             string
	Category          string
	CountryCode       string
	Unit              string
	Quantity          int64
	InputTokens       int64
	OutputTokens      int64
	CachedTokens      int64
	ProviderCostNanos *int64
	ProviderCurrency  string
	IdempotencyKey    string
	RelatedEntityType string
	RelatedEntityID   string
	OccurredAt        time.Time
	Metadata          map[string]any
}

type Quote struct {
	ServiceKey           string          `json:"service_key"`
	Provider             string          `json:"provider"`
	ProviderCurrency     string          `json:"provider_currency"`
	ProviderCostMinor    int64           `json:"provider_cost_minor"`
	ProviderCostNGNMinor int64           `json:"provider_cost_ngn_minor"`
	FXRateNanos          int64           `json:"fx_rate_nanos"`
	MerchantChargeMinor  int64           `json:"merchant_charge_minor"`
	BizUpFeeMinor        int64           `json:"bizup_fee_minor"`
	PricingRuleID        *uuid.UUID      `json:"pricing_rule_id,omitempty"`
	RateCardID           *uuid.UUID      `json:"rate_card_id,omitempty"`
	Snapshot             PricingSnapshot `json:"snapshot"`
}

func (s *Service) Quote(ctx context.Context, in UsageInput) (*Quote, error) {
	if in.BusinessID == uuid.Nil {
		return nil, apperrors.Invalid(fmt.Errorf("business_id is required"))
	}
	if strings.TrimSpace(in.ServiceKey) == "" {
		return nil, apperrors.Invalid(fmt.Errorf("service_key is required"))
	}
	if in.OccurredAt.IsZero() {
		in.OccurredAt = time.Now().UTC()
	}
	if in.Quantity <= 0 && in.InputTokens == 0 && in.OutputTokens == 0 {
		in.Quantity = 1
	}
	if _, err := s.repo.ServiceByKey(ctx, in.ServiceKey); err != nil {
		if err == gorm.ErrRecordNotFound {
			return nil, apperrors.Invalid(fmt.Errorf("unknown service_key %q", in.ServiceKey))
		}
		return nil, err
	}

	providerCurrency := strings.ToUpper(strings.TrimSpace(in.ProviderCurrency))
	if providerCurrency == "" {
		providerCurrency = s.cfg.Currency
	}
	rule, err := s.repo.PricingRuleFor(ctx, in.ServiceKey, in.Provider, in.OccurredAt)
	if err != nil && err != gorm.ErrRecordNotFound {
		return nil, err
	}
	if err == gorm.ErrRecordNotFound {
		// No configured rule means transparent pass-through, never a silent markup.
		rule = &PricingRule{MarkupType: "pass_through"}
	}

	var rateCard *ProviderRateCard
	var providerNanos int64
	if in.ProviderCostNanos != nil {
		providerNanos = *in.ProviderCostNanos
	} else if rule.MarkupType == "fixed" && in.Provider == "bizup" {
		// Biztika's own fixed-fee services (for example workflow executions) have
		// no third-party provider cost to rate.
		providerNanos = 0
	} else {
		card, err := s.repo.RateCardFor(ctx, in.ServiceKey, in.Provider, in.Model, in.CountryCode, in.OccurredAt)
		if err != nil {
			if err == gorm.ErrRecordNotFound {
				return nil, apperrors.Unavailable(fmt.Errorf("no provider rate card is configured for %s/%s; an admin must publish one before this service can be billed", in.ServiceKey, in.Provider))
			}
			return nil, err
		}
		rateCard = card
		providerCurrency = card.Currency
		providerNanos = in.InputTokens*card.InputRateNanos + in.OutputTokens*card.OutputRateNanos + in.CachedTokens*card.CachedInputRateNanos + in.Quantity*card.UnitRateNanos
	}
	if providerNanos < 0 {
		return nil, apperrors.Invalid(fmt.Errorf("provider cost cannot be negative"))
	}
	fx, err := s.repo.FXRateFor(ctx, providerCurrency, in.OccurredAt)
	if err != nil {
		if err == gorm.ErrRecordNotFound {
			return nil, apperrors.Unavailable(fmt.Errorf("no FX rate is configured for %s; an admin must publish one before this service can be billed", providerCurrency))
		}
		return nil, err
	}
	providerMinor, err := providerChargeMinor(providerNanos, 1_000_000_000, providerCurrency, providerCurrency)
	if err != nil {
		return nil, apperrors.Unavailable(err)
	}
	providerNGNMinor, err := providerChargeMinor(providerNanos, fx.RateNanos, providerCurrency, s.cfg.Currency)
	if err != nil {
		return nil, err
	}

	chargeMinor, feeMinor := quote(providerNGNMinor, rule)

	quote := &Quote{
		ServiceKey: in.ServiceKey, Provider: in.Provider, ProviderCurrency: providerCurrency,
		ProviderCostMinor: providerMinor, ProviderCostNGNMinor: providerNGNMinor,
		FXRateNanos: fx.RateNanos, MerchantChargeMinor: chargeMinor, BizUpFeeMinor: feeMinor,
	}
	if rule.ID != uuid.Nil {
		ruleID := rule.ID
		quote.PricingRuleID = &ruleID
	}
	if rateCard != nil {
		cardID := rateCard.ID
		quote.RateCardID = &cardID
	}
	quote.Snapshot = PricingSnapshot{
		ServiceKey: in.ServiceKey, Provider: in.Provider,
		RateCardID: uuidString(rateCard), PricingRuleID: uuidStringOptional(rule.ID),
		MarkupType: rule.MarkupType, MarkupBPS: rule.MarkupBPS, FixedFeeMinor: rule.FixedFeeMinor,
		MinimumChargeMinor: rule.MinimumChargeMinor, ProviderCurrency: providerCurrency,
		FXRateNanos: fx.RateNanos, ProviderCostMinor: providerNGNMinor, MerchantChargeMinor: chargeMinor,
		Formula: formulaFor(rule),
	}
	if rateCard != nil {
		quote.Snapshot.InputRateNanos = rateCard.InputRateNanos
		quote.Snapshot.CachedInputRateNanos = rateCard.CachedInputRateNanos
		quote.Snapshot.OutputRateNanos = rateCard.OutputRateNanos
		quote.Snapshot.UnitRateNanos = rateCard.UnitRateNanos
		quote.Snapshot.ProviderCurrency = rateCard.Currency
	}
	return quote, nil
}

func formulaFor(rule *PricingRule) string {
	switch rule.MarkupType {
	case "fixed":
		return fmt.Sprintf("fixed fee %d minor units", rule.FixedFeeMinor)
	case "hybrid":
		return fmt.Sprintf("provider cost + %d bps + fixed %d minor units", rule.MarkupBPS, rule.FixedFeeMinor)
	case "pass_through":
		return "provider cost passed through without markup"
	default:
		return fmt.Sprintf("provider cost + %d bps", rule.MarkupBPS)
	}
}

func uuidString(card *ProviderRateCard) string {
	if card == nil {
		return ""
	}
	return card.ID.String()
}

func uuidStringOptional(id uuid.UUID) string {
	if id == uuid.Nil {
		return ""
	}
	return id.String()
}

// RecordUsage prices and settles one billable operation exactly once.
func (s *Service) settlementAmount(ctx context.Context, businessID uuid.UUID, ngnMinor int64) (int64, string, int64, error) {
	wallet, err := s.walletRepo.EnsureWallet(ctx, businessID, "")
	if err != nil {
		return 0, "", 0, err
	}
	if wallet.Currency == "NGN" || ngnMinor == 0 {
		return ngnMinor, wallet.Currency, 1_000_000_000, nil
	}
	fx, err := s.repo.FXRateFor(ctx, wallet.Currency, time.Now().UTC())
	if err != nil {
		return 0, "", 0, fmt.Errorf("load settlement FX rate for %s: %w", wallet.Currency, err)
	}
	amount, err := convertMinor(ngnMinor, "NGN", wallet.Currency, fx.RateNanos)
	if err != nil {
		return 0, "", 0, err
	}
	return amount, wallet.Currency, fx.RateNanos, nil
}

func (s *Service) RecordUsage(ctx context.Context, in UsageInput) (*UsageEvent, error) {
	in.ServiceKey = strings.TrimSpace(in.ServiceKey)
	in.IdempotencyKey = strings.TrimSpace(in.IdempotencyKey)
	if in.IdempotencyKey == "" {
		return nil, apperrors.Invalid(fmt.Errorf("idempotency_key is required"))
	}
	if len(in.IdempotencyKey) > 160 {
		return nil, apperrors.Invalid(fmt.Errorf("idempotency_key is too long"))
	}
	if existing, err := s.repo.ExistingUsage(ctx, in.BusinessID, in.IdempotencyKey); err == nil {
		return existing, nil
	} else if err != gorm.ErrRecordNotFound {
		return nil, err
	}
	quote, err := s.Quote(ctx, in)
	if err != nil {
		return nil, err
	}
	if in.OccurredAt.IsZero() {
		in.OccurredAt = time.Now().UTC()
	}
	if in.Unit == "" {
		in.Unit = "unit"
	}
	if in.Quantity <= 0 && in.InputTokens == 0 && in.OutputTokens == 0 {
		in.Quantity = 1
	}
	walletCharge, settlementCurrency, settlementFX, err := s.settlementAmount(ctx, in.BusinessID, quote.MerchantChargeMinor)
	if err != nil {
		return nil, err
	}
	settledProvider, err := convertMinor(quote.ProviderCostNGNMinor, "NGN", settlementCurrency, settlementFX)
	if err != nil {
		return nil, err
	}
	settledFee, err := convertMinor(quote.BizUpFeeMinor, "NGN", settlementCurrency, settlementFX)
	if err != nil {
		return nil, err
	}
	metadata := in.Metadata
	if metadata == nil {
		metadata = map[string]any{}
	}

	var created UsageEvent
	err = s.repo.DB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var existing UsageEvent
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("business_id = ? AND idempotency_key = ?", in.BusinessID, in.IdempotencyKey).First(&existing).Error; err == nil {
			created = existing
			return nil
		} else if err != gorm.ErrRecordNotFound {
			return err
		}

		wallet, err := lockWallet(tx, in.BusinessID, "")
		if err != nil {
			return err
		}
		var reservation WalletReservation
		hasReservation := false
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("business_id = ? AND usage_reference = ?", in.BusinessID, in.IdempotencyKey).First(&reservation).Error; err == nil {
			hasReservation = reservation.Status == ReservationReserved || reservation.Status == ReservationPartiallySettled
		} else if err != gorm.ErrRecordNotFound {
			return err
		}
		reservedRemaining := int64(0)
		if hasReservation {
			reservedRemaining = reservation.ReservedAmountMinor - reservation.SettledAmountMinor - reservation.ReleasedAmountMinor
			if reservedRemaining < 0 {
				reservedRemaining = 0
			}
		}
		availableMinor := wallet.BalanceMinor - wallet.ReservedMinor + reservedRemaining
		method := SettlementWallet
		var credit *CreditAccount
		if availableMinor < walletCharge {
			var account CreditAccount
			err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("business_id = ?", in.BusinessID).First(&account).Error
			if err == nil && account.Status == CreditActive && account.AvailableCreditMinor >= quote.MerchantChargeMinor && settlementCurrency == "NGN" {
				method = SettlementPostpaid
				credit = &account
			} else {
				return &InsufficientBalanceError{RequiredMinor: walletCharge, AvailableMinor: availableMinor}
			}
		}

		snapshotBytes, _ := json.Marshal(quote.Snapshot)
		event := UsageEvent{
			ID: uuid.New(), BusinessID: in.BusinessID, ServiceKey: in.ServiceKey,
			Provider: in.Provider, ProviderReference: in.ProviderReference, Model: in.Model,
			Quantity: in.Quantity, Unit: in.Unit, InputTokens: in.InputTokens, OutputTokens: in.OutputTokens,
			CachedTokens: in.CachedTokens, ProviderCostMinor: quote.ProviderCostMinor,
			ProviderCurrency: quote.ProviderCurrency, FXRateNanos: quote.FXRateNanos,
			ProviderCostNGNMinor: quote.ProviderCostNGNMinor, BizUpFeeMinor: quote.BizUpFeeMinor,
			MerchantChargeMinor: quote.MerchantChargeMinor,
			SettlementCurrency:  settlementCurrency, SettlementAmountMinor: walletCharge,
			SettlementProviderCostMinor: settledProvider, SettlementBizUpFeeMinor: settledFee, SettlementFXRateNanos: settlementFX,
			PricingRuleID: quote.PricingRuleID,
			RateCardID:    quote.RateCardID, PricingSnapshot: models.JSONB(snapshotBytes),
			SettlementMethod: method, Status: UsageSettled, IdempotencyKey: in.IdempotencyKey,
			RelatedEntityType: in.RelatedEntityType, RelatedEntityID: in.RelatedEntityID,
			OccurredAt: in.OccurredAt, CreatedAt: time.Now().UTC(),
		}
		now := time.Now().UTC()
		event.SettledAt = &now
		if err := tx.Create(&event).Error; err != nil {
			return fmt.Errorf("create usage event: %w", err)
		}

		if method == SettlementWallet {
			balanceAfter := wallet.BalanceMinor - walletCharge
			newReserved := wallet.ReservedMinor
			if hasReservation {
				newReserved -= reservedRemaining
			}
			if newReserved < 0 {
				newReserved = 0
			}
			if err := tx.Model(wallet).Updates(map[string]any{
				"balance_minor": balanceAfter, "reserved_minor": newReserved,
				"version": gorm.Expr("version + 1"), "updated_at": now,
			}).Error; err != nil {
				return fmt.Errorf("settle wallet balance: %w", err)
			}
			if walletCharge > 0 {
				kind := walletChargeKind
				txn := wallets.Transaction{
					WalletID: wallet.ID, BusinessID: in.BusinessID, Kind: kind,
					Direction: wallets.DirectionDebit, Status: wallets.TransactionCompleted,
					AmountMinor: walletCharge, BalanceAfterMinor: &balanceAfter,
					Reference: "usage_" + event.ID.String(), Description: usageDescription(in.ServiceKey, in.Provider, in.Model),
					Metadata: jsonb(map[string]any{
						"usage_event_id": event.ID.String(), "service_key": in.ServiceKey,
						"provider": in.Provider, "provider_cost_minor": quote.ProviderCostNGNMinor,
						"bizup_fee_minor": quote.BizUpFeeMinor, "charge_minor": quote.MerchantChargeMinor,
						"settlement_currency": settlementCurrency, "settlement_amount_minor": walletCharge,
						"provider_currency": quote.ProviderCurrency, "fx_rate_nanos": quote.FXRateNanos,
					}), CompletedAt: &now,
				}
				if err := tx.Create(&txn).Error; err != nil {
					return fmt.Errorf("create usage wallet transaction: %w", err)
				}
			}
		} else {
			outstanding := credit.OutstandingMinor + quote.MerchantChargeMinor
			available := credit.CreditLimitMinor - outstanding
			if available < 0 {
				available = 0
			}
			if err := tx.Model(credit).Updates(map[string]any{
				"outstanding_minor": outstanding, "available_credit_minor": available, "updated_at": now,
			}).Error; err != nil {
				return fmt.Errorf("post usage to credit account: %w", err)
			}
			if quote.MerchantChargeMinor > 0 {
				if err := tx.Create(&CreditTransaction{
					AccountID: credit.ID, BusinessID: in.BusinessID, Kind: "usage",
					AmountMinor: quote.MerchantChargeMinor, Reference: "credit_usage_" + event.ID.String(),
					Description: usageDescription(in.ServiceKey, in.Provider, in.Model),
				}).Error; err != nil {
					return fmt.Errorf("create credit transaction: %w", err)
				}
			}
			if hasReservation {
				if err := tx.Model(wallet).Updates(map[string]any{
					"reserved_minor": gorm.Expr("GREATEST(reserved_minor - ?, 0)", reservedRemaining),
					"version":        gorm.Expr("version + 1"), "updated_at": now,
				}).Error; err != nil {
					return err
				}
			}
		}

		if hasReservation {
			settledAmount := walletCharge
			released := int64(0)
			if settledAmount > reservedRemaining {
				settledAmount = reservedRemaining
			} else {
				released = reservedRemaining - settledAmount
			}
			status := ReservationSettled
			if settledAmount < walletCharge {
				status = ReservationPartiallySettled
			}
			if err := tx.Model(&reservation).Updates(map[string]any{
				"status": status, "settled_amount_minor": reservation.SettledAmountMinor + settledAmount,
				"released_amount_minor": reservation.ReleasedAmountMinor + released, "updated_at": now,
			}).Error; err != nil {
				return fmt.Errorf("close reservation: %w", err)
			}
		}
		created = event
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &created, nil
}

func usageDescription(serviceKey, provider, model string) string {
	label := strings.ReplaceAll(serviceKey, "_", " ")
	if model != "" {
		return fmt.Sprintf("Usage: %s (%s %s)", label, provider, model)
	}
	if provider != "" {
		return fmt.Sprintf("Usage: %s (%s)", label, provider)
	}
	return "Usage: " + label
}

func jsonb(value map[string]any) models.JSONB {
	encoded, err := json.Marshal(value)
	if err != nil {
		return models.JSONB(`{}`)
	}
	return models.JSONB(encoded)
}

func lockWallet(tx *gorm.DB, businessID uuid.UUID, currency string) (*wallets.Wallet, error) {
	var wallet wallets.Wallet
	err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("business_id = ?", businessID).First(&wallet).Error
	if err == gorm.ErrRecordNotFound {
		if strings.TrimSpace(currency) == "" {
			var business struct{ Currency string }
			_ = tx.Table("businesses").Select("currency").Where("id = ?", businessID).Scan(&business).Error
			currency = strings.ToUpper(strings.TrimSpace(business.Currency))
		}
		if currency == "" {
			currency = "NGN"
		}
		wallet = wallets.Wallet{BusinessID: businessID, Currency: currency, Version: 1}
		if err := tx.Create(&wallet).Error; err != nil {
			return nil, err
		}
		return &wallet, nil
	}
	if err != nil {
		return nil, fmt.Errorf("lock wallet: %w", err)
	}
	return &wallet, nil
}

// Reserve holds an estimated amount before an operation whose final cost is
// unknown. It never moves money; it only makes part of the balance unavailable.
func (s *Service) Reserve(ctx context.Context, businessID uuid.UUID, reference string, amountMinor int64, ttl time.Duration) (*WalletReservation, error) {
	if businessID == uuid.Nil || strings.TrimSpace(reference) == "" {
		return nil, apperrors.Invalid(fmt.Errorf("business_id and usage reference are required"))
	}
	if amountMinor <= 0 {
		return nil, apperrors.Invalid(fmt.Errorf("reservation amount must be positive"))
	}
	if ttl <= 0 {
		ttl = s.cfg.ReservationTTL
	}
	localAmount, _, _, err := s.settlementAmount(ctx, businessID, amountMinor)
	if err != nil {
		return nil, err
	}
	row := &WalletReservation{
		BusinessID: businessID, UsageReference: reference, ReservedAmountMinor: localAmount,
		Status: ReservationReserved, ExpiresAt: time.Now().UTC().Add(ttl),
	}
	if err := s.repo.CreateReservation(ctx, row); err != nil {
		return nil, err
	}
	return row, nil
}

func (s *Service) Release(ctx context.Context, businessID uuid.UUID, reference string) error {
	return s.repo.ReleaseReservation(ctx, businessID, reference)
}

func (s *Service) ReleaseExpiredReservations(ctx context.Context, limit int) (int, error) {
	if limit <= 0 {
		limit = 100
	}
	var rows []WalletReservation
	if err := s.repo.DB().WithContext(ctx).
		Where("status = ? AND expires_at < ?", ReservationReserved, time.Now().UTC()).Limit(limit).Find(&rows).Error; err != nil {
		return 0, err
	}
	released := 0
	for _, row := range rows {
		if err := s.repo.ReleaseReservation(ctx, row.BusinessID, row.UsageReference); err != nil {
			continue
		}
		released++
	}
	return released, nil
}
