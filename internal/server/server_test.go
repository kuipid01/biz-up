package server

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v3"

	"github.com/kuipid01/bizup/internal/config"
	apperrors "github.com/kuipid01/bizup/internal/platform/errors"
)

func TestMiddlewareStack(t *testing.T) {
	var logs bytes.Buffer
	appLogger := slog.New(slog.NewTextHandler(&logs, nil))
	app, err := New(&config.Config{
		AppName:                 "test",
		Environment:             "test",
		JWTSecret:               strings.Repeat("s", 32),
		CredentialEncryptionKey: strings.Repeat("k", 32),
		CORSAllowedOrigins:      []string{"http://localhost:3000"},
	}, nil, appLogger)
	if err != nil {
		t.Fatal(err)
	}

	app.Get("/bad-request", func(fiber.Ctx) error {
		return fiber.NewError(fiber.StatusBadRequest, "invalid input")
	})
	app.Get("/validation-error", func(fiber.Ctx) error {
		return apperrors.Invalid(errors.New("password must be at least 12 characters"))
	})
	app.Get("/login-error", func(fiber.Ctx) error {
		return apperrors.UnauthenticatedWithPublicMessage(
			errors.New("email or password is incorrect"),
			"email or password is incorrect",
		)
	})
	app.Get("/unauthenticated", func(fiber.Ctx) error {
		return apperrors.Unauthenticated(nil)
	})
	app.Get("/server-error", func(fiber.Ctx) error {
		return errors.New("sensitive database detail")
	})
	app.Get("/panic", func(fiber.Ctx) error {
		panic("sensitive panic detail")
	})

	tests := []struct {
		path          string
		status        int
		wantCode      string
		wantMessage   string
		forbiddenText string
	}{
		{
			path:        "/bad-request",
			status:      fiber.StatusBadRequest,
			wantCode:    "bad_request",
			wantMessage: "invalid input",
		},
		{
			path:        "/validation-error",
			status:      fiber.StatusBadRequest,
			wantCode:    "bad_request",
			wantMessage: "password must be at least 12 characters",
		},
		{
			path:        "/login-error",
			status:      fiber.StatusUnauthorized,
			wantCode:    "unauthorized",
			wantMessage: "email or password is incorrect",
		},
		{
			path:        "/unauthenticated",
			status:      fiber.StatusUnauthorized,
			wantCode:    "unauthorized",
			wantMessage: "Authentication required",
		},
		{
			path:          "/server-error",
			status:        fiber.StatusInternalServerError,
			wantCode:      "internal_server_error",
			wantMessage:   "Internal Server Error",
			forbiddenText: "sensitive database detail",
		},
		{
			path:          "/panic",
			status:        fiber.StatusInternalServerError,
			wantCode:      "internal_server_error",
			wantMessage:   "Internal Server Error",
			forbiddenText: "sensitive panic detail",
		},
		{
			path:        "/not-found",
			status:      fiber.StatusNotFound,
			wantCode:    "not_found",
			wantMessage: "Not Found",
		},
	}

	requestIDs := make(map[string]bool)
	for _, tt := range tests {
		req, err := http.NewRequest(http.MethodGet, tt.path, nil)
		if err != nil {
			t.Fatal(err)
		}
		resp, err := app.Test(req)
		if err != nil {
			t.Fatalf("app.Test(%q): %v", tt.path, err)
		}
		body, readErr := io.ReadAll(resp.Body)
		resp.Body.Close()
		if readErr != nil {
			t.Fatal(readErr)
		}
		if resp.StatusCode != tt.status {
			t.Errorf("%s status = %d, want %d", tt.path, resp.StatusCode, tt.status)
		}
		if tt.forbiddenText != "" && strings.Contains(string(body), tt.forbiddenText) {
			t.Errorf("%s response exposed internal error detail", tt.path)
		}

		var payload struct {
			Error struct {
				Code    string `json:"code"`
				Message string `json:"message"`
			} `json:"error"`
			RequestID string `json:"request_id"`
		}
		if err := json.Unmarshal(body, &payload); err != nil {
			t.Fatalf("%s returned invalid error JSON: %v", tt.path, err)
		}
		if payload.Error.Code != tt.wantCode || payload.Error.Message != tt.wantMessage {
			t.Errorf("%s error = (%q, %q), want (%q, %q)",
				tt.path, payload.Error.Code, payload.Error.Message, tt.wantCode, tt.wantMessage)
		}

		requestID := resp.Header.Get(fiber.HeaderXRequestID)
		if requestID == "" || payload.RequestID != requestID {
			t.Errorf("%s request ID header/body mismatch: header=%q body=%q",
				tt.path, requestID, payload.RequestID)
		}
		if requestIDs[requestID] {
			t.Errorf("duplicate request ID %q", requestID)
		}
		requestIDs[requestID] = true
	}

	if !strings.Contains(logs.String(), "HTTP request") ||
		!strings.Contains(logs.String(), "request_id") ||
		!strings.Contains(logs.String(), "path=/validation-error status=400") {
		t.Error("request logger did not emit structured request details")
	}
}

func TestCORSAllowsConfiguredOriginsOnly(t *testing.T) {
	app, err := New(&config.Config{
		AppName:                 "test",
		Environment:             "test",
		JWTSecret:               strings.Repeat("s", 32),
		CredentialEncryptionKey: strings.Repeat("k", 32),
		CORSAllowedOrigins:      []string{"http://localhost:3000"},
	}, nil, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}

	for _, tt := range []struct {
		name        string
		origin      string
		wantAllowed string
	}{
		{name: "allowed", origin: "http://localhost:3000", wantAllowed: "http://localhost:3000"},
		{name: "denied", origin: "https://untrusted.example.com"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			req, err := http.NewRequest(http.MethodGet, "/health/live", nil)
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set(fiber.HeaderOrigin, tt.origin)

			resp, err := app.Test(req)
			if err != nil {
				t.Fatal(err)
			}
			resp.Body.Close()
			if got := resp.Header.Get(fiber.HeaderAccessControlAllowOrigin); got != tt.wantAllowed {
				t.Errorf("Access-Control-Allow-Origin = %q, want %q", got, tt.wantAllowed)
			}
		})
	}

	req, err := http.NewRequest(http.MethodOptions, "/health/live", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set(fiber.HeaderOrigin, "http://localhost:3000")
	req.Header.Set(fiber.HeaderAccessControlRequestMethod, fiber.MethodGet)
	req.Header.Set(fiber.HeaderAccessControlRequestHeaders, fiber.HeaderXRequestID)

	resp, err := app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if got := resp.Header.Get(fiber.HeaderAccessControlAllowOrigin); got != "http://localhost:3000" {
		t.Errorf("preflight Access-Control-Allow-Origin = %q", got)
	}
	if !strings.Contains(resp.Header.Get(fiber.HeaderAccessControlAllowHeaders), fiber.HeaderXRequestID) {
		t.Errorf("preflight did not allow the request ID header: %q",
			resp.Header.Get(fiber.HeaderAccessControlAllowHeaders))
	}
}
