package handler

import "github.com/gofiber/fiber/v3"

func RegisterRoutes(router fiber.Router, handler *Handler) {
	router.Post("/categories", handler.CreateCategory)
	router.Get("/categories", handler.ListCategories)
	router.Get("/categories/:categoryID", handler.GetCategory)
	router.Patch("/categories/:categoryID", handler.UpdateCategory)
	router.Delete("/categories/:categoryID", handler.DeleteCategory)
	router.Post("/uploads/images", handler.UploadImage)
	router.Post("/uploads/videos", handler.UploadVideo)
	router.Delete("/uploads/media", handler.DeleteMedia)
	router.Post("/products/draft", handler.GenerateProductDraft)
	router.Post("/products", handler.CreateProduct)
	router.Get("/products", handler.ListProducts)
	router.Get("/products/low-stock", handler.LowStockProducts)
	router.Get("/products/stock-settings", handler.StockSettings)
	router.Patch("/products/stock-settings", handler.UpdateStockSettings)
	router.Get("/products/:productID/variants/:variantID/stock-movements", handler.StockHistory)
	router.Get("/products/:productID", handler.GetProduct)
	router.Patch("/products/:productID", handler.UpdateProduct)
	router.Post("/products/:productID/variants", handler.CreateProductVariant)
	router.Patch("/products/:productID/variants/:variantID", handler.UpdateProductVariant)
	router.Delete("/products/:productID/variants/:variantID", handler.DeleteProductVariant)
	router.Delete("/products/:productID", handler.DeleteProduct)
}
