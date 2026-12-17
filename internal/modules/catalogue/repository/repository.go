package repository

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/kuipid01/bizup/internal/database/models"
	apperrors "github.com/kuipid01/bizup/internal/platform/errors"
)

// Repository contains database operations for business-scoped catalogue data.
type Repository struct {
	db *gorm.DB
}

// New creates a catalogue repository backed by the supplied GORM connection.
func New(db *gorm.DB) *Repository {
	return &Repository{db: db}
}

// CreateCategory creates a business-owned category and publishes its first
// category and business schema versions in one transaction.
func (repository *Repository) CreateCategory(
	ctx context.Context,
	category *models.Category,
	definitions []models.CategoryAttributeDefinition,
) error {
	return repository.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(category).Error; err != nil {
			if errors.Is(err, gorm.ErrDuplicatedKey) {
				return apperrors.Conflict(fmt.Errorf("category key already exists"))
			}
			return fmt.Errorf("create category: %w", err)
		}

		now := time.Now().UTC()
		categorySchema := models.CategoryAttributeSchemaVersion{
			CategoryID:  category.ID,
			Version:     1,
			Status:      "published",
			PublishedAt: &now,
		}
		if err := tx.Create(&categorySchema).Error; err != nil {
			return fmt.Errorf("create category schema version: %w", err)
		}

		businessSchema := models.BusinessSchemaVersion{
			BusinessID:              *category.BusinessID,
			CategoryID:              category.ID,
			CategorySchemaVersionID: categorySchema.ID,
			Version:                 1,
			Status:                  "published",
			PublishedAt:             &now,
		}
		if err := tx.Create(&businessSchema).Error; err != nil {
			return fmt.Errorf("create business schema version: %w", err)
		}

		for index := range definitions {
			definition := &definitions[index]
			definition.CategoryID = category.ID
			if err := tx.Create(definition).Error; err != nil {
				if errors.Is(err, gorm.ErrDuplicatedKey) {
					return apperrors.Conflict(fmt.Errorf("category attribute key already exists"))
				}
				return fmt.Errorf("create category attribute definition: %w", err)
			}
			join := models.CategorySchemaAttribute{
				SchemaVersionID: categorySchema.ID,
				CategoryID:      category.ID,
				DefinitionID:    definition.ID,
				Required:        definition.Required,
			}
			if err := tx.Create(&join).Error; err != nil {
				return fmt.Errorf("attach attribute to category schema: %w", err)
			}
		}
		return nil
	})
}

// EnsureCategoryByName reuses a visible category with the same name, or creates
// a business-owned category with an empty attribute schema. Imports use this so
// a supplier CSV can carry its own category names without a manual setup step.
func (repository *Repository) EnsureCategoryByName(
	ctx context.Context,
	businessID uuid.UUID,
	name string,
) (uuid.UUID, error) {
	name = strings.TrimSpace(name)
	if name == "" || utf8.RuneCountInString(name) > 200 {
		return uuid.Nil, apperrors.Invalid(fmt.Errorf("category names must contain 1 to 200 characters"))
	}
	find := func(shared bool) (*models.Category, error) {
		var category models.Category
		query := repository.db.WithContext(ctx).
			Where("lower(name) = lower(?) AND status = ?", name, "active")
		if shared {
			query = query.Where("business_id IS NULL")
		} else {
			query = query.Where("business_id = ?", businessID)
		}
		if err := query.First(&category).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil, nil
			}
			return nil, fmt.Errorf("find category by name: %w", err)
		}
		return &category, nil
	}
	for _, shared := range []bool{false, true} {
		if existing, err := find(shared); err != nil {
			return uuid.Nil, err
		} else if existing != nil {
			return existing.ID, nil
		}
	}

	baseKey := categoryKeyFromName(name)
	for attempt := 0; attempt < 3; attempt++ {
		key := baseKey
		if attempt > 0 {
			key = fmt.Sprintf("%s-%s", strings.TrimRight(baseKey, "-"), uuid.NewString()[:8])
			if len(key) > 100 {
				key = key[:100]
			}
		}
		category := &models.Category{
			BusinessID: &businessID,
			Key:        key,
			Name:       name,
			Status:     "active",
		}
		if err := repository.CreateCategory(ctx, category, nil); err == nil {
			return category.ID, nil
		}
		// The key may have been taken between the lookup and the insert. Reuse a
		// category with this name if another request created one, otherwise retry
		// with a suffixed key.
		for _, shared := range []bool{false, true} {
			if existing, findErr := find(shared); findErr == nil && existing != nil {
				return existing.ID, nil
			}
		}
	}
	return uuid.Nil, fmt.Errorf("could not create category %q", name)
}

func categoryKeyFromName(name string) string {
	var builder strings.Builder
	lastDash := false
	for _, character := range strings.ToLower(name) {
		if (character >= 'a' && character <= 'z') || (character >= '0' && character <= '9') {
			builder.WriteRune(character)
			lastDash = false
			continue
		}
		if !lastDash {
			builder.WriteByte('-')
			lastDash = true
		}
	}
	key := strings.Trim(builder.String(), "-")
	if key == "" {
		key = "imported-category"
	}
	if key[0] < 'a' || key[0] > 'z' {
		key = "cat-" + key
	}
	if len(key) > 90 {
		key = strings.TrimRight(key[:90], "-")
	}
	return key
}

