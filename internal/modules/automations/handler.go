package automations

import (
	"net/http"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"

	apperrors "github.com/kuipid01/bizup/internal/platform/errors"
)

// Handler handles HTTP requests for the automations module.
type Handler struct {
	service *Service
}

// NewHandler creates the automations HTTP handler.
func NewHandler(service *Service) *Handler {
	return &Handler{service: service}
}

// ─── Shipping Zones ──────────────────────────────────────────────────────────

func (h *Handler) ListShippingZones(c fiber.Ctx) error {
	businessID, err := parseBusinessID(c)
	if err != nil {
		return err
	}
	zones, err := h.service.ListShippingZones(c.Context(), businessID)
	if err != nil {
		return mapError(err)
	}
	return c.JSON(fiber.Map{"zones": zones})
}

func (h *Handler) CreateShippingZone(c fiber.Ctx) error {
	businessID, err := parseBusinessID(c)
	if err != nil {
		return err
	}
	var input CreateShippingZoneInput
	if err := c.Bind().JSON(&input); err != nil {
		return fiber.NewError(http.StatusBadRequest, "invalid request body")
	}
	zone, err := h.service.CreateShippingZone(c.Context(), businessID, input)
	if err != nil {
		return mapError(err)
	}
	return c.Status(http.StatusCreated).JSON(zone)
}

func (h *Handler) UpdateShippingZone(c fiber.Ctx) error {
	businessID, err := parseBusinessID(c)
	if err != nil {
		return err
	}
	zoneID, err := uuid.Parse(c.Params("zoneID"))
	if err != nil {
		return fiber.NewError(http.StatusBadRequest, "invalid zone ID")
	}
	var input UpdateShippingZoneInput
	if err := c.Bind().JSON(&input); err != nil {
		return fiber.NewError(http.StatusBadRequest, "invalid request body")
	}
	zone, err := h.service.UpdateShippingZone(c.Context(), businessID, zoneID, input)
	if err != nil {
		return mapError(err)
	}
	return c.JSON(zone)
}

func (h *Handler) DeleteShippingZone(c fiber.Ctx) error {
	businessID, err := parseBusinessID(c)
	if err != nil {
		return err
	}
	zoneID, err := uuid.Parse(c.Params("zoneID"))
	if err != nil {
		return fiber.NewError(http.StatusBadRequest, "invalid zone ID")
	}
	if err := h.service.DeleteShippingZone(c.Context(), businessID, zoneID); err != nil {
		return mapError(err)
	}
	return c.SendStatus(http.StatusNoContent)
}

// ─── Shipping Rates ──────────────────────────────────────────────────────────

func (h *Handler) CreateShippingRate(c fiber.Ctx) error {
	businessID, err := parseBusinessID(c)
	if err != nil {
		return err
	}
	var input CreateShippingRateInput
	if err := c.Bind().JSON(&input); err != nil {
		return fiber.NewError(http.StatusBadRequest, "invalid request body")
	}
	rate, err := h.service.CreateShippingRate(c.Context(), businessID, input)
	if err != nil {
		return mapError(err)
	}
	return c.Status(http.StatusCreated).JSON(rate)
}

func (h *Handler) UpdateShippingRate(c fiber.Ctx) error {
	businessID, err := parseBusinessID(c)
	if err != nil {
		return err
	}
	rateID, err := uuid.Parse(c.Params("rateID"))
	if err != nil {
		return fiber.NewError(http.StatusBadRequest, "invalid rate ID")
	}
	var input UpdateShippingRateInput
	if err := c.Bind().JSON(&input); err != nil {
		return fiber.NewError(http.StatusBadRequest, "invalid request body")
	}
	rate, err := h.service.UpdateShippingRate(c.Context(), businessID, rateID, input)
	if err != nil {
		return mapError(err)
	}
	return c.JSON(rate)
}

func (h *Handler) DeleteShippingRate(c fiber.Ctx) error {
	businessID, err := parseBusinessID(c)
	if err != nil {
		return err
	}
	rateID, err := uuid.Parse(c.Params("rateID"))
	if err != nil {
		return fiber.NewError(http.StatusBadRequest, "invalid rate ID")
	}
	if err := h.service.DeleteShippingRate(c.Context(), businessID, rateID); err != nil {
		return mapError(err)
	}
	return c.SendStatus(http.StatusNoContent)
}

// ─── Payment Config ──────────────────────────────────────────────────────────

