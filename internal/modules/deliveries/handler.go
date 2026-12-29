package deliveries

import (
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"

	apperrors "github.com/kuipid01/bizup/internal/platform/errors"
	"github.com/kuipid01/bizup/internal/platform/media"
)

type Handler struct {
	service       *Service
	media         media.Store
	secureCookies bool
}

func NewHandler(service *Service) *Handler { return &Handler{service: service} }

// SetSecureCookies should be enabled outside local development, matching the
// customer chat session cookie.
func (h *Handler) SetSecureCookies(secure bool) { h.secureCookies = secure }

func (h *Handler) SetMediaStore(store media.Store) { h.media = store }
func (h *Handler) Overview(c fiber.Ctx) error {
	b, err := businessID(c)
	if err != nil {
		return err
	}
	v, err := h.service.Overview(c.Context(), b)
	if err != nil {
		return fail(err)
	}
	return c.JSON(v)
}
func (h *Handler) List(c fiber.Ctx) error {
	b, err := businessID(c)
	if err != nil {
		return err
	}
	rider := uuid.Nil
	if raw := c.Query("rider_id"); raw != "" {
		rider, err = uuid.Parse(raw)
		if err != nil {
			return fiber.NewError(400, "invalid rider_id")
		}
	}
	limit, _ := strconv.Atoi(c.Query("limit", "25"))
	offset, _ := strconv.Atoi(c.Query("offset", "0"))
	p, err := h.service.List(c.Context(), b, ListFilter{Status: c.Query("status"), Search: c.Query("search"), RiderID: rider, From: c.Query("from"), To: c.Query("to"), Limit: limit, Offset: offset})
	if err != nil {
		return fail(err)
	}
	return c.JSON(p)
}
func (h *Handler) Get(c fiber.Ctx) error {
	b, err := businessID(c)
	if err != nil {
		return err
	}
	id, err := paramID(c, "deliveryID")
	if err != nil {
		return err
	}
	d, err := h.service.Get(c.Context(), b, id)
	if err != nil {
		return fail(err)
	}
	return c.JSON(d)
}

func (h *Handler) OrderDelivery(c fiber.Ctx) error {
	b, err := businessID(c)
	if err != nil {
		return err
	}
	orderID, err := paramID(c, "orderID")
	if err != nil {
		return err
	}
	d, err := h.service.OrderDelivery(c.Context(), b, orderID)
	if err != nil {
		return fail(err)
	}
	return c.JSON(fiber.Map{"delivery": d})
}

func (h *Handler) AssignOrder(c fiber.Ctx) error {
	b, err := businessID(c)
	if err != nil {
		return err
	}
	orderID, err := paramID(c, "orderID")
	if err != nil {
		return err
	}
	var in AssignInput
	if err := c.Bind().JSON(&in); err != nil {
		return fiber.NewError(400, "invalid request body")
	}
	d, err := h.service.AssignOrder(c.Context(), b, orderID, in.RiderID, actorID(c), in.Note)
	if err != nil {
		return fail(err)
	}
	return c.JSON(d)
}
func (h *Handler) Riders(c fiber.Ctx) error {
	b, err := businessID(c)
	if err != nil {
		return err
	}
	list, err := h.service.Riders(c.Context(), b)
	if err != nil {
		return fail(err)
	}
	return c.JSON(fiber.Map{"riders": list})
}
func (h *Handler) Candidates(c fiber.Ctx) error {
	b, err := businessID(c)
	if err != nil {
		return err
	}
	limit, _ := strconv.Atoi(c.Query("limit", "25"))
	offset, _ := strconv.Atoi(c.Query("offset", "0"))
	list, total, err := h.service.Candidates(c.Context(), b, limit, offset)
	if err != nil {
		return fail(err)
	}
	return c.JSON(fiber.Map{"items": list, "total": total, "limit": limit, "offset": offset})
}
func (h *Handler) Create(c fiber.Ctx) error {
	b, err := businessID(c)
	if err != nil {
		return err
	}
	var in CreateDeliveryInput
	if err := c.Bind().JSON(&in); err != nil {
		return fiber.NewError(400, "invalid request body")
	}
	d, err := h.service.Create(c.Context(), b, actorID(c), in)
	if err != nil {
		return fail(err)
	}
	return c.Status(http.StatusCreated).JSON(d)
}
func (h *Handler) Assign(c fiber.Ctx) error {
	b, err := businessID(c)
	if err != nil {
		return err
	}
	id, err := paramID(c, "deliveryID")
	if err != nil {
		return err
	}
	var in AssignInput
	if err := c.Bind().JSON(&in); err != nil {
		return fiber.NewError(400, "invalid request body")
	}
	d, err := h.service.Assign(c.Context(), b, id, in.RiderID, actorID(c), in.Note)
	if err != nil {
		return fail(err)
	}
	return c.JSON(d)
}

