package whatsapp

import "github.com/gofiber/fiber/v3"

// RegisterProtectedRoutes registers endpoints that require authentication and business tenant context.
func RegisterProtectedRoutes(router fiber.Router, handler *Handler) {
	// Option 2: Biztika Managed Dedicated WhatsApp Number
	router.Post("/managed", handler.ProvisionManaged)
	router.Post("/provision-managed", handler.ProvisionManaged) // alias

	// Option 1: Connect / Manage Twilio
	router.Post("/twilio", handler.ConnectTwilio)
	router.Post("/connect", handler.ConnectTwilio) // alias
	router.Get("/twilio", handler.GetTwilioStatus)
	router.Get("/status", handler.GetStatus)
	router.Post("/twilio/test", handler.TestTwilio)
	router.Delete("/twilio", handler.DisconnectTwilio)

	// Option 3: Meta WhatsApp Cloud API (test number now, production later)
	// Developer-only manual connection: token + WABA ID + phone number ID.
	router.Post("/meta", handler.ConnectMetaManual)
	router.Post("/meta/embedded", handler.ConnectMetaEmbedded)
	router.Get("/meta", handler.GetMetaStatus)
	router.Delete("/meta", handler.DisconnectMeta)
	router.Post("/meta/test", handler.TestMeta)

	// Send messages
	router.Post("/messages", handler.SendMessage)
}

// RegisterPublicRoutes registers unauthenticated callbacks (e.g. from Twilio servers).
func RegisterPublicRoutes(router fiber.Router, handler *Handler) {
	// Meta's callback. Registered before the parameterised Twilio webhook so
	// GET/POST /webhook/meta can never be swallowed by /webhook/:connectionId.
	router.Get("/webhook/meta", handler.MetaWebhookVerify)
	router.Post("/webhook/meta", handler.MetaWebhook)

	// Meta data deletion callback (signed_request) and its public status
	// lookup. New integrations use /api/v1/integrations/meta/data-deletion;
	// the /whatsapp path stays as a compatibility alias.
	router.Post("/data-deletion", handler.MetaDataDeletion)
	router.Get("/data-deletion/status", handler.MetaDataDeletionStatus)

	router.Post("/webhook/:connectionId", handler.Webhook)
	router.Post("/webhook", handler.Webhook)
}

// RegisterMetaDeletionRoutes registers the canonical Meta data deletion
// callback and its public status lookup under /api/v1/integrations/meta.
func RegisterMetaDeletionRoutes(router fiber.Router, handler *Handler) {
	router.Post("/data-deletion", handler.MetaDataDeletion)
	router.Get("/data-deletion/status", handler.MetaDataDeletionStatus)
}

// RegisterRoutes is a compatibility helper.
func RegisterRoutes(router fiber.Router, handler *Handler) {
	RegisterProtectedRoutes(router, handler)
}
