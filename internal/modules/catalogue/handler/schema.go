package handler

import (
	"bytes"
	"fmt"
	"strings"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"

	"github.com/kuipid01/bizup/internal/database/models"
	"github.com/kuipid01/bizup/internal/modules/catalogue/service"
	apperrors "github.com/kuipid01/bizup/internal/platform/errors"
)

type schemaAttributeRequest struct {
	Key             string       `json:"key"`
	Label           string       `json:"label"`
	ValueType       string       `json:"value_type"`
	Unit            string       `json:"unit"`
	Required        bool         `json:"required"`
	ValidationRules models.JSONB `json:"validation_rules"`
}

type schemaAttributePatchRequest struct {
	Key             *string       `json:"key"`
	Label           *string       `json:"label"`
	ValueType       *string       `json:"value_type"`
	Unit            *string       `json:"unit"`
	Required        *bool         `json:"required"`
	ValidationRules *models.JSONB `json:"validation_rules"`
}

// ListCategorySchemas lists schema versions for one visible category.
func (handler *Handler) ListCategorySchemas(c fiber.Ctx) error {
	businessID, categoryID, err := handler.categoryIDs(c)
	if err != nil {
		return err
	}
	versions, err := handler.catalogue.ListSchemaVersions(c.Context(), businessID, categoryID)
	if err != nil {
		return err
	}
	return c.JSON(fiber.Map{"items": versions})
}

func (handler *Handler) schemaVersionIDs(c fiber.Ctx) (uuid.UUID, uuid.UUID, uuid.UUID, error) {
	businessID, categoryID, err := handler.categoryIDs(c)
	if err != nil {
		return uuid.Nil, uuid.Nil, uuid.Nil, err
	}
	versionID, err := uuid.Parse(c.Params("versionID"))
	if err != nil {
		return uuid.Nil, uuid.Nil, uuid.Nil, apperrors.NotFound(fmt.Errorf("invalid schema version id"))
	}
	return businessID, categoryID, versionID, nil
}

// GetCategorySchema returns one schema version with its effective attributes.
func (handler *Handler) GetCategorySchema(c fiber.Ctx) error {
	businessID, categoryID, versionID, err := handler.schemaVersionIDs(c)
	if err != nil {
		return err
	}
	version, err := handler.catalogue.GetSchemaVersion(c.Context(), businessID, categoryID, versionID)
	if err != nil {
		return err
	}
	return c.JSON(version)
}

// CreateCategorySchema creates a draft schema version from an existing version
// or from the latest version when no source is supplied.
func (handler *Handler) CreateCategorySchema(c fiber.Ctx) error {
	businessID, categoryID, err := handler.categoryIDs(c)
	if err != nil {
		return err
	}
	var request struct {
		SourceVersionID *string `json:"source_version_id"`
	}
	if len(bytes.TrimSpace(c.Body())) > 0 {
		if err := c.Bind().JSON(&request); err != nil {
			return apperrors.Invalid(fmt.Errorf("invalid JSON request"))
		}
	}
	var sourceVersionID *uuid.UUID
	if request.SourceVersionID != nil && strings.TrimSpace(*request.SourceVersionID) != "" {
		parsed, parseErr := uuid.Parse(strings.TrimSpace(*request.SourceVersionID))
		if parseErr != nil {
			return apperrors.Invalid(fmt.Errorf("source_version_id must be a UUID"))
		}
		sourceVersionID = &parsed
	}
	version, err := handler.catalogue.CreateDraftSchemaVersion(c.Context(), businessID, categoryID, sourceVersionID)
	if err != nil {
		return err
	}
	return c.Status(fiber.StatusCreated).JSON(version)
}

// AddCategorySchemaAttribute adds one attribute to a draft schema version.
func (handler *Handler) AddCategorySchemaAttribute(c fiber.Ctx) error {
	businessID, categoryID, versionID, err := handler.schemaVersionIDs(c)
	if err != nil {
		return err
	}
	var request schemaAttributeRequest
	if err := c.Bind().JSON(&request); err != nil {
		return apperrors.Invalid(fmt.Errorf("invalid JSON request"))
	}
	attribute, err := handler.catalogue.AddSchemaAttribute(c.Context(), businessID, categoryID, versionID, service.AttributeInput{
		Key:             request.Key,
		Label:           request.Label,
		ValueType:       request.ValueType,
		Required:        request.Required,
		Unit:            request.Unit,
		ValidationRules: request.ValidationRules,
	})
	if err != nil {
		return err
	}
	return c.Status(fiber.StatusCreated).JSON(attribute)
}

