package conversations

import (
	"time"

	"github.com/gofiber/fiber/v3"

	"github.com/kuipid01/bizup/internal/server/middleware"
)

func RegisterRoutes(router fiber.Router, handler *Handler) {
	router.Get("/conversations", handler.List)
	router.Post("/conversations", handler.Create)
	router.Get("/conversations/:conversationId", handler.Get)
	router.Delete("/conversations/:conversationId", handler.Delete)
	router.Get("/conversations/:conversationId/messages", handler.Messages)
	router.Post("/conversations/:conversationId/messages", handler.Reply)
	router.Post("/conversations/:conversationId/attachments", handler.UploadMerchantAttachment)
	router.Post("/conversations/:conversationId/typing", handler.Typing)
	router.Get("/conversations/:conversationId/events", handler.Events)
	router.Post("/conversations/:conversationId/access-grants", handler.CreateAccessGrant)
	router.Get("/conversations/:conversationId/access-grants", handler.ListAccessGrants)
	router.Delete("/conversations/:conversationId/access-grants/:grantId", handler.RevokeAccessGrant)
	router.Patch("/conversations/:conversationId/status", handler.UpdateStatus)
	router.Post("/conversations/:conversationId/read", handler.MarkAsRead)
}

// RegisterPublicRoutes exposes the customer chat and storefront without a
// business account. Every conversation route resolves the customer from the
// HttpOnly session cookie, never from an ID in the URL or body.
func RegisterPublicRoutes(api fiber.Router, handler *Handler) {
	chat := api.Group("/public/chat")
	chat.Post("/session", middleware.RateLimit(20, time.Minute), handler.ExchangeChatSession)
	chat.Get("/session", middleware.RateLimit(120, time.Minute), handler.ChatSession)
	chat.Get("/messages", middleware.RateLimit(120, time.Minute), handler.ChatMessages)
	chat.Post("/messages", middleware.RateLimit(60, time.Minute), handler.SendCustomerReply)
	chat.Post("/attachments", middleware.RateLimit(20, time.Minute), handler.UploadCustomerAttachment)
	chat.Get("/attachments/:attachmentId/content", middleware.RateLimit(240, time.Minute), handler.DownloadPublicAttachment)
	chat.Post("/read", middleware.RateLimit(120, time.Minute), handler.MarkCustomerConversationRead)
	chat.Post("/typing", middleware.RateLimit(180, time.Minute), handler.CustomerTyping)
	chat.Post("/logout", middleware.RateLimit(30, time.Minute), handler.LogoutChatSession)
	chat.Get("/events", middleware.RateLimit(60, time.Minute), handler.ChatEvents)

	// Secure order page used by the assistant for delivery capture and payment.
	chat.Get("/checkout", middleware.RateLimit(120, time.Minute), handler.DeliveryCheckoutView)
	chat.Post("/checkout/quote", middleware.RateLimit(120, time.Minute), handler.DeliveryQuote)
	chat.Post("/checkout/address", middleware.RateLimit(30, time.Minute), handler.SaveDeliveryAddress)
	chat.Post("/checkout/pay", middleware.RateLimit(20, time.Minute), handler.DeliveryCheckout)

	store := api.Group("/public/store")
	store.Get("/:businessId", handler.PublicStore)
	store.Get("/:businessId/products/:productId", handler.PublicProduct)

	// Customer order page. The signed token in the path is the only credential:
	// no account, no session cookie, and the handler only ever returns the
	// order that token names.
	api.Get("/public/orders/:token", middleware.RateLimit(120, time.Minute), handler.PublicOrder)
}