// ListCategories returns global categories and categories owned by the
// requested business.
func (repository *Repository) ListCategories(
	ctx context.Context,
	businessID uuid.UUID,
) ([]models.Category, error) {
	var categories []models.Category
	err := repository.db.WithContext(ctx).
		Where("(business_id IS NULL OR business_id = ?)", businessID).
		Order("key ASC").
		Find(&categories).Error
	if err != nil {
		return nil, fmt.Errorf("list categories: %w", err)
	}
	return categories, nil
}

// CategoryByID returns a shared or business-owned category that the business
// is permitted to reference.
func (repository *Repository) CategoryByID(
	ctx context.Context,
	businessID, categoryID uuid.UUID,
) (*models.Category, error) {
	var category models.Category
	err := repository.db.WithContext(ctx).
		Where("id = ? AND (business_id IS NULL OR business_id = ?)", categoryID, businessID).
		First(&category).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, apperrors.NotFound(fmt.Errorf("category not found"))
		}
		return nil, fmt.Errorf("find category: %w", err)
	}
	return &category, nil
}

// UpdateCategory changes only the mutable category label and active state;
// published attribute definitions require a new schema version.
func (repository *Repository) UpdateCategory(
	ctx context.Context,
	businessID, categoryID uuid.UUID,
	updates map[string]any,
) (*models.Category, error) {
	result := repository.db.WithContext(ctx).Model(&models.Category{}).
		Where("business_id = ? AND id = ?", businessID, categoryID).
		Updates(updates)
	if result.Error != nil {
		return nil, fmt.Errorf("update category: %w", result.Error)
	}
	if result.RowsAffected == 0 {
		return nil, apperrors.NotFound(fmt.Errorf("business-owned category not found"))
	}
	var category models.Category
	if err := repository.db.WithContext(ctx).
		Where("business_id = ? AND id = ?", businessID, categoryID).
		First(&category).Error; err != nil {
		return nil, fmt.Errorf("reload category: %w", err)
	}
	return &category, nil
}

// DeleteCategory soft-deletes a business-owned category while preserving
// products and their pinned schema history.
func (repository *Repository) DeleteCategory(
	ctx context.Context,
	businessID, categoryID uuid.UUID,
) error {
	result := repository.db.WithContext(ctx).
		Where("business_id = ? AND id = ?", businessID, categoryID).
		Delete(&models.Category{})
	if result.Error != nil {
		return fmt.Errorf("delete category: %w", result.Error)
	}
	if result.RowsAffected == 0 {
		return apperrors.NotFound(fmt.Errorf("business-owned category not found"))
	}
	return nil
}

// AttributeSchema loads the exact published schema for the business/category
// pair and returns each definition with its required flag.
func (repository *Repository) AttributeSchema(
	ctx context.Context,
	businessID, categoryID uuid.UUID,
) (uuid.UUID, []SchemaAttribute, error) {
	var category models.Category
	err := repository.db.WithContext(ctx).
		Where("id = ? AND status = ? AND (business_id IS NULL OR business_id = ?)", categoryID, "active", businessID).
		First(&category).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return uuid.Nil, nil, apperrors.NotFound(fmt.Errorf("active category not found"))
		}
		return uuid.Nil, nil, fmt.Errorf("validate category scope: %w", err)
	}
	var version models.BusinessSchemaVersion
	err = repository.db.WithContext(ctx).
		Where(
			"business_id = ? AND category_id = ? AND status = ?",
			businessID, categoryID, "published",
		).
		Order("version DESC").
		First(&version).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		version, err = repository.createBusinessSchemaVersion(ctx, businessID, categoryID)
	}
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return uuid.Nil, nil, apperrors.NotFound(fmt.Errorf("published category schema not found"))
		}
		return uuid.Nil, nil, fmt.Errorf("find business schema version: %w", err)
	}
	attributes, err := repository.SchemaAttributesByVersion(ctx, businessID, version.ID)
	return version.ID, attributes, err
}

// SchemaAttributesByVersion loads a product's exact pinned schema version
// instead of silently switching it to a newer category schema.
func (repository *Repository) SchemaAttributesByVersion(
	ctx context.Context,
	businessID, schemaVersionID uuid.UUID,
) ([]SchemaAttribute, error) {
	var err error
	var version models.BusinessSchemaVersion
	if err := repository.db.WithContext(ctx).
		Where("id = ? AND business_id = ? AND status IN ?", schemaVersionID, businessID, []string{"published", "retired"}).
		First(&version).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, apperrors.NotFound(fmt.Errorf("product schema version not found"))
		}
		return nil, fmt.Errorf("find product schema version: %w", err)
	}
	var categoryAttributes []struct {
		Key             string
		ValueType       string
		ValidationRules models.JSONB
		Required        bool
	}
	err = repository.db.WithContext(ctx).Table("category_schema_attributes").
		Select("category_attribute_definitions.key, category_attribute_definitions.value_type, category_attribute_definitions.validation_rules, category_schema_attributes.required").
		Joins("JOIN category_attribute_definitions ON category_attribute_definitions.id = category_schema_attributes.definition_id").
		Where("category_schema_attributes.schema_version_id = ?", version.CategorySchemaVersionID).
		Scan(&categoryAttributes).Error
	if err != nil {
		return nil, fmt.Errorf("load category attribute definitions: %w", err)
	}

	attributes := make([]SchemaAttribute, 0, len(categoryAttributes))
	for _, attribute := range categoryAttributes {
		attributes = append(attributes, SchemaAttribute{
			Key:             attribute.Key,
			ValueType:       attribute.ValueType,
			Required:        attribute.Required,
			ValidationRules: attribute.ValidationRules,
		})
	}

	var businessAttributes []struct {
		Key             string
		ValueType       string
		ValidationRules models.JSONB
		Required        bool
	}
	err = repository.db.WithContext(ctx).Table("business_schema_attributes").
		Select("business_attribute_definitions.key, business_attribute_definitions.value_type, business_attribute_definitions.validation_rules, business_schema_attributes.required").
		Joins("JOIN business_attribute_definitions ON business_attribute_definitions.id = business_schema_attributes.definition_id").
		Where("business_schema_attributes.schema_version_id = ?", version.ID).
		Scan(&businessAttributes).Error
	if err != nil {
		return nil, fmt.Errorf("load business attribute definitions: %w", err)
	}
	for _, attribute := range businessAttributes {
		attributes = append(attributes, SchemaAttribute{
			Key:             attribute.Key,
			ValueType:       attribute.ValueType,
			Required:        attribute.Required,
			ValidationRules: attribute.ValidationRules,
		})
	}
	return attributes, nil
}

