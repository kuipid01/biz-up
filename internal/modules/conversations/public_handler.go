package conversations

import (
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/gofiber/fiber/v3/middleware/sse"
	"github.com/google/uuid"

	apperrors "github.com/kuipid01/bizup/internal/platform/errors"
	"github.com/kuipid01/bizup/internal/platform/media"
)

const (
	chatSessionCookie = "biztika_chat_session"
	chatCookiePath    = "/api/v1/public/chat"
	maxChatImageBytes = 5 << 20
)

// SetMediaStore enables image uploads for both merchant and customer chat.
func (h *Handler) SetMediaStore(store media.Store) {
	h.media = store
}

// SetSecureCookies should be enabled outside local development.
func (h *Handler) SetSecureCookies(secure bool) {
	h.secureCookies = secure
}

func (h *Handler) ExchangeChatSession(c fiber.Ctx) error {
	var dto SessionExchangeDTO
	if err := c.Bind().JSON(&dto); err != nil {
		return apperrors.Invalid(fmt.Errorf("conversation link is required"))
	}
	token, session, err := h.service.ExchangeAccessToken(c.Context(), dto.Token, dto.VerificationCode)
	if err != nil {
		return err
	}
	_, grant, conv, err := h.service.AuthenticateSession(c.Context(), token)
	if err != nil {
		return err
	}
	response, err := h.service.PublicSession(c.Context(), session, grant, conv, nil)
	if err != nil {
		return err
	}
	h.setSessionCookie(c, token, session.ExpiresAt)
	return c.JSON(response)
}

func (h *Handler) ChatSession(c fiber.Ctx) error {
	session, grant, conv, err := h.service.AuthenticateSession(c.Context(), c.Cookies(chatSessionCookie))
	if err != nil {
		return err
	}
	response, err := h.service.PublicSession(c.Context(), session, grant, conv, parseBefore(c.Query("before")))
	if err != nil {
		return err
	}
	return c.JSON(response)
}

func (h *Handler) ChatMessages(c fiber.Ctx) error {
	_, _, conv, err := h.service.AuthenticateSession(c.Context(), c.Cookies(chatSessionCookie))
	if err != nil {
		return err
	}
	response, err := h.service.PublicMessages(c.Context(), conv, parseBefore(c.Query("before")))
	if err != nil {
		return err
	}
	return c.JSON(response)
}

func (h *Handler) SendCustomerReply(c fiber.Ctx) error {
	session, grant, conv, err := h.service.AuthenticateSession(c.Context(), c.Cookies(chatSessionCookie))
	if err != nil {
		return err
	}
	var dto SendMessageDTO
	if err := c.Bind().JSON(&dto); err != nil {
		return apperrors.Invalid(fmt.Errorf("invalid message"))
	}
	msg, err := h.service.SendCustomerMessage(c.Context(), session, grant, conv, dto)
	if err != nil {
		return err
	}
	return c.Status(fiber.StatusCreated).JSON(h.service.presentMessage(c.Context(), conv.BusinessID, msg))
}

func (h *Handler) UploadCustomerAttachment(c fiber.Ctx) error {
	_, grant, conv, err := h.service.AuthenticateSession(c.Context(), c.Cookies(chatSessionCookie))
	if err != nil {
		return err
	}
	if !grant.AllowUploads {
		return apperrors.WithCode(apperrors.Forbidden(fmt.Errorf("customer uploads are disabled")), "chat_uploads_disabled", "Image uploads are disabled for this conversation link.")
	}
	return h.uploadAttachment(c, conv, SenderRoleCustomer)
}

