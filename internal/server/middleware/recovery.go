package middleware

import (
	"log/slog"
	"runtime/debug"

	"github.com/gofiber/fiber/v3"
	"github.com/gofiber/fiber/v3/middleware/recover"

	"github.com/kuipid01/bizup/internal/platform/observability"
)

func Recovery(logger *slog.Logger) fiber.Handler {
	return recover.New(recover.Config{
		EnableStackTrace: true,
		StackTraceHandler: func(c fiber.Ctx, recovered any) {
			observability.FromContext(c.Context()).Error("panic recovered",
				"module", "http",
				"method", c.Method(),
				"path", c.Path(),
				"panic", recovered,
				"stack", string(debug.Stack()),
			)
		},
		PanicHandler: func(fiber.Ctx, any) error {
			return fiber.ErrInternalServerError
		},
	})
}