func (repository *Repository) createBusinessSchemaVersion(
	ctx context.Context,
	businessID, categoryID uuid.UUID,
) (models.BusinessSchemaVersion, error) {
	var categorySchema models.CategoryAttributeSchemaVersion
	err := repository.db.WithContext(ctx).
		Joins("JOIN categories ON categories.id = category_attribute_schema_versions.category_id").
		Where(
			"category_attribute_schema_versions.category_id = ? AND category_attribute_schema_versions.status = ? "+
				"AND (categories.business_id IS NULL OR categories.business_id = ?)",
			categoryID, "published", businessID,
		).
		Order("category_attribute_schema_versions.version DESC").
		First(&categorySchema).Error
	if err != nil {
		return models.BusinessSchemaVersion{}, err
	}

	var version models.BusinessSchemaVersion
	err = repository.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var existing models.BusinessSchemaVersion
		findErr := tx.Where(
			"business_id = ? AND category_id = ? AND status = ?",
			businessID, categoryID, "published",
		).Order("version DESC").First(&existing).Error
		if findErr == nil {
			version = existing
			return nil
		}
		if !errors.Is(findErr, gorm.ErrRecordNotFound) {
			return findErr
		}
		var maxVersion int
		if err := tx.Model(&models.BusinessSchemaVersion{}).
			Where("business_id = ? AND category_id = ?", businessID, categoryID).
			Select("COALESCE(MAX(version), 0)").Scan(&maxVersion).Error; err != nil {
			return err
		}
		now := time.Now().UTC()
		version = models.BusinessSchemaVersion{
			BusinessID:              businessID,
			CategoryID:              categoryID,
			CategorySchemaVersionID: categorySchema.ID,
			Version:                 maxVersion + 1,
			Status:                  "published",
			PublishedAt:             &now,
		}
		return tx.Create(&version).Error
	})
	if errors.Is(err, gorm.ErrDuplicatedKey) {
		err = repository.db.WithContext(ctx).
			Where("business_id = ? AND category_id = ? AND status = ?", businessID, categoryID, "published").
			Order("version DESC").First(&version).Error
	}
	return version, err
}

// StockChange describes the result of one stock adjustment. PreviousQuantity
// and NewQuantity are meaningful only when Changed is true; a variant that is
// not stock-tracked returns Changed false and is skipped by the caller.
type StockChange struct {
	VariantID        uuid.UUID
	ProductID        uuid.UUID
	ProductTitle     string
	SKU              string
	PreviousQuantity int
	NewQuantity      int
	Threshold        int
	Changed          bool
}

// StockRequest is one atomic stock delta in a batch. All requests in a batch
// succeed together or the whole transaction rolls back.
type StockRequest struct {
	VariantID   uuid.UUID
	Delta       int
	Reason      string
	OrderID     *uuid.UUID
	ActorUserID *uuid.UUID
}

// StockLevel is the current tracked quantity for stock validation.
type StockLevel struct {
	ProductID     uuid.UUID
	ProductTitle  string
	SKU           string
	StockQuantity *int
	Threshold     int
}

// LowStockVariant is one tracked variant at or below its low-stock threshold.
type LowStockVariant struct {
	BusinessID        uuid.UUID `json:"business_id"`
	ProductID         uuid.UUID `json:"product_id"`
	ProductTitle      string    `json:"product_title"`
	VariantID         uuid.UUID `json:"variant_id"`
	SKU               string    `json:"sku"`
	StockQuantity     int       `json:"stock_quantity"`
	LowStockThreshold int       `json:"low_stock_threshold"`
}

