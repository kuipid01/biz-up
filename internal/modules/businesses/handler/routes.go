package handler

import "github.com/gofiber/fiber/v3"

func RegisterRoutes(
	router fiber.Router,
	handler *Handler,
	requireBusinessMembership fiber.Handler,
	requireBusinessAdmin fiber.Handler,
) {
	router.Post("/", handler.Create)
	router.Get("/", handler.GetAll)
	router.Get("/workspace-limit", handler.WorkspaceLimit)
	router.Get("/:businessID/context", requireBusinessMembership, handler.Context)
	router.Get("/:businessID", requireBusinessMembership, handler.Get)
	router.Patch("/:businessID", requireBusinessAdmin, handler.Update)
	router.Delete("/:businessID", requireBusinessAdmin, handler.Delete)
	router.Post("/:businessID/deletion", requireBusinessAdmin, handler.Delete)
	router.Get("/:businessID/export", requireBusinessMembership, handler.Export)
	router.Post("/:businessID/exports", requireBusinessAdmin, handler.CreateExport)
	router.Get("/:businessID/exports/:exportID", requireBusinessAdmin, handler.GetExport)
	router.Get("/:businessID/exports/:exportID/download", requireBusinessAdmin, handler.DownloadExport)
}
