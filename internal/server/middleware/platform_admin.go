package middleware

import (
	"context"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"

	apperrors "github.com/kuipid01/bizup/internal/platform/errors"
)

type PlatformAdminChecker interface {
	IsPlatformAdmin(context.Context, uuid.UUID) (bool, error)
}

// RequirePlatformAdmin protects internal pricing and profitability endpoints.
// Platform admins are granted explicitly; a business role is never enough.
func RequirePlatformAdmin(checker PlatformAdminChecker) fiber.Handler {
	return func(c fiber.Ctx) error {
		userID, ok := c.Locals("user_id").(uuid.UUID)
		if !ok {
			return apperrors.Unauthenticated(nil)
		}
		allowed, err := checker.IsPlatformAdmin(c.Context(), userID)
		if err != nil {
			return err
		}
		if !allowed {
			return apperrors.Forbidden(nil)
		}
		return c.Next()
	}
}