// AdjustStockBatch applies all stock requests in one transaction. Rows are
// locked in a stable order to avoid deadlocks, and a deduction that would go
// below zero fails the whole batch.
func (repository *Repository) AdjustStockBatch(
	ctx context.Context,
	businessID uuid.UUID,
	requests []StockRequest,
) ([]StockChange, error) {
	if businessID == uuid.Nil || len(requests) == 0 {
		return nil, nil
	}
	deltas := map[uuid.UUID]int{}
	meta := map[uuid.UUID]StockRequest{}
	ids := make([]uuid.UUID, 0, len(requests))
	for _, request := range requests {
		if request.VariantID == uuid.Nil || request.Delta == 0 {
			continue
		}
		if _, seen := deltas[request.VariantID]; !seen {
			ids = append(ids, request.VariantID)
			meta[request.VariantID] = request
		}
		deltas[request.VariantID] += request.Delta
	}
	if len(ids) == 0 {
		return nil, nil
	}
	changes := make([]StockChange, 0, len(ids))
	err := repository.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var rows []struct {
			ID               uuid.UUID
			ProductID        uuid.UUID
			ProductTitle     string
			SKU              string
			StockQuantity    *int
			LowStockThreshold int
		}
		if err := tx.Table("product_variants AS pv").
			Select("pv.id, pv.product_id, p.title AS product_title, pv.sku, pv.stock_quantity, pv.low_stock_threshold").
			Joins("JOIN products AS p ON p.id = pv.product_id AND p.deleted_at IS NULL").
			Where("pv.business_id = ? AND pv.id IN ? AND pv.deleted_at IS NULL", businessID, ids).
			Order("pv.id ASC").
			Clauses(clause.Locking{Strength: "UPDATE OF pv"}).
			Scan(&rows).Error; err != nil {
			return fmt.Errorf("load variant stock: %w", err)
		}
		byID := make(map[uuid.UUID]int, len(rows))
		for index := range rows {
			byID[rows[index].ID] = index
		}
		for _, id := range ids {
			index, ok := byID[id]
			if !ok {
				continue
			}
			row := rows[index]
			if row.StockQuantity == nil {
				continue
			}
			previous := *row.StockQuantity
			delta := deltas[id]
			next := previous + delta
			if next < 0 {
				return apperrors.Invalid(fmt.Errorf("not enough stock for %q (%s): %d left", row.ProductTitle, row.SKU, previous))
			}
			if err := tx.Model(&models.ProductVariant{}).
				Where("business_id = ? AND id = ?", businessID, id).
				Update("stock_quantity", next).Error; err != nil {
				return fmt.Errorf("update variant stock: %w", err)
			}
			change := StockChange{
				VariantID:        row.ID,
				ProductID:        row.ProductID,
				ProductTitle:     row.ProductTitle,
				SKU:              row.SKU,
				PreviousQuantity: previous,
				NewQuantity:      next,
				Threshold:        row.LowStockThreshold,
				Changed:          true,
			}
			changes = append(changes, change)
			request := meta[id]
			reason := strings.TrimSpace(request.Reason)
			if reason == "" {
				reason = "adjustment"
			}
			movement := models.StockMovement{
				BusinessID: businessID, ProductID: row.ProductID, VariantID: row.ID,
				OrderID: request.OrderID, Delta: delta, QuantityAfter: next,
				Reason: reason, ActorUserID: request.ActorUserID,
			}
			if err := tx.Create(&movement).Error; err != nil {
				return fmt.Errorf("record stock movement: %w", err)
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return changes, nil
}

// VariantStockLevels loads current tracked quantities for stock validation.
func (repository *Repository) VariantStockLevels(
	ctx context.Context,
	businessID uuid.UUID,
	variantIDs []uuid.UUID,
) (map[uuid.UUID]StockLevel, error) {
	result := make(map[uuid.UUID]StockLevel, len(variantIDs))
	if businessID == uuid.Nil || len(variantIDs) == 0 {
		return result, nil
	}
	var rows []struct {
		ID                uuid.UUID
		ProductID         uuid.UUID
		ProductTitle      string
		SKU               string
		StockQuantity     *int
		LowStockThreshold int
	}
	if err := repository.db.WithContext(ctx).Table("product_variants AS pv").
		Select("pv.id, pv.product_id, p.title AS product_title, pv.sku, pv.stock_quantity, pv.low_stock_threshold").
		Joins("JOIN products AS p ON p.id = pv.product_id AND p.deleted_at IS NULL").
		Where("pv.business_id = ? AND pv.id IN ? AND pv.deleted_at IS NULL", businessID, variantIDs).
		Scan(&rows).Error; err != nil {
		return nil, fmt.Errorf("load variant stock levels: %w", err)
	}
	for _, row := range rows {
		result[row.ID] = StockLevel{
			ProductID: row.ProductID, ProductTitle: row.ProductTitle, SKU: row.SKU,
			StockQuantity: row.StockQuantity, Threshold: row.LowStockThreshold,
		}
	}
	return result, nil
}

// DefaultLowStockThreshold returns the business-level default threshold for new
// variants.
func (repository *Repository) DefaultLowStockThreshold(ctx context.Context, businessID uuid.UUID) (int, error) {
	var threshold int
	err := repository.db.WithContext(ctx).Table("businesses").
		Select("COALESCE(default_low_stock_threshold, 0)").Where("id = ?", businessID).
		Scan(&threshold).Error
	if err != nil {
		return 0, fmt.Errorf("load default low-stock threshold: %w", err)
	}
	return threshold, nil
}

// SetDefaultLowStockThreshold stores the business-level default threshold.
func (repository *Repository) SetDefaultLowStockThreshold(ctx context.Context, businessID uuid.UUID, threshold int) error {
	if threshold < 0 {
		return apperrors.Invalid(fmt.Errorf("default low-stock threshold must not be negative"))
	}
	result := repository.db.WithContext(ctx).Table("businesses").
		Where("id = ?", businessID).Update("default_low_stock_threshold", threshold)
	if result.Error != nil {
		return fmt.Errorf("save default low-stock threshold: %w", result.Error)
	}
	return nil
}

// LowStockVariants lists tracked variants at or below their threshold.
func (repository *Repository) LowStockVariants(
	ctx context.Context,
	businessID uuid.UUID,
	limit, offset int,
) ([]LowStockVariant, int64, error) {
	if limit <= 0 || limit > 100 {
		limit = 50
	}
	if offset < 0 {
		offset = 0
	}
	base := repository.db.WithContext(ctx).Table("product_variants AS pv").
		Joins("JOIN products AS p ON p.id = pv.product_id AND p.deleted_at IS NULL").
		Where("pv.business_id = ? AND pv.deleted_at IS NULL AND pv.stock_quantity IS NOT NULL AND pv.stock_quantity <= pv.low_stock_threshold", businessID)
	var total int64
	if err := base.Session(&gorm.Session{}).Count(&total).Error; err != nil {
		return nil, 0, fmt.Errorf("count low-stock variants: %w", err)
	}
	var items []LowStockVariant
	if err := repository.db.WithContext(ctx).Table("product_variants AS pv").
		Select("pv.business_id, pv.product_id, p.title AS product_title, pv.id AS variant_id, pv.sku, pv.stock_quantity, pv.low_stock_threshold").
		Joins("JOIN products AS p ON p.id = pv.product_id AND p.deleted_at IS NULL").
		Where("pv.business_id = ? AND pv.deleted_at IS NULL AND pv.stock_quantity IS NOT NULL AND pv.stock_quantity <= pv.low_stock_threshold", businessID).
		Order("pv.stock_quantity ASC, p.title ASC, pv.sku ASC").
		Limit(limit).Offset(offset).Scan(&items).Error; err != nil {
		return nil, 0, fmt.Errorf("list low-stock variants: %w", err)
	}
	if items == nil {
		items = []LowStockVariant{}
	}
	return items, total, nil
}

// AllLowStockVariants loads low-stock variants across every business for the
// daily reminder sweep.
func (repository *Repository) AllLowStockVariants(ctx context.Context, limit int) ([]LowStockVariant, error) {
	if limit <= 0 || limit > 1000 {
		limit = 500
	}
	var items []LowStockVariant
	if err := repository.db.WithContext(ctx).Table("product_variants AS pv").
		Select("pv.business_id, pv.product_id, p.title AS product_title, pv.id AS variant_id, pv.sku, pv.stock_quantity, pv.low_stock_threshold").
		Joins("JOIN products AS p ON p.id = pv.product_id AND p.deleted_at IS NULL").
		Joins("JOIN businesses AS b ON b.id = pv.business_id AND b.deleted_at IS NULL").
		Where("pv.deleted_at IS NULL AND pv.stock_quantity IS NOT NULL AND pv.stock_quantity <= pv.low_stock_threshold").
		Order("pv.business_id ASC, pv.stock_quantity ASC, pv.id ASC").
		Limit(limit).Scan(&items).Error; err != nil {
		return nil, fmt.Errorf("list all low-stock variants: %w", err)
	}
	return items, nil
}

// ListStockMovements returns the newest first history for one variant.
func (repository *Repository) ListStockMovements(
	ctx context.Context,
	businessID, variantID uuid.UUID,
	limit, offset int,
) ([]models.StockMovement, int64, error) {
	if limit <= 0 || limit > 100 {
		limit = 50
	}
	if offset < 0 {
		offset = 0
	}
	query := repository.db.WithContext(ctx).Model(&models.StockMovement{}).
		Where("business_id = ? AND variant_id = ?", businessID, variantID)
	var total int64
	if err := query.Session(&gorm.Session{}).Count(&total).Error; err != nil {
		return nil, 0, fmt.Errorf("count stock movements: %w", err)
	}
	var items []models.StockMovement
	if err := query.Session(&gorm.Session{}).Order("created_at DESC, id DESC").Limit(limit).Offset(offset).Find(&items).Error; err != nil {
		return nil, 0, fmt.Errorf("list stock movements: %w", err)
	}
	if items == nil {
		items = []models.StockMovement{}
	}
	return items, total, nil
}

// AdjustStock changes one variant's tracked stock by delta and returns the
// before/after quantities. Untracked variants (stock_quantity IS NULL) are
// left untouched. The row is locked so two orders cannot oversell the same
// unit silently.
func (repository *Repository) AdjustStock(
	ctx context.Context,
	businessID, variantID uuid.UUID,
	delta int,
) (*StockChange, error) {
	var change *StockChange
	err := repository.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var row struct {
			ID               uuid.UUID
			ProductID        uuid.UUID
			ProductTitle     string
			SKU              string
			StockQuantity    *int
			LowStockThreshold int
		}
		err := tx.Table("product_variants AS pv").
			Select("pv.id, pv.product_id, p.title AS product_title, pv.sku, pv.stock_quantity, pv.low_stock_threshold").
			Joins("JOIN products AS p ON p.id = pv.product_id AND p.deleted_at IS NULL").
			Where("pv.business_id = ? AND pv.id = ? AND pv.deleted_at IS NULL", businessID, variantID).
			Clauses(clause.Locking{Strength: "UPDATE OF pv"}).
			Take(&row).Error
		if err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil
			}
			return fmt.Errorf("load variant stock: %w", err)
		}
		if row.StockQuantity == nil {
			return nil
		}
		previous := *row.StockQuantity
		next := previous + delta
		if next < 0 {
			next = 0
		}
		if err := tx.Model(&models.ProductVariant{}).
			Where("business_id = ? AND id = ?", businessID, variantID).
			Update("stock_quantity", next).Error; err != nil {
			return fmt.Errorf("update variant stock: %w", err)
		}
		change = &StockChange{
			VariantID:        row.ID,
			ProductID:        row.ProductID,
			ProductTitle:     row.ProductTitle,
			SKU:              row.SKU,
			PreviousQuantity: previous,
			NewQuantity:      next,
			Threshold:        row.LowStockThreshold,
			Changed:          true,
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return change, nil
}

// CreateProduct saves a product and its initial purchasable variants in one
// transaction so a product cannot be left without submitted variants.
func (repository *Repository) CreateProduct(
	ctx context.Context,
	product *models.Product,
	actorUserID uuid.UUID,
) error {
	return repository.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Omit("Variants").Create(product).Error; err != nil {
			if errors.Is(err, gorm.ErrDuplicatedKey) {
				return apperrors.Conflict(fmt.Errorf("product already exists"))
			}
			return fmt.Errorf("create product: %w", err)
		}
		for index := range product.Variants {
			variant := &product.Variants[index]
			variant.BusinessID = product.BusinessID
			variant.ProductID = product.ID
			if err := tx.Create(variant).Error; err != nil {
				if errors.Is(err, gorm.ErrDuplicatedKey) {
					return apperrors.Conflict(fmt.Errorf("variant SKU already exists"))
				}
				return fmt.Errorf("create product variant: %w", err)
			}
			if variant.StockQuantity != nil {
				actor := actorUserID
				movement := models.StockMovement{
					BusinessID: product.BusinessID, ProductID: product.ID, VariantID: variant.ID,
					Delta: *variant.StockQuantity, QuantityAfter: *variant.StockQuantity,
					Reason: "initial_stock", ActorUserID: &actor,
				}
				if err := tx.Create(&movement).Error; err != nil {
					return fmt.Errorf("record initial stock movement: %w", err)
				}
			}
		}
		provenance := []models.ProductDataProvenance{
			{ProductID: &product.ID, FieldKey: "title", Source: "merchant_input", NewValue: jsonValue(product.Title), ReviewStatus: "not_required", ActorUserID: &actorUserID},
			{ProductID: &product.ID, FieldKey: "description", Source: "merchant_input", NewValue: jsonValue(product.Description), ReviewStatus: "not_required", ActorUserID: &actorUserID},
			{ProductID: &product.ID, FieldKey: "attributes", Source: "merchant_input", NewValue: product.Attributes, ReviewStatus: "not_required", ActorUserID: &actorUserID},
			{ProductID: &product.ID, FieldKey: "images", Source: "merchant_input", NewValue: product.Images, ReviewStatus: "not_required", ActorUserID: &actorUserID},
			{ProductID: &product.ID, FieldKey: "videos", Source: "merchant_input", NewValue: product.Videos, ReviewStatus: "not_required", ActorUserID: &actorUserID},
		}
		for index := range product.Variants {
			variant := &product.Variants[index]
			provenance = append(provenance,
				models.ProductDataProvenance{
					ProductVariantID: &variant.ID, FieldKey: "sku", Source: "merchant_input",
					NewValue: jsonValue(variant.SKU), ReviewStatus: "not_required", ActorUserID: &actorUserID,
				},
				models.ProductDataProvenance{
					ProductVariantID: &variant.ID, FieldKey: "normal_price_minor", Source: "merchant_input",
					NewValue: jsonValue(variant.NormalPriceMinor), ReviewStatus: "not_required", ActorUserID: &actorUserID,
				},
				models.ProductDataProvenance{
					ProductVariantID: &variant.ID, FieldKey: "stock_quantity", Source: "merchant_input",
					NewValue: jsonValue(variant.StockQuantity), ReviewStatus: "not_required", ActorUserID: &actorUserID,
				},
				models.ProductDataProvenance{
					ProductVariantID: &variant.ID, FieldKey: "low_stock_threshold", Source: "merchant_input",
					NewValue: jsonValue(variant.LowStockThreshold), ReviewStatus: "not_required", ActorUserID: &actorUserID,
				},
				models.ProductDataProvenance{
					ProductVariantID: &variant.ID, FieldKey: "options", Source: "merchant_input",
					NewValue: variant.Options, ReviewStatus: "not_required", ActorUserID: &actorUserID,
				},
				models.ProductDataProvenance{
					ProductVariantID: &variant.ID, FieldKey: "attributes", Source: "merchant_input",
					NewValue: variant.Attributes, ReviewStatus: "not_required", ActorUserID: &actorUserID,
				},
				models.ProductDataProvenance{
					ProductVariantID: &variant.ID, FieldKey: "images", Source: "merchant_input",
					NewValue: variant.Images, ReviewStatus: "not_required", ActorUserID: &actorUserID,
				},
				models.ProductDataProvenance{
					ProductVariantID: &variant.ID, FieldKey: "videos", Source: "merchant_input",
					NewValue: variant.Videos, ReviewStatus: "not_required", ActorUserID: &actorUserID,
				},
			)
		}
		if err := tx.Create(&provenance).Error; err != nil {
			return fmt.Errorf("record merchant product provenance: %w", err)
		}
		return nil
	})
}

