package handler

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"

	"github.com/kuipid01/bizup/internal/database/models"
	"github.com/kuipid01/bizup/internal/modules/businesses/dto"
	"github.com/kuipid01/bizup/internal/modules/businesses/service"
	"github.com/kuipid01/bizup/internal/platform/access"
	apperrors "github.com/kuipid01/bizup/internal/platform/errors"
)

// EntitlementResolver reads the subscription state of one business.
type EntitlementResolver interface {
	Entitlements(context.Context, uuid.UUID) (*access.BusinessEntitlements, error)
}

type Handler struct {
	service      *service.Service
	entitlements EntitlementResolver
}

func New(service *service.Service) *Handler {
	return &Handler{service: service}
}

// SetEntitlements wires the billing service after startup so the workspace
// context can return the business's own subscription state.
func (handler *Handler) SetEntitlements(resolver EntitlementResolver) {
	handler.entitlements = resolver
}

// Context returns the business, the signed-in member's role and permissions,
// and the business's own subscription entitlements. The frontend calls it on
// every workspace load and switch, so a previous business's subscription is
// never reused for the new one.
func (handler *Handler) Context(c fiber.Ctx) error {
	userID, ok := c.Locals("user_id").(uuid.UUID)
	if !ok {
		return apperrors.Unauthenticated(nil)
	}
	businessID, err := uuid.Parse(c.Params("businessID"))
	if err != nil {
		return apperrors.NotFound(err)
	}
	workspace, ok := c.Locals("workspace").(*access.WorkspaceAccess)
	if !ok || workspace == nil || workspace.UserID != userID || workspace.BusinessID != businessID {
		return apperrors.WithCode(apperrors.NotFound(nil), "workspace_not_found", "Workspace not found")
	}
	business, err := handler.service.GetForUser(c.Context(), userID, businessID)
	if err != nil {
		return err
	}
	entitlements := &access.BusinessEntitlements{BusinessID: businessID}
	if handler.entitlements != nil {
		resolved, err := handler.entitlements.Entitlements(c.Context(), businessID)
		if err != nil {
			return err
		}
		if resolved != nil {
			entitlements = resolved
		}
	}
	return c.JSON(fiber.Map{
		"business": businessResponse(business),
		"membership": fiber.Map{
			"business_id":   business.ID,
			"business_name": business.Name,
			"business_type": business.BusinessType,
			"currency":      business.Currency,
			"role":          workspace.Role,
			"status":        workspace.Status,
			"permissions":   workspace.Permissions,
			"joined_at":     workspace.JoinedAt,
		},
		"subscription": entitlements,
	})
}

func (handler *Handler) Get(c fiber.Ctx) error {
	userID, ok := c.Locals("user_id").(uuid.UUID)
	if !ok {
		return apperrors.Unauthenticated(nil)
	}
	businessID, err := uuid.Parse(c.Params("businessID"))
	if err != nil {
		return apperrors.NotFound(err)
	}
	business, err := handler.service.GetForUser(c.Context(), userID, businessID)
	if err != nil {
		return err
	}
	return c.JSON(businessResponse(business))
}

func (handler *Handler) GetAll(c fiber.Ctx) error {
	userID, ok := c.Locals("user_id").(uuid.UUID)
	if !ok {
		return apperrors.Unauthenticated(nil)
	}
	businesses, err := handler.service.ListForUser(c.Context(), userID)
	if err != nil {
		return err
	}
	response := make([]dto.BusinessResponse, 0, len(businesses))
	for index := range businesses {
		response = append(response, businessResponse(&businesses[index]))
	}
	return c.JSON(response)
}

func (handler *Handler) Update(c fiber.Ctx) error {
	userID, ok := c.Locals("user_id").(uuid.UUID)
	if !ok {
		return apperrors.Unauthenticated(nil)
	}
	businessID, err := uuid.Parse(c.Params("businessID"))
	if err != nil {
		return apperrors.NotFound(err)
	}
	var request dto.UpdateBusinessRequest
	if err := c.Bind().JSON(&request); err != nil {
		return apperrors.Invalid(fmt.Errorf("invalid JSON request"))
	}
	if err := request.Validate(); err != nil {
		return apperrors.Invalid(err)
	}
	var metadata *[]byte
	if request.Metadata != nil {
		value := []byte(*request.Metadata)
		metadata = &value
	}
	business, err := handler.service.UpdateForUser(c.Context(), userID, businessID, service.UpdateInput{
		Name:         request.Name,
		Description:  request.Description,
		BusinessType: request.BusinessType,
		Country:      request.Country,
		Currency:     request.Currency,
		Metadata:     metadata,
	})
	if err != nil {
		return err
	}
	return c.JSON(businessResponse(business))
}

func (handler *Handler) Delete(c fiber.Ctx) error {
	userID, ok := c.Locals("user_id").(uuid.UUID)
	if !ok {
		return apperrors.Unauthenticated(nil)
	}
	businessID, err := uuid.Parse(c.Params("businessID"))
	if err != nil {
		return apperrors.NotFound(err)
	}
	if err := handler.service.DeleteForUser(c.Context(), userID, businessID); err != nil {
		return err
	}
	return c.SendStatus(fiber.StatusNoContent)
}

func businessResponse(business *models.Business) dto.BusinessResponse {
	return dto.BusinessResponse{
		ID:           business.ID.String(),
		Name:         business.Name,
		Description:  business.Description,
		BusinessType: business.BusinessType,
		Country:      business.Country,
		Currency:     business.Currency,
		Metadata:     json.RawMessage(business.Metadata),
		Status:       string(business.Status),
		CreatedAt:    business.CreatedAt,
		UpdatedAt:    business.UpdatedAt,
	}
}

func (handler *Handler) WorkspaceLimit(c fiber.Ctx) error {
	userID, ok := c.Locals("user_id").(uuid.UUID)
	if !ok {
		return apperrors.Unauthenticated(nil)
	}
	allowance, err := handler.service.WorkspaceAllowance(c.Context(), userID)
	if err != nil {
		return err
	}
	return c.JSON(allowance)
}

func (handler *Handler) Create(c fiber.Ctx) error {
	userID, ok := c.Locals("user_id").(uuid.UUID)
	if !ok {
		return apperrors.Unauthenticated(nil)
	}
	var request dto.CreateBusinessRequest
	if err := c.Bind().JSON(&request); err != nil {
		return apperrors.Invalid(fmt.Errorf("invalid JSON request"))
	}
	if err := request.Validate(); err != nil {
		return apperrors.Invalid(err)
	}
	business, err := handler.service.CreateForUser(c.Context(), userID, service.CreateInput{
		Name:         request.Name,
		Description:  request.Description,
		BusinessType: request.BusinessType,
		Country:      request.Country,
		Currency:     request.Currency,
		Metadata:     models.JSONB(request.Metadata),
	})
	if err != nil {
		return err
	}
	return c.Status(fiber.StatusCreated).JSON(businessResponse(business))
}
