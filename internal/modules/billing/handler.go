package billing

import (
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"

	"github.com/kuipid01/bizup/internal/modules/wallets"
	apperrors "github.com/kuipid01/bizup/internal/platform/errors"
	"github.com/kuipid01/bizup/internal/server/middleware"
)

type Handler struct {
	service       *Service
	walletService *wallets.Service
}

func NewHandler(service *Service) *Handler { return &Handler{service: service} }

func (h *Handler) SetWalletService(walletService *wallets.Service) { h.walletService = walletService }

func RegisterPublicRoutes(api fiber.Router, h *Handler) {
	api.Get("/pricing/plans", middleware.RateLimit(180, time.Minute), h.PublicPlans)
}

func RegisterMerchantRoutes(router fiber.Router, h *Handler) {
	g := router.Group("/billing", middleware.RateLimit(120, time.Minute))
	g.Get("/overview", h.Overview)
	g.Get("/subscription", h.Subscription)
	g.Get("/usage", h.Usage)
	g.Get("/usage/:usageID", h.UsageDetail)
	g.Get("/invoices", h.Invoices)
	g.Get("/invoices/:invoiceID", h.Invoice)
	g.Get("/invoices/:invoiceID/document", h.InvoiceDocument)
	g.Post("/invoices/:invoiceID/pay", middleware.RateLimit(20, time.Minute), h.PayInvoice)
	g.Get("/wallet", h.Wallet)
	g.Get("/wallet/transactions", h.WalletTransactions)
	g.Post("/wallet/fund", middleware.RateLimit(20, time.Minute), h.FundWallet)
	g.Patch("/wallet/settings", middleware.RateLimit(20, time.Minute), h.UpdateWalletSettings)
	g.Post("/postpaid/request", middleware.RateLimit(10, time.Minute), h.RequestPostpaid)
	g.Get("/postpaid", h.Postpaid)
	g.Get("/whatsapp", h.WhatsAppBilling)

	sub := router.Group("/subscriptions")
	sub.Get("/plans", h.Plans)
	sub.Get("/current", h.Subscription)
	sub.Post("/trial", middleware.RateLimit(10, time.Minute), h.StartTrial)
	sub.Post("/change-plan", middleware.RateLimit(10, time.Minute), h.ChangePlan)
	sub.Post("/checkout", middleware.RateLimit(10, time.Minute), h.StartSubscriptionCheckout)
	sub.Post("/checkout/verify", middleware.RateLimit(20, time.Minute), h.VerifySubscriptionCheckout)
	sub.Post("/cancel", middleware.RateLimit(10, time.Minute), h.Cancel)
}

func RegisterAdminRoutes(api fiber.Router, h *Handler, authenticate fiber.Handler, admin fiber.Handler) {
	api.Get("/admin/session", authenticate, admin, middleware.RateLimit(120, time.Minute), h.AdminSession)

	g := api.Group("/admin/billing", authenticate, admin, middleware.RateLimit(120, time.Minute))
	g.Get("/overview", h.AdminOverview)
	g.Get("/profitability", h.AdminProfitability)
	g.Get("/merchants", h.AdminMerchants)
	g.Get("/merchants/:businessID", h.AdminMerchant)
	g.Post("/merchants/:businessID/invoices", middleware.RateLimit(30, time.Minute), h.AdminGenerateInvoice)
	g.Get("/postpaid/requests", h.AdminPostpaidRequests)
	g.Post("/postpaid/:businessID/approve", middleware.RateLimit(30, time.Minute), h.AdminApprovePostpaid)
	g.Post("/postpaid/:businessID/suspend", middleware.RateLimit(30, time.Minute), h.AdminSuspendPostpaid)
	g.Patch("/merchants/:businessID/whatsapp/:connectionID", middleware.RateLimit(30, time.Minute), h.AdminUpdateWhatsAppBilling)

	p := api.Group("/admin/pricing", authenticate, admin, middleware.RateLimit(120, time.Minute))
	p.Get("/rules", h.AdminPricingRules)
	p.Post("/rules", middleware.RateLimit(30, time.Minute), h.AdminCreatePricingRule)
	p.Patch("/rules/:ruleID", middleware.RateLimit(30, time.Minute), h.AdminUpdatePricingRule)
	p.Get("/rate-cards", h.AdminRateCards)
	p.Post("/rate-cards", middleware.RateLimit(30, time.Minute), h.AdminCreateRateCard)
	p.Patch("/rate-cards/:rateCardID", middleware.RateLimit(30, time.Minute), h.AdminUpdateRateCard)
	p.Get("/fx-rates", h.AdminFXRates)
	p.Post("/fx-rates", middleware.RateLimit(30, time.Minute), h.AdminCreateFXRate)
	p.Get("/plans", h.AdminPlans)
	p.Post("/plans", middleware.RateLimit(30, time.Minute), h.AdminCreatePlan)
	p.Patch("/plans/:planID", middleware.RateLimit(30, time.Minute), h.AdminUpdatePlan)
	p.Get("/services", h.AdminServices)
}

