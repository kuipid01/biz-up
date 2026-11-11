package repository

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/kuipid01/bizup/internal/database/models"
	"github.com/kuipid01/bizup/internal/modules/pricing/service"
	apperrors "github.com/kuipid01/bizup/internal/platform/errors"
)

// Repository loads effective tenant-scoped policies and persists validated
// negotiation results.
type Repository struct {
	db *gorm.DB
}

// New creates a pricing repository backed by PostgreSQL.
func New(db *gorm.DB) *Repository {
	return &Repository{db: db}
}

// LoadPolicyContext fetches the active business rules and only those
// category/product/customer/segment policies applicable to this variant.
func (repository *Repository) LoadPolicyContext(
	ctx context.Context,
	businessID, customerID, variantID uuid.UUID,
	now time.Time,
) (service.PolicyContext, error) {
	var variant models.ProductVariant
	if err := repository.db.WithContext(ctx).
		Where("business_id = ? AND id = ? AND status = ?", businessID, variantID, models.ProductStatusActive).
		First(&variant).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return service.PolicyContext{}, apperrors.NotFound(fmt.Errorf("active product variant not found"))
		}
		return service.PolicyContext{}, fmt.Errorf("load product variant for pricing: %w", err)
	}
	var product models.Product
	if err := repository.db.WithContext(ctx).
		Where("business_id = ? AND id = ? AND status = ?", businessID, variant.ProductID, models.ProductStatusActive).
		First(&product).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return service.PolicyContext{}, apperrors.NotFound(fmt.Errorf("active product not found"))
		}
		return service.PolicyContext{}, fmt.Errorf("load product for pricing: %w", err)
	}
	var customer models.Customer
	if err := repository.db.WithContext(ctx).
		Where("business_id = ? AND id = ? AND status = ?", businessID, customerID, "active").
		First(&customer).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return service.PolicyContext{}, apperrors.NotFound(fmt.Errorf("active customer not found"))
		}
		return service.PolicyContext{}, fmt.Errorf("load customer for pricing: %w", err)
	}

	var businessPolicies []models.BusinessPricingPolicy
	if err := repository.db.WithContext(ctx).
		Where("business_id = ? AND effective_from <= ? AND (effective_to IS NULL OR effective_to > ?)", businessID, now, now).
		Order("version DESC").
		Find(&businessPolicies).Error; err != nil {
		return service.PolicyContext{}, fmt.Errorf("load business pricing policies: %w", err)
	}
	if len(businessPolicies) != 1 {
		return service.PolicyContext{}, apperrors.Conflict(fmt.Errorf("business must have exactly one effective hard pricing policy"))
	}
	businessPolicy := businessPolicies[0]

	var categoryPolicies []models.CategoryPricingPolicy
	if err := repository.effectiveQuery(ctx, &categoryPolicies, now,
		"business_id = ? AND category_id = ?", businessID, product.CategoryID); err != nil {
		return service.PolicyContext{}, err
	}
	if err := validatePolicyCurrencies(businessPolicy.Currency, categoryPolicies); err != nil {
		return service.PolicyContext{}, err
	}
	if len(categoryPolicies) > 1 {
		return service.PolicyContext{}, apperrors.Conflict(fmt.Errorf("multiple effective category pricing policies"))
	}

	var productPolicies []models.ProductPricingPolicy
	if err := repository.db.WithContext(ctx).
		Where(
			"business_id = ? AND (product_id = ? OR product_variant_id = ?) "+
				"AND effective_from <= ? AND (effective_to IS NULL OR effective_to > ?)",
			businessID, product.ID, variant.ID, now, now,
		).
		Order("CASE WHEN product_id IS NULL THEN 1 ELSE 0 END ASC").
		Find(&productPolicies).Error; err != nil {
		return service.PolicyContext{}, fmt.Errorf("load product pricing policies: %w", err)
	}
	if err := validatePolicyCurrencies(businessPolicy.Currency, productPolicies); err != nil {
		return service.PolicyContext{}, err
	}
	if duplicatesForProductScope(productPolicies) {
		return service.PolicyContext{}, apperrors.Conflict(fmt.Errorf("multiple effective product pricing policies have the same scope"))
	}

	var customerPolicies []models.CustomerPricingPolicy
	if err := repository.db.WithContext(ctx).
		Where(
			"business_id = ? AND customer_id = ? AND (product_id IS NULL OR product_id = ?) "+
				"AND effective_from <= ? AND (effective_to IS NULL OR effective_to > ?)",
			businessID, customerID, product.ID, now, now,
		).
		Order("CASE WHEN product_id IS NULL THEN 0 ELSE 1 END ASC").
		Find(&customerPolicies).Error; err != nil {
		return service.PolicyContext{}, fmt.Errorf("load customer pricing policies: %w", err)
	}
	if err := validatePolicyCurrencies(businessPolicy.Currency, customerPolicies); err != nil {
		return service.PolicyContext{}, err
	}
	var genericCustomerPolicies, specificCustomerPolicies int
	for _, policy := range customerPolicies {
		if policy.ProductID == nil {
			genericCustomerPolicies++
		} else {
			specificCustomerPolicies++
		}
	}
	if genericCustomerPolicies > 1 || specificCustomerPolicies > 1 {
		return service.PolicyContext{}, apperrors.Conflict(fmt.Errorf("multiple effective customer pricing policies have the same scope"))
	}

	var memberships []models.CustomerSegmentMembership
	if err := repository.db.WithContext(ctx).
		Where("business_id = ? AND customer_id = ? AND effective_from <= ? AND (effective_to IS NULL OR effective_to > ?)", businessID, customerID, now, now).
		Find(&memberships).Error; err != nil {
		return service.PolicyContext{}, fmt.Errorf("load customer segment membership: %w", err)
	}
	if len(memberships) > 1 {
		return service.PolicyContext{}, apperrors.Conflict(fmt.Errorf("customer has overlapping active pricing segments"))
	}
	var segmentPolicies []models.CustomerSegmentPricingPolicy
	if len(memberships) == 1 {
		if err := repository.db.WithContext(ctx).
			Where(
				"business_id = ? AND segment_id = ? AND (category_id IS NULL OR category_id = ?) "+
					"AND effective_from <= ? AND (effective_to IS NULL OR effective_to > ?)",
				businessID, memberships[0].SegmentID, product.CategoryID, now, now,
			).
			Order("CASE WHEN category_id IS NULL THEN 0 ELSE 1 END ASC").
			Find(&segmentPolicies).Error; err != nil {
			return service.PolicyContext{}, fmt.Errorf("load customer segment pricing policies: %w", err)
		}
	}
	if err := validatePolicyCurrencies(businessPolicy.Currency, segmentPolicies); err != nil {
		return service.PolicyContext{}, err
	}
	var genericSegmentPolicies, categorySegmentPolicies int
	for _, policy := range segmentPolicies {
		if policy.CategoryID == nil {
			genericSegmentPolicies++
		} else {
			categorySegmentPolicies++
		}
	}
	if genericSegmentPolicies > 1 || categorySegmentPolicies > 1 {
		return service.PolicyContext{}, apperrors.Conflict(fmt.Errorf("multiple effective segment pricing policies have the same scope"))
	}

	policyContext := service.PolicyContext{
		Business:         businessPolicy,
		BusinessPolicyID: businessPolicy.ID.String(),
		NormalPriceMinor: variant.NormalPriceMinor,
		ProductPolicies:  productPolicies,
		CustomerPolicies: customerPolicies,
		SegmentPolicies:  segmentPolicies,
	}
	if len(categoryPolicies) == 1 {
		policyContext.Category = &categoryPolicies[0]
	}
	return policyContext, nil
}

