package customers

import "github.com/gofiber/fiber/v3"

func RegisterRoutes(router fiber.Router, handler *Handler) {
	// Customers
	router.Post("/customers", handler.CreateCustomer)
	router.Get("/customers", handler.ListCustomers)
	router.Get("/customers/:customerId", handler.GetCustomer)
	router.Patch("/customers/:customerId", handler.UpdateCustomer)
	router.Delete("/customers/:customerId", handler.DeleteCustomer)

	// Customer identities
	router.Get("/customers/:customerId/identities", handler.ListIdentities)
	router.Post("/customers/:customerId/identities", handler.CreateIdentity)

	// Customer addresses
	router.Get("/customers/:customerId/addresses", handler.ListAddresses)
	router.Post("/customers/:customerId/addresses", handler.CreateAddress)
	router.Patch("/customers/:customerId/addresses/:addressId", handler.UpdateAddress)
	router.Delete("/customers/:customerId/addresses/:addressId", handler.DeleteAddress)

	// Customer imports
	router.Post("/customer-imports", handler.CreateImport)
	router.Get("/customer-imports/:importId", handler.GetImport)
	router.Post("/customer-imports/:importId/preview", handler.PreviewImport)
	router.Post("/customer-imports/:importId/commit", handler.CommitImport)
}
