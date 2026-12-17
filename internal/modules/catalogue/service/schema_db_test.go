package service

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"github.com/kuipid01/bizup/internal/database"
	"github.com/kuipid01/bizup/internal/database/models"
	"github.com/kuipid01/bizup/internal/modules/catalogue/repository"
	apperrors "github.com/kuipid01/bizup/internal/platform/errors"
)

func schemaTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	port := 5432
	if raw := os.Getenv("DB_PORT"); raw != "" {
		if parsed, err := strconv.Atoi(raw); err == nil {
			port = parsed
		}
	}
	user := os.Getenv("DB_USER")
	if user == "" {
		user = "postgres"
	}
	host := os.Getenv("DB_HOST")
	if host == "" {
		host = "localhost"
	}
	name := os.Getenv("DB_NAME")
	if name == "" {
		name = "bizup"
	}
	dsn := (&url.URL{
		Scheme:   "postgres",
		User:     url.UserPassword(user, os.Getenv("DB_PASSWORD")),
		Host:     fmt.Sprintf("%s:%d", host, port),
		Path:     "/" + name,
		RawQuery: "sslmode=disable",
	}).String()
	db, err := database.Connect(dsn)
	if err != nil {
		t.Skipf("postgres unavailable, skipping schema lifecycle integration test: %v", err)
	}
	return db
}

