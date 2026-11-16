package service

import (
	"math"
	"testing"

	"github.com/google/uuid"

	"github.com/kuipid01/bizup/internal/database/models"
)

func TestResolveEffectivePriceUsesMostSpecificReferencePrice(t *testing.T) {
	categoryPrice := int64(9000)
	customerPrice := int64(8500)
	productPrice := int64(8000)
	input := PolicyContext{
		Business: models.BusinessPricingPolicy{
			Version: 1, Currency: "NGN", MinAmountMinor: 1000, MaxAmountMinor: 20000,
			MaxDiscountBPS: 5000, NegotiationEnabled: true,
		},
		Category: &models.CategoryPricingPolicy{ID: uuid.New(), ListPriceMinor: &categoryPrice},
		CustomerPolicies: []models.CustomerPricingPolicy{
			{ID: uuid.New(), PriceMinor: &customerPrice},
		},
		ProductPolicies: []models.ProductPricingPolicy{
			{ID: uuid.New(), ListPriceMinor: &productPrice},
		},
		NormalPriceMinor: 10000,
	}
	quote, err := ResolveEffectivePrice(input)
	if err != nil {
		t.Fatal(err)
	}
	if quote.ReferencePrice != productPrice {
		t.Fatalf("reference price = %d, want most-specific %d", quote.ReferencePrice, productPrice)
	}
	if quote.MinimumAllowed != productPrice/2 {
		t.Fatalf("minimum = %d, want 50%% discount floor %d", quote.MinimumAllowed, productPrice/2)
	}
}

func TestResolveEffectivePriceIntersectsHardAndLowerLevelLimits(t *testing.T) {
	categoryMinimum := int64(7000)
	productDiscount := 1000
	disabled := false
	input := PolicyContext{
		Business: models.BusinessPricingPolicy{
			Version: 2, Currency: "NGN", MinAmountMinor: 2000, MaxAmountMinor: 12000,
			MaxDiscountBPS: 5000, NegotiationEnabled: true,
		},
		Category: &models.CategoryPricingPolicy{MinAmountMinor: &categoryMinimum},
		ProductPolicies: []models.ProductPricingPolicy{
			{MaxDiscountBPS: &productDiscount, NegotiationEnabled: &disabled},
		},
		NormalPriceMinor: 10000,
	}
	quote, err := ResolveEffectivePrice(input)
	if err != nil {
		t.Fatal(err)
	}
	if quote.MinimumAllowed != 9000 {
		t.Fatalf("minimum = %d, want the strictest 10%% discount floor 9000", quote.MinimumAllowed)
	}
	if quote.MaximumAllowed != 12000 {
		t.Fatalf("maximum = %d, want business hard limit 12000", quote.MaximumAllowed)
	}
	if quote.NegotiationEnabled {
		t.Fatal("lower-level policy did not disable negotiation")
	}
	if _, err := ValidateSuggestedOffer(quote, 8999); err == nil {
		t.Fatal("accepted price below the effective minimum")
	}
	if _, err := ValidateSuggestedOffer(quote, quote.ReferencePrice-1); err == nil {
		t.Fatal("accepted a discount while negotiation is disabled")
	}
}

func TestResolveEffectivePriceUsesExactDiscountRoundingAndClampsFloorToListItem(t *testing.T) {
	input := PolicyContext{
		Business: models.BusinessPricingPolicy{
			Version: 1, Currency: "USD", MinAmountMinor: 0, MaxAmountMinor: math.MaxInt64,
			MaxDiscountBPS: 3333, NegotiationEnabled: true,
		},
		NormalPriceMinor: 10001,
	}
	quote, err := ResolveEffectivePrice(input)
	if err != nil {
		t.Fatal(err)
	}
	if quote.MinimumAllowed != 6668 {
		t.Fatalf("minimum = %d, want ceil exact discount bound 6668", quote.MinimumAllowed)
	}

	input.Business.MinAmountMinor = 10002
	quote, err = ResolveEffectivePrice(input)
	if err != nil {
		t.Fatal(err)
	}
	if quote.MinimumAllowed != input.NormalPriceMinor {
		t.Fatalf("minimum = %d, want the listed price %d", quote.MinimumAllowed, input.NormalPriceMinor)
	}
	if quote.NegotiationEnabled {
		t.Fatal("negotiation stayed enabled for an item below the business minimum")
	}
	if _, err := ValidateSuggestedOffer(quote, input.NormalPriceMinor-1); err == nil {
		t.Fatal("accepted a discount below the listed price")
	}
	if _, err := ValidateSuggestedOffer(quote, input.NormalPriceMinor); err != nil {
		t.Fatalf("rejected the listed price: %v", err)
	}
}

func TestResolveEffectivePriceFlagsOrdersAboveCeilingForReview(t *testing.T) {
	input := PolicyContext{
		Business: models.BusinessPricingPolicy{
			Version: 3, Currency: "NGN", MinAmountMinor: 1000, MaxAmountMinor: 20000,
			MaxDiscountBPS: 5000, NegotiationEnabled: true,
		},
		NormalPriceMinor: 25000,
	}
	quote, err := ResolveEffectivePrice(input)
	if err != nil {
		t.Fatal(err)
	}
	if !quote.RequiresReview {
		t.Fatal("expected a review-required quote for an item above the ceiling")
	}
	if quote.MinimumAllowed != input.NormalPriceMinor || quote.MaximumAllowed != input.NormalPriceMinor {
		t.Fatalf("review range = [%d,%d], want the listed price on both sides", quote.MinimumAllowed, quote.MaximumAllowed)
	}
	if quote.NegotiationEnabled {
		t.Fatal("negotiation stayed enabled for a review-required order")
	}
	if _, err := ValidateSuggestedOffer(quote, input.NormalPriceMinor); err == nil {
		t.Fatal("accepted an offer while the order requires review")
	}
}