// PersistOffer stores the backend-validated offer and its policy audit event
// together, before a response can expose the offer to a caller.
func (repository *Repository) PersistOffer(
	ctx context.Context,
	businessID, customerID, variantID uuid.UUID,
	quote service.Quote,
	amount int64,
	aiSuggestion *int64,
	now time.Time,
) (*models.PriceOffer, error) {
	var offer models.PriceOffer
	err := repository.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		session := models.NegotiationSession{
			BusinessID: businessID,
			CustomerID: customerID,
			VariantID:  variantID,
			Status:     "open",
			ExpiresAt:  now.Add(15 * time.Minute),
		}
		if err := tx.Create(&session).Error; err != nil {
			return fmt.Errorf("create negotiation session: %w", err)
		}
		policyReferences, err := jsonPolicyReferences(quote)
		if err != nil {
			return err
		}
		offer = models.PriceOffer{
			SessionID:             session.ID,
			AmountMinor:           amount,
			Currency:              quote.Currency,
			ReferencePriceMinor:   quote.ReferencePrice,
			MinimumAllowedMinor:   quote.MinimumAllowed,
			MaximumAllowedMinor:   quote.MaximumAllowed,
			PolicyReferences:      policyReferences,
			PolicyVersion:         quote.PolicyVersion,
			Status:                "validated",
			AIProposedAmountMinor: aiSuggestion,
			ExpiresAt:             session.ExpiresAt,
		}
		if err := tx.Create(&offer).Error; err != nil {
			return fmt.Errorf("persist validated price offer: %w", err)
		}
		audit := models.PricingAuditLog{
			BusinessID:  businessID,
			SessionID:   &session.ID,
			OfferID:     &offer.ID,
			Event:       "offer_validated",
			PolicyRefs:  policyReferences,
			Decision:    fmt.Sprintf("validated %d %s within [%d,%d]", amount, quote.Currency, quote.MinimumAllowed, quote.MaximumAllowed),
			ActorSource: "system",
			CreatedAt:   now,
		}
		if err := tx.Create(&audit).Error; err != nil {
			return fmt.Errorf("record pricing decision: %w", err)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &offer, nil
}

// UpdateBusinessPolicy versions hard guardrails only when an active business
// owner or administrator requests the change.
func (repository *Repository) UpdateBusinessPolicy(
	ctx context.Context,
	businessID, actorUserID uuid.UUID,
	input service.BusinessPolicyInput,
	now time.Time,
) (*models.BusinessPricingPolicy, error) {
	var policy models.BusinessPricingPolicy
	err := repository.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var business models.Business
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("id = ? AND status = ?", businessID, models.BusinessStatusActive).
			First(&business).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return apperrors.NotFound(fmt.Errorf("business not found"))
			}
			return fmt.Errorf("lock business pricing scope: %w", err)
		}
		var membership models.BusinessMember
		if err := tx.Where(
			"user_id = ? AND business_id = ? AND status = ? AND role IN ?",
			actorUserID, businessID, models.MembershipStatusActive,
			[]models.BusinessRole{models.BusinessRoleOwner, models.BusinessRoleAdmin},
		).First(&membership).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return apperrors.Forbidden(fmt.Errorf("only business owners and administrators can change pricing guardrails"))
			}
			return fmt.Errorf("authorize pricing policy update: %w", err)
		}
		var previous []models.BusinessPricingPolicy
		if err := tx.Where("business_id = ?", businessID).Order("version DESC").Find(&previous).Error; err != nil {
			return fmt.Errorf("load previous pricing versions: %w", err)
		}
		version := 1
		if len(previous) > 0 {
			version = previous[0].Version + 1
			for _, prior := range previous {
				if prior.EffectiveFrom.Before(now) &&
					(prior.EffectiveTo == nil || prior.EffectiveTo.After(now)) {
					if err := tx.Model(&prior).Update("effective_to", now).Error; err != nil {
						return fmt.Errorf("close previous pricing policy: %w", err)
					}
				}
			}
		}
		policy = models.BusinessPricingPolicy{
			BusinessID:         businessID,
			Version:            version,
			Currency:           business.Currency,
			MinAmountMinor:     input.MinimumAmountMinor,
			MaxAmountMinor:     input.MaximumAmountMinor,
			MaxDiscountBPS:     input.MaximumDiscountBPS,
			NegotiationEnabled: input.NegotiationEnabled,
			EffectiveFrom:      now,
		}
		if err := tx.Create(&policy).Error; err != nil {
			return fmt.Errorf("create business pricing policy version: %w", err)
		}
		references, err := json.Marshal(map[string]any{
			"new_policy_id": policy.ID,
			"new_version":   policy.Version,
		})
		if err != nil {
			return fmt.Errorf("encode pricing policy audit references: %w", err)
		}
		actorSource := "merchant"
		audit := models.PricingAuditLog{
			BusinessID:  businessID,
			Event:       "business_policy_updated",
			PolicyRefs:  references,
			Decision:    fmt.Sprintf("business hard pricing policy changed to version %d", policy.Version),
			ActorSource: actorSource,
			CreatedAt:   now,
		}
		if err := tx.Create(&audit).Error; err != nil {
			return fmt.Errorf("audit business pricing policy change: %w", err)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &policy, nil
}

