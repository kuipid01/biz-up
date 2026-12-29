package service

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/kuipid01/bizup/internal/database/models"
	"github.com/kuipid01/bizup/internal/modules/catalogue/repository"
	apperrors "github.com/kuipid01/bizup/internal/platform/errors"
)

// Repository describes catalogue persistence operations used by this service.
type Repository interface {
	CreateCategory(context.Context, *models.Category, []models.CategoryAttributeDefinition) error
	ListCategories(context.Context, uuid.UUID) ([]models.Category, error)
	CategoryByID(context.Context, uuid.UUID, uuid.UUID) (*models.Category, error)
	UpdateCategory(context.Context, uuid.UUID, uuid.UUID, map[string]any) (*models.Category, error)
	DeleteCategory(context.Context, uuid.UUID, uuid.UUID) error
	AttributeSchema(context.Context, uuid.UUID, uuid.UUID) (uuid.UUID, []repository.SchemaAttribute, error)
	SchemaAttributesByVersion(context.Context, uuid.UUID, uuid.UUID) ([]repository.SchemaAttribute, error)
	CreateProduct(context.Context, *models.Product, uuid.UUID) error
	ListProducts(context.Context, uuid.UUID, int, int, string, string) ([]models.Product, error)
	ProductCounts(context.Context, uuid.UUID, string, string) (int64, int64, error)
	ProductByID(context.Context, uuid.UUID, uuid.UUID) (*models.Product, error)
	UpdateProduct(context.Context, uuid.UUID, uuid.UUID, uuid.UUID, map[string]any) (*models.Product, error)
	CreateProductVariant(context.Context, *models.ProductVariant, uuid.UUID) error
	UpdateProductVariant(context.Context, uuid.UUID, uuid.UUID, uuid.UUID, uuid.UUID, map[string]any) (*models.Product, error)
	DeleteProductVariant(context.Context, uuid.UUID, uuid.UUID, uuid.UUID) error
	DeleteProduct(context.Context, uuid.UUID, uuid.UUID) error
	AdjustStock(context.Context, uuid.UUID, uuid.UUID, int) (*repository.StockChange, error)
	AdjustStockBatch(context.Context, uuid.UUID, []repository.StockRequest) ([]repository.StockChange, error)
	VariantStockLevels(context.Context, uuid.UUID, []uuid.UUID) (map[uuid.UUID]repository.StockLevel, error)
	DefaultLowStockThreshold(context.Context, uuid.UUID) (int, error)
	SetDefaultLowStockThreshold(context.Context, uuid.UUID, int) error
	LowStockVariants(context.Context, uuid.UUID, int, int) ([]repository.LowStockVariant, int64, error)
	AllLowStockVariants(context.Context, int) ([]repository.LowStockVariant, error)
	ListStockMovements(context.Context, uuid.UUID, uuid.UUID, int, int) ([]models.StockMovement, int64, error)
	ListSchemaVersions(context.Context, uuid.UUID, uuid.UUID) ([]repository.SchemaVersion, error)
	SchemaVersionDetail(context.Context, uuid.UUID, uuid.UUID, uuid.UUID) (*repository.SchemaVersion, error)
	EnsureBusinessSchemaVersion(context.Context, uuid.UUID, uuid.UUID) (uuid.UUID, error)
	CreateDraftSchemaVersion(context.Context, uuid.UUID, uuid.UUID, *uuid.UUID) (uuid.UUID, error)
	AddDraftSchemaAttribute(context.Context, uuid.UUID, uuid.UUID, uuid.UUID, repository.SchemaAttributeInput) (repository.SchemaAttribute, error)
	UpdateDraftSchemaAttribute(context.Context, uuid.UUID, uuid.UUID, uuid.UUID, uuid.UUID, repository.SchemaAttributeInput) (repository.SchemaAttribute, error)
	DeleteDraftSchemaAttribute(context.Context, uuid.UUID, uuid.UUID, uuid.UUID, uuid.UUID) error
	PublishSchemaVersion(context.Context, uuid.UUID, uuid.UUID, uuid.UUID, func([]repository.SchemaAttribute) error) error
	RetireSchemaVersion(context.Context, uuid.UUID, uuid.UUID, uuid.UUID) error
	ProductsForSchemaMigration(context.Context, uuid.UUID, uuid.UUID, *uuid.UUID, uuid.UUID) ([]models.Product, error)
	CommitSchemaMigration(context.Context, uuid.UUID, uuid.UUID, uuid.UUID, uuid.UUID, []repository.SchemaMigrationChange) (int, error)
}

// EventSink writes catalogue events to the shared outbox. The workflow service
// implements it, so low-stock alerts use the same delivery path as order mail.
type EventSink interface {
	EmitEvent(ctx context.Context, businessID uuid.UUID, eventType string, data map[string]any, dedupeKey string) error
}

// Service applies catalogue rules before repository operations.
type Service struct {
	repository Repository
	eventSink  EventSink
}

// SetEventSink enables catalogue outbox events. It must be called once during
// application wiring, before the catalogue handles requests.
func (service *Service) SetEventSink(sink EventSink) {
	service.eventSink = sink
}

// New constructs the catalogue service with its persistence dependency.
func New(repository Repository) *Service {
	return &Service{repository: repository}
}

// AttributeInput is one merchant-defined field in a category schema.
type AttributeInput struct {
	Key             string
	Label           string
	ValueType       string
	Required        bool
	Unit            string
	ValidationRules models.JSONB
}

// CreateCategoryInput contains a tenant-owned category and its first schema.
type CreateCategoryInput struct {
	Key        string
	Name       string
	Attributes []AttributeInput
}