func (h *Handler) GetPaymentConfig(c fiber.Ctx) error {
	businessID, err := parseBusinessID(c)
	if err != nil {
		return err
	}
	cfg, err := h.service.GetPaymentConfig(c.Context(), businessID)
	if err != nil {
		return mapError(err)
	}
	return c.JSON(cfg)
}

func (h *Handler) UpsertPaymentConfig(c fiber.Ctx) error {
	businessID, err := parseBusinessID(c)
	if err != nil {
		return err
	}
	var input UpsertPaymentConfigInput
	if err := c.Bind().JSON(&input); err != nil {
		return fiber.NewError(http.StatusBadRequest, "invalid request body")
	}
	cfg, err := h.service.UpsertPaymentConfig(c.Context(), businessID, input)
	if err != nil {
		return mapError(err)
	}
	return c.JSON(cfg)
}

func (h *Handler) ListBankAccounts(c fiber.Ctx) error {
	businessID, err := parseBusinessID(c)
	if err != nil {
		return err
	}
	accounts, err := h.service.ListBankAccounts(c.Context(), businessID)
	if err != nil {
		return mapError(err)
	}
	return c.JSON(fiber.Map{"accounts": accounts})
}

func (h *Handler) CreateBankAccount(c fiber.Ctx) error {
	businessID, err := parseBusinessID(c)
	if err != nil {
		return err
	}
	var input CreateBankAccountInput
	if err := c.Bind().JSON(&input); err != nil {
		return fiber.NewError(http.StatusBadRequest, "invalid request body")
	}
	account, err := h.service.CreateBankAccount(c.Context(), businessID, input)
	if err != nil {
		return mapError(err)
	}
	return c.Status(http.StatusCreated).JSON(account)
}

func (h *Handler) UpdateBankAccount(c fiber.Ctx) error {
	businessID, err := parseBusinessID(c)
	if err != nil {
		return err
	}
	accountID, err := uuid.Parse(c.Params("accountID"))
	if err != nil {
		return fiber.NewError(http.StatusBadRequest, "invalid bank account ID")
	}
	var input UpdateBankAccountInput
	if err := c.Bind().JSON(&input); err != nil {
		return fiber.NewError(http.StatusBadRequest, "invalid request body")
	}
	account, err := h.service.UpdateBankAccount(c.Context(), businessID, accountID, input)
	if err != nil {
		return mapError(err)
	}
	return c.JSON(account)
}

func (h *Handler) DeleteBankAccount(c fiber.Ctx) error {
	businessID, err := parseBusinessID(c)
	if err != nil {
		return err
	}
	accountID, err := uuid.Parse(c.Params("accountID"))
	if err != nil {
		return fiber.NewError(http.StatusBadRequest, "invalid bank account ID")
	}
	if err := h.service.DeleteBankAccount(c.Context(), businessID, accountID); err != nil {
		return mapError(err)
	}
	return c.SendStatus(http.StatusNoContent)
}

func (h *Handler) ListBanks(c fiber.Ctx) error {
	if _, err := parseBusinessID(c); err != nil {
		return err
	}
	banks, err := h.service.ListBanks(c.Context())
	if err != nil {
		return mapError(err)
	}
	return c.JSON(fiber.Map{"banks": banks})
}

func (h *Handler) ResolveBankAccount(c fiber.Ctx) error {
	if _, err := parseBusinessID(c); err != nil {
		return err
	}
	var input ResolveBankAccountInput
	if err := c.Bind().JSON(&input); err != nil {
		return fiber.NewError(http.StatusBadRequest, "invalid request body")
	}
	account, err := h.service.ResolveBankAccount(c.Context(), input)
	if err != nil {
		return mapError(err)
	}
	return c.JSON(account)
}

func (h *Handler) ConnectPayConnect(c fiber.Ctx) error {
	businessID, err := parseBusinessID(c)
	if err != nil {
		return err
	}
	userID, ok := c.Locals("user_id").(uuid.UUID)
	if !ok || userID == uuid.Nil {
		return apperrors.Unauthenticated(nil)
	}
	var input ConnectPayConnectInput
	if err := c.Bind().JSON(&input); err != nil {
		return fiber.NewError(http.StatusBadRequest, "invalid request body")
	}
	cfg, err := h.service.ConnectPayConnect(c.Context(), userID, businessID, input)
	if err != nil {
		return mapError(err)
	}
	return c.JSON(cfg)
}

func (h *Handler) DisconnectPayConnect(c fiber.Ctx) error {
	businessID, err := parseBusinessID(c)
	if err != nil {
		return err
	}
	if err := h.service.DisconnectPayConnect(c.Context(), businessID); err != nil {
		return mapError(err)
	}
	return c.SendStatus(http.StatusNoContent)
}

