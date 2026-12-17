package service

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/kuipid01/bizup/internal/database/models"
	"github.com/kuipid01/bizup/internal/modules/catalogue/repository"
	apperrors "github.com/kuipid01/bizup/internal/platform/errors"
)

// AttributePatch contains optional edits for one draft attribute. A nil field is
// left unchanged.
type AttributePatch struct {
	Key             *string
	Label           *string
	ValueType       *string
	Unit            *string
	ValidationRules *models.JSONB
	Required        *bool
}

// SchemaComparison describes the attribute differences between two versions.
type SchemaComparison struct {
	From    *repository.SchemaVersion    `json:"from"`
	To      *repository.SchemaVersion    `json:"to"`
	Added   []repository.SchemaAttribute `json:"added"`
	Removed []repository.SchemaAttribute `json:"removed"`
	Changed []SchemaAttributeChange      `json:"changed"`
}

// SchemaAttributeChange is one attribute whose effective definition changed.
type SchemaAttributeChange struct {
	Key  string                     `json:"key"`
	From repository.SchemaAttribute `json:"from"`
	To   repository.SchemaAttribute `json:"to"`
}

// SchemaAttributeIssue explains why one value is not valid for a schema.
type SchemaAttributeIssue struct {
	Key     string `json:"key"`
	Message string `json:"message"`
}

// SchemaMigrationProduct is the preview result for one product.
type SchemaMigrationProduct struct {
	ProductID         uuid.UUID              `json:"product_id"`
	Title             string                 `json:"title"`
	SchemaVersionID   uuid.UUID              `json:"schema_version_id"`
	Valid             bool                   `json:"valid"`
	MissingRequired   []string               `json:"missing_required"`
	UnknownAttributes []string               `json:"unknown_attributes"`
	InvalidAttributes []SchemaAttributeIssue `json:"invalid_attributes"`
}

// SchemaMigrationPreview is a non-mutating report of products affected by a
// move to another schema version.
type SchemaMigrationPreview struct {
	CategoryID            uuid.UUID                `json:"category_id"`
	TargetSchemaVersionID uuid.UUID                `json:"target_schema_version_id"`
	TargetVersion         int                      `json:"target_version"`
	Total                 int                      `json:"total"`
	ValidCount            int                      `json:"valid_count"`
	InvalidCount          int                      `json:"invalid_count"`
	Products              []SchemaMigrationProduct `json:"products"`
}

// SchemaMigrationCommitInput is the confirmed migration request.
type SchemaMigrationCommitInput struct {
	CategoryID            uuid.UUID
	TargetSchemaVersionID uuid.UUID
	ProductIDs            []uuid.UUID
	Confirm               bool
	AttributeRenames      map[string]string
	// AttributeValues supplies explicit approved values for missing or changed
	// attributes. Keys are product IDs; values are JSON objects keyed by
	// target attribute key. These values are merged into the product before
	// validation and are never invented by the backend.
	AttributeValues               map[uuid.UUID]models.JSONB
	MissingAttributeValues        map[uuid.UUID]models.JSONB
	SuppliedAttributeValues       map[uuid.UUID]models.JSONB
	AttributeValuesByProduct     map[uuid.UUID]models.JSONB
	AttributeValuesByProductID   map[string]models.JSONB
	MissingAttributeValuesByProductID map[string]models.JSONB
	ActorUserID                  uuid.UUID
}

// SchemaMigrationCommitResult reports the committed migration.
type SchemaMigrationCommitResult struct {
	Migrated              int         `json:"migrated"`
	TargetSchemaVersionID uuid.UUID   `json:"target_schema_version_id"`
	ProductIDs            []uuid.UUID `json:"product_ids"`
}

func categoryOwnedByBusiness(category *models.Category, businessID uuid.UUID) bool {
	return category != nil && category.BusinessID != nil && *category.BusinessID == businessID
}

func (service *Service) requireOwnedCategory(
	ctx context.Context,
	businessID, categoryID uuid.UUID,
) (*models.Category, error) {
	category, err := service.repository.CategoryByID(ctx, businessID, categoryID)
	if err != nil {
		return nil, err
	}
	if !categoryOwnedByBusiness(category, businessID) {
		return nil, apperrors.WithCode(
			apperrors.Forbidden(fmt.Errorf("shared category schemas are read-only")),
			"schema_read_only",
			"Shared category schemas are read-only. Create your own category to customize attributes.",
		)
	}
	return category, nil
}

