package repository

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"github.com/kuipid01/bizup/internal/database/models"
	apperrors "github.com/kuipid01/bizup/internal/platform/errors"
)

// Repository persists staged imports and approved catalogue commits.
type Repository struct {
	db *gorm.DB
}

// New creates an import repository using the application's PostgreSQL handle.
func New(db *gorm.DB) *Repository {
	return &Repository{db: db}
}

// CreateImport saves an import, its immutable mapping version, and raw staged
// rows atomically before any catalogue product exists.
func (repository *Repository) CreateImport(
	ctx context.Context,
	job *models.ProductImport,
	mapping *models.ProductImportMapping,
	rows []models.ProductImportRow,
) error {
	return repository.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(job).Error; err != nil {
			return fmt.Errorf("create product import: %w", err)
		}
		mapping.ImportID = job.ID
		mapping.BusinessID = job.BusinessID
		if err := tx.Create(mapping).Error; err != nil {
			return fmt.Errorf("create import mapping: %w", err)
		}
		for index := range rows {
			rows[index].ImportID = job.ID
			rows[index].BusinessID = job.BusinessID
			rows[index].MappingID = mapping.ID
			if err := tx.Create(&rows[index]).Error; err != nil {
				return fmt.Errorf("create staged import row %d: %w", rows[index].RowNumber, err)
			}
		}
		return nil
	})
}

// BusinessCurrency returns the currency used to interpret imported prices.
func (repository *Repository) BusinessCurrency(ctx context.Context, businessID uuid.UUID) (string, error) {
	var business models.Business
	err := repository.db.WithContext(ctx).
		Select("currency").
		Where("id = ?", businessID).
		First(&business).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return "", apperrors.NotFound(fmt.Errorf("business not found"))
		}
		return "", fmt.Errorf("load business currency: %w", err)
	}
	return business.Currency, nil
}

// DefaultLowStockThreshold returns the business default threshold for new
// imported variants whose threshold column is empty.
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

// ImportByID returns a business-owned import with rows ordered as in the
// uploaded file, hiding imports belonging to other businesses.
func (repository *Repository) ImportByID(
	ctx context.Context,
	businessID, importID uuid.UUID,
) (*models.ProductImport, error) {
	var job models.ProductImport
	err := repository.db.WithContext(ctx).
		Preload("Rows", func(db *gorm.DB) *gorm.DB { return db.Order("row_number ASC") }).
		Where("business_id = ? AND id = ?", businessID, importID).
		First(&job).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, apperrors.NotFound(fmt.Errorf("product import not found"))
		}
		return nil, fmt.Errorf("load product import preview: %w", err)
	}
	return &job, nil
}

// MappingForImport returns the immutable mapping selected for a business-owned
// import and verifies that the mapping belongs to the same tenant.
func (repository *Repository) MappingForImport(
	ctx context.Context,
	businessID, importID uuid.UUID,
) (*models.ProductImportMapping, error) {
	var mapping models.ProductImportMapping
	err := repository.db.WithContext(ctx).
		Joins("JOIN product_imports ON product_imports.id = product_import_mappings.import_id").
		Where("product_import_mappings.import_id = ? AND product_imports.business_id = ?", importID, businessID).
		Order("product_import_mappings.version DESC").
		First(&mapping).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, apperrors.NotFound(fmt.Errorf("import mapping not found"))
		}
		return nil, fmt.Errorf("load import mapping: %w", err)
	}
	return &mapping, nil
}

// ExistingSKUs finds variants already assigned to this business so an import
// preview can surface conflicts before merchant approval.
func (repository *Repository) ExistingSKUs(
	ctx context.Context,
	businessID uuid.UUID,
	skus []string,
) (map[string]struct{}, error) {
	existing := make([]string, 0)
	if len(skus) == 0 {
		return map[string]struct{}{}, nil
	}
	if err := repository.db.WithContext(ctx).Unscoped().
		Model(&models.ProductVariant{}).
		Where("business_id = ? AND sku IN ?", businessID, skus).
		Pluck("sku", &existing).Error; err != nil {
		return nil, fmt.Errorf("check existing product SKUs: %w", err)
	}
	result := make(map[string]struct{}, len(existing))
	for _, sku := range existing {
		result[sku] = struct{}{}
	}
	return result, nil
}

