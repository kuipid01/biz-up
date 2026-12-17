package analytics

import (
	"strconv"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"

	apperrors "github.com/kuipid01/bizup/internal/platform/errors"
)

type Handler struct {
	service *Service
}

func NewHandler(service *Service) *Handler {
	return &Handler{service: service}
}

func parseBusinessID(c fiber.Ctx) (uuid.UUID, error) {
	if id, ok := c.Locals("business_id").(uuid.UUID); ok && id != uuid.Nil {
		return id, nil
	}
	idStr := c.Params("businessId")
	if idStr == "" {
		idStr = c.Params("businessID")
	}
	id, err := uuid.Parse(idStr)
	if err != nil {
		return uuid.Nil, apperrors.Invalid(err)
	}
	return id, nil
}

func parseQueryParams(c fiber.Ctx) QueryParams {
	q := QueryParams{
		Range:       c.Query("range"),
		From:        c.Query("from"),
		To:          c.Query("to"),
		Granularity: c.Query("granularity"),
		Currency:    c.Query("currency"),
		Compare:     c.Query("compare") == "true" || c.Query("compare") == "1",
		Sort:        c.Query("sort"),
		Segment:     c.Query("segment"),
	}
	if v := c.Query("limit"); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			q.Limit = n
		}
	}
	if v := c.Query("offset"); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			q.Offset = n
		}
	}
	if c.Query("include_premium") == "true" || c.Query("include_premium") == "1" {
		q.IncludePremium = true
	}
	return q
}

func (h *Handler) Overview(c fiber.Ctx) error {
	businessID, err := parseBusinessID(c)
	if err != nil {
		return err
	}
	res, err := h.service.Overview(c.Context(), businessID, parseQueryParams(c))
	if err != nil {
		return err
	}
	return c.JSON(res)
}

func (h *Handler) Revenue(c fiber.Ctx) error {
	businessID, err := parseBusinessID(c)
	if err != nil {
		return err
	}
	res, err := h.service.Revenue(c.Context(), businessID, parseQueryParams(c))
	if err != nil {
		return err
	}
	return c.JSON(res)
}

func (h *Handler) Orders(c fiber.Ctx) error {
	businessID, err := parseBusinessID(c)
	if err != nil {
		return err
	}
	res, err := h.service.Orders(c.Context(), businessID, parseQueryParams(c))
	if err != nil {
		return err
	}
	return c.JSON(res)
}

func (h *Handler) Products(c fiber.Ctx) error {
	businessID, err := parseBusinessID(c)
	if err != nil {
		return err
	}
	res, err := h.service.Products(c.Context(), businessID, parseQueryParams(c))
	if err != nil {
		return err
	}
	return c.JSON(res)
}

func (h *Handler) Customers(c fiber.Ctx) error {
	businessID, err := parseBusinessID(c)
	if err != nil {
		return err
	}
	res, err := h.service.Customers(c.Context(), businessID, parseQueryParams(c))
	if err != nil {
		return err
	}
	return c.JSON(res)
}

func (h *Handler) Channels(c fiber.Ctx) error {
	businessID, err := parseBusinessID(c)
	if err != nil {
		return err
	}
	res, err := h.service.Channels(c.Context(), businessID, parseQueryParams(c))
	if err != nil {
		return err
	}
	return c.JSON(res)
}

func (h *Handler) Operations(c fiber.Ctx) error {
	businessID, err := parseBusinessID(c)
	if err != nil {
		return err
	}
	res, err := h.service.Operations(c.Context(), businessID, parseQueryParams(c))
	if err != nil {
		return err
	}
	return c.JSON(res)
}

func (h *Handler) Analyze(c fiber.Ctx) error {
	businessID, err := parseBusinessID(c)
	if err != nil {
		return err
	}
	var body struct {
		Question string `json:"question"`
	}
	if err := c.Bind().JSON(&body); err != nil {
		return apperrors.Invalid(err)
	}
	res, err := h.service.Analyze(c.Context(), businessID, nil, body.Question, parseQueryParams(c))
	if err != nil {
		return err
	}
	return c.JSON(res)
}

