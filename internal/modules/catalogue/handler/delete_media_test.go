package handler

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"

	"github.com/kuipid01/bizup/internal/platform/media"
)

type deletingMediaStore struct {
	recordingMediaStore
	deleted []string
}

func (store *deletingMediaStore) Delete(_ context.Context, publicURL string) error {
	store.deleted = append(store.deleted, publicURL)
	return nil
}

func newDeleteApp(store media.Store, businessID uuid.UUID) *fiber.App {
	handler := New(nil, store, nil)
	app := fiber.New()
	app.Use(func(c fiber.Ctx) error {
		c.Locals("business_id", businessID)
		return c.Next()
	})
	app.Delete("/uploads/media", handler.DeleteMedia)
	return app
}

func TestDeleteMediaOnlyRemovesThisBusinessUploads(t *testing.T) {
	businessID := uuid.New()
	store := &deletingMediaStore{}
	app := newDeleteApp(store, businessID)

	own := "https://res.cloudinary.com/demo/image/upload/v1/bizup/businesses/" +
		businessID.String() + "/products/a.png"
	body, _ := json.Marshal(map[string]string{"url": own})
	request := httptest.NewRequest(http.MethodDelete, "/uploads/media", strings.NewReader(string(body)))
	request.Header.Set("Content-Type", "application/json")
	response, err := app.Test(request)
	if err != nil {
		t.Fatalf("app.Test() error = %v", err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", response.StatusCode)
	}
	if len(store.deleted) != 1 || store.deleted[0] != own {
		t.Fatalf("deleted = %v, want the uploaded url", store.deleted)
	}

	foreign := "https://res.cloudinary.com/demo/image/upload/v1/bizup/businesses/" +
		uuid.New().String() + "/products/a.png"
	body, _ = json.Marshal(map[string]string{"url": foreign})
	request = httptest.NewRequest(http.MethodDelete, "/uploads/media", strings.NewReader(string(body)))
	request.Header.Set("Content-Type", "application/json")
	response, err = app.Test(request)
	if err != nil {
		t.Fatalf("app.Test() error = %v", err)
	}
	defer response.Body.Close()
	// The status code comes from the app's error middleware, which this unit
	// test does not mount, so assert the refusal itself.
	message := readBody(t, response)
	if response.StatusCode == http.StatusOK || !strings.Contains(message, "does not belong to this business") {
		t.Fatalf("status = %d body = %q, want a refusal for another business's asset", response.StatusCode, message)
	}
	if len(store.deleted) != 1 {
		t.Fatalf("deleted = %v, want no extra deletion", store.deleted)
	}
}

func TestDeleteMediaReportsStoreWithoutDelete(t *testing.T) {
	businessID := uuid.New()
	app := newDeleteApp(&recordingMediaStore{}, businessID)
	body, _ := json.Marshal(map[string]string{
		"url": "https://cdn.example/businesses/" + businessID.String() + "/products/a.png",
	})
	request := httptest.NewRequest(http.MethodDelete, "/uploads/media", strings.NewReader(string(body)))
	request.Header.Set("Content-Type", "application/json")
	response, err := app.Test(request)
	if err != nil {
		t.Fatalf("app.Test() error = %v", err)
	}
	defer response.Body.Close()
	message := readBody(t, response)
	if response.StatusCode == http.StatusOK || !strings.Contains(message, "cannot delete uploads") {
		t.Fatalf("status = %d body = %q, want a refusal when the store cannot delete", response.StatusCode, message)
	}
}

func readBody(t *testing.T, response *http.Response) string {
	t.Helper()
	defer response.Body.Close()
	raw, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}
	return string(raw)
}