// ListSchemaVersions lists all versions for a category. Shared categories get
// one business version created from the shared category schema when needed so
// the merchant can view and use it.
func (service *Service) ListSchemaVersions(
	ctx context.Context,
	businessID, categoryID uuid.UUID,
) ([]repository.SchemaVersion, error) {
	category, err := service.repository.CategoryByID(ctx, businessID, categoryID)
	if err != nil {
		return nil, err
	}
	versions, err := service.repository.ListSchemaVersions(ctx, businessID, categoryID)
	if err != nil {
		return nil, err
	}
	owned := categoryOwnedByBusiness(category, businessID)
	if len(versions) == 0 && !owned {
		if _, err := service.repository.EnsureBusinessSchemaVersion(ctx, businessID, categoryID); err != nil {
			return nil, err
		}
		versions, err = service.repository.ListSchemaVersions(ctx, businessID, categoryID)
		if err != nil {
			return nil, err
		}
	}
	for index := range versions {
		versions[index].ReadOnly = !owned
	}
	return versions, nil
}

// GetSchemaVersion loads one version and its effective attributes.
func (service *Service) GetSchemaVersion(
	ctx context.Context,
	businessID, categoryID, versionID uuid.UUID,
) (*repository.SchemaVersion, error) {
	category, err := service.repository.CategoryByID(ctx, businessID, categoryID)
	if err != nil {
		return nil, err
	}
	version, err := service.repository.SchemaVersionDetail(ctx, businessID, categoryID, versionID)
	if err != nil {
		return nil, err
	}
	version.ReadOnly = !categoryOwnedByBusiness(category, businessID)
	return version, nil
}

// CreateDraftSchemaVersion creates an editable draft cloned from a source
// version or from the latest version.
func (service *Service) CreateDraftSchemaVersion(
	ctx context.Context,
	businessID, categoryID uuid.UUID,
	sourceVersionID *uuid.UUID,
) (*repository.SchemaVersion, error) {
	if _, err := service.requireOwnedCategory(ctx, businessID, categoryID); err != nil {
		return nil, err
	}
	versionID, err := service.repository.CreateDraftSchemaVersion(ctx, businessID, categoryID, sourceVersionID)
	if err != nil {
		return nil, err
	}
	return service.GetSchemaVersion(ctx, businessID, categoryID, versionID)
}

// AddSchemaAttribute adds one validated attribute to a draft version.
func (service *Service) AddSchemaAttribute(
	ctx context.Context,
	businessID, categoryID, versionID uuid.UUID,
	input AttributeInput,
) (repository.SchemaAttribute, error) {
	if _, err := service.requireOwnedCategory(ctx, businessID, categoryID); err != nil {
		return repository.SchemaAttribute{}, err
	}
	version, err := service.GetSchemaVersion(ctx, businessID, categoryID, versionID)
	if err != nil {
		return repository.SchemaAttribute{}, err
	}
	if version.Status != "draft" {
		return repository.SchemaAttribute{}, schemaEditError("only draft schema versions can be edited")
	}
	normalized, err := normalizeSchemaAttributeInput(input)
	if err != nil {
		return repository.SchemaAttribute{}, apperrors.Invalid(err)
	}
	return service.repository.AddDraftSchemaAttribute(ctx, businessID, categoryID, versionID, normalized)
}