func (h *Handler) TestPayConnectConnection(c fiber.Ctx) error {
	businessID, err := parseBusinessID(c)
	if err != nil {
		return err
	}
	if err := h.service.TestPayConnectConnection(c.Context(), businessID); err != nil {
		return mapError(err)
	}
	return c.JSON(fiber.Map{"ok": true, "message": "PayConnect connection is healthy"})
}

func (h *Handler) ListPayConnectProviders(c fiber.Ctx) error {
	businessID, err := parseBusinessID(c)
	if err != nil {
		return err
	}
	providers, err := h.service.ListPayConnectProviders(c.Context(), businessID)
	if err != nil {
		return mapError(err)
	}
	return c.JSON(providers)
}

func (h *Handler) SetPayConnectPreferredProvider(c fiber.Ctx) error {
	businessID, err := parseBusinessID(c)
	if err != nil {
		return err
	}
	var input struct {
		Provider string `json:"provider"`
	}
	if err := c.Bind().JSON(&input); err != nil {
		return fiber.NewError(http.StatusBadRequest, "invalid request body")
	}
	providers, err := h.service.SetPayConnectPreferredProvider(c.Context(), businessID, input.Provider)
	if err != nil {
		return mapError(err)
	}
	return c.JSON(providers)
}

func (h *Handler) ConnectPaystack(c fiber.Ctx) error {
	businessID, err := parseBusinessID(c)
	if err != nil {
		return err
	}
	userID, ok := c.Locals("user_id").(uuid.UUID)
	if !ok || userID == uuid.Nil {
		return apperrors.Unauthenticated(nil)
	}
	var input ConnectPaystackInput
	if err := c.Bind().JSON(&input); err != nil {
		return fiber.NewError(http.StatusBadRequest, "invalid request body")
	}
	cfg, err := h.service.ConnectPaystack(c.Context(), userID, businessID, input)
	if err != nil {
		return mapError(err)
	}
	return c.JSON(cfg)
}

func (h *Handler) DisconnectPaystack(c fiber.Ctx) error {
	businessID, err := parseBusinessID(c)
	if err != nil {
		return err
	}
	if err := h.service.DisconnectPaystack(c.Context(), businessID); err != nil {
		return mapError(err)
	}
	return c.SendStatus(http.StatusNoContent)
}

func (h *Handler) TestPaystackConnection(c fiber.Ctx) error {
	businessID, err := parseBusinessID(c)
	if err != nil {
		return err
	}
	if err := h.service.TestPaystackConnection(c.Context(), businessID); err != nil {
		return mapError(err)
	}
	return c.JSON(fiber.Map{"ok": true, "message": "Paystack connection is healthy"})
}

// ─── Automation Rules ────────────────────────────────────────────────────────

func (h *Handler) ListAutomationRules(c fiber.Ctx) error {
	businessID, err := parseBusinessID(c)
	if err != nil {
		return err
	}
	rules, err := h.service.ListAutomationRules(c.Context(), businessID)
	if err != nil {
		return mapError(err)
	}
	return c.JSON(fiber.Map{"rules": rules})
}

func (h *Handler) GetAutomationRule(c fiber.Ctx) error {
	businessID, err := parseBusinessID(c)
	if err != nil {
		return err
	}
	ruleID, err := uuid.Parse(c.Params("ruleID"))
	if err != nil {
		return fiber.NewError(http.StatusBadRequest, "invalid rule ID")
	}
	rule, err := h.service.GetAutomationRule(c.Context(), businessID, ruleID)
	if err != nil {
		return mapError(err)
	}
	return c.JSON(rule)
}

func (h *Handler) CreateAutomationRule(c fiber.Ctx) error {
	businessID, err := parseBusinessID(c)
	if err != nil {
		return err
	}
	var input CreateAutomationRuleInput
	if err := c.Bind().JSON(&input); err != nil {
		return fiber.NewError(http.StatusBadRequest, "invalid request body")
	}
	rule, err := h.service.CreateAutomationRule(c.Context(), businessID, input)
	if err != nil {
		return mapError(err)
	}
	return c.Status(http.StatusCreated).JSON(rule)
}