// ApproveRows marks only explicitly selected, valid staged rows for commit.
func (repository *Repository) ApproveRows(
	ctx context.Context,
	businessID, importID uuid.UUID,
	rowIDs []uuid.UUID,
	approvedByUserID uuid.UUID,
) error {
	return repository.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var job models.ProductImport
		if err := tx.Where("business_id = ? AND id = ?", businessID, importID).First(&job).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return apperrors.NotFound(fmt.Errorf("product import not found"))
			}
			return fmt.Errorf("load product import: %w", err)
		}
		if job.Status != "preview_ready" && job.Status != "approved" {
			return apperrors.Conflict(fmt.Errorf("import is not ready for merchant approval"))
		}
		now := time.Now().UTC()
		result := tx.Model(&models.ProductImportRow{}).
			Where("import_id = ? AND business_id = ? AND id IN ? AND status IN ?", importID, businessID, rowIDs, []string{"valid", "needs_review"}).
			Updates(map[string]any{
				"status":              "approved",
				"approved_at":         now,
				"approved_by_user_id": approvedByUserID,
			})
		if result.Error != nil {
			return fmt.Errorf("approve import rows: %w", result.Error)
		}
		if result.RowsAffected != int64(len(rowIDs)) {
			return apperrors.Invalid(fmt.Errorf("every selected row must belong to this import and be valid or explicitly reviewable"))
		}
		if err := tx.Model(&job).Updates(map[string]any{"status": "approved", "approved_at": now}).Error; err != nil {
			return fmt.Errorf("mark import approved: %w", err)
		}
		return nil
	})
}

// CommitRows creates a product and its variants and links the source rows in
// one transaction, so retrying cannot duplicate a partially committed group.
func (repository *Repository) CommitRows(
	ctx context.Context,
	businessID, importID uuid.UUID,
	rows []models.ProductImportRow,
	product *models.Product,
) error {
	// Collect the SKUs in this approved product group so an explicit upsert
	// import can update matching catalogue records instead of creating
	// duplicates.
	skus := make([]string, 0, len(product.Variants))
	for index := range product.Variants {
		if sku := strings.TrimSpace(product.Variants[index].SKU); sku != "" {
			skus = append(skus, sku)
		}
	}
	var existingVariants []models.ProductVariant
	if len(skus) > 0 {
		if err := repository.db.WithContext(ctx).Unscoped().
			Where("business_id = ? AND sku IN ?", businessID, skus).
			Find(&existingVariants).Error; err != nil {
			return fmt.Errorf("check existing import variants: %w", err)
		}
	}
	existingBySKU := make(map[string]models.ProductVariant, len(existingVariants))
	var existingProductID uuid.UUID
	for _, variant := range existingVariants {
		existingBySKU[variant.SKU] = variant
		if existingProductID == uuid.Nil {
			existingProductID = variant.ProductID
		}
	}
	if len(existingVariants) == 0 {
		return repository.commitNewImportedProduct(ctx, businessID, importID, rows, product)
	}
	return repository.commitUpdatedImportedProduct(ctx, businessID, importID, rows, product, existingProductID, existingBySKU)
}

