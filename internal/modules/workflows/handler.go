package workflows

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"

	apperrors "github.com/kuipid01/bizup/internal/platform/errors"
)

type Handler struct {
	service *Service
}

func NewHandler(service *Service) *Handler { return &Handler{service: service} }

// ─── Workflows ───────────────────────────────────────────────────────────────

func (h *Handler) ListWorkflows(c fiber.Ctx) error {
	businessID, err := businessFrom(c)
	if err != nil {
		return err
	}
	list, err := h.service.ListWorkflows(c.Context(), businessID, c.Query("status"))
	if err != nil {
		return mapError(err)
	}
	return c.JSON(fiber.Map{"workflows": list})
}

func (h *Handler) CreateWorkflow(c fiber.Ctx) error {
	businessID, err := businessFrom(c)
	if err != nil {
		return err
	}
	var in CreateWorkflowInput
	if err := c.Bind().JSON(&in); err != nil {
		return fiber.NewError(http.StatusBadRequest, "invalid request body")
	}
	w, err := h.service.CreateWorkflow(c.Context(), businessID, userFrom(c), in)
	if err != nil {
		return mapError(err)
	}
	return c.Status(http.StatusCreated).JSON(w)
}

// GenerateWorkflow turns a prompt into an unsaved graph draft. The builder
// persists it only when the merchant saves.
func (h *Handler) GenerateWorkflow(c fiber.Ctx) error {
	if _, err := businessFrom(c); err != nil {
		return err
	}
	var in GenerateWorkflowInput
	if err := c.Bind().JSON(&in); err != nil {
		return fiber.NewError(http.StatusBadRequest, "invalid request body")
	}
	result, err := h.service.GenerateWorkflow(in.Prompt)
	if err != nil {
		return mapError(err)
	}
	return c.JSON(result)
}

func (h *Handler) GetWorkflow(c fiber.Ctx) error {
	businessID, err := businessFrom(c)
	if err != nil {
		return err
	}
	workflowID, err := workflowParam(c)
	if err != nil {
		return err
	}
	w, err := h.service.GetWorkflow(c.Context(), businessID, workflowID)
	if err != nil {
		return mapError(err)
	}
	return c.JSON(w)
}

func (h *Handler) UpdateWorkflow(c fiber.Ctx) error {
	businessID, err := businessFrom(c)
	if err != nil {
		return err
	}
	workflowID, err := workflowParam(c)
	if err != nil {
		return err
	}
	var in UpdateWorkflowInput
	if err := c.Bind().JSON(&in); err != nil {
		return fiber.NewError(http.StatusBadRequest, "invalid request body")
	}
	w, err := h.service.UpdateWorkflow(c.Context(), businessID, workflowID, in)
	if err != nil {
		return mapError(err)
	}
	return c.JSON(w)
}

func (h *Handler) DeleteWorkflow(c fiber.Ctx) error {
	businessID, err := businessFrom(c)
	if err != nil {
		return err
	}
	workflowID, err := workflowParam(c)
	if err != nil {
		return err
	}
	if err := h.service.DeleteWorkflow(c.Context(), businessID, workflowID); err != nil {
		return mapError(err)
	}
	return c.SendStatus(http.StatusNoContent)
}

func (h *Handler) DuplicateWorkflow(c fiber.Ctx) error {
	businessID, err := businessFrom(c)
	if err != nil {
		return err
	}
	workflowID, err := workflowParam(c)
	if err != nil {
		return err
	}
	w, err := h.service.DuplicateWorkflow(c.Context(), businessID, workflowID, userFrom(c))
	if err != nil {
		return mapError(err)
	}
	return c.Status(http.StatusCreated).JSON(w)
}

func (h *Handler) ValidateWorkflow(c fiber.Ctx) error {
	businessID, err := businessFrom(c)
	if err != nil {
		return err
	}
	workflowID, err := workflowParam(c)
	if err != nil {
		return err
	}
	res, err := h.service.Validate(c.Context(), businessID, workflowID)
	if err != nil {
		return mapError(err)
	}
	return c.JSON(res)
}