// CreateCategory creates a category and publishes its initial immutable
// attribute schema for the business.
func (service *Service) CreateCategory(
	ctx context.Context,
	businessID uuid.UUID,
	input CreateCategoryInput,
) (*models.Category, error) {
	input.Key = strings.ToLower(strings.TrimSpace(input.Key))
	input.Name = strings.TrimSpace(input.Name)
	if !validKey(input.Key) || input.Name == "" || len(input.Name) > 200 {
		return nil, apperrors.Invalid(fmt.Errorf("category key and name are required"))
	}
	if len(input.Attributes) > 100 {
		return nil, apperrors.Invalid(fmt.Errorf("category schema cannot exceed 100 attributes"))
	}

	category := &models.Category{
		BusinessID: &businessID,
		Key:        input.Key,
		Name:       input.Name,
		Status:     "active",
	}
	definitions := make([]models.CategoryAttributeDefinition, 0, len(input.Attributes))
	seen := make(map[string]struct{}, len(input.Attributes))
	for _, attribute := range input.Attributes {
		attribute.Key = strings.ToLower(strings.TrimSpace(attribute.Key))
		attribute.Label = strings.TrimSpace(attribute.Label)
		attribute.ValueType = strings.ToLower(strings.TrimSpace(attribute.ValueType))
		if !validKey(attribute.Key) || attribute.Label == "" || !validAttributeType(attribute.ValueType) {
			return nil, apperrors.Invalid(fmt.Errorf("each attribute requires a valid key, label, and supported value_type"))
		}
		if _, exists := seen[attribute.Key]; exists {
			return nil, apperrors.Invalid(fmt.Errorf("duplicate category attribute key %q", attribute.Key))
		}
		seen[attribute.Key] = struct{}{}
		attribute.ValidationRules = defaultObject(attribute.ValidationRules)
		if err := validateJSONObject(attribute.ValidationRules); err != nil {
			return nil, apperrors.Invalid(fmt.Errorf("validation_rules for %q: %w", attribute.Key, err))
		}
		definitions = append(definitions, models.CategoryAttributeDefinition{
			Key:             attribute.Key,
			Label:           attribute.Label,
			ValueType:       attribute.ValueType,
			Required:        attribute.Required,
			Unit:            strings.TrimSpace(attribute.Unit),
			ValidationRules: attribute.ValidationRules,
		})
	}
	if err := service.repository.CreateCategory(ctx, category, definitions); err != nil {
		return nil, err
	}
	return category, nil
}

// ListCategories returns the shared categories and those owned by the business.
func (service *Service) ListCategories(
	ctx context.Context,
	businessID uuid.UUID,
) ([]models.Category, error) {
	return service.repository.ListCategories(ctx, businessID)
}

// GetCategory retrieves a shared or business-owned category visible to the
// authorized business.
func (service *Service) GetCategory(
	ctx context.Context,
	businessID, categoryID uuid.UUID,
) (*models.Category, error) {
	return service.repository.CategoryByID(ctx, businessID, categoryID)
}

// UpdateCategory changes a category's name or active state without mutating
// its published attribute schema.
func (service *Service) UpdateCategory(
	ctx context.Context,
	businessID, categoryID uuid.UUID,
	name, status *string,
) (*models.Category, error) {
	updates := make(map[string]any)
	if name != nil {
		normalized := strings.TrimSpace(*name)
		if normalized == "" || utf8.RuneCountInString(normalized) > 200 {
			return nil, apperrors.Invalid(fmt.Errorf("category name must contain 1 to 200 characters"))
		}
		updates["name"] = normalized
	}
	if status != nil {
		normalized := strings.ToLower(strings.TrimSpace(*status))
		if normalized != "active" && normalized != "inactive" {
			return nil, apperrors.Invalid(fmt.Errorf("category status must be active or inactive"))
		}
		updates["status"] = normalized
	}
	if len(updates) == 0 {
		return service.repository.CategoryByID(ctx, businessID, categoryID)
	}
	return service.repository.UpdateCategory(ctx, businessID, categoryID, updates)
}

// DeleteCategory soft-deletes a category owned by the business.
func (service *Service) DeleteCategory(
	ctx context.Context,
	businessID, categoryID uuid.UUID,
) error {
	return service.repository.DeleteCategory(ctx, businessID, categoryID)
}

// VariantInput describes one independently purchasable product configuration.
// StockQuantity nil means stock is not tracked for this variant.
type VariantInput struct {
	SKU               string
	Barcode           string
	NormalPriceMinor  int64
	StockQuantity     *int
	LowStockThreshold int
	Options           models.JSONB
	Attributes        models.JSONB
	Images            models.JSONB
	Videos            models.JSONB
}

// StockLine is one order item's effect on tracked variant stock.
type StockLine struct {
	VariantID uuid.UUID
	Quantity  int
}

// CreateProductInput carries relational product fields and flexible attributes.
type CreateProductInput struct {
	CategoryID  uuid.UUID
	Title       string
	Description string
	Status      models.ProductStatus
	Attributes  models.JSONB
	Images      models.JSONB
	Videos      models.JSONB
	Variants    []VariantInput
}

