package handler

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"net/textproto"
	"strings"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"

	"github.com/kuipid01/bizup/internal/database/models"
	"github.com/kuipid01/bizup/internal/modules/productimports/service"
	apperrors "github.com/kuipid01/bizup/internal/platform/errors"
)

const requestFileLimit = 20 << 20

// Service defines the staged import actions exposed by the HTTP API.
type Service interface {
	StageCSV(context.Context, service.StageInput) (*models.ProductImport, error)
	GetPreview(context.Context, uuid.UUID, uuid.UUID) (*models.ProductImport, error)
	ApproveRows(context.Context, uuid.UUID, uuid.UUID, []uuid.UUID, uuid.UUID) error
	CommitApprovedRows(context.Context, uuid.UUID, uuid.UUID) (*models.ProductImport, error)
}

// Handler translates multipart uploads and approval requests into import
// service operations.
type Handler struct {
	imports *service.Service
}

// New creates an import handler backed by the staging service.
func New(imports *service.Service) *Handler {
	return &Handler{imports: imports}
}

type mappingRequest struct {
	CategoryID        string            `json:"category_id"`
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
	UpdateExisting    bool              `json:"update_existing"`
	Mode              string            `json:"mode"`
}

// StageCSV accepts a CSV and merchant-provided column mapping, then returns a
// preview without creating catalogue products.
func (handler *Handler) StageCSV(c fiber.Ctx) error {
	businessID, userID, err := requestIDs(c)
	if err != nil {
		return err
	}
	fileHeader, err := c.FormFile("file")
	if err != nil {
		return apperrors.Invalid(fmt.Errorf("multipart field file is required"))
	}
	if fileHeader.Size < 1 || fileHeader.Size > requestFileLimit {
		return apperrors.Invalid(fmt.Errorf("CSV file must be between 1 byte and 20 MiB"))
	}
	file, err := fileHeader.Open()
	if err != nil {
		return fmt.Errorf("open uploaded CSV: %w", err)
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, requestFileLimit+1))
	if err != nil {
		return fmt.Errorf("read uploaded CSV: %w", err)
	}
	if len(data) > requestFileLimit {
		return apperrors.Invalid(fmt.Errorf("CSV file exceeds the 20 MiB limit"))
	}
	var request mappingRequest
	if err := json.Unmarshal([]byte(c.FormValue("mapping")), &request); err != nil {
		return apperrors.Invalid(fmt.Errorf("mapping form field must contain valid JSON"))
	}
	var categoryID uuid.UUID
	if rawCategoryID := strings.TrimSpace(request.CategoryID); rawCategoryID != "" && rawCategoryID != uuid.Nil.String() {
		categoryID, err = uuid.Parse(rawCategoryID)
		if err != nil {
			return apperrors.Invalid(fmt.Errorf("mapping category_id must be a UUID"))
		}
	}
	contentType := strings.TrimSpace(fileHeader.Header.Get("Content-Type"))
	if parsed, _, parseErr := mimeParse(contentType); parseErr == nil {
		contentType = parsed
	}
	upsert := request.Upsert || request.UpdateExisting
	if !upsert {
		switch strings.ToLower(strings.TrimSpace(request.Mode)) {
		case "upsert", "update", "update_existing":
			upsert = true
		}
	}
	job, err := handler.imports.StageCSV(c.Context(), service.StageInput{
		BusinessID:      businessID,
		CreatedByUserID: userID,
		SourcePlatform:  c.FormValue("source_platform", "custom"),
		Filename:        textproto.TrimString(fileHeader.Filename),
		MIMEType:        contentType,
		CSV:             data,
		Mapping: service.Mapping{
			CategoryID:        categoryID,
			TitleColumn:       request.TitleColumn,
			DescriptionColumn: request.DescriptionColumn,
			SKUColumn:         request.SKUColumn,
			PriceColumn:       request.PriceColumn,
			BarcodeColumn:     request.BarcodeColumn,
			StockColumn:       request.StockColumn,
			LowStockThresholdColumn: request.LowStockThresholdColumn,
			GroupColumn:       request.GroupColumn,
			CategoryColumn:    request.CategoryColumn,
			AttributeColumns:  request.AttributeColumns,
			OptionColumns:     request.OptionColumns,
			Upsert:           upsert,
			Mode:             request.Mode,
		},
	})
	if err != nil {
		return err
	}
	return c.Status(fiber.StatusCreated).JSON(previewResponse(job))
}

// SuggestMapping returns an AI or name-based column mapping for merchant
// review. It intentionally does not stage the import or write any rows.
func (handler *Handler) SuggestMapping(c fiber.Ctx) error {
	businessID, _, err := requestIDs(c)
	if err != nil {
		return err
	}
	fileHeader, err := c.FormFile("file")
	if err != nil {
		return apperrors.Invalid(fmt.Errorf("multipart field file is required"))
	}
	if fileHeader.Size < 1 || fileHeader.Size > requestFileLimit {
		return apperrors.Invalid(fmt.Errorf("CSV file must be between 1 byte and 20 MiB"))
	}
	file, err := fileHeader.Open()
	if err != nil {
		return fmt.Errorf("open uploaded CSV: %w", err)
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, requestFileLimit+1))
	if err != nil {
		return fmt.Errorf("read uploaded CSV: %w", err)
	}
	if len(data) > requestFileLimit {
		return apperrors.Invalid(fmt.Errorf("CSV file exceeds the 20 MiB limit"))
	}
	var categoryID uuid.UUID
	if rawCategoryID := strings.TrimSpace(c.FormValue("category_id")); rawCategoryID != "" && rawCategoryID != uuid.Nil.String() {
		categoryID, err = uuid.Parse(rawCategoryID)
		if err != nil {
			return apperrors.Invalid(fmt.Errorf("category_id must be a UUID"))
		}
	}
	suggestion, err := handler.imports.SuggestMapping(c.Context(), businessID, categoryID, data)
	if err != nil {
		return err
	}
	return c.JSON(suggestion)
}

