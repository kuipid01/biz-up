package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"

	"github.com/kuipid01/bizup/internal/platform/media"
)

type recordingMediaStore struct {
	kind        media.Kind
	data        []byte
	contentType string
	extension   string
}

func (store *recordingMediaStore) Upload(
	_ context.Context,
	_ uuid.UUID,
	kind media.Kind,
	data []byte,
	contentType string,
	extension string,
) (string, error) {
	store.kind = kind
	store.data = data
	store.contentType = contentType
	store.extension = extension
	return "https://cdn.example/" + string(kind) + extension, nil
}

func TestUploadImageAndVideo(t *testing.T) {
	tests := []struct {
		name        string
		path        string
		handler     func(*Handler) fiber.Handler
		data        []byte
		contentType string
		extension   string
	}{
		{
			name:        "image",
			path:        "/uploads/images",
			handler:     func(handler *Handler) fiber.Handler { return handler.UploadImage },
			data:        []byte{0x89, 'P', 'N', 'G', 0x0D, 0x0A, 0x1A, 0x0A},
			contentType: "image/png",
			extension:   ".png",
		},
		{
			name:        "video",
			path:        "/uploads/videos",
			handler:     func(handler *Handler) fiber.Handler { return handler.UploadVideo },
			data:        []byte{0, 0, 0, 24, 'f', 't', 'y', 'p', 'm', 'p', '4', '2', 0, 0, 0, 0, 'm', 'p', '4', '2', 'i', 's', 'o', 'm'},
			contentType: "video/mp4",
			extension:   ".mp4",
		},
		{
			name:        "video",
			path:        "/uploads/videos",
			handler:     func(handler *Handler) fiber.Handler { return handler.UploadVideo },
			data:        []byte{0, 0, 0, 8, 'f', 'r', 'e', 'e', 0, 0, 0, 20, 'f', 't', 'y', 'p', 'q', 't', ' ', ' ', 0, 0, 0, 0},
			contentType: "video/quicktime",
			extension:   ".mov",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			store := &recordingMediaStore{}
			handler := New(nil, store, nil)
			app := fiber.New()
			businessID := uuid.New()
			app.Use(func(c fiber.Ctx) error {
				c.Locals("business_id", businessID)
				return c.Next()
			})
			app.Post(test.path, test.handler(handler))

			var body bytes.Buffer
			writer := multipart.NewWriter(&body)
			part, err := writer.CreateFormFile("file", test.name+test.extension)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := part.Write(test.data); err != nil {
				t.Fatal(err)
			}
			if err := writer.Close(); err != nil {
				t.Fatal(err)
			}
			request := httptest.NewRequest(http.MethodPost, test.path, &body)
			request.Header.Set("Content-Type", writer.FormDataContentType())
			response, err := app.Test(request)
			if err != nil {
				t.Fatalf("app.Test() error = %v", err)
			}
			defer response.Body.Close()
			if response.StatusCode != http.StatusCreated {
				t.Fatalf("status = %d, want 201", response.StatusCode)
			}

			var result struct {
				URL       string `json:"url"`
				MediaType string `json:"media_type"`
			}
			if err := json.NewDecoder(response.Body).Decode(&result); err != nil {
				t.Fatalf("decode response: %v", err)
			}
			if result.URL != "https://cdn.example/"+test.name+test.extension {
				t.Fatalf("URL = %q", result.URL)
			}
			if result.MediaType != test.name {
				t.Fatalf("media_type = %q", result.MediaType)
			}
			if store.kind != media.Kind(test.name) || !bytes.Equal(store.data, test.data) {
				t.Fatalf("store = %+v", store)
			}
			if store.contentType != test.contentType || store.extension != test.extension {
				t.Fatalf("store metadata = %+v", store)
			}
		})
	}
}
