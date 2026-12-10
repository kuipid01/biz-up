package deliveryhub

import (
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"

	apperrors "github.com/kuipid01/bizup/internal/platform/errors"
)

type Handler struct {
	service *Service
}

func NewHandler(service *Service) *Handler { return &Handler{service: service} }

func RegisterRoutes(router fiber.Router, h *Handler) {
	g := router.Group("/deliveries/hub")
	g.Get("", h.Get)
	g.Patch("", h.Update)
	g.Put("/methods/:method", h.SaveMethod)
	g.Put("/zones", h.SaveZones)
	g.Post("/go-live", h.GoLive)
	g.Post("/pause", h.Pause)
	g.Post("/resume", h.Resume)
	g.Post("/preview", h.Preview)
	g.Post("/test-quote", h.TestQuote)
	g.Post("/providers", h.ConnectProvider)
	g.Delete("/providers/:provider", h.DeleteProvider)
	g.Post("/providers/:provider/test", h.TestProvider)
	g.Get("/analytics", h.Analytics)
}

func (h *Handler) Analytics(c fiber.Ctx) error {
	businessID, err := businessID(c)
	if err != nil {
		return err
	}
	days := 30
	if raw := strings.TrimSpace(c.Query("days")); raw != "" {
		fmt.Sscanf(raw, "%d", &days)
	}
	view, err := h.service.Analytics(c.Context(), businessID, days)
	if err != nil {
		return fail(err)
	}
	return c.JSON(view)
}

func (h *Handler) ConnectProvider(c fiber.Ctx) error {
	businessID, err := businessID(c)
	if err != nil {
		return err
	}
	var input ProviderInput
	if err := c.Bind().JSON(&input); err != nil {
		return fiber.NewError(http.StatusBadRequest, "invalid request body")
	}
	hub, err := h.service.ConnectProvider(c.Context(), businessID, input)
	if err != nil {
		return fail(err)
	}
	return c.JSON(hub)
}

func (h *Handler) DeleteProvider(c fiber.Ctx) error {
	businessID, err := businessID(c)
	if err != nil {
		return err
	}
	hub, err := h.service.DeleteProvider(c.Context(), businessID, c.Params("provider"))
	if err != nil {
		return fail(err)
	}
	return c.JSON(hub)
}

func (h *Handler) TestProvider(c fiber.Ctx) error {
	businessID, err := businessID(c)
	if err != nil {
		return err
	}
	quote, err := h.service.TestProvider(c.Context(), businessID, c.Params("provider"))
	if err != nil {
		return fail(err)
	}
	return c.JSON(fiber.Map{"ok": true, "fee_minor": quote.FeeMinor, "currency": quote.Currency, "eta_minutes": quote.ETAMinutes, "provider_name": quote.ProviderName})
}

// RegisterPublicRoutes adds the provider webhook, which providers call without
// a store login. Each link's signature is the credential.
func RegisterPublicRoutes(router fiber.Router, h *Handler) {
	router.Post("/deliveries/hub/providers/:linkID/webhook", h.ProviderWebhook)
}

func (h *Handler) ProviderWebhook(c fiber.Ctx) error {
	linkID, err := uuid.Parse(c.Params("linkID"))
	if err != nil {
		return fiber.NewError(http.StatusBadRequest, "invalid provider link")
	}
	if err := h.service.ProcessProviderWebhook(c.Context(), linkID, c.Body(), c.Get("X-Delivery-Signature")); err != nil {
		return fail(err)
	}
	return c.JSON(fiber.Map{"ok": true})
}

func (h *Handler) Get(c fiber.Ctx) error {
	businessID, err := businessID(c)
	if err != nil {
		return err
	}
	hub, err := h.service.GetHub(c.Context(), businessID)
	if err != nil {
		return fail(err)
	}
	return c.JSON(hub)
}

