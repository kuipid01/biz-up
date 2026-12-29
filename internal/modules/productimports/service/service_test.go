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

func TestStageCSVResolvesAndCreatesPerRowCategories(t *testing.T) {
	businessID := uuid.New()
	defaultCategoryID := uuid.New()
	schemaID := uuid.New()
	repo := &testImportRepository{businessID: businessID}
	provider := &testCategorySchemaProvider{
		testSchemaProvider: testSchemaProvider{versionID: schemaID},
		defaultCategoryID:  defaultCategoryID,
		ensured:            map[string]uuid.UUID{},
	}
	importService := New(repo, provider, &testFileStore{})
	job, err := importService.StageCSV(context.Background(), StageInput{
		BusinessID:      businessID,
		CreatedByUserID: uuid.New(),
		SourcePlatform:  "custom",
		CSV: []byte("Category,Name,SKU,Price\n" +
			"Shoes,Running Shoe,SHOE-1,100000\n" +
			"Bags,Tote Bag,BAG-1,200000\n" +
			",Uncategorised Item,UNC-1,300000\n"),
		Mapping: Mapping{
			CategoryID:     defaultCategoryID,
			TitleColumn:    "Name",
			SKUColumn:      "SKU",
			PriceColumn:    "Price",
			CategoryColumn: "Category",
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if job.ValidRows != 3 || job.FailedRows != 0 {
		t.Fatalf("valid=%d failed=%d", job.ValidRows, job.FailedRows)
	}
	if provider.ensured["Shoes"] == uuid.Nil || provider.ensured["Bags"] == uuid.Nil {
		t.Fatalf("categories were not created: %+v", provider.ensured)
	}
	want := []uuid.UUID{provider.ensured["Shoes"], provider.ensured["Bags"], defaultCategoryID}
	for index, row := range job.Rows {
		var candidate struct {
			CategoryID string `json:"category_id"`
		}
		if err := json.Unmarshal(row.CandidateData, &candidate); err != nil {
			t.Fatal(err)
		}
		if candidate.CategoryID != want[index].String() {
			t.Errorf("row %d category = %q, want %q", index+1, candidate.CategoryID, want[index])
		}
	}

	rowIDs := make([]uuid.UUID, 0, len(job.Rows))
	for _, row := range job.Rows {
		rowIDs = append(rowIDs, row.ID)
	}
	if err := importService.ApproveRows(context.Background(), businessID, job.ID, rowIDs, uuid.New()); err != nil {
		t.Fatal(err)
	}
	if _, err := importService.CommitApprovedRows(context.Background(), businessID, job.ID); err != nil {
		t.Fatal(err)
	}
	if len(repo.committed) != 3 {
		t.Fatalf("committed %d products, want 3", len(repo.committed))
	}
	created := map[uuid.UUID]int{}
	for _, product := range repo.committed {
		created[product.CategoryID]++
	}
	for _, categoryID := range want {
		if created[categoryID] != 1 {
			t.Errorf("category %s produced %d products, want 1", categoryID, created[categoryID])
		}
	}
}

func TestCSVImportPreservesUnmappedColumns(t *testing.T) {
	businessID := uuid.New()
	repo := &testImportRepository{businessID: businessID}
	importService := New(repo, testSchemaProvider{versionID: uuid.New()}, &testFileStore{})
	job, err := importService.StageCSV(context.Background(), StageInput{
		BusinessID:      businessID,
		CreatedByUserID: uuid.New(),
		SourcePlatform:  "custom",
		CSV: []byte("Handle,Name,SKU,Price,Supplier,Internal Note\n" +
			"tee,Cotton Tee,TEE-S,100000,Acme,fragile\n" +
			"tee,Cotton Tee,TEE-M,100000,Acme,keep flat\n"),
		Mapping: Mapping{
			CategoryID:  uuid.New(),
			TitleColumn: "Name",
			SKUColumn:   "SKU",
			PriceColumn: "Price",
			GroupColumn: "Handle",
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	rowIDs := []uuid.UUID{job.Rows[0].ID, job.Rows[1].ID}
	if err := importService.ApproveRows(context.Background(), businessID, job.ID, rowIDs, uuid.New()); err != nil {
		t.Fatal(err)
	}
	if _, err := importService.CommitApprovedRows(context.Background(), businessID, job.ID); err != nil {
		t.Fatal(err)
	}
	if len(repo.committed) != 1 {
		t.Fatalf("committed %d products, want 1", len(repo.committed))
	}
	product := repo.committed[0]
	var productExtra map[string]any
	if err := json.Unmarshal(product.ExtraData, &productExtra); err != nil {
		t.Fatal(err)
	}
	if productExtra["Supplier"] != "Acme" {
		t.Fatalf("product extra_data = %+v", productExtra)
	}
	if _, exists := productExtra["Internal Note"]; exists {
		t.Fatalf("variant-specific field leaked into product extras: %+v", productExtra)
	}
	for _, variant := range product.Variants {
		var extra map[string]any
		if err := json.Unmarshal(variant.ExtraData, &extra); err != nil {
			t.Fatal(err)
		}
		if extra["Supplier"] != "Acme" || extra["Internal Note"] == "" {
			t.Fatalf("variant extra_data = %+v", extra)
		}
	}
}

func TestStageCSVConvertsFormattedPriceUsingBusinessCurrency(t *testing.T) {
	businessID := uuid.New()
	repo := &testImportRepository{businessID: businessID, currency: "KWD"}
	importService := New(repo, testSchemaProvider{versionID: uuid.New()}, &testFileStore{})
	job, err := importService.StageCSV(context.Background(), StageInput{
		BusinessID:      businessID,
		CreatedByUserID: uuid.New(),
		SourcePlatform:  "custom",
		CSV:             []byte("Product Name,SKU,Price\nDinar Product,KWD-1,1.234\n"),
		Mapping: Mapping{
			CategoryID:  uuid.New(),
			TitleColumn: "Product Name",
			SKUColumn:   "SKU",
			PriceColumn: "Price",
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	var candidate map[string]any
	if err := json.Unmarshal(job.Rows[0].CandidateData, &candidate); err != nil {
		t.Fatal(err)
	}
	price, ok := candidate["normal_price_minor"].(float64)
	if !ok || int64(price) != 1234 {
		t.Fatalf("normal_price_minor = %v, want 1234", candidate["normal_price_minor"])
	}
}

func TestStageCSVStoresObjectCandidateForInvalidRows(t *testing.T) {
	businessID := uuid.New()
	repo := &testImportRepository{businessID: businessID}
	importService := New(repo, testSchemaProvider{versionID: uuid.New()}, &testFileStore{})
	job, err := importService.StageCSV(context.Background(), StageInput{
		BusinessID:      businessID,
		CreatedByUserID: uuid.New(),
		SourcePlatform:  "custom",
		CSV:             []byte("Product Name,SKU,Price\nNo Price,NO-PRICE,\n"),
		Mapping: Mapping{
			CategoryID:  uuid.New(),
			TitleColumn: "Product Name",
			SKUColumn:   "SKU",
			PriceColumn: "Price",
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(job.Rows) != 1 || job.Rows[0].Status != "invalid" {
		t.Fatalf("rows = %+v", job.Rows)
	}
	var candidate map[string]any
	if err := json.Unmarshal(job.Rows[0].CandidateData, &candidate); err != nil {
		t.Fatal(err)
	}
	if candidate == nil {
		t.Fatalf("candidate_data = %s, want a JSON object", job.Rows[0].CandidateData)
	}
}

func TestStageCSVResolvesMappingHeaderDifferences(t *testing.T) {
	businessID := uuid.New()
	repo := &testImportRepository{businessID: businessID}
	importService := New(repo, testSchemaProvider{versionID: uuid.New()}, &testFileStore{})
	job, err := importService.StageCSV(context.Background(), StageInput{
		BusinessID:      businessID,
		CreatedByUserID: uuid.New(),
		SourcePlatform:  "custom",
		CSV:             []byte("product\u00a0 name,SKU,Price\nMapped Product,SKU-1,100000\n"),
		Mapping: Mapping{
			CategoryID:  uuid.New(),
			TitleColumn: "Product Name",
			SKUColumn:   "sku",
			PriceColumn: "Price",
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if job.ValidRows != 1 {
		t.Fatalf("valid rows = %d, want 1", job.ValidRows)
	}
	var candidate map[string]any
	if err := json.Unmarshal(job.Rows[0].CandidateData, &candidate); err != nil {
		t.Fatal(err)
	}
	if candidate["title"] != "Mapped Product" {
		t.Fatalf("title = %v", candidate["title"])
	}
}

func TestStageCSVAcceptsBOMOnFirstHeader(t *testing.T) {
	businessID := uuid.New()
	repo := &testImportRepository{businessID: businessID}
	importService := New(repo, testSchemaProvider{versionID: uuid.New()}, &testFileStore{})
	job, err := importService.StageCSV(context.Background(), StageInput{
		BusinessID:      businessID,
		CreatedByUserID: uuid.New(),
		SourcePlatform:  "custom",
		CSV:             []byte("\ufeffProduct Name,SKU,Price\nBOM Product,BOM-1,100000\n"),
		Mapping: Mapping{
			CategoryID:  uuid.New(),
			TitleColumn: "Product Name",
			SKUColumn:   "SKU",
			PriceColumn: "Price",
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if job.ValidRows != 1 {
		t.Fatalf("valid rows = %d, want 1", job.ValidRows)
	}
}

type testCategorySchemaProvider struct {
	testSchemaProvider
	defaultCategoryID uuid.UUID
	ensured           map[string]uuid.UUID
}

func (provider *testCategorySchemaProvider) AttributeSchema(
	_ context.Context,
	_, categoryID uuid.UUID,
) (uuid.UUID, []repository.SchemaAttribute, error) {
	if categoryID == provider.defaultCategoryID {
		return provider.versionID, provider.attributes, nil
	}
	return provider.versionID, nil, nil
}

func (provider *testCategorySchemaProvider) EnsureCategoryByName(
	_ context.Context,
	_ uuid.UUID,
	name string,
) (uuid.UUID, error) {
	if existing, ok := provider.ensured[name]; ok {
		return existing, nil
	}
	id := uuid.New()
	provider.ensured[name] = id
	return id, nil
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
	currency     string
	job          *models.ProductImport
	mapping      *models.ProductImportMapping
	existingSKUs map[string]struct{}
	committed    []*models.Product
}

func (repository *testImportRepository) DefaultLowStockThreshold(_ context.Context, _ uuid.UUID) (int, error) {
	return 0, nil
}

func (repository *testImportRepository) BusinessCurrency(_ context.Context, _ uuid.UUID) (string, error) {
	if repository.currency == "" {
		return "NGN", nil
	}
	return repository.currency, nil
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
