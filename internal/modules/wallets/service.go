package wallets

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/kuipid01/bizup/internal/platform/email"
	apperrors "github.com/kuipid01/bizup/internal/platform/errors"
)

// Config controls funding limits and operations alerts.
type Config struct {
	Currency        string
	MinFundingMinor int64
	AlertEmail      string
	CallbackURL     string
}

type Service struct {
	repo    *Repository
	gateway Gateway
	sender  email.Sender
	cfg     Config
	logger  *slog.Logger
}

func NewService(repo *Repository, gateway Gateway, sender email.Sender, cfg Config, logger *slog.Logger) *Service {
	if cfg.Currency == "" {
		cfg.Currency = "NGN"
	}
	if cfg.MinFundingMinor <= 0 {
		cfg.MinFundingMinor = 1000000 // ₦10,000 in kobo
	}
	if logger == nil {
		logger = slog.Default()
	}
	return &Service{repo: repo, gateway: gateway, sender: sender, cfg: cfg, logger: logger}
}

type Summary struct {
	Wallet            Wallet `json:"wallet"`
	MinFundingMinor   int64  `json:"min_funding_minor"`
	Currency          string `json:"currency"`
	PaymentConfigured bool   `json:"payment_configured"`
	LowBalance        bool   `json:"low_balance"`
}

type Funding struct {
	AuthorizationURL string `json:"authorization_url"`
	Reference        string `json:"reference"`
	AmountMinor      int64  `json:"amount_minor"`
	Currency         string `json:"currency"`
	MinFundingMinor  int64  `json:"min_funding_minor"`
}

func (s *Service) Summary(ctx context.Context, businessID uuid.UUID) (*Summary, error) {
	wallet, err := s.repo.EnsureWallet(ctx, businessID, s.cfg.Currency)
	if err != nil {
		return nil, err
	}
	return &Summary{
		Wallet:            *wallet,
		MinFundingMinor:   s.cfg.MinFundingMinor,
		Currency:          wallet.Currency,
		PaymentConfigured: s.gateway != nil && s.gateway.Configured(),
		LowBalance:        wallet.LowBalanceThresholdMinor > 0 && wallet.BalanceMinor < wallet.LowBalanceThresholdMinor,
	}, nil
}

func (s *Service) Transactions(ctx context.Context, businessID uuid.UUID, limit, offset int) ([]Transaction, int64, error) {
	return s.repo.ListTransactions(ctx, businessID, limit, offset)
}

// StartFunding creates a Paystack transaction and a pending ledger intent.
func (s *Service) StartFunding(ctx context.Context, businessID uuid.UUID, amountMinor int64, emailOverride string) (*Funding, error) {
	if s.gateway == nil || !s.gateway.Configured() {
		return nil, apperrors.Unavailable(fmt.Errorf("card funding is not configured; PAYSTACK_SECRET_KEY is required"))
	}
	if amountMinor < s.cfg.MinFundingMinor {
		return nil, apperrors.Invalid(fmt.Errorf("minimum wallet funding is %d %s minor units", s.cfg.MinFundingMinor, s.cfg.Currency))
	}
	email := strings.TrimSpace(emailOverride)
	if email == "" {
		email = s.repo.OwnerEmail(ctx, businessID)
	}
	if email == "" {
		return nil, apperrors.Invalid(fmt.Errorf("an email address is required to start a payment"))
	}
	reference := "wal_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	result, err := s.gateway.Initialize(ctx, InitializeRequest{
		Email:       email,
		AmountMinor: amountMinor,
		Currency:    s.cfg.Currency,
		Reference:   reference,
		CallbackURL: s.cfg.CallbackURL,
		Metadata:    map[string]any{"business_id": businessID.String(), "purpose": "wallet_funding"},
	})
	if err != nil {
		return nil, apperrors.Unavailable(fmt.Errorf("start payment: %w", err))
	}
	if _, err := s.repo.CreatePendingFunding(ctx, businessID, reference, amountMinor, "paystack", "Wallet funding"); err != nil {
		return nil, err
	}
	return &Funding{
		AuthorizationURL: result.AuthorizationURL,
		Reference:        reference,
		AmountMinor:      amountMinor,
		Currency:         s.cfg.Currency,
		MinFundingMinor:  s.cfg.MinFundingMinor,
	}, nil
}

