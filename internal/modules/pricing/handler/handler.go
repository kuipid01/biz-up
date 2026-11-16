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

// PriceService exposes validated pricing operations to HTTP handlers.
type PriceService interface {
	CreateValidatedOffer(
		context.Context,
		uuid.UUID,
		uuid.UUID,
		uuid.UUID,
		*int64,
	) (*models.PriceOffer, pricingservice.Quote, error)
	UpdateBusinessPolicy(
		context.Context,
		uuid.UUID,
		uuid.UUID,
		pricingservice.BusinessPolicyInput,
	) (*models.BusinessPricingPolicy, error)
	GetBusinessPolicy(
		context.Context,
		uuid.UUID,
	) (*models.BusinessPricingPolicy, error)
}

// Handler accepts merchant requests to resolve and configure prices.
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
	status := fiber.StatusCreated
	if quote.RequiresReview {
		status = fiber.StatusAccepted
	}
	return c.Status(status).JSON(fiber.Map{
		"offer":  offer,
		"quote":  quote,
		"review": quote.RequiresReview,
	})
}

type businessPolicyRequest struct {
	MinimumAmountMinor int64 `json:"min_amount_minor"`
	MaximumAmountMinor int64 `json:"max_amount_minor"`
	MaximumDiscountBPS int   `json:"max_discount_bps"`
	NegotiationEnabled bool  `json:"negotiation_enabled"`
}

// UpdateBusinessPolicy changes business-level hard guardrails and creates a
// new policy version; repository authorization restricts it to owners/admins.
func (handler *Handler) UpdateBusinessPolicy(c fiber.Ctx) error {
	businessID, ok := c.Locals("business_id").(uuid.UUID)
	if !ok {
		return apperrors.Unauthenticated(nil)
	}
	userID, ok := c.Locals("user_id").(uuid.UUID)
	if !ok {
		return apperrors.Unauthenticated(nil)
	}
	var request businessPolicyRequest
	if err := c.Bind().JSON(&request); err != nil {
		return apperrors.Invalid(fmt.Errorf("invalid JSON request"))
	}
	policy, err := handler.pricing.UpdateBusinessPolicy(
		c.Context(), businessID, userID, pricingservice.BusinessPolicyInput{
			MinimumAmountMinor: request.MinimumAmountMinor,
			MaximumAmountMinor: request.MaximumAmountMinor,
			MaximumDiscountBPS: request.MaximumDiscountBPS,
			NegotiationEnabled: request.NegotiationEnabled,
		},
	)
	if err != nil {
		return err
	}
	return c.JSON(policy)
}

// GetBusinessPolicy returns the active business pricing policy or null if unconfigured.
func (handler *Handler) GetBusinessPolicy(c fiber.Ctx) error {
	businessID, ok := c.Locals("business_id").(uuid.UUID)
	if !ok {
		return apperrors.Unauthenticated(nil)
	}
	policy, err := handler.pricing.GetBusinessPolicy(c.Context(), businessID)
	if err != nil {
		return err
	}
	return c.JSON(fiber.Map{"policy": policy})
}