// GetPreview returns staged rows and validation messages for a business-owned
// import without disclosing the private file-store path.
func (handler *Handler) GetPreview(c fiber.Ctx) error {
	businessID, _, importID, err := importRequestIDs(c)
	if err != nil {
		return err
	}
	job, err := handler.imports.GetPreview(c.Context(), businessID, importID)
	if err != nil {
		return err
	}
	return c.JSON(previewResponse(job))
}

// ApproveRows records the merchant's explicit row selection for a later commit.
func (handler *Handler) ApproveRows(c fiber.Ctx) error {
	businessID, userID, importID, err := importRequestIDs(c)
	if err != nil {
		return err
	}
	var request struct {
		RowIDs []string `json:"row_ids"`
	}
	if err := c.Bind().JSON(&request); err != nil {
		return apperrors.Invalid(fmt.Errorf("invalid JSON request"))
	}
	rowIDs := make([]uuid.UUID, 0, len(request.RowIDs))
	for _, rawID := range request.RowIDs {
		rowID, err := uuid.Parse(rawID)
		if err != nil {
			return apperrors.Invalid(fmt.Errorf("row_ids must contain UUIDs"))
		}
		rowIDs = append(rowIDs, rowID)
	}
	if err := handler.imports.ApproveRows(c.Context(), businessID, importID, rowIDs, userID); err != nil {
		return err
	}
	return c.SendStatus(fiber.StatusNoContent)
}

// CommitApprovedRows commits only rows previously selected by the merchant.
func (handler *Handler) CommitApprovedRows(c fiber.Ctx) error {
	businessID, _, importID, err := importRequestIDs(c)
	if err != nil {
		return err
	}
	job, err := handler.imports.CommitApprovedRows(c.Context(), businessID, importID)
	if err != nil {
		return err
	}
	return c.JSON(previewResponse(job))
}

type preview struct {
	ID               uuid.UUID    `json:"id"`
	Status           string       `json:"status"`
	SourcePlatform   string       `json:"source_platform"`
	OriginalFilename string       `json:"original_filename"`
	FileSHA256       string       `json:"file_sha256"`
	TotalRows        int          `json:"total_rows"`
	ValidRows        int          `json:"valid_rows"`
	FailedRows       int          `json:"failed_rows"`
	Rows             []previewRow `json:"rows"`
}

type previewRow struct {
	ID               uuid.UUID    `json:"id"`
	RowNumber        int          `json:"row_number"`
	RawData          models.JSONB `json:"raw_data"`
	CandidateData    models.JSONB `json:"candidate_data"`
	ValidationErrors models.JSONB `json:"validation_errors"`
	Status           string       `json:"status"`
	ResultProductID  *uuid.UUID   `json:"result_product_id,omitempty"`
	ResultVariantID  *uuid.UUID   `json:"result_variant_id,omitempty"`
}

func previewResponse(job *models.ProductImport) preview {
	rows := make([]previewRow, 0, len(job.Rows))
	for _, row := range job.Rows {
		rows = append(rows, previewRow{
			ID:               row.ID,
			RowNumber:        row.RowNumber,
			RawData:          row.RawData,
			CandidateData:    row.CandidateData,
			ValidationErrors: row.ValidationErrors,
			Status:           row.Status,
			ResultProductID:  row.ResultProductID,
			ResultVariantID:  row.ResultVariantID,
		})
	}
	return preview{
		ID:               job.ID,
		Status:           job.Status,
		SourcePlatform:   job.SourcePlatform,
		OriginalFilename: job.OriginalFilename,
		FileSHA256:       job.FileSHA256,
		TotalRows:        job.TotalRows,
		ValidRows:        job.ValidRows,
		FailedRows:       job.FailedRows,
		Rows:             rows,
	}
}

func requestIDs(c fiber.Ctx) (uuid.UUID, uuid.UUID, error) {
	businessID, ok := c.Locals("business_id").(uuid.UUID)
	if !ok {
		return uuid.Nil, uuid.Nil, apperrors.Unauthenticated(nil)
	}
	userID, ok := c.Locals("user_id").(uuid.UUID)
	if !ok {
		return uuid.Nil, uuid.Nil, apperrors.Unauthenticated(nil)
	}
	return businessID, userID, nil
}

func importRequestIDs(c fiber.Ctx) (uuid.UUID, uuid.UUID, uuid.UUID, error) {
	businessID, userID, err := requestIDs(c)
	if err != nil {
		return uuid.Nil, uuid.Nil, uuid.Nil, err
	}
	importID, err := uuid.Parse(c.Params("importID"))
	if err != nil {
		return uuid.Nil, uuid.Nil, uuid.Nil, apperrors.NotFound(err)
	}
	return businessID, userID, importID, nil
}

func mimeParse(contentType string) (string, map[string]string, error) {
	if contentType == "" {
		return "", nil, fmt.Errorf("empty content type")
	}
	mediaType, params, err := mime.ParseMediaType(contentType)
	if err != nil {
		return "", nil, err
	}
	return mediaType, params, nil
}