// ListProducts returns a bounded page of products for a business, including
// their independently purchasable variants.
func (repository *Repository) ListProducts(
	ctx context.Context,
	businessID uuid.UUID,
	limit, offset int,
	search, categoryID string,
) ([]models.Product, error) {
	var products []models.Product
	query := repository.db.WithContext(ctx).
		Preload("Variants").
		Where("business_id = ?", businessID)
	if categoryID != "" {
		query = query.Where("category_id = ?", categoryID)
	}
	if term := strings.TrimSpace(search); term != "" {
		pattern := "%" + term + "%"
		query = query.Where(`title ILIKE ? OR EXISTS (
			SELECT 1 FROM product_variants WHERE product_variants.product_id = products.id AND (product_variants.sku ILIKE ? OR product_variants.barcode ILIKE ?)
		)`, pattern, pattern, pattern)
	}
	err := query.
		Order("created_at DESC").
		Limit(limit).
		Offset(offset).
		Find(&products).Error
	if err != nil {
		return nil, fmt.Errorf("list products: %w", err)
	}
	return products, nil
}

func (repository *Repository) ProductCounts(ctx context.Context, businessID uuid.UUID, search, categoryID string) (int64, int64, error) {
	var counts struct {
		Total  int64
		Active int64
	}
	query := repository.db.WithContext(ctx).Model(&models.Product{}).Where("business_id = ?", businessID)
	if categoryID != "" {
		query = query.Where("category_id = ?", categoryID)
	}
	if term := strings.TrimSpace(search); term != "" {
		pattern := "%" + term + "%"
		query = query.Where(`title ILIKE ? OR EXISTS (
			SELECT 1 FROM product_variants WHERE product_variants.product_id = products.id AND (product_variants.sku ILIKE ? OR product_variants.barcode ILIKE ?)
		)`, pattern, pattern, pattern)
	}
	if err := query.Select("COUNT(*) AS total, COALESCE(SUM(CASE WHEN status = 'active' THEN 1 ELSE 0 END), 0) AS active").Scan(&counts).Error; err != nil {
		return 0, 0, fmt.Errorf("count products: %w", err)
	}
	return counts.Total, counts.Active, nil
}