// CollectCash records the cash the rider took for a cash-on-delivery job. The
// body may leave the amount out; the order total is then used.
func (h *Handler) CollectCash(c fiber.Ctx) error {
	b, err := businessID(c)
	if err != nil {
		return err
	}
	id, err := paramID(c, "deliveryID")
	if err != nil {
		return err
	}
	var in CashInput
	if len(c.Body()) > 0 {
		if err := c.Bind().JSON(&in); err != nil {
			return fiber.NewError(400, "invalid request body")
		}
	}
	actor := actorID(c)
	if actor == nil {
		return fail(authenticationRequired())
	}
	d, err := h.service.CollectCash(c.Context(), b, id, CashCollectedMerchant, *actor, in.AmountMinor)
	if err != nil {
		return fail(err)
	}
	return c.JSON(d)
}

// SendRiderInvite sends the one-time WhatsApp opt-in to a rider.
func (h *Handler) SendRiderInvite(c fiber.Ctx) error {
	b, err := businessID(c)
	if err != nil {
		return err
	}
	riderID, err := paramID(c, "riderID")
	if err != nil {
		return err
	}
	rider, err := h.service.SendRiderInvite(c.Context(), b, riderID)
	if err != nil {
		return fail(err)
	}
	return c.JSON(rider)
}

// AcceptRiderManually verifies one rider by hand, with no WhatsApp message.
// The store owner uses it when the rider agreed directly.
func (h *Handler) AcceptRiderManually(c fiber.Ctx) error {
	b, err := businessID(c)
	if err != nil {
		return err
	}
	riderID, err := paramID(c, "riderID")
	if err != nil {
		return err
	}
	rider, err := h.service.AcceptRiderManually(c.Context(), b, riderID)
	if err != nil {
		return fail(err)
	}
	return c.JSON(rider)
}

// SendPing contacts the rider on WhatsApp or by automated call and returns the
// stored ping. A failed send is still a 201: the screen shows the failure and
// offers the phone fallback.
func (h *Handler) SendPing(c fiber.Ctx) error {
	b, err := businessID(c)
	if err != nil {
		return err
	}
	id, err := paramID(c, "deliveryID")
	if err != nil {
		return err
	}
	var in PingInput
	if err := c.Bind().JSON(&in); err != nil {
		return fiber.NewError(400, "invalid request body")
	}
	ping, err := h.service.SendPing(c.Context(), b, id, actorID(c), in)
	if err != nil {
		return fail(err)
	}
	return c.Status(fiber.StatusCreated).JSON(ping)
}

// Pings returns the contact history plus the cooldown and call-fallback flags.
func (h *Handler) Pings(c fiber.Ctx) error {
	b, err := businessID(c)
	if err != nil {
		return err
	}
	id, err := paramID(c, "deliveryID")
	if err != nil {
		return err
	}
	history, err := h.service.Pings(c.Context(), b, id)
	if err != nil {
		return fail(err)
	}
	return c.JSON(history)
}

// AutoAssign picks the rider with the store's assignment rule.
func (h *Handler) AutoAssign(c fiber.Ctx) error {
	b, err := businessID(c)
	if err != nil {
		return err
	}
	id, err := paramID(c, "deliveryID")
	if err != nil {
		return err
	}
	d, err := h.service.AssignBest(c.Context(), b, id, actorID(c))
	if err != nil {
		return fail(err)
	}
	return c.JSON(d)
}

func (h *Handler) Transition(c fiber.Ctx) error {
	b, err := businessID(c)
	if err != nil {
		return err
	}
	id, err := paramID(c, "deliveryID")
	if err != nil {
		return err
	}
	var in TransitionInput
	if err := c.Bind().JSON(&in); err != nil {
		return fiber.NewError(400, "invalid request body")
	}
	d, err := h.service.Transition(c.Context(), b, id, actorID(c), in)
	if err != nil {
		return fail(err)
	}
	return c.JSON(d)
}

