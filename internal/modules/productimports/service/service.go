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
	"unicode"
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
	BusinessCurrency(context.Context, uuid.UUID) (string, error)
	DefaultLowStockThreshold(context.Context, uuid.UUID) (int, error)
}

// SchemaProvider resolves schemas for import validation and revalidates the
// exact immutable version selected in the import mapping.
type SchemaProvider interface {
	AttributeSchema(context.Context, uuid.UUID, uuid.UUID) (uuid.UUID, []repository.SchemaAttribute, error)
	SchemaAttributesByVersion(context.Context, uuid.UUID, uuid.UUID) ([]repository.SchemaAttribute, error)
}

// CategoryResolver finds or creates a business-owned category by its display
// name. Imported categories start with an empty attribute schema.
type CategoryResolver interface {
	EnsureCategoryByName(context.Context, uuid.UUID, string) (uuid.UUID, error)
}

type productCategory struct {
	ID              uuid.UUID
	SchemaVersionID uuid.UUID
	Schema          []repository.SchemaAttribute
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
	StockColumn       string            `json:"stock_column"`
	LowStockThresholdColumn string      `json:"low_stock_threshold_column"`
	GroupColumn       string            `json:"group_column"`
	CategoryColumn    string            `json:"category_column"`
	AttributeColumns  map[string]string `json:"attribute_columns"`
	OptionColumns     map[string]string `json:"option_columns"`
	Upsert            bool              `json:"upsert"`
	Mode              string            `json:"mode,omitempty"`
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
	input.Mapping.CategoryColumn = strings.TrimSpace(input.Mapping.CategoryColumn)
	if input.Mapping.CategoryID == uuid.Nil && input.Mapping.CategoryColumn == "" {
		return nil, apperrors.Invalid(fmt.Errorf("choose a default category or map the category column from your CSV"))
	}
	currency, err := service.repository.BusinessCurrency(ctx, input.BusinessID)
	if err != nil {
		return nil, err
	}
	priceExponent := currencyMinorUnitExponent(currency)
	// The default category is optional when the CSV has its own category
	// column. Without it, each row's category comes from that column and no
	// category schema is pinned for the whole import.
	var (
		schemaVersionID      uuid.UUID
		schema               []repository.SchemaAttribute
		defaultCategory      productCategory
		firstSchemaVersionID uuid.UUID
	)
	if input.Mapping.CategoryID != uuid.Nil {
		schemaVersionID, schema, err = service.schemas.AttributeSchema(ctx, input.BusinessID, input.Mapping.CategoryID)
		if err != nil {
			return nil, err
		}
		firstSchemaVersionID = schemaVersionID
		defaultCategory = productCategory{
			ID:              input.Mapping.CategoryID,
			SchemaVersionID: schemaVersionID,
			Schema:          schema,
		}
	}
	categories := map[string]productCategory{}
	if defaultCategory.ID != uuid.Nil {
		categories[strings.ToLower(strings.TrimSpace(input.Mapping.CategoryColumn))] = defaultCategory
	}
	resolver, canResolveCategories := service.schemas.(CategoryResolver)
	if input.Mapping.CategoryColumn != "" && !canResolveCategories {
		return nil, apperrors.Invalid(fmt.Errorf("category column requires category creation support"))
	}
	resolveCategory := func(name string) (productCategory, error) {
		name = strings.TrimSpace(name)
		if name == "" {
			if defaultCategory.ID == uuid.Nil {
				return productCategory{}, apperrors.Invalid(fmt.Errorf("this row has no category; fill the category column or choose a default category"))
			}
			return defaultCategory, nil
		}
		key := strings.ToLower(name)
		if category, ok := categories[key]; ok {
			return category, nil
		}
		categoryID, err := resolver.EnsureCategoryByName(ctx, input.BusinessID, name)
		if err != nil {
			return productCategory{}, err
		}
		versionID, attributes, err := service.schemas.AttributeSchema(ctx, input.BusinessID, categoryID)
		if err != nil {
			return productCategory{}, err
		}
		category := productCategory{ID: categoryID, SchemaVersionID: versionID, Schema: attributes}
		categories[key] = category
		if firstSchemaVersionID == uuid.Nil {
			firstSchemaVersionID = versionID
		}
		return category, nil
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
		// Match the preview parser exactly: Excel exports often prefix the
		// first header with a UTF-8 BOM, which would otherwise make the
		// mapping's first column look non-existent.
		header = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(header), "\ufeff"))
		if header == "" {
			return nil, apperrors.Invalid(fmt.Errorf("CSV column %d has an empty header", index+1))
		}
		if _, exists := headerSet[header]; exists {
			return nil, apperrors.Invalid(fmt.Errorf("CSV contains duplicate header %q", header))
		}
		headers[index] = header
		headerSet[header] = struct{}{}
	}
	resolvedMapping := resolveMappingHeaders(input.Mapping, headers)
	if err := validateMappingHeaders(resolvedMapping, headerSet, schema); err != nil {
		return nil, apperrors.Invalid(err)
	}
	input.Mapping = resolvedMapping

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
		category := defaultCategory
		if input.Mapping.CategoryColumn != "" {
			category, err = resolveCategory(raw[input.Mapping.CategoryColumn])
			if err != nil {
				return nil, apperrors.Invalid(fmt.Errorf("CSV row %d: %w", total+1, err))
			}
		}
		candidate, group, sku, validationErr := mapCandidate(input.Mapping, raw, category, total+1, priceExponent)
		status := "valid"
		errorsJSON := models.JSONB(`[]`)
		if validationErr != nil {
			status = "invalid"
			errorsJSON, _ = json.Marshal([]string{validationErr.Error()})
		} else {
			skuRows[sku] = append(skuRows[sku], len(rows))
		}
		if candidate == nil {
			// candidate_data has a database check requiring a JSON object even
			// for invalid rows. A nil map marshals to null, so use an empty one.
			candidate = map[string]any{}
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
		if input.Mapping.Upsert || strings.EqualFold(strings.TrimSpace(input.Mapping.Mode), "upsert") || strings.EqualFold(strings.TrimSpace(input.Mapping.Mode), "update") {
			// Explicit upsert/update mode keeps existing-SKU rows valid so the
			// commit step can update the matching catalogue records.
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
	if firstSchemaVersionID == uuid.Nil {
		return nil, apperrors.Invalid(fmt.Errorf("no category schema version was found for this import"))
	}
	mappingModel := &models.ProductImportMapping{
		Version:               1,
		TargetSchemaVersionID: firstSchemaVersionID,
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
	defaultThreshold, _ := service.repository.DefaultLowStockThreshold(ctx, businessID)
	// Each row retains the exact mapping version used during preview.
	mapping, err := service.repository.MappingForImport(ctx, businessID, importID)
	if err != nil {
		return nil, err
	}
	var config Mapping
	if err := json.Unmarshal(mapping.MappingConfig, &config); err != nil {
		return nil, fmt.Errorf("decode import mapping: %w", err)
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
	schemaCache := make(map[uuid.UUID][]repository.SchemaAttribute)
	for _, key := range keys {
		groupRows := groups[key]
		categoryID, schemaVersionID, categoryErr := groupProductCategory(groupRows, config.CategoryID, mapping.TargetSchemaVersionID)
		if categoryErr != nil {
			if err := service.repository.MarkRowsFailed(ctx, businessID, importID, rowIDsFor(groupRows), jsonMessage(categoryErr.Error())); err != nil {
				return nil, err
			}
			continue
		}
		schema, cached := schemaCache[schemaVersionID]
		if !cached {
			schema, err = service.schemas.SchemaAttributesByVersion(ctx, businessID, schemaVersionID)
			if err != nil {
				return nil, err
			}
			schemaCache[schemaVersionID] = schema
		}
		product, rowIDs, buildErr := buildProductFromRows(businessID, categoryID, schemaVersionID, groupRows, schema)
		if buildErr == nil && defaultThreshold > 0 {
			for variantIndex := range product.Variants {
				if product.Variants[variantIndex].LowStockThreshold == 0 {
					product.Variants[variantIndex].LowStockThreshold = defaultThreshold
				}
			}
		}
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

// resolveMappingHeaders matches mapping values to the actual CSV headers.
// The mapping UI and the uploaded file can disagree on invisible characters,
// non-breaking spaces, repeated whitespace, or letter case, so exact string
// equality is too strict for a column the merchant explicitly selected.
func resolveMappingHeaders(mapping Mapping, headers []string) Mapping {
	exact := make(map[string]struct{}, len(headers))
	normalized := make(map[string]string, len(headers))
	for _, header := range headers {
		exact[header] = struct{}{}
		normalized[normalizeHeaderForMatch(header)] = header
	}
	resolve := func(header string) string {
		if strings.TrimSpace(header) == "" {
			return header
		}
		if _, exists := exact[header]; exists {
			return header
		}
		if actual, exists := normalized[normalizeHeaderForMatch(header)]; exists {
			return actual
		}
		return header
	}
	mapping.TitleColumn = resolve(mapping.TitleColumn)
	mapping.DescriptionColumn = resolve(mapping.DescriptionColumn)
	mapping.SKUColumn = resolve(mapping.SKUColumn)
	mapping.PriceColumn = resolve(mapping.PriceColumn)
	mapping.BarcodeColumn = resolve(mapping.BarcodeColumn)
	mapping.StockColumn = resolve(mapping.StockColumn)
	mapping.LowStockThresholdColumn = resolve(mapping.LowStockThresholdColumn)
	mapping.GroupColumn = resolve(mapping.GroupColumn)
	mapping.CategoryColumn = resolve(mapping.CategoryColumn)
	if mapping.AttributeColumns != nil {
		attributes := make(map[string]string, len(mapping.AttributeColumns))
		for key, header := range mapping.AttributeColumns {
			attributes[key] = resolve(header)
		}
		mapping.AttributeColumns = attributes
	}
	if mapping.OptionColumns != nil {
		options := make(map[string]string, len(mapping.OptionColumns))
		for key, header := range mapping.OptionColumns {
			options[key] = resolve(header)
		}
		mapping.OptionColumns = options
	}
	return mapping
}

func normalizeHeaderForMatch(header string) string {
	header = strings.TrimPrefix(strings.TrimSpace(header), "\ufeff")
	var normalized strings.Builder
	sawSpace := false
	for _, r := range header {
		switch r {
		case '\u200b', '\u200c', '\u200d', '\u200e', '\u200f', '\u2060', '\ufeff':
			continue
		}
		if unicode.IsSpace(r) {
			if !sawSpace {
				normalized.WriteByte(' ')
				sawSpace = true
			}
			continue
		}
		sawSpace = false
		normalized.WriteRune(unicode.ToLower(r))
	}
	return strings.TrimSpace(normalized.String())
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
	for _, header := range []string{mapping.DescriptionColumn, mapping.BarcodeColumn, mapping.StockColumn, mapping.LowStockThresholdColumn, mapping.GroupColumn, mapping.CategoryColumn} {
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
	if len(mapping.AttributeColumns) > 0 && len(schema) == 0 {
		return fmt.Errorf("choose a default category to map category-specific fields")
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
	category productCategory,
	rowNumber int,
	priceExponent int,
) (map[string]any, string, string, error) {
	title := strings.TrimSpace(raw[mapping.TitleColumn])
	sku := strings.TrimSpace(raw[mapping.SKUColumn])
	priceText := strings.TrimSpace(raw[mapping.PriceColumn])
	if title == "" || sku == "" || utf8.RuneCountInString(title) > 250 {
		return nil, "", sku, fmt.Errorf("row %d requires a title and SKU; title limit is 250 characters", rowNumber)
	}
	price, err := parsePriceToMinorUnits(priceText, priceExponent)
	if err != nil {
		return nil, "", sku, fmt.Errorf("row %d price %q is invalid: %w", rowNumber, priceText, err)
	}
	attributes := make(map[string]any, len(mapping.AttributeColumns))
	schemaByKey := make(map[string]repository.SchemaAttribute, len(category.Schema))
	for _, definition := range category.Schema {
		schemaByKey[definition.Key] = definition
	}
	preserveAsExtra := make(map[string]struct{})
	for key, header := range mapping.AttributeColumns {
		definition, defined := schemaByKey[key]
		if !defined {
			// A mapped field from the default category does not exist on this
			// row's imported category. Keep the column value as extra data instead
			// of dropping it.
			preserveAsExtra[header] = struct{}{}
			continue
		}
		value := strings.TrimSpace(raw[header])
		if value == "" {
			continue
		}
		converted, err := parseAttribute(value, definition)
		if err != nil {
			return nil, "", sku, fmt.Errorf("row %d attribute %q: %w", rowNumber, key, err)
		}
		attributes[key] = converted
	}
	attributeJSON, _ := json.Marshal(attributes)
	if err := catalogueservice.ValidateAttributes(attributeJSON, category.Schema); err != nil {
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
	if mapping.CategoryColumn != "" {
		// Keep identical group names in different categories from merging.
		group = category.ID.String() + ":" + group
	}
	// Keep every column the merchant did not map. These values are still part
	// of the imported product even when the schema does not know them yet.
	mapped := mappedColumnSet(mapping)
	extra := make(map[string]string, len(raw))
	for header, value := range raw {
		if _, used := mapped[header]; used {
			if _, keep := preserveAsExtra[header]; !keep {
				continue
			}
		}
		extra[header] = value
	}
	candidate := map[string]any{
		"title":              title,
		"description":        strings.TrimSpace(raw[mapping.DescriptionColumn]),
		"sku":                sku,
		"normal_price_minor": price,
		"attributes":         attributes,
		"options":            options,
		"extra_data":         extra,
		"barcode":            strings.TrimSpace(raw[mapping.BarcodeColumn]),
		"category_id":        category.ID.String(),
		"schema_version_id":  category.SchemaVersionID.String(),
	}
	if mapping.StockColumn != "" {
		value := strings.TrimSpace(raw[mapping.StockColumn])
		if value != "" {
			stock, parseErr := strconv.Atoi(value)
			if parseErr != nil || stock < 0 {
				return nil, "", sku, fmt.Errorf("row %d stock quantity %q must be a whole number of zero or greater", rowNumber, value)
			}
			candidate["stock_quantity"] = stock
		}
	}
	if mapping.LowStockThresholdColumn != "" {
		value := strings.TrimSpace(raw[mapping.LowStockThresholdColumn])
		if value != "" {
			threshold, parseErr := strconv.Atoi(value)
			if parseErr != nil || threshold < 0 {
				return nil, "", sku, fmt.Errorf("row %d low stock threshold %q must be a whole number of zero or greater", rowNumber, value)
			}
			candidate["low_stock_threshold"] = threshold
		}
	}
	return candidate, group, sku, nil
}

func mappedColumnSet(mapping Mapping) map[string]struct{} {
	used := make(map[string]struct{})
	for _, header := range []string{
		mapping.TitleColumn, mapping.DescriptionColumn, mapping.SKUColumn,
		mapping.PriceColumn, mapping.BarcodeColumn, mapping.StockColumn,
		mapping.LowStockThresholdColumn, mapping.GroupColumn,
		mapping.CategoryColumn,
	} {
		if strings.TrimSpace(header) != "" {
			used[header] = struct{}{}
		}
	}
	for _, header := range mapping.AttributeColumns {
		if strings.TrimSpace(header) != "" {
			used[header] = struct{}{}
		}
	}
	for _, header := range mapping.OptionColumns {
		if strings.TrimSpace(header) != "" {
			used[header] = struct{}{}
		}
	}
	return used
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

// groupProductCategory keeps one product group on one category and schema.
// Older staged rows have no category fields, so the mapping's selected category
// remains the fallback.
func groupProductCategory(rows []models.ProductImportRow, fallbackCategoryID, fallbackSchemaVersionID uuid.UUID) (uuid.UUID, uuid.UUID, error) {
	categoryID := fallbackCategoryID
	schemaVersionID := fallbackSchemaVersionID
	for index, row := range rows {
		var candidate struct {
			CategoryID      string `json:"category_id"`
			SchemaVersionID string `json:"schema_version_id"`
		}
		if err := json.Unmarshal(row.CandidateData, &candidate); err != nil {
			return uuid.Nil, uuid.Nil, fmt.Errorf("decode staged row %d category: %w", row.RowNumber, err)
		}
		rowCategoryID := fallbackCategoryID
		if strings.TrimSpace(candidate.CategoryID) != "" {
			parsed, err := uuid.Parse(candidate.CategoryID)
			if err != nil {
				return uuid.Nil, uuid.Nil, fmt.Errorf("row %d has an invalid category", row.RowNumber)
			}
			rowCategoryID = parsed
		}
		rowSchemaVersionID := fallbackSchemaVersionID
		if strings.TrimSpace(candidate.SchemaVersionID) != "" {
			parsed, err := uuid.Parse(candidate.SchemaVersionID)
			if err != nil {
				return uuid.Nil, uuid.Nil, fmt.Errorf("row %d has an invalid schema version", row.RowNumber)
			}
			rowSchemaVersionID = parsed
		}
		if index == 0 {
			categoryID = rowCategoryID
			schemaVersionID = rowSchemaVersionID
			continue
		}
		if rowCategoryID != categoryID {
			return uuid.Nil, uuid.Nil, fmt.Errorf("group contains products from more than one category")
		}
		if rowSchemaVersionID != schemaVersionID {
			return uuid.Nil, uuid.Nil, fmt.Errorf("group contains products from more than one schema version")
		}
	}
	return categoryID, schemaVersionID, nil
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
	productExtra := map[string]any{}
	variants := make([]models.ProductVariant, 0, len(rows))
	for index, row := range rows {
		var candidate map[string]any
		decoder := json.NewDecoder(bytes.NewReader(row.CandidateData))
		decoder.UseNumber()
		if err := decoder.Decode(&candidate); err != nil {
			return nil, rowIDs, fmt.Errorf("decode staged row %d: %w", row.RowNumber, err)
		}
		currentExtra := jsonObject(candidate["extra_data"])
		if index == 0 {
			first = candidate
			productAttributes, _ = json.Marshal(candidate["attributes"])
			productExtra = currentExtra
		} else if candidate["title"] != first["title"] ||
			candidate["description"] != first["description"] ||
			!jsonValuesEqual(candidate["attributes"], first["attributes"]) {
			return nil, rowIDs, fmt.Errorf("group %q contains inconsistent product title, description, or attributes", row.GroupingKey)
		} else {
			// Only fields that are identical on every row are product-level
			// extras; variant-specific fields stay on each variant.
			for key, value := range productExtra {
				if !jsonValuesEqual(currentExtra[key], value) {
					delete(productExtra, key)
				}
			}
		}
		priceNumber, ok := candidate["normal_price_minor"].(json.Number)
		price, parseErr := priceNumber.Int64()
		if !ok || parseErr != nil || price < 0 {
			return nil, rowIDs, fmt.Errorf("row %d has invalid staged price", row.RowNumber)
		}
		sku, _ := candidate["sku"].(string)
		var stockQuantity *int
		if rawStock, ok := candidate["stock_quantity"].(json.Number); ok {
			parsed, stockErr := rawStock.Int64()
			if stockErr != nil || parsed < 0 {
				return nil, rowIDs, fmt.Errorf("row %d has invalid staged stock quantity", row.RowNumber)
			}
			value := int(parsed)
			stockQuantity = &value
		}
		lowStockThreshold := 0
		if rawThreshold, ok := candidate["low_stock_threshold"].(json.Number); ok {
			parsed, thresholdErr := rawThreshold.Int64()
			if thresholdErr != nil || parsed < 0 {
				return nil, rowIDs, fmt.Errorf("row %d has invalid staged low stock threshold", row.RowNumber)
			}
			lowStockThreshold = int(parsed)
		}
		options, _ := json.Marshal(candidate["options"])
		extra, _ := json.Marshal(currentExtra)
		variants = append(variants, models.ProductVariant{
			SKU:               sku,
			Barcode:           stringValue(candidate["barcode"]),
			NormalPriceMinor:  price,
			StockQuantity:     stockQuantity,
			LowStockThreshold: lowStockThreshold,
			Status:            models.ProductStatusDraft,
			Options:          options,
			Attributes:       models.JSONB(`{}`),
			ExtraData:        extra,
		})
	}
	if err := catalogueservice.ValidateAttributes(productAttributes, schema); err != nil {
		return nil, rowIDs, err
	}
	productExtraJSON, _ := json.Marshal(productExtra)
	return &models.Product{
		BusinessID:      businessID,
		CategoryID:      categoryID,
		SchemaVersionID: schemaVersionID,
		Title:           stringValue(first["title"]),
		Description:     stringValue(first["description"]),
		Status:          models.ProductStatusDraft,
		Attributes:      productAttributes,
		ExtraData:       productExtraJSON,
		Variants:        variants,
	}, rowIDs, nil
}

func jsonObject(value any) map[string]any {
	object, _ := value.(map[string]any)
	if object == nil {
		return map[string]any{}
	}
	return object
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
