package service

import (
	"archive/zip"
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/kuipid01/bizup/internal/database/models"
	apperrors "github.com/kuipid01/bizup/internal/platform/errors"
)

const exportFormatVersion = "1.0"

var exportCSVGroups = []string{
	"products", "product_variants", "customers", "customer_identities",
	"customer_addresses", "orders", "order_items", "order_deliveries",
	"conversation_messages", "order_progress_media", "members",
	"wallet_transactions", "billing_invoices", "invoice_items",
}

// RequestExport queues an asynchronous ZIP export for an owner or admin of an
// active workspace.
func (service *Service) RequestExport(ctx context.Context, userID, businessID uuid.UUID) (*models.WorkspaceExport, error) {
	allowed, err := service.repository.CanManage(ctx, userID, businessID)
	if err != nil {
		return nil, fmt.Errorf("authorize workspace export: %w", err)
	}
	if !allowed {
		return nil, apperrors.Forbidden(fmt.Errorf("workspace owner or admin role required"))
	}
	now := service.now().UTC()
	export := &models.WorkspaceExport{
		ID: uuid.New(), BusinessID: businessID, RequestedBy: &userID,
		Status: "pending", Format: "zip", CreatedAt: now, UpdatedAt: now,
	}
	if err := service.repository.CreateExport(ctx, export); err != nil {
		return nil, err
	}
	service.recordEvent(ctx, &businessID, &userID, "owner", "export_requested", "export", export.ID.String(), map[string]any{
		"format": export.Format,
	})
	return export, nil
}

// ExportStatus returns one export record scoped to the business.
func (service *Service) ExportStatus(ctx context.Context, userID, businessID, exportID uuid.UUID) (*models.WorkspaceExport, error) {
	allowed, err := service.repository.CanManage(ctx, userID, businessID)
	if err != nil {
		return nil, fmt.Errorf("authorize workspace export status: %w", err)
	}
	if !allowed {
		return nil, apperrors.Forbidden(fmt.Errorf("workspace owner or admin role required"))
	}
	export, err := service.repository.ExportByID(ctx, businessID, exportID)
	if err != nil {
		return nil, err
	}
	if export == nil {
		return nil, apperrors.NotFound(fmt.Errorf("export not found"))
	}
	if export.Status == "completed" && export.ExpiresAt != nil && !service.now().UTC().Before(*export.ExpiresAt) {
		_ = service.repository.MarkExportExpired(ctx, export.ID, service.now().UTC())
		service.removeExportFile(export.ID)
		export.Status = "expired"
	}
	return export, nil
}

// DownloadExport verifies ownership, readiness and expiry, then returns the
// export record and its ZIP file path. The path is always derived from the
// export ID inside the configured export directory.
func (service *Service) DownloadExport(ctx context.Context, userID, businessID, exportID uuid.UUID) (*models.WorkspaceExport, string, error) {
	export, err := service.ExportStatus(ctx, userID, businessID, exportID)
	if err != nil {
		return nil, "", err
	}
	now := service.now().UTC()
	if export.Status == "expired" || (export.ExpiresAt != nil && !now.Before(*export.ExpiresAt)) {
		return nil, "", apperrors.Conflict(fmt.Errorf("the export download link has expired"))
	}
	if export.Status != "completed" {
		return nil, "", apperrors.Conflict(fmt.Errorf("the export is not ready yet"))
	}
	path := service.exportFilePath(export.ID)
	info, err := os.Stat(path)
	if err != nil || info.IsDir() {
		return nil, "", apperrors.NotFound(fmt.Errorf("export file not found"))
	}
	_ = service.repository.RecordExportDownload(ctx, export.ID, now)
	export.DownloadedAt = &now
	service.recordEvent(ctx, &businessID, &userID, "owner", "export_downloaded", "export", export.ID.String(), map[string]any{})
	return export, path, nil
}

