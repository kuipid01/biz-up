package orders

import "github.com/gofiber/fiber/v3"

func RegisterRoutes(router fiber.Router, handler *Handler) {
	router.Post("/orders", handler.CreateOrder)
	router.Get("/orders", handler.ListOrders)
	router.Get("/orders/:orderId", handler.GetOrder)
	router.Get("/orders/:orderId/progress-media", handler.ListOrderProgressMedia)
	router.Post("/orders/:orderId/progress-media", handler.AddOrderProgressMedia)
	router.Patch("/orders/:orderId", handler.UpdateOrder)
	router.Post("/orders/:orderId/cancel", handler.CancelOrder)
	router.Delete("/orders/:orderId", handler.DeleteOrder)
	router.Post("/orders/:orderId/verify-payment", handler.VerifyOrderPayment)
	router.Get("/customers/:customerId/orders", handler.ListCustomerOrders)
}
