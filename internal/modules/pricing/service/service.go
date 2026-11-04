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