func (h *Handler) ValidateGraph(c fiber.Ctx) error {
	businessID, err := businessFrom(c)
	if err != nil {
		return err
	}
	var g Graph
	if err := c.Bind().JSON(&g); err != nil {
		return fiber.NewError(http.StatusBadRequest, "invalid graph body")
	}
	return c.JSON(h.service.ValidateGraph(c.Context(), businessID, g))
}

func (h *Handler) PublishWorkflow(c fiber.Ctx) error {
	businessID, err := businessFrom(c)
	if err != nil {
		return err
	}
	workflowID, err := workflowParam(c)
	if err != nil {
		return err
	}
	w, res, err := h.service.Publish(c.Context(), businessID, workflowID, userFrom(c))
	if err != nil {
		if len(res.Errors) > 0 {
			return c.Status(http.StatusBadRequest).JSON(res)
		}
		return mapError(err)
	}
	return c.JSON(fiber.Map{"workflow": w, "validation": res})
}

func (h *Handler) DisableWorkflow(c fiber.Ctx) error {
	businessID, err := businessFrom(c)
	if err != nil {
		return err
	}
	workflowID, err := workflowParam(c)
	if err != nil {
		return err
	}
	w, err := h.service.Disable(c.Context(), businessID, workflowID)
	if err != nil {
		return mapError(err)
	}
	return c.JSON(w)
}

func (h *Handler) TestWorkflow(c fiber.Ctx) error {
	businessID, err := businessFrom(c)
	if err != nil {
		return err
	}
	workflowID, err := workflowParam(c)
	if err != nil {
		return err
	}
	var in TestWorkflowInput
	_ = c.Bind().JSON(&in)
	exec, err := h.service.Test(c.Context(), businessID, workflowID, in.Sample)
	if err != nil {
		return mapError(err)
	}
	return c.JSON(exec)
}

// ─── Executions ──────────────────────────────────────────────────────────────

func (h *Handler) ListExecutions(c fiber.Ctx) error {
	businessID, err := businessFrom(c)
	if err != nil {
		return err
	}
	var workflowID uuid.UUID
	if raw := c.Query("workflow_id"); raw != "" {
		workflowID, _ = uuid.Parse(raw)
	}
	limit, _ := strconv.Atoi(c.Query("limit", "50"))
	offset, _ := strconv.Atoi(c.Query("offset", "0"))
	list, total, err := h.service.ListExecutions(c.Context(), businessID, workflowID, c.Query("status"), limit, offset)
	if err != nil {
		return mapError(err)
	}
	return c.JSON(fiber.Map{"executions": list, "total": total})
}

func (h *Handler) GetExecution(c fiber.Ctx) error {
	businessID, err := businessFrom(c)
	if err != nil {
		return err
	}
	executionID, err := uuid.Parse(c.Params("executionID"))
	if err != nil {
		return fiber.NewError(http.StatusBadRequest, "invalid execution ID")
	}
	exec, err := h.service.GetExecution(c.Context(), businessID, executionID)
	if err != nil {
		return mapError(err)
	}
	return c.JSON(exec)
}

func (h *Handler) RetryExecution(c fiber.Ctx) error {
	businessID, err := businessFrom(c)
	if err != nil {
		return err
	}
	executionID, err := uuid.Parse(c.Params("executionID"))
	if err != nil {
		return fiber.NewError(http.StatusBadRequest, "invalid execution ID")
	}
	exec, err := h.service.Retry(c.Context(), businessID, executionID)
	if err != nil {
		return mapError(err)
	}
	return c.JSON(exec)
}

func (h *Handler) CancelExecution(c fiber.Ctx) error {
	businessID, err := businessFrom(c)
	if err != nil {
		return err
	}
	executionID, err := uuid.Parse(c.Params("executionID"))
	if err != nil {
		return fiber.NewError(http.StatusBadRequest, "invalid execution ID")
	}
	exec, err := h.service.Cancel(c.Context(), businessID, executionID)
	if err != nil {
		return mapError(err)
	}
	return c.JSON(exec)
}

// ─── Riders ──────────────────────────────────────────────────────────────────