// ProcessPendingExports expires old download links and builds queued exports.
func (service *Service) ProcessPendingExports(ctx context.Context, now time.Time) (int, error) {
	expired, err := service.repository.ExpireExports(ctx, now)
	if err != nil {
		return 0, err
	}
	for _, item := range expired {
		service.removeExportFile(item.ID)
		service.recordEvent(ctx, &item.BusinessID, nil, "system", "export_expired", "export", item.ID.String(), map[string]any{})
	}

	pending, err := service.repository.PendingExports(ctx, now, 10)
	if err != nil {
		return 0, err
	}
	generated := 0
	var firstErr error
	for i := range pending {
		export := pending[i]
		claimed, claimErr := service.repository.ClaimExport(ctx, export.ID, now)
		if claimErr != nil || !claimed {
			if claimErr != nil && firstErr == nil {
				firstErr = claimErr
			}
			continue
		}
		if err := service.generateExport(ctx, &export, now); err != nil {
			_ = service.repository.FailExport(ctx, export.ID, "export generation failed", now)
			service.recordEvent(ctx, &export.BusinessID, nil, "system", "export_failed", "export", export.ID.String(), map[string]any{})
			if firstErr == nil {
				firstErr = fmt.Errorf("generate export %s: %w", export.ID, err)
			}
			continue
		}
		generated++
	}
	return generated, firstErr
}

func (service *Service) generateExport(ctx context.Context, export *models.WorkspaceExport, now time.Time) error {
	tables, err := service.repository.ExportTables(ctx, export.BusinessID)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(service.exportDir, 0o700); err != nil {
		return fmt.Errorf("create export directory: %w", err)
	}
	path := service.exportFilePath(export.ID)
	size, err := writeExportZip(path, export.BusinessID, now, tables)
	if err != nil {
		_ = os.Remove(path)
		return err
	}
	expiresAt := now.Add(ExportLinkTTL)
	if err := service.repository.CompleteExport(ctx, export.ID, path, size, now, expiresAt); err != nil {
		_ = os.Remove(path)
		return err
	}
	export.Status = "completed"
	export.FilePath = path
	export.FileSize = size
	export.ExpiresAt = &expiresAt
	export.CompletedAt = &now
	service.recordEvent(ctx, &export.BusinessID, nil, "system", "export_generated", "export", export.ID.String(), map[string]any{
		"file_size": size, "expires_at": expiresAt.UTC().Format(time.RFC3339),
	})
	return nil
}

func (service *Service) exportFilePath(exportID uuid.UUID) string {
	return filepath.Join(service.exportDir, "workspace-export-"+exportID.String()+".zip")
}

func (service *Service) removeExportFile(exportID uuid.UUID) {
	_ = os.Remove(service.exportFilePath(exportID))
}

func writeExportZip(path string, businessID uuid.UUID, now time.Time, tables map[string][]map[string]any) (int64, error) {
	tempPath := path + ".tmp-" + uuid.NewString()
	file, err := os.OpenFile(tempPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return 0, fmt.Errorf("create export file: %w", err)
	}
	writer := zip.NewWriter(file)
	keys := make([]string, 0, len(tables))
	for key := range tables {
		keys = append(keys, key)
	}
	sort.Strings(keys)

	files := make([]string, 0, len(keys)*2+1)
	csvFiles := make([]string, 0)
	for _, key := range keys {
		rows := tables[key]
		name := "data/" + key + ".json"
		if err := writeZipJSON(writer, name, rows); err != nil {
			_ = writer.Close()
			_ = file.Close()
			_ = os.Remove(tempPath)
			return 0, err
		}
		files = append(files, name)
	}

	for _, key := range exportCSVGroups {
		rows, ok := tables[key]
		if !ok {
			continue
		}
		name := "csv/" + key + ".csv"
		if err := writeZipCSV(writer, name, rows); err != nil {
			_ = writer.Close()
			_ = file.Close()
			_ = os.Remove(tempPath)
			return 0, err
		}
		files = append(files, name)
		csvFiles = append(csvFiles, name)
	}

	manifest := map[string]any{
		"format":          "biztika-workspace-export",
		"format_version":  exportFormatVersion,
		"exported_at":     now.UTC().Format(time.RFC3339),
		"business_id":     businessID.String(),
		"files":           files,
		"csv_files":       csvFiles,
		"json_files":      files[:len(keys)],
		"excluded_records": []string{
			"Passwords, password hashes, access tokens, encrypted credentials and provider secrets are never included.",
			"Payment provider settings (payment_settings, paystack_connections, payconnect_connections) are excluded because they contain encrypted provider credentials.",
			"Raw customer import rows are not included; import file metadata is included.",
			"External media files are not embedded; attachment URLs and media references are included where an owner can access them.",
			"Unpaid billing drafts and provider-only logs outside the workspace may not be included.",
		},
		"notes": []string{
			"All rows are scoped to this workspace only.",
			"Amounts are stored in integer minor units of the stated currency.",
			"Download link expires after 24 hours.",
		},
	}
	manifestBytes, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		_ = writer.Close()
		_ = file.Close()
		_ = os.Remove(tempPath)
		return 0, fmt.Errorf("encode export manifest: %w", err)
	}
	header, err := writer.Create("manifest.json")
	if err != nil {
		_ = writer.Close()
		_ = file.Close()
		_ = os.Remove(tempPath)
		return 0, fmt.Errorf("write export manifest: %w", err)
	}
	if _, err := header.Write(manifestBytes); err != nil {
		_ = writer.Close()
		_ = file.Close()
		_ = os.Remove(tempPath)
		return 0, fmt.Errorf("write export manifest: %w", err)
	}
	if err := writer.Close(); err != nil {
		_ = file.Close()
		_ = os.Remove(tempPath)
		return 0, fmt.Errorf("finish export archive: %w", err)
	}
	if err := file.Close(); err != nil {
		_ = os.Remove(tempPath)
		return 0, fmt.Errorf("close export archive: %w", err)
	}
	if err := os.Rename(tempPath, path); err != nil {
		_ = os.Remove(tempPath)
		return 0, fmt.Errorf("store export archive: %w", err)
	}
	info, err := os.Stat(path)
	if err != nil {
		return 0, fmt.Errorf("stat export archive: %w", err)
	}
	return info.Size(), nil
}

