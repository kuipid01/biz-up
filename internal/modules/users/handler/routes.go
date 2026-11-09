package handler

import "github.com/gofiber/fiber/v3"

func RegisterRoutes(router fiber.Router, handler *Handler) {
	router.Get("/me", handler.Get)
	router.Patch("/me", handler.UpdateProfile)
}
