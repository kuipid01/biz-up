package emailstudio

import (
	"net/http"
	"strings"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"

	apperrors "github.com/kuipid01/bizup/internal/platform/errors"
)

type Handler struct {
	service *Service
}

func NewHandler(service *Service) *Handler { return &Handler{service: service} }

func (h *Handler) ListTemplates(c fiber.Ctx) error {
	businessID, err := businessFrom(c)
	if err != nil {
		return err
	}
	templates, err := h.service.ListTemplates(c.Context(), businessID, c.Query("category"), strings.TrimSpace(c.Query("search")))
	if err != nil {
		return mapError(err)
	}
	return c.JSON(fiber.Map{"templates": templates, "total": len(templates)})
}

func (h *Handler) CreateTemplate(c fiber.Ctx) error {
	businessID, err := businessFrom(c)
	if err != nil {
		return err
	}
	var in CreateTemplateInput
	if err := c.Bind().JSON(&in); err != nil {
		return fiber.NewError(http.StatusBadRequest, "invalid request body")
	}
	template, err := h.service.CreateTemplate(c.Context(), businessID, userFrom(c), in)
	if err != nil {
		return mapError(err)
	}
	return c.Status(http.StatusCreated).JSON(template)
}

func (h *Handler) GetTemplate(c fiber.Ctx) error {
	businessID, err := businessFrom(c)
	if err != nil {
		return err
	}
	templateID, err := templateParam(c)
	if err != nil {
		return err
	}
	template, err := h.service.GetTemplate(c.Context(), businessID, templateID)
	if err != nil {
		return mapError(err)
	}
	return c.JSON(template)
}

func (h *Handler) UpdateTemplate(c fiber.Ctx) error {
	businessID, err := businessFrom(c)
	if err != nil {
		return err
	}
	templateID, err := templateParam(c)
	if err != nil {
		return err
	}
	var in UpdateTemplateInput
	if err := c.Bind().JSON(&in); err != nil {
		return fiber.NewError(http.StatusBadRequest, "invalid request body")
	}
	template, err := h.service.UpdateTemplate(c.Context(), businessID, templateID, in)
	if err != nil {
		return mapError(err)
	}
	return c.JSON(template)
}

func (h *Handler) DeleteTemplate(c fiber.Ctx) error {
	businessID, err := businessFrom(c)
	if err != nil {
		return err
	}
	templateID, err := templateParam(c)
	if err != nil {
		return err
	}
	if err := h.service.DeleteTemplate(c.Context(), businessID, templateID); err != nil {
		return mapError(err)
	}
	return c.SendStatus(http.StatusNoContent)
}

func (h *Handler) DuplicateTemplate(c fiber.Ctx) error {
	businessID, err := businessFrom(c)
	if err != nil {
		return err
	}
	templateID, err := templateParam(c)
	if err != nil {
		return err
	}
	template, err := h.service.DuplicateTemplate(c.Context(), businessID, templateID, userFrom(c))
	if err != nil {
		return mapError(err)
	}
	return c.Status(http.StatusCreated).JSON(template)
}

func (h *Handler) PublishTemplate(c fiber.Ctx) error {
	businessID, err := businessFrom(c)
	if err != nil {
		return err
	}
	templateID, err := templateParam(c)
	if err != nil {
		return err
	}
	template, err := h.service.PublishTemplate(c.Context(), businessID, templateID, userFrom(c))
	if err != nil {
		return mapError(err)
	}
	return c.JSON(template)
}

func (h *Handler) SetDefaultTemplate(c fiber.Ctx) error {
	businessID, err := businessFrom(c)
	if err != nil {
		return err
	}
	templateID, err := templateParam(c)
	if err != nil {
		return err
	}
	template, err := h.service.SetDefaultTemplate(c.Context(), businessID, templateID)
	if err != nil {
		return mapError(err)
	}
	return c.JSON(template)
}

func (h *Handler) PreviewTemplate(c fiber.Ctx) error {
	businessID, err := businessFrom(c)
	if err != nil {
		return err
	}
	templateID, err := templateParam(c)
	if err != nil {
		return err
	}
	result, err := h.service.PreviewTemplate(c.Context(), businessID, templateID)
	if err != nil {
		return mapError(err)
	}
	return c.JSON(result)
}

