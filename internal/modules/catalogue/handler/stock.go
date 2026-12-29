package handler

import (
	"fmt"
	"strings"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"

	apperrors "github.com/kuipid01/bizup/internal/platform/errors"
)

// LowStockProducts lists tracked variants at or below their alert threshold.
func (handler *Handler) LowStockProducts(c fiber.Ctx) error {
	businessID, ok := c.Locals("business_id").(uuid.UUID)
	if !ok {
		return apperrors.Unauthenticated(nil)
	}
	limit, err := optionalInteger(c.Query("limit"), 50)
	if err != nil {
		return apperrors.Invalid(fmt.Errorf("limit must be an integer"))
	}
	offset, err := optionalInteger(c.Query("offset"), 0)
	if err != nil {
		return apperrors.Invalid(fmt.Errorf("offset must be an integer"))
	}
	items, total, err := handler.catalogue.LowStockProducts(c.Context(), businessID, limit, offset)
	if err != nil {
		return err
	}
	return c.JSON(fiber.Map{"items": items, "total": total, "limit": limit, "offset": offset})
}

// StockSettings returns the business default low-stock threshold.
func (handler *Handler) StockSettings(c fiber.Ctx) error {
	businessID, ok := c.Locals("business_id").(uuid.UUID)
	if !ok {
		return apperrors.Unauthenticated(nil)
	}
	threshold, err := handler.catalogue.LowStockThreshold(c.Context(), businessID)
	if err != nil {
		return err
	}
	return c.JSON(fiber.Map{"default_low_stock_threshold": threshold})
}

// UpdateStockSettings saves the business default low-stock threshold.
func (handler *Handler) UpdateStockSettings(c fiber.Ctx) error {
	businessID, ok := c.Locals("business_id").(uuid.UUID)
	if !ok {
		return apperrors.Unauthenticated(nil)
	}
	var request struct {
		DefaultLowStockThreshold *int `json:"default_low_stock_threshold"`
	}
	if err := c.Bind().JSON(&request); err != nil {
		return apperrors.Invalid(fmt.Errorf("invalid JSON request"))
	}
	if request.DefaultLowStockThreshold == nil {
		return apperrors.Invalid(fmt.Errorf("default_low_stock_threshold is required"))
	}
	threshold, err := handler.catalogue.UpdateLowStockThreshold(c.Context(), businessID, *request.DefaultLowStockThreshold)
	if err != nil {
		return err
	}
	return c.JSON(fiber.Map{"default_low_stock_threshold": threshold})
}

// StockHistory returns the stock movement ledger for one variant.
func (handler *Handler) StockHistory(c fiber.Ctx) error {
	businessID, productID, err := handler.requestIDs(c)
	if err != nil {
		return err
	}
	variantID, err := uuid.Parse(strings.TrimSpace(c.Params("variantID")))
	if err != nil {
		return apperrors.Invalid(fmt.Errorf("variantID must be a UUID"))
	}
	limit, err := optionalInteger(c.Query("limit"), 50)
	if err != nil {
		return apperrors.Invalid(fmt.Errorf("limit must be an integer"))
	}
	offset, err := optionalInteger(c.Query("offset"), 0)
	if err != nil {
		return apperrors.Invalid(fmt.Errorf("offset must be an integer"))
	}
	items, total, err := handler.catalogue.StockHistory(c.Context(), businessID, productID, variantID, limit, offset)
	if err != nil {
		return err
	}
	return c.JSON(fiber.Map{"items": items, "total": total, "limit": limit, "offset": offset})
}
