package middleware

import (
	"context"
	"fmt"
	"strings"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"

	apperrors "github.com/kuipid01/bizup/internal/platform/errors"
)

type Authenticator interface {
	Authenticate(context.Context, string) (uuid.UUID, error)
}

type BusinessAuthorizer interface {
	CanAccess(context.Context, uuid.UUID, uuid.UUID) (bool, error)
}

type BusinessAdminAuthorizer interface {
	CanManage(context.Context, uuid.UUID, uuid.UUID) (bool, error)
}

type BusinessPermissionAuthorizer interface {
	CanUse(context.Context, uuid.UUID, uuid.UUID, string) (bool, error)
}

func Authenticate(authenticator Authenticator) fiber.Handler {
	return func(c fiber.Ctx) error {
		scheme, token, ok := strings.Cut(strings.TrimSpace(c.Get(fiber.HeaderAuthorization)), " ")
		if !ok || !strings.EqualFold(scheme, "Bearer") || strings.TrimSpace(token) == "" ||
			strings.ContainsAny(token, " \t\r\n") {
			return apperrors.Unauthenticated(nil)
		}

		userID, err := authenticator.Authenticate(c.Context(), token)
		if err != nil {
			return err
		}
		c.Locals("user_id", userID)
		return c.Next()
	}
}

func RequireBusinessMembership(authorizer BusinessAuthorizer) fiber.Handler {
	return func(c fiber.Ctx) error {
		userID, ok := c.Locals("user_id").(uuid.UUID)
		if !ok {
			return apperrors.Unauthenticated(nil)
		}
		businessID, err := uuid.Parse(c.Params("businessID"))
		if err != nil {
			return apperrors.NotFound(err)
		}
		allowed, err := authorizer.CanAccess(c.Context(), userID, businessID)
		if err != nil {
			return err
		}
		if !allowed {
			return apperrors.NotFound(nil)
		}
		c.Locals("business_id", businessID)
		return c.Next()
	}
}

// RequireBusinessPermission gates a workspace area using the member's stored
// permissions. Routes without a mapped area stay available to every member.
func RequireBusinessPermission(
	authorizer BusinessPermissionAuthorizer,
	permissionFor func(method, path string) string,
) fiber.Handler {
	return func(c fiber.Ctx) error {
		userID, ok := c.Locals("user_id").(uuid.UUID)
		if !ok {
			return apperrors.Unauthenticated(nil)
		}
		businessID, err := uuid.Parse(c.Params("businessID"))
		if err != nil {
			return apperrors.NotFound(err)
		}
		permission := permissionFor(c.Method(), c.Path())
		if permission == "" {
			return c.Next()
		}
		allowed, err := authorizer.CanUse(c.Context(), userID, businessID, permission)
		if err != nil {
			return err
		}
		if !allowed {
			return apperrors.Forbidden(fmt.Errorf("your role does not include access to %s", permission))
		}
		return c.Next()
	}
}

func RequireBusinessAdmin(authorizer BusinessAdminAuthorizer) fiber.Handler {
	return func(c fiber.Ctx) error {
		userID, ok := c.Locals("user_id").(uuid.UUID)
		if !ok {
			return apperrors.Unauthenticated(nil)
		}
		businessID, err := uuid.Parse(c.Params("businessID"))
		if err != nil {
			return apperrors.NotFound(err)
		}
		allowed, err := authorizer.CanManage(c.Context(), userID, businessID)
		if err != nil {
			return err
		}
		if !allowed {
			return apperrors.Forbidden(nil)
		}
		c.Locals("business_id", businessID)
		return c.Next()
	}
}
