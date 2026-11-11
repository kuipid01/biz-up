package customers

import (
	"context"
	"testing"

	"github.com/google/uuid"
)

func TestParseCSV(t *testing.T) {
	csvData := []byte("first_name,last_name,email,phone,notes\nJohn,Doe,john@example.com,+2348000000001,VIP customer\nJane,Smith,jane@example.com,+2348000000002,")
	rows, err := parseCSV(csvData)
	if err != nil {
		t.Fatalf("parseCSV failed: %v", err)
	}

	if len(rows) != 2 {
		t.Fatalf("expected 2 rows, got %d", len(rows))
	}

	if rows[0].FirstName != "John" || rows[0].LastName != "Doe" || rows[0].Email != "john@example.com" {
		t.Errorf("row 0 mismatch: %+v", rows[0])
	}
	if rows[1].FirstName != "Jane" || rows[1].LastName != "Smith" || rows[1].Phone != "+2348000000002" {
		t.Errorf("row 1 mismatch: %+v", rows[1])
	}
}

func TestCustomerValidation(t *testing.T) {
	svc := &Service{}
	ctx := context.Background()

	// Missing business ID
	_, err := svc.CreateCustomer(ctx, uuid.Nil, CreateCustomerDTO{FirstName: "John"})
	if err == nil {
		t.Fatal("expected error for nil businessID, got nil")
	}

	// Missing first name
	_, err = svc.CreateCustomer(ctx, uuid.New(), CreateCustomerDTO{FirstName: ""})
	if err == nil {
		t.Fatal("expected error for empty first name, got nil")
	}
}

