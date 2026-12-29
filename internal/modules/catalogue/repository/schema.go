package repository

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/kuipid01/bizup/internal/database/models"
	apperrors "github.com/kuipid01/bizup/internal/platform/errors"
)

// SchemaVersion is the API-facing view of one business schema version. Its ID
// is the ID stored on products as schema_version_id.
type SchemaVersion struct {
	ID                      uuid.UUID         `json:"id"`
	BusinessID              uuid.UUID         `json:"business_id"`
	CategoryID              uuid.UUID         `json:"category_id"`
	CategorySchemaVersionID uuid.UUID         `json:"category_schema_version_id"`
	CategoryVersion         int               `json:"category_version"`
	Version                 int               `json:"version"`
	Status                  string            `json:"status"`
	PublishedAt             *time.Time        `json:"published_at,omitempty"`
	CreatedAt               time.Time         `json:"created_at"`
	AttributeCount          int               `json:"attribute_count"`
	IsCurrent               bool              `json:"is_current"`
	ReadOnly                bool              `json:"read_only"`
	Attributes              []SchemaAttribute `json:"attributes,omitempty"`
}

// SchemaAttributeInput contains one effective attribute definition after
// service-level validation.
type SchemaAttributeInput struct {
	Key             string
	Label           string
	ValueType       string
	Unit            string
	ValidationRules models.JSONB
	Required        bool
}

// SchemaMigrationChange is one product update validated by the service before
// commit. Expected values guard against concurrent edits between preview and
// commit.
type SchemaMigrationChange struct {
	ProductID               uuid.UUID
	ExpectedSchemaVersionID uuid.UUID
	ExpectedAttributes      models.JSONB
	NewSchemaVersionID      uuid.UUID
	NewAttributes           models.JSONB
}

// ListSchemaVersions returns every business schema version for the category,
// newest first. AttributeCount is calculated without loading attribute rows.
func (repository *Repository) ListSchemaVersions(
	ctx context.Context,
	businessID, categoryID uuid.UUID,
) ([]SchemaVersion, error) {
	var rows []struct {
		ID                      uuid.UUID
		BusinessID              uuid.UUID
		CategoryID              uuid.UUID
		CategorySchemaVersionID uuid.UUID
		CategoryVersion         int
		Version                 int
		Status                  string
		PublishedAt             *time.Time
		CreatedAt               time.Time
		AttributeCount          int
	}
	err := repository.db.WithContext(ctx).
		Table("business_schema_versions AS bsv").
		Select(`bsv.id, bsv.business_id, bsv.category_id, bsv.category_schema_version_id,
			csv.version AS category_version, bsv.version, bsv.status, bsv.published_at,
			bsv.created_at,
			(SELECT COUNT(*) FROM category_schema_attributes csa WHERE csa.schema_version_id = bsv.category_schema_version_id) +
			(SELECT COUNT(*) FROM business_schema_attributes bsa WHERE bsa.schema_version_id = bsv.id) AS attribute_count`).
		Joins("JOIN category_attribute_schema_versions AS csv ON csv.id = bsv.category_schema_version_id").
		Where("bsv.business_id = ? AND bsv.category_id = ?", businessID, categoryID).
		Order("bsv.version DESC").
		Scan(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("list schema versions: %w", err)
	}
	versions := make([]SchemaVersion, 0, len(rows))
	currentSet := false
	for _, row := range rows {
		current := false
		if !currentSet && row.Status == "published" {
			current = true
			currentSet = true
		}
		versions = append(versions, SchemaVersion{
			ID:                      row.ID,
			BusinessID:              row.BusinessID,
			CategoryID:              row.CategoryID,
			CategorySchemaVersionID: row.CategorySchemaVersionID,
			CategoryVersion:         row.CategoryVersion,
			Version:                 row.Version,
			Status:                  row.Status,
			PublishedAt:             row.PublishedAt,
			CreatedAt:               row.CreatedAt,
			AttributeCount:          row.AttributeCount,
			IsCurrent:               current,
		})
	}
	return versions, nil
}