// UpdateSchemaAttribute edits one attribute in a draft version.
func (service *Service) UpdateSchemaAttribute(
	ctx context.Context,
	businessID, categoryID, versionID, definitionID uuid.UUID,
	patch AttributePatch,
) (repository.SchemaAttribute, error) {
	if _, err := service.requireOwnedCategory(ctx, businessID, categoryID); err != nil {
		return repository.SchemaAttribute{}, err
	}
	version, err := service.GetSchemaVersion(ctx, businessID, categoryID, versionID)
	if err != nil {
		return repository.SchemaAttribute{}, err
	}
	if version.Status != "draft" {
		return repository.SchemaAttribute{}, schemaEditError("only draft schema versions can be edited")
	}
	var current *repository.SchemaAttribute
	for index := range version.Attributes {
		if version.Attributes[index].DefinitionID == definitionID {
			candidate := version.Attributes[index]
			current = &candidate
			break
		}
	}
	if current == nil {
		return repository.SchemaAttribute{}, apperrors.NotFound(fmt.Errorf("attribute not found in this schema version"))
	}
	if patch.Key != nil {
		key := strings.ToLower(strings.TrimSpace(*patch.Key))
		if key != current.Key {
			return repository.SchemaAttribute{}, apperrors.Invalid(fmt.Errorf("attribute key cannot be changed; remove the attribute and add a new one instead"))
		}
	}
	next := AttributeInput{
		Key:             current.Key,
		Label:           current.Label,
		ValueType:       current.ValueType,
		Unit:            current.Unit,
		Required:        current.Required,
		ValidationRules: current.ValidationRules,
	}
	if patch.Label != nil {
		next.Label = *patch.Label
	}
	if patch.ValueType != nil {
		next.ValueType = *patch.ValueType
	}
	if patch.Unit != nil {
		next.Unit = *patch.Unit
	}
	if patch.ValidationRules != nil {
		next.ValidationRules = *patch.ValidationRules
	}
	if patch.Required != nil {
		next.Required = *patch.Required
	}
	normalized, err := normalizeSchemaAttributeInput(next)
	if err != nil {
		return repository.SchemaAttribute{}, apperrors.Invalid(err)
	}
	return service.repository.UpdateDraftSchemaAttribute(ctx, businessID, categoryID, versionID, definitionID, normalized)
}

// DeleteSchemaAttribute removes one attribute from a draft version.
func (service *Service) DeleteSchemaAttribute(
	ctx context.Context,
	businessID, categoryID, versionID, definitionID uuid.UUID,
) error {
	if _, err := service.requireOwnedCategory(ctx, businessID, categoryID); err != nil {
		return err
	}
	version, err := service.GetSchemaVersion(ctx, businessID, categoryID, versionID)
	if err != nil {
		return err
	}
	if version.Status != "draft" {
		return schemaEditError("only draft schema versions can be edited")
	}
	return service.repository.DeleteDraftSchemaAttribute(ctx, businessID, categoryID, versionID, definitionID)
}

// PublishSchemaVersion validates and publishes a draft version.
func (service *Service) PublishSchemaVersion(
	ctx context.Context,
	businessID, categoryID, versionID uuid.UUID,
) (*repository.SchemaVersion, error) {
	if _, err := service.requireOwnedCategory(ctx, businessID, categoryID); err != nil {
		return nil, err
	}
	version, err := service.GetSchemaVersion(ctx, businessID, categoryID, versionID)
	if err != nil {
		return nil, err
	}
	if version.Status != "draft" {
		return nil, schemaEditError("only draft schema versions can be published")
	}
	err = service.repository.PublishSchemaVersion(ctx, businessID, categoryID, versionID, validateSchemaForPublish)
	if err != nil {
		return nil, err
	}
	return service.GetSchemaVersion(ctx, businessID, categoryID, versionID)
}

// RetireSchemaVersion retires a published version without changing products.
func (service *Service) RetireSchemaVersion(
	ctx context.Context,
	businessID, categoryID, versionID uuid.UUID,
) (*repository.SchemaVersion, error) {
	if _, err := service.requireOwnedCategory(ctx, businessID, categoryID); err != nil {
		return nil, err
	}
	if err := service.repository.RetireSchemaVersion(ctx, businessID, categoryID, versionID); err != nil {
		return nil, err
	}
	return service.GetSchemaVersion(ctx, businessID, categoryID, versionID)
}