func (h *Handler) UploadRiderPhoto(c fiber.Ctx) error {
	b, err := businessID(c)
	if err != nil {
		return err
	}
	riderID, err := paramID(c, "riderID")
	if err != nil {
		return err
	}
	url, err := h.uploadImage(c, b)
	if err != nil {
		return err
	}
	if err := h.service.SetRiderPhoto(c.Context(), b, riderID, url); err != nil {
		return fail(err)
	}
	return c.Status(http.StatusCreated).JSON(fiber.Map{"photo_url": url})
}

func (h *Handler) MerchantProof(c fiber.Ctx) error {
	b, err := businessID(c)
	if err != nil {
		return err
	}
	deliveryID, err := paramID(c, "deliveryID")
	if err != nil {
		return err
	}
	url, err := h.uploadImage(c, b)
	if err != nil {
		return err
	}
	d, err := h.service.SetMerchantProof(c.Context(), b, deliveryID, actorID(c), c.FormValue("kind"), url, c.FormValue("note"))
	if err != nil {
		return fail(err)
	}
	return c.Status(http.StatusCreated).JSON(d)
}

func (h *Handler) uploadImage(c fiber.Ctx, businessID uuid.UUID) (string, error) {
	if h.media == nil {
		return "", apperrors.Unavailable(fmt.Errorf("image storage is not configured"))
	}
	fileHeader, err := c.FormFile("file")
	if err != nil {
		return "", apperrors.Invalid(fmt.Errorf("choose an image to upload"))
	}
	if fileHeader.Size < 1 || fileHeader.Size > 5<<20 {
		return "", apperrors.Invalid(fmt.Errorf("images must be 5 MiB or smaller"))
	}
	file, err := fileHeader.Open()
	if err != nil {
		return "", fmt.Errorf("open uploaded image: %w", err)
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, (5<<20)+1))
	if err != nil {
		return "", fmt.Errorf("read uploaded image: %w", err)
	}
	if len(data) > 5<<20 {
		return "", apperrors.Invalid(fmt.Errorf("images must be 5 MiB or smaller"))
	}
	contentType, extension, ok := detectDeliveryImage(data)
	if !ok {
		return "", apperrors.Invalid(fmt.Errorf("image must be a JPEG, PNG, GIF, or WebP file"))
	}
	url, err := h.media.Upload(c.Context(), businessID, media.Image, data, contentType, extension)
	if err != nil {
		return "", err
	}
	return url, nil
}

func detectDeliveryImage(data []byte) (string, string, bool) {
	contentType := http.DetectContentType(data)
	extensions := map[string]string{"image/jpeg": ".jpg", "image/png": ".png", "image/gif": ".gif", "image/webp": ".webp"}
	extension, ok := extensions[contentType]
	return contentType, extension, ok
}
func (h *Handler) DeleteRider(c fiber.Ctx) error {
	b, err := businessID(c)
	if err != nil {
		return err
	}
	id, err := paramID(c, "riderID")
	if err != nil {
		return err
	}
	if err := h.service.DeleteRider(c.Context(), b, id, actorID(c)); err != nil {
		return fail(err)
	}
	return c.SendStatus(http.StatusNoContent)
}
func businessID(c fiber.Ctx) (uuid.UUID, error) {
	if id, ok := c.Locals("business_id").(uuid.UUID); ok && id != uuid.Nil {
		return id, nil
	}
	raw := c.Params("businessID")
	if raw == "" {
		raw = c.Params("businessId")
	}
	id, err := uuid.Parse(raw)
	if err != nil {
		return uuid.Nil, fiber.NewError(400, "invalid business ID")
	}
	return id, nil
}
func actorID(c fiber.Ctx) *uuid.UUID {
	if id, ok := c.Locals("user_id").(uuid.UUID); ok && id != uuid.Nil {
		return &id
	}
	return nil
}
func paramID(c fiber.Ctx, key string) (uuid.UUID, error) {
	id, err := uuid.Parse(c.Params(key))
	if err != nil {
		return uuid.Nil, fiber.NewError(400, "invalid "+strings.TrimSuffix(key, "ID")+" ID")
	}
	return id, nil
}
func fail(err error) error {
	if _, ok := apperrors.HTTPStatus(err); ok {
		return err
	}
	status := httpCode(err)
	if status >= 500 {
		return fiber.NewError(status, "delivery operation failed")
	}
	return fiber.NewError(status, err.Error())
}
