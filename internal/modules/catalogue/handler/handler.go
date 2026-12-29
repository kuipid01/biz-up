package handler

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"

	"github.com/kuipid01/bizup/internal/database/models"
	"github.com/kuipid01/bizup/internal/modules/catalogue/service"
	apperrors "github.com/kuipid01/bizup/internal/platform/errors"
	"github.com/kuipid01/bizup/internal/platform/media"
)

// Handler translates authorized HTTP requests into catalogue service calls.
type Handler struct {
	catalogue *service.Service
	media     media.Store
	drafter   *service.Drafter
}

// New creates a catalogue HTTP handler backed by the domain service and the
// configured media store.
func New(catalogue *service.Service, mediaStore media.Store, drafter *service.Drafter) *Handler {
	if drafter == nil {
		drafter = service.NewDrafter(nil)
	}
	return &Handler{catalogue: catalogue, media: mediaStore, drafter: drafter}
}

const (
	maxImageBytes = 5 << 20
	maxVideoBytes = 100 << 20
)

// UploadImage stores a product or variant image and returns its public URL.
func (handler *Handler) UploadImage(c fiber.Ctx) error {
	return handler.upload(c, media.Image)
}

// UploadVideo stores a product or variant video and returns its public URL.
func (handler *Handler) UploadVideo(c fiber.Ctx) error {
	return handler.upload(c, media.Video)
}

// DeleteMedia removes an upload that never made it onto a product, so a failed
// save does not leave paid-for assets behind.
func (handler *Handler) DeleteMedia(c fiber.Ctx) error {
	businessID, ok := c.Locals("business_id").(uuid.UUID)
	if !ok {
		return apperrors.Unauthenticated(nil)
	}
	var in struct {
		URL string `json:"url"`
	}
	if err := c.Bind().JSON(&in); err != nil {
		return apperrors.Invalid(fmt.Errorf("a media url is required"))
	}
	target := strings.TrimSpace(in.URL)
	if target == "" {
		return apperrors.Invalid(fmt.Errorf("a media url is required"))
	}
	// Only assets this business uploaded may be removed.
	if !strings.Contains(target, "/businesses/"+businessID.String()+"/") {
		return apperrors.Invalid(fmt.Errorf("that upload does not belong to this business"))
	}
	store, ok := handler.media.(media.Deleter)
	if !ok {
		return apperrors.Unavailable(fmt.Errorf("media storage cannot delete uploads"))
	}
	if err := store.Delete(c.Context(), target); err != nil {
		return fmt.Errorf("delete upload: %w", err)
	}
	return c.JSON(fiber.Map{"ok": true})
}

func (handler *Handler) upload(c fiber.Ctx, kind media.Kind) error {
	businessID, ok := c.Locals("business_id").(uuid.UUID)
	if !ok {
		return apperrors.Unauthenticated(nil)
	}
	if handler.media == nil {
		return apperrors.Unavailable(fmt.Errorf("media storage is not configured"))
	}
	fileHeader, err := c.FormFile("file")
	if err != nil {
		return apperrors.Invalid(fmt.Errorf("multipart field file is required"))
	}
	limit := maxImageBytes
	label := "image"
	if kind == media.Video {
		limit = maxVideoBytes
		label = "video"
	}
	if fileHeader.Size < 1 || fileHeader.Size > int64(limit) {
		return apperrors.Invalid(fmt.Errorf("%s must be between 1 byte and %d MiB", label, limit>>20))
	}
	file, err := fileHeader.Open()
	if err != nil {
		return fmt.Errorf("open uploaded %s: %w", label, err)
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, int64(limit)+1))
	if err != nil {
		return fmt.Errorf("read uploaded %s: %w", label, err)
	}
	if len(data) > limit {
		return apperrors.Invalid(fmt.Errorf("%s exceeds the %d MiB limit", label, limit>>20))
	}

	contentType, extension, ok := detectMedia(data, kind)
	if !ok {
		if kind == media.Video {
			return apperrors.Invalid(fmt.Errorf("video must be an MP4, WebM, or MOV file"))
		}
		return apperrors.Invalid(fmt.Errorf("image must be a JPEG, PNG, GIF, or WebP file"))
	}

	url, err := handler.media.Upload(c.Context(), businessID, kind, data, contentType, extension)
	if err != nil {
		return err
	}
	return c.Status(fiber.StatusCreated).JSON(fiber.Map{
		"url":        url,
		"media_type": string(kind),
	})
}

