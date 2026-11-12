package service

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/kuipid01/bizup/internal/database/models"
	"github.com/kuipid01/bizup/internal/modules/catalogue/repository"
	catalogueservice "github.com/kuipid01/bizup/internal/modules/catalogue/service"
	apperrors "github.com/kuipid01/bizup/internal/platform/errors"
)

const (
	maxUploadBytes = 20 << 20
	maxCSVRows     = 100000
	maxCSVColumns  = 200
)

// Repository contains the persistence methods needed to stage and commit
// merchant-approved import rows.
type Repository interface {
	CreateImport(context.Context, *models.ProductImport, *models.ProductImportMapping, []models.ProductImportRow) error
	ImportByID(context.Context, uuid.UUID, uuid.UUID) (*models.ProductImport, error)
	MappingForImport(context.Context, uuid.UUID, uuid.UUID) (*models.ProductImportMapping, error)
	ExistingSKUs(context.Context, uuid.UUID, []string) (map[string]struct{}, error)
	ApproveRows(context.Context, uuid.UUID, uuid.UUID, []uuid.UUID, uuid.UUID) error
	CommitRows(context.Context, uuid.UUID, uuid.UUID, []models.ProductImportRow, *models.Product) error
	MarkRowsFailed(context.Context, uuid.UUID, uuid.UUID, []uuid.UUID, models.JSONB) error
	CompleteImport(context.Context, uuid.UUID, uuid.UUID) error
}

// SchemaProvider resolves schemas for import validation and revalidates the
// exact immutable version selected in the import mapping.
type SchemaProvider interface {
	AttributeSchema(context.Context, uuid.UUID, uuid.UUID) (uuid.UUID, []repository.SchemaAttribute, error)
	SchemaAttributesByVersion(context.Context, uuid.UUID, uuid.UUID) ([]repository.SchemaAttribute, error)
}

// FileStore keeps original upload bytes outside the relational database.
type FileStore interface {
	Save(context.Context, []byte) (string, string, error)
}

// Service stages CSV imports and commits only rows explicitly approved by a
// merchant.
type Service struct {
	repository Repository
	schemas    SchemaProvider
	files      FileStore
	mapper     *ColumnMapper
}

// New constructs the import service with storage, schema, and database
// dependencies.
func New(repository Repository, schemas SchemaProvider, files FileStore, mappers ...*ColumnMapper) *Service {
	mapper := NewColumnMapper(nil)
	if len(mappers) > 0 && mappers[0] != nil {
		mapper = mappers[0]
	}
	return &Service{repository: repository, schemas: schemas, files: files, mapper: mapper}
}

// Mapping defines the merchant-confirmed interpretation of CSV columns.
type Mapping struct {
	CategoryID        uuid.UUID         `json:"category_id"`
	TitleColumn       string            `json:"title_column"`
	DescriptionColumn string            `json:"description_column"`
	SKUColumn         string            `json:"sku_column"`
	PriceColumn       string            `json:"price_column"`
	BarcodeColumn     string            `json:"barcode_column"`
	GroupColumn       string            `json:"group_column"`
	AttributeColumns  map[string]string `json:"attribute_columns"`
	OptionColumns     map[string]string `json:"option_columns"`
}

// StageInput contains the original CSV and the merchant's chosen source and
// mapping information.
type StageInput struct {
	BusinessID      uuid.UUID
	CreatedByUserID uuid.UUID
	SourcePlatform  string
	Filename        string
	MIMEType        string
	CSV             []byte
	Mapping         Mapping
}

