package middleware

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
)

type testPlatformAdminChecker struct {
	allowed bool
	err     error
	called  bool
	userID  uuid.UUID
}

func (checker *testPlatformAdminChecker) IsPlatformAdmin(_ context.Context, userID uuid.UUID) (bool, error) {
	checker.called = true
	checker.userID = userID
	return checker.allowed, checker.err
}

func TestRequirePlatformAdminRejectsBusinessUsers(t *testing.T) {
	userID := uuid.New()
	checker := testPlatformAdminChecker{allowed: false}
	app := newTestApp()
	app.Get("/admin/pricing", func(c fiber.Ctx) error {
		c.Locals("user_id", userID)
		return c.Next()
	}, RequirePlatformAdmin(&checker), func(c fiber.Ctx) error {
		return c.SendStatus(fiber.StatusNoContent)
	})

	resp, err := app.Test(mustRequest(t, http.MethodGet, "/admin/pricing"))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != fiber.StatusForbidden {
		t.Fatalf("non-admin pricing status = %d, want 403", resp.StatusCode)
	}
	if !checker.called || checker.userID != userID {
		t.Fatal("platform admin checker was not called for the authenticated user")
	}
}

func TestRateLimitSeparatesUsers(t *testing.T) {
	app := newTestApp()
	app.Get("/billing",
		func(c fiber.Ctx) error {
			userID, err := uuid.Parse(c.Get("X-Test-User"))
			if err != nil {
				return err
			}
			c.Locals("user_id", userID)
			return c.Next()
		},
		RateLimit(2, time.Minute),
		func(c fiber.Ctx) error { return c.SendStatus(fiber.StatusNoContent) },
	)

	first, second := uuid.New(), uuid.New()
	for i := 0; i < 2; i++ {
		resp, err := app.Test(mustRequestWithUser(t, first))
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != fiber.StatusNoContent {
			t.Fatalf("request %d status = %d, want 204", i+1, resp.StatusCode)
		}
	}
	limited, err := app.Test(mustRequestWithUser(t, first))
	if err != nil {
		t.Fatal(err)
	}
	limited.Body.Close()
	if limited.StatusCode != fiber.StatusTooManyRequests {
		t.Fatalf("over-limit status = %d, want 429", limited.StatusCode)
	}

	other, err := app.Test(mustRequestWithUser(t, second))
	if err != nil {
		t.Fatal(err)
	}
	other.Body.Close()
	if other.StatusCode != fiber.StatusNoContent {
		t.Fatalf("second user status = %d, want 204", other.StatusCode)
	}
}

func mustRequest(t *testing.T, method, path string) *http.Request {
	t.Helper()
	req, err := http.NewRequest(method, path, nil)
	if err != nil {
		t.Fatal(err)
	}
	return req
}

func mustRequestWithUser(t *testing.T, userID uuid.UUID) *http.Request {
	t.Helper()
	req := mustRequest(t, http.MethodGet, "/billing")
	req.Header.Set("X-Test-User", userID.String())
	return req
}