func (h *Handler) ListRiders(c fiber.Ctx) error {
	businessID, err := businessFrom(c)
	if err != nil {
		return err
	}
	activeOnly := c.Query("active") == "true"
	list, err := h.service.ListRiders(c.Context(), businessID, activeOnly)
	if err != nil {
		return mapError(err)
	}
	return c.JSON(fiber.Map{"riders": list})
}

func (h *Handler) CreateRider(c fiber.Ctx) error {
	businessID, err := businessFrom(c)
	if err != nil {
		return err
	}
	var in CreateRiderInput
	if err := c.Bind().JSON(&in); err != nil {
		return fiber.NewError(http.StatusBadRequest, "invalid request body")
	}
	rider, err := h.service.CreateRider(c.Context(), businessID, in)
	if err != nil {
		return mapError(err)
	}
	return c.Status(http.StatusCreated).JSON(rider)
}

func (h *Handler) UpdateRider(c fiber.Ctx) error {
	businessID, err := businessFrom(c)
	if err != nil {
		return err
	}
	riderID, err := uuid.Parse(c.Params("riderID"))
	if err != nil {
		return fiber.NewError(http.StatusBadRequest, "invalid rider ID")
	}
	var in UpdateRiderInput
	if err := c.Bind().JSON(&in); err != nil {
		return fiber.NewError(http.StatusBadRequest, "invalid request body")
	}
	rider, err := h.service.UpdateRider(c.Context(), businessID, riderID, in)
	if err != nil {
		return mapError(err)
	}
	return c.JSON(rider)
}

// ─── Providers ───────────────────────────────────────────────────────────────

func (h *Handler) ListProviders(c fiber.Ctx) error {
	businessID, err := businessFrom(c)
	if err != nil {
		return err
	}
	list, err := h.service.ListProviders(c.Context(), businessID)
	if err != nil {
		return mapError(err)
	}
	return c.JSON(fiber.Map{"providers": list})
}

func (h *Handler) ConnectProvider(c fiber.Ctx) error {
	businessID, err := businessFrom(c)
	if err != nil {
		return err
	}
	var in ConnectProviderInput
	_ = c.Bind().JSON(&in)
	p, err := h.service.ConnectProvider(c.Context(), businessID, c.Params("slug"), in.Name, in.Credentials)
	if err != nil {
		return mapError(err)
	}
	return c.JSON(p)
}

func (h *Handler) ProviderCatalogue(c fiber.Ctx) error {
	return c.JSON(fiber.Map{"providers": ProviderCatalogue()})
}

// ShippingProviders reports which carriers can serve a lane, with the reason
// every locked provider is locked.
func (h *Handler) ShippingProviders(c fiber.Ctx) error {
	businessID, err := businessFrom(c)
	if err != nil {
		return err
	}
	view, err := h.service.ShippingProviders(c.Context(), businessID, c.Query("origin"), c.Query("destination"))
	if err != nil {
		return mapError(err)
	}
	return c.JSON(view)
}

// ActivateProvider switches on a carrier paid for by Biztika's own account.
func (h *Handler) ActivateProvider(c fiber.Ctx) error {
	businessID, err := businessFrom(c)
	if err != nil {
		return err
	}
	provider, message, warnings, err := h.service.ActivateProvider(c.Context(), businessID, c.Params("slug"))
	if err != nil {
		return mapError(err)
	}
	return c.JSON(fiber.Map{"provider": provider, "message": message, "warnings": warnings})
}

// ProviderSetupOptions lists the carrier's saved addresses and packages.
func (h *Handler) ProviderSetupOptions(c fiber.Ctx) error {
	businessID, err := businessFrom(c)
	if err != nil {
		return err
	}
	setup, err := h.service.ProviderSetupOptions(c.Context(), businessID, c.Params("slug"), c.Query("refresh") == "true")
	if err != nil {
		return mapError(err)
	}
	return c.JSON(setup)
}

// ShippingAddresses lists the addresses the merchant saved in Biztika.
func (h *Handler) ShippingAddresses(c fiber.Ctx) error {
	businessID, err := businessFrom(c)
	if err != nil {
		return err
	}
	addresses, err := h.service.ShippingAddresses(c.Context(), businessID)
	if err != nil {
		return mapError(err)
	}
	return c.JSON(fiber.Map{"addresses": addresses})
}

