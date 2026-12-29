package conversations

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/gofiber/fiber/v3/middleware/sse"
	"github.com/google/uuid"

	apperrors "github.com/kuipid01/bizup/internal/platform/errors"
	"github.com/kuipid01/bizup/internal/platform/media"
)

type Handler struct {
	service       *Service
	media         media.Store
	secureCookies bool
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

func (h *Handler) Create(c fiber.Ctx) error {
	businessID, err := parseBusinessID(c)
	if err != nil {
		return err
	}
	var dto CreateConversationDTO
	if len(c.Body()) > 0 {
		if err := c.Bind().JSON(&dto); err != nil {
			return apperrors.Invalid(fmt.Errorf("invalid conversation"))
		}
	}
	var customerID *uuid.UUID
	if dto.CustomerID != "" {
		parsed, parseErr := uuid.Parse(dto.CustomerID)
		if parseErr != nil {
			return apperrors.Invalid(fmt.Errorf("invalid customer_id"))
		}
		customerID = &parsed
	}
	conv, err := h.service.CreateConversation(c.Context(), businessID, customerID)
	if err != nil {
		return err
	}
	return c.Status(fiber.StatusCreated).JSON(conv)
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

// Delete permanently removes one conversation and its messages, attachments,
// links, sessions and audit events. Linked orders stay and keep their own data.
func (h *Handler) Delete(c fiber.Ctx) error {
	businessID, err := parseBusinessID(c)
	if err != nil {
		return err
	}
	convID, err := uuid.Parse(c.Params("conversationId"))
	if err != nil {
		return apperrors.NotFound(fmt.Errorf("invalid conversation_id"))
	}
	attachmentURLs, err := h.service.DeleteConversation(c.Context(), businessID, convID)
	if err != nil {
		return err
	}
	if deleter, ok := h.media.(media.Deleter); ok {
		for _, attachmentURL := range attachmentURLs {
			url := strings.TrimSpace(attachmentURL)
			if url == "" || !strings.Contains(url, "/businesses/"+businessID.String()+"/") {
				continue
			}
			_ = deleter.Delete(c.Context(), url)
		}
	}
	return c.SendStatus(fiber.StatusNoContent)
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

// Messages returns a bounded page of the conversation, newest page first and
// still ordered oldest-to-newest for rendering.
func (h *Handler) Messages(c fiber.Ctx) error {
	businessID, err := parseBusinessID(c)
	if err != nil {
		return err
	}
	convID, err := uuid.Parse(c.Params("conversationId"))
	if err != nil {
		return apperrors.NotFound(fmt.Errorf("invalid conversation_id"))
	}
	if _, err := h.service.GetConversation(c.Context(), businessID, convID); err != nil {
		return err
	}
	limit := parseLimit(c.Query("limit"))
	if limit > 100 {
		limit = 100
	}
	messages, err := h.service.repo.ListMessagesBefore(c.Context(), convID, parseBefore(c.Query("before")), limit)
	if err != nil {
		return err
	}
	items := make([]ConversationMessage, 0, len(messages))
	for index := range messages {
		items = append(items, h.service.presentMessage(c.Context(), businessID, &messages[index]))
	}
	return c.JSON(fiber.Map{"items": items, "has_more": len(messages) == limit})
}

func (h *Handler) Events(c fiber.Ctx) error {
	businessID, err := parseBusinessID(c)
	if err != nil {
		return err
	}
	convID, err := uuid.Parse(c.Params("conversationId"))
	if err != nil {
		return apperrors.NotFound(fmt.Errorf("invalid conversation_id"))
	}
	if _, err := h.service.GetConversation(c.Context(), businessID, convID); err != nil {
		return err
	}
	events, unsubscribe := h.service.Subscribe(convID)
	return sse.New(sse.Config{Retry: 2 * time.Second, Handler: func(_ fiber.Ctx, stream *sse.Stream) error {
		defer unsubscribe()
		for {
			select {
			case event := <-events:
				if err := stream.Event(sse.Event{Name: event.Type, Data: event}); err != nil {
					return nil
				}
			case <-stream.Done():
				return nil
			}
		}
	}})(c)
}

func (h *Handler) Typing(c fiber.Ctx) error {
	businessID, err := parseBusinessID(c)
	if err != nil {
		return err
	}
	convID, err := uuid.Parse(c.Params("conversationId"))
	if err != nil {
		return apperrors.NotFound(fmt.Errorf("invalid conversation_id"))
	}
	if _, err := h.service.GetConversation(c.Context(), businessID, convID); err != nil {
		return err
	}
	h.service.PublishTyping(convID, "you")
	return c.SendStatus(fiber.StatusNoContent)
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
