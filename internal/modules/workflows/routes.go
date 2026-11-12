package workflows

import "github.com/gofiber/fiber/v3"

// RegisterRoutes mounts graph workflow routes under the protected business group.
func RegisterRoutes(router fiber.Router, h *Handler) {
	g := router.Group("/automations")

	g.Get("/catalogue", h.Catalogue)
	g.Get("/metrics", h.Metrics)
	g.Post("/delivery/quotes", h.RequestQuotes)
	g.Post("/delivery/book", h.BookDelivery)

	// Validation of an unsaved graph (used by the builder before save).
	g.Post("/workflows/validate-graph", h.ValidateGraph)

	g.Get("/workflows", h.ListWorkflows)
	g.Post("/workflows", h.CreateWorkflow)
	g.Get("/workflows/:workflowID", h.GetWorkflow)
	g.Patch("/workflows/:workflowID", h.UpdateWorkflow)
	g.Delete("/workflows/:workflowID", h.DeleteWorkflow)
	g.Post("/workflows/:workflowID/duplicate", h.DuplicateWorkflow)
	g.Post("/workflows/:workflowID/validate", h.ValidateWorkflow)
	g.Post("/workflows/:workflowID/publish", h.PublishWorkflow)
	g.Post("/workflows/:workflowID/disable", h.DisableWorkflow)
	g.Post("/workflows/:workflowID/test", h.TestWorkflow)

	g.Get("/executions", h.ListExecutions)
	g.Get("/executions/:executionID", h.GetExecution)
	g.Post("/executions/:executionID/retry", h.RetryExecution)
	g.Post("/executions/:executionID/cancel", h.CancelExecution)

	g.Get("/riders", h.ListRiders)
	g.Post("/riders", h.CreateRider)
	g.Patch("/riders/:riderID", h.UpdateRider)
	g.Delete("/riders/:riderID", h.DeleteRider)

	g.Get("/providers", h.ListProviders)
	g.Get("/providers/catalogue", h.ProviderCatalogue)
	g.Post("/providers/:slug/discover", h.DiscoverProvider)
	g.Post("/providers/:slug/connect", h.ConnectProvider)
	g.Delete("/providers/:slug", h.DisconnectProvider)
	g.Post("/providers/:slug/test", h.TestProvider)
	g.Get("/providers/:slug/shipments/:shipmentID/track", h.TrackShipment)
}