// UpdateCategorySchemaAttribute edits one attribute in a draft schema version.
func (handler *Handler) UpdateCategorySchemaAttribute(c fiber.Ctx) error {
	businessID, categoryID, versionID, err := handler.schemaVersionIDs(c)
	if err != nil {
		return err
	}
	definitionID, err := uuid.Parse(c.Params("attributeID"))
	if err != nil {
		return apperrors.NotFound(fmt.Errorf("invalid attribute id"))
	}
	var request schemaAttributePatchRequest
	if err := c.Bind().JSON(&request); err != nil {
		return apperrors.Invalid(fmt.Errorf("invalid JSON request"))
	}
	attribute, err := handler.catalogue.UpdateSchemaAttribute(
		c.Context(), businessID, categoryID, versionID, definitionID,
		service.AttributePatch{
			Key:             request.Key,
			Label:           request.Label,
			ValueType:       request.ValueType,
			Unit:            request.Unit,
			ValidationRules: request.ValidationRules,
			Required:        request.Required,
		},
	)
	if err != nil {
		return err
	}
	return c.JSON(attribute)
}

// DeleteCategorySchemaAttribute removes one attribute from a draft version.
func (handler *Handler) DeleteCategorySchemaAttribute(c fiber.Ctx) error {
	businessID, categoryID, versionID, err := handler.schemaVersionIDs(c)
	if err != nil {
		return err
	}
	definitionID, err := uuid.Parse(c.Params("attributeID"))
	if err != nil {
		return apperrors.NotFound(fmt.Errorf("invalid attribute id"))
	}
	if err := handler.catalogue.DeleteSchemaAttribute(c.Context(), businessID, categoryID, versionID, definitionID); err != nil {
		return err
	}
	return c.SendStatus(fiber.StatusNoContent)
}

// PublishCategorySchema validates and publishes a draft schema version.
func (handler *Handler) PublishCategorySchema(c fiber.Ctx) error {
	businessID, categoryID, versionID, err := handler.schemaVersionIDs(c)
	if err != nil {
		return err
	}
	version, err := handler.catalogue.PublishSchemaVersion(c.Context(), businessID, categoryID, versionID)
	if err != nil {
		return err
	}
	return c.JSON(version)
}

// RetireCategorySchema retires a published schema version.
func (handler *Handler) RetireCategorySchema(c fiber.Ctx) error {
	businessID, categoryID, versionID, err := handler.schemaVersionIDs(c)
	if err != nil {
		return err
	}
	version, err := handler.catalogue.RetireSchemaVersion(c.Context(), businessID, categoryID, versionID)
	if err != nil {
		return err
	}
	return c.JSON(version)
}

// CompareCategorySchemas reports the differences between two schema versions.
func (handler *Handler) CompareCategorySchemas(c fiber.Ctx) error {
	businessID, categoryID, err := handler.categoryIDs(c)
	if err != nil {
		return err
	}
	fromID, err := uuid.Parse(strings.TrimSpace(c.Query("from")))
	if err != nil {
		return apperrors.Invalid(fmt.Errorf("from query parameter must be a schema version UUID"))
	}
	toID, err := uuid.Parse(strings.TrimSpace(c.Query("to")))
	if err != nil {
		return apperrors.Invalid(fmt.Errorf("to query parameter must be a schema version UUID"))
	}
	comparison, err := handler.catalogue.CompareSchemaVersions(c.Context(), businessID, categoryID, fromID, toID)
	if err != nil {
		return err
	}
	return c.JSON(comparison)
}