// CompareSchemaVersions reports added, removed and changed attributes.
func (service *Service) CompareSchemaVersions(
	ctx context.Context,
	businessID, categoryID, fromVersionID, toVersionID uuid.UUID,
) (*SchemaComparison, error) {
	from, err := service.GetSchemaVersion(ctx, businessID, categoryID, fromVersionID)
	if err != nil {
		return nil, err
	}
	to, err := service.GetSchemaVersion(ctx, businessID, categoryID, toVersionID)
	if err != nil {
		return nil, err
	}
	fromByKey := make(map[string]repository.SchemaAttribute, len(from.Attributes))
	for _, attribute := range from.Attributes {
		fromByKey[attribute.Key] = attribute
	}
	toByKey := make(map[string]repository.SchemaAttribute, len(to.Attributes))
	for _, attribute := range to.Attributes {
		toByKey[attribute.Key] = attribute
	}
	comparison := &SchemaComparison{
		From:    from,
		To:      to,
		Added:   []repository.SchemaAttribute{},
		Removed: []repository.SchemaAttribute{},
		Changed: []SchemaAttributeChange{},
	}
	for key, attribute := range toByKey {
		previous, exists := fromByKey[key]
		if !exists {
			comparison.Added = append(comparison.Added, attribute)
			continue
		}
		if !schemaAttributeEqual(previous, attribute) {
			comparison.Changed = append(comparison.Changed, SchemaAttributeChange{Key: key, From: previous, To: attribute})
		}
	}
	for key, attribute := range fromByKey {
		if _, exists := toByKey[key]; !exists {
			comparison.Removed = append(comparison.Removed, attribute)
		}
	}
	sort.Slice(comparison.Added, func(i, j int) bool { return comparison.Added[i].Key < comparison.Added[j].Key })
	sort.Slice(comparison.Removed, func(i, j int) bool { return comparison.Removed[i].Key < comparison.Removed[j].Key })
	sort.Slice(comparison.Changed, func(i, j int) bool { return comparison.Changed[i].Key < comparison.Changed[j].Key })
	return comparison, nil
}

// PreviewSchemaMigration evaluates products against the target version without
// changing any data.
func (service *Service) PreviewSchemaMigration(
	ctx context.Context,
	businessID, categoryID, targetVersionID uuid.UUID,
	sourceVersionID *uuid.UUID,
) (*SchemaMigrationPreview, error) {
	if _, err := service.requireOwnedCategory(ctx, businessID, categoryID); err != nil {
		return nil, err
	}
	target, err := service.GetSchemaVersion(ctx, businessID, categoryID, targetVersionID)
	if err != nil {
		return nil, err
	}
	if target.Status != "published" {
		return nil, apperrors.Invalid(fmt.Errorf("target schema version must be published"))
	}
	products, err := service.repository.ProductsForSchemaMigration(ctx, businessID, categoryID, sourceVersionID, targetVersionID)
	if err != nil {
		return nil, err
	}
	preview := &SchemaMigrationPreview{
		CategoryID:            categoryID,
		TargetSchemaVersionID: targetVersionID,
		TargetVersion:         target.Version,
		Total:                 len(products),
		Products:              make([]SchemaMigrationProduct, 0, len(products)),
	}
	for _, product := range products {
		missing, unknown, invalid := evaluateProductAttributes(product.Attributes, target.Attributes)
		item := SchemaMigrationProduct{
			ProductID:         product.ID,
			Title:             product.Title,
			SchemaVersionID:   product.SchemaVersionID,
			Valid:             len(missing) == 0 && len(unknown) == 0 && len(invalid) == 0,
			MissingRequired:   missing,
			UnknownAttributes: unknown,
			InvalidAttributes: invalid,
		}
		if item.Valid {
			preview.ValidCount++
		} else {
			preview.InvalidCount++
		}
		preview.Products = append(preview.Products, item)
	}
	return preview, nil
}

