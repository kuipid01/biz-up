package middleware

import (
	"context"
	"fmt"
	"strings"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"

	"github.com/kuipid01/bizup/internal/database/models"
	"github.com/kuipid01/bizup/internal/platform/access"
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
	ResolveWorkspace(context.Context, uuid.UUID, uuid.UUID) (*access.WorkspaceAccess, error)
}

type WorkspaceResolver interface {
	ResolveWorkspace(context.Context, uuid.UUID, uuid.UUID) (*access.WorkspaceAccess, error)
}

// BusinessSubscriptionResolver resolves the subscription entitlements of one
// business. It never reads a user subscription, so a staff member's own
// business plan cannot affect another business they work in.
type BusinessSubscriptionResolver interface {
	Entitlements(context.Context, uuid.UUID) (*access.BusinessEntitlements, error)
}

func Authenticate(authenticator Authenticator) fiber.Handler {
	return func(c fiber.Ctx) error {
		userID, err := authenticate(authenticator, c)
		if err != nil {
			return err
		}
		c.Locals("user_id", userID)
		return c.Next()
	}
}

// OptionalAuthenticate resolves a bearer token when one is present but lets
// anonymous requests through. Invitation acceptance uses it so a new invited
// person can claim their account, while an existing account must be signed in
// and is still asked to do so.
func OptionalAuthenticate(authenticator Authenticator) fiber.Handler {
	return func(c fiber.Ctx) error {
		if strings.TrimSpace(c.Get(fiber.HeaderAuthorization)) == "" {
			return c.Next()
		}
		userID, err := authenticate(authenticator, c)
		if err != nil {
			// An invalid token is treated as signed out rather than a hard
			// failure, so the invitation page can offer sign-in again.
			return c.Next()
		}
		c.Locals("user_id", userID)
		return c.Next()
	}
}

func authenticate(authenticator Authenticator, c fiber.Ctx) (uuid.UUID, error) {
	scheme, token, ok := strings.Cut(strings.TrimSpace(c.Get(fiber.HeaderAuthorization)), " ")
	if !ok || !strings.EqualFold(scheme, "Bearer") || strings.TrimSpace(token) == "" ||
		strings.ContainsAny(token, " \t\r\n") {
		return uuid.Nil, apperrors.Unauthenticated(nil)
	}
	return authenticator.Authenticate(c.Context(), token)
}

// RequireBusinessMembership resolves the URL workspace for the signed-in user.
// A missing business/membership is a 404 so it cannot be used to enumerate
// workspaces; an invited, suspended or removed membership is a 403.
func RequireBusinessMembership(resolver WorkspaceResolver) fiber.Handler {
	return func(c fiber.Ctx) error {
		userID, ok := c.Locals("user_id").(uuid.UUID)
		if !ok {
			return apperrors.Unauthenticated(nil)
		}
		businessID, err := workspaceID(c)
		if err != nil {
			return apperrors.WithCode(apperrors.NotFound(nil), "workspace_not_found", "Workspace not found")
		}
		workspace, err := resolver.ResolveWorkspace(c.Context(), userID, businessID)
		if err != nil {
			return err
		}
		if workspace == nil {
			return apperrors.WithCode(apperrors.NotFound(nil), "workspace_not_found", "Workspace not found")
		}
		if workspace.BusinessStatus != models.BusinessStatusActive {
			return apperrors.WithCode(apperrors.NotFound(nil), "workspace_not_found", "Workspace not found")
		}
		if workspace.Status != models.MembershipStatusActive || workspace.JoinedAt == nil {
			return apperrors.WithCode(
				apperrors.Forbidden(fmt.Errorf("membership is %s", workspace.Status)),
				"membership_inactive",
				"Your access to this workspace is not active. Ask the owner to reactivate it.",
			)
		}
		c.Locals("business_id", businessID)
		c.Locals("workspace", workspace)
		return c.Next()
	}
}