func (repository *Repository) commitNewImportedProduct(
	ctx context.Context,
	businessID, importID uuid.UUID,
	rows []models.ProductImportRow,
	product *models.Product,
) error {

	return repository.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var job models.ProductImport
		if err := tx.Where("business_id = ? AND id = ?", businessID, importID).First(&job).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return apperrors.NotFound(fmt.Errorf("product import not found"))
			}
			return fmt.Errorf("load import before commit: %w", err)
		}
		if job.Status != "approved" && job.Status != "committing" {
			return apperrors.Conflict(fmt.Errorf("import must be approved before commit"))
		}
		product.BusinessID = businessID
		if err := tx.Omit("Variants").Create(product).Error; err != nil {
			return fmt.Errorf("create imported product: %w", err)
		}
		if len(product.Variants) != len(rows) {
			return fmt.Errorf("import product variant count does not match approved rows")
		}
		for index := range rows {
			variant := &product.Variants[index]
			variant.BusinessID = businessID
			variant.ProductID = product.ID
			if err := tx.Create(variant).Error; err != nil {
				return fmt.Errorf("create imported variant for row %d: %w", rows[index].RowNumber, err)
			}
			if variant.StockQuantity != nil {
				movement := models.StockMovement{
					BusinessID: businessID, ProductID: product.ID, VariantID: variant.ID,
					Delta: *variant.StockQuantity, QuantityAfter: *variant.StockQuantity,
					Reason: "csv_import",
				}
				if err := tx.Create(&movement).Error; err != nil {
					return fmt.Errorf("record imported stock movement for row %d: %w", rows[index].RowNumber, err)
				}
			}
			productID := product.ID
			variantID := variant.ID
			rowID := rows[index].ID
			provenance := []models.ProductDataProvenance{
				{
					ProductID:    &productID,
					FieldKey:     "title",
					Source:       "csv_import",
					NewValue:     jsonValue(product.Title),
					ReviewStatus: "not_required",
					ImportRowID:  &rowID,
				},
				{
					ProductID:    &productID,
					FieldKey:     "attributes",
					Source:       "csv_import",
					NewValue:     product.Attributes,
					ReviewStatus: "not_required",
					ImportRowID:  &rowID,
				},
				{
					ProductID:    &productID,
					FieldKey:     "extra_data",
					Source:       "csv_import",
					NewValue:     product.ExtraData,
					ReviewStatus: "not_required",
					ImportRowID:  &rowID,
				},
				{
					ProductVariantID: &variantID,
					FieldKey:         "sku",
					Source:           "csv_import",
					NewValue:         jsonValue(variant.SKU),
					ReviewStatus:     "not_required",
					ImportRowID:      &rowID,
				},
				{
					ProductVariantID: &variantID,
					FieldKey:         "normal_price_minor",
					Source:           "csv_import",
					NewValue:         jsonValue(variant.NormalPriceMinor),
					ReviewStatus:     "not_required",
					ImportRowID:      &rowID,
				},
				{
					ProductVariantID: &variantID,
					FieldKey:         "extra_data",
					Source:           "csv_import",
					NewValue:         variant.ExtraData,
					ReviewStatus:     "not_required",
					ImportRowID:      &rowID,
				},
			}
			if err := tx.Create(&provenance).Error; err != nil {
				return fmt.Errorf("record import provenance for row %d: %w", rows[index].RowNumber, err)
			}
			result := tx.Model(&models.ProductImportRow{}).
				Where("id = ? AND import_id = ? AND business_id = ? AND status = ?", rows[index].ID, importID, businessID, "approved").
				Updates(map[string]any{
					"status":            "committed",
					"result_product_id": product.ID,
					"result_variant_id": variant.ID,
				})
			if result.Error != nil {
				return fmt.Errorf("link committed import row %d: %w", rows[index].RowNumber, result.Error)
			}
			if result.RowsAffected != 1 {
				return apperrors.Conflict(fmt.Errorf("import row %d is no longer approved", rows[index].RowNumber))
			}
		}
		return nil
	})

}


func (repository *Repository) commitUpdatedImportedProduct(
	ctx context.Context,
	businessID, importID uuid.UUID,
	rows []models.ProductImportRow,
	product *models.Product,
	existingProductID uuid.UUID,
	existingBySKU map[string]models.ProductVariant,
) error {
	return repository.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var job models.ProductImport
		if err := tx.Where("business_id = ? AND id = ?", businessID, importID).First(&job).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return apperrors.NotFound(fmt.Errorf("product import not found"))
			}
			return fmt.Errorf("load product import before commit: %w", err)
		}
		if job.Status != "approved" && job.Status != "committing" {
			return apperrors.Conflict(fmt.Errorf("import must be approved before commit"))
		}
		product.BusinessID = businessID
		product.ID = existingProductID
		updates := map[string]any{
			"title":             product.Title,
			"description":       product.Description,
			"attributes":        product.Attributes,
			"extra_data":        product.ExtraData,
			"schema_version_id": product.SchemaVersionID,
			"category_id":       product.CategoryID,
		}
		if err := tx.Model(&models.Product{}).Where("business_id = ? AND id = ?", businessID, existingProductID).Updates(updates).Error; err != nil {
			return fmt.Errorf("update imported product: %w", err)
		}
		if len(product.Variants) != len(rows) {
			return fmt.Errorf("import product variant count does not match approved rows")
		}
		for index := range rows {
			variant := &product.Variants[index]
			variant.BusinessID = businessID
			variant.ProductID = existingProductID
			if existing, ok := existingBySKU[variant.SKU]; ok {
				variant.ID = existing.ID
				variantUpdates := map[string]any{
					"barcode":            variant.Barcode,
					"normal_price_minor": variant.NormalPriceMinor,
					"stock_quantity":     variant.StockQuantity,
					"low_stock_threshold": variant.LowStockThreshold,
					"options":            variant.Options,
					"extra_data":         variant.ExtraData,
					"attributes":         variant.Attributes,
					"status":             variant.Status,
				}
				if err := tx.Model(&models.ProductVariant{}).Where("business_id = ? AND id = ?", businessID, existing.ID).Updates(variantUpdates).Error; err != nil {
					return fmt.Errorf("update imported variant for row %d: %w", rows[index].RowNumber, err)
				}
				if variant.StockQuantity != nil && (existing.StockQuantity == nil || *existing.StockQuantity != *variant.StockQuantity) {
					previous := 0
					if existing.StockQuantity != nil {
						previous = *existing.StockQuantity
					}
					movement := models.StockMovement{
						BusinessID: businessID, ProductID: existingProductID, VariantID: existing.ID,
						Delta: *variant.StockQuantity - previous, QuantityAfter: *variant.StockQuantity,
						Reason: "csv_import_update",
					}
					if err := tx.Create(&movement).Error; err != nil {
						return fmt.Errorf("record imported stock movement for row %d: %w", rows[index].RowNumber, err)
					}
				}
			} else {
				if err := tx.Create(variant).Error; err != nil {
					return fmt.Errorf("create imported variant for row %d: %w", rows[index].RowNumber, err)
				}
				if variant.StockQuantity != nil {
					movement := models.StockMovement{
						BusinessID: businessID, ProductID: existingProductID, VariantID: variant.ID,
						Delta: *variant.StockQuantity, QuantityAfter: *variant.StockQuantity,
						Reason: "csv_import",
					}
					if err := tx.Create(&movement).Error; err != nil {
						return fmt.Errorf("record imported stock movement for row %d: %w", rows[index].RowNumber, err)
					}
				}
			}
			result := tx.Model(&models.ProductImportRow{}).
				Where("id = ? AND import_id = ? AND business_id = ? AND status = ?", rows[index].ID, importID, businessID, "approved").
				Updates(map[string]any{
					"status":            "committed",
					"result_product_id": existingProductID,
					"result_variant_id": variant.ID,
				})
			if result.Error != nil {
				return fmt.Errorf("link committed import row %d: %w", rows[index].RowNumber, result.Error)
			}
			if result.RowsAffected != 1 {
				return apperrors.Conflict(fmt.Errorf("import row %d is no longer approved", rows[index].RowNumber))
			}
		}
		return nil
	})
}

