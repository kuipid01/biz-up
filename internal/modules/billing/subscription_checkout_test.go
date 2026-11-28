package billing

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kuipid01/bizup/internal/database/models"
	"github.com/kuipid01/bizup/internal/modules/wallets"
)

type checkoutTestGateway struct {
	configured bool
	request    *wallets.InitializeRequest
	payment    *wallets.Payment
}

func (g *checkoutTestGateway) Configured() bool { return g.configured }

func (g *checkoutTestGateway) Initialize(_ context.Context, req wallets.InitializeRequest) (*wallets.InitializeResult, error) {
	g.request = &req
	return &wallets.InitializeResult{AuthorizationURL: "https://checkout.test/" + req.Reference, Reference: req.Reference}, nil
}

func (g *checkoutTestGateway) Verify(_ context.Context, reference string) (*wallets.Payment, error) {
	if g.payment != nil {
		copy := *g.payment
		copy.Reference = reference
		return &copy, nil
	}
	return &wallets.Payment{}, nil
}

func (g *checkoutTestGateway) VerifySignature([]byte, string) bool { return false }

func TestDirectSubscriptionCheckoutActivatesOnce(t *testing.T) {
	service, db, businessID := newBillingFixture(t, 0, nil, nil)
	owner := models.User{FirstName: "Checkout", LastName: "Owner", Email: "checkout-" + uuid.NewString() + "@example.test"}
	if err := db.Create(&owner).Error; err != nil {
		t.Fatalf("create owner: %v", err)
	}
	joinedAt := time.Now().UTC()
	if err := db.Create(&models.BusinessMember{
		UserID: owner.ID, BusinessID: businessID,
		Role: models.BusinessRoleOwner, Status: models.MembershipStatusActive, JoinedAt: &joinedAt,
	}).Error; err != nil {
		t.Fatalf("create owner membership: %v", err)
	}
	t.Cleanup(func() {
		db.Exec("DELETE FROM business_members WHERE user_id = ?", owner.ID)
		db.Exec("DELETE FROM users WHERE id = ?", owner.ID)
	})

	if err := db.Model(&models.Business{}).Where("id = ?", businessID).
		Updates(map[string]any{"country": "TZ", "currency": "TZS"}).Error; err != nil {
		t.Fatalf("set business country: %v", err)
	}
	if err := db.Model(&wallets.Wallet{}).Where("business_id = ?", businessID).
		Update("currency", "TZS").Error; err != nil {
		t.Fatalf("set wallet currency: %v", err)
	}

	plans, err := service.PlansForBusiness(context.Background(), businessID)
	if err != nil || len(plans) == 0 {
		t.Fatalf("load localized plans: %v", err)
	}
	var selected LocalizedPlan
	for _, plan := range plans {
		if plan.Slug == "growth" {
			selected = plan
			break
		}
	}
	if selected.ID == "" {
		selected = plans[0]
	}
	planID, err := uuid.Parse(selected.ID)
	if err != nil {
		t.Fatalf("parse plan id: %v", err)
	}

	dpo := &checkoutTestGateway{configured: true}
	paystack := &checkoutTestGateway{configured: true}
	service.ConfigureSubscriptionCheckout(
		wallets.NewGatewayRouter(paystack, dpo),
		"https://app.biztika.test/billing/subscription",
	)

	checkout, err := service.StartSubscriptionCheckout(context.Background(), businessID, planID)
	if err != nil {
		t.Fatalf("start checkout: %v", err)
	}
	if checkout.Provider != "dpo" {
		t.Fatalf("TZS checkout routed to %q, want dpo", checkout.Provider)
	}
	if checkout.Currency != "TZS" || checkout.CountryCode != "TZ" {
		t.Fatalf("checkout stored %s/%s, want TZS/TZ", checkout.Currency, checkout.CountryCode)
	}
	if checkout.AmountMinor != selected.PriceMinor {
		t.Fatalf("checkout amount %d, want localized %d", checkout.AmountMinor, selected.PriceMinor)
	}
	if dpo.request == nil {
		t.Fatal("DPO initialize was not called")
	}
	if dpo.request.AmountMinor != selected.PriceMinor || dpo.request.Currency != "TZS" {
		t.Fatalf("provider got unexpected request: %+v", dpo.request)
	}
	if paystack.request != nil {
		t.Fatal("TZS checkout must not call Paystack")
	}

	dpo.payment = &wallets.Payment{
		Status: "success", Amount: checkout.AmountMinor, Currency: "TZS",
		ProviderReference: "dpo_test_1",
	}
	sub, err := service.VerifySubscriptionCheckout(context.Background(), businessID, checkout.Reference)
	if err != nil {
		t.Fatalf("verify checkout: %v", err)
	}
	if sub == nil || sub.Status != SubscriptionActive {
		t.Fatalf("expected active subscription, got %+v", sub)
	}
	if sub.PriceMinor != checkout.AmountMinor || sub.Currency != "TZS" || sub.CountryCode != "TZ" {
		t.Fatalf("subscription lost checkout snapshot: %+v", sub)
	}

	// Replaying verification must return the same subscription and must not
	// create another record or charge the wallet.
	again, err := service.VerifySubscriptionCheckout(context.Background(), businessID, checkout.Reference)
	if err != nil {
		t.Fatalf("verify checkout again: %v", err)
	}
	if again == nil || again.ID != sub.ID {
		t.Fatalf("idempotent verify returned %+v, want %s", again, sub.ID)
	}
	var count int64
	if err := db.Model(&BusinessSubscription{}).Where("business_id = ?", businessID).Count(&count).Error; err != nil {
		t.Fatalf("count subscriptions: %v", err)
	}
	if count != 1 {
		t.Fatalf("expected one subscription, got %d", count)
	}
	var wallet wallets.Wallet
	if err := db.Where("business_id = ?", businessID).First(&wallet).Error; err != nil {
		t.Fatalf("load wallet: %v", err)
	}
	if wallet.BalanceMinor != 0 {
		t.Fatalf("direct checkout must not touch wallet, balance=%d", wallet.BalanceMinor)
	}
	var stored SubscriptionCheckout
	if err := db.Where("reference = ?", checkout.Reference).First(&stored).Error; err != nil {
		t.Fatalf("load checkout: %v", err)
	}
	if stored.Status != CheckoutPaid || stored.PaidAt == nil {
		t.Fatalf("checkout not marked paid: %+v", stored)
	}
	if stored.PaidAt.After(time.Now().UTC()) {
		t.Fatal("checkout paid timestamp is in the future")
	}
}