// RequireBusinessPermission gates a workspace area using the member's effective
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
		permission := permissionFor(c.Method(), c.Path())
		if permission == "" {
			return c.Next()
		}
		businessID, err := workspaceID(c)
		if err != nil {
			return apperrors.WithCode(apperrors.NotFound(nil), "workspace_not_found", "Workspace not found")
		}
		workspace, ok := c.Locals("workspace").(*access.WorkspaceAccess)
		if !ok || workspace == nil {
			workspace, err = authorizer.ResolveWorkspace(c.Context(), userID, businessID)
			if err != nil {
				return err
			}
			if workspace == nil || workspace.BusinessStatus != models.BusinessStatusActive {
				return apperrors.WithCode(apperrors.NotFound(nil), "workspace_not_found", "Workspace not found")
			}
			if workspace.Status != models.MembershipStatusActive || workspace.JoinedAt == nil {
				return apperrors.WithCode(
					apperrors.Forbidden(fmt.Errorf("membership is %s", workspace.Status)),
					"membership_inactive",
					"Your access to this workspace is not active. Ask the owner to reactivate it.",
				)
			}
			c.Locals("workspace", workspace)
		}
		if !workspace.Has(access.Permission(permission)) {
			return permissionDenied(permission)
		}
		return c.Next()
	}
}

// RequireBusinessSubscription checks the requested business's own
// subscription on subscription-dependent routes. Management features (staff,
// settings, billing, wallet) are exempt so an expired plan never locks the
// owner out of renewing, managing staff, or keeping the business configured.
// A lookup error is returned to the client and never treated as allowed.
func RequireBusinessSubscription(resolver BusinessSubscriptionResolver) fiber.Handler {
	return func(c fiber.Ctx) error {
		if resolver == nil || subscriptionExempt(c.Path()) {
			return c.Next()
		}
		businessID, ok := c.Locals("business_id").(uuid.UUID)
		if !ok || businessID == uuid.Nil {
			return apperrors.Unauthenticated(nil)
		}
		entitlements, err := resolver.Entitlements(c.Context(), businessID)
		if err != nil {
			return err
		}
		if entitlements == nil || !entitlements.Subscribed {
			return apperrors.WithCode(
				apperrors.Forbidden(fmt.Errorf("business subscription is not active")),
				"subscription_required",
				"This business subscription has ended. Renew the plan to use this feature. Settings, staff and billing stay available.",
			)
		}
		c.Locals("entitlements", entitlements)
		return c.Next()
	}
}

// subscriptionExempt reports whether a workspace route belongs to business
// management and must stay open when the subscription is expired.
func subscriptionExempt(path string) bool {
	parts := strings.Split(strings.Trim(path, "/"), "/")
	businessIndex := -1
	for index, part := range parts {
		if part == "businesses" {
			businessIndex = index
			break
		}
	}
	if businessIndex < 0 || len(parts) <= businessIndex+2 {
		return true
	}
	switch parts[businessIndex+2] {
	case "staff", "jobs", "settings", "billing", "subscriptions", "wallet":
		return true
	default:
		return false
	}
}

func RequireBusinessAdmin(authorizer BusinessAdminAuthorizer) fiber.Handler {
	return func(c fiber.Ctx) error {
		userID, ok := c.Locals("user_id").(uuid.UUID)
		if !ok {
			return apperrors.Unauthenticated(nil)
		}
		businessID, err := workspaceID(c)
		if err != nil {
			return apperrors.WithCode(apperrors.NotFound(nil), "workspace_not_found", "Workspace not found")
		}
		allowed, err := authorizer.CanManage(c.Context(), userID, businessID)
		if err != nil {
			return err
		}
		if !allowed {
			return permissionDenied(string(access.StaffManage))
		}
		c.Locals("business_id", businessID)
		return c.Next()
	}
}

// workspaceID reads the business from the route parameter. A group that owns
// the :businessID segment does not always expose it through c.Params, so the
// path is parsed as a fallback.
func workspaceID(c fiber.Ctx) (uuid.UUID, error) {
	if raw := strings.TrimSpace(c.Params("businessID")); raw != "" {
		return uuid.Parse(raw)
	}
	parts := strings.Split(strings.Trim(c.Path(), "/"), "/")
	for index, part := range parts {
		if part == "businesses" && index+1 < len(parts) {
			return uuid.Parse(parts[index+1])
		}
	}
	return uuid.Nil, fmt.Errorf("business id is missing")
}

func permissionDenied(permission string) error {
	return apperrors.WithCode(
		apperrors.Forbidden(fmt.Errorf("your role does not include access to %s", permission)),
		"permission_denied",
		"Your role does not include access to this area.",
	)
}
