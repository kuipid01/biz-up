package models

import (
	"database/sql/driver"
	"encoding/json"
	"testing"
)

func TestJSONBValueAndScan(t *testing.T) {
	tests := []struct {
		name  string
		input JSONB
		want  string
	}{
		{name: "object", input: JSONB(`{"website":"https://example.com"}`), want: `{"website":"https://example.com"}`},
		{name: "empty defaults to object", input: nil, want: `{}`},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			value, err := test.input.Value()
			if err != nil {
				t.Fatal(err)
			}
			if value != test.want {
				t.Fatalf("Value() = %#v, want %#v", value, test.want)
			}

			var scanned JSONB
			if err := scanned.Scan(value); err != nil {
				t.Fatal(err)
			}
			if string(scanned) != test.want {
				t.Fatalf("Scan() = %s, want %s", scanned, test.want)
			}
		})
	}
}

func TestJSONBRejectsInvalidValues(t *testing.T) {
	if _, err := JSONB(`{"broken"`).Value(); err == nil {
		t.Fatal("Value accepted invalid JSON")
	}
	if err := (*JSONB)(new(JSONB)).Scan(driver.Value([]byte(`{"broken"`))); err == nil {
		t.Fatal("Scan accepted invalid JSON")
	}
}

func TestBusinessMetadataIsJSON(t *testing.T) {
	business := Business{Metadata: JSONB(`{"website":"https://example.com","timezone":"Africa/Lagos"}`)}
	data, err := json.Marshal(business)
	if err != nil {
		t.Fatal(err)
	}
	var decoded map[string]json.RawMessage
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatal(err)
	}
	var metadata map[string]json.RawMessage
	if err := json.Unmarshal(decoded["metadata"], &metadata); err != nil {
		t.Fatal(err)
	}
	if string(metadata["timezone"]) != `"Africa/Lagos"` {
		t.Fatalf("metadata timezone = %s", metadata["timezone"])
	}
}