// effectiveQuery applies the shared validity interval to one policy scope.
func (repository *Repository) effectiveQuery(
	ctx context.Context,
	destination any,
	now time.Time,
	where string,
	args ...any,
) error {
	return repository.db.WithContext(ctx).
		Where(where+" AND effective_from <= ? AND (effective_to IS NULL OR effective_to > ?)",
			append(args, now, now)...).
		Find(destination).Error
}

// validateCurrencies prevents applying any lower-level policy in another
// currency than the business's hard pricing policy.
func validateCurrencies(currency string, values ...string) error {
	for _, value := range values {
		if value != currency {
			return apperrors.Conflict(fmt.Errorf("pricing policy currency does not match the business currency"))
		}
	}
	return nil
}

// validatePolicyCurrencies extracts the currency fields from each supported
// policy slice and checks them against the business policy.
func validatePolicyCurrencies(currency string, policies any) error {
	values := make([]string, 0)
	switch typed := policies.(type) {
	case []models.CategoryPricingPolicy:
		for _, policy := range typed {
			values = append(values, policy.Currency)
		}
	case []models.ProductPricingPolicy:
		for _, policy := range typed {
			values = append(values, policy.Currency)
		}
	case []models.CustomerPricingPolicy:
		for _, policy := range typed {
			values = append(values, policy.Currency)
		}
	case []models.CustomerSegmentPricingPolicy:
		for _, policy := range typed {
			values = append(values, policy.Currency)
		}
	}
	return validateCurrencies(currency, values...)
}

