package whatsapp

import (
	"context"
	"strings"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"

	"github.com/kuipid01/bizup/internal/database/models"
	apperrors "github.com/kuipid01/bizup/internal/platform/errors"
)

// DeveloperAccountEmail is the only Biztika account allowed to use the manual
// WhatsApp connection tool.
const DeveloperAccountEmail = "kuipid01@gmail.com"

// DeveloperUserLookup resolves the signed-in account so the manual connection
// tool can be limited to the developer account. It is satisfied by the users
// repository the rest of the API already uses.
type DeveloperUserLookup interface {
	ByID(ctx context.Context, id uuid.UUID) (*models.User, error)
}

// SetDeveloperAccess installs the account lookup used to gate developer-only
// tooling. Without it the tools stay switched off.
func (h *Handler) SetDeveloperAccess(lookup DeveloperUserLookup) {
	h.developerLookup = lookup
}

// developerAccount reports whether the signed-in account is the Biztika
// developer. A lookup failure fails closed: an outage never widens access.
func (h *Handler) developerAccount(c fiber.Ctx) (bool, error) {
	if h.developerLookup == nil {
		return false, nil
	}
	userID, ok := c.Locals("user_id").(uuid.UUID)
	if !ok || userID == uuid.Nil {
		return false, apperrors.Unauthenticated(nil)
	}
	user, err := h.developerLookup.ByID(c.Context(), userID)
	if err != nil || user == nil {
		return false, nil
	}
	return strings.EqualFold(strings.TrimSpace(user.Email), DeveloperAccountEmail), nil
}

// requireDeveloper rejects any account other than the developer account.
func (h *Handler) requireDeveloper(c fiber.Ctx) error {
	allowed, err := h.developerAccount(c)
	if err != nil {
		return err
	}
	if !allowed {
		return apperrors.WithCode(
			apperrors.Forbidden(nil),
			"developer_only",
			"The manual WhatsApp connection is limited to the Biztika developer account.",
		)
	}
	return nil
}