func TestSchemaLifecycleAndMigration(t *testing.T) {
	db := schemaTestDB(t)
	ctx := context.Background()
	svc := New(repository.New(db))

	businessID := uuid.New()
	userID := uuid.New()
	email := "schema-" + businessID.String()[:8] + "@test.local"
	password := "not-used"
	user := models.User{ID: userID, FirstName: "Schema", LastName: "Tester", Email: email, PasswordHash: &password}
	if err := db.Create(&user).Error; err != nil {
		t.Fatalf("create user: %v", err)
	}
	business := models.Business{
		ID: businessID, Name: "Schema Test", BusinessType: "retail",
		Country: "NG", Currency: "NGN", Status: models.BusinessStatusActive,
	}
	if err := db.Create(&business).Error; err != nil {
		t.Fatalf("create business: %v", err)
	}
	categoryKey := "schema-test-" + businessID.String()[:8]
	t.Cleanup(func() {
		db.Exec("DELETE FROM product_data_provenance WHERE product_id IN (SELECT id FROM products WHERE business_id = ?) OR product_variant_id IN (SELECT id FROM product_variants WHERE business_id = ?)", businessID, businessID)
		db.Exec("DELETE FROM product_variants WHERE business_id = ?", businessID)
		db.Exec("DELETE FROM products WHERE business_id = ?", businessID)
		db.Exec("DELETE FROM stock_movements WHERE business_id = ?", businessID)
		db.Exec("DELETE FROM business_schema_attributes WHERE business_id = ?", businessID)
		db.Exec("DELETE FROM business_schema_versions WHERE business_id = ?", businessID)
		db.Exec("DELETE FROM category_schema_attributes WHERE category_id IN (SELECT id FROM categories WHERE business_id = ?)", businessID)
		db.Exec("DELETE FROM category_attribute_definitions WHERE category_id IN (SELECT id FROM categories WHERE business_id = ?)", businessID)
		db.Exec("DELETE FROM category_attribute_schema_versions WHERE category_id IN (SELECT id FROM categories WHERE business_id = ?)", businessID)
		db.Exec("DELETE FROM categories WHERE business_id = ?", businessID)
		db.Exec("DELETE FROM businesses WHERE id = ?", businessID)
		db.Exec("DELETE FROM users WHERE id = ?", userID)
	})

	category, err := svc.CreateCategory(ctx, businessID, CreateCategoryInput{
		Key: categoryKey, Name: "Apparel Test",
		Attributes: []AttributeInput{{
			Key: "color", Label: "Colour", ValueType: "string", Required: true,
		}},
	})
	if err != nil {
		t.Fatalf("create category: %v", err)
	}

	versions, err := svc.ListSchemaVersions(ctx, businessID, category.ID)
	if err != nil {
		t.Fatalf("list schemas: %v", err)
	}
	if len(versions) != 1 || versions[0].Status != "published" || !versions[0].IsCurrent || versions[0].ReadOnly {
		t.Fatalf("unexpected initial schemas: %+v", versions)
	}
	v1ID := versions[0].ID

	// Existing product pinned to v1.
	product, err := svc.CreateProduct(ctx, businessID, userID, CreateProductInput{
		CategoryID: category.ID, Title: "Legacy Shirt", Status: models.ProductStatusActive,
		Attributes: models.JSONB(`{"color":"blue"}`),
		Variants: []VariantInput{{
			SKU: "LEGACY-" + businessID.String()[:6], NormalPriceMinor: 1000,
			Attributes: models.JSONB(`{"color":"blue"}`),
		}},
	})
	if err != nil {
		t.Fatalf("create v1 product: %v", err)
	}
	if product.SchemaVersionID != v1ID {
		t.Fatalf("product schema = %s, want %s", product.SchemaVersionID, v1ID)
	}

	draft, err := svc.CreateDraftSchemaVersion(ctx, businessID, category.ID, nil)
	if err != nil {
		t.Fatalf("create draft: %v", err)
	}
	if draft.Status != "draft" || draft.Version != 2 || len(draft.Attributes) != 1 {
		t.Fatalf("unexpected draft: %+v", draft)
	}
	if _, err := svc.AddSchemaAttribute(ctx, businessID, category.ID, draft.ID, AttributeInput{
		Key: "weight", Label: "Weight", ValueType: "number", Unit: "kg",
		ValidationRules: models.JSONB(`{"min":0,"max":100}`),
	}); err != nil {
		t.Fatalf("add weight: %v", err)
	}
	if _, err := svc.AddSchemaAttribute(ctx, businessID, category.ID, draft.ID, AttributeInput{
		Key: "weight", Label: "Duplicate", ValueType: "number",
	}); err == nil || apperrors.KindOf(err) != apperrors.KindConflict {
		t.Fatalf("duplicate attribute error = %v", err)
	}
	colorDefinitionID := draft.Attributes[0].DefinitionID
	updatedColor, err := svc.UpdateSchemaAttribute(ctx, businessID, category.ID, draft.ID, colorDefinitionID, AttributePatch{
		Label:           ptr("Colour name"),
		ValueType:       ptr("enum"),
		ValidationRules: jsonPtr(`{"enum":["black","white"]}`),
	})
	if err != nil {
		t.Fatalf("update draft colour: %v", err)
	}
	if updatedColor.Label != "Colour name" || updatedColor.ValueType != "enum" {
		t.Fatalf("unexpected updated colour: %+v", updatedColor)
	}
	// Published v1 must remain immutable.
	v1Detail, err := svc.GetSchemaVersion(ctx, businessID, category.ID, v1ID)
	if err != nil {
		t.Fatalf("load v1: %v", err)
	}
	if v1Detail.Attributes[0].Label != "Colour" || v1Detail.Attributes[0].ValueType != "string" {
		t.Fatalf("v1 mutated by draft edit: %+v", v1Detail.Attributes[0])
	}
	if _, err := svc.PublishSchemaVersion(ctx, businessID, category.ID, v1ID); err == nil {
		t.Fatal("published schema should not be publishable again")
	}

	comparison, err := svc.CompareSchemaVersions(ctx, businessID, category.ID, v1ID, draft.ID)
	if err != nil {
		t.Fatalf("compare schemas: %v", err)
	}
	if len(comparison.Added) != 1 || comparison.Added[0].Key != "weight" || len(comparison.Changed) != 1 {
		t.Fatalf("unexpected comparison: %+v", comparison)
	}

	// Temporary attribute can be removed from the draft.
	temp, err := svc.AddSchemaAttribute(ctx, businessID, category.ID, draft.ID, AttributeInput{
		Key: "temporary", Label: "Temporary", ValueType: "string",
	})
	if err != nil {
		t.Fatalf("add temporary: %v", err)
	}
	if err := svc.DeleteSchemaAttribute(ctx, businessID, category.ID, draft.ID, temp.DefinitionID); err != nil {
		t.Fatalf("delete temporary: %v", err)
	}

	published, err := svc.PublishSchemaVersion(ctx, businessID, category.ID, draft.ID)
	if err != nil {
		t.Fatalf("publish draft: %v", err)
	}
	if published.Status != "published" || !published.IsCurrent || len(published.Attributes) != 2 {
		t.Fatalf("unexpected published schema: %+v", published)
	}
	versions, err = svc.ListSchemaVersions(ctx, businessID, category.ID)
	if err != nil {
		t.Fatalf("list schemas after publish: %v", err)
	}
	if len(versions) != 2 || versions[0].ID != draft.ID || versions[0].Status != "published" ||
		versions[1].ID != v1ID || versions[1].Status != "retired" {
		t.Fatalf("unexpected versions after publish: %+v", versions)
	}

	// Existing product still edits with its pinned v1 schema.
	edited, err := svc.UpdateProduct(ctx, businessID, product.ID, userID, nil, nil, nil, jsonPtr(`{"color":"green"}`), nil, nil)
	if err != nil {
		t.Fatalf("edit pinned v1 product: %v", err)
	}
	if edited.SchemaVersionID != v1ID || !strings.Contains(string(edited.Attributes), "green") {
		t.Fatalf("unexpected pinned update: %+v", edited)
	}

	// A new product uses v2 and its rules.
	newProduct, err := svc.CreateProduct(ctx, businessID, userID, CreateProductInput{
		CategoryID: category.ID, Title: "New Shirt", Status: models.ProductStatusActive,
		Attributes: models.JSONB(`{"color":"white","weight":2.5}`),
		Variants: []VariantInput{{
			SKU: "NEW-" + businessID.String()[:6], NormalPriceMinor: 2000,
			Attributes: models.JSONB(`{"color":"white"}`),
		}},
	})
	if err != nil {
		t.Fatalf("create v2 product: %v", err)
	}
	if newProduct.SchemaVersionID != draft.ID {
		t.Fatalf("new product schema = %s, want %s", newProduct.SchemaVersionID, draft.ID)
	}
	if _, err := svc.CreateProduct(ctx, businessID, userID, CreateProductInput{
		CategoryID: category.ID, Title: "Invalid Shirt", Status: models.ProductStatusActive,
		Attributes: models.JSONB(`{"color":"red"}`),
		Variants: []VariantInput{{
			SKU: "BAD-" + businessID.String()[:6], NormalPriceMinor: 2000,
			Attributes: models.JSONB(`{"color":"white"}`),
		}},
	}); err == nil {
		t.Fatal("expected invalid enum value for new schema to fail")
	}

	preview, err := svc.PreviewSchemaMigration(ctx, businessID, category.ID, draft.ID, nil)
	if err != nil {
		t.Fatalf("preview migration: %v", err)
	}
	if preview.Total != 1 || preview.ValidCount != 0 || preview.InvalidCount != 1 {
		t.Fatalf("unexpected preview: %+v", preview)
	}

	if _, err := svc.CommitSchemaMigration(ctx, businessID, SchemaMigrationCommitInput{
		CategoryID: category.ID, TargetSchemaVersionID: draft.ID,
		ProductIDs: []uuid.UUID{product.ID}, Confirm: false, ActorUserID: userID,
	}); err == nil {
		t.Fatal("migration without confirmation must fail")
	}
	if _, err := svc.CommitSchemaMigration(ctx, businessID, SchemaMigrationCommitInput{
		CategoryID: category.ID, TargetSchemaVersionID: draft.ID,
		ProductIDs: []uuid.UUID{product.ID}, Confirm: true, ActorUserID: userID,
	}); err == nil {
		t.Fatal("migration with a new-schema violation must fail")
	}
	stillPinned, err := svc.GetProduct(ctx, businessID, product.ID)
	if err != nil {
		t.Fatalf("reload product: %v", err)
	}
	if stillPinned.SchemaVersionID != v1ID {
		t.Fatalf("failed migration changed product schema to %s", stillPinned.SchemaVersionID)
	}

	// Make the existing product valid for v2, then migrate it explicitly.
	if _, err := svc.UpdateProduct(ctx, businessID, product.ID, userID, nil, nil, nil, jsonPtr(`{"color":"black"}`), nil, nil); err != nil {
		t.Fatalf("fix product attributes: %v", err)
	}
	preview, err = svc.PreviewSchemaMigration(ctx, businessID, category.ID, draft.ID, nil)
	if err != nil {
		t.Fatalf("preview migration after fix: %v", err)
	}
	if preview.ValidCount != 1 || preview.InvalidCount != 0 {
		t.Fatalf("expected valid preview after fix: %+v", preview)
	}
	result, err := svc.CommitSchemaMigration(ctx, businessID, SchemaMigrationCommitInput{
		CategoryID: category.ID, TargetSchemaVersionID: draft.ID,
		ProductIDs: []uuid.UUID{product.ID}, Confirm: true, ActorUserID: userID,
	})
	if err != nil {
		t.Fatalf("commit migration: %v", err)
	}
	if result.Migrated != 1 {
		t.Fatalf("migrated = %d, want 1", result.Migrated)
	}
	migrated, err := svc.GetProduct(ctx, businessID, product.ID)
	if err != nil {
		t.Fatalf("reload migrated product: %v", err)
	}
	if migrated.SchemaVersionID != draft.ID {
		t.Fatalf("migrated schema = %s, want %s", migrated.SchemaVersionID, draft.ID)
	}
	var provenanceCount int64
	if err := db.Model(&models.ProductDataProvenance{}).
		Where("product_id = ? AND field_key = ? AND source = ?", product.ID, "schema_version_id", "schema_migration").
		Count(&provenanceCount).Error; err != nil {
		t.Fatalf("count provenance: %v", err)
	}
	if provenanceCount != 1 {
		t.Fatalf("schema migration provenance rows = %d, want 1", provenanceCount)
	}

	// Retiring the current version does not invalidate pinned products.
	retired, err := svc.RetireSchemaVersion(ctx, businessID, category.ID, draft.ID)
	if err != nil {
		t.Fatalf("retire v2: %v", err)
	}
	if retired.Status != "retired" {
		t.Fatalf("status after retire = %s", retired.Status)
	}
	if _, err := svc.UpdateProduct(ctx, businessID, product.ID, userID, nil, ptr("Edited after retire"), nil, jsonPtr(`{"color":"white","weight":1}`), nil, nil); err != nil {
		t.Fatalf("edit product while schema retired: %v", err)
	}
	if _, err := svc.CreateProduct(ctx, businessID, userID, CreateProductInput{
		CategoryID: category.ID, Title: "No Published Schema", Status: models.ProductStatusActive,
		Attributes: models.JSONB(`{"color":"white"}`),
		Variants: []VariantInput{{
			SKU: "NOPUB-" + businessID.String()[:6], NormalPriceMinor: 2000,
			Attributes: models.JSONB(`{"color":"white"}`),
		}},
	}); err == nil {
		t.Fatal("creating a product without a published schema must fail")
	}

	// Concurrent publish attempts: exactly one succeeds.
	concurrent, err := svc.CreateDraftSchemaVersion(ctx, businessID, category.ID, &draft.ID)
	if err != nil {
		t.Fatalf("create concurrent draft: %v", err)
	}
	var wg sync.WaitGroup
	results := make([]error, 2)
	for index := 0; index < 2; index++ {
		wg.Add(1)
		go func(slot int) {
			defer wg.Done()
			_, results[slot] = svc.PublishSchemaVersion(ctx, businessID, category.ID, concurrent.ID)
		}(index)
	}
	wg.Wait()
	successes := 0
	conflicts := 0
	for _, publishErr := range results {
		if publishErr == nil {
			successes++
		} else if apperrors.KindOf(publishErr) == apperrors.KindConflict {
			conflicts++
		} else {
			t.Fatalf("unexpected concurrent publish error: %v", publishErr)
		}
	}
	if successes != 1 || conflicts != 1 {
		t.Fatalf("concurrent publishing: successes=%d conflicts=%d", successes, conflicts)
	}
}

