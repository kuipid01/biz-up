package billing

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kuipid01/bizup/internal/database/models"
	"github.com/kuipid01/bizup/internal/modules/wallets"
)

func TestLocalizedTrialStoresMarketPrice(t *testing.T) {
	service, db, businessID := newBillingFixture(t, 0, nil, nil)
	if err := db.Model(&models.Business{}).Where("id = ?", businessID).
		Updates(map[string]any{"country": "ZA", "currency": "ZAR"}).Error; err != nil {
		t.Fatalf("set business country: %v", err)
	}
	if err := db.Model(&wallets.Wallet{}).Where("business_id = ?", businessID).
		Update("currency", "ZAR").Error; err != nil {
		t.Fatalf("set wallet currency: %v", err)
	}

	plans, err := service.PlansForBusiness(context.Background(), businessID)
	if err != nil {
		t.Fatalf("localized plans: %v", err)
	}
	if len(plans) == 0 {
		t.Fatal("expected seeded plans")
	}
	var selected *LocalizedPlan
	for i := range plans {
		if plans[i].Slug == "growth" {
			selected = &plans[i]
			break
		}
	}
	if selected == nil {
		selected = &plans[0]
	}
	if selected.Currency != "ZAR" || selected.CountryCode != "ZA" {
		t.Fatalf("expected ZAR/ZA localized plan, got %s/%s", selected.Currency, selected.CountryCode)
	}
	if selected.PriceMinor <= 0 || selected.BasePriceMinor <= 0 {
		t.Fatalf("expected positive localized and base price, got %+v", selected)
	}

	planID, err := uuid.Parse(selected.ID)
	if err != nil {
		t.Fatalf("parse plan id: %v", err)
	}
	sub, err := service.StartTrial(context.Background(), uuid.New(), businessID, planID)
	if err != nil {
		t.Fatalf("start trial: %v", err)
	}
	if sub.Currency != "ZAR" || sub.CountryCode != "ZA" {
		t.Fatalf("subscription stored %s/%s, want ZAR/ZA", sub.Currency, sub.CountryCode)
	}
	if sub.PriceMinor != selected.PriceMinor {
		t.Fatalf("subscription price %d, want localized %d", sub.PriceMinor, selected.PriceMinor)
	}
	if sub.BasePriceMinor != selected.BasePriceMinor {
		t.Fatalf("base snapshot %d, want %d", sub.BasePriceMinor, selected.BasePriceMinor)
	}

	stored, err := service.CurrentSubscription(context.Background(), businessID)
	if err != nil {
		t.Fatalf("reload subscription: %v", err)
	}
	if stored.PriceMinor != selected.PriceMinor || stored.Currency != "ZAR" {
		t.Fatalf("persisted subscription lost localized price: %+v", stored)
	}
}

func TestLocalizedUsageDebitsWalletCurrency(t *testing.T) {
	provider := "openai-" + uuid.NewString()[:8]
	card := ProviderRateCard{
		Provider: provider, ServiceKey: DefaultServiceAI, ModelOrCategory: "local-model", Currency: "NGN",
		InputRateNanos: 1_000_000, OutputRateNanos: 2_000_000,
		EffectiveFrom: time.Now().Add(-time.Hour), Active: true, SourceReference: provider,
	}
	rule := PricingRule{
		ServiceKey: DefaultServiceAI, Provider: provider, MarkupType: "percentage", MarkupBPS: 4000,
		Currency: "NGN", EffectiveFrom: time.Now().Add(-time.Hour), Active: true,
	}
	service, db, businessID := newBillingFixture(t, 100_000, []ProviderRateCard{card}, []PricingRule{rule})
	if err := db.Model(&models.Business{}).Where("id = ?", businessID).
		Updates(map[string]any{"country": "ZA", "currency": "ZAR"}).Error; err != nil {
		t.Fatalf("set business country: %v", err)
	}
	if err := db.Model(&wallets.Wallet{}).Where("business_id = ?", businessID).
		Update("currency", "ZAR").Error; err != nil {
		t.Fatalf("set wallet currency: %v", err)
	}

	event, err := service.RecordUsage(context.Background(), UsageInput{
		BusinessID: businessID, ServiceKey: DefaultServiceAI, Provider: provider, Model: "local-model",
		InputTokens: 1000, OutputTokens: 1000, IdempotencyKey: "local_" + uuid.NewString(), OccurredAt: time.Now().UTC(),
	})
	if err != nil {
		t.Fatalf("record localized usage: %v", err)
	}
	if event.SettlementCurrency != "ZAR" {
		t.Fatalf("settlement currency %q, want ZAR", event.SettlementCurrency)
	}
	if event.SettlementAmountMinor <= 0 || event.SettlementProviderCostMinor <= 0 || event.SettlementBizUpFeeMinor <= 0 {
		t.Fatalf("expected localized settlement amounts, got %+v", event)
	}
	if event.SettlementAmountMinor == event.MerchantChargeMinor {
		t.Fatalf("expected ZAR charge to differ from NGN charge %d", event.MerchantChargeMinor)
	}

	var wallet wallets.Wallet
	if err := db.Where("business_id = ?", businessID).First(&wallet).Error; err != nil {
		t.Fatalf("reload wallet: %v", err)
	}
	if wallet.BalanceMinor != 100_000-event.SettlementAmountMinor {
		t.Fatalf("wallet balance %d, want %d", wallet.BalanceMinor, 100_000-event.SettlementAmountMinor)
	}
}
