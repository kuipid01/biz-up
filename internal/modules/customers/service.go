package customers

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"github.com/kuipid01/bizup/internal/platform/dbtx"
	apperrors "github.com/kuipid01/bizup/internal/platform/errors"
)

// EventSink writes a customer lifecycle event to the shared outbox. The
// workflow service implements it, so new-customer automations fire without
// coupling this module to workflows.
type EventSink interface {
	EmitEvent(ctx context.Context, businessID uuid.UUID, eventType string, data map[string]any, dedupeKey string) error
}

type Service struct {
	repo *Repository
	sink EventSink
}

func NewCustomerService(repo *Repository) *Service {
	return &Service{repo: repo}
}

// SetEventSink enables customer lifecycle events. Call it once at startup.
func (s *Service) SetEventSink(sink EventSink) {
	s.sink = sink
}

func (s *Service) emitCustomerCreated(ctx context.Context, businessID uuid.UUID, customer *Customer) error {
	if s == nil || s.sink == nil || customer == nil || businessID == uuid.Nil {
		return nil
	}
	email := ""
	if customer.Email != nil {
		email = strings.TrimSpace(*customer.Email)
	}
	phone := ""
	if customer.Phone != nil {
		phone = strings.TrimSpace(*customer.Phone)
	}
	data := map[string]any{
		"customer": map[string]any{
			"id": customer.ID.String(), "first_name": customer.FirstName,
			"last_name": customer.LastName, "email": email, "phone": phone,
		},
	}
	key := fmt.Sprintf("%s:customer:%s", businessID, customer.ID.String())
	if err := s.sink.EmitEvent(ctx, businessID, "customer.created", data, key); err != nil {
		slog.Default().Warn("customer created event could not be emitted",
			"customer_id", customer.ID.String(), "business_id", businessID.String(), "error", err)
		return err
	}
	return nil
}

// --- Customer CRUD ---

func (s *Service) CreateCustomer(ctx context.Context, businessID uuid.UUID, dto CreateCustomerDTO) (*Customer, error) {
	if businessID == uuid.Nil {
		return nil, apperrors.Invalid(fmt.Errorf("business_id is required"))
	}
	if strings.TrimSpace(dto.FirstName) == "" {
		return nil, apperrors.Invalid(fmt.Errorf("first_name is required"))
	}

	status := strings.TrimSpace(dto.Status)
	if status == "" {
		status = "active"
	}

	customer := &Customer{
		BusinessID: businessID,
		FirstName:  strings.TrimSpace(dto.FirstName),
		LastName:   strings.TrimSpace(dto.LastName),
		Email:      dto.Email,
		Phone:      dto.Phone,
		AvatarURL:  dto.AvatarURL,
		Notes:      dto.Notes,
		Status:     status,
	}

	err := dbtx.Transaction(ctx, s.repo.db, func(txCtx context.Context) error {
		if err := s.repo.CreateCustomer(txCtx, customer); err != nil {
			return err
		}
		return s.emitCustomerCreated(txCtx, businessID, customer)
	})
	if err != nil {
		return nil, err
	}
	return customer, nil
}

func (s *Service) ListCustomers(ctx context.Context, businessID uuid.UUID, limit, offset int, search string) ([]Customer, int64, error) {
	if businessID == uuid.Nil {
		return nil, 0, apperrors.Invalid(fmt.Errorf("business_id is required"))
	}
	return s.repo.ListCustomers(ctx, businessID, limit, offset, search)
}

func (s *Service) GetCustomer(ctx context.Context, businessID, customerID uuid.UUID) (*Customer, error) {
	if businessID == uuid.Nil || customerID == uuid.Nil {
		return nil, apperrors.Invalid(fmt.Errorf("business_id and customer_id are required"))
	}
	customer, err := s.repo.GetCustomerByID(ctx, businessID, customerID)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, apperrors.NotFound(fmt.Errorf("customer not found"))
		}
		return nil, err
	}
	return customer, nil
}

func (s *Service) UpdateCustomer(ctx context.Context, businessID, customerID uuid.UUID, dto UpdateCustomerDTO) (*Customer, error) {
	customer, err := s.GetCustomer(ctx, businessID, customerID)
	if err != nil {
		return nil, err
	}

	if dto.FirstName != nil {
		customer.FirstName = strings.TrimSpace(*dto.FirstName)
	}
	if dto.LastName != nil {
		customer.LastName = strings.TrimSpace(*dto.LastName)
	}
	if dto.Email != nil {
		customer.Email = dto.Email
	}
	if dto.Phone != nil {
		customer.Phone = dto.Phone
	}
	if dto.AvatarURL != nil {
		customer.AvatarURL = dto.AvatarURL
	}
	if dto.Notes != nil {
		customer.Notes = dto.Notes
	}
	if dto.Status != nil {
		customer.Status = strings.TrimSpace(*dto.Status)
	}

	if err := s.repo.UpdateCustomer(ctx, customer); err != nil {
		return nil, err
	}
	return customer, nil
}

