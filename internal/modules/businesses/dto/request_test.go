package dto

import (
	"strings"
	"testing"
)

func TestCreateBusinessRequestValidateMetadata(t *testing.T) {
	tests := []struct {
		name     string
		metadata string
		wantErr  bool
	}{
		{name: "omitted", metadata: ""},
		{name: "object", metadata: `{"website":"https://example.com"}`},
		{name: "array rejected", metadata: `[]`, wantErr: true},
		{name: "scalar rejected", metadata: `"text"`, wantErr: true},
		{name: "invalid json rejected", metadata: `{"website":`, wantErr: true},
		{name: "too large rejected", metadata: `{"data":"` + strings.Repeat("x", 32768) + `"}`, wantErr: true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			request := CreateBusinessRequest{
				Name:         "Biztika",
				BusinessType: "Retail",
				Country:      "NG",
				Currency:     "NGN",
			}
			if test.metadata != "" {
				request.Metadata = []byte(test.metadata)
			}
			err := request.Validate()
			if (err != nil) != test.wantErr {
				t.Fatalf("Validate() error = %v, wantErr %t", err, test.wantErr)
			}
			if !test.wantErr && len(request.Metadata) == 0 {
				t.Fatal("Validate() did not set default metadata object")
			}
		})
	}
}
