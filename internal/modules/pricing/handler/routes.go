package handler

import "github.com/gofiber/fiber/v3"

func RegisterRoutes(router fiber.Router, handler *Handler) {
	router.Get("/pricing/business-policy", handler.GetBusinessPolicy)
	router.Put("/pricing/business-policy", handler.UpdateBusinessPolicy)
	router.Post("/pricing/offers", handler.CreateOffer)
}
