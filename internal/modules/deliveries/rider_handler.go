package deliveries

import (
	"net/http"
	"time"

	"github.com/gofiber/fiber/v3"
)

const (
	riderSessionCookie = "biztika_rider_session"
	riderCookiePath    = "/api/v1/public/rider"
)

// CreateRider adds a rider to this store. The rider stays unverified until they
// tap the WhatsApp invite.
func (h *Handler) CreateRider(c fiber.Ctx) error {
	b, err := businessID(c)
	if err != nil {
		return err
	}
	var in RiderInput
	if err := c.Bind().JSON(&in); err != nil {
		return fiber.NewError(http.StatusBadRequest, "invalid request body")
	}
	rider, err := h.service.CreateRider(c.Context(), b, in)
	if err != nil {
		return fail(err)
	}
	return c.Status(http.StatusCreated).JSON(rider)
}

// UpdateRider changes the fields that were sent and keeps the rest.
func (h *Handler) UpdateRider(c fiber.Ctx) error {
	b, err := businessID(c)
	if err != nil {
		return err
	}
	riderID, err := paramID(c, "riderID")
	if err != nil {
		return err
	}
	var in RiderUpdate
	if err := c.Bind().JSON(&in); err != nil {
		return fiber.NewError(http.StatusBadRequest, "invalid request body")
	}
	rider, err := h.service.UpdateRider(c.Context(), b, riderID, in)
	if err != nil {
		return fail(err)
	}
	return c.JSON(rider)
}

func (h *Handler) RiderAccessLink(c fiber.Ctx) error {
	b, err := businessID(c)
	if err != nil {
		return err
	}
	riderID, err := paramID(c, "riderID")
	if err != nil {
		return err
	}
	link, err := h.service.CreateRiderAccessLink(c.Context(), b, riderID, actorID(c))
	if err != nil {
		return fail(err)
	}
	c.Set(fiber.HeaderCacheControl, "no-store")
	return c.Status(http.StatusCreated).JSON(link)
}

func (h *Handler) RevokeRiderAccess(c fiber.Ctx) error {
	b, err := businessID(c)
	if err != nil {
		return err
	}
	riderID, err := paramID(c, "riderID")
	if err != nil {
		return err
	}
	if err := h.service.RevokeRiderAccess(c.Context(), b, riderID); err != nil {
		return fail(err)
	}
	return c.SendStatus(http.StatusNoContent)
}

func (h *Handler) ExchangeRiderSession(c fiber.Ctx) error {
	var in struct {
		Token string `json:"token"`
	}
	if err := c.Bind().JSON(&in); err != nil {
		return fiber.NewError(http.StatusBadRequest, "rider link is required")
	}
	c.Set(fiber.HeaderCacheControl, "no-store")
	token, app, err := h.service.ExchangeRiderAccess(c.Context(), in.Token)
	if err != nil {
		return fail(err)
	}
	h.setRiderCookie(c, token, app.SessionExpiresAt)
	return c.JSON(app)
}

func (h *Handler) RequireRider(c fiber.Ctx) error {
	c.Set(fiber.HeaderCacheControl, "no-store")
	identity, err := h.service.AuthenticateRider(c.Context(), c.Cookies(riderSessionCookie))
	if err != nil {
		return fail(err)
	}
	c.Locals("rider_identity", identity)
	return c.Next()
}

func (h *Handler) GetRiderApp(c fiber.Ctx) error {
	identity, ok := c.Locals("rider_identity").(*RiderIdentity)
	if !ok {
		return fail(authenticationRequired())
	}
	app, err := h.service.RiderApp(c.Context(), identity)
	if err != nil {
		return fail(err)
	}
	return c.JSON(app)
}

func (h *Handler) LogoutRider(c fiber.Ctx) error {
	if identity, err := h.service.AuthenticateRider(c.Context(), c.Cookies(riderSessionCookie)); err == nil {
		_ = h.service.LogoutRider(c.Context(), identity)
	}
	h.clearRiderCookie(c)
	return c.SendStatus(http.StatusNoContent)
}

