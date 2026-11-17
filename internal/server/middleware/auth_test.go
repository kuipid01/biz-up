package middleware

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"

	"github.com/kuipid01/bizup/internal/database/models"
	"github.com/kuipid01/bizup/internal/platform/access"
)

type testAuthenticator struct {
	userID uuid.UUID
	err    error
}

func (authenticator testAuthenticator) Authenticate(context.Context, string) (uuid.UUID, error) {
	return authenticator.userID, authenticator.err
}

type testBusinessAuthorizer struct {
	userID     uuid.UUID
	businessID uuid.UUID
	allowed    bool
	err        error
	called     bool
}

func (authorizer *testBusinessAuthorizer) CanAccess(
	_ context.Context,
	userID, businessID uuid.UUID,
) (bool, error) {
	authorizer.userID = userID
	authorizer.businessID = businessID
	authorizer.called = true
	return authorizer.allowed, authorizer.err
}

func (authorizer *testBusinessAuthorizer) ResolveWorkspace(
	_ context.Context,
	userID, businessID uuid.UUID,
) (*access.WorkspaceAccess, error) {
	authorizer.userID = userID
	authorizer.businessID = businessID
	authorizer.called = true
	if authorizer.err != nil {
		return nil, authorizer.err
	}
	if !authorizer.allowed {
		return nil, nil
	}
	joined := time.Now()
	return &access.WorkspaceAccess{
		UserID: userID, BusinessID: businessID, Role: models.BusinessRoleOwner,
		Status: models.MembershipStatusActive, BusinessStatus: models.BusinessStatusActive,
		JoinedAt: &joined, Permissions: []string{string(access.StaffRead)},
	}, nil
}

func TestAuthenticateRequiresValidBearerToken(t *testing.T) {
	userID := uuid.New()
	app := newTestApp()
	app.Get("/protected", Authenticate(testAuthenticator{userID: userID}), func(c fiber.Ctx) error {
		if got, ok := c.Locals("user_id").(uuid.UUID); !ok || got != userID {
			t.Fatalf("authenticated user local = %v, want %s", c.Locals("user_id"), userID)
		}
		return c.SendStatus(fiber.StatusNoContent)
	})

	for _, tt := range []struct {
		name       string
		header     string
		wantStatus int
	}{
		{name: "missing", wantStatus: fiber.StatusUnauthorized},
		{name: "wrong scheme", header: "Basic token", wantStatus: fiber.StatusUnauthorized},
		{name: "valid bearer", header: "Bearer token", wantStatus: fiber.StatusNoContent},
	} {
		t.Run(tt.name, func(t *testing.T) {
			req, err := http.NewRequest(http.MethodGet, "/protected", nil)
			if err != nil {
				t.Fatal(err)
			}
			if tt.header != "" {
				req.Header.Set(fiber.HeaderAuthorization, tt.header)
			}
			resp, err := app.Test(req)
			if err != nil {
				t.Fatal(err)
			}
			resp.Body.Close()
			if resp.StatusCode != tt.wantStatus {
				t.Fatalf("status = %d, want %d", resp.StatusCode, tt.wantStatus)
			}
		})
	}
}

func TestRequireBusinessMembershipDeniesOtherTenants(t *testing.T) {
	userID := uuid.New()
	businessID := uuid.New()
	authorizer := testBusinessAuthorizer{allowed: false}
	app := newTestApp()
	app.Get("/businesses/:businessID",
		func(c fiber.Ctx) error {
			c.Locals("user_id", userID)
			return c.Next()
		},
		RequireBusinessMembership(&authorizer),
		func(c fiber.Ctx) error {
			return c.SendStatus(fiber.StatusNoContent)
		},
	)

	req, err := http.NewRequest(http.MethodGet, "/businesses/"+businessID.String(), nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != fiber.StatusNotFound {
		t.Fatalf("unauthorized tenant status = %d, want 404", resp.StatusCode)
	}
	if !authorizer.called || authorizer.userID != userID || authorizer.businessID != businessID {
		t.Fatal("business authorizer was not called with the authenticated user and requested business")
	}
}

func TestRequireBusinessMembershipDistinguishesInactiveAccess(t *testing.T) {
	userID := uuid.New()
	businessID := uuid.New()
	joined := time.Now().Add(-time.Hour)
	resolver := fixedWorkspaceResolver{workspace: &access.WorkspaceAccess{
		UserID: userID, BusinessID: businessID, Role: models.BusinessRoleSales,
		Status: models.MembershipStatusSuspended, BusinessStatus: models.BusinessStatusActive,
		JoinedAt: &joined,
	}}
	app := newTestApp()
	app.Get("/businesses/:businessID",
		func(c fiber.Ctx) error {
			c.Locals("user_id", userID)
			return c.Next()
		},
		RequireBusinessMembership(resolver),
	)

	req, err := http.NewRequest(http.MethodGet, "/businesses/"+businessID.String(), nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != fiber.StatusForbidden {
		t.Fatalf("inactive membership status = %d, want 403", resp.StatusCode)
	}
}

func TestRequireBusinessPermissionRejectsMissingPermission(t *testing.T) {
	userID := uuid.New()
	businessID := uuid.New()
	joined := time.Now().Add(-time.Hour)
	resolver := fixedWorkspaceResolver{workspace: &access.WorkspaceAccess{
		UserID: userID, BusinessID: businessID, Role: models.BusinessRoleStaff,
		Status: models.MembershipStatusActive, BusinessStatus: models.BusinessStatusActive,
		JoinedAt: &joined, Permissions: []string{string(access.CatalogueRead)},
	}}
	app := newTestApp()
	app.Get("/businesses/:businessID/staff",
		func(c fiber.Ctx) error {
			c.Locals("user_id", userID)
			return c.Next()
		},
		RequireBusinessMembership(resolver),
		RequireBusinessPermission(nil, func(string, string) string { return string(access.StaffRead) }),
	)

	req, err := http.NewRequest(http.MethodGet, "/businesses/"+businessID.String()+"/staff", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != fiber.StatusForbidden {
		t.Fatalf("missing permission status = %d, want 403", resp.StatusCode)
	}
}

type fixedWorkspaceResolver struct {
	workspace *access.WorkspaceAccess
	err       error
}

func (resolver fixedWorkspaceResolver) ResolveWorkspace(
	context.Context, uuid.UUID, uuid.UUID,
) (*access.WorkspaceAccess, error) {
	return resolver.workspace, resolver.err
}

func TestAuthenticatePropagatesInternalFailure(t *testing.T) {
	app := newTestApp()
	app.Get("/protected", Authenticate(testAuthenticator{err: errors.New("database unavailable")}))

	req, err := http.NewRequest(http.MethodGet, "/protected", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set(fiber.HeaderAuthorization, "Bearer token")
	resp, err := app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != fiber.StatusInternalServerError {
		t.Fatalf("internal auth failure status = %d, want %d",
			resp.StatusCode, fiber.StatusInternalServerError)
	}
}

func newTestApp() *fiber.App {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	return fiber.New(fiber.Config{ErrorHandler: ErrorHandler(logger)})
}
