package orders

import (
	"fmt"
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
		return uuid.Nil, apperrors.Invalid(fmt.Errorf("invalid business_id"))
	}
	return id, nil
}

func (h *Handler) CreateOrder(c fiber.Ctx) error {
	businessID, err := parseBusinessID(c)
	if err != nil {
		return err
	}

	var dto CreateOrderDTO
	if err := c.Bind().JSON(&dto); err != nil {
		return apperrors.Invalid(fmt.Errorf("invalid request body: %w", err))
	}

	order, err := h.service.CreateOrder(c.Context(), businessID, dto)
	if err != nil {
		return err
	}
	return c.Status(fiber.StatusCreated).JSON(order)
}

func (h *Handler) ListOrders(c fiber.Ctx) error {
	businessID, err := parseBusinessID(c)
	if err != nil {
		return err
	}

	limit, _ := strconv.Atoi(c.Query("limit", "20"))
	offset, _ := strconv.Atoi(c.Query("offset", "0"))
	orderStatus := c.Query("order_status")
	paymentStatus := c.Query("payment_status")
	search := c.Query("search")

	orders, total, err := h.service.ListOrders(c.Context(), businessID, OrderListFilter{
		Limit:         limit,
		Offset:        offset,
		Search:        search,
		OrderStatus:   orderStatus,
		PaymentStatus: paymentStatus,
	})
	if err != nil {
		return err
	}
	stats, err := h.service.OrderStats(c.Context(), businessID)
	if err != nil {
		return err
	}

	return c.JSON(fiber.Map{
		"items":  orders,
		"total":  total,
		"limit":  limit,
		"offset": offset,
		"stats":  stats,
	})
}

func (h *Handler) GetOrder(c fiber.Ctx) error {
	businessID, err := parseBusinessID(c)
	if err != nil {
		return err
	}

	orderID, err := uuid.Parse(c.Params("orderId"))
	if err != nil {
		return apperrors.NotFound(fmt.Errorf("invalid order_id"))
	}

	order, err := h.service.GetOrder(c.Context(), businessID, orderID)
	if err != nil {
		return err
	}
	return c.JSON(order)
}

// AddProgressMediaBody is the request shape for posting one progress photo or
// video. The URL must come from an earlier media upload for this business.
type AddProgressMediaBody struct {
	Kind    string `json:"kind"`
	URL     string `json:"url"`
	Caption string `json:"caption"`
}

// ListOrderProgressMedia returns the progress media on one order.
func (h *Handler) ListOrderProgressMedia(c fiber.Ctx) error {
	businessID, err := parseBusinessID(c)
	if err != nil {
		return err
	}
	orderID, err := uuid.Parse(c.Params("orderId"))
	if err != nil {
		return apperrors.NotFound(fmt.Errorf("invalid order_id"))
	}
	rows, err := h.service.ListProgressMedia(c.Context(), businessID, orderID)
	if err != nil {
		return err
	}
	return c.JSON(fiber.Map{"items": rows})
}

// AddOrderProgressMedia stores one progress photo or video on an order.
func (h *Handler) AddOrderProgressMedia(c fiber.Ctx) error {
	businessID, err := parseBusinessID(c)
	if err != nil {
		return err
	}
	orderID, err := uuid.Parse(c.Params("orderId"))
	if err != nil {
		return apperrors.NotFound(fmt.Errorf("invalid order_id"))
	}
	var body AddProgressMediaBody
	if err := c.Bind().JSON(&body); err != nil {
		return apperrors.Invalid(fmt.Errorf("invalid request body: %w", err))
	}
	row, err := h.service.AddProgressMedia(c.Context(), businessID, orderID, AddProgressMediaInput{
		Kind: body.Kind, URL: body.URL, Caption: body.Caption,
	})
	if err != nil {
		return err
	}
	return c.Status(fiber.StatusCreated).JSON(row)
}

func (h *Handler) UpdateOrder(c fiber.Ctx) error {
	businessID, err := parseBusinessID(c)
	if err != nil {
		return err
	}

	orderID, err := uuid.Parse(c.Params("orderId"))
	if err != nil {
		return apperrors.NotFound(fmt.Errorf("invalid order_id"))
	}

	var dto UpdateOrderDTO
	if err := c.Bind().JSON(&dto); err != nil {
		return apperrors.Invalid(fmt.Errorf("invalid request body: %w", err))
	}

	order, err := h.service.UpdateOrder(c.Context(), businessID, orderID, dto)
	if err != nil {
		return err
	}
	return c.JSON(order)
}

func (h *Handler) CancelOrder(c fiber.Ctx) error {
	businessID, err := parseBusinessID(c)
	if err != nil {
		return err
	}

	orderID, err := uuid.Parse(c.Params("orderId"))
	if err != nil {
		return apperrors.NotFound(fmt.Errorf("invalid order_id"))
	}

	order, err := h.service.CancelOrder(c.Context(), businessID, orderID)
	if err != nil {
		return err
	}
	return c.JSON(order)
}

func (h *Handler) DeleteOrder(c fiber.Ctx) error {
	businessID, err := parseBusinessID(c)
	if err != nil {
		return err
	}

	orderID, err := uuid.Parse(c.Params("orderId"))
	if err != nil {
		return apperrors.NotFound(fmt.Errorf("invalid order_id"))
	}

	if err := h.service.DeleteOrder(c.Context(), businessID, orderID); err != nil {
		return err
	}
	return c.SendStatus(fiber.StatusNoContent)
}

func (h *Handler) VerifyOrderPayment(c fiber.Ctx) error {
	businessID, err := parseBusinessID(c)
	if err != nil {
		return err
	}

	orderID, err := uuid.Parse(c.Params("orderId"))
	if err != nil {
		return apperrors.NotFound(fmt.Errorf("invalid order_id"))
	}

	var body struct {
		Reference string `json:"reference"`
	}
	_ = c.Bind().JSON(&body)

	order, err := h.service.VerifyOrderPayment(c.Context(), businessID, orderID, body.Reference)
	if err != nil {
		return err
	}
	return c.JSON(order)
}

func (h *Handler) ListCustomerOrders(c fiber.Ctx) error {
	businessID, err := parseBusinessID(c)
	if err != nil {
		return err
	}

	customerID, err := uuid.Parse(c.Params("customerId"))
	if err != nil {
		return apperrors.NotFound(fmt.Errorf("invalid customer_id"))
	}

	limit, _ := strconv.Atoi(c.Query("limit", "20"))
	offset, _ := strconv.Atoi(c.Query("offset", "0"))

	orders, total, err := h.service.ListCustomerOrders(c.Context(), businessID, customerID, limit, offset)
	if err != nil {
		return err
	}

	return c.JSON(fiber.Map{
		"items":  orders,
		"total":  total,
		"limit":  limit,
		"offset": offset,
	})
}