func (h *Handler) AdminSession(c fiber.Ctx) error {
	return c.JSON(fiber.Map{"is_platform_admin": true})
}

func (h *Handler) Overview(c fiber.Ctx) error {
	businessID, err := businessIDFrom(c)
	if err != nil {
		return err
	}
	out, err := h.service.Overview(c.Context(), businessID)
	if err != nil {
		return mapBillingError(err)
	}
	return c.JSON(out)
}

func (h *Handler) Subscription(c fiber.Ctx) error {
	businessID, err := businessIDFrom(c)
	if err != nil {
		return err
	}
	sub, err := h.service.CurrentSubscription(c.Context(), businessID)
	if err != nil {
		return mapBillingError(err)
	}
	plans, err := h.service.PlansForBusiness(c.Context(), businessID)
	if err != nil {
		return mapBillingError(err)
	}
	return c.JSON(fiber.Map{"subscription": sub, "plans": plans})
}

func (h *Handler) PublicPlans(c fiber.Ctx) error {
	country := strings.TrimSpace(c.Query("country"))
	if country == "" {
		for _, header := range []string{"CF-IPCountry", "X-Vercel-IP-Country", "X-Country-Code", "CloudFront-Viewer-Country"} {
			if detected := strings.TrimSpace(c.Get(header)); detected != "" {
				country = detected
				break
			}
		}
	}
	out, err := h.service.LocalizedPlans(c.Context(), country)
	if err != nil {
		return mapBillingError(err)
	}
	c.Set("Cache-Control", "public, max-age=300, stale-while-revalidate=3600")
	return c.JSON(out)
}

func (h *Handler) Plans(c fiber.Ctx) error {
	businessID, err := businessIDFrom(c)
	if err != nil {
		return err
	}
	plans, err := h.service.PlansForBusiness(c.Context(), businessID)
	if err != nil {
		return mapBillingError(err)
	}
	return c.JSON(fiber.Map{"plans": plans})
}

func (h *Handler) Usage(c fiber.Ctx) error {
	businessID, err := businessIDFrom(c)
	if err != nil {
		return err
	}
	limit, _ := strconv.Atoi(c.Query("limit", "50"))
	offset, _ := strconv.Atoi(c.Query("offset", "0"))
	summary, rows, total, err := h.service.Usage(c.Context(), businessID, strings.TrimSpace(c.Query("service_key")), c.Query("from"), c.Query("to"), c.Query("search"), limit, offset)
	if err != nil {
		return mapBillingError(err)
	}
	return c.JSON(fiber.Map{"summary": summary, "usage": rows, "total": total})
}

