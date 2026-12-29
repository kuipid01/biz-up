package handler

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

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

// DeletionVerifier re-checks the owner account before workspace deletion.
type DeletionVerifier interface {
	VerifyDeletionConfirmation(ctx context.Context, userID uuid.UUID, password string) error
}

type Handler struct {
	service          *service.Service
	entitlements     EntitlementResolver
	deletionVerifier DeletionVerifier
}

func New(service *service.Service) *Handler {
	return &Handler{service: service}
}

// SetEntitlements wires the billing service after startup so the workspace
// context can return the business's own subscription state.
func (handler *Handler) SetEntitlements(resolver EntitlementResolver) {
	handler.entitlements = resolver
}

// SetDeletionVerifier wires password re-verification for workspace deletion.
func (handler *Handler) SetDeletionVerifier(verifier DeletionVerifier) {
	handler.deletionVerifier = verifier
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

// Delete requests voluntary workspace deletion. It does not delete at once:
// it requires the owner's password (when the account has one), the exact
// workspace name, then starts the seven-day recovery window.
func (handler *Handler) Delete(c fiber.Ctx) error {
	userID, ok := c.Locals("user_id").(uuid.UUID)
	if !ok {
		return apperrors.Unauthenticated(nil)
	}
	businessID, err := uuid.Parse(c.Params("businessID"))
	if err != nil {
		return apperrors.NotFound(err)
	}
	var request dto.DeleteWorkspaceRequest
	if len(c.Body()) > 0 {
		if err := c.Bind().JSON(&request); err != nil {
			return apperrors.Invalid(fmt.Errorf("invalid JSON request"))
		}
	}
	if handler.deletionVerifier != nil {
		if err := handler.deletionVerifier.VerifyDeletionConfirmation(c.Context(), userID, request.Password); err != nil {
			return err
		}
	}
	business, err := handler.service.RequestDeletionForUser(c.Context(), userID, businessID, request.ConfirmName)
	if err != nil {
		return err
	}
	return c.Status(fiber.StatusAccepted).JSON(businessResponse(business))
}

// CreateExport queues an asynchronous workspace export ZIP for an owner or
// admin. The download link expires after 24 hours.
func (handler *Handler) CreateExport(c fiber.Ctx) error {
	userID, ok := c.Locals("user_id").(uuid.UUID)
	if !ok {
		return apperrors.Unauthenticated(nil)
	}
	businessID, err := uuid.Parse(c.Params("businessID"))
	if err != nil {
		return apperrors.NotFound(err)
	}
	export, err := handler.service.RequestExport(c.Context(), userID, businessID)
	if err != nil {
		return err
	}
	return c.Status(fiber.StatusAccepted).JSON(export)
}

// GetExport returns the status of one export for a workspace owner or admin.
func (handler *Handler) GetExport(c fiber.Ctx) error {
	userID, ok := c.Locals("user_id").(uuid.UUID)
	if !ok {
		return apperrors.Unauthenticated(nil)
	}
	businessID, err := uuid.Parse(c.Params("businessID"))
	if err != nil {
		return apperrors.NotFound(err)
	}
	exportID, err := uuid.Parse(c.Params("exportID"))
	if err != nil {
		return apperrors.NotFound(err)
	}
	export, err := handler.service.ExportStatus(c.Context(), userID, businessID, exportID)
	if err != nil {
		return err
	}
	return c.JSON(export)
}

// DownloadExport serves a completed, unexpired export ZIP to a workspace owner
// or admin. The file path is derived from the export ID inside the server's
// export directory.
func (handler *Handler) DownloadExport(c fiber.Ctx) error {
	userID, ok := c.Locals("user_id").(uuid.UUID)
	if !ok {
		return apperrors.Unauthenticated(nil)
	}
	businessID, err := uuid.Parse(c.Params("businessID"))
	if err != nil {
		return apperrors.NotFound(err)
	}
	exportID, err := uuid.Parse(c.Params("exportID"))
	if err != nil {
		return apperrors.NotFound(err)
	}
	export, path, err := handler.service.DownloadExport(c.Context(), userID, businessID, exportID)
	if err != nil {
		return err
	}
	filename := fmt.Sprintf("biztika-workspace-export-%s.zip", export.CreatedAt.UTC().Format("2006-01-02"))
	c.Set(fiber.HeaderContentType, "application/zip")
	c.Set(fiber.HeaderContentDisposition, `attachment; filename="`+filename+`"`)
	c.Set(fiber.HeaderCacheControl, "private, no-store")
	return c.SendFile(path)
}

// Export downloads the workspace data as JSON for an owner or admin.
func (handler *Handler) Export(c fiber.Ctx) error {
	userID, ok := c.Locals("user_id").(uuid.UUID)
	if !ok {
		return apperrors.Unauthenticated(nil)
	}
	businessID, err := uuid.Parse(c.Params("businessID"))
	if err != nil {
		return apperrors.NotFound(err)
	}
	payload, err := handler.service.ExportForUser(c.Context(), userID, businessID)
	if err != nil {
		return err
	}
	filename := fmt.Sprintf("biztika-workspace-export-%s.json", time.Now().UTC().Format("2006-01-02"))
	c.Set(fiber.HeaderContentDisposition, `attachment; filename="`+filename+`"`)
	return c.JSON(payload)
}

// PendingDeletions lists workspaces in the recovery window that the signed-in
// owner can restore. It is registered outside the active workspace middleware.
func (handler *Handler) PendingDeletions(c fiber.Ctx) error {
	userID, ok := c.Locals("user_id").(uuid.UUID)
	if !ok {
		return apperrors.Unauthenticated(nil)
	}
	workspaces, err := handler.service.PendingDeletionsForOwner(c.Context(), userID)
	if err != nil {
		return err
	}
	out := make([]dto.BusinessResponse, 0, len(workspaces))
	for i := range workspaces {
		out = append(out, businessResponse(&workspaces[i]))
	}
	return c.JSON(fiber.Map{"workspaces": out})
}

// CancelDeletion restores a workspace while its recovery window is open.
func (handler *Handler) CancelDeletion(c fiber.Ctx) error {
	userID, ok := c.Locals("user_id").(uuid.UUID)
	if !ok {
		return apperrors.Unauthenticated(nil)
	}
	businessID, err := uuid.Parse(c.Params("businessID"))
	if err != nil {
		return apperrors.NotFound(err)
	}
	business, err := handler.service.CancelDeletionForUser(c.Context(), userID, businessID)
	if err != nil {
		return err
	}
	return c.JSON(businessResponse(business))
}

func businessResponse(business *models.Business) dto.BusinessResponse {
	return dto.BusinessResponse{
		ID:                   business.ID.String(),
		Name:                 business.Name,
		Description:          business.Description,
		BusinessType:         business.BusinessType,
		Country:              business.Country,
		Currency:             business.Currency,
		Metadata:             json.RawMessage(business.Metadata),
		Status:               string(business.Status),
		DeletionRequestedAt:  business.DeletionRequestedAt,
		DeletionScheduledFor: business.DeletionScheduledFor,
		CreatedAt:            business.CreatedAt,
		UpdatedAt:            business.UpdatedAt,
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
