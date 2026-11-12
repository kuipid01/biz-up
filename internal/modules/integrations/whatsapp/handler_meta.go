package whatsapp

import (
	"fmt"

	"github.com/gofiber/fiber/v3"

	apperrors "github.com/kuipid01/bizup/internal/platform/errors"
)

// MetaWebhookVerify answers Meta's subscription handshake.
func (h *Handler) MetaWebhookVerify(c fiber.Ctx) error {
	mode := c.Query("hub.mode")
	token := c.Query("hub.verify_token")
	challenge := c.Query("hub.challenge")

	if !h.service.VerifyMetaChallenge(mode, token, challenge) {
		return c.Status(fiber.StatusForbidden).SendString("verification failed")
	}
	return c.Status(fiber.StatusOK).SendString(challenge)
}

// MetaWebhook receives signed Cloud API events. The raw body is used for the
// HMAC check, so it must not be parsed or re-encoded first.
func (h *Handler) MetaWebhook(c fiber.Ctx) error {
	body := c.Body()
	if len(body) == 0 {
		return c.SendStatus(fiber.StatusBadRequest)
	}

	if !h.service.ValidateMetaSignature(body, c.Get("X-Hub-Signature-256")) {
		return c.SendStatus(fiber.StatusUnauthorized)
	}

	result, err := h.service.ProcessMetaWebhook(c.Context(), body)
	if err != nil {
		// A 500 makes Meta retry the batch, which is what we want when a
		// transient database or storage error stopped processing.
		return err
	}
	return c.Status(fiber.StatusOK).JSON(result)
}

// ConnectMeta links the business to a Cloud API phone number after verifying
// the token against Meta.
func (h *Handler) ConnectMeta(c fiber.Ctx) error {
	businessID, err := parseBusinessID(c)
	if err != nil {
		return err
	}

	var req ConnectMetaRequest
	if err := c.Bind().JSON(&req); err != nil {
		return apperrors.Invalid(fmt.Errorf("invalid request body: %w", err))
	}
	req.BusinessID = businessID

	if req.WebhookBaseURL == "" {
		scheme := c.Protocol()
		host := c.Host()
		if host != "" {
			req.WebhookBaseURL = fmt.Sprintf("%s://%s", scheme, host)
		}
	}

	resp, err := h.service.ConnectMeta(c.Context(), req)
	if err != nil {
		return err
	}
	return c.Status(fiber.StatusCreated).JSON(resp)
}

// ConnectMetaEmbedded completes Meta's Embedded Signup: the browser sends the
// one-time code and the customer's WABA/phone IDs, the server exchanges the code
// and stores the connection.
func (h *Handler) ConnectMetaEmbedded(c fiber.Ctx) error {
	businessID, err := parseBusinessID(c)
	if err != nil {
		return err
	}

	var req ConnectMetaEmbeddedRequest
	if err := c.Bind().JSON(&req); err != nil {
		return apperrors.Invalid(fmt.Errorf("invalid request body: %w", err))
	}
	req.BusinessID = businessID

	resp, err := h.service.ConnectMetaEmbedded(c.Context(), req)
	if err != nil {
		return err
	}
	return c.Status(fiber.StatusCreated).JSON(resp)
}

// GetMetaStatus returns the business Cloud API connection.
func (h *Handler) GetMetaStatus(c fiber.Ctx) error {
	businessID, err := parseBusinessID(c)
	if err != nil {
		return err
	}

	status, err := h.service.MetaStatus(c.Context(), businessID)
	if err != nil {
		return err
	}
	return c.JSON(status)
}

// DisconnectMeta removes the Cloud API connection.
func (h *Handler) DisconnectMeta(c fiber.Ctx) error {
	businessID, err := parseBusinessID(c)
	if err != nil {
		return err
	}

	if err := h.service.DisconnectMeta(c.Context(), businessID); err != nil {
		return err
	}
	return c.SendStatus(fiber.StatusNoContent)
}

// TestMeta sends a live test message through the stored connection.
func (h *Handler) TestMeta(c fiber.Ctx) error {
	businessID, err := parseBusinessID(c)
	if err != nil {
		return err
	}

	var req TestTwilioRequest
	if err := c.Bind().JSON(&req); err != nil {
		return apperrors.Invalid(fmt.Errorf("invalid request body: %w", err))
	}

	delivery, err := h.service.TestMetaConnection(c.Context(), businessID, req.Recipient)
	if err != nil {
		return err
	}
	return c.Status(fiber.StatusAccepted).JSON(delivery)
}