func (h *Handler) Update(c fiber.Ctx) error {
	businessID, err := businessID(c)
	if err != nil {
		return err
	}
	var input UpdateSettingsInput
	if err := c.Bind().JSON(&input); err != nil {
		return fiber.NewError(http.StatusBadRequest, "invalid request body")
	}
	hub, err := h.service.UpdateSetup(c.Context(), businessID, input)
	if err != nil {
		return fail(err)
	}
	return c.JSON(hub)
}

func (h *Handler) SaveMethod(c fiber.Ctx) error {
	businessID, err := businessID(c)
	if err != nil {
		return err
	}
	hub, err := h.service.SaveMethod(c.Context(), businessID, c.Params("method"), c.Body())
	if err != nil {
		return fail(err)
	}
	return c.JSON(hub)
}

func (h *Handler) SaveZones(c fiber.Ctx) error {
	businessID, err := businessID(c)
	if err != nil {
		return err
	}
	var input ZonesInput
	if err := c.Bind().JSON(&input); err != nil {
		return fiber.NewError(http.StatusBadRequest, "invalid request body")
	}
	hub, err := h.service.SaveZones(c.Context(), businessID, input.Zones)
	if err != nil {
		return fail(err)
	}
	return c.JSON(hub)
}

func (h *Handler) GoLive(c fiber.Ctx) error {
	businessID, err := businessID(c)
	if err != nil {
		return err
	}
	hub, err := h.service.GoLive(c.Context(), businessID)
	if err != nil {
		return fail(err)
	}
	return c.JSON(hub)
}

func (h *Handler) Pause(c fiber.Ctx) error {
	businessID, err := businessID(c)
	if err != nil {
		return err
	}
	hub, err := h.service.Pause(c.Context(), businessID)
	if err != nil {
		return fail(err)
	}
	return c.JSON(hub)
}

func (h *Handler) Resume(c fiber.Ctx) error {
	businessID, err := businessID(c)
	if err != nil {
		return err
	}
	hub, err := h.service.Resume(c.Context(), businessID)
	if err != nil {
		return fail(err)
	}
	return c.JSON(hub)
}

func (h *Handler) Preview(c fiber.Ctx) error {
	businessID, err := businessID(c)
	if err != nil {
		return err
	}
	var input PreviewRequest
	if len(c.Body()) > 0 {
		if err := c.Bind().JSON(&input); err != nil {
			return fiber.NewError(http.StatusBadRequest, "invalid request body")
		}
	}
	preview, err := h.service.Preview(c.Context(), businessID, input.SubtotalMinor)
	if err != nil {
		return fail(err)
	}
	return c.JSON(preview)
}

func (h *Handler) TestQuote(c fiber.Ctx) error {
	businessID, err := businessID(c)
	if err != nil {
		return err
	}
	var input TestQuoteInput
	if err := c.Bind().JSON(&input); err != nil {
		return fiber.NewError(http.StatusBadRequest, "invalid request body")
	}
	result, err := h.service.TestQuote(c.Context(), businessID, input)
	if err != nil {
		return fail(err)
	}
	return c.JSON(result)
}

func businessID(c fiber.Ctx) (uuid.UUID, error) {
	if id, ok := c.Locals("business_id").(uuid.UUID); ok && id != uuid.Nil {
		return id, nil
	}
	raw := c.Params("businessID")
	if raw == "" {
		raw = c.Params("businessId")
	}
	id, err := uuid.Parse(strings.TrimSpace(raw))
	if err != nil {
		return uuid.Nil, fiber.NewError(http.StatusBadRequest, "invalid business ID")
	}
	return id, nil
}

func fail(err error) error {
	var incomplete *SetupIncompleteError
	if errors.As(err, &incomplete) {
		return fiber.NewError(http.StatusUnprocessableEntity, "delivery setup is incomplete")
	}
	if status, ok := apperrors.HTTPStatus(err); ok {
		return fiber.NewError(status, err.Error())
	}
	return fiber.NewError(http.StatusInternalServerError, "delivery setup failed")
}
