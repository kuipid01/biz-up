package customers

import (
	"sync"
	"testing"

	"gorm.io/gorm/schema"
)

// The migration spells these columns with an underscore; GORM would otherwise
// infer address_line1 and every insert would fail with SQLSTATE 42703.
func TestCustomerAddressColumnsMatchMigration(t *testing.T) {
	parsed, err := schema.Parse(&CustomerAddress{}, &sync.Map{}, schema.NamingStrategy{})
	if err != nil {
		t.Fatalf("parse schema: %v", err)
	}
	want := map[string]string{
		"AddressLine1": "address_line_1",
		"AddressLine2": "address_line_2",
	}
	for fieldName, column := range want {
		field := parsed.LookUpField(fieldName)
		if field == nil {
			t.Fatalf("field %s missing from the model", fieldName)
		}
		if field.DBName != column {
			t.Errorf("%s maps to %q, want %q", fieldName, field.DBName, column)
		}
	}
}
