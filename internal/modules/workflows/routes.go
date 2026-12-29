package workflows

import "github.com/gofiber/fiber/v3"

// RegisterDeliveryWebhookRoutes mounts the carrier callbacks. They sit outside
// the authenticated surface because carriers cannot hold a business session;
// each request is authenticated by its signature instead.
func RegisterDeliveryWebhookRoutes(api fiber.Router, h *Handler) {
	api.Post("/integrations/delivery/webhooks/:provider", h.DeliveryWebhook)
}

// RegisterShippingRoutes mounts the shipping surface. It sits beside automations
// so the page and the builder read the same provider catalogue.
func RegisterShippingRoutes(router fiber.Router, h *Handler) {
	router.Get("/shipping/providers", h.ShippingProviders)
	router.Post("/shipping/providers/:slug/activate", h.ActivateProvider)
	router.Get("/shipping/providers/:slug/setup", h.ProviderSetupOptions)
	router.Post("/shipping/providers/:slug/setup", h.SaveProviderSetup)
	router.Post("/shipping/providers/:slug/addresses", h.CreateProviderAddress)
	router.Get("/shipping/addresses", h.ShippingAddresses)
	router.Post("/shipping/addresses", h.CreateShippingAddress)
	router.Patch("/shipping/addresses/:addressId", h.UpdateShippingAddress)
	router.Delete("/shipping/addresses/:addressId", h.DeleteShippingAddress)
	router.Post("/shipping/providers/:slug/deactivate", h.DeactivateProvider)
}

// RegisterRoutes mounts graph workflow routes under the protected business group.
func RegisterRoutes(router fiber.Router, h *Handler) {
	g := router.Group("/automations")

	g.Get("/catalogue", h.Catalogue)
	g.Get("/metrics", h.Metrics)
	g.Get("/background-jobs/dead", h.ListDeadBackgroundJobs)
	g.Post("/background-jobs/:jobID/replay", h.ReplayDeadBackgroundJob)
	g.Post("/delivery/quotes", h.RequestQuotes)
	g.Post("/delivery/book", h.BookDelivery)

	// Validation of an unsaved graph (used by the builder before save).
	g.Post("/workflows/validate-graph", h.ValidateGraph)
	// Prompt to graph draft (used by the builder's AI studio). Registered
	// before the parameterised workflow routes.
	g.Post("/workflows/generate", h.GenerateWorkflow)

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

	// Rider management (list, create, edit, invite, delete) lives in the
	// deliveries module. The engine only reads riders to pick one for a job.

	g.Get("/providers", h.ListProviders)
	g.Get("/providers/catalogue", h.ProviderCatalogue)
	g.Post("/providers/:slug/discover", h.DiscoverProvider)
	g.Post("/providers/:slug/connect", h.ConnectProvider)
	g.Delete("/providers/:slug", h.DisconnectProvider)
	g.Post("/providers/:slug/test", h.TestProvider)
	g.Get("/providers/:slug/shipments/:shipmentID/track", h.TrackShipment)
}