// CommitSchemaMigration validates every selected product and writes the
// schema_version_id changes atomically. It never invents or silently deletes
// attribute values. Explicit attribute_renames are applied before validation.
func (service *Service) CommitSchemaMigration(
	ctx context.Context,
	businessID uuid.UUID,
	input SchemaMigrationCommitInput,
) (*SchemaMigrationCommitResult, error) {
	if !input.Confirm {
		return nil, apperrors.Invalid(fmt.Errorf("explicit confirmation is required before migrating products"))
	}
	if input.ActorUserID == uuid.Nil {
		return nil, apperrors.Unauthenticated(nil)
	}
	if _, err := service.requireOwnedCategory(ctx, businessID, input.CategoryID); err != nil {
		return nil, err
	}
	target, err := service.GetSchemaVersion(ctx, businessID, input.CategoryID, input.TargetSchemaVersionID)
	if err != nil {
		return nil, err
	}
	if target.Status != "published" {
		return nil, apperrors.Invalid(fmt.Errorf("target schema version must be published"))
	}
	suppliedValues := make(map[uuid.UUID]models.JSONB)
	for _, source := range []map[uuid.UUID]models.JSONB{
		input.AttributeValues,
		input.MissingAttributeValues,
		input.SuppliedAttributeValues,
		input.AttributeValuesByProduct,
	} {
		for productID, values := range source {
			suppliedValues[productID] = values
		}
	}
	for _, source := range []map[string]models.JSONB{
		input.AttributeValuesByProductID,
		input.MissingAttributeValuesByProductID,
	} {
		for rawProductID, values := range source {
			productID, parseErr := uuid.Parse(strings.TrimSpace(rawProductID))
			if parseErr != nil {
				return nil, apperrors.Invalid(fmt.Errorf("attribute_values keys must be product UUIDs"))
			}
			suppliedValues[productID] = values
		}
	}

	renames := make(map[string]string, len(input.AttributeRenames))
	if len(input.AttributeRenames) > 0 {
		targetKeys := make(map[string]bool, len(target.Attributes))
		for _, attribute := range target.Attributes {
			targetKeys[attribute.Key] = true
		}
		usedTargets := make(map[string]string, len(input.AttributeRenames))
		for rawOld, rawNew := range input.AttributeRenames {
			oldKey := strings.ToLower(strings.TrimSpace(rawOld))
			newKey := strings.ToLower(strings.TrimSpace(rawNew))
			if !validKey(oldKey) || !validKey(newKey) {
				return nil, apperrors.Invalid(fmt.Errorf("attribute_renames must use valid attribute keys"))
			}
			if oldKey == newKey {
				return nil, apperrors.Invalid(fmt.Errorf("attribute rename for %q must change the key", oldKey))
			}
			if !targetKeys[newKey] {
				return nil, apperrors.Invalid(fmt.Errorf("renamed attribute %q is not defined by the target schema", newKey))
			}
			if previous, exists := usedTargets[newKey]; exists {
				return nil, apperrors.Invalid(fmt.Errorf("attributes %q and %q cannot both be renamed to %q", previous, oldKey, newKey))
			}
			usedTargets[newKey] = oldKey
			renames[oldKey] = newKey
		}
	}

	products, err := service.repository.ProductsForSchemaMigration(ctx, businessID, input.CategoryID, nil, input.TargetSchemaVersionID)
	if err != nil {
		return nil, err
	}
	if len(input.ProductIDs) > 0 {
		wanted := make(map[uuid.UUID]bool, len(input.ProductIDs))
		for _, productID := range input.ProductIDs {
			if productID == uuid.Nil {
				return nil, apperrors.Invalid(fmt.Errorf("product_ids must contain product UUIDs"))
			}
			wanted[productID] = true
		}
		filtered := make([]models.Product, 0, len(wanted))
		found := make(map[uuid.UUID]bool, len(wanted))
		for _, product := range products {
			if wanted[product.ID] {
				filtered = append(filtered, product)
				found[product.ID] = true
			}
		}
		for productID := range wanted {
			if !found[productID] {
				return nil, apperrors.Invalid(fmt.Errorf("product %s is not eligible for migration to this schema version", productID))
			}
		}
		products = filtered
	}

	eligibleProducts := make(map[uuid.UUID]bool, len(products))
	for _, product := range products {
		eligibleProducts[product.ID] = true
	}
	for productID := range suppliedValues {
		if !eligibleProducts[productID] {
			return nil, apperrors.Invalid(fmt.Errorf("attribute_values for product %s is not eligible for this migration", productID))
		}
	}

	problems := make([]string, 0, 4)
	changes := make([]repository.SchemaMigrationChange, 0, len(products))
	productIDs := make([]uuid.UUID, 0, len(products))
	for _, product := range products {
		attributes, err := renamedAttributes(product.Attributes, renames)
		if err != nil {
			problems = append(problems, fmt.Sprintf("product %s (%s): %s", product.ID, product.Title, err.Error()))
			continue
		}
		if supplied, ok := suppliedValues[product.ID]; ok {
			merged, mergeErr := mergeMigrationAttributeValues(attributes, supplied)
			if mergeErr != nil {
				problems = append(problems, fmt.Sprintf("product %s (%s): %s", product.ID, product.Title, mergeErr.Error()))
				continue
			}
			attributes = merged
		}
		missing, unknown, invalid := evaluateProductAttributes(attributes, target.Attributes)
		if len(missing) > 0 || len(unknown) > 0 || len(invalid) > 0 {
			problems = append(problems, formatMigrationProblems(product, missing, unknown, invalid))
			continue
		}
		changes = append(changes, repository.SchemaMigrationChange{
			ProductID:               product.ID,
			ExpectedSchemaVersionID: product.SchemaVersionID,
			ExpectedAttributes:      defaultObject(product.Attributes),
			NewSchemaVersionID:      target.ID,
			NewAttributes:           attributes,
		})
		productIDs = append(productIDs, product.ID)
	}
	if len(problems) > 0 {
		details := problems
		if len(details) > 5 {
			details = details[:5]
		}
		return nil, apperrors.Invalid(fmt.Errorf(
			"migration needs attention before it can continue (%d product(s)): %s",
			len(problems), strings.Join(details, "; "),
		))
	}
	migrated, err := service.repository.CommitSchemaMigration(
		ctx, businessID, input.CategoryID, input.TargetSchemaVersionID, input.ActorUserID, changes,
	)
	if err != nil {
		return nil, err
	}
	return &SchemaMigrationCommitResult{
		Migrated:              migrated,
		TargetSchemaVersionID: target.ID,
		ProductIDs:            productIDs,
	}, nil
}