func detectMedia(data []byte, kind media.Kind) (string, string, bool) {
	if kind == media.Video {
		return detectVideo(data)
	}
	contentType := http.DetectContentType(data)
	extensions := map[string]string{
		"image/jpeg": ".jpg",
		"image/png":  ".png",
		"image/gif":  ".gif",
		"image/webp": ".webp",
	}
	extension, ok := extensions[contentType]
	return contentType, extension, ok
}

func detectVideo(data []byte) (string, string, bool) {
	contentType := http.DetectContentType(data)
	switch contentType {
	case "video/mp4":
		return contentType, ".mp4", true
	case "video/webm":
		return contentType, ".webm", true
	case "video/quicktime":
		return contentType, ".mov", true
	}
	// Some phone recorders write a free, wide or skip box before ftyp, so the
	// ftyp marker can sit later than byte 4. Look for it in the first 64 bytes.
	limit := len(data)
	if limit > 64 {
		limit = 64
	}
	for offset := 4; offset+8 <= limit; offset++ {
		if string(data[offset:offset+4]) != "ftyp" {
			continue
		}
		switch string(data[offset+4 : offset+8]) {
		case "qt  ":
			return "video/quicktime", ".mov", true
		case "mp41", "mp42", "isom", "iso2", "iso5", "iso6", "avc1", "M4V ", "dash", "msnv", "MSNV":
			return "video/mp4", ".mp4", true
		}
	}
	return "", "", false
}

type productDraftRequest struct {
	Prompt     string   `json:"prompt"`
	Categories []string `json:"categories"`
	Currency   string   `json:"currency"`
}