func (h *Handler) PreviewBlocks(c fiber.Ctx) error {
	businessID, err := businessFrom(c)
	if err != nil {
		return err
	}
	var in struct {
		EmailType string  `json:"email_type"`
		Blocks    []Block `json:"blocks"`
	}
	if err := c.Bind().JSON(&in); err != nil {
		return fiber.NewError(http.StatusBadRequest, "invalid request body")
	}
	result, err := h.service.Preview(c.Context(), businessID, in.EmailType, in.Blocks)
	if err != nil {
		return mapError(err)
	}
	return c.JSON(result)
}

func (h *Handler) ValidateHTML(c fiber.Ctx) error {
	var in struct {
		HTML      string `json:"html"`
		EmailType string `json:"email_type"`
	}
	if err := c.Bind().JSON(&in); err != nil {
		return fiber.NewError(http.StatusBadRequest, "invalid request body")
	}
	return c.JSON(h.service.ValidateHTML(c.Context(), in.HTML, in.EmailType))
}

func (h *Handler) ImportHTML(c fiber.Ctx) error {
	businessID, err := businessFrom(c)
	if err != nil {
		return err
	}
	var in CreateTemplateInput
	if err := c.Bind().JSON(&in); err != nil {
		return fiber.NewError(http.StatusBadRequest, "invalid request body")
	}
	template, err := h.service.ImportHTML(c.Context(), businessID, userFrom(c), in)
	if err != nil {
		return mapError(err)
	}
	return c.Status(http.StatusCreated).JSON(template)
}

func (h *Handler) ImportBrief(c fiber.Ctx) error {
	businessID, err := businessFrom(c)
	if err != nil {
		return err
	}
	brief, err := h.service.ImportBrief(c.Context(), businessID, c.Query("email_type"))
	if err != nil {
		return mapError(err)
	}
	return c.JSON(brief)
}

func (h *Handler) GenerateHTML(c fiber.Ctx) error {
	businessID, err := businessFrom(c)
	if err != nil {
		return err
	}
	var in GenerateHTMLInput
	if err := c.Bind().JSON(&in); err != nil {
		return fiber.NewError(http.StatusBadRequest, "invalid request body")
	}
	result, err := h.service.GenerateHTML(c.Context(), businessID, in)
	if err != nil {
		return mapError(err)
	}
	return c.JSON(result)
}

func (h *Handler) Library(c fiber.Ctx) error {
	businessID, err := businessFrom(c)
	if err != nil {
		return err
	}
	list, err := h.service.Library(c.Context(), businessID)
	if err != nil {
		return mapError(err)
	}
	return c.JSON(fiber.Map{"templates": list})
}

func (h *Handler) PurchaseTemplate(c fiber.Ctx) error {
	businessID, err := businessFrom(c)
	if err != nil {
		return err
	}
	key := strings.TrimSpace(c.Params("key"))
	template, err := h.service.PurchaseTemplate(c.Context(), businessID, userFrom(c), key)
	if err != nil {
		return mapError(err)
	}
	return c.Status(http.StatusCreated).JSON(template)
}

func (h *Handler) Variables(c fiber.Ctx) error {
	emailType := strings.TrimSpace(c.Query("email_type"))
	variables := VariablesFor(emailType)
	if emailType == "" {
		seen := map[string]bool{}
		variables = nil
		for _, candidate := range EmailTypes {
			for _, variable := range VariablesFor(candidate) {
				if seen[variable.Path] {
					continue
				}
				seen[variable.Path] = true
				variables = append(variables, variable)
			}
		}
	}
	return c.JSON(fiber.Map{"variables": variables, "email_types": EmailTypes})
}

func (h *Handler) Settings(c fiber.Ctx) error {
	businessID, err := businessFrom(c)
	if err != nil {
		return err
	}
	settings, err := h.service.Settings(c.Context(), businessID)
	if err != nil {
		return mapError(err)
	}
	return c.JSON(settings)
}

func (h *Handler) UpdateSettings(c fiber.Ctx) error {
	businessID, err := businessFrom(c)
	if err != nil {
		return err
	}
	var in UpdateSettingsInput
	if err := c.Bind().JSON(&in); err != nil {
		return fiber.NewError(http.StatusBadRequest, "invalid request body")
	}
	settings, err := h.service.UpdateSettings(c.Context(), businessID, in)
	if err != nil {
		return mapError(err)
	}
	return c.JSON(settings)
}

