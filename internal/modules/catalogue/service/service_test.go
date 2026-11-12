package service

import (
	"encoding/json"
	"testing"

	"github.com/kuipid01/bizup/internal/database/models"
	"github.com/kuipid01/bizup/internal/modules/catalogue/repository"
)

func TestNormalizeImages(t *testing.T) {
	tests := []struct {
		name    string
		input   models.JSONB
		want    []string
		wantErr bool
	}{
		{name: "empty defaults to array", input: nil, want: []string{}},
		{name: "valid urls trimmed", input: models.JSONB(`[" https://a.test/1.jpg ","https://a.test/2.jpg"]`), want: []string{"https://a.test/1.jpg", "https://a.test/2.jpg"}},
		{name: "blank urls removed", input: models.JSONB(`["","  ","https://a.test/1.jpg"]`), want: []string{"https://a.test/1.jpg"}},
		{name: "invalid json", input: models.JSONB(`{`), wantErr: true},
		{name: "not an array", input: models.JSONB(`{"url":"https://a.test/1.jpg"}`), wantErr: true},
		{name: "too many images", input: models.JSONB(`["1","2","3","4","5","6","7","8","9","10","11","12","13"]`), wantErr: true},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got, err := normalizeImages(test.input)
			if (err != nil) != test.wantErr {
				t.Fatalf("normalizeImages() error = %v, wantErr %t", err, test.wantErr)
			}
			if test.wantErr {
				return
			}
			var urls []string
			if err := json.Unmarshal(got, &urls); err != nil {
				t.Fatalf("result is not valid JSON: %v", err)
			}
			if len(urls) != len(test.want) {
				t.Fatalf("got %d images, want %d", len(urls), len(test.want))
			}
			for index := range test.want {
				if urls[index] != test.want[index] {
					t.Errorf("image %d = %q, want %q", index, urls[index], test.want[index])
				}
			}
		})
	}
}

func TestNormalizeVideos(t *testing.T) {
	tests := []struct {
		name    string
		input   models.JSONB
		want    []string
		wantErr bool
	}{
		{name: "empty defaults to array", input: nil, want: []string{}},
		{name: "valid urls trimmed", input: models.JSONB(`[" https://a.test/1.mp4 ","https://a.test/2.webm"]`), want: []string{"https://a.test/1.mp4", "https://a.test/2.webm"}},
		{name: "blank urls removed", input: models.JSONB(`["","  ","https://a.test/1.mp4"]`), want: []string{"https://a.test/1.mp4"}},
		{name: "invalid json", input: models.JSONB(`{`), wantErr: true},
		{name: "not an array", input: models.JSONB(`{"url":"https://a.test/1.mp4"}`), wantErr: true},
		{name: "too many videos", input: models.JSONB(`["1","2","3","4","5"]`), wantErr: true},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got, err := normalizeVideos(test.input)
			if (err != nil) != test.wantErr {
				t.Fatalf("normalizeVideos() error = %v, wantErr %t", err, test.wantErr)
			}
			if test.wantErr {
				return
			}
			var urls []string
			if err := json.Unmarshal(got, &urls); err != nil {
				t.Fatalf("result is not valid JSON: %v", err)
			}
			if len(urls) != len(test.want) {
				t.Fatalf("got %d videos, want %d", len(urls), len(test.want))
			}
			for index := range test.want {
				if urls[index] != test.want[index] {
					t.Errorf("video %d = %q, want %q", index, urls[index], test.want[index])
				}
			}
		})
	}
}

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
