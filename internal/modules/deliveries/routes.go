package deliveries

import (
	"time"

	"github.com/gofiber/fiber/v3"

	"github.com/kuipid01/bizup/internal/server/middleware"
)

func RegisterRoutes(router fiber.Router, h *Handler) {
	g := router.Group("/deliveries")
	g.Get("/overview", h.Overview)
	// Rider management lives here: list, create, edit, invite, access link,
	// photo and delete all use this module and one table.
	g.Get("/riders", h.Riders)
	g.Post("/riders", h.CreateRider)
	g.Patch("/riders/:riderID", h.UpdateRider)
	g.Post("/riders/:riderID/access-link", h.RiderAccessLink)
	g.Delete("/riders/:riderID/access-link", h.RevokeRiderAccess)
	g.Post("/riders/:riderID/photo", h.UploadRiderPhoto)
	g.Post("/riders/:riderID/invite", h.SendRiderInvite)
	// Accept by hand: the owner verifies the rider directly, with no
	// WhatsApp message. For stores with no WhatsApp number connected yet.
	g.Post("/riders/:riderID/accept", h.AcceptRiderManually)
	// The only rider-deletion route: it releases active deliveries first and
	// keeps completed history intact.
	g.Delete("/riders/:riderID", h.DeleteRider)
	g.Get("/candidates", h.Candidates)
	g.Get("/orders/:orderID", h.OrderDelivery)
	g.Post("/orders/:orderID/assign", h.AssignOrder)
	g.Get("/", h.List)
	g.Post("/", h.Create)
	g.Get("/:deliveryID", h.Get)
	g.Post("/:deliveryID/assign", h.Assign)
	g.Post("/:deliveryID/auto-assign", h.AutoAssign)
	g.Post("/:deliveryID/transition", h.Transition)
	g.Post("/:deliveryID/proof", h.MerchantProof)
	// Cash on delivery: the store can mark the cash received on behalf of the
	// rider, for example when the rider has no phone signal.
	g.Post("/:deliveryID/collect-cash", h.CollectCash)
	// Contact rider: one WhatsApp message or automated call, plus its history.
	g.Post("/:deliveryID/ping", h.SendPing)
	g.Get("/:deliveryID/pings", h.Pings)
}

// RegisterPublicRoutes exposes the rider app without a merchant account. The
// magic link is exchanged for an HttpOnly session cookie; no rider or business
// ID in the URL is trusted.
func RegisterPublicRoutes(api fiber.Router, h *Handler) {
	public := api.Group("/public/rider")
	public.Post("/session", middleware.RateLimit(20, time.Minute), h.ExchangeRiderSession)
	public.Post("/logout", middleware.RateLimit(30, time.Minute), h.LogoutRider)
	public.Get("/session", middleware.RateLimit(120, time.Minute), h.RequireRider, h.GetRiderApp)
	public.Post("/deliveries/:deliveryID/tracking", middleware.RateLimit(180, time.Minute), h.RequireRider, h.RiderTracking)
	public.Post("/deliveries/:deliveryID/transition", middleware.RateLimit(60, time.Minute), h.RequireRider, h.RiderTransition)
	public.Post("/deliveries/:deliveryID/proof", middleware.RateLimit(60, time.Minute), h.RequireRider, h.RiderProof)
	public.Post("/deliveries/:deliveryID/collect-cash", middleware.RateLimit(60, time.Minute), h.RequireRider, h.RiderCollectCash)
}