func normalizeSchemaAttributeInput(input AttributeInput) (repository.SchemaAttributeInput, error) {
	input.Key = strings.ToLower(strings.TrimSpace(input.Key))
	input.Label = strings.TrimSpace(input.Label)
	input.ValueType = strings.ToLower(strings.TrimSpace(input.ValueType))
	input.Unit = strings.TrimSpace(input.Unit)
	if !validKey(input.Key) {
		return repository.SchemaAttributeInput{}, fmt.Errorf("attribute key must start with a letter and use lowercase letters, numbers, underscores or hyphens")
	}
	if input.Label == "" || utf8.RuneCountInString(input.Label) > 200 {
		return repository.SchemaAttributeInput{}, fmt.Errorf("attribute label must contain 1 to 200 characters")
	}
	if !validAttributeType(input.ValueType) {
		return repository.SchemaAttributeInput{}, fmt.Errorf("value_type must be string, number, integer, boolean, date, enum, array or object")
	}
	if len(input.Unit) > 50 {
		return repository.SchemaAttributeInput{}, fmt.Errorf("unit must not exceed 50 characters")
	}
	rules, err := normalizeValidationRules(input.ValueType, input.ValidationRules)
	if err != nil {
		return repository.SchemaAttributeInput{}, err
	}
	return repository.SchemaAttributeInput{
		Key:             input.Key,
		Label:           input.Label,
		ValueType:       input.ValueType,
		Unit:            input.Unit,
		ValidationRules: rules,
		Required:        input.Required,
	}, nil
}

