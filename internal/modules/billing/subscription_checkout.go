package billing

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"github.com/kuipid01/bizup/internal/modules/wallets"
	apperrors "github.com/kuipid01/bizup/internal/platform/errors"
)

type SubscriptionCheckoutResult struct {
	AuthorizationURL string `json:"authorization_url"`
	Reference        string `json:"reference"`
	AmountMinor      int64  `json:"amount_minor"`
	Currency         string `json:"currency"`
	CountryCode      string `json:"country_code"`
	Provider         string `json:"provider"`
	PlanName         string `json:"plan_name"`
	Reused           bool   `json:"reused"`
}

func subscriptionStillLive(sub *BusinessSubscription, now time.Time) bool {
	if sub == nil {
		return false
	}
	switch sub.Status {
	case SubscriptionActive, SubscriptionTrialing:
		return sub.CurrentPeriodEnd.After(now)
	case SubscriptionCancelled:
		return sub.CurrentPeriodEnd.After(now)
	default:
		return false
	}
}

// StartSubscriptionCheckout opens a hosted checkout for one plan period. The
// provider is selected from the localized plan currency, never a global
// default, so the link uses the processor accepted in the merchant's market.
func (s *Service) StartSubscriptionCheckout(ctx context.Context, businessID, planID uuid.UUID) (*SubscriptionCheckoutResult, error) {
	if s.checkoutRouter == nil {
		return nil, apperrors.Unavailable(fmt.Errorf("subscription card checkout is not configured"))
	}
	plan, err := s.repo.PlanByID(ctx, planID)
	if err != nil {
		if err == gorm.ErrRecordNotFound {
			return nil, apperrors.NotFound(fmt.Errorf("subscription plan not found"))
		}
		return nil, err
	}
	if !plan.Active {
		return nil, apperrors.Conflict(fmt.Errorf("subscription plan is not available"))
	}

	current, err := s.CurrentSubscription(ctx, businessID)
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	if subscriptionStillLive(current, now) {
		return nil, apperrors.Conflict(fmt.Errorf("this business already has an active subscription"))
	}

	localized, err := s.localizedPlanForBusiness(ctx, businessID, plan.ID)
	if err != nil {
		return nil, err
	}
	if localized.PriceMinor <= 0 {
		return nil, apperrors.Conflict(fmt.Errorf("this plan has no payable amount"))
	}

	// Reuse a recent checkout so double-clicks do not create several payable
	// links for the same plan. Older links are replaced because providers expire
	// hosted checkout sessions.
	if existing, err := s.repo.ReusableSubscriptionCheckout(ctx, businessID, plan.ID, now.Add(-20*time.Minute)); err == nil &&
		existing.AuthorizationURL != "" && existing.Currency == localized.Currency && existing.AmountMinor == localized.PriceMinor {
		return &SubscriptionCheckoutResult{
			AuthorizationURL: existing.AuthorizationURL, Reference: existing.Reference,
			AmountMinor: existing.AmountMinor, Currency: existing.Currency, CountryCode: existing.CountryCode,
			Provider: existing.Provider, PlanName: plan.Name, Reused: true,
		}, nil
	}

	provider, gateway := s.checkoutRouter.ForCurrency(localized.Currency)
	if gateway == nil || !gateway.Configured() {
		return nil, apperrors.Unavailable(fmt.Errorf("card checkout is not available for %s", localized.Currency))
	}
	email := s.walletRepo.OwnerEmail(ctx, businessID)
	if strings.TrimSpace(email) == "" {
		return nil, apperrors.Invalid(fmt.Errorf("an email address is required to start checkout"))
	}
	if s.subscriptionCallback == "" {
		return nil, apperrors.Unavailable(fmt.Errorf("SUBSCRIPTION_CALLBACK_URL is not configured"))
	}

	reference := "subchk_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	initialized, err := gateway.Initialize(ctx, wallets.InitializeRequest{
		Email:       email,
		AmountMinor: localized.PriceMinor,
		Currency:    localized.Currency,
		Reference:   reference,
		CallbackURL: s.subscriptionCallback,
		Metadata: map[string]any{
			"business_id": businessID.String(),
			"plan_id":     plan.ID.String(),
			"purpose":     "subscription_checkout",
		},
	})
	if err != nil {
		return nil, apperrors.Unavailable(fmt.Errorf("start subscription checkout: %w", err))
	}
	checkout := &SubscriptionCheckout{
		ID: uuid.New(), BusinessID: businessID, PlanID: plan.ID, Reference: reference,
		Provider: provider, AmountMinor: localized.PriceMinor, Currency: localized.Currency,
		CountryCode: localized.CountryCode, BasePriceMinor: plan.PriceMinor,
		Status: CheckoutPending, AuthorizationURL: initialized.AuthorizationURL,
	}
	if err := s.repo.CreateSubscriptionCheckout(ctx, checkout); err != nil {
		return nil, err
	}
	return &SubscriptionCheckoutResult{
		AuthorizationURL: checkout.AuthorizationURL, Reference: checkout.Reference,
		AmountMinor: checkout.AmountMinor, Currency: checkout.Currency,
		CountryCode: checkout.CountryCode, Provider: checkout.Provider, PlanName: plan.Name,
	}, nil
}