func (h *Handler) Senders(c fiber.Ctx) error {
	businessID, err := businessFrom(c)
	if err != nil {
		return err
	}
	list, err := h.service.Senders(c.Context(), businessID)
	if err != nil {
		return mapError(err)
	}
	return c.JSON(list)
}

func (h *Handler) AddSender(c fiber.Ctx) error {
	businessID, err := businessFrom(c)
	if err != nil {
		return err
	}
	var in CreateSenderInput
	if err := c.Bind().JSON(&in); err != nil {
		return fiber.NewError(http.StatusBadRequest, "invalid request body")
	}
	sender, err := h.service.AddSender(c.Context(), businessID, userFrom(c), in)
	if err != nil {
		return mapError(err)
	}
	return c.Status(http.StatusCreated).JSON(sender)
}

// SetDefaultSender takes an empty sender_id to go back to the platform
// address, which is why it is a POST rather than a delete.
func (h *Handler) SetDefaultSender(c fiber.Ctx) error {
	businessID, err := businessFrom(c)
	if err != nil {
		return err
	}
	var in SetDefaultSenderInput
	if len(c.Body()) > 0 {
		if err := c.Bind().JSON(&in); err != nil {
			return fiber.NewError(http.StatusBadRequest, "invalid request body")
		}
	}
	var senderID *uuid.UUID
	if raw := strings.TrimSpace(in.SenderID); raw != "" {
		id, parseErr := uuid.Parse(raw)
		if parseErr != nil {
			return fiber.NewError(http.StatusBadRequest, "invalid sender ID")
		}
		senderID = &id
	}
	list, err := h.service.SetDefaultSender(c.Context(), businessID, senderID)
	if err != nil {
		return mapError(err)
	}
	return c.JSON(list)
}

func (h *Handler) DeleteSender(c fiber.Ctx) error {
	businessID, err := businessFrom(c)
	if err != nil {
		return err
	}
	senderID, err := senderParam(c)
	if err != nil {
		return err
	}
	if err := h.service.DeleteSender(c.Context(), businessID, senderID); err != nil {
		return mapError(err)
	}
	return c.SendStatus(http.StatusNoContent)
}

func (h *Handler) AddSenderDomain(c fiber.Ctx) error {
	businessID, err := businessFrom(c)
	if err != nil {
		return err
	}
	var in CreateSenderDomainInput
	if err := c.Bind().JSON(&in); err != nil {
		return fiber.NewError(http.StatusBadRequest, "invalid request body")
	}
	list, err := h.service.AddSenderDomain(c.Context(), businessID, userFrom(c), in)
	if err != nil {
		return mapError(err)
	}
	return c.Status(http.StatusCreated).JSON(list)
}

func (h *Handler) CheckSenderDomain(c fiber.Ctx) error {
	businessID, err := businessFrom(c)
	if err != nil {
		return err
	}
	list, err := h.service.CheckSenderDomain(c.Context(), businessID, c.Params("domain"))
	if err != nil {
		return mapError(err)
	}
	return c.JSON(list)
}

func (h *Handler) DeleteSenderDomain(c fiber.Ctx) error {
	businessID, err := businessFrom(c)
	if err != nil {
		return err
	}
	if err := h.service.DeleteSenderDomain(c.Context(), businessID, c.Params("domain")); err != nil {
		return mapError(err)
	}
	return c.SendStatus(http.StatusNoContent)
}

func senderParam(c fiber.Ctx) (uuid.UUID, error) {
	id, err := uuid.Parse(c.Params("senderID"))
	if err != nil {
		return uuid.Nil, fiber.NewError(http.StatusBadRequest, "invalid sender ID")
	}
	return id, nil
}

func (h *Handler) Automations(c fiber.Ctx) error {
	businessID, err := businessFrom(c)
	if err != nil {
		return err
	}
	list, err := h.service.Automations(c.Context(), businessID)
	if err != nil {
		return mapError(err)
	}
	return c.JSON(fiber.Map{"automations": list})
}

func (h *Handler) GetAutomation(c fiber.Ctx) error {
	businessID, err := businessFrom(c)
	if err != nil {
		return err
	}
	eventKey := strings.TrimSpace(c.Params("eventKey"))
	list, err := h.service.Automations(c.Context(), businessID)
	if err != nil {
		return mapError(err)
	}
	for _, automation := range list {
		if automation.EventKey == eventKey {
			return c.JSON(automation)
		}
	}
	return fiber.NewError(http.StatusNotFound, "email automation not found")
}

