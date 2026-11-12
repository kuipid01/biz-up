package handler

import "github.com/gofiber/fiber/v3"

func RegisterRoutes(router fiber.Router, handler *Handler) {
	router.Post("/imports", handler.StageCSV)
	router.Post("/imports/suggest-mapping", handler.SuggestMapping)
	router.Get("/imports/:importID", handler.GetPreview)
	router.Post("/imports/:importID/approve", handler.ApproveRows)
	router.Post("/imports/:importID/commit", handler.CommitApprovedRows)
}
