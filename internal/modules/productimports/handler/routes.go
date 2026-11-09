package handler

import "github.com/gofiber/fiber/v3"

func RegisterRoutes(router fiber.Router, handler *Handler) {
	router.Post("/imports", handler.StageCSV)
	router.Get("/imports/:importID", handler.GetPreview)
	router.Post("/imports/:importID/approve", handler.ApproveRows)
	router.Post("/imports/:importID/commit", handler.CommitApprovedRows)
}
