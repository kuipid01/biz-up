package whatsapp

import (
	"net/http"
	"strings"

	"github.com/gofiber/fiber/v3"

	apperrors "github.com/kuipid01/bizup/internal/platform/errors"
)

// MetaDataDeletion receives Meta's data deletion callback. Meta POSTs a
// form field "signed_request" to the URL set in the app dashboard. The
// handler verifies it with the app secret, deletes the matching Meta
// connections, and answers with {url, confirmation_code}.
func (h *Handler) MetaDataDeletion(c fiber.Ctx) error {
	signedRequest := strings.TrimSpace(c.FormValue("signed_request"))
	if signedRequest == "" {
		var req struct {
			SignedRequest string `json:"signed_request"`
		}
		if err := c.Bind().JSON(&req); err == nil {
			signedRequest = strings.TrimSpace(req.SignedRequest)
		}
	}
	if signedRequest == "" {
		return c.Status(http.StatusBadRequest).JSON(fiber.Map{"error": "signed_request is required"})
	}
	result, err := h.service.HandleMetaDeletion(c.Context(), signedRequest)
	if err != nil {
		if apperrors.KindOf(err) == apperrors.KindInvalid {
			return c.Status(http.StatusBadRequest).JSON(fiber.Map{"error": "invalid signed request"})
		}
		if apperrors.KindOf(err) == apperrors.KindUnavailable {
			return c.Status(http.StatusServiceUnavailable).JSON(fiber.Map{"error": "meta app secret is not configured"})
		}
		return c.Status(http.StatusInternalServerError).JSON(fiber.Map{"error": "deletion could not be completed"})
	}
	return c.Status(http.StatusOK).JSON(result)
}

// MetaDataDeletionStatus returns the public status of one deletion request
// by its confirmation code. It exposes no personal data.
func (h *Handler) MetaDataDeletionStatus(c fiber.Ctx) error {
	status, err := h.service.MetaDeletionStatusByCode(c.Context(), c.Query("code"))
	if err != nil {
		if apperrors.KindOf(err) == apperrors.KindNotFound {
			return c.Status(http.StatusNotFound).JSON(fiber.Map{"error": "deletion request not found"})
		}
		if apperrors.KindOf(err) == apperrors.KindInvalid {
			return c.Status(http.StatusBadRequest).JSON(fiber.Map{"error": err.Error()})
		}
		return c.Status(http.StatusInternalServerError).JSON(fiber.Map{"error": "status lookup failed"})
	}
	return c.Status(http.StatusOK).JSON(status)
}
