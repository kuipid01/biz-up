package handler

import (
	"context"
	"fmt"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"

	"github.com/kuipid01/bizup/internal/database/models"
	pricingservice "github.com/kuipid01/bizup/internal/modules/pricing/service"
	apperrors "github.com/kuipid01/bizup/internal/platform/errors"
)

// Service exposes backend-validated pricing operations to HTTP handlers.
type PriceService interface {
	CreateValidatedOffer(
		context.Context,
		uuid.UUID,
		uuid.UUID,
		uuid.UUID,
		*int64,
	) (*models.PriceOffer, pricingservice.Quote, error)
}

// Handler accepts merchant requests to resolve and persist a validated offer.
type Handler struct {
	pricing PriceService
}

// New creates a pricing handler backed by the policy-resolution service.
func New(pricing PriceService) *Handler {
	return &Handler{pricing: pricing}
}

type offerRequest struct {
	CustomerID           string `json:"customer_id"`
	VariantID            string `json:"variant_id"`
	SuggestedAmountMinor *int64 `json:"suggested_amount_minor"`
}

// CreateOffer accepts an optional untrusted suggestion, then returns only the
// offer amount validated and persisted by the pricing service.
func (handler *Handler) CreateOffer(c fiber.Ctx) error {
	businessID, ok := c.Locals("business_id").(uuid.UUID)
	if !ok {
		return apperrors.Unauthenticated(nil)
	}
	var request offerRequest
	if err := c.Bind().JSON(&request); err != nil {
		return apperrors.Invalid(fmt.Errorf("invalid JSON request"))
	}
	customerID, err := uuid.Parse(request.CustomerID)
	if err != nil {
		return apperrors.Invalid(fmt.Errorf("customer_id must be a UUID"))
	}
	variantID, err := uuid.Parse(request.VariantID)
	if err != nil {
		return apperrors.Invalid(fmt.Errorf("variant_id must be a UUID"))
	}
	offer, quote, err := handler.pricing.CreateValidatedOffer(
		c.Context(), businessID, customerID, variantID, request.SuggestedAmountMinor,
	)
	if err != nil {
		return err
	}
	return c.Status(fiber.StatusCreated).JSON(fiber.Map{
		"offer": offer,
		"quote": quote,
	})
}
