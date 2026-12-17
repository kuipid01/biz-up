package repository

import (
	"strings"
	"testing"

	"github.com/kuipid01/bizup/internal/database/models"
)

func TestBuildOverridesAndApply(t *testing.T) {
	if got := string(buildOverrides("Colour", "string", "", models.JSONB(`{"max_length":20}`), "Colour", "string", "", models.JSONB(`{"max_length":20}`))); got != "{}" {
		t.Fatalf("identical values should have empty overrides, got %s", got)
	}
	overrides := buildOverrides(
		"Colour name", "enum", "name",
		models.JSONB(`{"enum":["black","white"]}`),
		"Colour", "string", "",
		models.JSONB(`{}`),
	)
	text := string(overrides)
	if !strings.Contains(text, `"label":"Colour name"`) || !strings.Contains(text, `"value_type":"enum"`) || !strings.Contains(text, `"validation_rules"`) {
		t.Fatalf("missing expected overrides: %s", text)
	}
	attribute := SchemaAttribute{
		Key: "color", Label: "Colour", ValueType: "string",
		ValidationRules: models.JSONB(`{}`), Overrides: overrides,
	}
	applyAttributeOverrides(&attribute)
	if attribute.Label != "Colour name" || attribute.ValueType != "enum" || attribute.Unit != "name" {
		t.Fatalf("overrides not applied: %+v", attribute)
	}
	if !strings.Contains(string(attribute.ValidationRules), `"black"`) {
		t.Fatalf("validation rules override not applied: %s", attribute.ValidationRules)
	}
}

func TestCanonicalJSONStringIgnoresKeyOrder(t *testing.T) {
	if canonicalJSONString(models.JSONB(`{"max":10,"min":1}`)) != canonicalJSONString(models.JSONB(`{"min":1,"max":10}`)) {
		t.Fatal("canonical JSON should ignore object key order")
	}
}