// ProductByID finds one product only when it belongs to the active business.
func (repository *Repository) ProductByID(
	ctx context.Context,
	businessID, productID uuid.UUID,
) (*models.Product, error) {
	var product models.Product
	err := repository.db.WithContext(ctx).
		Preload("Variants").
		Where("business_id = ? AND id = ?", businessID, productID).
		First(&product).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, apperrors.NotFound(fmt.Errorf("product not found"))
		}
		return nil, fmt.Errorf("find product: %w", err)
	}
	return &product, nil
}

// UpdateProduct changes editable listing fields after the service validates
// the supplied attributes against the product's pinned schema version.
func (repository *Repository) UpdateProduct(
	ctx context.Context,
	businessID uuid.UUID,
	productID uuid.UUID,
	actorUserID uuid.UUID,
	updates map[string]any,
) (*models.Product, error) {
	err := repository.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var product models.Product
		if err := tx.Where("business_id = ? AND id = ?", businessID, productID).First(&product).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return apperrors.NotFound(fmt.Errorf("product not found"))
			}
			return fmt.Errorf("load product before update: %w", err)
		}
		provenance := make([]models.ProductDataProvenance, 0, len(updates))
		for field, next := range updates {
			var previous any
			switch field {
			case "title":
				previous = product.Title
			case "description":
				previous = product.Description
			case "status":
				previous = product.Status
			case "attributes":
				previous = product.Attributes
			case "images":
				previous = product.Images
			case "videos":
				previous = product.Videos
			default:
				return fmt.Errorf("unsupported product update field %q", field)
			}
			provenance = append(provenance, models.ProductDataProvenance{
				ProductID: &product.ID, FieldKey: field, Source: "merchant_input",
				PreviousValue: jsonValue(previous), NewValue: jsonValue(next),
				ReviewStatus: "not_required", ActorUserID: &actorUserID,
			})
		}
		if err := tx.Model(&product).Updates(updates).Error; err != nil {
			return fmt.Errorf("update product: %w", err)
		}
		if err := tx.Create(&provenance).Error; err != nil {
			return fmt.Errorf("record product update provenance: %w", err)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return repository.ProductByID(ctx, businessID, productID)
}