func jsonValue(value any) models.JSONB {
	data, _ := json.Marshal(value)
	return data
}

// MarkRowsFailed records a row-level commit error while leaving other approved
// product groups available for independent commits.
func (repository *Repository) MarkRowsFailed(
	ctx context.Context,
	businessID, importID uuid.UUID,
	rowIDs []uuid.UUID,
	validationErrors models.JSONB,
) error {
	if err := repository.db.WithContext(ctx).
		Model(&models.ProductImportRow{}).
		Where("business_id = ? AND import_id = ? AND id IN ? AND status = ?", businessID, importID, rowIDs, "approved").
		Updates(map[string]any{"status": "failed", "validation_errors": validationErrors}).Error; err != nil {
		return fmt.Errorf("record failed import rows: %w", err)
	}
	return nil
}

// CompleteImport records terminal counters after all approved rows were
// committed or failed.
func (repository *Repository) CompleteImport(
	ctx context.Context,
	businessID, importID uuid.UUID,
) error {
	return repository.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var counts struct {
			Committed int64
			Failed    int64
			Approved  int64
			Pending   int64
		}
		if err := tx.Model(&models.ProductImportRow{}).
			Select(
				"COUNT(*) FILTER (WHERE status = 'committed') AS committed, "+
					"COUNT(*) FILTER (WHERE status IN ('failed', 'invalid')) AS failed, "+
					"COUNT(*) FILTER (WHERE status = 'approved') AS approved, "+
					"COUNT(*) FILTER (WHERE status IN ('valid', 'needs_review')) AS pending",
			).
			Where("business_id = ? AND import_id = ?", businessID, importID).
			Scan(&counts).Error; err != nil {
			return fmt.Errorf("count import results: %w", err)
		}
		if counts.Approved > 0 || counts.Pending > 0 {
			if counts.Approved == 0 {
				if err := tx.Model(&models.ProductImport{}).
					Where("business_id = ? AND id = ?", businessID, importID).
					Update("status", "preview_ready").Error; err != nil {
					return fmt.Errorf("restore import preview state: %w", err)
				}
			}
			return nil
		}
		status := "completed"
		if counts.Failed > 0 {
			status = "completed_with_errors"
		}
		result := tx.Model(&models.ProductImport{}).
			Where("business_id = ? AND id = ?", businessID, importID).
			Updates(map[string]any{
				"status":       status,
				"failed_rows":  counts.Failed,
				"completed_at": time.Now().UTC(),
			})
		if result.Error != nil {
			return fmt.Errorf("complete product import: %w", result.Error)
		}
		if result.RowsAffected == 0 {
			return apperrors.NotFound(fmt.Errorf("product import not found"))
		}
		return nil
	})
}