// EnsureBusinessSchemaVersion returns the current published business schema
// for a category, creating one from the latest published category schema when
// none exists yet. Shared categories use this to give each business its own
// pinned version.
func (repository *Repository) EnsureBusinessSchemaVersion(
	ctx context.Context,
	businessID, categoryID uuid.UUID,
) (uuid.UUID, error) {
	var version models.BusinessSchemaVersion
	err := repository.db.WithContext(ctx).
		Where("business_id = ? AND category_id = ? AND status = ?", businessID, categoryID, "published").
		Order("version DESC").
		First(&version).Error
	if err == nil {
		return version.ID, nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return uuid.Nil, fmt.Errorf("find business schema version: %w", err)
	}
	version, err = repository.createBusinessSchemaVersion(ctx, businessID, categoryID)
	if err != nil {
		return uuid.Nil, err
	}
	return version.ID, nil
}

// SchemaVersionDetail loads one version and its effective attributes. It works
// for draft, published and retired versions so merchants can edit and review
// drafts, while product writes still use SchemaAttributesByVersion and cannot
// reference drafts.
func (repository *Repository) SchemaVersionDetail(
	ctx context.Context,
	businessID, categoryID, versionID uuid.UUID,
) (*SchemaVersion, error) {
	var version models.BusinessSchemaVersion
	err := repository.db.WithContext(ctx).
		Where("id = ? AND business_id = ? AND category_id = ?", versionID, businessID, categoryID).
		First(&version).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, apperrors.NotFound(fmt.Errorf("schema version not found"))
		}
		return nil, fmt.Errorf("find schema version: %w", err)
	}
	var categoryVersion models.CategoryAttributeSchemaVersion
	if err := repository.db.WithContext(ctx).
		Where("id = ?", version.CategorySchemaVersionID).
		First(&categoryVersion).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, apperrors.NotFound(fmt.Errorf("category schema version not found"))
		}
		return nil, fmt.Errorf("find category schema version: %w", err)
	}
	attributes, err := loadVersionAttributes(repository.db.WithContext(ctx), version)
	if err != nil {
		return nil, err
	}
	var current models.BusinessSchemaVersion
	currentErr := repository.db.WithContext(ctx).
		Where("business_id = ? AND category_id = ? AND status = ?", businessID, categoryID, "published").
		Order("version DESC").
		First(&current).Error
	isCurrent := currentErr == nil && current.ID == version.ID
	return &SchemaVersion{
		ID:                      version.ID,
		BusinessID:              version.BusinessID,
		CategoryID:              version.CategoryID,
		CategorySchemaVersionID: version.CategorySchemaVersionID,
		CategoryVersion:         categoryVersion.Version,
		Version:                 version.Version,
		Status:                  version.Status,
		PublishedAt:             version.PublishedAt,
		CreatedAt:               version.CreatedAt,
		AttributeCount:          len(attributes),
		IsCurrent:               isCurrent,
		Attributes:              attributes,
	}, nil
}

