package middleware

import (
	"log/slog"
	"runtime/debug"

	"github.com/gofiber/fiber/v3"
	"github.com/gofiber/fiber/v3/middleware/recover"
)

func Recovery(logger *slog.Logger) fiber.Handler {
	return recover.New(recover.Config{
		EnableStackTrace: true,
		StackTraceHandler: func(c fiber.Ctx, recovered any) {
			logger.Error("panic recovered",
				"request_id", c.GetRespHeader(fiber.HeaderXRequestID),
				"panic", recovered,
				"stack", string(debug.Stack()),
			)
		},
		PanicHandler: func(fiber.Ctx, any) error {
			return fiber.ErrInternalServerError
		},
	})
}
