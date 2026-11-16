package middleware

import (
	"net/http"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/gofiber/fiber/v3/middleware/limiter"
	"github.com/google/uuid"
)

// RateLimit bounds requests from one authenticated user (or client IP before
// authentication) in a fixed window. Each call owns its own counter store, so
// callers should attach one instance per route group or sensitive endpoint.
func RateLimit(max int, window time.Duration) fiber.Handler {
	return limiter.New(limiter.Config{
		Max:        max,
		Expiration: window,
		KeyGenerator: func(c fiber.Ctx) string {
			if userID, ok := c.Locals("user_id").(uuid.UUID); ok {
				return "user:" + userID.String()
			}
			return "ip:" + c.IP()
		},
		LimitReached: func(c fiber.Ctx) error {
			return fiber.NewError(http.StatusTooManyRequests, "Too many billing requests. Please wait a moment and try again.")
		},
	})
}
