package wallets

import (
	"net/http"
	"strconv"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"

	apperrors "github.com/kuipid01/bizup/internal/platform/errors"
)

type Handler struct {
	service *Service
}

func NewHandler(service *Service) *Handler { return &Handler{service: service} }

func (h *Handler) Summary(c fiber.Ctx) error {
	businessID, err := businessFrom(c)
	if err != nil {
		return err
	}
	summary, err := h.service.Summary(c.Context(), businessID)
	if err != nil {
		return mapError(err)
	}
	return c.JSON(summary)
}

func (h *Handler) Transactions(c fiber.Ctx) error {
	businessID, err := businessFrom(c)
	if err != nil {
		return err
	}
	limit, _ := strconv.Atoi(c.Query("limit", "50"))
	offset, _ := strconv.Atoi(c.Query("offset", "0"))
	rows, total, err := h.service.Transactions(c.Context(), businessID, limit, offset, c.Query("search"), c.Query("kind"))
	if err != nil {
		return mapError(err)
	}
	stats, err := h.service.TransactionStats(c.Context(), businessID)
	if err != nil {
		return mapError(err)
	}
	return c.JSON(fiber.Map{"transactions": rows, "total": total, "limit": limit, "offset": offset, "stats": stats})
}

type fundInput struct {
	AmountMinor int64  `json:"amount_minor"`
	Email       string `json:"email"`
}

func (h *Handler) Fund(c fiber.Ctx) error {
	businessID, err := businessFrom(c)
	if err != nil {
		return err
	}
	var in fundInput
	if err := c.Bind().JSON(&in); err != nil {
		return fiber.NewError(http.StatusBadRequest, "invalid request body")
	}
	funding, err := h.service.StartFunding(c.Context(), businessID, in.AmountMinor, in.Email)
	if err != nil {
		return mapError(err)
	}
	return c.Status(http.StatusCreated).JSON(funding)
}

type verifyInput struct {
	Reference string `json:"reference"`
}

func (h *Handler) VerifyFunding(c fiber.Ctx) error {
	businessID, err := businessFrom(c)
	if err != nil {
		return err
	}
	var in verifyInput
	if err := c.Bind().JSON(&in); err != nil {
		return fiber.NewError(http.StatusBadRequest, "invalid request body")
	}
	wallet, txn, err := h.service.VerifyFunding(c.Context(), businessID, in.Reference)
	if err != nil {
		return mapError(err)
	}
	return c.JSON(fiber.Map{"wallet": wallet, "transaction": txn})
}

// HandleWebhook is public; authenticity comes from the Paystack signature.
func (h *Handler) HandleWebhook(c fiber.Ctx) error {
	body := c.Body()
	if err := h.service.HandleWebhook(c.Context(), body, c.Get("x-paystack-signature")); err != nil {
		return fiber.NewError(http.StatusBadRequest, err.Error())
	}
	return c.JSON(fiber.Map{"status": "ok"})
}

// HandleDPOWebhook is public; the callback is verified against DPO before the
// wallet is credited, because DPO notifications are not signed.
func (h *Handler) HandleDPOWebhook(c fiber.Ctx) error {
	if err := h.service.HandleDPOWebhook(c.Context(), c.Body()); err != nil {
		return fiber.NewError(http.StatusBadRequest, err.Error())
	}
	return c.JSON(fiber.Map{"status": "ok"})
}

func businessFrom(c fiber.Ctx) (uuid.UUID, error) {
	if id, ok := c.Locals("business_id").(uuid.UUID); ok && id != uuid.Nil {
		return id, nil
	}
	id, err := uuid.Parse(c.Params("businessID"))
	if err != nil {
		return uuid.Nil, fiber.NewError(http.StatusBadRequest, "invalid business ID")
	}
	return id, nil
}

func mapError(err error) error {
	if status, ok := apperrors.HTTPStatus(err); ok {
		return fiber.NewError(status, err.Error())
	}
	return fiber.NewError(http.StatusInternalServerError, "internal error")
}