// CreateShippingAddress saves an address in Biztika so every carrier can use it.
func (h *Handler) CreateShippingAddress(c fiber.Ctx) error {
	businessID, err := businessFrom(c)
	if err != nil {
		return err
	}
	var in AddressInput
	if err := c.Bind().JSON(&in); err != nil {
		return fiber.NewError(http.StatusBadRequest, "invalid request body")
	}
	address, err := h.service.CreateShippingAddress(c.Context(), businessID, in)
	if err != nil {
		return mapError(err)
	}
	return c.JSON(fiber.Map{"address": address})
}

// UpdateShippingAddress edits a saved address in Biztika.
func (h *Handler) UpdateShippingAddress(c fiber.Ctx) error {
	businessID, err := businessFrom(c)
	if err != nil {
		return err
	}
	var in AddressInput
	if err := c.Bind().JSON(&in); err != nil {
		return fiber.NewError(http.StatusBadRequest, "invalid request body")
	}
	address, notes, err := h.service.UpdateShippingAddress(c.Context(), businessID, c.Params("addressId"), in)
	if err != nil {
		return mapError(err)
	}
	return c.JSON(fiber.Map{"address": address, "notes": notes})
}

// DeleteShippingAddress removes a saved address from Biztika.
func (h *Handler) DeleteShippingAddress(c fiber.Ctx) error {
	businessID, err := businessFrom(c)
	if err != nil {
		return err
	}
	if err := h.service.DeleteShippingAddress(c.Context(), businessID, c.Params("addressId")); err != nil {
		return mapError(err)
	}
	return c.JSON(fiber.Map{"ok": true})
}

// CreateProviderAddress adds a pickup/delivery address on the carrier account.
func (h *Handler) CreateProviderAddress(c fiber.Ctx) error {
	businessID, err := businessFrom(c)
	if err != nil {
		return err
	}
	var in AddressInput
	if err := c.Bind().JSON(&in); err != nil {
		return fiber.NewError(http.StatusBadRequest, "invalid request body")
	}
	address, err := h.service.CreateProviderAddress(c.Context(), businessID, c.Params("slug"), in)
	if err != nil {
		return mapError(err)
	}
	return c.JSON(fiber.Map{"address": address})
}

// SaveProviderSetup stores the merchant's pickup address, package and zone map.
func (h *Handler) SaveProviderSetup(c fiber.Ctx) error {
	businessID, err := businessFrom(c)
	if err != nil {
		return err
	}
	var in ShippingSetupInput
	if err := c.Bind().JSON(&in); err != nil {
		return fiber.NewError(http.StatusBadRequest, "invalid request body")
	}
	provider, warnings, err := h.service.SaveProviderSetup(c.Context(), businessID, c.Params("slug"), in)
	if err != nil {
		return mapError(err)
	}
	return c.JSON(fiber.Map{"provider": provider, "warnings": warnings})
}

// DeactivateProvider switches a carrier off without deleting its settings.
func (h *Handler) DeactivateProvider(c fiber.Ctx) error {
	businessID, err := businessFrom(c)
	if err != nil {
		return err
	}
	provider, err := h.service.DeactivateProvider(c.Context(), businessID, c.Params("slug"))
	if err != nil {
		return mapError(err)
	}
	return c.JSON(fiber.Map{"provider": provider})
}

func (h *Handler) DiscoverProvider(c fiber.Ctx) error {
	businessID, err := businessFrom(c)
	if err != nil {
		return err
	}
	var in DiscoverProviderInput
	if err := c.Bind().JSON(&in); err != nil {
		return fiber.NewError(http.StatusBadRequest, "invalid request body")
	}
	setup, err := h.service.DiscoverProvider(c.Context(), businessID, c.Params("slug"), in.Credentials)
	if err != nil {
		return mapError(err)
	}
	return c.JSON(setup)
}

func (h *Handler) TrackShipment(c fiber.Ctx) error {
	businessID, err := businessFrom(c)
	if err != nil {
		return err
	}
	result, err := h.service.TrackShipment(c.Context(), businessID, c.Params("slug"), c.Params("shipmentID"))
	if err != nil {
		return mapError(err)
	}
	return c.JSON(result)
}

