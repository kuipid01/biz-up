package service

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"

	"github.com/google/uuid"

	"github.com/kuipid01/bizup/internal/database/models"
	"github.com/kuipid01/bizup/internal/modules/catalogue/repository"
)

func TestCSVImportRequiresWholeGroupApprovalBeforeCommit(t *testing.T) {
	businessID := uuid.New()
	userID := uuid.New()
	categoryID := uuid.New()
	schemaID := uuid.New()
	repositoryFake := &testImportRepository{businessID: businessID}
	schemaFake := testSchemaProvider{
		versionID: schemaID,
		attributes: []repository.SchemaAttribute{
			{Key: "color", ValueType: "string", Required: true},
		},
	}
	fileStore := &testFileStore{}
	importService := New(repositoryFake, schemaFake, fileStore)
	csvData := []byte(
		"Handle,Name,SKU,Price,Color,Size\n" +
			"shirt,Shirt,SHIRT-S,1999,blue,S\n" +
			"shirt,Shirt,SHIRT-M,1999,blue,M\n" +
			"hat,Hat,HAT-1,2999,green,One Size\n",
	)
	job, err := importService.StageCSV(context.Background(), StageInput{
		BusinessID:      businessID,
		CreatedByUserID: userID,
		SourcePlatform:  "custom",
		Filename:        "merchant.csv",
		CSV:             csvData,
		Mapping: Mapping{
			CategoryID:       categoryID,
			TitleColumn:      "Name",
			SKUColumn:        "SKU",
			PriceColumn:      "Price",
			GroupColumn:      "Handle",
			AttributeColumns: map[string]string{"color": "Color"},
			OptionColumns:    map[string]string{"size": "Size"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if job.TotalRows != 3 || job.ValidRows != 3 || job.Status != "preview_ready" {
		t.Fatalf("unexpected staged preview: %#v", job)
	}
	if len(repositoryFake.committed) != 0 {
		t.Fatal("staging wrote a product before merchant approval")
	}
	if fileStore.savedChecksum == "" || fileStore.savedContents != string(csvData) {
		t.Fatal("original CSV was not preserved by file storage")
	}

	if err := importService.ApproveRows(
		context.Background(), businessID, job.ID, []uuid.UUID{job.Rows[0].ID}, userID,
	); err == nil {
		t.Fatal("approved only part of one grouped product")
	}
	if len(repositoryFake.committed) != 0 {
		t.Fatal("partial approval created a product")
	}

	if err := importService.ApproveRows(
		context.Background(), businessID, job.ID,
		[]uuid.UUID{job.Rows[0].ID, job.Rows[1].ID}, userID,
	); err != nil {
		t.Fatal(err)
	}
	committed, err := importService.CommitApprovedRows(context.Background(), businessID, job.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(repositoryFake.committed) != 1 {
		t.Fatalf("committed %d products, want one selected group", len(repositoryFake.committed))
	}
	if len(repositoryFake.committed[0].Variants) != 2 {
		t.Fatalf("committed variants = %d, want 2", len(repositoryFake.committed[0].Variants))
	}
	if committed.Status != "preview_ready" {
		t.Fatalf("status after subset commit = %q, want preview_ready for unapproved group", committed.Status)
	}

	if err := importService.ApproveRows(
		context.Background(), businessID, job.ID, []uuid.UUID{job.Rows[2].ID}, userID,
	); err != nil {
		t.Fatal(err)
	}
	committed, err = importService.CommitApprovedRows(context.Background(), businessID, job.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(repositoryFake.committed) != 2 {
		t.Fatalf("committed products = %d, want 2", len(repositoryFake.committed))
	}
	if committed.Status != "completed" {
		t.Fatalf("final status = %q, want completed", committed.Status)
	}
}

func TestStageCSVMarksExistingAndDuplicateSKUsInvalid(t *testing.T) {
	businessID := uuid.New()
	categoryID := uuid.New()
	repo := &testImportRepository{
		businessID: businessID,
		existingSKUs: map[string]struct{}{
			"EXISTING": {},
		},
	}
	importService := New(repo, testSchemaProvider{versionID: uuid.New()}, &testFileStore{})
	job, err := importService.StageCSV(context.Background(), StageInput{
		BusinessID:      businessID,
		CreatedByUserID: uuid.New(),
		SourcePlatform:  "shopify",
		CSV:             []byte("Name,SKU,Price\nA,DUP,100\nB,DUP,200\nC,EXISTING,300\n"),
		Mapping: Mapping{
			CategoryID:  categoryID,
			TitleColumn: "Name",
			SKUColumn:   "SKU",
			PriceColumn: "Price",
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if job.ValidRows != 0 || job.FailedRows != 3 {
		t.Fatalf("duplicate preview counts valid=%d failed=%d", job.ValidRows, job.FailedRows)
	}
	for _, row := range job.Rows {
		if row.Status != "invalid" {
			t.Errorf("row %d status = %q, want invalid", row.RowNumber, row.Status)
		}
		var messages []string
		if err := json.Unmarshal(row.ValidationErrors, &messages); err != nil || len(messages) == 0 {
			t.Errorf("row %d missing validation error: %s", row.RowNumber, row.ValidationErrors)
		}
	}
}

type testSchemaProvider struct {
	versionID  uuid.UUID
	attributes []repository.SchemaAttribute
}

func (provider testSchemaProvider) AttributeSchema(
	_ context.Context,
	_, _ uuid.UUID,
) (uuid.UUID, []repository.SchemaAttribute, error) {
	return provider.versionID, provider.attributes, nil
}

func (provider testSchemaProvider) SchemaAttributesByVersion(
	_ context.Context,
	_, _ uuid.UUID,
) ([]repository.SchemaAttribute, error) {
	return provider.attributes, nil
}

type testFileStore struct {
	savedContents string
	savedChecksum string
}

func (store *testFileStore) Save(_ context.Context, data []byte) (string, string, error) {
	store.savedContents = string(data)
	store.savedChecksum = "test-checksum"
	return "private/test.csv", store.savedChecksum, nil
}

type testImportRepository struct {
	businessID   uuid.UUID
	job          *models.ProductImport
	mapping      *models.ProductImportMapping
	existingSKUs map[string]struct{}
	committed    []*models.Product
}

func (repository *testImportRepository) CreateImport(
	_ context.Context,
	job *models.ProductImport,
	mapping *models.ProductImportMapping,
	rows []models.ProductImportRow,
) error {
	job.ID = uuid.New()
	mapping.ID = uuid.New()
	mapping.ImportID = job.ID
	mapping.BusinessID = job.BusinessID
	for index := range rows {
		rows[index].ID = uuid.New()
		rows[index].ImportID = job.ID
		rows[index].BusinessID = job.BusinessID
		rows[index].MappingID = mapping.ID
	}
	job.Rows = rows
	repository.job = job
	repository.mapping = mapping
	return nil
}

func (repository *testImportRepository) ImportByID(
	_ context.Context,
	businessID, importID uuid.UUID,
) (*models.ProductImport, error) {
	if repository.job == nil || repository.job.BusinessID != businessID || repository.job.ID != importID {
		return nil, fmt.Errorf("not found")
	}
	copy := *repository.job
	copy.Rows = append([]models.ProductImportRow(nil), repository.job.Rows...)
	return &copy, nil
}

func (repository *testImportRepository) MappingForImport(
	_ context.Context,
	businessID, importID uuid.UUID,
) (*models.ProductImportMapping, error) {
	if repository.mapping == nil || repository.job.BusinessID != businessID || repository.job.ID != importID {
		return nil, fmt.Errorf("not found")
	}
	copy := *repository.mapping
	return &copy, nil
}

func (repository *testImportRepository) ExistingSKUs(
	_ context.Context,
	_ uuid.UUID,
	skus []string,
) (map[string]struct{}, error) {
	result := make(map[string]struct{})
	for _, sku := range skus {
		if _, exists := repository.existingSKUs[sku]; exists {
			result[sku] = struct{}{}
		}
	}
	return result, nil
}

func (repository *testImportRepository) ApproveRows(
	_ context.Context,
	businessID, importID uuid.UUID,
	rowIDs []uuid.UUID,
	approvedByUserID uuid.UUID,
) error {
	if repository.job.BusinessID != businessID || repository.job.ID != importID || approvedByUserID == uuid.Nil {
		return fmt.Errorf("not found")
	}
	for index := range repository.job.Rows {
		for _, rowID := range rowIDs {
			if repository.job.Rows[index].ID == rowID {
				repository.job.Rows[index].Status = "approved"
			}
		}
	}
	repository.job.Status = "approved"
	return nil
}

func (repository *testImportRepository) CommitRows(
	_ context.Context,
	_, _ uuid.UUID,
	rows []models.ProductImportRow,
	product *models.Product,
) error {
	product.ID = uuid.New()
	for index := range product.Variants {
		product.Variants[index].ID = uuid.New()
	}
	repository.committed = append(repository.committed, product)
	for index := range repository.job.Rows {
		for _, committedRow := range rows {
			if repository.job.Rows[index].ID == committedRow.ID {
				repository.job.Rows[index].Status = "committed"
			}
		}
	}
	return nil
}

func (repository *testImportRepository) MarkRowsFailed(
	_ context.Context,
	_, _ uuid.UUID,
	rowIDs []uuid.UUID,
	_ models.JSONB,
) error {
	for index := range repository.job.Rows {
		for _, rowID := range rowIDs {
			if repository.job.Rows[index].ID == rowID {
				repository.job.Rows[index].Status = "failed"
			}
		}
	}
	return nil
}

func (repository *testImportRepository) CompleteImport(
	_ context.Context,
	_, _ uuid.UUID,
) error {
	pending := false
	for _, row := range repository.job.Rows {
		if row.Status == "valid" || row.Status == "needs_review" {
			pending = true
		}
	}
	if pending {
		repository.job.Status = "preview_ready"
	} else {
		repository.job.Status = "completed"
	}
	return nil
}