func (h *Handler) UpdateAutomation(c fiber.Ctx) error {
	businessID, err := businessFrom(c)
	if err != nil {
		return err
	}
	eventKey := strings.TrimSpace(c.Params("eventKey"))
	var in UpdateAutomationInput
	if err := c.Bind().JSON(&in); err != nil {
		return fiber.NewError(http.StatusBadRequest, "invalid request body")
	}
	automation, err := h.service.UpdateAutomation(c.Context(), businessID, eventKey, in)
	if err != nil {
		return mapError(err)
	}
	return c.JSON(automation)
}

func (h *Handler) Activity(c fiber.Ctx) error {
	businessID, err := businessFrom(c)
	if err != nil {
		return err
	}
	limit := queryInt(c, "limit", 25)
	offset := queryInt(c, "offset", 0)
	sends, total, err := h.service.Activity(c.Context(), businessID,
		c.Query("status"), c.Query("template_id"), c.Query("from"), c.Query("to"), limit, offset)
	if err != nil {
		return mapError(err)
	}
	return c.JSON(fiber.Map{"sends": sends, "total": total})
}

func (h *Handler) ActivityDetail(c fiber.Ctx) error {
	businessID, err := businessFrom(c)
	if err != nil {
		return err
	}
	sendID, err := uuid.Parse(c.Params("sendID"))
	if err != nil {
		return fiber.NewError(http.StatusBadRequest, "invalid email id")
	}
	send, err := h.service.ActivityDetail(c.Context(), businessID, sendID)
	if err != nil {
		return mapError(err)
	}
	return c.JSON(send)
}

func (h *Handler) Usage(c fiber.Ctx) error {
	businessID, err := businessFrom(c)
	if err != nil {
		return err
	}
	usage, err := h.service.Usage(c.Context(), businessID)
	if err != nil {
		return mapError(err)
	}
	return c.JSON(usage)
}

func (h *Handler) TestSend(c fiber.Ctx) error {
	businessID, err := businessFrom(c)
	if err != nil {
		return err
	}
	templateID, err := templateParam(c)
	if err != nil {
		return err
	}
	userID := userFrom(c)
	if userID == nil {
		return fiber.NewError(http.StatusUnauthorized, "sign in to send a test")
	}
	send, err := h.service.SendTest(c.Context(), businessID, templateID, *userID)
	if err != nil {
		return mapError(err)
	}
	return c.Status(http.StatusCreated).JSON(fiber.Map{
		"send":    send,
		"message": testSendMessage(send),
	})
}

func testSendMessage(send *SendDTO) string {
	if send.DryRun {
		return "Rendered but not sent: email sending is not live in this environment."
	}
	return "Sent to your account email."
}

func templateParam(c fiber.Ctx) (uuid.UUID, error) {
	id, err := uuid.Parse(c.Params("templateID"))
	if err != nil {
		return uuid.Nil, fiber.NewError(http.StatusBadRequest, "invalid template ID")
	}
	return id, nil
}

func queryInt(c fiber.Ctx, key string, fallback int) int {
	raw := strings.TrimSpace(c.Query(key))
	if raw == "" {
		return fallback
	}
	value := 0
	for _, digit := range raw {
		if digit < '0' || digit > '9' {
			return fallback
		}
		value = value*10 + int(digit-'0')
	}
	return value
}

func mapError(err error) error {
	if status, ok := apperrors.HTTPStatus(err); ok {
		return fiber.NewError(status, err.Error())
	}
	return fiber.NewError(http.StatusInternalServerError, "internal error")
}

func businessFrom(c fiber.Ctx) (uuid.UUID, error) {
	if id, ok := c.Locals("business_id").(uuid.UUID); ok && id != uuid.Nil {
		return id, nil
	}
	raw := c.Params("businessID")
	if raw == "" {
		raw = c.Params("businessId")
	}
	id, err := uuid.Parse(raw)
	if err != nil {
		return uuid.Nil, fiber.NewError(http.StatusBadRequest, "invalid business ID")
	}
	return id, nil
}

func userFrom(c fiber.Ctx) *uuid.UUID {
	if id, ok := c.Locals("user_id").(uuid.UUID); ok && id != uuid.Nil {
		return &id
	}
	return nil
}
