package conversations

import (
	"fmt"
	"strconv"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"

	apperrors "github.com/kuipid01/bizup/internal/platform/errors"
)

type Handler struct {
	service *Service
}

func NewHandler(service *Service) *Handler {
	return &Handler{service: service}
}

func parseBusinessID(c fiber.Ctx) (uuid.UUID, error) {
	if id, ok := c.Locals("business_id").(uuid.UUID); ok && id != uuid.Nil {
		return id, nil
	}
	idStr := c.Params("businessId")
	if idStr == "" {
		idStr = c.Params("businessID")
	}
	id, err := uuid.Parse(idStr)
	if err != nil || id == uuid.Nil {
		return uuid.Nil, apperrors.Invalid(fmt.Errorf("business_id is required"))
	}
	return id, nil
}

// List returns the inbox conversation threads.
func (h *Handler) List(c fiber.Ctx) error {
	businessID, err := parseBusinessID(c)
	if err != nil {
		return err
	}

	limit, _ := strconv.Atoi(c.Query("limit", "20"))
	offset, _ := strconv.Atoi(c.Query("offset", "0"))
	status := c.Query("status", "all")
	search := c.Query("search", "")

	resp, err := h.service.ListConversations(c.Context(), businessID, ConversationFilter{
		Status: status,
		Search: search,
		Limit:  limit,
		Offset: offset,
	})
	if err != nil {
		return err
	}
	return c.JSON(resp)
}

// Get returns a single conversation thread with all its messages and customer info.
func (h *Handler) Get(c fiber.Ctx) error {
	businessID, err := parseBusinessID(c)
	if err != nil {
		return err
	}

	convID, err := uuid.Parse(c.Params("conversationId"))
	if err != nil {
		return apperrors.NotFound(fmt.Errorf("invalid conversation_id"))
	}

	conv, err := h.service.GetConversation(c.Context(), businessID, convID)
	if err != nil {
		return err
	}
	return c.JSON(conv)
}

// Reply sends a message from the merchant to the customer.
func (h *Handler) Reply(c fiber.Ctx) error {
	businessID, err := parseBusinessID(c)
	if err != nil {
		return err
	}

	convID, err := uuid.Parse(c.Params("conversationId"))
	if err != nil {
		return apperrors.NotFound(fmt.Errorf("invalid conversation_id"))
	}

	var dto SendMessageDTO
	if err := c.Bind().JSON(&dto); err != nil {
		return apperrors.Invalid(fmt.Errorf("invalid request body: %w", err))
	}

	msg, err := h.service.SendMerchantReply(c.Context(), businessID, convID, dto)
	if err != nil {
		return err
	}
	return c.Status(fiber.StatusCreated).JSON(msg)
}

// UpdateStatus changes the conversation status (e.g. human takeover, closed, assistant).
func (h *Handler) UpdateStatus(c fiber.Ctx) error {
	businessID, err := parseBusinessID(c)
	if err != nil {
		return err
	}

	convID, err := uuid.Parse(c.Params("conversationId"))
	if err != nil {
		return apperrors.NotFound(fmt.Errorf("invalid conversation_id"))
	}

	var dto UpdateConversationStatusDTO
	if err := c.Bind().JSON(&dto); err != nil {
		return apperrors.Invalid(fmt.Errorf("invalid request body: %w", err))
	}

	conv, err := h.service.UpdateStatus(c.Context(), businessID, convID, dto)
	if err != nil {
		return err
	}
	return c.JSON(conv)
}

// MarkAsRead clears the unread badge for this thread.
func (h *Handler) MarkAsRead(c fiber.Ctx) error {
	businessID, err := parseBusinessID(c)
	if err != nil {
		return err
	}

	convID, err := uuid.Parse(c.Params("conversationId"))
	if err != nil {
		return apperrors.NotFound(fmt.Errorf("invalid conversation_id"))
	}

	if err := h.service.MarkAsRead(c.Context(), businessID, convID); err != nil {
		return err
	}
	return c.SendStatus(fiber.StatusNoContent)
}