func (h *Handler) UsageDetail(c fiber.Ctx) error {
	businessID, err := businessIDFrom(c)
	if err != nil {
		return err
	}
	id, err := uuid.Parse(c.Params("usageID"))
	if err != nil {
		return fiber.NewError(http.StatusBadRequest, "invalid usage ID")
	}
	row, err := h.service.UsageDetail(c.Context(), businessID, id)
	if err != nil {
		return mapBillingError(err)
	}
	return c.JSON(row)
}

func (h *Handler) Invoices(c fiber.Ctx) error {
	businessID, err := businessIDFrom(c)
	if err != nil {
		return err
	}
	limit, _ := strconv.Atoi(c.Query("limit", "50"))
	offset, _ := strconv.Atoi(c.Query("offset", "0"))
	rows, total, totals, err := h.service.Invoices(c.Context(), businessID, limit, offset, c.Query("search"))
	if err != nil {
		return mapBillingError(err)
	}
	return c.JSON(fiber.Map{"invoices": rows, "total": total, "limit": limit, "offset": offset, "totals": totals})
}

func (h *Handler) Invoice(c fiber.Ctx) error {
	businessID, err := businessIDFrom(c)
	if err != nil {
		return err
	}
	id, err := uuid.Parse(c.Params("invoiceID"))
	if err != nil {
		return fiber.NewError(http.StatusBadRequest, "invalid invoice ID")
	}
	row, err := h.service.Invoice(c.Context(), businessID, id)
	if err != nil {
		return mapBillingError(err)
	}
	return c.JSON(row)
}

func (h *Handler) InvoiceDocument(c fiber.Ctx) error {
	businessID, err := businessIDFrom(c)
	if err != nil {
		return err
	}
	id, err := uuid.Parse(c.Params("invoiceID"))
	if err != nil {
		return fiber.NewError(http.StatusBadRequest, "invalid invoice ID")
	}
	doc, err := h.service.InvoiceDocument(c.Context(), businessID, id)
	if err != nil {
		return mapBillingError(err)
	}
	c.Set(fiber.HeaderContentType, "text/html; charset=utf-8")
	return c.Send(doc)
}

func (h *Handler) PayInvoice(c fiber.Ctx) error {
	businessID, err := businessIDFrom(c)
	if err != nil {
		return err
	}
	id, err := uuid.Parse(c.Params("invoiceID"))
	if err != nil {
		return fiber.NewError(http.StatusBadRequest, "invalid invoice ID")
	}
	var in struct {
		AmountMinor    int64  `json:"amount_minor"`
		IdempotencyKey string `json:"idempotency_key"`
	}
	if err := c.Bind().JSON(&in); err != nil {
		return fiber.NewError(http.StatusBadRequest, "invalid request body")
	}
	row, err := h.service.PayInvoice(c.Context(), businessID, id, in.AmountMinor, in.IdempotencyKey)
	if err != nil {
		return mapBillingError(err)
	}
	return c.JSON(row)
}

func (h *Handler) Wallet(c fiber.Ctx) error {
	businessID, err := businessIDFrom(c)
	if err != nil {
		return err
	}
	wallet, reservations, err := h.service.Wallet(c.Context(), businessID)
	if err != nil {
		return mapBillingError(err)
	}
	credit, creditTxns, _ := h.service.Postpaid(c.Context(), businessID)
	return c.JSON(fiber.Map{
		"wallet": wallet, "reservations": reservations, "available_minor": wallet.BalanceMinor - wallet.ReservedMinor,
		"credit_account": credit, "credit_transactions": creditTxns,
	})
}

func (h *Handler) WalletTransactions(c fiber.Ctx) error {
	businessID, err := businessIDFrom(c)
	if err != nil {
		return err
	}
	limit, _ := strconv.Atoi(c.Query("limit", "50"))
	offset, _ := strconv.Atoi(c.Query("offset", "0"))
	rows, total, err := h.service.WalletTransactions(c.Context(), businessID, limit, offset, c.Query("search"), c.Query("kind"))
	if err != nil {
		return mapBillingError(err)
	}
	stats, err := h.service.WalletTransactionStats(c.Context(), businessID)
	if err != nil {
		return mapBillingError(err)
	}
	return c.JSON(fiber.Map{"transactions": rows, "total": total, "limit": limit, "offset": offset, "stats": stats})
}

