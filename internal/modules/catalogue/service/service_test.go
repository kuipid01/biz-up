package service

import (
	"testing"

	"github.com/kuipid01/bizup/internal/database/models"
	"github.com/kuipid01/bizup/internal/modules/catalogue/repository"
)

func TestValidateAttributes(t *testing.T) {
	schema := []repository.SchemaAttribute{
		{
			Key:             "size",
			ValueType:       "enum",
			Required:        true,
			ValidationRules: models.JSONB(`{"enum":["small","large"]}`),
		},
		{
			Key:             "weight",
			ValueType:       "number",
			ValidationRules: models.JSONB(`{"min":0,"max":100}`),
		},
		{
			Key:       "organic",
			ValueType: "boolean",
		},
	}
	tests := []struct {
		name    string
		data    models.JSONB
		wantErr bool
	}{
		{name: "valid object", data: models.JSONB(`{"size":"large","weight":2.5,"organic":true}`)},
		{name: "required value missing", data: models.JSONB(`{"weight":2}`), wantErr: true},
		{name: "unknown key", data: models.JSONB(`{"size":"large","unknown":"x"}`), wantErr: true},
		{name: "enum mismatch", data: models.JSONB(`{"size":"medium"}`), wantErr: true},
		{name: "number outside bounds", data: models.JSONB(`{"size":"small","weight":101}`), wantErr: true},
		{name: "wrong type", data: models.JSONB(`{"size":"small","organic":"yes"}`), wantErr: true},
		{name: "not an object", data: models.JSONB(`[]`), wantErr: true},
		{name: "trailing JSON rejected", data: models.JSONB(`{} {}`), wantErr: true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			err := ValidateAttributes(test.data, schema)
			if (err != nil) != test.wantErr {
				t.Fatalf("ValidateAttributes() error = %v, wantErr %t", err, test.wantErr)
			}
		})
	}
}
