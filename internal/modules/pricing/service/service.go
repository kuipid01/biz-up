package service

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/kuipid01/bizup/internal/database/models"
	apperrors "github.com/kuipid01/bizup/internal/platform/errors"
)

// Repository loads effective policies and persists validated offers.
type Repository interface {
	LoadPolicyContext(context.Context, uuid.UUID, uuid.UUID, uuid.UUID, time.Time) (PolicyContext, error)
	PersistOffer(context.Context, uuid.UUID, uuid.UUID, uuid.UUID, Quote, int64, *int64, time.Time) (*models.PriceOffer, error)
	UpdateBusinessPolicy(context.Context, uuid.UUID, uuid.UUID, BusinessPolicyInput, time.Time) (*models.BusinessPricingPolicy, error)
	GetBusinessPolicy(context.Context, uuid.UUID, time.Time) (*models.BusinessPricingPolicy, error)
}

// BusinessPolicyInput is the business owner's editable negotiation boundary;
// currency remains inherited from the business record.
type BusinessPolicyInput struct {
	MinimumAmountMinor int64
	MaximumAmountMinor int64
	MaximumDiscountBPS int
	NegotiationEnabled bool
}

// Service resolves all applicable price policies before accepting an offer.
type Service struct {
	repository Repository
	now        func() time.Time
}

// New creates the pricing service with a real UTC clock.
func New(repository Repository) *Service {
	return &Service{repository: repository, now: func() time.Time { return time.Now().UTC() }}
}

// NewWithClock creates a pricing service with an injected clock for
// deterministic policy-expiration tests.
func NewWithClock(repository Repository, now func() time.Time) *Service {
	return &Service{repository: repository, now: now}
}

// Quote resolves the effective price and permitted negotiation range for one
// variant without persisting an offer. It is the read used by the conversation
// assistant to tell the customer what room the store allows.
func (service *Service) Quote(ctx context.Context, businessID, customerID, variantID uuid.UUID) (Quote, error) {
	if businessID == uuid.Nil || customerID == uuid.Nil || variantID == uuid.Nil {
		return Quote{}, apperrors.Invalid(fmt.Errorf("business, customer, and variant IDs are required"))
	}
	policies, err := service.repository.LoadPolicyContext(ctx, businessID, customerID, variantID, service.now())
	if err != nil {
		return Quote{}, err
	}
	return ResolveEffectivePrice(policies)
}

// CreateValidatedOffer resolves current policies, checks a proposed amount
// using exact integer arithmetic, and persists the offer plus its audit entry.
func (service *Service) CreateValidatedOffer(
	ctx context.Context,
	businessID, customerID, variantID uuid.UUID,
	suggestion *int64,
) (*models.PriceOffer, Quote, error) {
	if businessID == uuid.Nil || customerID == uuid.Nil || variantID == uuid.Nil {
		return nil, Quote{}, apperrors.Invalid(fmt.Errorf("business, customer, and variant IDs are required"))
	}
	now := service.now()
	policies, err := service.repository.LoadPolicyContext(ctx, businessID, customerID, variantID, now)
	if err != nil {
		return nil, Quote{}, err
	}
	quote, err := ResolveEffectivePrice(policies)
	if err != nil {
		return nil, Quote{}, err
	}
	if quote.RequiresReview {
		// Above the merchant's ceiling: do not create an offer or audit it as a
		// validated price. The quote itself is the handoff signal.
		return nil, quote, nil
	}
	amount := quote.ReferencePrice
	if suggestion != nil {
		amount = *suggestion
	}
	validatedAmount, err := ValidateSuggestedOffer(quote, amount)
	if err != nil {
		return nil, Quote{}, err
	}
	offer, err := service.repository.PersistOffer(
		ctx, businessID, customerID, variantID, quote, validatedAmount, suggestion, now,
	)
	if err != nil {
		return nil, Quote{}, err
	}
	return offer, quote, nil
}

// UpdateBusinessPolicy creates a new effective policy version after validating
// hard limits; only owner/admin authorization is accepted by the repository.
func (service *Service) UpdateBusinessPolicy(
	ctx context.Context,
	businessID, actorUserID uuid.UUID,
	input BusinessPolicyInput,
) (*models.BusinessPricingPolicy, error) {
	if input.MinimumAmountMinor < 0 ||
		input.MaximumAmountMinor < input.MinimumAmountMinor ||
		input.MaximumDiscountBPS < 0 || input.MaximumDiscountBPS > 10000 {
		return nil, apperrors.Invalid(fmt.Errorf("price bounds or maximum discount are invalid"))
	}
	return service.repository.UpdateBusinessPolicy(ctx, businessID, actorUserID, input, service.now())
}

// GetBusinessPolicy returns the active effective pricing policy for a business.
func (service *Service) GetBusinessPolicy(ctx context.Context, businessID uuid.UUID) (*models.BusinessPricingPolicy, error) {
	return service.repository.GetBusinessPolicy(ctx, businessID, service.now())
}