// DownloadPublicAttachment proxies stored media only after validating the
// browser session and its conversation. Storage provider URLs are not exposed
// to the customer experience.
func (h *Handler) DownloadPublicAttachment(c fiber.Ctx) error {
	_, _, conv, err := h.service.AuthenticateSession(c.Context(), c.Cookies(chatSessionCookie))
	if err != nil {
		return err
	}
	attachmentID, err := uuid.Parse(c.Params("attachmentId"))
	if err != nil {
		return apperrors.NotFound(fmt.Errorf("attachment not found"))
	}
	attachment, err := h.service.repo.GetAttachment(c.Context(), conv.ID, attachmentID)
	if err != nil {
		return err
	}
	if attachment == nil || attachment.MessageID == nil {
		return apperrors.NotFound(fmt.Errorf("attachment not found"))
	}
	request, err := http.NewRequestWithContext(c.Context(), http.MethodGet, attachment.URL, nil)
	if err != nil {
		return fmt.Errorf("build attachment request: %w", err)
	}
	client := &http.Client{Timeout: 15 * time.Second}
	response, err := client.Do(request)
	if err != nil {
		return apperrors.Unavailable(fmt.Errorf("attachment storage is unavailable"))
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return apperrors.NotFound(fmt.Errorf("attachment is unavailable"))
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, 10<<20))
	if err != nil {
		return fmt.Errorf("read attachment: %w", err)
	}
	contentType := response.Header.Get("Content-Type")
	if !strings.HasPrefix(contentType, "image/") {
		contentType = attachment.MimeType
	}
	if contentType == "" {
		contentType = "application/octet-stream"
	}
	c.Set(fiber.HeaderContentType, contentType)
	c.Set(fiber.HeaderCacheControl, "private, max-age=300")
	return c.Send(data)
}

func (h *Handler) MarkCustomerConversationRead(c fiber.Ctx) error {
	_, _, conv, err := h.service.AuthenticateSession(c.Context(), c.Cookies(chatSessionCookie))
	if err != nil {
		return err
	}
	if err := h.service.MarkCustomerRead(c.Context(), conv); err != nil {
		return err
	}
	return c.SendStatus(fiber.StatusNoContent)
}

func (h *Handler) CustomerTyping(c fiber.Ctx) error {
	_, _, conv, err := h.service.AuthenticateSession(c.Context(), c.Cookies(chatSessionCookie))
	if err != nil {
		return err
	}
	h.service.PublishTyping(conv.ID, "customer")
	return c.SendStatus(fiber.StatusNoContent)
}

func (h *Handler) LogoutChatSession(c fiber.Ctx) error {
	session, _, _, err := h.service.AuthenticateSession(c.Context(), c.Cookies(chatSessionCookie))
	if err == nil && session != nil {
		_ = h.service.repo.RevokeSession(c.Context(), session.ID)
	}
	h.clearSessionCookie(c)
	return c.SendStatus(fiber.StatusNoContent)
}

func (h *Handler) ChatEvents(c fiber.Ctx) error {
	_, _, conv, err := h.service.AuthenticateSession(c.Context(), c.Cookies(chatSessionCookie))
	if err != nil {
		return err
	}
	events, unsubscribe := h.service.Subscribe(conv.ID)
	return sse.New(sse.Config{Retry: 2 * time.Second, Handler: func(_ fiber.Ctx, stream *sse.Stream) error {
		defer unsubscribe()
		for {
			select {
			case event := <-events:
				if err := stream.Event(sse.Event{Name: event.Type, ID: fmt.Sprintf("%d", event.OccurredAt.UnixMilli()), Data: event}); err != nil {
					return nil
				}
			case <-stream.Done():
				return nil
			}
		}
	}})(c)
}

func (h *Handler) CreateAccessGrant(c fiber.Ctx) error {
	businessID, err := parseBusinessID(c)
	if err != nil {
		return err
	}
	convID, err := uuid.Parse(c.Params("conversationId"))
	if err != nil {
		return apperrors.NotFound(fmt.Errorf("invalid conversation_id"))
	}
	userID, _ := c.Locals("user_id").(uuid.UUID)
	var dto CreateAccessGrantDTO
	if len(c.Body()) > 0 {
		if err := c.Bind().JSON(&dto); err != nil {
			return apperrors.Invalid(fmt.Errorf("invalid link settings"))
		}
	}
	view, err := h.service.CreateAccessGrant(c.Context(), businessID, convID, userID, dto)
	if err != nil {
		return err
	}
	return c.Status(fiber.StatusCreated).JSON(view)
}

func (h *Handler) ListAccessGrants(c fiber.Ctx) error {
	businessID, err := parseBusinessID(c)
	if err != nil {
		return err
	}
	convID, err := uuid.Parse(c.Params("conversationId"))
	if err != nil {
		return apperrors.NotFound(fmt.Errorf("invalid conversation_id"))
	}
	grants, err := h.service.ListAccessGrants(c.Context(), businessID, convID)
	if err != nil {
		return err
	}
	return c.JSON(fiber.Map{"items": grants})
}