// VerifyFunding checks the payment with Paystack before crediting the wallet.
func (s *Service) VerifyFunding(ctx context.Context, businessID uuid.UUID, reference string) (*Wallet, *Transaction, error) {
	reference = strings.TrimSpace(reference)
	if reference == "" {
		return nil, nil, apperrors.Invalid(fmt.Errorf("payment reference is required"))
	}
	intent, err := s.repo.TransactionByReference(ctx, reference)
	if err != nil || intent.BusinessID != businessID {
		return nil, nil, apperrors.NotFound(fmt.Errorf("funding reference not found"))
	}
	if intent.Status == TransactionCompleted {
		wallet, err := s.repo.EnsureWallet(ctx, businessID, s.cfg.Currency)
		return wallet, intent, err
	}
	if s.gateway == nil || !s.gateway.Configured() {
		return nil, nil, apperrors.Unavailable(fmt.Errorf("card funding is not configured"))
	}
	payment, err := s.gateway.Verify(ctx, reference)
	if err != nil {
		return nil, nil, apperrors.Unavailable(fmt.Errorf("verify payment: %w", err))
	}
	if payment.Status != "success" {
		return nil, nil, apperrors.Conflict(fmt.Errorf("payment is %s, not successful", payment.Status))
	}
	return s.settle(ctx, reference, payment)
}

// HandleWebhook settles charge.success exactly once. Signature is mandatory.
func (s *Service) HandleWebhook(ctx context.Context, body []byte, signature string) error {
	if s.gateway == nil || !s.gateway.Configured() {
		return fmt.Errorf("payments are not configured")
	}
	if !s.gateway.VerifySignature(body, signature) {
		return fmt.Errorf("invalid paystack signature")
	}
	var event struct {
		Event string `json:"event"`
		Data  struct {
			Status    string `json:"status"`
			Reference string `json:"reference"`
			Currency  string `json:"currency"`
			Amount    int64  `json:"amount"`
			ID        int64  `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &event); err != nil {
		return fmt.Errorf("decode paystack webhook: %w", err)
	}
	if event.Event != "charge.success" || event.Data.Status != "success" || event.Data.Reference == "" {
		return nil
	}
	intent, err := s.repo.TransactionByReference(ctx, event.Data.Reference)
	if err != nil {
		// Not a wallet funding reference; acknowledge so Paystack stops retrying.
		return nil
	}
	if intent.Kind != KindFunding {
		return nil
	}
	_, _, err = s.settle(ctx, event.Data.Reference, &Payment{
		Status: event.Data.Status, Reference: event.Data.Reference,
		Amount: event.Data.Amount, Currency: event.Data.Currency, ID: event.Data.ID,
	})
	return err
}

func (s *Service) settle(ctx context.Context, reference string, payment *Payment) (*Wallet, *Transaction, error) {
	providerRef := fmt.Sprintf("%d", payment.ID)
	wallet, txn, created, err := s.repo.SettleFunding(ctx, reference, providerRef, payment.Amount, payment.Currency)
	if err != nil {
		return nil, nil, err
	}
	if created {
		s.notifyFunding(ctx, wallet.BusinessID, txn.AmountMinor, wallet.BalanceMinor, reference)
	}
	return wallet, txn, nil
}

// ChargeDelivery debits the wallet for a carrier booking, once per reference.
func (s *Service) ChargeDelivery(ctx context.Context, businessID uuid.UUID, amountMinor int64, reference, description string) (*Wallet, error) {
	wallet, _, _, err := s.repo.Debit(ctx, businessID, amountMinor, reference, KindDeliveryCharge, description, map[string]any{
		"business_id": businessID.String(),
	})
	if err != nil {
		return nil, err
	}
	return wallet, nil
}

func (s *Service) Balance(ctx context.Context, businessID uuid.UUID) (int64, string, error) {
	wallet, err := s.repo.EnsureWallet(ctx, businessID, s.cfg.Currency)
	if err != nil {
		return 0, "", err
	}
	return wallet.BalanceMinor, wallet.Currency, nil
}

func (s *Service) notifyFunding(ctx context.Context, businessID uuid.UUID, amountMinor, balanceMinor int64, reference string) {
	if s.sender == nil || strings.TrimSpace(s.cfg.AlertEmail) == "" {
		s.logger.Info("wallet funded (no ops alert configured)",
			"business_id", businessID, "amount_minor", amountMinor, "balance_minor", balanceMinor, "reference", reference)
		return
	}
	name := s.repo.BusinessName(ctx, businessID)
	if name == "" {
		name = businessID.String()
	}
	subject := fmt.Sprintf("Wallet funded: %s", formatMinor(amountMinor))
	text := fmt.Sprintf(
		"%s funded their BizUp delivery wallet.\n\nAmount: %s\nNew balance: %s\nReference: %s\nBusiness: %s\n\nPrefund the carrier account before the next shipment is dispatched.",
		name, formatMinor(amountMinor), formatMinor(balanceMinor), reference, businessID,
	)
	alertCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := s.sender.Send(alertCtx, email.Message{To: s.cfg.AlertEmail, Subject: subject, Text: text}); err != nil {
		s.logger.Error("wallet funding alert failed", "business_id", businessID, "error", err)
	}
}

func formatMinor(amount int64) string {
	currency := "NGN"
	sign := ""
	if amount < 0 {
		sign = "-"
		amount = -amount
	}
	return fmt.Sprintf("%s%s %d.%02d", sign, currency, amount/100, amount%100)
}