// CreateDraftSchemaVersion clones an existing schema into a new draft. Version
// numbers are allocated under a category row lock, so concurrent draft
// creation cannot assign the same version twice.
func (repository *Repository) CreateDraftSchemaVersion(
	ctx context.Context,
	businessID, categoryID uuid.UUID,
	sourceVersionID *uuid.UUID,
) (uuid.UUID, error) {
	var newVersionID uuid.UUID
	err := repository.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := lockOwnedCategory(tx, businessID, categoryID); err != nil {
			return err
		}

		var source *models.BusinessSchemaVersion
		if sourceVersionID != nil {
			var version models.BusinessSchemaVersion
			if err := tx.Where(
				"id = ? AND business_id = ? AND category_id = ?",
				*sourceVersionID, businessID, categoryID,
			).First(&version).Error; err != nil {
				if errors.Is(err, gorm.ErrRecordNotFound) {
					return apperrors.NotFound(fmt.Errorf("source schema version not found"))
				}
				return fmt.Errorf("find source schema version: %w", err)
			}
			source = &version
		} else {
			var version models.BusinessSchemaVersion
			err := tx.Where(
				"business_id = ? AND category_id = ? AND status = ?",
				businessID, categoryID, "published",
			).Order("version DESC").First(&version).Error
			if errors.Is(err, gorm.ErrRecordNotFound) {
				err = tx.Where(
					"business_id = ? AND category_id = ?",
					businessID, categoryID,
				).Order("version DESC").First(&version).Error
			}
			if err == nil {
				source = &version
			} else if !errors.Is(err, gorm.ErrRecordNotFound) {
				return fmt.Errorf("find source schema version: %w", err)
			}
		}

		var sourceCategoryVersion *models.CategoryAttributeSchemaVersion
		if source != nil {
			var categoryVersion models.CategoryAttributeSchemaVersion
			if err := tx.Where("id = ?", source.CategorySchemaVersionID).First(&categoryVersion).Error; err != nil {
				return fmt.Errorf("find source category schema version: %w", err)
			}
			sourceCategoryVersion = &categoryVersion
		} else {
			var categoryVersion models.CategoryAttributeSchemaVersion
			err := tx.Where("category_id = ? AND status = ?", categoryID, "published").
				Order("version DESC").First(&categoryVersion).Error
			if err == nil {
				sourceCategoryVersion = &categoryVersion
			} else if !errors.Is(err, gorm.ErrRecordNotFound) {
				return fmt.Errorf("find source category schema version: %w", err)
			}
		}

		var maxCategoryVersion int
		if err := tx.Model(&models.CategoryAttributeSchemaVersion{}).
			Where("category_id = ?", categoryID).
			Select("COALESCE(MAX(version), 0)").Scan(&maxCategoryVersion).Error; err != nil {
			return fmt.Errorf("load latest category schema version: %w", err)
		}
		categoryVersion := models.CategoryAttributeSchemaVersion{
			CategoryID: categoryID,
			Version:    maxCategoryVersion + 1,
			Status:     "draft",
		}
		if err := tx.Create(&categoryVersion).Error; err != nil {
			return fmt.Errorf("create category schema draft: %w", err)
		}
		if sourceCategoryVersion != nil {
			if err := tx.Exec(`INSERT INTO category_schema_attributes
				(schema_version_id, category_id, definition_id, required, overrides)
				SELECT ?, category_id, definition_id, required, overrides
				FROM category_schema_attributes WHERE schema_version_id = ?`,
				categoryVersion.ID, sourceCategoryVersion.ID,
			).Error; err != nil {
				return fmt.Errorf("copy category schema attributes: %w", err)
			}
		}

		var maxBusinessVersion int
		if err := tx.Model(&models.BusinessSchemaVersion{}).
			Where("business_id = ? AND category_id = ?", businessID, categoryID).
			Select("COALESCE(MAX(version), 0)").Scan(&maxBusinessVersion).Error; err != nil {
			return fmt.Errorf("load latest business schema version: %w", err)
		}
		version := models.BusinessSchemaVersion{
			BusinessID:              businessID,
			CategoryID:              categoryID,
			CategorySchemaVersionID: categoryVersion.ID,
			Version:                 maxBusinessVersion + 1,
			Status:                  "draft",
		}
		if err := tx.Create(&version).Error; err != nil {
			return fmt.Errorf("create business schema draft: %w", err)
		}
		if source != nil {
			if err := tx.Exec(`INSERT INTO business_schema_attributes
				(schema_version_id, business_id, definition_id, required, overrides)
				SELECT ?, business_id, definition_id, required, overrides
				FROM business_schema_attributes WHERE schema_version_id = ?`,
				version.ID, source.ID,
			).Error; err != nil {
				return fmt.Errorf("copy business schema attributes: %w", err)
			}
		}
		newVersionID = version.ID
		return nil
	})
	return newVersionID, err
}