func (h *Handler) RevokeAccessGrant(c fiber.Ctx) error {
	businessID, err := parseBusinessID(c)
	if err != nil {
		return err
	}
	convID, err := uuid.Parse(c.Params("conversationId"))
	if err != nil {
		return apperrors.NotFound(fmt.Errorf("invalid conversation_id"))
	}
	grantID, err := uuid.Parse(c.Params("grantId"))
	if err != nil {
		return apperrors.NotFound(fmt.Errorf("invalid grant_id"))
	}
	userID, _ := c.Locals("user_id").(uuid.UUID)
	if err := h.service.RevokeAccessGrant(c.Context(), businessID, convID, grantID, userID); err != nil {
		return err
	}
	return c.SendStatus(fiber.StatusNoContent)
}

func (h *Handler) UploadMerchantAttachment(c fiber.Ctx) error {
	businessID, err := parseBusinessID(c)
	if err != nil {
		return err
	}
	convID, err := uuid.Parse(c.Params("conversationId"))
	if err != nil {
		return apperrors.NotFound(fmt.Errorf("invalid conversation_id"))
	}
	conv, err := h.service.GetConversation(c.Context(), businessID, convID)
	if err != nil {
		return err
	}
	return h.uploadAttachment(c, conv, SenderRoleYou)
}

func (h *Handler) uploadAttachment(c fiber.Ctx, conv *Conversation, role SenderRole) error {
	if h.media == nil {
		return apperrors.Unavailable(fmt.Errorf("image storage is not configured"))
	}
	fileHeader, err := c.FormFile("file")
	if err != nil {
		return apperrors.Invalid(fmt.Errorf("choose an image to upload"))
	}
	if fileHeader.Size < 1 || fileHeader.Size > maxChatImageBytes {
		return apperrors.Invalid(fmt.Errorf("images must be 5 MiB or smaller"))
	}
	file, err := fileHeader.Open()
	if err != nil {
		return fmt.Errorf("open uploaded image: %w", err)
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, maxChatImageBytes+1))
	if err != nil {
		return fmt.Errorf("read uploaded image: %w", err)
	}
	if len(data) > maxChatImageBytes {
		return apperrors.Invalid(fmt.Errorf("images must be 5 MiB or smaller"))
	}
	contentType, extension, ok := detectChatImage(data)
	if !ok {
		return apperrors.Invalid(fmt.Errorf("image must be a JPEG, PNG, GIF, or WebP file"))
	}
	url, err := h.media.Upload(c.Context(), conv.BusinessID, media.Image, data, contentType, extension)
	if err != nil {
		return err
	}
	attachment, err := h.service.StageAttachment(c.Context(), conv, role, url, url, contentType, int64(len(data)))
	if err != nil {
		return err
	}
	return c.Status(fiber.StatusCreated).JSON(attachment)
}

func detectChatImage(data []byte) (string, string, bool) {
	contentType := http.DetectContentType(data)
	extensions := map[string]string{
		"image/jpeg": ".jpg", "image/png": ".png", "image/gif": ".gif", "image/webp": ".webp",
	}
	extension, ok := extensions[contentType]
	return contentType, extension, ok
}

func (h *Handler) setSessionCookie(c fiber.Ctx, token string, expires time.Time) {
	c.Cookie(&fiber.Cookie{
		Name: chatSessionCookie, Value: token, Path: chatCookiePath, HTTPOnly: true,
		Secure: h.secureCookies, SameSite: fiber.CookieSameSiteLaxMode,
		Expires: expires, MaxAge: int(time.Until(expires).Seconds()),
	})
}

func (h *Handler) clearSessionCookie(c fiber.Ctx) {
	c.Cookie(&fiber.Cookie{
		Name: chatSessionCookie, Value: "", Path: chatCookiePath, HTTPOnly: true,
		Secure: h.secureCookies, SameSite: fiber.CookieSameSiteLaxMode,
		Expires: time.Now().Add(-time.Hour), MaxAge: -1,
	})
}

