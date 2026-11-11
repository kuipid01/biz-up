package whatsapp

import "github.com/gofiber/fiber/v3"

// RegisterProtectedRoutes registers endpoints that require authentication and business tenant context.
func RegisterProtectedRoutes(router fiber.Router, handler *Handler) {
	// Option 2: BizUp Managed Dedicated WhatsApp Number
	router.Post("/managed", handler.ProvisionManaged)
	router.Post("/provision-managed", handler.ProvisionManaged) // alias

	// Option 1: Connect / Manage Twilio
	router.Post("/twilio", handler.ConnectTwilio)
	router.Post("/connect", handler.ConnectTwilio) // alias
	router.Get("/twilio", handler.GetTwilioStatus)
	router.Get("/status", handler.GetStatus)
	router.Post("/twilio/test", handler.TestTwilio)
	router.Delete("/twilio", handler.DisconnectTwilio)

	// Send messages
	router.Post("/messages", handler.SendMessage)

	// Test webhook endpoint with auth context
	router.Post("/webhook/:connectionId", handler.Webhook)
	router.Post("/webhook", handler.Webhook)
}

// RegisterPublicRoutes registers unauthenticated callbacks (e.g. from Twilio servers).
func RegisterPublicRoutes(router fiber.Router, handler *Handler) {
	router.Post("/webhook/:connectionId", handler.Webhook)
	router.Post("/webhook", handler.Webhook)
}

// RegisterRoutes is a compatibility helper.
func RegisterRoutes(router fiber.Router, handler *Handler) {
	RegisterProtectedRoutes(router, handler)
}