// CreateProduct validates dynamic attributes against the current published
// schema and atomically creates the product and its variants.
func (service *Service) CreateProduct(
	ctx context.Context,
	businessID uuid.UUID,
	actorUserID uuid.UUID,
	input CreateProductInput,
) (*models.Product, error) {
	title := strings.TrimSpace(input.Title)
	if title == "" || utf8.RuneCountInString(title) > 250 ||
		utf8.RuneCountInString(input.Description) > 10000 {
		return nil, apperrors.Invalid(fmt.Errorf("title is required and text fields exceed their limits"))
	}
	if input.Status == "" {
		input.Status = models.ProductStatusDraft
	}
	if !validProductStatus(input.Status) {
		return nil, apperrors.Invalid(fmt.Errorf("status must be draft, active, or archived"))
	}
	if len(input.Variants) == 0 || len(input.Variants) > 100 {
		return nil, apperrors.Invalid(fmt.Errorf("a product requires between 1 and 100 variants"))
	}
	schemaVersionID, attributes, err := service.repository.AttributeSchema(ctx, businessID, input.CategoryID)
	if err != nil {
		return nil, err
	}
	productAttributes := defaultObject(input.Attributes)
	if err := ValidateAttributes(productAttributes, attributes); err != nil {
		return nil, apperrors.Invalid(err)
	}

	defaultThreshold, _ := service.repository.DefaultLowStockThreshold(ctx, businessID)
	product := &models.Product{
		BusinessID:      businessID,
		CategoryID:      input.CategoryID,
		SchemaVersionID: schemaVersionID,
		Title:           title,
		Description:     strings.TrimSpace(input.Description),
		Status:          input.Status,
		Attributes:      productAttributes,
		ExtraData:       models.JSONB(`{}`),
		Variants:        make([]models.ProductVariant, 0, len(input.Variants)),
	}
	productImages, err := normalizeImages(input.Images)
	if err != nil {
		return nil, apperrors.Invalid(fmt.Errorf("product images: %w", err))
	}
	product.Images = productImages
	productVideos, err := normalizeVideos(input.Videos)
	if err != nil {
		return nil, apperrors.Invalid(fmt.Errorf("product videos: %w", err))
	}
	product.Videos = productVideos
	seenSKU := make(map[string]struct{}, len(input.Variants))
	for _, variant := range input.Variants {
		variant.SKU = strings.TrimSpace(variant.SKU)
		if variant.SKU == "" || len(variant.SKU) > 100 || variant.NormalPriceMinor < 0 {
			return nil, apperrors.Invalid(fmt.Errorf("each variant requires a SKU and non-negative normal_price_minor"))
		}
		if variant.StockQuantity != nil && *variant.StockQuantity < 0 {
			return nil, apperrors.Invalid(fmt.Errorf("variant %q stock quantity must not be negative", variant.SKU))
		}
		if variant.LowStockThreshold < 0 {
			return nil, apperrors.Invalid(fmt.Errorf("variant %q low stock threshold must not be negative", variant.SKU))
		}
		if variant.LowStockThreshold == 0 && defaultThreshold > 0 {
			variant.LowStockThreshold = defaultThreshold
		}
		if _, exists := seenSKU[variant.SKU]; exists {
			return nil, apperrors.Invalid(fmt.Errorf("duplicate variant SKU %q", variant.SKU))
		}
		seenSKU[variant.SKU] = struct{}{}
		options := defaultObject(variant.Options)
		variantAttributes := defaultObject(variant.Attributes)
		if err := validateJSONObject(options); err != nil {
			return nil, apperrors.Invalid(fmt.Errorf("variant options: %w", err))
		}
		if err := ValidateVariantAttributes(variantAttributes, attributes); err != nil {
			return nil, apperrors.Invalid(fmt.Errorf("variant %q attributes: %w", variant.SKU, err))
		}
		images, err := normalizeImages(variant.Images)
		if err != nil {
			return nil, apperrors.Invalid(fmt.Errorf("variant %q images: %w", variant.SKU, err))
		}
		videos, err := normalizeVideos(variant.Videos)
		if err != nil {
			return nil, apperrors.Invalid(fmt.Errorf("variant %q videos: %w", variant.SKU, err))
		}
		product.Variants = append(product.Variants, models.ProductVariant{
			SKU:               variant.SKU,
			Barcode:           strings.TrimSpace(variant.Barcode),
			NormalPriceMinor:  variant.NormalPriceMinor,
			StockQuantity:     variant.StockQuantity,
			LowStockThreshold: variant.LowStockThreshold,
			Status:            input.Status,
			Options:           options,
			Attributes:        variantAttributes,
			ExtraData:         models.JSONB(`{}`),
			Images:            images,
			Videos:            videos,
		})
	}
	if err := service.repository.CreateProduct(ctx, product, actorUserID); err != nil {
		return nil, err
	}
	for index := range product.Variants {
		variant := &product.Variants[index]
		if variant.StockQuantity == nil || *variant.StockQuantity > variant.LowStockThreshold {
			continue
		}
		service.emitLowStock(ctx, businessID, variant.ID.String(), product.Title, variant.SKU,
			*variant.StockQuantity, variant.LowStockThreshold, "created:"+variant.ID.String())
	}
	return product, nil
}

// ListProducts returns a bounded page of products belonging to the business.
func (service *Service) ListProducts(
	ctx context.Context,
	businessID uuid.UUID,
	limit, offset int,
	search, categoryID string,
) ([]models.Product, error) {
	if limit < 1 || limit > 100 {
		limit = 50
	}
	if offset < 0 || offset > 100000 {
		return nil, apperrors.Invalid(fmt.Errorf("offset must be between 0 and 100000"))
	}
	return service.repository.ListProducts(ctx, businessID, limit, offset, search, categoryID)
}

func (service *Service) ProductCounts(ctx context.Context, businessID uuid.UUID, search, categoryID string) (int64, int64, error) {
	return service.repository.ProductCounts(ctx, businessID, search, categoryID)
}

// GetProduct retrieves one product only within the authorized business scope.
func (service *Service) GetProduct(
	ctx context.Context,
	businessID, productID uuid.UUID,
) (*models.Product, error) {
	return service.repository.ProductByID(ctx, businessID, productID)
}