// StageCSV parses source rows, stores the original upload, validates mapped
// candidates against a pinned schema, and persists a preview without writing
// any catalogue products.
func (service *Service) StageCSV(ctx context.Context, input StageInput) (*models.ProductImport, error) {
	if len(input.CSV) == 0 || len(input.CSV) > maxUploadBytes {
		return nil, apperrors.Invalid(fmt.Errorf("CSV file must be between 1 byte and 20 MiB"))
	}
	input.SourcePlatform = strings.ToLower(strings.TrimSpace(input.SourcePlatform))
	switch input.SourcePlatform {
	case "shopify", "woocommerce", "custom", "external", "unknown":
	default:
		return nil, apperrors.Invalid(fmt.Errorf("unsupported source_platform"))
	}
	if input.Mapping.CategoryID == uuid.Nil {
		return nil, apperrors.Invalid(fmt.Errorf("mapping category_id is required"))
	}
	schemaVersionID, schema, err := service.schemas.AttributeSchema(ctx, input.BusinessID, input.Mapping.CategoryID)
	if err != nil {
		return nil, err
	}
	reader := csv.NewReader(bytes.NewReader(input.CSV))
	reader.FieldsPerRecord = -1
	reader.ReuseRecord = false
	reader.LazyQuotes = false
	headers, err := reader.Read()
	if err != nil {
		return nil, apperrors.Invalid(fmt.Errorf("read CSV headers: %w", err))
	}
	if len(headers) == 0 || len(headers) > maxCSVColumns {
		return nil, apperrors.Invalid(fmt.Errorf("CSV must have between 1 and 200 columns"))
	}
	headerSet := make(map[string]struct{}, len(headers))
	for index, header := range headers {
		header = strings.TrimSpace(header)
		if header == "" {
			return nil, apperrors.Invalid(fmt.Errorf("CSV column %d has an empty header", index+1))
		}
		if _, exists := headerSet[header]; exists {
			return nil, apperrors.Invalid(fmt.Errorf("CSV contains duplicate header %q", header))
		}
		headers[index] = header
		headerSet[header] = struct{}{}
	}
	if err := validateMappingHeaders(input.Mapping, headerSet, schema); err != nil {
		return nil, apperrors.Invalid(err)
	}

	rows := make([]models.ProductImportRow, 0)
	skuRows := make(map[string][]int)
	total := 0
	for {
		record, readErr := reader.Read()
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			return nil, apperrors.Invalid(fmt.Errorf("read CSV row %d: %w", total+2, readErr))
		}
		total++
		if total > maxCSVRows {
			return nil, apperrors.Invalid(fmt.Errorf("CSV exceeds the 100000 row limit"))
		}
		if len(record) != len(headers) {
			return nil, apperrors.Invalid(fmt.Errorf("CSV row %d has an inconsistent number of columns", total+1))
		}
		raw := make(map[string]string, len(headers))
		for index, header := range headers {
			raw[header] = record[index]
		}
		candidate, group, sku, validationErr := mapCandidate(input.Mapping, raw, schema, total+1)
		status := "valid"
		errorsJSON := models.JSONB(`[]`)
		if validationErr != nil {
			status = "invalid"
			errorsJSON, _ = json.Marshal([]string{validationErr.Error()})
		} else {
			skuRows[sku] = append(skuRows[sku], len(rows))
		}
		rawJSON, _ := json.Marshal(raw)
		candidateJSON, _ := json.Marshal(candidate)
		rows = append(rows, models.ProductImportRow{
			RowNumber:        total + 1,
			RawData:          rawJSON,
			CandidateData:    candidateJSON,
			GroupingKey:      group,
			ValidationErrors: errorsJSON,
			Status:           status,
		})
	}
	if total == 0 {
		return nil, apperrors.Invalid(fmt.Errorf("CSV contains no product rows"))
	}
	for sku, rowIndexes := range skuRows {
		if len(rowIndexes) < 2 {
			continue
		}
		for _, rowIndex := range rowIndexes {
			rows[rowIndex].Status = "invalid"
			duplicateRows := make([]int, 0, len(rowIndexes)-1)
			for _, duplicateIndex := range rowIndexes {
				if duplicateIndex != rowIndex {
					duplicateRows = append(duplicateRows, rows[duplicateIndex].RowNumber)
				}
			}
			rows[rowIndex].DuplicateMatches, _ = json.Marshal(duplicateRows)
			duplicates, _ := json.Marshal([]string{fmt.Sprintf("duplicate SKU %q in uploaded file", sku)})
			rows[rowIndex].ValidationErrors = duplicates
		}
	}
	validSKUs := make([]string, 0, len(skuRows))
	for sku := range skuRows {
		validSKUs = append(validSKUs, sku)
	}
	existingSKUs, err := service.repository.ExistingSKUs(ctx, input.BusinessID, validSKUs)
	if err != nil {
		return nil, err
	}
	for sku, rowIndexes := range skuRows {
		if _, exists := existingSKUs[sku]; !exists {
			continue
		}
		for _, rowIndex := range rowIndexes {
			rows[rowIndex].Status = "invalid"
			rows[rowIndex].DuplicateMatches, _ = json.Marshal([]string{"existing_catalogue_sku"})
			rows[rowIndex].ValidationErrors, _ = json.Marshal([]string{fmt.Sprintf("SKU %q already exists in this business catalogue", sku)})
		}
	}
	markInconsistentProductGroups(rows)

	fileReference, checksum, err := service.files.Save(ctx, input.CSV)
	if err != nil {
		return nil, err
	}
	validCount := 0
	for _, row := range rows {
		if row.Status == "valid" {
			validCount++
		}
	}
	detectedStructure, _ := json.Marshal(map[string]any{
		"headers":   headers,
		"row_count": total,
	})
	job := &models.ProductImport{
		BusinessID:        input.BusinessID,
		CreatedByUserID:   input.CreatedByUserID,
		SourcePlatform:    input.SourcePlatform,
		Status:            "preview_ready",
		OriginalFileRef:   fileReference,
		OriginalFilename:  safeFilename(input.Filename),
		FileMIMEType:      input.MIMEType,
		FileSizeBytes:     int64(len(input.CSV)),
		FileSHA256:        checksum,
		DetectedStructure: detectedStructure,
		TotalRows:         total,
		ValidRows:         validCount,
		FailedRows:        total - validCount,
	}
	mappingJSON, err := json.Marshal(input.Mapping)
	if err != nil {
		return nil, fmt.Errorf("encode import mapping: %w", err)
	}
	mappingModel := &models.ProductImportMapping{
		Version:               1,
		TargetSchemaVersionID: schemaVersionID,
		MappingConfig:         mappingJSON,
		Status:                "approved",
		CreatedByUserID:       input.CreatedByUserID,
		ApprovedByUserID:      &input.CreatedByUserID,
		ApprovedAt:            timePointerNow(),
	}
	if err := service.repository.CreateImport(ctx, job, mappingModel, rows); err != nil {
		return nil, err
	}
	return service.repository.ImportByID(ctx, input.BusinessID, job.ID)
}

