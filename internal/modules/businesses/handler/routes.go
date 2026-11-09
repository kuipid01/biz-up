package handler

import "github.com/gofiber/fiber/v3"

func RegisterRoutes(router fiber.Router, handler *Handler, requireBusinessMembership fiber.Handler) {
	router.Post("/", handler.Create)
	router.Get("/:businessID", requireBusinessMembership, handler.Get)
}
