package handler

import (
	"fmt"
	"strconv"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"

	"github.com/kuipid01/bizup/internal/database/models"
	"github.com/kuipid01/bizup/internal/modules/catalogue/service"
	apperrors "github.com/kuipid01/bizup/internal/platform/errors"
)

// Handler translates authorized HTTP requests into catalogue service calls.
type Handler struct {
	catalogue *service.Service
}

// New creates a catalogue HTTP handler backed by the domain service.
func New(catalogue *service.Service) *Handler {
	return &Handler{catalogue: catalogue}
}

type categoryRequest struct {
	Key        string `json:"key"`
	Name       string `json:"name"`
	Attributes []struct {
		Key             string       `json:"key"`
		Label           string       `json:"label"`
		ValueType       string       `json:"value_type"`
		Required        bool         `json:"required"`
		Unit            string       `json:"unit"`
		ValidationRules models.JSONB `json:"validation_rules"`
	} `json:"attributes"`
}

// CreateCategory creates a tenant-owned category and its first schema version.
func (handler *Handler) CreateCategory(c fiber.Ctx) error {
	businessID, ok := c.Locals("business_id").(uuid.UUID)
	if !ok {
		return apperrors.Unauthenticated(nil)
	}
	var request categoryRequest
	if err := c.Bind().JSON(&request); err != nil {
		return apperrors.Invalid(fmt.Errorf("invalid JSON request"))
	}
	attributes := make([]service.AttributeInput, 0, len(request.Attributes))
	for _, attribute := range request.Attributes {
		attributes = append(attributes, service.AttributeInput{
			Key:             attribute.Key,
			Label:           attribute.Label,
			ValueType:       attribute.ValueType,
			Required:        attribute.Required,
			Unit:            attribute.Unit,
			ValidationRules: attribute.ValidationRules,
		})
	}
	category, err := handler.catalogue.CreateCategory(c.Context(), businessID, service.CreateCategoryInput{
		Key:        request.Key,
		Name:       request.Name,
		Attributes: attributes,
	})
	if err != nil {
		return err
	}
	return c.Status(fiber.StatusCreated).JSON(category)
}

// ListCategories returns shared and business-owned categories for the current
// authenticated business member.
func (handler *Handler) ListCategories(c fiber.Ctx) error {
	businessID, ok := c.Locals("business_id").(uuid.UUID)
	if !ok {
		return apperrors.Unauthenticated(nil)
	}
	categories, err := handler.catalogue.ListCategories(c.Context(), businessID)
	if err != nil {
		return err
	}
	return c.JSON(fiber.Map{"items": categories})
}

// GetCategory returns a shared or business-owned category visible to the
// current business member.
func (handler *Handler) GetCategory(c fiber.Ctx) error {
	businessID, categoryID, err := handler.categoryIDs(c)
	if err != nil {
		return err
	}
	category, err := handler.catalogue.GetCategory(c.Context(), businessID, categoryID)
	if err != nil {
		return err
	}
	return c.JSON(category)
}

// UpdateCategory changes only the label or active state, leaving published
// attribute schema versions unchanged.
func (handler *Handler) UpdateCategory(c fiber.Ctx) error {
	businessID, categoryID, err := handler.categoryIDs(c)
	if err != nil {
		return err
	}
	var request struct {
		Name   *string `json:"name"`
		Status *string `json:"status"`
	}
	if err := c.Bind().JSON(&request); err != nil {
		return apperrors.Invalid(fmt.Errorf("invalid JSON request"))
	}
	category, err := handler.catalogue.UpdateCategory(
		c.Context(), businessID, categoryID, request.Name, request.Status,
	)
	if err != nil {
		return err
	}
	return c.JSON(category)
}

// DeleteCategory soft-deletes a category owned by the current business.
func (handler *Handler) DeleteCategory(c fiber.Ctx) error {
	businessID, categoryID, err := handler.categoryIDs(c)
	if err != nil {
		return err
	}
	if err := handler.catalogue.DeleteCategory(c.Context(), businessID, categoryID); err != nil {
		return err
	}
	return c.SendStatus(fiber.StatusNoContent)
}

type productRequest struct {
	CategoryID  string       `json:"category_id"`
	Title       string       `json:"title"`
	Description string       `json:"description"`
	Status      string       `json:"status"`
	Attributes  models.JSONB `json:"attributes"`
	Variants    []struct {
		SKU              string       `json:"sku"`
		Barcode          string       `json:"barcode"`
		NormalPriceMinor int64        `json:"normal_price_minor"`
		Options          models.JSONB `json:"options"`
		Attributes       models.JSONB `json:"attributes"`
	} `json:"variants"`
}