func (h *Handler) PublicStore(c fiber.Ctx) error {
	businessID, err := uuid.Parse(c.Params("businessId"))
	if err != nil {
		return apperrors.NotFound(fmt.Errorf("store not found"))
	}
	limit := parseLimit(c.Query("limit"))
	offset := 0
	if value := strings.TrimSpace(c.Query("offset")); value != "" {
		_, _ = fmt.Sscanf(value, "%d", &offset)
	}
	store, err := h.service.PublicStore(c.Context(), businessID, limit, offset, c.Query("search"))
	if err != nil {
		return err
	}
	return c.JSON(store)
}

// DeliveryCheckoutView returns the cart, fee and saved addresses for the
// secure delivery page.
func (h *Handler) DeliveryCheckoutView(c fiber.Ctx) error {
	_, _, conv, err := h.service.AuthenticateSession(c.Context(), c.Cookies(chatSessionCookie))
	if err != nil {
		return err
	}
	view, err := h.service.CheckoutView(c.Context(), conv)
	if err != nil {
		return err
	}
	return c.JSON(view)
}

// DeliveryQuote prices a destination while the customer moves the map pin.
func (h *Handler) DeliveryQuote(c fiber.Ctx) error {
	_, _, conv, err := h.service.AuthenticateSession(c.Context(), c.Cookies(chatSessionCookie))
	if err != nil {
		return err
	}
	var dto QuoteDeliveryInput
	if err := c.Bind().JSON(&dto); err != nil {
		return apperrors.Invalid(fmt.Errorf("invalid delivery quote request"))
	}
	quote, err := h.service.QuoteDelivery(c.Context(), conv, dto)
	if err != nil {
		return err
	}
	return c.JSON(quote)
}

// SaveDeliveryAddress stores the pinned address and returns the new totals.
func (h *Handler) SaveDeliveryAddress(c fiber.Ctx) error {
	_, _, conv, err := h.service.AuthenticateSession(c.Context(), c.Cookies(chatSessionCookie))
	if err != nil {
		return err
	}
	var dto SaveDeliveryAddressInput
	if err := c.Bind().JSON(&dto); err != nil {
		return apperrors.Invalid(fmt.Errorf("invalid delivery address"))
	}
	view, err := h.service.SaveDeliveryAddress(c.Context(), conv, dto)
	if err != nil {
		return err
	}
	return c.JSON(view)
}

// DeliveryCheckout runs the same checkout as the assistant from the secure page.
func (h *Handler) DeliveryCheckout(c fiber.Ctx) error {
	_, _, conv, err := h.service.AuthenticateSession(c.Context(), c.Cookies(chatSessionCookie))
	if err != nil {
		return err
	}
	var dto struct {
		Method          string `json:"method"`
		FulfillmentMode string `json:"fulfillment_mode"`
		QuoteHash       string `json:"quote_hash"`
	}
	if err := c.Bind().JSON(&dto); err != nil {
		return apperrors.Invalid(fmt.Errorf("invalid checkout request"))
	}
	if dto.FulfillmentMode != "" && dto.FulfillmentMode != "delivery" && dto.FulfillmentMode != "pickup" {
		return apperrors.Invalid(fmt.Errorf("invalid fulfillment mode"))
	}
	message, handover, err := h.service.RunWebCheckout(c.Context(), conv, dto.Method, dto.FulfillmentMode, dto.QuoteHash)
	if err != nil {
		return err
	}
	return c.JSON(fiber.Map{"message": message, "handover": handover})
}

func (h *Handler) PublicProduct(c fiber.Ctx) error {
	businessID, err := uuid.Parse(c.Params("businessId"))
	if err != nil {
		return apperrors.NotFound(fmt.Errorf("store not found"))
	}
	productID, err := uuid.Parse(c.Params("productId"))
	if err != nil {
		return apperrors.NotFound(fmt.Errorf("product not found"))
	}
	product, err := h.service.PublicProduct(c.Context(), businessID, productID)
	if err != nil {
		return err
	}
	return c.JSON(product)
}

// PublicOrder serves one customer order page from its signed token. An
// invalid, expired or tampered token gets a plain not-found: the page never
// reveals which part of the link was wrong.
func (h *Handler) PublicOrder(c fiber.Ctx) error {
	view, err := h.service.PublicOrder(c.Context(), c.Params("token"))
	if err != nil || view == nil {
		return apperrors.NotFound(fmt.Errorf("order not found"))
	}
	return c.JSON(view)
}