// AddDraftSchemaAttribute attaches one validated attribute to a draft. An
// existing category definition can be reused; version-specific differences are
// stored in the draft join row overrides so published versions stay immutable.
func (repository *Repository) AddDraftSchemaAttribute(
	ctx context.Context,
	businessID, categoryID, versionID uuid.UUID,
	input SchemaAttributeInput,
) (SchemaAttribute, error) {
	var result SchemaAttribute
	err := repository.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := lockOwnedCategory(tx, businessID, categoryID); err != nil {
			return err
		}
		_, categoryVersion, err := loadDraftForUpdate(tx, businessID, categoryID, versionID)
		if err != nil {
			return err
		}

		var definition models.CategoryAttributeDefinition
		err = tx.Where("category_id = ? AND key = ?", categoryID, input.Key).First(&definition).Error
		if err == nil {
			var attached int64
			if countErr := tx.Model(&models.CategorySchemaAttribute{}).
				Where("schema_version_id = ? AND definition_id = ?", categoryVersion.ID, definition.ID).
				Count(&attached).Error; countErr != nil {
				return fmt.Errorf("check schema attribute: %w", countErr)
			}
			if attached > 0 {
				return schemaConflict("attribute key already exists in this schema draft")
			}
		} else if errors.Is(err, gorm.ErrRecordNotFound) {
			definition = models.CategoryAttributeDefinition{
				CategoryID:      categoryID,
				Key:             input.Key,
				Label:           input.Label,
				ValueType:       input.ValueType,
				Unit:            input.Unit,
				ValidationRules: input.ValidationRules,
			}
			if err := tx.Create(&definition).Error; err != nil {
				if errors.Is(err, gorm.ErrDuplicatedKey) {
					return schemaConflict("attribute key already exists for this category")
				}
				return fmt.Errorf("create category attribute definition: %w", err)
			}
		} else {
			return fmt.Errorf("find category attribute definition: %w", err)
		}

		overrides := buildOverrides(
			input.Label, input.ValueType, input.Unit, input.ValidationRules,
			definition.Label, definition.ValueType, definition.Unit, definition.ValidationRules,
		)
		join := models.CategorySchemaAttribute{
			SchemaVersionID: categoryVersion.ID,
			CategoryID:      categoryID,
			DefinitionID:    definition.ID,
			Required:        input.Required,
			Overrides:       overrides,
		}
		if err := tx.Create(&join).Error; err != nil {
			if errors.Is(err, gorm.ErrDuplicatedKey) {
				return schemaConflict("attribute key already exists in this schema draft")
			}
			return fmt.Errorf("attach attribute to schema draft: %w", err)
		}
		result = SchemaAttribute{
			DefinitionID:    definition.ID,
			Key:             definition.Key,
			Label:           input.Label,
			ValueType:       input.ValueType,
			Unit:            input.Unit,
			Required:        join.Required,
			ValidationRules: input.ValidationRules,
			Overrides:       overrides,
		}
		return nil
	})
	return result, err
}

