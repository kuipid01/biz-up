package analytics

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/gofiber/fiber/v3/middleware/sse"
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
	userID, ok := c.Locals("user_id").(uuid.UUID)
	if !ok || userID == uuid.Nil {
		return apperrors.Unauthenticated(nil)
	}
	var body struct {
		Question string `json:"question"`
	}
	if err := c.Bind().JSON(&body); err != nil {
		return apperrors.Invalid(err)
	}
	res, err := h.service.Analyze(c.Context(), businessID, &userID, body.Question, parseQueryParams(c))
	if err != nil {
		return err
	}
	return c.JSON(res)
}

func (h *Handler) AnalyzeStream(c fiber.Ctx) error {
	businessID, err := parseBusinessID(c)
	if err != nil {
		return err
	}
	userID, ok := c.Locals("user_id").(uuid.UUID)
	if !ok || userID == uuid.Nil {
		return apperrors.Unauthenticated(nil)
	}
	var body struct {
		RequestID   string `json:"request_id"`
		Question    string `json:"question"`
		LastEventID int64  `json:"last_event_id"`
	}
	if err := c.Bind().JSON(&body); err != nil {
		return apperrors.Invalid(err)
	}
	requestID, err := uuid.Parse(body.RequestID)
	if err != nil {
		return apperrors.Invalid(fmt.Errorf("request_id must be a UUID"))
	}
	if body.LastEventID < 0 {
		return apperrors.Invalid(fmt.Errorf("last_event_id cannot be negative"))
	}
	params := parseQueryParams(c)
	query, created, err := h.service.BeginAIAnalysisStream(
		c.Context(), businessID, userID, requestID, body.Question, params,
	)
	if err != nil {
		return err
	}
	if created {
		if _, err := h.service.AppendAIAnalysisEvent(
			c.Context(), query.ID, requestID, "analysis.started",
			map[string]any{"question": query.Question, "status": "started"}, false,
		); err != nil {
			return err
		}
		go h.runAIAnalysisStream(businessID, userID, requestID, query.ID, query.Question, params)
	}
	return h.streamAIRequestEvents(c, businessID, userID, requestID, query.ID, body.LastEventID)
}

func (h *Handler) streamAIRequestEvents(c fiber.Ctx, businessID, userID, requestID, queryID uuid.UUID, cursor int64) error {
	return sse.New(sse.Config{
		Retry: time.Second,
		Handler: func(_ fiber.Ctx, stream *sse.Stream) error {
			ticker := time.NewTicker(250 * time.Millisecond)
			defer ticker.Stop()
			for {
				pollCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
				events, listErr := h.service.repo.ListAIQueryEvents(pollCtx, queryID, cursor, 50)
				current, queryErr := h.service.repo.AIQueryByRequest(pollCtx, businessID, userID, requestID)
				cancel()
				if listErr != nil {
					return listErr
				}
				if queryErr != nil {
					return queryErr
				}
				if len(events) > 0 {
					for _, event := range events {
						streamEvent := AIAnalysisStreamEvent{
							RequestID: requestID.String(), Sequence: event.Sequence,
							EventType: event.EventType, Payload: json.RawMessage(event.Payload),
							Completed: event.Completed,
						}
						if err := stream.Event(sse.Event{
							Name: event.EventType, ID: strconv.FormatInt(event.Sequence, 10), Data: streamEvent,
						}); err != nil {
							return nil
						}
						cursor = event.Sequence
						if event.Completed {
							return nil
						}
					}
					continue
				}
				if current.Status == "completed" || current.Status == "failed" || current.Status == "cancelled" {
					return nil
				}
				select {
				case <-stream.Done():
					return nil
				case <-ticker.C:
				}
			}
		},
	})(c)
}

func (h *Handler) CreateAIRequest(c fiber.Ctx) error {
	businessID, err := parseBusinessID(c)
	if err != nil {
		return err
	}
	userID, ok := c.Locals("user_id").(uuid.UUID)
	if !ok || userID == uuid.Nil {
		return apperrors.Unauthenticated(nil)
	}
	var body struct {
		RequestID string `json:"request_id"`
		Question  string `json:"question"`
	}
	if err := c.Bind().JSON(&body); err != nil {
		return apperrors.Invalid(err)
	}
	requestID := uuid.New()
	if strings.TrimSpace(body.RequestID) != "" {
		parsed, err := uuid.Parse(strings.TrimSpace(body.RequestID))
		if err != nil {
			return apperrors.Invalid(fmt.Errorf("request_id must be a UUID"))
		}
		requestID = parsed
	}
	params := parseQueryParams(c)
	query, created, err := h.service.BeginAIAnalysisStream(c.Context(), businessID, userID, requestID, body.Question, params)
	if err != nil {
		return err
	}
	if created {
		if _, err := h.service.AppendAIAnalysisEvent(c.Context(), query.ID, requestID, "request.started", map[string]any{
			"question": query.Question, "status": "started",
		}, false); err != nil {
			return err
		}
		go h.runAIAnalysisStream(businessID, userID, requestID, query.ID, query.Question, params)
	}
	return c.Status(fiber.StatusAccepted).JSON(fiber.Map{
		"request_id": requestID.String(),
		"status":     query.Status,
		"created":    created,
		"question":   query.Question,
		"created_at": query.CreatedAt,
	})
}