// UpdateProduct validates changed attributes against the product's pinned
// schema version before updating editable fields.
func (service *Service) UpdateProduct(
	ctx context.Context,
	businessID, productID uuid.UUID,
	actorUserID uuid.UUID,
	title, description *string,
	status *models.ProductStatus,
	attributes *models.JSONB,
	images *models.JSONB,
	videos *models.JSONB,
) (*models.Product, error) {
	current, err := service.repository.ProductByID(ctx, businessID, productID)
	if err != nil {
		return nil, err
	}
	updates := make(map[string]any)
	if title != nil {
		value := strings.TrimSpace(*title)
		if value == "" || utf8.RuneCountInString(value) > 250 {
			return nil, apperrors.Invalid(fmt.Errorf("title must contain 1 to 250 characters"))
		}
		updates["title"] = value
	}
	if description != nil {
		if utf8.RuneCountInString(*description) > 10000 {
			return nil, apperrors.Invalid(fmt.Errorf("description must not exceed 10000 characters"))
		}
		updates["description"] = strings.TrimSpace(*description)
	}
	if status != nil {
		if !validProductStatus(*status) {
			return nil, apperrors.Invalid(fmt.Errorf("status must be draft, active, or archived"))
		}
		updates["status"] = *status
	}
	if attributes != nil {
		schema, err := service.repository.SchemaAttributesByVersion(ctx, businessID, current.SchemaVersionID)
		if err != nil {
			return nil, err
		}
		if err := ValidateAttributes(*attributes, schema); err != nil {
			return nil, apperrors.Invalid(err)
		}
		updates["attributes"] = *attributes
	}
	if images != nil {
		normalized, err := normalizeImages(*images)
		if err != nil {
			return nil, apperrors.Invalid(fmt.Errorf("product images: %w", err))
		}
		updates["images"] = normalized
	}
	if videos != nil {
		normalized, err := normalizeVideos(*videos)
		if err != nil {
			return nil, apperrors.Invalid(fmt.Errorf("product videos: %w", err))
		}
		updates["videos"] = normalized
	}
	if len(updates) == 0 {
		return current, nil
	}
	return service.repository.UpdateProduct(ctx, businessID, productID, actorUserID, updates)
}

// UpdateProductVariant validates editable variant fields before updating the
// variant and returning the refreshed product.
func (service *Service) UpdateProductVariant(
	ctx context.Context,
	businessID, productID, variantID uuid.UUID,
	actorUserID uuid.UUID,
	sku, barcode *string,
	normalPriceMinor *int64,
	stockQuantity *int,
	setStockQuantity bool,
	lowStockThreshold *int,
	status *models.ProductStatus,
	options, attributes *models.JSONB,
	images *models.JSONB,
	videos *models.JSONB,
) (*models.Product, error) {
	product, err := service.repository.ProductByID(ctx, businessID, productID)
	if err != nil {
		return nil, err
	}
	var previousVariant *models.ProductVariant
	for index := range product.Variants {
		if product.Variants[index].ID == variantID {
			previousVariant = &product.Variants[index]
			break
		}
	}
	if previousVariant == nil {
		return nil, apperrors.NotFound(fmt.Errorf("product variant not found"))
	}
	updates := make(map[string]any)
	if sku != nil {
		value := strings.TrimSpace(*sku)
		if value == "" || utf8.RuneCountInString(value) > 100 {
			return nil, apperrors.Invalid(fmt.Errorf("sku must contain 1 to 100 characters"))
		}
		updates["sku"] = value
	}
	if barcode != nil {
		value := strings.TrimSpace(*barcode)
		if utf8.RuneCountInString(value) > 100 {
			return nil, apperrors.Invalid(fmt.Errorf("barcode must not exceed 100 characters"))
		}
		updates["barcode"] = value
	}
	if normalPriceMinor != nil {
		if *normalPriceMinor < 0 {
			return nil, apperrors.Invalid(fmt.Errorf("normal_price_minor must not be negative"))
		}
		updates["normal_price_minor"] = *normalPriceMinor
	}
	if setStockQuantity {
		if stockQuantity != nil && *stockQuantity < 0 {
			return nil, apperrors.Invalid(fmt.Errorf("stock_quantity must not be negative"))
		}
		updates["stock_quantity"] = stockQuantity
	}
	if lowStockThreshold != nil {
		if *lowStockThreshold < 0 {
			return nil, apperrors.Invalid(fmt.Errorf("low_stock_threshold must not be negative"))
		}
		updates["low_stock_threshold"] = *lowStockThreshold
	}
	if status != nil {
		if !validProductStatus(*status) {
			return nil, apperrors.Invalid(fmt.Errorf("status must be draft, active, or archived"))
		}
		updates["status"] = *status
	}
	if options != nil {
		updates["options"] = *options
	}
	if attributes != nil {
		updates["attributes"] = *attributes
	}
	if images != nil {
		normalized, err := normalizeImages(*images)
		if err != nil {
			return nil, apperrors.Invalid(fmt.Errorf("variant images: %w", err))
		}
		updates["images"] = normalized
	}
	if videos != nil {
		normalized, err := normalizeVideos(*videos)
		if err != nil {
			return nil, apperrors.Invalid(fmt.Errorf("variant videos: %w", err))
		}
		updates["videos"] = normalized
	}
	if len(updates) == 0 {
		return service.repository.ProductByID(ctx, businessID, productID)
	}
	updated, err := service.repository.UpdateProductVariant(
		ctx, businessID, productID, variantID, actorUserID, updates,
	)
	if err != nil {
		return nil, err
	}
	updatedVariant := previousVariant
	for index := range updated.Variants {
		if updated.Variants[index].ID == variantID {
			updatedVariant = &updated.Variants[index]
			break
		}
	}
	productTitle := updated.Title
	if productTitle == "" {
		productTitle = product.Title
	}
	service.emitLowStockIfCrossed(ctx, businessID, productTitle, previousVariant, updatedVariant, "")
	return updated, nil
}