// UpdateDraftSchemaAttribute edits the effective fields of one draft attribute.
// The base definition is not changed; differences live in the draft overrides.
func (repository *Repository) UpdateDraftSchemaAttribute(
	ctx context.Context,
	businessID, categoryID, versionID, definitionID uuid.UUID,
	input SchemaAttributeInput,
) (SchemaAttribute, error) {
	var result SchemaAttribute
	err := repository.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := lockOwnedCategory(tx, businessID, categoryID); err != nil {
			return err
		}
		_, categoryVersion, err := loadDraftForUpdate(tx, businessID, categoryID, versionID)
		if err != nil {
			return err
		}
		var join models.CategorySchemaAttribute
		if err := tx.Where(
			"schema_version_id = ? AND category_id = ? AND definition_id = ?",
			categoryVersion.ID, categoryID, definitionID,
		).First(&join).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return apperrors.NotFound(fmt.Errorf("attribute not found in this draft schema"))
			}
			return fmt.Errorf("find draft attribute: %w", err)
		}
		var definition models.CategoryAttributeDefinition
		if err := tx.Where("id = ? AND category_id = ?", definitionID, categoryID).First(&definition).Error; err != nil {
			return fmt.Errorf("find category attribute definition: %w", err)
		}
		overrides := buildOverrides(
			input.Label, input.ValueType, input.Unit, input.ValidationRules,
			definition.Label, definition.ValueType, definition.Unit, definition.ValidationRules,
		)
		if err := tx.Model(&models.CategorySchemaAttribute{}).
			Where("schema_version_id = ? AND category_id = ? AND definition_id = ?", categoryVersion.ID, categoryID, definitionID).
			Updates(map[string]any{"required": input.Required, "overrides": overrides}).Error; err != nil {
			return fmt.Errorf("update draft attribute: %w", err)
		}
		result = SchemaAttribute{
			DefinitionID:    definition.ID,
			Key:             definition.Key,
			Label:           input.Label,
			ValueType:       input.ValueType,
			Unit:            input.Unit,
			Required:        input.Required,
			ValidationRules: input.ValidationRules,
			Overrides:       overrides,
		}
		return nil
	})
	return result, err
}

// DeleteDraftSchemaAttribute removes an attribute from a draft. The definition
// is removed only when no schema version still references it.
func (repository *Repository) DeleteDraftSchemaAttribute(
	ctx context.Context,
	businessID, categoryID, versionID, definitionID uuid.UUID,
) error {
	return repository.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := lockOwnedCategory(tx, businessID, categoryID); err != nil {
			return err
		}
		_, categoryVersion, err := loadDraftForUpdate(tx, businessID, categoryID, versionID)
		if err != nil {
			return err
		}
		result := tx.Where(
			"schema_version_id = ? AND category_id = ? AND definition_id = ?",
			categoryVersion.ID, categoryID, definitionID,
		).Delete(&models.CategorySchemaAttribute{})
		if result.Error != nil {
			return fmt.Errorf("remove draft attribute: %w", result.Error)
		}
		if result.RowsAffected == 0 {
			return apperrors.NotFound(fmt.Errorf("attribute not found in this draft schema"))
		}
		var remaining int64
		if err := tx.Model(&models.CategorySchemaAttribute{}).
			Where("definition_id = ?", definitionID).
			Count(&remaining).Error; err != nil {
			return fmt.Errorf("count attribute references: %w", err)
		}
		if remaining == 0 {
			if err := tx.Where("id = ? AND category_id = ?", definitionID, categoryID).
				Delete(&models.CategoryAttributeDefinition{}).Error; err != nil {
				return fmt.Errorf("delete unused attribute definition: %w", err)
			}
		}
		return nil
	})
}

// PublishSchemaVersion validates and publishes a draft in one transaction.
// Other published versions for this business and category are retired so the
// newly published version becomes current. Products pinned to older versions
// are not changed.
func (repository *Repository) PublishSchemaVersion(
	ctx context.Context,
	businessID, categoryID, versionID uuid.UUID,
	validate func([]SchemaAttribute) error,
) error {
	return repository.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := lockOwnedCategory(tx, businessID, categoryID); err != nil {
			return err
		}
		version, categoryVersion, err := loadDraftForUpdate(tx, businessID, categoryID, versionID)
		if err != nil {
			return err
		}
		attributes, err := loadVersionAttributes(tx, version)
		if err != nil {
			return err
		}
		if validate != nil {
			if err := validate(attributes); err != nil {
				return apperrors.Invalid(err)
			}
		}
		now := time.Now().UTC()
		if err := tx.Model(&models.BusinessSchemaVersion{}).
			Where("business_id = ? AND category_id = ? AND status = ? AND id <> ?", businessID, categoryID, "published", version.ID).
			Update("status", "retired").Error; err != nil {
			return fmt.Errorf("retire previous business schema versions: %w", err)
		}
		if err := tx.Model(&models.CategoryAttributeSchemaVersion{}).
			Where("category_id = ? AND status = ? AND id <> ?", categoryID, "published", categoryVersion.ID).
			Update("status", "retired").Error; err != nil {
			return fmt.Errorf("retire previous category schema versions: %w", err)
		}
		if err := tx.Model(&models.CategoryAttributeSchemaVersion{}).
			Where("id = ?", categoryVersion.ID).
			Updates(map[string]any{"status": "published", "published_at": now}).Error; err != nil {
			return fmt.Errorf("publish category schema version: %w", err)
		}
		if err := tx.Model(&models.BusinessSchemaVersion{}).
			Where("id = ?", version.ID).
			Updates(map[string]any{"status": "published", "published_at": now}).Error; err != nil {
			return fmt.Errorf("publish business schema version: %w", err)
		}
		return nil
	})
}