// duplicatesForProductScope detects multiple simultaneously effective rules
// at the same product or variant specificity.
func duplicatesForProductScope(policies []models.ProductPricingPolicy) bool {
	var productCount, variantCount int
	for _, policy := range policies {
		if policy.ProductID != nil {
			productCount++
		}
		if policy.ProductVariantID != nil {
			variantCount++
		}
	}
	return productCount > 1 || variantCount > 1
}

// GetBusinessPolicy finds the single active effective hard pricing policy for a business.
func (repository *Repository) GetBusinessPolicy(
	ctx context.Context,
	businessID uuid.UUID,
	now time.Time,
) (*models.BusinessPricingPolicy, error) {
	var policy models.BusinessPricingPolicy
	err := repository.db.WithContext(ctx).
		Where("business_id = ? AND effective_from <= ? AND (effective_to IS NULL OR effective_to > ?)", businessID, now, now).
		Order("version DESC").
		First(&policy).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("get business pricing policy: %w", err)
	}
	return &policy, nil
}

// jsonPolicyReferences captures the resolved policy lineage in a JSON object
// stored alongside each offer and audit event.
func jsonPolicyReferences(quote service.Quote) (models.JSONB, error) {
	data, err := json.Marshal(map[string]any{
		"business_policy_version": quote.PolicyVersion,
		"resolved_sources":        quote.PolicyReferences,
	})
	if err != nil {
		return nil, fmt.Errorf("encode policy references: %w", err)
	}
	return data, nil
}
