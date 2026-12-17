package service

import (
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/kuipid01/bizup/internal/database/models"
	"github.com/kuipid01/bizup/internal/modules/catalogue/repository"
)

func TestNormalizeSchemaAttributeInput(t *testing.T) {
	valid := AttributeInput{
		Key: " Weight_KG ", Label: "Weight", ValueType: "NUMBER", Unit: "kg",
		ValidationRules: models.JSONB(`{"min":0,"max":100}`),
	}
	normalized, err := normalizeSchemaAttributeInput(valid)
	if err != nil {
		t.Fatalf("valid input rejected: %v", err)
	}
	if normalized.Key != "weight_kg" || normalized.ValueType != "number" || normalized.Label != "Weight" {
		t.Fatalf("unexpected normalization: %+v", normalized)
	}

	cases := []struct {
		name  string
		input AttributeInput
		want  string
	}{
		{"bad key", AttributeInput{Key: "1weight", Label: "Weight", ValueType: "number"}, "attribute key"},
		{"empty label", AttributeInput{Key: "weight", Label: " ", ValueType: "number"}, "attribute label"},
		{"bad type", AttributeInput{Key: "weight", Label: "Weight", ValueType: "money"}, "value_type"},
		{"unit too long", AttributeInput{Key: "weight", Label: "Weight", ValueType: "number", Unit: strings.Repeat("x", 51)}, "unit"},
		{"enum missing values", AttributeInput{Key: "size", Label: "Size", ValueType: "enum"}, "require an enum list"},
		{"enum duplicate values", AttributeInput{Key: "size", Label: "Size", ValueType: "enum", ValidationRules: models.JSONB(`{"enum":["s","s"]}`)}, "unique"},
		{"enum non-string", AttributeInput{Key: "size", Label: "Size", ValueType: "enum", ValidationRules: models.JSONB(`{"enum":["s",2]}`)}, "non-empty strings"},
		{"enum rule on number", AttributeInput{Key: "weight", Label: "Weight", ValueType: "number", ValidationRules: models.JSONB(`{"enum":["1"]}`)}, "only supported"},
		{"invalid pattern", AttributeInput{Key: "code", Label: "Code", ValueType: "string", ValidationRules: models.JSONB(`{"pattern":"["}`)}, "regular expression"},
		{"pattern on number", AttributeInput{Key: "weight", Label: "Weight", ValueType: "number", ValidationRules: models.JSONB(`{"pattern":"[0-9]"}`)}, "only supported"},
		{"unsupported rule", AttributeInput{Key: "weight", Label: "Weight", ValueType: "number", ValidationRules: models.JSONB(`{"step":1}`)}, "not supported"},
		{"min greater than max", AttributeInput{Key: "weight", Label: "Weight", ValueType: "number", ValidationRules: models.JSONB(`{"min":5,"max":2}`)}, "must not be greater"},
		{"negative min length", AttributeInput{Key: "code", Label: "Code", ValueType: "string", ValidationRules: models.JSONB(`{"min_length":-1}`)}, "non-negative whole"},
		{"fractional min length", AttributeInput{Key: "code", Label: "Code", ValueType: "string", ValidationRules: models.JSONB(`{"min_length":1.5}`)}, "non-negative whole"},
		{"min length on number", AttributeInput{Key: "weight", Label: "Weight", ValueType: "number", ValidationRules: models.JSONB(`{"min_length":1}`)}, "only supported"},
		{"rules not object", AttributeInput{Key: "code", Label: "Code", ValueType: "string", ValidationRules: models.JSONB(`[]`)}, "JSON object"},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			_, err := normalizeSchemaAttributeInput(test.input)
			if err == nil {
				t.Fatalf("expected error containing %q", test.want)
			}
			if !strings.Contains(err.Error(), test.want) {
				t.Fatalf("error = %q, want substring %q", err.Error(), test.want)
			}
		})
	}
}

func TestEvaluatedProductAttributes(t *testing.T) {
	schema := []repository.SchemaAttribute{
		{DefinitionID: uuid.New(), Key: "color", Label: "Colour", ValueType: "enum", Required: true, ValidationRules: models.JSONB(`{"enum":["black","white"]}`)},
		{DefinitionID: uuid.New(), Key: "weight", Label: "Weight", ValueType: "number", ValidationRules: models.JSONB(`{"min":1,"max":5}`)},
	}
	missing, unknown, invalid := evaluateProductAttributes(
		models.JSONB(`{"weight":8,"legacy":"x"}`), schema,
	)
	if len(missing) != 1 || missing[0] != "color" {
		t.Fatalf("missing = %v, want [color]", missing)
	}
	if len(unknown) != 1 || unknown[0] != "legacy" {
		t.Fatalf("unknown = %v, want [legacy]", unknown)
	}
	if len(invalid) != 1 || invalid[0].Key != "weight" {
		t.Fatalf("invalid = %v, want weight issue", invalid)
	}

	missing, unknown, invalid = evaluateProductAttributes(
		models.JSONB(`{"color":"black","weight":2.5}`), schema,
	)
	if len(missing)+len(unknown)+len(invalid) != 0 {
		t.Fatalf("valid attributes reported issues: %v %v %v", missing, unknown, invalid)
	}
}

func TestValidateVariantAttributesDoesNotRequireProductFields(t *testing.T) {
	schema := []repository.SchemaAttribute{
		{DefinitionID: uuid.New(), Key: "color", Label: "Colour", ValueType: "enum", Required: true, ValidationRules: models.JSONB(`{"enum":["black","white"]}`)},
	}
	if err := ValidateVariantAttributes(models.JSONB(`{}`), schema); err != nil {
		t.Fatalf("empty variant attributes should be allowed: %v", err)
	}
	if err := ValidateVariantAttributes(models.JSONB(`{"color":"red"}`), schema); err == nil {
		t.Fatal("invalid supplied variant attribute should be rejected")
	}
}

func TestRenamedAttributes(t *testing.T) {
	renamed, err := renamedAttributes(
		models.JSONB(`{"old_size":"large","color":"black"}`),
		map[string]string{"old_size": "size"},
	)
	if err != nil {
		t.Fatalf("rename failed: %v", err)
	}
	if !strings.Contains(string(renamed), `"size":"large"`) || strings.Contains(string(renamed), "old_size") {
		t.Fatalf("unexpected renamed attributes: %s", renamed)
	}
	if _, err := renamedAttributes(
		models.JSONB(`{"old_size":"large","size":"small"}`),
		map[string]string{"old_size": "size"},
	); err == nil {
		t.Fatal("expected conflict when the target key already has a value")
	}
}

func TestValidateSchemaForPublish(t *testing.T) {
	valid := []repository.SchemaAttribute{
		{DefinitionID: uuid.New(), Key: "color", Label: "Colour", ValueType: "string"},
	}
	if err := validateSchemaForPublish(valid); err != nil {
		t.Fatalf("valid schema rejected: %v", err)
	}
	duplicate := append(valid, repository.SchemaAttribute{
		DefinitionID: uuid.New(), Key: "color", Label: "Colour 2", ValueType: "string",
	})
	if err := validateSchemaForPublish(duplicate); err == nil || !strings.Contains(err.Error(), "more than once") {
		t.Fatalf("duplicate key error = %v", err)
	}
	invalid := []repository.SchemaAttribute{
		{DefinitionID: uuid.New(), Key: "size", Label: "Size", ValueType: "enum", ValidationRules: models.JSONB(`{}`)},
	}
	if err := validateSchemaForPublish(invalid); err == nil {
		t.Fatal("expected invalid enum rule to be rejected")
	}
}
