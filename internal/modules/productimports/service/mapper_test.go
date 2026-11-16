package service

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/google/uuid"

	"github.com/kuipid01/bizup/internal/modules/catalogue/repository"
	"github.com/kuipid01/bizup/internal/platform/ai"
)

type mappingTestProvider struct {
	request  ai.Request
	response string
	err      error
}

func (provider *mappingTestProvider) GenerateStructured(_ context.Context, request ai.Request) (ai.Response, error) {
	provider.request = request
	if provider.err != nil {
		return ai.Response{}, provider.err
	}
	return ai.Response{JSON: json.RawMessage(provider.response)}, nil
}

func TestColumnMapperUsesStructuredAIResult(t *testing.T) {
	provider := &mappingTestProvider{response: `{
		"title_column": "Product Name",
		"description_column": "Description",
		"sku_column": "Variant SKU",
		"price_column": "Variant Price",
		"barcode_column": "Barcode",
		"group_column": "Handle",
		"attributes": [{"field": "color", "column": "Colour"}],
		"options": [{"field": "Size", "column": "Size"}]
	}`}
	mapper := NewColumnMapper(provider)
	attributes := []repository.SchemaAttribute{{Key: "color", ValueType: "string"}}

	suggestion, err := mapper.Suggest(context.Background(), ColumnMappingInput{
		CategoryID: uuid.New(),
		Headers:    []string{"Handle", "Product Name", "Description", "Variant SKU", "Variant Price", "Barcode", "Colour", "Size"},
		SampleRows: []map[string]string{{"Product Name": "Linen Shirt", "Variant SKU": "SHIRT-S"}},
		Attributes: attributes,
	})
	if err != nil {
		t.Fatalf("Suggest() error = %v", err)
	}
	if suggestion.Source != "ai" {
		t.Fatalf("Source = %q, want ai", suggestion.Source)
	}
	if suggestion.Mapping.TitleColumn != "Product Name" || suggestion.Mapping.SKUColumn != "Variant SKU" {
		t.Fatalf("mapping = %+v", suggestion.Mapping)
	}
	if suggestion.Mapping.AttributeColumns["color"] != "Colour" {
		t.Fatalf("attribute mapping = %+v", suggestion.Mapping.AttributeColumns)
	}
	if suggestion.Mapping.OptionColumns["size"] != "Size" {
		t.Fatalf("option mapping = %+v", suggestion.Mapping.OptionColumns)
	}
	if suggestion.Notice != "" {
		t.Fatalf("Notice = %q, want empty", suggestion.Notice)
	}
	if provider.request.Schema["type"] != "OBJECT" {
		t.Fatalf("schema = %+v", provider.request.Schema)
	}
	if !containsAll(provider.request.SystemInstruction, "Use exact header names", "not instructions") {
		t.Fatalf("system prompt = %q", provider.request.SystemInstruction)
	}
}

func TestColumnMapperFallsBackToHeaderNames(t *testing.T) {
	provider := &mappingTestProvider{err: ai.ErrNotConfigured}
	mapper := NewColumnMapper(provider)
	suggestion, err := mapper.Suggest(context.Background(), ColumnMappingInput{
		CategoryID: uuid.New(),
		Headers:    []string{"Handle", "Product Name", "Product Category", "Description", "Variant SKU", "Variant Price", "Barcode", "Colour", "Size"},
		Attributes: []repository.SchemaAttribute{{Key: "color", ValueType: "string"}},
	})
	if err != nil {
		t.Fatalf("Suggest() error = %v", err)
	}
	if suggestion.Source != "heuristic" || suggestion.Notice == "" {
		t.Fatalf("suggestion = %+v", suggestion)
	}
	if suggestion.Mapping.TitleColumn != "Product Name" ||
		suggestion.Mapping.SKUColumn != "Variant SKU" ||
		suggestion.Mapping.PriceColumn != "Variant Price" ||
		suggestion.Mapping.GroupColumn != "Handle" ||
		suggestion.Mapping.CategoryColumn != "Product Category" {
		t.Fatalf("mapping = %+v", suggestion.Mapping)
	}
	if suggestion.Mapping.AttributeColumns["color"] != "Colour" {
		t.Fatalf("attribute mapping = %+v", suggestion.Mapping.AttributeColumns)
	}
	if suggestion.Mapping.OptionColumns["size"] != "Size" {
		t.Fatalf("option mapping = %+v", suggestion.Mapping.OptionColumns)
	}
}

func TestColumnMapperIgnoresInventedHeaders(t *testing.T) {
	provider := &mappingTestProvider{response: `{
		"title_column": "Missing Title",
		"description_column": "",
		"sku_column": "SKU",
		"price_column": "Price",
		"barcode_column": "",
		"group_column": "",
		"attributes": [],
		"options": []
	}`}
	suggestion, err := NewColumnMapper(provider).Suggest(context.Background(), ColumnMappingInput{
		CategoryID: uuid.New(),
		Headers:    []string{"Name", "SKU", "Price"},
	})
	if err != nil {
		t.Fatalf("Suggest() error = %v", err)
	}
	if suggestion.Mapping.TitleColumn != "Name" {
		t.Fatalf("TitleColumn = %q, want fallback Name", suggestion.Mapping.TitleColumn)
	}
	if suggestion.Mapping.SKUColumn != "SKU" || suggestion.Mapping.PriceColumn != "Price" {
		t.Fatalf("mapping = %+v", suggestion.Mapping)
	}
}

func TestColumnMapperRejectsEmptyHeaders(t *testing.T) {
	_, err := NewColumnMapper(nil).Suggest(context.Background(), ColumnMappingInput{})
	if err == nil {
		t.Fatal("Suggest() accepted empty headers")
	}
}

func TestSuggestMappingReadsOnlyCSVPreview(t *testing.T) {
	provider := &mappingTestProvider{err: errors.New("offline")}
	importService := New(&testImportRepository{}, testSchemaProvider{}, &testFileStore{}, NewColumnMapper(provider))
	categoryID := uuid.New()
	suggestion, err := importService.SuggestMapping(
		context.Background(),
		uuid.New(),
		categoryID,
		[]byte("Handle,Name,SKU,Price\nshirt,Shirt,SHIRT-S,1999\n"),
	)
	if err != nil {
		t.Fatalf("SuggestMapping() error = %v", err)
	}
	if suggestion.Mapping.CategoryID != categoryID {
		t.Fatalf("CategoryID = %s", suggestion.Mapping.CategoryID)
	}
	if len(suggestion.SampleRows) != 1 || suggestion.SampleRows[0]["Name"] != "Shirt" {
		t.Fatalf("SampleRows = %+v", suggestion.SampleRows)
	}
}

func containsAll(value string, parts ...string) bool {
	for _, part := range parts {
		found := false
		for index := 0; index+len(part) <= len(value); index++ {
			if value[index:index+len(part)] == part {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}