func normalizeValidationRules(valueType string, data models.JSONB) (models.JSONB, error) {
	if len(bytes.TrimSpace(data)) == 0 {
		data = models.JSONB(`{}`)
	}
	var rules map[string]any
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	if err := decoder.Decode(&rules); err != nil || rules == nil {
		return nil, fmt.Errorf("validation_rules must be a JSON object")
	}
	var trailing any
	if err := decoder.Decode(&trailing); err != io.EOF {
		return nil, fmt.Errorf("validation_rules must contain one JSON object")
	}
	allowed := map[string]bool{
		"enum": true, "pattern": true, "min": true, "max": true,
		"min_length": true, "max_length": true,
	}
	for key := range rules {
		if !allowed[key] {
			return nil, fmt.Errorf("validation rule %q is not supported", key)
		}
	}
	if raw, exists := rules["enum"]; exists {
		if valueType != "string" && valueType != "enum" {
			return nil, fmt.Errorf("enum validation is only supported for string and enum attributes")
		}
		values, ok := raw.([]any)
		if !ok {
			return nil, fmt.Errorf("enum rule must be an array of allowed values")
		}
		if valueType == "enum" && len(values) == 0 {
			return nil, fmt.Errorf("enum attributes require at least one allowed value")
		}
		seen := make(map[string]bool, len(values))
		for _, value := range values {
			text, ok := value.(string)
			if !ok || strings.TrimSpace(text) == "" {
				return nil, fmt.Errorf("enum values must be non-empty strings")
			}
			if seen[text] {
				return nil, fmt.Errorf("enum values must be unique")
			}
			seen[text] = true
		}
	} else if valueType == "enum" {
		return nil, fmt.Errorf("enum attributes require an enum list in validation_rules")
	}
	if raw, exists := rules["pattern"]; exists {
		if valueType != "string" && valueType != "date" && valueType != "enum" {
			return nil, fmt.Errorf("pattern validation is only supported for string, date and enum attributes")
		}
		pattern, ok := raw.(string)
		if !ok || pattern == "" {
			return nil, fmt.Errorf("pattern rule must be a non-empty string")
		}
		if _, err := regexp.Compile(pattern); err != nil {
			return nil, fmt.Errorf("pattern rule is not a valid regular expression")
		}
	}
	for _, key := range []string{"min", "max"} {
		if raw, exists := rules[key]; exists {
			if valueType == "boolean" || valueType == "array" || valueType == "object" {
				return nil, fmt.Errorf("%s validation is not supported for %s attributes", key, valueType)
			}
			if _, ok := validationRuleNumber(raw); !ok {
				return nil, fmt.Errorf("%s rule must be a finite number", key)
			}
		}
	}
	for _, key := range []string{"min_length", "max_length"} {
		if raw, exists := rules[key]; exists {
			if valueType != "string" && valueType != "date" && valueType != "enum" {
				return nil, fmt.Errorf("%s validation is only supported for string, date and enum attributes", key)
			}
			number, ok := validationRuleNumber(raw)
			if !ok || number < 0 || math.Trunc(number) != number {
				return nil, fmt.Errorf("%s rule must be a non-negative whole number", key)
			}
		}
	}
	if raw, exists := rules["min"]; exists {
		if maximum, hasMaximum := rules["max"]; hasMaximum {
			minimum, _ := validationRuleNumber(raw)
			upper, _ := validationRuleNumber(maximum)
			if minimum > upper {
				return nil, fmt.Errorf("min rule must not be greater than max rule")
			}
		}
	}
	if raw, exists := rules["min_length"]; exists {
		if maximum, hasMaximum := rules["max_length"]; hasMaximum {
			minimum, _ := validationRuleNumber(raw)
			upper, _ := validationRuleNumber(maximum)
			if minimum > upper {
				return nil, fmt.Errorf("min_length rule must not be greater than max_length rule")
			}
		}
	}
	encoded, err := json.Marshal(rules)
	if err != nil {
		return nil, fmt.Errorf("validation_rules could not be encoded")
	}
	return models.JSONB(encoded), nil
}

func validationRuleNumber(value any) (float64, bool) {
	var number float64
	switch typed := value.(type) {
	case json.Number:
		parsed, err := typed.Float64()
		if err != nil {
			return 0, false
		}
		number = parsed
	case float64:
		number = typed
	case int:
		number = float64(typed)
	default:
		return 0, false
	}
	return number, !math.IsNaN(number) && !math.IsInf(number, 0)
}

func validateSchemaForPublish(attributes []repository.SchemaAttribute) error {
	seen := make(map[string]bool, len(attributes))
	for _, attribute := range attributes {
		if seen[attribute.Key] {
			return fmt.Errorf("attribute key %q is defined more than once in this schema version", attribute.Key)
		}
		seen[attribute.Key] = true
		if attribute.DefinitionID == uuid.Nil {
			return fmt.Errorf("attribute %q is missing its definition", attribute.Key)
		}
		normalized, err := normalizeSchemaAttributeInput(AttributeInput{
			Key:             attribute.Key,
			Label:           attribute.Label,
			ValueType:       attribute.ValueType,
			Unit:            attribute.Unit,
			Required:        attribute.Required,
			ValidationRules: attribute.ValidationRules,
		})
		if err != nil {
			return fmt.Errorf("attribute %q: %w", attribute.Key, err)
		}
		if normalized.Key != attribute.Key || normalized.ValueType != attribute.ValueType {
			return fmt.Errorf("attribute %q has an invalid stored definition", attribute.Key)
		}
	}
	return nil
}

func schemaAttributeEqual(left, right repository.SchemaAttribute) bool {
	return left.Label == right.Label &&
		left.ValueType == right.ValueType &&
		left.Unit == right.Unit &&
		left.Required == right.Required &&
		canonicalSchemaJSON(left.ValidationRules) == canonicalSchemaJSON(right.ValidationRules)
}

