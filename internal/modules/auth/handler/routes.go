package handler

import "github.com/gofiber/fiber/v3"

func RegisterRoutes(
	router fiber.Router,
	handler *Handler,
	google *GoogleHandler,
	authenticate fiber.Handler,
) {
	router.Post("/register", handler.Register)
	router.Post("/login", handler.Login)
	router.Post("/refresh", handler.Refresh)
	router.Post("/logout", handler.Logout)
	router.Post("/verify-email", handler.VerifyEmail)
	router.Post("/verify-email/resend", handler.RequestEmailVerification)
	router.Post("/forgot-password", handler.RequestPasswordReset)
	router.Post("/reset-password", handler.ResetPassword)
	router.Post("/change-password", authenticate, handler.ChangePassword)

	if google == nil {
		router.Get("/google", GoogleUnavailable)
		router.Get("/google/callback", GoogleUnavailable)
		return
	}

	router.Get("/google", google.Start)
	router.Get("/google/callback", google.Callback)
}