// RetireSchemaVersion marks a published version as retired. Existing products
// remain valid because validation accepts both published and retired versions.
func (repository *Repository) RetireSchemaVersion(
	ctx context.Context,
	businessID, categoryID, versionID uuid.UUID,
) error {
	return repository.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := lockOwnedCategory(tx, businessID, categoryID); err != nil {
			return err
		}
		var version models.BusinessSchemaVersion
		err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("id = ? AND business_id = ? AND category_id = ?", versionID, businessID, categoryID).
			First(&version).Error
		if err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return apperrors.NotFound(fmt.Errorf("schema version not found"))
			}
			return fmt.Errorf("find schema version: %w", err)
		}
		if version.Status != "published" {
			return schemaConflict("only published schema versions can be retired")
		}
		if err := tx.Model(&models.BusinessSchemaVersion{}).
			Where("id = ?", version.ID).
			Update("status", "retired").Error; err != nil {
			return fmt.Errorf("retire business schema version: %w", err)
		}
		if err := tx.Model(&models.CategoryAttributeSchemaVersion{}).
			Where("id = ?", version.CategorySchemaVersionID).
			Update("status", "retired").Error; err != nil {
			return fmt.Errorf("retire category schema version: %w", err)
		}
		return nil
	})
}

// ProductsForSchemaMigration returns products in the category that do not
// already use the target schema version.
func (repository *Repository) ProductsForSchemaMigration(
	ctx context.Context,
	businessID, categoryID uuid.UUID,
	sourceVersionID *uuid.UUID,
	targetVersionID uuid.UUID,
) ([]models.Product, error) {
	var products []models.Product
	query := repository.db.WithContext(ctx).
		Select("id, business_id, category_id, schema_version_id, title, attributes, updated_at").
		Where("business_id = ? AND category_id = ? AND schema_version_id <> ?", businessID, categoryID, targetVersionID)
	if sourceVersionID != nil {
		query = query.Where("schema_version_id = ?", *sourceVersionID)
	}
	if err := query.Order("title ASC, id ASC").Find(&products).Error; err != nil {
		return nil, fmt.Errorf("list products for schema migration: %w", err)
	}
	return products, nil
}