func (h *Handler) AIRequestEvents(c fiber.Ctx) error {
	businessID, err := parseBusinessID(c)
	if err != nil {
		return err
	}
	userID, ok := c.Locals("user_id").(uuid.UUID)
	if !ok || userID == uuid.Nil {
		return apperrors.Unauthenticated(nil)
	}
	requestID, err := uuid.Parse(c.Params("requestId"))
	if err != nil {
		return apperrors.Invalid(fmt.Errorf("request_id must be a UUID"))
	}
	cursor := int64(0)
	if v := strings.TrimSpace(c.Query("last_event_id")); v != "" {
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil || n < 0 {
			return apperrors.Invalid(fmt.Errorf("last_event_id must be a non-negative integer"))
		}
		cursor = n
	}
	if v := strings.TrimSpace(c.Get("Last-Event-ID")); v != "" {
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil || n < 0 {
			return apperrors.Invalid(fmt.Errorf("Last-Event-ID must be a non-negative integer"))
		}
		cursor = n
	}
	query, err := h.service.GetAIAnalysisRequest(c.Context(), businessID, userID, requestID)
	if err != nil {
		return err
	}
	return h.streamAIRequestEvents(c, businessID, userID, requestID, query.ID, cursor)
}

func (h *Handler) CancelAIRequest(c fiber.Ctx) error {
	businessID, err := parseBusinessID(c)
	if err != nil {
		return err
	}
	userID, ok := c.Locals("user_id").(uuid.UUID)
	if !ok || userID == uuid.Nil {
		return apperrors.Unauthenticated(nil)
	}
	requestID, err := uuid.Parse(c.Params("requestId"))
	if err != nil {
		return apperrors.Invalid(fmt.Errorf("request_id must be a UUID"))
	}
	query, err := h.service.CancelAIAnalysisRequest(c.Context(), businessID, userID, requestID)
	if err != nil {
		return err
	}
	return c.JSON(fiber.Map{"request_id": requestID.String(), "status": query.Status})
}

func (h *Handler) runAIAnalysisStream(
	businessID, userID, requestID, queryID uuid.UUID,
	question string,
	params QueryParams,
) {
	ctx, cancel := context.WithTimeout(context.Background(), aiAnalysisWorkerTimeout)
	defer cancel()
	h.service.RegisterAIRequestCancel(requestID, cancel)
	defer h.service.UnregisterAIRequestCancel(requestID)
	emit := func(eventType string, payload any) error {
		_, err := h.service.AppendAIAnalysisEvent(ctx, queryID, requestID, eventType, payload, false)
		return err
	}
	user := userID
	result, err := h.service.AnalyzeWithEvents(ctx, businessID, &user, requestID, question, params, emit)
	if err != nil {
		if errors.Is(err, context.Canceled) || ctx.Err() != nil {
			return
		}
		h.service.log().Error("AI analyst stream failed", "business_id", businessID, "request_id", requestID, "error", err)
		errorCtx, errorCancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer errorCancel()
		if _, appendErr := h.service.AppendAIAnalysisEvent(errorCtx, queryID, requestID, "request.failed", map[string]any{
			"status":  "failed",
			"step_id": "query",
			"code":    "analysis_failed",
			"message": "The analysis could not be completed. Please try again.",
		}, true); appendErr != nil {
			h.service.log().Error("AI analyst stream error could not be persisted", "request_id", requestID, "error", appendErr)
		}
		return
	}
	if ctx.Err() != nil {
		return
	}
	result.Datasets = []AIDataset{}
	finalCtx, finalCancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer finalCancel()
	if _, err := h.service.AppendAIAnalysisEvent(finalCtx, queryID, requestID, "response.completed", map[string]any{
		"status": "completed", "response": result, "completed": true,
	}, true); err != nil {
		h.service.log().Error("AI analyst stream completion could not be persisted", "request_id", requestID, "error", err)
	}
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