// GetPreview returns staged source rows and validation results without
// exposing the private original-file storage path.
func (service *Service) GetPreview(
	ctx context.Context,
	businessID, importID uuid.UUID,
) (*models.ProductImport, error) {
	return service.repository.ImportByID(ctx, businessID, importID)
}

// ApproveRows records the merchant's explicit selection of rows eligible for
// the separate commit operation.
func (service *Service) ApproveRows(
	ctx context.Context,
	businessID, importID uuid.UUID,
	rowIDs []uuid.UUID,
	approvedByUserID uuid.UUID,
) error {
	if len(rowIDs) == 0 || len(rowIDs) > maxCSVRows {
		return apperrors.Invalid(fmt.Errorf("select between 1 and 100000 rows for approval"))
	}
	seen := make(map[uuid.UUID]struct{}, len(rowIDs))
	for _, rowID := range rowIDs {
		if rowID == uuid.Nil {
			return apperrors.Invalid(fmt.Errorf("row_ids must contain valid UUIDs"))
		}
		if _, exists := seen[rowID]; exists {
			return apperrors.Invalid(fmt.Errorf("row_ids must not contain duplicates"))
		}
		seen[rowID] = struct{}{}
	}
	job, err := service.repository.ImportByID(ctx, businessID, importID)
	if err != nil {
		return err
	}
	selectedGroups := make(map[string]struct{})
	for _, row := range job.Rows {
		if _, selected := seen[row.ID]; selected {
			if row.Status != "valid" && row.Status != "needs_review" {
				return apperrors.Invalid(fmt.Errorf("selected import rows must be valid or explicitly reviewable"))
			}
			selectedGroups[row.GroupingKey] = struct{}{}
		}
	}
	for _, row := range job.Rows {
		if _, groupSelected := selectedGroups[row.GroupingKey]; !groupSelected ||
			(row.Status != "valid" && row.Status != "needs_review") {
			continue
		}
		if _, selected := seen[row.ID]; !selected {
			return apperrors.Invalid(fmt.Errorf("approve all valid rows in a product group together"))
		}
	}
	if approvedByUserID == uuid.Nil {
		return apperrors.Unauthenticated(nil)
	}
	return service.repository.ApproveRows(ctx, businessID, importID, rowIDs, approvedByUserID)
}