// CreateProductVariant adds one variant to an existing product and records
// provenance for its merchant-editable fields.
func (repository *Repository) CreateProductVariant(
	ctx context.Context,
	variant *models.ProductVariant,
	actorUserID uuid.UUID,
) error {
	return repository.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(variant).Error; err != nil {
			if errors.Is(err, gorm.ErrDuplicatedKey) {
				return apperrors.Conflict(fmt.Errorf("variant SKU already exists"))
			}
			return fmt.Errorf("create product variant: %w", err)
		}
		if variant.StockQuantity != nil {
			actor := actorUserID
			movement := models.StockMovement{
				BusinessID: variant.BusinessID, ProductID: variant.ProductID, VariantID: variant.ID,
				Delta: *variant.StockQuantity, QuantityAfter: *variant.StockQuantity,
				Reason: "initial_stock", ActorUserID: &actor,
			}
			if err := tx.Create(&movement).Error; err != nil {
				return fmt.Errorf("record initial stock movement: %w", err)
			}
		}
		provenance := []models.ProductDataProvenance{
			{ProductVariantID: &variant.ID, FieldKey: "sku", Source: "merchant_input", NewValue: jsonValue(variant.SKU), ReviewStatus: "not_required", ActorUserID: &actorUserID},
			{ProductVariantID: &variant.ID, FieldKey: "normal_price_minor", Source: "merchant_input", NewValue: jsonValue(variant.NormalPriceMinor), ReviewStatus: "not_required", ActorUserID: &actorUserID},
			{ProductVariantID: &variant.ID, FieldKey: "stock_quantity", Source: "merchant_input", NewValue: jsonValue(variant.StockQuantity), ReviewStatus: "not_required", ActorUserID: &actorUserID},
			{ProductVariantID: &variant.ID, FieldKey: "low_stock_threshold", Source: "merchant_input", NewValue: jsonValue(variant.LowStockThreshold), ReviewStatus: "not_required", ActorUserID: &actorUserID},
			{ProductVariantID: &variant.ID, FieldKey: "options", Source: "merchant_input", NewValue: variant.Options, ReviewStatus: "not_required", ActorUserID: &actorUserID},
			{ProductVariantID: &variant.ID, FieldKey: "attributes", Source: "merchant_input", NewValue: variant.Attributes, ReviewStatus: "not_required", ActorUserID: &actorUserID},
			{ProductVariantID: &variant.ID, FieldKey: "images", Source: "merchant_input", NewValue: variant.Images, ReviewStatus: "not_required", ActorUserID: &actorUserID},
			{ProductVariantID: &variant.ID, FieldKey: "videos", Source: "merchant_input", NewValue: variant.Videos, ReviewStatus: "not_required", ActorUserID: &actorUserID},
		}
		if err := tx.Create(&provenance).Error; err != nil {
			return fmt.Errorf("record product variant provenance: %w", err)
		}
		return nil
	})
}

