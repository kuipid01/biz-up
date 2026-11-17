package handler

import "github.com/gofiber/fiber/v3"

func RegisterRoutes(
	router fiber.Router,
	handler *Handler,
	google *GoogleHandler,
	authenticate fiber.Handler,
	sensitive fiber.Handler,
) {
	router.Post("/register", sensitive, handler.Register)
	router.Post("/login", sensitive, handler.Login)
	router.Post("/refresh", handler.Refresh)
	router.Post("/logout", handler.Logout)
	router.Post("/verify-email", sensitive, handler.VerifyEmail)
	router.Post("/verify-email/resend", sensitive, handler.RequestEmailVerification)
	router.Post("/forgot-password", sensitive, handler.RequestPasswordReset)
	router.Post("/reset-password", sensitive, handler.ResetPassword)
	router.Post("/change-password", authenticate, handler.ChangePassword)

	if google == nil {
		router.Get("/google", GoogleUnavailable)
		router.Get("/google/callback", GoogleUnavailable)
		return
	}

	router.Get("/google", google.Start)
	router.Get("/google/callback", google.Callback)
}
