package handler

import "github.com/gofiber/fiber/v3"

func RegisterRoutes(router fiber.Router, handler *Handler) {
	router.Post("/categories", handler.CreateCategory)
	router.Get("/categories", handler.ListCategories)
	router.Get("/categories/:categoryID", handler.GetCategory)
	router.Patch("/categories/:categoryID", handler.UpdateCategory)
	router.Delete("/categories/:categoryID", handler.DeleteCategory)
	router.Post("/products", handler.CreateProduct)
	router.Get("/products", handler.ListProducts)
	router.Get("/products/:productID", handler.GetProduct)
	router.Patch("/products/:productID", handler.UpdateProduct)
	router.Delete("/products/:productID", handler.DeleteProduct)
}
