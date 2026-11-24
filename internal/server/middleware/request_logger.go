package middleware

import (
	"errors"
	"log/slog"
	"time"

	"github.com/gofiber/fiber/v3"

	apperrors "github.com/kuipid01/bizup/internal/platform/errors"
	"github.com/kuipid01/bizup/internal/platform/observability"
)

// RequestLogger gives every request a request_id/trace_id logger and writes
// one completion record. OPTIONS and successful GET/HEAD requests (health
// checks, polling) are DEBUG so routine traffic does not drown the workflow
// lifecycle; failures stay visible at WARN/ERROR.
func RequestLogger(base *slog.Logger) fiber.Handler {
	return func(c fiber.Ctx) error {
		started := time.Now()
		requestID := c.GetRespHeader(fiber.HeaderXRequestID)
		if requestID == "" {
			requestID = c.Get(fiber.HeaderXRequestID)
		}

		correlation := observability.Correlation{
			RequestID: requestID,
			TraceID:   requestID,
		}
		requestLogger := base.With("module", "http")
		ctx := observability.WithLogger(c.Context(), requestLogger)
		ctx = observability.WithCorrelation(ctx, correlation)
		c.SetContext(ctx)
		c.Locals("request_id", requestID)

		err := c.Next()

		status := c.Response().StatusCode()
		errorClass := ""
		if err != nil {
			if appStatus, ok := apperrors.HTTPStatus(err); ok {
				status = appStatus
			} else {
				status = fiber.StatusInternalServerError
				var fiberErr *fiber.Error
				if errors.As(err, &fiberErr) {
					status = fiberErr.Code
				}
			}
		}
		errorClass = statusClass(status)

		attrs := []any{
			"method", c.Method(),
			"route", routePattern(c),
			"path", c.Path(),
			"status", status,
			"duration_ms", time.Since(started).Milliseconds(),
		}
		if businessID, ok := c.Locals("business_id").(interface{ String() string }); ok && businessID != nil {
			attrs = append(attrs, "business_id", businessID.String())
		}
		if errorClass != "" {
			attrs = append(attrs, "error_class", errorClass)
		}

		log := observability.FromContext(c.Context())
		switch {
		case status >= fiber.StatusInternalServerError:
			attrs = append(attrs, "error", err)
			log.Error("HTTP request failed", attrs...)
		case status >= fiber.StatusBadRequest:
			log.Warn("HTTP request completed with error", attrs...)
		case c.Method() == fiber.MethodOptions || c.Method() == fiber.MethodHead:
			log.Debug("HTTP request completed", attrs...)
		case c.Method() == fiber.MethodGet:
			log.Debug("HTTP request completed", attrs...)
		default:
			log.Info("HTTP request completed", attrs...)
		}
		return err
	}
}

func routePattern(c fiber.Ctx) string {
	if route := c.Route(); route != nil && route.Path != "" {
		return route.Path
	}
	return c.Path()
}

func statusClass(status int) string {
	switch {
	case status >= fiber.StatusInternalServerError:
		return "server_error"
	case status >= fiber.StatusBadRequest:
		return "client_error"
	default:
		return ""
	}
}