// CreateProductVariant adds one purchasable variant to an existing product and
// returns the refreshed product.
func (service *Service) CreateProductVariant(
	ctx context.Context,
	businessID, productID uuid.UUID,
	actorUserID uuid.UUID,
	input VariantInput,
) (*models.Product, error) {
	product, err := service.repository.ProductByID(ctx, businessID, productID)
	if err != nil {
		return nil, err
	}
	input.SKU = strings.TrimSpace(input.SKU)
	if input.SKU == "" || len(input.SKU) > 100 || input.NormalPriceMinor < 0 {
		return nil, apperrors.Invalid(fmt.Errorf("variant requires a SKU and non-negative normal_price_minor"))
	}
	if input.StockQuantity != nil && *input.StockQuantity < 0 {
		return nil, apperrors.Invalid(fmt.Errorf("stock_quantity must not be negative"))
	}
	if input.LowStockThreshold < 0 {
		return nil, apperrors.Invalid(fmt.Errorf("low_stock_threshold must not be negative"))
	}
	if input.LowStockThreshold == 0 {
		if defaultThreshold, thresholdErr := service.repository.DefaultLowStockThreshold(ctx, businessID); thresholdErr == nil && defaultThreshold > 0 {
			input.LowStockThreshold = defaultThreshold
		}
	}
	schema, err := service.repository.SchemaAttributesByVersion(ctx, businessID, product.SchemaVersionID)
	if err != nil {
		return nil, err
	}
	options := defaultObject(input.Options)
	if err := validateJSONObject(options); err != nil {
		return nil, apperrors.Invalid(fmt.Errorf("variant options: %w", err))
	}
	attributes := defaultObject(input.Attributes)
	if err := ValidateVariantAttributes(attributes, schema); err != nil {
		return nil, apperrors.Invalid(fmt.Errorf("variant attributes: %w", err))
	}
	images, err := normalizeImages(input.Images)
	if err != nil {
		return nil, apperrors.Invalid(fmt.Errorf("variant images: %w", err))
	}
	videos, err := normalizeVideos(input.Videos)
	if err != nil {
		return nil, apperrors.Invalid(fmt.Errorf("variant videos: %w", err))
	}
	variant := &models.ProductVariant{
		BusinessID:        businessID,
		ProductID:         productID,
		SKU:               input.SKU,
		Barcode:           strings.TrimSpace(input.Barcode),
		NormalPriceMinor:  input.NormalPriceMinor,
		StockQuantity:     input.StockQuantity,
		LowStockThreshold: input.LowStockThreshold,
		Status:            product.Status,
		Options:           options,
		Attributes:        attributes,
		ExtraData:         models.JSONB(`{}`),
		Images:            images,
		Videos:            videos,
	}
	if err := service.repository.CreateProductVariant(ctx, variant, actorUserID); err != nil {
		return nil, err
	}
	if variant.StockQuantity != nil && *variant.StockQuantity <= variant.LowStockThreshold {
		service.emitLowStock(ctx, businessID, variant.ID.String(), product.Title, variant.SKU,
			*variant.StockQuantity, variant.LowStockThreshold, "created:"+variant.ID.String())
	}
	return service.repository.ProductByID(ctx, businessID, productID)
}

// DeleteProductVariant removes one variant while keeping at least one variant
// on the product.
func (service *Service) DeleteProductVariant(
	ctx context.Context,
	businessID, productID, variantID uuid.UUID,
) error {
	product, err := service.repository.ProductByID(ctx, businessID, productID)
	if err != nil {
		return err
	}
	if len(product.Variants) <= 1 {
		return apperrors.Invalid(fmt.Errorf("a product must keep at least one variant"))
	}
	return service.repository.DeleteProductVariant(ctx, businessID, productID, variantID)
}

// normalizeImages validates a JSON array of image URLs and stores an empty
// array when no images are supplied.
func normalizeImages(data models.JSONB) (models.JSONB, error) {
	return normalizeMediaURLs(data, "image", 12)
}

// normalizeVideos validates a JSON array of video URLs and stores an empty
// array when no videos are supplied.
func normalizeVideos(data models.JSONB) (models.JSONB, error) {
	return normalizeMediaURLs(data, "video", 4)
}

func normalizeMediaURLs(data models.JSONB, mediaType string, maximum int) (models.JSONB, error) {
	values := []string{}
	if len(data) > 0 {
		if err := json.Unmarshal(data, &values); err != nil {
			return nil, fmt.Errorf("must be an array of %s URLs", mediaType)
		}
	}
	if len(values) > maximum {
		return nil, fmt.Errorf("cannot exceed %d %ss", maximum, mediaType)
	}
	clean := make([]string, 0, len(values))
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" {
			continue
		}
		if utf8.RuneCountInString(value) > 2048 {
			return nil, fmt.Errorf("%s URL exceeds 2048 characters", mediaType)
		}
		clean = append(clean, value)
	}
	encoded, _ := json.Marshal(clean)
	return encoded, nil
}

// ValidateOrderStock refuses an order when a tracked variant does not have
// enough stock. Untracked variants (stock_quantity IS NULL) are always allowed.
func (service *Service) ValidateOrderStock(
	ctx context.Context,
	businessID uuid.UUID,
	lines []StockLine,
) error {
	if businessID == uuid.Nil || len(lines) == 0 {
		return nil
	}
	quantities := map[uuid.UUID]int{}
	ids := make([]uuid.UUID, 0, len(lines))
	for _, line := range lines {
		if line.VariantID == uuid.Nil || line.Quantity <= 0 {
			continue
		}
		if _, seen := quantities[line.VariantID]; !seen {
			ids = append(ids, line.VariantID)
		}
		quantities[line.VariantID] += line.Quantity
	}
	if len(ids) == 0 {
		return nil
	}
	levels, err := service.repository.VariantStockLevels(ctx, businessID, ids)
	if err != nil {
		return err
	}
	for _, id := range ids {
		level, ok := levels[id]
		if !ok || level.StockQuantity == nil {
			continue
		}
		if *level.StockQuantity < quantities[id] {
			return apperrors.Invalid(fmt.Errorf("not enough stock for %q (%s): %d left", level.ProductTitle, level.SKU, *level.StockQuantity))
		}
	}
	return nil
}

