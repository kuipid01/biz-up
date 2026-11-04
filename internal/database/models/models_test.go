package models

import (
	"encoding/json"
	"strings"
	"sync"
	"testing"

	"gorm.io/gorm/schema"
)

func TestUserBeforeSaveNormalizesEmail(t *testing.T) {
	user := User{Email: "  John.Doe@Example.COM "}
	if err := user.BeforeSave(nil); err != nil {
		t.Fatal(err)
	}
	if user.Email != "john.doe@example.com" {
		t.Fatalf("normalized email = %q, want %q", user.Email, "john.doe@example.com")
	}
}

func TestUserBeforeSaveRejectsEmptyEmail(t *testing.T) {
	user := User{Email: " \t "}
	if err := user.BeforeSave(nil); err == nil {
		t.Fatal("BeforeSave accepted an empty email")
	}
}

func TestUserJSONOmitsPasswordHash(t *testing.T) {
	passwordHash := "must-not-be-returned"
	user := User{
		Email:        "user@example.com",
		PasswordHash: &passwordHash,
	}

	data, err := json.Marshal(user)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), *user.PasswordHash) {
		t.Fatalf("user JSON exposed password hash: %s", data)
	}
}

func TestModelsHaveValidGORMMappings(t *testing.T) {
	cache := &sync.Map{}
	namer := schema.NamingStrategy{}

	for _, model := range []any{
		&User{}, &Business{}, &BusinessMember{}, &AuthSession{},
		&Category{}, &CategoryAttributeDefinition{}, &CategoryAttributeSchemaVersion{},
		&CategorySchemaAttribute{}, &BusinessAttributeDefinition{}, &BusinessSchemaVersion{},
		&BusinessSchemaAttribute{}, &Product{}, &ProductVariant{}, &ProductDataProvenance{},
		&ProductImport{}, &ProductImportMapping{}, &ProductImportRow{}, &Customer{},
		&CustomerCategoryPreference{}, &CustomerBudgetPreference{}, &CustomerAttributePreference{},
		&CustomerSegment{}, &CustomerSegmentMembership{}, &BusinessPricingPolicy{},
		&CategoryPricingPolicy{}, &ProductPricingPolicy{}, &CustomerPricingPolicy{},
		&CustomerSegmentPricingPolicy{}, &NegotiationSession{}, &PriceOffer{},
		&PricingAuditLog{}, &ProductInteraction{}, &RecommendationHistory{},
		&RecommendationItem{},
	} {
		if _, err := schema.Parse(model, cache, namer); err != nil {
			t.Errorf("schema.Parse(%T): %v", model, err)
		}
	}
}