func (h *Handler) UpdateAutomationRule(c fiber.Ctx) error {
	businessID, err := parseBusinessID(c)
	if err != nil {
		return err
	}
	ruleID, err := uuid.Parse(c.Params("ruleID"))
	if err != nil {
		return fiber.NewError(http.StatusBadRequest, "invalid rule ID")
	}
	var input UpdateAutomationRuleInput
	if err := c.Bind().JSON(&input); err != nil {
		return fiber.NewError(http.StatusBadRequest, "invalid request body")
	}
	rule, err := h.service.UpdateAutomationRule(c.Context(), businessID, ruleID, input)
	if err != nil {
		return mapError(err)
	}
	return c.JSON(rule)
}

func (h *Handler) ToggleAutomationRule(c fiber.Ctx) error {
	businessID, err := parseBusinessID(c)
	if err != nil {
		return err
	}
	ruleID, err := uuid.Parse(c.Params("ruleID"))
	if err != nil {
		return fiber.NewError(http.StatusBadRequest, "invalid rule ID")
	}
	var input ToggleAutomationRuleInput
	if err := c.Bind().JSON(&input); err != nil {
		return fiber.NewError(http.StatusBadRequest, "invalid request body")
	}
	rule, err := h.service.ToggleAutomationRule(c.Context(), businessID, ruleID, input.IsActive)
	if err != nil {
		return mapError(err)
	}
	return c.JSON(rule)
}

func (h *Handler) DeleteAutomationRule(c fiber.Ctx) error {
	businessID, err := parseBusinessID(c)
	if err != nil {
		return err
	}
	ruleID, err := uuid.Parse(c.Params("ruleID"))
	if err != nil {
		return fiber.NewError(http.StatusBadRequest, "invalid rule ID")
	}
	if err := h.service.DeleteAutomationRule(c.Context(), businessID, ruleID); err != nil {
		return mapError(err)
	}
	return c.SendStatus(http.StatusNoContent)
}

func (h *Handler) ListAutomationLogs(c fiber.Ctx) error {
	businessID, err := parseBusinessID(c)
	if err != nil {
		return err
	}
	var ruleID uuid.UUID
	if raw := c.Query("rule_id"); raw != "" {
		ruleID, _ = uuid.Parse(raw)
	}
	logs, err := h.service.ListAutomationLogs(c.Context(), businessID, ruleID, 50)
	if err != nil {
		return mapError(err)
	}
	return c.JSON(fiber.Map{"logs": logs})
}

// GenerateAIAutomation parses a natural-language description into an automation flow.
func (h *Handler) GenerateAIAutomation(c fiber.Ctx) error {
	businessID, err := parseBusinessID(c)
	if err != nil {
		return err
	}
	var req AIGenerateRequest
	if err := c.Bind().JSON(&req); err != nil {
		return fiber.NewError(http.StatusBadRequest, "invalid request body")
	}
	resp, err := h.service.GenerateAIAutomation(c.Context(), businessID, req.Prompt)
	if err != nil {
		return mapError(err)
	}
	return c.JSON(resp)
}

// ─── Public webhook (PayConnect → Biztika) ─────────────────────────────────────

func (h *Handler) HandlePayConnectWebhook(c fiber.Ctx) error {
	businessID, err := uuid.Parse(c.Params("businessID"))
	if err != nil {
		return fiber.NewError(http.StatusBadRequest, "invalid business ID")
	}
	body := c.Body()
	if err := h.service.ProcessPayConnectWebhook(c.Context(), businessID, body); err != nil {
		return mapError(err)
	}
	return c.JSON(fiber.Map{"received": true})
}

// HandlePaystackWebhook is public. Paystack signs each event with the
// merchant's secret key, so only a correctly signed body may settle an order.
func (h *Handler) HandlePaystackWebhook(c fiber.Ctx) error {
	businessID, err := uuid.Parse(c.Params("businessID"))
	if err != nil {
		return fiber.NewError(http.StatusBadRequest, "invalid business ID")
	}
	if err := h.service.ProcessPaystackWebhook(c.Context(), businessID, c.Body(), c.Get("X-Paystack-Signature")); err != nil {
		return mapError(err)
	}
	return c.JSON(fiber.Map{"status": "ok"})
}

// ─── Helpers ─────────────────────────────────────────────────────────────────

func parseBusinessID(c fiber.Ctx) (uuid.UUID, error) {
	id, err := uuid.Parse(c.Params("businessID"))
	if err != nil {
		return uuid.Nil, fiber.NewError(http.StatusBadRequest, "invalid business ID")
	}
	return id, nil
}

func mapError(err error) error {
	if status, ok := apperrors.HTTPStatus(err); ok {
		return fiber.NewError(status, err.Error())
	}
	return fiber.NewError(http.StatusInternalServerError, "internal error")
}