// DeleteProductVariant soft-deletes one variant within the business scope.
func (repository *Repository) DeleteProductVariant(
	ctx context.Context,
	businessID, productID, variantID uuid.UUID,
) error {
	result := repository.db.WithContext(ctx).
		Where("business_id = ? AND product_id = ? AND id = ?", businessID, productID, variantID).
		Delete(&models.ProductVariant{})
	if result.Error != nil {
		return fmt.Errorf("delete product variant: %w", result.Error)
	}
	if result.RowsAffected == 0 {
		return apperrors.NotFound(fmt.Errorf("product variant not found"))
	}
	return nil
}

// jsonValue converts one changed field into a JSON provenance snapshot.
func jsonValue(value any) models.JSONB {
	data, _ := json.Marshal(value)
	return data
}

// DeleteProduct soft-deletes a product within the caller's business.
func (repository *Repository) DeleteProduct(
	ctx context.Context,
	businessID, productID uuid.UUID,
) error {
	result := repository.db.WithContext(ctx).
		Where("business_id = ? AND id = ?", businessID, productID).
		Delete(&models.Product{})
	if result.Error != nil {
		return fmt.Errorf("delete product: %w", result.Error)
	}
	if result.RowsAffected == 0 {
		return apperrors.NotFound(fmt.Errorf("product not found"))
	}
	return nil
}

// UpdateProductVariant changes one variant owned by the business and records
// provenance for every changed field. It returns the refreshed product.
func (repository *Repository) UpdateProductVariant(
	ctx context.Context,
	businessID uuid.UUID,
	productID uuid.UUID,
	variantID uuid.UUID,
	actorUserID uuid.UUID,
	updates map[string]any,
) (*models.Product, error) {
	err := repository.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var variant models.ProductVariant
		if err := tx.
			Where("business_id = ? AND product_id = ? AND id = ?", businessID, productID, variantID).
			First(&variant).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return apperrors.NotFound(fmt.Errorf("product variant not found"))
			}
			return fmt.Errorf("load product variant before update: %w", err)
		}
		provenance := make([]models.ProductDataProvenance, 0, len(updates))
		for field, next := range updates {
			var previous any
			switch field {
			case "sku":
				previous = variant.SKU
			case "barcode":
				previous = variant.Barcode
			case "normal_price_minor":
				previous = variant.NormalPriceMinor
			case "stock_quantity":
				previous = variant.StockQuantity
			case "low_stock_threshold":
				previous = variant.LowStockThreshold
			case "status":
				previous = variant.Status
			case "options":
				previous = variant.Options
			case "attributes":
				previous = variant.Attributes
			case "images":
				previous = variant.Images
			case "videos":
				previous = variant.Videos
			default:
				return fmt.Errorf("unsupported product variant update field %q", field)
			}
			provenance = append(provenance, models.ProductDataProvenance{
				ProductVariantID: &variant.ID, FieldKey: field, Source: "merchant_input",
				PreviousValue: jsonValue(previous), NewValue: jsonValue(next),
				ReviewStatus: "not_required", ActorUserID: &actorUserID,
			})
		}
		var movement *models.StockMovement
		if raw, ok := updates["stock_quantity"]; ok {
			var next *int
			switch typed := raw.(type) {
			case *int:
				next = typed
			case int:
				value := typed
				next = &value
			}
			if next != nil && (variant.StockQuantity == nil || *variant.StockQuantity != *next) {
				previous := 0
				if variant.StockQuantity != nil {
					previous = *variant.StockQuantity
				}
				actor := actorUserID
				movement = &models.StockMovement{
					BusinessID: businessID, ProductID: productID, VariantID: variantID,
					Delta: *next - previous, QuantityAfter: *next,
					Reason: "manual_edit", ActorUserID: &actor,
				}
			}
		}
		if err := tx.Model(&variant).Updates(updates).Error; err != nil {
			if errors.Is(err, gorm.ErrDuplicatedKey) {
				return apperrors.Conflict(fmt.Errorf("variant SKU already exists"))
			}
			return fmt.Errorf("update product variant: %w", err)
		}
		if movement != nil {
			if err := tx.Create(movement).Error; err != nil {
				return fmt.Errorf("record stock movement: %w", err)
			}
		}
		if err := tx.Create(&provenance).Error; err != nil {
			return fmt.Errorf("record product variant update provenance: %w", err)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return repository.ProductByID(ctx, businessID, productID)
}

// SchemaAttribute describes one dynamic field accepted by a published schema.
type SchemaAttribute struct {
	Key             string
	ValueType       string
	Required        bool
	ValidationRules models.JSONB
}