func (h *Handler) DisconnectProvider(c fiber.Ctx) error {
	businessID, err := businessFrom(c)
	if err != nil {
		return err
	}
	if err := h.service.DisconnectProvider(c.Context(), businessID, c.Params("slug")); err != nil {
		return mapError(err)
	}
	return c.SendStatus(http.StatusNoContent)
}

func (h *Handler) TestProvider(c fiber.Ctx) error {
	businessID, err := businessFrom(c)
	if err != nil {
		return err
	}
	p, message, err := h.service.TestProvider(c.Context(), businessID, c.Params("slug"))
	if err != nil {
		return mapError(err)
	}
	return c.JSON(fiber.Map{"ok": true, "provider": p, "message": message})
}

// ─── Delivery quotes ─────────────────────────────────────────────────────────

func (h *Handler) RequestQuotes(c fiber.Ctx) error {
	businessID, err := businessFrom(c)
	if err != nil {
		return err
	}
	var in struct {
		Zone       string `json:"zone"`
		TotalMinor int64  `json:"total_minor"`
	}
	_ = c.Bind().JSON(&in)
	quotes, err := h.service.RequestQuotes(c.Context(), businessID, in.Zone, in.TotalMinor)
	if err != nil {
		return mapError(err)
	}
	return c.JSON(fiber.Map{"quotes": quotes, "simulated": false})
}

func (h *Handler) BookDelivery(c fiber.Ctx) error {
	businessID, err := businessFrom(c)
	if err != nil {
		return err
	}
	var in struct {
		QuoteID string `json:"quote_id"`
	}
	if err := c.Bind().JSON(&in); err != nil {
		return fiber.NewError(http.StatusBadRequest, "invalid request body")
	}
	booking, err := h.service.BookDelivery(c.Context(), businessID, in.QuoteID)
	if err != nil {
		return mapError(err)
	}
	return c.JSON(booking)
}

// DeliveryWebhook receives carrier status callbacks. It is public because a
// carrier cannot present a business session; the raw body is verified against
// the booking's own carrier account before any shipment row changes.
func (h *Handler) DeliveryWebhook(c fiber.Ctx) error {
	provider := strings.ToLower(strings.TrimSpace(c.Params("provider")))
	signature := c.Get("x-ship-signature")
	if provider == ProviderTerminalAfrica {
		signature = c.Get("X-Terminal-Signature")
	}
	if err := h.service.ApplyDeliveryWebhook(c.Context(), provider, c.Body(), signature); err != nil {
		return mapError(err)
	}
	return c.JSON(fiber.Map{"status": "accepted"})
}

// ─── Catalogue and metrics ───────────────────────────────────────────────────

func (h *Handler) Catalogue(c fiber.Ctx) error {
	return c.JSON(fiber.Map{"nodes": Catalogue()})
}

func (h *Handler) Metrics(c fiber.Ctx) error {
	return c.JSON(h.service.Metrics().Snapshot())
}

// ─── Helpers ─────────────────────────────────────────────────────────────────

func businessFrom(c fiber.Ctx) (uuid.UUID, error) {
	if id, ok := c.Locals("business_id").(uuid.UUID); ok && id != uuid.Nil {
		return id, nil
	}
	raw := c.Params("businessID")
	if raw == "" {
		raw = c.Params("businessId")
	}
	id, err := uuid.Parse(raw)
	if err != nil {
		return uuid.Nil, fiber.NewError(http.StatusBadRequest, "invalid business ID")
	}
	return id, nil
}

func userFrom(c fiber.Ctx) *uuid.UUID {
	if id, ok := c.Locals("user_id").(uuid.UUID); ok && id != uuid.Nil {
		return &id
	}
	return nil
}

func workflowParam(c fiber.Ctx) (uuid.UUID, error) {
	id, err := uuid.Parse(c.Params("workflowID"))
	if err != nil {
		return uuid.Nil, fiber.NewError(http.StatusBadRequest, "invalid workflow ID")
	}
	return id, nil
}

func mapError(err error) error {
	if status, ok := apperrors.HTTPStatus(err); ok {
		return fiber.NewError(status, err.Error())
	}
	return fiber.NewError(http.StatusInternalServerError, "internal error")
}
