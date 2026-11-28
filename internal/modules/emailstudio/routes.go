package emailstudio

import "github.com/gofiber/fiber/v3"

// RegisterRoutes mounts Email Studio under the business-scoped group, so the
// existing membership and permission middleware guards every call.
func RegisterRoutes(router fiber.Router, h *Handler) {
	g := router.Group("/emails")

	g.Get("/templates", h.ListTemplates)
	g.Post("/templates", h.CreateTemplate)
	g.Get("/templates/:templateID", h.GetTemplate)
	g.Patch("/templates/:templateID", h.UpdateTemplate)
	g.Delete("/templates/:templateID", h.DeleteTemplate)
	g.Post("/templates/:templateID/duplicate", h.DuplicateTemplate)
	g.Post("/templates/:templateID/publish", h.PublishTemplate)
	g.Post("/templates/:templateID/default", h.SetDefaultTemplate)
	g.Post("/templates/:templateID/preview", h.PreviewTemplate)
	g.Post("/templates/:templateID/test-send", h.TestSend)

	g.Post("/preview", h.PreviewBlocks)
	g.Post("/html/validate", h.ValidateHTML)
	g.Post("/html/import", h.ImportHTML)
	g.Get("/html/prompt", h.ImportBrief)
	g.Post("/html/generate", h.GenerateHTML)

	g.Get("/variables", h.Variables)
	g.Get("/library", h.Library)
	g.Post("/library/:key/purchase", h.PurchaseTemplate)

	g.Get("/automations", h.Automations)
	g.Get("/automations/:eventKey", h.GetAutomation)
	g.Patch("/automations/:eventKey", h.UpdateAutomation)

	g.Get("/activity", h.Activity)
	g.Get("/activity/:sendID", h.ActivityDetail)

	g.Get("/settings", h.Settings)
	g.Patch("/settings", h.UpdateSettings)

	g.Get("/senders", h.Senders)
	g.Post("/senders", h.AddSender)
	g.Post("/senders/default", h.SetDefaultSender)
	g.Delete("/senders/:senderID", h.DeleteSender)
	g.Post("/senders/domains", h.AddSenderDomain)
	g.Get("/senders/domains/:domain", h.CheckSenderDomain)
	g.Delete("/senders/domains/:domain", h.DeleteSenderDomain)

	g.Get("/usage", h.Usage)
}