// PreviewProductSchemaMigration reports products affected by a schema migration
// without changing any product record.
func (handler *Handler) PreviewProductSchemaMigration(c fiber.Ctx) error {
	businessID, ok := c.Locals("business_id").(uuid.UUID)
	if !ok {
		return apperrors.Unauthenticated(nil)
	}
	var request struct {
		CategoryID            string  `json:"category_id"`
		TargetSchemaVersionID string  `json:"target_schema_version_id"`
		SourceSchemaVersionID *string `json:"source_schema_version_id"`
	}
	if err := c.Bind().JSON(&request); err != nil {
		return apperrors.Invalid(fmt.Errorf("invalid JSON request"))
	}
	categoryID, err := uuid.Parse(strings.TrimSpace(request.CategoryID))
	if err != nil {
		return apperrors.Invalid(fmt.Errorf("category_id must be a UUID"))
	}
	targetVersionID, err := uuid.Parse(strings.TrimSpace(request.TargetSchemaVersionID))
	if err != nil {
		return apperrors.Invalid(fmt.Errorf("target_schema_version_id must be a UUID"))
	}
	var sourceVersionID *uuid.UUID
	if request.SourceSchemaVersionID != nil && strings.TrimSpace(*request.SourceSchemaVersionID) != "" {
		parsed, parseErr := uuid.Parse(strings.TrimSpace(*request.SourceSchemaVersionID))
		if parseErr != nil {
			return apperrors.Invalid(fmt.Errorf("source_schema_version_id must be a UUID"))
		}
		sourceVersionID = &parsed
	}
	preview, err := handler.catalogue.PreviewSchemaMigration(c.Context(), businessID, categoryID, targetVersionID, sourceVersionID)
	if err != nil {
		return err
	}
	return c.JSON(preview)
}

// CommitProductSchemaMigration applies an explicitly confirmed migration to
// the selected products.
func (handler *Handler) CommitProductSchemaMigration(c fiber.Ctx) error {
	businessID, ok := c.Locals("business_id").(uuid.UUID)
	if !ok {
		return apperrors.Unauthenticated(nil)
	}
	userID, ok := c.Locals("user_id").(uuid.UUID)
	if !ok {
		return apperrors.Unauthenticated(nil)
	}
	var request struct {
		CategoryID               string                          `json:"category_id"`
		TargetSchemaVersionID     string                          `json:"target_schema_version_id"`
		ProductIDs               []string                        `json:"product_ids"`
		Confirm                  bool                            `json:"confirm"`
		AttributeRenames         map[string]string               `json:"attribute_renames"`
		AttributeValues          map[string]models.JSONB         `json:"attribute_values"`
		MissingAttributeValues   map[string]models.JSONB         `json:"missing_attribute_values"`
		SuppliedAttributeValues  map[string]models.JSONB         `json:"supplied_attribute_values"`
		AttributeValuesByProduct map[string]models.JSONB         `json:"attribute_values_by_product"`
	}
	if err := c.Bind().JSON(&request); err != nil {
		return apperrors.Invalid(fmt.Errorf("invalid JSON request"))
	}
	categoryID, err := uuid.Parse(strings.TrimSpace(request.CategoryID))
	if err != nil {
		return apperrors.Invalid(fmt.Errorf("category_id must be a UUID"))
	}
	targetVersionID, err := uuid.Parse(strings.TrimSpace(request.TargetSchemaVersionID))
	if err != nil {
		return apperrors.Invalid(fmt.Errorf("target_schema_version_id must be a UUID"))
	}
	productIDs := make([]uuid.UUID, 0, len(request.ProductIDs))
	for _, rawID := range request.ProductIDs {
		parsed, parseErr := uuid.Parse(strings.TrimSpace(rawID))
		if parseErr != nil {
			return apperrors.Invalid(fmt.Errorf("product_ids must contain UUIDs"))
		}
		productIDs = append(productIDs, parsed)
	}
	suppliedValues := make(map[uuid.UUID]models.JSONB)
	for _, source := range []map[string]models.JSONB{
		request.AttributeValues,
		request.MissingAttributeValues,
		request.SuppliedAttributeValues,
		request.AttributeValuesByProduct,
	} {
		for rawProductID, values := range source {
			parsed, parseErr := uuid.Parse(strings.TrimSpace(rawProductID))
			if parseErr != nil {
				return apperrors.Invalid(fmt.Errorf("attribute_values keys must be product UUIDs"))
			}
			suppliedValues[parsed] = values
		}
	}

	result, err := handler.catalogue.CommitSchemaMigration(c.Context(), businessID, service.SchemaMigrationCommitInput{
		CategoryID:            categoryID,
		TargetSchemaVersionID: targetVersionID,
		ProductIDs:            productIDs,
		Confirm:               request.Confirm,
		AttributeRenames:      request.AttributeRenames,
		AttributeValues:        suppliedValues,
		ActorUserID:           userID,
	})
	if err != nil {
		return err
	}
	return c.JSON(result)
}