func (h *Handler) AIHistory(c fiber.Ctx) error {
	businessID, err := parseBusinessID(c)
	if err != nil {
		return err
	}
	limit := 20
	if v := c.Query("limit"); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			limit = n
		}
	}
	res, err := h.service.AIHistory(c.Context(), businessID, limit)
	if err != nil {
		return err
	}
	return c.JSON(fiber.Map{"items": res, "total": len(res)})
}

func (h *Handler) Export(c fiber.Ctx) error {
	businessID, err := parseBusinessID(c)
	if err != nil {
		return err
	}
	section := c.Query("section")
	if section == "" {
		section = c.Params("section")
	}
	data, filename, err := h.service.ExportCSV(c.Context(), businessID, section, parseQueryParams(c))
	if err != nil {
		return err
	}
	c.Set("Content-Disposition", "attachment; filename="+filename)
	c.Set("Content-Type", "text/csv")
	return c.Send(data)
}



func (h *Handler) Definitions(c fiber.Ctx) error {
	return c.JSON(fiber.Map{"items": MetricDefinitions()})
}

func (h *Handler) Reconcile(c fiber.Ctx) error {
	businessID, err := parseBusinessID(c)
	if err != nil {
		return err
	}
	days := 3
	if v := c.Query("days"); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			days = n
		}
	}
	n, err := h.service.RecomputeDailySnapshots(c.Context(), businessID, days)
	if err != nil {
		return err
	}
	return c.JSON(fiber.Map{"recomputed_days": n})
}

func (h *Handler) ListRecaps(c fiber.Ctx) error {
	businessID, err := parseBusinessID(c)
	if err != nil {
		return err
	}
	limit := 24
	offset := 0
	if v := c.Query("limit"); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			limit = n
		}
	}
	if v := c.Query("offset"); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			offset = n
		}
	}
	items, total, err := h.service.ListRecaps(c.Context(), businessID, c.Query("period_type"), limit, offset)
	if err != nil {
		return err
	}
	return c.JSON(fiber.Map{"items": items, "total": total})
}

func (h *Handler) GenerateRecap(c fiber.Ctx) error {
	businessID, err := parseBusinessID(c)
	if err != nil {
		return err
	}
	var body struct {
		PeriodType string `json:"period_type"`
		PeriodKey  string `json:"period_key"`
		Force      bool   `json:"force"`
	}
	_ = c.Bind().JSON(&body)
	recap, err := h.service.GenerateRecap(c.Context(), businessID, body.PeriodType, body.PeriodKey, body.Force)
	if err != nil {
		return err
	}
	return c.JSON(recap)
}

func (h *Handler) GetRecap(c fiber.Ctx) error {
	businessID, err := parseBusinessID(c)
	if err != nil {
		return err
	}
	recapID, err := uuid.Parse(c.Params("recapId"))
	if err != nil {
		return apperrors.Invalid(err)
	}
	recap, err := h.service.GetRecap(c.Context(), businessID, recapID)
	if err != nil {
		return err
	}
	return c.JSON(recap)
}

func (h *Handler) ShareRecap(c fiber.Ctx) error {
	businessID, err := parseBusinessID(c)
	if err != nil {
		return err
	}
	recapID, err := uuid.Parse(c.Params("recapId"))
	if err != nil {
		return apperrors.Invalid(err)
	}
	token, expires, err := h.service.ShareRecap(c.Context(), businessID, recapID)
	if err != nil {
		return err
	}
	return c.JSON(fiber.Map{"token": token, "expires_at": expires})
}

func (h *Handler) PublicRecap(c fiber.Ctx) error {
	token := c.Params("token")
	recap, err := h.service.PublicRecapByToken(c.Context(), token)
	if err != nil {
		return err
	}
	return c.JSON(recap)
}