func (h *Handler) FundWallet(c fiber.Ctx) error {
	if h.walletService == nil {
		return fiber.NewError(http.StatusServiceUnavailable, "wallet funding is unavailable")
	}
	businessID, err := businessIDFrom(c)
	if err != nil {
		return err
	}
	var in struct {
		AmountMinor int64  `json:"amount_minor"`
		Email       string `json:"email"`
	}
	if err := c.Bind().JSON(&in); err != nil {
		return fiber.NewError(http.StatusBadRequest, "invalid request body")
	}
	funding, err := h.walletService.StartFunding(c.Context(), businessID, in.AmountMinor, in.Email)
	if err != nil {
		if status, ok := apperrors.HTTPStatus(err); ok {
			return fiber.NewError(status, err.Error())
		}
		return fiber.NewError(http.StatusInternalServerError, "could not start funding")
	}
	return c.Status(http.StatusCreated).JSON(funding)
}

func (h *Handler) UpdateWalletSettings(c fiber.Ctx) error {
	businessID, err := businessIDFrom(c)
	if err != nil {
		return err
	}
	var in WalletSettingsPatch
	if err := c.Bind().JSON(&in); err != nil {
		return fiber.NewError(http.StatusBadRequest, "invalid request body")
	}
	wallet, err := h.service.UpdateWalletSettings(c.Context(), businessID, in)
	if err != nil {
		return mapBillingError(err)
	}
	return c.JSON(wallet)
}

func (h *Handler) RequestPostpaid(c fiber.Ctx) error {
	actorID, businessID, err := actorAndBusiness(c)
	if err != nil {
		return err
	}
	account, err := h.service.RequestPostpaid(c.Context(), actorID, businessID)
	if err != nil {
		return mapBillingError(err)
	}
	return c.Status(http.StatusCreated).JSON(account)
}

func (h *Handler) Postpaid(c fiber.Ctx) error {
	businessID, err := businessIDFrom(c)
	if err != nil {
		return err
	}
	account, txns, err := h.service.Postpaid(c.Context(), businessID)
	if err != nil {
		return mapBillingError(err)
	}
	return c.JSON(fiber.Map{"account": account, "transactions": txns})
}

func (h *Handler) StartTrial(c fiber.Ctx) error {
	actorID, businessID, err := actorAndBusiness(c)
	if err != nil {
		return err
	}
	var in struct {
		PlanID string `json:"plan_id"`
	}
	if err := c.Bind().JSON(&in); err != nil {
		return fiber.NewError(http.StatusBadRequest, "invalid request body")
	}
	planID, err := uuid.Parse(in.PlanID)
	if err != nil {
		return fiber.NewError(http.StatusBadRequest, "invalid plan ID")
	}
	sub, err := h.service.StartTrial(c.Context(), actorID, businessID, planID)
	if err != nil {
		return mapBillingError(err)
	}
	return c.Status(http.StatusCreated).JSON(sub)
}

func (h *Handler) StartSubscriptionCheckout(c fiber.Ctx) error {
	businessID, err := businessIDFrom(c)
	if err != nil {
		return err
	}
	var in struct {
		PlanID string `json:"plan_id"`
	}
	if err := c.Bind().JSON(&in); err != nil {
		return fiber.NewError(http.StatusBadRequest, "invalid request body")
	}
	planID, err := uuid.Parse(in.PlanID)
	if err != nil {
		return fiber.NewError(http.StatusBadRequest, "invalid plan ID")
	}
	checkout, err := h.service.StartSubscriptionCheckout(c.Context(), businessID, planID)
	if err != nil {
		return mapBillingError(err)
	}
	return c.Status(http.StatusCreated).JSON(checkout)
}