// ValidateReplaceOrderStock checks new pending-order lines against stock plus
// the units already reserved by the same order.
func (service *Service) ValidateReplaceOrderStock(
	ctx context.Context,
	businessID uuid.UUID,
	previous, next []StockLine,
) error {
	if businessID == uuid.Nil || len(next) == 0 {
		return nil
	}
	reserved := map[uuid.UUID]int{}
	for _, line := range previous {
		if line.VariantID != uuid.Nil && line.Quantity > 0 {
			reserved[line.VariantID] += line.Quantity
		}
	}
	quantities := map[uuid.UUID]int{}
	ids := make([]uuid.UUID, 0, len(next))
	for _, line := range next {
		if line.VariantID == uuid.Nil || line.Quantity <= 0 {
			continue
		}
		if _, seen := quantities[line.VariantID]; !seen {
			ids = append(ids, line.VariantID)
		}
		quantities[line.VariantID] += line.Quantity
	}
	if len(ids) == 0 {
		return nil
	}
	levels, err := service.repository.VariantStockLevels(ctx, businessID, ids)
	if err != nil {
		return err
	}
	for _, id := range ids {
		level, ok := levels[id]
		if !ok || level.StockQuantity == nil {
			continue
		}
		available := *level.StockQuantity + reserved[id]
		if available < quantities[id] {
			return apperrors.Invalid(fmt.Errorf("not enough stock for %q (%s): %d left", level.ProductTitle, level.SKU, available))
		}
	}
	return nil
}

// DeductForOrder subtracts ordered quantities from tracked variant stock. All
// lines change together or the batch rolls back.
func (service *Service) DeductForOrder(
	ctx context.Context,
	businessID, orderID uuid.UUID,
	lines []StockLine,
) error {
	return service.applyStockBatch(ctx, businessID, orderID, lines, -1, "order_created", orderID.String())
}

// RestoreForOrder returns ordered quantities to tracked variant stock when an
// order is cancelled or refunded.
func (service *Service) RestoreForOrder(
	ctx context.Context,
	businessID, orderID uuid.UUID,
	lines []StockLine,
	reason string,
) error {
	if strings.TrimSpace(reason) == "" {
		reason = "order_cancelled"
	}
	return service.applyStockBatch(ctx, businessID, orderID, lines, 1, reason, orderID.String()+":restore")
}

// ReplaceOrderStock applies the net difference between an order's previous
// and new items in one step, so editing an unpaid order never produces a
// false low-stock alert from restoring and deducting the same variant.
func (service *Service) ReplaceOrderStock(
	ctx context.Context,
	businessID, orderID uuid.UUID,
	previous, next []StockLine,
) error {
	if businessID == uuid.Nil || orderID == uuid.Nil {
		return nil
	}
	deltas := map[uuid.UUID]int{}
	order := make([]uuid.UUID, 0, len(previous)+len(next))
	add := func(lines []StockLine, sign int) {
		for _, line := range lines {
			if line.VariantID == uuid.Nil || line.Quantity <= 0 {
				continue
			}
			if _, seen := deltas[line.VariantID]; !seen {
				order = append(order, line.VariantID)
			}
			deltas[line.VariantID] += sign * line.Quantity
		}
	}
	add(previous, 1)
	add(next, -1)
	requests := make([]repository.StockRequest, 0, len(order))
	orderCopy := orderID
	for _, variantID := range order {
		if deltas[variantID] == 0 {
			continue
		}
		requests = append(requests, repository.StockRequest{
			VariantID: variantID, Delta: deltas[variantID], Reason: "order_updated", OrderID: &orderCopy,
		})
	}
	return service.applyStockRequests(ctx, businessID, requests, orderID.String()+":update:"+fmt.Sprintf("%d", time.Now().UTC().UnixNano()))
}

func (service *Service) applyStockBatch(
	ctx context.Context,
	businessID, orderID uuid.UUID,
	lines []StockLine,
	sign int,
	reason, occurrence string,
) error {
	if businessID == uuid.Nil || orderID == uuid.Nil || len(lines) == 0 {
		return nil
	}
	quantities := map[uuid.UUID]int{}
	order := make([]uuid.UUID, 0, len(lines))
	for _, line := range lines {
		if line.VariantID == uuid.Nil || line.Quantity <= 0 {
			continue
		}
		if _, seen := quantities[line.VariantID]; !seen {
			order = append(order, line.VariantID)
		}
		quantities[line.VariantID] += line.Quantity
	}
	requests := make([]repository.StockRequest, 0, len(order))
	orderCopy := orderID
	for _, variantID := range order {
		requests = append(requests, repository.StockRequest{
			VariantID: variantID, Delta: sign * quantities[variantID], Reason: reason, OrderID: &orderCopy,
		})
	}
	return service.applyStockRequests(ctx, businessID, requests, occurrence)
}

func (service *Service) applyStockRequests(
	ctx context.Context,
	businessID uuid.UUID,
	requests []repository.StockRequest,
	occurrence string,
) error {
	if businessID == uuid.Nil || len(requests) == 0 {
		return nil
	}
	changes, err := service.repository.AdjustStockBatch(ctx, businessID, requests)
	if err != nil {
		return err
	}
	for _, change := range changes {
		if !change.Changed {
			continue
		}
		if change.PreviousQuantity > change.Threshold && change.NewQuantity <= change.Threshold {
			service.emitLowStock(ctx, businessID, change.VariantID.String(), change.ProductTitle, change.SKU, change.NewQuantity, change.Threshold, occurrence)
		}
	}
	return nil
}