// CommitApprovedRows commits approved product groups independently, retaining
// row-level failures while never publishing unapproved candidates.
func (service *Service) CommitApprovedRows(
	ctx context.Context,
	businessID, importID uuid.UUID,
) (*models.ProductImport, error) {
	job, err := service.repository.ImportByID(ctx, businessID, importID)
	if err != nil {
		return nil, err
	}
	if job.Status != "approved" {
		return nil, apperrors.Conflict(fmt.Errorf("import must have approved rows before commit"))
	}
	// Each row retains the exact mapping version used during preview.
	mapping, err := service.repository.MappingForImport(ctx, businessID, importID)
	if err != nil {
		return nil, err
	}
	var config Mapping
	if err := json.Unmarshal(mapping.MappingConfig, &config); err != nil {
		return nil, fmt.Errorf("decode import mapping: %w", err)
	}
	schema, err := service.schemas.SchemaAttributesByVersion(ctx, businessID, mapping.TargetSchemaVersionID)
	if err != nil {
		return nil, err
	}
	groups := make(map[string][]models.ProductImportRow)
	keys := make([]string, 0)
	for _, row := range job.Rows {
		if row.Status != "approved" {
			continue
		}
		if _, exists := groups[row.GroupingKey]; !exists {
			keys = append(keys, row.GroupingKey)
		}
		groups[row.GroupingKey] = append(groups[row.GroupingKey], row)
	}
	if len(keys) == 0 {
		return nil, apperrors.Invalid(fmt.Errorf("import has no approved rows to commit"))
	}
	sort.Strings(keys)
	for _, key := range keys {
		groupRows := groups[key]
		product, rowIDs, buildErr := buildProductFromRows(businessID, config.CategoryID, mapping.TargetSchemaVersionID, groupRows, schema)
		if buildErr != nil {
			if err := service.repository.MarkRowsFailed(ctx, businessID, importID, rowIDsFor(groupRows), jsonMessage(buildErr.Error())); err != nil {
				return nil, err
			}
			continue
		}
		if err := service.repository.CommitRows(ctx, businessID, importID, groupRows, product); err != nil {
			if markErr := service.repository.MarkRowsFailed(ctx, businessID, importID, rowIDs, jsonMessage(err.Error())); markErr != nil {
				return nil, fmt.Errorf("commit import group: %v; record row failure: %w", err, markErr)
			}
		}
	}
	if err := service.repository.CompleteImport(ctx, businessID, importID); err != nil {
		return nil, err
	}
	return service.repository.ImportByID(ctx, businessID, importID)
}

func validateMappingHeaders(mapping Mapping, headers map[string]struct{}, schema []repository.SchemaAttribute) error {
	required := []string{mapping.TitleColumn, mapping.SKUColumn, mapping.PriceColumn}
	for _, header := range required {
		if strings.TrimSpace(header) == "" {
			return fmt.Errorf("mapping must include title_column, sku_column, and price_column")
		}
		if _, exists := headers[header]; !exists {
			return fmt.Errorf("mapped CSV column %q does not exist", header)
		}
	}
	for _, header := range []string{mapping.DescriptionColumn, mapping.BarcodeColumn, mapping.GroupColumn} {
		if header != "" {
			if _, exists := headers[header]; !exists {
				return fmt.Errorf("mapped CSV column %q does not exist", header)
			}
		}
	}
	defined := make(map[string]struct{}, len(schema))
	for _, attribute := range schema {
		defined[attribute.Key] = struct{}{}
	}
	for key, header := range mapping.AttributeColumns {
		if strings.TrimSpace(key) == "" || strings.TrimSpace(header) == "" {
			return fmt.Errorf("attribute mappings require non-empty keys and CSV columns")
		}
		if _, exists := defined[key]; !exists {
			return fmt.Errorf("attribute column targets unknown schema key %q", key)
		}
		if _, exists := headers[header]; !exists {
			return fmt.Errorf("attribute %q maps to missing CSV column %q", key, header)
		}
	}
	for _, header := range mapping.OptionColumns {
		if strings.TrimSpace(header) == "" {
			return fmt.Errorf("variant option mappings require non-empty CSV columns")
		}
		if _, exists := headers[header]; !exists {
			return fmt.Errorf("option mapping references missing CSV column %q", header)
		}
	}
	return nil
}

