package automations

import "github.com/gofiber/fiber/v3"

// RegisterRoutes mounts all protected automations routes under /businesses/:businessID.
func RegisterRoutes(router fiber.Router, h *Handler) {
	g := router.Group("/automations")

	// Shipping zones
	g.Get("/shipping/zones", h.ListShippingZones)
	g.Post("/shipping/zones", h.CreateShippingZone)
	g.Patch("/shipping/zones/:zoneID", h.UpdateShippingZone)
	g.Delete("/shipping/zones/:zoneID", h.DeleteShippingZone)

	// Shipping rates (nested under zones)
	g.Post("/shipping/rates", h.CreateShippingRate)
	g.Patch("/shipping/rates/:rateID", h.UpdateShippingRate)
	g.Delete("/shipping/rates/:rateID", h.DeleteShippingRate)

	// Payment config
	g.Get("/payment", h.GetPaymentConfig)
	g.Put("/payment", h.UpsertPaymentConfig)
	g.Get("/payment/bank-accounts", h.ListBankAccounts)
	g.Post("/payment/bank-accounts", h.CreateBankAccount)
	g.Patch("/payment/bank-accounts/:accountID", h.UpdateBankAccount)
	g.Delete("/payment/bank-accounts/:accountID", h.DeleteBankAccount)
	g.Get("/payment/banks", h.ListBanks)
	g.Post("/payment/bank/resolve", h.ResolveBankAccount)
	g.Post("/payment/payconnect/connect", h.ConnectPayConnect)
	g.Delete("/payment/payconnect", h.DisconnectPayConnect)
	g.Post("/payment/payconnect/test", h.TestPayConnectConnection)
	g.Get("/payment/payconnect/providers", h.ListPayConnectProviders)
	g.Put("/payment/payconnect/preferred-provider", h.SetPayConnectPreferredProvider)
	g.Post("/payment/paystack/connect", h.ConnectPaystack)
	g.Delete("/payment/paystack", h.DisconnectPaystack)
	g.Post("/payment/paystack/test", h.TestPaystackConnection)

	// Automation rules
	g.Get("/rules", h.ListAutomationRules)
	g.Get("/rules/:ruleID", h.GetAutomationRule)
	g.Post("/rules", h.CreateAutomationRule)
	g.Post("/rules/ai/generate", h.GenerateAIAutomation)
	g.Patch("/rules/:ruleID", h.UpdateAutomationRule)
	g.Patch("/rules/:ruleID/toggle", h.ToggleAutomationRule)
	g.Delete("/rules/:ruleID", h.DeleteAutomationRule)

	// Automation logs
	g.Get("/logs", h.ListAutomationLogs)
}

// RegisterPublicRoutes mounts public webhook routes (no auth required).
func RegisterPublicRoutes(router fiber.Router, h *Handler) {
	router.Post("/webhooks/payconnect/:businessID", h.HandlePayConnectWebhook)
	router.Post("/webhooks/paystack/:businessID", h.HandlePaystackWebhook)
}