// LowStockProducts lists tracked variants at or below their threshold.
func (service *Service) LowStockProducts(ctx context.Context, businessID uuid.UUID, limit, offset int) ([]repository.LowStockVariant, int64, error) {
	if businessID == uuid.Nil {
		return nil, 0, apperrors.Invalid(fmt.Errorf("business_id is required"))
	}
	return service.repository.LowStockVariants(ctx, businessID, limit, offset)
}

// StockHistory returns the stock movement ledger for one variant.
func (service *Service) StockHistory(ctx context.Context, businessID, productID, variantID uuid.UUID, limit, offset int) ([]models.StockMovement, int64, error) {
	product, err := service.repository.ProductByID(ctx, businessID, productID)
	if err != nil {
		return nil, 0, err
	}
	found := false
	for _, variant := range product.Variants {
		if variant.ID == variantID {
			found = true
			break
		}
	}
	if !found {
		return nil, 0, apperrors.NotFound(fmt.Errorf("product variant not found"))
	}
	return service.repository.ListStockMovements(ctx, businessID, variantID, limit, offset)
}

// LowStockThreshold returns the business default low-stock threshold.
func (service *Service) LowStockThreshold(ctx context.Context, businessID uuid.UUID) (int, error) {
	return service.repository.DefaultLowStockThreshold(ctx, businessID)
}

// UpdateLowStockThreshold stores the business default low-stock threshold.
func (service *Service) UpdateLowStockThreshold(ctx context.Context, businessID uuid.UUID, threshold int) (int, error) {
	if threshold < 0 {
		return 0, apperrors.Invalid(fmt.Errorf("default low-stock threshold must not be negative"))
	}
	if err := service.repository.SetDefaultLowStockThreshold(ctx, businessID, threshold); err != nil {
		return 0, err
	}
	return threshold, nil
}

// SendLowStockReminders emits one reminder per low-stock variant per UTC day.
func (service *Service) SendLowStockReminders(ctx context.Context) error {
	items, err := service.repository.AllLowStockVariants(ctx, 500)
	if err != nil {
		return err
	}
	day := time.Now().UTC().Format("2006-01-02")
	for _, item := range items {
		service.emitLowStock(ctx, item.BusinessID, item.VariantID.String(), item.ProductTitle, item.SKU,
			item.StockQuantity, item.LowStockThreshold, "reminder:"+day)
	}
	return nil
}

// emitLowStockIfCrossed fires the low-stock event when a merchant edit moves a
// tracked variant from above its threshold to at or below it.
func (service *Service) emitLowStockIfCrossed(
	ctx context.Context,
	businessID uuid.UUID,
	productTitle string,
	previous, current *models.ProductVariant,
	entitySuffix string,
) {
	if previous == nil || current == nil || current.StockQuantity == nil {
		return
	}
	wasLow := previous.StockQuantity != nil && *previous.StockQuantity <= previous.LowStockThreshold
	isLow := *current.StockQuantity <= current.LowStockThreshold
	if wasLow || !isLow {
		return
	}
	service.emitLowStock(ctx, businessID, current.ID.String(), productTitle, current.SKU, *current.StockQuantity, current.LowStockThreshold, entitySuffix)
}

func (service *Service) emitLowStock(
	ctx context.Context,
	businessID uuid.UUID,
	variantID, productTitle, sku string,
	quantity, threshold int,
	occurrence string,
) {
	if service.eventSink == nil || businessID == uuid.Nil {
		return
	}
	if occurrence == "" {
		occurrence = fmt.Sprintf("%d", time.Now().UTC().UnixNano())
	}
	entityID := variantID + ":" + occurrence
	data := map[string]any{
		"entity_id": entityID,
		"inventory": map[string]any{
			"variant_id": variantID, "product_title": productTitle, "sku": sku,
			"stock_quantity": quantity, "low_stock_threshold": threshold,
		},
		"variant": map[string]any{
			"id": variantID, "sku": sku,
			"stock_quantity": quantity, "low_stock_threshold": threshold,
		},
	}
	key := fmt.Sprintf("%s:stock:%s", businessID, entityID)
	if err := service.eventSink.EmitEvent(ctx, businessID, "inventory.low", data, key); err != nil {
		return
	}
}

// DeleteProduct soft-deletes a product after business scoping is enforced by
// the repository query.
func (service *Service) DeleteProduct(
	ctx context.Context,
	businessID, productID uuid.UUID,
) error {
	return service.repository.DeleteProduct(ctx, businessID, productID)
}

// ValidateVariantAttributes checks that supplied variant attributes are
// declared by the pinned schema and follow type and validation rules. Required
// attributes apply to the product record; a variant may omit them because
// product-level requirements are already satisfied on the parent product.
func ValidateVariantAttributes(data models.JSONB, schema []repository.SchemaAttribute) error {
	var values map[string]any
	if err := decodeJSONObject(data, &values); err != nil {
		return err
	}
	definitions := make(map[string]repository.SchemaAttribute, len(schema))
	for _, definition := range schema {
		definitions[definition.Key] = definition
	}
	for key, value := range values {
		definition, exists := definitions[key]
		if !exists {
			return fmt.Errorf("attribute %q is not defined by the product schema", key)
		}
		if value == nil {
			continue
		}
		if err := validateAttributeValue(value, definition); err != nil {
			return fmt.Errorf("attribute %q: %w", key, err)
		}
	}
	return nil
}