// CreateProduct validates dynamic fields and creates a product with its
// independently purchasable variants.
func (handler *Handler) CreateProduct(c fiber.Ctx) error {
	businessID, ok := c.Locals("business_id").(uuid.UUID)
	if !ok {
		return apperrors.Unauthenticated(nil)
	}
	userID, ok := c.Locals("user_id").(uuid.UUID)
	if !ok {
		return apperrors.Unauthenticated(nil)
	}
	var request productRequest
	if err := c.Bind().JSON(&request); err != nil {
		return apperrors.Invalid(fmt.Errorf("invalid JSON request"))
	}
	categoryID, err := uuid.Parse(request.CategoryID)
	if err != nil {
		return apperrors.Invalid(fmt.Errorf("category_id must be a UUID"))
	}
	variants := make([]service.VariantInput, 0, len(request.Variants))
	for _, variant := range request.Variants {
		variants = append(variants, service.VariantInput{
			SKU:              variant.SKU,
			Barcode:          variant.Barcode,
			NormalPriceMinor: variant.NormalPriceMinor,
			Options:          variant.Options,
			Attributes:       variant.Attributes,
		})
	}
	product, err := handler.catalogue.CreateProduct(c.Context(), businessID, userID, service.CreateProductInput{
		CategoryID:  categoryID,
		Title:       request.Title,
		Description: request.Description,
		Status:      models.ProductStatus(request.Status),
		Attributes:  request.Attributes,
		Variants:    variants,
	})
	if err != nil {
		return err
	}
	return c.Status(fiber.StatusCreated).JSON(product)
}

// ListProducts returns a bounded page of products with their variants.
func (handler *Handler) ListProducts(c fiber.Ctx) error {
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
	products, err := handler.catalogue.ListProducts(c.Context(), businessID, limit, offset)
	if err != nil {
		return err
	}
	return c.JSON(fiber.Map{"items": products, "limit": limit, "offset": offset})
}

// GetProduct retrieves one business-owned product and its variants.
func (handler *Handler) GetProduct(c fiber.Ctx) error {
	businessID, productID, err := handler.requestIDs(c)
	if err != nil {
		return err
	}
	product, err := handler.catalogue.GetProduct(c.Context(), businessID, productID)
	if err != nil {
		return err
	}
	return c.JSON(product)
}

type productPatch struct {
	Title       *string               `json:"title"`
	Description *string               `json:"description"`
	Status      *models.ProductStatus `json:"status"`
	Attributes  *models.JSONB         `json:"attributes"`
}

// UpdateProduct updates selected product fields; attributes are revalidated
// against the schema version the product already references.
func (handler *Handler) UpdateProduct(c fiber.Ctx) error {
	businessID, productID, err := handler.requestIDs(c)
	if err != nil {
		return err
	}
	userID, ok := c.Locals("user_id").(uuid.UUID)
	if !ok {
		return apperrors.Unauthenticated(nil)
	}
	var request productPatch
	if err := c.Bind().JSON(&request); err != nil {
		return apperrors.Invalid(fmt.Errorf("invalid JSON request"))
	}
	product, err := handler.catalogue.UpdateProduct(
		c.Context(), businessID, productID, userID,
		request.Title, request.Description, request.Status, request.Attributes,
	)
	if err != nil {
		return err
	}
	return c.JSON(product)
}

// DeleteProduct soft-deletes a business-owned product.
func (handler *Handler) DeleteProduct(c fiber.Ctx) error {
	businessID, productID, err := handler.requestIDs(c)
	if err != nil {
		return err
	}
	if err := handler.catalogue.DeleteProduct(c.Context(), businessID, productID); err != nil {
		return err
	}
	return c.SendStatus(fiber.StatusNoContent)
}

func (handler *Handler) requestIDs(c fiber.Ctx) (uuid.UUID, uuid.UUID, error) {
	businessID, ok := c.Locals("business_id").(uuid.UUID)
	if !ok {
		return uuid.Nil, uuid.Nil, apperrors.Unauthenticated(nil)
	}
	productID, err := uuid.Parse(c.Params("productID"))
	if err != nil {
		return uuid.Nil, uuid.Nil, apperrors.NotFound(err)
	}
	return businessID, productID, nil
}

// categoryIDs parses the middleware-authorized business and route category IDs.
func (handler *Handler) categoryIDs(c fiber.Ctx) (uuid.UUID, uuid.UUID, error) {
	businessID, ok := c.Locals("business_id").(uuid.UUID)
	if !ok {
		return uuid.Nil, uuid.Nil, apperrors.Unauthenticated(nil)
	}
	categoryID, err := uuid.Parse(c.Params("categoryID"))
	if err != nil {
		return uuid.Nil, uuid.Nil, apperrors.NotFound(err)
	}
	return businessID, categoryID, nil
}

func optionalInteger(value string, fallback int) (int, error) {
	if value == "" {
		return fallback, nil
	}
	return strconv.Atoi(value)
}