// CommitSchemaMigration updates products in one transaction and writes
// provenance for each changed product.
func (repository *Repository) CommitSchemaMigration(
	ctx context.Context,
	businessID, categoryID, targetVersionID, actorUserID uuid.UUID,
	changes []SchemaMigrationChange,
) (int, error) {
	if len(changes) == 0 {
		return 0, nil
	}
	err := repository.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := lockOwnedCategory(tx, businessID, categoryID); err != nil {
			return err
		}
		for _, change := range changes {
			var current models.Product
			err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
				Where("business_id = ? AND category_id = ? AND id = ?", businessID, categoryID, change.ProductID).
				First(&current).Error
			if err != nil {
				if errors.Is(err, gorm.ErrRecordNotFound) {
					return schemaConflict("a product changed during migration; preview the migration again")
				}
				return fmt.Errorf("load product for schema migration: %w", err)
			}
			if current.SchemaVersionID != change.ExpectedSchemaVersionID ||
				canonicalJSONString(current.Attributes) != canonicalJSONString(change.ExpectedAttributes) {
				return schemaConflict("a product changed during migration; preview the migration again")
			}
			attributesChanged := canonicalJSONString(change.NewAttributes) != canonicalJSONString(current.Attributes)
			updates := map[string]any{
				"schema_version_id": change.NewSchemaVersionID,
				"updated_at":        time.Now().UTC(),
			}
			if attributesChanged {
				updates["attributes"] = change.NewAttributes
			}
			if err := tx.Model(&models.Product{}).
				Where("business_id = ? AND id = ?", businessID, current.ID).
				Updates(updates).Error; err != nil {
				return fmt.Errorf("update product schema version: %w", err)
			}
			actor := actorUserID
			provenance := []models.ProductDataProvenance{{
				ProductID:     &current.ID,
				FieldKey:      "schema_version_id",
				Source:        "schema_migration",
				PreviousValue: jsonValue(current.SchemaVersionID.String()),
				NewValue:      jsonValue(change.NewSchemaVersionID.String()),
				ReviewStatus:  "not_required",
				ActorUserID:   &actor,
			}}
			if attributesChanged {
				provenance = append(provenance, models.ProductDataProvenance{
					ProductID:     &current.ID,
					FieldKey:      "attributes",
					Source:        "schema_migration",
					PreviousValue: current.Attributes,
					NewValue:      change.NewAttributes,
					ReviewStatus:  "not_required",
					ActorUserID:   &actor,
				})
			}
			if err := tx.Create(&provenance).Error; err != nil {
				return fmt.Errorf("record schema migration provenance: %w", err)
			}
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return len(changes), nil
}

func lockOwnedCategory(tx *gorm.DB, businessID, categoryID uuid.UUID) error {
	var category models.Category
	err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("id = ? AND business_id = ?", categoryID, businessID).
		First(&category).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return apperrors.NotFound(fmt.Errorf("business-owned category not found"))
		}
		return fmt.Errorf("lock category: %w", err)
	}
	return nil
}

func loadDraftForUpdate(
	tx *gorm.DB,
	businessID, categoryID, versionID uuid.UUID,
) (models.BusinessSchemaVersion, models.CategoryAttributeSchemaVersion, error) {
	var version models.BusinessSchemaVersion
	err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("id = ? AND business_id = ? AND category_id = ?", versionID, businessID, categoryID).
		First(&version).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return version, models.CategoryAttributeSchemaVersion{}, apperrors.NotFound(fmt.Errorf("schema version not found"))
		}
		return version, models.CategoryAttributeSchemaVersion{}, fmt.Errorf("find schema version: %w", err)
	}
	if version.Status != "draft" {
		return version, models.CategoryAttributeSchemaVersion{}, schemaConflict("only draft schema versions can be edited or published")
	}
	var categoryVersion models.CategoryAttributeSchemaVersion
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("id = ?", version.CategorySchemaVersionID).
		First(&categoryVersion).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return version, categoryVersion, apperrors.NotFound(fmt.Errorf("category schema version not found"))
		}
		return version, categoryVersion, fmt.Errorf("find category schema version: %w", err)
	}
	if categoryVersion.Status != "draft" {
		return version, categoryVersion, schemaConflict("category schema version is not a draft")
	}
	return version, categoryVersion, nil
}