// GenerateProductDraft turns a natural-language product description into the
// same fields the product wizard edits manually.
func (handler *Handler) GenerateProductDraft(c fiber.Ctx) error {
	businessID, ok := c.Locals("business_id").(uuid.UUID)
	if !ok || businessID == uuid.Nil {
		return apperrors.Unauthenticated(nil)
	}
	var request productDraftRequest
	if err := c.Bind().JSON(&request); err != nil {
		return apperrors.Invalid(fmt.Errorf("invalid JSON request"))
	}
	draft, err := handler.drafter.DraftForBusiness(c.Context(), businessID, service.ProductDraftInput{
		Prompt:     request.Prompt,
		Categories: request.Categories,
		Currency:   request.Currency,
	})
	if err != nil {
		return err
	}
	return c.JSON(draft)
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
	Images      models.JSONB `json:"images"`
	Videos      models.JSONB `json:"videos"`
	Variants    []struct {
		SKU               string       `json:"sku"`
		Barcode           string       `json:"barcode"`
		NormalPriceMinor  int64        `json:"normal_price_minor"`
		StockQuantity     *int         `json:"stock_quantity"`
		LowStockThreshold int          `json:"low_stock_threshold"`
		Options           models.JSONB `json:"options"`
		Attributes       models.JSONB `json:"attributes"`
		Images           models.JSONB `json:"images"`
		Videos           models.JSONB `json:"videos"`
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
			SKU:               variant.SKU,
			Barcode:           variant.Barcode,
			NormalPriceMinor:  variant.NormalPriceMinor,
			StockQuantity:     variant.StockQuantity,
			LowStockThreshold: variant.LowStockThreshold,
			Options:           variant.Options,
			Attributes:        variant.Attributes,
			Images:            variant.Images,
			Videos:            variant.Videos,
		})
	}
	product, err := handler.catalogue.CreateProduct(c.Context(), businessID, userID, service.CreateProductInput{
		CategoryID:  categoryID,
		Title:       request.Title,
		Description: request.Description,
		Status:      models.ProductStatus(request.Status),
		Attributes:  request.Attributes,
		Images:      request.Images,
		Videos:      request.Videos,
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
	search := strings.TrimSpace(c.Query("search"))
	categoryID := strings.TrimSpace(c.Query("category_id"))
	products, err := handler.catalogue.ListProducts(c.Context(), businessID, limit, offset, search, categoryID)
	if err != nil {
		return err
	}
	total, activeTotal, err := handler.catalogue.ProductCounts(c.Context(), businessID, search, categoryID)
	if err != nil {
		return err
	}
	catalogueTotal, catalogueActiveTotal, err := handler.catalogue.ProductCounts(c.Context(), businessID, "", "")
	if err != nil {
		return err
	}
	return c.JSON(fiber.Map{
		"items":                  products,
		"total":                  total,
		"active_total":           activeTotal,
		"catalogue_total":        catalogueTotal,
		"catalogue_active_total": catalogueActiveTotal,
		"limit":                  limit,
		"offset":                 offset,
	})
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
	Images      *models.JSONB         `json:"images"`
	Videos      *models.JSONB         `json:"videos"`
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
		request.Images, request.Videos,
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

type productVariantPatch struct {
	SKU              *string               `json:"sku"`
	Barcode          *string               `json:"barcode"`
	NormalPriceMinor *int64                `json:"normal_price_minor"`
	// StockQuantity is raw so an omitted field keeps the current value while
	// an explicit null stops tracking stock for this variant.
	StockQuantity     json.RawMessage       `json:"stock_quantity"`
	LowStockThreshold *int                  `json:"low_stock_threshold"`
	Status            *models.ProductStatus `json:"status"`
	Options          *models.JSONB         `json:"options"`
	Attributes       *models.JSONB         `json:"attributes"`
	Images           *models.JSONB         `json:"images"`
	Videos           *models.JSONB         `json:"videos"`
}

// UpdateProductVariant updates a purchasable variant and returns the product
// with all of its variants so the client can refresh in one request.
func (handler *Handler) UpdateProductVariant(c fiber.Ctx) error {
	businessID, productID, err := handler.requestIDs(c)
	if err != nil {
		return err
	}
	variantID, err := uuid.Parse(c.Params("variantID"))
	if err != nil {
		return apperrors.NotFound(fmt.Errorf("invalid variant_id"))
	}
	userID, ok := c.Locals("user_id").(uuid.UUID)
	if !ok {
		return apperrors.Unauthenticated(nil)
	}
	var request productVariantPatch
	if err := c.Bind().JSON(&request); err != nil {
		return apperrors.Invalid(fmt.Errorf("invalid JSON request"))
	}
	var stockQuantity *int
	setStockQuantity := len(bytes.TrimSpace(request.StockQuantity)) > 0
	if setStockQuantity {
		raw := bytes.TrimSpace(request.StockQuantity)
		if !bytes.Equal(raw, []byte("null")) {
			var value int
			if err := json.Unmarshal(raw, &value); err != nil {
				return apperrors.Invalid(fmt.Errorf("stock_quantity must be an integer or null"))
			}
			stockQuantity = &value
		}
	}
	product, err := handler.catalogue.UpdateProductVariant(
		c.Context(), businessID, productID, variantID, userID,
		request.SKU, request.Barcode, request.NormalPriceMinor,
		stockQuantity, setStockQuantity, request.LowStockThreshold,
		request.Status, request.Options, request.Attributes, request.Images, request.Videos,
	)
	if err != nil {
		return err
	}
	return c.JSON(product)
}

type productVariantRequest struct {
	SKU               string       `json:"sku"`
	Barcode           string       `json:"barcode"`
	NormalPriceMinor  int64        `json:"normal_price_minor"`
	StockQuantity     *int         `json:"stock_quantity"`
	LowStockThreshold int          `json:"low_stock_threshold"`
	Options           models.JSONB `json:"options"`
	Attributes       models.JSONB `json:"attributes"`
	Images           models.JSONB `json:"images"`
	Videos           models.JSONB `json:"videos"`
}

// CreateProductVariant adds a variant to an existing product.
func (handler *Handler) CreateProductVariant(c fiber.Ctx) error {
	businessID, productID, err := handler.requestIDs(c)
	if err != nil {
		return err
	}
	userID, ok := c.Locals("user_id").(uuid.UUID)
	if !ok {
		return apperrors.Unauthenticated(nil)
	}
	var request productVariantRequest
	if err := c.Bind().JSON(&request); err != nil {
		return apperrors.Invalid(fmt.Errorf("invalid JSON request"))
	}
	product, err := handler.catalogue.CreateProductVariant(
		c.Context(), businessID, productID, userID,
		service.VariantInput{
			SKU:               request.SKU,
			Barcode:           request.Barcode,
			NormalPriceMinor:  request.NormalPriceMinor,
			StockQuantity:     request.StockQuantity,
			LowStockThreshold: request.LowStockThreshold,
			Options:           request.Options,
			Attributes:        request.Attributes,
			Images:            request.Images,
			Videos:            request.Videos,
		},
	)
	if err != nil {
		return err
	}
	return c.Status(fiber.StatusCreated).JSON(product)
}

// DeleteProductVariant removes a variant from an existing product.
func (handler *Handler) DeleteProductVariant(c fiber.Ctx) error {
	businessID, productID, err := handler.requestIDs(c)
	if err != nil {
		return err
	}
	variantID, err := uuid.Parse(c.Params("variantID"))
	if err != nil {
		return apperrors.NotFound(fmt.Errorf("invalid variant_id"))
	}
	if err := handler.catalogue.DeleteProductVariant(c.Context(), businessID, productID, variantID); err != nil {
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