func ptr(value string) *string { return &value }

func jsonPtr(value string) *models.JSONB {
	converted := models.JSONB(value)
	return &converted
}

func TestSchemaMigrationSuppliesMissingRequiredValues(t *testing.T) {
	db := schemaTestDB(t)
	ctx := context.Background()
	svc := New(repository.New(db))

	businessID := uuid.New()
	userID := uuid.New()
	email := "schema-" + businessID.String()[:8] + "@test.local"
	password := "not-used"
	user := models.User{ID: userID, FirstName: "Schema", LastName: "Tester", Email: email, PasswordHash: &password}
	if err := db.Create(&user).Error; err != nil {
		t.Fatalf("create user: %v", err)
	}
	business := models.Business{
		ID: businessID, Name: "Schema Test", BusinessType: "retail",
		Country: "NG", Currency: "NGN", Status: models.BusinessStatusActive,
	}
	if err := db.Create(&business).Error; err != nil {
		t.Fatalf("create business: %v", err)
	}
	categoryKey := "schema-required-" + businessID.String()[:8]
	t.Cleanup(func() {
		db.Exec("DELETE FROM product_data_provenance WHERE product_id IN (SELECT id FROM products WHERE business_id = ?) OR product_variant_id IN (SELECT id FROM product_variants WHERE business_id = ?)", businessID, businessID)
		db.Exec("DELETE FROM product_variants WHERE business_id = ?", businessID)
		db.Exec("DELETE FROM products WHERE business_id = ?", businessID)
		db.Exec("DELETE FROM stock_movements WHERE business_id = ?", businessID)
		db.Exec("DELETE FROM business_schema_attributes WHERE business_id = ?", businessID)
		db.Exec("DELETE FROM business_schema_versions WHERE business_id = ?", businessID)
		db.Exec("DELETE FROM category_schema_attributes WHERE category_id IN (SELECT id FROM categories WHERE business_id = ?)", businessID)
		db.Exec("DELETE FROM category_attribute_definitions WHERE category_id IN (SELECT id FROM categories WHERE business_id = ?)", businessID)
		db.Exec("DELETE FROM category_attribute_schema_versions WHERE category_id IN (SELECT id FROM categories WHERE business_id = ?)", businessID)
		db.Exec("DELETE FROM categories WHERE business_id = ?", businessID)
		db.Exec("DELETE FROM businesses WHERE id = ?", businessID)
		db.Exec("DELETE FROM users WHERE id = ?", userID)
	})

	category, err := svc.CreateCategory(ctx, businessID, CreateCategoryInput{
		Key: categoryKey, Name: "Required Migration Test",
		Attributes: []AttributeInput{{Key: "color", Label: "Colour", ValueType: "string", Required: true}},
	})
	if err != nil {
		t.Fatalf("create category: %v", err)
	}
	versions, err := svc.ListSchemaVersions(ctx, businessID, category.ID)
	if err != nil {
		t.Fatalf("list schemas: %v", err)
	}
	v1ID := versions[0].ID

	product, err := svc.CreateProduct(ctx, businessID, userID, CreateProductInput{
		CategoryID: category.ID, Title: "Legacy Shirt", Status: models.ProductStatusActive,
		Attributes: models.JSONB(`{"color":"blue"}`),
		Variants: []VariantInput{{SKU: "LEGACY-" + businessID.String()[:6], NormalPriceMinor: 1000}},
	})
	if err != nil {
		t.Fatalf("create v1 product: %v", err)
	}

	draft, err := svc.CreateDraftSchemaVersion(ctx, businessID, category.ID, nil)
	if err != nil {
		t.Fatalf("create draft: %v", err)
	}
	if _, err := svc.AddSchemaAttribute(ctx, businessID, category.ID, draft.ID, AttributeInput{
		Key: "weight", Label: "Weight", ValueType: "number", Unit: "kg",
		Required: true, ValidationRules: models.JSONB(`{"min":0,"max":100}`),
	}); err != nil {
		t.Fatalf("add weight: %v", err)
	}
	published, err := svc.PublishSchemaVersion(ctx, businessID, category.ID, draft.ID)
	if err != nil {
		t.Fatalf("publish draft: %v", err)
	}
	v2ID := published.ID

	preview, err := svc.PreviewSchemaMigration(ctx, businessID, category.ID, v2ID, nil)
	if err != nil {
		t.Fatalf("preview migration: %v", err)
	}
	if preview.Total != 1 || preview.ValidCount != 0 || preview.InvalidCount != 1 {
		t.Fatalf("unexpected preview: %+v", preview)
	}
	if len(preview.Products[0].MissingRequired) != 1 || preview.Products[0].MissingRequired[0] != "weight" {
		t.Fatalf("unexpected missing required: %+v", preview.Products[0])
	}

	if _, err := svc.CommitSchemaMigration(ctx, businessID, SchemaMigrationCommitInput{
		CategoryID: category.ID, TargetSchemaVersionID: v2ID,
		ProductIDs: []uuid.UUID{product.ID}, Confirm: true, ActorUserID: userID,
		AttributeValues: map[uuid.UUID]models.JSONB{
			product.ID: models.JSONB(`{"weight":200}`),
		},
	}); err == nil {
		t.Fatal("migration with an invalid supplied value must fail")
	}
	stillPinned, err := svc.GetProduct(ctx, businessID, product.ID)
	if err != nil {
		t.Fatalf("reload product: %v", err)
	}
	if stillPinned.SchemaVersionID != v1ID {
		t.Fatalf("failed migration changed product schema to %s", stillPinned.SchemaVersionID)
	}

	result, err := svc.CommitSchemaMigration(ctx, businessID, SchemaMigrationCommitInput{
		CategoryID: category.ID, TargetSchemaVersionID: v2ID,
		ProductIDs: []uuid.UUID{product.ID}, Confirm: true, ActorUserID: userID,
		AttributeValues: map[uuid.UUID]models.JSONB{
			product.ID: models.JSONB(`{"weight":2.5}`),
		},
	})
	if err != nil {
		t.Fatalf("commit migration with supplied value: %v", err)
	}
	if result.Migrated != 1 {
		t.Fatalf("migrated = %d, want 1", result.Migrated)
	}
	migrated, err := svc.GetProduct(ctx, businessID, product.ID)
	if err != nil {
		t.Fatalf("reload migrated product: %v", err)
	}
	if migrated.SchemaVersionID != v2ID {
		t.Fatalf("migrated schema = %s, want %s", migrated.SchemaVersionID, v2ID)
	}
	if !strings.Contains(string(migrated.Attributes), `"weight": 2.5`) {
		t.Fatalf("supplied value missing from attributes: %s", migrated.Attributes)
	}

	var provenanceCount int64
	if err := db.Model(&models.ProductDataProvenance{}).
		Where("product_id = ? AND field_key = ? AND source = ?", product.ID, "attributes", "schema_migration").
		Count(&provenanceCount).Error; err != nil {
		t.Fatalf("count provenance: %v", err)
	}
	if provenanceCount != 1 {
		t.Fatalf("schema migration attribute provenance rows = %d, want 1", provenanceCount)
	}
}