// VerifySubscriptionCheckout confirms the payment with the same provider that
// created it, then activates the stored plan exactly once. A provider callback
// is never trusted without this server-side verification.
func (s *Service) VerifySubscriptionCheckoutByReference(ctx context.Context, reference string) (*BusinessSubscription, error) {
	checkout, err := s.repo.SubscriptionCheckoutByReferenceOnly(ctx, reference)
	if err != nil {
		if err == gorm.ErrRecordNotFound {
			return nil, apperrors.NotFound(fmt.Errorf("subscription checkout not found"))
		}
		return nil, err
	}
	return s.VerifySubscriptionCheckout(ctx, checkout.BusinessID, checkout.Reference)
}

func (s *Service) VerifySubscriptionCheckout(ctx context.Context, businessID uuid.UUID, reference string) (*BusinessSubscription, error) {
	reference = strings.TrimSpace(reference)
	if reference == "" {
		return nil, apperrors.Invalid(fmt.Errorf("payment reference is required"))
	}
	checkout, err := s.repo.SubscriptionCheckoutByReference(ctx, businessID, reference)
	if err != nil {
		if err == gorm.ErrRecordNotFound {
			return nil, apperrors.NotFound(fmt.Errorf("subscription checkout not found"))
		}
		return nil, err
	}
	if checkout.Status == CheckoutPaid {
		return s.CurrentSubscription(ctx, businessID)
	}
	if checkout.Status != CheckoutPending {
		return nil, apperrors.Conflict(fmt.Errorf("subscription checkout is %s", checkout.Status))
	}
	if s.checkoutRouter == nil {
		return nil, apperrors.Unavailable(fmt.Errorf("subscription card checkout is not configured"))
	}
	gateway := s.checkoutRouter.ForProvider(checkout.Provider)
	if gateway == nil || !gateway.Configured() {
		return nil, apperrors.Unavailable(fmt.Errorf("payment provider %s is not configured", checkout.Provider))
	}
	payment, err := gateway.Verify(ctx, checkout.Reference)
	if err != nil {
		return nil, apperrors.Unavailable(fmt.Errorf("verify subscription payment: %w", err))
	}
	if payment.Status != "success" {
		return nil, apperrors.Conflict(fmt.Errorf("payment is %s, not successful", payment.Status))
	}
	if payment.Amount != checkout.AmountMinor || strings.ToUpper(payment.Currency) != checkout.Currency {
		return nil, apperrors.Conflict(fmt.Errorf("payment amount or currency does not match the checkout"))
	}
	if checkout.Plan == nil || !checkout.Plan.Active {
		return nil, apperrors.Conflict(fmt.Errorf("this plan is no longer available; contact support with reference %s", checkout.Reference))
	}

	ownerID, err := s.repo.OwnerUserID(ctx, businessID)
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	periodEnd := now.AddDate(0, 1, 0)
	if checkout.Plan.BillingInterval == "year" {
		periodEnd = now.AddDate(1, 0, 0)
	}
	sub := &BusinessSubscription{
		ID: uuid.New(), UserID: &ownerID, BusinessID: businessID, PlanID: checkout.PlanID,
		Status: SubscriptionActive, BillingInterval: checkout.Plan.BillingInterval,
		CurrentPeriodStart: now, CurrentPeriodEnd: periodEnd, NextBillingDate: &periodEnd,
		PriceMinor: checkout.AmountMinor, Currency: checkout.Currency,
		CountryCode: checkout.CountryCode, BasePriceMinor: checkout.BasePriceMinor,
	}
	activated, err := s.repo.CompleteSubscriptionCheckout(ctx, businessID, checkout.Reference, sub)
	if err != nil {
		return nil, err
	}
	s.invalidateSubscription(ctx, businessID)
	_ = s.repo.CreateAuditLog(ctx, &AuditLog{
		BusinessID: &businessID, Action: "subscription.checkout_paid",
		EntityType: "business_subscription", EntityID: activated.ID.String(),
		After: jsonb(map[string]any{
			"plan_id": checkout.PlanID.String(), "price_minor": checkout.AmountMinor,
			"currency": checkout.Currency, "provider": checkout.Provider,
			"payment_reference": checkout.Reference,
		}),
	})
	return s.CurrentSubscription(ctx, businessID)
}
