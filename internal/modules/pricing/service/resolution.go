package service

import (
	"fmt"
	"math/big"

	"github.com/kuipid01/bizup/internal/database/models"
	apperrors "github.com/kuipid01/bizup/internal/platform/errors"
)

// PolicyContext contains the policies already scoped to one business,
// customer, product, variant, and effective time.
type PolicyContext struct {
	Business         models.BusinessPricingPolicy
	BusinessPolicyID string
	Category         *models.CategoryPricingPolicy
	ProductPolicies  []models.ProductPricingPolicy
	CustomerPolicies []models.CustomerPricingPolicy
	SegmentPolicies  []models.CustomerSegmentPricingPolicy
	NormalPriceMinor int64
}

// Quote is the backend-resolved price and the exact range within which an
// offer may be validated.
type Quote struct {
	Currency           string `json:"currency"`
	ReferencePrice     int64  `json:"reference_price_minor"`
	MinimumAllowed     int64  `json:"minimum_allowed_minor"`
	MaximumAllowed     int64  `json:"maximum_allowed_minor"`
	NegotiationEnabled bool   `json:"negotiation_enabled"`
	// RequiresReview marks an item priced above the business ceiling. The AI
	// must not quote or persist an offer; the merchant decides the next step.
	RequiresReview   bool     `json:"requires_review"`
	PolicyVersion    int      `json:"policy_version"`
	PolicyReferences []string `json:"policy_references"`
}

// ResolveEffectivePrice applies reference-price precedence and intersects all
// applicable limits with mandatory business guardrails.
func ResolveEffectivePrice(input PolicyContext) (Quote, error) {
	business := input.Business
	if business.Currency == "" || business.Version <= 0 ||
		business.MinAmountMinor < 0 ||
		business.MaxAmountMinor < business.MinAmountMinor ||
		business.MaxDiscountBPS < 0 || business.MaxDiscountBPS > 10000 {
		return Quote{}, fmt.Errorf("business pricing policy is incomplete or invalid")
	}
	if input.NormalPriceMinor < 0 {
		return Quote{}, fmt.Errorf("normal product price cannot be negative")
	}
	reference := input.NormalPriceMinor
	references := []string{fmt.Sprintf("business:%s@%d", input.BusinessPolicyID, business.Version)}
	if input.Category != nil {
		references = append(references, "category:"+input.Category.ID.String())
		if input.Category.ListPriceMinor != nil {
			reference = *input.Category.ListPriceMinor
		}
	}
	for _, policy := range input.SegmentPolicies {
		references = append(references, "customer_segment:"+policy.ID.String())
		if policy.PriceMinor != nil {
			reference = *policy.PriceMinor
		}
	}
	for _, policy := range input.CustomerPolicies {
		references = append(references, "customer:"+policy.ID.String())
		if policy.PriceMinor != nil {
			reference = *policy.PriceMinor
		}
	}
	for _, policy := range input.ProductPolicies {
		references = append(references, "product_or_variant:"+policy.ID.String())
		if policy.ListPriceMinor != nil {
			reference = *policy.ListPriceMinor
		}
	}
	if reference > business.MaxAmountMinor {
		// A reference price above the ceiling is not a validation failure: it is
		// an order the AI is not allowed to close alone. Return a quote that
		// carries that decision so the caller can hand it to the merchant.
		return Quote{
			Currency:           business.Currency,
			ReferencePrice:     reference,
			MinimumAllowed:     reference,
			MaximumAllowed:     reference,
			NegotiationEnabled: false,
			RequiresReview:     true,
			PolicyVersion:      business.Version,
			PolicyReferences:   references,
		}, nil
	}

	minimum := business.MinAmountMinor
	maxDiscount := business.MaxDiscountBPS
	negotiationEnabled := business.NegotiationEnabled
	policies := make([]policyConstraints, 0, 1+len(input.ProductPolicies)+len(input.CustomerPolicies)+len(input.SegmentPolicies))
	if input.Category != nil {
		policies = append(policies, policyConstraints{input.Category.MinAmountMinor, input.Category.MaxDiscountBPS, input.Category.NegotiationEnabled})
	}
	for _, policy := range input.ProductPolicies {
		policies = append(policies, policyConstraints{policy.MinAmountMinor, policy.MaxDiscountBPS, policy.NegotiationEnabled})
	}
	for _, policy := range input.CustomerPolicies {
		policies = append(policies, policyConstraints{nil, policy.MaxDiscountBPS, nil})
	}
	for _, policy := range input.SegmentPolicies {
		policies = append(policies, policyConstraints{nil, policy.MaxDiscountBPS, nil})
	}
	for _, policy := range policies {
		if policy.minimum != nil && *policy.minimum > minimum {
			minimum = *policy.minimum
		}
		if policy.discount != nil && *policy.discount < maxDiscount {
			maxDiscount = *policy.discount
		}
		if policy.negotiation != nil && !*policy.negotiation {
			negotiationEnabled = false
		}
	}
	// The minimum is a negotiation floor, not a product price filter. If an
	// item is listed below that floor, it simply has no discount room: the AI
	// sells at the listed price and does not negotiate below it.
	if minimum > reference {
		minimum = reference
		negotiationEnabled = false
	}
	discountMinimum := minimumAfterDiscount(reference, maxDiscount)
	if discountMinimum > minimum {
		minimum = discountMinimum
	}
	if minimum > business.MaxAmountMinor {
		return Quote{}, apperrors.Conflict(fmt.Errorf("pricing policies have no permitted price range"))
	}
	return Quote{
		Currency:           business.Currency,
		ReferencePrice:     reference,
		MinimumAllowed:     minimum,
		MaximumAllowed:     business.MaxAmountMinor,
		NegotiationEnabled: negotiationEnabled,
		PolicyVersion:      business.Version,
		PolicyReferences:   references,
	}, nil
}

type policyConstraints struct {
	minimum     *int64
	discount    *int
	negotiation *bool
}

// ValidateSuggestedOffer checks an AI or merchant-proposed integer amount
// against the backend-computed quote; the suggestion never changes the quote.
func ValidateSuggestedOffer(quote Quote, suggested int64) (int64, error) {
	if quote.RequiresReview {
		return 0, apperrors.Conflict(fmt.Errorf("this order requires merchant review before an offer can be quoted"))
	}
	if suggested < quote.MinimumAllowed || suggested > quote.MaximumAllowed {
		return 0, apperrors.Invalid(fmt.Errorf("suggested amount is outside the permitted price range"))
	}
	if !quote.NegotiationEnabled && suggested != quote.ReferencePrice {
		return 0, apperrors.Invalid(fmt.Errorf("negotiation is disabled for this price"))
	}
	return suggested, nil
}

func minimumAfterDiscount(reference int64, discountBPS int) int64 {
	remaining := int64(10000 - discountBPS)
	numerator := new(big.Int).Mul(big.NewInt(reference), big.NewInt(remaining))
	numerator.Add(numerator, big.NewInt(9999))
	numerator.Div(numerator, big.NewInt(10000))
	if !numerator.IsInt64() {
		return reference
	}
	return numerator.Int64()
}