// ValidateAttributes checks required keys, rejects undeclared keys, and
// enforces supported type and per-attribute validation rules.
func ValidateAttributes(data models.JSONB, schema []repository.SchemaAttribute) error {
	var values map[string]any
	if err := decodeJSONObject(data, &values); err != nil {
		return err
	}
	definitions := make(map[string]repository.SchemaAttribute, len(schema))
	for _, definition := range schema {
		definitions[definition.Key] = definition
	}
	for key := range values {
		if _, exists := definitions[key]; !exists {
			return fmt.Errorf("attribute %q is not defined by the product schema", key)
		}
	}
	for key, definition := range definitions {
		value, exists := values[key]
		if !exists || value == nil {
			if definition.Required {
				return fmt.Errorf("attribute %q is required", key)
			}
			continue
		}
		if err := validateAttributeValue(value, definition); err != nil {
			return fmt.Errorf("attribute %q: %w", key, err)
		}
	}
	return nil
}

func validateAttributeValue(value any, definition repository.SchemaAttribute) error {
	rules := make(map[string]any)
	if len(definition.ValidationRules) > 0 {
		if err := json.Unmarshal(definition.ValidationRules, &rules); err != nil {
			return fmt.Errorf("schema rules are invalid")
		}
	}
	var length int
	var number float64
	hasNumber := false
	switch definition.ValueType {
	case "string", "date", "enum":
		text, ok := value.(string)
		if !ok {
			return fmt.Errorf("must be a string")
		}
		length = utf8.RuneCountInString(text)
		if definition.ValueType == "date" {
			if _, err := time.Parse("2006-01-02", text); err != nil {
				return fmt.Errorf("must use YYYY-MM-DD format")
			}
		}
		if definition.ValueType == "enum" || rules["enum"] != nil {
			choices, ok := rules["enum"].([]any)
			if !ok {
				return fmt.Errorf("schema enum rules are invalid")
			}
			if !contains(choices, text) {
				return fmt.Errorf("must be one of the allowed values")
			}
		}
		if pattern, ok := rules["pattern"].(string); ok {
			compiled, err := regexp.Compile(pattern)
			if err != nil {
				return fmt.Errorf("schema pattern is invalid")
			}
			if !compiled.MatchString(text) {
				return fmt.Errorf("does not match the required format")
			}
		}
	case "number", "integer":
		text, ok := value.(json.Number)
		if !ok {
			return fmt.Errorf("must be a number")
		}
		var err error
		number, err = text.Float64()
		if err != nil || math.IsInf(number, 0) || math.IsNaN(number) {
			return fmt.Errorf("must be a finite number")
		}
		if definition.ValueType == "integer" && math.Trunc(number) != number {
			return fmt.Errorf("must be an integer")
		}
		hasNumber = true
	case "boolean":
		if _, ok := value.(bool); !ok {
			return fmt.Errorf("must be a boolean")
		}
	case "array":
		if _, ok := value.([]any); !ok {
			return fmt.Errorf("must be an array")
		}
	case "object":
		if _, ok := value.(map[string]any); !ok {
			return fmt.Errorf("must be an object")
		}
	default:
		return fmt.Errorf("schema uses unsupported type %q", definition.ValueType)
	}
	if minimum, ok := numericRule(rules["min"]); ok {
		if (hasNumber && number < minimum) || (!hasNumber && float64(length) < minimum) {
			return fmt.Errorf("is below the minimum")
		}
	}
	if maximum, ok := numericRule(rules["max"]); ok {
		if (hasNumber && number > maximum) || (!hasNumber && float64(length) > maximum) {
			return fmt.Errorf("exceeds the maximum")
		}
	}
	if minLength, ok := numericRule(rules["min_length"]); ok && float64(length) < minLength {
		return fmt.Errorf("is shorter than the minimum length")
	}
	if maxLength, ok := numericRule(rules["max_length"]); ok && float64(length) > maxLength {
		return fmt.Errorf("exceeds the maximum length")
	}
	return nil
}

func numericRule(value any) (float64, bool) {
	number, ok := value.(float64)
	return number, ok && !math.IsNaN(number) && !math.IsInf(number, 0)
}

func contains(values []any, expected string) bool {
	for _, value := range values {
		if candidate, ok := value.(string); ok && candidate == expected {
			return true
		}
	}
	return false
}

func decodeJSONObject(data models.JSONB, destination *map[string]any) error {
	if len(data) == 0 {
		data = models.JSONB(`{}`)
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	if err := decoder.Decode(destination); err != nil || *destination == nil {
		return fmt.Errorf("attributes must be a JSON object")
	}
	var trailing any
	if err := decoder.Decode(&trailing); err != io.EOF {
		return fmt.Errorf("attributes must contain one JSON object")
	}
	return nil
}

func validateJSONObject(data models.JSONB) error {
	var object map[string]json.RawMessage
	if err := json.Unmarshal(data, &object); err != nil || object == nil {
		return fmt.Errorf("must be a JSON object")
	}
	return nil
}

func defaultObject(value models.JSONB) models.JSONB {
	if len(value) == 0 {
		return models.JSONB(`{}`)
	}
	return value
}

func validKey(key string) bool {
	if key == "" || len(key) > 100 {
		return false
	}
	for index, character := range key {
		if (character >= 'a' && character <= 'z') ||
			(index > 0 && ((character >= '0' && character <= '9') || character == '_' || character == '-')) {
			continue
		}
		return false
	}
	return true
}

func validAttributeType(valueType string) bool {
	switch valueType {
	case "string", "number", "integer", "boolean", "date", "enum", "array", "object":
		return true
	default:
		return false
	}
}

func validProductStatus(status models.ProductStatus) bool {
	switch status {
	case models.ProductStatusDraft, models.ProductStatusActive, models.ProductStatusArchived:
		return true
	default:
		return false
	}
}