func writeZipJSON(writer *zip.Writer, name string, value any) error {
	entry, err := writer.Create(name)
	if err != nil {
		return fmt.Errorf("create %s: %w", name, err)
	}
	encoded, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return fmt.Errorf("encode %s: %w", name, err)
	}
	if _, err := entry.Write(encoded); err != nil {
		return fmt.Errorf("write %s: %w", name, err)
	}
	return nil
}

func writeZipCSV(writer *zip.Writer, name string, rows []map[string]any) error {
	entry, err := writer.Create(name)
	if err != nil {
		return fmt.Errorf("create %s: %w", name, err)
	}
	columnSet := map[string]bool{}
	for _, row := range rows {
		for key := range row {
			columnSet[key] = true
		}
	}
	columns := make([]string, 0, len(columnSet))
	for key := range columnSet {
		columns = append(columns, key)
	}
	sort.Strings(columns)

	csvWriter := csv.NewWriter(entry)
	if len(columns) > 0 {
		if err := csvWriter.Write(columns); err != nil {
			return fmt.Errorf("write %s header: %w", name, err)
		}
	}
	for _, row := range rows {
		record := make([]string, len(columns))
		for i, column := range columns {
			record[i] = csvValue(row[column])
		}
		if err := csvWriter.Write(record); err != nil {
			return fmt.Errorf("write %s row: %w", name, err)
		}
	}
	csvWriter.Flush()
	if err := csvWriter.Error(); err != nil {
		return fmt.Errorf("finish %s: %w", name, err)
	}
	return nil
}

func csvValue(value any) string {
	switch typed := value.(type) {
	case nil:
		return ""
	case string:
		return typed
	case []byte:
		return string(typed)
	case bool:
		return strconv.FormatBool(typed)
	case int:
		return strconv.Itoa(typed)
	case int32:
		return strconv.FormatInt(int64(typed), 10)
	case int64:
		return strconv.FormatInt(typed, 10)
	case float32:
		return strconv.FormatFloat(float64(typed), 'f', -1, 32)
	case float64:
		return strconv.FormatFloat(typed, 'f', -1, 64)
	case time.Time:
		return typed.UTC().Format(time.RFC3339)
	default:
		encoded, err := json.Marshal(typed)
		if err != nil {
			return fmt.Sprint(typed)
		}
		return string(encoded)
	}
}

// exportErrorKind maps repository errors without exposing SQL details.
func exportErrorKind(err error) string {
	if err == nil {
		return ""
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return "cancelled"
	}
	return strings.TrimSpace(err.Error())
}