// markInconsistentProductGroups prevents rows with conflicting shared product
// fields from reaching the approval preview as valid candidates.
func markInconsistentProductGroups(rows []models.ProductImportRow) {
	groups := make(map[string][]int)
	for index, row := range rows {
		if row.Status == "valid" {
			groups[row.GroupingKey] = append(groups[row.GroupingKey], index)
		}
	}
	for groupKey, indexes := range groups {
		if len(indexes) < 2 {
			continue
		}
		var first map[string]any
		if err := json.Unmarshal(rows[indexes[0]].CandidateData, &first); err != nil {
			continue
		}
		for _, index := range indexes[1:] {
			var candidate map[string]any
			if err := json.Unmarshal(rows[index].CandidateData, &candidate); err != nil {
				continue
			}
			if candidate["title"] == first["title"] &&
				candidate["description"] == first["description"] &&
				jsonValuesEqual(candidate["attributes"], first["attributes"]) {
				continue
			}
			for _, groupIndex := range indexes {
				rows[groupIndex].Status = "invalid"
				rows[groupIndex].ValidationErrors, _ = json.Marshal([]string{
					fmt.Sprintf("group %q has inconsistent product title, description, or attributes", groupKey),
				})
			}
			break
		}
	}
}

func mapCandidate(
	mapping Mapping,
	raw map[string]string,
	schema []repository.SchemaAttribute,
	rowNumber int,
) (map[string]any, string, string, error) {
	title := strings.TrimSpace(raw[mapping.TitleColumn])
	sku := strings.TrimSpace(raw[mapping.SKUColumn])
	priceText := strings.TrimSpace(raw[mapping.PriceColumn])
	if title == "" || sku == "" || utf8.RuneCountInString(title) > 250 {
		return nil, "", sku, fmt.Errorf("row %d requires a title and SKU; title limit is 250 characters", rowNumber)
	}
	price, err := strconv.ParseInt(priceText, 10, 64)
	if err != nil || price < 0 {
		return nil, "", sku, fmt.Errorf("row %d price must be a non-negative integer in currency minor units", rowNumber)
	}
	attributes := make(map[string]any, len(mapping.AttributeColumns))
	schemaByKey := make(map[string]repository.SchemaAttribute, len(schema))
	for _, definition := range schema {
		schemaByKey[definition.Key] = definition
	}
	for key, header := range mapping.AttributeColumns {
		value := strings.TrimSpace(raw[header])
		if value == "" {
			continue
		}
		converted, err := parseAttribute(value, schemaByKey[key])
		if err != nil {
			return nil, "", sku, fmt.Errorf("row %d attribute %q: %w", rowNumber, key, err)
		}
		attributes[key] = converted
	}
	attributeJSON, _ := json.Marshal(attributes)
	if err := catalogueservice.ValidateAttributes(attributeJSON, schema); err != nil {
		return nil, "", sku, fmt.Errorf("row %d: %w", rowNumber, err)
	}
	options := make(map[string]string, len(mapping.OptionColumns))
	for key, header := range mapping.OptionColumns {
		if value := strings.TrimSpace(raw[header]); value != "" {
			options[key] = value
		}
	}
	group := strings.TrimSpace(raw[mapping.GroupColumn])
	if mapping.GroupColumn == "" || group == "" {
		group = fmt.Sprintf("row-%d", rowNumber)
	}
	candidate := map[string]any{
		"title":              title,
		"description":        strings.TrimSpace(raw[mapping.DescriptionColumn]),
		"sku":                sku,
		"normal_price_minor": price,
		"attributes":         attributes,
		"options":            options,
		"barcode":            strings.TrimSpace(raw[mapping.BarcodeColumn]),
	}
	return candidate, group, sku, nil
}