func (h *Handler) VerifySubscriptionCheckout(c fiber.Ctx) error {
	businessID, err := businessIDFrom(c)
	if err != nil {
		return err
	}
	var in struct {
		Reference string `json:"reference"`
	}
	if err := c.Bind().JSON(&in); err != nil {
		return fiber.NewError(http.StatusBadRequest, "invalid request body")
	}
	sub, err := h.service.VerifySubscriptionCheckout(c.Context(), businessID, in.Reference)
	if err != nil {
		return mapBillingError(err)
	}
	return c.JSON(fiber.Map{"subscription": sub})
}

func (h *Handler) ChangePlan(c fiber.Ctx) error {
	actorID, businessID, err := actorAndBusiness(c)
	if err != nil {
		return err
	}
	var in struct {
		PlanID         string `json:"plan_id"`
		IdempotencyKey string `json:"idempotency_key"`
	}
	if err := c.Bind().JSON(&in); err != nil {
		return fiber.NewError(http.StatusBadRequest, "invalid request body")
	}
	planID, err := uuid.Parse(in.PlanID)
	if err != nil {
		return fiber.NewError(http.StatusBadRequest, "invalid plan ID")
	}
	sub, err := h.service.ChangePlan(c.Context(), actorID, businessID, ChangePlanInput{PlanID: planID, IdempotencyKey: in.IdempotencyKey})
	if err != nil {
		return mapBillingError(err)
	}
	return c.JSON(sub)
}

func (h *Handler) Cancel(c fiber.Ctx) error {
	actorID, businessID, err := actorAndBusiness(c)
	if err != nil {
		return err
	}
	var in struct {
		Reason string `json:"reason"`
	}
	_ = c.Bind().JSON(&in)
	sub, err := h.service.CancelSubscription(c.Context(), actorID, businessID, in.Reason)
	if err != nil {
		return mapBillingError(err)
	}
	return c.JSON(sub)
}

func (h *Handler) WhatsAppBilling(c fiber.Ctx) error {
	businessID, err := businessIDFrom(c)
	if err != nil {
		return err
	}
	rows, err := h.service.ListWhatsAppBillingSettings(c.Context(), businessID)
	if err != nil {
		return mapBillingError(err)
	}
	return c.JSON(fiber.Map{"connections": rows})
}

func (h *Handler) AdminUpdateWhatsAppBilling(c fiber.Ctx) error {
	actorID, err := actorIDFrom(c)
	if err != nil {
		return err
	}
	businessID, err := uuid.Parse(c.Params("businessID"))
	if err != nil {
		return fiber.NewError(http.StatusBadRequest, "invalid business ID")
	}
	connectionID, err := uuid.Parse(c.Params("connectionID"))
	if err != nil {
		return fiber.NewError(http.StatusBadRequest, "invalid connection ID")
	}
	var in struct {
		BillingMode      string `json:"billing_mode"`
		ServiceAllowance int64  `json:"service_allowance"`
		CountryCode      string `json:"country_code"`
	}
	if err := c.Bind().JSON(&in); err != nil {
		return fiber.NewError(http.StatusBadRequest, "invalid request body")
	}
	row, err := h.service.UpdateWhatsAppBillingSetting(c.Context(), actorID, businessID, connectionID, in.BillingMode, in.ServiceAllowance, in.CountryCode)
	if err != nil {
		return mapBillingError(err)
	}
	return c.JSON(row)
}

func (h *Handler) AdminOverview(c fiber.Ctx) error {
	out, err := h.service.AdminOverview(c.Context())
	if err != nil {
		return mapBillingError(err)
	}
	return c.JSON(out)
}

