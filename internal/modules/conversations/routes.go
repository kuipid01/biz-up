package conversations

import "github.com/gofiber/fiber/v3"

func RegisterRoutes(router fiber.Router, handler *Handler) {
	router.Get("/conversations", handler.List)
	router.Get("/conversations/:conversationId", handler.Get)
	router.Post("/conversations/:conversationId/messages", handler.Reply)
	router.Patch("/conversations/:conversationId/status", handler.UpdateStatus)
	router.Post("/conversations/:conversationId/read", handler.MarkAsRead)
}

