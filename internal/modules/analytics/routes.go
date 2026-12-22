package analytics

import (
	"time"

	"github.com/gofiber/fiber/v3"

	"github.com/kuipid01/bizup/internal/server/middleware"
)

func RegisterRoutes(router fiber.Router, h *Handler) {
	g := router.Group("/analytics", middleware.RateLimit(120, time.Minute))
	g.Get("/definitions", h.Definitions)
	g.Get("/overview", h.Overview)
	g.Get("/revenue", h.Revenue)
	g.Get("/orders", h.Orders)
	g.Get("/products", h.Products)
	g.Get("/customers", h.Customers)
	g.Get("/channels", h.Channels)
	g.Get("/operations", h.Operations)
	g.Get("/export", h.Export)
	g.Post("/reconcile", middleware.RateLimit(10, time.Minute), h.Reconcile)

	g.Post("/ai/requests", middleware.RateLimit(20, time.Minute), h.CreateAIRequest)
	g.Get("/ai/requests/:requestId/events", h.AIRequestEvents)
	g.Post("/ai/requests/:requestId/cancel", middleware.RateLimit(20, time.Minute), h.CancelAIRequest)
	g.Post("/ai/analyze/stream", middleware.RateLimit(20, time.Minute), h.AnalyzeStream)
	g.Post("/ai/analyze", middleware.RateLimit(20, time.Minute), h.Analyze)
	g.Get("/ai/history", h.AIHistory)

	g.Get("/recaps", h.ListRecaps)
	g.Post("/recaps/generate", middleware.RateLimit(10, time.Minute), h.GenerateRecap)
	g.Get("/recaps/:recapId", h.GetRecap)
	g.Post("/recaps/:recapId/share", middleware.RateLimit(20, time.Minute), h.ShareRecap)
}

func RegisterPublicRoutes(api fiber.Router, h *Handler) {
	api.Get("/public/recaps/:token", middleware.RateLimit(60, time.Minute), h.PublicRecap)
}