// DeleteCustomer removes the customer's personal data and conversations,
// redacts delivery recipient details and keeps financial order records with
// customer links removed. External media objects are queued for cleanup.
func (s *Service) DeleteCustomer(ctx context.Context, businessID, customerID, actorID uuid.UUID) error {
	if businessID == uuid.Nil || customerID == uuid.Nil {
		return apperrors.Invalid(fmt.Errorf("business_id and customer_id are required"))
	}
	_, err := s.repo.DeleteCustomerData(ctx, businessID, customerID, actorID)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return apperrors.NotFound(fmt.Errorf("customer not found"))
		}
		return err
	}
	return nil
}

// --- Customer Identities ---

func (s *Service) ListIdentities(ctx context.Context, businessID, customerID uuid.UUID) ([]CustomerIdentity, error) {
	if _, err := s.GetCustomer(ctx, businessID, customerID); err != nil {
		return nil, err
	}
	return s.repo.ListIdentities(ctx, businessID, customerID)
}

func (s *Service) CreateIdentity(ctx context.Context, businessID, customerID uuid.UUID, dto CreateIdentityDTO) (*CustomerIdentity, error) {
	if _, err := s.GetCustomer(ctx, businessID, customerID); err != nil {
		return nil, err
	}
	provider := strings.TrimSpace(dto.Provider)
	identifier := strings.TrimSpace(dto.Identifier)
	if provider == "" || identifier == "" {
		return nil, apperrors.Invalid(fmt.Errorf("provider and identifier are required"))
	}

	identity := &CustomerIdentity{
		BusinessID: businessID,
		CustomerID: customerID,
		Provider:   provider,
		Identifier: identifier,
		ExternalID: dto.ExternalID,
	}

	if err := s.repo.CreateIdentity(ctx, identity); err != nil {
		return nil, err
	}
	return identity, nil
}

// --- Customer Addresses ---

func (s *Service) ListAddresses(ctx context.Context, businessID, customerID uuid.UUID) ([]CustomerAddress, error) {
	if _, err := s.GetCustomer(ctx, businessID, customerID); err != nil {
		return nil, err
	}
	return s.repo.ListAddresses(ctx, businessID, customerID)
}

func (s *Service) CreateAddress(ctx context.Context, businessID, customerID uuid.UUID, dto CreateAddressDTO) (*CustomerAddress, error) {
	if _, err := s.GetCustomer(ctx, businessID, customerID); err != nil {
		return nil, err
	}
	if strings.TrimSpace(dto.AddressLine1) == "" {
		return nil, apperrors.Invalid(fmt.Errorf("address_line_1 is required"))
	}

	address := &CustomerAddress{
		BusinessID:   businessID,
		CustomerID:   customerID,
		Label:        strings.TrimSpace(dto.Label),
		Recipient:    strings.TrimSpace(dto.Recipient),
		Phone:        dto.Phone,
		AddressLine1: strings.TrimSpace(dto.AddressLine1),
		AddressLine2: dto.AddressLine2,
		City:         strings.TrimSpace(dto.City),
		State:        strings.TrimSpace(dto.State),
		Country:      strings.TrimSpace(dto.Country),
		PostalCode:   dto.PostalCode,
		Latitude:     dto.Latitude,
		Longitude:    dto.Longitude,
		Landmark:     strings.TrimSpace(dto.Landmark),
		IsDefault:    dto.IsDefault,
	}

	if err := s.repo.CreateAddress(ctx, address); err != nil {
		return nil, err
	}
	return address, nil
}