func (h *Handler) AdminProfitability(c fiber.Ctx) error {
	var planID *uuid.UUID
	if raw := strings.TrimSpace(c.Query("plan_id")); raw != "" {
		id, err := uuid.Parse(raw)
		if err != nil {
			return fiber.NewError(http.StatusBadRequest, "invalid plan ID")
		}
		planID = &id
	}
	rows, err := h.service.Profitability(c.Context(), c.Query("from"), c.Query("to"), planID, c.Query("service_key"))
	if err != nil {
		return mapBillingError(err)
	}
	return c.JSON(fiber.Map{"merchants": rows})
}

func (h *Handler) AdminMerchants(c fiber.Ctx) error {
	rows, err := h.service.AdminMerchants(c.Context(), c.Query("from"), c.Query("to"))
	if err != nil {
		return mapBillingError(err)
	}
	return c.JSON(fiber.Map{"merchants": rows})
}

func (h *Handler) AdminMerchant(c fiber.Ctx) error {
	id, err := uuid.Parse(c.Params("businessID"))
	if err != nil {
		return fiber.NewError(http.StatusBadRequest, "invalid business ID")
	}
	row, spend, err := h.service.MerchantProfitability(c.Context(), id, c.Query("from"), c.Query("to"))
	if err != nil {
		return mapBillingError(err)
	}
	return c.JSON(fiber.Map{"merchant": row, "services": spend})
}

func (h *Handler) AdminGenerateInvoice(c fiber.Ctx) error {
	actorID, err := actorIDFrom(c)
	if err != nil {
		return err
	}
	businessID, err := uuid.Parse(c.Params("businessID"))
	if err != nil {
		return fiber.NewError(http.StatusBadRequest, "invalid business ID")
	}
	var in struct {
		PeriodStart string `json:"period_start"`
		PeriodEnd   string `json:"period_end"`
	}
	if err := c.Bind().JSON(&in); err != nil {
		return fiber.NewError(http.StatusBadRequest, "invalid request body")
	}
	start, err := time.Parse(time.RFC3339, in.PeriodStart)
	if err != nil {
		return fiber.NewError(http.StatusBadRequest, "period_start must be RFC3339")
	}
	end, err := time.Parse(time.RFC3339, in.PeriodEnd)
	if err != nil {
		return fiber.NewError(http.StatusBadRequest, "period_end must be RFC3339")
	}
	invoice, err := h.service.GenerateInvoiceAs(c.Context(), actorID, businessID, start.UTC(), end.UTC())
	if err != nil {
		return mapBillingError(err)
	}
	return c.Status(http.StatusCreated).JSON(invoice)
}

func (h *Handler) AdminPostpaidRequests(c fiber.Ctx) error {
	rows, err := h.service.PostpaidRequests(c.Context(), c.Query("status"))
	if err != nil {
		return mapBillingError(err)
	}
	return c.JSON(fiber.Map{"requests": rows})
}

func (h *Handler) AdminApprovePostpaid(c fiber.Ctx) error {
	actorID, err := actorIDFrom(c)
	if err != nil {
		return err
	}
	businessID, err := uuid.Parse(c.Params("businessID"))
	if err != nil {
		return fiber.NewError(http.StatusBadRequest, "invalid business ID")
	}
	var in struct {
		CreditLimitMinor int64 `json:"credit_limit_minor"`
		PaymentTermsDays int   `json:"payment_terms_days"`
	}
	if err := c.Bind().JSON(&in); err != nil {
		return fiber.NewError(http.StatusBadRequest, "invalid request body")
	}
	account, err := h.service.ApprovePostpaid(c.Context(), actorID, businessID, in.CreditLimitMinor, in.PaymentTermsDays)
	if err != nil {
		return mapBillingError(err)
	}
	return c.JSON(account)
}

