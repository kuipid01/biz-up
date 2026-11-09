package handler

import "github.com/gofiber/fiber/v3"

func RegisterRoutes(router fiber.Router, handler *Handler) {
	router.Post("/pricing/offers", handler.CreateOffer)
	router.Put("/pricing/business-policy", handler.UpdateBusinessPolicy)
}