func (s *Service) UpdateAddress(ctx context.Context, businessID, customerID, addressID uuid.UUID, dto UpdateAddressDTO) (*CustomerAddress, error) {
	address, err := s.repo.GetAddressByID(ctx, businessID, customerID, addressID)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, apperrors.NotFound(fmt.Errorf("address not found"))
		}
		return nil, err
	}

	if dto.Label != nil {
		address.Label = strings.TrimSpace(*dto.Label)
	}
	if dto.Recipient != nil {
		address.Recipient = strings.TrimSpace(*dto.Recipient)
	}
	if dto.Phone != nil {
		address.Phone = dto.Phone
	}
	if dto.AddressLine1 != nil {
		address.AddressLine1 = strings.TrimSpace(*dto.AddressLine1)
	}
	if dto.AddressLine2 != nil {
		address.AddressLine2 = dto.AddressLine2
	}
	if dto.City != nil {
		address.City = strings.TrimSpace(*dto.City)
	}
	if dto.State != nil {
		address.State = strings.TrimSpace(*dto.State)
	}
	if dto.Country != nil {
		address.Country = strings.TrimSpace(*dto.Country)
	}
	if dto.Latitude != nil {
		address.Latitude = dto.Latitude
	}
	if dto.Longitude != nil {
		address.Longitude = dto.Longitude
	}
	if dto.Landmark != nil {
		address.Landmark = strings.TrimSpace(*dto.Landmark)
	}
	if dto.PostalCode != nil {
		address.PostalCode = dto.PostalCode
	}
	if dto.IsDefault != nil {
		address.IsDefault = *dto.IsDefault
	}

	if err := s.repo.UpdateAddress(ctx, address); err != nil {
		return nil, err
	}
	return address, nil
}

// TouchAddress records that the customer used this address, so checkout can
// show the most recent ones first.
func (s *Service) TouchAddress(ctx context.Context, businessID, customerID, addressID uuid.UUID) error {
	return s.repo.TouchAddress(ctx, businessID, customerID, addressID)
}

// FindNearbyAddress returns a live saved address within the radius, used to
// avoid saving the same pin twice.
func (s *Service) FindNearbyAddress(ctx context.Context, businessID, customerID uuid.UUID, lat, lng, withinMeters float64) (*CustomerAddress, error) {
	return s.repo.FindNearbyAddress(ctx, businessID, customerID, lat, lng, withinMeters)
}

func (s *Service) DeleteAddress(ctx context.Context, businessID, customerID, addressID uuid.UUID) error {
	err := s.repo.DeleteAddress(ctx, businessID, customerID, addressID)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return apperrors.NotFound(fmt.Errorf("address not found"))
		}
		return err
	}
	return nil
}

// --- Customer Imports ---

type ParsedRow struct {
	FirstName string `json:"first_name"`
	LastName  string `json:"last_name"`
	Email     string `json:"email"`
	Phone     string `json:"phone"`
	Notes     string `json:"notes"`
}

func (s *Service) CreateImport(ctx context.Context, businessID uuid.UUID, fileName string, rawBytes []byte) (*CustomerImport, error) {
	if businessID == uuid.Nil {
		return nil, apperrors.Invalid(fmt.Errorf("business_id is required"))
	}
	if len(rawBytes) == 0 {
		return nil, apperrors.Invalid(fmt.Errorf("empty import payload"))
	}

	var parsedRows []ParsedRow
	var parseErr error

	// Try JSON first
	trimmed := bytes.TrimSpace(rawBytes)
	if len(trimmed) > 0 && trimmed[0] == '[' {
		parseErr = json.Unmarshal(trimmed, &parsedRows)
	} else {
		parsedRows, parseErr = parseCSV(rawBytes)
	}

	if parseErr != nil {
		return nil, apperrors.Invalid(fmt.Errorf("parse customer import data: %w", parseErr))
	}

	if len(parsedRows) == 0 {
		return nil, apperrors.Invalid(fmt.Errorf("no valid rows found in import data"))
	}

	imp := &CustomerImport{
		BusinessID: businessID,
		Status:     ImportStatusPending,
		FileName:   fileName,
		TotalRows:  len(parsedRows),
		ErrorCount: 0,
	}

	if err := s.repo.CreateImport(ctx, imp); err != nil {
		return nil, err
	}

	var importRows []CustomerImportRow
	errorCount := 0

	for i, r := range parsedRows {
		rawJSON, _ := json.Marshal(r)
		row := CustomerImportRow{
			ImportID:  imp.ID,
			RowNumber: i + 1,
			RawData:   string(rawJSON),
			Action:    "create",
			Status:    "pending",
		}

		if strings.TrimSpace(r.FirstName) == "" {
			row.Errors = "first_name is required"
			row.Status = "error"
			row.Action = "skip"
			errorCount++
		}

		importRows = append(importRows, row)
	}

	imp.ErrorCount = errorCount
	if err := s.repo.UpdateImport(ctx, imp); err != nil {
		return nil, err
	}

	if err := s.repo.CreateImportRows(ctx, importRows); err != nil {
		return nil, err
	}

	return imp, nil
}