func loadVersionAttributes(db *gorm.DB, version models.BusinessSchemaVersion) ([]SchemaAttribute, error) {
	type attributeRow struct {
		DefinitionID    uuid.UUID
		Key             string
		Label           string
		ValueType       string
		Unit            string
		ValidationRules models.JSONB
		Required        bool
		Overrides       models.JSONB
	}
	var categoryRows []attributeRow
	if err := db.Table("category_schema_attributes AS csa").
		Select(`d.id AS definition_id, d.key, d.label, d.value_type, d.unit,
			d.validation_rules, csa.required, csa.overrides`).
		Joins("JOIN category_attribute_definitions AS d ON d.id = csa.definition_id").
		Where("csa.schema_version_id = ?", version.CategorySchemaVersionID).
		Order("d.key ASC").
		Scan(&categoryRows).Error; err != nil {
		return nil, fmt.Errorf("load category schema attributes: %w", err)
	}
	var businessRows []attributeRow
	if err := db.Table("business_schema_attributes AS bsa").
		Select(`d.id AS definition_id, d.key, d.label, d.value_type, d.unit,
			d.validation_rules, bsa.required, bsa.overrides`).
		Joins("JOIN business_attribute_definitions AS d ON d.id = bsa.definition_id").
		Where("bsa.schema_version_id = ?", version.ID).
		Order("d.key ASC").
		Scan(&businessRows).Error; err != nil {
		return nil, fmt.Errorf("load business schema attributes: %w", err)
	}
	attributes := make([]SchemaAttribute, 0, len(categoryRows)+len(businessRows))
	for _, row := range append(categoryRows, businessRows...) {
		attribute := SchemaAttribute{
			DefinitionID:    row.DefinitionID,
			Key:             row.Key,
			Label:           row.Label,
			ValueType:       row.ValueType,
			Unit:            row.Unit,
			Required:        row.Required,
			ValidationRules: defaultJSONObject(row.ValidationRules),
			Overrides:       defaultJSONObject(row.Overrides),
		}
		applyAttributeOverrides(&attribute)
		attributes = append(attributes, attribute)
	}
	return attributes, nil
}

func applyAttributeOverrides(attribute *SchemaAttribute) {
	if len(bytes.TrimSpace(attribute.Overrides)) == 0 || string(bytes.TrimSpace(attribute.Overrides)) == "{}" {
		return
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(attribute.Overrides, &fields); err != nil {
		return
	}
	if raw, ok := fields["label"]; ok {
		_ = json.Unmarshal(raw, &attribute.Label)
	}
	if raw, ok := fields["value_type"]; ok {
		_ = json.Unmarshal(raw, &attribute.ValueType)
	}
	if raw, ok := fields["unit"]; ok {
		_ = json.Unmarshal(raw, &attribute.Unit)
	}
	if raw, ok := fields["validation_rules"]; ok {
		attribute.ValidationRules = defaultJSONObject(models.JSONB(raw))
	}
	if raw, ok := fields["required"]; ok {
		_ = json.Unmarshal(raw, &attribute.Required)
	}
}

func buildOverrides(
	label, valueType, unit string,
	validationRules models.JSONB,
	baseLabel, baseValueType, baseUnit string,
	baseValidationRules models.JSONB,
) models.JSONB {
	overrides := map[string]any{}
	if label != baseLabel {
		overrides["label"] = label
	}
	if valueType != baseValueType {
		overrides["value_type"] = valueType
	}
	if unit != baseUnit {
		overrides["unit"] = unit
	}
	validationRules = defaultJSONObject(validationRules)
	baseValidationRules = defaultJSONObject(baseValidationRules)
	if canonicalJSONString(validationRules) != canonicalJSONString(baseValidationRules) {
		overrides["validation_rules"] = json.RawMessage(validationRules)
	}
	if len(overrides) == 0 {
		return models.JSONB(`{}`)
	}
	encoded, err := json.Marshal(overrides)
	if err != nil {
		return models.JSONB(`{}`)
	}
	return models.JSONB(encoded)
}

func defaultJSONObject(data models.JSONB) models.JSONB {
	if len(bytes.TrimSpace(data)) == 0 || string(bytes.TrimSpace(data)) == "null" {
		return models.JSONB(`{}`)
	}
	return data
}

func canonicalJSONString(data models.JSONB) string {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || string(trimmed) == "null" {
		return "{}"
	}
	var value any
	if err := json.Unmarshal(trimmed, &value); err != nil {
		return string(trimmed)
	}
	encoded, err := json.Marshal(value)
	if err != nil {
		return string(trimmed)
	}
	return string(encoded)
}

func schemaConflict(message string) error {
	return apperrors.WithCode(apperrors.Conflict(fmt.Errorf("%s", message)), "schema_version_conflict", message)
}