func parseAttribute(value string, definition repository.SchemaAttribute) (any, error) {
	switch definition.ValueType {
	case "string", "date", "enum":
		return value, nil
	case "integer":
		parsed, err := strconv.ParseInt(value, 10, 64)
		if err != nil {
			return nil, fmt.Errorf("must be an integer")
		}
		return parsed, nil
	case "number":
		parsed, err := strconv.ParseFloat(value, 64)
		if err != nil || math.IsInf(parsed, 0) || math.IsNaN(parsed) {
			return nil, fmt.Errorf("must be a finite number")
		}
		return parsed, nil
	case "boolean":
		parsed, err := strconv.ParseBool(value)
		if err != nil {
			return nil, fmt.Errorf("must be true or false")
		}
		return parsed, nil
	default:
		return nil, fmt.Errorf("CSV mapping does not support %q values yet", definition.ValueType)
	}
}

func buildProductFromRows(
	businessID, categoryID, schemaVersionID uuid.UUID,
	rows []models.ProductImportRow,
	schema []repository.SchemaAttribute,
) (*models.Product, []uuid.UUID, error) {
	if len(rows) == 0 {
		return nil, nil, fmt.Errorf("group has no rows")
	}
	rowIDs := rowIDsFor(rows)
	var first map[string]any
	var productAttributes models.JSONB
	variants := make([]models.ProductVariant, 0, len(rows))
	for index, row := range rows {
		var candidate map[string]any
		decoder := json.NewDecoder(bytes.NewReader(row.CandidateData))
		decoder.UseNumber()
		if err := decoder.Decode(&candidate); err != nil {
			return nil, rowIDs, fmt.Errorf("decode staged row %d: %w", row.RowNumber, err)
		}
		if index == 0 {
			first = candidate
			productAttributes, _ = json.Marshal(candidate["attributes"])
		} else if candidate["title"] != first["title"] ||
			candidate["description"] != first["description"] ||
			!jsonValuesEqual(candidate["attributes"], first["attributes"]) {
			return nil, rowIDs, fmt.Errorf("group %q contains inconsistent product title, description, or attributes", row.GroupingKey)
		}
		priceNumber, ok := candidate["normal_price_minor"].(json.Number)
		price, parseErr := priceNumber.Int64()
		if !ok || parseErr != nil || price < 0 {
			return nil, rowIDs, fmt.Errorf("row %d has invalid staged price", row.RowNumber)
		}
		sku, _ := candidate["sku"].(string)
		options, _ := json.Marshal(candidate["options"])
		variants = append(variants, models.ProductVariant{
			SKU:              sku,
			Barcode:          stringValue(candidate["barcode"]),
			NormalPriceMinor: price,
			Status:           models.ProductStatusDraft,
			Options:          options,
			Attributes:       models.JSONB(`{}`),
		})
	}
	if err := catalogueservice.ValidateAttributes(productAttributes, schema); err != nil {
		return nil, rowIDs, err
	}
	return &models.Product{
		BusinessID:      businessID,
		CategoryID:      categoryID,
		SchemaVersionID: schemaVersionID,
		Title:           stringValue(first["title"]),
		Description:     stringValue(first["description"]),
		Status:          models.ProductStatusDraft,
		Attributes:      productAttributes,
		Variants:        variants,
	}, rowIDs, nil
}

func jsonValuesEqual(left, right any) bool {
	leftJSON, leftErr := json.Marshal(left)
	rightJSON, rightErr := json.Marshal(right)
	return leftErr == nil && rightErr == nil && bytes.Equal(leftJSON, rightJSON)
}

func stringValue(value any) string {
	text, _ := value.(string)
	return text
}

func rowIDsFor(rows []models.ProductImportRow) []uuid.UUID {
	ids := make([]uuid.UUID, 0, len(rows))
	for _, row := range rows {
		ids = append(ids, row.ID)
	}
	return ids
}

func jsonMessage(message string) models.JSONB {
	value, _ := json.Marshal([]string{message})
	return value
}

func timePointerNow() *time.Time {
	now := time.Now().UTC()
	return &now
}

func safeFilename(filename string) string {
	filename = strings.ReplaceAll(filename, `\`, "/")
	filename = filename[strings.LastIndex(filename, "/")+1:]
	if len(filename) > 255 {
		filename = filename[len(filename)-255:]
	}
	return filename
}