func (s *Service) GetImport(ctx context.Context, businessID, importID uuid.UUID) (*CustomerImport, error) {
	if businessID == uuid.Nil || importID == uuid.Nil {
		return nil, apperrors.Invalid(fmt.Errorf("business_id and import_id are required"))
	}
	imp, err := s.repo.GetImport(ctx, businessID, importID)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, apperrors.NotFound(fmt.Errorf("customer import not found"))
		}
		return nil, err
	}
	return imp, nil
}

func (s *Service) PreviewImport(ctx context.Context, businessID, importID uuid.UUID) (*CustomerImportPreviewResponse, error) {
	imp, err := s.GetImport(ctx, businessID, importID)
	if err != nil {
		return nil, err
	}

	rows, err := s.repo.ListImportRows(ctx, importID)
	if err != nil {
		return nil, err
	}

	rowPreviews := make([]CustomerImportRowPreview, 0, len(rows))
	for _, r := range rows {
		rowPreviews = append(rowPreviews, CustomerImportRowPreview{
			ID:        r.ID,
			RowNumber: r.RowNumber,
			Data:      json.RawMessage(r.RawData),
			Action:    r.Action,
			Status:    r.Status,
			Errors:    r.Errors,
		})
	}

	return &CustomerImportPreviewResponse{
		ID:         imp.ID,
		FileName:   imp.FileName,
		Status:     imp.Status,
		TotalRows:  imp.TotalRows,
		ErrorCount: imp.ErrorCount,
		CreatedAt:  imp.CreatedAt,
		Rows:       rowPreviews,
	}, nil
}

func (s *Service) CommitImport(ctx context.Context, businessID, importID uuid.UUID) (*CustomerImport, error) {
	imp, err := s.GetImport(ctx, businessID, importID)
	if err != nil {
		return nil, err
	}

	if imp.Status == ImportStatusCompleted {
		return imp, nil
	}

	rows, err := s.repo.ListImportRows(ctx, importID)
	if err != nil {
		return nil, err
	}

	for _, r := range rows {
		if r.Action == "skip" || r.Status == "error" {
			continue
		}

		var rowData ParsedRow
		if err := json.Unmarshal([]byte(r.RawData), &rowData); err != nil {
			continue
		}

		var email *string
		if strings.TrimSpace(rowData.Email) != "" {
			val := strings.TrimSpace(rowData.Email)
			email = &val
		}
		var phone *string
		if strings.TrimSpace(rowData.Phone) != "" {
			val := strings.TrimSpace(rowData.Phone)
			phone = &val
		}
		var notes *string
		if strings.TrimSpace(rowData.Notes) != "" {
			val := strings.TrimSpace(rowData.Notes)
			notes = &val
		}

		cust := &Customer{
			BusinessID: businessID,
			FirstName:  strings.TrimSpace(rowData.FirstName),
			LastName:   strings.TrimSpace(rowData.LastName),
			Email:      email,
			Phone:      phone,
			Notes:      notes,
			Status:     "active",
		}
		if err := s.repo.CreateCustomer(ctx, cust); err == nil {
			s.emitCustomerCreated(ctx, businessID, cust)
		}
	}

	if imp.ErrorCount > 0 {
		imp.Status = ImportStatusCompletedWithErrors
	} else {
		imp.Status = ImportStatusCompleted
	}

	if err := s.repo.UpdateImport(ctx, imp); err != nil {
		return nil, err
	}

	return imp, nil
}

func parseCSV(rawBytes []byte) ([]ParsedRow, error) {
	reader := csv.NewReader(bytes.NewReader(rawBytes))
	headers, err := reader.Read()
	if err != nil {
		return nil, err
	}

	colIdx := make(map[string]int)
	for i, h := range headers {
		colIdx[strings.ToLower(strings.TrimSpace(h))] = i
	}

	var results []ParsedRow
	for {
		record, err := reader.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}

		row := ParsedRow{}
		if idx, ok := colIdx["first_name"]; ok && idx < len(record) {
			row.FirstName = record[idx]
		}
		if idx, ok := colIdx["last_name"]; ok && idx < len(record) {
			row.LastName = record[idx]
		}
		if idx, ok := colIdx["email"]; ok && idx < len(record) {
			row.Email = record[idx]
		}
		if idx, ok := colIdx["phone"]; ok && idx < len(record) {
			row.Phone = record[idx]
		}
		if idx, ok := colIdx["notes"]; ok && idx < len(record) {
			row.Notes = record[idx]
		}

		results = append(results, row)
	}
	return results, nil
}
