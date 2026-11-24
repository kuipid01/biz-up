package middleware

import (
	"errors"
	"log/slog"
	"net/http"
	"strings"

	"github.com/gofiber/fiber/v3"
	apperrors "github.com/kuipid01/bizup/internal/platform/errors"
	"github.com/kuipid01/bizup/internal/platform/observability"
)

type errorResponse struct {
	Error     errorDetails `json:"error"`
	RequestID string       `json:"request_id"`
}

type errorDetails struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func ErrorHandler(logger *slog.Logger) fiber.ErrorHandler {
	return func(c fiber.Ctx, err error) error {
		status := fiber.StatusInternalServerError
		message := http.StatusText(status)

		if appStatus, ok := apperrors.HTTPStatus(err); ok {
			status = appStatus
			if publicMessage := apperrors.ErrorPublicMessage(err); publicMessage != "" {
				message = publicMessage
			} else if status == fiber.StatusBadRequest {
				message = err.Error()
			} else {
				message = apperrors.PublicMessage(status)
			}
		} else {
			var fiberErr *fiber.Error
			if errors.As(err, &fiberErr) {
				status = fiberErr.Code
				if status < fiber.StatusInternalServerError {
					message = fiberErr.Message
				}
			}
		}

		if status >= fiber.StatusInternalServerError {
			observability.FromContext(c.Context()).Error("request failed",
				"module", "http",
				"method", c.Method(),
				"route", c.Route().Path,
				"status", status,
				"error_class", "server_error",
				"error", err,
			)
		}

		code := errorCode(status)
		if publicCode := apperrors.ErrorCode(err); publicCode != "" {
			code = publicCode
		}
		return c.Status(status).JSON(errorResponse{
			Error: errorDetails{
				Code:    code,
				Message: message,
			},
			RequestID: c.GetRespHeader(fiber.HeaderXRequestID),
		})
	}
}

func errorCode(status int) string {
	switch status {
	case fiber.StatusBadRequest:
		return "bad_request"
	case fiber.StatusUnauthorized:
		return "unauthorized"
	case fiber.StatusForbidden:
		return "forbidden"
	case fiber.StatusNotFound:
		return "not_found"
	case fiber.StatusMethodNotAllowed:
		return "method_not_allowed"
	case fiber.StatusConflict:
		return "conflict"
	case fiber.StatusUnprocessableEntity:
		return "unprocessable_entity"
	case fiber.StatusTooManyRequests:
		return "too_many_requests"
	case fiber.StatusServiceUnavailable:
		return "service_unavailable"
	default:
		if status >= fiber.StatusInternalServerError {
			return "internal_server_error"
		}
		return strings.ToLower(strings.ReplaceAll(http.StatusText(status), " ", "_"))
	}
}