func (h *Handler) RiderTracking(c fiber.Ctx) error {
	identity, ok := c.Locals("rider_identity").(*RiderIdentity)
	if !ok {
		return fail(authenticationRequired())
	}
	deliveryID, err := paramID(c, "deliveryID")
	if err != nil {
		return err
	}
	var in RiderTrackingInput
	if err := c.Bind().JSON(&in); err != nil {
		return fiber.NewError(http.StatusBadRequest, "invalid tracking update")
	}
	d, err := h.service.UpdateRiderTracking(c.Context(), identity, deliveryID, in)
	if err != nil {
		return fail(err)
	}
	return c.JSON(d)
}

func (h *Handler) RiderTransition(c fiber.Ctx) error {
	identity, ok := c.Locals("rider_identity").(*RiderIdentity)
	if !ok {
		return fail(authenticationRequired())
	}
	deliveryID, err := paramID(c, "deliveryID")
	if err != nil {
		return err
	}
	var in TransitionInput
	if err := c.Bind().JSON(&in); err != nil {
		return fiber.NewError(http.StatusBadRequest, "invalid status update")
	}
	d, err := h.service.RiderTransition(c.Context(), identity, deliveryID, in)
	if err != nil {
		return fail(err)
	}
	return c.JSON(d)
}

func (h *Handler) RiderProof(c fiber.Ctx) error {
	identity, ok := c.Locals("rider_identity").(*RiderIdentity)
	if !ok || identity.Session == nil {
		return fail(authenticationRequired())
	}
	deliveryID, err := paramID(c, "deliveryID")
	if err != nil {
		return err
	}
	url, err := h.uploadImage(c, identity.Session.BusinessID)
	if err != nil {
		return err
	}
	d, err := h.service.SetRiderProof(c.Context(), identity, deliveryID, c.FormValue("kind"), url, c.FormValue("note"))
	if err != nil {
		return fail(err)
	}
	return c.Status(http.StatusCreated).JSON(d)
}

// RiderCollectCash lets the rider confirm the cash for their own delivery.
func (h *Handler) RiderCollectCash(c fiber.Ctx) error {
	identity, ok := c.Locals("rider_identity").(*RiderIdentity)
	if !ok || identity.Session == nil {
		return fail(authenticationRequired())
	}
	deliveryID, err := paramID(c, "deliveryID")
	if err != nil {
		return err
	}
	var in CashInput
	if len(c.Body()) > 0 {
		if err := c.Bind().JSON(&in); err != nil {
			return fiber.NewError(400, "invalid request body")
		}
	}
	d, err := h.service.CollectRiderCash(c.Context(), identity, deliveryID, in.AmountMinor)
	if err != nil {
		return fail(err)
	}
	return c.JSON(d)
}

func (h *Handler) setRiderCookie(c fiber.Ctx, token string, expires time.Time) {
	c.Cookie(&fiber.Cookie{
		Name: riderSessionCookie, Value: token, Path: riderCookiePath, HTTPOnly: true,
		Secure: h.secureCookies, SameSite: fiber.CookieSameSiteLaxMode,
		Expires: expires, MaxAge: int(time.Until(expires).Seconds()),
	})
}

func (h *Handler) clearRiderCookie(c fiber.Ctx) {
	c.Cookie(&fiber.Cookie{
		Name: riderSessionCookie, Value: "", Path: riderCookiePath, HTTPOnly: true,
		Secure: h.secureCookies, SameSite: fiber.CookieSameSiteLaxMode,
		Expires: time.Now().Add(-time.Hour), MaxAge: -1,
	})
}

func authenticationRequired() error {
	return fiber.NewError(http.StatusUnauthorized, "Sign in with your rider link to continue.")
}