func canonicalSchemaJSON(data models.JSONB) string {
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

func evaluateProductAttributes(
	data models.JSONB,
	schema []repository.SchemaAttribute,
) ([]string, []string, []SchemaAttributeIssue) {
	missing := []string{}
	unknown := []string{}
	invalid := []SchemaAttributeIssue{}
	values := map[string]any{}
	if err := decodeJSONObject(data, &values); err != nil {
		invalid = append(invalid, SchemaAttributeIssue{Key: "attributes", Message: err.Error()})
		return missing, unknown, invalid
	}
	definitions := make(map[string]repository.SchemaAttribute, len(schema))
	for _, definition := range schema {
		definitions[definition.Key] = definition
	}
	for key, definition := range definitions {
		value, exists := values[key]
		if !exists || value == nil {
			if definition.Required {
				missing = append(missing, key)
			}
			continue
		}
		if err := validateAttributeValue(value, definition); err != nil {
			invalid = append(invalid, SchemaAttributeIssue{Key: key, Message: err.Error()})
		}
	}
	for key := range values {
		if _, exists := definitions[key]; !exists {
			unknown = append(unknown, key)
		}
	}
	sort.Strings(missing)
	sort.Strings(unknown)
	sort.Slice(invalid, func(i, j int) bool { return invalid[i].Key < invalid[j].Key })
	return missing, unknown, invalid
}

func renamedAttributes(data models.JSONB, renames map[string]string) (models.JSONB, error) {
	if len(renames) == 0 {
		return defaultObject(data), nil
	}
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 {
		trimmed = []byte(`{}`)
	}
	attributes := map[string]json.RawMessage{}
	if err := json.Unmarshal(trimmed, &attributes); err != nil || attributes == nil {
		return nil, fmt.Errorf("attributes must be a JSON object")
	}
	oldKeys := make([]string, 0, len(renames))
	for oldKey := range renames {
		oldKeys = append(oldKeys, oldKey)
	}
	sort.Strings(oldKeys)
	for _, oldKey := range oldKeys {
		newKey := renames[oldKey]
		value, exists := attributes[oldKey]
		if !exists {
			continue
		}
		if _, conflict := attributes[newKey]; conflict {
			return nil, fmt.Errorf("cannot rename %q to %q because the target key already has a value", oldKey, newKey)
		}
		attributes[newKey] = value
		delete(attributes, oldKey)
	}
	encoded, err := json.Marshal(attributes)
	if err != nil {
		return nil, fmt.Errorf("attributes could not be encoded")
	}
	return models.JSONB(encoded), nil
}

func mergeMigrationAttributeValues(base, supplied models.JSONB) (models.JSONB, error) {
	baseValues := map[string]any{}
	if err := decodeJSONObject(base, &baseValues); err != nil {
		return nil, fmt.Errorf("attributes must be a JSON object")
	}
	suppliedValues := map[string]any{}
	if err := decodeJSONObject(supplied, &suppliedValues); err != nil {
		return nil, fmt.Errorf("supplied attribute values must be a JSON object")
	}
	for key, value := range suppliedValues {
		if value == nil {
			continue
		}
		baseValues[key] = value
	}
	encoded, err := json.Marshal(baseValues)
	if err != nil {
		return nil, fmt.Errorf("attributes could not be encoded")
	}
	return models.JSONB(encoded), nil
}

func formatMigrationProblems(
	product models.Product,
	missing, unknown []string,
	invalid []SchemaAttributeIssue,
) string {
	parts := make([]string, 0, 3)
	if len(missing) > 0 {
		parts = append(parts, "missing required "+strings.Join(missing, ", "))
	}
	if len(unknown) > 0 {
		parts = append(parts, "not in target schema "+strings.Join(unknown, ", "))
	}
	if len(invalid) > 0 {
		details := make([]string, 0, len(invalid))
		for _, issue := range invalid {
			details = append(details, issue.Key+": "+issue.Message)
		}
		parts = append(parts, "invalid "+strings.Join(details, ", "))
	}
	return fmt.Sprintf("product %s (%s): %s", product.ID, product.Title, strings.Join(parts, "; "))
}

func schemaEditError(message string) error {
	return apperrors.WithCode(apperrors.Conflict(fmt.Errorf("%s", message)), "schema_version_conflict", message)
}