func (h *Handler) AdminSuspendPostpaid(c fiber.Ctx) error {
	actorID, err := actorIDFrom(c)
	if err != nil {
		return err
	}
	businessID, err := uuid.Parse(c.Params("businessID"))
	if err != nil {
		return fiber.NewError(http.StatusBadRequest, "invalid business ID")
	}
	var in struct {
		Reason string `json:"reason"`
	}
	_ = c.Bind().JSON(&in)
	account, err := h.service.SuspendPostpaid(c.Context(), actorID, businessID, in.Reason)
	if err != nil {
		return mapBillingError(err)
	}
	return c.JSON(account)
}

func (h *Handler) AdminPricingRules(c fiber.Ctx) error {
	rows, err := h.service.Repository().ListPricingRules(c.Context())
	if err != nil {
		return mapBillingError(err)
	}
	return c.JSON(fiber.Map{"rules": rows})
}

func (h *Handler) AdminCreatePricingRule(c fiber.Ctx) error {
	actorID, err := actorIDFrom(c)
	if err != nil {
		return err
	}
	var in PricingRuleInput
	if err := c.Bind().JSON(&in); err != nil {
		return fiber.NewError(http.StatusBadRequest, "invalid request body")
	}
	row, err := h.service.CreatePricingRule(c.Context(), actorID, in)
	if err != nil {
		return mapBillingError(err)
	}
	return c.Status(http.StatusCreated).JSON(row)
}

func (h *Handler) AdminUpdatePricingRule(c fiber.Ctx) error {
	actorID, err := actorIDFrom(c)
	if err != nil {
		return err
	}
	id, err := uuid.Parse(c.Params("ruleID"))
	if err != nil {
		return fiber.NewError(http.StatusBadRequest, "invalid rule ID")
	}
	var in PricingRuleInput
	if err := c.Bind().JSON(&in); err != nil {
		return fiber.NewError(http.StatusBadRequest, "invalid request body")
	}
	row, err := h.service.UpdatePricingRule(c.Context(), actorID, id, in)
	if err != nil {
		return mapBillingError(err)
	}
	return c.JSON(row)
}

func (h *Handler) AdminRateCards(c fiber.Ctx) error {
	rows, err := h.service.Repository().ListRateCards(c.Context())
	if err != nil {
		return mapBillingError(err)
	}
	return c.JSON(fiber.Map{"rate_cards": rows})
}

func (h *Handler) AdminCreateRateCard(c fiber.Ctx) error {
	actorID, err := actorIDFrom(c)
	if err != nil {
		return err
	}
	var in RateCardInput
	if err := c.Bind().JSON(&in); err != nil {
		return fiber.NewError(http.StatusBadRequest, "invalid request body")
	}
	row, err := h.service.CreateRateCard(c.Context(), actorID, in)
	if err != nil {
		return mapBillingError(err)
	}
	return c.Status(http.StatusCreated).JSON(row)
}

func (h *Handler) AdminUpdateRateCard(c fiber.Ctx) error {
	actorID, err := actorIDFrom(c)
	if err != nil {
		return err
	}
	id, err := uuid.Parse(c.Params("rateCardID"))
	if err != nil {
		return fiber.NewError(http.StatusBadRequest, "invalid rate card ID")
	}
	var in RateCardInput
	if err := c.Bind().JSON(&in); err != nil {
		return fiber.NewError(http.StatusBadRequest, "invalid request body")
	}
	row, err := h.service.UpdateRateCard(c.Context(), actorID, id, in)
	if err != nil {
		return mapBillingError(err)
	}
	return c.JSON(row)
}

func (h *Handler) AdminFXRates(c fiber.Ctx) error {
	rows, err := h.service.Repository().ListFXRates(c.Context())
	if err != nil {
		return mapBillingError(err)
	}
	return c.JSON(fiber.Map{"fx_rates": rows})
}

