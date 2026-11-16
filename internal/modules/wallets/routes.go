package wallets

import "github.com/gofiber/fiber/v3"

// RegisterProtectedRoutes mounts wallet routes under a business-scoped group.
func RegisterProtectedRoutes(router fiber.Router, h *Handler) {
	g := router.Group("/wallet")
	g.Get("", h.Summary)
	g.Get("/", h.Summary)
	g.Get("/transactions", h.Transactions)
	g.Post("/fund", h.Fund)
	g.Post("/fund/verify", h.VerifyFunding)
}

// RegisterPublicRoutes mounts provider webhooks outside authentication.
func RegisterPublicRoutes(router fiber.Router, h *Handler) {
	router.Post("/webhooks/paystack", h.HandleWebhook)
	router.Post("/webhooks/dpo", h.HandleDPOWebhook)
}
