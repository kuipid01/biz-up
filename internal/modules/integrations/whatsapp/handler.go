package whatsapp

import (
	"fmt"
	"strings"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"

	"github.com/kuipid01/bizup/internal/database/models"
	"github.com/kuipid01/bizup/internal/modules/integrations/whatsapp/twilio"
	apperrors "github.com/kuipid01/bizup/internal/platform/errors"
)

type Handler struct {
	service         *Service
	developerLookup DeveloperUserLookup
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
	if idStr == "" {
		idStr = c.Query("business_id")
	}
	id, err := uuid.Parse(idStr)
	if err != nil || id == uuid.Nil {
		return uuid.Nil, apperrors.Invalid(fmt.Errorf("business_id is required"))
	}
	return id, nil
}

// ProvisionManaged provisions an instant Biztika-managed dedicated WhatsApp line for the business.
func (h *Handler) ProvisionManaged(c fiber.Ctx) error {
	businessID, err := parseBusinessID(c)
	if err != nil {
		return err
	}

	var req ProvisionManagedRequest
	_ = c.Bind().JSON(&req)

	resp, err := h.service.ProvisionManagedNumber(c.Context(), businessID, req.DisplayName)
	if err != nil {
		return err
	}
	return c.Status(fiber.StatusCreated).JSON(resp)
}

// ConnectTwilio connects a merchant's own Twilio account for WhatsApp messaging.
func (h *Handler) ConnectTwilio(c fiber.Ctx) error {
	businessID, err := parseBusinessID(c)
	if err != nil {
		return err
	}

	var req ConnectTwilioRequest
	if err := c.Bind().JSON(&req); err != nil {
		return apperrors.Invalid(fmt.Errorf("invalid request body: %w", err))
	}
	req.BusinessID = businessID

	// Auto-detect public webhook host if not explicitly provided
	if req.WebhookBaseURL == "" {
		scheme := c.Protocol()
		host := c.Host()
		if host != "" {
			req.WebhookBaseURL = fmt.Sprintf("%s://%s", scheme, host)
		}
	}

	resp, err := h.service.ConnectTwilio(c.Context(), req)
	if err != nil {
		return err
	}
	return c.Status(fiber.StatusCreated).JSON(resp)
}

// GetTwilioStatus returns the current business Twilio connection status.
func (h *Handler) GetTwilioStatus(c fiber.Ctx) error {
	businessID, err := parseBusinessID(c)
	if err != nil {
		return err
	}

	status, err := h.service.GetTwilioStatus(c.Context(), businessID)
	if err != nil {
		return err
	}
	return c.JSON(status)
}

// GetStatus returns every WhatsApp connection for the business.
func (h *Handler) GetStatus(c fiber.Ctx) error {
	businessID, err := parseBusinessID(c)
	if err != nil {
		return err
	}

	connections, err := h.service.Status(c.Context(), businessID)
	if err != nil {
		return err
	}
	if connections == nil {
		connections = []models.ChannelConnection{}
	}
	return c.JSON(connections)
}

// TestTwilio sends a test message using the configured Twilio connection.
func (h *Handler) TestTwilio(c fiber.Ctx) error {
	businessID, err := parseBusinessID(c)
	if err != nil {
		return err
	}

	var req TestTwilioRequest
	if err := c.Bind().JSON(&req); err != nil {
		return apperrors.Invalid(fmt.Errorf("invalid request body: %w", err))
	}

	delivery, err := h.service.TestTwilioConnection(c.Context(), businessID, req.Recipient)
	if err != nil {
		return err
	}
	return c.Status(fiber.StatusAccepted).JSON(delivery)
}

// DisconnectTwilio disconnects the merchant's Twilio account.
func (h *Handler) DisconnectTwilio(c fiber.Ctx) error {
	businessID, err := parseBusinessID(c)
	if err != nil {
		return err
	}

	if err := h.service.DisconnectTwilio(c.Context(), businessID); err != nil {
		return err
	}
	return c.SendStatus(fiber.StatusNoContent)
}

// SendMessage sends an outbound WhatsApp text or media message via Twilio.
func (h *Handler) SendMessage(c fiber.Ctx) error {
	var req SendMessageRequest
	if err := c.Bind().JSON(&req); err != nil {
		return apperrors.Invalid(fmt.Errorf("invalid request body: %w", err))
	}

	if req.ConnectionID == uuid.Nil {
		if idStr := c.Params("connectionId"); idStr != "" {
			req.ConnectionID, _ = uuid.Parse(idStr)
		}
	}

	delivery, err := h.service.SendMessage(c.Context(), req)
	if err != nil {
		return err
	}
	return c.Status(fiber.StatusAccepted).JSON(delivery)
}

// Webhook receives and processes incoming messages from Twilio.
func (h *Handler) Webhook(c fiber.Ctx) error {
	var connectionID uuid.UUID
	idStr := c.Params("connectionId")
	if idStr != "" {
		connectionID, _ = uuid.Parse(idStr)
	}

	formData, err := twilio.ParseWebhookForm(c.Body())
	if err != nil {
		return apperrors.Invalid(fmt.Errorf("invalid form data: %w", err))
	}

	signature := c.Get("X-Twilio-Signature")
	fullURL := c.BaseURL() + c.OriginalURL()

	message, err := h.service.ProcessTwilioWebhook(c.Context(), connectionID, fullURL, formData, signature)
	if err != nil {
		return err
	}

	// If Twilio requests XML response
	acceptHeader := c.Get(fiber.HeaderAccept)
	if strings.Contains(acceptHeader, "text/xml") || strings.Contains(acceptHeader, "application/xml") {
		c.Set(fiber.HeaderContentType, "text/xml")
		return c.SendString("<Response></Response>")
	}

	if message == nil {
		return c.SendStatus(fiber.StatusOK)
	}
	return c.Status(fiber.StatusOK).JSON(message)
}