func (h *Handler) AdminCreateFXRate(c fiber.Ctx) error {
	actorID, err := actorIDFrom(c)
	if err != nil {
		return err
	}
	var in struct {
		BaseCurrency  string     `json:"base_currency"`
		QuoteCurrency string     `json:"quote_currency"`
		RateNanos     int64      `json:"rate_nanos"`
		Source        string     `json:"source"`
		EffectiveFrom *time.Time `json:"effective_from"`
	}
	if err := c.Bind().JSON(&in); err != nil {
		return fiber.NewError(http.StatusBadRequest, "invalid request body")
	}
	row, err := h.service.CreateFXRate(c.Context(), actorID, in.BaseCurrency, in.QuoteCurrency, in.RateNanos, in.Source, in.EffectiveFrom)
	if err != nil {
		return mapBillingError(err)
	}
	return c.Status(http.StatusCreated).JSON(row)
}

func (h *Handler) AdminPlans(c fiber.Ctx) error {
	rows, err := h.service.AdminPlans(c.Context())
	if err != nil {
		return mapBillingError(err)
	}
	return c.JSON(fiber.Map{"plans": rows})
}

func (h *Handler) AdminCreatePlan(c fiber.Ctx) error {
	actorID, err := actorIDFrom(c)
	if err != nil {
		return err
	}
	var in PlanInput
	if err := c.Bind().JSON(&in); err != nil {
		return fiber.NewError(http.StatusBadRequest, "invalid request body")
	}
	row, err := h.service.CreatePlan(c.Context(), actorID, in)
	if err != nil {
		return mapBillingError(err)
	}
	return c.Status(http.StatusCreated).JSON(row)
}

func (h *Handler) AdminUpdatePlan(c fiber.Ctx) error {
	actorID, err := actorIDFrom(c)
	if err != nil {
		return err
	}
	id, err := uuid.Parse(c.Params("planID"))
	if err != nil {
		return fiber.NewError(http.StatusBadRequest, "invalid plan ID")
	}
	var in PlanInput
	if err := c.Bind().JSON(&in); err != nil {
		return fiber.NewError(http.StatusBadRequest, "invalid request body")
	}
	row, err := h.service.UpdatePlan(c.Context(), actorID, id, in)
	if err != nil {
		return mapBillingError(err)
	}
	return c.JSON(row)
}

func (h *Handler) AdminServices(c fiber.Ctx) error {
	rows, err := h.service.Repository().ListServices(c.Context())
	if err != nil {
		return mapBillingError(err)
	}
	return c.JSON(fiber.Map{"services": rows})
}

func businessIDFrom(c fiber.Ctx) (uuid.UUID, error) {
	if id, ok := c.Locals("business_id").(uuid.UUID); ok && id != uuid.Nil {
		return id, nil
	}
	id, err := uuid.Parse(c.Params("businessID"))
	if err != nil {
		return uuid.Nil, fiber.NewError(http.StatusBadRequest, "invalid business ID")
	}
	return id, nil
}

func actorIDFrom(c fiber.Ctx) (uuid.UUID, error) {
	id, ok := c.Locals("user_id").(uuid.UUID)
	if !ok || id == uuid.Nil {
		return uuid.Nil, apperrors.Unauthenticated(nil)
	}
	return id, nil
}

func actorAndBusiness(c fiber.Ctx) (uuid.UUID, uuid.UUID, error) {
	actorID, err := actorIDFrom(c)
	if err != nil {
		return uuid.Nil, uuid.Nil, err
	}
	businessID, err := businessIDFrom(c)
	if err != nil {
		return uuid.Nil, uuid.Nil, err
	}
	return actorID, businessID, nil
}

func mapBillingError(err error) error {
	var balanceErr *InsufficientBalanceError
	if errors.As(err, &balanceErr) {
		return fiber.NewError(http.StatusConflict, balanceErr.Error())
	}
	if status, ok := apperrors.HTTPStatus(err); ok {
		return fiber.NewError(status, err.Error())
	}
	return fiber.NewError(http.StatusInternalServerError, "billing request failed")
}
